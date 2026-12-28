package app

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestWhatCanHoldANewFolder asks it for a project of its own and for an ordinary
// new folder, which a person can also make in a repository.
func TestWhatCanHoldANewFolder(t *testing.T) {
	a, home := newApp(t)
	var got wire.Looked
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { json.NewDecoder(r.Body).Decode(&got) }))
	defer s.Close()
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(s.URL, "http://") })
	root := folder(t, home, "work")
	a.SetRoot(root)
	folder(t, root, ".git") // the work folder holds the projects, also with git
	shop, empty := folder(t, root, "shop"), folder(t, root, "empty")
	folder(t, shop, ".git")
	src := folder(t, shop, "src")
	write(t, "x", root, "file")
	type try struct {
		what, in, name string
		holds, makes   bool
	}
	list := []try{
		{"the work folder", root, "one", true, true},
		{"an empty folder", empty, "one", true, true},
		{"a repository", shop, "one", false, true},
		{"in a repository", src, "one", false, true},
		{"taken by a folder", root, "shop", false, false},
		{"taken by an empty folder", root, "empty", false, false},
		{"taken by a file", root, "file", false, false},
		{"a name that is not good", root, "CON .txt", false, false},
		{"a way out", root, "../two", false, false},
		{"not linked", home, "two", false, false},
		{"not there", filepath.Join(root, "gone"), "two", false, false},
	}
	if runtime.GOOS == "windows" {
		list = append(list, try{"other capitals", root, "SHOP", false, false})
	}
	if link := filepath.Join(root, "link"); os.Symlink(empty, link) == nil {
		os.Symlink(filepath.Join(home, "nowhere"), filepath.Join(root, "loose"))
		list = append(list, try{"a link", link, "two", false, false}, try{"taken by a link", root, "link", false, false}, try{"taken by a link to nothing", root, "loose", false, false})
	}
	for _, x := range list {
		want := filepath.Join(x.in, x.name)
		if path, err := a.canHold(x.in, x.name); (err == nil) != x.holds || err == nil && path != want || err != nil && path != "" {
			t.Errorf("%s: %q %v", x.what, path, err)
		}
		before := there(want)
		got = wire.Looked{}
		a.lookIn(t.Context(), wire.Command{Type: wire.Make, Folder: x.in, Text: x.name})
		if made := !before && there(want); made != x.makes || (got.Problem == "") != x.makes || (got.Path == want) != x.makes {
			t.Errorf("%s: made %v, %+v", x.what, made, got)
		}
		if x.makes {
			os.Remove(want)
		}
	}
}

func TestWhichFolderHasWhichRepository(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/linked")
	root, other := folder(t, home, "work"), folder(t, home, "other")
	a.SetRoot(root)
	repo := func(address string, parts ...string) string {
		p := folder(t, parts...)
		gitIn(t, p, "init", "-q")
		if address != "" {
			gitIn(t, p, "remote", "add", "origin", address)
		}
		return p
	}
	team := folder(t, root, "team")
	a.LinkFolder(team)
	let(t, a, link(team, "me/linked", wire.Yes))
	a.repos.pending.Wait()
	linked := filepath.Join(root, "team", "linked")
	repo("https://github.com/me/root.git", root) // the work folder holds the projects, also with git
	gitIn(t, linked, "remote", "set-url", "origin", "https://github.com/me/linked.git")
	want := map[string]string{
		"me/linked": linked,
		"me/shop":   repo("git@github.com:Me/Shop.git", root, "clients", "shop"),
		"me/twice":  repo("https://github.com/me/twice", root, "twice"),
		"me/fork":   repo("https://github.com/me/fork", root, "fork"),
		"them/fork": filepath.Join(root, "fork"),
	}
	gitIn(t, want["me/fork"], "remote", "add", "upstream", "https://github.com/them/fork")
	repo("https://github.com/ME/TWICE.git", root, "a", "longer", "twice")
	repo("https://git.example.com/me/elsewhere.git", root, "elsewhere")
	repo("", root, "nowhere")
	repo("https://github.com/me/inside", want["me/shop"], "inside")
	repo("https://github.com/me/hidden", root, ".hidden")
	repo("https://github.com/me/module", root, "node_modules", "x")
	repo("https://github.com/me/outside", other)
	os.Symlink(other, filepath.Join(root, "link"))
	folder(t, root, "broken", ".git")
	signIns := filepath.Dir(repo("https://github.com/me/closed", root, "sign-ins", "x"))
	a.keep(func(c *Config) {
		c.Accounts = append(slices.Clone(c.Accounts), agent.Account{ID: "s", Name: "Shop", Kind: wire.Claude, Dir: signIns})
	})
	// The copy of a session, one that a person made, and a folder that was deleted.
	gitIn(t, want["me/shop"], "commit", "-q", "--allow-empty", "-m", "one")
	gitIn(t, want["me/shop"], "worktree", "add", "-q", filepath.Join(root, "clients", ".workmate", "abc"))
	gitIn(t, want["me/shop"], "worktree", "add", "-q", filepath.Join(root, "s"))
	gone := repo("https://github.com/me/gone", root, "gone")
	if _, part := a.whereRepos(t.Context()); part {
		t.Error("it did not look everywhere")
	}
	if err := a.DeleteFolder(t.Context(), gone, nil); err != nil {
		t.Fatal(err)
	}
	look := func(what string) {
		t.Helper()
		if here, part := a.whereRepos(t.Context()); part || !maps.Equal(here, want) {
			t.Errorf("%s: %v %v", what, here, part)
		}
	}
	look("at first")

	config := filepath.Join(want["me/fork"], ".git", "config")
	st, err := os.Stat(config)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(config)
	os.WriteFile(config, bytes.ReplaceAll(b, []byte("me/fork"), []byte("me/kept")), 0o600)
	os.Chtimes(config, st.ModTime(), st.ModTime())
	look("the settings are as they were, so git is not asked")
	os.Chtimes(config, st.ModTime(), st.ModTime().Add(time.Second))
	want["me/kept"] = want["me/fork"]
	delete(want, "me/fork")
	look("an address changed")

	// Another place that is linked, and one that is away.
	a.LinkFolder(other)
	want["me/outside"] = other
	look("one more folder")
	if err := os.Rename(other, other+"-away"); err != nil {
		t.Fatal(err)
	}
	delete(want, "me/outside")
	if here, part := a.whereRepos(t.Context()); !part || !maps.Equal(here, want) {
		t.Errorf("a disk is away: %v %v", here, part)
	}
}

func TestWhereItStopsLooking(t *testing.T) {
	a, home := newApp(t)
	root := folder(t, home, "work")
	a.SetRoot(root)
	near, far := folder(t, root, "near"), folder(t, root, "a", "b", "far")
	for _, p := range []string{near, far} {
		gitIn(t, p, "init", "-q")
		gitIn(t, p, "remote", "add", "origin", "https://github.com/me/"+filepath.Base(p))
	}
	deep, most, long := placesDeep, placesMost, placesTime
	back := func() { placesDeep, placesMost, placesTime = deep, most, long }
	t.Cleanup(back)
	for what, x := range map[string]struct {
		set  func()
		part bool
		want map[string]string
	}{
		"nothing":       {func() {}, false, map[string]string{"me/near": near, "me/far": far}},
		"just enough":   {func() { placesDeep, placesMost = 3, 5 }, false, map[string]string{"me/near": near, "me/far": far}},
		"how deep":      {func() { placesDeep = 2 }, true, map[string]string{"me/near": near}},
		"how many":      {func() { placesMost = 4 }, true, map[string]string{"me/near": near}},
		"how long":      {func() { placesTime = 0 }, true, map[string]string{}},
		"after the end": {func() {}, false, map[string]string{"me/near": near, "me/far": far}},
	} {
		back()
		x.set()
		if here, part := a.whereRepos(t.Context()); part != x.part || !maps.Equal(here, x.want) {
			t.Errorf("%s: %v %v", what, here, part)
		}
	}
	back()
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, part := a.whereRepos(ctx); !part {
		t.Error("who asked has left")
	}
}
