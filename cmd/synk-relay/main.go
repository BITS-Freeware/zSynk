// synk-relay is a self-hostable WebSocket relay for Synk.
//
// Usage:
//
//	synk-relay -addr :7430
//	synk-relay -addr :7430 -cert cert.pem -key key.pem
//	synk-relay -addr :7430 -max-rooms 256 -idle 10m
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/BITS-Freeware/zSynk/relay"
)

func main() {
	addr := flag.String("addr", ":7430", "listen address")
	certFile := flag.String("cert", "", "TLS certificate file (optional)")
	keyFile := flag.String("key", "", "TLS key file (optional)")
	maxRooms := flag.Int("max-rooms", relay.DefaultMaxRooms, "rooms held at once; a new room past this is refused")
	idle := flag.Duration("idle", relay.DefaultIdle, "how long a room may carry nothing before it closes")
	flag.Parse()

	srv := relay.NewServer()
	srv.MaxRooms = *maxRooms
	srv.Idle = *idle

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)

	var err error
	go func() {
		<-sig
		log.Println("relay: shutting down")
		os.Exit(0)
	}()

	if *certFile != "" && *keyFile != "" {
		err = srv.ListenAndServeTLS(*addr, *certFile, *keyFile)
	} else {
		err = srv.ListenAndServe(*addr)
	}

	if err != nil {
		log.Fatalf("relay: %v", err)
	}
}
