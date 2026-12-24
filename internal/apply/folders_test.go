package apply

import (
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/reconcile"
	"github.com/BITS-Freeware/zSynk/internal/vector"
)

var folder = content{kind: reconcile.KindDir}

// folderAt makes the folder rel and records it, as a scan would.
func (f *fixture) folderAt(rel string) {
	f.t.Helper()
	must(f.t, os.MkdirAll(f.abs(rel), 0o700))
	f.scanned(rel, folder)
}

func delFolder(rel string) reconcile.Op {
	op := del(rel)
	op.KindFile = reconcile.KindDir
	return op
}

func TestApplyMakesFolders(t *testing.T) {
	f := newFixture(t)
	f.apply(set("Archive/2026", folder), set("Inbox", folder))
	for _, rel := range []string{"Archive/2026", "Inbox"} {
		if st, err := os.Stat(f.abs(rel)); err != nil || !st.IsDir() {
			t.Fatalf("%s isn't a folder: %v", rel, err)
		}
		if e := f.idx.Entries[rel]; e.Kind != reconcile.KindDir || e.Deleted {
			t.Fatalf("%s recorded as %+v", rel, e)
		}
	}
	// A folder that's already there, made by a file written into it, is
	// the one wanted.
	f.write("Drafts/a.md", "a")
	f.apply(set("Drafts", folder))
	if f.read("Drafts/a.md") != "a" {
		t.Fatal("making a folder that was there changed what it held")
	}
}

// A folder isn't made where a file is that the index doesn't know yet.
func TestApplyLeavesANewFileWhereAFolderWouldGo(t *testing.T) {
	f := newFixture(t)
	f.write("Inbox", "a new file")
	deferred, err := f.env.Apply([]reconcile.Op{set("Inbox", folder)}, f.idx)
	if err != nil || !slices.Equal(deferred, []string{"Inbox"}) {
		t.Fatalf("deferred %v, err %v", deferred, err)
	}
	if f.read("Inbox") != "a new file" {
		t.Fatal("the new file changed")
	}
}

func TestApplyRemovesOnlyEmptyFolders(t *testing.T) {
	f := newFixture(t)
	f.folderAt("Empty")
	f.folderAt("Junk")
	f.write("Junk/.DS_Store", "finder")
	f.write("Junk/Thumbs.db", "thumbs")
	f.write("Junk/._a.md", "apple double")
	f.folderAt("Kept")
	f.write("Kept/new.md", "made here")
	f.write("Kept/.DS_Store", "finder")
	f.folderAt("Linked")
	must(t, os.Symlink("elsewhere", f.abs("Linked/._link")))

	deferred, err := f.env.Apply([]reconcile.Op{delFolder("Empty"), delFolder("Junk"), delFolder("Kept"), delFolder("Linked")}, f.idx)
	must(t, err)
	slices.Sort(deferred)
	if !slices.Equal(deferred, []string{"Kept", "Linked"}) {
		t.Fatalf("deferred %v, want Kept and Linked", deferred)
	}
	for _, rel := range []string{"Empty", "Junk"} {
		if f.exists(rel) || !f.idx.Entries[rel].Deleted {
			t.Fatalf("%s wasn't removed: %+v", rel, f.idx.Entries[rel])
		}
	}
	// A folder that stays keeps everything in it, the system's files too.
	if f.read("Kept/new.md") != "made here" || f.read("Kept/.DS_Store") != "finder" || !f.exists("Linked/._link") {
		t.Fatal("a folder that stayed lost what it held")
	}
	if f.idx.Entries["Kept"].Deleted {
		t.Fatal("a folder that stayed was recorded as deleted")
	}
}

// Folders are removed after the files they held, the deepest first, so one
// sync removes a whole tree.
func TestApplyRemovesFoldersAfterWhatTheyHeld(t *testing.T) {
	f := newFixture(t)
	f.folderAt("a")
	f.folderAt("a/b")
	f.file("a/b/x.md", "x")
	f.file("a/y.md", "y")
	f.apply(delFolder("a"), delFolder("a/b"), del("a/b/x.md"), del("a/y.md"))
	if f.exists("a") {
		t.Fatal("the tree wasn't removed")
	}
	f.wantSnapshot("a/b/x.md", "x")
}

func TestApplyReplacesAFileWithAFolder(t *testing.T) {
	f := newFixture(t)
	f.file("Notes", "a file")
	f.apply(set("Notes", folder), set("Notes/a.md", f.blob("a")))
	if f.read("Notes/a.md") != "a" {
		t.Fatal("the folder didn't replace the file")
	}
	f.wantSnapshot("Notes", "a file")
}

func TestApplyReplacesAnEmptyFolderWithAFile(t *testing.T) {
	f := newFixture(t)
	f.folderAt("Notes")
	f.file("Notes/a.md", "a")
	f.write("Notes/.DS_Store", "finder")
	f.apply(set("Notes", f.blob("now a file")), del("Notes/a.md"))
	if f.read("Notes") != "now a file" {
		t.Fatal("the file didn't replace the folder")
	}
	if e := f.idx.Entries["Notes"]; e.Kind != reconcile.KindFile {
		t.Fatalf("recorded as %+v", e)
	}
}

// A folder that still holds something isn't replaced. The file goes beside
// it as a conflict copy, and the index takes the file's version at the
// path, so the next scan records the folder as newer.
func TestApplyKeepsAFolderThatHoldsFiles(t *testing.T) {
	f := newFixture(t)
	f.folderAt("Notes")
	f.write("Notes/new.md", "made here")
	c := f.blob("now a file")
	deferred, err := f.env.Apply([]reconcile.Op{set("Notes", c)}, f.idx)
	if err != nil || len(deferred) > 0 {
		t.Fatalf("deferred %v, err %v", deferred, err)
	}
	f.wantNoStaging()
	if f.read("Notes/new.md") != "made here" {
		t.Fatal("the folder lost what it held")
	}
	if got := f.read(reconcile.ConflictPath("Notes", c.hash)); got != "now a file" {
		t.Fatalf("conflict copy holds %q", got)
	}
	e := f.idx.Entries["Notes"]
	if e.Kind != reconcile.KindFile || e.Hash != c.hash || !vector.Equal(e.Vector, set("Notes", c).Vector) {
		t.Fatalf("the index holds %+v at the folder's path, want the file's version", e)
	}
	// The next scan finds a folder where the index has a file: a new
	// version, newer than the file's.
	next, _ := reconcile.Advance(f.idx, "A", []reconcile.ScanItem{{Path: "Notes", Kind: reconcile.KindDir}}, reconcile.AdvanceOptions{})
	if got := next.Entries["Notes"]; got.Kind != reconcile.KindDir || !vector.Dominates(got.Vector, e.Vector) {
		t.Fatalf("the scan recorded %+v", got)
	}
}

// A path under what the index holds as a file waits: the peer whose folder
// it's in settles the folder first.
func TestApplyWaitsForAFolderThatIsAFileHere(t *testing.T) {
	f := newFixture(t)
	f.file("Notes", "a file")
	deferred, err := f.env.Apply([]reconcile.Op{set("Notes/b.md", f.blob("b"))}, f.idx)
	if err != nil || !slices.Equal(deferred, []string{"Notes/b.md"}) {
		t.Fatalf("deferred %v, err %v", deferred, err)
	}
	if f.read("Notes") != "a file" {
		t.Fatal("the file changed")
	}
}

func TestRemoveFolderReportsWhatKeepsIt(t *testing.T) {
	f := newFixture(t)
	f.write("Kept/a.md", "a")
	if err := f.env.removeFolder("Kept"); !errors.Is(err, ErrFolderNotEmpty) {
		t.Fatalf("removeFolder = %v, want ErrFolderNotEmpty", err)
	}
}
