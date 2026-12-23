package relay

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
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
