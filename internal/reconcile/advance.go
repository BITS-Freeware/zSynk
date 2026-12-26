package reconcile

import (
	"path"
	"sort"

	"github.com/BITS-Freeware/zSynk/internal/vector"
)

// ScanItem is a live filesystem observation. Incomplete items are placeholders
// or unreadable paths and must not generate tombstones.
type ScanItem struct {
	Path       string
	Kind       Kind
	Hash       string
	Size       int64
	Incomplete bool
	Parts      []string
	Exec       bool
	// MTime is the modification time in Unix nanoseconds.
	MTime int64
}

// AdvanceOptions describes what a scan couldn't see and what it must not
// delete.
type AdvanceOptions struct {
	// Unconfirmed are paths the scan couldn't look at or into, such as
	// unreadable folders and names it skipped. Known entries at or under
	// them are marked Incomplete instead of deleted.
	Unconfirmed []string
	// Ignored reports paths the library ignores. Their entries are kept but
	// marked Incomplete and Ignored: starting to ignore a path neither
	// deletes it on peers nor forgets its history here, which a later edit
	// builds on. Nor does it later, when the path is no longer ignored and
	// isn't here: it may have been taken off this device meanwhile.
	Ignored func(path string, isDir bool) bool
	// Hold lists paths whose deletes wait for confirmation. Their entries
	// stay as they were.
	Hold map[string]bool
	// NoExec means the library's file system doesn't keep executable bits,
	// so the scan's are ignored: known paths keep theirs, and new files
	// aren't executable.
	NoExec bool
	// Replica is the key this device's new versions bump in their version
	// vectors. Empty means the device ID. A device that may have lost part
	// of its index counts under a new key, so it never uses a counter twice
	// (decision 0019).
	Replica string
}

// Advance builds the next index from a previous index and a fresh scan.
// Tombstones are created only when a previously known live path is
// confirmed gone; their paths are returned.
func Advance(prev *Index, deviceID string, scan []ScanItem, opts AdvanceOptions) (*Index, []string) {
	key := opts.Replica
	if key == "" {
		key = deviceID
	}
	next := NewIndex("", deviceID)
	if prev != nil {
		next.FolderID = prev.FolderID
	}
	ignored := func(p string, k Kind) bool {
		return opts.Ignored != nil && opts.Ignored(p, k.IsFolder())
	}
	unconfirmed := map[string]bool{}
	for _, p := range opts.Unconfirmed {
		unconfirmed[p] = true
	}
	seen := map[string]ScanItem{}
	for _, s := range scan {
		if opts.NoExec {
			s.Exec = false
		}
		if !ignored(s.Path, s.Kind) {
			seen[s.Path] = s
		}
	}
	var deleted []string
	var changed []change
	if prev != nil {
		for p, old := range prev.Entries {
			s, ok := seen[p]
			if ok {
				if opts.NoExec {
					s.Exec = old.Exec && s.Kind == KindFile
				}
				e := evolve(old, s, deviceID, key)
				next.Entries[p] = e
				if !vector.Equal(e.Vector, old.Vector) {
					changed = append(changed, change{p, old.Deleted})
				}
				delete(seen, p)
				continue
			}
			switch {
			case old.Deleted, opts.Hold[p]:
				next.Entries[p] = old
			case old.Incomplete && len(old.Vector) == 0:
				// Seen only as a placeholder or unreadable; this device never
				// had a version of it to delete or to remember.
			case ignored(p, old.Kind):
				old.Incomplete, old.Ignored = true, true
				next.Entries[p] = old
			case old.Ignored, underAny(unconfirmed, p):
				old.Incomplete = true
				next.Entries[p] = old
			default:
				// Gone from a folder the scan read, with no placeholder left:
				// confirmed deleted, even if it was Incomplete last time.
				tomb := old
				tomb.Deleted = true
				tomb.Incomplete = false
				tomb.Vector = vector.Clone(old.Vector).Bump(key)
				tomb.By = deviceID
				next.Entries[p] = tomb
				deleted = append(deleted, p)
				changed = append(changed, change{p, false})
			}
		}
	}
	for p, s := range seen {
		next.Entries[p] = newFromScan(s, deviceID, key)
		if !s.Incomplete {
			changed = append(changed, change{p, true})
		}
	}
	countByName(prev, next, changed, key)
	sort.Strings(deleted)
	return next, deleted
}

// change is a path a scan gave a new version.
type change struct {
	path string
	// made means the path was made by the scan's device: it wasn't in the
	// index, or was deleted.
	made bool
}

// countByName has the new versions a scan made count together where their
// paths differ only in case, rather than each path on its own. A device
// whose volume folds case holds one file for all of those names, so it
// compares versions across them (decision 0033), which takes two things:
// that no two versions among them have the same count under key, and that a
// path made here is newer than what this device knew under its other
// spellings and has deleted. A rename to another case of a name is then a
// newer version of the file it renames. A spelling that's still here, where
// the volume tells case apart, is another file, which the new one replaces
// nothing of.
func countByName(prev, next *Index, changed []change, key string) {
	if prev == nil || len(prev.Entries) == 0 || len(changed) == 0 {
		return
	}
	// By FoldKey: the highest count under key, and the versions deleted.
	count := map[string]uint64{}
	gone := map[string]vector.Vector{}
	for _, c := range changed {
		count[FoldKey(c.path)] = 0
	}
	for p, e := range prev.Entries {
		k := FoldKey(p)
		n, ok := count[k]
		if !ok {
			continue
		}
		count[k] = max(n, e.Vector.Get(key))
		if next.Entries[p].Deleted {
			gone[k] = vector.Merge(gone[k], e.Vector)
		}
	}
	// What was made counts last, so a rename is newer than the delete that
	// is its other half.
	sort.Slice(changed, func(i, j int) bool {
		if changed[i].made != changed[j].made {
			return changed[j].made
		}
		return changed[i].path < changed[j].path
	})
	for _, c := range changed {
		k := FoldKey(c.path)
		e := next.Entries[c.path]
		v := vector.Clone(e.Vector)
		if c.made {
			v = vector.Merge(v, gone[k])
		}
		count[k]++
		v[key] = count[k]
		e.Vector = v
		next.Entries[c.path] = e
	}
}

// underAny reports whether p or one of its parent folders is in set. "."
// covers everything.
func underAny(set map[string]bool, p string) bool {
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

// evolve is old as the scan found it now. A new version records deviceID as
// the device that made it and bumps key in its vector.
func evolve(old Entry, s ScanItem, deviceID, key string) Entry {
	old.Ignored = false
	if s.Incomplete {
		old.Incomplete = true
		return old
	}
	if old.Deleted {
		// Bumped past the tombstone, so the new file wins over the delete.
		e := newFromScan(s, deviceID, key)
		e.Vector = vector.Clone(old.Vector).Bump(key)
		return e
	}
	if s.Hash == old.Hash && s.Kind == old.Kind && s.Exec == old.Exec {
		old.Incomplete = false
		old.Size = s.Size
		old.Parts = s.Parts
		return old
	}
	old.Kind = s.Kind
	old.Hash = s.Hash
	old.Size = s.Size
	old.Deleted = false
	old.Incomplete = false
	old.Parts = s.Parts
	old.Meta = Meta{Exec: s.Exec, MTime: s.MTime, By: deviceID}
	old.Vector = vector.Clone(old.Vector).Bump(key)
	return old
}

func newFromScan(s ScanItem, deviceID, key string) Entry {
	e := Entry{
		Path:       s.Path,
		Kind:       s.Kind,
		Hash:       s.Hash,
		Size:       s.Size,
		Incomplete: s.Incomplete,
		Parts:      s.Parts,
		Vector:     vector.New(),
	}
	if !s.Incomplete {
		e.Vector = e.Vector.Bump(key)
		e.Meta = Meta{Exec: s.Exec, MTime: s.MTime, By: deviceID}
	}
	return e
}

func SortedPaths(idx *Index) []string {
	var keys []string
	for k := range idx.Entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
