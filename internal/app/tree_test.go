package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

func TestWhereASessionMayStart(t *testing.T) {
	a, home := newApp(t)
	root := folder(t, home, "work")
	if err := a.SetRoot(root); err != nil {
		t.Fatal(err)
	}
	outside := folder(t, home, "other")
	for _, p := range []string{root, folder(t, root, "private"), folder(t, root, "private", "site", "src")} {
		if err := a.workable(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	bad := []string{outside, home, "", "work", filepath.Join(root, "nothing"), root + string(filepath.Separator) + ".." + string(filepath.Separator) + "other",
		folder(t, root, ".git", "hooks"), folder(t, root, "private", ".workmate", "abc"), folder(t, root, "private", ".Workmate2", "..", ".WORKMATE", "x")}
	if link := filepath.Join(root, "out"); os.Symlink(outside, link) == nil {
		bad = append(bad, link, folder(t, link, "deeper"))
	}
	file := filepath.Join(root, "file.txt")
	os.WriteFile(file, nil, 0o600)
	for _, p := range append(bad, file) {
		if a.workable(p) == nil {
			t.Errorf("a session may start in %q", p)
		}
	}
}

func TestOneWorkFolder(t *testing.T) {
	a, home := newApp(t)
	test, one, two := folder(t, home, "test"), folder(t, home, "one"), folder(t, home, "two")
	a.LinkFolder(test)
	if a.SetRoot(a.opt.Dir) == nil {
		t.Error("a folder with sign-ins became the work folder")
	}
	a.SetRoot(one)
	a.Change("me", true, false, wire.Change{Folder: one, Account: "c", What: wire.Who, To: wire.Yes})
	if err := a.SetRoot(two); err != nil {
		t.Fatal(err)
	}
	list := a.Config().Folders
	if f := rights.Find(list, two); len(list) != 2 || f == nil || !f.Root || f.Who["c"] != rights.Default || rights.Find(list, test) == nil || rights.Find(list, test).Root {
		t.Errorf("%+v", list)
	}
	if err := a.Restore(a.History(1)[0].At); err != nil || !rights.Find(a.Config().Folders, one).Root {
		t.Errorf("put back: %v %+v", err, a.Config().Folders)
	}
}

func TestOwnRulesInTheWorkFolder(t *testing.T) {
	a, home := newApp(t)
	root, client, deep := folder(t, home, "work"), folder(t, home, "work", "client"), folder(t, home, "work", "client", "site")
	a.SetRoot(root)
	a.Change("me", true, false, wire.Change{Folder: root, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: root, What: wire.Direct, To: wire.Yes})
	if err := allowed(a.Config().Folders, deep, "c", "", wire.Direct); err != nil {
		t.Errorf("a folder without own rules: %v", err)
	}
	// Own rules begin as those around it, and then go their own way.
	a.LinkFolder(client)
	if f := rights.Find(a.Config().Folders, client); f.Root || !f.Direct || f.Who["c"] != rights.Default {
		t.Errorf("%+v", f)
	}
	a.works.change("s", func(w *work) { w.Folder, w.Account, w.Place = root, "c", wire.Direct })
	write := agent.Action{What: wire.Write, Paths: []string{filepath.Join(deep, "x.txt")}}
	if got := a.decide("s", write); got != wire.Yes {
		t.Errorf("before: %s", got)
	}
	a.Change("me", true, false, wire.Change{Folder: client, Account: "c", What: wire.Write, To: wire.Asks})
	if got := a.decide("s", write); got != wire.Asks {
		t.Errorf("a session higher up passed over the rules of a folder: %s", got)
	}
	a.Change("me", true, false, wire.Change{Folder: client, Account: "c", What: wire.Who, To: wire.No})
	if got := a.decide("s", write); got != wire.No {
		t.Errorf("a session higher up wrote where its account may not work: %s", got)
	}
	a.works.change("own", func(w *work) { w.Folder, w.Account, w.Place = root, "o", wire.Direct })
	for _, want := range []string{wire.Asks, wire.No} {
		a.Change("me", true, false, wire.Change{Folder: client, Account: "o", What: wire.Who, To: want})
		if got := a.decide("own", write); got != want {
			t.Errorf("an own model that gets %q deeper: %s", want, got)
		}
	}
	for _, p := range []string{client, deep} {
		if allowed(a.Config().Folders, p, "c", "", wire.Sandbox) == nil {
			t.Errorf("an account that was kept out may work in %s", p)
		}
	}
	// To take those rules away gives the account more, so not from elsewhere.
	if err := a.Change("phone", false, false, wire.Change{Folder: client, What: wire.Link, To: wire.No}); err != errWider {
		t.Errorf("from elsewhere: %v", err)
	}
	a.narrow(wire.Cut{N: 9, Folder: "work/client", What: wire.Link, To: wire.No})
	if rights.Find(a.Config().Folders, client) == nil {
		t.Error("the server took the rules of a folder away")
	}
}

// The rules of a folder that is only for the accounts of now stay when another device takes
// them away, whatever its server says of that. A person at the computer can do it.
func TestTheRulesOfAFolderForTheAccountsOfNow(t *testing.T) {
	a, home := newApp(t)
	outer, inner := folder(t, home, "work"), folder(t, home, "work", "client")
	a.LinkFolder(outer)
	if err := a.SetMode(wire.ModeAuto, nil); err != nil {
		t.Fatal(err)
	}
	let(t, a, wire.Change{Folder: inner, What: wire.Link, To: wire.Yes}, wire.Change{Folder: inner, What: wire.Others, To: wire.Yes})
	off := wire.Change{Folder: inner, What: wire.Link, To: wire.No}
	if err := a.Change("phone", false, false, off); err != errWider {
		t.Errorf("from elsewhere: %v", err)
	}
	a.narrow(wire.Cut{N: 9, Folder: "work/client", Path: inner, What: wire.Link, To: wire.No})
	a.keep(func(c *Config) {
		c.Accounts = append(slices.Clone(c.Accounts), agent.Account{ID: "new", Name: "New", Kind: wire.Claude})
		c.Folders = rights.Fill(c.Folders, a.settingOf(*c))
	})
	if f := rights.Around(a.Config().Folders, inner); f.Path != inner || rights.Level(f, "new", "m") != wire.No {
		t.Errorf("a later account: %+v", f)
	}
	let(t, a, off)
	if f := rights.Around(a.Config().Folders, inner); f.Path != outer {
		t.Errorf("a person here took them away: %+v", f)
	}
	// Without that mark they say what the folder around it says, and go from anywhere.
	let(t, a, wire.Change{Folder: inner, What: wire.Link, To: wire.Yes})
	if err := a.Change("phone", false, false, off); err != nil || rights.Find(a.Config().Folders, inner) != nil {
		t.Errorf("the same rules, from elsewhere: %v", err)
	}
}

func TestFoldersInAFolder(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"Zoo", "art", ".workmate", ".git", "node_modules", "$RECYCLE.BIN"} {
		folder(t, root, n)
	}
	os.WriteFile(filepath.Join(root, "file"), nil, 0o600)
	os.Symlink(t.TempDir(), filepath.Join(root, "link"))
	list, err := foldersIn(root)
	names := []string{}
	for _, e := range list {
		names = append(names, e.Name)
	}
	if got := strings.Join(names, " "); err != nil || got != "art Zoo" {
		t.Errorf("%q %v", got, err)
	}
}

func TestTheListEndsAtARepository(t *testing.T) {
	a, home := newApp(t)
	var got wire.Looked
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { json.NewDecoder(r.Body).Decode(&got) }))
	defer s.Close()
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(s.URL, "http://") })
	root := folder(t, home, "work")
	a.SetRoot(root)
	site := folder(t, root, "clients", "site")
	folder(t, root, ".git")
	folder(t, site, ".git")
	folder(t, site, "src", "deep")
	folder(t, site, "other", ".git")
	os.WriteFile(filepath.Join(folder(t, site, "module"), ".git"), []byte("gitdir: x"), 0o600)
	for path, want := range map[string]string{root: "clients", filepath.Join(root, "clients"): "site", site: "repo other", filepath.Join(site, "src"): "repo"} {
		got = wire.Looked{}
		a.lookIn(t.Context(), wire.Command{Type: wire.Look, Folder: path})
		names := []string{}
		if got.Repo {
			names = append(names, "repo")
		}
		for _, e := range got.Folders {
			names = append(names, e.Name)
		}
		if have := strings.Join(names, " "); have != want || got.Problem != "" {
			t.Errorf("%s: %q, want %q %s", path, have, want, got.Problem)
		}
	}
}

// TestWhatAFolderHasToDoWithGitHub asks it as the window and as a phone do.
func TestWhatAFolderHasToDoWithGitHub(t *testing.T) {
	a, home := newApp(t)
	var got wire.Looked
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { json.NewDecoder(r.Body).Decode(&got) }))
	defer s.Close()
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(s.URL, "http://") })
	root := folder(t, home, "work")
	a.SetRoot(root)
	with := func(name, remote string) string {
		p := folder(t, root, name)
		if err := git.Init(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if remote != "" {
			gitIn(t, p, "remote", "add", "origin", remote)
		}
		return p
	}
	shop := with("shop", "https://me:secret@github.com/example/shop.git")
	src := folder(t, shop, "src")
	write(t, "x", src, "x")
	sent := with("sent", "git@github.com:example/sent.git")
	gitIn(t, sent, "update-ref", "refs/remotes/origin/main", "HEAD")
	diary, other := with("diary", ""), with("other", "https://me:secret@git.example.com/other.git")
	with(filepath.Join("all", "in"), "")
	full := folder(t, root, "full")
	write(t, "x", full, "x")
	one := gitIn(t, shop, "symbolic-ref", "--short", "HEAD")
	only := &wire.Only{Files: 1, Branches: []wire.Ahead{{Name: one, Commits: 1}}}
	h := a.Window(Desktop{})
	for path, want := range map[string]wire.About{
		folder(t, root, "empty"):   {Empty: true},
		full:                       {},
		diary:                      {Git: true, Empty: false, Only: &wire.Only{Branches: only.Branches}},
		shop:                       {Git: true, Repos: []string{"example/shop"}, Unsent: true, Only: only},
		sent:                       {Git: true, Repos: []string{"example/sent"}, Only: &wire.Only{}},
		other:                      {Git: true, Elsewhere: "https://git.example.com/other", Only: &wire.Only{Branches: only.Branches}},
		src:                        {In: true, Top: shop, Repos: []string{"example/shop"}, Unsent: true, Only: only},
		filepath.Join(root, "all"): {Holds: true},
		root:                       {Holds: true},
	} {
		for ask, more := range map[string]string{wire.AskGitHub: "", wire.AskUnsent: "&unsent"} {
			want := want
			if more == "" {
				want.Only = nil
			} else if want.Only != nil {
				o := *want.Only
				o.Sessions = []string{} // none, and not that the app does not know
				want.Only = &o
			}
			got = wire.Looked{}
			a.lookIn(t.Context(), wire.Command{Type: wire.Look, Folder: path, Text: ask})
			if got.About == nil || !reflect.DeepEqual(*got.About, want) {
				t.Errorf("a phone, %s of %s: %+v %s", ask, path, got.About, got.Problem)
			}
			w, x := httptest.NewRecorder(), wire.About{}
			h.ServeHTTP(w, httptest.NewRequest("GET", "/app/folder?path="+url.QueryEscape(path)+more, nil))
			if json.Unmarshal(w.Body.Bytes(), &x); !reflect.DeepEqual(x, want) || strings.Contains(w.Body.String(), "secret") {
				t.Errorf("the window, %s of %s: %d %s", ask, path, w.Code, w.Body)
			}
		}
	}
	got = wire.Looked{}
	if a.lookIn(t.Context(), wire.Command{Type: wire.Look, Folder: shop}); got.About != nil {
		t.Error("it tells what nobody asked")
	}
	if a.lookIn(t.Context(), wire.Command{Type: wire.Look, Folder: home, Text: wire.AskGitHub}); got.About != nil || got.Problem == "" {
		t.Error("it tells about a folder that is not linked")
	}
}

// The list of repositories goes to who asked, with what is here already, and into no log.
func TestTheRepositoriesToChooseFrom(t *testing.T) {
	a, home := newApp(t)
	m := withMadeUp(t, a, home, "me/shop", "me/late")
	root, _ := open(t, a, home)
	gitIn(t, root, "clone", "-q", a.opt.GitHub.Web+"/me/shop.git", "my-shop")
	team := folder(t, root, "team")
	a.LinkFolder(team)
	os.Rename(filepath.Join(m.web, "me", "late.git"), filepath.Join(m.web, "me", "late.away"))
	let(t, a, link(team, "me/late", wire.Yes))
	a.repos.pending.Wait()
	m.list = []map[string]any{
		{"full_name": "me/Shop", "description": strings.Repeat("é", 150), "private": true, "size": 700000, "pushed_at": "2026-12-01T10:00:00Z", "permissions": map[string]bool{"push": true}},
		{"full_name": "studio/open", "private": false, "fork": true, "archived": true},
		{"full_name": "me/late", "private": true},
	}
	var got wire.Looked
	asks := func(folder, repo string) *wire.GitHub {
		t.Helper()
		got = wire.Looked{}
		a.tellRepos(t.Context(), wire.Command{Type: wire.Repos, ID: "q", Folder: folder, Text: repo})
		if got.ID != "q" {
			t.Fatalf("%+v", got)
		}
		return got.GitHub
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { json.NewDecoder(r.Body).Decode(&got) }))
	defer s.Close()
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(s.URL, "http://") })
	a.opt.Client = &http.Client{Transport: &http.Transport{}} // the other one is GitHub here

	x := asks(root, "")
	if x == nil || !x.Signed || x.Problem != "" || x.Part || x.More || len(x.Repos) != 3 {
		t.Fatalf("%+v", x)
	}
	one, two := x.Repos[0], x.Repos[1]
	if len([]rune(one.About)) != aboutSize || !one.Private || !one.Push || one.Size != 700000 || one.Pushed == 0 || one.Old || one.Fork || !two.Old || !two.Fork || two.Private || two.Push {
		t.Errorf("%+v", x.Repos)
	}
	if want := map[string]string{"me/shop": filepath.Join(root, "my-shop"), "me/late": filepath.Join(team, "late")}; !reflect.DeepEqual(x.Here, want) || !slices.Equal(x.Coming, []string{"me/late"}) {
		t.Errorf("%v %v", x.Here, x.Coming)
	}
	if !reflect.DeepEqual(x.Owners, []wire.Owner{{Name: "me"}, {Name: "studio", Org: true}}) {
		t.Errorf("%+v", x.Owners)
	}
	if asks(home, ""); got.GitHub != nil || got.Problem == "" {
		t.Errorf("a folder that is not linked: %+v", got)
	}
	// One that somebody typed.
	if x = asks(root, "me/shop"); len(x.Repos) != 1 || x.Here["me/shop"] == "" || x.Owners != nil || x.Problem != "" {
		t.Errorf("%+v", x)
	}
	for repo, asked := range map[string]bool{"me/none": true, "shop": false, "--upload-pack=x/y": false} {
		did := false
		m.before = func(string) { did = true }
		if x = asks(root, repo); len(x.Repos) != 0 || x.Problem == "" || did != asked {
			t.Errorf("%s: %+v, and GitHub is asked: %v", repo, x, did)
		}
	}
	m.before = nil
	places, most := placesDeep, m.list
	placesDeep = 0
	if x = asks(root, ""); !x.Part {
		t.Error("it does not say that it did not look everywhere")
	}
	placesDeep = places
	for range 1000 {
		m.list = append(m.list, map[string]any{"full_name": "me/many", "description": strings.Repeat("<", 200)})
	}
	if x = asks(root, ""); !x.More || len(x.Repos) != 1000 {
		t.Errorf("more than a thousand: %v, %d", x.More, len(x.Repos))
	}
	m.list = most

	// What goes wrong is in the answer, in plain words.
	head := func(more ...string) http.Header {
		h := http.Header{}
		for i := 0; i < len(more); i += 2 {
			h.Set(more[i], more[i+1])
		}
		return h
	}
	for want, says := range map[string]func(*http.Request) (int, http.Header){
		"asks to wait until": func(*http.Request) (int, http.Header) { return 403, head("Retry-After", "60") },
		"asks to wait.":      func(*http.Request) (int, http.Header) { return 429, head() },
		"team-x first wants a single sign-on": func(*http.Request) (int, http.Header) {
			return 403, head("X-GitHub-SSO", "required; url=https://github.com/orgs/team-x/sso?authorization_request=secret")
		},
	} {
		m.says = says
		if x = asks(root, ""); !strings.Contains(x.Problem, want) || strings.Contains(x.Problem, "secret") || len(x.Repos) != 0 {
			t.Errorf("%q: %+v", want, x)
		}
	}
	m.says = nil
	m.off = true
	if x = asks(root, ""); x.Problem != "GitHub cannot be reached now." {
		t.Errorf("no connection: %+v", x)
	}
	m.off = false
	late := reposTime
	reposTime = 0
	if x = asks(root, ""); x.Problem != "GitHub cannot be reached now." || plainHub(context.DeadlineExceeded) != x.Problem { // that is in the middle of an answer
		t.Errorf("it takes too long: %+v", x)
	}
	reposTime = late
	a.opt.GitHub = &github.Client{Token: func(context.Context) (string, error) { return "", github.ErrNoSignIn }}
	if x = asks(root, ""); x.Signed || !strings.Contains(x.Problem, "gh auth login") {
		t.Errorf("no sign-in: %+v", x)
	}
	// Who signed in meanwhile and looks again gets the list at once, and does not wait until the next try.
	a.opt.GitHub.Token = func(context.Context) (string, error) { return "made-up", nil }
	if x = asks(root, ""); !x.Signed {
		t.Errorf("after the sign-in: %+v", x)
	}
	log, _ := os.ReadFile(a.journal.path)
	for _, secret := range []string{"studio/open", "me/Shop", "me/many"} {
		if strings.Contains(string(log), secret) {
			t.Errorf("%s is in the log", secret)
		}
	}
}

func TestNamesOfNewFolders(t *testing.T) {
	for _, n := range []string{"shop", "My shop 2", "été", "v1.2", "Console", "com", "COM10", "COM⁴", "LPTx", "CONIN", "a CON"} {
		if err := goodName(n); err != nil {
			t.Errorf("%q: %v", n, err)
		}
	}
	for _, n := range []string{"", ".", "..", "a/b", `a\b`, "../x", ".git", ".workmate", "C:", "x ", " x", "x.", "nul", "Com1.txt", "CON .txt", "aux  .tar.gz", "COM¹", "com².txt", "COM³", "LPT¹", "lpt²", "LPT³ .x", "CONIN$", "conout$", "ConOut$.log", "a\nb", "\u200b", "\u3164", "a\u202eb", strings.Repeat("x", 101)} {
		if goodName(n) == nil {
			t.Errorf("%q is taken", n)
		}
	}
}
