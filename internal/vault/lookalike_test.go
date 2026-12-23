package vault

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

// Finding E12: a plain file whose first bytes match the envelope's magic
// was taken for sealed, so turning encryption on left it plain, and
// reading it then failed: its "envelope" doesn't open.
func TestAPlainFileThatLooksSealedIsSealedToo(t *testing.T) {
	key := make([]byte, keyBytes)
	_, _ = rand.Read(key)
	lookalike := envelopeMagic + "this is a note, not an envelope, and it is long enough to have a header"
	dir := filepath.Join(t.TempDir(), "content")
	write(t, filepath.Join(dir, "note.md"), lookalike)
	must(t, sealAll(dir, key))
	out := filepath.Join(t.TempDir(), "plain")
	must(t, decryptContent(key, dir, out))
	got, err := os.ReadFile(filepath.Join(out, "note.md"))
	must(t, err)
	if string(got) != lookalike {
		t.Fatalf("read back %q", got)
	}
	must(t, unsealAll(dir, key))
	got, err = os.ReadFile(filepath.Join(dir, "note.md"))
	must(t, err)
	if string(got) != lookalike {
		t.Fatalf("after turning encryption off, %q", got)
	}
}

// The blob store asks the same question when it seals content at rest.
func TestTheBlobSealerOnlyCountsEnvelopesItOpens(t *testing.T) {
	key := make([]byte, keyBytes)
	_, _ = rand.Read(key)
	s := NewCipher(key)
	p := filepath.Join(t.TempDir(), "blob")
	write(t, p, envelopeMagic+"plain bytes that only look sealed, long enough for a header")
	if s.Opens(p) {
		t.Fatal("a plain file that starts with the magic counts as sealed")
	}
	sealed := filepath.Join(t.TempDir(), "sealed")
	f, err := os.Open(p)
	must(t, err)
	defer f.Close()
	_, err = s.SealReader(f, sealed)
	must(t, err)
	if !s.Opens(sealed) {
		t.Fatal("a sealed file doesn't count as sealed")
	}
	other := make([]byte, keyBytes)
	_, _ = rand.Read(other)
	if NewCipher(other).Opens(sealed) {
		t.Fatal("another key's envelope counts as sealed")
	}
}
