package app

import (
	"path/filepath"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// approvedIn is a session in a linked folder under Ask first, with linked folders in it and
// a yes for everyday kinds of commands. It gives the answer to a command in either shell.
func approvedIn(t *testing.T, set func(dir, inner string) []wire.Change, names ...string) (a *App, dir string, run func(command string, power bool) string) {
	t.Helper()
	a, home := newApp(t)
	dir = folder(t, home, "work")
	a.LinkFolder(dir)
	if err := a.SetMode(wire.ModeAsk, seen(a, wire.ModeAsk)); err != nil {
		t.Fatal(err)
	}
	let(t, a, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes})
	for _, name := range names {
		inner := filepath.Dir(made(t, dir, name, "x.txt"))
		let(t, a, wire.Change{Folder: inner, What: wire.Link, To: wire.Yes})
		if list := set(dir, inner); len(list) > 0 {
			let(t, a, list...)
		}
	}
	a.works.change("s", func(w *work) {
		*w = work{Folder: dir, Account: "c", Place: wire.Direct}
		for _, k := range []string{"make", "cat", "get-content", "rm", "ls", "git status", "git reset", "npm test", "go test"} {
			w.Allow = append(w.Allow, "c "+kinds.Run+k)
		}
	})
	return a, dir, func(command string, power bool) string {
		return a.decide("s", agent.Action{What: wire.Run, Command: command, Power: power, Now: dir})
	}
}

// TestAKindAndAFolderBelow: what a person approved in a folder counts in a linked folder in it,
// unless that one has a rule of its own with which commands ask.
func TestAKindAndAFolderBelow(t *testing.T) {
	rule := func(what, to string) func(dir, inner string) []wire.Change {
		return func(_, inner string) []wire.Change {
			return []wire.Change{{Folder: inner, Account: "c", What: what, To: to}}
		}
	}
	for name, x := range map[string]struct {
		set  func(dir, inner string) []wire.Change
		want string
	}{
		"it follows": {func(dir, inner string) []wire.Change { return nil }, wire.Yes},
		"it follows a folder where commands ask": {func(dir, inner string) []wire.Change {
			return []wire.Change{{Folder: dir, Account: "c", What: wire.Run, To: wire.Asks}}
		}, wire.Yes},
		"a rule for the internet": {rule(wire.Net, wire.No), wire.Yes},
		"commands ask":            {rule(wire.Run, wire.Asks), wire.Asks},
		"changing files asks":     {rule(wire.Write, wire.Asks), wire.Asks},
		"only in the sandbox": {func(_, inner string) []wire.Change {
			return []wire.Change{{Folder: inner, What: wire.Direct, To: wire.No}}
		}, wire.Asks},
		"commands never": {rule(wire.Run, wire.No), wire.No},
	} {
		t.Run(name, func(t *testing.T) {
			a, dir, run := approvedIn(t, x.set, "client", "big,small")
			full := slash(dir, "client")
			for _, power := range []bool{false, true} {
				for _, command := range []string{
					"make -C client", "make -Cclient", "make --directory=client", "make --directory client", "make -C 'client'", "make -C \"" + full + "\"",
					"cd client && make", "cd client; cd deeper; make", "git -C client status", "npm test --prefix client", "npm test --prefix=client", "go test -C client",
					"cat client/x.txt", "cat x.txt client/x.txt", "cat x.txt,client/x.txt", "cat 'big,small/x.txt'", "cat big,small/x.txt", "cat x.txt,big,small/x.txt", "ls big,small", "make --directory=big,small", "make -Cbig,small",
				} {
					// With never, a no and a question are both right.
					if got := run(command, power); got != x.want && !(x.want == wire.No && got == wire.Asks) {
						t.Errorf("PowerShell %v: %s, want %s: %s", power, got, x.want, command)
					}
				}
				for _, command := range []string{"make", "make test", "make -C .", "make -C sub", "cd sub && make", "git status", "git -C sub status", "go test", "cat x.txt,sub/x.txt", "cat clients/x.txt", "cat big small", "rm -r build", "git reset --hard"} {
					if got := run(command, power); got != wire.Yes {
						t.Errorf("PowerShell %v, the folder itself: %s: %s", power, got, command)
					}
				}
			}
			if x.want != wire.Asks {
				return
			}
			act := agent.Action{What: wire.Run, Command: "make -C client", Now: dir}
			if got := a.kindsOf("s", act); got != nil {
				t.Errorf("there it has the kinds %q", got)
			}
			a.works.change("s", func(w *work) { w.Allow = append(w.Allow, "c "+kinds.Folder+filepath.Join(dir, "client")) })
			if got := a.decide("s", act); got != wire.Yes {
				t.Errorf("after a yes for that folder: %s", got)
			}
		})
	}
}

// TestAKindInTheOwnCopy: a yes for a kind counts in all of the copy of a session but where who
// works there asks or may not. A comma in a name changes nothing.
func TestAKindInTheOwnCopy(t *testing.T) {
	a, clone, own := inACopy(t, "the folder", false)
	a.keep(func(c *Config) {
		for name, to := range map[string]string{"a,b": wire.Asks, "c,d,e": wire.No} {
			c.Folders = append(c.Folders, wire.Folder{Path: filepath.Dir(made(t, clone, name, "x.txt")), Direct: true, Who: map[string]wire.Rule{"c": {Use: to}}, Set: map[string][]string{"c": {wire.Who}}})
			made(t, own, name, "x.txt")
		}
	})
	a.works.change("s", func(w *work) { w.Allow = []string{"c run cat", "c run make", "c run rm"} })
	for command, want := range map[string]string{
		"cat 'a,b/x.txt'": wire.Asks, "cat x.txt,a,b/x.txt": wire.Asks, "make --directory=a,b": wire.Asks, "make -Ca,b": wire.Asks, "cd a,b && make": wire.Asks,
		"cat 'c,d,e/x.txt'": wire.No,
		"cat a,c/x.txt":     wire.Yes, "cat x.txt,sub/x.txt": wire.Yes, "make": wire.Yes, "rm -r sub": wire.Yes, "cat b/x.txt": wire.Yes,
	} {
		for _, power := range []bool{false, true} {
			if got := a.decide("s", agent.Action{What: wire.Run, Command: command, Power: power, Dir: own, Now: own}); got != want {
				t.Errorf("PowerShell %v: %s, want %s: %s", power, got, want, command)
			}
		}
	}
}
