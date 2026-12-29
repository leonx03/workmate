package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Only Windows holds on to a file that somebody reads.
func TestAPrivateFileInUse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	p := openPrivate(t, dir)
	id := addPrivate(t, p)
	hold := func(path string) *os.File {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	f := hold(p.nowFile(id))
	time.AfterFunc(200*time.Millisecond, func() { f.Close() })
	if _, err := p.Append(id, someSteps(6, 1)...); err != nil {
		t.Errorf("in use for a moment: %v", err)
	}

	defer func(was time.Duration) { maxPatient = was }(maxPatient)
	maxPatient = 100 * time.Millisecond
	// Who shares the key only for reading keeps it as it is, and then the thread stays too.
	name, err := syscall.UTF16PtrFromString(p.keyFile(id))
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Delete(id); err == nil || errors.Is(err, ErrRest) {
		t.Errorf("nothing can change the key: %v", err)
	}
	if _, err := p.Append(id, someSteps(7, 1)...); err != nil || len(textsOf(t, p, id)) != 7 {
		t.Errorf("it is still there, and gives %v", err)
	}
	syscall.CloseHandle(h)

	key, text := hold(p.keyFile(id)), hold(p.textFile(id))
	if err := p.Delete(id); !errors.Is(err, ErrRest) {
		t.Errorf("in use for longer: %v", err)
	}
	if b, err := os.ReadFile(p.keyFile(id)); err == nil && !bytes.HasPrefix(b, erased) {
		t.Error("the key is still there")
	}
	if _, err := p.Thread(id); !errors.Is(err, ErrUnknown) {
		t.Errorf("it is still open: %v", err)
	}
	key.Close()
	text.Close()
	if n := p.Sweep(); n != 0 || len(onDisk(t, dir)) != 0 {
		t.Errorf("%d stay, %d files", n, len(onDisk(t, dir)))
	}
}
