package engine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/apply"
	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/journal"
	"github.com/BITS-Freeware/zSynk/internal/lockfile"
)

// While another data folder works in a library's folder, this one neither
// scans it nor marks it as its own (the audit's E14, decision 0027).
func TestOneDataFolderWorksInAFolderAtATime(t *testing.T) {
	a := openNode(t, "A")
	dir := filepath.Join(t.TempDir(), "notes")
	must(t, a.EnableLibrary(config.Library{ID: "notes", Preset: "custom", Path: dir}))
	must(t, os.WriteFile(filepath.Join(dir, "a.md"), []byte("a"), 0o600))
	_, err := a.ScanLibrary("notes")
	must(t, err)
	root, _, err := readMarker(dir)
	must(t, err)

	lockPath := filepath.Join(dir, ".synk", "lock")
	other, err := lockfile.Acquire(lockPath)
	must(t, err)
	if _, err := a.ScanLibrary("notes"); !errors.Is(err, ErrLibraryInUse) {
		t.Fatalf("scanned a folder another data folder is working in: %v", err)
	}
	a.mu.Lock()
	_, _, err = a.openEnvLocked(a.Config.LibraryByID("notes"))
	a.mu.Unlock()
	if !errors.Is(err, ErrLibraryInUse) {
		t.Fatalf("opened a folder another data folder is working in to apply changes: %v", err)
	}
	b := openNode(t, "B")
	if err := b.EnableLibrary(config.Library{ID: "notes", Preset: "custom", Path: dir}); !errors.Is(err, ErrLibraryInUse) {
		t.Fatalf("added a folder another data folder is working in: %v", err)
	}
	if got, _, _ := readMarker(dir); got != root {
		t.Fatal("marked a folder another data folder is working in as its own")
	}

	must(t, other.Release())
	_, err = a.ScanLibrary("notes")
	must(t, err)
	// The lock lasts only as long as an operation, so the folder is free
	// again, and a drive holding it can be ejected.
	again, err := lockfile.Acquire(lockPath)
	must(t, err)
	must(t, again.Release())
}

// A data folder recovering a library folder leaves what another data folder
// staged there, so that one can still finish or undo it (the audit's E14).
func TestADataFolderLeavesAnothersStaging(t *testing.T) {
	a := openNode(t, "A")
	dir := filepath.Join(t.TempDir(), "notes")
	lib := config.Library{ID: "notes", Preset: "custom", Path: dir}
	must(t, a.EnableLibrary(lib))
	must(t, os.WriteFile(filepath.Join(dir, "Doc.md"), []byte("keep me"), 0o600))
	_, err := a.ScanLibrary("notes")
	must(t, err)

	// A stops partway through a delete: the file is set aside in its staging.
	const tx = "tx-00000000000000e1"
	staging := ".synk/staging/" + a.stageOwner + "/" + tx
	stage := filepath.Join(dir, filepath.FromSlash(staging))
	must(t, os.MkdirAll(stage, 0o700))
	must(t, os.Rename(filepath.Join(dir, "Doc.md"), filepath.Join(stage, "old")))
	for _, st := range []journal.Status{journal.StatusStarted, journal.StatusPrepared} {
		_, err := a.Journal.Append(journal.Record{ID: tx, Status: st, FolderID: "notes", Op: "delete", Path: "Doc.md", Staging: staging})
		must(t, err)
	}
	must(t, a.Close())

	b := openNode(t, "B")
	must(t, b.EnableLibrary(lib))
	_, err = b.ScanLibrary("notes")
	must(t, err)
	if _, err := os.Stat(filepath.Join(stage, "old")); err != nil {
		t.Fatalf("another data folder removed what A set aside: %v", err)
	}
	must(t, b.Close())

	// B has bound the folder, so A takes it back by adding it again, and
	// then finishes what it started.
	restarted := openNodeAt(t, a.DataDir, "A")
	must(t, restarted.RemoveLibrary("notes"))
	must(t, restarted.EnableLibrary(lib))
	_, err = restarted.ScanLibrary("notes")
	must(t, err)
	if got, err := os.ReadFile(filepath.Join(dir, "Doc.md")); err != nil || string(got) != "keep me" {
		t.Fatalf("Doc.md after A recovered: %q, %v", got, err)
	}
}

// Each data folder stages in a folder of its own, named the same from one
// run to the next.
func TestEachDataFolderStagesInItsOwnFolder(t *testing.T) {
	a, b, _, dirB := pairedLibrary(t)
	if !apply.ValidOwner(a.stageOwner) || a.stageOwner == b.stageOwner {
		t.Fatalf("owners %q and %q", a.stageOwner, b.stageOwner)
	}
	owner := b.stageOwner
	must(t, b.Close())
	b = openNodeAt(t, b.DataDir, "B")
	if b.stageOwner != owner {
		t.Fatalf("owner changed across a restart: %q, then %q", owner, b.stageOwner)
	}
	must(t, os.WriteFile(filepath.Join(a.Config.LibraryByID("notes").Path, "x.md"), []byte("x"), 0o600))
	must(t, SyncOnce(a, b, "notes"))
	if got, err := os.ReadFile(filepath.Join(dirB, "x.md")); err != nil || string(got) != "x" {
		t.Fatalf("x.md: %q, %v", got, err)
	}
	ents, err := os.ReadDir(filepath.Join(dirB, ".synk", "staging"))
	must(t, err)
	if len(ents) != 1 || ents[0].Name() != owner {
		t.Fatalf("staging holds %v, want only %s", ents, owner)
	}
}
