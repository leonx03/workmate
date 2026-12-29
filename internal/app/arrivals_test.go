package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// comer is an app with a work folder and an unlinked folder in it, where one account may
// do everything, and the made-up GitHub. There is no server: the test says what that asks.
type comer struct {
	t                *testing.T
	a                *App
	m                *madeUpGitHub
	home, root, shut string
	was              string // the rules before anything came
}

func newComer(t *testing.T) *comer {
	t.Helper()
	a, home := newApp(t)
	x := &comer{t: t, a: a, home: home, m: withMadeUp(t, a, home, "me/shop", "me/site")}
	x.root = folder(t, home, "work")
	if err := a.SetRoot(x.root); err != nil {
		t.Fatal(err)
	}
	x.shut = folder(t, x.root, "shut")
	let(t, a, all(x.root, "o")...)
	if err := a.LinkFolder(x.shut); err != nil {
		t.Fatal(err)
	}
	let(t, a, append(all(x.shut, "o"), wire.Change{Folder: x.shut, What: wire.Local, To: wire.Yes})...)
	a.repos.pending.Wait()
	a.comes.own = "pc"
	x.was = asText(a.Config().Folders, "")
	t.Cleanup(func() { x.stops() })
	return x
}

func (x *comer) stops() {
	x.a.Quit()
	x.a.endClones()
	x.a.repos.pending.Wait()
}

// restart is a new start of the app. What ran before has ended.
func (x *comer) restart() {
	x.t.Helper()
	x.stops()
	x.a.outbox.file.Close()
	a, err := Open(Options{Dir: x.a.opt.Dir, Client: &http.Client{}, Agent: &agent.Host{}, GitHub: x.a.opt.GitHub})
	if err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { a.repos.pending.Wait(); a.outbox.file.Close() })
	x.a, a.comes.own = a, "pc"
}

// wants is a new arrival: on the phone, for a repository that is there.
func (x *comer) wants(parent, name string) wire.Arriving {
	return wire.Arriving{ID: store.NewID(), N: 1, Do: wire.ArriveGet, Folder: filepath.Join(parent, name), Get: wire.Get{Repo: "me/shop"}, Phone: true}
}

// byWindow is one that needs the yes of the window, and has it.
func (x *comer) byWindow(parent, name string) wire.Arriving {
	x.t.Helper()
	q := x.wants(parent, name)
	q.Phone = false
	if code, why := x.yes(q, nil); code != 204 {
		x.t.Fatal(code, why)
	}
	return q
}

func (x *comer) yes(q wire.Arriving, other func(m map[string]any)) (int, string) {
	x.t.Helper()
	m := map[string]any{}
	if code, why := inWindow(x.a, "GET", "/app/get?folder="+strings.ReplaceAll(q.Folder, `\`, "%5C")+"&repo="+q.Get.Repo, nil, &m); code != 200 {
		return code, why
	}
	for k, v := range map[string]any{"id": q.ID, "n": q.N, "computer": "pc", "folder": q.Folder, "repo": q.Get.Repo, "new": q.Get.New, "public": q.Get.Public} {
		m[k] = v
	}
	if other != nil {
		other(m)
	}
	code, why := inWindow(x.a, "POST", "/app/get", m, nil)
	return code, strings.TrimSpace(why)
}

// does gives the app a command and waits until it is done with it.
func (x *comer) does(q wire.Arriving) arrival {
	x.t.Helper()
	x.a.arrive(q)
	return x.waits(q.ID)
}

func (x *comer) waits(id string) arrival {
	x.t.Helper()
	x.a.comes.mu.Lock()
	r := x.a.comes.runs[id]
	x.a.comes.mu.Unlock()
	if r != nil {
		select {
		case <-r.done:
		case <-time.After(30 * time.Second):
			all := make([]byte, 1<<20)
			x.t.Fatalf("it does not end, and is at %+v\n%s", x.a.comes.get(id), all[:runtime.Stack(all, true)])
		}
	}
	return x.a.comes.get(id)
}

// again is what the server sends after a person pressed Try again.
func (x *comer) again(q wire.Arriving) wire.Arriving {
	x.t.Helper()
	if q.N++; !q.Phone {
		if code, why := x.yes(q, nil); code != 204 {
			x.t.Fatal(code, why)
		}
	}
	return q
}

func (x *comer) fails(what string, got arrival, kind string) {
	x.t.Helper()
	if got.There || got.Problem == nil || got.Problem.Kind != kind || got.Problem.Text == "" || got.Word != nil || got.Step != "" {
		x.t.Errorf("%s: %+v, problem %+v, word %+v", what, got, got.Problem, got.Word)
	}
}

// aside lists what is left beside the folders.
func (x *comer) aside() []string {
	out := []string{}
	for _, dir := range []string{x.root, x.shut} {
		list, _ := filepath.Glob(filepath.Join(dir, git.Dir, "*"))
		out = append(out, list...)
	}
	return out
}

// isOpen checks that a folder is there, linked and whole, and that no other one came and no
// other rule changed.
func (x *comer) isOpen(what string, q wire.Arriving, got arrival) {
	x.t.Helper()
	if !got.There || got.Problem != nil || !got.Made.Folder || !got.Made.Linked || got.Word != nil || got.Makes != "" {
		x.t.Fatalf("%s: %+v, problem %+v", what, got, got.Problem)
	}
	x.folders(what, q.Folder)
	if origin := gitIn(x.t, q.Folder, "remote", "get-url", "origin"); !strings.HasSuffix(origin, "/"+q.Get.Repo+".git") || gitIn(x.t, q.Folder, "status", "--porcelain") != "" {
		x.t.Errorf("%s: it leads to %s, or is not whole", what, origin)
	}
	if pushes(x.a, q.Folder) != wire.Yes {
		x.t.Errorf("%s: it cannot push", what)
	}
	list := x.a.Config().Folders
	if now := asText(list, q.Folder); now != x.was || !shutFor(x.a, x.shut, filepath.Join(x.shut, "other")) {
		x.t.Errorf("%s: another folder has other rules:\n%s\n%s", what, x.was, now)
	}
	f := rights.Find(list, q.Folder)
	if in := filepath.Dir(q.Folder) == x.shut; in != (f != nil) || in && (f.OnlyFor != q.Get.Repo || f.Local) {
		x.t.Errorf("%s: its rules are %+v", what, f)
	}
	if left := x.aside(); len(left) > 0 {
		x.t.Errorf("%s: beside it are %v", what, left)
	}
	if s := x.a.sendState(); len(s) > 0 {
		x.t.Errorf("%s: it still says %v", what, s)
	}
}

// folders checks which ones are there.
func (x *comer) folders(what string, want ...string) {
	x.t.Helper()
	got := []string{}
	for _, dir := range []string{x.root, x.shut} {
		list, _ := foldersIn(dir)
		for _, e := range list {
			if at := filepath.Join(dir, e.Name); at != x.shut {
				got = append(got, at)
			}
		}
	}
	if slices.Sort(want); !slices.Equal(got, want) {
		x.t.Errorf("%s: the folders are %v, and not %v", what, got, want)
	}
}

// at does something once the work on an arrival comes to a point, or ends the app there.
func (x *comer) at(where string, f func()) {
	done := false
	x.a.comes.at = func(_, what string) {
		if what == where && !done {
			done = true
			f()
		}
	}
}

func (x *comer) breaksAt(where string) {
	a := x.a
	x.at(where, func() {
		a.Quit()
		runtime.Goexit()
	})
}

func TestAnExistingRepositoryComes(t *testing.T) {
	x := newComer(t)
	q := x.wants(x.root, "shop")
	x.isOpen("a phone, in a linked folder", q, x.does(q))
	// The same command again only tells it once more.
	if got := x.does(q); !got.There {
		t.Errorf("%+v", got)
	}
	x.does(wire.Arriving{ID: q.ID, Do: wire.ArriveOver})
	if got := x.a.comes.get(q.ID); got.ID != "" {
		t.Errorf("it is kept: %+v", got)
	}
	x.folders("after it is over", q.Folder)

	x = newComer(t)
	q = x.byWindow(x.shut, "shop")
	x.isOpen("the window, in an unlinked folder", q, x.does(q))

	x = newComer(t)
	q = x.byWindow(x.root, "of-ours") // the folder has another name than the repository
	x.isOpen("the window, in a linked folder", q, x.does(q))
	if b, _ := os.ReadFile(filepath.Join(x.a.opt.Dir, "arrivals.json")); !strings.Contains(string(b), q.ID) || strings.Contains(string(b), `"word"`) {
		t.Errorf("on disk: %s", b)
	}
}

// Each row of what fails, for a repository that is there. Nothing is left of it but what
// was made, nothing is tried again by itself, and a press after it is mended makes one
// folder.
func TestWhatFailsWithAnExistingRepository(t *testing.T) {
	until := time.Now().Add(time.Hour).Truncate(time.Second)
	answers := func(code int, head map[string]string) func(x *comer) func() {
		return func(x *comer) func() {
			x.m.says = func(r *http.Request) (int, http.Header) {
				h := http.Header{}
				for k, v := range head {
					h.Set(k, v)
				}
				return code, h
			}
			return func() { x.m.says = nil }
		}
	}
	bare := func(x *comer) string { return filepath.Join(x.m.web, "me", "shop.git") }
	for what, c := range map[string]struct {
		breaks func(x *comer) (mend func())
		kind   string
		says   string
	}{
		"no sign-in": {func(x *comer) func() {
			was := x.a.opt.GitHub.Token
			x.a.opt.GitHub.Token = func(context.Context) (string, error) { return "", github.ErrNoSignIn }
			return func() { x.a.opt.GitHub.Token = was }
		}, wire.TroubleSignIn, "gh auth login"},
		"GitHub refuses the sign-in": {answers(401, nil), wire.TroubleSignIn, "gh auth login"},
		"no connection":              {func(x *comer) func() { x.m.off = true; return func() { x.m.off = false } }, wire.TroubleOffline, "cannot be reached"},
		"GitHub asks to wait":        {answers(429, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": json.Number(jsonOf(until.Unix())).String()}), wire.TroubleLimit, until.Format("15:04")},
		"a single sign-on":           {answers(403, map[string]string{"X-GitHub-SSO": "required; url=https://github.com/orgs/studio/sso?x=y"}), wire.TroubleSignOn, "studio"},
		"it is not found": {func(x *comer) func() {
			os.Rename(bare(x), bare(x)+".away")
			return func() { os.Rename(bare(x)+".away", bare(x)) }
		}, wire.TroubleMissing, "may not see it"},
		"it goes away before git comes": {func(x *comer) func() {
			head := filepath.Join(bare(x), "HEAD")
			os.Rename(head, head+".away")
			return func() { os.Rename(head+".away", head) }
		}, wire.TroubleMissing, "may not see it"},
		"getting it breaks off": {func(x *comer) func() {
			objects := filepath.Join(bare(x), "objects")
			os.Rename(objects, objects+".away")
			folder(x.t, objects)
			return func() { os.Remove(objects); os.Rename(objects+".away", objects) }
		}, wire.TroubleBroke, "broke off"},
		"something is at the place": {func(x *comer) func() {
			at := write(x.t, "mine", x.root, "shop")
			return func() {
				if b, _ := os.ReadFile(at); string(b) != "mine" {
					x.t.Error("it wrote over it")
				}
				os.Remove(at)
			}
		}, wire.TroubleTaken, "does not write over it"},
		"an empty folder came at the place meanwhile": {func(x *comer) func() {
			x.at("before the place", func() { folder(x.t, x.root, "shop") })
			return func() {
				if err := os.Remove(filepath.Join(x.root, "shop")); err != nil {
					x.t.Error(err)
				}
			}
		}, wire.TroubleTaken, "does not write over it"},
		"it came into Workmate elsewhere": {func(x *comer) func() {
			at := filepath.Join(x.root, "elsewhere")
			gitIn(x.t, x.root, "clone", "-q", bare(x), "elsewhere")
			gitIn(x.t, at, "remote", "set-url", "origin", "git@github.com:Me/Shop.git")
			return func() { os.RemoveAll(at) }
		}, wire.TroubleHere, "elsewhere"},
		"it comes into Workmate elsewhere meanwhile": {func(x *comer) func() {
			at := filepath.Join(x.root, "elsewhere")
			x.at("ready", func() {
				gitIn(x.t, x.root, "clone", "-q", bare(x), "elsewhere")
				gitIn(x.t, at, "remote", "set-url", "origin", "git@github.com:Me/Shop.git")
			})
			return func() { os.RemoveAll(at) }
		}, wire.TroubleHere, "elsewhere"},
		"it is linked elsewhere, and still on its way": {func(x *comer) func() {
			team := folder(x.t, x.home, "team")
			x.a.LinkFolder(team)
			os.Rename(bare(x), bare(x)+".away")
			let(x.t, x.a, link(team, "me/shop", wire.Yes))
			x.a.repos.pending.Wait()
			return func() {
				let(x.t, x.a, wire.Change{Folder: team, What: wire.Link, To: wire.No})
				x.a.repos.pending.Wait()
				os.Rename(bare(x)+".away", bare(x))
			}
		}, wire.TroubleHere, "on its way"},
	} {
		t.Run(what, func(t *testing.T) {
			x := newComer(t)
			mend := c.breaks(x)
			q := x.wants(x.root, "shop")
			got := x.does(q)
			x.fails(what, got, c.kind)
			if got.Problem != nil && !strings.Contains(got.Problem.Text, c.says) {
				t.Errorf("it says %q", got.Problem.Text)
			}
			if got.Made != (wire.Made{}) || len(x.aside()) > 0 || there(filepath.Join(x.root, "shop", ".git")) {
				t.Errorf("something of it stays: %+v %v", got.Made, x.aside())
			}
			if p := got.Problem; p != nil && ((p.Until == until.UnixMilli()) != (c.kind == wire.TroubleLimit) || (p.At == filepath.Join(x.root, "elsewhere")) != (c.kind == wire.TroubleHere && c.says == "elsewhere")) {
				t.Errorf("%+v", p)
			}
			mend()
			if still := x.does(q); still.There || still.Problem == nil {
				t.Errorf("it is tried again without a person: %+v", still)
			}
			q = x.again(q)
			x.isOpen("after "+what, q, x.does(q))
		})
	}
}

func jsonOf(x any) string { b, _ := json.Marshal(x); return string(b) }

// What git tells of the disk and of names cannot be made on every system.
func TestTheWordsForWhatFailed(t *testing.T) {
	a, _ := newApp(t)
	broke := func(err error) error { return &gitBroke{"me/shop", wire.TroubleBroke, "It broke off. ", err} }
	for _, c := range []struct {
		err        error
		kind, says string
	}{
		{broke(git.ErrStill), wire.TroubleBroke, "stood still"},
		{broke(git.ErrFull), wire.TroubleFull, "is full"},
		{&os.PathError{Op: "write", Err: syscall.ENOSPC}, wire.TroubleFull, "is full"},
		{broke(&git.BadName{Name: "aux.txt"}), wire.TroubleName, "aux.txt"},
		{broke(git.ErrTaken), wire.TroubleTaken, "does not write over it"},
		{broke(errors.New("git: fatal: unable to access 'x': Could not resolve host: github.com")), wire.TroubleOffline, "cannot be reached"},
		{broke(errors.New("git: fatal: repository 'x' not found")), wire.TroubleMissing, "may not see it"},
		{broke(errors.New("git: fatal: early EOF in the pack")), wire.TroubleOffline, "cannot be reached"},
		{broke(errors.New("git: fatal: something new")), wire.TroubleBroke, "something new"},
		{&github.Limited{}, wire.TroubleLimit, "asks to wait"},
		{errors.New("something else"), wire.TroubleOther, "something else"},
	} {
		if got := a.troubleOf(c.err); got.Kind != c.kind || !strings.Contains(got.Text, c.says) {
			t.Errorf("%v: %+v", c.err, got)
		} else if regexp.MustCompile(`(?i)\bserver|phone|device|tailscale`).MatchString(got.Text) { // an app alone says it too
			t.Errorf("%q", got.Text)
		}
	}
}

// A place where no project can come, and paths that are none.
func TestWhereNoProjectComes(t *testing.T) {
	x := newComer(t)
	repo := folder(t, x.root, "a-repo")
	gitIn(t, repo, "init", "-q")
	for _, at := range []string{filepath.Join(repo, "shop"), filepath.Join(repo, "deeper", "shop"), filepath.Join(x.home, "beside", "shop"), filepath.Join(x.root, "gone", "shop"), filepath.Join(x.root, ".workmate", "shop"),
		x.root + string(filepath.Separator) + ".." + string(filepath.Separator) + "shop", "shop", "", x.root, filepath.Join(x.root, "con"), filepath.Join(x.root, ".git")} {
		q := x.wants(x.root, "shop")
		q.Folder = at
		got := x.does(q)
		if got.Problem == nil || !slices.Contains([]string{wire.TroublePlace, wire.TroubleTaken}, got.Problem.Kind) || got.There {
			t.Errorf("%q: %+v %+v", at, got, got.Problem)
		}
	}
	q := x.wants(x.root, "shop")
	for _, name := range []string{"shop", "me/..", "me/.git", "--x/y", "a/b/c", ""} {
		q.ID, q.Get.Repo = store.NewID(), name
		if got := x.does(q); got.Problem == nil || got.There {
			t.Errorf("%q: %+v", name, got)
		}
	}
	x.folders("nothing", repo)
	// Rules of a folder that is not there now would count for the new one.
	old := folder(t, x.root, "old")
	x.a.LinkFolder(old)
	os.Remove(old)
	q = x.wants(x.root, "old")
	x.fails("rules of another folder", x.does(q), wire.TroublePlace)
}

// The app ends at each step, and gets the same command after its start. One folder comes
// of it, it is closed until it is linked, and the yes of the window lasts until then.
func TestABreakWhileItIsFetched(t *testing.T) {
	for _, where := range []string{wire.StepGet, "ready", "before the place", "at the place", wire.StepLink, "opened"} {
		for _, in := range []string{"linked", "unlinked"} {
			t.Run(where+", "+in, func(t *testing.T) {
				x := newComer(t)
				q := x.wants(x.root, "shop")
				if in == "unlinked" {
					q = x.byWindow(x.shut, "shop")
				}
				x.breaksAt(where)
				got := x.does(q)
				if got.There || got.Problem != nil || got.Made.Linked {
					t.Fatalf("the test proves nothing: %+v %+v", got, got.Problem)
				}
				if in == "unlinked" && where != "opened" && !shutFor(x.a, q.Folder) {
					t.Error("it is open before the last step")
				}
				for _, left := range []string{"clone-", "ready-"} { // a computer that lost its power cleans nothing up
					write(t, "half", folder(t, filepath.Dir(q.Folder), git.Dir, left+q.ID), "half.txt")
				}
				x.restart()
				if in == "unlinked" && where != "opened" && (x.a.comes.get(q.ID).Word == nil || !shutFor(x.a, q.Folder)) {
					t.Error("the yes is gone, or the folder is open")
				}
				got = x.does(q)
				over := q
				over.Do = wire.ArriveOver
				x.does(over) // that takes away what is left of it
				x.isOpen("after the break", q, got)
			})
		}
	}
}

// Whatever the server says, the rules of this computer decide.
func TestWhoMayHaveARepositoryCome(t *testing.T) {
	x := newComer(t)
	refused := func(what string, q wire.Arriving, kind string) {
		t.Helper()
		got := x.does(q)
		x.fails(what, got, kind)
		if x.folders(what); len(x.aside()) > 0 || asText(x.a.Config().Folders, "") != x.was || len(x.m.made) > 0 {
			t.Errorf("%s: something was made", what)
		}
	}
	x.m.before = func(what string) { t.Errorf("it asks GitHub: %s", what) }

	refused("a phone, in an unlinked folder", x.wants(x.shut, "shop"), wire.TroubleShut)
	public := x.wants(x.root, "shop")
	public.Get = wire.Get{Repo: "me/shop", New: true, Public: true}
	refused("a phone, one that everybody sees", public, wire.TroubleWindow)
	// A server that says it is a phone does not get around the question, nor use the yes of
	// a window for it.
	q := x.byWindow(x.shut, "shop")
	q.Phone = true
	refused("a phone, with the yes of the window", q, wire.TroubleShut)
	public.ID, public.Phone = store.NewID(), false
	refused("without a word, one that everybody sees", public, wire.TroubleWindow)
	if code, why := x.yes(public, nil); code != 400 {
		t.Errorf("a yes for a start that is under way: %d %s", code, why)
	}
	for _, in := range []string{x.root, x.shut} {
		q = x.wants(in, "shop")
		q.Phone = false
		refused("an app without its window", q, wire.TroubleWindow)
		for what, change := range map[string]func(q *wire.Arriving){
			"another number":     func(q *wire.Arriving) { q.N++ },
			"another start":      func(q *wire.Arriving) { q.ID = store.NewID() },
			"another folder":     func(q *wire.Arriving) { q.Folder += "-2" },
			"another repository": func(q *wire.Arriving) { q.Get.Repo = "me/site" },
			"a new one":          func(q *wire.Arriving) { q.Get.New = true },
			"a public one":       func(q *wire.Arriving) { q.Get.New, q.Get.Public = true, true },
		} {
			q := x.byWindow(in, "shop")
			change(&q)
			refused("a yes for "+what, q, wire.TroubleWindow)
		}
		q = x.byWindow(in, "shop")
		x.a.comes.own = "another-pc"
		refused("a yes for another computer", q, wire.TroubleWindow)
		x.a.comes.own = "pc"
	}

	// The window has to have asked what is so now.
	q = x.wants(x.shut, "shop")
	q.Phone = false
	for what, other := range map[string]func(m map[string]any){
		"that nothing is unlinked":  func(m map[string]any) { m["local"] = "" },
		"for another folder around": func(m map[string]any) { m["local"] = x.root },
		"that agents ask":           func(m map[string]any) { m["push"] = wire.Asks },
		"with no level":             func(m map[string]any) { m["push"] = "" },
		"with merging":              func(m map[string]any) { m["merge"] = true },
		"for another computer":      func(m map[string]any) { m["computer"] = "other" },
		"without a number":          func(m map[string]any) { m["n"] = 0 },
		"without an ID":             func(m map[string]any) { m["id"] = "../x" },
		"public, and not new":       func(m map[string]any) { m["public"] = true },
		"outside the folders":       func(m map[string]any) { m["folder"] = filepath.Join(x.home, "x") },
		"with no repository":        func(m map[string]any) { m["repo"] = "shop" },
	} {
		if code, why := x.yes(q, other); code != 400 || why == "" || x.a.comes.get(q.ID).Word != nil {
			t.Errorf("a yes %s: %d %s", what, code, why)
		}
	}
	x.a.guard(1)
	if code, _ := x.yes(q, nil); code != 403 || x.a.comes.get(q.ID).Word != nil {
		t.Errorf("while a session has the mouse: %d", code)
	}
	refused("while a session has the mouse", q, wire.TroubleWindow)
	x.a.guard(-1)
}

// What the question said has to be so until the end.
func TestItGetsWiderAfterTheQuestion(t *testing.T) {
	asks := func(x *comer) wire.Change {
		return wire.Change{Folder: x.shut, Account: "o", What: wire.Push, To: wire.Asks}
	}
	for what, c := range map[string]struct {
		before, during func(x *comer) []wire.Change
		in             string
		kind           string // or it comes
	}{
		"agents push without asking": {before: func(x *comer) []wire.Change { return []wire.Change{asks(x)} }, during: func(x *comer) []wire.Change {
			return []wire.Change{{Folder: x.shut, Account: "o", What: wire.Push, To: wire.Yes}}
		}, in: "shut", kind: wire.TroubleWindow},
		"merging is approved for good": {during: func(x *comer) []wire.Change {
			return []wire.Change{{Folder: x.root, What: wire.Always, Allow: kinds.Land + "me/shop", To: wire.Yes}}
		}, in: "shut", kind: wire.TroubleWindow},
		"the unlinked folder is linked": {during: func(x *comer) []wire.Change {
			return []wire.Change{{Folder: x.shut, What: wire.Local, To: wire.No}}
		}, in: "shut", kind: wire.TroubleWindow},
		"the linked folder is unlinked": {during: func(x *comer) []wire.Change {
			return []wire.Change{{Folder: x.root, What: wire.Local, To: wire.Yes}}
		}, in: "root", kind: wire.TroubleShut},
		"agents ask from now on": {during: func(x *comer) []wire.Change { return []wire.Change{asks(x)} }, in: "shut"},
	} {
		for _, where := range []string{"ready", wire.StepLink} {
			if where != "ready" && (c.in == "root" || what == "the unlinked folder is linked") {
				continue // it has its place then, and follows what a person does with the folder around it
			}
			t.Run(what+", "+where, func(t *testing.T) {
				x := newComer(t)
				if c.before != nil {
					let(t, x.a, c.before(x)...)
				}
				q := x.byWindow(map[string]string{"root": x.root, "shut": x.shut}[c.in], "shop")
				x.at(where, func() { let(t, x.a, c.during(x)...) })
				got := x.does(q)
				x.a.repos.pending.Wait()
				if c.kind == "" {
					if !got.There || pushes(x.a, q.Folder) != wire.Asks {
						t.Errorf("%+v %+v", got, got.Problem)
					}
					return
				}
				x.fails(what, got, c.kind)
				if f := rights.Find(x.a.Config().Folders, q.Folder); f != nil && !f.Local {
					t.Errorf("it is open: %+v", f)
				}
				if where == "ready" {
					x.folders("nothing got a place")
				}
				if x.a.settleOpened(t.Context()); what != "the unlinked folder is linked" && !shutFor(x.a, q.Folder) {
					t.Error("it can push")
				}
			})
		}
	}

	// On a phone too: the folder around it is unlinked while it is on its way.
	x := newComer(t)
	q := x.wants(x.root, "shop")
	x.at("ready", func() { let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.Yes}) })
	x.fails("a phone", x.does(q), wire.TroubleShut)
	x.folders("a phone")
	// Linked again just after it, it is still what a person did meanwhile.
	x = newComer(t)
	q = x.wants(x.root, "shop")
	x.at("ready", func() {
		let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.Yes})
		let(t, x.a, wire.Change{Folder: x.root, What: wire.Local, To: wire.No})
	})
	x.fails("unlinked and linked again", x.does(q), wire.TroubleShut)
	x.folders("unlinked and linked again")
}

// The yes counts once. It is gone after a problem, a stop, another choice, Throw away and
// use, and there after a restart.
func TestTheYesCountsOnce(t *testing.T) {
	x := newComer(t)
	q := x.byWindow(x.shut, "shop")
	x.restart()
	if x.a.comes.get(q.ID).Word == nil {
		t.Fatal("it is gone after a restart")
	}
	x.m.off = true
	x.fails("no connection", x.does(q), wire.TroubleOffline)
	x.m.off = false
	q.N++
	x.fails("the same yes again", x.does(q), wire.TroubleWindow)

	stop := q
	stop.N, stop.Do = q.N+1, wire.ArriveStop
	if code, why := x.yes(stop, nil); code != 204 {
		t.Fatal(code, why)
	}
	x.fails("a stop", x.does(stop), wire.TroubleStopped)

	other := q
	other.N, other.Folder = stop.N+1, q.Folder+"-2"
	if code, why := x.yes(wire.Arriving{ID: q.ID, N: other.N, Folder: q.Folder, Get: q.Get}, nil); code != 204 {
		t.Fatal(code, why)
	}
	x.fails("another choice", x.does(other), wire.TroubleWindow)

	other.N++
	if code, why := x.yes(other, nil); code != 204 {
		t.Fatal(code, why)
	}
	x.does(wire.Arriving{ID: q.ID, Do: wire.ArriveLeave})
	if got := x.a.comes.get(q.ID); got.ID != "" {
		t.Errorf("thrown away: %+v", got)
	}
	x.fails("after it was thrown away", x.does(other), wire.TroubleWindow)
	x.folders("nothing came of it")

	q = x.byWindow(x.shut, "shop")
	x.isOpen("the right one", q, x.does(q))
	if b, _ := os.ReadFile(filepath.Join(x.a.opt.Dir, "arrivals.json")); strings.Contains(string(b), `"push"`) {
		t.Errorf("used, and it stays: %s", b)
	}
}

// A person stops it, says something else, or throws it away while it is on its way.
func TestAWordWhileItIsFetched(t *testing.T) {
	x := newComer(t)
	began, goOn := slowly(t, x.home, "shop")
	q := x.wants(x.root, "shop")
	x.a.arrive(q)
	eventually(t, "it is on its way", func() bool { return began() == 1 })
	x.a.arrive(q) // the server connected again
	old := q
	stop := q
	stop.N, stop.Do = 2, wire.ArriveStop
	x.fails("stopped", x.does(stop), wire.TroubleStopped)
	x.folders("stopped")
	if len(x.aside()) > 0 {
		t.Errorf("half a clone stays: %v", x.aside())
	}
	if got := x.does(old); got.N != 2 || got.Problem == nil {
		t.Errorf("an old command counts: %+v", got)
	}
	if began() != 1 {
		t.Errorf("it began %d times", began())
	}
	// Another choice, while the one before is under way.
	q.N, q.Folder = 3, q.Folder+"-3"
	x.a.arrive(q)
	eventually(t, "it is on its way again", func() bool { return began() == 2 })
	twin := x.wants(x.root, "twin")
	twin.Get.Repo = "me/SHOP"
	x.fails("the same repository at the same time", x.does(twin), wire.TroubleHere)
	q.N, q.Folder, q.Get.Repo = 4, filepath.Join(x.root, "site"), "me/site"
	x.isOpen("another choice", q, x.does(q))
	// Throw away ends it too, and what is there already stays.
	away := x.wants(x.root, "shop")
	x.a.arrive(away)
	eventually(t, "the next one is on its way", func() bool { return began() == 3 })
	x.does(wire.Arriving{ID: away.ID, Do: wire.ArriveLeave})
	x.does(wire.Arriving{ID: q.ID, Do: wire.ArriveLeave})
	x.folders("thrown away", q.Folder)
	if x.a.comes.get(q.ID).ID+x.a.comes.get(away.ID).ID != "" || len(x.aside()) > 0 || pushes(x.a, q.Folder) != wire.Yes {
		t.Errorf("%+v %v", x.a.comes.all, x.aside())
	}
	goOn()
	x.isOpen("and then it comes", away, func() arrival {
		os.RemoveAll(q.Folder)
		away.ID = store.NewID()
		return x.does(away)
	}())
}

// It was stopped when it was just linked. Then nothing has to be asked again.
func TestStoppedWhenItIsLinkedAlready(t *testing.T) {
	x := newComer(t)
	q := x.byWindow(x.shut, "shop")
	x.isOpen("first", q, x.does(q))
	q.N, q.Do = 2, wire.ArriveStop
	got := x.does(q)
	x.fails("stopped", got, wire.TroubleStopped)
	if !got.Made.Linked {
		t.Errorf("it does not say what is there: %+v", got.Made)
	}
	q.N, q.Do = 3, wire.ArriveGet
	x.isOpen("again, without a yes", q, x.does(q))
	// But not if a person unlinked it.
	q.N, q.Do = 4, wire.ArriveStop
	x.does(q)
	let(t, x.a, wire.Change{Folder: q.Folder, What: wire.Local, To: wire.Yes})
	q.N, q.Do = 5, wire.ArriveGet
	x.fails("unlinked by a person", x.does(q), wire.TroubleWindow)
	if !shutFor(x.a, q.Folder) {
		t.Error("it is open")
	}
}

// The app is closed as a person does that, while a repository is fetched. That is no
// problem: it goes on after the start.
func TestTheAppIsClosedWhileItIsFetched(t *testing.T) {
	x := newComer(t)
	began, goOn := slowly(t, x.home, "shop")
	q := x.byWindow(x.shut, "shop")
	x.a.arrive(q)
	eventually(t, "it is on its way", func() bool { return began() == 1 })
	x.stops()
	if got := x.a.comes.get(q.ID); got.Problem != nil || got.There || got.Word == nil || len(x.aside()) > 0 {
		t.Errorf("%+v %+v %v", got, got.Problem, x.aside())
	}
	x.a.arrive(x.wants(x.root, "late"))
	if len(x.a.comes.runs) > 0 {
		t.Error("something begins in an app that ends")
	}
	x.restart()
	goOn()
	x.isOpen("after the start", q, x.does(q))

	// An older command than the last one never counts, also if that one did not end.
	q = x.wants(x.root, "site")
	q.Get.Repo, q.N = "me/site", 2
	x.breaksAt("ready")
	x.does(q)
	x.restart()
	old := q
	old.N, old.Folder = 1, filepath.Join(x.root, "old")
	if got := x.does(old); got.N != 2 || got.Folder != q.Folder || there(old.Folder) {
		t.Errorf("%+v", got)
	}
}

// A folder that a person gave rules of its own before it was linked keeps those.
func TestAPersonUnlinksItBetweenTwoStarts(t *testing.T) {
	x := newComer(t)
	q := x.wants(x.root, "shop")
	x.breaksAt("at the place")
	x.does(q)
	x.restart()
	let(t, x.a, wire.Change{Folder: q.Folder, What: wire.Link, To: wire.Yes}, wire.Change{Folder: q.Folder, What: wire.Local, To: wire.Yes})
	x.fails("unlinked by a person", x.does(q), wire.TroubleShut)
	if !shutFor(x.a, q.Folder) {
		t.Error("it is open")
	}
}

// What the server does not name any more is of no use. A yes that is just given waits for
// its start one time.
func TestWhatTheServerDoesNotKnow(t *testing.T) {
	x := newComer(t)
	x.m.off = true
	gone, stays := x.wants(x.root, "gone"), x.wants(x.root, "stays")
	x.does(gone)
	x.does(stays)
	half := write(t, "half", folder(t, x.root, git.Dir, "clone-"+gone.ID), "half.txt")
	other := write(t, "half", folder(t, x.root, git.Dir, "clone-other"), "half.txt")
	yes := x.byWindow(x.shut, "shop")
	names := func(only ...string) {
		x.a.do(t.Context(), wire.Command{Type: wire.Arrivals, Only: only})
		x.waits(gone.ID)
		x.waits(yes.ID)
	}
	names(stays.ID)
	if x.a.comes.get(gone.ID).ID != "" || there(half) || !there(other) {
		t.Error("what the server does not know is still there, or too much is gone")
	}
	if x.a.comes.get(stays.ID).ID == "" || x.a.comes.get(yes.ID).Word == nil {
		t.Error("what it knows is gone, or the yes that was just given")
	}
	x.restart()
	names(stays.ID)
	if x.a.comes.get(stays.ID).ID == "" || x.a.comes.get(yes.ID).ID != "" {
		t.Errorf("%+v", x.a.comes.all)
	}
	// Not more of them than starts can wait.
	last := ""
	for range wire.MostArrivals + 5 {
		last = x.byWindow(x.shut, "shop").ID
	}
	if n := len(x.a.comes.all); n > wire.MostArrivals+1 || x.a.comes.get(last).Word == nil {
		t.Errorf("%d are kept", n)
	}
}

// From the press in the window to the session, with the server inside the app. A page is
// open for none of it. And back: a phone never comes into it, so no text names one.
func TestFromThePressToTheSession(t *testing.T) {
	a, home := newApp(t)
	t.Setenv("DISABLE_UPDATES", "1") // of real agents
	a.opt.Ask, a.opt.Client, a.opt.Agent.Claude = true, noNetwork(t), filepath.Join(home, "no-agent")
	m := withMadeUp(t, a, home, "me/shop")
	a.keep(func(c *Config) { c.Accounts = c.Accounts[:1] }) // the other one would be asked for its models
	if err := a.SetHome(HomeHere, ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.closeHome)
	root := folder(t, home, "work")
	let(t, a, append([]wire.Change{{Folder: root, What: wire.Link, To: wire.Yes}}, append(all(root, "c"), wire.Change{Folder: root, What: wire.Local, To: wire.Yes})...)...)
	goes(t, a)
	eventually(t, "it is linked", func() bool { return a.LinkState() == Linked })
	var me struct{ ID string }
	inWindow(a, "GET", "/api/me", nil, &me)

	id, at := store.NewID(), filepath.Join(root, "shop")
	get := wire.Get{Repo: "me/shop"}
	press := map[string]any{"id": id, "computer": me.ID, "folder": at, "account": "c", "text": "build it", "get": get}
	yes := func(n int) {
		t.Helper()
		if code, why := inWindow(a, "POST", "/app/get", map[string]any{"id": id, "n": n, "computer": me.ID, "folder": at, "repo": get.Repo, "local": root, "push": wire.Yes, "merge": false}, nil); code != 204 {
			t.Fatal(code, why)
		}
	}
	m.off = true
	yes(1)
	if code, why := inWindow(a, "POST", "/api/arrivals", press, nil); code != 200 {
		t.Fatal(code, why)
	}
	var now wire.Waiting
	fails := func(kind string) {
		t.Helper()
		eventually(t, "it says "+kind, func() bool {
			now = wire.Waiting{}
			inWindow(a, "GET", "/api/arrivals/"+id, nil, &now)
			return now.Problem != nil && now.Problem.Kind == kind
		})
		if regexp.MustCompile(`(?i)\bserver|phone|device|tailscale`).MatchString(now.Problem.Text) {
			t.Errorf("an app alone says %q", now.Problem.Text)
		}
	}
	fails(wire.TroubleOffline)
	if !now.Window || !slices.Contains(now.Ways, wire.WayAgain) {
		t.Errorf("%+v", now)
	}
	m.off = false
	again := func(n int) {
		t.Helper()
		if code, why := inWindow(a, "POST", "/api/arrivals/"+id, map[string]any{"n": n, "do": wire.WayAgain}, nil); code != 200 {
			t.Fatal(code, why)
		}
	}
	again(1)
	fails(wire.TroubleWindow)
	yes(3)
	again(2)
	var s struct {
		Session bool
		Events  []wire.Event
	}
	eventually(t, "the session is there", func() bool {
		inWindow(a, "GET", "/api/sessions/"+id+"/events", nil, &s)
		return len(s.Events) > 0
	})
	if inWindow(a, "GET", "/api/arrivals/"+id, nil, &s); !s.Session || s.Events[0].Text != "build it" {
		t.Errorf("%+v", s)
	}
	eventually(t, "the app forgets it", func() bool { return a.comes.get(id).ID == "" })
	if f := rights.Find(a.Config().Folders, at); f == nil || f.OnlyFor != "me/shop" || f.Local {
		t.Errorf("%+v", f)
	}
}

// Another choice that is in Workmate already: the session starts in that folder, and the new
// folder of the first choice goes.
func TestFromAnotherChoiceToTheFolderThatHasIt(t *testing.T) {
	a, home := newApp(t)
	t.Setenv("DISABLE_UPDATES", "1") // of real agents
	a.opt.Ask, a.opt.Client, a.opt.Agent.Claude = true, noNetwork(t), filepath.Join(home, "no-agent")
	m := withMadeUp(t, a, home, "me/site")
	a.keep(func(c *Config) { c.Accounts = c.Accounts[:1] })
	if err := a.SetHome(HomeHere, ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.closeHome)
	root := folder(t, home, "work")
	let(t, a, append([]wire.Change{{Folder: root, What: wire.Link, To: wire.Yes}}, all(root, "c")...)...)
	has := filepath.Join(root, "has-it")
	gitIn(t, root, "clone", "-q", filepath.Join(m.web, "me/site.git"), "has-it")
	gitIn(t, has, "remote", "set-url", "origin", "git@github.com:Me/Site.git")
	goes(t, a)
	eventually(t, "it is linked", func() bool { return a.LinkState() == Linked })
	var me struct{ ID string }
	inWindow(a, "GET", "/api/me", nil, &me)

	id, at := store.NewID(), filepath.Join(root, "new")
	get := wire.Get{Repo: "me/new", New: true}
	press := map[string]any{"id": id, "computer": me.ID, "folder": at, "account": "c", "text": "build it", "get": get}
	m.refuse = 403
	if code, why := inWindow(a, "POST", "/app/get", map[string]any{"id": id, "n": 1, "computer": me.ID, "folder": at, "repo": get.Repo, "new": true, "push": wire.Yes}, nil); code != 204 {
		t.Fatal(code, why)
	}
	if code, why := inWindow(a, "POST", "/api/arrivals", press, nil); code != 200 {
		t.Fatal(code, why)
	}
	eventually(t, "it is refused", func() bool {
		var now wire.Waiting
		inWindow(a, "GET", "/api/arrivals/"+id, nil, &now)
		return now.Problem != nil && now.Made.Folder && there(at)
	})
	press["get"] = wire.Get{Repo: "me/site"}
	if code, why := inWindow(a, "POST", "/api/arrivals/"+id, map[string]any{"n": 1, "do": wire.WayThere, "start": press}, nil); code != 200 {
		t.Fatal(code, why)
	}
	eventually(t, "the app left the first choice", func() bool { return a.comes.get(id).ID == "" && !there(at) })
	eventually(t, "the session is there", func() bool {
		a.works.mu.Lock()
		defer a.works.mu.Unlock()
		return a.works.all[id].Folder == has
	})
	if !there(filepath.Join(has, ".git")) || rights.Find(a.Config().Folders, at) != nil {
		t.Errorf("%+v", a.Config().Folders)
	}
}

// The server waits with a start as long as an account was not looked at. A look that finds
// nothing is one too.
func TestAnAccountThatWasNotLookedAt(t *testing.T) {
	a, home := newApp(t)
	a.opt.Agent.Claude = filepath.Join(home, "no-agent")
	list := a.accounts()
	if len(list) == 0 || slices.ContainsFunc(list, func(x wire.Account) bool { return !x.Unseen }) {
		t.Errorf("at first: %+v", list)
	}
	a.readUsage(t.Context(), a.Config().Accounts[0])
	if x := a.accounts()[0]; x.Unseen || x.SignedIn {
		t.Errorf("after a look: %+v", x)
	}
}

// The connection goes away while it works, and the server hears how it ended when the app
// is back.
func TestTheAnswerIsLost(t *testing.T) {
	x := newComer(t)
	told, off := make(chan wire.Arrived, 20), true
	folders := false // the server heard of the rules just before
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got wire.Arrived
		if r.URL.Path == "/api/app/folders" {
			folders = true
		} else if r.URL.Path == "/api/app/arrival" && json.NewDecoder(r.Body).Decode(&got) == nil {
			if off {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			told <- got
		}
	}))
	t.Cleanup(hs.Close)
	x.a.keep(func(c *Config) { c.Server = strings.TrimPrefix(hs.URL, "http://") })
	x.a.opt.Client = hs.Client()
	links := 0
	x.a.mu.Lock()
	x.a.link, x.a.relink = Linked, func() { links++ }
	x.a.mu.Unlock()
	q := x.wants(x.root, "shop")
	x.isOpen("nobody hears it", q, x.does(q))
	if links == 0 {
		t.Error("it does not connect anew")
	}
	x.a.repos.pending.Wait()
	off, folders = false, false
	x.a.arrive(q) // that is what the server sends then
	select {
	case got := <-told:
		if !got.There || !got.Made.Linked || got.N != 1 || !folders {
			t.Errorf("%+v, with its rules: %v", got, folders)
		}
	case <-time.After(5 * time.Second):
		t.Error("it does not say it again")
	}
}
