//go:build !windows

package seal

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTheFileIsForThisUserAlone(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "user")
	if _, err := OpenHere(file); !errors.Is(err, ErrNoFile) {
		t.Fatalf("without a file: %v", err)
	}
	if list, _ := os.ReadDir(dir); len(list) != 0 {
		t.Fatal("a look made something")
	}
	h, err := NewHere(file)
	if err != nil {
		t.Fatal(err)
	}
	locked, _ := h.Lock([]byte(secret))
	was, _ := os.ReadFile(file)
	if st, _ := os.Stat(file); st.Mode().Perm() != 0o600 {
		t.Errorf("others get at it: %v", st.Mode())
	}
	if list, _ := os.ReadDir(dir); len(list) != 1 {
		t.Errorf("%d files", len(list))
	}

	if _, err := NewHere(file); !errors.Is(err, ErrOther) {
		t.Errorf("a new one over it: %v", err)
	}
	if now, _ := os.ReadFile(file); string(now) != string(was) {
		t.Error("the file is another one now")
	}
	for _, mode := range []os.FileMode{0o640, 0o604, 0o620, 0o602, 0o610} {
		os.Chmod(file, mode)
		if _, err := OpenHere(file); !errors.Is(err, ErrShown) {
			t.Errorf("with %v: %v", mode, err)
		}
	}
	os.Chmod(file, 0o600)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenHere(link); err == nil {
		t.Error("it follows a link")
	}
	for _, bad := range [][]byte{nil, was[:31], append(was[:32:32], 1)} {
		if err := os.WriteFile(file, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenHere(file); !errors.Is(err, ErrOther) {
			t.Errorf("with %d bytes: %v", len(bad), err)
		}
	}

	os.Remove(file)
	other, err := NewHere(file)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := other.Open(locked); !errors.Is(err, ErrOther) || got != nil {
		t.Errorf("the file of somebody else opens it: %q, %v", got, err)
	}
}
