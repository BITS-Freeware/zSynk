package blob

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	gohash "hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/atomicfile"
)

var ErrNotFound = errors.New("blob: not found")
var ErrCorrupt = errors.New("blob: content does not match hash")
var ErrInvalidHash = errors.New("blob: hash must be 64 lowercase hex characters")

// Store is a content-addressed object store. Objects are immutable.
type Store struct {
	Root string

	// mu keeps a blob's form on disk and the sealer that reads it in step.
	// Whoever opens or places a blob holds it for reading; switching the
	// sealer and swapping a blob for its other form hold it for writing.
	mu sync.RWMutex
	// seal seals blobs at rest; nil keeps plaintext.
	seal Sealer
	// unsealing is true from the moment encryption at rest is being turned
	// off: new blobs are plaintext, and seal still opens the others.
	unsealing bool
}

// sealer is what seals a new blob, or nil for plaintext. Callers hold s.mu.
func (s *Store) sealer() Sealer {
	if s.unsealing {
		return nil
	}
	return s.seal
}

// Sealer seals blob content at rest. The store verifies the plaintext
// hash on the way out either way. Implementations must treat the bytes
// between seal and open as confidential; the hash stays the plaintext
// hash, so content stays addressable.
type Sealer interface {
	// SealReader writes r's plaintext to dest as a sealed envelope.
	SealReader(r io.Reader, dest string) (int64, error)
	// OpenSealed lays dest's plaintext out at out.
	OpenSealed(dest, out string) error
	// IsSealed says whether dest holds a sealed envelope.
	IsSealed(dest string) bool
	// Opens says whether dest is an envelope this Sealer opens. Plain
	// content can look like an envelope, so sealing at rest asks this.
	Opens(dest string) bool
}

// New opens the store at root. Content still on its way into the store
// when a process last stopped is discarded, so only one Store may use a
// root at a time. What interrupted transfers staged under partial/ is
// kept, for the next transfer to continue, unless the store is sealed:
// staged content is plaintext, so a sealed store drops it, as it drops
// tmp/. A non-nil sealer seals every blob it writes; blobs already on
// disk are opened either way.
func New(root string, sealer Sealer) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(root, "objects"), 0o700); err != nil {
		return nil, err
	}
	s := &Store{Root: root, seal: sealer}
	if err := os.RemoveAll(s.tmpDir()); err != nil {
		return nil, err
	}
	if sealer != nil {
		if err := os.RemoveAll(s.partialDir()); err != nil {
			return nil, err
		}
	}
	if err := os.Mkdir(s.tmpDir(), 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.partialDir(), 0o700); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) tmpDir() string { return filepath.Join(s.Root, "tmp") }

func (s *Store) pathFor(hash string) (string, error) {
	if err := ValidateHash(hash); err != nil {
		return "", err
	}
	return filepath.Join(s.Root, "objects", hash[:2], hash[2:4], hash), nil
}

// ValidateHash accepts only the exact form HashBytes produces. Hashes arrive
// from peers and become file names, so nothing is trimmed or case-folded.
func ValidateHash(hash string) error {
	if len(hash) != 64 {
		return ErrInvalidHash
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return ErrInvalidHash
		}
	}
	return nil
}

func (s *Store) Has(hash string) bool {
	p, err := s.pathFor(hash)
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

func (s *Store) Put(data []byte) (string, error) {
	hash := atomicfile.HashBytes(data)
	p, err := s.pathFor(hash)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(p); err == nil {
		return hash, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	seal := s.sealer()
	if seal == nil {
		if err := atomicfile.WriteFile(p, data, 0o600); err != nil {
			return "", err
		}
		return hash, nil
	}
	tmp, err := os.CreateTemp(s.tmpDir(), "put-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := seal.SealReader(bytes.NewReader(data), tmp.Name()); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := s.sealFile(hash, tmp.Name()); err != nil {
		return "", err
	}
	return hash, nil
}

// sealFile moves a freshly written tmp file into place under hash. It
// exists so Put and PutReader share the rename and directory bookkeeping.
func (s *Store) sealFile(hash, tmp string) error {
	p, err := s.pathFor(hash)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		return err
	}
	syncDir(filepath.Dir(p))
	return nil
}

// Get returns a blob's content. A blob found to be corrupt is dropped, as
// Open drops it.
func (s *Store) Get(hash string) ([]byte, error) {
	r, n, err := s.Open(hash)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b := bytes.NewBuffer(make([]byte, 0, n+bytes.MinRead))
	if _, err := b.ReadFrom(r); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Open streams a blob. The reader fails with ErrCorrupt at EOF if the
// content on disk doesn't match the hash. A sealed blob is decrypted to
// a temporary file first and verified as plaintext.
//
// A blob found to be corrupt is dropped from the store. While it's there,
// Has says the content is here, so no sync would ask for it again and no
// scan would store it again, and nothing that needs it could go on.
func (s *Store) Open(hash string) (io.ReadCloser, int64, error) {
	p, err := s.pathFor(hash)
	if err != nil {
		return nil, 0, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	stored, err := os.Open(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, 0, ErrNotFound
		}
		return nil, 0, err
	}
	was, err := stored.Stat()
	if err != nil {
		_ = stored.Close()
		return nil, 0, err
	}
	o := &openBlob{f: stored, drop: func() { s.drop(p, was) }}
	if s.seal != nil && s.seal.IsSealed(p) {
		_ = stored.Close()
		if o.f, err = s.openSealed(p); err != nil {
			if errors.Is(err, ErrCorrupt) {
				o.drop()
			}
			return nil, 0, err
		}
		o.tmp = o.f.Name()
	}
	st, err := o.f.Stat()
	if err != nil {
		_ = o.Close()
		return nil, 0, err
	}
	o.r = Verify(o.f, hash, st.Size())
	return o, st.Size(), nil
}

// openSealed decrypts the sealed blob at p to a temporary file, and opens
// that. Callers hold s.mu.
func (s *Store) openSealed(p string) (*os.File, error) {
	tmp, err := os.CreateTemp(s.tmpDir(), "open-*")
	if err != nil {
		return nil, err
	}
	name := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return nil, err
	}
	if err := s.seal.OpenSealed(p, name); err != nil {
		_ = os.Remove(name)
		// A full disk or a failing one says nothing about the blob.
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			return nil, fmt.Errorf("blob: opening sealed blob: %w", err)
		}
		return nil, fmt.Errorf("%w: opening sealed blob: %v", ErrCorrupt, err)
	}
	f, err := os.Open(name)
	if err != nil {
		_ = os.Remove(name)
		return nil, err
	}
	return f, nil
}

// drop removes the corrupt blob at p, unless it's been replaced since it
// was opened as was.
func (s *Store) drop(p string, was fs.FileInfo) {
	if now, err := os.Stat(p); err == nil && os.SameFile(now, was) {
		_ = os.Remove(p)
	}
}

// openBlob reads one blob's plaintext and checks it against the hash.
type openBlob struct {
	r io.Reader
	f *os.File
	// tmp is the decrypted copy of a sealed blob, removed on Close so
	// plaintext never lingers on disk.
	tmp string
	// drop removes the blob from the store once it's found corrupt.
	drop func()
}

func (o *openBlob) Read(p []byte) (int, error) {
	n, err := o.r.Read(p)
	if errors.Is(err, ErrCorrupt) {
		o.drop()
	}
	return n, err
}

func (o *openBlob) Close() error {
	err := o.f.Close()
	if o.tmp != "" {
		_ = os.Remove(o.tmp)
	}
	return err
}

// Verify passes reads through from r. At EOF it returns ErrCorrupt instead
// unless exactly size bytes hashing to hash were read.
func Verify(r io.Reader, hash string, size int64) io.Reader {
	return &verifier{r: r, h: sha256.New(), want: hash, size: size}
}

type verifier struct {
	r    io.Reader
	h    gohash.Hash
	want string
	size int64
	n    int64
}

func (v *verifier) Read(p []byte) (int, error) {
	n, err := v.r.Read(p)
	v.h.Write(p[:n])
	v.n += int64(n)
	if v.n > v.size {
		return n, fmt.Errorf("%w: more than %d bytes", ErrCorrupt, v.size)
	}
	if err == io.EOF {
		if got := hex.EncodeToString(v.h.Sum(nil)); v.n != v.size || got != v.want {
			return n, fmt.Errorf("%w: expected %s (%d bytes), got %s (%d bytes)", ErrCorrupt, v.want, v.size, got, v.n)
		}
	}
	return n, err
}

// PutReader stores what r holds and returns its hash and length. The
// content goes to a temporary file as it's read, so it never has to fit
// in memory. If r fails, nothing is stored.
func (s *Store) PutReader(r io.Reader) (string, int64, error) {
	tmp, err := os.CreateTemp(s.tmpDir(), "put-*")
	if err != nil {
		return "", 0, err
	}
	stored := false
	defer func() {
		if !stored {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), r)
	if err != nil {
		return "", 0, err
	}
	hash := hex.EncodeToString(h.Sum(nil))
	p, err := s.pathFor(hash)
	if err != nil {
		return "", 0, err
	}
	if _, err := os.Stat(p); err == nil {
		return hash, n, nil
	}
	if err := tmp.Sync(); err != nil {
		return "", 0, err
	}
	if err := tmp.Close(); err != nil {
		return "", 0, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	// With a sealer the plaintext tmp becomes a sealed envelope in a
	// second tmp file; the plaintext copy never leaves tmp/.
	if seal := s.sealer(); seal != nil {
		sealed, err := os.CreateTemp(s.tmpDir(), "put-*")
		if err != nil {
			return "", 0, err
		}
		in, err := os.Open(tmp.Name())
		if err != nil {
			sealed.Close()
			os.Remove(sealed.Name())
			return "", 0, err
		}
		_, err = seal.SealReader(in, sealed.Name())
		closeErr := in.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = sealed.Close()
		}
		if err != nil {
			os.Remove(sealed.Name())
			return "", 0, err
		}
		os.Remove(tmp.Name())
		if err := s.sealFile(hash, sealed.Name()); err != nil {
			os.Remove(sealed.Name())
			return "", 0, err
		}
		stored = true
		return hash, n, nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return "", 0, err
	}
	stored = true
	syncDir(filepath.Dir(p))
	return hash, n, nil
}

// PutFile stores the file at path and returns its hash and length. A file
// whose content is already stored is only read, not copied.
func (s *Store) PutFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h, n, err := atomicfile.HashReader(f)
	if err != nil || s.Has(h) {
		return h, n, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	return s.PutReader(f)
}

// DiscardPartial throws away what a transfer staged for hash, unless
// another transfer is still appending to it.
func (s *Store) DiscardPartial(hash string) error {
	p, err := s.partialPath(hash)
	if err != nil {
		return err
	}
	if f, err := os.OpenFile(p, os.O_RDWR, 0o600); err == nil {
		locked := lockExclusive(f) == nil
		_ = unlockExclusive(f)
		_ = f.Close()
		if !locked {
			return nil // a transfer is still working on it
		}
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Sweep removes the blobs keep rejects, and what interrupted writes left
// beside them, if they were written before cutoff. It also removes
// staged partials old enough that no transfer is still working on. It
// returns how many files it removed and their size.
func (s *Store) Sweep(keep func(hash string) bool, cutoff time.Time) (removed int, freed int64, err error) {
	err = filepath.WalkDir(filepath.Join(s.Root, "objects"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		switch name := d.Name(); {
		case ValidateHash(name) == nil:
			if keep(name) {
				return nil
			}
		case !strings.HasPrefix(name, atomicfile.TempPrefix):
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			return nil
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		removed++
		freed += info.Size()
		return nil
	})
	if err != nil {
		return removed, freed, err
	}
	premoved, pfreed, perr := s.sweepPartials(cutoff)
	return removed + premoved, freed + pfreed, perr
}

// Remove deletes a blob, if it's stored.
func (s *Store) Remove(hash string) error {
	p, err := s.pathFor(hash)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// SetSealer switches the store's at-rest sealing. It is for the engine's
// enable and disable paths, which seal or unseal every blob in the same
// breath. It waits for the blobs being placed, so every blob placed under
// the old sealing is there for SealAtRest to find.
func (s *Store) SetSealer(se Sealer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seal, s.unsealing = se, false
}

// KeepSealing goes back to sealing new blobs after an UnsealAtRest, when
// the rest of turning encryption off failed. What is plaintext by then is
// sealed by the next SealAtRest.
func (s *Store) KeepSealing() { s.setUnsealing(false) }

func (s *Store) setUnsealing(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unsealing = on
}

// swapIn replaces the blob at p with tmp, its other form. No reader is
// between asking which form it has and opening it.
func (s *Store) swapIn(tmp, p string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return os.Rename(tmp, p)
}

// SealAtRest seals every stored blob that is still plaintext, and drops
// the plaintext that interrupted transfers staged. It returns the number
// of blobs it sealed. Interrupting it at any point is safe: each blob is
// replaced atomically and an unsealed remainder is picked up by the next
// call.
func (s *Store) SealAtRest() (int, error) {
	if s.seal == nil {
		return 0, errors.New("blob: SealAtRest with no sealer set")
	}
	// A transfer still appending keeps its staged content; Finish seals
	// what it stores.
	if _, _, err := s.sweepPartials(time.Now().Add(time.Hour)); err != nil {
		return 0, err
	}
	sealed := 0
	err := s.walkObjects(func(p string) error {
		if s.seal.Opens(p) {
			return nil
		}
		tmp, err := os.CreateTemp(s.tmpDir(), "seal-*")
		if err != nil {
			return err
		}
		clean := func() {
			tmp.Close()
			os.Remove(tmp.Name())
		}
		in, err := os.Open(p)
		if err != nil {
			clean()
			return err
		}
		_, err = s.seal.SealReader(in, tmp.Name())
		closeErr := in.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = tmp.Close()
		}
		if err != nil {
			clean()
			return err
		}
		if err := s.swapIn(tmp.Name(), p); err != nil {
			os.Remove(tmp.Name())
			return err
		}
		sealed++
		return nil
	})
	if err == nil {
		syncDir(filepath.Join(s.Root, "objects"))
	}
	return sealed, err
}

// UnsealAtRest decrypts every sealed blob back to plaintext, for turning
// vault encryption off. Like SealAtRest it is safe to interrupt; sealed
// leftovers are finished by the next call. Blobs stored from now on are
// plaintext, until SetSealer or KeepSealing, so none is sealed behind the
// walk's back and left unreadable once the key is gone.
func (s *Store) UnsealAtRest() (int, error) {
	if s.seal == nil {
		return 0, errors.New("blob: UnsealAtRest with no sealer set")
	}
	s.setUnsealing(true)
	unsealed := 0
	err := s.walkObjects(func(p string) error {
		if !s.seal.IsSealed(p) {
			return nil
		}
		tmp, err := os.CreateTemp(s.tmpDir(), "unseal-*")
		if err != nil {
			return err
		}
		if err := s.seal.OpenSealed(p, tmp.Name()); err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
			return fmt.Errorf("%w: unsealing %s: %v", ErrCorrupt, filepath.Base(p), err)
		}
		if err := tmp.Close(); err != nil {
			os.Remove(tmp.Name())
			return err
		}
		if err := s.swapIn(tmp.Name(), p); err != nil {
			os.Remove(tmp.Name())
			return err
		}
		unsealed++
		return nil
	})
	if err != nil {
		s.KeepSealing()
		return unsealed, err
	}
	syncDir(filepath.Join(s.Root, "objects"))
	return unsealed, nil
}

func (s *Store) walkObjects(visit func(p string) error) error {
	return filepath.WalkDir(filepath.Join(s.Root, "objects"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if ValidateHash(d.Name()) != nil {
			return nil
		}
		return visit(p)
	})
}

func syncDir(dir string) {
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = f.Sync()
	_ = f.Close()
}
