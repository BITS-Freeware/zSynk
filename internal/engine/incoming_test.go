package engine

import (
	"errors"
	"testing"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/vault"
)

// massDeleteFromA deletes notes 3 to 57 of 60 on a, confirms the deletes
// there, and syncs, so b receives 55 deletes at once.
func massDeleteFromA(t *testing.T) (a, b *Node, dirA, dirB string) {
	t.Helper()
	a, b, dirA, dirB = pairedLibrary(t)
	writeNotes(t, dirA, 0, 60)
	must(t, SyncOnce(a, b, "notes"))
	removeNotes(t, dirA, 3, 58)
	_, err := a.ScanLibrary("notes")
	must(t, err)
	_, err = a.ConfirmDeletes("notes", a.HeldDeletes("notes"))
	must(t, err)
	must(t, SyncOnce(a, b, "notes"))
	return a, b, dirA, dirB
}

// A device holds a mass delete it receives, as it holds one it finds, until
// its user confirms it; the copies the deletes leave in its vault are held
// beyond every limit until the user releases them (decision 0021).
func TestIncomingMassDeleteIsHeldUntilConfirmed(t *testing.T) {
	a, b, dirA, dirB := massDeleteFromA(t)
	for i := 3; i < 58; i++ {
		wantFile(t, dirB, note(i), body(i))
	}
	held := b.HeldDeletes("notes")
	if len(held) != 55 {
		t.Fatalf("b holds %d deletes, want 55", len(held))
	}
	if got := b.Status().Libraries[0].HeldDeletes; len(got) != 55 {
		t.Fatalf("b's status shows %d held deletes", len(got))
	}
	// Holding them doesn't send the files back to a.
	must(t, SyncOnce(a, b, "notes"))
	wantGone(t, dirA, note(3))
	if got := b.HeldDeletes("notes"); len(got) != 55 {
		t.Fatalf("after another sync b holds %d deletes", len(got))
	}

	if _, err := b.ConfirmDeletes("notes", held[1:]); !errors.Is(err, ErrHeldChanged) {
		t.Fatalf("confirming a different list: %v", err)
	}
	confirmed, err := b.ConfirmDeletes("notes", held)
	must(t, err)
	if len(confirmed) != 55 {
		t.Fatalf("confirmed %d", len(confirmed))
	}
	for i := range 60 {
		if 3 <= i && i < 58 {
			wantGone(t, dirB, note(i))
		} else {
			wantFile(t, dirB, note(i), body(i))
		}
	}
	if got := b.HeldDeletes("notes"); len(got) > 0 {
		t.Fatalf("still held: %v", got)
	}

	must(t, b.SetVaultSettings(config.VaultSettings{KeepVersions: 1, MaxAgeDays: 1, MaxBytes: 1}))
	if _, _, err := b.Vault.Prune(time.Now().Add(400 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	vs, err := b.Vault.Versions("notes", note(3))
	must(t, err)
	if len(vs) != 1 || !vs[0].Held || vs[0].Reason != vault.ReasonMassDelete {
		t.Fatalf("b's vault keeps %+v of a mass-deleted file", vs)
	}
	if u := b.VaultUsage(); u.Held != 55 || !u.Over() {
		t.Fatalf("b's vault usage %+v; want 55 held copies, over the limit", u)
	}
	released, err := b.ReleaseVault("notes")
	if err != nil || released != 55 {
		t.Fatalf("released %d, %v", released, err)
	}
	// Released, each is still its file's last copy, which no limit removes.
	vs, err = b.Vault.Versions("notes", note(3))
	must(t, err)
	if len(vs) != 1 || vs[0].Held {
		t.Fatalf("after release b's vault keeps %+v", vs)
	}

	must(t, SyncOnce(a, b, "notes"))
	if got := b.HeldDeletes("notes"); len(got) > 0 {
		t.Fatalf("held again after confirming: %v", got)
	}
}

// Restoring a held mass delete keeps the files and sends them back to the
// device that deleted them.
func TestRestoringAnIncomingMassDeleteSendsTheFilesBack(t *testing.T) {
	a, b, dirA, dirB := massDeleteFromA(t)
	restored, err := b.RestoreDeletes("notes")
	must(t, err)
	if len(restored) != 55 {
		t.Fatalf("restored %d", len(restored))
	}
	must(t, SyncOnce(a, b, "notes"))
	for i := range 60 {
		wantFile(t, dirA, note(i), body(i))
		wantFile(t, dirB, note(i), body(i))
	}
	if got := append(a.HeldDeletes("notes"), b.HeldDeletes("notes")...); len(got) > 0 {
		t.Fatalf("still held: %v", got)
	}
}

// An edit made on the holding device after the hold wins over the held
// delete when the user confirms: that file stays.
func TestConfirmingKeepsFilesEditedSinceTheHold(t *testing.T) {
	_, b, _, dirB := massDeleteFromA(t)
	writeFile(t, dirB, note(3), "edited on b")
	_, err := b.ScanLibrary("notes")
	must(t, err)
	held := b.HeldDeletes("notes")
	_, err = b.ConfirmDeletes("notes", held)
	must(t, err)
	wantFile(t, dirB, note(3), "edited on b")
	wantGone(t, dirB, note(4))
}
