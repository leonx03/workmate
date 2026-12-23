package git

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotHasLimits(t *testing.T) {
	dir, to := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	f, err := os.Create(filepath.Join(dir, "large"))
	if err != nil {
		t.Fatal(err)
	}
	err = f.Truncate(mostBytes + 1)
	f.Close()
	if err != nil {
		t.Skip("no large file here: ", err)
	}
	none := func(string) bool { return false }
	if _, err := Snapshot(t.Context(), dir, to, none); err != errMuch {
		t.Errorf("a large folder: %v", err)
	}
	if _, err := os.Stat(to); err == nil {
		t.Error("something was made of it")
	}
	os.Remove(filepath.Join(dir, "large"))
	if _, err := Snapshot(t.Context(), dir, to, none); err != nil {
		t.Errorf("an empty folder: %v", err)
	}
}
