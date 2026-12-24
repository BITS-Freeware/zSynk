package vault

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// No limit removes a path's newest version: it is the only copy of a file
// that was replaced or deleted since (decision 0021). Over the size limit,
// the vault says so instead.
func TestNewestVersionsOutlastEveryLimit(t *testing.T) {
	v := open(t)
	snap(t, v, "a.md", "only", "pre-delete")
	snap(t, v, "b.md", "older", "pre-overwrite")
	snap(t, v, "b.md", "newer", "pre-overwrite")
	v.Keep, v.MaxAge, v.MaxBytes = 1, time.Nanosecond, 1
	removed, freed, err := v.Prune(time.Now().Add(365 * 24 * time.Hour))
	if err != nil || removed != 1 || freed != int64(len("older")) {
		t.Fatalf("removed %d (%d bytes), %v; want only b.md's older version", removed, freed, err)
	}
	if got := contents(t, v, "a.md"); !slices.Equal(got, []string{"only"}) {
		t.Fatalf("a.md keeps %q", got)
	}
	if got := contents(t, v, "b.md"); !slices.Equal(got, []string{"newer"}) {
		t.Fatalf("b.md keeps %q", got)
	}
	u := v.Usage()
	if !u.Known || u.Bytes != int64(len("only")+len("newer")) || u.MaxBytes != 1 || !u.Over() {
		t.Fatalf("usage %+v; want the two kept copies, over a limit of 1", u)
	}
}

// A limit of 0 is no limit: how much history to keep is the user's call.
func TestZeroLimitsMeanNoLimit(t *testing.T) {
	v := open(t)
	v.Keep, v.MaxAge, v.MaxBytes = 0, 0, 0
	for i := range keepDefault + 5 {
		snap(t, v, "a.md", strings.Repeat("x", i+1), "pre-overwrite")
	}
	if _, err := v.Quarantine("bad", []byte("bad"), ""); err != nil {
		t.Fatal(err)
	}
	removed, _, err := v.Prune(time.Now().Add(10 * 365 * 24 * time.Hour))
	if err != nil || removed != 0 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	if got := len(contents(t, v, "a.md")); got != keepDefault+5 {
		t.Fatalf("a.md keeps %d versions, want %d", got, keepDefault+5)
	}
	if u := v.Usage(); u.Over() || u.MaxBytes != 0 {
		t.Fatalf("usage %+v; no limit can't be exceeded", u)
	}
}

// The copies a mass delete leaves are held: no limit removes them, not even
// the count a new snapshot of the path enforces, until the user releases
// them.
func TestMassDeleteCopiesStayUntilReleased(t *testing.T) {
	v := open(t)
	v.Keep, v.MaxAge, v.MaxBytes = 1, time.Nanosecond, 1
	snap(t, v, "a.md", "one", ReasonMassDelete)
	snap(t, v, "a.md", "two", "pre-overwrite")
	snap(t, v, "a.md", "three", "pre-overwrite")
	if got := contents(t, v, "a.md"); !slices.Equal(got, []string{"three", "one"}) {
		t.Fatalf("after snapshots a.md keeps %q", got)
	}
	if _, _, err := v.Prune(time.Now().Add(365 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	vs, err := v.Versions("lib", "a.md")
	must(t, err)
	if len(vs) != 2 || vs[0].Held || !vs[1].Held || vs[1].Reason != ReasonMassDelete {
		t.Fatalf("versions %+v; want the newest and the held one", vs)
	}
	if u := v.Usage(); u.Held != 1 || u.HeldBytes != int64(len("one")) {
		t.Fatalf("usage %+v; want one held copy", u)
	}

	if n, err := v.Release("other"); err != nil || n != 0 {
		t.Fatalf("releasing another library: %d, %v", n, err)
	}
	if n, err := v.Release("lib"); err != nil || n != 1 {
		t.Fatalf("releasing: %d, %v", n, err)
	}
	if removed, _, err := v.Prune(time.Now().Add(365 * 24 * time.Hour)); err != nil || removed != 1 {
		t.Fatalf("after release, removed %d, %v", removed, err)
	}
	if got := contents(t, v, "a.md"); !slices.Equal(got, []string{"three"}) {
		t.Fatalf("after release a.md keeps %q", got)
	}
}

// Clear removes what the user asks it to, last copies included, but never
// held copies.
func TestClearRemovesOldCopies(t *testing.T) {
	v := open(t)
	snap(t, v, "a.md", "old", "pre-delete")
	snap(t, v, "b.md", "held", ReasonMassDelete)
	if _, err := v.Quarantine("bad", []byte("bad"), ""); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().Add(time.Second)

	if removed, _, err := v.Clear("other", cutoff); err != nil || removed != 0 {
		t.Fatalf("clearing another library removed %d, %v", removed, err)
	}
	if removed, _, err := v.Clear("lib", time.Now().Add(-time.Hour)); err != nil || removed != 0 {
		t.Fatalf("clearing before the copies were made removed %d, %v", removed, err)
	}
	removed, freed, err := v.Clear("lib", cutoff)
	if err != nil || removed != 1 || freed != int64(len("old")) {
		t.Fatalf("clearing the library removed %d (%d bytes), %v; want a.md's copy", removed, freed, err)
	}
	if _, err := os.Stat(v.PathDir("lib", "a.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a.md's empty folder is left: %v", err)
	}
	if got := contents(t, v, "b.md"); !slices.Equal(got, []string{"held"}) {
		t.Fatalf("b.md keeps %q", got)
	}
	q, err := os.ReadDir(filepath.Join(v.Root, "quarantine"))
	if err != nil || len(q) != 1 {
		t.Fatalf("clearing one library touched quarantine: %d, %v", len(q), err)
	}
	if removed, _, err := v.Clear("", cutoff); err != nil || removed != 1 {
		t.Fatalf("clearing everything removed %d, %v; want the quarantined item", removed, err)
	}
}

// Measure says what Prune would leave, and removes nothing.
func TestMeasureRemovesNothing(t *testing.T) {
	v := open(t)
	snap(t, v, "a.md", "older", "pre-overwrite")
	snap(t, v, "a.md", "newer", "pre-overwrite")
	v.MaxBytes = 1
	u, err := v.Measure(time.Now())
	if err != nil || !u.Known || u.Bytes != int64(len("newer")) || !u.Over() {
		t.Fatalf("measured %+v, %v", u, err)
	}
	if got := contents(t, v, "a.md"); len(got) != 2 {
		t.Fatalf("measuring left %q", got)
	}
	if v.Usage().Known {
		t.Fatal("measuring set the usage Prune reports")
	}
}

// Versions are kept in the order they were made, even after the clock was
// set back. A version named only by the time counted as the oldest then,
// and the count limit removed it as soon as it was kept.
func TestAVersionKeptWithTheClockSetBackIsTheNewest(t *testing.T) {
	v := open(t)
	v.Keep = 2
	snap(t, v, "a.md", "first", "pre-overwrite")
	snap(t, v, "a.md", "second", "pre-overwrite")
	dir := v.PathDir("lib", "a.md")
	names, err := versionNames(dir)
	if err != nil || len(names) != 2 {
		t.Fatalf("a.md has versions %q, %v", names, err)
	}
	for i, name := range names {
		ahead := time.Now().UTC().Add(time.Duration(24+i) * time.Hour).Format(stampFormat)
		if err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, ahead)); err != nil {
			t.Fatal(err)
		}
	}
	before := time.Now()
	snap(t, v, "a.md", "third", "pre-overwrite")
	if got := contents(t, v, "a.md"); !slices.Equal(got, []string{"third", "second"}) {
		t.Fatalf("a.md keeps %q; want the third version and the second", got)
	}
	vs, err := v.Versions("lib", "a.md")
	if err != nil || vs[0].At.Before(before.Add(-time.Minute)) || vs[0].At.After(time.Now()) {
		t.Fatalf("the newest version says %+v, %v; want when it was kept", vs[0], err)
	}
}
