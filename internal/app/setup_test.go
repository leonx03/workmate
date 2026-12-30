package app

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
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
				if got := a.call("s", "", "read_outside", in); got.OK || !strings.Contains(got.Text, "stays closed") {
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
		got := a.call(session, "", "read_outside", in)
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

// twoModels gives the accounts of an app models with a short and a full name.
func twoModels(a *App, ids ...string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, id := range ids {
		a.usage[id] = wire.Account{ID: id, SignedIn: true, Models: []wire.Model{{ID: "big", Real: "big-1"}, {ID: "small", Real: "small-1"}}}
	}
}

func onlyModels(t *testing.T, a *App, q map[string]any) {
	t.Helper()
	if code, text := press(a, http.MethodPost, "/app/folder/models", q); code != http.StatusNoContent {
		t.Fatalf("%v: %d %s", q, code, text)
	}
}

// It is one change, also with a folder in it, and putting it back gives the old rights.
func TestOnlyTheseModelsIsOneChange(t *testing.T) {
	a, home := newApp(t)
	twoModels(a, "c", "o")
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	for _, f := range []string{outer, inner} {
		let(t, a, wire.Change{Folder: f, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: f, Account: "o", What: wire.Who, To: wire.Yes})
	}
	was, lines := a.Config().Folders, len(a.History(1000))
	level := func(path, id, model string) string {
		return rights.Level(rights.Find(a.Config().Folders, path), id, model)
	}

	onlyModels(t, a, map[string]any{"folder": outer, "picks": map[string][]string{"c": {"big-1"}}, "inside": true})
	h := a.History(1000)
	if len(h) != lines+1 || len(h[0].Text) != 2 || h[0].Text[0] != outer+": only these models may work here, and no later one: Claude with big-1" {
		t.Fatalf("%d lines more: %q", len(h)-lines, h[0].Text)
	}
	for _, f := range []string{outer, inner} {
		if level(f, "c", "big-1") != wire.Yes || level(f, "c", "small-1") != wire.No || level(f, "o", "big-1") != wire.No || level(f, "c", "big-2") != wire.No || level(f, "c", "") != wire.No {
			t.Errorf("%s: %+v", f, rights.Find(a.Config().Folders, f))
		}
	}
	// An account that is added later is no way in.
	id, err := a.AddAccount(t.Context(), agent.Account{Name: "Later", Kind: wire.Own, URL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	if level(outer, id, "big-1") != wire.No || level(inner, id, "big-1") != wire.No {
		t.Error("an account that came later may work there")
	}
	if err := a.RemoveAccount(id); err != nil {
		t.Fatal(err)
	}
	// Whoever is refused hears which ones may.
	if err := allowed(a.Config().Folders, inner, "o", "small-1", wire.Direct); err == nil || !strings.Contains(err.Error(), "big-1") || strings.Contains(err.Error(), "small-1") {
		t.Errorf("it says %v", err)
	}
	if err := allowed(a.Config().Folders, inner, "c", "big-1", wire.Direct); err != nil {
		t.Error(err)
	}

	if err := a.Restore(h[0].At); err != nil {
		t.Fatal(err)
	}
	if now := a.Config().Folders; !rights.Same(was, now) {
		t.Errorf("put back:\n%+v\n%+v", was, now)
	}

	// Without the folders in it, one with a rule of its own keeps that. For who has none
	// there it still follows this one, and gets no tick of its own.
	let(t, a, wire.Change{Folder: inner, Account: "c", What: wire.Who, To: wire.Asks})
	onlyModels(t, a, map[string]any{"folder": outer, "picks": map[string][]string{"c": {"small-1"}, "o": {"big-1"}}})
	if level(outer, "c", "big-1") != wire.No || level(outer, "o", "big-1") != wire.Yes || level(inner, "c", "big-1") != wire.Asks || level(inner, "o", "big-1") != wire.No {
		t.Errorf("%+v", a.Config().Folders)
	}
	onlyModels(t, a, map[string]any{"folder": outer, "picks": map[string][]string{"c": {"small-1"}}})
	// Every model is for the account that had a tick, and not for the closed one.
	onlyModels(t, a, map[string]any{"folder": outer, "every": true})
	if level(outer, "c", "big-1") != wire.Yes || level(outer, "c", "small-1") != wire.Yes || level(outer, "o", "big-1") != wire.No {
		t.Errorf("%+v", rights.Find(a.Config().Folders, outer))
	}
}

// What cannot be meant changes nothing, and neither does who has the mouse now.
func TestOnlyTheseModelsRefuses(t *testing.T) {
	a, home := newApp(t)
	twoModels(a, "c", "o")
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	let(t, a, wire.Change{Folder: dir, Account: "o", What: wire.Who, To: wire.No}, wire.Change{Folder: dir, Account: "c", Model: "gone-1", What: wire.Who, To: wire.Yes})
	was, lines := a.Config().Folders, len(a.History(1000))
	pick := func(id string, models ...string) map[string][]string { return map[string][]string{id: models} }
	good := map[string]any{"folder": dir, "picks": pick("c", "big-1")}
	for name, q := range map[string]any{
		"nothing":                    map[string]any{"folder": dir},
		"no model":                   map[string]any{"folder": dir, "picks": pick("c")},
		"a model without a name":     map[string]any{"folder": dir, "picks": pick("o", "")},
		"an unknown account":         map[string]any{"folder": dir, "picks": pick("x", "big-1")},
		"a short name":               map[string]any{"folder": dir, "picks": pick("c", "big")},
		"a model that nobody has":    map[string]any{"folder": dir, "picks": pick("c", "big-1", "big-2")},
		"another folder":             map[string]any{"folder": filepath.Join(dir, "in"), "picks": pick("c", "big-1")},
		"both at once":               map[string]any{"folder": dir, "picks": pick("c", "big-1"), "every": true},
		"every where nobody chose":   map[string]any{"folder": dir, "every": true},
		"something that is no words": []int{1},
	} {
		if code, text := press(a, http.MethodPost, "/app/folder/models", q); code != http.StatusBadRequest || text == "" {
			t.Errorf("%s: %d %s", name, code, text)
		}
	}
	if code, _ := press(a, http.MethodGet, "/app/folder/models", nil); code == http.StatusNoContent {
		t.Error("a look changes it")
	}
	a.guard(1)
	if code, text := press(a, http.MethodPost, "/app/folder/models", good); code != http.StatusForbidden {
		t.Errorf("while a session uses the desktop: %d %s", code, text)
	}
	a.guard(-1)
	if !rights.Same(was, a.Config().Folders) || len(a.History(1000)) != lines {
		t.Fatalf("something changed: %+v", a.Config().Folders)
	}
	// A tick for a model that no account offers now can stay.
	onlyModels(t, a, map[string]any{"folder": dir, "picks": pick("c", "gone-1", "big-1")})
	if may, only := rights.Only(a.Config().Folders, &a.Config().Folders[0]); !only || len(may["c"]) != 2 {
		t.Errorf("%v %v", may, only)
	}
}

// What goes to the other computers gives nobody more there, whatever was set there, and
// the same choice from elsewhere is refused if it gives more.
func TestOnlyTheseModelsElsewhere(t *testing.T) {
	a, home := newApp(t)
	twoModels(a, "c", "o")
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
	who := func(account, model, to string) wire.Change {
		return wire.Change{Account: account, Model: model, What: wire.Who, To: to}
	}
	both := func(c ...wire.Change) (out []wire.Change) {
		for _, f := range []string{outer, inner} {
			for _, x := range c {
				x.Folder = f
				out = append(out, x)
			}
		}
		return out
	}
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	open := both(who("c", "", wire.Yes), who("o", "", wire.Yes))
	let(t, a, open...)
	a.keep(func(c *Config) { c.Pending = nil })
	start := a.Config().Folders
	choose := func(q map[string]any) []wire.Cut {
		t.Helper()
		a.keep(func(c *Config) { c.Pending = nil })
		onlyModels(t, a, q)
		return a.Config().Pending
	}
	first := choose(map[string]any{"folder": outer, "picks": map[string][]string{"c": {"big-1"}, "o": {"small-1"}}, "inside": true})
	fewer := choose(map[string]any{"folder": outer, "picks": map[string][]string{"c": {"big-1"}}, "inside": true})
	other := choose(map[string]any{"folder": outer, "picks": map[string][]string{"c": {"small-1"}}, "inside": true}) // more here
	if every := choose(map[string]any{"folder": outer, "every": true, "inside": true}); len(every) > 0 {
		t.Errorf("every model takes something away elsewhere: %+v", every)
	}
	if len(first) == 0 || len(fewer) == 0 || len(other) == 0 {
		t.Fatalf("nothing goes to the others: %d %d %d", len(first), len(fewer), len(other))
	}

	n := int64(0)
	for name, x := range map[string]struct {
		there []wire.Change
		big   string // what the model with a tick may there afterwards
	}{
		"all may there":           {nil, wire.Yes},
		"it asks first there":     {both(who("c", "", wire.Asks)), wire.No},
		"it may not there":        {both(who("c", "big-1", wire.No)), wire.No},
		"the account may not":     {both(who("c", "", wire.No)), wire.No},
		"one other model may too": {both(who("c", "", wire.No), who("c", "small-1", wire.Yes)), wire.No},
	} {
		a.keep(func(c *Config) { c.Folders = start })
		if len(x.there) > 0 {
			let(t, a, x.there...)
		}
		for i, cuts := range [][]wire.Cut{first, fewer, other} {
			for _, c := range cuts {
				was := a.Config().Folders
				n++
				c.N = n
				a.narrow(c)
				if now := a.Config().Folders; rights.Wider(was, now) {
					t.Fatalf("%s: %+v gives more:\n%+v\n%+v", name, c, was, now)
				}
			}
			if i > 1 {
				continue
			}
			for _, path := range []string{outer, inner} {
				f := rights.Find(a.Config().Folders, path)
				if got := rights.Level(f, "c", "big-1"); got != x.big {
					t.Errorf("%s: the model with a tick in %s: %s, want %s", name, path, got, x.big)
				}
				if rights.Level(f, "c", "small-1") != wire.No && x.there == nil || rights.Level(f, "c", "") != wire.No || i == 1 && rights.Level(f, "o", "small-1") != wire.No {
					t.Errorf("%s: something else may still work in %s: %+v", name, path, f)
				}
			}
		}
	}

	// The same choice from a phone: less goes, more does not, and then nothing changes.
	a.keep(func(c *Config) { c.Folders = start })
	let(t, a, wire.Change{Folder: outer, Account: "o", What: wire.Who, To: wire.No})
	send := func(p map[string][]string) error {
		all, err := rights.Choose(a.Config().Folders, outer, []string{"c", "o"}, p, false)
		if err != nil {
			t.Fatal(err)
		}
		return a.Change("phone", false, false, all...)
	}
	was := a.Config().Folders
	if err := send(map[string][]string{"c": {"big-1"}, "o": {"big-1"}}); err != errWider || !rights.Same(was, a.Config().Folders) {
		t.Errorf("a model that may not is let in from a phone: %v", err)
	}
	if err := send(map[string][]string{"c": {"big-1"}}); err != nil {
		t.Error(err)
	}
	if err := send(map[string][]string{"c": {"big-1", "small-1"}}); err != errWider {
		t.Errorf("a tick more from a phone: %v", err)
	}
	back, err := rights.Every(a.Config().Folders, outer)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Change("phone", false, false, back...); err != errWider {
		t.Errorf("every model from a phone: %v", err)
	}
}

// waitsForSetup reports whether a choice of models waits for the lock of the setup
// itself, and not for another one on its way there.
func waitsForSetup() bool {
	b := make([]byte, 4<<20)
	for _, one := range strings.Split(string(b[:runtime.Stack(b, true)]), "\n\n") {
		if _, own, in := strings.Cut(one, "internal/app."); in && strings.Contains(one, "[sync.Mutex.Lock") && strings.HasPrefix(own, "(*App).ChooseModels(") {
			return true
		}
	}
	return false
}

// An account that is added while a choice waits for its turn gets no way in: the choice
// goes by the rules of when that turn comes, and not by those of when it was made.
func TestOnlyTheseModelsSeesWhoJustCame(t *testing.T) {
	for _, how := range []string{wire.ModeAuto, wire.ModeAsk} { // open, or open after a question
		t.Run(how, func(t *testing.T) {
			a, home := newApp(t)
			twoModels(a, "c", "o")
			dir := folder(t, home, "work")
			a.LinkFolder(dir)
			mode(t, a, how)
			let(t, a, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes})
			level := func(model string) string { return rights.Level(&a.Config().Folders[0], "later", model) }
			done := make(chan error, 1)
			func() {
				a.setup.Lock()
				defer a.setup.Unlock()
				go func() {
					done <- a.ChooseModels(ModelChoice{Folder: dir, Picks: map[string][]string{"c": {"big-1"}}})
				}()
				eventually(t, "the choice waits for the lock", waitsForSetup)
				// What AddAccount does once it has the lock.
				x := agent.Account{ID: "later", Name: "Later", Kind: wire.Own, URL: "http://127.0.0.1:1"}
				s := a.setting()
				s.Accounts[x.ID] = true
				now := rights.Fill(a.Config().Folders, s)
				if err := a.change(func(c *Config) { c.Accounts, c.Folders = append(slices.Clone(c.Accounts), x), now }); err != nil {
					t.Fatal(err)
				}
				if level("big-1") == wire.No {
					t.Fatal("the new account is closed already, so this shows nothing")
				}
			}()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			for _, model := range []string{"big-1", "small-1", ""} {
				if got := level(model); got != wire.No {
					t.Errorf("the account that just came, with %q: %s", model, got)
				}
			}
			if may, only := rights.Only(a.Config().Folders, &a.Config().Folders[0]); !only || len(may) != 1 {
				t.Errorf("%v %v", may, only)
			}
		})
	}
}

// manyFolders links a home folder, which is a wide one, with some folders in it that each
// have rules of their own. All accounts may work everywhere.
func manyFolders(t *testing.T, how string, accounts int) (a *App, home string, ids []string) {
	t.Helper()
	a, home = newApp(t)
	folder(t, home, ".ssh")
	list := []agent.Account{}
	for i := range accounts {
		id := string(rune('a' + i))
		list, ids = append(list, agent.Account{ID: id, Name: "Seat " + id, Kind: wire.Claude}), append(ids, id)
	}
	a.keep(func(c *Config) { c.Accounts = list })
	twoModels(a, ids...)
	all := []wire.Change{}
	for _, path := range []string{home, folder(t, home, "one"), folder(t, home, "two"), folder(t, home, "two", "deep")} {
		if err := a.LinkFolder(path); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			all = append(all, wire.Change{Folder: path, Account: id, What: wire.Who, To: wire.Yes})
		}
	}
	mode(t, a, how)
	let(t, a, all...)
	if !a.wide(home) || a.wide(filepath.Join(home, "one")) {
		t.Fatal("the folders are not as this test needs them")
	}
	return a, home, ids
}

// Many changes in one go look at the disk once for each folder. That gives the same as one
// by one, where each looks for itself.
func TestManyChangesAtOnceGiveTheSame(t *testing.T) {
	for _, how := range []string{wire.ModeAuto, wire.ModeSandbox, wire.ModeAsk} {
		t.Run(how, func(t *testing.T) {
			a, home, ids := manyFolders(t, how, 3)
			one, two := filepath.Join(home, "one"), filepath.Join(home, "two")
			picks := map[string][]string{"a": {"big-1"}, "b": {"big-1", "small-1"}}
			start := a.Config().Folders
			in, err := rights.ChooseInside(start, home, ids, picks, false)
			if err != nil {
				t.Fatal(err)
			}
			out, err := rights.Choose(start, home, ids, picks, false)
			if err != nil {
				t.Fatal(err)
			}
			sets := []struct {
				name    string
				changes []wire.Change
			}{
				{"only these models", append(in, out...)},
				{"rules that go and come", []wire.Change{
					{Folder: one, What: wire.Rules}, {Folder: home, Account: "a", What: wire.Run, To: wire.No}, {Folder: home, Account: "a", What: wire.Run},
					{Folder: home, Account: "c", What: wire.Who, To: wire.No}, {Folder: two, Account: "c", What: wire.Who, To: wire.Yes}, {Folder: home, Account: "c", What: wire.Who, To: wire.Asks},
					{Folder: two, What: wire.Link, To: wire.No}, {Folder: folder(t, home, "new"), What: wire.Link, To: wire.Yes}, {Folder: two, What: wire.Link, To: wire.Yes},
				}},
			}
			for _, set := range sets {
				a.keep(func(c *Config) { c.Folders = start })
				now, text, wider, err := a.planned(set.changes, true)
				if err != nil {
					t.Fatalf("%s: %v", set.name, err)
				}
				more := false
				for _, c := range set.changes {
					next, _, w, err := a.planned([]wire.Change{c}, true)
					if err != nil {
						t.Fatalf("%s: %+v: %v", set.name, c, err)
					}
					more = more || w
					a.keep(func(c *Config) { c.Folders = next })
				}
				if last := a.Config().Folders; !rights.Same(now, last) || wider != more {
					t.Errorf("%s: more is %v and %v:\n%+v\n%+v", set.name, wider, more, now, last)
				}
				if want := rights.Describe(start, now, a.accountName); len(want) == 0 || !slices.Equal(text[:len(want)], want) {
					t.Errorf("%s: it says %q, and not %q", set.name, text, want)
				}
			}
		})
	}
}

// How often a choice looks at the disk goes by the number of folders, and not by that of
// the changes: each account and each folder inside gives some more of those.
func TestAChoiceOfModelsLooksOncePerFolder(t *testing.T) {
	for _, how := range []string{wire.ModeAuto, wire.ModeSandbox, wire.ModeAsk} {
		for _, accounts := range []int{1, 6} {
			a, home, _ := manyFolders(t, how, accounts)
			was := a.widths.Load()
			onlyModels(t, a, map[string]any{"folder": home, "picks": map[string][]string{"a": {"big-1"}}, "inside": true})
			if n := a.widths.Load() - was; n > int64(len(a.Config().Folders)) {
				t.Errorf("%s, %d accounts: %d looks for %d folders", how, accounts, n, len(a.Config().Folders))
			}
		}
	}
}

// Of a folder that is unlinked it is known whether a person did that to this one, or only
// to the one around it. That changes nothing in what is unlinked.
func TestWhoUnlinkedIt(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	root := folder(t, home, "work")
	paper, notes, late, plain := folder(t, root, "paper"), folder(t, root, "notes"), folder(t, root, "late"), folder(t, root, "plain")
	ok(t, a.SetRoot(root))
	let(t, a, link(root, "me/shop", wire.Yes), wire.Change{Folder: paper, What: wire.Link, To: wire.Yes}, wire.Change{Folder: notes, What: wire.Link, To: wire.Yes})
	a.getRepos(t.Context())
	shop := filepath.Join(root, "shop")
	local := func(path, to string) wire.Change { return wire.Change{Folder: path, What: wire.Local, To: to} }
	is := func(when, path string, around bool) {
		t.Helper()
		if f := rights.Find(a.Config().Folders, path); f == nil || !f.Local || f.LocalAround != around {
			t.Errorf("%s, %s: %+v, want only around it %v", when, filepath.Base(path), f, around)
		}
	}
	restart := func(change func(text string) string) {
		t.Helper()
		a.repos.pending.Wait()
		file := filepath.Join(a.opt.Dir, "config.json")
		b, err := os.ReadFile(file)
		ok(t, err)
		ok(t, os.WriteFile(file, []byte(change(string(b))), 0o600))
		b2, err := Open(Options{Dir: a.opt.Dir, Client: &http.Client{}, Agent: &agent.Host{}, GitHub: a.opt.GitHub})
		ok(t, err)
		t.Cleanup(func() { b2.repos.pending.Wait(); b2.outbox.file.Close() })
		a = b2
	}

	let(t, a, link(root, "me/shop", wire.No)) // its clone stays, and is unlinked by that
	is("the repository was unlinked", shop, false)
	let(t, a, local(root, wire.Yes))
	ok(t, a.ChangeHere(wire.Change{Folder: late, What: wire.Link, To: wire.Yes})) // gets rules of its own now
	ok(t, a.ChangeHere(local(plain, wire.Yes)))                                   // the same, but a person unlinks it
	check := func(when string) {
		t.Helper()
		is(when, root, false)
		is(when, shop, false)
		is(when, paper, true)
		is(when, notes, true)
		is(when, late, true)
		is(when, plain, false)
	}
	check("unlinked")
	restart(func(text string) string { return text })
	check("after a new start")

	// From elsewhere nobody says that it was only the one around it.
	was := a.Config().Folders
	var cut wire.Cut
	ok(t, json.Unmarshal([]byte(`{"n":5,"folder":"work/plain","what":"localAround","to":"yes","localAround":true}`), &cut))
	a.narrow(cut)
	cut.N, cut.What = 6, wire.Local
	a.narrow(cut)
	for _, what := range []string{"localAround", wire.Local} {
		input, _ := json.Marshal(map[string]any{"reason": "x", "changes": []any{map[string]any{"folder": plain, "what": what, "to": wire.Yes, "localAround": true}}})
		a.propose("s", work{Folder: root, Account: "c"}, input)
	}
	if now := a.Config().Folders; !rights.Same(was, now) {
		t.Errorf("something changed:\n%+v\n%+v", was, now)
	}

	// Unlinked by itself, in one that was already: nothing else changes, so nothing is told.
	lines := len(a.History(1000))
	ok(t, a.Change("phone", false, false, local(notes, wire.Yes)))
	is("a phone unlinked it", notes, false)
	if n := len(a.History(1000)); n != lines || !rights.Alike(was, a.Config().Folders) {
		t.Errorf("%d lines more in the history", n-lines)
	}
	// An earlier setup does not take that back.
	let(t, a, wire.Change{Folder: root, Account: "o", What: wire.Net, To: wire.Yes})
	ok(t, a.Restore(a.History(1)[0].At))
	is("an earlier setup", notes, false)
	is("an earlier setup", paper, true)

	ok(t, a.DeleteFolder(t.Context(), paper, nil))
	_, err := a.PutBack(a.DeletedFolders()[0].ID)
	ok(t, err)
	is("deleted and put back", paper, false)

	// A setup of a version that did not know it.
	is("until then", late, true)
	restart(func(text string) string { return strings.ReplaceAll(text, `"localAround": true`, `"other": true`) })
	is("nobody knows", late, false)

	// The one around it is linked again, and unlinked once more.
	let(t, a, wire.Change{Folder: late, What: wire.Link, To: wire.No})
	ok(t, a.ChangeHere(wire.Change{Folder: late, What: wire.Link, To: wire.Yes}))
	is("rules of its own again", late, true)
	let(t, a, local(root, wire.No))
	is("linked around it", late, false)
	if rights.Local(a.Config().Folders, root) {
		t.Error("the outer one is still unlinked")
	}
	let(t, a, local(root, wire.Yes))
	is("and unlinked once more", late, false)

	// Another work folder takes the rules along, and nothing around that one was unlinked.
	other := folder(t, home, "other")
	ok(t, a.SetRoot(other))
	is("another work folder", other, false)
}

// A person approves what the question says. That a folder is not unlinked by itself any
// more is not in it, so no proposal does that.
func TestAProposalKeepsWhoUnlinkedIt(t *testing.T) {
	m := newMemoryTest(t, 16<<30)
	home, err := filepath.EvalSymlinks(t.TempDir())
	ok(t, err)
	root, other := folder(t, home, "work"), folder(t, home, "other")
	plain, paper := folder(t, root, "plain"), folder(t, root, "paper")
	change := func(path, what, to string) wire.Change { return wire.Change{Folder: path, What: what, To: to} }
	for _, p := range []string{other, root, plain, paper} {
		ok(t, m.LinkFolder(p))
	}
	let(t, m.App, change(other, wire.Direct, wire.Yes), wire.Change{Folder: other, Account: "default", What: wire.Who, To: wire.Yes})
	ok(t, m.ChangeHere(change(plain, wire.Local, wire.Yes)))
	ok(t, m.ChangeHere(change(root, wire.Local, wire.Yes)))
	m.prepare(t.Context(), wire.Command{Session: "asker", Folder: other, Account: "default", Place: wire.Direct, Text: "think"}, agent.Job{Session: "asker", Folder: other, Account: m.Config().Accounts[0]})
	m.until("the asker is at work", func() bool { return slices.Contains(m.opt.Agent.Live(), "asker") })

	answered := map[string]bool{}
	approve := func(what string, changes ...wire.Change) {
		t.Helper()
		// Something that the question does show, and that is new each time.
		vpn := wire.No
		if rights.Find(m.Config().Folders, other).NoVPN {
			vpn = wire.Yes
		}
		input, _ := json.Marshal(map[string]any{"reason": "x", "changes": append(changes, change(other, wire.VPN, vpn))})
		out := make(chan string, 1)
		go func() { text, _ := m.propose("asker", m.works.get("asker"), input); out <- text }()
		var ask wire.Event
		m.until("the question", func() bool {
			for _, ev := range m.events("asker") {
				if ev.Kind == wire.Ask && !answered[ev.ID] {
					ask = ev
				}
			}
			return ask.ID != ""
		})
		answered[ask.ID] = true
		m.opt.Agent.Answer("asker", ask.ID, true, true)
		if text := <-out; !strings.HasPrefix(text, "Approved") {
			t.Fatalf("%s: %s", what, text)
		}
		for path, around := range map[string]bool{root: false, plain: false, paper: true} {
			if f := rights.Find(m.Config().Folders, path); f == nil || !f.Local || f.LocalAround != around {
				t.Errorf("%s, %s: %+v, want only around it %v; the question was\n%s", what, filepath.Base(path), f, around, ask.Detail)
			}
		}
	}
	approve("nothing else")
	approve("out of the list and in it again", change(plain, wire.Link, wire.No), change(plain, wire.Link, wire.Yes))
	ok(t, m.ChangeHere(change(plain, wire.Local, wire.Yes))) // each case begins the same
	approve("linked, and unlinked with the one around it", change(plain, wire.Local, wire.No), change(root, wire.Local, wire.Yes))
	ok(t, m.ChangeHere(change(plain, wire.Local, wire.Yes)))
	approve("the one around it, unlinked anew", change(plain, wire.Link, wire.No), change(root, wire.Local, wire.No), change(root, wire.Local, wire.Yes), change(plain, wire.Link, wire.Yes), change(paper, wire.Link, wire.No), change(paper, wire.Link, wire.Yes))
}

// fromPhone gives a choice of models as the server sends it: one narrowing for each step,
// and each says how many still follow. An older server does not say that.
func fromPhone(t *testing.T, a *App, first int64, folder string, ids []string, picks map[string][]string) (list []wire.Cut) {
	t.Helper()
	folders := a.Config().Folders
	in, err := rights.ChooseInside(folders, folder, ids, picks, true)
	if err != nil {
		t.Fatal(err)
	}
	out, err := rights.Choose(folders, folder, ids, picks, true)
	if err != nil {
		t.Fatal(err)
	}
	return asCuts(a, first, append(in, out...))
}

func asCuts(a *App, first int64, changes []wire.Change) (list []wire.Cut) {
	for i, c := range changes {
		x := wire.Cut{N: first + int64(i), By: "phone", Folder: rights.Name(a.Config().Folders, c.Folder), Model: c.Model, What: c.What, To: c.To, More: len(changes) - 1 - i}
		for _, y := range a.Config().Accounts {
			if y.ID == c.Account {
				x.Kind, x.Account = y.Kind, y.Name
			}
		}
		list = append(list, x)
	}
	return list
}

func oneByOne(list []wire.Cut) []wire.Cut {
	list = slices.Clone(list)
	for i := range list {
		list[i].More = 0
	}
	return list
}

// A choice of models from a phone is one change here: one line in the history, that puts
// back what was there, and the disk is looked at once for each folder.
func TestAChoiceFromAPhoneIsOneChange(t *testing.T) {
	for _, how := range []string{wire.ModeAuto, wire.ModeSandbox, wire.ModeAsk} {
		t.Run(how, func(t *testing.T) {
			a, home, ids := manyFolders(t, how, 5)
			start, lines := a.Config().Folders, len(a.History(1000))
			cuts := fromPhone(t, a, 10, home, ids, map[string][]string{"a": {"big-1"}, "b": {"small-1"}})
			last := len(cuts) - 1
			was := a.widths.Load()
			for _, c := range cuts[:last] {
				a.narrow(c)
				a.narrow(c) // a server can tell one twice when an app connects
			}
			if !rights.Same(start, a.Config().Folders) || len(a.History(1000)) != lines || a.Config().Cut != nil {
				t.Fatalf("half a choice counts already, or would not come again: %v", a.Config().Cut)
			}
			a.narrow(cuts[last])
			if n := a.widths.Load() - was; n > int64(len(start)) {
				t.Errorf("%d looks for %d folders", n, len(start))
			}
			now := a.Config()
			for i := range now.Folders {
				if may, only := rights.Only(now.Folders, &now.Folders[i]); !only || len(may) != 2 || !slices.Equal(may["a"], []string{"big-1"}) || !slices.Equal(may["b"], []string{"small-1"}) {
					t.Errorf("%s: %v %v", now.Folders[i].Path, may, only)
				}
			}
			if now.Cut == nil || *now.Cut != cuts[last].N {
				t.Errorf("it would come again: %v", now.Cut)
			}
			h := a.History(1000)
			if len(h) != lines+1 || h[0].By != "phone" || len(h[0].Text) != len(start) {
				t.Fatalf("%d lines more: %+v", len(h)-lines, h[0])
			}
			if err := a.Restore(h[0].At); err != nil {
				t.Fatal(err)
			}
			if !rights.Same(start, a.Config().Folders) {
				t.Errorf("put back:\n%+v\n%+v", start, a.Config().Folders)
			}

			// From an older server each step comes alone. That gives the same.
			a.keep(func(c *Config) { c.Folders, c.Cut = start, nil })
			for _, c := range oneByOne(cuts) {
				a.narrow(c)
			}
			if !rights.Same(now.Folders, a.Config().Folders) {
				t.Errorf("one by one:\n%+v\n%+v", now.Folders, a.Config().Folders)
			}
		})
	}
}

// Whatever arrives as one choice gives nobody more, and does the same as each step alone.
// What does not belong to it holds nothing up.
func TestWhatArrivesAsOneChoiceOnlyNarrows(t *testing.T) {
	a, home, ids := manyFolders(t, wire.ModeAuto, 3)
	start, n := a.Config().Folders, int64(0)
	r := rand.New(rand.NewPCG(1, 2))
	any := func(list ...string) string { return list[r.IntN(len(list))] }
	carry := func(from []wire.Folder, cuts []wire.Cut) []wire.Folder {
		t.Helper()
		a.choice = nil // of the time before
		a.keep(func(c *Config) { c.Folders, c.Cut = from, nil })
		for _, c := range cuts {
			was := a.Config().Folders
			a.narrow(c)
			if now := a.Config().Folders; rights.Wider(was, now) {
				t.Fatalf("%+v gives more:\n%+v\n%+v", c, was, now)
			}
		}
		if cut := a.Config().Cut; cut == nil || *cut != cuts[len(cuts)-1].N {
			t.Fatalf("not all of it was carried out: %v", cut)
		}
		return a.Config().Folders
	}
	from := start
	for round := range 60 {
		changes := []wire.Change{}
		for range 1 + r.IntN(12) {
			c := wire.Change{Folder: any(home, filepath.Join(home, "one"), filepath.Join(home, "two"), filepath.Join(home, "two", "deep")), What: any(wire.Who, wire.Who, wire.Who, wire.Others), To: any(wire.Yes, wire.Asks, wire.No, wire.No, "")}
			if c.What == wire.Who {
				c.Account, c.Model = any(ids...), any("", "big-1", "small-1", "new-1")
			}
			changes = append(changes, c)
		}
		cuts := asCuts(a, n+1, changes)
		n += int64(len(cuts))
		if one, each := carry(from, cuts), carry(from, oneByOne(cuts)); !rights.Same(one, each) {
			t.Fatalf("round %d: %+v\n%+v\n%+v", round, changes, one, each)
		} else if round%6 > 0 { // else it starts anew, or soon there is nothing left to take away
			from = one
		} else {
			from = start
		}
	}

	// Something else in the middle: what was held counts first, and then that.
	cuts := fromPhone(t, a, n+1, home, ids, map[string][]string{"a": {"big-1"}})
	half := cuts[:len(cuts)-1]
	if rights.Same(start, carry(start, oneByOne(half))) {
		t.Fatal("half of it changes nothing, so this proves nothing")
	}
	other := wire.Cut{N: cuts[len(cuts)-1].N, By: "tablet", Folder: rights.Name(start, home), What: wire.Direct, To: wire.No, More: 7}
	list := append(slices.Clone(half), other)
	if one, each := carry(start, list), carry(start, oneByOne(list)); !rights.Same(one, each) || rights.Find(one, home).Direct {
		t.Errorf("in the middle:\n%+v\n%+v", one, each)
	}
	a.keep(func(c *Config) { c.Folders = start })
	next := slices.Clone(half) // the rest of it never came, and another one begins
	for _, c := range fromPhone(t, a, n+1, home, ids, map[string][]string{"b": {"small-1"}}) {
		c.N += 100
		next = append(next, c)
	}
	if one, each := carry(start, next), carry(start, oneByOne(next)); !rights.Same(one, each) {
		t.Errorf("a second one:\n%+v\n%+v", one, each)
	}
}

// Half a choice does not outlive its connection: the server tells all of it again, and one
// that has other numbers is not held up by it.
func TestHalfAChoiceGoesWithItsConnection(t *testing.T) {
	a, home, ids := manyFolders(t, wire.ModeAuto, 1)
	half := fromPhone(t, a, 1000, home, ids, map[string][]string{"a": {"big-1"}})[0]
	next := wire.Cut{N: 10, By: "phone", Folder: rights.Name(a.Config().Folders, home), What: wire.Direct, To: wire.No}
	a.keep(func(c *Config) { c.Cut, c.Server = new(int64), "server" })
	links := 0
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		answer := httptest.NewRecorder()
		if r.URL.Path == "/api/app/link" {
			c := next
			if links++; links == 1 {
				c = half
			}
			b, _ := json.Marshal(wire.Command{Type: wire.Narrow, Cut: &c})
			fmt.Fprintf(answer, "data: %s\n", b)
		} else {
			io.WriteString(answer, `{}`)
		}
		return answer.Result(), nil
	})
	for range 2 {
		a.connect(t.Context(), t.Context())
	}
	if links != 2 || rights.Find(a.Config().Folders, home).Direct {
		t.Errorf("after %d connections the next one is still held up", links)
	}
}
