package mobile

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/api"
	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/engine"
)

// The engine's safety controls, for the phone (the audit's A3): the
// deletes a library holds, the versions the vault keeps, unpairing, the
// relay, ignore patterns, and how much history to keep. Each answers with
// the shape the REST API serves for the same call. Encryption at rest
// stays a Mac setting (docs/APPS.md, "iPhone and iPad").

var (
	errBadPaths    = errors.New("mobile: list the held deletes you're confirming as a JSON array of paths")
	errBadPatterns = errors.New("mobile: ignore patterns must be a JSON array of strings")
	errBadDays     = errors.New("mobile: the age to clear from must be 0 days or more")
	errBadDevices  = errors.New("mobile: list the devices as a JSON array of device IDs")
)

func errUnknownLibrary(id string) error {
	return fmt.Errorf("%w %q", engine.ErrUnknownLibrary, id)
}

type paths struct {
	Paths []string `json:"paths"`
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// HeldDeletes returns the deletes a library holds until the user confirms
// or restores them, those its own scan found and those a paired device
// sent, as {"paths":[…]} in the envelope form.
func (s *Synk) HeldDeletes(id string) string {
	if _, ok := s.n.Library(id); !ok {
		return envelope(nil, errUnknownLibrary(id))
	}
	b, err := json.Marshal(paths{orEmpty(s.n.HeldDeletes(id))})
	return envelope(b, err)
}

// ConfirmDeletes carries out a library's held deletes. seen is the JSON
// array of the paths the user was shown; they must still be the ones
// held, so a delete nobody saw is never confirmed. It answers with the
// confirmed paths as {"paths":[…]}.
func (s *Synk) ConfirmDeletes(id, seen string) string {
	var shown []string
	if err := json.Unmarshal([]byte(seen), &shown); err != nil || shown == nil {
		return envelope(nil, errBadPaths)
	}
	done, err := s.n.ConfirmDeletes(id, shown)
	if err != nil {
		return envelope(nil, err)
	}
	b, err := json.Marshal(paths{orEmpty(done)})
	return envelope(b, err)
}

// RestoreDeletes withdraws all of a library's held deletes and puts the
// files back. It answers as POST /v1/libraries/{id}/deletes/restore does:
// {"paths":[…],"warning":"…"}, where the warning says why some files
// come back only at the next sync.
func (s *Synk) RestoreDeletes(id string) string {
	done, err := s.n.RestoreDeletes(id)
	if err != nil && len(done) == 0 {
		return envelope(nil, err)
	}
	out := api.Restored{Paths: orEmpty(done)}
	if err != nil {
		out.Warning = err.Error()
	}
	b, err := json.Marshal(out)
	return envelope(b, err)
}

// Versions lists the versions the vault keeps of a library's files,
// newest first: every file's, or path's alone when path isn't empty. It
// answers as GET /v1/libraries/{id}/versions does: {"versions":[…]}.
func (s *Synk) Versions(id, path string) string {
	vs, err := s.n.Versions(id, path)
	if err != nil {
		return envelope(nil, err)
	}
	b, err := json.Marshal(map[string]any{"versions": vs})
	return envelope(b, err)
}

// RestoreVersion puts a version of a file back; an empty version means
// the newest. What it replaces is kept as a version in turn. It answers
// as the REST call does: {"restored":{…}}.
func (s *Synk) RestoreVersion(id, path, version string) string {
	v, err := s.n.RestoreVersion(id, path, version)
	if err != nil {
		return envelope(nil, err)
	}
	b, err := json.Marshal(map[string]any{"restored": v})
	return envelope(b, err)
}

// Unpair forgets a paired device: no library syncs with it any more, and
// its connections are refused. Nothing on disk changes.
func (s *Synk) Unpair(deviceID string) error {
	return s.n.Unpair(deviceID)
}

// SetRelay stores the relay this device dials when a direct connection
// fails, or clears it with "".
func (s *Synk) SetRelay(url string) error {
	return s.n.SetRelay(url)
}

// SetDeviceName renames this device; paired devices learn the name at
// the next pairing.
func (s *Synk) SetDeviceName(name string) error {
	return s.n.SetDeviceName(name)
}

// SetIgnore replaces a library's ignore patterns with the JSON array
// patterns, and answers with the library as JSON.
func (s *Synk) SetIgnore(id, patterns string) string {
	var list []string
	if err := json.Unmarshal([]byte(patterns), &list); err != nil {
		return envelope(nil, errBadPatterns)
	}
	if err := s.n.SetLibraryIgnore(id, list); err != nil {
		return envelope(nil, err)
	}
	lib, ok := s.n.Library(id)
	if !ok {
		return envelope(nil, errUnknownLibrary(id))
	}
	b, err := json.Marshal(lib)
	return envelope(b, err)
}

// VaultState returns how much history the vault keeps and holds, as
// GET /v1/vault does.
func (s *Synk) VaultState() string {
	b, err := json.Marshal(s.n.VaultState())
	return envelope(b, err)
}

// SetVaultLimits sets how much history the vault keeps: versions of each
// file, days, and bytes, where 0 is no limit. No limit removes a file's
// last copy (decision 0021). It answers with the vault's state.
func (s *Synk) SetVaultLimits(keepVersions, maxAgeDays int, maxBytes int64) string {
	set := config.VaultSettings{KeepVersions: keepVersions, MaxAgeDays: maxAgeDays, MaxBytes: maxBytes}
	if err := s.n.SetVaultSettings(set); err != nil {
		return envelope(nil, err)
	}
	return s.VaultState()
}

// ReleaseVault lets the vault's limits apply again to the copies mass
// deletes left, in one library or, with "", in all. It answers as
// POST /v1/vault/release does: {"released":N}.
func (s *Synk) ReleaseVault(id string) string {
	n, err := s.n.ReleaseVault(id)
	if err != nil {
		return envelope(nil, err)
	}
	b, err := json.Marshal(api.Released{Released: n})
	return envelope(b, err)
}

// ClearVault removes the copies older than olderThanDays days, last copies
// included and held copies not, in one library or, with "", in all. Only
// the user calls it. It answers as POST /v1/vault/clear does.
func (s *Synk) ClearVault(id string, olderThanDays int) string {
	if olderThanDays < 0 {
		return envelope(nil, errBadDays)
	}
	cutoff := time.Now().Add(-time.Duration(olderThanDays) * 24 * time.Hour)
	n, freed, err := s.n.ClearVault(id, cutoff)
	if err != nil {
		return envelope(nil, err)
	}
	b, err := json.Marshal(api.Cleared{Removed: n, Bytes: freed})
	return envelope(b, err)
}
