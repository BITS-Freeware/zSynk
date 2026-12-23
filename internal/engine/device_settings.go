package engine

import (
	"errors"
	"strings"

	"github.com/BITS-Freeware/zSynk/internal/identity"
	"github.com/BITS-Freeware/zSynk/relay"
)

// ErrNoName is SetDeviceName's answer to an empty name.
var ErrNoName = errors.New("engine: a device name is required")

// SetDeviceName renames this device. The name is the identity file's, which
// status reports and pairing sends, and the config keeps a copy. The device
// ID and keys don't change.
func (n *Node) SetDeviceName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrNoName
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.setNameLocked(name); err != nil {
		return err
	}
	n.Log.Info("device renamed", "name", name)
	return nil
}

func (n *Node) setNameLocked(name string) error {
	d := *n.Device
	d.Name = name
	if err := identity.Save(n.DataDir, &d); err != nil {
		return err
	}
	n.Device.Name = name
	if n.Config.DeviceName == name {
		return nil
	}
	old := n.Config.DeviceName
	n.Config.DeviceName = name
	if err := n.saveConfigLocked(); err != nil {
		n.Config.DeviceName = old
		return err
	}
	return nil
}

// DeviceName is this device's name, as status reports it and pairing
// sends it.
func (n *Node) DeviceName() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.Device.Name
}

// SetRelay stores the relay URL the node dials when a direct connection
// fails; "" clears it. A URL is checked by the rules Dial uses, so a saved
// URL always parses.
func (n *Node) SetRelay(url string) error {
	url = strings.TrimSpace(url)
	if err := relay.ValidateRelayURL(url); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	old := n.Config.Relay
	n.Config.Relay = url
	if err := n.saveConfigLocked(); err != nil {
		n.Config.Relay = old
		return err
	}
	n.Log.Info("relay set", "relay", url)
	return nil
}
