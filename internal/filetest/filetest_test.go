package filetest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var errInUse = errors.New("in use")

func folder(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("text of "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A file is in use, and then gets a name that the walk has passed.
func TestAFileThatGetsItsName(t *testing.T) {
	dir := folder(t, ".new-1", "b", "lock")
	tries := 0
	walks, err := read(dir, within(time.Minute), func(path string) ([]byte, error) {
		if filepath.Base(path) == ".new-1" {
			if tries++; tries < 3 {
				return nil, errInUse
			}
			if err := os.Rename(path, filepath.Join(dir, "-a")); err != nil {
				t.Error(err)
			}
		}
		return os.ReadFile(path)
	})
	if err != nil || tries != 3 || len(walks) != 2 {
		t.Fatalf("%d tries, %q, %v", tries, walks, err)
	}
	if last := walks[1]; len(last) != 2 || last[filepath.Join(dir, "-a")] != "text of .new-1" || last[filepath.Join(dir, "b")] != "text of b" {
		t.Errorf("%q", last)
	}
}

// The patience is counted here and not measured: a busy machine can take any time for one try.
func TestWhatStaysUnreadable(t *testing.T) {
	dir := folder(t, "a", "b")
	twice := func() func() bool {
		asked := 0
		return func() bool { asked++; return asked > 2 }
	}
	for _, why := range []error{errInUse, fs.ErrNotExist} {
		tries := 0
		if _, err := read(dir, twice, func(path string) ([]byte, error) {
			if filepath.Base(path) == "a" {
				tries++
				return nil, why
			}
			return os.ReadFile(path)
		}); !errors.Is(err, why) || tries != 3 {
			t.Errorf("%v: %d tries, %v", why, tries, err)
		}
	}
	if _, err := read(filepath.Join(dir, "nothing"), within(0), os.ReadFile); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a folder that is not there: %v", err)
	}
}
