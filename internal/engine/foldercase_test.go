package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/fsmeta"
	"github.com/BITS-Freeware/zSynk/internal/reconcile"
)

// macs pairs two devices that share a library. Each takes its volume for
// one that folds case, whatever it is.
func macs(t *testing.T) (a, b *Node, dirA, dirB string) {
	t.Helper()
	a, b, dirA, dirB = pairedLibrary(t)
	a.FoldProbe = func(string) bool { return true }
	b.FoldProbe = func(string) bool { return true }
	return a, b, dirA, dirB
}

func renameIn(t *testing.T, dir, from, to string) {
	t.Helper()
	must(t, os.Rename(filepath.Join(dir, filepath.FromSlash(from)), filepath.Join(dir, filepath.FromSlash(to))))
}

// wantQuiet checks that neither device would change anything to match the
// other.
func wantQuiet(t *testing.T, a, b *Node) {
	t.Helper()
	ia, err := a.ExportIndex("notes")
	must(t, err)
	ib, err := b.ExportIndex("notes")
	must(t, err)
	if a.differs(ia, ib) || b.differs(ib, ia) {
		t.Fatalf("still syncing:\na: %+v\nb: %+v", ia.Entries, ib.Entries)
	}
}

// A change of case in a folder's name, with an edit, a delete, a new file,
// and a change of case inside it, reaches another Mac in one pull, with no
// conflict copy and no file missing. What the other Mac added to the folder
// meanwhile goes along, and arrives under the new name.
func TestFolderCaseRenameReachesAnotherMac(t *testing.T) {
	a, b, dirA, dirB := macs(t)
	for _, p := range []string{"Work/edited.md", "Work/deleted.md", "Work/Sub/same.md", "Work/Sub/Recased.md", "top.md"} {
		writeFile(t, dirA, p, "v1 of "+p)
	}
	must(t, os.Mkdir(filepath.Join(dirA, "Work", "Empty"), 0o700))
	must(t, SyncOnce(a, b, "notes"))
	writeFile(t, dirB, "Work/added.md", "added there")

	renameIn(t, dirA, "Work", "work")
	renameIn(t, dirA, "work/Sub", "work/SUB")
	renameIn(t, dirA, "work/SUB/Recased.md", "work/SUB/recased.md")
	writeFile(t, dirA, "work/edited.md", "v2")
	writeFile(t, dirA, "work/new.md", "new")
	must(t, os.Remove(filepath.Join(dirA, "work", "deleted.md")))

	want := map[string]string{
		"top.md": "v1 of top.md", "work/edited.md": "v2", "work/new.md": "new", "work/added.md": "added there",
		"work/SUB/same.md": "v1 of Work/Sub/same.md", "work/SUB/recased.md": "v1 of Work/Sub/Recased.md",
	}
	ia, err := a.ExportIndex("notes")
	must(t, err)
	must(t, b.PullFrom(ia, a.GetBlob))
	wantFiles(t, "the other Mac", dirB, want)
	must(t, SyncOnce(a, b, "notes"))
	wantFiles(t, "the renaming Mac", dirA, want)
	wantFiles(t, "the other Mac", dirB, want)
	for _, dir := range []string{dirA, dirB} {
		if ents, err := os.ReadDir(filepath.Join(dir, "work")); err != nil || !hasName(ents, "Empty") || !hasName(ents, "SUB") {
			t.Fatalf("%s/work holds %v, %v", dir, ents, err)
		}
		if ents, err := os.ReadDir(dir); err != nil || !hasName(ents, "work") || hasName(ents, "Work") {
			t.Fatalf("%s holds %v, %v", dir, ents, err)
		}
	}
	wantQuiet(t, a, b)
}

func hasName(ents []os.DirEntry, name string) bool {
	for _, e := range ents {
		if e.Name() == name {
			return true
		}
	}
	return false
}

// An edit the rename hasn't seen, made in the folder on the other Mac, is
// kept beside the version that came with the rename.
func TestFolderCaseRenameKeepsAnEditItHasntSeen(t *testing.T) {
	a, b, dirA, dirB := macs(t)
	writeFile(t, dirA, "Work/a.md", "v1")
	must(t, SyncOnce(a, b, "notes"))
	renameIn(t, dirA, "Work", "work")
	writeFile(t, dirA, "work/a.md", "edited with the rename")
	writeFile(t, dirB, "Work/a.md", "edited there")
	must(t, SyncOnce(a, b, "notes"))
	for _, dir := range []string{dirA, dirB} {
		got := map[string]bool{}
		for _, c := range files(t, dir) {
			got[c] = true
		}
		if len(got) != 2 || !got["edited with the rename"] || !got["edited there"] {
			t.Fatalf("%s holds %v", dir, files(t, dir))
		}
	}
	wantQuiet(t, a, b)
}

// Two Macs whose names for a folder differ only in case, as when both had it
// before they paired, each keep their own, and edits, new files, and deletes
// go both ways. Before, a new file went back and forth: written into the
// folder under its name there, it read as a rename, so the Macs took turns
// deleting it and making it again, and deletes came undone.
func TestMacsKeepTheirOwnCaseForAFolder(t *testing.T) {
	if !fsmeta.FoldsCase(t.TempDir()) {
		t.Skip("needs a volume that folds case, as Macs have")
	}
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "Work/Sub/a.md", "a")
	writeFile(t, dirB, "work/sub/a.md", "a")
	want := func(content map[string]string) {
		t.Helper()
		must(t, SyncOnce(a, b, "notes"))
		inA, inB := map[string]string{}, map[string]string{}
		for p, c := range content {
			inA["Work/Sub/"+p], inB["work/sub/"+p] = c, c
		}
		wantFiles(t, "the first Mac", dirA, inA)
		wantFiles(t, "the second Mac", dirB, inB)
		wantQuiet(t, a, b)
	}
	want(map[string]string{"a.md": "a"})
	writeFile(t, dirA, "Work/Sub/b.md", "b")
	writeFile(t, dirB, "work/sub/c.md", "c")
	want(map[string]string{"a.md": "a", "b.md": "b", "c.md": "c"})
	writeFile(t, dirB, "work/sub/b.md", "b2")
	want(map[string]string{"a.md": "a", "b.md": "b2", "c.md": "c"})
	must(t, os.Remove(filepath.Join(dirA, "Work", "Sub", "b.md")))
	must(t, os.Remove(filepath.Join(dirB, "work", "sub", "a.md")))
	want(map[string]string{"c.md": "c"})
}

// An ignore pattern matches by case. A folder keeps its name here when the
// peer's would have the pattern stop matching something in it, or start to.
func TestFolderCaseRenameKeepsWhatIsIgnored(t *testing.T) {
	for name, there := range map[string]bool{"on this Mac": true, "taken off this Mac": false} {
		t.Run(name, func(t *testing.T) {
			a, b, dirA, dirB := macs(t)
			writeFile(t, dirA, "Work/a.md", "a")
			writeFile(t, dirA, "Work/Private/p.md", "p")
			must(t, SyncOnce(a, b, "notes"))
			must(t, b.SetLibraryIgnore("notes", []string{"/Work/Private/"}))
			_, err := b.ScanLibrary("notes")
			must(t, err)
			if there {
				writeFile(t, dirB, "Work/Private/p.md", "only here")
			} else {
				must(t, os.RemoveAll(filepath.Join(dirB, "Work", "Private")))
			}
			renameIn(t, dirA, "Work", "work")
			ia, err := a.ExportIndex("notes")
			must(t, err)
			must(t, b.PullFrom(ia, a.GetBlob))
			_, err = b.ScanLibrary("notes")
			must(t, err)
			if ents, err := os.ReadDir(dirB); err != nil || !hasName(ents, "Work") {
				t.Fatalf("the folder took the peer's name: %v, %v", ents, err)
			}
			if there {
				wantFile(t, dirB, "Work/Private/p.md", "only here")
			} else {
				wantGone(t, dirB, "Work/Private/p.md")
			}
			for p, e := range b.Index("notes").Entries {
				if !e.Incomplete && !e.Deleted && filepath.Base(p) == "p.md" {
					t.Fatalf("%s syncs again", p)
				}
			}
		})
	}
}

// A folder with something in it that this device can't read, and that the
// peer still has, keeps its name: the rename would record a delete with no
// content to follow it.
func TestUnmovableFolders(t *testing.T) {
	stub := entry("Work/Sub/stub.md", "h1")
	stub.Incomplete = true
	local := index("notes", entry("Work/a.md", "h2"), stub, entry("Other/b.md", "h3"))
	keep, _ := unmovable(local, index("notes", entry("Work/Sub/stub.md", "h1")))
	if len(keep) != 2 || !keep["Work"] || !keep["Work/Sub"] {
		t.Fatalf("keep %v", keep)
	}
	gone := entry("Work/Sub/stub.md", "h1", "B")
	gone.Deleted = true
	if keep, _ := unmovable(local, index("notes", gone)); len(keep) != 0 {
		t.Fatalf("keep %v once the peer deleted it", keep)
	}
}

// respell gives a peer's paths the spellings here, and passes over versions
// this device deleted under another spelling.
func TestRespellTakesTheSpellingsHere(t *testing.T) {
	deleted := func(e reconcile.Entry) reconcile.Entry {
		e.Deleted = true
		return e
	}
	dir := entry("Work", "")
	dir.Kind = reconcile.KindDir
	local := index("notes", dir, entry("Work/a.md", "h1"), entry("Work/b.md", "h2"), deleted(entry("Work/old.md", "h3", "B")))
	theirs := entry("work", "")
	theirs.Kind = reconcile.KindDir
	remote := index("notes", theirs, entry("work/A.md", "h9", "B"), deleted(entry("work/B.md", "h2", "B")), entry("work/OLD.md", "h3"), entry("work/New.md", "h4"))
	got, ok := respell(local, remote)
	if !ok {
		t.Fatal("refused")
	}
	have := map[string]string{}
	for p, e := range got.Entries {
		if p != e.Path {
			t.Errorf("%s is at %s", e.Path, p)
		}
		have[p] = fmt.Sprint(e.Hash, " ", e.Deleted)
	}
	want := map[string]string{"Work": " false", "Work/a.md": "h9 false", "Work/b.md": "h2 true", "Work/New.md": "h4 false"}
	if fmt.Sprint(have) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", have, want)
	}
	// A record no newer than the peer's version asks for the file back.
	back, _ := respell(index("notes", deleted(entry("a.md", "h1"))), index("notes", entry("a.md", "h1")))
	if e, ok := back.Entries["a.md"]; !ok || e.Deleted {
		t.Fatalf("a file asked for back: %+v", back.Entries)
	}
	if _, ok := respell(local, index("notes", entry("x.md", "h1"), entry("X.md", "h2"))); ok {
		t.Fatal("took two live spellings of one name")
	}
}

// A conflict copy keeps the case its name had when the file's own is
// changed. When the same content loses again, the copy is found under it.
func TestAConflictSettlesWhenItsCopysNameDiffersInCase(t *testing.T) {
	if !fsmeta.FoldsCase(t.TempDir()) {
		t.Skip("needs a volume that folds case, as Macs have")
	}
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "Note.md", "one")
	must(t, SyncOnce(a, b, "notes"))
	copyOf := reconcile.ConflictPath("NOTE.md", b.Index("notes").Entries["Note.md"].Hash)
	writeFile(t, dirA, copyOf, "one")
	must(t, SyncOnce(a, b, "notes"))
	writeFile(t, dirA, "Note.md", "two")
	must(t, SyncOnce(a, b, "notes"))

	// "one" is written again on one Mac while the other makes a newer edit.
	writeFile(t, dirA, "Note.md", "one")
	touch(t, dirA, "Note.md", time.Now().Add(-time.Hour))
	writeFile(t, dirB, "Note.md", "three")
	must(t, SyncOnce(a, b, "notes"))
	want := map[string]string{"Note.md": "three", copyOf: "one"}
	wantFiles(t, "the first Mac", dirA, want)
	wantFiles(t, "the second Mac", dirB, want)
	wantQuiet(t, a, b)
}

// A conflict copy is moved back over the file it's a copy of, which deletes
// the copy. When the same content loses again on a device that never had
// the copy, the new one is newer than that delete, which would otherwise
// remove it everywhere.
func TestACopyMadeAgainOutlivesTheDeleteOfTheFirst(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	folds := func(string) bool { return true }
	a.FoldProbe, b.FoldProbe = folds, folds
	now := time.Now()
	writeFile(t, dirA, "note.md", "one")
	touch(t, dirA, "note.md", now.Add(-2*time.Hour))
	writeFile(t, dirB, "note.md", "two")
	touch(t, dirB, "note.md", now.Add(-time.Hour))
	one := copyOf("note.md", "one")
	pull(t, a, b)
	wantFiles(t, "the first Mac", dirA, map[string]string{"note.md": "two", one: "one"})
	must(t, os.Rename(filepath.Join(dirA, one), filepath.Join(dirA, "note.md")))
	writeFile(t, dirB, "note.md", "three")

	// The other Mac makes the copy, and this one learns of it from there.
	pull(t, b, a)
	want := map[string]string{"note.md": "three", one: "one"}
	wantFiles(t, "the second Mac", dirB, want)
	pull(t, a, b)
	wantFiles(t, "the first Mac", dirA, want)
	must(t, SyncOnce(a, b, "notes"))
	wantFiles(t, "the second Mac", dirB, want)
	wantQuiet(t, a, b)
}
