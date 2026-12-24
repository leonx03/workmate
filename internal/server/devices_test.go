package server

import (
	"path/filepath"
	"slices"
	"testing"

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
	if got, _ := again.places(x.ID); !slices.Equal(got, []string{"/x"}) {
		t.Errorf("after a restart: %q", got)
	}
}
