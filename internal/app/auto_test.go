package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// deep gives a session in a folder that follows the one two above it, where auto
// mode is on for one account.
func deep(t *testing.T) (a *App, outer, inner string) {
	a, home := newApp(t)
	outer, inner = folder(t, home, "all"), folder(t, home, "all", "group", "project")
	a.LinkFolder(outer)
	if err := a.Change("me", true, false, wire.Change{Folder: outer, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: outer, Account: "c", What: wire.Who, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	let(t, a, onward(outer)...)
	a.works.change("s", func(w *work) { *w = work{Folder: inner, Account: "o", Real: "m-1", Place: wire.Direct} })
	return a, outer, inner
}

func goesOn(a *App, session string) bool {
	return a.decide(session, agent.Action{What: wire.Run, Command: "./anything $(x)"}) == wire.Yes
}

func TestAutoModeStaysOn(t *testing.T) {
	a, outer, inner := deep(t)
	check := func(after string) {
		t.Helper()
		if !goesOn(a, "s") {
			t.Errorf("auto mode is off after %s", after)
		}
	}
	check("switching it on above")

	off := wire.Cut{N: 5, By: "phone", Folder: "all", Kind: wire.Own, Account: "Home", What: wire.Always, Allow: kinds.Auto, To: wire.No}
	a.narrow(off)
	if goesOn(a, "s") {
		t.Fatal("another device cannot switch it off")
	}
	if x := a.Config().Folders[0].Off["o"]; x.By != "phone" || x.At == 0 {
		t.Errorf("it does not say who switched it off: %+v", x)
	}
	if err := a.Change("me", true, true, always(outer, kinds.Auto, wire.Yes)); err != nil {
		t.Fatal(err)
	}
	a.narrow(off) // the server tells it again when the app connects
	check("connecting again")
	if x := a.Config().Folders[0].Off; len(x) > 0 {
		t.Errorf("it is on, and still says who switched it off: %+v", x)
	}

	for _, c := range []wire.Change{
		{Folder: outer, Account: "o", What: wire.Net, To: wire.Yes}, {Folder: outer, Account: "o", What: wire.Push, To: wire.No},
		{Folder: outer, Account: "o", What: wire.Who, To: wire.Yes},
		{Folder: outer, Account: "c", What: wire.Who, To: wire.No}, {Folder: outer, What: wire.VPN, To: wire.No},
		always(outer, "run git fetch", wire.Yes), always(outer, "run git fetch", wire.No),
	} {
		if err := a.Change("me", true, true, c); err != nil {
			t.Fatal(err)
		}
		check("a change of " + c.What)
	}
	a.mu.Lock()
	a.usage["o"] = wire.Account{SignedIn: true, Models: []wire.Model{{ID: "m", Real: "m-1"}}}
	a.mu.Unlock()
	a.remember()
	check("news about the models")
	a.halt("s")
	check("a stop")

	// Rules of its own begin as a copy.
	if err := a.ChangeHere(wire.Change{Folder: inner, What: wire.Local, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	check("rules of its own")

	b, err := Open(Options{Dir: a.opt.Dir, Client: &http.Client{}, Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	defer b.outbox.file.Close()
	if !goesOn(b, "s") {
		t.Error("auto mode is off after a restart")
	}
}

// What an agent proposed was approved by a person in a session. No device or
// person has the name that the history gives to that.
func TestAutoModeOffAfterAProposal(t *testing.T) {
	a, outer, _ := deep(t)
	now, text, _, err := a.plan([]wire.Change{always(outer, kinds.Auto, wire.No)})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.replace("approved in a session", "s", now, text); err != nil {
		t.Fatal(err)
	}
	if x := a.Config().Folders[0].Off["o"]; x.By != "" || x.At == 0 {
		t.Errorf("%+v", x)
	}
	if h := a.History(1); h[0].By != "approved in a session" {
		t.Errorf("the history says %q", h[0].By)
	}
}

func TestOnlyAPersonHereSwitchesAutoModeOn(t *testing.T) {
	a, outer, _ := deep(t)
	a.Change("me", true, false, always(outer, kinds.Auto, wire.No))
	on := always(outer, kinds.Auto, wire.Yes)
	if err := a.Change("phone", false, false, on); err != errWider {
		t.Errorf("a phone: %v", err)
	}
	a.narrow(wire.Cut{N: 9, Folder: "all", Kind: wire.Own, Account: "Home", What: wire.Always, Allow: kinds.Auto, To: wire.Yes})
	// An agent can only put it to a person, and then it counts as more rights.
	if _, _, wider, err := a.plan([]wire.Change{on}); err != nil || !wider {
		t.Errorf("it does not count as more: %v", err)
	}
	if a.call("s", "", "propose_setup", []byte(`{"reason":"x","changes":[{"what":"always","allow":"auto","to":"yes"}]}`)).OK {
		t.Error("an agent switched it on")
	}
	if goesOn(a, "s") {
		t.Fatal("it is on, and no person here did that")
	}
	// It is for one account. A session with another one does not get it.
	a.Change("me", true, false, on)
	a.works.change("other", func(w *work) { *w = work{Folder: outer, Account: "c", Place: wire.Direct} })
	if !goesOn(a, "s") || goesOn(a, "other") {
		t.Error("it is not for that account alone")
	}
	a.Change("phone", false, false, wire.Change{Folder: outer, Account: "o", What: wire.Run, To: wire.No})
	if got := a.decide("s", agent.Action{What: wire.Run, Command: "ls"}); got != wire.No {
		t.Errorf("never became %s", got)
	}
}

// Auto mode answers no right that is on ask, also not for a change at GitHub
// from the sandbox. With yes for all four it does, but not for deleting. This is
// what TestSandbox in check does with Docker.
func TestAutoModeAtGitHub(t *testing.T) {
	a, home := newApp(t)
	dir := project(t, "me/shop", home, "work")
	a.LinkFolder(dir)
	sent := 0
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sent++; io.WriteString(w, `{}`) }))
	defer hub.Close()
	a.opt.GitHub = &github.Client{URL: hub.URL, Token: func(context.Context) (string, error) { return "x", nil }}
	a.works.change("s", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Sandbox, Box: "/work/shop"} })
	check := func(when, method, path string, want bool) { // nobody is there to answer, so what asks is refused
		t.Helper()
		was, w := sent, httptest.NewRecorder()
		a.gitHub("s", w, httptest.NewRequest(method, "http://api.github.com/repos/me/shop"+path, strings.NewReader(`{"title":"Other","body":"x"}`)))
		if goes := sent > was; goes != want || !goes && !strings.Contains(w.Body.String(), "did not approve") {
			t.Errorf("%s: %s %s goes on: %v, %s", when, method, path, goes, w.Body)
		}
	}
	set := func(what, to string) {
		t.Helper()
		let(t, a, wire.Change{Folder: dir, Account: "o", What: what, To: to})
	}
	set(wire.Net, wire.Asks)
	let(t, a, always(dir, kinds.Auto, wire.Yes))
	check("the internet and pushing ask", "PATCH", "/issues/1", false)
	set(wire.Push, wire.Yes)
	check("the internet asks", "POST", "/issues/1/comments", false)
	set(wire.Net, wire.Yes)
	for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
		check("all on yes", "PATCH", "/issues/1", true)
		check("all on yes", "POST", "/issues/1/comments", true)
		check("all on yes", "DELETE", "/git/refs/heads/old", false)
		set(what, wire.Asks)
		check(what+" asks", "POST", "/issues/1/comments", false)
		set(what, wire.Yes)
	}
	let(t, a, always(dir, kinds.Auto, wire.No))
	check("without auto mode", "POST", "/issues/1/comments", false)
}

// Deleting a branch at GitHub asks if it is the main one, and if git does not say
// which one that is.
func TestTheMainBranchAtGitHubIsNotKnown(t *testing.T) {
	a, home := newApp(t)
	root, clone, other := folder(t, home, "all"), project(t, "me/shop", home, "all", "shop"), project(t, "me/site", home, "all", "site")
	gitIn(t, clone, "update-ref", "refs/remotes/origin/trunk", "HEAD")
	a.LinkFolder(root)
	for _, repo := range []string{"me/shop", "me/site"} {
		if err := a.ChangeHere(wire.Change{Folder: root, What: wire.Repo, Repo: repo, To: wire.Yes}); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.SetMode(wire.ModeAuto, seen(a, wire.ModeAuto)); err != nil {
		t.Fatal(err)
	}
	sent := 0
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sent++; io.WriteString(w, `{}`) }))
	defer hub.Close()
	a.opt.GitHub = &github.Client{URL: hub.URL, Token: func(context.Context) (string, error) { return "x", nil }}
	a.works.change("s", func(w *work) {
		*w = work{Folder: root, Account: "c", Place: wire.Sandbox, Box: "/work", Uses: []string{"c "}, Copies: []repoCopy{{Repo: "me/shop", Clone: clone}, {Repo: "me/site", Clone: other}}}
	})
	check := func(when, branch string, want bool) { // nobody is there to answer, so what asks is refused
		t.Helper()
		was, w := sent, httptest.NewRecorder()
		a.gitHub("s", w, httptest.NewRequest("DELETE", "http://api.github.com/repos/me/shop/git/refs/heads/"+branch, nil))
		if goes := sent > was; goes != want || !goes && !strings.Contains(w.Body.String(), "did not approve") {
			t.Errorf("%s: deleting %s goes on: %v, %s", when, branch, goes, w.Body)
		}
	}
	check("only trunk is known, and not whether it is the main one", "old", false)
	gitIn(t, clone, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	check("the main one", "trunk", false)
	check("the folder itself is in no repository, and does not count", "old", true)
	gitIn(t, root, "init", "-q")
	check("the folder itself is a repository", "old", true)
	for when, dir := range map[string]string{"git gives an error in the folder": root, "git gives an error in another one": other} {
		config := slash(dir, ".git", "config")
		was, err := os.ReadFile(config)
		if err != nil {
			t.Fatal(err)
		}
		put1(t, config, "[broken")
		check(when, "old", false)
		put1(t, config, string(was))
		check("it is whole again", "old", true)
	}
}

// Whatever the folder of a session is, and whatever its clones are: what asked when
// an error of git still counted as main and master, asks now too.
func TestTheEndOfAMainBranchStillAsks(t *testing.T) {
	a, home := newApp(t)
	states := []string{"in no repository", "nothing known of origin", "develop is the main one", "only trunk is known", "git gives an error"}
	at := func(state, name string) string {
		if state == states[0] {
			return folder(t, home, name)
		}
		dir := project(t, "me/"+name, home, name)
		switch state {
		case states[2]:
			gitIn(t, dir, "update-ref", "refs/remotes/origin/develop", "HEAD")
			gitIn(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/develop")
		case states[3]:
			gitIn(t, dir, "update-ref", "refs/remotes/origin/trunk", "HEAD")
		case states[4]:
			put1(t, slash(dir, ".git", "config"), "[broken")
		}
		return dir
	}
	folders, clones := map[string]string{}, map[string]string{"": ""}
	for i, state := range states {
		folders[state] = at(state, "folder"+string(rune('0'+i)))
		if i > 0 {
			clones[state] = at(state, "clone"+string(rune('0'+i)))
		}
	}
	for folder, dir := range folders {
		for clone, copy := range clones {
			w, all := work{Folder: dir}, []string{folder}
			if clone != "" { // one with another main branch goes along, so that it is never about the first alone
				w.Copies, all = []repoCopy{{Clone: clones[states[2]]}, {Clone: copy}}, append(all, states[2], clone)
			}
			for _, branch := range []string{"main", "master", "develop", "old"} {
				before, known, want := false, false, ""
				for i, state := range all {
					usual := branch == "main" || branch == "master"
					before = before || state == states[2] && branch == "develop" || state != states[2] && usual
					known = known || state == states[2] && branch == "develop" || usual && (state == states[1] || i == 0 && len(all) > 1 && state == states[0])
					if state == states[3] || state == states[4] || state == states[0] && len(all) == 1 {
						want = whyMaybe
					}
				}
				if known {
					want = whyMain
				}
				got := a.endsMain(httptest.NewRequest("DELETE", "http://api.github.com/repos/me/shop/git/refs/heads/"+branch, nil), w)
				if got != want {
					t.Errorf("the folder: %s, a clone: %s: deleting %s says %q, want %q", folder, clone, branch, got, want)
				}
				if before && got == "" {
					t.Errorf("the folder: %s, a clone: %s: deleting %s asked before", folder, clone, branch)
				}
			}
		}
	}
}

// A no from a phone arrives for each right, also for the last one that asked in
// auto mode. Commands do not go on by that.
func TestANoFromAPhoneInAutoMode(t *testing.T) {
	for i, last := range []string{wire.Write, wire.Run, wire.Net, wire.Push, wire.Write, wire.Run, wire.Net, wire.Push} {
		a, home := newApp(t)
		dir := folder(t, home, "work")
		a.LinkFolder(dir)
		let(t, a, append(onward(dir), wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: dir, Account: "o", What: last, To: wire.Asks})...)
		if i > 3 { // the same after a person confirmed that agents go on by themselves
			if err := a.SetMode(wire.ModeAuto, nil); err != nil {
				t.Fatal(err)
			}
		}
		a.works.change("s", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Direct} })
		a.narrow(wire.Cut{N: 5, By: "phone", Folder: "work", Kind: wire.Own, Account: "Home", What: last, To: wire.No})
		f := rights.Find(a.Config().Folders, dir)
		r := rights.Of(f, "o")
		if got := map[string]string{wire.Write: r.Write, wire.Run: r.Run, wire.Net: r.Net, wire.Push: r.Push}[last]; got != wire.No {
			t.Errorf("%d: %s is on %s after a no", i, last, got)
		}
		if goesOn(a, "s") {
			t.Errorf("%d: commands go on after a no for %s", i, last)
		}
	}
}
