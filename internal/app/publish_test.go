package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// madeUpGitHub stands in for GitHub: the repositories are in a folder, and the rest is
// answered here, without a port.
type madeUpGitHub struct {
	t      *testing.T
	web    string
	public map[string]bool
	off    bool // no connection
	refuse int  // a code for who makes a repository
	made   []string
	before func(what string) // sees each question first
	list   []map[string]any  // what this sign-in can reach
	says   func(r *http.Request) (code int, head http.Header)
}

func (m *madeUpGitHub) RoundTrip(r *http.Request) (*http.Response, error) {
	what := r.Method + " " + r.URL.Path
	if m.before != nil {
		m.before(what)
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if m.off {
		return nil, errors.New("no connection")
	}
	answer := func(code int, x any) (*http.Response, error) {
		b, _ := json.Marshal(x)
		return &http.Response{StatusCode: code, Status: http.StatusText(code), Body: io.NopCloser(strings.NewReader(string(b))), Header: http.Header{}, Request: r}, nil
	}
	repo := func(n string) map[string]any { return map[string]any{"full_name": n, "private": !m.public[n]} }
	if m.says != nil {
		if code, head := m.says(r); code > 0 {
			resp, err := answer(code, map[string]string{"message": "no"})
			resp.Header = head
			return resp, err
		}
	}
	switch {
	case what == "GET /user/repos" && m.list != nil:
		per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		from := min((page-1)*per, len(m.list))
		return answer(200, m.list[from:min(from+per, len(m.list))])
	case what == "GET /user":
		return answer(200, map[string]string{"login": "me"})
	case what == "GET /user/orgs":
		return answer(200, []map[string]string{{"login": "studio"}})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/"):
		n := strings.TrimPrefix(r.URL.Path, "/repos/")
		if !there(filepath.Join(m.web, n+".git")) {
			return answer(404, map[string]string{"message": "Not Found"})
		}
		return answer(200, repo(n))
	case what == "POST /user/repos" || what == "POST /orgs/studio/repos":
		var q struct {
			Name    string
			Private *bool
		}
		json.NewDecoder(r.Body).Decode(&q)
		n := map[bool]string{true: "me/", false: "studio/"}[r.URL.Path == "/user/repos"] + q.Name
		if m.refuse > 0 {
			return answer(m.refuse, map[string]string{"message": "no"})
		}
		if there(filepath.Join(m.web, n+".git")) {
			return answer(422, map[string]any{"message": "Failed.", "errors": []map[string]string{{"message": "name already exists on this account"}}})
		}
		if q.Private == nil || !*q.Private {
			m.public[n] = true
		}
		gitIn(m.t, folder(m.t, m.web, n+".git"), "init", "-q", "--bare", "-b", "main")
		m.made = append(m.made, n)
		return answer(201, repo(n))
	}
	m.t.Errorf("it asks %s", what)
	return answer(500, nil)
}

func withMadeUp(t *testing.T, a *App, home string, names ...string) *madeUpGitHub {
	m := &madeUpGitHub{t: t, web: withGitHub(t, a, home, names...), public: map[string]bool{}}
	a.opt.GitHub = &github.Client{Web: a.opt.GitHub.Web, URL: "https://github.example", Token: func(context.Context) (string, error) { return "made-up", nil }}
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = m
	t.Cleanup(func() { a.sends.pending.Wait(); http.DefaultClient.Transport = old })
	return m
}

func (m *madeUpGitHub) holds(repo string) string {
	m.t.Helper()
	dir := filepath.Join(m.web, repo+".git")
	if !there(dir) {
		return "no repository"
	}
	return gitIn(m.t, dir, "for-each-ref", "--format=%(refname) %(objectname)")
}

// pushes is what a session in the sandbox may do there.
func pushes(a *App, dir string) string {
	return a.mayPush(work{Folder: dir, Account: "o", Place: wire.Sandbox})
}

// shutFor reports whether no session can push from a folder, or from one in it.
func shutFor(a *App, dirs ...string) bool {
	for _, d := range dirs {
		if pushes(a, d) != wire.No || !rights.Local(a.Config().Folders, d) {
			return false
		}
	}
	return true
}

func (a *App) sendAll(t *testing.T, q Publish) (err error) {
	t.Helper()
	if err := a.Publish(t.Context(), q); err != nil {
		return err
	}
	a.sends.pending.Wait()
	if s := a.sendState()[q.Path]; s.Busy {
		t.Error("it is still busy")
	} else if s.Problem != "" {
		return errors.New(s.Problem)
	}
	return nil
}

// ticks is what has a tick at first.
func ticks(x Shown) (out []string) {
	for _, t := range x.Things {
		if !t.Off {
			out = append(out, t.Name)
		}
	}
	return out
}

func see(t *testing.T, a *App, path, into string) Shown {
	t.Helper()
	x, err := a.WouldGo(t.Context(), path, into)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func open(t *testing.T, a *App, home string) (root, dir string) {
	t.Helper()
	root = folder(t, home, "work")
	if err := a.SetRoot(root); err != nil {
		t.Fatal(err)
	}
	let(t, a, wire.Change{Folder: root, Account: "o", What: wire.Push, To: wire.Yes})
	dir = folder(t, root, "recipes")
	if pushes(a, dir) != wire.Yes {
		t.Fatal("the test proves nothing")
	}
	return root, dir
}

func TestLinkAFolderThatHasGit(t *testing.T) {
	a, home := newApp(t)
	m := withMadeUp(t, a, home, "me/shop", "me/other", "me/fork")
	gitIn(t, folder(t, m.web, "me/empty.git"), "init", "-q", "--bare")
	gitIn(t, filepath.Join(m.web, "me/fork.git"), "fetch", "-q", "../shop.git", "+main:main")
	_, dir := open(t, a, home)
	gitIn(t, dir, "init", "-q", "-b", "mine")
	gitIn(t, dir, "pull", "-q", filepath.Join(m.web, "me/shop.git"), "main")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "mine")
	write(t, "changed", dir, "is.txt")
	write(t, "new", dir, "new.txt")
	state := func() string {
		b, _ := os.ReadFile(filepath.Join(dir, "is.txt"))
		return gitIn(t, dir, "for-each-ref", "refs/heads", "refs/tags") + gitIn(t, dir, "status", "--porcelain", "--branch") + gitIn(t, dir, "rev-parse", "HEAD") + string(b)
	}
	before, rules := state(), a.Config().Folders
	remotes := func() string { return gitIn(t, dir, "remote", "-v") }

	for repo, want := range map[string]string{"me/other": fitOther, "me/empty": fitEmpty} {
		if fit, err := a.LinkGit(t.Context(), dir, repo); fit != want || err != nil {
			t.Errorf("%s: %q %v", repo, fit, err)
		}
	}
	for _, repo := range []string{"me/gone", "--upload-pack=x/y", "me/..", "shop"} {
		if _, err := a.LinkGit(t.Context(), dir, repo); err == nil {
			t.Errorf("%s was linked", repo)
		}
	}
	if remotes() != "" || !rights.Same(a.Config().Folders, rules) || state() != before || gitIn(t, dir, "for-each-ref", "refs/remotes", "refs/workmate") != "" {
		t.Error("a repository that does not go changed something")
	}

	if fit, err := a.LinkGit(t.Context(), dir, "me/shop"); fit != fitLinked || err != nil {
		t.Fatal(fit, err)
	}
	if x, _ := a.About(t.Context(), dir, false); !slices.Equal(x.Repos, []string{"me/shop"}) || x.Unsent {
		t.Errorf("%+v", x)
	}
	if pushes(a, dir) != wire.Yes || state() != before {
		t.Error("it cannot push, or something changed")
	}
	if len(a.sendState()) != 0 {
		t.Error("it still says that it links")
	}
	// Linked is linked: another one only after unlinking, and then the old one is
	// in the history.
	if _, err := a.LinkGit(t.Context(), dir, "me/fork"); err == nil {
		t.Error("it took the place of one that is linked")
	}
	if err := a.ChangeHere(wire.Change{Folder: dir, What: wire.Local, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	if fit, err := a.LinkGit(t.Context(), dir, "me/fork"); fit != fitLinked || err != nil {
		t.Fatal(fit, err)
	}
	b, _ := json.Marshal(a.History(5))
	if x, _ := a.About(t.Context(), dir, false); !slices.Equal(x.Repos, []string{"me/fork"}) || !strings.Contains(string(b), "it was me/shop") || state() != before {
		t.Errorf("%+v %s", x, b)
	}
	// A place elsewhere stays, also if only a push goes there.
	a.ChangeHere(wire.Change{Folder: dir, What: wire.Local, To: wire.Yes})
	gitIn(t, dir, "config", "remote.origin.pushurl", "https://git.example/me/shop.git")
	old := remotes()
	if _, err := a.LinkGit(t.Context(), dir, "me/shop"); err == nil || remotes() != old {
		t.Error("it took the place of a remote elsewhere")
	}
}

func TestLinkingBreaksOff(t *testing.T) {
	a, home := newApp(t)
	m := withMadeUp(t, a, home, "me/shop")
	_, dir := open(t, a, home)
	gitIn(t, dir, "clone", "-q", filepath.Join(m.web, "me/shop.git"), ".")
	gitIn(t, dir, "remote", "remove", "origin")
	lock := write(t, "", dir, ".git", "config.lock") // so git cannot write the address
	if _, err := a.LinkGit(t.Context(), dir, "me/shop"); err == nil || !shutFor(a, dir) || gitIn(t, dir, "remote") != "" {
		t.Error("half linked, and open", err)
	}
	os.Remove(lock)
	if fit, err := a.LinkGit(t.Context(), dir, "me/shop"); fit != fitLinked || err != nil || pushes(a, dir) != wire.Yes {
		t.Error("trying again:", fit, err)
	}
}

func TestCreateFromAFolderWithoutGit(t *testing.T) {
	a, home := newApp(t)
	m := withMadeUp(t, a, home)
	_, dir := open(t, a, home)
	inner, kept := folder(t, dir, "notes"), folder(t, dir, "private")
	for _, d := range []string{inner, kept} {
		let(t, a, wire.Change{Folder: d, What: wire.Link, To: wire.Yes})
		write(t, "x", d, "x.txt")
	}
	let(t, a, wire.Change{Folder: kept, What: wire.Local, To: wire.Yes})
	write(t, "soup", dir, "soup.md")
	write(t, "KEY=x", dir, ".env")
	write(t, "*.log", dir, ".gitignore")
	write(t, "x", folder(t, dir, "node_modules"), "x.js")

	x := see(t, a, dir, "")
	if x.Name != "recipes" || len(x.Owners) != 2 || x.Owners[1].Name != "studio" || !slices.Equal(ticks(x), []string{".gitignore", "notes", "soup.md"}) {
		t.Fatalf("%+v", x)
	}
	if there(filepath.Join(dir, ".git")) || len(m.made) > 0 {
		t.Fatal("looking changed something")
	}
	// The whole time that it is on its way, no session can push.
	n := 0
	m.before = func(what string) {
		if strings.HasPrefix(what, "POST") {
			if n++; !shutFor(a, dir, inner, kept) {
				t.Error("open while it is on its way")
			}
			if !a.isSending(dir) || a.Publish(t.Context(), Publish{Path: dir, Owner: "me", Name: "two", Mark: x.Mark}) == nil || a.DeleteFolder(t.Context(), dir, nil) == nil {
				t.Error("two at a time")
			}
		}
	}
	if err := a.sendAll(t, Publish{Path: dir, Owner: "me", Name: "recipes", Mark: x.Mark, Take: ticks(x)}); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	if m.public["me/recipes"] {
		t.Error("nobody chose public")
	}
	list := strings.Fields(gitIn(t, filepath.Join(m.web, "me/recipes.git"), "ls-tree", "-r", "--name-only", gitIn(t, dir, "rev-parse", "HEAD")))
	if slices.Sort(list); !slices.Equal(list, []string{".gitignore", "notes/x.txt", "soup.md"}) {
		t.Errorf("it holds %q", list)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".gitignore")); !strings.HasPrefix(string(b), "*.log\n") || !strings.Contains(string(b), "/.env\n") || !strings.Contains(string(b), "/private/\n") {
		t.Errorf("%q", b)
	}
	for d, want := range map[string]string{dir: wire.Yes, inner: wire.Yes, kept: wire.No} {
		if got := pushes(a, d); got != want {
			t.Errorf("%s: %s after it", d, got)
		}
	}
	if y, _ := a.About(t.Context(), dir, false); !slices.Equal(y.Repos, []string{"me/recipes"}) || y.Unsent {
		t.Errorf("%+v", y)
	}
	if h := a.History(1); len(h) != 1 || !strings.Contains(strings.Join(h[0].Text, "\n"), "sent to me/recipes on GitHub, which is private") {
		t.Errorf("%+v", h)
	}
}

// In a folder that is unlinked itself, only this one opens, and only for the repository
// that was made. Whatever breaks off before, it is closed.
func TestCreateInAnUnlinkedFolder(t *testing.T) {
	a, home := newApp(t)
	m := withMadeUp(t, a, home)
	root, dir := open(t, a, home)
	beside := folder(t, root, "diary")
	let(t, a, wire.Change{Folder: root, What: wire.Local, To: wire.Yes})
	write(t, "soup", dir, "soup.md")
	was := asText(a.Config().Folders, dir)
	x := see(t, a, dir, "")
	q := Publish{Path: dir, Owner: "me", Name: "recipes", Mark: x.Mark, Take: ticks(x)}
	stays := func(when string) {
		t.Helper()
		if now := asText(a.Config().Folders, dir); now != was || !shutFor(a, root, beside) {
			t.Errorf("%s: the folders around it changed:\n%s\n%s", when, was, now)
		}
	}
	m.refuse = 403
	if err := a.sendAll(t, q); err == nil || !shutFor(a, dir) {
		t.Error("GitHub refuses, and it opened: ", err)
	}
	stays("GitHub refuses")
	m.refuse = 0
	m.before = func(what string) {
		if strings.HasPrefix(what, "POST") && !shutFor(a, root, dir, beside) {
			t.Error("open while it is on its way")
		}
	}
	if x = see(t, a, dir, ""); x.Problem != "" {
		t.Fatal(x.Problem)
	}
	q.Mark, q.Take = x.Mark, ticks(x)
	if err := a.sendAll(t, q); err != nil {
		t.Fatal(err)
	}
	if f := rights.Find(a.Config().Folders, dir); f == nil || f.OnlyFor != "me/recipes" || pushes(a, dir) != wire.Yes {
		t.Errorf("%+v", f)
	}
	stays("it is sent")
}

func TestCreateFromARepository(t *testing.T) {
	a, home := newApp(t)
	m := withMadeUp(t, a, home, "me/taken")
	_, dir := open(t, a, home)
	gitIn(t, dir, "init", "-q", "-b", "main")
	write(t, "KEY", dir, ".env")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "one")
	gitIn(t, dir, "branch", "side")
	gitIn(t, dir, "tag", "v1")
	write(t, "x", dir, "loose.txt")
	x := see(t, a, dir, "")
	if !x.Git || x.Others != 1 || x.Loose != 1 || !slices.Equal(x.Secrets, []string{".env"}) {
		t.Fatalf("%+v", x)
	}
	q := Publish{Path: dir, Owner: "studio", Name: "book", Mark: x.Mark, Public: true}
	nothing := func(what string, err error) {
		t.Helper()
		if err == nil || len(m.made) > 0 || rights.Find(a.Config().Folders, dir) != nil || len(a.sendState()) > 0 || gitIn(t, dir, "remote") != "" {
			t.Errorf("%s: %v, and something changed", what, err)
		}
	}
	nothing("a key in the history", a.Publish(t.Context(), q))
	q.Anyway = true
	for what, change := range map[string]func(*Publish){
		"no mark":        func(q *Publish) { q.Mark = "" },
		"a taken name":   func(q *Publish) { q.Owner, q.Name = "me", "taken" },
		"no name":        func(q *Publish) { q.Name = "" },
		"another owner":  func(q *Publish) { q.Owner = "../me" },
		"not there":      func(q *Publish) { q.Into = "me/gone" },
		"not empty":      func(q *Publish) { q.Into = "me/taken" },
		"another folder": func(q *Publish) { q.Path = home },
	} {
		y := q
		change(&y)
		nothing(what, a.Publish(t.Context(), y))
	}
	m.off = true
	nothing("offline", a.Publish(t.Context(), q))
	if _, err := a.WouldGo(t.Context(), dir, ""); err == nil || !strings.Contains(err.Error(), "cannot be reached") {
		t.Error(err)
	}
	m.off = false
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "after the screen")
	if err := a.Publish(t.Context(), q); !errors.Is(err, git.ErrChanged) {
		t.Error("it sends what nobody saw", err)
	}
	q.Mark = see(t, a, dir, "").Mark
	if err := a.sendAll(t, q); err != nil {
		t.Fatal(err)
	}
	if got, want := m.holds("studio/book"), "refs/heads/main "+gitIn(t, dir, "rev-parse", "HEAD"); got != want || !m.public["studio/book"] {
		t.Errorf("it holds %q", got)
	}
}

// A folder that a person unlinked does not go along with the repository that it
// is in, as long as they did not link it again.
func TestWhatIsUnlinkedInARepositoryStays(t *testing.T) {
	a, home := newApp(t)
	m := withMadeUp(t, a, home)
	_, dir := open(t, a, home)
	gitIn(t, dir, "init", "-q", "-b", "main")
	inner := folder(t, dir, "private")
	write(t, "x", inner, "x.txt")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "one")
	let(t, a, wire.Change{Folder: inner, What: wire.Link, To: wire.Yes}, wire.Change{Folder: inner, What: wire.Local, To: wire.Yes})
	x := see(t, a, dir, "")
	q := Publish{Path: dir, Owner: "me", Name: "recipes", Mark: x.Mark, Anyway: true}
	if !strings.Contains(x.Problem, "private. Unlinked from GitHub") || a.Publish(t.Context(), q) == nil || len(m.made) > 0 {
		t.Fatalf("%+v %v", x, m.made)
	}
	let(t, a, wire.Change{Folder: inner, What: wire.Local, To: wire.No})
	if x := see(t, a, dir, ""); x.Problem != "" {
		t.Fatal(x.Problem)
	}
	if err := a.sendAll(t, q); err != nil || pushes(a, inner) != wire.Yes {
		t.Error(err)
	}
}

// Whoever unlinks something while it is on its way is heard, also after the
// commits are there: the last step opens nothing then.
func TestUnlinkedWhileItIsOnItsWay(t *testing.T) {
	for what, x := range map[string]struct {
		here  bool
		which func(root, dir, inner string) string
	}{
		"the folder around it, on a phone":         {false, func(root, dir, inner string) string { return root }},
		"the folder around it, here":               {true, func(root, dir, inner string) string { return root }},
		"itself, which is closed already":          {false, func(root, dir, inner string) string { return dir }},
		"a folder in it, which is closed already":  {true, func(root, dir, inner string) string { return inner }},
		"another folder, so it is linked as usual": {true, func(root, dir, inner string) string { return filepath.Join(root, "other") }},
	} {
		for _, when := range []string{"before it is sent", "after that"} {
			t.Run(what+", "+when, func(t *testing.T) {
				a, home := newApp(t)
				m := withMadeUp(t, a, home)
				root, dir := open(t, a, home)
				inner := folder(t, dir, "notes")
				for _, d := range []string{inner, folder(t, root, "other")} {
					let(t, a, wire.Change{Folder: d, What: wire.Link, To: wire.Yes})
				}
				write(t, "x", inner, "x.txt")
				no := func() {
					if err := a.Change("phone", x.here, false, wire.Change{Folder: x.which(root, dir, inner), What: wire.Local, To: wire.Yes}); err != nil {
						t.Error(err)
					}
				}
				into, done := "", make(chan bool)
				if when == "after that" {
					// GitHub waits with the commits until the test has the lock that the step
					// after the sending needs.
					into = "me/recipes"
					bare := folder(t, m.web, into+".git")
					gitIn(t, bare, "init", "-q", "--bare", "-b", "main")
					write(t, "#!/bin/sh\nwhile [ ! -e go ]; do sleep 0.1; done\n", folder(t, bare, "hooks"), "pre-receive")
					os.Chmod(filepath.Join(bare, "hooks", "pre-receive"), 0o700)
					go func() {
						defer close(done)
						for end := time.Now().Add(20 * time.Second); a.sendState()[dir].Step != stepSend && time.Now().Before(end); {
							time.Sleep(time.Millisecond)
						}
						defer a.holdClone(dir)()
						write(t, "", bare, "go")
						for end := time.Now().Add(20 * time.Second); m.holds(into) == "" && time.Now().Before(end); {
							time.Sleep(20 * time.Millisecond)
						}
						no()
					}()
				} else {
					close(done)
					m.before = func(what string) {
						if strings.HasPrefix(what, "POST") {
							no()
						}
					}
				}
				s := see(t, a, dir, into)
				err := a.sendAll(t, Publish{Path: dir, Owner: "me", Name: "recipes", Into: into, Mark: s.Mark, Take: ticks(s)})
				<-done
				if strings.HasPrefix(what, "another") {
					if err != nil || pushes(a, dir) != wire.Yes || pushes(a, inner) != wire.Yes {
						t.Error(err)
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), "was unlinked in the meantime") || !shutFor(a, dir, inner) {
					t.Errorf("it opened: %v", err)
				}
				if sent := m.holds("me/recipes") != ""; sent != (when == "after that") {
					t.Errorf("sent: %v", sent)
				}
				if len(a.sends.inner[dir]) > 0 {
					t.Error("the next time would open a folder that somebody unlinked")
				}
			})
		}
	}
}

// Each step breaks off once. The folder stays closed, nothing is lost, and the
// same again brings it to its end.
func TestEachBreakLeavesAClosedFolder(t *testing.T) {
	for name, x := range map[string]struct {
		breaks func(m *madeUpGitHub, dir string) (mend func())
		unsent bool // the repository is there
	}{
		"the connection, before the repository": {func(m *madeUpGitHub, dir string) func() {
			m.before = func(what string) { m.off = strings.HasPrefix(what, "POST") }
			return func() { m.before = nil; m.off = false }
		}, false},
		"the answer to making it does not arrive": {func(m *madeUpGitHub, dir string) func() {
			m.before = func(what string) {
				if m.off = strings.HasPrefix(what, "POST"); m.off {
					gitIn(m.t, folder(m.t, m.web, "me/recipes.git"), "init", "-q", "--bare", "-b", "main")
				}
			}
			return func() { m.before = nil; m.off = false }
		}, false},
		"GitHub refuses": {func(m *madeUpGitHub, dir string) func() { m.refuse = 403; return func() { m.refuse = 0 } }, false},
		"the address cannot be written": {func(m *madeUpGitHub, dir string) func() {
			lock := filepath.Join(dir, ".git", "config.lock")
			m.before = func(what string) {
				if strings.HasPrefix(what, "POST") {
					write(m.t, "", lock)
				}
			}
			return func() { m.before = nil; os.Remove(lock) }
		}, false},
		"the sending": {func(m *madeUpGitHub, dir string) func() {
			// The repository is away when git comes with the commits.
			from, to := filepath.Join(m.web, "me/recipes.git", "HEAD"), filepath.Join(m.web, "away")
			old := http.DefaultClient.Transport
			http.DefaultClient.Transport = after(func(r *http.Request) (*http.Response, error) {
				resp, err := old.RoundTrip(r)
				if r.Method == http.MethodPost {
					if err := os.Rename(from, to); err != nil {
						m.t.Error(err)
					}
				}
				return resp, err
			})
			return func() { http.DefaultClient.Transport = old; os.Rename(to, from) }
		}, true},
		"the last step": {func(m *madeUpGitHub, dir string) func() { return func() {} }, true},
	} {
		for _, withGit := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", with git"}[withGit], func(t *testing.T) {
				a, home := newApp(t)
				m := withMadeUp(t, a, home)
				_, dir := open(t, a, home)
				write(t, "soup", dir, "soup.md")
				if withGit {
					gitIn(t, dir, "init", "-q", "-b", "main")
					gitIn(t, dir, "add", ".")
					gitIn(t, dir, "commit", "-q", "-m", "one")
				}
				s := see(t, a, dir, "")
				q := Publish{Path: dir, Owner: "me", Name: "recipes", Mark: s.Mark, Take: ticks(s)}
				mend := x.breaks(m, dir)
				if name == "the last step" { // it cannot write what it does
					history := a.historyFile()
					m.before = func(what string) {
						if strings.HasPrefix(what, "POST") {
							os.Rename(history, history+".old")
							os.Mkdir(history, 0o700)
						}
					}
					mend = func() { m.before = nil; os.Remove(history); os.Rename(history+".old", history) }
				}
				err := a.sendAll(t, q)
				if err == nil {
					t.Fatal("it did not break off")
				}
				told := a.sendState()[dir]
				mend()
				b, _ := os.ReadFile(filepath.Join(dir, "soup.md"))
				if !shutFor(a, dir) || string(b) != "soup" || gitIn(t, dir, "status", "--porcelain") != "" {
					t.Errorf("open, or something is lost: %v", err)
				}
				about, _ := a.About(t.Context(), dir, false)
				if !about.Git || about.Unsent != (x.unsent && name != "the last step") {
					t.Errorf("%+v after %v", about, err)
				}
				// The app starts again, and the screen shows what goes: the same commit.
				a.sends.mu.Lock()
				a.sends.all, a.sends.inner = nil, nil
				a.sends.mu.Unlock()
				q.Name, q.Owner, q.Into = "recipes", "me", ""
				if about.Unsent {
					q.Into = "me/recipes"
				}
				y := see(t, a, dir, q.Into)
				if q.Mark = y.Mark; y.Mark != told.Mark || y.Commits != 1 || y.Public {
					t.Errorf("%+v, and it told %+v", y, told)
				}
				if err := a.sendAll(t, q); err != nil {
					t.Fatal("trying again:", err)
				}
				if got, want := m.holds("me/recipes"), gitIn(t, dir, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads"); got != want || m.public["me/recipes"] {
					t.Errorf("it holds %q", got)
				}
				if pushes(a, dir) != wire.Yes || len(a.sendState()) != 0 {
					t.Error("it stays closed")
				}
			})
		}
	}
}

type after func(*http.Request) (*http.Response, error)

func (f after) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A repository that is there already never becomes more open than the screen said.
func TestAnEmptyRepositoryThatEverybodyCanSee(t *testing.T) {
	a, home := newApp(t)
	m := withMadeUp(t, a, home)
	for _, n := range []string{"me/open", "me/shut"} {
		gitIn(t, folder(t, m.web, n+".git"), "init", "-q", "--bare")
	}
	m.public["me/open"] = true
	_, dir := open(t, a, home)
	write(t, "soup", dir, "soup.md")
	x := see(t, a, dir, "")
	for _, q := range []Publish{{Owner: "me", Name: "open"}, {Into: "me/open"}, {Owner: "me", Name: "shut", Public: true}} {
		q.Path, q.Mark, q.Take = dir, x.Mark, ticks(x)
		if err := a.Publish(t.Context(), q); err == nil || !strings.Contains(err.Error(), "exists already") || m.holds("me/open") != "" {
			t.Errorf("%+v: %v", q, err)
		}
	}
	if y := see(t, a, dir, "me/open"); !y.Public || y.Into != "me/open" {
		t.Errorf("the screen does not say it: %+v", y)
	}
	if err := a.sendAll(t, Publish{Path: dir, Into: "me/open", Public: true, Mark: x.Mark, Take: ticks(x)}); err != nil || m.holds("me/open") == "" {
		t.Error(err)
	}
}

func TestLeaveWhatWasNotSent(t *testing.T) {
	a, home := newApp(t)
	withMadeUp(t, a, home)
	_, dir := open(t, a, home)
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "one")
	gitIn(t, dir, "remote", "add", "origin", "https://github.com/me/recipes.git")
	if a.LeaveUnsent(t.Context(), dir) == nil {
		t.Error("it forgets the address of a folder that is linked")
	}
	a.ChangeHere(wire.Change{Folder: dir, What: wire.Local, To: wire.Yes})
	if err := a.LeaveUnsent(t.Context(), dir); err != nil || gitIn(t, dir, "remote") != "" || !shutFor(a, dir) {
		t.Error(err)
	}
	if a.LeaveUnsent(t.Context(), dir) == nil {
		t.Error("there is nothing to leave")
	}
}

func TestFoldersThatGetNoRepository(t *testing.T) {
	a, home := newApp(t)
	m := withMadeUp(t, a, home, "me/shop")
	root, dir := open(t, a, home)
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
	gitIn(t, dir, "worktree", "add", "-q", "--detach", filepath.Join(root, "copy"))
	holder := folder(t, root, "clients")
	if err := a.ChangeHere(link(holder, "me/shop", wire.Yes)); err != nil {
		t.Fatal(err)
	}
	loose := folder(t, root, "loose")
	gitIn(t, folder(t, loose, "one"), "init", "-q")
	signIns := folder(t, root, "sign-ins")
	a.keep(func(c *Config) { c.Accounts[0].Dir = folder(t, signIns, "claude") })
	for p, why := range map[string]string{
		root: "your work folder", loose: "holds repositories", holder: "holds repositories", signIns: "holds sign-ins", home: "", filepath.Join(root, "gone"): "",
		folder(t, dir, "deeper"): "part of the repository", filepath.Join(root, "copy"): "copy of a repository",
	} {
		if _, err := a.WouldGo(t.Context(), p, ""); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if len(m.made) > 0 {
		t.Error(m.made)
	}
}

// Only a person in the window can create or send.
func TestOnlyThePersonHereSends(t *testing.T) {
	a, home := newApp(t)
	m := withMadeUp(t, a, home, "me/shop")
	_, dir := open(t, a, home)
	write(t, "soup", dir, "soup.md")
	h := a.Window(Desktop{LoginURL: func() string { return "" }})
	call := func(method, path string, body any) (int, string) {
		b, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(string(b))))
		return w.Code, w.Body.String()
	}
	code, text := call("GET", "/app/folder/publish?path="+url.QueryEscape(dir), nil)
	var x Shown
	if json.Unmarshal([]byte(text), &x); code != 200 || x.Mark == "" {
		t.Fatal(code, text)
	}
	q := map[string]any{"path": dir, "owner": "me", "name": "recipes", "mark": x.Mark, "take": ticks(x)}

	// A session has the mouse of this computer.
	a.guard(1)
	for _, p := range []string{"publish", "link", "leave"} {
		if code, _ := call("POST", "/app/folder/"+p, q); code != http.StatusForbidden {
			t.Errorf("%s: a session could press it: %d", p, code)
		}
	}
	a.guard(-1)
	if len(m.made) > 0 || there(filepath.Join(dir, ".git")) {
		t.Fatal("something happened")
	}

	// The tools of an agent, and what the sandbox may ask of GitHub.
	b, _ := json.Marshal(tools)
	for _, word := range []string{"publish", "create a repository", "/app/"} {
		if strings.Contains(strings.ToLower(string(b)), word) {
			t.Errorf("an agent has a tool that says %q", word)
		}
	}
	let(t, a, wire.Change{Folder: dir, What: wire.Link, To: wire.Yes})
	a.works.change("box", func(w *work) { w.Folder, w.Account, w.Place = dir, "o", wire.Sandbox })
	for _, p := range []string{"/user/repos", "/orgs/studio/repos", "/repos/me/shop/generate", "/repos/me/shop/forks", "/app/folder/publish"} {
		w := httptest.NewRecorder()
		a.gitHub("box", w, httptest.NewRequest("POST", p, strings.NewReader(`{"name":"x"}`)))
		if w.Code != http.StatusForbidden {
			t.Errorf("the sandbox gets %d at %s", w.Code, p)
		}
	}

	// The person does it, and no public is private.
	old := q["mark"]
	q["mark"] = "files x"
	if code, _ := call("POST", "/app/folder/publish", q); code != http.StatusConflict {
		t.Errorf("another mark: %d", code)
	}
	q["mark"] = old
	if code, text := call("POST", "/app/folder/publish", q); code != http.StatusNoContent {
		t.Fatal(code, text)
	}
	a.sends.pending.Wait()
	if !slices.Equal(m.made, []string{"me/recipes"}) || m.public["me/recipes"] || m.holds("me/recipes") == "" {
		t.Errorf("%v %v", m.made, m.public)
	}
	if code, text := call("GET", "/app/status", nil); code != 200 || !strings.Contains(text, `"sends":{}`) {
		t.Error(code, text)
	}
}

func TestPlainWords(t *testing.T) {
	for text, want := range map[string]string{
		"git: fatal: unable to access 'https://github.com/a/b.git/': Could not resolve host: github.com":                                                           "cannot be reached",
		"git: remote: Repository not found.\nfatal: repository 'https://github.com/a/b.git/' not found":                                                            "not found on GitHub",
		"git: error: failed\n! [remote rejected] (refusing to allow an OAuth App to create or update workflow `.github/workflows/x.yml` without `workflow` scope)": "gh auth refresh -s workflow",
		"git: something else": "Git says: something else",
		git.ErrStill.Error():  "stood still",
	} {
		err := errors.New(text)
		if text == git.ErrStill.Error() {
			err = git.ErrStill
		}
		if got := plainGit(t.Context(), "a/b", err); !strings.Contains(got, want) {
			t.Errorf("%s: %s", text, got)
		}
	}
}

// To send it again the window has to know what the person chose, also after they
// closed the screen.
func TestWhoCanSeeItIsKeptUntilItIsThere(t *testing.T) {
	a, home := newApp(t)
	m := withMadeUp(t, a, home)
	_, dir := open(t, a, home)
	write(t, "soup", dir, "soup.md")
	m.refuse = 403
	for _, public := range []bool{true, false} {
		x := see(t, a, dir, "")
		if a.sendAll(t, Publish{Path: dir, Owner: "me", Name: "recipes", Mark: x.Mark, Take: ticks(x), Public: public}) == nil {
			t.Fatal("GitHub refuses, and it went")
		}
		b, _ := json.Marshal(a.sendState()[dir])
		if strings.Contains(string(b), `"public":true`) != public {
			t.Errorf("everybody can see it %v: %s", public, b)
		}
	}
}
