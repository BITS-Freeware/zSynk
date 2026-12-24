package apply

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/reconcile"
	"github.com/BITS-Freeware/zSynk/internal/vector"
)

// gone is a peer's delete record at rel, newer than the version here.
func (f *fixture) gone(rel string) reconcile.Entry {
	e := f.idx.Entries[rel]
	e.Deleted = true
	e.Vector = vector.Clone(e.Vector).Bump("peer")
	e.By = "peer"
	return e
}

func TestRenameCaseFollowsAChangeOfCase(t *testing.T) {
	f := newFixture(t)
	c := f.file("notes.md", "v1")
	before := f.idx.Entries["notes.md"]
	gone := f.gone("notes.md")

	must(t, f.env.RenameCase("notes.md", "Notes.md", gone, f.idx))
	if got := f.read("Notes.md"); got != "v1" || !f.listed("Notes.md") || f.listed("notes.md") {
		t.Fatalf("Notes.md: %q; listed as Notes.md %v, as notes.md %v", got, f.listed("Notes.md"), f.listed("notes.md"))
	}
	moved := f.idx.Entries["Notes.md"]
	if moved.Deleted || moved.Hash != c.hash || len(moved.Vector) != 0 {
		t.Fatalf("Notes.md entry: %+v", moved)
	}
	tomb := f.idx.Entries["notes.md"]
	if !tomb.Deleted || !vector.Equal(tomb.Vector, vector.Merge(before.Vector, gone.Vector)) || tomb.By != "peer" {
		t.Fatalf("notes.md entry: %+v", tomb)
	}
	// The peer's version at the new name replaces the one here.
	theirs := reconcile.Entry{Path: "Notes.md", Kind: reconcile.KindFile, Hash: "h2", Size: 2, Vector: vector.New().Bump("peer")}
	remote := reconcile.NewIndex("lib", "peer")
	remote.Entries["notes.md"], remote.Entries["Notes.md"] = gone, theirs
	ops := reconcile.Reconcile(f.idx, remote)
	if len(ops) != 1 || ops[0].Kind != reconcile.OpSet || ops[0].Path != "Notes.md" {
		t.Fatalf("ops after following: %+v", ops)
	}
}

func TestRenameCaseLeavesAChangedFile(t *testing.T) {
	f := newFixture(t)
	f.file("notes.md", "v1")
	gone := f.gone("notes.md")
	f.write("notes.md", "edited since the scan")
	if err := f.env.RenameCase("notes.md", "Notes.md", gone, f.idx); !errors.Is(err, ErrChangedSinceScan) {
		t.Fatalf("err = %v", err)
	}
	if got := f.read("notes.md"); got != "edited since the scan" || !f.listed("notes.md") || f.listed("Notes.md") {
		t.Fatal("moved a file that changed since the scan")
	}
	if e := f.idx.Entries["notes.md"]; e.Deleted {
		t.Fatal("recorded a rename that didn't happen")
	}
}

// Where the new name is another file, the volume doesn't fold case, so the
// two names aren't one file and nothing moves.
func TestRenameCaseLeavesAnotherFileAtTheNewName(t *testing.T) {
	f := newFixture(t)
	f.file("notes.md", "v1")
	gone := f.gone("notes.md")
	f.write("Notes.md", "another file")
	if f.read("notes.md") != "v1" {
		t.Skip("the file system folds case")
	}
	if err := f.env.RenameCase("notes.md", "Notes.md", gone, f.idx); !errors.Is(err, ErrChangedSinceScan) {
		t.Fatalf("err = %v", err)
	}
	if f.read("notes.md") != "v1" || f.read("Notes.md") != "another file" {
		t.Fatal("changed a file")
	}
}

func TestRenameCaseRefusesOtherNames(t *testing.T) {
	f := newFixture(t)
	f.file("a/notes.md", "v1")
	gone := f.gone("a/notes.md")
	for _, to := range []string{"a/notes.md", "A/notes.md", "a/other.md", "../notes.md", "a/NOTES.md/x"} {
		if err := f.env.RenameCase("a/notes.md", to, gone, f.idx); err == nil {
			t.Fatalf("renamed to %q", to)
		}
		if f.read("a/notes.md") != "v1" || f.idx.Entries["a/notes.md"].Deleted {
			t.Fatalf("renaming to %q changed something", to)
		}
	}
}

// listed reports whether rel's folder lists a name spelled exactly as
// rel's. Where the file system folds case, a file opens under any
// spelling of its name, so only the listing shows which one it has.
func (f *fixture) listed(rel string) bool {
	f.t.Helper()
	ents, err := os.ReadDir(filepath.Dir(f.abs(rel)))
	if err != nil {
		f.t.Fatal(err)
	}
	for _, e := range ents {
		if e.Name() == filepath.Base(rel) {
			return true
		}
	}
	return false
}
