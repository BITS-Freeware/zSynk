package engine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/ignore"
	"github.com/BITS-Freeware/zSynk/internal/packages"
)

// wantDir fails unless rel is a folder.
func wantDir(t *testing.T, dir, rel string) {
	t.Helper()
	st, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil || !st.IsDir() {
		t.Fatalf("%s isn't a folder: %v", rel, err)
	}
}

// wantLink fails unless rel is a symbolic link to target.
func wantLink(t *testing.T, dir, rel, target string) {
	t.Helper()
	got, err := os.Readlink(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil || got != target {
		t.Fatalf("%s links to %q (%v); want %q", rel, got, err, target)
	}
}

// A package is synced and kept whole: its empty folders and the links in
// it arrive on the peer, and a version of it put back from the vault has
// them too, whether the vault is encrypted or not.
func TestPackagesKeepEmptyFoldersAndLinks(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		name := "plain vault"
		if encrypted {
			name = "encrypted vault"
		}
		t.Run(name, func(t *testing.T) {
			a, b, dirA, dirB := pairedLibrary(t)
			if encrypted {
				must(t, a.Vault.EnableEncryption("correct horse"))
			}
			writeFile(t, dirA, "Novel.scriv/Files/Data/chapter.rtf", "v1")
			must(t, os.MkdirAll(filepath.Join(dirA, "Novel.scriv", "Snapshots"), 0o700))
			must(t, os.Symlink("Files/Data", filepath.Join(dirA, "Novel.scriv", "Current")))
			must(t, SyncOnce(a, b, "notes"))
			wantFile(t, dirB, "Novel.scriv/Files/Data/chapter.rtf", "v1")
			wantDir(t, dirB, "Novel.scriv/Snapshots")
			wantLink(t, dirB, "Novel.scriv/Current", "Files/Data")

			// B replaces the package without them; A keeps the old one in
			// its vault, and putting it back brings them back.
			must(t, os.RemoveAll(filepath.Join(dirB, "Novel.scriv")))
			writeFile(t, dirB, "Novel.scriv/Files/Data/chapter.rtf", "v2")
			must(t, SyncOnce(a, b, "notes"))
			wantFile(t, dirA, "Novel.scriv/Files/Data/chapter.rtf", "v2")
			wantGone(t, dirA, "Novel.scriv/Snapshots")
			wantGone(t, dirA, "Novel.scriv/Current")

			_, err := a.RestoreVersion("notes", "Novel.scriv", "")
			must(t, err)
			wantFile(t, dirA, "Novel.scriv/Files/Data/chapter.rtf", "v1")
			wantDir(t, dirA, "Novel.scriv/Snapshots")
			wantLink(t, dirA, "Novel.scriv/Current", "Files/Data")
		})
	}
}

// A version kept before manifests listed empty folders and links carries
// the hash of the manifest without them. Its copy is still whole, so it
// is put back, folders and all, rather than called damaged.
func TestPackageVersionsFromBeforeFoldersAndLinksRestore(t *testing.T) {
	n := openNode(t, "A")
	dir := library(t, n, "notes")
	pkg := filepath.Join(t.TempDir(), "Novel.scriv")
	writeFile(t, pkg, "Files/chapter.rtf", "chapter")
	must(t, os.MkdirAll(filepath.Join(pkg, "Snapshots"), 0o700))
	must(t, os.Symlink("Files", filepath.Join(pkg, "Current")))
	man, _, err := packages.BuildManifest(pkg, ignore.Compile(ignore.GlobalPatterns()))
	must(t, err)
	man.Dirs, man.Links = nil, nil
	legacy, err := packages.Canonical(man)
	must(t, err)
	_, err = n.Vault.SnapshotTree("notes", "Novel.scriv", os.DirFS(pkg), packages.HashManifest(legacy), "test")
	must(t, err)

	_, err = n.RestoreVersion("notes", "Novel.scriv", "")
	must(t, err)
	wantFile(t, dir, "Novel.scriv/Files/chapter.rtf", "chapter")
	wantDir(t, dir, "Novel.scriv/Snapshots")
	wantLink(t, dir, "Novel.scriv/Current", "Files")
}

// A version whose copy lost a file is still refused, whichever manifest
// its hash is of.
func TestPackageVersionsMissingAFileAreDamaged(t *testing.T) {
	n := openNode(t, "A")
	library(t, n, "notes")
	pkg := filepath.Join(t.TempDir(), "Novel.scriv")
	writeFile(t, pkg, "Files/chapter.rtf", "chapter")
	writeFile(t, pkg, "Files/notes.rtf", "notes")
	must(t, os.MkdirAll(filepath.Join(pkg, "Snapshots"), 0o700))
	man, raw, err := packages.BuildManifest(pkg, ignore.Compile(ignore.GlobalPatterns()))
	must(t, err)
	man.Dirs = nil
	legacy, err := packages.Canonical(man)
	must(t, err)
	must(t, os.Remove(filepath.Join(pkg, "Files", "notes.rtf")))
	for _, hash := range []string{packages.HashManifest(raw), packages.HashManifest(legacy)} {
		_, err = n.Vault.SnapshotTree("notes", "Novel.scriv", os.DirFS(pkg), hash, "test")
		must(t, err)
		if _, err := n.RestoreVersion("notes", "Novel.scriv", ""); !errors.Is(err, ErrDamagedVersion) {
			t.Errorf("restoring a copy that lost a file: %v; want ErrDamagedVersion", err)
		}
	}
}
