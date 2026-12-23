package config

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/atomicfile"
)

// CurrentVersion is the config format this code writes. Version 2 made
// sharing with every paired device a value of its own, ShareAll, so an
// empty share list means no device (decision 0020).
const CurrentVersion = 2

type File struct {
	Version    int    `json:"version"`
	DeviceName string `json:"deviceName"`
	Listen     string `json:"listen"`
	// AllowInternetPeers accepts peer connections from addresses outside
	// the local network. Only paired devices can sync either way.
	AllowInternetPeers bool      `json:"allowInternetPeers,omitempty"`
	API                string    `json:"api"`
	Libraries          []Library `json:"libraries"`
	Peers              []Peer    `json:"peers"`
	Relay              string    `json:"relay,omitempty"`
	// Vault sets how much history the vault keeps. Left out, the
	// defaults apply (DefaultVault).
	Vault     *VaultSettings `json:"vault,omitempty"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
}

// VaultSettings are the vault's limits, which are the user's to choose
// (decision 0021). In each, 0 is no limit. No limit removes a file's last
// copy, or what a mass delete left before the user releases it.
type VaultSettings struct {
	// KeepVersions is how many versions of each file are kept.
	KeepVersions int `json:"keepVersions"`
	// MaxAgeDays is how many days versions are kept.
	MaxAgeDays int `json:"maxAgeDays"`
	// MaxBytes bounds what the vault takes on disk.
	MaxBytes int64 `json:"maxBytes"`
}

// DefaultVault is what the vault keeps unless the user says otherwise:
// 20 versions of each file, for 30 days, in 10 GiB.
var DefaultVault = VaultSettings{KeepVersions: 20, MaxAgeDays: 30, MaxBytes: 10 << 30}

// Validate reports a limit that isn't a number of versions, days, or
// bytes.
func (s VaultSettings) Validate() error {
	if s.KeepVersions < 0 || s.MaxAgeDays < 0 || s.MaxBytes < 0 {
		return fmt.Errorf("config: vault limits can't be negative (0 is no limit): %+v", s)
	}
	return nil
}

// Days is n days as a duration, or the longest there is, some 292 years,
// when n days don't fit in one. A plain multiplication would wrap around:
// "older than 110,000 days" would mean everything.
func Days(n int) time.Duration {
	const day = 24 * time.Hour
	if n > int(math.MaxInt64/day) {
		return math.MaxInt64
	}
	return time.Duration(n) * day
}

// VaultLimits are the vault settings in effect.
func (f *File) VaultLimits() VaultSettings {
	if f.Vault == nil {
		return DefaultVault
	}
	return *f.Vault
}

type Library struct {
	ID     string `json:"id"`
	Preset string `json:"preset"`
	Label  string `json:"label"`
	Path   string `json:"path"`
	Paused bool   `json:"paused"`
	// Ignore lists this device's extra ignore patterns for the library,
	// after the global and the preset's: selective sync is per device.
	// Last matching pattern wins, so "!" re-includes what an earlier
	// pattern excluded — but an ignored directory is not scanned into,
	// so a re-include cannot rescue paths under an excluded directory.
	Ignore []string `json:"ignore,omitempty"`
	// ShareAll syncs the library with every paired device, including
	// devices paired later. Otherwise it syncs with the devices in
	// ShareWith alone, and with no device when that list is empty.
	ShareAll  bool     `json:"shareAll,omitempty"`
	ShareWith []string `json:"shareWith,omitempty"`
}

type Peer struct {
	DeviceID  string `json:"deviceId"`
	Name      string `json:"name"`
	PublicKey string `json:"publicKey"`
	// Addresses are tried in order; the last one that worked comes first.
	Addresses []string  `json:"addresses,omitempty"`
	PairedAt  time.Time `json:"pairedAt"`
	// LastSeen is when the device last started a sync session with this
	// one. It's left out until then.
	LastSeen time.Time `json:"lastSeen,omitzero"`
}

func Path(dataDir string) string {
	return filepath.Join(dataDir, "config.json")
}

func Load(dataDir string) (*File, error) {
	b, err := os.ReadFile(Path(dataDir))
	if err != nil {
		if os.IsNotExist(err) {
			now := time.Now().UTC()
			return &File{Version: CurrentVersion, Listen: "0.0.0.0:7420", API: "127.0.0.1:7421", CreatedAt: now, UpdatedAt: now}, nil
		}
		return nil, err
	}
	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	if f.Version > CurrentVersion {
		// It may hold something this version would read wrongly, such as
		// a share list it would widen.
		return nil, fmt.Errorf("config: %s is version %d, written by a later zSynk; this one reads up to version %d", Path(dataDir), f.Version, CurrentVersion)
	}
	if f.Version < 2 {
		// Version 1 read an empty share list as every paired device.
		for i := range f.Libraries {
			if len(f.Libraries[i].ShareWith) == 0 {
				f.Libraries[i].ShareAll = true
				f.Libraries[i].ShareWith = nil
			}
		}
		f.Version = CurrentVersion
	}
	if f.Vault != nil {
		if err := f.Vault.Validate(); err != nil {
			return nil, fmt.Errorf("%w in %s", err, Path(dataDir))
		}
	}
	if f.Listen == "" {
		f.Listen = "0.0.0.0:7420"
	}
	if f.API == "" {
		f.API = "127.0.0.1:7421"
	}
	return &f, nil
}

func Save(dataDir string, f *File) error {
	f.UpdatedAt = time.Now().UTC()
	if f.Version == 0 {
		f.Version = CurrentVersion
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(Path(dataDir), b, 0o600)
}

func (f *File) LibraryByID(id string) *Library {
	for i := range f.Libraries {
		if f.Libraries[i].ID == id {
			return &f.Libraries[i]
		}
	}
	return nil
}

func (f *File) PeerByID(id string) *Peer {
	for i := range f.Peers {
		if f.Peers[i].DeviceID == id {
			return &f.Peers[i]
		}
	}
	return nil
}

func (f *File) UpsertPeer(p Peer) {
	for i := range f.Peers {
		if f.Peers[i].DeviceID == p.DeviceID {
			f.Peers[i] = p
			return
		}
	}
	f.Peers = append(f.Peers, p)
}

func (f *File) UpsertLibrary(l Library) {
	for i := range f.Libraries {
		if f.Libraries[i].ID == l.ID {
			f.Libraries[i] = l
			return
		}
	}
	f.Libraries = append(f.Libraries, l)
}

// RemoveLibrary forgets the library with the ID, and says whether there
// was one.
func (f *File) RemoveLibrary(id string) bool {
	for i := range f.Libraries {
		if f.Libraries[i].ID == id {
			f.Libraries = append(f.Libraries[:i], f.Libraries[i+1:]...)
			return true
		}
	}
	return false
}

// RemovePeer forgets the device with the ID, and says whether there was
// one.
func (f *File) RemovePeer(id string) bool {
	for i := range f.Peers {
		if f.Peers[i].DeviceID == id {
			f.Peers = append(f.Peers[:i], f.Peers[i+1:]...)
			return true
		}
	}
	return false
}
