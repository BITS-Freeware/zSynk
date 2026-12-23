package apply

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/reconcile"
)

// measureDisk makes the free-space check see what free reports, for the
// rest of the test.
func measureDisk(t *testing.T, free func(path string) (uint64, error), same bool) {
	t.Helper()
	measure, volume := diskAvailable, sameVolume
	t.Cleanup(func() { diskAvailable, sameVolume = measure, volume })
	diskAvailable = free
	sameVolume = func(string, string) bool { return same }
}

// When the free space on the library's disk, or the vault's, can't be
// read, nothing is written: a change that might fill the disk waits.
func TestApplyRefusesWhenItCantMeasureTheDisk(t *testing.T) {
	unreadable := errors.New("statfs: input/output error")
	for _, c := range []struct {
		name string
		same bool
		bad  func(f *fixture, path string) bool
	}{
		{"the library's disk", true, func(f *fixture, path string) bool { return path == f.root }},
		{"the vault's own disk", false, func(f *fixture, path string) bool { return path == f.vault.Root }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.file("a.md", "old")
			measureDisk(t, func(path string) (uint64, error) {
				if c.bad(f, path) {
					return 0, unreadable
				}
				return 1 << 40, nil
			}, c.same)
			_, err := f.env.Apply([]reconcile.Op{set("a.md", f.blob("new"))}, f.idx)
			if !errors.Is(err, unreadable) {
				t.Errorf("applying with %s unreadable: %v; want the disk's error", c.name, err)
			}
			if got := f.read("a.md"); got != "old" {
				t.Errorf("a.md holds %q; nothing should have been written", got)
			}
		})
	}
}

// Sizes from a peer's index that add up past the largest uint64 must not
// wrap around to a small total that fits.
func TestApplySpaceCheckDoesNotWrapAround(t *testing.T) {
	f := newFixture(t)
	measureDisk(t, func(string) (uint64, error) { return 1 << 40, nil }, true)
	big := content{kind: reconcile.KindFile, hash: f.blob("x").hash, size: math.MaxInt64}
	ops := []reconcile.Op{set("a.mov", big), set("b.mov", big), set("c.md", content{kind: reconcile.KindFile, hash: f.blob("yz").hash, size: 2})}
	_, err := f.env.Apply(ops, f.idx)
	if err == nil || !strings.Contains(err.Error(), "not enough free space") {
		t.Fatalf("applying %d+%d+2 bytes onto 1 TiB free: %v; want a refusal for space", int64(math.MaxInt64), int64(math.MaxInt64), err)
	}
}
