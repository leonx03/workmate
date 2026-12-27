package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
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
	nameOf = func(path string) string {
		if name := ask(path); !under(other, name) {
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
