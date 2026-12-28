package git

import (
	"os"
	"path/filepath"
	"testing"
)

// What is made aside gets its place only if nothing is there, also no empty folder.
func TestAPlaceIsForOne(t *testing.T) {
	top := t.TempDir()
	put(t, top, map[string]string{"from/is.txt": "x", "file": "mine", "full/is.txt": "mine"})
	os.Mkdir(filepath.Join(top, "empty"), 0o755)
	from := filepath.Join(top, "from")
	for _, to := range []string{"file", "full", "empty"} {
		if err := Move(from, filepath.Join(top, to)); err != ErrTaken {
			t.Errorf("%s: %v", to, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(top, "full", "is.txt")); string(b) != "mine" {
		t.Errorf("it wrote over what was there: %q", b)
	}
	if err := Move(filepath.Join(top, "none"), filepath.Join(top, "to")); err == nil || err == ErrTaken {
		t.Errorf("what is not there: %v", err)
	}
	if err := Move(from, filepath.Join(top, "to")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(top, "to", "is.txt")); err != nil {
		t.Error(err)
	}
}
