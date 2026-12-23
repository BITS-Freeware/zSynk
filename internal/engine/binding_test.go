package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/reconcile"
	"github.com/BITS-Freeware/zSynk/internal/vector"
)

// The tests in this file cover decision 0019: a library's index is bound to
// the folder it describes and to the data folder that keeps it, and this
// device's versions are counted under a key that a lost or rolled-back index
// never reuses.

// reopen closes n and opens its data folder again, as a restart does.
func reopen(t *testing.T, n *Node) *Node {
	t.Helper()
	must(t, n.Close())
	return openNodeAt(t, n.DataDir, n.Device.Name)
}

// copyTree copies src to dst as a backup and a restore do: file by file,
// so every copy is a new file.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	must(t, filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o700)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(to, raw, 0o600)
	}))
}

// wantText fails unless some file under dir holds text.
func wantText(t *testing.T, dir, text string) {
	t.Helper()
	if !strings.Contains(catAll(t, dir), text) {
		t.Fatalf("%q is gone from %s", text, dir)
	}
}

// Finding E1: removing a library and adding its ID again on another folder
// read every file the first folder had and the second lacked as deleted,
// and sent the deletes to the other device. The two folders now merge:
// nothing is deleted anywhere, and where both have a file, both versions
// are kept.
func TestReaddingALibraryOnAnotherFolderDeletesNothing(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprint("restart=", restart), func(t *testing.T) {
			a, b, dirA, dirB := pairedLibrary(t)
			writeFile(t, dirA, ".obsidian/app.json", `{"theme":"light"}`)
			writeFile(t, dirA, "Diary.md", "diary")
			writeFile(t, dirA, "Novel.md", "novel")
			must(t, SyncOnce(a, b, "notes"))
			wantFile(t, dirB, "Novel.md", "novel")

			must(t, a.RemoveLibrary("notes"))
			if restart {
				a = reopen(t, a)
			}
			other := filepath.Join(t.TempDir(), "work")
			writeFile(t, other, ".obsidian/app.json", `{"theme":"dark"}`)
			writeFile(t, other, "Work.md", "work")
			must(t, a.EnableLibrary(config.Library{ID: "notes", Preset: "custom", Path: other}))
			must(t, SyncOnce(a, b, "notes"))

			for _, dir := range []string{dirB, other} {
				wantFile(t, dir, "Diary.md", "diary")
				wantFile(t, dir, "Novel.md", "novel")
				wantFile(t, dir, "Work.md", "work")
				wantText(t, dir, "light")
				wantText(t, dir, "dark")
			}
			wantFile(t, dirA, "Diary.md", "diary")
		})
	}
}

// Finding E2: removing a library and adding the same folder again without a
// restart started it over with an empty index, so the other device's older
// version beat the edit made in between. The kept index is resumed instead.
func TestRemoveAndReaddKeepsANewerLocalEdit(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "a.md", "v1")
	must(t, SyncOnce(a, b, "notes"))
	writeFile(t, dirA, "a.md", "v2")
	must(t, SyncOnce(a, b, "notes"))
	wantFile(t, dirB, "a.md", "v2")

	must(t, a.RemoveLibrary("notes"))
	writeFile(t, dirA, "a.md", "v3")
	must(t, a.EnableLibrary(config.Library{ID: "notes", Preset: "custom", Path: dirA}))
	must(t, SyncOnce(a, b, "notes"))

	wantFile(t, dirA, "a.md", "v3")
	wantFile(t, dirB, "a.md", "v3")
	if hasConflict(dirA) || hasConflict(dirB) {
		t.Fatal("resuming the kept index made a conflict copy")
	}
}

// Finding E2, the wider hazard: an index that's lost restarts this device's
// counters, so an edit made afterwards looked older than the version the
// other device already had from before, and was replaced by it. A library
// whose index is gone starts a history that no older version can beat.
func TestALostIndexNeverLetsAnOlderVersionWin(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "a.md", "v1")
	must(t, SyncOnce(a, b, "notes"))
	writeFile(t, dirA, "a.md", "v2")
	must(t, SyncOnce(a, b, "notes"))

	must(t, a.Close())
	must(t, os.Remove(a.indexPath("notes")))
	a = openNodeAt(t, a.DataDir, "A")
	writeFile(t, dirA, "a.md", "v3 after the index was lost")
	must(t, SyncOnce(a, b, "notes"))

	for _, dir := range []string{dirA, dirB} {
		wantText(t, dir, "v3 after the index was lost")
		wantText(t, dir, "v2")
	}
}

// Finding E3: a data folder restored from a backup brings back an old index,
// whose counters the device then used again. An edit made after the restore
// lost to a version the other device made from one this device had made
// after the backup. A data folder that isn't the one that wrote the index
// counts new versions under a new key, so the edit and the other device's
// version are kept side by side.
func TestARestoredDataFolderKeepsEditsMadeAfterTheRestore(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "a.md", "v1")
	must(t, SyncOnce(a, b, "notes"))

	must(t, a.Close())
	backup := t.TempDir()
	copyTree(t, a.DataDir, filepath.Join(backup, "data"))
	copyTree(t, dirA, filepath.Join(backup, "notes"))
	a = openNodeAt(t, a.DataDir, "A")

	writeFile(t, dirA, "a.md", "v2")
	must(t, SyncOnce(a, b, "notes"))
	writeFile(t, dirB, "a.md", "v3 from B")
	must(t, SyncOnce(a, b, "notes"))
	wantFile(t, dirA, "a.md", "v3 from B")

	// The disk fails, and the backup comes back.
	must(t, a.Close())
	must(t, os.RemoveAll(a.DataDir))
	must(t, os.RemoveAll(dirA))
	copyTree(t, filepath.Join(backup, "data"), a.DataDir)
	copyTree(t, filepath.Join(backup, "notes"), dirA)
	a = openNodeAt(t, a.DataDir, "A")
	writeFile(t, dirA, "a.md", "v4 after the restore")
	must(t, SyncOnce(a, b, "notes"))

	for _, dir := range []string{dirA, dirB} {
		wantText(t, dir, "v4 after the restore")
		wantText(t, dir, "v3 from B")
	}
}

// A rollback the data folder can't see, such as a disk image put back in
// place, shows when another device holds a version this device made that
// its index no longer knows. The device then counts under a new key, and
// what it made since can't be replaced by a version it never saw.
func TestARollbackAPeerRevealsKeepsBothVersions(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "f.md", "f1")
	writeFile(t, dirA, "g.md", "g1")
	must(t, SyncOnce(a, b, "notes"))
	saved, err := os.ReadFile(a.indexPath("notes"))
	must(t, err)

	writeFile(t, dirA, "f.md", "f2")
	writeFile(t, dirA, "g.md", "g2")
	must(t, SyncOnce(a, b, "notes"))
	writeFile(t, dirB, "f.md", "f3 from B")
	must(t, SyncOnce(a, b, "notes"))

	// The index and the files go back to the first sync, in place.
	must(t, a.Close())
	must(t, os.WriteFile(a.indexPath("notes"), saved, 0o600))
	writeFile(t, dirA, "f.md", "f1")
	writeFile(t, dirA, "g.md", "g1")
	a = openNodeAt(t, a.DataDir, "A")
	writeFile(t, dirA, "f.md", "f4 after the rollback")

	if err := SyncOnce(a, b, "notes"); !errors.Is(err, ErrRolledBack) {
		t.Fatalf("the first sync after the rollback: %v; want ErrRolledBack", err)
	}
	must(t, SyncOnce(a, b, "notes"))
	for _, dir := range []string{dirA, dirB} {
		wantText(t, dir, "f4 after the rollback")
		wantText(t, dir, "f3 from B")
		wantText(t, dir, "g2")
	}
}

// The same rollback, found in a sync session over the network by the
// device that rolled back while it answers. Its index already went to the
// peer, with an edit counted twice under the old key that now looks newer
// than a version the peer has from before the rollback. The session stops
// before the peer applies it, and the next one keeps both versions.
func TestARollbackFoundInASessionStopsIt(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	addrA := listen(t, a)
	writeFile(t, dirA, "f.md", "f1")
	writeFile(t, dirA, "g.md", "g1")
	must(t, b.SyncWith(addrA, "notes"))
	saved, err := os.ReadFile(a.indexPath("notes"))
	must(t, err)
	writeFile(t, dirA, "f.md", "f2")
	writeFile(t, dirA, "g.md", "g2")
	must(t, b.SyncWith(addrA, "notes"))
	wantFile(t, dirB, "f.md", "f2")

	must(t, a.Close())
	must(t, os.WriteFile(a.indexPath("notes"), saved, 0o600))
	writeFile(t, dirA, "f.md", "f1")
	writeFile(t, dirA, "g.md", "g1")
	a = openNodeAt(t, a.DataDir, "A")
	addrA = listen(t, a)
	writeFile(t, dirA, "f.md", "f3 after the rollback")
	_, err = a.ScanLibrary("notes")
	must(t, err)
	writeFile(t, dirA, "f.md", "f4 after the rollback")

	if err := b.SyncWith(addrA, "notes"); err == nil {
		t.Fatal("a session after a rollback went ahead")
	}
	wantFile(t, dirB, "f.md", "f2")
	must(t, b.SyncWith(addrA, "notes"))
	for _, dir := range []string{dirA, dirB} {
		wantText(t, dir, "f4 after the rollback")
		wantText(t, dir, "f2")
	}
}

// Finding E11: an index file that can't be read stopped the daemon from
// starting. It's set aside, the status says so, and the library starts a new
// history that deletes nothing.
func TestADamagedIndexIsSetAsideAndNothingIsDeleted(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "a.md", "a")
	writeFile(t, dirA, "b.md", "b")
	must(t, SyncOnce(a, b, "notes"))

	must(t, a.Close())
	must(t, os.WriteFile(a.indexPath("notes"), []byte(`{"folderId":"notes","entries":{`), 0o600))
	a = openNodeAt(t, a.DataDir, "A")
	if notice := a.Status().Libraries[0].Notice; !strings.Contains(notice, "damaged") {
		t.Fatalf("the status doesn't say the index was damaged: %q", notice)
	}
	kept, err := filepath.Glob(a.indexPath("notes") + ".damaged-*")
	must(t, err)
	if len(kept) != 1 {
		t.Fatalf("the damaged index wasn't kept aside: %v", kept)
	}

	must(t, os.Remove(filepath.Join(dirA, "b.md")))
	writeFile(t, dirA, "c.md", "c")
	must(t, SyncOnce(a, b, "notes"))
	for _, dir := range []string{dirA, dirB} {
		wantFile(t, dir, "a.md", "a")
		wantFile(t, dir, "b.md", "b")
		wantFile(t, dir, "c.md", "c")
	}
}

// A different folder put where a library was, such as another drive mounted
// at the same place, is not scanned as the library, even when it holds some
// of the same files: every file it lacks would be sent as a delete.
func TestAnotherFolderAtALibrarysPathIsNotScanned(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, ".obsidian/app.json", "{}")
	writeFile(t, dirA, "Diary.md", "diary")
	must(t, SyncOnce(a, b, "notes"))

	// Another library's folder, marker and all, takes the library's place.
	c := openNode(t, "C")
	other := library(t, c, "other")
	writeFile(t, other, ".obsidian/app.json", "{}")
	_, err := c.ScanLibrary("other")
	must(t, err)
	must(t, os.Rename(dirA, dirA+".away"))
	copyTree(t, other, dirA)

	if _, err := a.ScanLibrary("notes"); !errors.Is(err, ErrLibraryMissing) {
		t.Fatalf("scanning another library's folder: %v", err)
	}
	if err := SyncOnce(a, b, "notes"); err == nil {
		t.Fatal("synced another library's folder")
	}
	wantFile(t, dirB, "Diary.md", "diary")

	// The same folder without a marker is refused too.
	must(t, os.RemoveAll(filepath.Join(dirA, ".synk")))
	if _, err := a.ScanLibrary("notes"); !errors.Is(err, ErrLibraryMissing) {
		t.Fatalf("scanning a folder with no marker: %v", err)
	}
	wantFile(t, dirB, "Diary.md", "diary")

	// The library's own folder syncs again once it's back.
	must(t, os.RemoveAll(dirA))
	must(t, os.Rename(dirA+".away", dirA))
	must(t, SyncOnce(a, b, "notes"))
	wantFile(t, dirB, "Diary.md", "diary")
}

// Indexes written before decision 0019 have no binding. They load, count
// this device's new versions under a key of their own rather than the
// device ID, and adopt the folder their library already has marked.
func TestAnIndexFromBeforeBindingsIsAdopted(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "a.md", "v1")
	must(t, SyncOnce(a, b, "notes"))

	must(t, a.Close())
	must(t, os.Remove(filepath.Join(dirA, ".synk", markerRootFile)))
	raw, err := os.ReadFile(a.indexPath("notes"))
	must(t, err)
	var old reconcile.Index
	must(t, json.Unmarshal(raw, &old))
	for p, e := range old.Entries {
		e.Vector = vector.Vector{a.Device.DeviceID: e.Vector.Get(a.Device.DeviceID) + 1}
		old.Entries[p] = e
	}
	raw, err = json.Marshal(&old)
	must(t, err)
	must(t, os.WriteFile(a.indexPath("notes"), raw, 0o600))

	a = openNodeAt(t, a.DataDir, "A")
	writeFile(t, dirA, "a.md", "v2")
	must(t, SyncOnce(a, b, "notes"))
	wantFile(t, dirB, "a.md", "v2")
	e := a.Index("notes").Entries["a.md"]
	if len(e.Vector) < 2 || e.Vector.Get(a.Device.DeviceID) == 0 {
		t.Fatalf("the edit's vector %v should keep the device ID's counter and add a key of its own", e.Vector)
	}
	if _, err := os.Stat(filepath.Join(dirA, ".synk", markerRootFile)); err != nil {
		t.Fatalf("the library's marker wasn't given the binding's root: %v", err)
	}
}

// A damaged journal can't say what an interrupted apply left behind, so a
// file one left missing would read as deleted. Every delete the next scan
// finds is held until the user confirms it (finding E11).
func TestADamagedJournalHoldsTheNextScansDeletes(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "a.md", "a")
	writeFile(t, dirA, "b.md", "b")
	must(t, SyncOnce(a, b, "notes"))

	must(t, a.Close())
	must(t, os.WriteFile(a.Journal.Path(), []byte("{not json\n{\"id\":\"x\",\"status\":\"committed\",\"folderId\":\"notes\"}\n"), 0o600))
	must(t, os.Remove(filepath.Join(dirA, "b.md")))
	a = openNodeAt(t, a.DataDir, "A")
	if notice := a.Status().Libraries[0].Notice; !strings.Contains(notice, "journal") {
		t.Fatalf("the status doesn't say the journal was damaged: %q", notice)
	}
	must(t, SyncOnce(a, b, "notes"))
	wantFile(t, dirB, "b.md", "b")
	if held := a.HeldDeletes("notes"); len(held) != 1 || held[0] != "b.md" {
		t.Fatalf("held %v; want b.md", held)
	}
	// A restart doesn't let go of the hold.
	a = reopen(t, a)
	must(t, SyncOnce(a, b, "notes"))
	wantFile(t, dirB, "b.md", "b")
	if held := a.HeldDeletes("notes"); len(held) != 1 || held[0] != "b.md" {
		t.Fatalf("held %v after a restart; want b.md", held)
	}

	// Once confirmed, the delete goes, and later ones are braked as usual.
	_, err := a.ConfirmDeletes("notes", []string{"b.md"})
	must(t, err)
	must(t, SyncOnce(a, b, "notes"))
	wantGone(t, dirB, "b.md")
	must(t, os.Remove(filepath.Join(dirA, "a.md")))
	must(t, SyncOnce(a, b, "notes"))
	wantGone(t, dirB, "a.md")
}

func TestLostVersionIgnoresConflictCopies(t *testing.T) {
	local := reconcile.NewIndex("notes", "A")
	local.Entries["a.md"] = reconcile.Entry{Path: "a.md", Kind: reconcile.KindFile, Vector: vector.Vector{"R": 3}}
	remote := reconcile.NewIndex("notes", "B")
	remote.Entries["a.md"] = reconcile.Entry{Path: "a.md", Kind: reconcile.KindFile, Vector: vector.Vector{"R": 3, "P": 1}}
	// A conflict copy carries the vector of the path it came from, which
	// this device may never have had an entry for.
	cp := reconcile.ConflictPath("a.md", "0123456789abcdef")
	remote.Entries[cp] = reconcile.Entry{Path: cp, Kind: reconcile.KindFile, Vector: vector.Vector{"R": 3, "P": 1}}
	if p, ok := lostVersion(local, remote, "R"); ok {
		t.Fatalf("lost version at %s", p)
	}
	// A device on a volume that folds case keeps a version it compared
	// with a file of another case under that file's spelling.
	local.Entries["note.md"] = reconcile.Entry{Path: "note.md", Kind: reconcile.KindFile, Vector: vector.Vector{"R": 2}}
	remote.Entries["Note.md"] = reconcile.Entry{Path: "Note.md", Kind: reconcile.KindFile, Vector: vector.Vector{"R": 2, "P": 1}}
	if p, ok := lostVersion(local, remote, "R"); ok {
		t.Fatalf("lost version at %s", p)
	}
	remote.Entries["b.md"] = reconcile.Entry{Path: "b.md", Kind: reconcile.KindFile, Deleted: true, Vector: vector.Vector{"R": 1}}
	if p, ok := lostVersion(local, remote, "R"); !ok || p != "b.md" {
		t.Fatalf("lostVersion = %q, %v; want b.md, which local never heard of", p, ok)
	}
	remote.Entries["b.md"] = reconcile.Entry{Path: "b.md", Kind: reconcile.KindFile, Vector: vector.Vector{"P": 1}}
	remote.Entries["a.md"] = reconcile.Entry{Path: "a.md", Kind: reconcile.KindFile, Vector: vector.Vector{"R": 4}}
	if p, ok := lostVersion(local, remote, "R"); !ok || p != "a.md" {
		t.Fatalf("lostVersion = %q, %v; want a.md, at a counter local is behind", p, ok)
	}
}
