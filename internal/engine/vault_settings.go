package engine

import (
	"errors"
	"fmt"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/vault"
)

// VaultState is how much history the vault keeps, and what it holds.
type VaultState struct {
	Limits config.VaultSettings `json:"limits"`
	Usage  vault.Usage          `json:"usage"`
}

// VaultState is the vault's limits, and what it held at its last tidy,
// or before the first, what it would hold after one.
func (n *Node) VaultState() VaultState {
	n.mu.Lock()
	st := VaultState{Limits: n.Config.VaultLimits()}
	v := n.Vault
	n.mu.Unlock()
	st.Usage = v.Usage()
	if !st.Usage.Known {
		st.Usage, _ = v.Measure(time.Now())
	}
	return st
}

// VaultSettings are the vault limits in effect (decision 0021).
func (n *Node) VaultSettings() config.VaultSettings {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.Config.VaultLimits()
}

// SetVaultSettings sets how much history the vault keeps. In each limit 0
// is no limit; the new limits apply from the next tidy.
func (n *Node) SetVaultSettings(s config.VaultSettings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	old := n.Config.Vault
	n.Config.Vault = &s
	if err := n.saveConfigLocked(); err != nil {
		n.Config.Vault = old
		return err
	}
	n.applyVaultLimitsLocked()
	n.Log.Info("vault limits set", "keepVersions", s.KeepVersions, "maxAgeDays", s.MaxAgeDays, "maxBytes", s.MaxBytes)
	return nil
}

// applyVaultLimitsLocked hands the configured limits to the open vault.
func (n *Node) applyVaultLimitsLocked() {
	s := n.Config.VaultLimits()
	n.Vault.SetLimits(s.KeepVersions, time.Duration(s.MaxAgeDays)*24*time.Hour, s.MaxBytes)
}

// vault is the node's vault, which turning encryption on or off replaces.
func (n *Node) vault() *vault.Vault {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.Vault
}

// VaultUsage is what the vault held at its last tidy.
func (n *Node) VaultUsage() vault.Usage {
	return n.vault().Usage()
}

// ReleaseVault lets the limits apply again to the copies mass deletes left
// in library id, or in every library if id is empty, and tidies the vault.
// It returns how many copies it released.
func (n *Node) ReleaseVault(id string) (int, error) {
	if err := n.knownLibrary(id); err != nil {
		return 0, err
	}
	v := n.vault()
	released, err := v.Release(id)
	_, _, perr := v.Prune(time.Now())
	if released > 0 {
		n.Log.Info("released held versions", "library", id, "versions", released)
	}
	return released, errors.Join(err, perr)
}

// ClearVault removes the versions kept of library id, or of every library
// if id is empty, from before cutoff: each file's last copy included, held
// copies not. It returns how many versions it removed and the bytes they
// held.
func (n *Node) ClearVault(id string, cutoff time.Time) (int, int64, error) {
	if err := n.knownLibrary(id); err != nil {
		return 0, 0, err
	}
	v := n.vault()
	removed, freed, err := v.Clear(id, cutoff)
	_, _, perr := v.Prune(time.Now())
	if removed > 0 {
		n.Log.Info("cleared versions", "library", id, "before", cutoff, "versions", removed, "bytes", freed)
	}
	return removed, freed, errors.Join(err, perr)
}

// knownLibrary checks that id is empty or names a library. A library that
// was removed keeps its versions, so its ID is known while the vault has
// any.
func (n *Node) knownLibrary(id string) error {
	if id == "" {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.Config.LibraryByID(id) == nil {
		if vs, err := n.Vault.List(id); err != nil || len(vs) == 0 {
			return fmt.Errorf("%w %q", ErrUnknownLibrary, id)
		}
	}
	return nil
}
