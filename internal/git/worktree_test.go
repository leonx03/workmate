package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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

// tryMoving is Moving for a test that runs beside others. Those are at work on copies too, of other
// repositories, and on a busy computer together for longer than Moving tries. So it asks again, as
// a person would. See TestMovingDoesNotWaitWithoutEnd for the limit itself.
func tryMoving(t *testing.T, f func() error) (err error) {
	t.Helper()
	for end := time.Now().Add(2 * time.Minute); ; {
		if err = Moving(f); !errors.Is(err, ErrBusy) || time.Now().After(end) {
			return err
		}
	}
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

// A folder gets another place while Workmate does not know all copies in it: the session of one
// was deleted, or a person made it. Git has to hear the new place of each, also of one that waits
// in a deleted folder, or the next new copy makes it forget them.
func TestMovedTellsGitOfEachCopy(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		inner bool // the repository is in the folder that moves too
		waits bool // the copy is in a deleted folder then
	}{
		{"only the copy", false, false}, {"with its repository", true, false},
		{"only the copy, and it waits", false, true}, {"with its repository, and it waits", true, true},
	} {
		for _, relative := range []bool{false, true} {
			t.Run(fmt.Sprint(c.name, ", relative ", relative), func(t *testing.T) {
				t.Parallel()
				x := newShifted(t)
				from, to := filepath.Join(x.home, "work"), filepath.Join(x.home, "job")
				if c.inner {
					top := filepath.Join(from, "shop")
					shift(t, x.top, top)
					x.top, x.own = top, filepath.Join(top, Dir, "one")
					if err := Mend(t.Context(), x.top, knows(x.own), x.own); err != nil {
						t.Fatal(err)
					}
				}
				deep := filepath.Join(from, "deep")
				own := filepath.Join(deep, Dir, "one")
				if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
					t.Fatal(err)
				}
				in(t, x.top, "worktree", "move", x.own, own)
				if relative { // as a newer git can write them
					entry := filepath.Join(x.top, ".git", "worktrees", "one")
					for file, names := range map[string]string{filepath.Join(own, ".git"): entry, filepath.Join(entry, "gitdir"): filepath.Join(own, ".git")} {
						rel, err := filepath.Rel(filepath.Dir(file), names)
						if err != nil {
							t.Fatal(err)
						}
						if rel = filepath.ToSlash(rel); names == entry {
							rel = "gitdir: " + rel
						}
						write(t, file, rel+"\n")
					}
				}
				bin := filepath.Join(from, Dir, "deleted", "1", "deep")
				if c.waits {
					shift(t, deep, bin)
				}
				now := func(path string) string { return strings.Replace(path, from, to, 1) }
				known := func() Known { return Known{} } // it is nobody's
				if c.waits {
					known = func() Known { return Known{Away: []Waiting{{From: now(deep), To: now(bin)}}} }
				}
				shift(t, from, to)
				top := now(x.top)
				if err := tryMoving(t, func() error { return Moved(t.Context(), top, from, to, known) }); err != nil {
					t.Fatal(err)
				}
				files := func() (out string) {
					for _, dir := range []string{now(own), now(bin) + strings.TrimPrefix(own, deep)} {
						b, _ := os.ReadFile(filepath.Join(dir, ".git"))
						out += string(b) + "\n"
					}
					b, _ := os.ReadFile(filepath.Join(top, ".git", "worktrees", "one", "gitdir"))
					return out + string(b)
				}
				was := files()
				if err := tryMoving(t, func() error { return Moved(t.Context(), top, from, to, known) }); err != nil || files() != was {
					t.Errorf("a second time it is\n%s\nand it was\n%s\n%v", files(), was, err)
				}
				if _, err := Worktree(t.Context(), top, filepath.Join(top, Dir, "next"), "workmate/next", known); err != nil {
					t.Fatal(err)
				}
				if c.waits {
					shift(t, now(bin), now(deep))
				}
				if broken(t, now(own)) {
					t.Fatal("git does not work in it")
				}
				if got := holding(t, now(own)); got != x.was {
					t.Errorf("the copy holds\n%s\nand it was\n%s", got, x.was)
				}
			})
		}
	}
}

// A copy that Workmate knows says that it is another one, that nobody knows. After a move it
// does not get what git keeps of that.
func TestMovedGivesNoCopyToAnotherOne(t *testing.T) {
	t.Parallel()
	x := newShifted(t)
	two := filepath.Join(x.top, Dir, "two")
	x.copy(two, "workmate/two", x.own)
	write(t, filepath.Join(two, ".git"), "gitdir: "+filepath.ToSlash(filepath.Join(x.top, ".git", "worktrees", "one"))+"\n")
	top := filepath.Join(x.home, "store")
	own, other := filepath.Join(top, Dir, "one"), filepath.Join(top, Dir, "two")
	shift(t, x.top, top)
	if err := tryMoving(t, func() error { return Moved(t.Context(), top, x.top, top, knows(other)) }); err != nil {
		t.Fatal(err)
	}
	if err := Mend(t.Context(), top, knows(other), other); err == nil {
		t.Error("it is mended")
	}
	if got := holding(t, own); got != x.was {
		t.Errorf("the copy holds\n%s\nand it was\n%s", got, x.was)
	}
}

// The repository got another place, and the copy of a session is really gone. Git still has it
// at the old place, and as long as it has, the session gets no new one.
func TestACopyThatIsGoneGetsItsBranchBack(t *testing.T) {
	t.Parallel()
	for name, keeps := range map[string]func(t *testing.T, x *shifted, two string) (known Known, whole bool){
		"another one waits": func(t *testing.T, x *shifted, two string) (Known, bool) {
			bin := filepath.Join(x.home, "bin")
			shift(t, two, filepath.Join(bin, "two"))
			return Known{At: []string{two}, Away: []Waiting{{From: two, To: filepath.Join(bin, "two")}}}, false
		},
		"another one stays broken": func(t *testing.T, x *shifted, two string) (Known, bool) {
			if err := os.Remove(filepath.Join(two, ".git")); err != nil {
				t.Fatal(err)
			}
			in(t, two, "init", "-q")
			return Known{At: []string{two}}, false
		},
		"all others are in order": func(t *testing.T, x *shifted, two string) (Known, bool) { return Known{At: []string{two}}, true },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newShifted(t)
			x.copy(filepath.Join(x.top, Dir, "two"), "workmate/two", x.own)
			top := filepath.Join(x.home, "store")
			shift(t, x.top, top)
			own, two := filepath.Join(top, Dir, "one"), filepath.Join(top, Dir, "two")
			if err := Mend(t.Context(), top, knows(own, two), two); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(own); err != nil {
				t.Fatal(err)
			}
			known, whole := keeps(t, &shifted{t: t, home: x.home, top: top}, two)
			known.At = append(known.At, own)
			if got, err := Worktree(t.Context(), top, own, "workmate/one", func() Known { return known }); err != nil || got != "workmate/one" {
				t.Fatalf("the session is stuck: %q %v", got, err)
			}
			if b, _ := os.ReadFile(filepath.Join(own, "b.txt")); string(b) != "in a commit" {
				t.Errorf("its commits are not there: %q", b)
			}
			if whole && broken(t, two) {
				t.Error("the other one is broken")
			}
			if list, err := kept(filepath.Join(top, ".git")); err != nil || len(list) != 2 {
				t.Errorf("git keeps %+v %v", list, err)
			}
		})
	}
}

// Who has the branch that a session asks for, and is still there, waits or is locked, keeps it.
// The session hears which one that is.
func TestTheBranchOfACopyThatIsNotGone(t *testing.T) {
	t.Parallel()
	for name, do := range map[string]func(t *testing.T, x *shifted) (Known, string){
		"it is there": func(t *testing.T, x *shifted) (Known, string) { return Known{}, x.own },
		"it waits": func(t *testing.T, x *shifted) (Known, string) {
			now := filepath.Join(x.home, "bin", "one")
			shift(t, x.own, now)
			return Known{Away: []Waiting{{From: x.own, To: now}}}, now
		},
		"it is locked, and its disk is away": func(t *testing.T, x *shifted) (Known, string) {
			in(t, x.top, "worktree", "lock", x.own)
			shift(t, x.own, filepath.Join(x.home, "away"))
			return Known{}, x.own
		},
		"it is known, and got another place": func(t *testing.T, x *shifted) (Known, string) {
			now := filepath.Join(x.home, "now", "one")
			shift(t, x.own, now)
			// One more says that it is the same, so neither of them is mended.
			same := filepath.Join(x.home, "same")
			if err := os.MkdirAll(same, 0o755); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(filepath.Join(now, ".git"))
			write(t, filepath.Join(same, ".git"), string(b))
			return Known{At: []string{now, same}}, now
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newShifted(t)
			known, at := do(t, x)
			_, err := Worktree(t.Context(), x.top, filepath.Join(x.top, Dir, "other"), "workmate/one", func() Known { return known })
			if err == nil || !strings.Contains(err.Error(), at) || !strings.Contains(err.Error(), "try again") {
				t.Errorf("it says %v, and not %s", err, at)
			}
			if at != x.own {
				shift(t, at, x.own)
			} else if away := filepath.Join(x.home, "away"); broken(t, x.own) {
				shift(t, away, x.own)
			}
			if got := holding(t, x.own); got != x.was {
				t.Errorf("the copy holds\n%s\nand it was\n%s", got, x.was)
			}
		})
	}
}

// Git can take minutes for a large copy. Who wants to give a folder another place then hears
// that, and nobody else waits for it meanwhile.
func TestMovingDoesNotWaitWithoutEnd(t *testing.T) {
	x := newShifted(t)
	other := filepath.Join(x.home, "other")
	begin(t, other)
	asks, goes := make(chan struct{}), make(chan struct{})
	slow, moves := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := Worktree(t.Context(), x.top, filepath.Join(x.top, Dir, "slow"), "workmate/slow", func() Known { close(asks); <-goes; return Known{At: []string{x.own}} })
		slow <- err
	}()
	<-asks
	go func() { moves <- Moving(func() error { return errors.New("it moved") }) }()
	time.Sleep(100 * time.Millisecond) // it tries now
	next := make(chan error, 1)
	go func() {
		_, err := Worktree(t.Context(), other, filepath.Join(other, Dir, "next"), "workmate/next", knows())
		next <- err
	}()
	for what, c := range map[string]struct {
		done chan error
		want error
	}{"a copy in another repository": {next, nil}, "the folder": {moves, ErrBusy}} {
		select {
		case err := <-c.done:
			if err != c.want {
				t.Errorf("%s: %v", what, err)
			}
		case <-time.After(movingTime + 10*time.Second):
			t.Errorf("%s waits without an end", what)
		}
	}
	close(goes)
	if err := <-slow; err != nil {
		t.Error(err)
	}
	if err := Moving(func() error { return nil }); err != nil {
		t.Errorf("after it: %v", err)
	}
}

// A deleted repository can wait that had the new name, or the old one, before. It is another one
// than the repository that moved, and both keep their own copies.
func TestMovedKnowsWhichRepositoryMoved(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		had   string // the place of the deleted one
		known bool   // Workmate knows the copy of the one that moved
	}{
		"the new name, and its copy is known":     {"store", true},
		"the new name, and nobody knows its copy": {"store", false},
		"the old name, and its copy is known":     {"shop", true},
		"the old name, and nobody knows its copy": {"shop", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newShifted(t)
			from, to, bin := x.top, filepath.Join(x.home, "store"), filepath.Join(x.home, "bin", c.had)
			// The deleted one has a copy with the same name, with work of its own.
			aside := filepath.Join(x.home, "aside")
			shift(t, from, aside)
			gone := filepath.Join(x.home, c.had)
			begin(t, gone)
			old := &shifted{t: t, home: x.home, top: gone, own: filepath.Join(gone, Dir, "one")}
			old.copy(old.own, "workmate/one")
			was := busy(t, old.own, "the deleted one")
			shift(t, gone, bin)
			shift(t, aside, from)

			shift(t, from, to)
			own := filepath.Join(to, Dir, "one")
			known := Known{Away: []Waiting{{From: to, To: bin}}} // as the app writes it then
			if c.known {
				known.At = []string{own}
			}
			ask := func() Known { return known }
			if err := tryMoving(t, func() error { return Moved(t.Context(), to, from, to, ask) }); err != nil {
				t.Fatal(err)
			}
			if !sound(own) {
				t.Error("git does not know the copy of the one that moved")
			}
			if _, err := Worktree(t.Context(), to, filepath.Join(to, Dir, "next"), "workmate/next", ask); err != nil {
				t.Fatal(err)
			}
			if got := holding(t, own); got != x.was {
				t.Errorf("the copy holds\n%s\nand it was\n%s", got, x.was)
			}
			shift(t, to, aside)
			shift(t, bin, to) // the deleted one is put back
			if err := Mend(t.Context(), to, knows(own), own); err != nil {
				t.Fatal(err)
			}
			if got := holding(t, own); got != was {
				t.Errorf("the copy of the deleted one holds\n%s\nand it was\n%s", got, was)
			}
		})
	}
}

// Without a repository in a folder itself git takes the one around it. That one is not asked for,
// so nothing changes in it, and who asks hears that.
func TestTheRepositoryAroundAFolderIsAnotherOne(t *testing.T) {
	t.Parallel()
	for name, inside := range map[string]func(t *testing.T, dir string){
		"nothing is there": func(t *testing.T, dir string) {},
		"it is broken": func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newShifted(t)
			from, to := filepath.Join(x.top, "from"), filepath.Join(x.top, "to")
			if err := os.MkdirAll(to, 0o755); err != nil {
				t.Fatal(err)
			}
			inside(t, to)
			// Its copy is in the folder that moves, so by its place it is one to be told.
			own := filepath.Join(to, "one")
			in(t, x.top, "worktree", "move", x.own, own)
			entry := filepath.Join(x.top, ".git", "worktrees", "one", "gitdir")
			write(t, entry, filepath.ToSlash(filepath.Join(from, "one", ".git"))+"\n")
			files := func() string {
				a, _ := os.ReadFile(entry)
				b, _ := os.ReadFile(filepath.Join(own, ".git"))
				c, _ := os.ReadFile(filepath.Join(x.top, ".git", "info", "exclude"))
				return string(a) + string(b) + string(c)
			}
			was := files()
			if err := tryMoving(t, func() error { return Moved(t.Context(), to, from, to, nil) }); !errors.Is(err, errNoTop) {
				t.Errorf("moved: %v", err)
			}
			if err := Mend(t.Context(), to, nil, own); !errors.Is(err, errNoTop) {
				t.Errorf("mended: %v", err)
			}
			if _, err := Worktree(t.Context(), to, filepath.Join(to, "two"), "workmate/two", nil); !errors.Is(err, errNoTop) {
				t.Errorf("a new copy: %v", err)
			}
			if files() != was {
				t.Errorf("it is\n%s\nand it was\n%s", files(), was)
			}
			write(t, entry, filepath.ToSlash(filepath.Join(own, ".git"))+"\n")
			if got := holding(t, own); got != x.was {
				t.Errorf("the copy holds\n%s\nand it was\n%s", got, x.was)
			}
		})
	}
}

// A copy of another repository, that got another place, does not become one of this repository
// because both have a copy with that name.
func TestACopyOfAnotherRepositoryIsNotMended(t *testing.T) {
	t.Parallel()
	x := newShifted(t)
	other := filepath.Join(x.home, "other")
	begin(t, other)
	in(t, other, "worktree", "add", "-q", "-b", "workmate/one", filepath.Join(other, "one"))
	was := busy(t, filepath.Join(other, "one"), "other")
	strange := filepath.Join(x.home, "strange")
	shift(t, filepath.Join(other, "one"), strange)
	if err := os.RemoveAll(x.own); err != nil { // so nothing at its own place says no
		t.Fatal(err)
	}
	if err := Mend(t.Context(), x.top, knows(strange), strange); !errors.Is(err, errStranger) {
		t.Errorf("it is mended here: %v", err)
	}
	if err := Mend(t.Context(), other, knows(strange), strange); err != nil {
		t.Fatal(err)
	}
	if got := holding(t, strange); got != was {
		t.Errorf("the copy holds\n%s\nand it was\n%s", got, was)
	}
}

// Something of another repository can wait at the place of a copy. It keeps no session from its own
// copy, and a copy that is known from being mended.
func TestWhatWaitsOfAnotherRepositoryIsNotInTheWay(t *testing.T) {
	t.Parallel()
	x := newShifted(t)
	other, bin := filepath.Join(x.home, "other"), filepath.Join(x.home, "bin")
	begin(t, other)
	in(t, other, "worktree", "add", "-q", "-b", "workmate/one", filepath.Join(bin, "one"))
	if err := os.MkdirAll(filepath.Join(bin, "two"), 0o755); err != nil {
		t.Fatal(err)
	}
	begin(t, filepath.Join(bin, "two")) // no copy, but a repository
	two := filepath.Join(x.top, Dir, "two")
	known := func() Known {
		return Known{At: []string{x.own, two}, Away: []Waiting{{From: x.own, To: filepath.Join(bin, "one")}, {From: two, To: filepath.Join(bin, "two")}}}
	}
	if got, err := Worktree(t.Context(), x.top, two, "workmate/two", known); err != nil || got != "workmate/two" {
		t.Fatalf("a repository waits there: %q %v", got, err)
	}
	now := filepath.Join(x.home, "now")
	shift(t, x.own, now)
	if err := Mend(t.Context(), x.top, func() Known { return Known{At: []string{now}, Away: known().Away} }, now); err != nil {
		t.Errorf("a copy of another repository waits at its old place: %v", err)
	}
	if got := holding(t, now); got != x.was {
		t.Errorf("the copy holds\n%s\nand it was\n%s", got, x.was)
	}
	ok(t, os.RemoveAll(now))
	in(t, x.top, "worktree", "remove", now) // by a person: gone from another place, it could also be only away
	if got, err := Worktree(t.Context(), x.top, x.own, "workmate/one", known); err != nil || got != "workmate/one" {
		t.Errorf("a copy of another repository waits there: %q %v", got, err)
	}
}

// A person made a copy on the branch of a session, outside the folders of Workmate, and then the
// repository got another place. The copy still names the old one, but it is there.
func TestACopyOfAPersonOnTheBranchOfASession(t *testing.T) {
	t.Parallel()
	x := newShifted(t)
	mine := filepath.Join(x.home, "mine")
	in(t, x.top, "worktree", "move", x.own, mine)
	top := filepath.Join(x.home, "store")
	shift(t, x.top, top)
	_, err := Worktree(t.Context(), top, filepath.Join(top, Dir, "one"), "workmate/one", nil)
	if err == nil || !strings.Contains(err.Error(), mine) {
		t.Errorf("it says %v", err)
	}
	if err := Mend(t.Context(), top, nil, mine); err != nil {
		t.Fatal(err)
	}
	if got := holding(t, mine); got != x.was {
		t.Errorf("the copy holds\n%s\nand it was\n%s", got, x.was)
	}
}

// A copy in the middle of a rebase is on a branch that git keeps in another file. If that copy
// is gone, its session gets the branch back all the same, also if git was stopped while it made
// the copy.
func TestACopyThatIsGoneInTheMiddleOfSomething(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(t *testing.T, x *shifted, entry string)
		stay bool // it is not forgotten
	}{
		{"a rebase", func(t *testing.T, x *shifted, entry string) {
			write(t, filepath.Join(entry, "HEAD"), in(t, x.top, "rev-parse", "HEAD"))
			ok(t, os.MkdirAll(filepath.Join(entry, "rebase-merge"), 0o755))
			write(t, filepath.Join(entry, "rebase-merge", "head-name"), "refs/heads/workmate/one\n")
		}, false},
		{"a rebase with patches", func(t *testing.T, x *shifted, entry string) {
			write(t, filepath.Join(entry, "HEAD"), in(t, x.top, "rev-parse", "HEAD"))
			ok(t, os.MkdirAll(filepath.Join(entry, "rebase-apply"), 0o755))
			write(t, filepath.Join(entry, "rebase-apply", "head-name"), "refs/heads/workmate/one\n")
		}, false},
		{"making it", func(t *testing.T, x *shifted, entry string) { write(t, filepath.Join(entry, "locked"), "initializing") }, false},
		{"a lock of a person", func(t *testing.T, x *shifted, entry string) {
			write(t, filepath.Join(entry, "locked"), "on a stick")
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := newShifted(t)
			broken := filepath.Join(x.top, Dir, "two")
			x.copy(broken, "workmate/two", x.own)
			ok(t, os.RemoveAll(x.own))
			c.do(t, x, filepath.Join(x.top, ".git", "worktrees", "one"))
			now := filepath.Join(x.home, "store")
			shift(t, x.top, now) // by hand, so git has all copies at the old place
			x.top = now
			write(t, filepath.Join(now, Dir, "two", ".git"), "gitdir: "+filepath.Join(x.home, "nowhere")) // and this one stays broken
			at := filepath.Join(now, Dir, "one")
			got, err := Worktree(t.Context(), now, at, "workmate/one", knows(at, filepath.Join(now, Dir, "two")))
			if c.stay != (err != nil) || !c.stay && got != "workmate/one" {
				t.Errorf("%q %v", got, err)
			}
		})
	}
}

// A copy of which git was stopped halfway is made anew, and what is in its folder stays.
func TestHalfACopyIsNotTakenForOne(t *testing.T) {
	x := newShifted(t)
	entry := filepath.Join(x.top, ".git", "worktrees", "one")
	write(t, filepath.Join(entry, "locked"), "initializing")
	ok(t, os.Remove(filepath.Join(entry, "index")))
	ok(t, os.Remove(filepath.Join(x.own, "a.txt")))
	x.copy(x.own, "workmate/one", x.own)
	if got := in(t, x.own, "status", "--porcelain"); got != "" {
		t.Errorf("the new copy is not whole: %q", got)
	}
	if b, err := os.ReadFile(filepath.Join(x.own+".half", "d.txt")); err != nil || string(b) != "new" {
		t.Errorf("what was in it is gone: %q %v", b, err)
	}
	if got := x.places(); !slices.Equal(got, []string{"shop/.workmate/one workmate/one"}) {
		t.Errorf("git knows %q", got)
	}
	was := holding(t, x.own)
	x.copy(x.own, "workmate/one", x.own)
	if holding(t, x.own) != was {
		t.Error("a whole copy changed")
	}
}

// Another repository took the old place, and has an entry of the same name of which the copy
// is gone. That says nothing of whose this copy is.
func TestAnEntryWithoutACopyIsNoProof(t *testing.T) {
	x := newShifted(t)
	now := filepath.Join(x.home, "store")
	shift(t, x.top, now)
	begin(t, x.top)
	other := filepath.Join(x.home, "elsewhere", "one")
	in(t, x.top, "worktree", "add", "-q", "-b", "theirs", other)
	ok(t, os.RemoveAll(other))
	at := filepath.Join(now, Dir, "one")
	ok(t, Mend(t.Context(), now, knows(at), at))
	if got := holding(t, at); got != x.was {
		t.Errorf("the work changed:\n%s\nwas\n%s", got, x.was)
	}
}

// A repository without files of its own beside it can have copies too.
func TestMovedForARepositoryWithoutFiles(t *testing.T) {
	x := newShifted(t)
	bare, copy := filepath.Join(x.home, "all", "shop.git"), filepath.Join(x.home, "all", "main")
	in(t, x.home, "clone", "-q", "--bare", x.top, bare)
	in(t, bare, "worktree", "add", "-q", copy, "main")
	was := busy(t, copy, "main")
	from, to := filepath.Join(x.home, "all"), filepath.Join(x.home, "every")
	shift(t, from, to)
	ok(t, tryMoving(t, func() error { return Moved(t.Context(), filepath.Join(to, "shop.git"), from, to, nil) }))
	if got := holding(t, filepath.Join(to, "main")); got != was {
		t.Errorf("the work changed:\n%s\nwas\n%s", got, was)
	}
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// A copy can be away for a while, as on a disk that is not connected. A new copy leaves what git
// keeps of it, also with a commit on no branch, whether a session made it or a person.
func TestANewCopyLeavesThoseThatAreAway(t *testing.T) {
	t.Parallel()
	type apart struct{ at, away, was string }
	setup := func(t *testing.T) (x *shifted, two string, all []*apart) {
		x = newShifted(t)
		two = filepath.Join(x.top, Dir, "two")
		mine := filepath.Join(x.home, "disk", "mine")
		in(t, x.top, "worktree", "add", "-q", "-b", "feature", mine)
		busy(t, mine, "mine")
		for n, at := range []string{x.own, mine} {
			in(t, at, "checkout", "-q", "--detach")
			in(t, at, "commit", "-q", "-m", "on no branch")
			write(t, filepath.Join(at, "e.txt"), "staged later")
			in(t, at, "add", "e.txt")
			all = append(all, &apart{at: at, away: filepath.Join(x.home, "away", fmt.Sprint(n))})
		}
		return x, two, all
	}
	holds := func(t *testing.T, dir string) string {
		t.Helper()
		return in(t, dir, "log", "--format=%H %s") + in(t, dir, "status", "--porcelain") + in(t, dir, "ls-files", "--stage")
	}
	for name, next := range map[string]func(t *testing.T, x *shifted, two string){
		"a new copy": func(t *testing.T, x *shifted, two string) { x.copy(two, "workmate/two", x.own, two) },
		"a new copy, and nobody knows the others": func(t *testing.T, x *shifted, two string) {
			x.copy(two, "workmate/two")
		},
		"one that was thrown away, made anew": func(t *testing.T, x *shifted, two string) {
			x.copy(two, "workmate/two", x.own, two)
			write(t, filepath.Join(two, "b.txt"), "of two")
			in(t, two, "add", ".")
			in(t, two, "commit", "-q", "-m", "of two")
			ok(t, os.RemoveAll(two))
			x.copy(two, "workmate/two", x.own, two)
			if b, _ := os.ReadFile(filepath.Join(two, "b.txt")); string(b) != "of two" {
				t.Errorf("its commits are not there: %q", b)
			}
		},
		"one that was thrown away, removed": func(t *testing.T, x *shifted, two string) {
			x.copy(two, "workmate/two", x.own, two)
			ok(t, os.RemoveAll(two))
			ok(t, Remove(t.Context(), x.top, two, "workmate/two", knows(x.own, two)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x, two, all := setup(t)
			for _, c := range all {
				c.was = holds(t, c.at)
				shift(t, c.at, c.away)
			}
			next(t, x, two)
			for _, c := range all {
				shift(t, c.away, c.at)
				if broken(t, c.at) {
					t.Errorf("git forgot %s", c.at)
				} else if now := holds(t, c.at); now != c.was {
					t.Errorf("%s holds\n%s\nand it was\n%s", c.at, now, c.was)
				}
			}
		})
	}
}

// Who asks for the branch of a copy that is away does not get it, and hears what to do. Git keeps
// what it has of that copy.
func TestTheBranchOfACopyThatIsAway(t *testing.T) {
	t.Parallel()
	for name, next := range map[string]func(x *shifted, path string) error{
		"a new copy": func(x *shifted, path string) error {
			_, err := Worktree(x.t.Context(), x.top, path, "workmate/one", nil)
			return err
		},
		"one that is removed": func(x *shifted, path string) error {
			return Remove(x.t.Context(), x.top, path, "workmate/one", nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newShifted(t)
			mine, away := filepath.Join(x.home, "disk", "mine"), filepath.Join(x.home, "away")
			ok(t, os.MkdirAll(filepath.Dir(mine), 0o755))
			in(t, x.top, "worktree", "move", x.own, mine)
			shift(t, mine, away)
			if err := next(x, x.own); err == nil || !strings.Contains(err.Error(), mine) || !strings.Contains(err.Error(), "not there now") {
				t.Errorf("it says %v", err)
			}
			shift(t, away, mine)
			if broken(t, mine) {
				t.Fatal("git forgot it")
			}
			if got := holding(t, mine); got != x.was {
				t.Errorf("the copy holds\n%s\nand it was\n%s", got, x.was)
			}
			in(t, x.top, "worktree", "remove", "--force", mine) // as it says, once it is gone for good
			x.copy(x.own, "workmate/one")
		})
	}
}
