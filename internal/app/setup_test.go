package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// noDocker puts a Docker that does nothing before the real one, for all tests.
// The real one would build the sandbox in the background, and keep files in the
// home folder of a test that already cleans it up.
func noDocker() (clean func()) {
	dir, err := os.MkdirTemp("", "no-docker")
	if err != nil {
		panic(err)
	}
	for name, text := range map[string]string{"docker": "#!/bin/sh\nexit 1\n", "docker.bat": "@exit /b 1\r\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			panic(err)
		}
	}
	os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() { os.RemoveAll(dir) }
}

// newApp makes an app with two accounts and a home folder of its own.
// ownDir is where the app of a test keeps its own files. A command that has this
// name in it asks, so it is one that is in no other path: "app" is in AppData,
// where Windows keeps temporary files.
const ownDir = "own-of-the-app"

func newApp(t *testing.T) (a *App, home string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a, err = Open(Options{Dir: filepath.Join(home, ownDir), Client: &http.Client{}, Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.repos.pending.Wait(); a.outbox.file.Close() })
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
	bad := []string{folder(t, home, ".ssh"), folder(t, home, ".claude", "projects"), filepath.Join(home, ownDir), folder(t, home, ownDir, "deeper"), filepath.Join(home, "nothing")}
	if link := filepath.Join(dir, "link"); os.Symlink(filepath.Join(home, ".ssh"), link) == nil {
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
	if !f.Sandbox || !f.Direct || f.Who["c"].Use != wire.Asks || f.Who["o"] != rights.Default {
		t.Errorf("a new folder begins as %+v", f)
	}
}

// Around the sign-ins, a folder can be linked, but they stay closed in it.
func TestAWholeDiskKeepsSignInsClosed(t *testing.T) {
	a, home := newApp(t)
	key := filepath.Join(folder(t, home, ".ssh"), "id")
	os.WriteFile(key, []byte("KEY"), 0o600)
	link := filepath.Join(folder(t, home, "work"), "link")
	linked := os.Symlink(filepath.Join(home, ".ssh"), link) == nil
	disk := filepath.VolumeName(home) + string(filepath.Separator)
	for _, dir := range []string{home, disk} {
		if err := a.LinkFolder(dir); err != nil {
			t.Fatal(err)
		}
		if r := rights.Find(a.Config().Folders, dir).Who["o"]; r.Write != wire.Asks || r.Run != wire.Asks {
			t.Errorf("%s begins with %+v", dir, r)
		}
		if h := a.History(1); !strings.Contains(strings.Join(h[0].Text, "\n"), "sign-ins") {
			t.Errorf("nothing warns: %q", h[0].Text)
		}
		a.Change("me", true, false, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: dir, Account: "o", What: wire.Write, To: wire.Yes})
		a.works.change("s", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Direct} })
		check := func(path, want string) {
			t.Helper()
			for _, what := range []string{"Read", wire.Write} {
				if got := a.decide("s", agent.Action{What: what, Paths: []string{path}}); got != want {
					t.Errorf("%s %s in %s: %s, want %s", what, path, dir, got, want)
				}
			}
			if in, _ := json.Marshal(map[string]string{"path": path}); want == wire.No {
				if got := a.call("s", "read_outside", in); got.OK || !strings.Contains(got.Text, "stays closed") {
					t.Errorf("read_outside %s: %s", path, got.Text)
				}
			}
		}
		check(filepath.Join(home, "work", "x.txt"), wire.Yes)
		check(key, wire.No)
		check(filepath.Join(home, "work", "..", ".ssh", "id"), wire.No)
		check(filepath.Join(home, ownDir, "config.json"), wire.No)
		if linked {
			check(filepath.Join(link, "id"), wire.No)
		}
		if runtime.GOOS == "windows" {
			check(strings.ToUpper(key), wire.No)
		}
		if !slices.Contains(a.closedIn(dir), filepath.Join(home, ".ssh")) {
			t.Errorf("Claude Code does not hear what is closed: %q", a.closedIn(dir))
		}
	}
}

func TestReadingOutsideTheFolder(t *testing.T) {
	a, home := newApp(t)
	dir, other := folder(t, home, "work"), folder(t, home, "other")
	inner := folder(t, dir, "client")
	for _, p := range []string{dir, other, inner} {
		os.WriteFile(filepath.Join(p, "x.txt"), []byte("TEXT"), 0o600)
	}
	a.LinkFolder(dir)
	a.LinkFolder(inner)
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: inner, Account: "c", What: wire.Who, To: wire.Asks}, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes})
	a.works.change("s", func(w *work) { *w = work{Folder: dir, Account: "c", Place: wire.Direct} })
	a.works.change("own", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Direct} })
	a.works.change("boxed", func(w *work) { *w = work{Folder: dir, Account: "c", Place: wire.Sandbox} })
	may := func(session, p string) bool {
		return a.decide(session, agent.Action{What: "Read", Paths: []string{filepath.Join(p, "x.txt")}}) == wire.Yes
	}
	tool := func(session, p string) (string, bool) {
		in, _ := json.Marshal(map[string]string{"path": p})
		got := a.call(session, "read_outside", in)
		return got.Text, got.OK
	}
	if !may("s", dir) || may("s", other) || may("s", inner) || !may("own", inner) || may("own", other) || may("boxed", dir) {
		t.Error("the wrong files can be read without a question")
	}
	// Nobody answers here, so that is a no.
	for _, s := range []string{"s", "own", "boxed"} {
		if text, ok := tool(s, filepath.Join(other, "x.txt")); ok || strings.Contains(text, "TEXT") {
			t.Errorf("%s: %q", s, text)
		}
	}
	a.works.change("s", func(w *work) { w.Reads = []string{other} })
	if text, ok := tool("s", filepath.Join(other, "x.txt")); !ok || text != "TEXT" {
		t.Errorf("after a yes: %q", text)
	}
	if text, ok := tool("s", other); !ok || text != "x.txt\n" {
		t.Errorf("a list: %q", text)
	}
	if !may("s", other) || may("own", other) {
		t.Error("a yes counts for the wrong session")
	}
	if _, ok := tool("s", other+"-2"); ok {
		t.Error("a yes counts for a folder with a longer name")
	}
}

func TestOnlyAPersonHereCanWiden(t *testing.T) {
	a, home := newApp(t)
	a.keep(func(c *Config) { c.Direct = false }) // from before Ask first gave direct work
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
	a.keep(func(c *Config) { c.Direct = false }) // from before Ask first gave direct work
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

// The server looks for work only in the folder that was chosen.
func TestUnlinkingFromElsewhereTakesOneFolder(t *testing.T) {
	a, home := newApp(t)
	one, two := folder(t, home, "a", "shop"), folder(t, home, "b", "shop")
	a.LinkFolder(one)
	a.LinkFolder(two)
	a.narrow(wire.Cut{N: 5, Folder: "shop", Path: one, What: wire.Link, To: wire.No})
	if list := a.Config().Folders; rights.Find(list, one) != nil || rights.Find(list, two) == nil {
		t.Errorf("%+v", list)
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
	a.keep(func(c *Config) { c.Direct = false }) // from before Ask first gave direct work
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	a.Change("me", true, false, wire.Change{Folder: outer, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: inner, Account: "c", What: wire.Who, To: wire.Asks})
	list := a.Config().Folders
	if got := a.hidden(list, outer, "c", ""); !slices.Equal(got, []string{inner}) {
		t.Errorf("hidden: %q", got)
	}
	if got := a.hidden(list, outer, "o", ""); len(got) != 0 {
		t.Errorf("hidden: %q", got)
	}
	if may(list, work{Folder: inner, Account: "c", Place: wire.Sandbox}) != errNotYet || allowed(list, outer, "c", "", wire.Sandbox) != nil || allowed(list, outer, "c", "", wire.Direct) == nil {
		t.Error("the wrong places are allowed")
	}
}

// A folder that was only on this computer before there was linking and
// unlinking keeps that, word for word, and the others do not get it.
func TestWhatStayedHereStaysHere(t *testing.T) {
	a, home := newApp(t)
	root := folder(t, home, "work")
	clone, diary := project(t, "me/shop", root, "shop"), project(t, "me/diary", root, "diary")
	a.SetRoot(root)
	let(t, a, link(root, "me/shop", wire.Yes), wire.Change{Folder: clone, What: wire.Link, To: wire.Yes}, wire.Change{Folder: diary, What: wire.Link, To: wire.Yes})
	a.keep(func(c *Config) {
		c.Folders = rights.Clone(c.Folders)
		for i := range c.Folders {
			c.Folders[i].Local = c.Folders[i].Path != root // as an older version kept it
		}
	})
	was, lines := a.Config().Folders, len(a.History(1000))
	b, err := Open(Options{Dir: a.opt.Dir, Client: &http.Client{}, Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.repos.pending.Wait(); b.outbox.file.Close() })
	if now := b.Config().Folders; !rights.Same(now, was) || len(b.History(1000)) != lines {
		t.Errorf("it changed at the start:\n%+v\n%+v", was, now)
	}
	// Another change leaves it alone too.
	let(t, b, wire.Change{Folder: root, Account: "o", What: wire.Net, To: wire.Yes})
	if list := b.Config().Folders; !rights.Local(list, clone) || !rights.Local(list, diary) || rights.Local(list, root) {
		t.Errorf("%+v", list)
	}
	w := work{Folder: root, Account: "o", Copies: []repoCopy{{Repo: "me/shop", Clone: clone}}}
	if b.mayPushCopy(w, w.Copies[0]) != wire.No || mayMerge(b.Config().Folders, w, root, "me/shop", wire.Asks) {
		t.Error("it can go to GitHub")
	}
}
