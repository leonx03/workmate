package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// Somebody has the program in its place open, so it is not replaced under them.
func TestInstallWhereItIsInUse(t *testing.T) {
	p, m, self := download(t, true)
	writes(t, p.program(), "it runs")
	name, _ := windows.UTF16PtrFromString(p.program())
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0) // as a program that runs
	if err != nil {
		t.Fatal(err)
	}
	err = p.install(self)
	windows.CloseHandle(h)
	if err == nil || err.Error() != "nothing was installed, because the Workmate in "+p.dir+" is in use. Quit it in its tray and try again" {
		t.Errorf("it says %v", err)
	}
	if now := all(t, p.dir); len(now) != 1 || now[programFile] != "it runs" || m.menu != "" || len(m.keys) > 0 {
		t.Errorf("there is %q, and Windows has %q and %v", now, m.menu, m.keys)
	}
	if err := p.install(self); err != nil {
		t.Fatal(err)
	}
	isWhole(t, p, m, true)
}

// The mark of a download would make Windows warn again at each start from the Start menu.
func TestInstallLeavesTheMarkOfADownload(t *testing.T) {
	p, _, self := download(t, false)
	writes(t, self+":Zone.Identifier", "[ZoneTransfer]\r\nZoneId=3\r\n")
	if err := p.install(self); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.program() + ":Zone.Identifier"); err == nil {
		t.Error("the mark came along")
	}
}

// The file is made in a folder of the test. The real Start menu is only touched at GitHub.
func TestInstallShortcut(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "a folder with ünusual letters", programFile)
	writes(t, program, "")
	s := realSystem{filepath.Join(dir, "Start Menu", "Programs", "Workmate.lnk")}
	for range 2 { // also over one that is there
		if err := s.Menu(program); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(s.menu)
	if err != nil {
		t.Fatal(err)
	}
	wide := ""
	for _, u := range utf16.Encode([]rune(filepath.Dir(program))) {
		wide += string([]byte{byte(u), byte(u >> 8)})
	}
	if !strings.Contains(string(b), wide) {
		t.Error("the shortcut does not name the program")
	}
	for range 2 {
		if err := s.NoMenu(); err != nil {
			t.Fatal(err)
		}
	}
	writes(t, filepath.Join(dir, "a file"), "")
	if err := (realSystem{filepath.Join(dir, "a file", "Workmate.lnk")}).Menu(program); err == nil {
		t.Error("a Start menu that cannot be written is no error")
	}
}
