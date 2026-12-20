package relay_test

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/BITS-Freeware/zSynk/relay"
)

// WorkerRelayEnv names a running Worker relay for TestWorkerRelayKeepsTheContract,
// such as ws://127.0.0.1:8787 from `npx wrangler dev` in relay/worker. CI
// runs it; without it, the test can't reach a Worker.
const WorkerRelayEnv = "SYNK_TEST_WORKER_RELAY"

// The Go relay and the Worker are two relays for one client. Each must keep
// what the client relies on, and the same checks run against both.
func TestGoRelayKeepsTheContract(t *testing.T) {
	relayContract(t, "ws://"+startServer(t, 2*time.Second))
}

func TestWorkerRelayKeepsTheContract(t *testing.T) {
	url := os.Getenv(WorkerRelayEnv)
	if url == "" {
		t.Skipf("%s isn't set to a running Worker relay", WorkerRelayEnv)
	}
	relayContract(t, url)
}

func relayContract(t *testing.T, url string) {
	secret := func() string {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		return hex.EncodeToString(b)
	}
	dial := func(t *testing.T, s string) io.ReadWriteCloser {
		t.Helper()
		c, err := relay.Dial(url, "", s, "alice", "bob", "notes", 5*time.Second)
		if err != nil {
			t.Fatalf("dial %s: %v", url, err)
		}
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		t.Cleanup(func() { c.Close() })
		return c
	}
	exchange := func(t *testing.T, from, to io.ReadWriter, msg string) {
		t.Helper()
		if _, err := from.Write([]byte(msg)); err != nil {
			t.Fatalf("write: %v", err)
		}
		got := make([]byte, len(msg))
		if _, err := io.ReadFull(to, got); err != nil || string(got) != msg {
			t.Fatalf("read %q, %v; want %q", got, err, msg)
		}
	}

	t.Run("both ways", func(t *testing.T) {
		s := secret()
		a, b := dial(t, s), dial(t, s)
		exchange(t, a, b, "hello")
		exchange(t, b, a, "world")
	})

	// The dialing device sends its TLS hello as soon as it has joined, often
	// before the other device has.
	t.Run("what the first device sends before the second joins", func(t *testing.T) {
		s := secret()
		a := dial(t, s)
		if _, err := a.Write([]byte("early")); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Write([]byte(" and more")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(500 * time.Millisecond)
		b := dial(t, s)
		got := make([]byte, len("early and more"))
		if _, err := io.ReadFull(b, got); err != nil || string(got) != "early and more" {
			t.Fatalf("read %q, %v; want what was sent before joining", got, err)
		}
		exchange(t, b, a, "reply")
		exchange(t, a, b, "after")
	})

	// A device that syncs again right after a session dials the same room
	// at once, without reading until the relay hangs up. The room must be
	// free by the time each end's Close returns.
	t.Run("the room used again at once", func(t *testing.T) {
		s := secret()
		start := time.Now()
		for i := range 100 {
			a, b := dial(t, s), dial(t, s)
			exchange(t, a, b, "hello")
			exchange(t, b, a, "world")
			first, second := a, b
			if i%2 == 1 {
				first, second = b, a
			}
			// A device closes the TLS session inside first, which leaves
			// the connection's write deadline in the past.
			if conn, ok := first.(net.Conn); ok && i%4 < 2 {
				_ = conn.SetWriteDeadline(time.Now())
			}
			first.Close()
			second.Close()
		}
		// Each Close waits for the relay's answer to its close frame, which
		// comes at once; a second each would mean the relay never heard.
		if took := time.Since(start); took > 10*time.Second {
			t.Fatalf("a hundred sessions took %v", took)
		}
	})

	t.Run("the room used again", func(t *testing.T) {
		s := secret()
		for i := range 3 {
			a, b := dial(t, s), dial(t, s)
			exchange(t, a, b, "hello")
			a.Close()
			buf := make([]byte, 1)
			if _, err := b.Read(buf); err == nil {
				t.Fatalf("session %d: read after the other end closed", i)
			}
			b.Close()
		}
	})
}
