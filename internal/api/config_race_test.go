package api

import (
	"net/http"
	"sync"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/engine"
)

// Finding S4: a name set through the API must be the one status and
// pairing report, and must outlast a restart.
func TestADeviceNameSetThroughTheAPIIsTheDevicesName(t *testing.T) {
	dir := t.TempDir()
	n, err := engine.Open(dir, "Mac")
	must(t, err)
	s, err := New(n)
	must(t, err)
	call(t, s, http.MethodPost, "/v1/config/name", `{"name":"Studio Mac"}`, http.StatusOK)
	var st engine.Status
	decodeBody(t, call(t, s, http.MethodGet, "/v1/status", "", http.StatusOK), &st)
	if st.Name != "Studio Mac" {
		t.Fatalf("status names the device %q after renaming it Studio Mac", st.Name)
	}
	must(t, n.Close())

	again := openNodeAt(t, dir, "Mac")
	if got := again.Status().Name; got != "Studio Mac" {
		t.Fatalf("after a restart the device is %q, want Studio Mac", got)
	}
}

// Finding S4: the name and relay handlers changed the config without the
// node's lock, racing everything that reads it. Run with -race.
func TestConfigChangesDontRaceStatus(t *testing.T) {
	s := newServer(t, "Mac")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			serve(s, request(s, http.MethodPost, "/v1/config/relay", `{"relay":"wss://relay.example.com"}`))
		}()
		go func() {
			defer wg.Done()
			serve(s, request(s, http.MethodPost, "/v1/config/name", `{"name":"Studio Mac"}`))
		}()
		go func() {
			defer wg.Done()
			serve(s, request(s, http.MethodGet, "/v1/status", ""))
		}()
	}
	wg.Wait()
	st := s.Node.Status()
	if st.Relay != "wss://relay.example.com" || st.Name != "Studio Mac" {
		t.Fatalf("status after the changes: relay %q, name %q", st.Relay, st.Name)
	}
}
