package blob

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/atomicfile"
)

// fakeSealer is a stand-in for the vault's cipher: it hides plaintext
// behind a prefix and a reversible scramble, and it fails loudly on
// anything that isn't its own envelope. Enough like the real thing for
// the store to prove its side of the contract.
type fakeSealer struct{}

const fakeMagic = "FAKESEAL1:"

func fakeScramble(b []byte) {
	for i := range b {
		b[i] ^= 0xA5
	}
}

func (fakeSealer) SealReader(r io.Reader, dest string) (int64, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	fakeScramble(data)
	out := append([]byte(fakeMagic), data...)
	return int64(len(out)), writeAtomic(dest, out)
}

func (fakeSealer) OpenSealed(src, out string) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(raw, []byte(fakeMagic)) {
		return fmt.Errorf("not a sealed envelope")
	}
	payload := bytes.Clone(raw[len(fakeMagic):])
	fakeScramble(payload)
	return writeAtomic(out, payload)
}

func (fakeSealer) IsSealed(p string) bool {
	raw, err := os.ReadFile(p)
	return err == nil && bytes.HasPrefix(raw, []byte(fakeMagic))
}

func (f fakeSealer) Opens(p string) bool {
	return f.IsSealed(p)
}

func writeAtomic(dest string, data []byte) error {
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}

func mustNewSealed(t *testing.T) *Store {
	t.Helper()
	s, err := New(t.TempDir(), fakeSealer{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// needleScan fails if any needle appears in any file under root.
func needleScanBlob(t *testing.T, root string, needles ...string) {
	t.Helper()
	found := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		for _, n := range needles {
			if bytes.Contains(raw, []byte(n)) {
				found[n] = p
			}
		}
		return nil
	})
	if len(found) > 0 {
		for n, p := range found {
			t.Errorf("plaintext %q readable at %s", n, p)
		}
	}
}

func TestSealedBlobsHidePlaintext(t *testing.T) {
	s := mustNewSealed(t)
	data := []byte("quarterly report contents")

	hash, err := s.Put(data)
	if err != nil {
		t.Fatal(err)
	}
	if hash != atomicfile.HashBytes(data) {
		t.Fatalf("Put sealed hash: want plaintext hash, got %s", hash)
	}
	needleScanBlob(t, s.Root, "quarterly report contents")

	got, err := s.Get(hash)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("Get after sealing: got %q", got)
	}
	if !s.Has(hash) {
		t.Fatal("Has lost the sealed blob")
	}

	r, n, err := s.Open(hash)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if n != int64(len(data)) {
		t.Fatalf("Open size: want %d, got %d", len(data), n)
	}
	all, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(all, data) {
		t.Fatalf("Open content: got %q", all)
	}
}

func TestSealedPutReaderAndPutFileHidePlaintext(t *testing.T) {
	s := mustNewSealed(t)
	data := []byte("meeting notes nobody may read from disk")

	hash, n, err := s.PutReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if hash != atomicfile.HashBytes(data) || n != int64(len(data)) {
		t.Fatalf("PutReader: hash %s len %d", hash, n)
	}
	got, err := s.Get(hash)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("Get after PutReader: %q (%v)", got, err)
	}

	src := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	fhash, fn, err := s.PutFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if fhash != hash || fn != int64(len(data)) {
		t.Fatalf("PutFile: hash %s len %d", fhash, fn)
	}
	needleScanBlob(t, s.Root, "meeting notes nobody may read from disk")
}

func TestSealedBlobTamperIsCorrupt(t *testing.T) {
	s := mustNewSealed(t)
	data := []byte("tamper target")
	hash, err := s.Put(data)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.pathFor(hash)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	// Flip one payload byte, keeping the envelope shape.
	raw[len(raw)-1] ^= 0x01
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(hash); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Get tampered sealed blob: want ErrCorrupt, got %v", err)
	}
	// Get dropped it; damage it the same way again.
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	r, _, err := s.Open(hash)
	if err != nil {
		t.Fatalf("Open tampered sealed blob: %v", err)
	}
	_, readErr := io.ReadAll(r)
	_ = r.Close()
	if !errors.Is(readErr, ErrCorrupt) {
		t.Fatalf("reading tampered sealed blob: want ErrCorrupt, got %v", readErr)
	}
}

func TestPlainBlobsStillOpenWithSealer(t *testing.T) {
	root := t.TempDir()
	plain, err := New(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("stored before encryption was turned on")
	hash, err := plain.Put(data)
	if err != nil {
		t.Fatal(err)
	}

	sealed, err := New(root, fakeSealer{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := sealed.Get(hash)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("plain blob through sealing store: %q (%v)", got, err)
	}
}

func TestSealedBlobWithoutSealerIsCorrupt(t *testing.T) {
	root := t.TempDir()
	sealed, err := New(root, fakeSealer{})
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("sealed content")
	hash, err := sealed.Put(data)
	if err != nil {
		t.Fatal(err)
	}

	bare, err := New(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bare.Get(hash); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("sealed blob without a sealer: want ErrCorrupt, got %v", err)
	}
}

func TestSealAtRestRoundTrip(t *testing.T) {
	root := t.TempDir()
	s, err := New(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("blob that starts plain and ends sealed")
	hash, err := s.Put(data)
	if err != nil {
		t.Fatal(err)
	}

	s.SetSealer(fakeSealer{})
	if _, err := s.SealAtRest(); err != nil {
		t.Fatal(err)
	}
	needleScanBlob(t, root, "blob that starts plain and ends sealed")
	got, err := s.Get(hash)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("Get after SealAtRest: %q (%v)", got, err)
	}

	if _, err := s.UnsealAtRest(); err != nil {
		t.Fatal(err)
	}
	p, err := s.pathFor(hash)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "blob that starts plain and ends sealed") {
		t.Fatalf("UnsealAtRest left the blob sealed: %q", raw)
	}
	if got, err := s.Get(hash); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("Get after UnsealAtRest: %q (%v)", got, err)
	}
}

// Content that arrives over the network is staged under partial/ and
// stored by Finish. With a sealer, what Finish stores must be sealed.
func TestSealedStoreSealsFinishedPartials(t *testing.T) {
	s := mustNewSealed(t)
	secret := "a transfer's plaintext, which must not stay on disk"
	hash := atomicfile.HashBytes([]byte(secret))
	p, err := s.Resume(hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(p, secret); err != nil {
		t.Fatal(err)
	}
	if err := p.Finish(); err != nil {
		t.Fatal(err)
	}
	needleScanBlob(t, s.Root, secret)
	got, err := s.Get(hash)
	if err != nil || string(got) != secret {
		t.Fatalf("Get = %q, %v", got, err)
	}
}

// What an interrupted transfer staged is plaintext, so a sealed store
// drops it when it opens, as it drops tmp/.
func TestSealedStoreDropsStagedPlaintextWhenItOpens(t *testing.T) {
	root := t.TempDir()
	s, err := New(root, fakeSealer{})
	if err != nil {
		t.Fatal(err)
	}
	secret := "half of a transfer that stopped part way"
	p, err := s.Resume(atomicfile.HashBytes([]byte(secret + " and the rest")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(p, secret); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := New(root, fakeSealer{}); err != nil {
		t.Fatal(err)
	}
	needleScanBlob(t, root, secret)
}

// Turning sealing on drops the plaintext interrupted transfers staged.
func TestSealAtRestDropsStagedPlaintext(t *testing.T) {
	root := t.TempDir()
	s, err := New(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	secret := "staged before encryption was turned on"
	p, err := s.Resume(atomicfile.HashBytes([]byte(secret + " and the rest")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(p, secret); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	s.SetSealer(fakeSealer{})
	if _, err := s.SealAtRest(); err != nil {
		t.Fatal(err)
	}
	needleScanBlob(t, root, secret)
}

// slowSealer lets a test act while a blob is being sealed or unsealed.
type slowSealer struct {
	fakeSealer
	sealing, opening func()
}

func (s slowSealer) SealReader(r io.Reader, dest string) (int64, error) {
	if s.sealing != nil {
		s.sealing()
	}
	return s.fakeSealer.SealReader(r, dest)
}

func (s slowSealer) OpenSealed(src, out string) error {
	if s.opening != nil {
		s.opening()
	}
	return s.fakeSealer.OpenSealed(src, out)
}

// staged is a transfer that has received all of content and not stored it.
func staged(t *testing.T, s *Store, content []byte) *Partial {
	t.Helper()
	p, err := s.Resume(atomicfile.HashBytes(content))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write(content); err != nil {
		t.Fatal(err)
	}
	return p
}

// A transfer that finishes while encryption is being turned off stores
// plaintext. Sealed, it would be unreadable as soon as the key is gone.
func TestBlobStoredWhileUnsealingReadsBack(t *testing.T) {
	s := mustNewSealed(t)
	if _, err := s.Put([]byte("already here")); err != nil {
		t.Fatal(err)
	}
	late := []byte("arrived while the store was unsealed")
	p := staged(t, s, late)
	first := true
	s.SetSealer(slowSealer{opening: func() {
		if first {
			first = false
			if err := p.Finish(); err != nil {
				t.Errorf("finishing a transfer while unsealing: %v", err)
			}
		}
	}})
	if _, err := s.UnsealAtRest(); err != nil {
		t.Fatal(err)
	}
	s.SetSealer(nil)
	for _, want := range []string{"already here", string(late)} {
		got, err := s.Get(atomicfile.HashBytes([]byte(want)))
		if err != nil || string(got) != want {
			t.Errorf("after turning encryption off: %q, %v; want %q", got, err, want)
		}
	}
}

// When turning encryption off fails, the store seals new blobs again.
func TestStoreKeepsSealingWhenUnsealingFails(t *testing.T) {
	s := mustNewSealed(t)
	hash, err := s.Put([]byte("damaged"))
	if err != nil {
		t.Fatal(err)
	}
	s.SetSealer(failingSealer{})
	if _, err := s.UnsealAtRest(); err == nil {
		t.Fatal("unsealing succeeded with a blob that doesn't open")
	}
	if !s.Has(hash) {
		t.Fatal("the blob that didn't unseal is gone")
	}
	if _, err := s.Put([]byte("stored after the failure")); err != nil {
		t.Fatal(err)
	}
	needleScanBlob(t, s.Root, "stored after the failure")
}

type failingSealer struct{ fakeSealer }

func (failingSealer) OpenSealed(string, string) error { return errors.New("doesn't open") }

// Every blob is sealed once encryption is on, the one a transfer was
// placing as it was turned on included.
func TestBlobBeingStoredAsSealingStartsIsSealed(t *testing.T) {
	for range 50 {
		s := newStore(t)
		p := staged(t, s, []byte("arriving as encryption is turned on"))
		done := make(chan error)
		go func() { done <- p.Finish() }()
		s.SetSealer(fakeSealer{})
		if _, err := s.SealAtRest(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if err := s.walkObjects(func(p string) error {
			if !(fakeSealer{}).IsSealed(p) {
				return errors.New("a blob is plaintext in an encrypted store")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}
