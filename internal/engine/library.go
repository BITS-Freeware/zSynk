package engine

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BITS-Freeware/zSynk/internal/apps"
	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/ignore"
	"github.com/BITS-Freeware/zSynk/internal/reconcile"
	"github.com/BITS-Freeware/zSynk/internal/safepath"
	"github.com/BITS-Freeware/zSynk/internal/scan"
)

var (
	// ErrLibraryPath means Synk won't sync a folder at all.
	ErrLibraryPath = errors.New("engine: zSynk won't sync this folder")
	// ErrLibraryMissing means a library's folder isn't the one its index
	// describes, usually because a drive isn't mounted or the folder moved.
	ErrLibraryMissing = errors.New("engine: library folder is missing")
	// ErrHeldChanged means the held deletes changed since the caller listed
	// them.
	ErrHeldChanged = errors.New("engine: the held deletes changed; review them again")
	// ErrInvalidLibrary means a library's ID or preset isn't valid.
	ErrInvalidLibrary = errors.New("engine: invalid library")
	// ErrLibraryExists means a library with the ID already syncs another
	// folder.
	ErrLibraryExists = errors.New("engine: library already exists")
	// ErrUnknownLibrary means no library has the ID.
	ErrUnknownLibrary = errors.New("engine: unknown library")
)

// maxIDLen bounds library IDs, which name files in the data folder.
const maxIDLen = 64

// A scan that would delete more than brakeMax files, or more than a tenth of
// the library and at least brakeMin files, holds those deletes until the
// user confirms them. Files that moved don't count: their content is still
// in the library.
const (
	brakeMin = 10
	brakeMax = 50
)

// EnableLibrary adds a library, or updates the one with the same ID and
// folder. Its folder is created if needed and marked with a .synk folder.
// An index kept from before resumes only for the folder it describes;
// otherwise the library starts a new history (decision 0019).
// An empty label becomes the preset's name. ShareAll shares the library
// with every paired device, now and later; otherwise a ShareWith list
// names its devices, and an empty list shares it with none. With neither,
// an existing library keeps the devices it syncs with, and a new one
// syncs with none until the user picks some (decisions 0020 and 0026).
func (n *Node) EnableLibrary(l config.Library) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	preset, ok := apps.ByID(l.Preset)
	if !ok {
		return fmt.Errorf("%w: unknown preset %q", ErrInvalidLibrary, l.Preset)
	}
	if !ValidLibraryID(l.ID) {
		return fmt.Errorf("%w: ID %q must be 1 to %d lowercase letters, digits, and dashes, starting with a letter or digit", ErrInvalidLibrary, l.ID, maxIDLen)
	}
	if err := n.checkLibraryPath(l); err != nil {
		return err
	}
	l.Path = filepath.Clean(l.Path)
	old := n.Config.LibraryByID(l.ID)
	if old != nil && !samePath(old.Path, l.Path) {
		// Moving a library needs its index to move too; a plain update
		// would report every file as deleted.
		return fmt.Errorf("%w: %q already syncs %s; give the library at %s another ID", ErrLibraryExists, l.ID, old.Path, l.Path)
	}
	if err := n.shareLocked(&l, old); err != nil {
		return err
	}
	if l.Ignore == nil && old != nil {
		// An update that carries no patterns keeps the ones set before:
		// callers that don't know the field must not un-ignore files.
		l.Ignore = old.Ignore
	}
	if l.Label == "" {
		l.Label = preset.Name
	}
	if err := os.MkdirAll(l.Path, 0o700); err != nil {
		return err
	}
	if old == nil {
		// An update leaves the binding alone: a folder that's missing or
		// replaced now must stop the library, never become it. Binding
		// marks the folder, so it waits for any other data folder at
		// work there.
		release, err := n.useFolderLocked(l.ID, l.Path)
		if err != nil {
			return err
		}
		defer release()
		if err := n.bindOnEnableLocked(l.ID, l.Path); err != nil {
			return err
		}
	}
	n.Config.UpsertLibrary(l)
	return n.saveConfigLocked()
}

// ShareLibrary sets the devices library id syncs with: with all, every
// paired device, now and later; otherwise the devices listed, where an
// empty list is none. Each must be paired, or already on the list.
// Nothing else about the library changes.
func (n *Node) ShareLibrary(id string, all bool, devices []string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	old := n.Config.LibraryByID(id)
	if old == nil {
		return fmt.Errorf("%w %q", ErrUnknownLibrary, id)
	}
	l := *old
	l.ShareAll, l.ShareWith = all, devices
	if !all && devices == nil {
		l.ShareWith = []string{}
	}
	if err := n.shareLocked(&l, old); err != nil {
		return err
	}
	n.Config.UpsertLibrary(l)
	if err := n.saveConfigLocked(); err != nil {
		return err
	}
	n.Log.Info("changed the devices a library syncs with", "library", id, "all", l.ShareAll, "devices", len(l.ShareWith))
	return nil
}

// SetLibraryIgnore writes a library's per-device ignore patterns and saves
// the config: selective sync is per device on purpose, so one device may
// leave a subtree alone while the others sync it in full. Patterns are
// trimmed, emptied ones dropped, and duplicates kept once, in order — order
// matters, because the last matching pattern wins.
func (n *Node) SetLibraryIgnore(id string, patterns []string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	lib := n.Config.LibraryByID(id) // points into the config; replaced below
	if lib == nil {
		return fmt.Errorf("%w %q", ErrUnknownLibrary, id)
	}
	// Ignore starts nil, so append below allocates a new backing array
	// and nothing aliases the slice the old config entry still holds.
	lib.Ignore = nil
	for _, p := range patterns {
		if p = strings.TrimSpace(p); p != "" && !slices.Contains(lib.Ignore, p) {
			lib.Ignore = append(lib.Ignore, p)
		}
	}
	lib.Path = filepath.Clean(lib.Path)
	n.Config.UpsertLibrary(*lib)
	return n.saveConfigLocked()
}

// shareLocked settles the devices library l is to sync with, for a library
// that is old before the update (see EnableLibrary).
func (n *Node) shareLocked(l *config.Library, old *config.Library) error {
	switch {
	case l.ShareAll:
		l.ShareWith = nil
	case l.ShareWith != nil:
		ids, err := n.shareListLocked(l.ShareWith, old)
		if err != nil {
			return err
		}
		l.ShareWith = ids
	case old != nil:
		l.ShareAll, l.ShareWith = old.ShareAll, slices.Clone(old.ShareWith)
	default:
		// A new library syncs only with the devices the user picks
		// (decision 0026); until then, with none.
		l.ShareWith = []string{}
	}
	return nil
}

// shareListLocked checks the devices a library is to sync with, for a
// library that is old before the update. Each must be paired, or already on
// the library's list.
func (n *Node) shareListLocked(ids []string, old *config.Library) ([]string, error) {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.ToUpper(strings.TrimSpace(id))
		if n.Config.PeerByID(id) == nil && (old == nil || !slices.Contains(old.ShareWith, id)) {
			return nil, fmt.Errorf("%w: %q isn't a paired device", ErrInvalidLibrary, id)
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// ValidLibraryID reports whether id can name a library. IDs name files in
// the data folder, so they're lowercase to stay distinct on case-insensitive
// disks.
func ValidLibraryID(id string) bool {
	if id == "" || len(id) > maxIDLen || id[0] == '-' {
		return false
	}
	for _, c := range []byte(id) {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func samePath(a, b string) bool {
	ra, rb := safepath.Resolve(a), safepath.Resolve(b)
	return safepath.Within(ra, rb) && safepath.Within(rb, ra)
}

// Libraries returns a copy of the enabled libraries.
func (n *Node) Libraries() []config.Library {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]config.Library, 0, len(n.Config.Libraries))
	for _, l := range n.Config.Libraries {
		out = append(out, cloneLibrary(l))
	}
	return out
}

// Library returns a copy of the library with the ID.
func (n *Node) Library(id string) (config.Library, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if l := n.Config.LibraryByID(id); l != nil {
		return cloneLibrary(*l), true
	}
	return config.Library{}, false
}

func cloneLibrary(l config.Library) config.Library {
	l.ShareWith = slices.Clone(l.ShareWith)
	l.Ignore = slices.Clone(l.Ignore)
	return l
}

// checkLibraryPath refuses folders that can't be synced safely: cloud
// folders, folders that hold the home folder or Synk's own data, folders
// that overlap another library, and app libraries.
func (n *Node) checkLibraryPath(l config.Library) error {
	if !filepath.IsAbs(l.Path) {
		return fmt.Errorf("%w: %q is not an absolute path", ErrLibraryPath, l.Path)
	}
	refuse := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s %s", ErrLibraryPath, l.Path, fmt.Sprintf(format, args...))
	}
	p := safepath.Resolve(l.Path)
	if p == filepath.VolumeName(p)+string(filepath.Separator) {
		return refuse("is the whole disk")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if apps.InCloud(home, l.Path) {
			return refuse("is in iCloud Drive or a cloud storage folder, where files are evicted and another sync engine owns them; move it to a local folder first")
		}
		if safepath.Within(safepath.Resolve(home), p) {
			return refuse("holds your whole home folder; pick a project or a Documents subfolder")
		}
	}
	if data := safepath.Resolve(n.DataDir); safepath.Within(p, data) || safepath.Within(data, p) {
		return refuse("overlaps zSynk's data folder %s", n.DataDir)
	}
	for _, other := range n.Config.Libraries {
		if other.ID == l.ID {
			continue
		}
		if o := safepath.Resolve(other.Path); safepath.Within(p, o) || safepath.Within(o, p) {
			return refuse("overlaps library %q at %s", other.ID, other.Path)
		}
	}
	if scan.InAppLibrary(filepath.ToSlash(p)) {
		return refuse("is in an app library (Photos, Music, TV, Aperture, or Final Cut), which its app writes continuously")
	}
	return nil
}

// ignorer is the ignore matcher for lib: the global patterns, its preset's,
// and the patterns this device added to the library itself (last, so a
// device's own "!" re-includes win over the preset's).
func ignorer(lib *config.Library) *ignore.Matcher {
	var extra []string
	if p, ok := apps.ByID(lib.Preset); ok {
		extra = p.Ignore
	}
	extra = append(extra, lib.Ignore...)
	return scan.Ignorer(extra)
}

// opsFor is what this device applies to match remote: Reconcile's ops, minus
// those on paths it leaves alone. Those are paths the library ignores here,
// app libraries, and paths the last scan couldn't look at.
func (n *Node) opsFor(lib *config.Library, local, remote *reconcile.Index) []reconcile.Op {
	ig := ignorer(lib)
	var unconfirmed map[string]bool
	if res := n.scans[lib.ID]; res != nil {
		unconfirmed = setOf(res.Unconfirmed)
	}
	skip := func(p string, kind reconcile.Kind) bool {
		return ig.Match(p, kind.IsFolder()) || scan.InAppLibrary(p) || under(unconfirmed, p)
	}
	var out []reconcile.Op
	for _, op := range reconcile.Reconcile(local, remote) {
		if skip(op.Path, op.KindFile) || op.Kind == reconcile.OpConflict && skip(op.ConflictPath, conflictKind(op)) {
			continue
		}
		out = append(out, op)
	}
	return n.brakeIncomingLocked(lib.ID, local, remote, out)
}

// under reports whether p or a folder above it is in set.
func under(set map[string]bool, p string) bool {
	if len(set) == 0 {
		return false
	}
	for ; p != "."; p = path.Dir(p) {
		if set[p] {
			return true
		}
	}
	return set["."]
}

// brake picks the deletes in a scan to hold for confirmation: the ones
// whose content is gone from the library, if there are too many of them,
// or all of them. A folder's delete is never held: it holds no content,
// and a device removes a folder only once it's empty.
func brake(prev, next *reconcile.Index, deleted []string, confirmed map[string]bool, all bool) []string {
	kept := map[string]bool{}
	for _, e := range next.Entries {
		if !e.Deleted && e.Hash != "" {
			kept[e.Hash] = true
		}
	}
	var lossy []string
	for _, p := range deleted {
		if e := prev.Entries[p]; !confirmed[p] && e.Kind != reconcile.KindDir && !kept[e.Hash] {
			lossy = append(lossy, p)
		}
	}
	if all {
		return lossy
	}
	if !tooManyDeletes(len(lossy), liveFiles(prev)) {
		return nil
	}
	return lossy
}

// liveEntries counts the paths idx holds, folders included.
func liveEntries(idx *reconcile.Index) int {
	live := 0
	for _, e := range idx.Entries {
		if !e.Deleted {
			live++
		}
	}
	return live
}

// liveFiles counts the files and packages idx holds: what the brake
// weighs deletes against. Folders don't count, as their deletes don't.
func liveFiles(idx *reconcile.Index) int {
	live := 0
	for _, e := range idx.Entries {
		if !e.Deleted && e.Kind != reconcile.KindDir {
			live++
		}
	}
	return live
}

// HeldDeletes lists the deletes held in library id until the user
// confirms or restores them: those its last scan found here, and those
// peers sent, sorted.
func (n *Node) HeldDeletes(id string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.allHeldLocked(id)
}

// ConfirmDeletes lets the held deletes in library id through: those found
// here go to peers, and those peers sent are applied here, their copies
// held in the vault until the user releases them. If seen isn't nil, it
// must list exactly the deletes being held, so a user can't confirm
// deletes they weren't shown. It returns the confirmed paths.
func (n *Node) ConfirmDeletes(id string, seen []string) ([]string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, err := n.heldLocked(id); err != nil {
		return nil, err
	}
	all, held, incoming := n.allHeldLocked(id), n.held[id], n.incomingLocked(id)
	if seen != nil && !sameSet(seen, all) {
		return nil, ErrHeldChanged
	}
	if len(all) == 0 {
		return nil, nil
	}
	if len(held) > 0 {
		n.confirmed[id] = setOf(held)
		if _, err := n.scanLocked(id); err != nil {
			return nil, err
		}
	}
	if len(incoming) > 0 {
		if err := n.applyIncomingLocked(id, incoming); err != nil {
			return all, err
		}
	}
	return all, nil
}

// RestoreDeletes keeps the files whose deletes are held in library id.
// Those deleted here are put back from this device's copies of their
// content; any it can't put back return from a peer at the next sync.
// Those peers deleted stay, and go back to those peers at the next sync.
// It returns the paths it restored or left for peers to restore.
func (n *Node) RestoreDeletes(id string) ([]string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	held, err := n.heldLocked(id)
	if err != nil {
		return nil, err
	}
	all, incoming := n.allHeldLocked(id), n.incomingLocked(id)
	if len(incoming) > 0 {
		if err := n.restoreIncomingLocked(id, incoming); err != nil {
			return all, err
		}
	}
	if len(held) == 0 {
		return all, nil
	}
	lib := n.Config.LibraryByID(id)
	env, done, err := n.openEnvLocked(lib)
	if err != nil {
		return nil, err
	}
	defer done()
	idx := n.indexes[id]
	ops := make([]reconcile.Op, 0, len(held))
	for _, p := range held {
		e := idx.Entries[p]
		// A tombstone that keeps the entry's vector claims no delete: peers'
		// copies are just as new, so they keep them, and this device asks
		// for them back at the next sync if applying here fails.
		gone := e
		gone.Deleted = true
		idx.Entries[p] = gone
		ops = append(ops, reconcile.Op{Kind: reconcile.OpSet, Path: p, KindFile: e.Kind, Hash: e.Hash, Size: e.Size, Vector: e.Vector, Parts: e.Parts, Meta: e.Meta})
	}
	n.held[id] = nil
	_, applyErr := env.Apply(ops, idx)
	if err := n.saveIndex(idx); err != nil {
		return all, errors.Join(applyErr, err)
	}
	return all, applyErr
}

// heldLocked returns the deletes held for library id, scanning it first if
// this process hasn't.
func (n *Node) heldLocked(id string) ([]string, error) {
	if n.Config.LibraryByID(id) == nil {
		return nil, fmt.Errorf("%w %q", ErrUnknownLibrary, id)
	}
	if n.scans[id] == nil {
		if _, err := n.scanLocked(id); err != nil {
			return nil, err
		}
	}
	return slices.Clone(n.held[id]), nil
}

func setOf(paths []string) map[string]bool {
	set := make(map[string]bool, len(paths))
	for _, p := range paths {
		set[p] = true
	}
	return set
}

func sameSet(a, b []string) bool {
	sa, sb := setOf(a), setOf(b)
	if len(sa) != len(sb) {
		return false
	}
	for p := range sa {
		if !sb[p] {
			return false
		}
	}
	return true
}
