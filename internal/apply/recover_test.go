package apply

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/journal"
)

const txA = "tx-00000000000000a1"

// interrupted journals a transaction that stopped after steps, as a crash
// would leave it, and returns its staging directory.
func (f *fixture) interrupted(tx, op, rel string, steps ...journal.Status) string {
	f.t.Helper()
	for _, st := range steps {
		_, err := f.j.Append(journal.Record{ID: tx, Status: st, FolderID: "lib", Op: op, Path: rel, Staging: f.staged(tx)})
		must(f.t, err)
	}
	stage := f.abs(f.staged(tx))
	must(f.t, os.MkdirAll(stage, 0o700))
	return stage
}

// staged returns where the fixture's data folder stages tx, relative to the
// library.
func (f *fixture) staged(tx string) string { return f.env.stageRoot + "/" + tx }

// wantFinished checks that tx is closed, including in the journal on disk.
func (f *fixture) wantFinished(tx string) {
	f.t.Helper()
	if !f.j.Finished(tx) {
		f.t.Fatalf("%s is still open", tx)
	}
	reopened, err := journal.Open(filepath.Dir(f.j.Path()))
	must(f.t, err)
	if !reopened.Finished(tx) {
		f.t.Fatalf("%s is open again after reopening the journal", tx)
	}
}

func TestRecoverRollsBackAHalfSwappedPackage(t *testing.T) {
	f := newFixture(t)
	old := map[string]string{"Index.xml": "old", "Data/a.png": "a"}
	f.pkg("Doc.pages", old)
	stage := f.interrupted(txA, "set", "Doc.pages", journal.StatusStarted, journal.StatusPrepared)
	f.write(f.staged(txA)+"/new/Index.xml", "new")
	// The crash came after the old package was set aside, before the new one moved in.
	must(t, os.Rename(f.abs("Doc.pages"), filepath.Join(stage, "old")))

	must(t, f.env.Recover())
	if got := tree(t, f.abs("Doc.pages")); !maps.Equal(got, old) {
		t.Fatalf("got %v", got)
	}
	f.wantFinished(txA)
	f.wantNoStaging()
}

func TestRecoverKeepsACompletedSwap(t *testing.T) {
	f := newFixture(t)
	f.pkg("Doc.pages", map[string]string{"Index.xml": "old"})
	stage := f.interrupted(txA, "set", "Doc.pages", journal.StatusStarted, journal.StatusPrepared)
	must(t, os.Rename(f.abs("Doc.pages"), filepath.Join(stage, "old")))
	// The new package moved in; the crash came before the commit was journaled.
	f.write("Doc.pages/Index.xml", "new")

	must(t, f.env.Recover())
	if got := tree(t, f.abs("Doc.pages")); !maps.Equal(got, map[string]string{"Index.xml": "new"}) {
		t.Fatalf("got %v", got)
	}
	f.wantFinished(txA)
	f.wantNoStaging()
}

func TestRecoverDiscardsAStartedTransaction(t *testing.T) {
	f := newFixture(t)
	f.file("a.md", "current")
	f.interrupted(txA, "set", "a.md", journal.StatusStarted)
	f.write(f.staged(txA)+"/new", "half writ")

	must(t, f.env.Recover())
	if got := f.read("a.md"); got != "current" {
		t.Fatalf("got %q", got)
	}
	f.wantFinished(txA)
	f.wantNoStaging()
}

func TestRecoverPutsBackAnInterruptedDelete(t *testing.T) {
	f := newFixture(t)
	f.file("notes/a.md", "keep me")
	stage := f.interrupted(txA, "delete", "notes/a.md", journal.StatusStarted, journal.StatusPrepared)
	must(t, os.Rename(f.abs("notes/a.md"), filepath.Join(stage, "old")))

	must(t, f.env.Recover())
	if got := f.read("notes/a.md"); got != "keep me" {
		t.Fatalf("got %q", got)
	}
	f.wantFinished(txA)
	f.wantNoStaging()
}

func TestRecoverKeepsWhatAppearedAfterTheCrash(t *testing.T) {
	f := newFixture(t)
	f.pkg("Doc.pages", map[string]string{"Index.xml": "old"})
	stage := f.interrupted(txA, "set", "Doc.pages", journal.StatusStarted, journal.StatusPrepared)
	f.write(f.staged(txA)+"/new/Index.xml", "incoming")
	must(t, os.Rename(f.abs("Doc.pages"), filepath.Join(stage, "old")))
	f.write("Doc.pages/Index.xml", "saved after the crash")

	must(t, f.env.Recover())
	if got := f.read("Doc.pages/Index.xml"); got != "saved after the crash" {
		t.Fatalf("got %q", got)
	}
	f.wantFinished(txA)
}

func TestRecoverLeavesLegacyStagingAlone(t *testing.T) {
	f := newFixture(t)
	legacy := filepath.Join(t.TempDir(), "lib-0", "file")
	must(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	must(t, os.WriteFile(legacy, []byte("staged by an older version"), 0o600))
	for _, st := range []journal.Status{journal.StatusStarted, journal.StatusPrepared} {
		_, err := f.j.Append(journal.Record{ID: "lib-0", Status: st, FolderID: "lib", Op: "set", Path: "Doc.md", Staging: legacy})
		must(t, err)
	}

	must(t, f.env.Recover())
	if f.exists("Doc.md") {
		t.Fatal("moved an older version's staging into the library")
	}
	if b, err := os.ReadFile(legacy); err != nil || string(b) != "staged by an older version" {
		t.Fatalf("older staging changed: %q, %v", b, err)
	}
	f.wantFinished("lib-0")
}

func TestRecoverOnlyTouchesItsOwnLibrary(t *testing.T) {
	f := newFixture(t)
	f.file("Plan.md", "docs library file")
	notesRoot := t.TempDir()
	const txB = "tx-00000000000000b2"
	staged := filepath.Join(notesRoot, ".synk", "staging", txB, "new")
	must(t, os.MkdirAll(filepath.Dir(staged), 0o700))
	must(t, os.WriteFile(staged, []byte("notes library content"), 0o600))
	for _, st := range []journal.Status{journal.StatusStarted, journal.StatusPrepared} {
		_, err := f.j.Append(journal.Record{ID: txB, Status: st, FolderID: "notes", Op: "set", Path: "Plan.md", Staging: ".synk/staging/" + txB})
		must(t, err)
	}

	must(t, f.env.Recover())
	if got := f.read("Plan.md"); got != "docs library file" {
		t.Fatalf("recovering another library's write changed this one: %q", got)
	}
	if f.j.Finished(txB) {
		t.Fatal("closed another library's transaction")
	}

	notes, err := Open(notesRoot, "notes", ownerA, f.store, f.vault, f.j)
	must(t, err)
	defer notes.Close()
	must(t, notes.Recover())
	if !f.j.Finished(txB) {
		t.Fatal("the notes library didn't recover its own transaction")
	}
	if _, err := os.Stat(filepath.Join(notesRoot, "Plan.md")); err == nil {
		t.Fatal("finished a write that never reached its commit point")
	}
}

func TestRecoverSweepsAbandonedStaging(t *testing.T) {
	f := newFixture(t)
	f.write(f.staged("tx-00000000000000d4")+"/new", "left by a finished transaction")
	f.write(f.staged("stray")+"/file", "unknown")
	must(t, f.env.Recover())
	f.wantNoStaging()
}

// Two data folders pointed at one library folder each recover only their
// own staging: the other's journal may still need what it staged (the
// audit's E14).
func TestRecoverLeavesAnotherDataFoldersStaging(t *testing.T) {
	f := newFixture(t)
	f.file("notes/a.md", "keep me")
	stage := f.interrupted(txA, "delete", "notes/a.md", journal.StatusStarted, journal.StatusPrepared)
	must(t, os.Rename(f.abs("notes/a.md"), filepath.Join(stage, "old")))

	other, err := journal.Open(t.TempDir())
	must(t, err)
	b, err := Open(f.root, "lib", ownerB, f.store, f.vault, other)
	must(t, err)
	defer b.Close()
	must(t, b.Recover())
	if _, err := os.Stat(filepath.Join(stage, "old")); err != nil {
		t.Fatalf("another data folder's recovery removed this one's staging: %v", err)
	}

	must(t, f.env.Recover())
	if got := f.read("notes/a.md"); got != "keep me" {
		t.Fatalf("got %q", got)
	}
	f.wantFinished(txA)
	f.wantNoStaging()
}

// Staging from before owners, in .synk/staging itself, may belong to any
// data folder, so only a transaction this journal has open recovers it.
func TestRecoverLeavesStagingFromBeforeOwners(t *testing.T) {
	f := newFixture(t)
	f.write(stagingDir+"/tx-00000000000000d6/old", "set aside by another data folder")
	f.write(stagingDir+"/stray/file", "unknown")
	f.file("Doc.md", "current")
	const txC = "tx-00000000000000c3"
	for _, st := range []journal.Status{journal.StatusStarted, journal.StatusPrepared} {
		_, err := f.j.Append(journal.Record{ID: txC, Status: st, FolderID: "lib", Op: "delete", Path: "Doc.md", Staging: stagingDir + "/" + txC})
		must(t, err)
	}
	must(t, os.MkdirAll(f.abs(stagingDir+"/"+txC), 0o700))
	must(t, os.Rename(f.abs("Doc.md"), f.abs(stagingDir+"/"+txC+"/old")))

	must(t, f.env.Recover())
	for _, rel := range []string{stagingDir + "/tx-00000000000000d6/old", stagingDir + "/stray/file"} {
		if !f.exists(rel) {
			t.Fatalf("removed %s, which this data folder can't account for", rel)
		}
	}
	if got := f.read("Doc.md"); got != "current" {
		t.Fatalf("didn't roll back its own transaction from before owners: %q", got)
	}
	if f.exists(stagingDir + "/" + txC) {
		t.Fatal("left its own finished staging")
	}
	f.wantFinished(txC)
}

// A damaged journal may have lost the line that kept a transaction open, so
// staging that looks abandoned is kept rather than swept (finding E11).
func TestRecoverKeepsStagingWhenTheJournalIsDamaged(t *testing.T) {
	f := newFixture(t)
	f.write(f.staged("tx-00000000000000d5")+"/old", "set aside by a transaction whose record was lost")
	must(t, os.WriteFile(f.j.Path(), []byte("{not json\n{\"id\":\"x\",\"status\":\"committed\",\"folderId\":\"lib\"}\n"), 0o600))
	j, err := journal.Open(filepath.Dir(f.j.Path()))
	must(t, err)
	f.env.Journal = j
	must(t, f.env.Recover())
	if _, err := os.Stat(f.abs(f.staged("tx-00000000000000d5") + "/old")); err != nil {
		t.Fatalf("recovery swept staging a damaged journal can't account for: %v", err)
	}
}
