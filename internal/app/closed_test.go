package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// TestClosedPlacesByTheirRealPath: a place with sign-ins can be a link to
// somewhere else, and what is not there is not named. On Windows the old name
// is on the list too.
func TestClosedPlacesByTheirRealPath(t *testing.T) {
	a, home := newApp(t)
	a.opt.Admin = &madeAdmin{} // this computer can have the real helper
	keys, aws := folder(t, home, "elsewhere", "keys"), folder(t, home, ".aws")
	ssh, kube := filepath.Join(home, ".ssh"), filepath.Join(home, ".kube")
	if err := os.Symlink(keys, ssh); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(filepath.Join(home, "nothing"), kube); err != nil {
		t.Fatal(err)
	}
	own, err := filepath.EvalSymlinks(a.opt.Dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{own, keys, aws}
	if runtime.GOOS == "windows" {
		want = []string{own, keys, ssh, aws, kube}
	}
	if got := a.closed(); !slices.Equal(got, want) {
		t.Errorf("closed: %q, not %q", got, want)
	}
}

// links are the ways to put a link to a folder in its old place. A junction
// needs no special rights on Windows, a symbolic link does.
func links() map[string]func(t *testing.T, to, at string) {
	out := map[string]func(t *testing.T, to, at string){"symbolic link": func(t *testing.T, to, at string) {
		t.Helper()
		if err := os.Symlink(to, at); err != nil && runtime.GOOS == "windows" {
			t.Skip(err)
		} else if err != nil {
			t.Fatal(err)
		}
	}}
	if runtime.GOOS == "windows" {
		out["junction"] = func(t *testing.T, to, at string) {
			t.Helper()
			if text, err := exec.Command("cmd", "/c", "mklink", "/J", at, to).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, text)
			}
		}
	}
	return out
}

func made(t *testing.T, parts ...string) string {
	t.Helper()
	p := filepath.Join(parts...)
	folder(t, filepath.Dir(p))
	if err := os.WriteFile(p, []byte("MADE-UP"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// atWork lets session s of the own model work directly in a linked folder, with
// a yes for each right. With all, its commands go on without a question.
func atWork(a *App, dir string, all bool) work {
	a.keep(func(c *Config) {
		c.Chosen = true
		for i := range c.Folders {
			f := &c.Folders[i]
			f.Direct, f.Always = true, nil
			f.Who["o"] = wire.Rule{Use: wire.Yes, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}
			if all {
				f.Always = map[string][]string{"o": {kinds.Any, kinds.Auto}}
			}
		}
	})
	w := work{Folder: dir, Account: "o", Place: wire.Direct}
	a.works.change("s", func(x *work) { *x = w })
	return w
}

// answersTo gives the answers to reading, searching and changing a path, and what
// read_outside gives.
func answersTo(a *App, path string) (out [4]string) {
	for i, what := range []string{"Read", "Grep", wire.Write} {
		out[i] = a.decide("s", agent.Action{What: what, Paths: []string{path}})
	}
	in, _ := json.Marshal(map[string]string{"path": path})
	out[3] = a.call("s", "", "read_outside", in).Text
	return out
}

func staysClosed(t *testing.T, a *App, name, path string) {
	t.Helper()
	got := answersTo(a, path)
	long := strings.HasPrefix(path, `\\`) // read_outside takes no such path
	if got[0] != wire.No || got[1] != wire.No || got[2] != wire.No || !long && !strings.Contains(got[3], "stays closed") {
		t.Errorf("%s: %q", name, got)
	}
	if _, err := a.farRead(context.Background(), &far{Far: wire.Far{Path: path}}); !long && (err == nil || !strings.Contains(err.Error(), "stays closed")) {
		t.Errorf("%s, from another computer: %v", name, err)
	}
}

// TestClosedUnderBothNames: a place with sign-ins that was moved, with a link
// where it was, stays closed by its old and by its new name. An ordinary folder
// with a link gets the same answers as ever.
func TestClosedUnderBothNames(t *testing.T) {
	for kind, link := range links() {
		for _, all := range []bool{false, true} {
			t.Run(kind+map[bool]string{true: " with all commands"}[all], func(t *testing.T) {
				a, home := newApp(t)
				other, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				dir := folder(t, home, "work")
				made(t, dir, "x.txt")
				made(t, other, "keys", "id")
				link(t, filepath.Join(other, "keys"), filepath.Join(home, ".ssh"))
				made(t, other, "config", "gh", "id")
				link(t, filepath.Join(other, "config"), filepath.Join(home, ".config"))
				made(t, home, ".aws", "id")
				link(t, filepath.Join(home, ".aws"), filepath.Join(dir, "in"))
				link(t, home, filepath.Join(dir, "up"))
				made(t, other, "plain", "x.txt")
				link(t, filepath.Join(other, "plain"), filepath.Join(dir, "plain"))
				if err := a.LinkFolder(dir); err != nil {
					t.Fatal(err)
				}
				w := atWork(a, dir, all)
				if a.free(w) != all {
					t.Fatalf("free is not %v", all)
				}

				shut := map[string]string{
					"old name, file":                       filepath.Join(home, ".ssh", "id"),
					"old name, folder":                     filepath.Join(home, ".ssh"),
					"old name, still to be made":           filepath.Join(home, ".ssh", "new", "id"),
					"new name, file":                       filepath.Join(other, "keys", "id"),
					"new name, folder":                     filepath.Join(other, "keys"),
					"new name, still to be made":           filepath.Join(other, "keys", "new", "id"),
					"folder around it moved, old name":     filepath.Join(home, ".config", "gh", "id"),
					"folder around it moved, new name":     filepath.Join(other, "config", "gh", "id"),
					"link in the project, file":            filepath.Join(dir, "in", "id"),
					"link in the project, folder":          filepath.Join(dir, "in"),
					"link in the project to around it":     filepath.Join(dir, "up", ".aws", "id"),
					"link in the project to the old name":  filepath.Join(dir, "up", ".ssh", "id"),
					"not moved, file":                      filepath.Join(home, ".aws", "id"),
					"not moved, folder":                    filepath.Join(home, ".aws"),
					"not moved, still to be made":          filepath.Join(home, ".aws", "new", "id"),
					"not moved, with a way around in it":   dir + string(filepath.Separator) + filepath.Join("..", ".aws", "id"),
					"not moved, that of Workmate":          filepath.Join(home, ownDir, "config.json"),
					"not moved, that of Workmate, by link": filepath.Join(dir, "up", ownDir, "config.json"),
				}
				if runtime.GOOS == "windows" {
					shut["old name, capitals"] = strings.ToUpper(filepath.Join(home, ".ssh", "id"))
					shut["new name, capitals"] = strings.ToUpper(filepath.Join(other, "keys", "id"))
					shut["not moved, capitals"] = strings.ToUpper(filepath.Join(home, ".aws", "id"))
					shut["not moved, long form"] = `\\?\` + filepath.Join(home, ".aws", "id")
					shut["new name, long form"] = `\\?\` + filepath.Join(other, "keys", "id")
					for name, p := range map[string]string{"not moved": filepath.Join(home, ".aws", "id"), "new name": filepath.Join(other, "keys", "id")} {
						if p = shortName(p); p != "" {
							shut[name+", short"] = p
						}
					}
				}
				for name, p := range shut {
					staysClosed(t, a, name, p)
				}

				// A search in a folder around one, which the agent did not hear of.
				for _, p := range []string{other, filepath.Join(dir, "up")} {
					if got := a.decide("s", agent.Action{What: "Grep", Paths: []string{p}}); got != wire.No {
						t.Errorf("a search in %s: %s", p, got)
					}
				}

				// What a command names, and what it deletes.
				near := a.nearby(a.Config().Folders, w, "s", dir)
				for p, want := range map[string]bool{filepath.Join(other, "keys", "id"): false, filepath.Join(dir, "in"): false, filepath.Join(dir, "up"): false, other: false, filepath.Join(other, "plain", "x.txt"): true, filepath.Join(dir, "x.txt"): true} {
					if near(p) != want {
						t.Errorf("near %s: not %v", p, want)
					}
				}
				for p, want := range map[string]bool{filepath.Join(other, "keys", "id"): true, filepath.Join(other, "config"): true, filepath.Join(other, "plain"): false} {
					if a.kept(w, other, p) != want {
						t.Errorf("kept %s: not %v", p, want)
					}
				}

				// What is ordinary.
				read, change, far := wire.No, wire.Asks, "did not allow"
				if all {
					read, change, far = wire.Yes, wire.Yes, "MADE-UP"
				}
				behind, itself := [4]string{read, read, change, far}, [4]string{read, read, change, "x.txt"}
				if !all {
					itself[3] = far
				}
				if kind == "junction" { // Workmate takes it for a part of the project, and does not look behind it
					behind, itself = [4]string{wire.No, wire.No, wire.Asks, "MADE-UP"}, [4]string{wire.Yes, wire.Yes, wire.Yes, "x.txt"}
				}
				for p, want := range map[string][4]string{
					filepath.Join(dir, "x.txt"):            {wire.Yes, wire.Yes, wire.Yes, "MADE-UP"},
					filepath.Join(dir, "plain", "x.txt"):   behind,
					filepath.Join(dir, "plain"):            itself,
					filepath.Join(other, "plain", "x.txt"): {read, read, change, far},
				} {
					got := answersTo(a, p)
					if !slices.Equal(got[:3], want[:3]) || !strings.Contains(got[3], want[3]) {
						t.Errorf("ordinary %s: %q, not %q", p, got, want)
					}
				}

				for _, p := range []string{filepath.Join(home, ".ssh"), filepath.Join(other, "keys"), filepath.Join(dir, "in")} {
					if a.LinkFolder(p) == nil {
						t.Errorf("%s was linked", p)
					}
				}
			})
		}
	}
}

// TestClosedWhenMovedDuringASession: nothing is kept between two questions, so a
// place counts by its new name as soon as the link is there.
func TestClosedWhenMovedDuringASession(t *testing.T) {
	for kind, link := range links() {
		t.Run(kind, func(t *testing.T) {
			a, home := newApp(t)
			dir := folder(t, home, "work")
			made(t, home, ".ssh", "id")
			if err := a.LinkFolder(dir); err != nil {
				t.Fatal(err)
			}
			atWork(a, dir, true)
			was, now := filepath.Join(home, ".ssh"), filepath.Join(folder(t, home, "elsewhere"), "keys")
			staysClosed(t, a, "before", filepath.Join(was, "id"))
			if err := os.Rename(was, now); err != nil {
				t.Fatal(err)
			}
			if got := answersTo(a, filepath.Join(now, "id")); got[0] != wire.Yes {
				t.Errorf("an ordinary folder: %q", got)
			}
			link(t, now, was)
			staysClosed(t, a, "old name", filepath.Join(was, "id"))
			staysClosed(t, a, "new name", filepath.Join(now, "id"))
		})
	}
}

// TestClosedInAFolderBehindALink: the linked folder is itself behind a link, and
// holds a place that was moved to it.
func TestClosedInAFolderBehindALink(t *testing.T) {
	for kind, link := range links() {
		t.Run(kind, func(t *testing.T) {
			a, home := newApp(t)
			other, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			made(t, other, "all", "keys", "id")
			made(t, other, "all", "x.txt")
			link(t, filepath.Join(other, "all"), filepath.Join(home, "work"))
			link(t, filepath.Join(other, "all", "keys"), filepath.Join(home, ".ssh"))
			if err := a.LinkFolder(filepath.Join(home, "work")); err != nil {
				t.Fatal(err)
			}
			dir := a.Config().Folders[0].Path
			w := atWork(a, dir, false)
			keys := filepath.Join(dir, "keys")
			staysClosed(t, a, "in the linked folder", filepath.Join(keys, "id"))
			staysClosed(t, a, "new name", filepath.Join(other, "all", "keys", "id"))
			staysClosed(t, a, "old name", filepath.Join(home, ".ssh", "id"))
			if !slices.Contains(a.closedIn(dir), keys) || !a.wide(dir) {
				t.Errorf("the agent does not hear what is closed: %q", a.closedIn(dir))
			}
			not, sorts := a.notLoose(w), a.sorts(dir)
			for p, want := range map[string]bool{keys: true, filepath.Join(keys, "id"): true, filepath.Join(dir, "x.txt"): false} {
				if not(p) != want {
					t.Errorf("%s stays out of the sandbox: not %v", p, want)
				}
				if (sorts.Closed(p) != "") != want {
					t.Errorf("%s stays out of GitHub: not %v", p, want)
				}
			}
		})
	}
}

// TestNoSearchAroundAClosedPlace: also after a yes to read a folder, a search in
// it does not go where it holds a closed place. Deeper it does.
func TestNoSearchAroundAClosedPlace(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	made(t, home, ".aws", "id")
	made(t, home, "notes", "x.txt")
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	atWork(a, dir, false)
	a.works.change("s", func(w *work) { w.Reads = []string{home} })
	for _, what := range []string{"Grep", "Glob"} {
		for p, want := range map[string]string{home: wire.No, filepath.Join(home, "notes"): wire.Yes, dir: wire.Yes} {
			if got := a.decide("s", agent.Action{What: what, Paths: []string{p}}); got != want {
				t.Errorf("%s in %s: %s, not %s", what, p, got, want)
			}
		}
	}
	// In its own folder the agent heard at its start what is closed.
	if err := a.LinkFolder(home); err != nil {
		t.Fatal(err)
	}
	atWork(a, home, false)
	if got := a.decide("s", agent.Action{What: "Grep", Paths: []string{home}}); got != wire.Yes {
		t.Errorf("a search in its own folder: %s", got)
	}
}

// TestDeletedWorkBehindALinkIsNoSignIn: what was deleted stays closed by both
// names too, but a folder around it does not count as one with sign-ins.
func TestDeletedWorkBehindALinkIsNoSignIn(t *testing.T) {
	for kind, link := range links() {
		t.Run(kind, func(t *testing.T) {
			a, home := newApp(t)
			other, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			made(t, other, "all", "deleted", "x.txt")
			work := filepath.Join(home, "work")
			link(t, filepath.Join(other, "all"), work)
			a.keep(func(c *Config) { c.Deleted = []Deleted{{Dir: filepath.Join(work, "deleted")}} })
			if !shuts(a.closed(), filepath.Join(other, "all", "deleted", "x.txt")) {
				t.Error("what was deleted is open by its real name")
			}
			for _, dir := range []string{other, filepath.Join(other, "all"), work} {
				if a.wide(dir) {
					t.Errorf("%s counts as one with sign-ins", dir)
				}
			}
		})
	}
}
