package engine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/config"
)

// Pausing a library stops it syncing, and resuming starts it again.
func TestPauseStopsSyncingUntilResume(t *testing.T) {
	a, b := openNode(t, "A"), openNode(t, "B")
	must(t, Pair(a, b))
	dirA := library(t, a, "notes")
	dirB := library(t, b, "notes")
	writeFile(t, dirA, "a.md", "hello")
	must(t, SyncOnce(a, b, "notes"))
	wantFile(t, dirB, "a.md", "hello")

	// A paused library refuses a peer's session.
	must(t, b.PauseLibrary("notes"))
	if err := a.SyncWith(listen(t, b), "notes"); err == nil {
		t.Fatal("a sync with a paused library succeeded")
	}
	writeFile(t, dirA, "a.md", "changed while paused")
	if err := a.SyncWith(listen(t, b), "notes"); err == nil {
		t.Fatal("a paused library synced")
	}
	wantFile(t, dirB, "a.md", "hello")
	for _, l := range b.Status().Libraries {
		if l.ID == "notes" && !l.Paused {
			t.Fatal("status doesn't show the library as paused")
		}
	}

	// Resuming syncs everything that waited.
	must(t, b.ResumeLibrary("notes"))
	must(t, a.SyncWith(listen(t, b), "notes"))
	wantFile(t, dirB, "a.md", "changed while paused")
}

// Pausing a library that doesn't exist is an error, and pausing or
// resuming twice is not.
func TestPauseUnknownLibrary(t *testing.T) {
	n := openNode(t, "A")
	if err := n.PauseLibrary("nope"); err == nil {
		t.Fatal("paused a library that doesn't exist")
	}
	if err := n.ResumeLibrary("nope"); err == nil {
		t.Fatal("resumed a library that doesn't exist")
	}
	library(t, n, "notes")
	must(t, n.PauseLibrary("notes"))
	must(t, n.PauseLibrary("notes"))
	must(t, n.ResumeLibrary("notes"))
	must(t, n.ResumeLibrary("notes"))
}

// Removing a library stops syncing it and keeps everything: the files,
// their .synk marker, the versions in the vault, and the index, so
// enabling it again picks up where it left off.
func TestRemoveLibraryKeepsEverything(t *testing.T) {
	a, b := openNode(t, "A"), openNode(t, "B")
	must(t, Pair(a, b))
	dirA := library(t, a, "notes")
	dirB := library(t, b, "notes")
	writeFile(t, dirA, "a.md", "hello")
	writeFile(t, dirA, "sub/b.md", "nested")
	must(t, SyncOnce(a, b, "notes"))

	// A replaced version leaves a copy in B's vault.
	writeFile(t, dirA, "a.md", "goodbye")
	must(t, SyncOnce(a, b, "notes"))
	vs, err := b.Versions("notes", "a.md")
	must(t, err)
	if len(vs) == 0 {
		t.Fatal("the vault kept no version of the replaced file")
	}

	must(t, b.RemoveLibrary("notes"))
	for _, l := range b.Config.Libraries {
		if l.ID == "notes" {
			t.Fatal("the removed library is still configured")
		}
	}
	if got := b.Status(); len(got.Libraries) != 0 {
		t.Fatalf("status lists %d libraries after removing the only one", len(got.Libraries))
	}
	for _, p := range []string{filepath.Join(dirB, "a.md"), filepath.Join(dirB, "sub", "b.md"), filepath.Join(dirB, ".synk")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("removing the library touched %s: %v", p, err)
		}
	}
	vs2, err := b.Vault.Versions("notes", "a.md")
	must(t, err)
	if len(vs2) != len(vs) {
		t.Fatalf("removing the library changed the versions it keeps: %d to %d", len(vs), len(vs2))
	}
	if _, err := os.Stat(b.indexPath("notes")); err != nil {
		t.Fatal("the index a re-enabled library would resume from is gone")
	}

	// The peer can't sync it here any more, either way.
	if err := a.SyncWith(listen(t, b), "notes"); err == nil {
		t.Fatal("a sync with a removed library succeeded")
	}

	// Enabling the same folder again resumes where the index left off.
	must(t, b.EnableLibrary(config.Library{ID: "notes", Preset: "custom", Path: dirB}))
	if _, err := b.ScanLibrary("notes"); err != nil {
		t.Fatal(err)
	}
	if got := b.Status().Libraries[0].Files; got != 2 {
		t.Fatalf("the re-enabled library sees %d files; want the 2 it had", got)
	}
}

// Unpairing removes the device and everything that trusted it: the
// libraries stop sharing with it, and its connections are refused.
func TestUnpairStopsEverySyncWithThatDevice(t *testing.T) {
	a, b := openNode(t, "A"), openNode(t, "B")
	must(t, Pair(a, b))
	dirA := library(t, a, "notes")
	dirB := library(t, b, "notes")
	writeFile(t, dirA, "a.md", "hello")
	must(t, SyncOnce(a, b, "notes"))

	// An explicit share list must lose the unpaired device too.
	must(t, a.EnableLibrary(config.Library{ID: "notes", Preset: "custom", Path: dirA, ShareWith: []string{b.Device.DeviceID}}))

	must(t, a.Unpair(b.Device.DeviceID))
	if _, ok := a.Peer(b.Device.DeviceID); ok {
		t.Fatal("the unpaired device is still configured")
	}
	for _, l := range a.Config.Libraries {
		for _, id := range l.ShareWith {
			if id == b.Device.DeviceID {
				t.Fatal("a library still shares with the unpaired device")
			}
		}
	}
	if err := a.SyncWith(listen(t, b), "notes"); err == nil {
		t.Fatal("a sync with an unpaired device succeeded")
	}
	// And the other direction: the device we unpaired can't sync here.
	if err := b.SyncWith(listen(t, a), "notes"); err == nil {
		t.Fatal("the unpaired device synced with us")
	}
	if _, err := os.Stat(filepath.Join(dirB, "a.md")); err != nil {
		t.Fatal("unpairing touched the files that had synced")
	}
	if _, err := os.Stat(filepath.Join(dirA, "a.md")); err != nil {
		t.Fatal("unpairing touched this device's own files")
	}
}

// Unpairing a device that isn't paired is an error.
func TestUnpairUnknownDevice(t *testing.T) {
	n := openNode(t, "A")
	if err := n.Unpair("QQKX-AHEH-BZYC-WDA9"); err == nil {
		t.Fatal("unpaired a device that was never paired")
	}
}

// Unpairing the last device a library is shared with leaves the library
// shared with no device, never with every paired device.
func TestUnpairingALibrarysLastDeviceSharesItWithNoOne(t *testing.T) {
	a, b, c := openNode(t, "Mac"), openNode(t, "iPhone"), openNode(t, "iPad")
	must(t, Pair(a, b))
	must(t, Pair(a, c))
	dirA := library(t, a, "private", b.Device.DeviceID)
	dirC := library(t, c, "private")
	writeFile(t, dirA, "secret.md", "for the iPhone only")
	if err := c.SyncWith(listen(t, a), "private"); err == nil {
		t.Fatal("the iPad synced a library shared with the iPhone only")
	}

	must(t, a.Unpair(b.Device.DeviceID))
	if err := c.SyncWith(listen(t, a), "private"); err == nil {
		t.Fatal("after its only device was unpaired, the iPad could sync the library")
	}
	wantGone(t, dirC, "secret.md")
	got, _ := a.Library("private")
	if got.ShareAll || len(got.ShareWith) != 0 {
		t.Fatalf("the library shares with all devices %v, or with %q; want no device", got.ShareAll, got.ShareWith)
	}
}

// A device that was unpaired from the other end says so in its status, once,
// instead of failing with the same refusal at every try, and syncs again as
// soon as the two pair again.
func TestADeviceKnowsItWasUnpaired(t *testing.T) {
	a, b := openNode(t, "Studio Mac"), openNode(t, "Laptop")
	addrA := listen(t, a)
	joinOffer(t, b, addrA, offer(t, a), a.Fingerprint())
	dirA, dirB := library(t, a, "notes"), library(t, b, "notes")
	writeFile(t, dirA, "a.md", "a")
	must(t, b.SyncWith(addrA, "notes"))
	status := func() DeviceSync {
		t.Helper()
		d := b.Status().Libraries[0].Devices
		if len(d) != 1 {
			t.Fatalf("devices %+v", d)
		}
		return d[0]
	}
	if status().Unpaired {
		t.Fatal("unpaired before anyone unpaired it")
	}

	events, cancel := b.Subscribe()
	defer cancel()
	must(t, a.Unpair(b.Device.DeviceID))
	for range 3 {
		if err := b.SyncWith(addrA, "notes"); !errors.Is(err, ErrUnpairedThere) {
			t.Fatalf("err = %v", err)
		}
	}
	if d := status(); !d.Unpaired || d.Error != ErrUnpairedThere.Error() {
		t.Fatalf("status %+v", d)
	}
	// The other device being away later doesn't make it any less unpaired.
	b.recordSync(a.Device.DeviceID, "notes", 0, errors.New("no route to host"))
	if d := status(); !d.Unpaired || d.Failures != 4 {
		t.Fatalf("status %+v", d)
	}
	if e := waitFor(t, events); e.Kind != "sync" || e.Level != "warning" || e.Library != "notes" {
		t.Fatalf("published %+v", e)
	}
	select {
	case e := <-events:
		t.Fatalf("told the user again: %+v", e)
	case <-time.After(50 * time.Millisecond):
	}

	joinOffer(t, b, addrA, offer(t, a), a.Fingerprint())
	if d := status(); d.Unpaired || d.Failures != 0 {
		t.Fatalf("status once paired again %+v", d)
	}
	locked(b, func() {
		if !b.dueLocked(a.Device.DeviceID, "notes") {
			t.Fatal("waits to sync with a device it just paired with")
		}
	})
	writeFile(t, dirA, "b.md", "b")
	must(t, b.SyncWith(addrA, "notes"))
	wantFile(t, dirB, "b.md", "b")
}
