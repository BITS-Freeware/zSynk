package mobile

import (
	"net"
	"net/netip"
	"os"
	"testing"
)

// TestMain serves peers on loopback when this machine has no private
// address, the only kind a pairing link carries, so the pairing tests run
// anywhere; where it has one, they run as they would on a phone.
func TestMain(m *testing.M) {
	if !hasPrivateAddress() {
		peerAddr = "127.0.0.1:0"
	}
	os.Exit(m.Run())
}

func hasPrivateAddress() bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(ipn.IP); ok && ip.Unmap().IsPrivate() {
				return true
			}
		}
	}
	return false
}
