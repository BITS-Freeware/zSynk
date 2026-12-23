package relay_test

import (
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/BITS-Freeware/zSynk/relay"
)

// startLimited runs a relay with its limits set, through the same
// http.Server the binary uses.
func startLimited(t *testing.T, srv *relay.Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	hs := srv.HTTPServer()
	go hs.Serve(ln)
	t.Cleanup(func() { _ = hs.Close() })
	return ln.Addr().String()
}

// Finding R4: synk-relay had no cap on rooms, so anyone who could reach it
// could open rooms until it ran out of memory or file descriptors.
func TestARelayRefusesRoomsPastItsCap(t *testing.T) {
	srv := relay.NewServer()
	srv.MaxRooms = 1
	addr := startLimited(t, srv)
	a, err := relay.Dial("ws://"+addr, "", "s", "alice", "bob", "notes", 5*time.Second)
	if err != nil {
		t.Fatalf("dial the first room: %v", err)
	}
	defer a.Close()
	if code := upgradeStatus(t, addr, relay.RoomName("s", "alice", "bob", "other")); code != http.StatusServiceUnavailable {
		t.Fatalf("a second room: status %d, want 503", code)
	}
	// The second peer of a room that exists still gets in.
	b, err := relay.Dial("ws://"+addr, "", "s", "alice", "bob", "notes", 5*time.Second)
	if err != nil {
		t.Fatalf("the first room's second peer: %v", err)
	}
	defer b.Close()
}

// Finding R4: a connection that never finishes its request headers was
// held for ever.
func TestARelayDropsSlowRequests(t *testing.T) {
	srv := relay.NewServer()
	srv.HeaderTimeout = 200 * time.Millisecond
	addr := startLimited(t, srv)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET /v1/rooms/")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadAll(conn); err != nil {
		t.Fatalf("the relay held a request with unfinished headers: %v", err)
	}
}

// Finding R4: a spliced room whose peers stop sending was held for ever.
func TestARelayClosesIdleRooms(t *testing.T) {
	srv := relay.NewServer()
	srv.Idle = 300 * time.Millisecond
	addr := startLimited(t, srv)
	a, err := relay.Dial("ws://"+addr, "", "s", "alice", "bob", "notes", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := relay.Dial("ws://"+addr, "", "s", "alice", "bob", "notes", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := a.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	_ = b.SetReadDeadline(time.Now().Add(5 * time.Second))
	if got := readN(t, b, 2); string(got) != "hi" {
		t.Fatalf("b got %q", got)
	}
	buf := make([]byte, 1)
	start := time.Now()
	if _, err := b.Read(buf); err == nil {
		t.Fatal("an idle room stayed open")
	}
	if waited := time.Since(start); waited > 4*time.Second {
		t.Fatalf("the idle room closed after %v", waited)
	}
}

// A sync streams blobs one way while the receiving peer sends nothing, so
// the idle limit counts the room, not each peer.
func TestAOneWayStreamOutlastsTheIdleLimit(t *testing.T) {
	srv := relay.NewServer()
	srv.Idle = 300 * time.Millisecond
	addr := startLimited(t, srv)
	a, err := relay.Dial("ws://"+addr, "", "s", "alice", "bob", "notes", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := relay.Dial("ws://"+addr, "", "s", "alice", "bob", "notes", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	_ = a.SetDeadline(time.Now().Add(10 * time.Second))
	_ = b.SetDeadline(time.Now().Add(10 * time.Second))
	for i := 0; i < 12; i++ {
		if _, err := a.Write([]byte{byte(i)}); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		if got := readN(t, b, 1); got[0] != byte(i) {
			t.Fatalf("b got %d, want %d", got[0], i)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
