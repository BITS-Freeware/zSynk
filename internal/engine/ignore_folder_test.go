package engine

import (
	"strings"
	"testing"
)

// Ignoring a folder leaves everything in it alone, however the patterns
// spell it. The scan doesn't look into an ignored folder, so a file in it
// that the patterns didn't match themselves ("Work/Old" didn't match
// "Work/Old/x.md", and "!Work/Old/x.md" took it back out) read as deleted,
// and the delete reached every other device.
func TestIgnoringAFolderNeverDeletesItsFiles(t *testing.T) {
	for _, patterns := range [][]string{
		{"Work/Old"},
		{"/Work/Old"},
		{"/Work"},
		{"Work/Old/"},
		{"**/Old/"},
		{"Work/**"},
		{"Work/Old/", "!Work/Old/x.md"},
		{"Work/**", "!Work/Old/x.md"},
	} {
		t.Run(strings.Join(patterns, " "), func(t *testing.T) {
			a, b, dirA, dirB := pairedLibrary(t)
			writeFile(t, dirA, "top.md", "top")
			writeFile(t, dirA, "Work/Old/x.md", "x")
			must(t, SyncOnce(a, b, "notes"))
			wantFile(t, dirB, "Work/Old/x.md", "x")

			must(t, a.SetLibraryIgnore("notes", patterns))
			must(t, SyncOnce(a, b, "notes"))
			must(t, SyncOnce(a, b, "notes"))
			wantFile(t, dirA, "Work/Old/x.md", "x")
			wantFile(t, dirB, "Work/Old/x.md", "x")

			// Nor do a peer's new files arrive in it.
			writeFile(t, dirB, "Work/Old/new.md", "new")
			must(t, SyncOnce(a, b, "notes"))
			wantGone(t, dirA, "Work/Old/new.md")
			wantFile(t, dirB, "Work/Old/new.md", "new")
		})
	}
}
