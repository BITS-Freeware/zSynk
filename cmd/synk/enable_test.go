package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// A library enabled without --share-with syncs with no device, and synk
// enable says how to pick some; enabling it again with a list picks them.
func TestEnableSaysALibrarySyncsWithNoDeviceYet(t *testing.T) {
	t.Setenv("SYNK_DIR", t.TempDir())
	dir := filepath.Join(t.TempDir(), "notes")
	out, err := output(t, func() error { return cmdEnable([]string{"--preset", "custom", "--id", "notes", "--path", dir}) })
	if err != nil || !strings.Contains(out, "syncs with no device yet") {
		t.Fatalf("enable without --share-with (%v):\n%s", err, out)
	}
	out, err = output(t, func() error {
		return cmdEnable([]string{"--preset", "custom", "--id", "notes", "--path", dir, "--share-with", "all"})
	})
	if err != nil || strings.Contains(out, "no device") {
		t.Fatalf("enable with --share-with all (%v):\n%s", err, out)
	}
}
