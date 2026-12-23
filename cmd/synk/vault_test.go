package main

import (
	"strings"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/vault"
)

// synk vault shows and sets how much history the vault keeps, 0 being no
// limit, and releases and clears its copies (decision 0021).
func TestVaultCommand(t *testing.T) {
	t.Setenv("SYNK_DIR", t.TempDir())
	vaultOut := func(args ...string) string {
		t.Helper()
		out, err := output(t, func() error { return cmdVault(args) })
		if err != nil {
			t.Fatalf("synk vault %q: %v\n%s", args, err, out)
		}
		return out
	}
	if got, want := vaultOut(), "Keeps 20 versions of each file, for 30 days, in up to 10.7 GB.\nHolds 0 B.\n"; got != want {
		t.Fatalf("synk vault:\n%s\nwant:\n%s", got, want)
	}
	if got, want := vaultOut("set", "--keep", "0", "--max-size", "50GB"), "Keeps every version of each file, for 30 days, in up to 50.0 GB.\n"; got != want {
		t.Fatalf("synk vault set:\n%s\nwant:\n%s", got, want)
	}
	if got, want := vaultOut("set", "--max-age", "0", "--max-size", "0"), "Keeps every version of each file, with no age limit, with no size limit.\n"; got != want {
		t.Fatalf("synk vault set to no limits:\n%s\nwant:\n%s", got, want)
	}
	n, err := openNode("")
	if err != nil {
		t.Fatal(err)
	}
	if got := n.Config.VaultLimits(); got != (config.VaultSettings{}) {
		n.Close()
		t.Fatalf("config holds %+v", got)
	}
	_, err = n.Vault.SnapshotFile("notes", "a.md", strings.NewReader("held"), "hash", vault.ReasonMassDelete)
	n.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := vaultOut(); !strings.Contains(got, "Holds 4 B, of which 4 B is 1 copy a mass delete left") {
		t.Fatalf("synk vault with a held copy:\n%s", got)
	}
	if got, want := vaultOut("release", "--library", "notes"), "Released 1 copy; the vault's limits apply to it now.\n"; got != want {
		t.Fatalf("synk vault release:\n%s\nwant:\n%s", got, want)
	}
	if got, want := vaultOut("clear", "--older-than", "0"), "Removed 1 copy (4 B).\n"; got != want {
		t.Fatalf("synk vault clear:\n%s\nwant:\n%s", got, want)
	}

	for _, bad := range [][]string{
		{"set", "--keep", "-1"},
		{"set", "--max-size", "lots"},
		{"set"},
		{"clear"},
		{"clear", "--older-than", "-1"},
		{"frobnicate"},
	} {
		if _, err := output(t, func() error { return cmdVault(bad) }); err == nil {
			t.Errorf("synk vault %q: accepted", bad)
		}
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{
		"0":      0,
		"500":    500,
		"50GB":   50_000_000_000,
		"1.5 TB": 1_500_000_000_000,
		"10GiB":  10 << 30,
		"2 mb":   2_000_000,
		"512KiB": 512 << 10,
	} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "lots", "-1GB", "1XB", "1e30"} {
		if got, err := parseSize(bad); err == nil {
			t.Errorf("parseSize(%q) = %d; want an error", bad, got)
		}
	}
}
