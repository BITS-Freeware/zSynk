package mobile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/engine"
)

func openTest(t *testing.T, name string) *Synk {
	t.Helper()
	s, err := Open(t.TempDir(), name)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}

func readFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	return string(b), err
}

// bridge decodes the envelope the string-returning methods use. On
// failure it returns the envelope's error text, so assertions read the
// way a caller sees a failed call.
func bridge(t *testing.T, envelope string) string {
	t.Helper()
	var e struct {
		OK    bool            `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Error string          `json:"error"`
	}
	if err := json.Unmarshal([]byte(envelope), &e); err != nil {
		t.Fatalf("envelope is not JSON: %v\n%s", err, envelope)
	}
	if !e.OK {
		return "error: " + e.Error
	}
	return string(e.Data)
}

type statusJSON struct {
	DeviceID string `json:"deviceId"`
	Name     string `json:"name"`
	Peers    []struct {
		DeviceID string `json:"deviceId"`
		Name     string `json:"name"`
	} `json:"peers"`
	Libraries []struct {
		Devices []struct {
			DeviceID string `json:"deviceId"`
		} `json:"devices"`
	} `json:"libraries"`
}

func statusOf(t *testing.T, s *Synk) statusJSON {
	t.Helper()
	var st statusJSON
	if err := json.Unmarshal([]byte(bridge(t, s.Status())), &st); err != nil {
		t.Fatalf("Status payload is not JSON: %v", err)
	}
	return st
}

func TestOpenStatusFingerprintClose(t *testing.T) {
	s, err := Open(t.TempDir(), "iPhone")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()
	st := statusOf(t, s)
	if st.Name != "iPhone" {
		t.Errorf("Status name = %q, want %q", st.Name, "iPhone")
	}
	if st.DeviceID == "" {
		t.Error("Status has no device ID")
	}
	if fp := s.Fingerprint(); fp == "" {
		t.Error("Fingerprint is empty")
	}
}

func TestAddLibraryListsAndDefaults(t *testing.T) {
	s := openTest(t, "iPhone")
	path := filepath.Join(t.TempDir(), "vault")
	lib := bridge(t, s.AddLibrary("obsidian", "", path))
	var got struct {
		ID     string `json:"id"`
		Preset string `json:"preset"`
		Label  string `json:"label"`
		Path   string `json:"path"`
	}
	if err := json.Unmarshal([]byte(lib), &got); err != nil {
		t.Fatalf("AddLibrary returned bad JSON: %v\n%s", err, lib)
	}
	if got.ID != "obsidian" {
		t.Errorf("ID = %q, want the preset's %q", got.ID, "obsidian")
	}
	if got.Label != "Obsidian" {
		t.Errorf("Label = %q, want the preset's name", got.Label)
	}
	if got.Path != path {
		t.Errorf("Path = %q, want %q", got.Path, path)
	}
	list := bridge(t, s.Libraries())
	if !strings.Contains(list, `"id":"obsidian"`) {
		t.Errorf("Libraries = %s, want it to list the added library", list)
	}
}

func TestAddLibraryUnknownPresetFails(t *testing.T) {
	s := openTest(t, "iPhone")
	out := s.AddLibrary("does-not-exist", "", filepath.Join(t.TempDir(), "x"))
	var e struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &e); err != nil {
		t.Fatalf("envelope is not JSON: %v\n%s", err, out)
	}
	if e.OK {
		t.Errorf("AddLibrary with an unknown preset succeeded: %s", out)
	}
	if !strings.Contains(e.Error, "unknown preset") {
		t.Errorf("error = %q, want it to name the unknown preset", e.Error)
	}
}

func TestPauseResumeRemoveRoundTrip(t *testing.T) {
	s := openTest(t, "iPhone")
	path := filepath.Join(t.TempDir(), "vault")
	if out := s.AddLibrary("obsidian", "", path); strings.HasPrefix(bridge(t, out), "error: ") {
		t.Fatalf("AddLibrary: %v", out)
	}
	if err := s.PauseLibrary("obsidian"); err != nil {
		t.Fatalf("PauseLibrary: %v", err)
	}
	if list := bridge(t, s.Libraries()); !strings.Contains(list, `"paused":true`) {
		t.Errorf("Libraries after pause = %s; want paused true", list)
	}
	if err := s.ResumeLibrary("obsidian"); err != nil {
		t.Fatalf("ResumeLibrary: %v", err)
	}
	if list := bridge(t, s.Libraries()); strings.Contains(list, `"paused":true`) {
		t.Errorf("Libraries after resume = %s; want no paused library", list)
	}
	if err := s.RemoveLibrary("obsidian"); err != nil {
		t.Fatalf("RemoveLibrary: %v", err)
	}
	if list := bridge(t, s.Libraries()); list != "[]" {
		t.Errorf("Libraries after remove = %s; want []", list)
	}
}

// TestSyncNowPullsThroughTheBridge drives the exported SyncNow the app
// calls when the person taps Sync now, and proves it does the same work
// the watch loop would: a change made on the other side lands here.
func TestSyncNowPullsThroughTheBridge(t *testing.T) {
	a := openTest(t, "Mac")
	b := openTest(t, "iPhone")

	var offer struct {
		QR string `json:"qr"`
	}
	if err := json.Unmarshal([]byte(bridge(t, a.StartPairing())), &offer); err != nil {
		t.Fatalf("StartPairing payload is not JSON: %v", err)
	}
	if err := b.PairWithMac(offer.QR); err != nil {
		t.Fatalf("PairWithMac: %v", err)
	}
	aPath := filepath.Join(t.TempDir(), "vault")
	bPath := filepath.Join(t.TempDir(), "vault")
	if out := a.AddLibrary("obsidian", "", aPath); strings.HasPrefix(bridge(t, out), "error: ") {
		t.Fatalf("AddLibrary on Mac: %v", out)
	}
	if out := b.AddLibrary("obsidian", "", bPath); strings.HasPrefix(bridge(t, out), "error: ") {
		t.Fatalf("AddLibrary on iPhone: %v", out)
	}
	pick(t, "obsidian", a, b)
	if err := writeFile(filepath.Join(aPath, "pulled.md"), "pulled\n"); err != nil {
		t.Fatal(err)
	}
	if err := b.SyncNow(); err != nil {
		t.Fatalf("SyncNow on iPhone: %v", err)
	}
	if got, err := readFile(filepath.Join(bPath, "pulled.md")); err != nil || got != "pulled\n" {
		t.Errorf("iPhone has %q, err %v; want %q", got, err, "pulled\n")
	}
}

// TestCallsFromManyThreadsAtOnce makes the calls the iPhone app makes off
// its main thread, all at once: syncs, the status and library lists the
// screen refreshes, and settings. Run under -race, it proves the bridge
// needs no caller to serialize it. Two syncs that receive the same
// content at once may each report the other's work as a failure: one
// stages the content and the other leaves it for the next sync, by
// design. So the syncs in the burst may fail, but every other call must
// work, and the next sync must land every file whole.
func TestCallsFromManyThreadsAtOnce(t *testing.T) {
	a := openTest(t, "Mac")
	b := openTest(t, "iPhone")

	var offer struct {
		QR string `json:"qr"`
	}
	if err := json.Unmarshal([]byte(bridge(t, a.StartPairing())), &offer); err != nil {
		t.Fatalf("StartPairing payload is not JSON: %v", err)
	}
	if err := b.PairWithMac(offer.QR); err != nil {
		t.Fatalf("PairWithMac: %v", err)
	}
	aPath := filepath.Join(t.TempDir(), "vault")
	bPath := filepath.Join(t.TempDir(), "vault")
	if out := a.AddLibrary("obsidian", "", aPath); strings.HasPrefix(bridge(t, out), "error: ") {
		t.Fatalf("AddLibrary on Mac: %v", out)
	}
	if out := b.AddLibrary("obsidian", "", bPath); strings.HasPrefix(bridge(t, out), "error: ") {
		t.Fatalf("AddLibrary on iPhone: %v", out)
	}
	pick(t, "obsidian", a, b)
	for i := range 5 {
		name := filepath.Join(aPath, "note"+strconv.Itoa(i)+".md")
		if err := writeFile(name, "note\n"); err != nil {
			t.Fatal(err)
		}
	}

	syncs := []func() string{
		func() string { return errText(b.SyncNow()) },
		func() string { return errText(b.SyncNow()) },
	}
	calls := []func() string{
		b.Status,
		b.Libraries,
		b.Catalog,
		b.VaultState,
		func() string { return b.Versions("obsidian", "") },
		func() string { return b.HeldDeletes("obsidian") },
		func() string { return errText(b.SetDeviceName("iPhone")) },
	}
	var wg sync.WaitGroup
	failed := make(chan string, len(calls)*3)
	for round := range 3 {
		for _, sync := range syncs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if out := sync(); out != "" {
					t.Logf("round %d: a sync overlapping another: %s", round, out)
				}
			}()
		}
		for i, call := range calls {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if out := call(); strings.Contains(out, `"ok":false`) || strings.HasPrefix(out, "error: ") {
					failed <- fmt.Sprintf("round %d, call %d: %s", round, i, out)
				}
			}()
		}
	}
	wg.Wait()
	close(failed)
	for f := range failed {
		t.Error(f)
	}

	// The Mac's own sync loop may still overlap the first try.
	var err error
	for try := 0; try < 5; try++ {
		if err = b.SyncNow(); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("SyncNow after the burst: %v", err)
	}
	for i := range 5 {
		name := filepath.Join(bPath, "note"+strconv.Itoa(i)+".md")
		if got, err := readFile(name); err != nil || got != "note\n" {
			t.Errorf("iPhone has %q, err %v, at note%d.md; want %q", got, err, i, "note\n")
		}
	}
}

// errText is a bridge error as the error-returning calls' callers see it,
// or nothing when the call worked.
func errText(err error) string {
	if err != nil {
		return "error: " + err.Error()
	}
	return ""
}

// TestCatalogListsPresetsForTheAppAddSheet drives the Catalog method the
// app's add-library sheet reads: every preset with its platforms, so the
// app can hide the Mac-only ones.
func TestCatalogListsPresetsForTheAppAddSheet(t *testing.T) {
	s := openTest(t, "iPhone")
	var got []struct {
		ID        string   `json:"id"`
		Name      string   `json:"name"`
		Platforms []string `json:"platforms"`
	}
	if err := json.Unmarshal([]byte(bridge(t, s.Catalog())), &got); err != nil {
		t.Fatalf("Catalog payload is not a JSON array: %v", err)
	}
	var obsidian *struct {
		ID        string   `json:"id"`
		Name      string   `json:"name"`
		Platforms []string `json:"platforms"`
	}
	for i := range got {
		if got[i].ID == "obsidian" {
			obsidian = &got[i]
		}
	}
	if obsidian == nil {
		t.Fatalf("Catalog = %+v, want it to list obsidian", got)
	}
	if obsidian.Name != "Obsidian" {
		t.Errorf("obsidian name = %q, want %q", obsidian.Name, "Obsidian")
	}
	if !slices.Contains(obsidian.Platforms, "ios") {
		t.Errorf("obsidian platforms = %v, want it to include ios", obsidian.Platforms)
	}
}

func TestPairWithMacRejectsBadLink(t *testing.T) {
	s := openTest(t, "iPhone")
	if err := s.PairWithMac("https://example.com/not-synk"); err == nil {
		t.Error("PairWithMac accepted a non-synk link, want an error")
	}
	if err := s.PairWithMac("synk://pair?code=x"); err == nil {
		t.Error("PairWithMac accepted a link with no token or fingerprint, want an error")
	}
}

// TestPairThenSyncThroughMobile pairs two embedded nodes the way the app
// will — a scanned link on one side, StartPairing on the other — and then
// syncs a file both ways through the same API the app drives.
func TestPairThenSyncThroughMobile(t *testing.T) {
	a := openTest(t, "Mac")
	b := openTest(t, "iPhone")

	var offer struct {
		DeviceID string `json:"deviceId"`
		QR       string `json:"qr"`
	}
	if err := json.Unmarshal([]byte(bridge(t, a.StartPairing())), &offer); err != nil {
		t.Fatalf("StartPairing payload is not JSON: %v", err)
	}
	if offer.QR == "" {
		t.Fatal("StartPairing returned no QR link")
	}
	if err := b.PairWithMac(offer.QR); err != nil {
		t.Fatalf("PairWithMac: %v", err)
	}

	// Each side must now list the other as a peer.
	bst := statusOf(t, b)
	if len(bst.Peers) != 1 || bst.Peers[0].DeviceID != offer.DeviceID {
		t.Errorf("iPhone peers = %+v, want exactly %q", bst.Peers, offer.DeviceID)
	}
	ast := statusOf(t, a)
	if len(ast.Peers) != 1 || ast.Peers[0].DeviceID != bst.DeviceID {
		t.Errorf("Mac peers = %+v, want exactly %q", ast.Peers, bst.DeviceID)
	}

	// A library on each side, in temporary folders only.
	aPath := filepath.Join(t.TempDir(), "vault")
	bPath := filepath.Join(t.TempDir(), "vault")
	if out := a.AddLibrary("obsidian", "", aPath); strings.HasPrefix(bridge(t, out), "error: ") {
		t.Fatalf("AddLibrary on Mac: %v", out)
	}
	if out := b.AddLibrary("obsidian", "", bPath); strings.HasPrefix(bridge(t, out), "error: ") {
		t.Fatalf("AddLibrary on iPhone: %v", out)
	}
	pick(t, "obsidian", a, b)

	// Mac writes, iPhone pulls with its own sync call.
	if err := writeFile(filepath.Join(aPath, "note.md"), "# hello\n"); err != nil {
		t.Fatal(err)
	}
	if err := b.n.SyncAllPeers(); err != nil {
		t.Fatalf("SyncAllPeers on iPhone: %v", err)
	}
	if got, err := readFile(filepath.Join(bPath, "note.md")); err != nil || got != "# hello\n" {
		t.Errorf("iPhone has %q, err %v; want %q", got, err, "# hello\n")
	}

	// iPhone writes, Mac pulls.
	if err := writeFile(filepath.Join(bPath, "reply.md"), "from the phone\n"); err != nil {
		t.Fatal(err)
	}
	if err := a.n.SyncAllPeers(); err != nil {
		t.Fatalf("SyncAllPeers on Mac: %v", err)
	}
	if got, err := readFile(filepath.Join(aPath, "reply.md")); err != nil || got != "from the phone\n" {
		t.Errorf("Mac has %q, err %v; want %q", got, err, "from the phone\n")
	}
}

// pick has each of devices sync library id with the others, as the user
// ticks them: a library syncs with no device until then.
func pick(t *testing.T, id string, devices ...*Synk) {
	t.Helper()
	for _, d := range devices {
		var others []string
		for _, o := range devices {
			if o != d {
				others = append(others, o.n.Device.DeviceID)
			}
		}
		list, _ := json.Marshal(others)
		if out := bridge(t, d.SetLibraryDevices(id, string(list))); strings.HasPrefix(out, "error:") {
			t.Fatalf("SetLibraryDevices on %s: %s", d.n.Device.Name, out)
		}
	}
}

// A library the phone adds syncs with no device until the user picks the
// Mac: its status lists no device to sync with, the devices a session is
// allowed for.
func TestAPhonesLibrarySyncsOnlyWithDevicesItPicks(t *testing.T) {
	mac, phone := openTest(t, "Studio Mac"), openTest(t, "iPhone")
	if err := engine.Pair(mac.n, phone.n); err != nil {
		t.Fatal(err)
	}
	if out := bridge(t, phone.AddLibrary("obsidian", "", filepath.Join(t.TempDir(), "phone"))); strings.HasPrefix(out, "error:") {
		t.Fatalf("AddLibrary: %s", out)
	}
	devices := func() []string {
		var ids []string
		for _, d := range statusOf(t, phone).Libraries[0].Devices {
			ids = append(ids, d.DeviceID)
		}
		return ids
	}
	if got := devices(); len(got) != 0 {
		t.Fatalf("a new library syncs with %q before any device is picked", got)
	}
	for _, bad := range []string{"", "null", "{}", `"one"`} {
		if out := bridge(t, phone.SetLibraryDevices("obsidian", bad)); !strings.HasPrefix(out, "error:") {
			t.Errorf("devices %q were accepted: %s", bad, out)
		}
	}
	if out := bridge(t, phone.SetLibraryDevices("nope", "[]")); !strings.HasPrefix(out, "error:") {
		t.Errorf("a library that doesn't exist: %s", out)
	}
	macID, _ := json.Marshal([]string{mac.n.Device.DeviceID})
	if out := bridge(t, phone.SetLibraryDevices("obsidian", string(macID))); strings.HasPrefix(out, "error:") {
		t.Fatalf("picking the Mac: %s", out)
	}
	if got := devices(); !slices.Equal(got, []string{mac.n.Device.DeviceID}) {
		t.Fatalf("after picking the Mac, syncs with %q", got)
	}
	if out := bridge(t, phone.SetLibraryDevices("obsidian", "[]")); strings.HasPrefix(out, "error:") {
		t.Fatalf("picking none: %s", out)
	}
	if got := devices(); len(got) != 0 {
		t.Fatalf("after picking none, syncs with %q", got)
	}
}
