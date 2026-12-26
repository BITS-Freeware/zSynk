package apply

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/reconcile"
)

func TestRenameCaseFollowsAChangeOfCase(t *testing.T) {
	f := newFixture(t)
	f.file("notes.md", "v1")
	must(t, f.env.RenameCase("notes.md", "Notes.md", f.idx.Entries["notes.md"]))
	if got := f.read("Notes.md"); got != "v1" || !f.listed("Notes.md") || f.listed("notes.md") {
		t.Fatalf("Notes.md: %q; listed as Notes.md %v, as notes.md %v", got, f.listed("Notes.md"), f.listed("notes.md"))
	}
}

func TestRenameCaseTakesAFolderWithAllItHolds(t *testing.T) {
	f := newFixture(t)
	f.file("Work/notes.md", "v1")
	f.write("Work/new.md", "new since the scan")
	must(t, f.env.RenameCase("Work", "work", reconcile.Entry{Path: "Work", Kind: reconcile.KindDir}))
	if !f.listed("work") || f.listed("Work") || f.read("work/notes.md") != "v1" || f.read("work/new.md") != "new since the scan" {
		t.Fatalf("listed as work %v, as Work %v", f.listed("work"), f.listed("Work"))
	}
}

func TestRenameCaseLeavesAChangedFile(t *testing.T) {
	f := newFixture(t)
	f.file("notes.md", "v1")
	f.write("notes.md", "edited since the scan")
	if err := f.env.RenameCase("notes.md", "Notes.md", f.idx.Entries["notes.md"]); !errors.Is(err, ErrChangedSinceScan) {
		t.Fatalf("err = %v", err)
	}
	if got := f.read("notes.md"); got != "edited since the scan" || !f.listed("notes.md") || f.listed("Notes.md") {
		t.Fatal("moved a file that changed since the scan")
	}
}

// Where the new name is another file, the volume doesn't fold case, so the
// two names aren't one file and nothing moves.
func TestRenameCaseLeavesAnotherFileAtTheNewName(t *testing.T) {
	f := newFixture(t)
	f.file("notes.md", "v1")
	f.write("Notes.md", "another file")
	if f.read("notes.md") != "v1" {
		t.Skip("the file system folds case")
	}
	if err := f.env.RenameCase("notes.md", "Notes.md", f.idx.Entries["notes.md"]); !errors.Is(err, ErrChangedSinceScan) {
		t.Fatalf("err = %v", err)
	}
	if f.read("notes.md") != "v1" || f.read("Notes.md") != "another file" {
		t.Fatal("changed a file")
	}
}

func TestRenameCaseRefusesOtherNames(t *testing.T) {
	f := newFixture(t)
	f.file("a/notes.md", "v1")
	for _, to := range []string{"a/notes.md", "A/notes.md", "a/other.md", "../notes.md", "a/NOTES.md/x"} {
		if err := f.env.RenameCase("a/notes.md", to, f.idx.Entries["a/notes.md"]); err == nil {
			t.Fatalf("renamed to %q", to)
		}
		if f.read("a/notes.md") != "v1" {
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
