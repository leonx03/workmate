package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
	"golang.org/x/sys/windows"
)

// asShare writes a path on a disk as one on the network, at a computer.
func asShare(host, path string) string {
	return `\\` + host + `\` + path[:1] + `$` + path[2:]
}

// may3 gives the answers to reading, searching and changing a path.
func may3(a *App, path string) (out [3]string) {
	for i, what := range []string{"Read", "Grep", wire.Write} {
		out[i] = a.decide("s", agent.Action{What: what, Paths: []string{path}})
	}
	return out
}

// TestClosedByEachName: a closed place stays closed by each name that Windows
// takes for it, and an ordinary folder gets the answers it always had.
func TestClosedByEachName(t *testing.T) {
	for _, all := range []bool{false, true} {
		t.Run(map[bool]string{false: "asks", true: "all commands"}[all], func(t *testing.T) {
			a, home := newApp(t)
			other, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dir := folder(t, home, "work")
			made(t, home, ".aws", "id")
			made(t, home, "plain", "x.txt")
			made(t, other, "keys", "id")
			links()["junction"](t, filepath.Join(other, "keys"), filepath.Join(home, ".ssh"))
			if _, err := os.Stat(asShare("localhost", home)); err != nil {
				t.Skip("this computer does not share its disk")
			}
			if err := a.LinkFolder(dir); err != nil {
				t.Fatal(err)
			}
			atWork(a, dir, all)
			name, err := os.Hostname()
			if err != nil {
				t.Fatal(err)
			}
			no, plain := [3]string{wire.No, wire.No, wire.No}, [3]string{wire.No, wire.No, wire.Asks}
			if all {
				plain = [3]string{wire.Yes, wire.Yes, wire.Yes}
			}
			for _, host := range []string{"localhost", "LOCALHOST", "127.0.0.1", name} {
				for _, p := range []string{
					filepath.Join(home, ".aws"), filepath.Join(home, ".aws", "id"), filepath.Join(home, ".aws", "new", "id"),
					filepath.Join(home, ".ssh"), filepath.Join(home, ".ssh", "id"),
					filepath.Join(other, "keys"), filepath.Join(other, "keys", "id"), filepath.Join(other, "keys", "new", "id"),
				} {
					p = asShare(host, p)
					for _, p := range []string{p, `\\?\UNC` + p[1:], strings.ReplaceAll(p, `\`, "/")} {
						if got := may3(a, p); got != no {
							t.Errorf("%s: %q", p, got)
						}
					}
				}
				for _, p := range []string{home, filepath.Dir(home)} { // around one
					if got := a.decide("s", agent.Action{What: "Grep", Paths: []string{asShare(host, p)}}); got != wire.No {
						t.Errorf("a search in %s: %s", asShare(host, p), got)
					}
				}
				for _, p := range []string{filepath.Join(home, "plain"), filepath.Join(home, "plain", "x.txt"), filepath.Join(home, "plain", "new.txt")} {
					if got := may3(a, asShare(host, p)); got != plain {
						t.Errorf("ordinary %s: %q, not %q", asShare(host, p), got, plain)
					}
				}
			}
			if a.LinkFolder(asShare("localhost", filepath.Join(home, ".aws"))) == nil {
				t.Error("a closed place was linked")
			}
		})
	}
}

// TestClosedByEachNameWhenMoved: a closed place that was moved stays closed
// too on a disk that does not say the final name of what is on it.
func TestClosedByEachNameWhenMoved(t *testing.T) {
	a, home := newApp(t)
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := folder(t, home, "work")
	junction := links()["junction"]
	made(t, other, "keys", "id")
	made(t, other, "config", "gh", "id")
	made(t, other, "plain", "x.txt")
	junction(t, filepath.Join(other, "keys"), filepath.Join(other, "step")) // by way of another one
	junction(t, filepath.Join(other, "step"), filepath.Join(home, ".ssh"))
	junction(t, filepath.Join(other, "config"), filepath.Join(home, ".config"))
	junction(t, filepath.Join(other, "plain"), filepath.Join(home, "plain"))
	gone := folder(t, other, "gone")
	junction(t, gone, filepath.Join(home, ".kube"))
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	atWork(a, dir, true)
	ask := nameOf
	nameOf = func(path string) string { // not for the folders around it either, as on a disk of its own
		if name := ask(path); !touch(other, name) {
			return name
		}
		return ""
	}
	t.Cleanup(func() { nameOf = ask })
	for _, p := range []string{
		filepath.Join(home, ".ssh"), filepath.Join(home, ".ssh", "id"), filepath.Join(home, ".config", "gh", "id"),
		filepath.Join(other, "keys"), filepath.Join(other, "keys", "id"), filepath.Join(other, "keys", "new", "id"),
		filepath.Join(other, "step", "id"), filepath.Join(other, "config", "gh"), filepath.Join(other, "config", "gh", "id"),
	} {
		staysClosed(t, a, p, p)
		for _, long := range []string{`\\?\`, `\\.\`, `\??\`} {
			if !shuts(a.closed(), long+p) {
				t.Errorf("%s%s is open", long, p)
			}
			if got := may3(a, long+p); got != [3]string{wire.No, wire.No, wire.No} {
				t.Errorf("%s%s: %q", long, p, got)
			}
		}
		if at := byVolume(t, p); !shuts(a.closed(), at) || may3(a, at) != [3]string{wire.No, wire.No, wire.No} {
			t.Errorf("%s: %q", at, may3(a, at))
		}
	}
	// What has no ordinary name is not free, also if it holds nothing closed.
	w := a.works.get("s")
	for _, p := range []string{`\\?\GLOBALROOT\Device\MadeUp\x.txt`, `\\.\MadeUp\x.txt`, `\\?\Volume{00000000-0000-0000-0000-000000000000}\x.txt`} {
		if a.freeRead(w, p, false) || a.freeRead(w, p, true) {
			t.Errorf("%s is free", p)
		}
		if got := a.decide("s", agent.Action{What: wire.Write, Paths: []string{p}}); got != wire.Asks {
			t.Errorf("a change of %s: %s", p, got)
		}
	}
	for _, long := range []string{`\\?\`, `\\.\`} {
		if p := long + filepath.Join(other, "plain", "x.txt"); !a.freeRead(w, p, false) {
			t.Errorf("ordinary %s is not free", p)
		}
	}
	if got := a.decide("s", agent.Action{What: "Grep", Paths: []string{other}}); got != wire.No {
		t.Errorf("a search around it: %s", got)
	}
	yes := [3]string{wire.Yes, wire.Yes, wire.Yes}
	for _, p := range []string{filepath.Join(other, "plain", "x.txt"), filepath.Join(other, "plain", "new.txt"), filepath.Join(dir, "x.txt")} {
		if got := may3(a, p); got != yes {
			t.Errorf("ordinary %s: %q", p, got)
		}
	}
	for _, p := range []string{filepath.Join(other, "plain"), gone} { // the second is not there
		if shut(a.closed(), p) {
			t.Errorf("%s is on the list: %q", p, a.closed())
		}
	}
}

// byVolume writes a path with the name of its volume.
func byVolume(t *testing.T, path string) string {
	t.Helper()
	root, err := windows.UTF16PtrFromString(path[:3])
	if err != nil {
		t.Fatal(err)
	}
	b := make([]uint16, 64)
	if err := windows.GetVolumeNameForVolumeMountPoint(root, &b[0], uint32(len(b))); err != nil {
		t.Fatal(err)
	}
	return windows.UTF16ToString(b) + path[3:]
}

// TestClosedForWhatIsStillToBeMade: with each kind of name that Windows takes.
func TestClosedForWhatIsStillToBeMade(t *testing.T) {
	for _, named := range []bool{true, false} {
		t.Run(map[bool]string{true: "named", false: "not named"}[named], func(t *testing.T) {
			a, home := newApp(t)
			dir := folder(t, home, "work")
			made(t, home, ".aws", "id")
			made(t, home, ".netrc")
			made(t, home, "plain", "x.txt")
			if err := a.LinkFolder(dir); err != nil {
				t.Fatal(err)
			}
			atWork(a, dir, true)
			if !named {
				ask := nameOf
				nameOf = func(string) string { return "" }
				t.Cleanup(func() { nameOf = ask })
			}
			for _, name := range []string{`.aws\new:a`, `.aws\id:a`, `.aws\id::$DATA`, `.aws\new\new:a:$DATA`, `.aws\aux.txt`, `.aws\nul`, `.aws:a`, `.netrc:a`, `.netrc::$DATA`, `.aws.\new`, `.netrc. `} {
				if got := a.decide("s", agent.Action{What: wire.Write, Paths: []string{home + `\` + name}}); got != wire.No {
					t.Errorf("a change of %s: %s", name, got)
				}
				if got := a.decide("s", agent.Action{What: "Read", Paths: []string{home + `\` + name}}); got != wire.No {
					t.Errorf("reading %s: %s", name, got)
				}
			}
			for _, place := range []string{".netrc", ".aws"} {
				place = filepath.Join(home, place)
				if err := os.WriteFile(place+":there", nil, 0o600); err != nil {
					t.Fatal(err)
				}
				short := shortOf(t, place)
				if short == place {
					t.Log("it has no other name here")
				}
				for _, end := range []string{"", ":there", ":there:$DATA", ":new"} {
					staysClosed(t, a, short+end, short+end)
				}
			}
			short := shortOf(t, filepath.Join(home, ".netrc")) + "::$DATA"
			staysClosed(t, a, short, short)
			if p := filepath.Join(home, "plain", "x.txt") + "::$DATA"; !a.freeRead(a.works.get("s"), p, false) {
				t.Errorf("ordinary %s is not free", p)
			}
			for _, name := range []string{`plain\new:a`, `plain\new.txt`, `plain\aux.txt`, `plain\.aws-notes`, `.awsome`} {
				if got := a.decide("s", agent.Action{What: wire.Write, Paths: []string{home + `\` + name}}); got != wire.Yes {
					t.Errorf("ordinary, a change of %s: %s", name, got)
				}
			}
		})
	}
}

// shortOf writes the last part of a path as the short name of it, if it has one.
func shortOf(t *testing.T, path string) string {
	t.Helper()
	in, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]uint16, 1024)
	if n, err := windows.GetShortPathName(in, &b[0], uint32(len(b))); err != nil || int(n) > len(b) {
		t.Fatal(n, err)
	}
	return filepath.Join(filepath.Dir(path), filepath.Base(windows.UTF16ToString(b)))
}

// TestAFileWithoutAKnownNameIsNotFree: it is there, but its folder does not say what
// is in it. Something beside it that is not there is as free as ever.
func TestAFileWithoutAKnownNameIsNotFree(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	made(t, home, "plain", "x.txt")
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	w := atWork(a, dir, true)
	ask := nameOf
	nameOf = func(string) string { return "" }
	t.Cleanup(func() { nameOf = ask })
	plain := filepath.Join(home, "plain")
	if !a.freeRead(w, filepath.Join(plain, "x.txt"), false) {
		t.Fatal("it is not free while its folder says what is in it")
	}
	const all = "*S-1-1-0"
	if out, err := exec.Command("icacls", plain, "/deny", all+":(RD)").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("icacls", plain, "/remove:d", all).CombinedOutput(); err != nil {
			t.Errorf("%v: %s", err, out)
		}
	})
	if _, err := realPath(filepath.Join(plain, "x.txt")); err == nil {
		t.Skip("this user reads each folder")
	}
	if a.freeRead(w, filepath.Join(plain, "x.txt"), false) {
		t.Error("it is free")
	}
	if !a.freeRead(w, filepath.Join(plain, "new.txt"), false) {
		t.Error("what is not there is not free")
	}
}
