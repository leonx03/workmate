package app

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// TestClosedWhereWindowsGivesNoName: some disks and shares do not say the final
// name of what is on them. A closed place there stays closed by the name that
// following the links gives.
func TestClosedWhereWindowsGivesNoName(t *testing.T) {
	ask := nameOf
	noNames := func(t *testing.T) {
		nameOf = func(string) string { return "" }
		t.Cleanup(func() { nameOf = ask })
	}
	t.Run("moved", func(t *testing.T) {
		a, home := newApp(t)
		other, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		dir := folder(t, home, "work")
		made(t, other, "keys", "id")
		links()["symbolic link"](t, filepath.Join(other, "keys"), filepath.Join(home, ".ssh"))
		if err := a.LinkFolder(dir); err != nil {
			t.Fatal(err)
		}
		atWork(a, dir, true)
		noNames(t)
		staysClosed(t, a, "old name", filepath.Join(home, ".ssh", "id"))
		staysClosed(t, a, "new name", filepath.Join(other, "keys", "id"))
	})
	// The same without a link, which needs a right that not everybody has: the
	// place is looked for by a name that is not the one on the disk.
	t.Run("short name", func(t *testing.T) {
		a, home := newApp(t)
		dir := folder(t, home, "work")
		made(t, home, ".ssh", "id")
		short := shortName(home)
		if short == "" || under(short, home) {
			t.Skip("this disk has no short names")
		}
		if err := a.LinkFolder(dir); err != nil {
			t.Fatal(err)
		}
		atWork(a, dir, true)
		t.Setenv("USERPROFILE", short)
		noNames(t)
		staysClosed(t, a, "short name", filepath.Join(short, ".ssh", "id"))
		staysClosed(t, a, "name on the disk", filepath.Join(home, ".ssh", "id"))
	})
}

// shortName is the name of 8 and 3 characters, or nothing if the disk has none.
func shortName(path string) string {
	in, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	b := make([]uint16, 1024)
	n, err := windows.GetShortPathName(in, &b[0], uint32(len(b)))
	if err != nil || int(n) > len(b) {
		return ""
	}
	return windows.UTF16ToString(b[:n])
}
