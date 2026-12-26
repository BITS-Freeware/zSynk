// Package apply changes files in a library to match reconciled ops.
//
// Every file operation goes through an os.Root on the library, so no path
// can leave it. Changes are staged in <library>/.synk/staging/<owner>, on
// the same volume as their destination, where owner names the data folder
// applying them, and journaled so a crash is either finished or rolled back. Nothing is replaced or deleted unless it still matches
// the index and a vault snapshot of it succeeded.
package apply

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/atomicfile"
	"github.com/BITS-Freeware/zSynk/internal/blob"
	"github.com/BITS-Freeware/zSynk/internal/fsmeta"
	"github.com/BITS-Freeware/zSynk/internal/ignore"
	"github.com/BITS-Freeware/zSynk/internal/journal"
	"github.com/BITS-Freeware/zSynk/internal/packages"
	"github.com/BITS-Freeware/zSynk/internal/reconcile"
	"github.com/BITS-Freeware/zSynk/internal/safepath"
	"github.com/BITS-Freeware/zSynk/internal/vault"
	"github.com/BITS-Freeware/zSynk/internal/vector"
)

// MinFree is left free on each volume Synk writes to.
const MinFree = 64 * 1024 * 1024

const stagingDir = safepath.SynkDir + "/staging"

var (
	// ErrChangedSinceScan means the destination no longer matches the index.
	// Applying the op could destroy an edit no device has seen, so it's
	// skipped. The next scan records the edit and the next sync resolves it,
	// with a conflict copy if needed.
	ErrChangedSinceScan = errors.New("apply: destination changed since the last scan")
	ErrNoMarker         = errors.New("apply: library has no .synk directory")
	// ErrNotADir means a folder on the way to a path is a symlink or a file
	// here but a folder on the peer. Synk never follows links: writing
	// through one puts content where the scanner doesn't look.
	ErrNotADir = errors.New("apply: a folder on the path is a symlink or a file on this device")
	// ErrOtherVolume means a folder on the way to a path, or the path
	// itself, is another volume mounted in the library. A scan leaves those
	// out, so apply does too: content written there would vanish when the
	// volume unmounts, and the next scan would read that as a delete.
	ErrOtherVolume = errors.New("apply: a folder on the path is another volume on this device")
	// ErrFolderNotEmpty means a folder a peer deleted, or replaced with a
	// file, still holds something here. A folder is only ever removed
	// empty, so it stays, and the change waits for the next sync.
	ErrFolderNotEmpty = errors.New("apply: the folder still holds files on this device")
	// ErrFileOnPath means a folder on the way to a path is a file or
	// package in this device's index. That happens when a file here
	// replaced a folder that a peer added something to: the peer keeps its
	// folder, which then becomes the newer version, and the path arrives
	// once the folder is here. Until then it waits.
	ErrFileOnPath = errors.New("apply: a folder on the path is a file or package here")
	errJournal    = errors.New("apply: journal write failed")
)

type Env struct {
	Root     string
	FolderID string
	Store    *blob.Store
	Vault    *vault.Vault
	Journal  *journal.Log
	root     *os.Root
	ig       *ignore.Matcher
	// execBits is whether the library's file system keeps executable bits.
	execBits bool
	// volume is the file system the library's root is on, if known.
	volume      uint64
	volumeKnown bool
	// stageRoot is the owner's folder in the library's staging.
	stageRoot string
	// MassDelete names the paths whose deletes the user confirmed as part
	// of a mass delete. Their vault copies are held until the user
	// releases them (decision 0021).
	MassDelete map[string]bool
}

// Open prepares to apply changes to the library at libRoot for the data
// folder named owner, whose journal is j. The library must already contain
// its .synk directory; Open never creates it, because an empty mount point
// that gained a marker would look like a library whose files were all
// deleted.
//
// Owner keeps each data folder's staging apart, so recovery never removes
// staging another data folder's journal still counts on (the audit's E14):
// it's ValidOwner, and stays the same for a data folder from one run to the
// next.
func Open(libRoot, folderID, owner string, store *blob.Store, v *vault.Vault, j *journal.Log) (*Env, error) {
	if !ValidOwner(owner) {
		return nil, fmt.Errorf("apply: invalid owner %q", owner)
	}
	r, err := os.OpenRoot(libRoot)
	if err != nil {
		return nil, err
	}
	if st, err := r.Lstat(safepath.SynkDir); err != nil || !st.IsDir() {
		_ = r.Close()
		return nil, fmt.Errorf("%w: %s", ErrNoMarker, libRoot)
	}
	stageRoot := path.Join(stagingDir, owner)
	if err := r.MkdirAll(stageRoot, 0o700); err != nil {
		_ = r.Close()
		return nil, err
	}
	e := &Env{
		Root: libRoot, FolderID: folderID, Store: store, Vault: v, Journal: j,
		root: r, ig: ignore.Compile(ignore.GlobalPatterns()), execBits: fsmeta.ExecBits(libRoot),
		stageRoot: stageRoot,
	}
	if st, err := r.Stat("."); err == nil {
		e.volume, e.volumeKnown = volumeOf(st)
	}
	return e, nil
}

func (e *Env) Close() error { return e.root.Close() }

// Recover finishes or rolls back this library's transactions that a crash
// interrupted, then removes the owner's staging that no open transaction
// needs. Staging of other owners, and staging versions before owners left
// in .synk/staging itself, stay: their journals aren't this one, so nothing
// here can tell whether they're still needed. Run it before the library is
// scanned: a half-swapped package would otherwise scan as deleted.
func (e *Env) Recover() error {
	for _, r := range e.Journal.Incomplete(e.FolderID) {
		if err := e.recoverOne(r); err != nil {
			return err
		}
	}
	if e.Journal.Damaged() > 0 {
		// A lost line may have been the one that said a transaction was
		// still open; what it staged stays until the user looks.
		return nil
	}
	ents, err := fs.ReadDir(e.root.FS(), e.stageRoot)
	if err != nil {
		return err
	}
	for _, d := range ents {
		if e.Journal.Finished(d.Name()) {
			if err := e.root.RemoveAll(path.Join(e.stageRoot, d.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidOwner reports whether owner can name a data folder's staging: 16 to
// 64 lowercase hex digits.
func ValidOwner(owner string) bool {
	if len(owner) < 16 || len(owner) > 64 {
		return false
	}
	_, err := hex.DecodeString(owner)
	return err == nil && strings.ToLower(owner) == owner
}

// stagedAt reports whether a journal record's staging is where this
// library stages transaction tx: in an owner's folder, or, for records
// from before owners, in .synk/staging itself.
func stagedAt(staging, tx string) bool {
	dir, name := path.Split(staging)
	if name != tx {
		return false
	}
	dir = strings.TrimSuffix(dir, "/")
	if dir == stagingDir {
		return true
	}
	parent, owner := path.Split(dir)
	return strings.TrimSuffix(parent, "/") == stagingDir && ValidOwner(owner)
}

func (e *Env) recoverOne(r journal.Record) error {
	stage := r.Staging
	if !validTx(r.ID) || !stagedAt(stage, r.ID) || safepath.Check(r.Path) != nil {
		// Older versions staged outside the library. Leave what they left;
		// the vault has a snapshot of anything they had started to replace.
		return e.log(r.ID, journal.StatusAborted, r.Op, r.Path, "", "not recovered: unrecognized staging")
	}
	if r.Status == journal.StatusPrepared && r.Op == "set" && !e.exists(path.Join(stage, "new")) {
		// The new content was moved into place before the crash.
		if err := e.root.RemoveAll(stage); err != nil {
			return err
		}
		return e.log(r.ID, journal.StatusCommitted, r.Op, r.Path, "", "finished after a crash")
	}
	if err := e.restore(r.Path, stage); err != nil {
		return err
	}
	if err := e.root.RemoveAll(stage); err != nil {
		return err
	}
	return e.log(r.ID, journal.StatusAborted, r.Op, r.Path, "", "rolled back after a crash")
}

// restore moves a destination that was set aside back into place, unless
// something new has appeared there since.
func (e *Env) restore(rel, stage string) error {
	old := path.Join(stage, "old")
	if !e.exists(old) || e.exists(rel) {
		return nil
	}
	err := rename(e.root, old, rel, renameNew)
	switch {
	case errors.Is(err, fs.ErrExist):
		return nil
	case errors.Is(err, errNoRename):
		return e.root.Rename(old, rel)
	}
	return err
}

// Apply makes the library match ops and records each applied op in idx. Ops
// whose destination changed since the scan are skipped and returned in
// deferred. Other per-op failures don't stop the batch; they're joined into
// err. A journal failure stops it.
func (e *Env) Apply(ops []reconcile.Op, idx *reconcile.Index) (deferred []string, err error) {
	if err := e.checkSpace(ops, idx); err != nil {
		return nil, err
	}
	var errs []error
	for _, op := range ordered(ops, idx) {
		err := e.applyOne(op, idx)
		switch {
		case err == nil:
		case errors.Is(err, ErrChangedSinceScan), errors.Is(err, ErrFolderNotEmpty), errors.Is(err, ErrFileOnPath):
			deferred = append(deferred, op.Path)
		case errors.Is(err, errJournal):
			return deferred, errors.Join(append(errs, err)...)
		default:
			errs = append(errs, fmt.Errorf("%s: %w", op.Path, err))
		}
	}
	return deferred, errors.Join(errs...)
}

// ordered puts new content first and deletes after it, so a batch that
// stops partway never leaves a rename with the file only in the vault.
// Folders are deleted after what they held, the deepest first, and a
// folder is replaced with a file or package last, once the deletes have
// emptied it.
func ordered(ops []reconcile.Op, idx *reconcile.Index) []reconcile.Op {
	phase := func(op reconcile.Op) int {
		switch op.Kind {
		case reconcile.OpSet, reconcile.OpConflict:
			if cur, live := liveEntry(idx, op.Path); live && cur.Kind == reconcile.KindDir && op.KindFile != reconcile.KindDir {
				return 3
			}
			return 0
		case reconcile.OpDelete:
			if op.KindFile == reconcile.KindDir {
				return 2
			}
			return 1
		default:
			return 4
		}
	}
	out := append([]reconcile.Op(nil), ops...)
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := phase(out[i]), phase(out[j])
		if pi == 2 && pj == 2 {
			// A path sorts after the folders above it.
			return out[i].Path > out[j].Path
		}
		return pi < pj
	})
	return out
}

// diskAvailable and sameVolume measure the disks, and volumeOf names the
// file system a file is on; tests replace them.
var (
	diskAvailable = atomicfile.DiskAvailable
	sameVolume    = atomicfile.SameVolume
	volumeOf      = fsmeta.Volume
)

func (e *Env) checkSpace(ops []reconcile.Op, idx *reconcile.Index) error {
	var incoming, snapshots uint64
	for _, op := range ops {
		if op.Kind == reconcile.OpSet || op.Kind == reconcile.OpConflict {
			incoming = addSize(addSize(incoming, sizeOf(op.Size)), sizeOf(op.ConflictSize))
		}
		if op.Kind != reconcile.OpMergeVector {
			if cur, ok := idx.Entries[op.Path]; ok && !cur.Deleted {
				snapshots = addSize(snapshots, sizeOf(cur.Size))
			}
		}
	}
	// When a disk's free space can't be read, nothing is written: a
	// change that might fill the disk waits for the next sync.
	free, err := diskAvailable(e.Root)
	if err != nil {
		return fmt.Errorf("apply: the free space in the library can't be read: %w", err)
	}
	if sameVolume(e.Root, e.Vault.Root) {
		if need := addSize(addSize(incoming, snapshots), MinFree); free < need {
			return fmt.Errorf("apply: not enough free space (have %d, need %d for new content and snapshots, plus %d reserve)", free, addSize(incoming, snapshots), MinFree)
		}
		return nil
	}
	if free < addSize(incoming, MinFree) {
		return fmt.Errorf("apply: not enough free space in the library (have %d, need %d plus %d reserve)", free, incoming, MinFree)
	}
	vfree, err := diskAvailable(e.Vault.Root)
	if err != nil {
		return fmt.Errorf("apply: the free space for vault snapshots can't be read: %w", err)
	}
	if vfree < addSize(snapshots, MinFree) {
		return fmt.Errorf("apply: not enough free space for vault snapshots (have %d, need %d plus %d reserve)", vfree, snapshots, MinFree)
	}
	return nil
}

// addSize adds b bytes to a, stopping at the largest uint64 rather than
// wrapping around to a small total that would fit.
func addSize(a, b uint64) uint64 {
	if sum := a + b; sum >= a {
		return sum
	}
	return math.MaxUint64
}

// sizeOf is an index entry's size in bytes. A negative size, which no
// index holds, counts as the most there is.
func sizeOf(n int64) uint64 {
	if n < 0 {
		return math.MaxUint64
	}
	return uint64(n)
}

func (e *Env) applyOne(op reconcile.Op, idx *reconcile.Index) error {
	if err := safepath.Check(op.Path); err != nil {
		return fmt.Errorf("apply: %q: %w", op.Path, err)
	}
	if op.Kind == reconcile.OpSet || op.Kind == reconcile.OpConflict {
		if fileOnPath(idx, op.Path) {
			return ErrFileOnPath
		}
	}
	if op.Kind == reconcile.OpSet || op.Kind == reconcile.OpDelete {
		// An op replaces or deletes the version it was made for. If an op
		// before it in the batch gave the path another version, such as a
		// conflict copy, this one doesn't cover it.
		if cur, live := liveEntry(idx, op.Path); live && !vector.Equal(op.Vector, cur.Vector) && !vector.Dominates(op.Vector, cur.Vector) {
			return ErrChangedSinceScan
		}
	}
	switch op.Kind {
	case reconcile.OpMergeVector:
		ent, ok := idx.Entries[op.Path]
		if !ok && !op.Deleted {
			return nil
		}
		if !ok {
			// A delete of a path this device never had.
			ent = reconcile.Entry{Path: op.Path, Kind: op.KindFile, Hash: op.Hash, Size: op.Size, Deleted: true, Meta: op.Meta}
		}
		ent.Vector = op.Vector
		idx.Entries[op.Path] = ent
		return nil
	case reconcile.OpDelete:
		return e.applyDelete(op, idx)
	case reconcile.OpSet:
		return e.applySetOrCollision(op.Path, target{op.KindFile, op.Hash, op.Size, op.Meta}, op, idx)
	case reconcile.OpConflict:
		if err := safepath.Check(op.ConflictPath); err != nil {
			return fmt.Errorf("apply: %q: %w", op.ConflictPath, err)
		}
		kind := op.ConflictKind
		if kind == "" {
			kind = op.KindFile
		}
		// The losing version gets its conflict copy before the winner can
		// replace it at the original path.
		lose := reconcile.Op{Kind: reconcile.OpSet, Path: op.ConflictPath, KindFile: kind, Hash: op.ConflictHash, Size: op.ConflictSize, Vector: op.ConflictVector}
		if err := e.applySet(lose.Path, target{kind, op.ConflictHash, op.ConflictSize, op.ConflictMeta}, lose, idx); err != nil {
			return err
		}
		return e.applySet(op.Path, target{op.KindFile, op.Hash, op.Size, op.Meta}, op, idx)
	default:
		return fmt.Errorf("apply: unknown op %s", op.Kind)
	}
}

type target struct {
	kind reconcile.Kind
	hash string
	size int64
	meta reconcile.Meta
}

// applySetOrCollision writes want at rel, unless the file rel names on this
// volume is one another index entry already holds, which is how a case- or
// normalization-folding volume shows two spellings of one name. Writing
// there would replace that file without a snapshot, so the content becomes
// a conflict copy instead, and the file that is already there stays.
func (e *Env) applySetOrCollision(rel string, want target, op reconcile.Op, idx *reconcile.Index) error {
	if err := e.checkParents(rel); err != nil {
		return err
	}
	if _, live := liveEntry(idx, rel); !live && want.kind != reconcile.KindDir {
		if st, exists, err := e.lstat(rel); err == nil && exists {
			if claim := e.claimedBy(rel, st, idx); claim != "" {
				return e.applyConflictCopy(rel, want, false, idx, "whose name is taken by another file on this device")
			}
		}
	}
	return e.applySet(rel, want, op, idx)
}

// claimedBy returns the live index path whose file is the one rel resolves
// to: the same file by identity, not just by name. Candidates are the
// entries whose name differs only in case from rel's.
func (e *Env) claimedBy(rel string, st fs.FileInfo, idx *reconcile.Index) string {
	dir, base := path.Split(rel)
	for p, ent := range idx.Entries {
		if p == rel || ent.Deleted || ent.Incomplete {
			continue
		}
		pdir, pbase := path.Split(p)
		if !strings.EqualFold(pdir, dir) || !strings.EqualFold(pbase, base) {
			continue
		}
		cst, exists, err := e.lstat(p)
		if err != nil || !exists {
			continue
		}
		if os.SameFile(st, cst) {
			return p
		}
	}
	return ""
}

// applyConflictCopy stores want at a conflict name for rel, leaving what
// rel would have replaced in place; why says what that is. It is journaled
// like a set. A name that holds other content, such as a copy someone
// edited, is left alone for the next one.
//
// only says that no path will keep want's content otherwise, here or on
// the peer it came from: then a copy already there gets a new version, so
// that a delete of it made before now doesn't take it away. Without only,
// the peer keeps the content at rel, the same op comes again at each sync,
// and it finds the copy there, or deleted by the user, and does nothing.
func (e *Env) applyConflictCopy(rel string, want target, only bool, idx *reconcile.Index, why string) error {
	dst := ""
	var seen vector.Vector
	names := reconcile.ConflictPaths(rel, want.hash)
	var here map[string]reconcile.Name
	if idx.Folds {
		here = idx.Named(names...)
	}
	for _, name := range names {
		named := here[reconcile.FoldKey(name)]
		name = cmp.Or(named.Live, name)
		ent, live := liveEntry(idx, name)
		same := ent.Hash == want.hash && ent.Kind == want.kind
		if live && !same {
			continue
		}
		if same && !only && (live || ent.Deleted) {
			return nil
		}
		if live {
			ent.Vector = reconcile.CopyVector(ent.Vector, want.hash)
			idx.Entries[name] = ent
			return nil
		}
		dst, seen = name, vector.Merge(ent.Vector, named.Seen)
		break
	}
	if dst == "" {
		return fmt.Errorf("apply: every conflict name for %s is taken", rel)
	}
	if err := e.checkParents(dst); err != nil {
		return err
	}
	if _, exists, err := e.lstat(dst); err != nil || exists {
		// New since the scan.
		return errOr(err, ErrChangedSinceScan)
	}
	op := reconcile.Op{Vector: reconcile.CopyVector(seen, want.hash)}
	tx := newTx()
	stage := path.Join(e.stageRoot, tx)
	if err := e.log(tx, journal.StatusStarted, "set", dst, want.hash, "kept beside "+rel+", "+why); err != nil {
		return err
	}
	if err := e.root.Mkdir(stage, 0o700); err != nil {
		return e.rollback(tx, "set", dst, stage, err)
	}
	parts, err := e.stage(path.Join(stage, "new"), want)
	if err != nil {
		return e.rollback(tx, "set", dst, stage, err)
	}
	if err := e.log(tx, journal.StatusPrepared, "set", dst, want.hash, ""); err != nil {
		return err
	}
	if err := e.swap(dst, stage, nil); err != nil {
		return e.rollback(tx, "set", dst, stage, err)
	}
	if err := e.log(tx, journal.StatusCommitted, "set", dst, want.hash, why); err != nil {
		return err
	}
	_ = e.root.RemoveAll(stage)
	e.record(idx, dst, want, parts, op)
	return nil
}

func (e *Env) applySet(rel string, want target, op reconcile.Op, idx *reconcile.Index) error {
	if err := e.checkParents(rel); err != nil {
		return err
	}
	cur, live := liveEntry(idx, rel)
	if live && cur.Hash == want.hash && cur.Kind == want.kind {
		// Already in place, as on the winning side of a conflict, or when
		// only the executable bit changed.
		st, exists, err := e.lstat(rel)
		if err != nil {
			return err
		}
		if !exists {
			return ErrChangedSinceScan
		}
		if ok, err := e.unchanged(rel, st, cur); err != nil || !ok {
			return errOr(err, ErrChangedSinceScan)
		}
		if err := e.setExec(rel, st, want); err != nil {
			return err
		}
		e.record(idx, rel, want, cur.Parts, op)
		return nil
	}
	if want.kind == reconcile.KindDir && !live {
		return e.makeFolder(rel, want, op, idx)
	}
	if live && cur.Kind == reconcile.KindDir {
		return e.replaceFolder(rel, want, op, idx)
	}

	tx := newTx()
	stage := path.Join(e.stageRoot, tx)
	if err := e.log(tx, journal.StatusStarted, "set", rel, want.hash, ""); err != nil {
		return err
	}
	if err := e.root.Mkdir(stage, 0o700); err != nil {
		return e.rollback(tx, "set", rel, stage, err)
	}
	parts, err := e.stage(path.Join(stage, "new"), want)
	if err != nil {
		return e.rollback(tx, "set", rel, stage, err)
	}

	st, exists, err := e.lstat(rel)
	if err != nil {
		return e.rollback(tx, "set", rel, stage, err)
	}
	if exists != live {
		// Created or deleted since the scan.
		return e.rollback(tx, "set", rel, stage, ErrChangedSinceScan)
	}
	var was *signature
	if exists {
		if was, err = e.snapshotUnchanged(rel, st, cur, "pre-overwrite"); err != nil {
			return e.rollback(tx, "set", rel, stage, err)
		}
	}
	if err := e.log(tx, journal.StatusPrepared, "set", rel, want.hash, ""); err != nil {
		return err
	}
	if err := e.swap(rel, stage, was); err != nil {
		return e.rollback(tx, "set", rel, stage, err)
	}
	if want.kind == reconcile.KindPackage {
		// Moving a folder to another parent can change its time, so the
		// package gets its time once it's in place.
		e.setTime(rel, want.meta)
	}
	if err := e.log(tx, journal.StatusCommitted, "set", rel, want.hash, ""); err != nil {
		return err
	}
	_ = e.root.RemoveAll(stage)
	e.record(idx, rel, want, parts, op)
	return nil
}

func (e *Env) applyDelete(op reconcile.Op, idx *reconcile.Index) error {
	rel := op.Path
	if err := e.checkParents(rel); err != nil {
		return err
	}
	cur, live := liveEntry(idx, rel)
	st, exists, err := e.lstat(rel)
	if err != nil {
		return err
	}
	if !exists {
		e.tombstone(idx, op, cur)
		return nil
	}
	if !live {
		return ErrChangedSinceScan
	}
	if cur.Kind == reconcile.KindDir {
		if !st.IsDir() {
			return ErrChangedSinceScan
		}
		if err := e.removeFolder(rel); err != nil {
			return err
		}
		e.tombstone(idx, op, cur)
		return nil
	}
	tx := newTx()
	stage := path.Join(e.stageRoot, tx)
	if err := e.log(tx, journal.StatusStarted, "delete", rel, cur.Hash, ""); err != nil {
		return err
	}
	if err := e.root.Mkdir(stage, 0o700); err != nil {
		return e.rollback(tx, "delete", rel, stage, err)
	}
	reason := "pre-delete"
	if e.MassDelete[rel] {
		reason = vault.ReasonMassDelete
	}
	was, err := e.snapshotUnchanged(rel, st, cur, reason)
	if err != nil {
		return e.rollback(tx, "delete", rel, stage, err)
	}
	if err := e.log(tx, journal.StatusPrepared, "delete", rel, cur.Hash, ""); err != nil {
		return err
	}
	// A rename is atomic even for a package; removing in place isn't.
	if err := e.setAside(rel, stage, was); err != nil {
		return e.rollback(tx, "delete", rel, stage, err)
	}
	_ = packages.SyncDir(e.root, path.Dir(rel))
	if err := e.log(tx, journal.StatusCommitted, "delete", rel, cur.Hash, ""); err != nil {
		return err
	}
	_ = e.root.RemoveAll(stage)
	e.tombstone(idx, op, cur)
	return nil
}

// snapshotUnchanged checks that rel still holds what the index recorded,
// keeps a vault snapshot of it, and checks that nothing changed while the
// snapshot was taken. Any failure means rel must not be replaced or deleted.
// It returns rel's signature, for whoever moves rel away to check that what
// they moved is what was kept.
func (e *Env) snapshotUnchanged(rel string, st fs.FileInfo, cur reconcile.Entry, reason string) (*signature, error) {
	before, err := e.signature(rel)
	if err != nil {
		return nil, err
	}
	if ok, err := e.unchanged(rel, st, cur); err != nil || !ok {
		return nil, errOr(err, ErrChangedSinceScan)
	}
	if err := e.snapshot(rel, st, cur.Hash, reason); err != nil {
		return nil, fmt.Errorf("apply: leaving %s in place because its vault snapshot failed: %w", rel, err)
	}
	after, err := e.signature(rel)
	if err != nil {
		return nil, err
	}
	if *after != *before {
		return nil, ErrChangedSinceScan
	}
	return after, nil
}

// unchanged reports whether rel still has the content the index recorded.
func (e *Env) unchanged(rel string, st fs.FileInfo, cur reconcile.Entry) (bool, error) {
	switch {
	case cur.Kind == reconcile.KindFile && st.Mode().IsRegular():
		if st.Size() != cur.Size {
			return false, nil
		}
		f, err := e.root.Open(rel)
		if err != nil {
			return false, err
		}
		defer f.Close()
		h, _, err := atomicfile.HashReader(f)
		return h == cur.Hash, err
	case cur.Kind == reconcile.KindDir:
		// A folder's entry records only that it's there.
		return st.IsDir(), nil
	case cur.Kind == reconcile.KindPackage && st.IsDir():
		sub, err := e.root.OpenRoot(rel)
		if err != nil {
			return false, err
		}
		defer sub.Close()
		_, raw, err := packages.BuildManifestFS(sub.FS(), e.ig)
		if err != nil {
			return false, err
		}
		return packages.HashManifest(raw) == cur.Hash, nil
	default:
		return false, nil
	}
}

// signature summarizes the attributes of a path, and of everything inside
// it if it's a directory, that change when anything is written.
type signature struct {
	top    fsmeta.Stat
	inside string
}

// moved is what of the signature a rename of the path leaves as it was. A
// rename can change the path's own ctime, and a directory's time and size
// go with where it is; anything new in it shows inside.
func (s signature) moved() signature {
	s.top.CTime = 0
	if s.top.Mode.IsDir() {
		s.top.MTime, s.top.Size = 0, 0
	}
	return s
}

func (e *Env) signature(rel string) (*signature, error) {
	st, err := e.root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	sig := &signature{top: fsmeta.FromInfo(st)}
	if !st.IsDir() {
		return sig, nil
	}
	var b strings.Builder
	err = fs.WalkDir(e.root.FS(), rel, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == rel {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s\x00%+v\n", strings.TrimPrefix(p, rel), fsmeta.FromInfo(fi))
		return nil
	})
	sig.inside = b.String()
	return sig, err
}

// holds reports whether rel is what was described, moved here since.
func (e *Env) holds(rel string, was *signature) bool {
	now, err := e.signature(rel)
	return err == nil && now.moved() == was.moved()
}

func (e *Env) snapshot(rel string, st fs.FileInfo, hash, reason string) error {
	if st.IsDir() {
		sub, err := e.root.OpenRoot(rel)
		if err != nil {
			return err
		}
		defer sub.Close()
		_, err = e.Vault.SnapshotTree(e.FolderID, rel, sub.FS(), hash, reason)
		return err
	}
	f, err := e.root.Open(rel)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = e.Vault.SnapshotFile(e.FolderID, rel, f, hash, reason)
	return err
}

// stage writes the target content at dst inside staging. For a package it
// returns the part hashes from the manifest.
func (e *Env) stage(dst string, want target) ([]string, error) {
	switch want.kind {
	case reconcile.KindPackage:
		return e.stagePackage(dst, want)
	case reconcile.KindDir:
		return nil, e.root.Mkdir(dst, 0o700)
	}
	src, n, err := e.Store.Open(want.hash)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	if n != want.size {
		// Damaged content is often short. Reading it all is what tells it
		// from an index that's wrong, and has the store drop it.
		if _, err := io.Copy(io.Discard, src); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("apply: content %s is %d bytes, the index says %d", want.hash, n, want.size)
	}
	perm := os.FileMode(0o600)
	if want.meta.Exec {
		perm = 0o700
	}
	out, err := e.root.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return nil, err
	}
	_, err = io.Copy(out, src)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		e.setTime(dst, want.meta)
	}
	return nil, err
}

func (e *Env) stagePackage(dst string, want target) ([]string, error) {
	raw, err := e.Store.Get(want.hash)
	if err != nil {
		return nil, fmt.Errorf("apply: missing package manifest %s: %w", want.hash, err)
	}
	man, err := packages.ParseManifest(raw)
	if err != nil {
		return nil, err
	}
	var total int64
	parts := make([]string, 0, len(man.Files))
	for _, f := range man.Files {
		total += f.Size
		parts = append(parts, f.Hash)
	}
	if total != want.size {
		return nil, fmt.Errorf("apply: package %s holds %d bytes, the index says %d", want.hash, total, want.size)
	}
	if err := e.root.Mkdir(dst, 0o700); err != nil {
		return nil, err
	}
	sub, err := e.root.OpenRoot(dst)
	if err != nil {
		return nil, err
	}
	defer sub.Close()
	if err := packages.Materialize(sub, man, e.Store.Open); err != nil {
		if errors.Is(err, blob.ErrCorrupt) || errors.Is(err, packages.ErrManifestMismatch) {
			_, _ = e.Vault.Quarantine(want.hash, raw, err.Error())
		}
		return nil, err
	}
	return parts, nil
}

// beforeMove and afterMove are called around the step that puts staged
// content in place or takes a path away. Tests set them to save a file at
// that moment.
var beforeMove, afterMove = func(rel string) {}, func(rel string) {}

// swap moves staged content to rel. was is the signature of what's there
// and has a vault snapshot, or nil when nothing should be.
//
// An app may save rel at any moment, also between the last look at it and
// this. So rel and the staged content trade places in one step, and what
// came out is checked: if it isn't what the vault kept, the two trade back
// and rel is left for the next scan. A plain rename would have replaced
// that save without a trace.
//
// On a file system that can't trade two paths, a file replacing a file is
// one plain rename, and anything involving a directory sets the old one
// aside first; recovery puts it back if a crash lands between the two
// renames.
func (e *Env) swap(rel, stage string, was *signature) error {
	if d := path.Dir(rel); d != "." {
		if err := e.root.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	newPath := path.Join(stage, "new")
	ours, err := e.signature(newPath)
	if err != nil {
		return err
	}
	beforeMove(rel)
	if was != nil {
		err = rename(e.root, newPath, rel, renameExchange)
	} else if err = rename(e.root, newPath, rel, renameNew); errors.Is(err, fs.ErrExist) {
		// Created since the last look.
		return ErrChangedSinceScan
	}
	switch {
	case errors.Is(err, errNoRename):
		if was != nil && (was.top.Mode.IsDir() || ours.top.Mode.IsDir()) {
			if err := e.setAside(rel, stage, was); err != nil {
				return err
			}
		}
		if err := e.root.Rename(newPath, rel); err != nil {
			return err
		}
	case errors.Is(err, fs.ErrNotExist) && !e.exists(rel):
		// Deleted since the last look.
		return ErrChangedSinceScan
	case err != nil:
		return err
	case was != nil:
		afterMove(rel)
		if e.holds(newPath, was) {
			break
		}
		if err := rename(e.root, newPath, rel, renameExchange); err != nil {
			return err
		}
		if !e.holds(newPath, ours) {
			// rel was saved once more in between, over the staged content.
			// That save is the newest, so it goes back.
			if err := rename(e.root, newPath, rel, renameExchange); err != nil {
				return err
			}
		}
		return ErrChangedSinceScan
	}
	// The swap has happened; failing now would roll back a finished rename.
	_ = packages.SyncDir(e.root, path.Dir(rel))
	return nil
}

// setAside moves rel, which had the signature was, into stage. If rel
// changed since, it says so, and rollback puts it back.
func (e *Env) setAside(rel, stage string, was *signature) error {
	beforeMove(rel)
	old := path.Join(stage, "old")
	if err := e.root.Rename(rel, old); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrChangedSinceScan
		}
		return err
	}
	if !e.holds(old, was) {
		return ErrChangedSinceScan
	}
	return nil
}

// rollback undoes a transaction that hasn't committed. If a destination that
// was set aside can't be put back, the transaction stays open and the next
// Recover retries.
func (e *Env) rollback(tx, op, rel, stage string, cause error) error {
	if err := e.restore(rel, stage); err != nil {
		return fmt.Errorf("%w (restoring %s also failed: %v)", cause, rel, err)
	}
	_ = e.root.RemoveAll(stage)
	if err := e.log(tx, journal.StatusAborted, op, rel, "", cause.Error()); err != nil {
		return err
	}
	return cause
}

// makeFolder makes the folder rel, which the index doesn't hold. A folder
// already there, as one a file in this batch was written into, is the one
// wanted. A file there is new since the scan, and is left alone. So is a
// folder that is another spelling of a folder the index holds, on a volume
// that folds case: rel isn't there under its own name.
func (e *Env) makeFolder(rel string, want target, op reconcile.Op, idx *reconcile.Index) error {
	st, exists, err := e.lstat(rel)
	switch {
	case err != nil:
		return err
	case exists && !st.IsDir():
		return ErrChangedSinceScan
	case exists:
		if e.claimedBy(rel, st, idx) != "" {
			return ErrChangedSinceScan
		}
	default:
		if err := e.root.MkdirAll(rel, 0o700); err != nil {
			return err
		}
		_ = packages.SyncDir(e.root, path.Dir(rel))
	}
	e.record(idx, rel, want, nil, op)
	return nil
}

// replaceFolder puts want, a file or package, where the index holds the
// folder rel. The folder is removed only if it's empty (see removeFolder).
// One that still holds something stays, and want is kept beside it as a
// conflict copy. The index then takes want's version at rel, so the next
// scan, finding a folder there, records the folder as a newer version,
// which peers follow: the folder, and everything in it, stays everywhere.
func (e *Env) replaceFolder(rel string, want target, op reconcile.Op, idx *reconcile.Index) error {
	st, exists, err := e.lstat(rel)
	if err != nil {
		return err
	}
	if !exists || !st.IsDir() {
		return ErrChangedSinceScan
	}
	tx := newTx()
	stage := path.Join(e.stageRoot, tx)
	if err := e.log(tx, journal.StatusStarted, "set", rel, want.hash, "replacing a folder"); err != nil {
		return err
	}
	if err := e.root.Mkdir(stage, 0o700); err != nil {
		return e.rollback(tx, "set", rel, stage, err)
	}
	parts, err := e.stage(path.Join(stage, "new"), want)
	if err != nil {
		return e.rollback(tx, "set", rel, stage, err)
	}
	if err := e.log(tx, journal.StatusPrepared, "set", rel, want.hash, ""); err != nil {
		return err
	}
	if err := e.removeFolder(rel); err != nil {
		if err := e.rollback(tx, "set", rel, stage, err); !errors.Is(err, ErrFolderNotEmpty) {
			return err
		}
		if err := e.applyConflictCopy(rel, want, true, idx, "a folder that still holds files on this device"); err != nil {
			return err
		}
		idx.Entries[rel] = reconcile.Entry{Path: rel, Kind: want.kind, Hash: want.hash, Size: want.size, Vector: op.Vector, Parts: op.Parts, Meta: want.meta}
		return nil
	}
	if err := e.swap(rel, stage, nil); err != nil {
		// The folder was empty; put it back as it was.
		_ = e.root.Mkdir(rel, 0o700)
		return e.rollback(tx, "set", rel, stage, err)
	}
	if want.kind == reconcile.KindPackage {
		e.setTime(rel, want.meta)
	}
	if err := e.log(tx, journal.StatusCommitted, "set", rel, want.hash, ""); err != nil {
		return err
	}
	_ = e.root.RemoveAll(stage)
	e.record(idx, rel, want, parts, op)
	return nil
}

// removeFolder removes the folder rel if it's empty, but for the files a
// system leaves in folders, which zSynk never syncs (systemFile). Those go
// with it, unsaved: they hold how a folder was last shown, not anything a
// person made. Anything else keeps the folder, with ErrFolderNotEmpty. The
// folder itself is removed with rmdir, which fails if anything is in it, so
// a file written there meanwhile keeps it too.
func (e *Env) removeFolder(rel string) error {
	ents, err := fs.ReadDir(e.root.FS(), rel)
	if err != nil {
		return err
	}
	for _, d := range ents {
		if !systemFile(d) {
			return ErrFolderNotEmpty
		}
	}
	for _, d := range ents {
		_ = e.root.Remove(path.Join(rel, d.Name()))
	}
	if err := e.root.Remove(rel); err != nil {
		if left, rerr := fs.ReadDir(e.root.FS(), rel); rerr == nil && len(left) > 0 {
			return ErrFolderNotEmpty
		}
		return err
	}
	_ = packages.SyncDir(e.root, path.Dir(rel))
	return nil
}

// systemFile reports whether d is a file a system leaves in folders on its
// own and the global ignore patterns keep out of every library: Finder's
// .DS_Store, Windows' Thumbs.db, and the AppleDouble files (._name) that
// carry a file's attributes on volumes that can't.
func systemFile(d fs.DirEntry) bool {
	if !d.Type().IsRegular() {
		return false
	}
	name := d.Name()
	return name == ".DS_Store" || name == "Thumbs.db" || strings.HasPrefix(name, "._")
}

// setExec gives rel, a file that already has the target's content, the
// target's executable bit. As chmod +x does, it makes the file executable
// for whoever can read it.
func (e *Env) setExec(rel string, st fs.FileInfo, want target) error {
	if want.kind != reconcile.KindFile || !e.execBits || fsmeta.Exec(st.Mode()) == want.meta.Exec {
		return nil
	}
	mode := st.Mode().Perm() &^ 0o111
	if want.meta.Exec {
		mode |= (mode & 0o444) >> 2
	}
	return e.root.Chmod(rel, mode)
}

// setTime gives rel the target's modification time, if it has one. A file
// system that can't keep it still gets the content.
func (e *Env) setTime(rel string, m reconcile.Meta) {
	if m.MTime != 0 {
		_ = e.root.Chtimes(rel, time.Time{}, time.Unix(0, m.MTime))
	}
}

func (e *Env) record(idx *reconcile.Index, rel string, want target, parts []string, op reconcile.Op) {
	idx.Entries[rel] = reconcile.Entry{Path: rel, Kind: want.kind, Hash: want.hash, Size: want.size, Vector: op.Vector, Parts: parts, Meta: want.meta}
}

func (e *Env) tombstone(idx *reconcile.Index, op reconcile.Op, cur reconcile.Entry) {
	kind := cur.Kind
	if kind == "" {
		kind = op.KindFile
	}
	idx.Entries[op.Path] = reconcile.Entry{Path: op.Path, Kind: kind, Hash: cur.Hash, Size: cur.Size, Deleted: true, Vector: op.Vector, Meta: op.Meta}
}

// log journals a transaction step. Open steps record their staging
// directory, which is how recovery finds what to finish or undo.
func (e *Env) log(tx string, st journal.Status, op, rel, hash, note string) error {
	r := journal.Record{ID: tx, Status: st, FolderID: e.FolderID, Op: op, Path: rel, Hash: hash, Note: note}
	if st == journal.StatusStarted || st == journal.StatusPrepared {
		r.Staging = path.Join(e.stageRoot, tx)
	}
	if _, err := e.Journal.Append(r); err != nil {
		return fmt.Errorf("%w: %v", errJournal, err)
	}
	return nil
}

// RenameCase gives from, which the index holds as cur, the name to,
// another case of its name in the same folder, on a volume that folds case,
// where the two names are one file or folder. A folder takes everything in
// it along.
//
// A file or package that changed since the scan, or a to that's another
// file, is left alone with ErrChangedSinceScan. Nothing is copied or
// replaced, so nothing needs a vault snapshot, and the one rename is
// atomic. The caller records it in the index.
func (e *Env) RenameCase(from, to string, cur reconcile.Entry) error {
	if safepath.Check(from) != nil || safepath.Check(to) != nil || from == to ||
		path.Dir(from) != path.Dir(to) || !strings.EqualFold(from, to) {
		return fmt.Errorf("apply: %q to %q isn't a change of case", from, to)
	}
	if err := e.checkParents(from); err != nil {
		return err
	}
	st, exists, err := e.lstat(from)
	if err != nil {
		return err
	}
	if !exists {
		return ErrChangedSinceScan
	}
	if other, there, err := e.lstat(to); err != nil {
		return err
	} else if there && !os.SameFile(st, other) {
		return ErrChangedSinceScan
	}
	if ok, err := e.unchanged(from, st, cur); err != nil || !ok {
		return errOr(err, ErrChangedSinceScan)
	}
	if err := e.root.Rename(from, to); err != nil {
		return err
	}
	// Some systems take a rename between two names of one file as done
	// already, and leave the name as it was.
	ents, err := fs.ReadDir(e.root.FS(), path.Dir(to))
	if err != nil {
		return err
	}
	for _, d := range ents {
		if d.Name() == path.Base(to) {
			_ = packages.SyncDir(e.root, path.Dir(to))
			return nil
		}
	}
	return fmt.Errorf("apply: renaming %q to %q left its name as it was", from, to)
}

// checkParents fails unless every existing folder on the way to rel is a
// real directory, and it and rel are on the library's own volume.
func (e *Env) checkParents(rel string) error {
	parts := strings.Split(rel, "/")
	for i := 1; i <= len(parts); i++ {
		d := strings.Join(parts[:i], "/")
		st, exists, err := e.lstat(d)
		if err != nil || !exists {
			return err
		}
		if st.IsDir() && e.elsewhere(st) {
			return fmt.Errorf("%w: %s", ErrOtherVolume, d)
		}
		if i < len(parts) && !st.IsDir() {
			return fmt.Errorf("%w: %s", ErrNotADir, d)
		}
	}
	return nil
}

// elsewhere reports whether st is on a file system other than the
// library root's. Only a folder's answer counts, as in the scan: some
// file systems, such as overlayfs, give a file the device number of the
// layer it came from.
func (e *Env) elsewhere(st fs.FileInfo) bool {
	if !e.volumeKnown {
		return false
	}
	v, ok := volumeOf(st)
	return ok && v != e.volume
}

func (e *Env) lstat(rel string) (fs.FileInfo, bool, error) {
	st, err := e.root.Lstat(rel)
	if err == nil {
		return st, true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return nil, false, err
}

func (e *Env) exists(rel string) bool {
	_, ok, _ := e.lstat(rel)
	return ok
}

// fileOnPath reports whether a folder on the way to rel is a file or a
// package in idx.
func fileOnPath(idx *reconcile.Index, rel string) bool {
	for d := path.Dir(rel); d != "."; d = path.Dir(d) {
		if e, live := liveEntry(idx, d); live && e.Kind != reconcile.KindDir {
			return true
		}
	}
	return false
}

func liveEntry(idx *reconcile.Index, rel string) (reconcile.Entry, bool) {
	cur, ok := idx.Entries[rel]
	return cur, ok && !cur.Deleted && !cur.Incomplete
}

func errOr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

func newTx() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "tx-" + hex.EncodeToString(b[:])
}

func validTx(id string) bool {
	h, ok := strings.CutPrefix(id, "tx-")
	if !ok || len(h) != 16 {
		return false
	}
	_, err := hex.DecodeString(h)
	return err == nil && strings.ToLower(h) == h
}
