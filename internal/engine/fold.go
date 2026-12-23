package engine

import (
	"path"
	"sort"
	"strings"

	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/fsmeta"
	"github.com/BITS-Freeware/zSynk/internal/reconcile"
	"github.com/BITS-Freeware/zSynk/internal/vector"
)

// foldKey folds a slash-separated path the way a case-folding file system
// does: names that differ only in case share a key. It isn't a full
// Unicode answer — normalization-insensitive volumes can also hold two
// spellings of one name — but it covers the common APFS case, and apply
// catches anything this misses before a file is replaced.
func foldKey(p string) string { return strings.ToLower(p) }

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
// folds case, paths the index can't hold as named are moved to their
// conflict names, so a peer's two spellings of one name both arrive instead
// of one silently replacing the other.
func (n *Node) remoteFor(lib *config.Library, local, remote *reconcile.Index) *reconcile.Index {
	if remote == nil || !n.foldsCase(lib.Path) {
		return remote
	}
	return foldAdjust(local, remote)
}

// stale reports whether e, remote's version at p, is one local already
// deleted there: local's delete record at p is as new as e or newer.
func stale(local *reconcile.Index, p string, e reconcile.Entry) bool {
	l, ok := local.Entries[p]
	return ok && l.Deleted && (vector.Dominates(l.Vector, e.Vector) || vector.Equal(l.Vector, e.Vector))
}

// caseRename is a file a peer renamed to another case of its name.
type caseRename struct {
	from, to string
	// gone is the peer's delete record at from.
	gone reconcile.Entry
}

// caseRenames finds the files a peer renamed to another case of their
// names, which a volume that folds case must follow: the peer deleted
// from, in a version as new as the one here or newer, and holds one live
// path of from's fold group, to, of the same kind and in the same folder,
// and from is the only live path of that group here. On such a volume from
// and to are one file, so a rename not followed reads as the peer's
// version colliding with from: it arrived as a conflict copy, and from was
// deleted (the audit's E16).
func caseRenames(local, remote *reconcile.Index) []caseRename {
	if local == nil || remote == nil {
		return nil
	}
	localLive := map[string][]string{}
	for p, e := range local.Entries {
		if !e.Deleted && !e.Incomplete {
			k := foldKey(p)
			localLive[k] = append(localLive[k], p)
		}
	}
	remoteLive := map[string][]string{}
	for p, e := range remote.Entries {
		if !e.Deleted && !e.Incomplete && !stale(local, p, e) {
			k := foldKey(p)
			remoteLive[k] = append(remoteLive[k], p)
		}
	}
	var out []caseRename
	for k, paths := range localLive {
		if len(paths) != 1 || len(remoteLive[k]) != 1 {
			continue
		}
		from, to := paths[0], remoteLive[k][0]
		l := local.Entries[from]
		gone, ok := remote.Entries[from]
		if !ok || !gone.Deleted || !vector.Dominates(gone.Vector, l.Vector) {
			continue
		}
		if to == from || path.Dir(to) != path.Dir(from) || remote.Entries[to].Kind != l.Kind {
			continue
		}
		if l.Kind == reconcile.KindDir {
			// A folder's change of case renames every path under it, which
			// this doesn't follow yet.
			continue
		}
		out = append(out, caseRename{from: from, to: to, gone: gone})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].from < out[j].from })
	return out
}

// followCaseRenamesLocked renames here the files a peer renamed to another
// case of their names, when the library's volume folds case (see
// caseRenames), so the peer's version then arrives at the new name as any
// newer version does. A rename it can't follow, because the file changed
// since the scan, is left to the usual handling, which keeps both versions.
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
	followed := 0
	for _, r := range renames {
		if err := env.RenameCase(r.from, r.to, r.gone, local); err != nil {
			n.Log.Warn("couldn't follow a change of case", "library", lib.ID, "from", r.from, "to", r.to, "err", err)
			continue
		}
		followed++
	}
	if followed == 0 {
		return nil
	}
	n.Log.Info("followed changes of case", "library", lib.ID, "count", followed)
	return n.saveIndex(local)
}

// foldAdjust rewrites a copy of remote for a case-folding volume:
//
//   - A remote path that isn't here but folds onto one live local path is
//     renamed to that path, so the two versions are compared as what they
//     are: versions of the same file, which reconcile resolves by vector,
//     with a conflict copy for the loser.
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
		k := foldKey(p)
		localPath[k] = p
		localCount[k]++
	}
	for p := range remote.Entries {
		remoteCount[foldKey(p)]++
	}

	// Alias: when this volume folds, a remote path that isn't here but
	// names a local file moves onto that file's path, so reconcile compares
	// the versions as versions of one file. Only when the fold group holds
	// exactly one remote entry and one local path; anything richer is left
	// for the rewrite below.
	for p, e := range out.Entries {
		k := foldKey(p)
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

	// Rewrite the losers of each fold group.
	groups := map[string][]string{}
	for p, e := range out.Entries {
		if e.Deleted || e.Incomplete || stale(local, p, e) {
			continue
		}
		k := foldKey(p)
		groups[k] = append(groups[k], p)
	}
	localHeld := map[string]bool{}
	for p, e := range local.Entries {
		if e.Deleted || e.Incomplete {
			continue
		}
		localHeld[p] = true
		k := foldKey(p)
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
		want, have := local.Entries[keeper]
		if !have {
			want, have = out.Entries[keeper]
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
