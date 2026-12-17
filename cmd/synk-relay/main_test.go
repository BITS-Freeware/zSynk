package main

import (
	"io"
	"testing"
	"time"

	"github.com/BITS-Freeware/zSynk/relay"
)

func TestParseSetsTheRelaysLimits(t *testing.T) {
	opts, err := parse([]string{"-addr", "127.0.0.1:7431", "-max-rooms", "3", "-idle", "2m"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if opts.addr != "127.0.0.1:7431" || opts.server.MaxRooms != 3 || opts.server.Idle != 2*time.Minute || opts.cert != "" {
		t.Fatalf("got %+v", opts)
	}
	def, err := parse(nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if def.addr != ":7430" || def.server.MaxRooms != relay.DefaultMaxRooms || def.server.Idle != relay.DefaultIdle {
		t.Fatalf("defaults: %+v", def)
	}
}

// A certificate without its key used to start a relay without TLS, with
// nothing to say so.
func TestParseRefusesHalfATLSSetup(t *testing.T) {
	for _, args := range [][]string{
		{"-cert", "cert.pem"},
		{"-key", "key.pem"},
		{"-max-rooms", "0"},
		{"-idle", "0s"},
		{"extra"},
	} {
		if _, err := parse(args, io.Discard); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
	opts, err := parse([]string{"-cert", "cert.pem", "-key", "key.pem"}, io.Discard)
	if err != nil || opts.cert != "cert.pem" || opts.key != "key.pem" {
		t.Fatalf("both: %+v, %v", opts, err)
	}
}
