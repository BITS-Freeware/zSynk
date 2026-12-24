package vault

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/crypto/argon2"
)

// legacyKeycheck writes keycheck.json as Synk did before it recorded the
// Argon2id thread count: derived with threads threads, which was the
// writing machine's core count up to 4.
func legacyKeycheck(t *testing.T, root, passphrase string, threads uint8) {
	t.Helper()
	salt := make([]byte, saltBytes)
	key := argon2.IDKey([]byte(passphrase), salt, 3, 64*1024, threads, keyBytes)
	sealed, err := sealBytes(key, []byte(keycheckPayload))
	must(t, err)
	b, err := json.Marshal(map[string]any{
		"magic": keycheckMagic, "salt": hex.EncodeToString(salt), "time": 3, "memoryKiB": 64 * 1024,
		"check": base64.StdEncoding.EncodeToString(sealed),
	})
	must(t, err)
	must(t, os.WriteFile(filepath.Join(root, keycheckName), b, 0o600))
}

// The key doesn't depend on the machine: a data folder encrypted on a Mac
// with more cores than this one, or fewer, opens here with its passphrase
// (the 2026-12-17 audit's E7). The keycheck then records the thread count.
func TestAKeycheckFromAnotherMachineOpens(t *testing.T) {
	threads := uint8(4)
	if min(runtime.NumCPU(), 4) == 4 {
		threads = 1
	}
	root := t.TempDir()
	legacyKeycheck(t, root, "correct horse", threads)
	key, err := KeyForPassphrase(root, "correct horse")
	if err != nil {
		t.Fatalf("a keycheck written with %d threads didn't open here: %v", threads, err)
	}
	raw, err := os.ReadFile(filepath.Join(root, keycheckName))
	must(t, err)
	var info keycheckInfo
	must(t, json.Unmarshal(raw, &info))
	if info.Threads != threads {
		t.Fatalf("the keycheck records %d threads, want %d", info.Threads, threads)
	}
	again, err := KeyForPassphrase(root, "correct horse")
	if err != nil || string(again) != string(key) {
		t.Fatalf("the rewritten keycheck gave another key: %v", err)
	}
	if _, err := KeyForPassphrase(root, "wrong horse"); err == nil {
		t.Fatal("a wrong passphrase opened the keycheck")
	}
}

// A new keycheck records every Argon2id parameter, and opening reads them
// back rather than assuming this build's.
func TestKeycheckRecordsItsParameters(t *testing.T) {
	root := t.TempDir()
	must(t, writeKeycheck(root, "correct horse"))
	raw, err := os.ReadFile(filepath.Join(root, keycheckName))
	must(t, err)
	var info keycheckInfo
	must(t, json.Unmarshal(raw, &info))
	if info.Time != argonTime || info.Memory != argonMemory || info.Threads != argonThreads {
		t.Fatalf("keycheck records %+v", info)
	}

	// One written with other parameters opens with those.
	salt := make([]byte, saltBytes)
	key := argon2.IDKey([]byte("correct horse"), salt, 1, 8*1024, 2, keyBytes)
	sealed, err := sealBytes(key, []byte(keycheckPayload))
	must(t, err)
	info = keycheckInfo{Magic: keycheckMagic, Salt: hex.EncodeToString(salt), Time: 1, Memory: 8 * 1024, Threads: 2,
		Check: base64.StdEncoding.EncodeToString(sealed)}
	b, err := json.Marshal(info)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(root, keycheckName), b, 0o600))
	got, err := KeyForPassphrase(root, "correct horse")
	if err != nil || string(got) != string(key) {
		t.Fatalf("a keycheck with its own parameters: %v", err)
	}

	// Parameters out of bounds are refused before any work is done.
	info.Memory = 1 << 30
	b, err = json.Marshal(info)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(root, keycheckName), b, 0o600))
	if _, err := KeyForPassphrase(root, "correct horse"); err == nil {
		t.Fatal("a keycheck asking for 1 TiB of memory was used")
	}
}

// Spaces at either end of a passphrase don't count, wherever it's typed:
// the vault, not each caller, trims them, so a passphrase set one way
// opens the vault from every other (the audit's S6).
func TestPassphrasesIgnoreSpacesAtTheEnds(t *testing.T) {
	v, err := Open(t.TempDir(), nil)
	must(t, err)
	must(t, v.EnableEncryption("  correct horse \n"))
	for _, p := range []string{"correct horse", " correct horse", "correct horse\t"} {
		if _, err := KeyForPassphrase(v.Root, p); err != nil {
			t.Fatalf("%q: %v", p, err)
		}
	}
	if _, err := KeyForPassphrase(v.Root, "correct  horse"); !errors.Is(err, ErrVaultLocked) {
		t.Fatalf("a passphrase that differs inside opened the vault: %v", err)
	}
	must(t, v.DisableEncryption("correct horse "))
}
