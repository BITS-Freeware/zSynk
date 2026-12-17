package engine

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/vault"
)

// storedBlobs lists the files in n's blob store.
func storedBlobs(t *testing.T, n *Node) []string {
	t.Helper()
	var out []string
	must(t, filepath.WalkDir(filepath.Join(n.Store.Root, "objects"), func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			out = append(out, p)
		}
		return err
	}))
	slices.Sort(out)
	return out
}

// Turning encryption off removes the key check last: if unsealing the
// blob store fails part way, the vault stays encrypted, nothing sealed is
// left without the salt that opens it, and running it again finishes
// (the 2026-12-17 audit's E8).
func TestTurningEncryptionOffKeepsTheKeyUntilEverythingIsPlain(t *testing.T) {
	n := openNode(t, "Mac")
	for _, s := range []string{"one", "two", "three", "four"} {
		_, err := n.Store.Put([]byte("content " + s))
		must(t, err)
	}
	must(t, n.EnableVaultEncryption("correct horse"))
	blobs := storedBlobs(t, n)
	if len(blobs) != 4 {
		t.Fatalf("%d blobs", len(blobs))
	}
	// The first blob the unsealing visits is damaged.
	raw, err := os.ReadFile(blobs[0])
	must(t, err)
	raw[len(raw)-1] ^= 0xff
	must(t, os.WriteFile(blobs[0], raw, 0o600))

	if err := n.DisableVaultEncryption("correct horse"); err == nil {
		t.Fatal("unsealing a damaged blob reported no error")
	}
	if !vault.IsEncrypted(filepath.Join(n.DataDir, "vault")) {
		t.Fatal("the key check was removed before the blob store was plain")
	}
	if _, err := vault.KeyForPassphrase(filepath.Join(n.DataDir, "vault"), "correct horse"); err != nil {
		t.Fatalf("the passphrase no longer opens the vault: %v", err)
	}

	// The damaged blob is set aside; running it again finishes.
	must(t, os.Remove(blobs[0]))
	must(t, n.DisableVaultEncryption("correct horse"))
	if vault.IsEncrypted(filepath.Join(n.DataDir, "vault")) {
		t.Fatal("the vault is still encrypted")
	}
	for _, p := range blobs[1:] {
		if n.Store.Has(filepath.Base(p)) {
			if _, err := n.Store.Get(filepath.Base(p)); err != nil {
				t.Fatalf("%s can't be read after encryption is off: %v", filepath.Base(p), err)
			}
		}
		if !needleIn(t, filepath.Dir(p), "content ") {
			t.Fatalf("%s is still sealed", filepath.Base(p))
		}
	}
}

// A data folder whose encryption was interrupted, after the key check was
// written but before every blob was sealed, finishes sealing the next time
// it opens with the passphrase; turning encryption on again finishes it
// too, rather than refusing because the vault reads as encrypted.
func TestAnInterruptedEncryptFinishes(t *testing.T) {
	n := openNode(t, "Mac")
	_, err := n.Store.Put([]byte("plain content"))
	must(t, err)
	// What EnableVaultEncryption does before it seals the blob store.
	must(t, n.Vault.EnableEncryption("correct horse"))
	if !needleIn(t, n.Store.Root, "plain content") {
		t.Fatal("sanity: the blob should still be plain")
	}

	t.Setenv("SYNK_VAULT_PASSPHRASE", "correct horse")
	n = reopen(t, n)
	if needleIn(t, n.Store.Root, "plain content") {
		t.Fatal("opening with the passphrase didn't finish sealing the blob store")
	}

	// The same interruption, finished by turning encryption on again.
	t.Setenv("SYNK_VAULT_PASSPHRASE", "")
	m := openNode(t, "Mac")
	_, err = m.Store.Put([]byte("more plain content"))
	must(t, err)
	must(t, m.Vault.EnableEncryption("correct horse"))
	if err := m.EnableVaultEncryption("wrong horse"); err == nil {
		t.Fatal("another passphrase finished the interrupted encryption")
	}
	must(t, m.EnableVaultEncryption("correct horse"))
	if needleIn(t, m.Store.Root, "more plain content") {
		t.Fatal("turning encryption on again didn't seal the blob store")
	}
	if err := m.EnableVaultEncryption("correct horse"); err == nil {
		t.Fatal("turning a finished encryption on again was accepted")
	}
}
