package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// Somebody has the program in its place open, so it is not replaced under them.
func TestInstallWhereItIsInUse(t *testing.T) {
	p, m, self := download(t)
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
	isWhole(t, p, m)
}

// The mark of a download would make Windows warn again at each start from the Start menu.
func TestInstallLeavesTheMarkOfADownload(t *testing.T) {
	p, _, self := download(t)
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
	if now := s.Opens(); now != program {
		t.Errorf("it reads that the shortcut opens %q", now)
	}
	writes(t, s.menu, "cut off")
	if now := s.Opens(); now != "" {
		t.Errorf("a shortcut that is broken opens %q", now)
	}
	for range 2 {
		if err := s.NoMenu(); err != nil {
			t.Fatal(err)
		}
	}
	if now := s.Opens(); now != "" {
		t.Errorf("without a shortcut it opens %q", now)
	}
	writes(t, filepath.Join(dir, "a file"), "")
	if err := (realSystem{filepath.Join(dir, "a file", "Workmate.lnk")}).Menu(program); err == nil {
		t.Error("a Start menu that cannot be written is no error")
	}
}

// The program that removes itself leaves its place at once, and is deleted after it ended.
func TestRemoveClearsItself(t *testing.T) {
	dir := t.TempDir()
	temp := filepath.Join(dir, "100% & (temporary) files")
	program := filepath.Join(dir, "Programs", "Workmate", programFile)
	writes(t, program, "the program")
	if err := os.MkdirAll(temp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMP", temp)
	before := len(held)
	if err := shift(program); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(program); err == nil {
		t.Error("it is still in its place")
	}
	time.Sleep(300 * time.Millisecond)
	if len(all(t, temp)) != 1 || len(held) != before+1 {
		t.Fatalf("it did not wait: %q", all(t, temp))
	}
	held[before].Close() // as Windows does when this program ends
	for end := time.Now().Add(time.Minute); len(all(t, temp)) > 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("there is still %q", all(t, temp))
		}
	}
}
