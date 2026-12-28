package app

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
)

// holds locks a file, so that nobody else can read what is in it. Opening it without
// sharing is not enough: on the runners of GitHub others could still read it then.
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

// A file that cannot be read for a moment says nothing of the version, and its size and
// time are the same afterwards. So the button may not stay away for it.
func TestTheButtonComesAfterAFileInUse(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	x := u.puts()
	free := holds(t, x.New.Path)
	x.ID = store.NewID()
	if err := x.Write(u.app.opt.Dir); err != nil {
		free()
		t.Fatal(err)
	}
	for range 2 {
		if got := u.shows().Offer; got != nil {
			t.Errorf("nobody knows what is in it: %+v", got)
		}
	}
	free()
	if got := u.shows().Offer; got == nil || got.ID != x.ID {
		t.Errorf("the button stays away: %+v", got)
	}
}
