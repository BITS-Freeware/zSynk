// synk-relay is a self-hostable WebSocket relay for zSynk.
//
// Usage:
//
//	synk-relay -addr :7430
//	synk-relay -addr :7430 -cert cert.pem -key key.pem
//	synk-relay -addr :7430 -max-rooms 256 -idle 10m
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/BITS-Freeware/zSynk/relay"
)

// options is what the command line asks for.
type options struct {
	addr, cert, key string
	server          *relay.Server
}

// parse reads the command line. A certificate without its key, or a key
// without its certificate, is an error rather than a relay that quietly
// serves without TLS.
func parse(args []string, out io.Writer) (options, error) {
	fs := flag.NewFlagSet("synk-relay", flag.ContinueOnError)
	fs.SetOutput(out)
	addr := fs.String("addr", ":7430", "listen address")
	certFile := fs.String("cert", "", "TLS certificate file (optional; needs -key)")
	keyFile := fs.String("key", "", "TLS key file (optional; needs -cert)")
	maxRooms := fs.Int("max-rooms", relay.DefaultMaxRooms, "rooms held at once; a new room past this is refused")
	idle := fs.Duration("idle", relay.DefaultIdle, "how long a room may carry nothing before it closes")
	if err := fs.Parse(args); err != nil {
		return options{}, err
	}
	if fs.NArg() > 0 {
		return options{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if (*certFile == "") != (*keyFile == "") {
		return options{}, errors.New("-cert and -key go together: give both to serve TLS, or neither")
	}
	if *maxRooms <= 0 {
		return options{}, fmt.Errorf("-max-rooms must be at least 1, not %d", *maxRooms)
	}
	if *idle <= 0 {
		return options{}, fmt.Errorf("-idle must be longer than 0, not %s", *idle)
	}
	srv := relay.NewServer()
	srv.MaxRooms = *maxRooms
	srv.Idle = *idle
	return options{addr: *addr, cert: *certFile, key: *keyFile, server: srv}, nil
}

func main() {
	opts, err := parse(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		log.Fatalf("relay: %v", err)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		log.Println("relay: shutting down")
		os.Exit(0)
	}()

	if opts.cert != "" {
		err = opts.server.ListenAndServeTLS(opts.addr, opts.cert, opts.key)
	} else {
		err = opts.server.ListenAndServe(opts.addr)
	}
	if err != nil {
		log.Fatalf("relay: %v", err)
	}
}
