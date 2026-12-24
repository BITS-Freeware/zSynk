package scan

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/reconcile"
)

// fakeVolume makes the scan see a folder named name as another volume
// while mounted() is true.
func fakeVolume(t *testing.T, name string, mounted func() bool) {
	t.Helper()
	measure := volumeOf
	t.Cleanup(func() { volumeOf = measure })
	volumeOf = func(info fs.FileInfo) (uint64, bool) {
		if info.Name() == name && mounted() {
			return 2, true
		}
		if info.Name() == "layered.md" {
			// overlayfs can give a file its lower layer's device.
			return 3, true
		}
		return 1, true
	}
}

// A folder in a library that is another volume, such as a mounted disk
// image, drive, or network share, is left out of the scan. Unmounting it
// leaves an empty folder behind, which must not read as deleting what
// the volume held, and mounting one over a folder hides what the folder
// held, which must not read as deleting that either.
func TestScanStaysOnTheLibrarysVolume(t *testing.T) {
	scanned := func(t *testing.T, root string, prev *reconcile.Index) (*Result, *reconcile.Index) {
		t.Helper()
		res, _ := run(t, root, Options{})
		next, _ := reconcile.Advance(prev, "A", res.Items, reconcile.AdvanceOptions{Unconfirmed: res.Unconfirmed})
		return res, next
	}
	fill := func(t *testing.T, root string) {
		for i := range 3 {
			write(t, root, fmt.Sprintf("Archive/%d.md", i), "archived")
		}
	}
	empty := func(t *testing.T, root string) {
		entries, err := os.ReadDir(filepath.Join(root, "Archive"))
		must(t, err)
		for _, e := range entries {
			must(t, os.RemoveAll(filepath.Join(root, "Archive", e.Name())))
		}
	}

	t.Run("a volume that unmounts", func(t *testing.T) {
		root := library(t)
		write(t, root, "a.md", "a")
		write(t, root, "layered.md", "a file whose device isn't its folder's")
		fill(t, root)
		mounted := true
		fakeVolume(t, "Archive", func() bool { return mounted })
		res, idx := scanned(t, root, nil)
		if got := items(res); len(got) != 2 || !slices.Contains(res.Unconfirmed, "Archive") {
			t.Fatalf("scanned %v, unconfirmed %v; want a.md and layered.md, with Archive unconfirmed", got, res.Unconfirmed)
		}
		if !slices.ContainsFunc(res.Skipped, func(s string) bool { return strings.Contains(s, "another volume") }) {
			t.Errorf("skipped %v; want Archive, as another volume", res.Skipped)
		}
		mounted = false
		empty(t, root)
		_, idx = scanned(t, root, idx)
		for p, e := range idx.Entries {
			if e.Deleted {
				t.Errorf("%s reads as deleted once the volume unmounted", p)
			}
		}
	})

	t.Run("a volume mounted over files", func(t *testing.T) {
		root := library(t)
		write(t, root, "a.md", "a")
		fill(t, root)
		mounted := false
		fakeVolume(t, "Archive", func() bool { return mounted })
		_, idx := scanned(t, root, nil)
		if len(idx.Entries) != 5 || idx.Entries["Archive"].Kind != reconcile.KindDir {
			t.Fatalf("indexed %v; want a.md, the Archive folder, and its 3 files", reconcile.SortedPaths(idx))
		}
		mounted = true
		empty(t, root)
		_, idx = scanned(t, root, idx)
		for p, e := range idx.Entries {
			if e.Deleted {
				t.Errorf("%s reads as deleted once a volume hid it", p)
			} else if strings.HasPrefix(p, "Archive/") && !e.Incomplete {
				t.Errorf("%s is complete, though the scan couldn't see it", p)
			}
		}
	})
}
