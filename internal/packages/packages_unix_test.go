//go:build unix

package packages

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Special files, such as a named pipe, aren't content: a package's
// manifest leaves them out, and its folder still counts as holding them.
func TestBuildManifestSkipsSpecialFiles(t *testing.T) {
	pkg := filepath.Join(t.TempDir(), "Doc.pages")
	if err := os.MkdirAll(pkg, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "Index.zip"), []byte("i"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(pkg, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _, err := BuildManifest(pkg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Files) != 1 || m.Files[0].RelPath != "Index.zip" || len(m.Dirs) != 0 || len(m.Links) != 0 {
		t.Fatalf("%+v", m)
	}
}
