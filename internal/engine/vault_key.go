package engine

import (
	"path/filepath"
	"strings"

	"github.com/BITS-Freeware/zSynk/internal/vault"
)

// openVault opens the node's vault. A vault that has been encrypted needs
// its key: the caller supplies the passphrase and the vault's keycheck
// proves it, before anything is read. An encrypted vault with no
// passphrase fails loudly rather than serving nothing quietly, and so
// does a passphrase given for a vault that isn't encrypted: a missing
// keycheck must not quietly turn encryption off.
func openVault(dataDir, passphrase string) (*vault.Vault, []byte, error) {
	root := filepath.Join(dataDir, "vault")
	var key []byte
	if pass := strings.TrimSpace(passphrase); pass != "" {
		k, err := vault.KeyForPassphrase(root, pass)
		if err != nil {
			return nil, nil, err
		}
		key = k
	}
	v, err := vault.Open(root, key)
	if err != nil {
		return nil, nil, err
	}
	return v, key, nil
}
