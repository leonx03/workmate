package server

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// What could not be saved is tried again, and does not count as known.
func TestFoldersThatCouldNotBeSaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	d, err := openDevices(path)
	if err != nil {
		t.Fatal(err)
	}
	x, _ := d.meet(wire.Peer{ID: "pc"}, "pc", "key")
	if err := d.approve(x.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.linked(x.ID, []string{"/x", "/y"}); err != nil {
		t.Fatal(err)
	}
	d.path = filepath.Join(t.TempDir(), "nothing", "devices.json")
	if d.linked(x.ID, []string{"/x"}) == nil {
		t.Fatal("saved in a folder that is not there")
	}
	d.path = path
	if err := d.linked(x.ID, []string{"/x"}); err != nil {
		t.Fatal(err)
	}
	again, err := openDevices(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, _ := again.places(x.ID); !slices.Equal(got, []string{"/x"}) {
		t.Errorf("after a restart: %q", got)
	}
}

// A server from before reads the file with the time in it, and this one reads
// the file of such a server.
func TestTheFileOfDevicesAndAnOlderServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	old := `[{"id": "one", "peer": "pc", "key": "k", "name": "pc", "owner": "me", "computer": true, "added": "2026-01-02T03:04:05Z", "linked": ["/x"], "seat": {"kind": "claude", "name": "a"}}]`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := openDevices(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.seen("one"); !got.IsZero() {
		t.Errorf("a time from nowhere: %v", got)
	}
	at := time.UnixMilli(1766600400123)
	if err := d.setSeen("one", at); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// What the version before this one knows of a device.
	var list []struct {
		ID, Peer, Key, Name, Owner string
		Computer                   bool
		Addrs                      []string
		Added                      time.Time
		Linked, Missing            []string
		Seat                       wire.Seat
	}
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	if x := list[0]; len(list) != 1 || x.ID != "one" || x.Key != "k" || !x.Computer || !slices.Equal(x.Linked, []string{"/x"}) || x.Seat.Name != "a" {
		t.Errorf("an older server reads %+v", list)
	}
	again, err := openDevices(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.seen("one"); !got.Equal(at) {
		t.Errorf("after a restart: %v", got)
	}
	// Back again, there is nothing about it in the file.
	if err := again.setSeen("one", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || bytes.Contains(b, []byte(`"seen"`)) {
		t.Errorf("the time is still there: %s", b)
	}
}

func TestLinkedIsOnlyWhoWasApproved(t *testing.T) {
	n := newNet(t)
	n.join("phone", "")
	n.do("stranger", "", "GET", "/api/me", nil)
	for peer, want := range map[string]bool{"phone": true, "stranger": false, "new": false} {
		r := httptest.NewRequest("GET", "/api/me", nil)
		r.Header.Set("X-Peer", peer)
		if got := n.srv.Linked(r); got != want {
			t.Errorf("%s: linked %v", peer, got)
		}
	}
}
