package mobile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/engine"
)

// pairedPhone opens a Mac and a phone, pairs them without a network, and
// gives both the obsidian library holding count notes from the Mac.
func pairedPhone(t *testing.T, count int) (mac, phone *Synk, macDir, phoneDir string) {
	t.Helper()
	mac, phone = openTest(t, "Studio Mac"), openTest(t, "iPhone")
	if err := engine.Pair(mac.n, phone.n); err != nil {
		t.Fatalf("Pair: %v", err)
	}
	macDir, phoneDir = filepath.Join(t.TempDir(), "mac"), filepath.Join(t.TempDir(), "phone")
	for _, s := range []struct {
		node *Synk
		dir  string
	}{{mac, macDir}, {phone, phoneDir}} {
		if out := bridge(t, s.node.AddLibrary("obsidian", "", s.dir)); strings.HasPrefix(out, "error:") {
			t.Fatalf("AddLibrary: %s", out)
		}
	}
	pick(t, "obsidian", mac, phone)
	for i := 0; i < count; i++ {
		if err := writeFile(filepath.Join(macDir, note(i)), fmt.Sprintf("note %d\n", i)); err != nil {
			t.Fatal(err)
		}
	}
	syncPair(t, mac, phone)
	return mac, phone, macDir, phoneDir
}

// massDeleteOnMac removes 15 of the Mac's notes, and confirms the deletes
// its own scan holds, so they go to the phone.
func massDeleteOnMac(t *testing.T, mac *Synk, macDir string) {
	t.Helper()
	for i := 0; i < 15; i++ {
		if err := os.Remove(filepath.Join(macDir, note(i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := mac.n.ScanLibrary("obsidian"); err != nil {
		t.Fatal(err)
	}
	held, _ := json.Marshal(heldOn(t, mac))
	if out := bridge(t, mac.ConfirmDeletes("obsidian", string(held))); strings.HasPrefix(out, "error:") {
		t.Fatalf("confirming on the Mac: %s", out)
	}
}

func note(i int) string { return fmt.Sprintf("note-%02d.md", i) }

func syncPair(t *testing.T, a, b *Synk) {
	t.Helper()
	if err := engine.SyncOnce(a.n, b.n, "obsidian"); err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}
}

func decodeInto(t *testing.T, data string, v any) {
	t.Helper()
	if strings.HasPrefix(data, "error:") {
		t.Fatalf("the bridge answered %s", data)
	}
	if err := json.Unmarshal([]byte(data), v); err != nil {
		t.Fatalf("bad JSON: %v\n%s", err, data)
	}
}

func heldOn(t *testing.T, s *Synk) []string {
	t.Helper()
	var held struct {
		Paths []string `json:"paths"`
	}
	decodeInto(t, bridge(t, s.HeldDeletes("obsidian")), &held)
	return held.Paths
}

// Finding A3: a mass delete a Mac sends is held on the phone, and the
// phone can see it and put the files back through the bridge.
func TestThePhoneCanRestoreAHeldMassDelete(t *testing.T) {
	mac, phone, macDir, phoneDir := pairedPhone(t, 20)
	massDeleteOnMac(t, mac, macDir)
	syncPair(t, mac, phone)
	held := heldOn(t, phone)
	if len(held) != 15 {
		t.Fatalf("the phone holds %d deletes, want 15: %v", len(held), held)
	}
	if _, err := os.Stat(filepath.Join(phoneDir, note(0))); err != nil {
		t.Fatalf("a held delete removed the phone's file: %v", err)
	}

	var restored struct {
		Paths []string `json:"paths"`
	}
	decodeInto(t, bridge(t, phone.RestoreDeletes("obsidian")), &restored)
	if len(restored.Paths) != 15 {
		t.Fatalf("restored %d paths", len(restored.Paths))
	}
	if got := heldOn(t, phone); len(got) != 0 {
		t.Fatalf("still held after restoring: %v", got)
	}
	syncPair(t, mac, phone)
	if got, err := readFile(filepath.Join(macDir, note(0))); err != nil || got != "note 0\n" {
		t.Fatalf("the Mac didn't get the file back: %q, %v", got, err)
	}
}

// Finding A3: the phone can confirm a held mass delete, find what it
// removed among the versions, and put a file back.
func TestThePhoneCanConfirmAndRestoreAVersion(t *testing.T) {
	mac, phone, macDir, phoneDir := pairedPhone(t, 20)
	massDeleteOnMac(t, mac, macDir)
	syncPair(t, mac, phone)
	held := heldOn(t, phone)

	if out := bridge(t, phone.ConfirmDeletes("obsidian", `["`+held[0]+`"]`)); !strings.HasPrefix(out, "error:") {
		t.Fatalf("confirming a list the user wasn't shown: %s", out)
	}
	if out := bridge(t, phone.ConfirmDeletes("obsidian", "not json")); !strings.HasPrefix(out, "error:") {
		t.Fatalf("confirming without a list: %s", out)
	}
	seen, _ := json.Marshal(held)
	var confirmed struct {
		Paths []string `json:"paths"`
	}
	decodeInto(t, bridge(t, phone.ConfirmDeletes("obsidian", string(seen))), &confirmed)
	if len(confirmed.Paths) != 15 {
		t.Fatalf("confirmed %d", len(confirmed.Paths))
	}
	if _, err := os.Stat(filepath.Join(phoneDir, note(0))); !os.IsNotExist(err) {
		t.Fatalf("a confirmed delete left the file: %v", err)
	}

	var versions struct {
		Versions []struct {
			ID     string `json:"id"`
			Path   string `json:"path"`
			Reason string `json:"reason"`
			Held   bool   `json:"held"`
		} `json:"versions"`
	}
	decodeInto(t, bridge(t, phone.Versions("obsidian", note(0))), &versions)
	if len(versions.Versions) != 1 || !versions.Versions[0].Held || versions.Versions[0].Reason != "pre-mass-delete" {
		t.Fatalf("versions of %s: %+v", note(0), versions.Versions)
	}
	var restored struct {
		Restored struct {
			Path string `json:"path"`
		} `json:"restored"`
	}
	decodeInto(t, bridge(t, phone.RestoreVersion("obsidian", note(0), versions.Versions[0].ID)), &restored)
	if got, err := readFile(filepath.Join(phoneDir, note(0))); err != nil || got != "note 0\n" {
		t.Fatalf("restoring the version: %q, %v", got, err)
	}

	var released struct {
		Released int `json:"released"`
	}
	decodeInto(t, bridge(t, phone.ReleaseVault("obsidian")), &released)
	if released.Released == 0 {
		t.Fatal("releasing freed none of the mass delete's copies")
	}
}

// Finding A3: unpairing, the relay, the device name, ignore patterns, and
// history limits are reachable from the phone.
func TestThePhoneReachesItsSettings(t *testing.T) {
	mac, phone, _, _ := pairedPhone(t, 1)
	if err := phone.Unpair(mac.n.Device.DeviceID); err != nil {
		t.Fatalf("Unpair: %v", err)
	}
	if st := statusOf(t, phone); len(st.Peers) != 0 {
		t.Fatalf("still paired: %+v", st.Peers)
	}
	if err := phone.SetRelay("https://relay.example.com"); err == nil {
		t.Fatal("an https relay was accepted")
	}
	if err := phone.SetRelay("wss://relay.example.com"); err != nil {
		t.Fatalf("SetRelay: %v", err)
	}
	if err := phone.SetDeviceName("Pocket"); err != nil {
		t.Fatalf("SetDeviceName: %v", err)
	}
	if st := statusOf(t, phone); st.Name != "Pocket" {
		t.Fatalf("name %q", st.Name)
	}

	var lib struct {
		Ignore []string `json:"ignore"`
	}
	decodeInto(t, bridge(t, phone.SetIgnore("obsidian", `["*.tmp"]`)), &lib)
	if !slices.Equal(lib.Ignore, []string{"*.tmp"}) {
		t.Fatalf("ignore %v", lib.Ignore)
	}
	if out := bridge(t, phone.SetIgnore("obsidian", `*.tmp`)); !strings.HasPrefix(out, "error:") {
		t.Fatalf("patterns that aren't JSON: %s", out)
	}

	var state struct {
		Limits struct {
			KeepVersions int   `json:"keepVersions"`
			MaxAgeDays   int   `json:"maxAgeDays"`
			MaxBytes     int64 `json:"maxBytes"`
		} `json:"limits"`
	}
	decodeInto(t, bridge(t, phone.SetVaultLimits(0, 365, 50<<30)), &state)
	if state.Limits.KeepVersions != 0 || state.Limits.MaxAgeDays != 365 || state.Limits.MaxBytes != 50<<30 {
		t.Fatalf("limits %+v", state.Limits)
	}
	if out := bridge(t, phone.SetVaultLimits(-1, 0, 0)); !strings.HasPrefix(out, "error:") {
		t.Fatalf("a negative limit: %s", out)
	}
	if out := bridge(t, phone.ClearVault("", -1)); !strings.HasPrefix(out, "error:") {
		t.Fatalf("a negative age: %s", out)
	}
	if out := bridge(t, phone.HeldDeletes("nothing")); !strings.HasPrefix(out, "error:") {
		t.Fatalf("held deletes of an unknown library: %s", out)
	}
}
