//go:build !windows

package seal

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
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

// withoutLinks puts a disk in place that gives no file a second name.
func withoutLinks(t *testing.T) {
	was := link
	t.Cleanup(func() { link = was })
	link = func(from, to string) error { return &os.LinkError{Op: "link", Old: from, New: to, Err: syscall.EPERM} }
}

// Two starts on a disk without locks can both find no file. Only one of them makes it, and the
// other hears that, or the threads of one of the two would never open again.
func TestTheFileIsMadeOnce(t *testing.T) {
	once := func(t *testing.T) {
		for range 50 {
			file := filepath.Join(t.TempDir(), "user")
			made, begin := make(chan *Here, 8), make(chan struct{})
			var all sync.WaitGroup
			for range cap(made) {
				all.Go(func() {
					<-begin
					if h, err := NewHere(file); err == nil {
						made <- h
					} else if !errors.Is(err, ErrOther) {
						t.Errorf("who came later: %v", err)
					}
				})
			}
			close(begin)
			all.Wait()
			close(made)
			if len(made) != 1 {
				t.Fatalf("%d made the file", len(made))
			}
			locked, err := (<-made).Lock([]byte(secret))
			if err != nil {
				t.Fatal(err)
			}
			if h, err := OpenHere(file); err != nil {
				t.Fatal(err)
			} else if _, err := h.Open(locked); err != nil {
				t.Fatalf("the file is not that of who made it: %v", err)
			}
		}
	}
	t.Run("with links", once)
	t.Run("without links", func(t *testing.T) {
		withoutLinks(t)
		once(t)
	})
}

// Without links the file is made under its own name, and what is there stays, whatever it is.
func TestADiskWithoutLinks(t *testing.T) {
	withoutLinks(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "user")
	if _, err := NewHere(file); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenHere(file); err != nil {
		t.Error(err)
	}
	os.WriteFile(file, []byte("cut"), 0o600)
	if _, err := NewHere(file); !errors.Is(err, ErrOther) {
		t.Errorf("over one that is cut: %v", err)
	}
	if b, _ := os.ReadFile(file); string(b) != "cut" {
		t.Errorf("there is %q now", b)
	}
	if list, _ := os.ReadDir(dir); len(list) != 1 {
		t.Errorf("%d files", len(list))
	}
}

func TestADamagedFileGetsAnotherInItsPlace(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "user")
	os.WriteFile(file, nil, 0o644)
	h, err := RenewHere(file)
	if err != nil {
		t.Fatal(err)
	}
	locked, _ := h.Lock([]byte(secret))
	if again, err := OpenHere(file); err != nil {
		t.Error(err)
	} else if got, err := again.Open(locked); err != nil || string(got) != secret {
		t.Errorf("%q, %v", got, err)
	}
	if list, _ := os.ReadDir(dir); len(list) != 1 {
		t.Errorf("%d files", len(list))
	}

	// What cannot be replaced stays, and nothing is left beside it.
	os.Remove(file)
	os.MkdirAll(filepath.Join(file, "something"), 0o700)
	if _, err := RenewHere(file); err == nil {
		t.Error("it replaced a folder")
	}
	if list, _ := os.ReadDir(dir); len(list) != 1 || !list[0].IsDir() {
		t.Errorf("there is %v", list)
	}
}

func TestTheKeyIsForgotten(t *testing.T) {
	h, err := NewHere(filepath.Join(t.TempDir(), "user"))
	if err != nil {
		t.Fatal(err)
	}
	locked, _ := h.Lock([]byte(secret))
	key := h.key
	h.Forget()
	if !bytes.Equal(key, make([]byte, len(key))) {
		t.Error("the key is still in memory")
	}
	if _, err := h.Lock([]byte(secret)); err == nil {
		t.Error("it locks with a key that everybody knows")
	}
	if _, err := h.Open(locked); err == nil {
		t.Error("it still opens")
	}
	h.Forget()
	(*Here)(nil).Forget() // there never was a file
}

// Who has a key in memory can see whether it is still the one in the file. That changes nothing.
func TestTheKeyIsStillInTheFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "user")
	h, err := NewHere(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.In(file); err != nil {
		t.Errorf("right after it was made: %v", err)
	}
	os.Chmod(file, 0o644)
	if err := h.In(file); !errors.Is(err, ErrShown) {
		t.Errorf("open to others: %v", err)
	}
	os.Truncate(file, 0)
	os.Chmod(file, 0o600)
	if err := h.In(file); !errors.Is(err, ErrOther) {
		t.Errorf("empty: %v", err)
	}
	os.Remove(file)
	if err := h.In(file); !errors.Is(err, ErrNoFile) {
		t.Errorf("gone: %v", err)
	}
	if _, err := NewHere(file); err != nil {
		t.Fatal(err)
	}
	if err := h.In(file); !errors.Is(err, ErrOther) {
		t.Errorf("another one: %v", err)
	}
	if _, err := h.Lock([]byte(secret)); err != nil {
		t.Errorf("it does not lock any more: %v", err)
	}
}
