// At-rest encryption for the vault: turn it on and off, and answer
// readers in the clear without leaving plaintext behind. See
// docs/decisions/0016-vault-and-blob-stores-are-encrypted-at-rest.md.
package vault

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BITS-Freeware/zSynk/internal/atomicfile"
)

// IsEncrypted says whether the vault at root has been encrypted.
func IsEncrypted(root string) bool {
	return exists(filepath.Join(root, keycheckName))
}

// KeyForPassphrase derives the vault key the keycheck seals for. It fails
// with ErrVaultLocked if the passphrase is wrong, and errors if the vault
// holds no keycheck.
func KeyForPassphrase(root, passphrase string) ([]byte, error) {
	return keycheckKey(root, passphrase)
}

// sealingName marks a vault whose encryption hasn't finished: it is
// written before the keycheck, and removed once everything the key covers,
// the blob store included, is sealed.
const sealingName = "sealing"

// SealingInterrupted reports whether the vault at root was being encrypted
// when it last closed: it has a keycheck, but not everything was sealed.
func SealingInterrupted(root string) bool {
	return IsEncrypted(root) && exists(filepath.Join(root, sealingName))
}

// FinishSealing records that everything the vault's key covers is sealed.
func FinishSealing(root string) error {
	if err := os.Remove(filepath.Join(root, sealingName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	syncDir(root)
	return nil
}

// EnableEncryption seals every byte in the vault with a key from
// passphrase, and leaves a keycheck that later opens must match. Versions,
// package contents, metadata and quarantined bytes all go under the same
// key. Snapshots that were still copying when this ran stay plain on disk,
// and are sealed by their own writer when it finishes. The vault stays
// marked as being sealed until FinishSealing; while it is, this finishes
// an interrupted run with the same passphrase.
func (v *Vault) EnableEncryption(passphrase string) error {
	if strings.TrimSpace(passphrase) == "" {
		return errors.New("vault: the passphrase is empty")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !IsEncrypted(v.Root) {
		if err := atomicfile.WriteFile(filepath.Join(v.Root, sealingName), nil, 0o600); err != nil {
			return err
		}
		if err := writeKeycheck(v.Root, passphrase); err != nil {
			return err
		}
	} else if !SealingInterrupted(v.Root) {
		return errors.New("vault: already encrypted; decrypt it first")
	}
	key, err := keycheckKey(v.Root, passphrase)
	if err != nil {
		return err
	}
	v.key = key
	return v.sealAllLocked()
}

// ResumeSealing seals what an interrupted EnableEncryption left plain. The
// vault must be open with its key.
func (v *Vault) ResumeSealing() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.key == nil {
		return ErrVaultLocked
	}
	return v.sealAllLocked()
}

func (v *Vault) sealAllLocked() error {
	if err := sealAll(filepath.Join(v.Root, "versions"), v.key); err != nil {
		return err
	}
	if err := sealAll(filepath.Join(v.Root, "quarantine"), v.key); err != nil {
		return err
	}
	syncDir(v.Root)
	return nil
}

// DisableEncryption unseals everything and takes the keycheck down, so the
// vault is plaintext again. It refuses a passphrase that doesn't open the
// keycheck, before touching a byte.
func (v *Vault) DisableEncryption(passphrase string) error {
	if err := v.UnsealAll(passphrase); err != nil {
		return err
	}
	return v.DropKeycheck()
}

// UnsealAll unseals every version and quarantined item and keeps the
// keycheck, so a failure part way leaves everything still sealed openable,
// and running it again finishes. It refuses a passphrase that doesn't open
// the keycheck, before touching a byte.
func (v *Vault) UnsealAll(passphrase string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	key, err := keycheckKey(v.Root, passphrase)
	if err != nil {
		return err
	}
	if err := unsealAll(filepath.Join(v.Root, "versions"), key); err != nil {
		return err
	}
	return unsealAll(filepath.Join(v.Root, "quarantine"), key)
}

// DropKeycheck makes the vault plaintext again. Only once nothing sealed
// is left anywhere the key covers: without the keycheck, its salt is gone,
// and nothing sealed can be opened.
func (v *Vault) DropKeycheck() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := os.Remove(filepath.Join(v.Root, sealingName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Remove(filepath.Join(v.Root, keycheckName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	v.key = nil
	syncDir(v.Root)
	return nil
}

// sealAll seals every plain regular file under root, in place. Snapshot
// work directories below root are skipped: their writer seals them when it
// finishes. Root itself is never skipped, so this also seals a work
// directory passed as root. What an interrupted seal or unseal left is
// removed: it runs under the vault lock, so nothing else is writing it.
func sealAll(root string, key []byte) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			if p != root && d.IsDir() && strings.HasPrefix(d.Name(), tmpPrefix) {
				return fs.SkipDir
			}
			return nil
		}
		if isLeftover(d.Name()) {
			return removeLeftover(p)
		}
		if sealedBy(key, p) {
			return nil
		}
		return ignoreSealErr(key, p)
	})
}

// isLeftover reports whether name is a temp file an interrupted seal,
// unseal, or write left. The scan ignores these names in libraries, so no
// version's content holds one of its own.
func isLeftover(name string) bool {
	return strings.HasPrefix(name, atomicfile.TempPrefix)
}

func removeLeftover(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// unsealAll is sealAll backwards.
func unsealAll(root string, key []byte) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			if d.IsDir() && strings.HasPrefix(d.Name(), tmpPrefix) {
				return fs.SkipDir
			}
			return nil
		}
		if isLeftover(d.Name()) {
			return removeLeftover(p)
		}
		// The magic alone decides here: an envelope that doesn't open is
		// damaged, and turning encryption off must stop on it rather than
		// drop the key it needs.
		if !isSealedPath(p) {
			return nil
		}
		return ignoreUnsealErr(key, p)
	})
}

// ignoreSealErr seals p, reporting real failures and treating a file that
// went away while walking as done.
func ignoreSealErr(key []byte, p string) error {
	err := sealPath(key, p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// ignoreUnsealErr is ignoreSealErr for unsealing.
func ignoreUnsealErr(key []byte, p string) error {
	err := unsealFile(key, p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// sealPath seals the plain file at p, replacing it. It streams, a chunk at
// a time, so a version of any size seals in constant memory.
func sealPath(key []byte, p string) error {
	return replaceFrom(p, func(tmp string) error {
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = sealFile(key, in, tmp)
		return err
	})
}

// unsealFile unseals the sealed file at p, replacing it, a chunk at a
// time.
func unsealFile(key []byte, p string) error {
	return replaceFrom(p, func(tmp string) error {
		return openFileTo(key, p, tmp)
	})
}

// replaceFrom replaces the file at p with what fill writes to a sibling
// temp file, which it syncs, so p is either as it was or replaced whole.
func replaceFrom(p string, fill func(tmp string) error) error {
	dir := filepath.Dir(p)
	f, err := os.CreateTemp(dir, atomicfile.TempPrefix+"*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := fill(tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	syncDir(dir)
	return nil
}

// sealDir seals a snapshot temp in place: its content and metadata. It
// runs while the vault lock is held, just before the version is renamed
// into place.
func (v *Vault) sealDir(dir string) error {
	if v.key == nil {
		return nil
	}
	if err := sealAll(dir, v.key); err != nil {
		return err
	}
	p := filepath.Join(dir, "meta.json")
	if sealedBy(v.key, p) {
		return nil
	}
	return ignoreSealErr(v.key, p)
}

// decryptContent lays the plaintext of content into dst, whether content
// is a sealed file or a tree of sealed files.
func decryptContent(key []byte, content, dst string) error {
	info, err := os.Stat(content)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if !isSealedPath(content) {
			return copyPlain(content, dst)
		}
		return openFileTo(key, content, dst)
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(content, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(content, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		// Folders, empty ones too, and links are kept as they are; only
		// files are sealed.
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o700)
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case !d.Type().IsRegular() || isLeftover(d.Name()):
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if !isSealedPath(p) {
			return copyPlain(p, target)
		}
		return openFileTo(key, p, target)
	})
}

// copyPlain copies the plain file at src to dst, streaming.
func copyPlain(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// plainSizeOf reports the size the content would have in the clear: what
// the reader gets, whether the vault is sealed or not.
func plainSizeOf(p string) (int64, error) {
	info, err := os.Stat(p)
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		if n, ok := sealedPlainLength(p); ok {
			return n, nil
		}
		return info.Size(), nil
	}
	var n int64
	err = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		if want, ok := sealedPlainLength(path); ok {
			n += want
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		n += info.Size()
		return nil
	})
	return n, err
}

// sealedPlainLength returns how many plaintext bytes a sealed envelope
// holds without opening it, counted from its size rather than read from
// its header (see plainLength), and says whether the file is one.
func sealedPlainLength(p string) (int64, bool) {
	f, err := os.Open(p)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	head := make([]byte, len(envelopeMagic)+32+8)
	if _, err := io.ReadFull(f, head); err != nil {
		return 0, false
	}
	if string(head[:len(envelopeMagic)]) != envelopeMagic {
		return 0, false
	}
	info, err := f.Stat()
	if err != nil {
		return 0, false
	}
	return plainLength(info.Size() - int64(len(head)))
}
