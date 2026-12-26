package app

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=me", "-c", "user.email=me@example.com"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// withGitHub puts repositories in a folder that stands in for GitHub.
func withGitHub(t *testing.T, a *App, home string, names ...string) (web string) {
	web = filepath.Join(home, "github.com")
	for _, n := range names {
		bare := folder(t, web, n+".git")
		gitIn(t, bare, "init", "-q", "--bare", "-b", "main")
		tmp := t.TempDir()
		gitIn(t, tmp, "init", "-q", "-b", "main")
		os.WriteFile(filepath.Join(tmp, "is.txt"), []byte(n), 0o600)
		gitIn(t, tmp, "add", ".")
		gitIn(t, tmp, "commit", "-q", "-m", "first")
		gitIn(t, tmp, "push", "-q", bare, "main")
	}
	url := "file://" + filepath.ToSlash(web)
	if filepath.Separator == '\\' {
		url = "file:///" + filepath.ToSlash(web)
	}
	a.opt.GitHub = &github.Client{Web: url, Token: func(context.Context) (string, error) { return "", github.ErrNoSignIn }}
	return web
}

func link(dir, repo, to string) wire.Change {
	return wire.Change{Folder: dir, What: wire.Repo, Repo: repo, To: to}
}

func let(t *testing.T, a *App, c ...wire.Change) {
	t.Helper()
	if err := a.Change("me", true, true, c...); err != nil {
		t.Fatal(err)
	}
}

func TestWhichRepositoriesCanBeLinked(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop", "me/site")
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	if err := a.Change("phone", false, false, link(dir, "me/shop", wire.Yes)); err != errWider {
		t.Errorf("from elsewhere: %v", err)
	}
	os.WriteFile(filepath.Join(folder(t, dir, "taken"), "mine.txt"), nil, 0o600)
	mine := folder(t, dir, "site")
	gitIn(t, mine, "init", "-q")
	gitIn(t, mine, "remote", "add", "origin", "git@github.com:Me/Site.git")
	repo := folder(t, home, "repo")
	gitIn(t, repo, "init", "-q")
	a.LinkFolder(repo)
	a.LinkFolder(folder(t, repo, "deeper"))
	for _, c := range []wire.Change{link(dir, "me/taken", wire.Yes), link(dir, "me/..", wire.Yes), link(dir, "me/.workmate", wire.Yes), link(dir, "shop", wire.Yes), link(dir, "--x=/y/z", wire.Yes),
		link(repo, "me/shop", wire.Yes), link(filepath.Join(repo, "deeper"), "me/shop", wire.Yes)} {
		if a.Change("me", true, false, c) == nil {
			t.Errorf("%+v was linked", c)
		}
	}
	let(t, a, link(dir, "me/site", wire.Yes), link(dir, "me/shop", wire.Yes))
	if a.Change("me", true, false, link(dir, "other/Shop", wire.Yes)) == nil {
		t.Error("two with the same name")
	}
	if len(a.Config().Pending) != 0 {
		t.Error("other computers hear of it")
	}
	a.getRepos(t.Context())
	if _, err := os.Stat(filepath.Join(dir, "shop", "is.txt")); err != nil {
		t.Error(err)
	}
	if list, _ := os.ReadDir(mine); len(list) != 1 {
		t.Error("a clone that was there already changed")
	}

	a.narrow(wire.Cut{N: 1, Folder: "work", What: wire.Repo, Repo: "me/shop", To: wire.No})
	if f := a.Config().Folders[0]; !slices.Equal(f.Repos, []string{"me/site"}) {
		t.Errorf("%q", f.Repos)
	}
	if _, err := os.Stat(filepath.Join(dir, "shop", "is.txt")); err != nil {
		t.Error("unlinking took files away")
	}
	if h := a.History(1); len(h) != 1 || !strings.Contains(h[0].Text[0], "me/shop") {
		t.Errorf("%+v", h)
	}
}

func TestASessionWithTwoRepositories(t *testing.T) {
	a, home := newApp(t)
	web := withGitHub(t, a, home, "me/shop", "me/site")
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	let(t, a, link(dir, "me/shop", wire.Yes), link(dir, "me/site", wire.Yes), wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes})
	a.getRepos(t.Context())

	// Something newer on GitHub, that the clone does not have yet.
	other := t.TempDir()
	gitIn(t, other, "clone", "-q", filepath.Join(web, "me", "shop.git"), ".")
	os.WriteFile(filepath.Join(other, "new.txt"), nil, 0o600)
	gitIn(t, other, "add", ".")
	gitIn(t, other, "commit", "-q", "-m", "newer")
	gitIn(t, other, "push", "-q", "origin", "main")

	c := wire.Command{Session: "abcdefghij", Folder: dir, Account: "o", Place: wire.Direct}
	a.works.change(c.Session, func(w *work) { w.Folder, w.Account, w.Place = dir, "o", wire.Direct })
	top, err := a.place(t.Context(), c)
	if want := filepath.Join(dir, ".workmate", "abcdefgh"); err != nil || top != want {
		t.Fatalf("%q %v", top, err)
	}
	for _, f := range []string{"shop/new.txt", "site/is.txt"} {
		if _, err := os.Stat(filepath.Join(top, f)); err != nil {
			t.Error(err)
		}
	}
	if again, err := a.place(t.Context(), c); err != nil || again != top || len(a.works.get(c.Session).Copies) != 2 {
		t.Errorf("the next message: %q %v", again, err)
	}

	// What it may write without a question.
	may := func(want string, p ...string) {
		t.Helper()
		if got := a.decide(c.Session, agent.Action{What: wire.Write, Paths: []string{filepath.Join(p...)}}); got != want {
			t.Errorf("%v: %s, want %s", p, got, want)
		}
	}
	may(wire.Yes, top, "shop", "x.txt")
	may(wire.Yes, dir, "notes", "x.txt")
	may(wire.Asks, dir, "shop", "x.txt")
	may(wire.Asks, dir, "shop", ".git", "config")
	may(wire.Asks, dir, ".workmate", "zzzzzzzz", "shop", "x.txt")
	may(wire.Asks, home, "x.txt")

	push := func(repo string) (string, bool) {
		in, _ := json.Marshal(map[string]string{"repo": repo})
		return a.push(c.Session, a.works.get(c.Session), in)
	}
	let(t, a, wire.Change{Folder: dir, Account: "o", What: wire.Push, To: wire.Yes})
	if text, ok := push(""); ok || !strings.Contains(text, "me/shop, me/site") {
		t.Errorf("which one? %s", text)
	}
	if text, ok := push("me/shop"); ok || !strings.Contains(text, "no commits") {
		t.Errorf("nothing to push: %s", text)
	}
	os.WriteFile(filepath.Join(top, "shop", "mine.txt"), nil, 0o600)
	gitIn(t, filepath.Join(top, "shop"), "add", ".")
	gitIn(t, filepath.Join(top, "shop"), "commit", "-q", "-m", "mine")
	if text, ok := push("ME/shop"); !ok {
		t.Error(text)
	}
	gitIn(t, filepath.Join(web, "me", "shop.git"), "rev-parse", "--verify", "refs/heads/workmate/abcdefgh")

	// Only the repository with commits is asked about.
	a.lookAtBranches(t.Context(), c.Session)
	if refs := a.works.get(c.Session).refs(); len(refs) != 1 || refs[0].Repo != "me/shop" || refs[0].Branch != "workmate/abcdefgh" {
		t.Errorf("%+v", refs)
	}

	let(t, a, link(dir, "me/shop", wire.No))
	if text, ok := push("me/shop"); ok {
		t.Errorf("not linked any more: %s", text)
	}

	// Unfinished work stays, the rest goes, and so do the clones not.
	os.WriteFile(filepath.Join(top, "site", "unfinished.txt"), nil, 0o600)
	a.do(t.Context(), wire.Command{Type: wire.Forget, Session: c.Session, ID: "f"})
	a.works.pending.Wait()
	for f, there := range map[string]bool{filepath.Join(top, "shop"): false, filepath.Join(top, "site", "unfinished.txt"): true, filepath.Join(dir, "shop", "is.txt"): true} {
		if _, err := os.Stat(f); (err == nil) != there {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestRepositoriesOfTheFolderAbove(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop", "me/site")
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	let(t, a, link(outer, "me/shop", wire.Yes), wire.Change{Folder: inner, Account: "c", What: wire.Who, To: wire.Yes})
	list := a.Config().Folders
	if !mayMerge(list, work{Folder: inner, Account: "o"}, inner, "me/shop", wire.Asks) || !mayMerge(list, work{Folder: inner, Account: "c"}, inner, "me/site", wire.Asks) || mayMerge(list, work{Folder: inner, Account: "c"}, inner, "me/shop", wire.Asks) {
		t.Error("merging does not go by the right to push in both folders")
	}
	if f := reposFor(list, work{Folder: inner, Account: "o"}); f == nil || f.Path != outer {
		t.Errorf("%+v", f)
	}
	// Claude may only work in the inner one, so it gets nothing of the outer one.
	if f := reposFor(list, work{Folder: inner, Account: "c"}); f != nil {
		t.Errorf("a way around the rules: %+v", f)
	}
	let(t, a, link(inner, "me/site", wire.Yes))
	if f := reposFor(a.Config().Folders, work{Folder: inner, Account: "o"}); f == nil || f.Path != inner {
		t.Errorf("%+v", f)
	}
	// Nothing goes down to a folder beside it.
	if f := reposFor(a.Config().Folders, work{Folder: outer + "-other", Account: "o"}); f != nil {
		t.Errorf("%+v", f)
	}
	// The clone is a linked folder too, and this account may not work there.
	a.getRepos(t.Context())
	let(t, a, wire.Change{Folder: outer, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: outer, What: wire.Direct, To: wire.Yes})
	if err := a.LinkFolder(filepath.Join(outer, "shop")); err != nil {
		t.Fatal(err)
	}
	let(t, a, wire.Change{Folder: filepath.Join(outer, "shop"), Account: "c", What: wire.Who, To: wire.No})
	a.works.change("abcdefghij", func(w *work) { w.Folder, w.Account, w.Place = outer, "c", wire.Direct })
	if _, err := a.place(t.Context(), wire.Command{Session: "abcdefghij", Folder: outer, Account: "c", Place: wire.Direct}); err == nil {
		t.Error("it got a copy of a folder where it may not work")
	}
}

func TestAFolderWithoutOwnRulesGetsTheRepositoriesAroundIt(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client", "plan")
	a.LinkFolder(outer)
	let(t, a, link(outer, "me/shop", wire.Yes), wire.Change{Folder: outer, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: outer, Account: "o", What: wire.Push, To: wire.Yes})
	a.getRepos(t.Context())
	c := wire.Command{Session: "abcdefghij", Folder: inner, Account: "o", Place: wire.Direct}
	a.works.change(c.Session, func(w *work) { w.Folder, w.Account, w.Place = inner, "o", wire.Direct })
	top, err := a.place(t.Context(), c)
	if err != nil || top != filepath.Join(inner, ".workmate", "abcdefgh") || !hasGit(filepath.Join(top, "shop")) {
		t.Fatalf("%q %v", top, err)
	}
	w := a.works.get(c.Session)
	if level, found := a.atGitHub(t.Context(), w, "Me/shop"); !found || level() != wire.Yes {
		t.Errorf("its own repository: %v", found)
	}
	if _, found := a.atGitHub(t.Context(), w, "me/other"); found {
		t.Error("it reaches another repository on GitHub")
	}
	let(t, a, link(outer, "me/shop", wire.No))
	if level, _ := a.atGitHub(t.Context(), w, "me/shop"); level() != wire.No {
		t.Error("it still reaches a repository that is not linked any more")
	}
	let(t, a, link(outer, "me/shop", wire.Yes))
	// A folder in a clone is a part of that repository, and gets no other ones.
	deep := folder(t, outer, "shop", "src")
	for _, f := range []string{deep, filepath.Dir(deep)} {
		a.works.change("other", func(w *work) { w.Folder, w.Account = f, "o" })
		if a.withRepos(t.Context(), wire.Command{Session: "other", Folder: f, Account: "o"}) {
			t.Error("copies of repositories in a clone")
		}
	}
	a.do(t.Context(), wire.Command{Type: wire.Forget, Session: c.Session, ID: "f"})
	a.works.pending.Wait()
	if _, err := os.Stat(top); err == nil {
		t.Error("the copies of a deleted session stay")
	}
}

func TestARepositoryThatCannotBeFetched(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home)
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	let(t, a, link(dir, "me/gone", wire.Yes), wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes})
	a.works.change("abcdefghij", func(w *work) { w.Folder, w.Account, w.Place = dir, "o", wire.Direct })
	if _, err := a.place(t.Context(), wire.Command{Session: "abcdefghij", Folder: dir, Account: "o", Place: wire.Direct}); err == nil {
		t.Error("the session began without its repository")
	}
	if a.repoState()[dir]["me/gone"].Problem == "" {
		t.Error("the settings do not show it")
	}
	if _, err := os.Stat(filepath.Join(dir, "gone")); err == nil {
		t.Error("half a clone")
	}
}

// TestUnlinkingOneRepository takes one of two repositories off a folder, from the
// window and from a phone. After it nothing goes from its clone to GitHub, by no
// way that there is.
func TestUnlinkingOneRepository(t *testing.T) {
	for way, unlink := range map[string]func(a *App, dir string) error{
		"window": func(a *App, dir string) error { return a.ChangeHere(link(dir, "me/shop", wire.No)) },
		"phone": func(a *App, dir string) error {
			a.narrow(wire.Cut{N: 1, By: "phone", Folder: "work", What: wire.Repo, Repo: "me/shop", To: wire.No})
			return nil
		},
	} {
		t.Run(way, func(t *testing.T) {
			a, home := newApp(t)
			web := withGitHub(t, a, home, "me/shop", "me/site")
			dir := folder(t, home, "work")
			shop, site := filepath.Join(dir, "shop"), filepath.Join(dir, "site")
			a.LinkFolder(dir)
			let(t, a, append(all(dir, "o"), link(dir, "me/shop", wire.Yes), link(dir, "me/site", wire.Yes))...)
			a.getRepos(t.Context())
			copies := []repoCopy{{Repo: "me/shop", Clone: shop, Dir: "/work/x/shop"}, {Repo: "me/site", Clone: site, Dir: "/work/x/site"}}
			for id, w := range map[string]work{
				"around": {Folder: dir, Place: wire.Direct}, "in": {Folder: shop, Place: wire.Direct}, "deep": {Folder: folder(t, shop, "src"), Place: wire.Direct},
				"box": {Folder: dir, Place: wire.Sandbox, Copies: copies}, "boxed": {Folder: shop, Place: wire.Sandbox, Box: "/work/shop"},
			} {
				a.works.change(id, func(x *work) { *x = w; x.Account = "o" })
			}
			const at = "abcdefghij" // a session with copies of both
			a.works.change(at, func(w *work) { w.Folder, w.Account, w.Place = dir, "o", wire.Direct })
			top, err := a.place(t.Context(), wire.Command{Session: at, Folder: dir, Account: "o", Place: wire.Direct})
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range []string{"shop", "site"} {
				gitIn(t, filepath.Join(top, n), "commit", "-q", "--allow-empty", "-m", "mine")
			}
			push := func(repo string) bool {
				in, _ := json.Marshal(map[string]string{"repo": repo})
				_, ok := a.push(at, a.works.get(at), in)
				return ok
			}
			gate := func(session, repo string) bool {
				level, found := a.atGitHub(t.Context(), a.works.get(session), repo)
				return found && level() != wire.No
			}
			refuses := func(session string) bool {
				w := httptest.NewRecorder()
				a.gitHub(session, w, httptest.NewRequest("GET", "http://api.github.com/repos/me/shop/pulls", nil))
				return w.Code == http.StatusForbidden
			}
			merges := func(session, folder, repo string) bool {
				return mayMerge(a.Config().Folders, a.works.get(session), folder, repo, wire.Asks)
			}
			from := map[string][]string{
				"in":     {"git push origin x", "gh pr create --fill", "gh api repos/me/shop", "gh pr merge 3"},
				"deep":   {"git push origin x", "gh pr list"},
				"around": {"cd shop && git push origin x", "git -C shop push origin x", "cd shop && gh pr create --fill", "cd shop/src && gh pr list", "cd shop && gh pr merge 3"},
			}
			for id, list := range from {
				for _, c := range list {
					if got := runIn(a, id, c); got == wire.No {
						t.Fatalf("the test proves nothing: %s", c)
					}
				}
			}
			if !gate("box", "me/shop") || !gate("boxed", "me/shop") || !merges("in", shop, "me/shop") || !merges("around", dir, "me/shop") || a.mayPush(a.works.get("in")) != wire.Yes {
				t.Fatal("the test proves nothing")
			}
			see := func() string {
				return gitIn(t, shop, "for-each-ref") + gitIn(t, shop, "remote", "-v") + gitIn(t, shop, "status", "--porcelain") + gitIn(t, shop, "rev-parse", "HEAD") +
					gitIn(t, filepath.Join(web, "me", "shop.git"), "for-each-ref")
			}
			was := see()

			if err := unlink(a, dir); err != nil {
				t.Fatal(err)
			}
			list := a.Config().Folders
			if f := rights.Find(list, dir); f.Local || !slices.Equal(f.Repos, []string{"me/site"}) {
				t.Errorf("the folder: %+v", f)
			}
			if f := rights.Find(list, shop); f == nil || !f.Local || rights.Find(list, site) != nil {
				t.Errorf("the clones: %+v", list)
			}
			for id, list := range from {
				for _, c := range list {
					if got := runIn(a, id, c); got != wire.No {
						t.Errorf("%s: %s: %s", id, c, got)
					}
				}
			}
			for _, c := range []string{"cd site && git push origin x", "git -C site push origin x", "cd site && gh pr create --fill", "cd shop && git commit -m x"} {
				if got := runIn(a, "around", c); got == wire.No {
					t.Errorf("%s: %s", c, got)
				}
			}
			if push("me/shop") || gate("box", "me/shop") || gate("boxed", "me/shop") || !refuses("box") || !refuses("boxed") || a.mayPush(a.works.get("in")) != wire.No {
				t.Error("it still goes to GitHub")
			}
			if merges("in", shop, "me/shop") || merges("around", dir, "me/shop") || merges("around", shop, "me/shop") {
				t.Error("it still merges")
			}
			if !gate("box", "me/site") || !merges("around", dir, "me/site") || !push("me/site") {
				t.Error("the other repository does not go to GitHub any more")
			}
			if now := see(); now != was {
				t.Errorf("unlinking changed the repository:\n%s\n%s", was, now)
			}
			if h := a.History(1); !strings.Contains(strings.Join(h[0].Text, "\n"), shop+": unlinked from GitHub") {
				t.Errorf("%q", h[0].Text)
			}
			for _, c := range [][]wire.Change{{link(dir, "me/shop", wire.Yes)}, {{Folder: shop, What: wire.Local, To: wire.No}}, {{Folder: shop, What: wire.Link, To: wire.No}}} {
				if err := a.Change("phone", false, false, c...); err != errWider {
					t.Errorf("a phone links it again: %v", err)
				}
			}

			// A person here links it again, and then it is as it was.
			let(t, a, link(dir, "me/shop", wire.Yes))
			if rights.Find(a.Config().Folders, shop) != nil || !push("me/shop") || !gate("box", "me/shop") || !merges("in", shop, "me/shop") {
				t.Errorf("linked again: %+v", a.Config().Folders)
			}
		})
	}
}

func TestUnlinkingAskedInASession(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	dir := folder(t, home, "work")
	shop := filepath.Join(dir, "shop")
	a.LinkFolder(dir)
	let(t, a, link(dir, "me/shop", wire.Yes))
	a.getRepos(t.Context())
	// Rules of its own stay what they are, but for GitHub.
	let(t, a, wire.Change{Folder: shop, What: wire.Link, To: wire.Yes}, wire.Change{Folder: shop, Account: "c", What: wire.Write, To: wire.No})
	own := *rights.Find(a.Config().Folders, shop)
	let(t, a, link(dir, "me/shop", wire.No))
	if f := *rights.Find(a.Config().Folders, shop); !f.Local || !maps.Equal(f.Who, own.Who) {
		t.Errorf("%+v", f)
	}
	// What an agent proposes says that it goes to GitHub again, and only a person
	// here can approve it.
	now, text, wider, err := a.plan([]wire.Change{link(dir, "me/shop", wire.Yes)})
	if err != nil || !wider || rights.Local(now, shop) || !strings.Contains(strings.Join(text, "\n"), shop+": linked to GitHub again") {
		t.Errorf("%q %v %v", text, wider, err)
	}
	if !rights.Local(a.Config().Folders, shop) {
		t.Error("asking alone linked it")
	}
	let(t, a, link(dir, "me/shop", wire.Yes))
	if f := rights.Find(a.Config().Folders, shop); f == nil || !rights.Same([]wire.Folder{*f}, []wire.Folder{own}) {
		t.Errorf("its own rules are gone: %+v", f)
	}
	// A clone that somebody took away gets no rules.
	let(t, a, wire.Change{Folder: shop, What: wire.Link, To: wire.No})
	if err := os.RemoveAll(shop); err != nil {
		t.Fatal(err)
	}
	let(t, a, link(dir, "me/shop", wire.No))
	if list := a.Config().Folders; len(list) != 1 || list[0].Local {
		t.Errorf("%+v", list)
	}
}

// TestUnlinkingWhatIsInside: a folder in a repository can have rules of its own.
// Those do not let it go on when the repository is unlinked, in no way.
func TestUnlinkingWhatIsInside(t *testing.T) {
	a, home := newApp(t)
	root := folder(t, home, "work")
	dir := project(t, "me/shop", root, "shop")
	docs, api := folder(t, dir, "docs"), folder(t, dir, "api")
	a.LinkFolder(root)
	let(t, a, all(root, "o")...)
	here := func(folder, what, to string) {
		t.Helper()
		if err := a.ChangeHere(wire.Change{Folder: folder, What: what, To: to}); err != nil {
			t.Fatal(err)
		}
	}
	for id, f := range map[string]string{"dir": dir, "docs": docs, "api": api} {
		a.works.change(id, func(w *work) { w.Folder, w.Account, w.Place = f, "o", wire.Direct })
	}
	pushes := func(want string) {
		t.Helper()
		got := ""
		for _, id := range []string{"dir", "docs", "api"} {
			if runIn(a, id, "git push origin x") != wire.No && a.mayPush(a.works.get(id)) != wire.No {
				got += id + " "
			}
		}
		if got != want {
			t.Errorf("these push: %q, not %q\n%+v", got, want, a.Config().Folders)
		}
	}
	a.LinkFolder(docs)
	let(t, a, append(all(docs, "o"), wire.Change{Folder: docs, Account: "c", What: wire.Net, To: wire.No})...)
	pushes("dir docs api ")

	// Unlinked by itself and linked again, a folder follows the one around it.
	here(api, wire.Local, wire.Yes)
	pushes("dir docs ")
	here(api, wire.Local, wire.No)
	pushes("dir docs api ")
	if rights.Find(a.Config().Folders, api) != nil {
		t.Error("rules are left that only unlinking gave")
	}

	own := rights.Find(a.Config().Folders, docs).Who["c"]
	here(dir, wire.Local, wire.Yes)
	pushes("")
	if h := a.History(1); !strings.Contains(strings.Join(h[0].Text, "\n"), docs+": unlinked from GitHub") {
		t.Errorf("the history does not name it: %q", h[0].Text)
	}
	here(dir, wire.Local, wire.No)
	pushes("dir api ")
	if f := rights.Find(a.Config().Folders, docs); f == nil || f.Who["c"] != own {
		t.Errorf("its own rules changed: %+v", f)
	}
	here(docs, wire.Local, wire.No)
	pushes("dir docs api ")

	// The same from a phone.
	a.narrow(wire.Cut{N: 1, By: "phone", Folder: "work", What: wire.Local, To: wire.Yes})
	pushes("")
	// While the one around it is unlinked, a person can link one alone.
	here(api, wire.Local, wire.No)
	pushes("api ")
}

// The same for one of several repositories.
func TestUnlinkingOneRepositoryWithFoldersInside(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	let(t, a, link(dir, "me/shop", wire.Yes))
	a.repos.pending.Wait()
	src := folder(t, dir, "shop", "src")
	let(t, a, wire.Change{Folder: src, What: wire.Link, To: wire.Yes}, wire.Change{Folder: src, Account: "c", What: wire.Write, To: wire.No})
	let(t, a, link(dir, "me/shop", wire.No))
	if !rights.Local(a.Config().Folders, src) {
		t.Errorf("%+v", a.Config().Folders)
	}
	let(t, a, link(dir, "me/shop", wire.Yes))
	if list := a.Config().Folders; !rights.Local(list, src) || rights.Local(list, filepath.Join(dir, "shop")) {
		t.Errorf("linked again: %+v", list)
	}
}

// In a whole home folder an account asks before it writes, and in a folder in it
// not. Unlinking from a phone would then give more, and that is refused.
func TestUnlinkingInAHomeFolder(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	a.keep(func(c *Config) { c.Mode, c.Chosen = wire.ModeAsk, true })
	if err := a.LinkFolder(home); err != nil {
		t.Skip(err)
	}
	let(t, a, link(home, "me/shop", wire.Yes))
	a.getRepos(t.Context())
	if err := a.Change("phone", false, false, link(home, "me/shop", wire.No)); err != nil || !rights.Local(a.Config().Folders, filepath.Join(home, "shop")) {
		t.Errorf("%v %+v", err, a.Config().Folders)
	}
}
