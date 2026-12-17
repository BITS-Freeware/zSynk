package relay

import (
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
