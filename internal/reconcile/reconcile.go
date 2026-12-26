package reconcile

import (
	"cmp"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/BITS-Freeware/zSynk/internal/vector"
)

type Kind string

const (
	KindFile    Kind = "file"
	KindPackage Kind = "package"
	// KindDir is a folder. It carries no content: its entry says only that
	// the folder exists, or was deleted, and its version changes when it's
	// made or deleted, not when what it holds changes.
	KindDir Kind = "dir"
)

// IsFolder reports whether entries of kind k are folders on disk: plain
// folders and packages.
func (k Kind) IsFolder() bool { return k == KindDir || k == KindPackage }

// Entry is one path in a folder index. Deleted entries are tombstones.
type Entry struct {
	Path    string        `json:"path"`
	Kind    Kind          `json:"kind"`
	Hash    string        `json:"hash,omitempty"`
	Size    int64         `json:"size,omitempty"`
	Deleted bool          `json:"deleted,omitempty"`
	Vector  vector.Vector `json:"vector"`
	// Incomplete means this device could not confirm the path (iCloud
	// placeholder, permission error). It must never be treated as a delete.
	Incomplete bool `json:"incomplete,omitempty"`
	// Ignored means the library ignored this path here when it was last
	// scanned, so its being missing since says nothing: a person may ignore
	// a folder to take it off this device. It's set only along with
	// Incomplete, and until a scan finds the path again. Once the path
	// isn't ignored any more, a peer's copy comes back (decision 0015).
	Ignored bool `json:"ignored,omitempty"`
	// Parts are interior blob hashes for packages. Regular files leave this empty.
	Parts []string `json:"parts,omitempty"`
	Meta
}

// Meta is what a version carries besides its content.
type Meta struct {
	// Exec is whether a file is executable. Changing it makes a new
	// version.
	Exec bool `json:"exec,omitempty"`
	// MTime is the modification time, in Unix nanoseconds, on the device
	// that made the version; zero if unknown. Changing only the time
	// doesn't make a new version, so a touch doesn't sync.
	MTime int64 `json:"mtime,omitempty"`
	// By is the device that made the version.
	By string `json:"by,omitempty"`
}

type Index struct {
	FolderID string           `json:"folderId"`
	DeviceID string           `json:"deviceId"`
	Entries  map[string]Entry `json:"entries"`
	// Folds is set when the volume the library is on folds case: then paths
	// that differ only in case are one file, so the index holds at most one
	// of them that isn't deleted.
	Folds bool `json:"folds,omitempty"`
}

// FoldKey folds a slash-separated path the way a case-folding file system
// does: names that differ only in case share a key. It isn't a full
// Unicode answer: a volume that also folds normalization can hold two
// spellings of one name with different keys. But it covers the common APFS
// case, and apply catches what this misses before a file is replaced.
func FoldKey(p string) string { return strings.ToLower(p) }

// Name is what an index holds under one name, whatever its case.
type Name struct {
	// Live is the path that isn't deleted, or "".
	Live string
	// Seen merges the versions of every path, deletes included.
	Seen vector.Vector
}

// Named returns what idx holds under the names of the paths given, by
// FoldKey. It's for a library on a volume that folds case. Elsewhere paths
// that differ in case are files of their own.
func (idx *Index) Named(paths ...string) map[string]Name {
	out := make(map[string]Name, len(paths))
	for _, p := range paths {
		out[FoldKey(p)] = Name{}
	}
	for p, e := range idx.Entries {
		k := FoldKey(p)
		n, ok := out[k]
		if !ok {
			continue
		}
		if !e.Deleted && !e.Incomplete {
			n.Live = p
		}
		n.Seen = vector.Merge(n.Seen, e.Vector)
		out[k] = n
	}
	return out
}

type OpKind int

const (
	OpSet OpKind = iota
	OpDelete
	OpConflict
	OpMergeVector
)

type Op struct {
	Kind          OpKind
	Path          string
	KindFile      Kind
	Hash          string
	Size          int64
	Deleted       bool
	Vector        vector.Vector
	ConflictPath  string
	ConflictKind  Kind
	ConflictHash  string
	ConflictSize  int64
	Parts         []string
	ConflictParts []string
	Meta          Meta
	ConflictMeta  Meta
	// ConflictVector is the version the conflict copy gets at ConflictPath.
	// It's the copy's own, not the original path's (see CopyVector).
	ConflictVector vector.Vector
}

func (k OpKind) String() string {
	switch k {
	case OpSet:
		return "set"
	case OpDelete:
		return "delete"
	case OpConflict:
		return "conflict"
	case OpMergeVector:
		return "merge-vector"
	default:
		return "unknown"
	}
}

func NewIndex(folderID, deviceID string) *Index {
	return &Index{FolderID: folderID, DeviceID: deviceID, Entries: map[string]Entry{}}
}

func (idx *Index) List() []Entry {
	if idx == nil {
		return nil
	}
	out := make([]Entry, 0, len(idx.Entries))
	for _, e := range idx.Entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func (idx *Index) Get(path string) (Entry, bool) {
	e, ok := idx.Entries[path]
	return e, ok
}

// Reconcile computes operations this device must apply to converge with remote.
// It never invents deletes from missing remote entries: tombstones must be explicit.
// Concurrent edits produce a winner at the original path, the same on every
// peer, plus a conflict copy named from the losing hash so both peers create
// the same files.
func Reconcile(local, remote *Index) []Op {
	if local == nil {
		local = NewIndex("", "")
	}
	if remote == nil {
		remote = NewIndex("", "")
	}
	paths := map[string]struct{}{}
	for p := range local.Entries {
		paths[p] = struct{}{}
	}
	for p := range remote.Entries {
		paths[p] = struct{}{}
	}
	keys := make([]string, 0, len(paths))
	for p := range paths {
		keys = append(keys, p)
	}
	sort.Strings(keys)

	var ops []Op
	for _, p := range keys {
		l, hasL := local.Entries[p]
		r, hasR := remote.Entries[p]
		if !hasR {
			continue // remote didn't mention it; we may push it, we do not delete it
		}
		if r.Incomplete {
			continue
		}
		if hasL && l.Incomplete {
			if l.Ignored && !r.Deleted {
				// Ignored until now and not on this device: not a delete,
				// so the peer's version comes back.
				ops = append(ops, set(r, vector.Merge(l.Vector, r.Vector)))
			}
			continue
		}
		if op, ok := reconcilePair(l, hasL, r); ok {
			ops = append(ops, op)
		}
	}
	return placeCopies(ops, local, remote)
}

// placeCopies settles where the losing version of each conflict in ops is
// kept, and as which version. A conflict name comes from the content, so
// the same one comes up again when the same content loses again, and by
// then a person may have edited the copy there, deleted it, or renamed it
// back over the original, here or on the peer. An edited copy keeps its
// name, and the losing version takes a longer one. Otherwise the copy
// takes the name, in a version newer than any delete of it, and replaces
// the op on that path: a delete made before this conflict must not remove
// what is now the losing version's only copy.
//
// Both devices see the same two indexes, so they place the copy alike.
func placeCopies(ops []Op, local, remote *Index) []Op {
	at := make(map[string]int, len(ops))
	var names []string
	for i, op := range ops {
		at[op.Path] = i
		if op.Kind == OpConflict {
			names = append(names, ConflictPaths(op.Path, op.ConflictHash)...)
		}
	}
	if len(names) == 0 {
		return ops
	}
	// A copy may have its name in another case, as when the file it's a copy
	// of had its own changed since.
	var here, there map[string]Name
	if local.Folds {
		here, there = local.Named(names...), remote.Named(names...)
	}
	drop := map[int]bool{}
	for i := range ops {
		op := &ops[i]
		if op.Kind != OpConflict {
			continue
		}
		placed := false
		for _, name := range ConflictPaths(op.Path, op.ConflictHash) {
			ours, theirs := here[FoldKey(name)], there[FoldKey(name)]
			name = cmp.Or(ours.Live, theirs.Live, name)
			j, changes := at[name]
			if changes && ops[j].Kind == OpConflict {
				continue
			}
			l, r := local.Entries[name], remote.Entries[name]
			hash, kind, live := l.Hash, l.Kind, l.Path != "" && !l.Deleted && !l.Incomplete
			if changes {
				switch ops[j].Kind {
				case OpSet:
					hash, kind, live = ops[j].Hash, ops[j].KindFile, true
				case OpDelete:
					live = false
				}
			}
			if live && (hash != op.ConflictHash || kind != op.ConflictKind) {
				continue
			}
			op.ConflictPath = name
			op.ConflictVector = vector.Merge(l.Vector, r.Vector)
			if !live || len(op.ConflictVector) == 0 {
				// Newer than any delete of the name, in whichever case.
				seen := vector.Merge(ours.Seen, theirs.Seen)
				op.ConflictVector = CopyVector(vector.Merge(op.ConflictVector, seen), op.ConflictHash)
			}
			if changes {
				drop[j] = true
			}
			placed = true
			break
		}
		if !placed {
			// Every name holds something else. Both versions stay where
			// they are, rather than one losing its only copy.
			drop[i] = true
		}
	}
	out := ops[:0]
	for i, op := range ops {
		if !drop[i] {
			out = append(out, op)
		}
	}
	return out
}

// CopyVector is the version of a conflict copy of the content hash, made
// at a path whose versions so far are v. A copy is a file of its own, so
// its versions count under a key of its own rather than carry the original
// path's: those would seem to supersede an edit someone made to the copy.
// The key comes from the content, so every device that makes the copy
// makes the same version, and a delete recorded in v is older than it.
func CopyVector(v vector.Vector, hash string) vector.Vector {
	return v.Bump("conflict-" + hash[:min(len(hash), 16)])
}

func reconcilePair(l Entry, hasL bool, r Entry) (Op, bool) {
	if !hasL {
		if r.Deleted {
			// Nothing to delete, but the record is kept and passed on. A
			// device without it can't tell an old version from one newer
			// than the delete, or make a conflict copy that outlives it.
			return Op{Kind: OpMergeVector, Path: r.Path, KindFile: r.Kind, Hash: r.Hash, Size: r.Size, Deleted: true, Vector: vector.Clone(r.Vector), Meta: r.Meta}, true
		}
		return set(r, vector.Clone(r.Vector)), true
	}

	if l.Deleted && r.Deleted {
		merged := vector.Merge(l.Vector, r.Vector)
		if !vector.Equal(merged, l.Vector) {
			return Op{Kind: OpMergeVector, Path: l.Path, KindFile: l.Kind, Deleted: true, Vector: merged}, true
		}
		return Op{}, false
	}

	if r.Deleted && !l.Deleted {
		if vector.Dominates(r.Vector, l.Vector) {
			return Op{Kind: OpDelete, Path: l.Path, KindFile: l.Kind, Hash: l.Hash, Size: l.Size, Vector: vector.Clone(r.Vector), Meta: r.Meta}, true
		}
		if vector.Concurrent(r.Vector, l.Vector) {
			// Concurrent delete vs edit: keep the bytes. Never lose a write.
			merged := vector.Merge(l.Vector, r.Vector)
			return Op{Kind: OpMergeVector, Path: l.Path, KindFile: l.Kind, Hash: l.Hash, Size: l.Size, Vector: merged}, true
		}
		return Op{}, false
	}

	if l.Deleted && !r.Deleted {
		if vector.Dominates(l.Vector, r.Vector) {
			return Op{}, false
		}
		return set(r, vector.Merge(l.Vector, r.Vector)), true
	}

	// Both have live content.
	merged := vector.Merge(l.Vector, r.Vector)
	sameContent := l.Hash == r.Hash && l.Kind == r.Kind
	if sameContent && l.Exec == r.Exec {
		if !vector.Equal(merged, l.Vector) {
			return Op{Kind: OpMergeVector, Path: l.Path, KindFile: l.Kind, Hash: l.Hash, Size: l.Size, Vector: merged}, true
		}
		return Op{}, false
	}

	if vector.Dominates(r.Vector, l.Vector) {
		return set(r, vector.Clone(r.Vector)), true
	}
	if vector.Dominates(l.Vector, r.Vector) {
		return Op{}, false
	}

	// Concurrent versions. Every peer picks the same winner.
	localWins := wins(l, r)
	win, lose := r, l
	if localWins {
		win, lose = l, r
	}
	if sameContent {
		// Only the executable bit differs, so there's nothing to keep a
		// copy of.
		if !localWins {
			return set(r, merged), true
		}
		if vector.Equal(merged, l.Vector) {
			return Op{}, false
		}
		return Op{Kind: OpMergeVector, Path: l.Path, KindFile: l.Kind, Hash: l.Hash, Size: l.Size, Vector: merged}, true
	}
	return Op{
		Kind:          OpConflict,
		Path:          l.Path,
		KindFile:      win.Kind,
		Hash:          win.Hash,
		Size:          win.Size,
		Vector:        merged,
		ConflictPath:  ConflictPath(l.Path, lose.Hash),
		ConflictKind:  lose.Kind,
		ConflictHash:  lose.Hash,
		ConflictSize:  lose.Size,
		Parts:         win.Parts,
		ConflictParts: lose.Parts,
		Meta:          win.Meta,
		ConflictMeta:  lose.Meta,
	}, true
}

// set is the op that gives this device r's version, with vector v.
func set(r Entry, v vector.Vector) Op {
	return Op{Kind: OpSet, Path: r.Path, KindFile: r.Kind, Hash: r.Hash, Size: r.Size, Vector: v, Parts: r.Parts, Meta: r.Meta}
}

// wins reports whether version a wins over a concurrent version b. A
// folder wins over a file or package: what it holds is named under it, so
// it can't move to a conflict name, and the file can. Otherwise the one
// modified later wins, as the edit an app most likely shows; the time only
// picks the winner, it never decides which version is newer. Ties go to
// the device ID that sorts last, then to the smaller hash, so the order is
// total and every peer picks the same winner.
func wins(a, b Entry) bool {
	switch {
	case (a.Kind == KindDir) != (b.Kind == KindDir):
		return a.Kind == KindDir
	case a.MTime != b.MTime:
		return a.MTime > b.MTime
	case a.By != b.By:
		return a.By > b.By
	case a.Hash != b.Hash:
		return a.Hash < b.Hash
	case a.Kind != b.Kind:
		return a.Kind < b.Kind
	}
	return a.Exec && !b.Exec
}

// ConflictPath is where the version of orig whose content is loserHash is
// kept when it loses a conflict: the original path and the start of the
// hash, so every peer uses the same name.
func ConflictPath(orig, loserHash string) string {
	return conflictPath(orig, loserHash, 8)
}

// ConflictPaths lists the names a conflict copy may take, in order: each
// after the first is for when the one before holds something else.
func ConflictPaths(orig, loserHash string) []string {
	return []string{conflictPath(orig, loserHash, 8), conflictPath(orig, loserHash, 16), conflictPath(orig, loserHash, 64)}
}

// maxName is the longest file name, in bytes, that every common file
// system takes.
const maxName = 255

func conflictPath(orig, loserHash string, digits int) string {
	dir, name := path.Split(orig)
	ext := path.Ext(name)
	mark := ".synk-conflict-" + loserHash[:min(len(loserHash), digits)]
	if len(mark)+len(ext) > maxName {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	if room := maxName - len(mark) - len(ext); len(stem) > room {
		// Cut between characters, never inside one.
		for room > 0 && !utf8.RuneStart(stem[room]) {
			room--
		}
		stem = stem[:room]
	}
	return dir + stem + mark + ext
}

func IsConflictName(rel string) bool {
	return strings.Contains(filepath.Base(rel), ".synk-conflict-")
}
