package app

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// readAnswers gives the answers to reading and searching a path, and whether read_outside
// gives it. Nobody is there to ask, so a question is a no with other words.
func readAnswers(a *App, path string) (out [4]string) {
	for i, what := range []string{"Read", "Glob", "Grep"} {
		out[i] = a.decide("s", agent.Action{What: what, Paths: []string{path}})
	}
	in, _ := json.Marshal(map[string]string{"path": path, "reason": "x"})
	switch got := a.call("s", "", "read_outside", in); {
	case got.OK:
		out[3] = wire.Yes
	case strings.Contains(got.Text, "never read here"), strings.Contains(got.Text, "stays closed"):
		out[3] = wire.No
	default:
		out[3] = wire.Asks
	}
	return out
}

// inACopy is a session in its own copy of a linked folder: of all of it, or of a clone in it
// or in a folder around it. In what was copied are linked folders with rules of their own.
func inACopy(t *testing.T, how string, all bool) (a *App, clone, own string) {
	a, home := newApp(t)
	dir := folder(t, home, "a folder", "work")
	clone, own = dir, filepath.Join(dir, ".workmate", "one")
	switch how {
	case "a clone":
		clone, own = filepath.Join(dir, "shop"), filepath.Join(own, "shop")
	case "a clone around it":
		clone, own = filepath.Join(home, "a folder", "shop"), filepath.Join(own, "shop")
	}
	yes := wire.Rule{Use: wire.Yes, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}
	never, asks := yes, yes
	never.Use, asks.Use = wire.No, wire.Asks
	linked := map[string]wire.Rule{dir: yes}
	for x, r := range map[string]wire.Rule{"never": never, "asks": asks, "never/open": yes, "sub/never": never, "sub/asks": asks, "away": never} {
		made(t, clone, x, "x.txt")
		if x != "away" {
			made(t, own, x, "x.txt")
		}
		linked[filepath.Join(clone, x)] = r
	}
	for _, x := range []string{"", "sub", "neverland"} {
		made(t, clone, x, "x.txt")
		made(t, own, x, "x.txt")
	}
	made(t, own, "new", "x.txt")
	if how == "a clone around it" { // it asks there, and a person said yes to the copy
		linked[filepath.Dir(clone)] = asks
	}
	a.keep(func(c *Config) { // at once: each change of the setup looks at the disk again
		c.Chosen = true
		for p, r := range linked {
			f := wire.Folder{Path: p, Direct: true, Who: map[string]wire.Rule{"c": r}, Set: map[string][]string{"c": {wire.Who}}}
			if all && p == dir {
				f.Always = map[string][]string{"c": {kinds.Any, kinds.Auto}}
			}
			c.Folders = append(c.Folders, f)
		}
	})
	w := work{Folder: dir, Account: "c", Place: wire.Direct}
	a.works.change("s", func(x *work) {
		*x = w
		if x.Dir = own; how != "the folder" {
			x.Dir = filepath.Dir(own)
			x.Copies = []repoCopy{{Repo: "me/shop", Clone: clone, Dir: own}}
		}
	})
	return a, clone, own
}

// TestReadingInTheOwnCopy: a place in the copy of a session gets the same answer for reading
// as the same place in what was copied, for every tool that reads.
func TestReadingInTheOwnCopy(t *testing.T) {
	yes, no := [4]string{wire.Yes, wire.Yes, wire.Yes, wire.Yes}, [4]string{wire.No, wire.No, wire.No, wire.No}
	asks := [4]string{wire.No, wire.No, wire.No, wire.Asks}
	for _, how := range []string{"the folder", "a clone", "a clone around it"} {
		for _, all := range []bool{false, true} {
			t.Run(how+map[bool]string{true: ", all goes on"}[all], func(t *testing.T) {
				a, clone, own := inACopy(t, how, all)
				for at, want := range map[string][4]string{
					"": yes, "x.txt": yes, "sub": yes, "sub/x.txt": yes, "new/x.txt": yes, "neverland/x.txt": yes,
					"never": no, "never/x.txt": no, "never/new.txt": no, "sub/never/x.txt": no, "away/x.txt": no,
					"asks": asks, "asks/x.txt": asks, "sub/asks/x.txt": asks,
					"never/open": yes, "never/open/x.txt": yes,
				} {
					got := readAnswers(a, filepath.Join(own, filepath.FromSlash(at)))
					if strings.HasSuffix(at, "new.txt") || strings.HasPrefix(at, "away") { // not there
						if got[0] == wire.Yes || got[3] == wire.Yes {
							t.Errorf("%q: %q", at, got)
						}
						continue
					}
					if got != want {
						t.Errorf("%q: %q, want %q", at, got, want)
					}
					if in := readAnswers(a, filepath.Join(clone, filepath.FromSlash(at))); how != "a clone around it" && at != "new/x.txt" && in != want {
						t.Errorf("%q in what was copied: %q, want %q", at, in, want)
					}
				}
				w := a.works.get("s")
				if f := a.ruled(w, filepath.Join(own, "asks", "x.txt")); f == nil || f.Path != filepath.Join(clone, "asks") {
					t.Errorf("the question is about the rules of %v", f)
				}
			})
		}
	}
}

// TestReadingInTheOwnCopyByAnotherName: other capitals, a short name and a link lead to the
// same place.
func TestReadingInTheOwnCopyByAnotherName(t *testing.T) {
	a, clone, own := inACopy(t, "the folder", true)
	shut, open := filepath.Join(own, "never"), filepath.Join(own, "neverland")
	names := map[string]string{}
	if runtime.GOOS == "windows" {
		names["capitals"] = strings.ToUpper(shut)
		names["device"] = `\\?\` + shut
		if short := shortName(filepath.Join(own, "neverland")); short != "" && short != open {
			if got := readAnswers(a, filepath.Join(short, "x.txt")); got[0] != wire.Yes {
				t.Errorf("an open folder by its short name: %q", got)
			}
		}
		if short := shortName(shut); short != "" {
			names["short"] = short
		}
	}
	for kind, link := range links() {
		t.Run(kind, func(t *testing.T) {
			at := filepath.Join(own, "by "+kind)
			link(t, shut, at)
			names[kind] = at
			link(t, filepath.Dir(own), filepath.Join(clone, "around by "+kind))
			names[kind+" around it"] = filepath.Join(clone, "around by "+kind, filepath.Base(own), "never")
			link(t, filepath.Join(clone, "never"), filepath.Join(clone, "in "+kind))
			made(t, own, "in "+kind, "x.txt") // a folder here, and a link to a closed one there
			names[kind+" in what was copied"] = filepath.Join(own, "in "+kind)
		})
	}
	for name, at := range names {
		got := readAnswers(a, filepath.Join(at, "x.txt"))
		if strings.HasPrefix(at, `\\`) { // read_outside takes no such path
			got[3] = wire.No
		}
		if slices.Contains(got[:], wire.Yes) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// TestAYesForReadingInTheOwnCopy: one for what was copied counts in the copy too, and none
// goes over never.
func TestAYesForReadingInTheOwnCopy(t *testing.T) {
	a, clone, own := inACopy(t, "the folder", false)
	for _, root := range []string{clone, own} {
		a.works.change("s", func(w *work) { w.Reads = []string{filepath.Join(root, "asks"), filepath.Join(root, "never")} })
		if got := readAnswers(a, filepath.Join(own, "asks", "x.txt")); got != [4]string{wire.Yes, wire.Yes, wire.Yes, wire.Yes} {
			t.Errorf("after a yes: %q", got)
		}
		if got := readAnswers(a, filepath.Join(own, "never", "x.txt")); got != [4]string{wire.No, wire.No, wire.No, wire.No} {
			t.Errorf("after a yes, where it is never: %q", got)
		}
	}
}

// TestSignInsInTheOwnCopy: what is closed in a linked folder is so in the copy of it.
func TestSignInsInTheOwnCopy(t *testing.T) {
	for _, all := range []bool{false, true} {
		a, home := newApp(t)
		own := folder(t, home, ".workmate", "one")
		made(t, home, ".aws", "x.txt")
		made(t, own, ".aws", "x.txt")
		made(t, own, "x.txt")
		if err := a.LinkFolder(home); err != nil {
			t.Fatal(err)
		}
		atWork(a, home, all)
		a.works.change("s", func(w *work) { w.Dir = own })
		if got := readAnswers(a, filepath.Join(own, ".aws", "x.txt")); got != [4]string{wire.No, wire.No, wire.No, wire.No} {
			t.Errorf("closed, all goes on %v: %q", all, got)
		}
		if got := a.decide("s", agent.Action{What: wire.Write, Paths: []string{filepath.Join(own, ".aws", "x.txt")}}); got != wire.No {
			t.Errorf("changing what is closed, all goes on %v: %s", all, got)
		}
		if got := readAnswers(a, filepath.Join(own, "x.txt")); got[0] != wire.Yes || got[3] != wire.Yes {
			t.Errorf("open, all goes on %v: %q", all, got)
		}
	}
}

// ofAnother makes the copy of session s that of another one, and gives s a copy of its own.
func ofAnother(t *testing.T, a *App) {
	was := a.works.get("s")
	a.works.change("other", func(w *work) { *w = was })
	mine := folder(t, was.Folder, ".workmate", "mine")
	a.works.change("s", func(w *work) { w.Dir, w.Copies = mine, nil })
}

// TestReadingInTheCopyOfAnotherSession: it goes by the same rules. A search from above a closed
// place is refused, because the agent did not hear of that one.
func TestReadingInTheCopyOfAnotherSession(t *testing.T) {
	yes, no := [4]string{wire.Yes, wire.Yes, wire.Yes, wire.Yes}, [4]string{wire.No, wire.No, wire.No, wire.No}
	asks, above := [4]string{wire.No, wire.No, wire.No, wire.Asks}, [4]string{wire.Yes, wire.No, wire.No, wire.Yes}
	for _, how := range []string{"the folder", "a clone"} {
		for _, all := range []bool{false, true} {
			a, _, other := inACopy(t, how, all)
			ofAnother(t, a)
			for at, want := range map[string][4]string{
				"": above, "sub": above, "x.txt": yes, "new": yes, "neverland": yes, "never/open": yes,
				"never": no, "never/x.txt": no, "sub/never/x.txt": no, "asks": asks, "sub/asks/x.txt": asks,
			} {
				if got := readAnswers(a, filepath.Join(other, filepath.FromSlash(at))); got != want {
					t.Errorf("%s, all goes on %v, %q: %q, want %q", how, all, at, got, want)
				}
			}
		}
	}
}

// TestASearchFromAboveAClosedPlace: a yes for a folder that asks opens it for a search too, but
// not if there is a closed place in it.
func TestASearchFromAboveAClosedPlace(t *testing.T) {
	a, clone, own := inACopy(t, "the folder", true)
	a.keep(func(c *Config) {
		f := *rights.Find(c.Folders, filepath.Join(clone, "never"))
		f.Path = filepath.Join(clone, "asks", "never")
		c.Folders = append(c.Folders, f)
	})
	a.works.change("s", func(w *work) {
		w.Allow = []string{"c " + kinds.Folder + filepath.Join(clone, "asks"), "c " + kinds.Folder + filepath.Join(clone, "sub", "asks")}
	})
	for _, root := range []string{clone, own} {
		made(t, root, "asks", "never", "x.txt")
		for at, want := range map[string][4]string{
			"asks": {wire.Yes, wire.No, wire.No, wire.Yes}, "asks/x.txt": {wire.Yes, wire.Yes, wire.Yes, wire.Yes},
			"asks/never": {wire.No, wire.No, wire.No, wire.No}, "sub/asks": {wire.Yes, wire.Yes, wire.Yes, wire.Yes},
		} {
			if got := readAnswers(a, filepath.Join(root, filepath.FromSlash(at))); got != want {
				t.Errorf("%s in %s: %q, want %q", at, root, got, want)
			}
		}
	}
}

// TestChangesAndCommandsInACopy: who may work in a folder counts for its place in the copy, for
// changing files and for a command that names it. Other rules of it are not about a copy.
func TestChangesAndCommandsInACopy(t *testing.T) {
	for _, how := range []string{"the folder", "a clone", "a clone around it"} {
		for _, all := range []bool{false, true} {
			for _, mine := range []bool{true, false} {
				if !mine && how == "a clone around it" {
					continue // the folder around it asks there
				}
				a, clone, dir := inACopy(t, how, all)
				a.keep(func(c *Config) { // as files there are only read
					f := rights.Find(c.Folders, filepath.Join(clone, "never", "open"))
					r := f.Who["c"]
					r.Write = wire.No
					f.Who["c"] = r
				})
				if !mine {
					ofAnother(t, a)
				}
				change := func(at string) string {
					return a.decide("s", agent.Action{What: wire.Write, Paths: []string{filepath.Join(dir, filepath.FromSlash(at))}})
				}
				run := func(at string) agent.Action {
					return agent.Action{What: wire.Run, Command: "cat '" + slash(dir, at) + "'"}
				}
				free, goes := wire.Asks, wire.Asks // what a place without rules gets
				if all {
					goes = wire.Yes
				}
				if all || mine {
					free = wire.Yes
				}
				check := func(what string, want map[string][2]string) {
					t.Helper()
					for at, x := range want {
						if got := [2]string{change(at), a.decide("s", run(at))}; got != x {
							t.Errorf("%s, all goes on %v, its own %v, %s%s: %q, want %q", how, all, mine, at, what, got, x)
						}
					}
				}
				never, asks, open := [2]string{wire.No, wire.No}, [2]string{wire.Asks, wire.Asks}, [2]string{free, goes}
				check("", map[string][2]string{
					"never/x.txt": never, "never/new.txt": never, "sub/never/x.txt": never, "asks/x.txt": asks, "sub/asks/x.txt": asks,
					"x.txt": open, "sub/x.txt": open, "new/x.txt": open, "neverland/x.txt": open, "never/open/x.txt": open,
				})
				if why := a.why("s", agent.Action{What: wire.Write, Paths: []string{filepath.Join(dir, "asks", "x.txt")}}); !strings.Contains(why, filepath.Join(clone, "asks")) {
					t.Errorf("%s: the question says %q", how, why)
				}
				if got := a.decide("s", agent.Action{What: wire.Run, Command: "cd '" + slash(dir, "never") + "' && ls"}); got != wire.No {
					t.Errorf("%s: a command that goes there: %s", how, got)
				}
				if all { // a yes for the folder, for the session
					later := a.kindsOf("s", run("asks/x.txt"))
					if !slices.Equal(later, []string{kinds.Folder + filepath.Join(clone, "asks")}) {
						t.Errorf("%s: what can be approved is %q", how, later)
					}
					a.works.change("s", func(w *work) { w.Allow = []string{"c " + later[0]} })
					check(", after a yes", map[string][2]string{"asks/x.txt": open, "sub/asks/x.txt": asks, "never/x.txt": never})
				} else if mine { // a yes for the kind of command is not one for the folder
					ks := a.kindsOf("s", run("x.txt"))
					if len(ks) == 0 {
						t.Fatal("this command has no kind")
					}
					a.works.change("s", func(w *work) { w.Allow = []string{"c " + ks[0], "c " + kinds.Write} })
					check(", with a yes for the kind", map[string][2]string{"x.txt": {wire.Yes, wire.Yes}, "asks/x.txt": asks, "never/x.txt": never})
				}
			}
		}
	}
}
