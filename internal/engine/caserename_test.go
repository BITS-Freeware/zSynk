package engine

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/reconcile"
)

// files lists a library's files and their content, leaving out .synk.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	must(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".synk" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = string(raw)
		return err
	}))
	return out
}

func wantFiles(t *testing.T, who, dir string, want map[string]string) {
	t.Helper()
	got := files(t, dir)
	if len(got) != len(want) {
		t.Fatalf("%s holds %v, want %v", who, got, want)
	}
	for p, c := range want {
		if got[p] != c {
			t.Fatalf("%s holds %v, want %v", who, got, want)
		}
	}
}

// A file renamed to another case of its name, and edited, on one Mac
// reaches another Mac at its new name, with no conflict copy on either and
// no old version coming back (the audit's E16).
func TestCaseRenameWithAnEditReachesAnotherMac(t *testing.T) {
	a, b := openNode(t, "Studio Mac"), openNode(t, "Laptop Mac")
	must(t, Pair(a, b))
	dirA, dirB := library(t, a, "notes"), library(t, b, "notes")
	a.FoldProbe = func(string) bool { return true }
	b.FoldProbe = func(string) bool { return true }
	writeFile(t, dirA, "notes.md", "v1")
	must(t, SyncOnce(a, b, "notes"))

	must(t, os.Rename(filepath.Join(dirA, "notes.md"), filepath.Join(dirA, "Notes.md")))
	writeFile(t, dirA, "Notes.md", "v2")
	_, err := a.ScanLibrary("notes")
	must(t, err)
	// The renaming Mac hears from the other before it has followed.
	stale, err := b.ExportIndex("notes")
	must(t, err)
	must(t, a.PullFrom(stale, b.GetBlob))
	wantFiles(t, "the renaming Mac", dirA, map[string]string{"Notes.md": "v2"})

	must(t, SyncOnce(a, b, "notes"))
	wantFiles(t, "the renaming Mac", dirA, map[string]string{"Notes.md": "v2"})
	wantFiles(t, "the other Mac", dirB, map[string]string{"Notes.md": "v2"})
	// The other Mac's own version is kept in its vault.
	if vers, err := b.Vault.Versions("notes", "Notes.md"); err != nil || len(vers) == 0 {
		t.Fatalf("no vault copy of the version replaced: %v, %v", vers, err)
	}
}

// A rename to another case of a name, with no edit, never leaves a Mac
// without the file between syncs (the audit's E16).
func TestCaseRenameKeepsTheFileOnAFoldingVolume(t *testing.T) {
	a, b := openNode(t, "Linux"), openNode(t, "Mac")
	must(t, Pair(a, b))
	addrA := listen(t, a)
	dirA, dirB := library(t, a, "notes"), library(t, b, "notes")
	b.FoldProbe = func(string) bool { return true }
	writeFile(t, dirA, "notes.md", "v1")
	must(t, b.SyncWith(addrA, "notes"))

	must(t, os.Rename(filepath.Join(dirA, "notes.md"), filepath.Join(dirA, "Notes.md")))
	must(t, b.SyncWith(addrA, "notes"))
	wantFiles(t, "the Mac", dirB, map[string]string{"Notes.md": "v1"})
	must(t, SyncOnce(a, b, "notes"))
	wantFiles(t, "the Mac", dirB, map[string]string{"Notes.md": "v1"})
	wantFiles(t, "the sender", dirA, map[string]string{"Notes.md": "v1"})
}

// An edit here that the peer's rename hasn't seen is a real conflict: the
// rename isn't followed, and both versions are kept.
func TestCaseRenameConcurrentWithAnEditKeepsBoth(t *testing.T) {
	a, b := openNode(t, "Studio Mac"), openNode(t, "Laptop Mac")
	must(t, Pair(a, b))
	dirA, dirB := library(t, a, "notes"), library(t, b, "notes")
	a.FoldProbe = func(string) bool { return true }
	b.FoldProbe = func(string) bool { return true }
	writeFile(t, dirA, "notes.md", "v1")
	must(t, SyncOnce(a, b, "notes"))

	must(t, os.Rename(filepath.Join(dirA, "notes.md"), filepath.Join(dirA, "Notes.md")))
	writeFile(t, dirA, "Notes.md", "renamed there")
	writeFile(t, dirB, "notes.md", "edited here")
	must(t, SyncOnce(a, b, "notes"))
	got := files(t, dirB)
	kept := map[string]bool{}
	for _, c := range got {
		kept[c] = true
	}
	if !kept["renamed there"] || !kept["edited here"] {
		t.Fatalf("lost a version: %v", got)
	}
}

func TestCaseRenamesFindsAPeersChangeOfCase(t *testing.T) {
	gone := func(e reconcile.Entry) reconcile.Entry {
		e.Deleted = true
		e.Vector = e.Vector.Bump("A")
		return e
	}
	local := index("notes", entry("notes.md", "h1"), entry("Folder/a.md", "h3"))
	remote := index("notes", gone(entry("notes.md", "h1")), entry("Notes.md", "h2"))
	got := caseRenames(local, remote)
	if len(got) != 1 || got[0].from != "notes.md" || got[0].to != "Notes.md" {
		t.Fatalf("got %+v", got)
	}

	for name, remote := range map[string]*reconcile.Index{
		"no delete":           index("notes", entry("Notes.md", "h2")),
		"a delete not as new": index("notes", func() reconcile.Entry { e := entry("notes.md", "h1"); e.Deleted = true; return e }(), entry("Notes.md", "h2")),
		"two new names":       index("notes", gone(entry("notes.md", "h1")), entry("Notes.md", "h2"), entry("NOTES.md", "h4")),
		"another folder":      index("notes", gone(entry("Folder/a.md", "h3")), entry("folder/a.md", "h3")),
		"another kind":        index("notes", gone(entry("notes.md", "h1")), func() reconcile.Entry { e := entry("Notes.md", "h2"); e.Kind = reconcile.KindPackage; return e }()),
	} {
		if got := caseRenames(local, remote); len(got) != 0 {
			t.Errorf("%s: got %+v", name, got)
		}
	}
	concurrent := index("notes", entry("notes.md", "h5", "B"))
	if got := caseRenames(concurrent, remote); len(got) != 0 {
		t.Errorf("an edit here the delete hasn't seen: got %+v", got)
	}
}

// A remote version at a path this device deleted in a newer version is
// old, not a second spelling: it doesn't become a conflict copy.
func TestFoldAdjustLeavesVersionsDeletedHere(t *testing.T) {
	deleted := entry("notes.md", "h1")
	deleted.Deleted = true
	deleted.Vector = deleted.Vector.Bump("A")
	local := index("notes", deleted, entry("Notes.md", "h2"))
	remote := index("notes", entry("notes.md", "h1"))
	got := foldAdjust(local, remote)
	if e, ok := got.Entries["notes.md"]; !ok || e.Hash != "h1" || len(got.Entries) != 1 {
		t.Fatalf("got %+v", got.Entries)
	}
	if ops := reconcile.Reconcile(local, got); len(ops) != 0 {
		t.Fatalf("ops for a version deleted here: %+v", ops)
	}
}
