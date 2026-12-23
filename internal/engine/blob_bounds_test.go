package engine

import (
	"errors"
	"io"
	"math"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/atomicfile"
	"github.com/BITS-Freeware/zSynk/internal/reconcile"
	"github.com/BITS-Freeware/zSynk/internal/transport"
	"github.com/BITS-Freeware/zSynk/internal/vector"
)

// An offset and a size that add up past the largest int64 wrap around to
// a negative number, which is under any limit. The receiver must refuse
// such a blob from its message alone, before it reads any of the body: a
// peer that sends the message and then nothing would otherwise hold the
// connection while the receiver waits for bytes no index allows.
func TestRecvBlobsRefusesOffsetsThatOverflow(t *testing.T) {
	n := openNode(t, "A")
	content := []byte("ten bytes!")
	h := atomicfile.HashBytes(content)
	remote := reconcile.NewIndex("notes", "PEER")
	remote.Entries["a.md"] = reconcile.Entry{Path: "a.md", Kind: reconcile.KindFile, Hash: h, Size: int64(len(content)), Vector: vector.Vector{"PEER": 1}}

	for _, c := range []struct{ off, size int64 }{
		{math.MaxInt64, math.MaxInt64},
		{5, math.MaxInt64},
		{math.MaxInt64, 1},
		{int64(len(content)) + 1, 0},
	} {
		client, server := net.Pipe()
		go func() {
			// Send the message and hold the connection open without a body.
			_ = transport.WriteMsg(client, transport.Msg{Kind: transport.KindBlob, Hash: h, Size: c.size, Offset: c.off})
		}()
		done := make(chan error, 1)
		go func() { done <- n.recvBlobs(server, wantFor(h), remote) }()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "allows") {
				t.Errorf("a blob of %d bytes from %d in, for a %d-byte entry: %v", c.size, c.off, len(content), err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("a blob of %d bytes from %d in held the receiver waiting for its body", c.size, c.off)
		}
		_ = client.Close()
		_ = server.Close()
	}
	if n.Store.Has(h) {
		t.Fatal("a blob whose offset and size overflowed was stored")
	}
}

// When the receiver can't tell how much disk is free, it receives
// nothing: a blob that might fill the disk is refused, not stored.
func TestRecvBlobsRefusesWhenItCantMeasureTheDisk(t *testing.T) {
	n := openNode(t, "A")
	content := []byte("fits in any disk")
	h := atomicfile.HashBytes(content)
	remote := reconcile.NewIndex("notes", "PEER")
	remote.Entries["a.md"] = reconcile.Entry{Path: "a.md", Kind: reconcile.KindFile, Hash: h, Size: int64(len(content)), Vector: vector.Vector{"PEER": 1}}

	measure := diskAvailable
	t.Cleanup(func() { diskAvailable = measure })
	unreadable := errors.New("statfs: input/output error")
	diskAvailable = func(string) (uint64, error) { return 0, unreadable }

	err := recvFrom(n, wantFor(h), remote, func(w io.Writer) error { return writeBlob(w, h, content) })
	if !errors.Is(err, unreadable) {
		t.Errorf("receiving with an unreadable disk: %v; want the disk's error", err)
	}
	if n.Store.Has(h) {
		t.Fatal("a blob was stored though the free space couldn't be read")
	}
}
