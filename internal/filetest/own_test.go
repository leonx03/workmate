package filetest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAFolderThatStaysIsNoticed(t *testing.T) {
	was := os.TempDir()
	for what, c := range map[string]struct {
		leaves     string
		code, want int
	}{
		"nothing stays":             {"", 0, 0},
		"a test failed":             {"", 2, 2},
		"a folder of a test stays":  {"TestX123/001/.local/bin", 0, 1},
		"and that test failed too":  {"TestX123/001", 2, 2},
		"a program keeps its cache": {"claude/probe", 0, 0},
	} {
		t.Run(what, func(t *testing.T) {
			var dir string
			code := Own(func() int {
				if dir = os.TempDir(); dir == was {
					t.Error("it has no folder of its own")
				}
				if c.leaves != "" {
					if err := os.MkdirAll(filepath.Join(dir, c.leaves), 0o700); err != nil {
						t.Error(err)
					}
				}
				return c.code
			})
			if code != c.want {
				t.Errorf("exit code %d, want %d", code, c.want)
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Errorf("the folder is still there: %v", err)
			}
			if os.TempDir() != was {
				t.Error("the folder for temporary files is not what it was")
			}
		})
	}
}

func TestAFolderThatCannotGoIsNoticed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "x")
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	// Windows refuses this for an open file, and Unix in a folder that may not change.
	f, err := os.Create(filepath.Join(sub, "held"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	os.Chmod(sub, 0o500)
	defer os.Chmod(sub, 0o700)
	if os.Remove(f.Name()) == nil {
		t.Skip("this user may remove it anyway")
	}
	if got := left(dir, 100*time.Millisecond); len(got) != 1 || !strings.Contains(got[0], "cannot go") {
		t.Errorf("%q", got)
	}
}
