package apply

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/reconcile"
)

// A folder in the library that is another volume, such as a mounted disk
// image or share, is left out of scans, so nothing is written or removed
// there either: what a peer sent would vanish when the volume unmounted,
// and the next scan would read that as the user deleting it.
func TestApplyStaysOnTheLibrarysVolume(t *testing.T) {
	measure := volumeOf
	t.Cleanup(func() { volumeOf = measure })
	volumeOf = func(info fs.FileInfo) (uint64, bool) {
		if info.Name() == "Archive" {
			return 2, true
		}
		return 1, true
	}
	f := newFixture(t)
	f.file("Archive/old.md", "old")

	_, err := f.env.Apply([]reconcile.Op{set("Archive/new.md", f.blob("new"))}, f.idx)
	if !errors.Is(err, ErrOtherVolume) || f.exists("Archive/new.md") {
		t.Errorf("writing into another volume: %v", err)
	}
	_, err = f.env.Apply([]reconcile.Op{del("Archive/old.md")}, f.idx)
	if !errors.Is(err, ErrOtherVolume) || !f.exists("Archive/old.md") {
		t.Errorf("deleting from another volume: %v", err)
	}
	if _, err := f.env.Apply([]reconcile.Op{set("elsewhere.md", f.blob("here"))}, f.idx); err != nil {
		t.Errorf("writing on the library's own volume: %v", err)
	}
}
