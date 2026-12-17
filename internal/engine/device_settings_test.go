package engine

import (
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/config"
)

// A rename that an older daemon saved only in the config is the device's
// name after the next start (finding S4).
func TestARenameOnlyTheConfigHeldIsAdopted(t *testing.T) {
	dir := t.TempDir()
	n := openNodeAt(t, dir, "Mac")
	must(t, n.Close())
	cfg, err := config.Load(dir)
	must(t, err)
	cfg.DeviceName = "Studio Mac"
	must(t, config.Save(dir, cfg))

	again := openNodeAt(t, dir, "Mac")
	if got := again.Status().Name; got != "Studio Mac" {
		t.Fatalf("the device is %q, want the name the config held", got)
	}
}

func TestSetRelayRefusesWhatDialCantUse(t *testing.T) {
	n := openNode(t, "Mac")
	if err := n.SetRelay("https://relay.example.com"); err == nil {
		t.Fatal("an https relay URL was saved")
	}
	must(t, n.SetRelay(" wss://relay.example.com "))
	if got := n.Status().Relay; got != "wss://relay.example.com" {
		t.Fatalf("relay %q", got)
	}
	if err := n.SetDeviceName("  "); err != ErrNoName {
		t.Fatalf("an empty name: %v", err)
	}
}
