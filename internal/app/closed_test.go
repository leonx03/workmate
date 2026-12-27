package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestClosedPlacesByTheirRealPath: a place with sign-ins can be a link to
// somewhere else, and what is not there is not named.
func TestClosedPlacesByTheirRealPath(t *testing.T) {
	a, home := newApp(t)
	keys, aws := folder(t, home, "elsewhere", "keys"), folder(t, home, ".aws")
	if err := os.Symlink(keys, filepath.Join(home, ".ssh")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(filepath.Join(home, "nothing"), filepath.Join(home, ".kube")); err != nil {
		t.Fatal(err)
	}
	own, err := filepath.EvalSymlinks(a.opt.Dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{own, keys, aws}
	if got := a.closed(); !slices.Equal(got, want) {
		t.Errorf("closed: %q, not %q", got, want)
	}
}
