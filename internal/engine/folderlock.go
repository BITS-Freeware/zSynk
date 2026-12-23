package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/BITS-Freeware/zSynk/internal/apply"
	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/lockfile"
	"github.com/BITS-Freeware/zSynk/internal/safepath"
)

// ErrLibraryInUse means another zSynk data folder, in this process or
// another, is working in a library's folder right now.
var ErrLibraryInUse = errors.New("engine: another zSynk is working in this folder")

// folderLockFile, in a library's .synk folder, is locked while a data
// folder scans, recovers, or applies changes there.
const folderLockFile = "lock"

// unlockedNotice is a library's notice when its folder can't be locked.
const unlockedNotice = "its disk can't lock files, so zSynk can't tell whether another copy of zSynk syncs this folder too; let only one do so"

// heldFolder is a library folder this node has locked, and how many of its
// operations are using the lock.
type heldFolder struct {
	path  string
	lock  *lockfile.Lock
	users int
}

// stagingOwner names the data folder whose instance is instance in the
// staging of the libraries it syncs. A copy of the data folder has another
// instance, so another owner.
func stagingOwner(instance string) string {
	sum := sha256.Sum256([]byte("zSynk staging owner\x00" + instance))
	return hex.EncodeToString(sum[:8])
}

// useFolderLocked locks the folder of library id, at dir, for one operation
// and returns the function that ends it. Only one data folder at a time
// scans, recovers, or applies changes in a folder, so none can remove what
// another is in the middle of (decision 0027). The lock is held only while
// an operation runs, so it never keeps a drive from being ejected.
//
// A folder without a .synk folder has nothing to lock yet; the operation
// finds the marker missing. A disk that can't lock files gets a notice and
// goes on unlocked, as it did before folders were locked.
func (n *Node) useFolderLocked(id, dir string) (func(), error) {
	if h := n.folders[id]; h != nil && h.path == dir {
		h.users++
		return func() { n.releaseFolderLocked(id, h) }, nil
	}
	p := filepath.Join(dir, safepath.SynkDir, folderLockFile)
	lock, err := lockfile.Acquire(p)
	switch {
	case errors.Is(err, lockfile.ErrLocked):
		if pid := lockfile.Holder(p); pid != 0 {
			return nil, fmt.Errorf("%w: %s (process %d); only one data folder may sync a folder", ErrLibraryInUse, dir, pid)
		}
		return nil, fmt.Errorf("%w: %s; only one data folder may sync a folder", ErrLibraryInUse, dir)
	case errors.Is(err, fs.ErrNotExist):
		return func() {}, nil
	case errors.Is(err, errors.ErrUnsupported):
		if !strings.Contains(n.notices[id], unlockedNotice) {
			n.Log.Warn("can't lock a library's folder", "library", id, "err", err)
			n.addNotice(id, unlockedNotice)
		}
		return func() {}, nil
	case err != nil:
		return nil, fmt.Errorf("engine: locking %s: %w", dir, err)
	}
	if h := n.folders[id]; h != nil {
		// The library's folder changed while an operation on the old one
		// still runs; that one keeps its own lock until it ends.
		delete(n.folders, id)
	}
	h := &heldFolder{path: dir, lock: lock, users: 1}
	n.folders[id] = h
	return func() { n.releaseFolderLocked(id, h) }, nil
}

func (n *Node) releaseFolderLocked(id string, h *heldFolder) {
	h.users--
	if h.users > 0 {
		return
	}
	if err := h.lock.Release(); err != nil {
		n.Log.Warn("couldn't unlock a library's folder", "library", id, "err", err)
	}
	if n.folders[id] == h {
		delete(n.folders, id)
	}
}

// openEnvLocked locks library lib's folder and opens it to apply changes,
// staged in this data folder's own staging. done closes both.
func (n *Node) openEnvLocked(lib *config.Library) (env *apply.Env, done func(), err error) {
	release, err := n.useFolderLocked(lib.ID, lib.Path)
	if err != nil {
		return nil, nil, err
	}
	env, err = apply.Open(lib.Path, lib.ID, n.stageOwner, n.Store, n.Vault, n.Journal)
	if err != nil {
		release()
		return nil, nil, err
	}
	return env, func() {
		_ = env.Close()
		release()
	}, nil
}
