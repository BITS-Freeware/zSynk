package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/atomicfile"
	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/reconcile"
)

// A folder a peer emptied stays here, as it does there: removing the last
// file in a folder isn't removing the folder (the audit's E5).
func TestAnEmptiedFolderStaysOnPeers(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "Projects/plan.md", "plan")
	must(t, SyncOnce(a, b, "notes"))
	wantFile(t, dirB, "Projects/plan.md", "plan")

	must(t, os.Remove(filepath.Join(dirA, "Projects", "plan.md")))
	must(t, SyncOnce(a, b, "notes"))
	wantGone(t, dirB, "Projects/plan.md")
	wantDir(t, dirA, "Projects")
	wantDir(t, dirB, "Projects")
}

// Empty folders, nested ones too, reach every device.
func TestEmptyFoldersSync(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	must(t, os.MkdirAll(filepath.Join(dirA, "Inbox"), 0o700))
	must(t, os.MkdirAll(filepath.Join(dirA, "Archive", "2026", "December"), 0o700))
	must(t, SyncOnce(a, b, "notes"))
	wantDir(t, dirB, "Inbox")
	wantDir(t, dirB, "Archive/2026/December")
	if e := b.Index("notes").Entries["Archive/2026"]; e.Kind != reconcile.KindDir || e.Deleted || e.Hash != "" {
		t.Fatalf("B's index holds the folder as %+v", e)
	}

	// B's own new folder goes back the other way.
	must(t, os.MkdirAll(filepath.Join(dirB, "Drafts"), 0o700))
	must(t, SyncOnce(a, b, "notes"))
	wantDir(t, dirA, "Drafts")
}

// Deleting a folder deletes it on peers, along with the files the system
// leaves in folders and zSynk never syncs, such as .DS_Store.
func TestDeletingAFolderRemovesItOnPeers(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	must(t, os.MkdirAll(filepath.Join(dirA, "Empty"), 0o700))
	writeFile(t, dirA, "Old/a.md", "a")
	writeFile(t, dirA, "Old/Deeper/b.md", "b")
	must(t, SyncOnce(a, b, "notes"))
	writeFile(t, dirB, "Old/.DS_Store", "finder")
	writeFile(t, dirB, "Old/Deeper/Thumbs.db", "thumbs")
	writeFile(t, dirB, "Empty/._Icon", "apple double")

	must(t, os.RemoveAll(filepath.Join(dirA, "Empty")))
	must(t, os.RemoveAll(filepath.Join(dirA, "Old")))
	must(t, SyncOnce(a, b, "notes"))
	wantGone(t, dirB, "Empty")
	wantGone(t, dirB, "Old")
	for _, p := range []string{"Empty", "Old", "Old/Deeper", "Old/a.md"} {
		if e := b.Index("notes").Entries[p]; !e.Deleted {
			t.Fatalf("B's index holds %s as %+v, want a delete", p, e)
		}
	}
}

// A folder a peer deleted stays while it holds a file this device added
// to it, and comes back on the peer with that file. The file the peer
// deleted is gone from both.
func TestAFolderHoldingANewFileStays(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "Trip/old.md", "old")
	must(t, SyncOnce(a, b, "notes"))

	writeFile(t, dirB, "Trip/new.md", "new")
	must(t, os.RemoveAll(filepath.Join(dirA, "Trip")))
	must(t, SyncOnce(a, b, "notes"))
	for _, dir := range []string{dirA, dirB} {
		wantFile(t, dir, "Trip/new.md", "new")
		wantGone(t, dir, "Trip/old.md")
	}
	for _, n := range []*Node{a, b} {
		if e := n.Index("notes").Entries["Trip"]; e.Deleted || e.Kind != reconcile.KindDir {
			t.Fatalf("%s holds the folder as %+v", n.Device.Name, e)
		}
	}
}

// A folder a peer deleted stays here while it holds files this device
// doesn't sync, and they stay in it. The delete waits; nothing is lost.
func TestAFolderHoldingIgnoredFilesStays(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	must(t, b.SetLibraryIgnore("notes", []string{"*.log"}))
	writeFile(t, dirA, "Build/notes.md", "notes")
	must(t, SyncOnce(a, b, "notes"))
	writeFile(t, dirB, "Build/debug.log", "local only")

	must(t, os.RemoveAll(filepath.Join(dirA, "Build")))
	ia, err := a.ExportIndex("notes")
	must(t, err)
	must(t, b.PullFrom(ia, a.GetBlob))
	must(t, b.PullFrom(ia, a.GetBlob))
	wantGone(t, dirB, "Build/notes.md")
	wantFile(t, dirB, "Build/debug.log", "local only")
	if e := b.Index("notes").Entries["Build"]; e.Deleted {
		t.Fatalf("B recorded the folder it kept as deleted: %+v", e)
	}
	wantGone(t, dirA, "Build")
}

// When one device makes a folder and another a file at the same path, the
// folder stays at the path, because its contents are named under it, and
// the file is kept beside it as a conflict copy, on both.
func TestAFolderAndAFileAtOnePath(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "Plans/a.md", "inside")
	writeFile(t, dirB, "Plans", "a file")
	must(t, SyncOnce(a, b, "notes"))
	copyName := reconcile.ConflictPath("Plans", atomicfile.HashBytes([]byte("a file")))
	for _, dir := range []string{dirA, dirB} {
		wantDir(t, dir, "Plans")
		wantFile(t, dir, "Plans/a.md", "inside")
		wantFile(t, dir, copyName, "a file")
	}
}

// A folder replaced by a file of the same name is replaced on peers too,
// once the files it held are deleted.
func TestReplacingAFolderWithAFile(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "Notes/a.md", "a")
	must(t, SyncOnce(a, b, "notes"))
	writeFile(t, dirB, "Notes/.DS_Store", "finder")

	must(t, os.RemoveAll(filepath.Join(dirA, "Notes")))
	writeFile(t, dirA, "Notes", "now a file")
	must(t, SyncOnce(a, b, "notes"))
	wantFile(t, dirB, "Notes", "now a file")
	if hasConflict(dirA) || hasConflict(dirB) {
		t.Fatal("replacing a folder with a file made a conflict copy")
	}
}

// A file replaced by a folder of the same name is replaced on peers too,
// and the vault keeps the file.
func TestReplacingAFileWithAFolder(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "Notes", "was a file")
	must(t, SyncOnce(a, b, "notes"))

	must(t, os.Remove(filepath.Join(dirA, "Notes")))
	writeFile(t, dirA, "Notes/a.md", "a")
	must(t, SyncOnce(a, b, "notes"))
	wantDir(t, dirB, "Notes")
	wantFile(t, dirB, "Notes/a.md", "a")
	versions, err := b.Versions("notes", "Notes")
	must(t, err)
	if len(versions) == 0 {
		t.Fatal("B's vault kept no copy of the file the folder replaced")
	}
}

// A folder that one device replaced with a file while another added a
// file to it stays, with the new file, and the replacing file is kept
// beside it as a conflict copy. Nothing either device made is lost.
func TestReplacingAFolderThatGainedAFile(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "Notes/a.md", "a")
	must(t, SyncOnce(a, b, "notes"))

	must(t, os.RemoveAll(filepath.Join(dirA, "Notes")))
	writeFile(t, dirA, "Notes", "now a file")
	writeFile(t, dirB, "Notes/b.md", "b")
	must(t, SyncOnce(a, b, "notes"))
	copyName := reconcile.ConflictPath("Notes", atomicfile.HashBytes([]byte("now a file")))
	for _, dir := range []string{dirA, dirB} {
		wantDir(t, dir, "Notes")
		wantFile(t, dir, "Notes/b.md", "b")
		wantGone(t, dir, "Notes/a.md")
		wantFile(t, dir, copyName, "now a file")
	}
}

// Ignoring a folder neither deletes it on peers nor forgets it here.
func TestIgnoringAFolderKeepsItOnPeers(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	must(t, os.MkdirAll(filepath.Join(dirA, "build"), 0o700))
	must(t, SyncOnce(a, b, "notes"))
	wantDir(t, dirB, "build")

	must(t, a.SetLibraryIgnore("notes", []string{"build/"}))
	must(t, os.Remove(filepath.Join(dirA, "build")))
	must(t, SyncOnce(a, b, "notes"))
	wantDir(t, dirB, "build")
	if e := a.Index("notes").Entries["build"]; e.Deleted {
		t.Fatalf("A recorded the folder it ignores as deleted: %+v", e)
	}
}

// Folder deletes don't count toward the mass-delete brake: removing a
// folder removes only an empty one, so it loses nothing.
func TestFolderDeletesAreNotMassDeletes(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	for i := range 40 {
		must(t, os.MkdirAll(filepath.Join(dirA, "Folders", strings.Repeat("f", i+1)), 0o700))
	}
	writeFile(t, dirA, "keep.md", "keep")
	must(t, SyncOnce(a, b, "notes"))
	must(t, os.RemoveAll(filepath.Join(dirA, "Folders")))
	must(t, SyncOnce(a, b, "notes"))
	wantGone(t, dirB, "Folders")
	if held := a.HeldDeletes("notes"); len(held) != 0 {
		t.Fatalf("A held folder deletes: %v", held)
	}
	if held := b.HeldDeletes("notes"); len(held) != 0 {
		t.Fatalf("B held folder deletes: %v", held)
	}
}

// A peer may send a folder only as a path: no content, and not under a
// name this device would read as a package.
func TestCheckRemoteFolders(t *testing.T) {
	h := atomicfile.HashBytes([]byte("x"))
	v := map[string]uint64{"PEER": 1}
	idx := reconcile.NewIndex("notes", "PEER")
	for _, e := range []reconcile.Entry{
		{Path: "ok", Kind: reconcile.KindDir},
		{Path: "gone", Kind: reconcile.KindDir, Deleted: true},
		{Path: "hashed", Kind: reconcile.KindDir, Hash: h},
		{Path: "sized", Kind: reconcile.KindDir, Size: 3},
		{Path: "parts", Kind: reconcile.KindDir, Parts: []string{h}},
		{Path: "exec", Kind: reconcile.KindDir, Meta: reconcile.Meta{Exec: true}},
		{Path: "Talk.key", Kind: reconcile.KindDir},
	} {
		e.Vector = v
		idx.Entries[e.Path] = e
	}
	got, dropped, err := checkRemote(idx, "notes")
	must(t, err)
	if len(got.Entries) != 2 || got.Entries["ok"].Kind != reconcile.KindDir || !got.Entries["gone"].Deleted {
		t.Fatalf("kept %v, dropped %v", got.Entries, dropped)
	}
}

// A library's status counts files, not the folders they're in.
func TestStatusCountsFilesNotFolders(t *testing.T) {
	a := openNode(t, "A")
	dir := filepath.Join(t.TempDir(), "notes")
	must(t, a.EnableLibrary(config.Library{ID: "notes", Preset: "custom", Label: "n", Path: dir}))
	writeFile(t, dir, "One/Two/a.md", "a")
	_, err := a.ScanLibrary("notes")
	must(t, err)
	for _, l := range a.Status().Libraries {
		if l.ID == "notes" && l.Files != 1 {
			t.Fatalf("status counts %d files, want 1", l.Files)
		}
	}
}

// A file that replaced a folder whose files' deletes are held waits with
// them, and replaces the folder once they're confirmed. It doesn't arrive
// as a conflict copy beside a folder the user was about to empty.
func TestAFolderReplacedWhileItsDeletesAreHeld(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	for i := range 30 {
		writeFile(t, dirA, "Notes/"+note(i), body(i))
	}
	writeFile(t, dirA, "keep.md", "keep")
	must(t, SyncOnce(a, b, "notes"))

	must(t, os.RemoveAll(filepath.Join(dirA, "Notes")))
	writeFile(t, dirA, "Notes", "now a file")
	_, err := a.ScanLibrary("notes")
	must(t, err)
	_, err = a.ConfirmDeletes("notes", a.HeldDeletes("notes"))
	must(t, err)
	must(t, SyncOnce(a, b, "notes"))
	if held := b.HeldDeletes("notes"); len(held) != 30 {
		t.Fatalf("B holds %d deletes, want 30", len(held))
	}
	wantFile(t, dirB, "Notes/"+note(0), body(0))
	if hasConflict(dirA) || hasConflict(dirB) {
		t.Fatal("the file arrived as a conflict copy while the deletes were held")
	}

	_, err = b.ConfirmDeletes("notes", b.HeldDeletes("notes"))
	must(t, err)
	must(t, SyncOnce(a, b, "notes"))
	wantFile(t, dirB, "Notes", "now a file")
	wantFile(t, dirA, "Notes", "now a file")
	if hasConflict(dirA) || hasConflict(dirB) {
		t.Fatal("replacing the folder made a conflict copy")
	}
}
