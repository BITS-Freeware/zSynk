package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/engine"
)

func TestSetDeviceNameEmpty(t *testing.T) {
	s := newServer(t, "Mac")
	req := request(s, http.MethodPost, "/v1/config/name", `{"name":""}`)
	req.Header.Del("Authorization")
	if w := serve(s, req); w.Code != http.StatusUnauthorized {
		t.Fatalf("no auth: %d", w.Code)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	if w := serve(s, req); w.Code != http.StatusBadRequest {
		t.Errorf("empty name: got %d, want 400; body: %s", w.Code, w.Body.String())
	}
}

func TestSetDeviceNameOK(t *testing.T) {
	s := newServer(t, "Mac")
	req := request(s, http.MethodPost, "/v1/config/name", `{"name":"Studio Mac"}`)
	w := serve(s, req)
	if w.Code != http.StatusOK {
		t.Fatalf("name: got %d; body: %s", w.Code, w.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["name"] != "Studio Mac" {
		t.Errorf("name: got %v, want Studio Mac", resp)
	}
	if s.Node.Config.DeviceName != "Studio Mac" {
		t.Errorf("config not updated: %q", s.Node.Config.DeviceName)
	}
}

// TestConfigRelay covers POST /v1/config/relay: a ws or wss URL is saved and
// reported by status, an empty URL clears it, and everything else is
// rejected without touching what was saved before.
func TestConfigRelay(t *testing.T) {
	s := newServer(t, "Mac")

	post := func(body string) int {
		return serve(s, request(s, http.MethodPost, "/v1/config/relay", body)).Code
	}
	if code := post(`{"relay":"wss://relay.example.com"}`); code != http.StatusOK {
		t.Fatalf("set relay: got %d, want 200", code)
	}
	if s.Node.Config.Relay != "wss://relay.example.com" {
		t.Errorf("config not updated: %q", s.Node.Config.Relay)
	}
	var st engine.Status
	if err := json.Unmarshal(serve(s, request(s, http.MethodGet, "/v1/status", "")).Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if st.Relay != "wss://relay.example.com" {
		t.Errorf("status relay: got %q, want wss://relay.example.com", st.Relay)
	}

	if code := post(`{"relay":""}`); code != http.StatusOK {
		t.Errorf("clear relay: got %d, want 200", code)
	}
	if s.Node.Config.Relay != "" {
		t.Errorf("relay not cleared: %q", s.Node.Config.Relay)
	}

	// Every rejection below must leave the (already cleared) config alone.
	for _, body := range []string{
		`{"relay":"ftp://relay.example.com"}`,
		`{"relay":"wss://"}`,
		`{"relay":"https://relay.example.com"}`,
		`{bad`,
	} {
		if code := post(body); code != http.StatusBadRequest {
			t.Errorf("relay %q: got %d, want 400", body, code)
		}
	}
	if s.Node.Config.Relay != "" {
		t.Errorf("rejected body changed config: %q", s.Node.Config.Relay)
	}
}

// Setting a library's ignore patterns goes through the API, replaces the
// whole list, shows in status, and an unknown library is a 404.
func TestConfigLibraryIgnore(t *testing.T) {
	s := newServer(t, "Mac")
	must(t, s.Node.EnableLibrary(config.Library{ID: "notes", Preset: "custom", Label: "n", Path: t.TempDir() + "/notes"}))

	w := serve(s, request(s, http.MethodPost, "/v1/libraries/notes/ignore", `{"ignore":["Archive/**","!Archive/keep/**"]}`))
	if w.Code != http.StatusOK {
		t.Fatalf("set ignore: %d %s", w.Code, w.Body.String())
	}
	lib, ok := s.Node.Library("notes")
	if !ok || len(lib.Ignore) != 2 || lib.Ignore[0] != "Archive/**" {
		t.Fatalf("patterns not saved: %+v (%v)", lib.Ignore, ok)
	}
	var st engine.Status
	if err := json.Unmarshal(serve(s, request(s, http.MethodGet, "/v1/status", "")).Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if len(st.Libraries) != 1 || len(st.Libraries[0].Ignore) != 2 {
		t.Fatalf("status libraries: %+v", st.Libraries)
	}

	// An empty list clears. A missing or null list is the same thing:
	// the whole list is always replaced.
	if w := serve(s, request(s, http.MethodPost, "/v1/libraries/notes/ignore", `{"ignore":[]}`)); w.Code != http.StatusOK {
		t.Fatalf("clear ignore: %d %s", w.Code, w.Body.String())
	}

	w = serve(s, request(s, http.MethodPost, "/v1/libraries/other/ignore", `{"ignore":["x"]}`))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown library: %d %s, want 404", w.Code, w.Body.String())
	}
	if w := serve(s, request(s, http.MethodPost, "/v1/libraries/notes/ignore", `{bad`)); w.Code != http.StatusBadRequest {
		t.Fatalf("bad body: %d %s, want 400", w.Code, w.Body.String())
	}
}

func TestGetLogin(t *testing.T) {
	s := newServer(t, "Mac")
	req := request(s, http.MethodGet, "/v1/login", "")
	w := serve(s, req)
	if w.Code != http.StatusOK {
		t.Fatalf("getLogin: got %d; body: %s", w.Code, w.Body.String())
	}
	var resp map[string]bool
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := resp["enabled"]; !ok {
		t.Errorf("missing 'enabled' key in %v", resp)
	}
}

func TestEnableLogin(t *testing.T) {
	s := newServer(t, "Mac")
	req := request(s, http.MethodPost, "/v1/login", `{}`)
	w := serve(s, req)
	if w.Code != http.StatusOK {
		t.Fatalf("enableLogin: got %d; body: %s", w.Code, w.Body.String())
	}
	var resp map[string]bool
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp["enabled"] {
		t.Error("expected enabled=true")
	}
}

func TestDisableLogin(t *testing.T) {
	s := newServer(t, "Mac")
	req := request(s, http.MethodDelete, "/v1/login", "")
	w := serve(s, req)
	if w.Code != http.StatusOK {
		t.Fatalf("disableLogin: got %d; body: %s", w.Code, w.Body.String())
	}
	var resp map[string]bool
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["enabled"] {
		t.Error("expected enabled=false")
	}
}

// A body on DELETE /v1/login is read like any other: an empty object is
// fine, and a field the endpoint doesn't take is an error (the audit's S5).
func TestDisableLoginReadsItsBody(t *testing.T) {
	s := newServer(t, "Mac")
	if w := serve(s, request(s, http.MethodDelete, "/v1/login", `{}`)); w.Code != http.StatusOK {
		t.Fatalf("empty object: %d %s, want 200", w.Code, w.Body.String())
	}
	if w := serve(s, request(s, http.MethodDelete, "/v1/login", `{"enabled":true}`)); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d %s, want 400", w.Code, w.Body.String())
	}
}

func TestLoginEndpointsNeedToken(t *testing.T) {
	s := newServer(t, "Mac")

	// GET /v1/login without auth → 401
	req := httptest.NewRequest(http.MethodGet, base+"/v1/login", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	w := serve(s, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("getLogin no auth: got %d, want 401", w.Code)
	}

	// POST /v1/login without auth → 401
	req = httptest.NewRequest(http.MethodPost, base+"/v1/login", strings.NewReader(`{}`))
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Set("Content-Type", "application/json")
	w = serve(s, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("enableLogin no auth: got %d, want 401", w.Code)
	}

	// DELETE /v1/login without auth → 401
	req = httptest.NewRequest(http.MethodDelete, base+"/v1/login", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	w = serve(s, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("disableLogin no auth: got %d, want 401", w.Code)
	}
}

func TestNameEndpointNeedsToken(t *testing.T) {
	s := newServer(t, "Mac")
	req := httptest.NewRequest(http.MethodPost, base+"/v1/config/name", strings.NewReader(`{}`))
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Set("Content-Type", "application/json")
	w := serve(s, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("setName no auth: got %d, want 401", w.Code)
	}
}

func TestGetLoginBody(t *testing.T) {
	s := newServer(t, "Mac")
	req := request(s, http.MethodGet, "/v1/login", "")
	w := serve(s, req)
	body := w.Body.Bytes()
	if !strings.Contains(string(body), `"enabled"`) {
		t.Errorf("getLogin body missing 'enabled' key: %s", body)
	}
}
