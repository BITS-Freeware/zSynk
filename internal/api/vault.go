package api

import (
	"net/http"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/engine"
)

// How much history the vault keeps is the user's to choose, and its held
// copies are the user's to release (decision 0021).

type vaultLibraryBody struct {
	Library string `json:"library"`
}

type clearBody struct {
	Library string `json:"library"`
	// OlderThanDays is required: Clear removes last copies, so it never
	// runs on a default.
	OlderThanDays *int `json:"olderThanDays"`
}

// Released is the answer to a release.
type Released struct {
	Released int `json:"released"`
}

// Cleared is the answer to a clear.
type Cleared struct {
	Removed int   `json:"removed"`
	Bytes   int64 `json:"bytes"`
}

func (s *Server) vaultState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Node.VaultState())
}

func (s *Server) setVaultSettings(w http.ResponseWriter, r *http.Request) {
	var body config.VaultSettings
	if !decode(w, r, &body) {
		return
	}
	if err := body.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Node.SetVaultSettings(body); err != nil {
		writeEngineError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, s.Node.VaultState())
}

func (s *Server) releaseVault(w http.ResponseWriter, r *http.Request) {
	var body vaultLibraryBody
	if !decode(w, r, &body) {
		return
	}
	n, err := s.Node.ReleaseVault(body.Library)
	if err != nil {
		writeEngineError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, Released{Released: n})
}

func (s *Server) clearVault(w http.ResponseWriter, r *http.Request) {
	var body clearBody
	if !decode(w, r, &body) {
		return
	}
	if body.OlderThanDays == nil || *body.OlderThanDays < 0 {
		writeError(w, http.StatusBadRequest, "olderThanDays is required, 0 or more")
		return
	}
	cutoff := time.Now().Add(-time.Duration(*body.OlderThanDays) * 24 * time.Hour)
	n, freed, err := s.Node.ClearVault(body.Library, cutoff)
	if err != nil {
		writeEngineError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, Cleared{Removed: n, Bytes: freed})
}

// Vault is the vault's limits, and what it held at its last tidy.
func (c *Client) Vault() (engine.VaultState, error) {
	var out engine.VaultState
	err := c.do(http.MethodGet, "/v1/vault", nil, &out)
	return out, err
}

// SetVaultSettings sets the vault's limits; 0 is no limit.
func (c *Client) SetVaultSettings(set config.VaultSettings) (engine.VaultState, error) {
	var out engine.VaultState
	err := c.do(http.MethodPost, "/v1/vault/settings", set, &out)
	return out, err
}

// ReleaseVault lets the limits apply to the copies mass deletes left in a
// library, or in every library if id is empty.
func (c *Client) ReleaseVault(id string) (int, error) {
	var out Released
	err := c.do(http.MethodPost, "/v1/vault/release", vaultLibraryBody{Library: id}, &out)
	return out.Released, err
}

// ClearVault removes the copies older than days in a library, or in every
// library if id is empty, last copies included and held copies not.
func (c *Client) ClearVault(id string, days int) (Cleared, error) {
	var out Cleared
	err := c.do(http.MethodPost, "/v1/vault/clear", clearBody{Library: id, OlderThanDays: &days}, &out)
	return out, err
}
