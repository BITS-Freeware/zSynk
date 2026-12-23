package relay

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// Both directions of a splice tear the room down when a session ends. The
// second teardown used to return with the room's lock held, so the next
// device to join that room name blocked while holding the server's lock,
// and the relay stopped answering anyone.
func TestClosingARoomTwiceReleasesItsLock(t *testing.T) {
	srv := NewServer()
	rm := newRoom(srv, strings.Repeat("a", 64))
	srv.rooms[rm.name] = rm
	rm.close(1000, "session complete")
	rm.close(1000, "session complete")
	got := make(chan int, 1)
	go func() { got <- rm.claim() }()
	select {
	case slot := <-got:
		if slot != -1 {
			t.Fatalf("a closed room gave out slot %d", slot)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the room's lock is still held after it was closed twice")
	}
}

// The accept key is RFC 6455's: section 1.3's sample key and answer. A
// mistyped constant let the Go relay and client agree with each other and
// with no other WebSocket implementation, the Worker relay included.
func TestWebSocketAcceptMatchesRFC6455(t *testing.T) {
	if got, want := wsAccept("dGhlIHNhbXBsZSBub25jZQ=="), "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="; got != want {
		t.Fatalf("wsAccept = %q; want %q", got, want)
	}
}

// pipeDevice is a device's end of a connection to a stand-in relay, whose
// end it returns too.
func pipeDevice(t *testing.T) (*peerConn, net.Conn) {
	t.Helper()
	near, far := net.Pipe()
	t.Cleanup(func() { _ = near.Close(); _ = far.Close() })
	return &peerConn{conn: near, r: bufio.NewReader(near), w: near}, far
}

// A device's Close waits for the relay's close frame. The relay lets go of
// the room when it reads the device's, and a device that syncs again at
// once dials the same room: it found the room still full when Close
// returned as soon as its close frame was out.
func TestDeviceCloseWaitsForTheRelaysAnswer(t *testing.T) {
	c, relaySide := pipeDevice(t)
	answered := make(chan struct{})
	go func() {
		f, err := readFrame(relaySide, true)
		if err != nil || f.opcode != opClose {
			return
		}
		time.Sleep(100 * time.Millisecond)
		close(answered)
		_ = writeFrame(relaySide, opClose, f.payload, false)
	}()
	_ = c.Close()
	select {
	case <-answered:
	default:
		t.Fatal("Close returned before the relay answered its close frame")
	}
}

// The close frame goes out even when the write deadline has passed, as the
// TLS session inside leaves it once its close_notify is out. Without it the
// relay never heard the device leave, and Close waited out closeWait.
func TestDeviceCloseSendsItsFramePastAWriteDeadline(t *testing.T) {
	c, relaySide := pipeDevice(t)
	heard := make(chan bool, 1)
	go func() {
		f, err := readFrame(relaySide, true)
		heard <- err == nil && f.opcode == opClose
		if err == nil {
			_ = writeFrame(relaySide, opClose, f.payload, false)
		}
	}()
	_ = c.SetWriteDeadline(time.Now())
	start := time.Now()
	_ = c.Close()
	if took := time.Since(start); took >= closeWait {
		t.Fatalf("Close took %v: the relay never got its close frame", took)
	}
	select {
	case ok := <-heard:
		if !ok {
			t.Fatal("the relay got something other than a close frame")
		}
	case <-time.After(time.Second):
		t.Fatal("the relay never got the close frame")
	}
}

// A relay that never answers holds a device's Close for closeWait, no more.
func TestDeviceCloseGivesUpOnASilentRelay(t *testing.T) {
	c, relaySide := pipeDevice(t)
	go func() { _, _ = readFrame(relaySide, true) }()
	start := time.Now()
	_ = c.Close()
	if took := time.Since(start); took < closeWait || took > closeWait+time.Second {
		t.Fatalf("Close took %v with a relay that never answered; want about %v", took, closeWait)
	}
}

// Close during a Read doesn't wait for the relay's answer: that Read gets
// it, and a second reader on the connection would race the first.
func TestDeviceCloseDuringARead(t *testing.T) {
	c, relaySide := pipeDevice(t)
	go func() {
		for {
			if _, err := readFrame(relaySide, true); err != nil {
				return
			}
		}
	}()
	readErr := make(chan error, 1)
	go func() {
		_, err := c.Read(make([]byte, 1))
		readErr <- err
	}()
	for c.reading.TryLock() {
		c.reading.Unlock()
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	_ = c.Close()
	if took := time.Since(start); took >= closeWait {
		t.Fatalf("Close waited %v for the relay while a Read was running", took)
	}
	select {
	case err := <-readErr:
		if err == nil {
			t.Fatal("the Read went on after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the Read didn't end with Close")
	}
}

// A room in which a device has left is over, even before its teardown has
// run, so the next session through its name gets a room of its own; a
// room whose two devices are both still there stays full.
func TestARoomIsOverOnceADeviceLeaves(t *testing.T) {
	rm := newRoom(NewServer(), strings.Repeat("b", 64))
	t.Cleanup(func() { rm.close(1000, "") })
	for i := range rm.slots {
		near, far := net.Pipe()
		t.Cleanup(func() { _ = near.Close(); _ = far.Close() })
		go func() { _, _ = io.Copy(io.Discard, far) }()
		rm.slots[i] = &peerConn{conn: near, r: bufio.NewReader(near), w: near, server: true}
	}
	if rm.ending() {
		t.Fatal("a room with both devices in it counts as over")
	}
	rm.slots[0].closePeer(1000, "")
	if !rm.ending() {
		t.Fatal("a room that a device has left still counts as in use")
	}
}

// The memory a frame takes grows with what arrives of it. The reader used
// to take the whole length a frame's header claimed at once, so a client
// could have the relay hold over 1 MiB with ten bytes.
func TestAFrameTakesNoMemoryItsSenderOnlyClaims(t *testing.T) {
	const conns = 200
	head := []byte{0x82, 0x80 | 127, 0, 0, 0, 0, 0, 0x10, 0, 0, 1, 2, 3, 4} // 1 MiB, masked
	var ends []net.Conn
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for range conns {
		near, far := net.Pipe()
		ends = append(ends, near, far)
		go func() { _, _ = readFrame(near, true) }()
		if _, err := far.Write(head); err != nil {
			t.Fatal(err)
		}
	}
	runtime.ReadMemStats(&after)
	for _, c := range ends {
		_ = c.Close()
	}
	if got := after.HeapAlloc - before.HeapAlloc; after.HeapAlloc > before.HeapAlloc && got > conns*(payloadStep*2) {
		t.Fatalf("%d frames that never arrived take %d bytes", conns, got)
	}
}

// What arrives is what's returned, however it's split up and whatever its
// length.
func TestReadPayload(t *testing.T) {
	for _, n := range []int{0, 1, payloadStep - 1, payloadStep, payloadStep + 1, 5*payloadStep + 7, MaxMessageBytes} {
		want := make([]byte, n)
		for i := range want {
			want[i] = byte(i * 7)
		}
		got, err := readPayload(iotest.HalfReader(bytes.NewReader(append(slices.Clone(want), "next"...))), n)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("a payload of %d bytes: read %d, %v", n, len(got), err)
		}
		if n > 0 {
			if _, err := readPayload(bytes.NewReader(want[:n-1]), n); err == nil {
				t.Fatalf("a payload of %d bytes that's one short was taken", n)
			}
		}
	}
}

// A relay's answer to an upgrade is bounded. The device used to read as
// much of it as the relay sent, all into memory.
func TestTheRelaysAnswerIsBounded(t *testing.T) {
	endless := io.MultiReader(strings.NewReader("HTTP/1.1 101 Switching Protocols\r\nX: "), neverEnding('a'))
	if _, err := httpReadResponse(bufio.NewReader(endless)); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("a header without an end: %v", err)
	}
	lines := io.MultiReader(strings.NewReader("HTTP/1.1 101 Switching Protocols\r\n"), repeating("X: y\r\n"))
	if _, err := httpReadResponse(bufio.NewReader(lines)); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("headers without an end: %v", err)
	}
	// A long header a proxy adds is fine.
	long := "HTTP/1.1 101 Switching Protocols\r\nX-Long: " + strings.Repeat("a", 20_000) + "\r\nSec-WebSocket-Accept: yes\r\n\r\nrest"
	br := bufio.NewReader(strings.NewReader(long))
	resp, err := httpReadResponse(br)
	if err != nil || resp.status != 101 || resp.header.Get("Sec-WebSocket-Accept") != "yes" {
		t.Fatalf("a real answer: %+v, %v", resp, err)
	}
	if rest, _ := io.ReadAll(br); string(rest) != "rest" {
		t.Fatalf("what follows the answer: %q", rest)
	}
}

type neverEnding byte

func (b neverEnding) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(b)
	}
	return len(p), nil
}

type repeating string

func (s repeating) Read(p []byte) (int, error) {
	return copy(p, strings.Repeat(string(s), len(p)/len(s)+1)[:max(len(p)/len(s), 1)*len(s)]), nil
}
