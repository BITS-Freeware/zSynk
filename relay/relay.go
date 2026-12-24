// Package relay implements a self-hostable WebSocket relay for Synk.
//
// The relay splices two WebSockets that join the same room. Peers run their
// mutually authenticated TLS 1.3 session end-to-end through the splice, so
// the relay only ever forwards ciphertext. Room names are 64 lowercase hex
// characters (256 bits) derived from a secret both devices share after
// pairing. A room name is a rendezvous secret, not an authentication factor:
// whoever learns it can occupy a slot, but cannot complete the pinned TLS
// handshake.
//
// Server usage:
//
//	srv := relay.NewServer()
//	srv.ListenAndServe(":7430")
//
// Accepts WebSocket upgrades at /v1/rooms/<64-hex-chars>. Binary frames only,
// each at most 1 MiB + 64 KiB. Text frames close the room with code 1003,
// oversized messages close it with 1009.
package relay

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // SHA-1 is required by RFC 6455 for the accept key.
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// MaxMessageBytes is the largest binary frame the relay forwards, matching
// the hosted worker: Synk's own frames are at most 1 MiB plus framing and
// TLS record overhead.
const MaxMessageBytes = (1 << 20) + 64*1024

// errOversized and errProtocol mark protocol-level failures so the relay
// can close the room with the right WebSocket close code (1009 and 1002).
var (
	errOversized = errors.New("relay: message too large")
	errProtocol  = errors.New("relay: protocol violation")
	errPending   = errors.New("relay: too much data before the other device joined")
)

// MaxPendingBytes is how much a room keeps of what its first peer sends
// before the second one joins, matching the hosted worker. The dialing
// device sends its TLS hello as soon as it has joined, and nothing more
// until it's answered.
const MaxPendingBytes = 2 * MaxMessageBytes

// closeWait bounds how long a device's Close waits for the relay to
// answer its close frame.
const closeWait = time.Second

// RoomWait is how long a room holds a lone first peer before closing it.
// A splice with one end missing is useless.
const RoomWait = 30 * time.Second

// The relay's default limits. Anyone who can reach a relay can open rooms,
// so it bounds how many it holds, how long a request may take to arrive,
// and how long a room may sit idle.
const (
	// DefaultMaxRooms is how many rooms a relay holds at once.
	DefaultMaxRooms = 1024
	// DefaultHeaderTimeout is how long a request has to send its headers.
	DefaultHeaderTimeout = 10 * time.Second
	// DefaultIdle is how long a peer may send nothing, or take to accept
	// what is sent to it, before its room closes. A zSynk session sends
	// continuously, and starts again at the next sync if it's cut.
	DefaultIdle = 5 * time.Minute
)

// Server is a relay server. It accepts WebSocket connections at
// /v1/rooms/<room> where room is 64 lowercase hex characters, splices the
// two peers of each room, and closes a room when either peer leaves.
type Server struct {
	mu    sync.Mutex
	rooms map[string]*room

	// Wait is how long a room holds a lone first peer before closing it.
	// Zero or negative uses the default (RoomWait).
	Wait time.Duration
	// MaxRooms is how many rooms the relay holds at once; a request for a
	// new room past it is refused with 503. Zero or negative uses
	// DefaultMaxRooms.
	MaxRooms int
	// HeaderTimeout is how long a request has to send its headers. Zero or
	// negative uses DefaultHeaderTimeout.
	HeaderTimeout time.Duration
	// Idle is how long a spliced peer may send nothing, or take to accept
	// a frame, before the room closes. Zero or negative uses DefaultIdle.
	Idle time.Duration
}

// NewServer returns a ready relay server.
func NewServer() *Server {
	return &Server{rooms: map[string]*room{}}
}

// Handler returns the server's HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"ok":true,"name":"synk-relay"}`)
	})
	mux.HandleFunc("/", s.serve)
	return mux
}

// HTTPServer returns the http.Server the relay serves with: its handler,
// with a limit on how long a request may take to send its headers and on
// how large they may be. A spliced connection is hijacked, so these limits
// end where the room's own begin.
func (s *Server) HTTPServer() *http.Server {
	timeout := s.HeaderTimeout
	if timeout <= 0 {
		timeout = DefaultHeaderTimeout
	}
	return &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: timeout,
		IdleTimeout:       timeout,
		MaxHeaderBytes:    16 << 10,
	}
}

// ListenAndServe serves plain HTTP on addr until the listener fails.
func (s *Server) ListenAndServe(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	log.Printf("relay: listening on %s", addr)
	return s.HTTPServer().Serve(ln)
}

// ListenAndServeTLS serves HTTPS on addr with the given certificate.
func (s *Server) ListenAndServeTLS(addr, certFile, keyFile string) error {
	log.Printf("relay: listening on %s (TLS)", addr)
	hs := s.HTTPServer()
	hs.Addr = addr
	return hs.ListenAndServeTLS(certFile, keyFile)
}

func (s *Server) maxRooms() int {
	if s.MaxRooms <= 0 {
		return DefaultMaxRooms
	}
	return s.MaxRooms
}

func (s *Server) idle() time.Duration {
	if s.Idle <= 0 {
		return DefaultIdle
	}
	return s.Idle
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/health" {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"ok":true,"name":"synk-relay"}`)
		return
	}
	path := r.URL.Path
	if !strings.HasPrefix(path, "/v1/rooms/") {
		http.NotFound(w, r)
		return
	}
	roomName := strings.TrimPrefix(path, "/v1/rooms/")
	if len(roomName) != 64 || !isHex(roomName) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "expected websocket upgrade", http.StatusUpgradeRequired)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "server cannot splice", http.StatusInternalServerError)
		return
	}

	s.mu.Lock()
	rm := s.rooms[roomName]
	if rm == nil || rm.ending() {
		if rm == nil && len(s.rooms) >= s.maxRooms() {
			s.mu.Unlock()
			http.Error(w, "the relay is full; try again later", http.StatusServiceUnavailable)
			return
		}
		// A room whose session is over leaves the table on its own; the
		// next session through the same name gets a room of its own, even
		// when a device dials it the moment it has left the last one.
		rm = newRoom(s, roomName)
		s.rooms[roomName] = rm
	}
	slot := rm.claim()
	s.mu.Unlock()
	if slot < 0 {
		http.Error(w, "room full", http.StatusConflict)
		return
	}

	raw, bufrw, err := hj.Hijack()
	if err != nil {
		rm.release(slot)
		log.Printf("relay: room %.8s…: hijack: %v", roomName, err)
		return
	}
	if err := wsHandshake(bufrw, r); err != nil {
		raw.Close()
		rm.release(slot)
		log.Printf("relay: room %.8s…: upgrade: %v", roomName, err)
		return
	}

	c := &peerConn{conn: raw, r: bufrw.Reader, w: bufrw.Writer, server: true, idle: s.idle(), quiet: rm.quiet}
	rm.servePeer(slot, c)
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// room holds one slot per peer. At most two peers may hold a slot.
type room struct {
	srv  *Server
	name string

	mu     sync.Mutex
	slots  [2]*peerConn
	closed bool
	timer  *time.Timer

	// to holds what each slot's peer is sent.
	to [2]lane

	// live is true once both peers are here. active is when either last
	// sent a frame, or the second one joined, in Unix nanoseconds. The
	// idle limit counts the room: a sync streams one way for a long time
	// while the other peer sends nothing.
	live   atomic.Bool
	active atomic.Int64
}

// lane carries the frames for one slot's peer. Until that peer is here, it
// keeps them, up to MaxPendingBytes.
type lane struct {
	mu      sync.Mutex
	peer    *peerConn
	pending [][]byte
	bytes   int
}

// send hands payload on, or keeps it for the peer that hasn't joined.
func (l *lane) send(payload []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.peer != nil {
		_, err := l.peer.Write(payload)
		return err
	}
	if l.bytes+len(payload) > MaxPendingBytes {
		return errPending
	}
	l.pending = append(l.pending, payload)
	l.bytes += len(payload)
	return nil
}

// open gives the lane its peer, and sends it what was kept, before
// anything sent from now on.
func (l *lane) open(c *peerConn) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.peer = c
	pending := l.pending
	l.pending, l.bytes = nil, 0
	for _, payload := range pending {
		if _, err := c.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func newRoom(srv *Server, name string) *room {
	rm := &room{srv: srv, name: name}
	wait := srv.Wait
	if wait <= 0 {
		wait = RoomWait
	}
	rm.timer = time.AfterFunc(wait, func() {
		// Checked under the lock that joining holds, so a peer that
		// arrives at the same time sees a closed room or a running
		// session, not a half-dead one.
		rm.mu.Lock()
		if rm.live.Load() {
			rm.mu.Unlock()
			return
		}
		rm.closeLocked(1001, "no peer joined")
	})
	return rm
}

// quiet reports whether the room has carried nothing for d since both
// peers joined. A peer that waits alone is the room's timer's to end.
func (rm *room) quiet(d time.Duration) bool {
	return rm.live.Load() && time.Since(time.Unix(0, rm.active.Load())) >= d
}

// ending reports whether the room's session is over: the room is closed,
// or a peer in it has left and teardown hasn't run yet.
func (rm *room) ending() bool {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if rm.closed {
		return true
	}
	for _, c := range rm.slots {
		if c != nil && c.gone.Load() {
			return true
		}
	}
	return false
}

// claim reserves an empty slot, -1 when the room is full or closed.
func (rm *room) claim() int {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if rm.closed {
		return -1
	}
	for i := range rm.slots {
		if rm.slots[i] == nil {
			rm.slots[i] = &peerConn{} // placeholder until the upgrade succeeds
			return i
		}
	}
	return -1
}

// release gives back a claimed slot (the upgrade failed).
func (rm *room) release(slot int) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if rm.slots[slot] != nil && rm.slots[slot].conn == nil {
		rm.slots[slot] = nil
	}
}

// servePeer runs one peer's end of the session: it forwards the peer's
// frames to the other one until the peer leaves or the room ends, and ends
// the room for both. It reads from the start, also while the peer is
// alone, so a peer that gives up waiting frees the room at once instead of
// leaving a dead end for the other to join.
func (rm *room) servePeer(slot int, c *peerConn) {
	rm.mu.Lock()
	if rm.closed {
		rm.mu.Unlock()
		c.closePeer(1001, "room closed")
		return
	}
	rm.slots[slot] = c
	if other := rm.slots[1-slot]; other != nil && other.conn != nil {
		rm.active.Store(time.Now().UnixNano())
		rm.live.Store(true)
		if rm.timer != nil {
			rm.timer.Stop()
			rm.timer = nil
		}
	}
	rm.mu.Unlock()

	err := rm.to[slot].open(c)
	for err == nil {
		var payload []byte
		if payload, err = c.next(); err == nil {
			rm.active.Store(time.Now().UnixNano())
			err = rm.to[1-slot].send(payload)
		}
	}
	if errors.Is(err, errPending) {
		c.closePeer(1009, "too much data before the other device joined")
	}
	if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
		log.Printf("relay: room %.8s…: forward: %v", rm.name, err)
	}
	rm.teardown(slot, c)
}

// teardown closes the room with the code the peer in slot, whose end of
// the session is over, was closed with, or else the other's, so both see
// the same reason (1009 oversized, 1003 text, 1002 protocol, 1000 normal).
// It is idempotent.
func (rm *room) teardown(slot int, c *peerConn) {
	code, reason := c.closeInfo()
	if code == 0 {
		rm.mu.Lock()
		other := rm.slots[1-slot]
		rm.mu.Unlock()
		if other != nil {
			code, reason = other.closeInfo()
		}
	}
	if code == 0 {
		code, reason = 1000, "session complete"
	}
	rm.close(code, reason)
}

// closeLocked tears the room down: both ends get a close frame and the
// room leaves the server's table. Callers hold rm.mu, and it's released
// on return. It is safe to call more than once: both peers' ends tear the
// room down.
func (rm *room) closeLocked(code int, reason string) {
	if rm.closed {
		rm.mu.Unlock()
		return
	}
	rm.closed = true
	slots := rm.slots
	rm.slots = [2]*peerConn{}
	if rm.timer != nil {
		rm.timer.Stop()
		rm.timer = nil
	}
	rm.mu.Unlock()

	for _, c := range slots {
		if c != nil && c.conn != nil {
			c.closePeer(code, reason)
		}
	}
	rm.srv.mu.Lock()
	if cur, ok := rm.srv.rooms[rm.name]; ok && cur == rm {
		delete(rm.srv.rooms, rm.name)
	}
	rm.srv.mu.Unlock()
	log.Printf("relay: room %.8s…: closed (%d %s)", rm.name, code, reason)
}

// close tears the room down; see closeLocked.
func (rm *room) close(code int, reason string) {
	rm.mu.Lock()
	rm.closeLocked(code, reason)
}

// wsHandshake writes the 101 response for r's handshake and flushes it.
func wsHandshake(w *bufio.ReadWriter, r *http.Request) error {
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		return errors.New("missing Sec-WebSocket-Key")
	}
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + wsAccept(key) + "\r\n\r\n"
	if _, err := w.WriteString(resp); err != nil {
		return err
	}
	return w.Flush()
}

func wsAccept(key string) string {
	h := sha1.New()
	h.Write([]byte(key))
	h.Write([]byte("258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// ---- WebSocket framing (RFC 6455, the subset Synk needs) ----

const (
	opContinuation = 0x0
	opText         = 0x1
	opBinary       = 0x2
	opClose        = 0x8
	opPing         = 0x9
	opPong         = 0xa
)

// maxControlBytes is the most a close, ping, or pong frame may carry.
const maxControlBytes = 125

// frame is one decoded WebSocket frame.
type frame struct {
	opcode  int
	payload []byte
}

// readFrame reads one frame from r. mustMask says whether the peer is
// required to mask its payload (clients must; servers must not).
func readFrame(r io.Reader, mustMask bool) (frame, error) {
	var head [2]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return frame{}, err
	}
	f := frame{opcode: int(head[0] & 0x0f)}
	if head[0]&0x70 != 0 {
		return frame{}, errors.New("relay: reserved frame bits set")
	}
	if head[0]&0x80 == 0 {
		return frame{}, errors.New("relay: fragmented frames not supported")
	}
	n := uint64(head[1] & 0x7f)
	switch n {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return frame{}, err
		}
		n = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return frame{}, err
		}
		n = binary.BigEndian.Uint64(ext[:])
	}
	if n > MaxMessageBytes {
		return frame{}, fmt.Errorf("%w: frame of %d bytes, more than the %d allowed", errOversized, n, MaxMessageBytes)
	}
	if f.opcode&0x8 != 0 && n > maxControlBytes {
		// RFC 6455 §5.5: a control frame carries at most 125 bytes.
		return frame{}, fmt.Errorf("%w: control frame of %d bytes", errProtocol, n)
	}
	masked := head[1]&0x80 != 0
	if mustMask && !masked {
		return frame{}, fmt.Errorf("%w: client frame is not masked", errProtocol)
	}
	if !mustMask && masked {
		return frame{}, fmt.Errorf("%w: server frame is masked", errProtocol)
	}
	var key [4]byte
	if masked {
		if _, err := io.ReadFull(r, key[:]); err != nil {
			return frame{}, err
		}
	}
	payload, err := readPayload(r, int(n))
	if err != nil {
		return frame{}, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= key[i&3]
		}
	}
	f.payload = payload
	return f, nil
}

// payloadStep is how much memory a frame gets before any of it arrives.
const payloadStep = 32 << 10

// readPayload reads n bytes from r. The memory it takes grows with what
// has arrived, not with n, which the sender only claims: thousands of
// connections that each announce a large frame and send nothing would
// otherwise cost their sender nothing and the relay gigabytes.
func readPayload(r io.Reader, n int) ([]byte, error) {
	buf := make([]byte, 0, min(n, payloadStep))
	for len(buf) < n {
		if len(buf) == cap(buf) {
			grown := make([]byte, len(buf), min(n, 2*cap(buf)))
			copy(grown, buf)
			buf = grown
		}
		got, err := io.ReadFull(r, buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+got]
		if err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
	}
	return buf, nil
}

// writeFrame writes one frame to w. sendMask: clients must mask their
// frames; servers must not.
func writeFrame(w io.Writer, opcode int, payload []byte, sendMask bool) error {
	if len(payload) > MaxMessageBytes {
		return fmt.Errorf("relay: frame of %d bytes, more than the %d allowed", len(payload), MaxMessageBytes)
	}
	var head [14]byte
	head[0] = byte(0x80 | opcode) // FIN set: one unfragmented frame.
	n := len(payload)
	pos := 2
	switch {
	case n <= 125:
		head[1] = byte(n)
	case n <= 65535:
		head[1] = 126
		binary.BigEndian.PutUint16(head[2:4], uint16(n))
		pos = 4
	default:
		head[1] = 127
		binary.BigEndian.PutUint64(head[2:10], uint64(n))
		pos = 10
	}
	if sendMask {
		head[1] |= 0x80
		var key [4]byte
		if _, err := rand.Read(key[:]); err != nil {
			return err
		}
		copy(head[pos:], key[:])
		pos += 4
		masked := make([]byte, len(payload))
		for i := range payload {
			masked[i] = payload[i] ^ key[i&3]
		}
		// A partial Write would truncate the frame and corrupt the
		// ciphertext stream.
		if err := writeFull(w, head[:pos]); err != nil {
			return err
		}
		return writeFull(w, masked)
	}
	if err := writeFull(w, head[:pos]); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	return writeFull(w, payload)
}

// writeFull writes all of buf to w. A partial Write would truncate a frame
// and corrupt the ciphertext stream, so keep writing until the buffer is
// gone or the connection fails.
func writeFull(w io.Writer, buf []byte) error {
	for len(buf) > 0 {
		n, err := w.Write(buf)
		if err != nil {
			return err
		}
		buf = buf[n:]
	}
	return nil
}

// closePayload encodes a close frame's body.
func closePayload(code int, reason string) []byte {
	p := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(p, uint16(code))
	copy(p[2:], reason)
	return p
}

// peerConn is one connected peer. On the server side it reads the client's
// masked frames and writes unmasked ones; on the client side the reverse.
type peerConn struct {
	conn   net.Conn
	r      io.Reader
	w      io.Writer
	server bool
	// idle, when set, bounds waiting: the connection is cut when its room
	// has been quiet for that long, or when the peer takes that long to
	// accept a frame.
	idle  time.Duration
	quiet func(time.Duration) bool

	mu          sync.Mutex
	closed      bool
	closeCode   int // set when closed with a close frame; 0 otherwise
	closeReason string
	pending     []byte // unread remainder of the current frame

	// gone mirrors closed for readers that mustn't wait for mu: a room
	// asks it while it holds the server's lock, and mu is held for writes.
	gone atomic.Bool
	// reading is held by Read. Close reads the relay's answer to its
	// close frame only when no Read is running.
	reading sync.Mutex
}

// Read returns the next binary frame's payload, in chunks of at most len(p).
// Control frames are answered or swallowed; text frames and protocol
// violations close the connection and return an error.
func (c *peerConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.reading.Lock()
	defer c.reading.Unlock()
	for len(c.pending) == 0 {
		payload, err := c.next()
		if err != nil {
			return 0, err
		}
		c.pending = payload
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

// next returns the next binary frame's payload, whole. Read describes what
// it does with the others. One goroutine calls it at a time.
func (c *peerConn) next() ([]byte, error) {
	for {
		if err := c.awaitFrame(); err != nil {
			c.shutdown()
			return nil, err
		}
		f, err := readFrame(c.r, c.server)
		if err != nil {
			switch {
			case errors.Is(err, errOversized):
				c.closePeer(1009, "message too large")
			case errors.Is(err, errProtocol):
				c.closePeer(1002, "protocol error")
			default:
				c.shutdown()
			}
			return nil, err
		}
		switch f.opcode {
		case opBinary:
			return f.payload, nil
		case opPing:
			_ = c.writeControl(opPong, f.payload)
		case opPong, opContinuation:
			// Nothing to do.
		case opClose:
			// RFC 6455 §5.5.1: answer a close frame with a close frame,
			// echoing the code and reason, and record them so the other
			// peer of the splice sees the same.
			code := 1000
			reason := ""
			if len(f.payload) >= 2 {
				code = int(binary.BigEndian.Uint16(f.payload))
				reason = string(f.payload[2:])
			}
			c.closePeer(code, reason)
			return nil, io.EOF
		case opText:
			c.closePeer(1003, "text frames carry no zSynk traffic")
			return nil, errors.New("relay: text frame")
		default:
			c.closePeer(1003, "unexpected opcode")
			return nil, fmt.Errorf("relay: opcode %d", f.opcode)
		}
	}
}

// Write sends p as one binary frame.
func (c *peerConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, errors.New("relay: connection closed")
	}
	c.writeDeadlineLocked()
	if err := writeFrame(c.w, opBinary, p, !c.server); err != nil {
		return 0, err
	}
	if bw, ok := c.w.(*bufio.Writer); ok {
		if err := bw.Flush(); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (c *peerConn) writeControl(opcode int, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("relay: connection closed")
	}
	c.writeDeadlineLocked()
	if err := writeFrame(c.w, opcode, payload, !c.server); err != nil {
		return err
	}
	if bw, ok := c.w.(*bufio.Writer); ok {
		return bw.Flush()
	}
	return nil
}

// closePeer sends a close frame and closes the connection.
func (c *peerConn) closePeer(code int, reason string) {
	if c.sendClose(code, reason) {
		_ = c.conn.Close()
	}
}

// sendClose marks the connection closed and sends a close frame. It
// reports false if the connection was already closed.
func (c *peerConn) sendClose(code int, reason string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.closed = true
	c.gone.Store(true)
	c.closeCode = code
	c.closeReason = reason
	if c.server {
		c.writeDeadlineLocked()
	} else {
		// The TLS session inside closes first, and once its close_notify
		// is out it leaves the write deadline in the past. The close
		// frame still has to go: the relay lets go of the room on it.
		_ = c.conn.SetWriteDeadline(time.Now().Add(closeWait))
	}
	_ = writeFrame(c.w, opClose, closePayload(code, reason), !c.server)
	if bw, ok := c.w.(*bufio.Writer); ok {
		_ = bw.Flush()
	}
	return true
}

// awaitClose reads until the other end's close frame or the end of the
// connection, for at most closeWait, and drops what comes before it.
func (c *peerConn) awaitClose() {
	_ = c.conn.SetReadDeadline(time.Now().Add(closeWait))
	for {
		f, err := readFrame(c.r, c.server)
		if err != nil || f.opcode == opClose {
			return
		}
	}
}

// awaitFrame waits for the next frame to start arriving, for as long as the
// room carries frames either way, and gives the frame idle to arrive in
// full. Without an idle limit it returns at once.
func (c *peerConn) awaitFrame() error {
	br, ok := c.r.(*bufio.Reader)
	if c.idle <= 0 || !ok {
		return nil
	}
	for {
		_ = c.conn.SetReadDeadline(time.Now().Add(c.idle))
		_, err := br.Peek(1)
		if err == nil {
			return nil
		}
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			return err
		}
		if c.quiet == nil || c.quiet(c.idle) {
			return err
		}
	}
}

// writeDeadlineLocked bounds the next write by idle, when it's set, so a
// peer that stops reading can't hold the other end's forwarding for ever.
// Callers hold c.mu.
func (c *peerConn) writeDeadlineLocked() {
	if c.idle > 0 {
		_ = c.conn.SetWriteDeadline(time.Now().Add(c.idle))
	}
}

// shutdown closes without a close frame (after an error or EOF).
func (c *peerConn) shutdown() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.gone.Store(true)
	c.mu.Unlock()
	_ = c.conn.Close()
}

// closeInfo reports the close code and reason if this peer was closed with
// a close frame, or (0, "") if it was not.
func (c *peerConn) closeInfo() (int, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeCode, c.closeReason
}

// Close sends a close frame and closes the connection. On the device's
// side it waits in between for the relay's close frame, for at most
// closeWait, as RFC 6455 section 7.1.1 has a client do. The relay lets go
// of the room once it has read the device's close frame, and a device
// that syncs again right away dials the same room: it must find the room
// free, not full. While a Read is running, Close doesn't wait: that Read
// gets the relay's answer.
func (c *peerConn) Close() error {
	if !c.sendClose(1000, "") {
		return nil
	}
	if !c.server && c.reading.TryLock() {
		c.awaitClose()
		c.reading.Unlock()
	}
	_ = c.conn.Close()
	return nil
}

// LocalAddr and the rest implement net.Conn.
func (c *peerConn) LocalAddr() net.Addr           { return c.conn.LocalAddr() }
func (c *peerConn) RemoteAddr() net.Addr          { return c.conn.RemoteAddr() }
func (c *peerConn) SetDeadline(t time.Time) error { return c.conn.SetDeadline(t) }
func (c *peerConn) SetReadDeadline(t time.Time) error {
	return c.conn.SetReadDeadline(t)
}
func (c *peerConn) SetWriteDeadline(t time.Time) error {
	return c.conn.SetWriteDeadline(t)
}
