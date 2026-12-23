package config

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(Path(dir), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A version 1 config read an empty share list as every paired device.
// Loading it keeps what each library synced with, now said explicitly, so
// a later unpair can't turn a list into "every device" (decision 0020).
func TestVersion1ShareListsBecomeExplicit(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, `{"version":1,"libraries":[
		{"id":"notes","preset":"custom","label":"Notes","path":"/notes"},
		{"id":"empty","preset":"custom","label":"Empty","path":"/empty","shareWith":[]},
		{"id":"private","preset":"custom","label":"Private","path":"/private","shareWith":["ABCD-EFGH-JKMN-PQRS"]}
	]}`)
	f, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if f.Version != CurrentVersion {
		t.Fatalf("version %d; want %d", f.Version, CurrentVersion)
	}
	for _, id := range []string{"notes", "empty"} {
		if l := f.LibraryByID(id); !l.ShareAll || len(l.ShareWith) != 0 {
			t.Fatalf("%s: all %v, list %q; want every device", id, l.ShareAll, l.ShareWith)
		}
	}
	if l := f.LibraryByID("private"); l.ShareAll || !slices.Equal(l.ShareWith, []string{"ABCD-EFGH-JKMN-PQRS"}) {
		t.Fatalf("private: all %v, list %q; want its one device", l.ShareAll, l.ShareWith)
	}

	// Saved and read again, it stays as it is: an empty list now means no
	// device.
	f.LibraryByID("private").ShareWith = nil
	if err := Save(dir, f); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"version": 2`) {
		t.Fatalf("saved without the new version:\n%s", raw)
	}
	g, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if l := g.LibraryByID("private"); l.ShareAll || len(l.ShareWith) != 0 {
		t.Fatalf("private after saving: all %v, list %q; want no device", l.ShareAll, l.ShareWith)
	}
	if !g.LibraryByID("notes").ShareAll {
		t.Fatal("notes lost its every-device sharing when saved")
	}
}

// A config from a later version may mean something this one can't read,
// such as a share list it would widen, so it isn't read at all.
func TestALaterVersionIsRefused(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, `{"version":99,"libraries":[]}`)
	if _, err := Load(dir); err == nil {
		t.Fatal("loaded a config from a later version")
	}
}

func TestANewConfigIsTheCurrentVersion(t *testing.T) {
	f, err := Load(filepath.Join(t.TempDir(), "none"))
	if err != nil {
		t.Fatal(err)
	}
	if f.Version != CurrentVersion {
		t.Fatalf("version %d; want %d", f.Version, CurrentVersion)
	}
}

// The vault's limits are settings: left out, the defaults; 0, no limit;
// below 0, refused rather than guessed at (decision 0021).
func TestVaultLimitsAreSettings(t *testing.T) {
	dir := t.TempDir()
	f, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.VaultLimits(); got != DefaultVault {
		t.Fatalf("a new config's vault limits are %+v, want the defaults", got)
	}
	f.Vault = &VaultSettings{KeepVersions: 0, MaxAgeDays: 365, MaxBytes: 0}
	if err := Save(dir, f); err != nil {
		t.Fatal(err)
	}
	f, err = Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.VaultLimits(); got != (VaultSettings{MaxAgeDays: 365}) {
		t.Fatalf("saved vault limits read back as %+v", got)
	}
	write(t, dir, `{"version": 2, "vault": {"keepVersions": -1}}`)
	if _, err := Load(dir); err == nil {
		t.Fatal("a negative vault limit loaded")
	}
}

// A number of days too large for a duration is the longest there is. It
// wrapped around: clearing what's older than 110,000 days cleared
// everything, and an age limit of 213,504 days was one of 25 minutes.
func TestDaysNeverWrapAround(t *testing.T) {
	for n, want := range map[int]time.Duration{
		0:             0,
		30:            30 * 24 * time.Hour,
		106_751:       106_751 * 24 * time.Hour,
		106_752:       math.MaxInt64,
		110_000:       math.MaxInt64,
		213_504:       math.MaxInt64,
		math.MaxInt64: math.MaxInt64,
	} {
		if got := Days(n); got != want {
			t.Errorf("Days(%d) = %v; want %v", n, got, want)
		}
	}
}
