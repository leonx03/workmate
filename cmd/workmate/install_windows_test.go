package main

import (
	"os"
	"os/exec"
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
	dir, err := filepath.EvalSymlinks(t.TempDir()) // Windows gives the path back without short names
	if err != nil {
		t.Fatal(err)
	}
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
	// By name: who opens it while it is being deleted gets an error, and can be in the way.
	names := func() []os.DirEntry {
		left, err := os.ReadDir(temp)
		if err != nil {
			t.Fatal(err)
		}
		return left
	}
	for end := time.Now().Add(time.Minute); len(names()) > 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("there is still %q", names())
		}
	}
}

// spellings are ways to write a path below root, which is there. The path itself need not be.
var spellings = []struct {
	name string
	of   func(t *testing.T, root, path string) string
}{
	{"with a short name", func(t *testing.T, root, path string) string {
		in, err := windows.UTF16PtrFromString(root)
		if err != nil {
			t.Fatal(err)
		}
		b := make([]uint16, 1<<10)
		n, err := windows.GetShortPathName(in, &b[0], uint32(len(b)))
		if err != nil || int(n) > len(b) {
			t.Fatal(n, err)
		}
		short := windows.UTF16ToString(b[:n])
		if strings.EqualFold(short, root) {
			t.Skip("this disk makes no short names, so that part was skipped")
		}
		return short + strings.TrimPrefix(path, root)
	}},
	{"with only long names", func(t *testing.T, root, path string) string {
		long, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatal(err)
		}
		return long + strings.TrimPrefix(path, root)
	}},
	{"in capitals", func(_ *testing.T, _, path string) string { return strings.ToUpper(path) }},
	{"in small letters", func(_ *testing.T, _, path string) string { return strings.ToLower(path) }},
	{"with other slashes", func(_ *testing.T, _, path string) string { return filepath.ToSlash(path) }},
	{"through a link", func(t *testing.T, root, path string) string {
		link := filepath.Join(t.TempDir(), "link")
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, root).CombinedOutput(); err != nil { // which everybody may make
			t.Fatalf("%v: %s", err, out)
		}
		return link + strings.TrimPrefix(path, root)
	}},
}

// inMenu is a made-up Windows with a real file for the Start menu, in a folder of the test.
type inMenu struct {
	*madeUp
	real realSystem
}

func (s inMenu) Menu(program string) error { return s.real.Menu(program) }
func (s inMenu) NoMenu() error             { return s.real.NoMenu() }
func (s inMenu) Opens() string             { return s.real.Opens() }

// An entry of Workmate itself does not lead elsewhere because it is written in another way,
// and one that leads elsewhere still does, in each way to write it.
func TestInstallKnowsItsOwnEntries(t *testing.T) {
	entries := map[string]func(p *place, m *madeUp, program string) error{
		"the Start menu": func(p *place, _ *madeUp, program string) error { return p.sys.Menu(program) },
		"App Paths of Windows": func(_ *place, m *madeUp, program string) error {
			return m.Set(appPathsKey, map[string]any{"": program})
		},
		"the list of installed apps": func(_ *place, m *madeUp, program string) error {
			return m.Set(uninstallKey, map[string]any{"InstallLocation": filepath.Dir(program)})
		},
	}
	for _, way := range spellings {
		for what, enters := range entries {
			for _, there := range []bool{true, false} { // a person can have deleted the program
				name := what + " " + way.name
				if !there {
					name += " and no program" // no comma, or mklink ends the path there
				}
				t.Run(name, func(t *testing.T) {
					p, m, self, _ := used(t)
					root := filepath.Dir(filepath.Dir(self))
					p.sys = inMenu{m, realSystem{filepath.Join(root, "Start Menu", "Workmate.lnk")}}
					own := filepath.Join(root, "own build", programFile)
					if there {
						writes(t, p.program(), "older")
						writes(t, own, "older")
					}
					if err := enters(p, m, way.of(t, root, own)); err != nil {
						t.Fatal(err)
					}
					if err := p.row(self, "").Install(); err == nil || !strings.HasPrefix(err.Error(), what+" has a Workmate already, which leads to ") {
						t.Errorf("of one that leads elsewhere it says %v", err)
					}
					if now := all(t, p.dir); there != (now[programFile] == "older") || len(now) > 1 {
						t.Errorf("in its place are %q", now)
					}
					if err := enters(p, m, way.of(t, root, p.program())); err != nil {
						t.Fatal(err)
					}
					if err := p.row(self, "").Install(); err != nil {
						t.Fatalf("of its own it says %v", err)
					}
					if now := all(t, p.dir); len(now) != 1 || now[programFile] != "the program" || !isSame(p.sys.Opens(), p.program()) {
						t.Errorf("in its place are %q, and the Start menu opens %s", now, p.sys.Opens())
					}
				})
			}
		}
	}
	t.Run("the Start menu with a name of Windows for the folder", func(t *testing.T) {
		p, m, self, _ := used(t)
		root := filepath.Dir(filepath.Dir(self))
		p.sys = inMenu{m, realSystem{filepath.Join(root, "Workmate.lnk")}}
		t.Setenv("LocalAppData", filepath.Join(root, "Local"))
		if err := p.sys.Menu(`%LocalAppData%\Programs\Workmate\` + programFile); err != nil {
			t.Fatal(err)
		}
		if err := p.row(self, "").Install(); err != nil {
			t.Error(err)
		}
	})
}

// The installed one has no row and no question and can be removed, however Windows writes
// its path or that of the place.
func TestInstallKnowsItsPlace(t *testing.T) {
	for _, way := range spellings {
		for _, there := range []bool{true, false} {
			name := way.name
			if !there {
				name += " and no program" // no comma, or mklink ends the path there
			}
			t.Run(name, func(t *testing.T) {
				p, _, self := download(t)
				root := filepath.Dir(filepath.Dir(self))
				if there {
					writes(t, p.program(), "the program")
				}
				q := *p
				q.dir = way.of(t, root, p.dir)
				for _, x := range []struct {
					p    *place
					self string
				}{{p, way.of(t, root, p.program())}, {&q, p.program()}} {
					if x.p.row(x.self, "") != nil || x.p.asks(x.self, "") {
						t.Errorf("%s is not in %s", x.self, x.p.dir)
					}
					if err := x.p.mayLeave(x.self); err != nil {
						t.Errorf("%s cannot be removed from %s: %v", x.self, x.p.dir, err)
					}
				}
				for _, x := range []struct {
					p    *place
					self string
				}{{p, way.of(t, root, self)}, {&q, self}} {
					if x.p.row(x.self, "") == nil || !x.p.asks(x.self, "") {
						t.Errorf("%s is in %s", x.self, x.p.dir)
					}
				}
			})
		}
	}
	t.Run("a link to the program", func(t *testing.T) {
		p, _, self := download(t)
		writes(t, p.program(), "the program")
		link := filepath.Join(filepath.Dir(self), "link.exe")
		if err := os.Symlink(p.program(), link); err != nil {
			t.Skip("this computer lets nobody make a link, so that part was skipped: ", err)
		}
		if p.row(link, "") != nil {
			t.Error("the installed one has a row")
		}
	})
}
