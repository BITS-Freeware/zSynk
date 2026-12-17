package api

import (
	"net/http"
	"path/filepath"
	"slices"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/engine"
)

// A library added through the API syncs with no device until the user
// picks some, and POST /v1/libraries/{id}/devices picks them.
func TestLibraryDevicesArePicked(t *testing.T) {
	s, phone := newServer(t, "Mac"), openNode(t, "iPhone")
	must(t, engine.Pair(s.Node, phone))
	var lib config.Library
	decodeBody(t, call(t, s, http.MethodPost, "/v1/libraries",
		jsonBody(t, config.Library{Preset: "custom", ID: "notes", Path: filepath.Join(t.TempDir(), "notes")}), http.StatusOK), &lib)
	if lib.ShareAll || len(lib.ShareWith) != 0 {
		t.Fatalf("a new library: every device %v, list %q; want none", lib.ShareAll, lib.ShareWith)
	}

	path := "/v1/libraries/notes/devices"
	decodeBody(t, call(t, s, http.MethodPost, path, jsonBody(t, devicesBody{ShareWith: []string{phone.Device.DeviceID}}), http.StatusOK), &lib)
	if !slices.Equal(lib.ShareWith, []string{phone.Device.DeviceID}) {
		t.Fatalf("picked the iPhone: list %q", lib.ShareWith)
	}
	var none config.Library
	decodeBody(t, call(t, s, http.MethodPost, path, `{}`, http.StatusOK), &none)
	if none.ShareAll || len(none.ShareWith) != 0 {
		t.Fatalf("picked none: every device %v, list %q", none.ShareAll, none.ShareWith)
	}
	call(t, s, http.MethodPost, path, jsonBody(t, devicesBody{ShareWith: []string{"ABCD-EFGH-JKMN-PQRS"}}), http.StatusBadRequest)
	call(t, s, http.MethodPost, "/v1/libraries/other/devices", `{}`, http.StatusNotFound)

	c := connectTo(t, s.Node)
	lib, err := c.ShareLibrary("notes", false, []string{phone.Device.DeviceID})
	must(t, err)
	if !slices.Equal(lib.ShareWith, []string{phone.Device.DeviceID}) {
		t.Fatalf("picked the iPhone through the client: list %q", lib.ShareWith)
	}
}
