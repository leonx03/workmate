package git

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// shifted is a repository with a copy of a session in it that holds work in each state: in
// a commit, staged, changed and new.
type shifted struct {
	t              *testing.T
	home, top, own string
	was            string
}

func newShifted(t *testing.T) *shifted {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	x := &shifted{t: t, home: home, top: filepath.Join(home, "shop")}
	begin(t, x.top)
	x.own = filepath.Join(x.top, Dir, "one")
	x.copy(x.own, "workmate/one")
	x.was = busy(t, x.own, "one")
	return x
}

// busy gives a copy work in each state, and tells what it holds then.
func busy(t *testing.T, dir, who string) string {
	t.Helper()
	write(t, filepath.Join(dir, "b.txt"), "in a commit")
	in(t, dir, "add", ".")
	in(t, dir, "commit", "-q", "-m", "second of "+who)
	write(t, filepath.Join(dir, "c.txt"), "staged by "+who)
	in(t, dir, "add", ".")
	write(t, filepath.Join(dir, "a.txt"), "changed")
	write(t, filepath.Join(dir, "d.txt"), "new")
	return holding(t, dir)
}

// knows is what Workmate knows if these are all copies that it has.
func knows(at ...string) func() Known { return func() Known { return Known{At: at} } }

func begin(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	in(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "a.txt"), "first")
	in(t, dir, "add", ".")
	in(t, dir, "commit", "-q", "-m", "first")
}

func (x *shifted) copy(path, branch string, known ...string) {
	x.t.Helper()
	if got, err := Worktree(x.t.Context(), x.top, path, branch, knows(known...)); err != nil || got != branch {
		x.t.Fatalf("a copy at %s: %q %v", path, got, err)
	}
}

// holding is all that a copy holds: its commit, its branch, and each file that is in none.
func holding(t *testing.T, dir string) string {
	t.Helper()
	out := in(t, dir, "log", "--format=%H") + in(t, dir, "symbolic-ref", "HEAD") + "\n" + in(t, dir, "status", "--porcelain", "--untracked-files=all") + "\n" + in(t, dir, "ls-files", "--stage")
	for _, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		out += "\n" + name + ": " + string(b)
	}
	return out
}

func shift(t *testing.T, from, to string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := move(from, to); err != nil {
		t.Fatal(err)
	}
}

// broken reports whether git in a folder does not work.
func broken(t *testing.T, dir string) bool {
	_, err := run(t.Context(), dir, "rev-parse", "HEAD")
	return err != nil
}

func (x *shifted) places() (out []string) {
	x.t.Helper()
	top, list, err := Copies(x.t.Context(), x.top)
	if err != nil || filepath.Clean(top) != x.top {
		x.t.Fatalf("the repository is at %q, want %q: %v", top, x.top, err)
	}
	for _, c := range list {
		rel, err := filepath.Rel(x.home, c.Path)
		if err != nil {
			x.t.Fatal(err)
		}
		if rel = filepath.ToSlash(rel) + " " + c.Branch; c.Gone {
			rel += " gone"
		}
		out = append(out, rel)
	}
	slices.Sort(out)
	return out
}

func (x *shifted) lists(want ...string) {
	x.t.Helper()
	if got := x.places(); !slices.Equal(got, want) {
		x.t.Errorf("the copies are %q, want %q", got, want)
	}
}

func TestACopySurvivesAnotherPlace(t *testing.T) {
	t.Parallel()
	for name, to := range map[string]func(x *shifted){
		"with its repository": func(x *shifted) {
			shift(x.t, x.top, filepath.Join(x.home, "deeper", "store"))
			x.top = filepath.Join(x.home, "deeper", "store")
			x.own = filepath.Join(x.top, Dir, "one")
		},
		"alone": func(x *shifted) {
			shift(x.t, x.own, filepath.Join(x.home, "beside", "one"))
			x.own = filepath.Join(x.home, "beside", "one")
		},
		"only its repository": func(x *shifted) {
			x.own = filepath.Join(x.home, "beside", "one")
			os.MkdirAll(filepath.Dir(x.own), 0o755)
			in(x.t, x.top, "worktree", "move", filepath.Join(x.top, Dir, "one"), x.own)
			shift(x.t, x.top, filepath.Join(x.home, "store"))
			x.top = filepath.Join(x.home, "store")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newShifted(t)
			x.lists("shop/.workmate/one workmate/one")
			to(x)
			for range 2 { // the second time there is nothing left to do
				if err := Mend(t.Context(), x.top, nil, x.own); err != nil {
					t.Fatal(err)
				}
				if got := holding(t, x.own); got != x.was {
					t.Errorf("the copy holds\n%s\nand it was\n%s", got, x.was)
				}
			}
			rel, _ := filepath.Rel(x.home, x.own)
			x.lists(filepath.ToSlash(rel) + " workmate/one")
			in(t, x.top, "worktree", "prune")
			if broken(t, x.own) {
				t.Error("git still forgets it")
			}
			if err := Remove(t.Context(), x.top, x.own, "workmate/one", nil); err != ErrWork {
				t.Errorf("work in it that is nowhere else: %v", err)
			}
		})
	}
}

func TestANewCopyForgetsNoneThatMoved(t *testing.T) {
	t.Parallel()
	for name, next := range map[string]func(x *shifted){
		"a new copy": func(x *shifted) { x.copy(filepath.Join(x.top, Dir, "two"), "workmate/two", x.own) },
		"one that was removed": func(x *shifted) {
			if err := Remove(x.t.Context(), x.top, filepath.Join(x.top, Dir, "two"), "workmate/two", knows(x.own)); err != nil {
				x.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newShifted(t)
			shift(t, x.top, filepath.Join(x.home, "store"))
			x.top = filepath.Join(x.home, "store")
			x.own = filepath.Join(x.top, Dir, "one")
			x.lists("shop/.workmate/one workmate/one gone")
			next(x)
			if got := holding(t, x.own); got != x.was {
				t.Errorf("the copy holds\n%s\nand it was\n%s", got, x.was)
			}
		})
	}
}

func TestACopyOfAPerson(t *testing.T) {
	t.Parallel()
	x := newShifted(t)
	inside, outside := filepath.Join(x.top, "mine"), filepath.Join(x.home, "elsewhere", "mine")
	in(t, x.top, "worktree", "add", "-q", "-b", "inside", inside)
	in(t, x.top, "worktree", "add", "-q", "-b", "outside", outside)
	_, list, err := Copies(t.Context(), x.top)
	if err != nil || len(list) != 3 {
		t.Fatal(list, err)
	}
	was := x.top
	shift(t, x.top, filepath.Join(x.home, "store"))
	x.top = filepath.Join(x.home, "store")
	at := []string{}
	for _, c := range list {
		if rel, err := filepath.Rel(was, c.Path); err == nil && filepath.IsLocal(rel) {
			c.Path = filepath.Join(x.top, rel)
		}
		at = append(at, c.Path)
	}
	if err := Mend(t.Context(), x.top, nil, at...); err != nil {
		t.Fatal(err)
	}
	x.lists("elsewhere/mine outside", "store/.workmate/one workmate/one", "store/mine inside")
	for _, dir := range at {
		if broken(t, dir) {
			t.Errorf("git does not work in %s", dir)
		}
	}
}

func TestACopyThatIsReallyGone(t *testing.T) {
	t.Parallel()
	x := newShifted(t)
	shift(t, x.top, filepath.Join(x.home, "store"))
	x.top = filepath.Join(x.home, "store")
	x.own = filepath.Join(x.top, Dir, "one")
	if err := os.RemoveAll(x.own); err != nil {
		t.Fatal(err)
	}
	if err := Mend(t.Context(), x.top, nil, x.own); err != nil {
		t.Errorf("there is nothing to mend: %v", err)
	}
	x.copy(x.own, "workmate/one", x.own) // it goes on with its branch
	if b, _ := os.ReadFile(filepath.Join(x.own, "b.txt")); string(b) != "in a commit" {
		t.Errorf("its commits are not there: %q", b)
	}
	x.lists("store/.workmate/one workmate/one")
}

func TestNoCopies(t *testing.T) {
	t.Parallel()
	x := &shifted{t: t}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	x.home, x.top = home, filepath.Join(home, "empty")
	os.Mkdir(x.top, 0o755)
	in(t, x.top, "init", "-q")
	x.lists()
	shift(t, x.top, filepath.Join(x.home, "other"))
	x.top = filepath.Join(x.home, "other")
	x.lists()
	if err := Mend(t.Context(), x.top, nil, filepath.Join(x.top, Dir, "one")); err != nil {
		t.Errorf("a repository without commits: %v", err)
	}
	if _, _, err := Copies(t.Context(), x.home); err == nil {
		t.Error("a folder without git has copies")
	}
}

// At the old place there can be another repository meanwhile, with a copy at the same place
// and by the same name. Those stay as they are.
func TestMendingLeavesTheOldPlaceAlone(t *testing.T) {
	t.Parallel()
	x := newShifted(t)
	in(t, x.top, "worktree", "add", "-q", "-b", "mine", filepath.Join(x.top, "mine"))
	old := x.top
	shift(t, x.top, filepath.Join(x.home, "store"))
	x.top = filepath.Join(x.home, "store")
	x.own = filepath.Join(x.top, Dir, "one")
	begin(t, old)
	in(t, old, "commit", "-q", "--allow-empty", "-m", "another one")
	in(t, old, "worktree", "add", "-q", "-b", "workmate/one", filepath.Join(old, Dir, "one"))
	in(t, old, "worktree", "add", "-q", "-b", "mine", filepath.Join(old, "mine"))

	if err := Mend(t.Context(), x.top, nil, x.own); err != nil { // not told of the other one
		t.Fatal(err)
	}
	if got := holding(t, x.own); got != x.was {
		t.Errorf("the copy holds\n%s\nand it was\n%s", got, x.was)
	}
	for _, dir := range []string{filepath.Join(old, Dir, "one"), filepath.Join(old, "mine")} {
		if got := in(t, dir, "log", "-1", "--format=%s"); got != "another one" {
			t.Errorf("%s is of the repository that moved now: its last commit is %q", dir, got)
		}
		if !sound(dir) {
			t.Errorf("%s is broken", dir)
		}
	}
}

// What stands in a copy can be written by an agent.
func TestACopyTakesNoOtherOne(t *testing.T) {
	t.Parallel()
	x := newShifted(t)
	two := filepath.Join(x.top, Dir, "two")
	x.copy(two, "workmate/two")
	link := filepath.Join(two, ".git")
	for name, text := range map[string]string{
		"that of another copy":  "gitdir: " + filepath.ToSlash(filepath.Join(x.top, ".git", "worktrees", "one")),
		"one that is not there": "gitdir: " + filepath.ToSlash(filepath.Join(x.top, ".git", "worktrees", "three")),
		"the repository":        "gitdir: " + filepath.ToSlash(filepath.Join(x.top, ".git")),
		"a way out":             "gitdir: worktrees/..",
		"nothing":               "",
	} {
		write(t, link, text+"\n")
		if err := Mend(t.Context(), x.top, nil, two); err == nil {
			t.Errorf("%s: it was mended", name)
		}
		if b, _ := os.ReadFile(link); strings.TrimSpace(string(b)) != text {
			t.Errorf("%s: the copy says %q now", name, b)
		}
		if got := holding(t, x.own); got != x.was {
			t.Errorf("%s: the other copy holds\n%s\nand it was\n%s", name, got, x.was)
		}
	}
	os.Remove(link)
	os.Mkdir(link, 0o755) // a repository of its own
	if err := Mend(t.Context(), x.top, nil, two); err == nil {
		t.Error("a folder with its own repository was mended")
	}
	x.copy(filepath.Join(x.top, Dir, "three"), "workmate/three", x.own, two) // that holds nobody up

	// After a move the other copy is not at the place that git knows, so there it cannot be
	// seen that it is still there.
	for name, begins := range map[string]func(x *shifted, one, two string) error{
		"it is mended first": func(x *shifted, one, two string) error { return Mend(x.t.Context(), x.top, nil, two, one) },
		"it is mended last":  func(x *shifted, one, two string) error { return Mend(x.t.Context(), x.top, nil, one, two) },
		"before its turn":    func(x *shifted, one, two string) error { return Mend(x.t.Context(), x.top, knows(one, two), two) },
		"no turn":            func(x *shifted, one, two string) error { return errShared },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newShifted(t)
			two := filepath.Join(x.top, Dir, "two")
			x.copy(two, "workmate/two", x.own)
			was := busy(t, two, "two")
			right, _ := os.ReadFile(filepath.Join(two, ".git"))
			wrong, _ := os.ReadFile(filepath.Join(x.own, ".git"))
			write(t, filepath.Join(two, ".git"), string(wrong))
			shift(t, x.top, filepath.Join(x.home, "store"))
			x.top = filepath.Join(x.home, "store")
			x.own, two = filepath.Join(x.top, Dir, "one"), filepath.Join(x.top, Dir, "two")
			if err := begins(x, x.own, two); err == nil {
				t.Error("it was mended")
			}
			x.copy(filepath.Join(x.top, Dir, "three"), "workmate/three", x.own, two) // this one lets git clean up
			// Nothing of either is lost: with the right link both are as they were.
			write(t, filepath.Join(two, ".git"), string(right))
			if err := Mend(t.Context(), x.top, knows(x.own, two), x.own, two); err != nil {
				t.Fatal(err)
			}
			for dir, was := range map[string]string{x.own: x.was, two: was} {
				if got := holding(t, dir); got != was {
					t.Errorf("%s holds\n%s\nand it was\n%s", filepath.Base(dir), got, was)
				}
			}
		})
	}
}

// A copy can be in a folder that a person deleted, and that can be put back. Git does not
// see it at its place until then.
func TestACopyThatWaitsIsNotForgotten(t *testing.T) {
	t.Parallel()
	type waiting struct {
		*shifted
		known func() Known
		two   string // another copy, that somebody deleted by hand
	}
	forgotten := func(x waiting) {
		x.t.Helper()
		if slices.ContainsFunc(x.places(), func(p string) bool { return strings.HasSuffix(p, "workmate/two gone") }) {
			x.t.Errorf("the one that is really gone is still there: %q", x.places())
		}
	}
	for name, next := range map[string]func(x waiting){
		"a new copy": func(x waiting) {
			if _, err := Worktree(x.t.Context(), x.top, filepath.Join(x.top, Dir, "three"), "workmate/three", x.known); err != nil {
				x.t.Fatal(err)
			}
		},
		"a new copy, and nobody knows the one that waits": func(x waiting) {
			known := func() Known { return Known{Away: x.known().Away} }
			if _, err := Worktree(x.t.Context(), x.top, filepath.Join(x.top, Dir, "three"), "workmate/three", known); err != nil {
				x.t.Fatal(err)
			}
		},
		"one that is gone, made again": func(x waiting) {
			if got, err := Worktree(x.t.Context(), x.top, x.two, "workmate/two", x.known); err != nil || got != "workmate/two" {
				x.t.Fatal(got, err)
			}
			forgotten(x)
		},
		"one that is gone, with an empty folder there": func(x waiting) {
			os.Mkdir(x.two, 0o755)
			if got, err := Worktree(x.t.Context(), x.top, x.two, "workmate/two", x.known); err != nil || got != "workmate/two" {
				x.t.Fatal(got, err)
			}
		},
		"one that is gone, removed": func(x waiting) {
			if err := Remove(x.t.Context(), x.top, x.two, "workmate/two", x.known); err != nil {
				x.t.Fatal(err)
			}
			forgotten(x)
		},
		"the same one, made again": func(x waiting) {
			if _, err := Worktree(x.t.Context(), x.top, x.own, "workmate/one", x.known); err != errWaits {
				x.t.Errorf("it is made again: %v", err)
			}
		},
		"the same one, removed": func(x waiting) {
			if err := Remove(x.t.Context(), x.top, x.own, "workmate/one", x.known); err != errWaits {
				x.t.Errorf("it is removed: %v", err)
			}
		},
		"another one that says it is this one": func(x waiting) {
			three := filepath.Join(x.top, Dir, "three")
			for _, known := range []func() Known{x.known, func() Known { return Known{Away: x.known().Away} }} {
				if _, err := Worktree(x.t.Context(), x.top, three, "workmate/three", known); err != nil {
					x.t.Fatal(err)
				}
				link := filepath.Join(three, ".git")
				right, _ := os.ReadFile(link)
				write(x.t, link, "gitdir: "+filepath.ToSlash(filepath.Join(x.top, ".git", "worktrees", "one"))+"\n")
				if err := Mend(x.t.Context(), x.top, known, three); err == nil {
					x.t.Error("it was mended")
				}
				write(x.t, link, string(right))
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := waiting{shifted: newShifted(t)}
			x.two = filepath.Join(x.top, Dir, "two")
			x.copy(x.two, "workmate/two", x.own)
			deep, bin, outer := filepath.Join(x.home, "work", "deep"), filepath.Join(x.home, "work", "bin", "1"), filepath.Join(x.home, "bin", "2")
			own := filepath.Join(deep, Dir, "one")
			os.MkdirAll(filepath.Dir(own), 0o755)
			in(t, x.top, "worktree", "move", x.own, own)
			x.own = own
			x.known = func() Known {
				return Known{At: []string{x.own, x.two}, Away: []Waiting{{From: filepath.Join(x.home, "work"), To: filepath.Join(outer, "work")}, {From: deep, To: filepath.Join(bin, "deep")}}}
			}
			// First the folder itself, and then the one around it, with the first one in it.
			shift(t, deep, filepath.Join(bin, "deep"))
			shift(t, filepath.Join(x.home, "work"), filepath.Join(outer, "work"))
			if err := os.RemoveAll(x.two); err != nil {
				t.Fatal(err)
			}
			next(x)
			shift(t, filepath.Join(outer, "work"), filepath.Join(x.home, "work"))
			shift(t, filepath.Join(bin, "deep"), deep)
			if got := holding(t, x.own); got != x.was {
				t.Errorf("the copy holds\n%s\nand it was\n%s", got, x.was)
			}
		})
	}
}

// Once a deleted folder is removed for good, or is only still in the list, it holds nobody up.
func TestACopyWaitsNoLonger(t *testing.T) {
	t.Parallel()
	x := newShifted(t)
	known := func() Known {
		return Known{At: []string{x.own}, Away: []Waiting{{From: filepath.Join(x.top, Dir), To: filepath.Join(x.home, "bin", Dir)}}}
	}
	if err := os.RemoveAll(x.own); err != nil {
		t.Fatal(err)
	}
	if got, err := Worktree(t.Context(), x.top, x.own, "workmate/one", known); err != nil || got != "workmate/one" {
		t.Fatal(got, err)
	}
	if b, _ := os.ReadFile(filepath.Join(x.own, "b.txt")); string(b) != "in a commit" {
		t.Errorf("its commits are not there: %q", b)
	}
}
