package engine

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/atomicfile"
	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/reconcile"
	"github.com/BITS-Freeware/zSynk/internal/safepath"
	"github.com/BITS-Freeware/zSynk/internal/vector"
)

// A version vector is only sound while each key's counters never go back:
// a counter used twice names two different versions, and the older one can
// then win. An index that's lost, damaged, restored from a backup, copied
// to another data folder, or kept for a folder that isn't the one it
// describes breaks that. The binding is how the engine tells (decision
// 0019).

// binding ties a library's index to the folder it describes and the data
// folder that keeps it, and names the key this device counts its versions
// under. Only this device reads it: peers get the index alone.
type binding struct {
	// Replica is the key this device's new versions bump in vectors. It's
	// new for every new index, and changes whenever the index may be behind
	// what the device already counted, so no counter is used twice.
	Replica string `json:"replica,omitempty"`
	// Root is the ID in the library folder's marker. A folder whose marker
	// holds another ID, or none, is not the folder the index describes.
	Root string `json:"root,omitempty"`
	// Instance names the data folder that last wrote the index. An index
	// another data folder wrote may be behind what this device counted.
	Instance string `json:"instance,omitempty"`
}

// indexFile is an index as it's kept on disk.
type indexFile struct {
	*reconcile.Index
	binding
}

// markerRootFile, in a library's .synk folder, holds its root ID.
const markerRootFile = "root"

// instanceFile, in the data folder, holds its instance ID.
const instanceFile = "instance"

// stampFormat names the index files set aside.
const stampFormat = "20060102T150405Z"

// ErrRolledBack means another device holds a version this device made that
// its own index doesn't record, so its index went back: a backup or disk
// image was restored, or the data folder was copied. The library now counts
// under a new key, and the next sync keeps both sides of every file this
// device last changed and another device changed since.
var ErrRolledBack = errors.New("engine: this device's index is older than versions it made")

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func validID(s string) bool {
	if len(s) != 32 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// newReplica is a key no index has counted under before. It starts with the
// device ID, so a vector still says which device each key belongs to.
func (n *Node) newReplica() string {
	return n.Device.DeviceID + "." + randomHex(4)
}

// loadInstance returns the data folder's instance: the ID in its instance
// file, and that file's own identity on disk. A backup restored, or a data
// folder copied, recreates the file, so its identity changes even when its
// ID doesn't. Anything else that changes it, such as a chmod, only costs a
// new replica key.
func loadInstance(dataDir string) (string, error) {
	p := filepath.Join(dataDir, instanceFile)
	raw, err := os.ReadFile(p)
	id := strings.TrimSpace(string(raw))
	switch {
	case errors.Is(err, fs.ErrNotExist) || err == nil && !validID(id):
		id = randomHex(16)
		if err := atomicfile.WriteFile(p, []byte(id+"\n"), 0o600); err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	}
	st, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if fid, ok := fileID(st); ok {
		id += "-" + fid
	}
	return id, nil
}

// readMarker returns the root ID in the marker of the library folder at
// dir. marked is false when the folder has no marker; root is empty when
// the marker holds no ID.
func readMarker(dir string) (root string, marked bool, err error) {
	marker := filepath.Join(dir, safepath.SynkDir)
	st, err := os.Lstat(marker)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", false, nil
	case err != nil:
		return "", false, err
	case !st.IsDir():
		return "", false, fmt.Errorf("engine: %s is not a folder", marker)
	}
	r, err := os.OpenRoot(marker)
	if err != nil {
		return "", false, err
	}
	defer r.Close()
	raw, err := r.ReadFile(markerRootFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", true, nil
	}
	if err != nil {
		return "", true, err
	}
	return strings.TrimSpace(string(raw)), true, nil
}

// writeMarker marks the library folder at dir with root.
func writeMarker(dir, root string) error {
	marker := filepath.Join(dir, safepath.SynkDir)
	if err := os.Mkdir(marker, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if st, err := os.Lstat(marker); err != nil {
		return err
	} else if !st.IsDir() {
		return fmt.Errorf("engine: %s is not a folder", marker)
	}
	return atomicfile.WriteFile(filepath.Join(marker, markerRootFile), []byte(root+"\n"), 0o600)
}

// readIndexFile reads the index file at p. An index this data folder didn't
// write, or one from before bindings, gets a new replica key: this device
// may already have counted past what it records.
func (n *Node) readIndexFile(p string) (*reconcile.Index, *binding, bool, error) {
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, nil, false, err
	}
	f := indexFile{Index: reconcile.NewIndex("", "")}
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, nil, false, fmt.Errorf("%w: %v", errDamagedIndex, err)
	}
	if f.FolderID == "" || !ValidLibraryID(f.FolderID) {
		return nil, nil, false, fmt.Errorf("%w: no valid library ID", errDamagedIndex)
	}
	if f.Entries == nil {
		f.Entries = map[string]reconcile.Entry{}
	}
	b := f.binding
	if b.Root != "" && !validID(b.Root) {
		return nil, nil, false, fmt.Errorf("%w: invalid root ID", errDamagedIndex)
	}
	rekeyed := false
	if b.Replica == "" || b.Instance != n.instance {
		b.Replica = n.newReplica()
		rekeyed = true
	}
	return f.Index, &b, rekeyed, nil
}

var errDamagedIndex = errors.New("engine: the index can't be read")

// loadIndexes reads every kept index. One that can't be read is set aside,
// and its library starts a new index at its next scan.
func (n *Node) loadIndexes() error {
	dir := filepath.Join(n.DataDir, "indexes")
	_ = os.MkdirAll(dir, 0o700)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		p := filepath.Join(dir, e.Name())
		idx, b, rekeyed, err := n.readIndexFile(p)
		if errors.Is(err, errDamagedIndex) {
			id := strings.TrimSuffix(e.Name(), ".json")
			n.setAsideDamaged(id, p, err)
			continue
		}
		if err != nil {
			return err
		}
		n.indexes[idx.FolderID] = idx
		n.binds[idx.FolderID] = b
		if rekeyed {
			if err := n.saveIndex(idx); err != nil {
				return err
			}
		}
	}
	return nil
}

// setAside moves a library's index file out of the way, keeping it, and
// returns where it went.
func (n *Node) setAside(p, why string) (string, error) {
	to := p + "." + why + "-" + time.Now().UTC().Format(stampFormat)
	if _, err := os.Lstat(to); err == nil {
		to += "-" + randomHex(4)
	}
	return to, os.Rename(p, to)
}

func (n *Node) setAsideDamaged(id, p string, why error) {
	to, err := n.setAside(p, "damaged")
	if err != nil {
		// Left in place, it's read again, and set aside, at the next start.
		n.Log.Error("couldn't set a damaged index aside", "library", id, "err", err)
		to = p
	}
	n.Log.Warn("set a damaged index aside; the library starts a new history", "library", id, "kept", to, "err", why)
	n.addNotice(id, "its index was damaged and was set aside as "+filepath.Base(to)+"; the library started a new history, which deletes nothing: a file that differs from another device's copy is kept both ways")
}

// startGenerationLocked gives a library a new, empty index for the folder
// at dir: a new root ID in the folder's marker and a new replica key. Its
// first scan records every file as new, so nothing the old index knew can
// read as a delete, and no counter it used is used again. The old index
// file, if any, is kept aside.
func (n *Node) startGenerationLocked(id, dir string) (*reconcile.Index, error) {
	p := n.indexPath(id)
	if _, err := os.Lstat(p); err == nil {
		if _, err := n.setAside(p, "retired"); err != nil {
			return nil, err
		}
	}
	delete(n.indexes, id)
	delete(n.binds, id)
	delete(n.saved, id)
	b := &binding{Replica: n.newReplica(), Root: randomHex(16)}
	if err := writeMarker(dir, b.Root); err != nil {
		return nil, err
	}
	idx := reconcile.NewIndex(id, n.Device.DeviceID)
	n.indexes[id] = idx
	n.binds[id] = b
	if err := n.saveIndex(idx); err != nil {
		return nil, err
	}
	return idx, nil
}

// bindOnEnableLocked binds library id to the folder at dir as it's added.
// The index kept from before resumes only if the folder is the one it
// describes; otherwise the library starts a new history, which the other
// devices merge with theirs.
func (n *Node) bindOnEnableLocked(id, dir string) error {
	idx, b := n.indexes[id], n.binds[id]
	if idx == nil {
		var err error
		var rekeyed bool
		idx, b, rekeyed, err = n.readIndexFile(n.indexPath(id))
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case errors.Is(err, errDamagedIndex):
			n.setAsideDamaged(id, n.indexPath(id), err)
		case err != nil:
			return err
		case idx.FolderID != id:
			idx, b = nil, nil
		default:
			n.indexes[id], n.binds[id] = idx, b
			if rekeyed {
				if err := n.saveIndex(idx); err != nil {
					return err
				}
			}
		}
	}
	root, marked, err := readMarker(dir)
	if err != nil {
		return err
	}
	if idx != nil && marked && b.Root != "" && root == b.Root {
		return nil
	}
	if idx != nil {
		n.Log.Info("the folder isn't the one the kept index describes; starting a new history", "library", id, "path", dir)
	}
	_, err = n.startGenerationLocked(id, dir)
	return err
}

// bindLocked returns the index of library lib, once it has checked that the
// folder at its path is the one the index describes. A library whose index
// is gone starts a new history.
func (n *Node) bindLocked(lib *config.Library) (*reconcile.Index, error) {
	root, marked, err := readMarker(lib.Path)
	if err != nil {
		return nil, err
	}
	idx, b := n.indexes[lib.ID], n.binds[lib.ID]
	if !marked && idx != nil && liveEntries(idx) == 0 {
		// A library with no files or folders here: scanning any folder as
		// it reads nothing as deleted.
		if b.Root == "" {
			b.Root = randomHex(16)
		}
		if err := writeMarker(lib.Path, b.Root); err != nil {
			return nil, err
		}
		if err := n.saveIndex(idx); err != nil {
			return nil, err
		}
		root, marked = b.Root, true
	}
	if !marked {
		return nil, fmt.Errorf("%w: %s has no %s folder; is the drive mounted, or did the folder move? If it moved, remove the library and add the folder where it is now", ErrLibraryMissing, lib.Path, safepath.SynkDir)
	}
	if idx == nil {
		if !strings.Contains(n.notices[lib.ID], "damaged and was set aside") {
			n.addNotice(lib.ID, "its index was missing; the library started a new history, which deletes nothing: a file that differs from another device's copy is kept both ways")
		}
		n.Log.Warn("a library's index is missing; starting a new history", "library", lib.ID)
		return n.startGenerationLocked(lib.ID, lib.Path)
	}
	if b.Root == "" && root == "" {
		// Marked and indexed before bindings: this is the folder the
		// library has synced all along.
		b.Root = randomHex(16)
		if err := writeMarker(lib.Path, b.Root); err != nil {
			return nil, err
		}
		if err := n.saveIndex(idx); err != nil {
			return nil, err
		}
		return idx, nil
	}
	if root != b.Root {
		return nil, fmt.Errorf("%w: the folder at %s isn't the one this library syncs; its %s folder belongs to another library, or to this one before it was removed. To sync this folder, remove the library and add the folder again", ErrLibraryMissing, lib.Path, safepath.SynkDir)
	}
	return idx, nil
}

// lostVersion returns a path where remote holds a version counted under key
// that local has no record of: a counter for key higher than local's. Only
// the device that owns key counts under it, so its index went back.
//
// A device on a volume that folds case compares a peer's version with the
// local file whose name differs only in case, and keeps the merged vector
// under its own spelling; and a conflict copy carries the vector of the
// path it came from. So a path is compared with the highest counter local
// has anywhere in its case-folded group, and conflict copies are skipped.
func lostVersion(local, remote *reconcile.Index, key string) (string, bool) {
	known := map[string]uint64{}
	for p, e := range local.Entries {
		k := reconcile.FoldKey(p)
		known[k] = max(known[k], e.Vector.Get(key))
	}
	var found []string
	for p, r := range remote.Entries {
		if reconcile.IsConflictName(p) {
			continue
		}
		if c := r.Vector.Get(key); c > known[reconcile.FoldKey(p)] {
			found = append(found, p)
		}
	}
	if len(found) == 0 {
		return "", false
	}
	return slices.Min(found), true
}

// checkRollbackLocked looks in remote, a peer's index of library id, for a
// version this device made that its index has lost. If there is one, the
// device may since have counted under its key again, so every count under
// that key its index holds for a version this device made is suspect. The
// library counts under a new key from now on, and each such version trades
// its count under the old key for a first count under the new one: it still
// supersedes what it was made from on other devices, but it's concurrent
// with every version this device hasn't seen. Another device's version then
// arrives beside it as a conflict copy, or receives it as one, instead of
// either replacing the other; and a delete from here can't remove a version
// this device never had.
func (n *Node) checkRollbackLocked(id string, remote *reconcile.Index) error {
	local, b := n.indexes[id], n.binds[id]
	if local == nil || b == nil {
		return nil
	}
	p, lost := lostVersion(local, remote, b.Replica)
	if !lost {
		return nil
	}
	old := b.Replica
	b.Replica = n.newReplica()
	next := reconcile.NewIndex(local.FolderID, local.DeviceID)
	next.Folds = local.Folds
	for path, e := range local.Entries {
		if e.Vector.Get(old) > 0 && (e.By == "" || e.By == n.Device.DeviceID) {
			v := vector.Clone(e.Vector)
			delete(v, old)
			e.Vector = v.Bump(b.Replica)
		}
		next.Entries[path] = e
	}
	if err := n.saveIndex(next); err != nil {
		b.Replica = old
		return err
	}
	n.indexes[id] = next
	n.Log.Warn("this device's index went back; it counts under a new key now", "library", id, "path", p, "was", old, "now", b.Replica)
	msg := "this device's index was older than versions it had made (a backup or disk image put back in place, or the data folder copied); files it changed that another device changed since are kept both ways"
	n.addNotice(id, msg)
	n.publish("library", id, "", "warning", msg)
	return fmt.Errorf("%w: %s", ErrRolledBack, p)
}

// checkRollback is checkRollbackLocked for a sync session, which checks a
// peer's index before it sends its own or applies anything.
func (n *Node) checkRollback(id string, remote *reconcile.Index) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.checkRollbackLocked(id, remote)
}
