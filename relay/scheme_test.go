package relay

import (
	"crypto/tls"
	"crypto/x509"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A relay URL is wss however its scheme is spelled, so the client never
// sends a wss relay's traffic in the clear (the audit's S8).
func TestDialUsesTLSForAnySpellingOfWSS(t *testing.T) {
	srv := httptest.NewTLSServer(NewServer().Handler())
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	old := clientTLS
	clientTLS = func(name string) *tls.Config { return &tls.Config{ServerName: name, RootCAs: pool} }
	defer func() { clientTLS = old }()
	addr := strings.TrimPrefix(srv.URL, "https://")
	for _, scheme := range []string{"wss", "WSS", "Wss"} {
		if err := ValidateRelayURL(scheme + "://" + addr); err != nil {
			t.Fatalf("%s: %v", scheme, err)
		}
		// Each spelling dials a room of its own. The relay frees a slot
		// only once it notices the client left, so a third dial into one
		// room could find it still full.
		c, err := Dial(scheme+"://"+addr, "", "s", "alice", "bob", "notes-"+scheme, 5*time.Second)
		if err != nil {
			t.Fatalf("%s: %v", scheme, err)
		}
		_ = c.Close()
	}
}
