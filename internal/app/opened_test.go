package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// lone is an unlinked folder where one account has it all, with a repository in it
// that is open for me/shop, one that is not, and a folder without git.
type lone struct {
	t                         *testing.T
	a                         *App
	root, shop, other, beside string
	web                       string
	was                       []wire.Folder // before it was opened
	sent                      atomic.Int32  // questions to GitHub through the gate
}

func newLone(t *testing.T) *lone {
	t.Helper()
	a, home := newApp(t)
	x := loneIn(t, a, home, "o")
	x.opens("me/shop")
	return x
}

// loneIn makes that, but opens nothing yet.
func loneIn(t *testing.T, a *App, home, account string) *lone {
	t.Helper()
	x := &lone{t: t, a: a, root: folder(t, home, "work")}
	x.web = withGitHub(t, a, home, "me/shop", "me/site")
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { x.sent.Add(1); io.WriteString(w, `[]`) }))
	t.Cleanup(hub.Close)
	a.opt.GitHub = &github.Client{Web: a.opt.GitHub.Web, URL: hub.URL, Token: func(context.Context) (string, error) { return "x", nil }}
	a.LinkFolder(x.root)
	land := func(repo string) wire.Change {
		return wire.Change{Folder: x.root, What: wire.Always, Allow: kinds.Land + repo, To: wire.Yes}
	}
	let(t, a, append(all(x.root, account), land("me/shop"), land("me/site"))...) // so nothing asks, and what is refused is refused for this
	let(t, a, wire.Change{Folder: x.root, What: wire.Local, To: wire.Yes})
	x.shop, x.other, x.beside = x.clone("me/shop", "shop"), x.clone("me/site", "site"), folder(t, x.root, "beside")
	x.was = a.Config().Folders
	return x
}

func (x *lone) url(repo string) string { return x.a.opt.GitHub.Web + "/" + repo + ".git" }

func (x *lone) clone(repo, name string) string {
	x.t.Helper()
	gitIn(x.t, x.root, "clone", "-q", x.url(repo), name)
	return filepath.Join(x.root, name)
}

func (x *lone) opens(repo string) {
	x.t.Helper()
	if fit, err := x.a.LinkGit(x.t.Context(), x.shop, repo); fit != fitLinked || err != nil {
		x.t.Fatal(fit, err)
	}
	if !x.open(repo) {
		x.t.Fatalf("it is not open: %+v", x.a.Config().Folders)
	}
	x.sessions()
}

// sessions are in it, around it and beside it, on the computer and in the sandbox.
func (x *lone) sessions() {
	for id, w := range map[string]work{
		"in": {Folder: x.shop, Place: wire.Direct, Branch: "main"}, "around": {Folder: x.root, Place: wire.Direct}, "beside": {Folder: x.beside, Place: wire.Direct}, "other": {Folder: x.other, Place: wire.Direct, Branch: "main"},
		"box": {Folder: x.shop, Place: wire.Sandbox, Box: "/work/shop"}, "around box": {Folder: x.root, Place: wire.Sandbox}, "other box": {Folder: x.other, Place: wire.Sandbox, Box: "/work/site"},
	} {
		x.a.works.change(id, func(is *work) { *is = w; is.Account = "o" })
	}
}

// restart is a new start of the app, after something happened while it was off.
func (x *lone) restart(meanwhile func()) {
	x.t.Helper()
	x.a.repos.pending.Wait()
	x.a.outbox.file.Close()
	meanwhile()
	a, err := Open(Options{Dir: x.a.opt.Dir, Client: &http.Client{}, Agent: &agent.Host{}, GitHub: x.a.opt.GitHub})
	if err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { a.repos.pending.Wait(); a.outbox.file.Close() })
	x.a = a
	x.sessions()
}

func (x *lone) rules() *wire.Folder { return rights.Find(x.a.Config().Folders, x.shop) }

// open reports whether it is open for this repository.
func (x *lone) open(repo string) bool {
	f := x.rules()
	return f != nil && !f.Local && f.OnlyFor == repo && pushes(x.a, x.shop) == wire.Yes && pushes(x.a, filepath.Join(x.shop, "deep")) == wire.Yes
}

// push uses the push tool in a session.
func (x *lone) push(session string) (string, bool) {
	return x.a.push(session, x.a.works.get(session), nil)
}

// gate reports whether a question of the sandbox about a repository goes to GitHub.
func (x *lone) gate(session, repo string) bool {
	was, w := x.sent.Load(), httptest.NewRecorder()
	x.a.gitHub(session, w, httptest.NewRequest("GET", "http://api.github.com/repos/"+repo+"/pulls", nil))
	return x.sent.Load() > was
}

func (x *lone) merges(session, folder, repo string) bool {
	_, _, _, err := x.a.mergesIn(session, folder, "", repo) // also if it asks a person first
	return err == nil
}

func (x *lone) holds(repo string) string {
	return gitIn(x.t, filepath.Join(x.web, repo+".git"), "for-each-ref")
}

func (x *lone) text() string {
	b, _ := json.Marshal(x.a.History(1))
	return string(b)
}

func asText(list []wire.Folder, but string) string {
	b, _ := json.MarshalIndent(slices.DeleteFunc(slices.Clone(list), func(f wire.Folder) bool { return f.Path == but }), "", " ")
	return string(b)
}

// refuses checks that nothing goes to GitHub: from none of the folders, or with open from
// all but the one that is open. And that these have the rules that they had.
func (x *lone) refuses(when string, open bool) {
	x.t.Helper()
	if was, now := asText(x.was, x.shop), asText(x.a.Config().Folders, x.shop); was != now {
		x.t.Errorf("%s: the other folders changed:\n%s\n%s", when, was, now)
	}
	shop, site := x.holds("me/shop"), x.holds("me/site")
	ids, dirs := []string{"around", "beside", "other", "around box", "other box"}, []string{x.root, x.beside, x.other, folder(x.t, x.beside, "deep")}
	if !open {
		ids, dirs = append(ids, "in", "box"), append(dirs, x.shop)
	}
	if !shutFor(x.a, dirs...) {
		x.t.Errorf("%s: one of the folders can push", when)
	}
	for _, id := range ids {
		if text, ok := x.push(id); ok {
			x.t.Errorf("%s: %s: the push tool: %s", when, id, text)
		}
		for _, repo := range []string{"me/shop", "me/site"} {
			if x.gate(id, repo) {
				x.t.Errorf("%s: %s: the gate goes on to %s", when, id, repo)
			}
			for _, dir := range []string{x.root, x.shop, x.other, x.beside} {
				if x.merges(id, dir, repo) {
					x.t.Errorf("%s: %s merges in %s, for %s", when, id, repo, dir)
				}
			}
		}
		if strings.HasSuffix(id, "box") {
			continue
		}
		for _, c := range []string{"git push", "git push origin HEAD", "cd " + slashed(x.shop) + " && git push origin HEAD", "git -C " + slashed(x.shop) + " push origin HEAD", "cd " + slashed(x.shop) + " && gh pr create --fill", "gh pr create -R me/shop", "gh api repos/me/shop", "gh pr merge 3 -R me/shop"} {
			if got := runIn(x.a, id, c); got != wire.No {
				x.t.Errorf("%s: %s: %s: %s", when, id, c, got)
			}
		}
		if got := runIn(x.a, id, "git commit -m x"); there(x.a.works.get(id).Folder) && got != wire.Yes {
			x.t.Errorf("%s: %s cannot commit any more: %s", when, id, got)
		}
	}
	if x.holds("me/shop") != shop || x.holds("me/site") != site {
		x.t.Errorf("%s: something was pushed", when)
	}
}

func slashed(p string) string { return `"` + filepath.ToSlash(p) + `"` }

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// All around the one that opens stays as it was, also after a restart.
func TestOpenForOneInAnUnlinkedFolder(t *testing.T) {
	a, home := newApp(t)
	x := loneIn(t, a, home, "o")
	x.sessions()
	x.refuses("before", false)
	x.opens("me/shop")
	if h := x.text(); !strings.Contains(h, "only to me/shop on GitHub, and to nothing else there") {
		t.Errorf("the history: %s", h)
	}
	works := func(when string) {
		t.Helper()
		x.refuses(when, true)
		gitIn(t, x.shop, "commit", "-q", "--allow-empty", "-m", "mine")
		before := x.holds("me/shop")
		if text, ok := x.push("in"); !ok || x.holds("me/shop") == before {
			t.Errorf("%s: it does not push: %s", when, text)
		}
		if !x.open("me/shop") || !x.gate("box", "me/shop") || !x.merges("in", x.shop, "me/shop") || runIn(x.a, "in", "git push origin HEAD") != wire.Yes || runIn(x.a, "in", "gh pr create -R me/shop --fill") != wire.Yes {
			t.Errorf("%s: it does not go to its own repository", when)
		}
	}
	works("opened")
	x.restart(func() {})
	works("after a restart")
	if x.gate("box", "me/site") || x.merges("in", x.shop, "me/site") || x.merges("in", x.other, "me/site") {
		t.Error("it goes to another repository")
	}
}

// What was approved for good for GitHub slept in the unlinked folder.
func TestNothingWakesUpInIt(t *testing.T) {
	a, home := newApp(t)
	x := loneIn(t, a, home, "o")
	asleep := []string{"issues me/shop", "pulls me/shop", "comments me/shop", "labels me/shop", "people me/shop", "run git push", "run gh pr create"}
	changes := []wire.Change{}
	for _, k := range append(asleep, "run go test") {
		changes = append(changes, always(x.root, k, wire.Yes))
	}
	let(t, a, changes...)
	x.was = a.Config().Folders
	x.opens("me/shop")
	mine, outer := x.rules().Always["o"], rights.Find(a.Config().Folders, x.root).Always["o"]
	for _, k := range asleep {
		if slices.Contains(mine, k) || !slices.Contains(outer, k) {
			t.Errorf("%s: %q in the new folder, %q around it", k, mine, outer)
		}
	}
	if !slices.Contains(mine, "run go test") || !slices.Contains(mine, kinds.Auto) {
		t.Errorf("something else is gone: %q", mine)
	}
	x.refuses("with lasting yeses", true)
}

// Agents may push there as the folder around it says.
func TestPushingThereGoesByTheOuterFolder(t *testing.T) {
	for _, level := range []string{wire.Yes, wire.Asks, wire.No} {
		a, home := newApp(t)
		x := loneIn(t, a, home, "o")
		let(t, a, wire.Change{Folder: x.root, Account: "o", What: wire.Push, To: level})
		if fit, err := a.LinkGit(t.Context(), x.shop, "me/shop"); fit != fitLinked || err != nil {
			t.Fatal(fit, err)
		}
		x.sessions()
		if f := x.rules(); f == nil || !rights.IsOnly(f) || pushes(a, x.shop) != level || pushes(a, x.root) != wire.No {
			t.Errorf("%s: %+v", level, f)
		}
		if got := runIn(a, "in", "git push origin HEAD"); (got == wire.Yes) != (level == wire.Yes) {
			t.Errorf("%s: with auto mode git push gets %s", level, got)
		}
	}
}

// Each row of the table in the plan about what happens to a folder that is open for one
// repository, while the app runs and while it is off.
func TestWhatHappensToAnOpenFolder(t *testing.T) { whatHappens(t, false) }

func TestWhatHappenedWhileTheAppWasOff(t *testing.T) { whatHappens(t, true) }

func whatHappens(t *testing.T, off bool) {
	const open, shut, gone = "open", "shut", "gone"
	type row struct {
		what, then string
		do         func(x *lone)
		after      func(x *lone) // what comes at that path later; it stays closed
	}
	again := func(x *lone) { ok(x.t, os.RemoveAll(x.shop)); x.clone("me/shop", "shop") }
	rows := []row{
		{"nothing", open, func(x *lone) {}, nil},
		{"a commit, and another remote beside it", open, func(x *lone) {
			gitIn(x.t, x.shop, "commit", "-q", "--allow-empty", "-m", "x")
			gitIn(x.t, x.shop, "remote", "add", "upstream", x.url("me/site"))
		}, nil},
		{"it is gone", gone, func(x *lone) { ok(x.t, os.RemoveAll(x.shop)) }, func(x *lone) { x.clone("me/shop", "shop") }},
		{"it was moved by hand", gone, func(x *lone) { ok(x.t, os.Rename(x.shop, filepath.Join(x.root, "moved"))) }, func(x *lone) {
			if !shutFor(x.a, filepath.Join(x.root, "moved")) {
				x.t.Error("the yes moved along")
			}
			x.clone("me/shop", "shop")
		}},
		{"another repository", shut, func(x *lone) { ok(x.t, os.RemoveAll(x.shop)); x.clone("me/site", "shop") }, again},
		{"no repository", shut, func(x *lone) { ok(x.t, os.RemoveAll(x.shop)); write(x.t, "x", folder(x.t, x.shop), "x") }, again},
		{"its git is gone", shut, func(x *lone) { ok(x.t, os.RemoveAll(filepath.Join(x.shop, ".git"))) }, again},
		{"a file", shut, func(x *lone) { ok(x.t, os.RemoveAll(x.shop)); write(x.t, "x", x.shop) }, again},
		{"another address", shut, func(x *lone) { gitIn(x.t, x.shop, "remote", "set-url", "origin", x.url("me/site")) }, again},
		{"another address for pushing", shut, func(x *lone) { gitIn(x.t, x.shop, "config", "remote.origin.pushurl", x.url("me/site")) }, again},
		{"git reads another address", shut, func(x *lone) { gitIn(x.t, x.shop, "config", "url."+x.url("me/site")+".insteadOf", x.url("me/shop")) }, again},
		{"git cannot be read", shut, func(x *lone) { write(x.t, "[broken", x.shop, ".git", "config") }, again},
		{"the disk is away", open, func(x *lone) { ok(x.t, os.Rename(x.root, x.root+" away")) }, nil},
		{"the disk is away, and its place is empty", open, func(x *lone) {
			ok(x.t, os.Rename(x.root, x.root+" away"))
			folder(x.t, x.root)
		}, nil},
	}
	for kind, link := range links() {
		rows = append(rows, row{"a " + kind + " to elsewhere", shut, func(x *lone) {
			to := filepath.Join(filepath.Dir(x.root), "elsewhere")
			ok(x.t, os.Rename(x.shop, to))
			link(x.t, to, x.shop)
		}, func(x *lone) { ok(x.t, os.Remove(x.shop)); x.clone("me/shop", "shop") }})
	}
	for _, r := range rows {
		t.Run(r.what, func(t *testing.T) {
			x := newLone(t)
			if off {
				x.restart(func() { r.do(x) })
			} else {
				r.do(x)
				ok(t, x.a.settleOpened(t.Context()))
			}
			f := x.rules()
			is := map[bool]string{true: gone}[f == nil]
			if f != nil && f.OnlyFor == "me/shop" {
				is = map[bool]string{true: shut, false: open}[f.Local]
			}
			if is != r.then {
				t.Fatalf("%s, not %s: %+v", is, r.then, f)
			}
			if away := x.root + " away"; there(away) { // it comes back
				os.Remove(x.root)
				ok(t, os.Rename(away, x.root))
				ok(t, x.a.settleOpened(t.Context()))
			}
			if r.then == open {
				if !x.open("me/shop") {
					t.Errorf("it is closed: %+v", x.rules())
				}
				x.refuses(r.what, true)
				return
			}
			if h := x.text(); !strings.Contains(h, "shop: ") || !strings.Contains(h, "me/shop") {
				t.Errorf("the history does not say it: %s", h)
			}
			if !shutFor(x.a, x.shop) {
				t.Errorf("it can push: %+v", f)
			}
			r.after(x)
			if off {
				x.restart(func() {})
			} else {
				ok(t, x.a.settleOpened(t.Context()))
			}
			x.refuses("the right one is there again", false)
		})
	}
}

func TestANewFolderInThePlaceOfOneThatIsGone(t *testing.T) {
	x := newLone(t)
	ok(t, os.RemoveAll(x.shop))
	x.a.lookIn(t.Context(), wire.Command{Type: wire.Make, Folder: x.root, Text: "shop"})
	if f := x.rules(); !there(x.shop) || f != nil && !f.Local {
		t.Fatalf("a new folder is open: %+v", f)
	}
	ok(t, os.Remove(x.shop))
	x.clone("me/shop", "shop") // what somebody then puts there
	x.refuses("a new folder", false)
}

// A clone that Workmate gets can come in such a place too.
func TestACloneInThePlaceOfOneThatIsGone(t *testing.T) {
	x := newLone(t)
	at := filepath.Join(x.shop, "site")
	x.a.keep(func(c *Config) {
		c.Folders = rights.Clone(c.Folders)
		rights.Find(c.Folders, x.shop).Repos = []string{"me/site"}
		f := *rights.Find(c.Folders, x.shop)
		f.Path, f.Repos = at, nil
		c.Folders = append(c.Folders, f)
	})
	if err := x.a.cloneRepo(t.Context(), x.shop, "me/site", at); err != nil {
		t.Fatal(err)
	}
	if f := rights.Find(x.a.Config().Folders, at); f == nil || !f.Local || pushes(x.a, at) != wire.No {
		t.Errorf("it is open: %+v", f)
	}
}

// Workmate looks at each of these moments, and not only now and then.
func TestWhenItLooks(t *testing.T) {
	elsewhere := func(x *lone) { gitIn(t, x.shop, "remote", "set-url", "origin", x.url("me/site")) }
	for _, m := range []struct {
		what string
		do   func(x *lone)
	}{
		{"the start", func(x *lone) { x.restart(func() {}) }},
		{"a push", func(x *lone) {
			gitIn(t, x.shop, "commit", "-q", "--allow-empty", "-m", "x")
			was := x.holds("me/site")
			if text, ok := x.push("in"); ok || x.holds("me/site") != was || !strings.Contains(text, "It was only linked to me/shop") {
				t.Errorf("the push tool: %s", text)
			}
		}},
		{"a question of the sandbox", func(x *lone) {
			if x.gate("box", "me/shop") || x.gate("box", "me/site") {
				t.Error("the gate goes on")
			}
		}},
		{"a merge", func(x *lone) {
			if x.merges("in", x.shop, "me/shop") {
				t.Error("it merges")
			}
		}},
		{"each minute", func(x *lone) {
			was := missingEvery
			missingEvery = time.Millisecond
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			done := make(chan struct{})
			go func() { x.a.watchMissing(ctx); close(done) }()
			for ctx.Err() == nil && !x.rules().Local {
				time.Sleep(5 * time.Millisecond)
			}
			cancel()
			<-done
			missingEvery = was
		}},
	} {
		t.Run(m.what, func(t *testing.T) {
			x := newLone(t)
			elsewhere(x)
			m.do(x)
			if f := x.rules(); f == nil || !f.Local {
				t.Errorf("it is still open: %+v", f)
			}
		})
	}
}

// Also before a turn, so that the agent hears how it is now.
func TestItLooksBeforeATurn(t *testing.T) {
	m := newMemoryTest(t, 16<<30)
	home, err := filepath.EvalSymlinks(t.TempDir())
	ok(t, err)
	x := loneIn(t, m.App, home, "default")
	if fit, err := m.LinkGit(t.Context(), x.shop, "me/shop"); fit != fitLinked || err != nil {
		t.Fatal(fit, err)
	}
	gitIn(t, x.shop, "remote", "set-url", "origin", x.url("me/site"))
	m.do(t.Context(), wire.Command{Type: wire.User, Session: "s", ID: "one", Folder: x.shop, Account: "default", Place: wire.Direct, Text: "think"})
	m.until("it is at work", func() bool { return m.opt.Agent.Working("s") })
	if f := x.rules(); f == nil || !f.Local {
		t.Errorf("it is still open: %+v", f)
	}
}

// Who only has folders from before this pays nothing for it: git is not asked. And an
// answer that somebody did not wait for closes nothing, but nothing goes either.
func TestLookingCostsNothingElsewhere(t *testing.T) {
	x := newLone(t)
	over, cancel := context.WithCancel(t.Context())
	cancel()
	for _, at := range []string{x.root, x.beside, x.other} {
		if err := x.a.settleOpened(over, at); err != nil {
			t.Errorf("it looks for %s: %v", at, err)
		}
	}
	if x.a.settleOpened(over) == nil || x.a.settleOpened(over, filepath.Join(x.shop, "deep")) == nil {
		t.Error("it does not look")
	}
	if !x.open("me/shop") {
		t.Error("it closed without an answer")
	}
	let(t, x.a, wire.Change{Folder: x.shop, What: wire.Link, To: wire.No})
	if err := x.a.settleOpened(over); err != nil {
		t.Errorf("it looks where nothing is open: %v", err)
	}
}

// All ways out of the open folder lead to its own repository.
func TestTheWaysOutOfAnOpenFolder(t *testing.T) {
	x := newLone(t)
	gitIn(t, x.shop, "remote", "add", "upstream", x.url("me/site"))
	for command, want := range map[string]string{
		"git push origin HEAD":                         wire.Yes,
		"git push":                                     wire.Yes,
		"git push -u origin HEAD":                      wire.Yes,
		"gh pr create -R me/shop --fill":               wire.Yes,
		"gh api repos/me/shop/issues":                  wire.Yes,
		"git commit -m x":                              wire.Yes,
		"git push upstream HEAD":                       wire.No,
		"git push " + x.url("me/site") + " HEAD":       wire.No,
		"git push https://github.com/me/site.git HEAD": wire.No,
		"git push git@github.com:me/site.git HEAD":     wire.No,
		"git push ../site HEAD":                        wire.No,
		"git push nobody HEAD":                         wire.No,
		"gh pr create -R me/site --fill":               wire.No,
		"gh pr create --repo=me/site":                  wire.No,
		"gh pr merge 3 --repo me/site":                 wire.No,
		"gh api repos/me/site/issues":                  wire.No,
		"GH_REPO=me/site gh pr list":                   wire.No,
		"gh pr list":                                   wire.No, // it could choose the other one
		"cd ../site && git push origin HEAD":           wire.No,
		"git -C ../site push origin HEAD":              wire.No,
	} {
		if got := runIn(x.a, "in", command); got != want {
			t.Errorf("%s: %s, not %s", command, got, want)
		}
	}
	if x.gate("box", "me/site") || !x.gate("box", "me/shop") {
		t.Error("the gate goes by the remotes")
	}
	if x.merges("in", x.shop, "me/site") || !x.merges("in", x.shop, "me/shop") {
		t.Error("merging goes by the remotes")
	}
	// One that works in a linked folder merges here only in the repository of this one.
	home := filepath.Dir(x.root)
	far := project(t, "me/far", home, "far")
	x.a.LinkFolder(far)
	let(t, x.a, all(far, "o")...)
	x.a.works.change("far", func(w *work) { w.Folder, w.Account, w.Place = far, "o", wire.Direct })
	if !x.merges("far", x.shop, "me/shop") || x.merges("far", x.shop, "me/site") || x.merges("in", far, "me/far") {
		t.Error("merging across folders")
	}
	if got := runIn(x.a, "far", "cd "+slashed(x.shop)+" && git push upstream HEAD"); got != wire.No {
		t.Errorf("from another linked folder: %s", got)
	}
	// Nobody asks GitHub about another repository for a session there.
	x.a.works.change("in", func(w *work) { w.Repos, w.Branches = []string{"me/shop", "me/site"}, []string{"b"} })
	if r := x.a.refsOf("in"); len(r) != 1 || r[0].Repo != "me/shop" {
		t.Errorf("it asks about %+v", r)
	}
	if err := x.a.ChangeHere(link(x.shop, "me/site", wire.Yes)); err == nil || !strings.Contains(err.Error(), "only linked to me/shop") {
		t.Errorf("another repository was linked to it: %v", err)
	}
}

// The rules of an open folder count for a repository of its own in it too, which can lead
// elsewhere. And right before it goes, a push looks at its address once more.
func TestARepositoryInAnOpenFolder(t *testing.T) {
	x := newLone(t)
	gitIn(t, x.shop, "clone", "-q", x.url("me/site"), "part")
	part := filepath.Join(x.shop, "part")
	gitIn(t, part, "commit", "-q", "--allow-empty", "-m", "x")
	x.a.works.change("part", func(w *work) { w.Folder, w.Account, w.Place, w.Branch = part, "o", wire.Direct, "main" })
	x.a.works.change("part box", func(w *work) { w.Folder, w.Account, w.Place, w.Box = part, "o", wire.Sandbox, "/work/part" })
	was := x.holds("me/site")
	if text, went := x.push("part"); went || !strings.Contains(text, "only linked to me/shop") {
		t.Errorf("the push tool: %s", text)
	}
	if x.gate("part box", "me/site") || runIn(x.a, "part", "git push origin HEAD") != wire.No || x.merges("part", part, "me/site") {
		t.Error("it goes to its own repository")
	}
	if _, err := x.a.pushTo(t.Context(), part, "main", part); err == nil {
		t.Error("the last look lets it go")
	}
	if _, err := x.a.pushTo(t.Context(), x.other, "main", x.other); err == nil {
		t.Error("the last look lets one go that is closed")
	}
	if x.holds("me/site") != was || !x.open("me/shop") {
		t.Errorf("something was pushed, or it closed: %+v", x.rules())
	}
}

// Whoever links the folder around it goes through the same last step.
func TestTheOuterFolderGetsARepository(t *testing.T) {
	for _, moved := range []bool{false, true} {
		x := newLone(t)
		if why := x.a.sorts(x.root).Closed(filepath.Join(x.shop, "is.txt")); !strings.Contains(why, "only linked to me/shop") {
			t.Errorf("its files would go to another repository: %q", why)
		}
		ok(t, x.a.claim(x.root, sending{Repo: "me/all", Step: stepLink}))
		ok(t, x.a.closeFor(x.root))
		if !shutFor(x.a, x.shop) {
			t.Errorf("open while it is on its way: %+v", x.rules())
		}
		if moved {
			gitIn(t, x.shop, "remote", "set-url", "origin", x.url("me/site"))
		}
		ok(t, x.a.openFor(x.root, "me/all", "x"))
		if got := pushes(x.a, x.shop); (got == wire.No) != moved || pushes(x.a, x.root) != wire.Yes {
			t.Errorf("another address %v: %s", moved, got)
		}
	}
	// One in it that is open for a repository, with a rule of its own, stays bound to that
	// if the unlinked one around it gets a repository.
	a, home := newApp(t)
	x := loneIn(t, a, home, "o")
	gitIn(t, x.shop, "clone", "-q", x.url("me/site"), "part")
	part := filepath.Join(x.shop, "part")
	let(t, a, wire.Change{Folder: part, What: wire.Link, To: wire.Yes}, wire.Change{Folder: part, Account: "o", What: wire.Net, To: wire.No})
	let(t, a, wire.Change{Folder: part, What: wire.Local, To: wire.No})
	x.opens("me/shop")
	if f := rights.Find(a.Config().Folders, part); f == nil || !rights.IsOnly(f) || f.OnlyFor != "me/site" {
		t.Errorf("the one in it: %+v", f)
	}
	gitIn(t, part, "remote", "set-url", "origin", x.url("me/shop"))
	ok(t, a.settleOpened(t.Context()))
	if !shutFor(a, part) {
		t.Errorf("the one in it has another address: %+v", rights.Find(a.Config().Folders, part))
	}
	// In an unlinked folder nothing in it opens for all of GitHub along with it.
	a, home = newApp(t)
	x = loneIn(t, a, home, "o")
	deep := folder(t, x.shop, "deep")
	let(t, a, wire.Change{Folder: deep, What: wire.Link, To: wire.Yes}, wire.Change{Folder: deep, What: wire.Local, To: wire.Yes})
	ok(t, a.claim(x.shop, sending{Repo: "me/shop", Step: stepLink}))
	ok(t, a.closeFor(x.shop))
	a.sends.inner[x.shop] = []string{deep}
	ok(t, a.openFor(x.shop, "me/shop", "x"))
	if f := rights.Find(a.Config().Folders, deep); f == nil || !f.Local || !rights.IsOnly(x.rules()) {
		t.Errorf("%+v", f)
	}
}

// In the sandbox a command can name a repository in any way, and what it then asks goes
// through the gate. That lets nothing go but what is surely about the one repository.
func TestTheGateKnowsNoOtherRepository(t *testing.T) {
	x := newLone(t)
	gitIn(t, x.shop, "remote", "add", "upstream", x.url("me/site"))
	ask := func(session, method, address, body string) bool {
		was, w := x.sent.Load(), httptest.NewRecorder()
		x.a.gitHub(session, w, httptest.NewRequest(method, address, strings.NewReader(body)))
		went := x.sent.Load() > was
		if !went && w.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d", method, address, w.Code)
		}
		return went
	}
	let(t, x.a, always(x.shop, kinds.Issues+"me/shop", wire.Yes), always(x.shop, kinds.Pulls+"me/shop", wire.Yes), always(x.shop, kinds.Issues+"me/site", wire.Yes), always(x.shop, kinds.Pulls+"me/site", wire.Yes))
	const at = "http://api.github.com"
	for _, c := range [][3]string{
		{"GET", "/repos/me/shop/pulls"}, {"GET", "/repos/Me/Shop"}, {"POST", "/repos/me/shop/pulls", `{"title":"x","head":"x","base":"main"}`}, {"PATCH", "/repos/me/shop/issues/3", `{"body":"me/site"}`},
	} {
		if !ask("box", c[0], at+c[1], c[2]) {
			t.Errorf("its own: %q does not go", c)
		}
	}
	for _, c := range [][3]string{
		// gh with a name, a plain word that is a name, or an address of another one
		{"GET", "/repos/me/site"}, {"GET", "/repos/ME/Site/pulls/3"}, {"POST", "/repos/me/site/pulls", `{"title":"x","head":"x","base":"main"}`}, {"PATCH", "/repos/me/site/issues/3", `{"body":"x"}`}, {"GET", "/repos/me/shop.git/pulls"},
		{"GET", "/repos/me/shop/../site"}, {"GET", "/repos/me/shop/%2e%2e/site"}, {"GET", "/repos/me%2Fsite"}, {"GET", "/repos//me/site"}, {"GET", "/repos/https://github.com/me/site"}, {"GET", "/repos/github.com/me/site"},
		// what does not say which one it is
		{"GET", "/repositories/17"}, {"GET", "/site"}, {"GET", "/repos/site"}, {"GET", "/search/issues?q=repo:me/site"}, {"GET", "/user/repos"}, {"POST", "/user/repos", `{"name":"x"}`},
		{"POST", "/graphql", `{"query":"query { repository(owner: \"me\", name: \"site\") { id } }"}`}, {"POST", "/graphql", `{"query":"mutation { x }","variables":{"repo":"me/shop"}}`},
		{"POST", "/repos/me/shop/issues/3/sub_issues", `{"sub_issue_id":17}`},
	} {
		if ask("box", c[0], at+c[1], c[2]) {
			t.Errorf("%q goes on to GitHub", c)
		}
	}
	// One that is not for one repository goes as before.
	far := project(t, "me/far", filepath.Dir(x.root), "far")
	x.a.LinkFolder(far)
	let(t, x.a, append(all(far, "o"), always(far, kinds.Issues+"me/far", wire.Yes))...)
	x.a.works.change("far", func(w *work) { w.Folder, w.Account, w.Place, w.Box = far, "o", wire.Sandbox, "/work/far" })
	if !ask("far", "POST", at+"/repos/me/far/issues/3/sub_issues", `{"sub_issue_id":17}`) {
		t.Error("an issue under another one is refused in an ordinary folder")
	}
}

// An open folder in an open folder, in an open folder: each stays for its own repository,
// whatever way they are linked again, and in which order.
func TestOpenFoldersInEachOther(t *testing.T) {
	for _, m := range []struct {
		what string
		do   func(x *lone, again func(dirs ...string), one, two string)
	}{
		{"the outer one gets a repository", func(x *lone, again func(dirs ...string), one, two string) {
			if fit, err := x.a.LinkGit(t.Context(), x.shop, "me/shop"); fit != fitLinked || err != nil {
				t.Fatal(fit, err)
			}
		}},
		{"unlinked, and all linked again at once", func(x *lone, again func(dirs ...string), one, two string) {
			let(t, x.a, wire.Change{Folder: x.shop, What: wire.Local, To: wire.Yes})
			again(two, one, x.shop)
		}},
		{"all around it was linked for a while", func(x *lone, again func(dirs ...string), one, two string) {
			let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.No})
			let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.Yes})
			again(two, one, x.shop)
		}},
		{"deleted and put back", func(x *lone, again func(dirs ...string), one, two string) {
			ok(t, x.a.DeleteFolder(t.Context(), x.shop, nil))
			_, err := x.a.PutBack(x.a.DeletedFolders()[0].ID)
			ok(t, err)
			again(two, one, x.shop)
		}},
		{"the work folder moved", func(x *lone, again func(dirs ...string), one, two string) {
			ok(t, x.a.SetRoot(x.shop))
			ok(t, x.a.SetRoot(x.other))
			if !shutFor(x.a, x.shop, x.other) {
				t.Errorf("a yes moved along: %+v", x.a.Config().Folders)
			}
			let(t, x.a, wire.Change{Folder: x.shop, What: wire.Link, To: wire.Yes})
			again(two, one, x.shop)
		}},
	} {
		t.Run(m.what, func(t *testing.T) {
			a, home := newApp(t)
			x := loneIn(t, a, home, "o")
			gitIn(t, x.shop, "clone", "-q", x.url("me/site"), "one")
			one := filepath.Join(x.shop, "one")
			gitIn(t, one, "clone", "-q", x.url("me/shop"), "two")
			two := filepath.Join(one, "two")
			again := func(dirs ...string) {
				t.Helper()
				changes := []wire.Change{}
				for _, d := range dirs {
					changes = append(changes, wire.Change{Folder: d, What: wire.Local, To: wire.No})
				}
				let(t, x.a, changes...)
			}
			for _, d := range []string{two, one} { // the inner one first, so it is first in the list too
				let(t, a, wire.Change{Folder: d, What: wire.Link, To: wire.Yes}, wire.Change{Folder: d, Account: "o", What: wire.Net, To: wire.No})
				again(d)
			}
			if m.what != "the outer one gets a repository" {
				let(t, a, wire.Change{Folder: x.shop, What: wire.Link, To: wire.Yes}, wire.Change{Folder: x.shop, Account: "o", What: wire.Desk, To: wire.No})
				again(x.shop)
			}
			m.do(x, again, one, two)
			for d, repo := range map[string]string{x.shop: "me/shop", one: "me/site", two: "me/shop"} {
				if f := rights.Find(x.a.Config().Folders, d); f == nil || !rights.IsOnly(f) || f.OnlyFor != repo || pushes(x.a, d) != wire.Yes || d != x.shop && f.Who["o"].Net != wire.No {
					t.Errorf("%s is for %s: %+v", d, repo, f)
				}
			}
			gitIn(t, one, "remote", "set-url", "origin", x.url("me/shop"))
			ok(t, x.a.settleOpened(t.Context()))
			if !shutFor(x.a, one, two) || !x.open("me/shop") {
				t.Errorf("another address in the one between: %+v", x.a.Config().Folders)
			}
		})
	}
}

// A copy of a repository that is only for one goes nowhere else either.
func TestACopyInAnOpenFolder(t *testing.T) {
	x := newLone(t)
	x.a.keep(func(c *Config) { // from before it was open for one
		c.Folders = rights.Clone(c.Folders)
		rights.Find(c.Folders, x.shop).Repos = []string{"me/shop", "me/site"}
	})
	w := work{Folder: x.shop, Account: "o", Place: wire.Sandbox, Copies: []repoCopy{{Repo: "me/site", Clone: filepath.Join(x.shop, "site")}, {Repo: "me/shop", Clone: filepath.Join(x.shop, "shop")}}}
	if x.a.mayPushCopy(w, w.Copies[0]) != wire.No || x.a.mayPushCopy(w, w.Copies[1]) != wire.Yes {
		t.Error("a copy of another repository can push, or one of its own cannot")
	}
}

// A person can take a while to answer, and then it can be another repository.
func TestItChangesWhileAPersonIsAsked(t *testing.T) {
	m := newMemoryTest(t, 16<<30)
	home, err := filepath.EvalSymlinks(t.TempDir())
	ok(t, err)
	m.say(t.Context(), "s", "think")
	m.until("it is at work", func() bool { return m.opt.Agent.Working("s") })
	x := loneIn(t, m.App, home, "default")
	let(t, m.App, wire.Change{Folder: x.root, Account: "default", What: wire.Push, To: wire.Asks}, wire.Change{Folder: x.root, Account: "default", What: wire.Always, Allow: kinds.Auto, To: wire.No})
	if fit, err := m.LinkGit(t.Context(), x.shop, "me/shop"); fit != fitLinked || err != nil {
		t.Fatal(fit, err)
	}
	gitIn(t, x.shop, "commit", "-q", "--allow-empty", "-m", "x")
	m.works.change("s", func(w *work) { w.Folder, w.Account, w.Place, w.Branch = x.shop, "default", wire.Direct, "main" })
	try := func(meanwhile func()) (string, bool) {
		t.Helper()
		type said struct {
			text string
			ok   bool
		}
		done := make(chan said, 1)
		seen := len(m.asked("s"))
		go func() { text, ok := x.push("s"); done <- said{text, ok} }()
		ask := ""
		m.until("it asks", func() bool {
			if all := m.asked("s"); len(all) > seen {
				ask = all[len(all)-1]
			}
			return ask != "" || len(done) > 0
		})
		if ask != "" {
			meanwhile()
			m.answered("s", ask, true, false)
		}
		got := <-done
		return got.text, got.ok
	}
	if text, ok := try(func() {}); !ok {
		t.Fatalf("it does not push at all: %s", text)
	}
	gitIn(t, x.shop, "commit", "-q", "--allow-empty", "-m", "y")
	was := x.holds("me/site") + x.holds("me/shop")
	text, went := try(func() { gitIn(t, x.shop, "remote", "set-url", "origin", x.url("me/site")) })
	if f := x.rules(); went || x.holds("me/site")+x.holds("me/shop") != was || f == nil || !f.Local {
		t.Errorf("%s, and it is %+v", text, f)
	}
}

func (m *memoryTest) asked(session string) (ids []string) {
	for _, ev := range m.events(session) {
		if ev.Kind == wire.Ask {
			ids = append(ids, ev.ID)
		}
	}
	return ids
}

// Linking the folder around it lets all in it go along, and unlinking that closes all.
func TestTheOuterFolderIsLinkedAndUnlinked(t *testing.T) {
	for _, own := range []bool{false, true} {
		for _, off := range []bool{false, true} {
			x := newLone(t)
			if own { // it says something of its own
				let(t, x.a, wire.Change{Folder: x.shop, Account: "o", What: wire.Net, To: wire.No})
			}
			let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.No})
			if f := x.rules(); (f != nil) != own || own && (f.OnlyFor != "" || f.Local || f.Who["o"].Net != wire.No) || pushes(x.a, x.shop) != wire.Yes {
				t.Errorf("linked, own rules %v: %+v", own, f)
			}
			if own && !strings.Contains(x.text(), "anywhere on GitHub, and not only to me/shop") {
				t.Errorf("nobody is told: %s", x.text())
			}
			if off {
				x.restart(func() {})
			}
			let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.Yes})
			if off {
				x.restart(func() {})
			}
			if !shutFor(x.a, x.root, x.shop, x.other, x.beside) {
				t.Errorf("unlinked again, own rules %v: %+v", own, x.a.Config().Folders)
			}
		}
	}
	// One that closed stays that, also if all around it is linked.
	x := newLone(t)
	gitIn(t, x.shop, "remote", "set-url", "origin", x.url("me/site"))
	ok(t, x.a.settleOpened(t.Context()))
	let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.No})
	if f := x.rules(); f == nil || !f.Local || pushes(x.a, x.shop) != wire.No {
		t.Errorf("it opened with the folder around it: %+v", f)
	}
	let(t, x.a, wire.Change{Folder: x.shop, What: wire.Local, To: wire.No})
	if f := x.rules(); f != nil && (f.Local || f.OnlyFor != "") || pushes(x.a, x.shop) != wire.Yes {
		t.Errorf("a person linked it in a linked folder: %+v", f)
	}
}

// Linked again it is for the repository that it has then.
func TestLinkedAgainInAnUnlinkedFolder(t *testing.T) {
	again := func(x *lone) error {
		return x.a.ChangeHere(wire.Change{Folder: x.shop, What: wire.Local, To: wire.No})
	}
	for _, off := range []bool{false, true} {
		meanwhile := func(x *lone) {
			if off {
				x.restart(func() {})
			}
		}
		x := newLone(t)
		let(t, x.a, wire.Change{Folder: x.shop, What: wire.Local, To: wire.Yes})
		meanwhile(x)
		x.refuses("unlinked by a person", false)
		if err := again(x); err != nil || !x.open("me/shop") {
			t.Errorf("the same one: %v %+v", err, x.rules())
		}
		x.refuses("linked again", true)

		gitIn(t, x.shop, "remote", "set-url", "origin", x.url("me/site"))
		ok(t, x.a.settleOpened(t.Context()))
		meanwhile(x)
		if err := again(x); err != nil || !x.open("me/site") {
			t.Errorf("another one: %v %+v", err, x.rules())
		}
		if x.gate("box", "me/shop") || !x.gate("box", "me/site") {
			t.Error("the gate goes by the old one")
		}

		// The step that links a folder with git does it too.
		gitIn(t, filepath.Join(x.web, "me/site.git"), "fetch", "-q", "../shop.git", "+main:main")
		let(t, x.a, wire.Change{Folder: x.shop, What: wire.Local, To: wire.Yes})
		meanwhile(x)
		if fit, err := x.a.LinkGit(t.Context(), x.shop, "me/shop"); fit != fitLinked || err != nil || !x.open("me/shop") {
			t.Errorf("%s %v %+v", fit, err, x.rules())
		}

		gitIn(t, x.shop, "remote", "set-url", "origin", "https://git.example/me/shop.git")
		ok(t, x.a.settleOpened(t.Context()))
		meanwhile(x)
		if err := again(x); err == nil || !x.rules().Local {
			t.Errorf("a place that is not GitHub: %v %+v", err, x.rules())
		}
		x.refuses("not linked again", false)
	}
}

// If the last look finds something else, or the last step breaks off, it stays closed.
func TestItOpensLast(t *testing.T) {
	a, home := newApp(t)
	x := loneIn(t, a, home, "o")
	x.sessions()
	// The step that links has all it needs, and then the address changes.
	ok(t, a.claim(x.shop, sending{Repo: "me/shop", Step: stepLink}))
	ok(t, a.closeFor(x.shop))
	gitIn(t, x.shop, "remote", "set-url", "origin", x.url("me/site"))
	if err := a.openFor(x.shop, "me/shop", "x"); err == nil {
		t.Error("it opened for another repository")
	}
	x.refuses("another address", false)
	gitIn(t, x.shop, "remote", "set-url", "origin", x.url("me/shop"))
	gitIn(t, x.shop, "config", "remote.origin.pushurl", x.url("me/site"))
	if err := a.openFor(x.shop, "me/shop", "x"); err == nil {
		t.Error("it opened, and pushing goes elsewhere")
	}
	x.refuses("another address for pushing", false)
	gitIn(t, x.shop, "config", "--unset", "remote.origin.pushurl")
	// Nothing can be written down.
	history := filepath.Join(a.opt.Dir, "setup.jsonl")
	ok(t, os.Rename(history, history+".was"))
	ok(t, os.Mkdir(history, 0o700))
	if err := a.openFor(x.shop, "me/shop", "x"); err == nil {
		t.Error("it opened without a line in the history")
	}
	x.refuses("no history", false)
	ok(t, os.Remove(history))
	ok(t, os.Rename(history+".was", history))
	x.restart(func() {})
	x.refuses("after a restart", false)
	ok(t, x.a.claim(x.shop, sending{Repo: "me/shop", Step: stepLink}))
	if err := x.a.openFor(x.shop, "me/shop", "x"); err != nil || !x.open("me/shop") {
		t.Errorf("%v %+v", err, x.rules())
	}
}

// Only a person in the window makes it another repository, or all of GitHub.
func TestOnlyThePersonHereTakesTheOneAway(t *testing.T) {
	x := newLone(t)
	const local = `{"reason":"x","changes":[{"folder":%s,"what":"local","to":"no"}]}`
	propose := func(dir string) string {
		b, _ := json.Marshal(dir)
		text, ok := x.a.propose("in", x.a.works.get("in"), json.RawMessage(strings.Replace(local, "%s", string(b), 1)))
		if ok {
			t.Errorf("a proposal went through: %s", text)
		}
		return text
	}
	from := func(when string, c wire.Change, cut wire.Cut) {
		t.Helper()
		was := asText(x.a.Config().Folders, "")
		if err := x.a.Change("phone", false, false, c); err != errWider {
			t.Errorf("%s: a phone changes %+v: %v", when, c, err)
		}
		cut.N, cut.By = time.Now().UnixNano(), "phone"
		x.a.narrow(cut)
		if text := propose(c.Folder); text != errOnly.Error() {
			t.Errorf("%s: %s", when, text)
		}
		if now := asText(x.a.Config().Folders, ""); now != was {
			t.Errorf("%s: something changed\n%s\n%s", when, was, now)
		}
	}
	from("open, the folder around it", wire.Change{Folder: x.root, What: wire.Local, To: wire.No}, wire.Cut{Folder: "work", What: wire.Local, To: wire.No})
	// Closing it is for everybody.
	ok(t, x.a.Change("phone", false, false, wire.Change{Folder: x.shop, What: wire.Local, To: wire.Yes}))
	x.refuses("closed from a phone", false)
	from("closed", wire.Change{Folder: x.shop, What: wire.Local, To: wire.No}, wire.Cut{Folder: "shop", What: wire.Local, To: wire.No})
	// Closed in a folder that is linked: without its own rules it would be open.
	let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.No})
	if f := x.rules(); f == nil || !f.Local {
		t.Fatalf("%+v", f)
	}
	from("closed in a linked one", wire.Change{Folder: x.shop, What: wire.Local, To: wire.No}, wire.Cut{Folder: "shop", What: wire.Local, To: wire.No})
	if err := x.a.Change("phone", false, false, wire.Change{Folder: x.shop, What: wire.Link, To: wire.No}); err != errWider || x.rules() == nil {
		t.Errorf("a phone takes its rules away: %v", err)
	}
	if text := x.a.showSetup(x.a.works.get("in")); !strings.Contains(text, `"onlyForRepository": "me/shop"`) && !strings.Contains(text, `"onlyForRepository":"me/shop"`) {
		t.Errorf("an agent does not see it: %s", text)
	}
}

// An earlier setup does not open it, and does not make it forget.
func TestAnEarlierSetupOpensNothing(t *testing.T) {
	// Before it opened, while it was open, and when all around it was linked.
	x := newLone(t)
	let(t, x.a, wire.Change{Folder: x.shop, What: wire.Local, To: wire.Yes})
	h := x.a.History(50)
	open := h[0] // what it was before it closed
	if f := rights.Find(open.Before, x.shop); f == nil || !rights.IsOnly(f) {
		t.Fatalf("the history does not know that it was open: %+v", f)
	}
	b, err := os.ReadFile(x.a.historyFile())
	ok(t, err)
	for l := range strings.Lines(string(b)) { // what an older version would put back
		var c struct{ Before []wire.Folder }
		ok(t, json.Unmarshal([]byte(l), &c))
		for _, f := range c.Before {
			if f.OnlyFor != "" && !f.Local {
				t.Errorf("an older version finds it open: %s", l)
			}
		}
	}
	ok(t, x.a.Restore(open.At))
	x.refuses("the setup of when it was open", false)

	x = newLone(t)
	at := int64(0)
	for _, h := range x.a.History(50) {
		if f := rights.Find(h.Before, x.root); f != nil && !f.Local {
			at = h.At
			break
		}
	}
	if at == 0 {
		t.Fatal("the test proves nothing")
	}
	ok(t, x.a.Restore(at)) // the folder around it was linked then
	if f := x.rules(); f == nil || f.OnlyFor != "me/shop" || x.gate("box", "me/site") || rights.Local(x.a.Config().Folders, x.root) {
		t.Errorf("it goes to all of GitHub: %+v", f)
	}
}

// Files of a version that does not know this, or that lost a part, open nothing.
func TestAnOlderVersionFindsItClosed(t *testing.T) {
	for what, loses := range map[string]func(cfg map[string]any, f map[string]any){
		"an older version": func(cfg, f map[string]any) { delete(cfg, "opened"); delete(f, "onlyFor") },
		"only the list":    func(cfg, f map[string]any) { delete(cfg, "opened") },
		"another folder":   func(cfg, f map[string]any) { cfg["opened"] = []string{"elsewhere"} },
	} {
		t.Run(what, func(t *testing.T) {
			x := newLone(t)
			x.restart(func() {
				file := filepath.Join(x.a.opt.Dir, "config.json")
				b, err := os.ReadFile(file)
				ok(t, err)
				cfg := map[string]any{}
				ok(t, json.Unmarshal(b, &cfg))
				found := false
				for _, f := range cfg["folders"].([]any) {
					if f := f.(map[string]any); f["path"] == x.shop {
						found = f["local"] == true && f["onlyFor"] == "me/shop"
						loses(cfg, f)
					}
				}
				if !found {
					t.Errorf("an older version would find it open: %s", b)
				}
				b, err = json.Marshal(cfg)
				ok(t, err)
				ok(t, os.WriteFile(file, b, 0o600))
			})
			x.refuses(what, false)
		})
	}
}

// The work folder that moves takes such a yes not along.
func TestTheWorkFolderMovesWithoutTheYes(t *testing.T) {
	x := newLone(t)
	ok(t, x.a.SetRoot(x.shop))
	if !x.open("me/shop") {
		t.Fatalf("the test proves nothing: %+v", x.rules())
	}
	ok(t, x.a.SetRoot(x.beside))
	if f := rights.Find(x.a.Config().Folders, x.beside); f == nil || !f.Local || f.OnlyFor != "me/shop" || pushes(x.a, x.beside) != wire.No {
		t.Errorf("%+v", f)
	}
	// It is no repository, so it cannot be linked for one.
	if err := x.a.ChangeHere(wire.Change{Folder: x.beside, What: wire.Local, To: wire.No}); err == nil || pushes(x.a, x.beside) != wire.No {
		t.Errorf("linked again without git: %v", err)
	}
}

// Under an unlinked folder "Link again" is for one repository, also if nothing says any
// more which one it was.
func TestLinkedAgainWithoutTheMark(t *testing.T) {
	unlink := wire.Change{Folder: "", What: wire.Local, To: wire.Yes}
	for _, m := range []struct {
		what string
		do   func(x *lone)
	}{
		{"the folder around it was linked for a while", func(x *lone) {
			let(t, x.a, wire.Change{Folder: x.shop, Account: "o", What: wire.Net, To: wire.No}) // so it keeps rules of its own
			let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.No})
			let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.Yes})
		}},
		{"an older version forgot it", func(x *lone) {
			let(t, x.a, wire.Change{Folder: x.shop, What: wire.Local, To: wire.Yes})
			x.a.keep(func(c *Config) {
				c.Folders = rights.Clone(c.Folders)
				rights.Find(c.Folders, x.shop).OnlyFor = ""
			})
		}},
		{"it had no rules of its own", func(x *lone) {
			let(t, x.a, wire.Change{Folder: x.shop, What: wire.Link, To: wire.No})
		}},
	} {
		t.Run(m.what, func(t *testing.T) {
			x := newLone(t)
			m.do(x)
			if f := x.rules(); f != nil && (!f.Local || f.OnlyFor != "") || pushes(x.a, x.shop) != wire.No {
				t.Fatalf("the test proves nothing: %+v", f)
			}
			again := []wire.Change{{Folder: x.shop, What: wire.Local, To: wire.No}}
			if x.rules() == nil {
				again = slices.Insert(again, 0, wire.Change{Folder: x.shop, What: wire.Link, To: wire.Yes})
			}
			for what, how := range map[string][]string{
				"pushing goes elsewhere": {"config", "remote.origin.pushurl", x.url("me/site")},
				"it is not GitHub":       {"config", "remote.origin.pushurl", "https://git.example/me/shop.git"},
				"git cannot tell":        {"config", "include.path", "../more"},
			} {
				write(t, "[broken", x.shop, "more")
				gitIn(t, x.shop, how...)
				if err := x.a.Change("me", true, false, again...); err == nil || !strings.Contains(err.Error(), "stays unlinked") || pushes(x.a, x.shop) != wire.No {
					t.Errorf("%s: %v %+v", what, err, x.rules())
				}
				ok(t, os.Remove(filepath.Join(x.shop, "more")))
				gitIn(t, x.shop, "config", "--unset", how[1])
			}
			ok(t, os.Rename(x.shop, x.shop+" away"))
			if err := x.a.Change("me", true, false, again...); err == nil || pushes(x.a, x.shop) != wire.No {
				t.Errorf("nobody can see it: %v %+v", err, x.rules())
			}
			ok(t, os.Rename(x.shop+" away", x.shop))
			ok(t, x.a.Change("me", true, false, again...))
			if f := x.rules(); f == nil || !rights.IsOnly(f) || f.OnlyFor != "me/shop" {
				t.Fatalf("%+v", f)
			}
			gitIn(t, x.shop, "remote", "set-url", "origin", x.url("me/site"))
			ok(t, x.a.settleOpened(t.Context()))
			if !shutFor(x.a, x.shop) {
				t.Errorf("another address: %+v", x.rules())
			}
		})
	}
	// Without git it goes as before, and so does one that is open already.
	x := newLone(t)
	unlink.Folder = x.beside
	let(t, x.a, wire.Change{Folder: x.beside, What: wire.Link, To: wire.Yes}, unlink)
	let(t, x.a, wire.Change{Folder: x.beside, What: wire.Local, To: wire.No})
	if f := rights.Find(x.a.Config().Folders, x.beside); f == nil || f.Local || f.OnlyFor != "" {
		t.Errorf("a folder without git: %+v", f)
	}
	x.a.keep(func(c *Config) {
		c.Folders = rights.Clone(c.Folders)
		rights.Find(c.Folders, x.shop).OnlyFor = ""
	})
	ok(t, x.a.settleOpened(t.Context()))
	let(t, x.a, wire.Change{Folder: x.shop, What: wire.Local, To: wire.No}, wire.Change{Folder: x.shop, Account: "o", What: wire.Net, To: wire.No})
	if f := x.rules(); f == nil || f.Local || f.OnlyFor != "" {
		t.Errorf("one that was open before this: %+v", f)
	}
}

// A merge that waits for its checks goes by where the folder leads at the end.
func TestAMergeThatWaitsInAnOpenFolder(t *testing.T) {
	for _, x := range []struct {
		what, url, only, state, why string
		puts                        []string
	}{
		{"the same one", "https://github.com/me/shop.git", "me/shop", wire.LandMerged, "", []string{"7:abc:merge"}},
		{"another address", "https://github.com/me/site.git", "me/shop", wire.LandEnded, "may not push", nil},
		{"open for another one", "https://github.com/me/site.git", "me/site", wire.LandEnded, "may not push", nil},
	} {
		for _, off := range []bool{false, true} {
			t.Run(x.what+map[bool]string{true: ", after a restart"}[off], func(t *testing.T) {
				d := newDock(t)
				gitIn(t, d.dir, "init", "-q", "-b", "main")
				gitIn(t, d.dir, "remote", "add", "origin", "https://github.com/me/shop.git")
				only := func(repo string) {
					d.a.keep(func(c *Config) {
						c.Folders = rights.Clone(c.Folders)
						rights.Find(c.Folders, d.dir).OnlyFor = repo
					})
				}
				d.a.keep(func(c *Config) {
					up := rights.Clone(c.Folders)[0]
					up.Path, up.Root, up.Local = filepath.Dir(d.dir), false, true
					c.Folders = append(slices.Clone(c.Folders), up)
				})
				only("me/shop")
				d.begin("s", greenAsk)
				gitIn(t, d.dir, "remote", "set-url", "origin", x.url)
				only(x.only)
				if off {
					d.restart()
				}
				d.green(7)
				d.later(0)
				d.later(30 * time.Second)
				d.is("s", x.state, x.why, x.puts...)
			})
		}
	}
}
