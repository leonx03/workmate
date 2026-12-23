package app

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// newApp makes an app with two accounts and a home folder of its own.
func newApp(t *testing.T) (a *App, home string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a, err = Open(Options{Dir: filepath.Join(home, "app"), Client: &http.Client{}, Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.outbox.file.Close() })
	a.keep(func(c *Config) {
		c.Accounts = []agent.Account{{ID: "c", Name: "Claude", Kind: wire.Claude}, {ID: "o", Name: "Home", Kind: wire.Own, URL: "http://127.0.0.1:1"}}
	})
	return a, home
}

func folder(t *testing.T, parts ...string) string {
	t.Helper()
	p := filepath.Join(parts...)
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFoldersWithSignInsCannotBeLinked(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	bad := []string{home, filepath.Dir(home), filepath.VolumeName(home) + string(filepath.Separator), filepath.Join(home, "app"), folder(t, home, "app", "deeper"), filepath.Join(home, "nothing")}
	if link := filepath.Join(dir, "link"); os.Symlink(home, link) == nil {
		bad = append(bad, link)
	}
	for _, p := range bad {
		if a.LinkFolder(p) == nil {
			t.Errorf("%s was linked", p)
		}
	}
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	f := a.Config().Folders[0]
	if _, claude := f.Who["c"]; !f.Sandbox || f.Direct || claude || f.Who["o"] != rights.Default {
		t.Errorf("a new folder begins as %+v", f)
	}
}

func TestOnlyAPersonHereCanWiden(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	in := wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes}
	if err := a.Change("phone", false, false, in); err != errWider {
		t.Errorf("from elsewhere: %v", err)
	}
	// Something narrower does not hide something wider.
	if err := a.Change("phone", false, false, wire.Change{Folder: dir, Account: "o", What: wire.Push, To: wire.No}, in); err != errWider {
		t.Errorf("both at once: %v", err)
	}
	if err := a.Change("me", true, false, in); err != nil {
		t.Fatal(err)
	}
	if err := a.Change("phone", false, false, wire.Change{Folder: dir, Account: "c", What: wire.Run, To: wire.No}); err != nil {
		t.Errorf("narrower from elsewhere: %v", err)
	}
	if r := a.Config().Folders[0].Who["c"].Run; r != wire.No {
		t.Error(r)
	}
	if err := a.Change("me", true, false, wire.Change{Folder: dir, What: wire.Sandbox, To: wire.No}); err == nil {
		t.Error("a folder without any place to work")
	}

	h := a.History(10)
	if len(h) != 3 || h[0].By != "phone" || !strings.Contains(strings.Join(h[0].Text, "\n"), "Claude may run commands: yes → no") {
		t.Fatalf("%+v", h)
	}
	if err := a.Restore(h[0].At); err != nil {
		t.Fatal(err)
	}
	if r := a.Config().Folders[0].Who["c"]; r != rights.Default {
		t.Errorf("put back: %+v", r)
	}
	if h := a.History(10); len(h) != 4 {
		t.Errorf("putting back is a change too: %+v", h)
	}
}

func TestWhatTheServerSendsOnlyNarrows(t *testing.T) {
	a, home := newApp(t)
	one, two := folder(t, home, "a", "Project"), folder(t, home, "b", "project")
	for _, f := range []string{one, two} {
		a.LinkFolder(f)
		a.Change("me", true, false, wire.Change{Folder: f, Account: "c", What: wire.Who, To: wire.Yes})
	}
	a.narrow(wire.Cut{N: 5, Folder: "project", Kind: wire.Claude, Account: "claude", What: wire.Net, To: wire.No})
	a.narrow(wire.Cut{N: 6, Folder: "project", What: wire.Direct, To: wire.Yes})
	a.narrow(wire.Cut{N: 7, Folder: "project", Kind: wire.Claude, Account: "Claude", What: wire.Push, To: wire.Yes})
	for _, f := range a.Config().Folders {
		if r := f.Who["c"]; f.Direct || r.Net != wire.No || r.Push != wire.Asks || f.Who["o"] != rights.Default {
			t.Errorf("%+v", f)
		}
	}
	// What a person here widens again later stays, also if the old one comes twice.
	a.Change("me", true, false, wire.Change{Folder: one, Account: "c", What: wire.Net, To: wire.Asks})
	a.narrow(wire.Cut{N: 5, Folder: "project", Kind: wire.Claude, Account: "claude", What: wire.Net, To: wire.No})
	if r := rights.Find(a.Config().Folders, one).Who["c"]; r.Net != wire.Asks {
		t.Error("an old narrowing came back")
	}
}

func TestTheFolderDecides(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes})
	a.works.change("s", func(w *work) { w.Folder, w.Account, w.Place = dir, "c", wire.Direct })
	outside := folder(t, home, "other")
	os.Symlink(outside, filepath.Join(dir, "out"))
	file := func(p ...string) agent.Action {
		return agent.Action{What: wire.Write, Paths: []string{filepath.Join(p...)}}
	}
	check := func(what string, act agent.Action, want string) {
		t.Helper()
		if got := a.decide("s", act); got != want {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
	check("a file in the folder", file(dir, "new", "x.txt"), wire.Yes)
	check("a file outside", file(outside, "x.txt"), wire.Asks)
	check("a way out with dots", file(dir, "..", "other", "x.txt"), wire.Asks)
	check("a relative path", file("x.txt"), wire.Asks)
	check("what git starts", file(dir, ".git", "hooks", "pre-commit"), wire.Asks)
	check("the same in capitals", file(dir, ".GIT", "config"), wire.Asks)
	check("the copy of another session", file(dir, ".workmate", "x", "y"), wire.Asks)
	if _, err := os.Lstat(filepath.Join(dir, "out")); err == nil {
		check("through a link", file(dir, "out", "x.txt"), wire.Asks)
	}
	check("a command without a wall", agent.Action{What: wire.Run}, wire.Asks)
	check("something new", agent.Action{What: "Whatever"}, wire.Asks)

	a.Change("me", true, false, wire.Change{Folder: dir, Account: "c", What: wire.Write, To: wire.No})
	check("a file, without the right", file(dir, "x.txt"), wire.No)
	check("a command could write it too", agent.Action{What: wire.Run}, wire.No)
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.No})
	check("an account that may not work here", file(dir, "x.txt"), wire.No)
	if a.decide("unknown", file(dir, "x.txt")) != wire.No {
		t.Error("an unknown session got something")
	}
}

func TestAFolderInsideAnother(t *testing.T) {
	a, home := newApp(t)
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	a.Change("me", true, false, wire.Change{Folder: outer, Account: "c", What: wire.Who, To: wire.Yes})
	list := a.Config().Folders
	if got := hidden(list, outer, "c"); !slices.Equal(got, []string{inner}) {
		t.Errorf("hidden: %q", got)
	}
	if got := hidden(list, outer, "o"); len(got) != 0 {
		t.Errorf("hidden: %q", got)
	}
	if allowed(list, inner, "c", wire.Sandbox) == nil || allowed(list, outer, "c", wire.Sandbox) != nil || allowed(list, outer, "c", wire.Direct) == nil {
		t.Error("the wrong places are allowed")
	}
}
