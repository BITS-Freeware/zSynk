package engine

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/fsmeta"
	"github.com/BITS-Freeware/zSynk/internal/ignore"
	"github.com/BITS-Freeware/zSynk/internal/reconcile"
	"github.com/BITS-Freeware/zSynk/internal/vector"
)

// foldsCase reports whether the volume holding a library folds case. The
// answer is probed once per library and process. Callers may hold n.mu, so
// the cache has its own lock.
func (n *Node) foldsCase(dir string) bool {
	if n.FoldProbe != nil {
		return n.FoldProbe(dir)
	}
	if n.folds == nil {
		return fsmeta.FoldsCase(dir)
	}
	n.foldsMu.Lock()
	defer n.foldsMu.Unlock()
	if folds, ok := n.folds[dir]; ok {
		return folds
	}
	folds := fsmeta.FoldsCase(dir)
	n.folds[dir] = folds
	return folds
}

// remoteFor returns remote as this device should see it. On a volume that
// folds case, names that differ only in case are one file, so a peer's
// paths are compared with the files here by those names, whatever case each
// device gives them.
func (n *Node) remoteFor(lib *config.Library, local, remote *reconcile.Index) *reconcile.Index {
	if remote == nil || !n.foldsCase(lib.Path) {
		return remote
	}
	if remote.Folds {
		if out, ok := respell(local, remote); ok {
			return out
		}
	}
	return foldAdjust(local, remote)
}

// stale reports whether e, remote's version at p, is one local already
// deleted there: local's delete record at p is as new as e or newer.
func stale(local *reconcile.Index, p string, e reconcile.Entry) bool {
	l, ok := local.Entries[p]
	return ok && l.Deleted && atLeast(l.Vector, e.Vector)
}

// atLeast reports whether version a is b or newer.
func atLeast(a, b vector.Vector) bool {
	return vector.Dominates(a, b) || vector.Equal(a, b)
}

// names is what an index holds of one file on a volume that folds case:
// the entries whose paths differ only in case, by path.
type names struct {
	live, incomplete, deleted []string
}

func (s *names) add(p string, e reconcile.Entry) {
	switch {
	case e.Deleted:
		s.deleted = append(s.deleted, p)
	case e.Incomplete:
		s.incomplete = append(s.incomplete, p)
	default:
		s.live = append(s.live, p)
	}
}

// byName groups idx's paths by the file they name on a volume that folds
// case.
func byName(idx *reconcile.Index) map[string]*names {
	out := make(map[string]*names, len(idx.Entries))
	for p, e := range idx.Entries {
		k := reconcile.FoldKey(p)
		if out[k] == nil {
			out[k] = &names{}
		}
		out[k].add(p, e)
	}
	for _, s := range out {
		sort.Strings(s.live)
		sort.Strings(s.incomplete)
		sort.Strings(s.deleted)
	}
	return out
}

// held is the path of the file here that s names, or "": a live one, or
// else one this device can't read or keeps as a placeholder.
func (s *names) held() string {
	switch {
	case s == nil:
		return ""
	case len(s.live) > 0:
		return s.live[0]
	case len(s.incomplete) > 0:
		return s.incomplete[0]
	}
	return ""
}

// newest is the newest of the delete records of s in idx, which holds
// nothing else of s, as far as version v goes: one newer than v if there is
// one, or else the first.
func (s *names) newest(idx *reconcile.Index, v vector.Vector) reconcile.Entry {
	for _, p := range s.deleted {
		if e := idx.Entries[p]; vector.Dominates(e.Vector, v) {
			return e
		}
	}
	return idx.Entries[s.deleted[0]]
}

// respell rewrites a copy of remote, the index of a device whose volume
// folds case too, in the spellings this device has. Each device then keeps
// its own case for a file or folder they spell differently, and what it
// holds syncs all the same. A name that's only the peer's keeps the peer's
// spelling, under the folders as they're spelled here.
//
// Without this, a file arriving under the peer's spelling of a folder was
// written into the folder under its name here; the next scan read that as a
// rename and sent it back, and the two devices took turns deleting and
// making the file (decision 0033).
//
// Versions are compared across the spellings of a name, which holds because
// each device counts them together (reconcile.Advance).
//
// It reports false for an index that holds two live spellings of one name,
// which no such device sends.
func respell(local, remote *reconcile.Index) (*reconcile.Index, bool) {
	if local == nil {
		local = reconcile.NewIndex("", "")
	}
	here, there := byName(local), byName(remote)
	for _, s := range there {
		if len(s.live) > 1 {
			return nil, false
		}
	}
	// A folder's spelling is asked for by everything in it.
	folders := map[string]string{".": "."}
	var folder func(p string) string
	folder = func(p string) string {
		if to, ok := folders[p]; ok {
			return to
		}
		to := here[reconcile.FoldKey(p)].held()
		if to == "" {
			to = path.Join(folder(path.Dir(p)), path.Base(p))
		}
		folders[p] = to
		return to
	}
	out := reconcile.NewIndex(remote.FolderID, remote.DeviceID)
	out.Folds = remote.Folds
	put := func(p string, e reconcile.Entry) {
		e.Path = p
		out.Entries[p] = e
	}
	for k, s := range there {
		ours := here[k]
		at := ours.held()
		for _, p := range s.deleted {
			// Another spelling's delete says nothing of the file here, only
			// that the record of it here can be brought up to date.
			if l, ok := local.Entries[p]; ok && l.Deleted {
				put(p, remote.Entries[p])
			}
		}
		switch {
		case len(s.live) > 0:
			p := s.live[0]
			e := remote.Entries[p]
			if at == "" {
				if ours != nil && slices.ContainsFunc(ours.deleted, func(d string) bool { return vector.Dominates(local.Entries[d].Vector, e.Vector) }) {
					// Deleted here since, under whichever spelling. A record
					// as new as the peer's version claims no delete: it asks
					// for the file back (RestoreDeletes).
					continue
				}
				at = path.Join(folder(path.Dir(p)), path.Base(p))
			}
			put(at, e)
		case at == "":
			// Nothing to delete, but a conflict copy made here under this
			// name has to be newer than the delete (decision 0031).
			for _, p := range s.deleted {
				if _, ok := out.Entries[p]; !ok {
					put(p, remote.Entries[p])
				}
			}
		case len(s.incomplete) > 0:
			// The peer has the file and can't read it, so no older delete
			// of another spelling applies.
			put(at, remote.Entries[s.incomplete[0]])
		default:
			put(at, s.newest(remote, local.Entries[at].Vector))
		}
	}
	return out, true
}

// caseRename is a file or folder a peer gave another case of its name.
type caseRename struct {
	// from is its path here before any rename, and to its path at the peer.
	from, to string
}

// caseRenames finds the files and folders whose case a peer changed, which
// a volume that folds case must follow: the peer holds one live path for
// the name, to, in a version newer than the one here and of the same kind,
// and deleted the spelling this device has. Folders come before what they
// hold.
func caseRenames(local, remote *reconcile.Index) []caseRename {
	if local == nil || remote == nil {
		return nil
	}
	// Most syncs have none, so look first for a live path at the peer that
	// this device lacks and whose name it has.
	candidates := map[string]*names{}
	for p, e := range remote.Entries {
		if e.Deleted || e.Incomplete {
			continue
		}
		if l, ok := local.Entries[p]; !ok || l.Deleted && !atLeast(l.Vector, e.Vector) {
			candidates[reconcile.FoldKey(p)] = &names{}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	theirs := map[string]*names{}
	for p, e := range remote.Entries {
		k := reconcile.FoldKey(p)
		if candidates[k] == nil || !e.Deleted && !e.Incomplete && stale(local, p, e) {
			continue
		}
		if theirs[k] == nil {
			theirs[k] = &names{}
		}
		theirs[k].add(p, e)
	}
	for p, e := range local.Entries {
		if s := candidates[reconcile.FoldKey(p)]; s != nil {
			s.add(p, e)
		}
	}
	var out []caseRename
	for k, ours := range candidates {
		s := theirs[k]
		if len(ours.live) != 1 || s == nil || len(s.live) != 1 {
			continue
		}
		from, to := ours.live[0], s.live[0]
		l, r := local.Entries[from], remote.Entries[to]
		if path.Base(from) == path.Base(to) || r.Kind != l.Kind || !vector.Dominates(r.Vector, l.Vector) {
			continue
		}
		if !slices.ContainsFunc(s.deleted, func(p string) bool { return path.Base(p) == path.Base(from) }) {
			continue
		}
		out = append(out, caseRename{from: from, to: to})
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := strings.Count(out[i].from, "/"), strings.Count(out[j].from, "/"); a != b {
			return a < b
		}
		return out[i].from < out[j].from
	})
	return out
}

// followCaseRenamesLocked gives the files and folders whose case a peer
// changed their new names here, when the library's volume folds case (see
// caseRenames), so the peer's versions then arrive as any newer versions
// do. One it can't follow keeps its name here, and syncs under it.
func (n *Node) followCaseRenamesLocked(lib *config.Library, local, remote *reconcile.Index) error {
	if remote == nil || !n.foldsCase(lib.Path) {
		return nil
	}
	renames := caseRenames(local, remote)
	if len(renames) == 0 {
		return nil
	}
	env, done, err := n.openEnvLocked(lib)
	if err != nil {
		return err
	}
	defer done()
	ig := ignorer(lib)
	keep, ignored := unmovable(local, remote)
	// now is where each path renamed so far is, by its path in the index.
	now := map[string]string{}
	for _, r := range renames {
		from := whereNow(now, r.from)
		if path.Dir(from) != path.Dir(r.to) || keep[r.from] {
			// In a folder the two devices spell differently, or one that
			// can't move.
			continue
		}
		err := sameIgnored(ig, lib.Path, from, r.to)
		for _, p := range ignored {
			if rest, ok := strings.CutPrefix(p, r.from+"/"); ok && err == nil && !ig.Match(r.to+"/"+rest, false) {
				err = fmt.Errorf("%w: %s", errIgnoreCase, p)
			}
		}
		if err == nil {
			err = env.RenameCase(from, r.to, local.Entries[r.from])
		}
		if err != nil {
			n.Log.Warn("couldn't follow a change of case", "library", lib.ID, "from", from, "to", r.to, "err", err)
			continue
		}
		now[r.from] = r.to
	}
	if len(now) == 0 {
		return nil
	}
	moveEntries(local, remote, now, n.Device.DeviceID, n.binds[lib.ID].Replica)
	n.Log.Info("followed changes of case", "library", lib.ID, "count", len(now))
	return n.saveIndex(local)
}

// unmovable returns the folders that keep their names here whatever a peer
// calls them, because they hold a path this device can't read or keeps as a
// placeholder and that the peer hasn't deleted there: a rename records a
// delete of the old path, and with no content to send for the new one,
// peers would be left without the file. It also lists the paths whose
// content the library ignores here.
func unmovable(local, remote *reconcile.Index) (keep map[string]bool, ignored []string) {
	keep = map[string]bool{}
	for p, e := range local.Entries {
		if e.Deleted || !e.Incomplete || len(e.Vector) == 0 {
			continue
		}
		if e.Ignored {
			ignored = append(ignored, p)
		}
		if r, ok := remote.Entries[p]; ok && r.Deleted && vector.Dominates(r.Vector, e.Vector) {
			continue
		}
		for d := path.Dir(p); d != "." && !keep[d]; d = path.Dir(d) {
			keep[d] = true
		}
	}
	return keep, ignored
}

// whereNow is where p is once the renames in now are done: they give the
// new path of a renamed file or folder, and what a folder holds goes along.
func whereNow(now map[string]string, p string) string {
	if to, ok := now[p]; ok || p == "." {
		return cmp.Or(to, p)
	}
	return path.Join(whereNow(now, path.Dir(p)), path.Base(p))
}

// errIgnoreCase means an ignore pattern matches one spelling of a name and
// not the other.
var errIgnoreCase = errors.New("engine: an ignore pattern tells the two spellings apart")

// sameIgnored checks that what the library ignores at from in root, and in
// it if it's a folder, is ignored at to as well, and nothing else is.
// Patterns match by case, so without this a change of a folder's case could
// start to sync a file the user ignores, or stop syncing one.
func sameIgnored(ig *ignore.Matcher, root, from, to string) error {
	return filepath.WalkDir(filepath.Join(root, filepath.FromSlash(from)), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		old := filepath.ToSlash(rel)
		was := ig.Match(old, d.IsDir())
		if was != ig.Match(to+strings.TrimPrefix(old, from), d.IsDir()) {
			return fmt.Errorf("%w: %s", errIgnoreCase, old)
		}
		if was && d.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
}

// moveEntries records the renames in now in idx, for the files and folders
// renamed and all a renamed folder holds. The old path becomes a delete
// record. Where the peer had seen the version here and deleted it at that
// path, the rename is the peer's: the entry keeps its version, and what the
// peer has at the new name is newer. Anything else, such as a file the peer
// doesn't have yet, was renamed by this device just now, and gets a new
// version of its own, as if a scan had found it.
func moveEntries(idx, remote *reconcile.Index, now map[string]string, deviceID, replica string) {
	moves := map[string]string{}
	for p, e := range idx.Entries {
		if e.Deleted {
			continue
		}
		if to := whereNow(now, p); to != p {
			moves[p] = to
		}
	}
	known := map[string]vector.Vector{}
	for p := range moves {
		known[reconcile.FoldKey(p)] = nil
	}
	for p, e := range idx.Entries {
		k := reconcile.FoldKey(p)
		if v, ok := known[k]; ok {
			known[k] = vector.Merge(v, e.Vector)
		}
	}
	for from := range moves {
		cur, to := idx.Entries[from], moves[from]
		moved := cur
		moved.Path = to
		delete(idx.Entries, from)
		if len(cur.Vector) == 0 {
			// Never held here, so there's no version to delete.
			idx.Entries[to] = moved
			continue
		}
		// The record keeps every count known for the name, such as those of
		// a record at the new path, which the entry there replaces.
		gone := cur
		gone.Deleted, gone.Incomplete, gone.Ignored = true, false, false
		gone.Vector = known[reconcile.FoldKey(from)]
		if r, ok := remote.Entries[from]; ok && r.Deleted && vector.Dominates(r.Vector, cur.Vector) {
			gone.Vector = vector.Merge(gone.Vector, r.Vector)
			gone.Meta = r.Meta
		} else {
			gone.Vector = vector.Clone(gone.Vector).Bump(replica)
			gone.By = deviceID
			moved.Vector = gone.Vector.Bump(replica)
			moved.By = deviceID
		}
		idx.Entries[from] = gone
		idx.Entries[to] = moved
	}
}

// foldAdjust rewrites a copy of remote, the index of a device whose volume
// tells case apart, for one that folds it:
//
//   - A remote path that isn't here but folds onto one live local path is
//     renamed to that path, so the two versions are compared as what they
//     are: versions of the same file, which reconcile resolves by vector,
//     with a conflict copy for the loser.
//   - A remote delete of another spelling, newer than the live local path
//     and with nothing else live in its fold group, deletes that path.
//   - A remote version at a path local deleted in a newer version is left
//     where it is, for reconcile to pass over: it's old, not a collision.
//   - Of the distinct live paths left in a fold group, the one a live local
//     entry holds keeps its name, and otherwise the first folder in sort
//     order does, or the first path. A remote entry at another path is
//     dropped when the keeper already holds its content or it's a folder,
//     and otherwise becomes a set at a conflict name spelled like the
//     keeper's path, with the entry's own content hash in the name.
//
// Local entries are never rewritten: their names are what the files on
// disk are. Because conflict names always borrow the keeper's spelling,
// they can't collide with each other, and a second pass finds every copy
// already in place.
func foldAdjust(local, remote *reconcile.Index) *reconcile.Index {
	out := reconcile.NewIndex(remote.FolderID, remote.DeviceID)
	for k, e := range remote.Entries {
		out.Entries[k] = e
	}
	if local == nil {
		local = reconcile.NewIndex("", "")
	}

	localPath := map[string]string{} // fold key -> the one live local path there
	localCount := map[string]int{}
	remoteCount := map[string]int{}
	for p, e := range local.Entries {
		if e.Deleted || e.Incomplete {
			continue
		}
		k := reconcile.FoldKey(p)
		localPath[k] = p
		localCount[k]++
	}
	for p := range remote.Entries {
		remoteCount[reconcile.FoldKey(p)]++
	}

	// Alias: when this volume folds, a remote path that isn't here but
	// names a local file moves onto that file's path, so reconcile compares
	// the versions as versions of one file. Only when the fold group holds
	// exactly one remote entry and one local path; anything richer is left
	// for the rewrite below.
	for p, e := range out.Entries {
		k := reconcile.FoldKey(p)
		if _, here := local.Entries[p]; here || localCount[k] != 1 || remoteCount[k] != 1 {
			continue
		}
		to := localPath[k]
		if _, taken := out.Entries[to]; taken {
			continue
		}
		e.Path = to
		delete(out.Entries, p)
		out.Entries[to] = e
	}

	// A peer that deleted a file under another spelling than the one here,
	// in a newer version, and holds nothing else of its name, deleted this
	// file.
	for k, s := range byName(out) {
		if localCount[k] != 1 || len(s.live)+len(s.incomplete) > 0 {
			continue
		}
		to := localPath[k]
		v := local.Entries[to].Vector
		if e := s.newest(out, v); e.Path != to && vector.Dominates(e.Vector, v) {
			e.Path = to
			out.Entries[to] = e
		}
	}

	// Rewrite the losers of each fold group.
	groups := map[string][]string{}
	for p, e := range out.Entries {
		if e.Deleted || e.Incomplete || stale(local, p, e) {
			continue
		}
		k := reconcile.FoldKey(p)
		groups[k] = append(groups[k], p)
	}
	localHeld := map[string]bool{}
	for p, e := range local.Entries {
		if e.Deleted || e.Incomplete {
			continue
		}
		localHeld[p] = true
		k := reconcile.FoldKey(p)
		if _, ok := groups[k]; ok {
			groups[k] = append(groups[k], p)
		}
	}
	for _, paths := range groups {
		sort.Strings(paths)
		keeper := paths[0]
		for _, p := range paths {
			if localHeld[p] {
				keeper = p
				break
			}
		}
		if !localHeld[keeper] {
			// A folder keeps its name over a file, as a folder can't take
			// a conflict name.
			for _, p := range paths {
				if out.Entries[p].Kind == reconcile.KindDir {
					keeper = p
					break
				}
			}
		}
		// What the keeper holds once this sync is done, not what it holds
		// now: a newer version from the peer replaces that, and then
		// another spelling with the old content is its only copy.
		want, have := local.Entries[keeper], localHeld[keeper]
		if r, ok := out.Entries[keeper]; ok && !r.Deleted && !r.Incomplete && (!have || vector.Dominates(r.Vector, want.Vector)) {
			want, have = r, true
		}
		for _, p := range paths {
			if p == keeper {
				continue
			}
			e, ok := out.Entries[p]
			if !ok || e.Deleted || e.Incomplete {
				continue
			}
			// Content the keeper already holds needs no second file here,
			// and a folder can't move to a conflict name, as what it holds
			// is named under it.
			if have && want.Hash == e.Hash && want.Kind == e.Kind || e.Kind == reconcile.KindDir {
				delete(out.Entries, p)
				continue
			}
			to := reconcile.ConflictPath(keeper, e.Hash)
			if q, here := localPath[reconcile.FoldKey(to)]; here && q != to {
				if c := local.Entries[q]; c.Hash == e.Hash && c.Kind == e.Kind {
					delete(out.Entries, p)
					continue
				}
				to = q
			}
			if there, taken := out.Entries[to]; taken && !there.Deleted && !there.Incomplete {
				if there.Hash == e.Hash && there.Kind == e.Kind {
					delete(out.Entries, p)
				}
				continue
			}
			// The copy is a file of its own, so it doesn't take p's version:
			// once made here, an edit or a delete of it stands.
			e.Path = to
			e.Vector = reconcile.CopyVector(nil, e.Hash)
			delete(out.Entries, p)
			out.Entries[to] = e
		}
	}
	return out
}
