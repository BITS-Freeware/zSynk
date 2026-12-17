package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/engine"
	"github.com/BITS-Freeware/zSynk/internal/vault"
)

// The vault's limits are the user's to set through the API, 0 being no
// limit; its copies can be released and cleared there (decision 0021).
func TestVaultAPI(t *testing.T) {
	s := newServer(t, "Mac")
	var got engine.VaultState
	decodeBody(t, call(t, s, http.MethodGet, "/v1/vault", "", http.StatusOK), &got)
	if got.Limits != config.DefaultVault {
		t.Fatalf("limits %+v; want the defaults", got.Limits)
	}

	set := config.VaultSettings{KeepVersions: 100, MaxAgeDays: 0, MaxBytes: 0}
	call(t, s, http.MethodPost, "/v1/vault/settings", jsonBody(t, set), http.StatusOK)
	decodeBody(t, call(t, s, http.MethodGet, "/v1/vault", "", http.StatusOK), &got)
	if got.Limits != set {
		t.Fatalf("limits %+v after setting %+v", got.Limits, set)
	}
	if s.Node.Vault.Keep != 100 || s.Node.Vault.MaxAge != 0 || s.Node.Vault.MaxBytes != 0 {
		t.Fatalf("the vault runs with %d, %v, %d", s.Node.Vault.Keep, s.Node.Vault.MaxAge, s.Node.Vault.MaxBytes)
	}
	call(t, s, http.MethodPost, "/v1/vault/settings", `{"keepVersions": -1}`, http.StatusBadRequest)

	_, err := s.Node.Vault.SnapshotFile("notes", "a.md", strings.NewReader("held"), "hash", vault.ReasonMassDelete)
	must(t, err)
	_, err = s.Node.Vault.SnapshotFile("notes", "b.md", strings.NewReader("old"), "hash", "pre-delete")
	must(t, err)
	var released struct{ Released int }
	decodeBody(t, call(t, s, http.MethodPost, "/v1/vault/release", `{"library": "notes"}`, http.StatusOK), &released)
	if released.Released != 1 {
		t.Fatalf("released %d", released.Released)
	}
	call(t, s, http.MethodPost, "/v1/vault/release", `{"library": "nothing-here"}`, http.StatusNotFound)
	call(t, s, http.MethodPost, "/v1/vault/clear", `{"library": "notes"}`, http.StatusBadRequest)
	var cleared struct {
		Removed int
		Bytes   int64
	}
	time.Sleep(10 * time.Millisecond)
	decodeBody(t, call(t, s, http.MethodPost, "/v1/vault/clear", `{"library": "notes", "olderThanDays": 0}`, http.StatusOK), &cleared)
	if cleared.Removed != 2 || cleared.Bytes != int64(len("held")+len("old")) {
		t.Fatalf("cleared %+v", cleared)
	}
}

// Doctor says when the vault holds more than its limit, and why.
func TestDiagnoseVaultOverItsLimit(t *testing.T) {
	st := engine.Status{Vault: engine.VaultState{
		Limits: config.VaultSettings{MaxBytes: 1 << 30},
		Usage:  vault.Usage{Known: true, Bytes: 3 << 30, MaxBytes: 1 << 30, Held: 2, HeldBytes: 1 << 30},
	}}
	r := Diagnose(st)
	if r.OK || len(r.Issues) != 1 || !strings.HasPrefix(r.Issues[0], "Vault: holds 3.2 GB, over its 1.1 GB limit") {
		t.Fatalf("issues %q", r.Issues)
	}
}

// Doctor says when a library's index nears what a peer reads, deletes it
// remembers included, before syncing it stops.
func TestDiagnoseIndexNearingWhatPeersRead(t *testing.T) {
	lib := func(entries, deleted int) engine.LibraryState {
		return engine.LibraryState{Library: config.Library{ID: "notes", Label: "Notes", Path: t.TempDir()}, Entries: entries, Deleted: deleted}
	}
	if r := Diagnose(engine.Status{Libraries: []engine.LibraryState{lib(engine.MaxIndexEntries/2, 1000)}}); !r.OK {
		t.Errorf("half full: %q", r.Issues)
	}
	r := Diagnose(engine.Status{Libraries: []engine.LibraryState{lib(engine.MaxIndexEntries-10, 600_000)}})
	if r.OK || len(r.Issues) != 1 || !strings.Contains(r.Issues[0], "600000 of them deletes") {
		t.Fatalf("nearly full: %q", r.Issues)
	}
}
