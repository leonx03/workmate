package app

import (
	"testing"

	"golang.org/x/sys/windows"

	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
)

// holds opens a file so that nobody else can, as a virus scanner does with a new
// program. The app can be reading it just then, so this waits for that.
func holds(t *testing.T, path string) (free func()) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	var h windows.Handle
	eventually(t, "nobody else reads "+path, func() bool {
		h, err = windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
		return err == nil
	})
	return func() { windows.CloseHandle(h) }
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
