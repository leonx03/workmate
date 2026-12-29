package ready

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/leonx03/workmate/internal/store"
)

// holds locks a file, so that nobody else can read what is in it.
func holds(t *testing.T, path string) (free func()) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	free = func() { windows.CloseHandle(h) }
	err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1<<20, 0, new(windows.Overlapped))
	if _, read := os.ReadFile(path); err != nil || read == nil {
		free()
		t.Fatalf("%s can still be read, so this tests nothing: %v", path, err)
	}
	return free
}

// Without this the button would go away for a moment, and a press would hear that the
// version is not ready any more.
func TestItIsReadPastAFileInUse(t *testing.T) {
	was := moment
	moment = time.Minute
	defer func() { moment = was }()
	dir := t.TempDir()
	if err := (Offer{ID: "a", App: File{Path: "a"}, New: File{"b", "c"}, Program: File{"d", "e"}}).Write(dir); err != nil {
		t.Fatal(err)
	}
	went := filepath.Join(dir, "replace.json")
	if err := store.WriteFile(went, []byte(`{"offer":"a","left":"the old app"}`)); err != nil {
		t.Fatal(err)
	}
	for path, reads := range map[string]func() bool{
		Path(dir): func() bool { x, err := Read(dir); return err == nil && x != nil },
		went:      func() bool { return Last(dir).Left != "" },
	} {
		time.AfterFunc(100*time.Millisecond, holds(t, path))
		if !reads() {
			t.Errorf("%s was in use for a moment, and counts as not there", filepath.Base(path))
		}
	}
}

// While the program of a release is looked at and started, nobody can put another there.
func TestNobodyChangesAProgramThatIsHeld(t *testing.T) {
	dir := t.TempDir()
	at, other := filepath.Join(dir, "program"), filepath.Join(dir, "other")
	for _, p := range []string{at, other} {
		if err := os.WriteFile(p, []byte("program"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	free, err := hold(at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Sum(at); err != nil {
		t.Errorf("it cannot be read: %v", err)
	}
	for what, change := range map[string]func() error{"written": func() error { return os.WriteFile(at, []byte("other"), 0o700) },
		"replaced": func() error { return os.Rename(other, at) }, "removed": func() error { return os.Remove(at) }} {
		if change() == nil {
			t.Errorf("it was %s", what)
		}
	}
	free()
	if err := os.Rename(other, at); err != nil {
		t.Errorf("it is still held: %v", err)
	}
}
