package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/atomicfile"
	"github.com/BITS-Freeware/zSynk/internal/reconcile"
)

// An old modification time makes a version lose a conflict.
var long = time.Unix(1_000_000_000, 0)

// copyOf is the name a conflict copy of content gets beside rel.
func copyOf(rel, content string) string {
	return reconcile.ConflictPath(rel, atomicfile.HashBytes([]byte(content)))
}

// lose makes content the losing version of rel in a conflict between the
// two devices, and syncs.
func lose(t *testing.T, a, b *Node, dirA, dirB, rel, content, winner string) {
	t.Helper()
	writeFile(t, dirB, rel, content)
	touch(t, dirB, rel, long)
	writeFile(t, dirA, rel, winner)
	must(t, SyncOnce(a, b, "notes"))
	wantFile(t, dirA, rel, winner)
	wantFile(t, dirB, rel, winner)
}

// A conflict copy is a file like any other: someone may edit it. When the
// same content lost again, its copy went to the same name in the winner's
// version and replaced that edit on both devices.
func TestAnEditedConflictCopyOutlastsTheNextConflict(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "n.md", "base")
	must(t, SyncOnce(a, b, "notes"))
	lose(t, a, b, dirA, dirB, "n.md", "loser", "winner")
	copied := copyOf("n.md", "loser")
	wantFile(t, dirA, copied, "loser")
	writeFile(t, dirA, copied, "loser, with more work in it")
	lose(t, a, b, dirA, dirB, "n.md", "loser", "winner again")
	again := reconcile.ConflictPaths("n.md", atomicfile.HashBytes([]byte("loser")))[1]
	for _, dir := range []string{dirA, dirB} {
		wantFile(t, dir, copied, "loser, with more work in it")
		wantFile(t, dir, again, "loser")
	}
}

// Someone settles a conflict by renaming the copy back over the original,
// while another device edits the original. The renamed version loses again,
// and its copy has the name just renamed away: the copy was made, and then
// the delete of that name removed it, the only copy left anywhere.
func TestAConflictCopyRenamedBackSurvivesTheNextConflict(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "n.md", "base")
	must(t, SyncOnce(a, b, "notes"))
	lose(t, a, b, dirA, dirB, "n.md", "loser", "winner")
	copied := copyOf("n.md", "loser")
	must(t, os.Rename(filepath.Join(dirB, copied), filepath.Join(dirB, "n.md")))
	writeFile(t, dirA, "n.md", "winner, edited")
	// Only A settles this conflict: B then takes A's version, which covers
	// its own.
	from, err := b.ExportIndex("notes")
	must(t, err)
	must(t, a.PullFrom(from, b.GetBlob))
	must(t, SyncOnce(a, b, "notes"))
	for _, dir := range []string{dirA, dirB} {
		wantFile(t, dir, "n.md", "winner, edited")
		wantFile(t, dir, copied, "loser")
	}
}

// A copy someone deleted stays deleted; the conflict it came from is over.
func TestADeletedConflictCopyStaysDeleted(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "n.md", "base")
	must(t, SyncOnce(a, b, "notes"))
	lose(t, a, b, dirA, dirB, "n.md", "loser", "winner")
	copied := copyOf("n.md", "loser")
	must(t, os.Remove(filepath.Join(dirA, copied)))
	for range 3 {
		must(t, SyncOnce(a, b, "notes"))
	}
	wantGone(t, dirA, copied)
	wantGone(t, dirB, copied)
}

// A file that takes a folder's place is kept beside the folder when that
// still holds files here. It was written over whatever had that name, with
// no version kept.
func TestAFileKeptBesideAFolderLeavesAnEditedCopyAlone(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	replaced := func(added string) {
		t.Helper()
		must(t, os.RemoveAll(filepath.Join(dirA, "D")))
		must(t, os.MkdirAll(filepath.Join(dirA, "D"), 0o700))
		must(t, SyncOnce(a, b, "notes"))
		must(t, os.RemoveAll(filepath.Join(dirA, "D")))
		writeFile(t, dirA, "D", "a file now")
		writeFile(t, dirB, added, "added")
		must(t, SyncOnce(a, b, "notes"))
	}
	replaced("D/one.md")
	copied := copyOf("D", "a file now")
	wantFile(t, dirB, copied, "a file now")
	writeFile(t, dirB, copied, "edited")
	must(t, SyncOnce(a, b, "notes"))
	replaced("D/two.md")
	for _, dir := range []string{dirA, dirB} {
		wantFile(t, dir, copied, "edited")
		if !strings.Contains(catAll(t, dir), "a file now") {
			t.Fatal("the file that lost its place is gone")
		}
	}
}

// The name of a conflict copy is longer than the original's. Past what a
// file system takes, the copy could never be made, and the file's syncs
// failed for good.
func TestAConflictOnAVeryLongNameKeepsBoth(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	name := strings.Repeat("ż", 125) + ".md" // 253 bytes
	writeFile(t, dirA, name, "base")
	must(t, SyncOnce(a, b, "notes"))
	lose(t, a, b, dirA, dirB, name, "loser", "winner")
	for _, dir := range []string{dirA, dirB} {
		wantFile(t, dir, copyOf(name, "loser"), "loser")
	}
}

// Someone ignores a folder to take it off one device, deletes it there,
// and later stops ignoring it. The scan then found the files missing and
// recorded that as deleting them, everywhere. They come back instead.
func TestAFolderNoLongerIgnoredComesBack(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "Archive/x.md", "x")
	writeFile(t, dirA, "Archive/Talk.key/Index", "slides")
	writeFile(t, dirA, "top.md", "top")
	must(t, SyncOnce(a, b, "notes"))
	must(t, b.SetLibraryIgnore("notes", []string{"Archive/"}))
	must(t, SyncOnce(a, b, "notes"))
	must(t, os.RemoveAll(filepath.Join(dirB, "Archive")))
	must(t, SyncOnce(a, b, "notes"))
	writeFile(t, dirA, "Archive/y.md", "y")
	must(t, SyncOnce(a, b, "notes"))
	wantGone(t, dirB, "Archive")
	b = reopen(t, b)
	must(t, b.SetLibraryIgnore("notes", nil))
	must(t, SyncOnce(a, b, "notes"))
	for _, dir := range []string{dirA, dirB} {
		wantFile(t, dir, "Archive/x.md", "x")
		wantFile(t, dir, "Archive/y.md", "y")
		wantFile(t, dir, "Archive/Talk.key/Index", "slides")
	}
	// From here on, a delete is a delete again.
	must(t, os.Remove(filepath.Join(dirB, "Archive/x.md")))
	must(t, SyncOnce(a, b, "notes"))
	wantGone(t, dirA, "Archive/x.md")
}

// What was deleted elsewhere while the folder was ignored here stays
// deleted, and what was edited here meanwhile syncs as an edit.
func TestAFolderNoLongerIgnoredTakesWhatHappenedMeanwhile(t *testing.T) {
	a, b, dirA, dirB := pairedLibrary(t)
	writeFile(t, dirA, "Archive/gone.md", "gone")
	writeFile(t, dirA, "Archive/edited.md", "before")
	must(t, SyncOnce(a, b, "notes"))
	must(t, b.SetLibraryIgnore("notes", []string{"Archive/"}))
	must(t, SyncOnce(a, b, "notes"))
	must(t, os.Remove(filepath.Join(dirA, "Archive/gone.md")))
	must(t, os.Remove(filepath.Join(dirB, "Archive/gone.md")))
	writeFile(t, dirB, "Archive/edited.md", "after")
	must(t, SyncOnce(a, b, "notes"))
	must(t, b.SetLibraryIgnore("notes", nil))
	must(t, SyncOnce(a, b, "notes"))
	for _, dir := range []string{dirA, dirB} {
		wantGone(t, dir, "Archive/gone.md")
		wantFile(t, dir, "Archive/edited.md", "after")
	}
}
