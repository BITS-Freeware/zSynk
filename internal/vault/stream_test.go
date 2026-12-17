package vault

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// allocated is how many bytes f allocates on the heap.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Sealing and unsealing a version in place streams it: a file of many
// chunks never sits whole in memory, so a multi-gigabyte package can be
// sealed on a phone (the 2026-12-17 audit's E6).
func TestSealingInPlaceStreams(t *testing.T) {
	key := make([]byte, keyBytes)
	_, _ = rand.Read(key)
	const size = 24 * chunkBytes
	plain := make([]byte, size)
	_, _ = rand.Read(plain)
	p := filepath.Join(t.TempDir(), "content")
	must(t, os.WriteFile(p, plain, 0o600))

	var err error
	if n := allocated(func() { err = sealPath(key, p) }); n > 8*chunkBytes {
		t.Errorf("sealing a %d MiB file allocated %d MiB", size>>20, n>>20)
	}
	must(t, err)
	if !isSealedPath(p) {
		t.Fatal("the file wasn't sealed")
	}
	if n, ok := sealedPlainLength(p); !ok || n != size {
		t.Fatalf("the sealed file says it holds %d bytes", n)
	}
	if n := allocated(func() { err = unsealFile(key, p) }); n > 8*chunkBytes {
		t.Errorf("unsealing a %d MiB file allocated %d MiB", size>>20, n>>20)
	}
	must(t, err)
	got, err := os.ReadFile(p)
	must(t, err)
	if !bytes.Equal(got, plain) {
		t.Fatal("unsealing didn't give back the plaintext")
	}
	if ents, _ := os.ReadDir(filepath.Dir(p)); len(ents) != 1 {
		t.Fatalf("sealing left %d files beside the content", len(ents)-1)
	}
}

// Files a crash left while they were being sealed are neither sealed nor
// handed to a reader as part of a package.
func TestSealingSkipsAndClearsItsOwnLeftovers(t *testing.T) {
	key := make([]byte, keyBytes)
	_, _ = rand.Read(key)
	pkg := filepath.Join(t.TempDir(), "content")
	write(t, filepath.Join(pkg, "Index.xml"), "index")
	write(t, filepath.Join(pkg, ".synk-tmp-123"), "half sealed")
	must(t, sealAll(pkg, key))
	if _, err := os.Stat(filepath.Join(pkg, ".synk-tmp-123")); !os.IsNotExist(err) {
		t.Fatalf("sealing kept a leftover: %v", err)
	}
	write(t, filepath.Join(pkg, ".synk-tmp-456"), "half sealed")
	out := filepath.Join(t.TempDir(), "plain")
	must(t, decryptContent(key, pkg, out))
	ents, err := os.ReadDir(out)
	must(t, err)
	if len(ents) != 1 || ents[0].Name() != "Index.xml" {
		t.Fatalf("a reader got %v", ents)
	}
}
