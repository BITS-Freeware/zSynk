package engine

import (
	"os"
	"path/filepath"
	"testing"
)

// Status counts what a library's index holds, deletes it remembers
// included, since a peer reads at most MaxIndexEntries of them.
func TestStatusCountsTheIndexsEntries(t *testing.T) {
	n := openNode(t, "Mac")
	dir := library(t, n, "notes")
	writeFile(t, dir, "a.md", "a")
	writeFile(t, dir, "b.md", "b")
	_, err := n.ScanLibrary("notes")
	must(t, err)
	must(t, os.Remove(filepath.Join(dir, "b.md")))
	_, err = n.ScanLibrary("notes")
	must(t, err)
	l := n.Status().Libraries[0]
	if l.Files != 1 || l.Entries != 2 || l.Deleted != 1 {
		t.Fatalf("files %d, entries %d, deleted %d; want 1, 2, 1", l.Files, l.Entries, l.Deleted)
	}
}
