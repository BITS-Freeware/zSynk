package engine

import (
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/transport"
)

// peerOf returns the device n has paired with as other.
func peerOf(t *testing.T, n, other *Node) config.Peer {
	t.Helper()
	for _, p := range n.Config.Peers {
		if p.DeviceID == other.Device.DeviceID {
			return p
		}
	}
	t.Fatalf("%s isn't paired with %s", n.DeviceName(), other.DeviceName())
	return config.Peer{}
}

// relayAnswer has n answer a connection through its relay room with room,
// and returns the other end, connected as from. A loopback connection
// stands in for the relay's splice.
func relayAnswer(t *testing.T, n *Node, room config.Peer, from *Node) *tls.Conn {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer ln.Close()
	go func() {
		if srv, err := ln.Accept(); err == nil {
			_ = n.handleConn(srv, &room)
		}
	}()
	cli, err := net.Dial("tcp", ln.Addr().String())
	must(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	c, err := transport.DialConn(cli, 5*time.Second, transport.Config(from.cert, func(ed25519.PublicKey) error { return nil }))
	must(t, err)
	return c
}

// A connection through the relay takes no pairing, even with the offer's
// code and token: offers are taken on direct connections (the audit's S7).
func TestARelayAnswerTakesNoPairing(t *testing.T) {
	a, laptop, stranger := openNode(t, "Mac"), openNode(t, "Laptop"), openNode(t, "Stranger")
	must(t, Pair(a, laptop))
	sess := offer(t, a)
	c := relayAnswer(t, a, peerOf(t, a, laptop), stranger)
	if err := stranger.joinOn(c, "the relay", sess.Code, sess.Token); !errors.Is(err, ErrPairingRejected) {
		t.Fatalf("pairing through the relay: %v", err)
	}
	if peers := a.Status().Peers; len(peers) != 1 {
		t.Fatalf("paired through the relay: %d peers", len(peers))
	}
	if _, ok := a.PairingOffer(); !ok {
		t.Fatal("a refused join used up the offer")
	}
}

// A connection through one device's relay room serves that device only,
// not another paired device that reaches it.
func TestARelayAnswerServesOnlyItsRoomsDevice(t *testing.T) {
	a, laptop, phone := openNode(t, "Mac"), openNode(t, "Laptop"), openNode(t, "iPhone")
	must(t, Pair(a, laptop))
	must(t, Pair(a, phone))
	library(t, a, "notes")
	library(t, phone, "notes")
	c := relayAnswer(t, a, peerOf(t, a, laptop), phone)
	if err := phone.syncOn(c, "", "notes"); err == nil {
		t.Fatal("another device synced through the laptop's relay room")
	}
}
