package app

import (
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

//go:embed testdata/mode.txt
var modes string

var answers = map[string]string{"goes": wire.Yes, "asks": wire.Asks, "refused": wire.No}

// all gives an account everything in a folder.
func all(dir, account string) (out []wire.Change) {
	out = append(out, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes})
	for _, what := range []string{wire.Who, wire.Write, wire.Run, wire.Net, wire.Push} {
		out = append(out, wire.Change{Folder: dir, Account: account, What: what, To: wire.Yes})
	}
	for _, k := range []string{kinds.Any, kinds.Auto} {
		out = append(out, wire.Change{Folder: dir, Account: account, What: wire.Always, Allow: k, To: wire.Yes})
	}
	return out
}

// project makes a repository that is at GitHub, on its main branch.
func project(t *testing.T, repo string, parts ...string) string {
	dir := folder(t, parts...)
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "first")
	gitIn(t, dir, "remote", "add", "origin", "https://github.com/"+repo+".git")
	return dir
}

// hasAll is a computer where the account of three sessions has it all: "here"
// works in the linked folder, "copy" in a copy of its own, and "box" in the
// sandbox.
func hasAll(t *testing.T) (a *App, dir string) {
	a, home := newApp(t)
	dir = project(t, "me/shop", home, "work")
	copy := filepath.Join(dir, ".workmate", "one")
	gitIn(t, dir, "worktree", "add", "-q", "-b", "workmate/abc", copy)
	a.LinkFolder(dir)
	let(t, a, all(dir, "o")...)
	for id, w := range map[string]work{"here": {Place: wire.Direct}, "copy": {Place: wire.Direct, Dir: copy, Branch: "workmate/abc"}, "box": {Place: wire.Sandbox, Box: "/work/shop"}} {
		a.works.change(id, func(x *work) { *x = w; x.Folder, x.Account = dir, "o" })
	}
	return a, dir
}

type expected struct {
	command string
	want    []string // go on by themselves, ask first, only in the sandbox
}

func commands(t *testing.T) (out []expected) {
	for _, line := range strings.Split(strings.ReplaceAll(modes, "\r\n", "\n"), "\n") {
		if says, command, ok := strings.Cut(line, " | "); ok && !strings.HasPrefix(line, "#") {
			out = append(out, expected{command, strings.Fields(says)})
		}
	}
	if len(out) < 40 {
		t.Errorf("only %d commands", len(out))
	}
	return out
}

func runIn(a *App, session, command string) string {
	return a.decide(session, agent.Action{What: wire.Run, Command: command, Now: begins(a, session)})
}

// begins is where a command of a session starts, as the program of the agent
// says it. Of the sandbox that is not known.
func begins(a *App, session string) string {
	switch w := a.works.get(session); {
	case w.Place == wire.Sandbox:
		return ""
	case w.Dir != "":
		return w.Dir
	default:
		return w.Folder
	}
}

func TestWhoHasItAllGoesOn(t *testing.T) {
	a, dir := hasAll(t)
	folder(t, filepath.Dir(dir), ".ssh")
	let(t, a, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes})
	a.works.change("asks", func(w *work) { *w = work{Folder: dir, Account: "c", Place: wire.Direct} })
	if got := runIn(a, "here", "rm -rf ~/elsewhere"); got != wire.Yes {
		t.Errorf("deleting: %s", got)
	}
	for _, x := range commands(t) {
		command, want := x.command, x.want
		for session, i := range map[string]int{"here": 0, "copy": 0, "asks": 1, "box": 2} {
			act := agent.Action{What: wire.Run, Command: command, Now: begins(a, session)}
			got := a.decide(session, act)
			if got != answers[want[i]] {
				t.Errorf("%s: %s, want %s: %s", session, got, want[i], command)
			}
			if why := a.why(session, act); session != "asks" && (why == "") != (got == wire.Yes) {
				t.Errorf("%s: it says %q: %s", session, why, command)
			}
			// Only what may go live by itself can be approved for good.
			offered := a.kindsOf(session, act)
			if land := want[0] == "asks" && want[2] == "goes"; got == wire.Asks && session != "asks" && land != slices.Equal(offered, []string{"land me/shop"}) || !land && got == wire.Asks && session != "asks" && offered != nil {
				t.Errorf("%s: it offers %q: %s", session, offered, command)
			}
		}
	}
	// It depends on where the session is: a push that names nothing.
	for _, c := range []string{"git push", "git push origin HEAD", "git push -u origin HEAD", "git add . && git commit -m x && git push", `git push -u origin "$(git branch --show-current)"`, "git push origin $(git rev-parse --abbrev-ref HEAD)", `B=$(git branch --show-current) && git push -u origin "$B"`} {
		if here, copy := runIn(a, "here", c), runIn(a, "copy", c); here != wire.Asks || copy != wire.Yes {
			t.Errorf("%s: on main %s, in a copy %s", c, here, copy)
		}
	}
}

// The same under each choice, where nobody set anything for a folder or an
// account.
func TestTheCommandsUnderEachChoice(t *testing.T) {
	a, home := newApp(t)
	dir := project(t, "me/shop", home, "work")
	folder(t, home, ".ssh")
	copy := filepath.Join(dir, ".workmate", "one")
	gitIn(t, dir, "worktree", "add", "-q", "-b", "workmate/abc", copy)
	a.LinkFolder(dir)
	sessionOf(a, "here", "c", dir, wire.Direct)
	sessionOf(a, "copy", "c", dir, wire.Direct)
	a.works.change("copy", func(w *work) { w.Dir, w.Branch = copy, "workmate/abc" })
	sessionOf(a, "box", "c", dir, wire.Sandbox)
	for i, mode := range []string{wire.ModeAuto, wire.ModeAsk, wire.ModeSandbox} {
		if err := a.SetMode(mode, nil); err != nil {
			t.Fatal(err)
		}
		if mode == wire.ModeAsk { // a person started both
			let(t, a, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes})
		}
		for _, x := range commands(t) {
			want := map[string]string{"here": x.want[i], "copy": x.want[i], "box": x.want[2]}
			switch mode {
			case wire.ModeAsk: // the sandbox is as it was before there was a setting
				want["box"] = "goes"
			case wire.ModeSandbox: // nothing runs directly on the computer
				want["here"], want["copy"] = "refused", "refused"
			}
			for session, want := range want {
				if got := runIn(a, session, x.command); got != answers[want] {
					t.Errorf("%s, %s: %s, want %s: %s", mode, session, got, want, x.command)
				}
			}
		}
		if mode == wire.ModeAsk {
			let(t, a, wire.Change{Folder: dir, What: wire.Rules})
		}
	}
}

// A push where that is never allowed is refused.
func TestAPushThatIsNeverAllowed(t *testing.T) {
	a, dir := hasAll(t)
	let(t, a, wire.Change{Folder: dir, Account: "o", What: wire.Push, To: wire.No})
	for _, mode := range []string{"", wire.ModeAuto, wire.ModeAsk} {
		if mode != "" {
			if err := a.SetMode(mode, seen(a, mode)); err != nil {
				t.Fatal(err)
			}
			let(t, a, wire.Change{Folder: dir, Account: "o", What: wire.Who, To: wire.Yes})
		}
		for _, c := range []string{"git push", "git push origin x", "git add . && git commit -m x && git push", "gh pr merge 3"} {
			act := agent.Action{What: wire.Run, Command: c}
			if got := a.decide("here", act); got != wire.No {
				t.Errorf("%q: %s: %s", mode, got, c)
			}
			if why := a.why("here", act); !strings.HasPrefix(why, whyNever) {
				t.Errorf("%q: it says %q: %s", mode, why, c)
			}
		}
		if got := runIn(a, "here", "git commit -m x"); got != wire.Yes {
			t.Errorf("%q: a commit: %s", mode, got)
		}
	}
	if err := a.SetMode(wire.ModeSandbox, nil); err != nil || runIn(a, "box", "git push") != wire.Yes {
		t.Error("in the sandbox there is no sign-in to push with, so it goes", err)
	}
}

// The question about a place with sign-ins ends when a person confirms the
// setting, and not before.
func TestAClosedPlaceAsksUntilTheClick(t *testing.T) {
	a, dir, run := direct(t)
	folder(t, filepath.Dir(dir), ".ssh")
	a.keep(func(c *Config) { c.Mode = wire.ModeAuto })
	let(t, a, onward(dir)...)
	if got := []string{run("cat ~/.ssh/config"), run("cat x")}; got[0] != wire.Asks || got[1] != wire.Yes {
		t.Errorf("before: %q", got)
	}
	if err := a.SetMode(wire.ModeAuto, nil); err != nil {
		t.Fatal(err)
	}
	if got := run("cat ~/.ssh/config"); got != wire.Yes {
		t.Errorf("after: %s", got)
	}
	// The file tools keep out of it.
	if got := a.decide("s", agent.Action{What: "Read", Paths: []string{filepath.Join(filepath.Dir(dir), ".ssh", "config")}}); got != wire.No {
		t.Errorf("reading it: %s", got)
	}
}

// Folder p is only for account a, and q asks for a and b.
func TestAFolderWithARuleOfItsOwn(t *testing.T) {
	a, home := closedTo(t)
	w := filepath.Join(home, "work")
	p, q, elsewhere := filepath.Join(w, "p"), filepath.Join(w, "q"), folder(t, home, "elsewhere")
	for _, d := range []string{p, q, elsewhere} {
		put1(t, filepath.Join(d, "x.txt"), "x")
	}
	sessionOf(a, "a in p", "a", p, wire.Direct)
	sessionOf(a, "a", "a", w, wire.Direct)
	sessionOf(a, "b", "b", w, wire.Direct)
	run := func(c string) agent.Action { return agent.Action{What: wire.Run, Command: c} }
	file := func(what, dir string) agent.Action {
		return agent.Action{What: what, Paths: []string{filepath.Join(dir, "x.txt")}}
	}
	at := filepath.ToSlash(p) + "/x.txt"
	for _, x := range []struct {
		session, what string
		act           agent.Action
		want          string // go on by themselves
		first         string // ask first
	}{
		{"a in p", "a command", run("./x $(y)"), "goes", "asks"},
		{"a in p", "a file elsewhere", file(wire.Write, elsewhere), "goes", "asks"},
		{"a in p", "a file in the folder around it", file(wire.Write, w), "goes", "asks"},
		{"a in p", "a file in q", file(wire.Write, q), "asks", "asks"},
		{"b", "reading in p", file("Read", p), "refused", "refused"},
		{"b", "changing in p", file(wire.Write, p), "refused", "refused"},
		{"b", "the path of a file in p", run("cat " + at), "refused", "refused"},
		{"b", "a shorter path", run("cat p/x.txt"), "refused", "refused"},
		{"b", "after a cd", run("cd p && cat x.txt"), "refused", "refused"},
		{"b", "with another command", run("ls; git -C p status"), "refused", "refused"},
		{"b", "a script that opens it by itself", run("./reads-p.sh"), "goes", "asks"},
		{"b", "a message with the path", run(`git commit -m "` + at + `"`), "goes", "asks"},
		{"b", "q by its path", run("ls q"), "asks", "asks"},
		{"a", "reading in p", file("Read", p), "goes", "goes"},
		{"a", "changing in p", file(wire.Write, p), "goes", "goes"},
		{"a", "p by its path", run("cat p/x.txt"), "goes", "asks"},
		{"a", "q by its path", run("cat q/x.txt"), "asks", "asks"},
	} {
		for _, mode := range []string{wire.ModeAuto, wire.ModeAsk} {
			want := x.want
			if mode == wire.ModeAsk {
				want = x.first
			}
			a.SetMode(mode, nil)
			if mode == wire.ModeAsk { // a person let these sessions begin there
				let(t, a, wire.Change{Folder: w, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: w, Account: "a", What: wire.Who, To: wire.Yes}, wire.Change{Folder: w, Account: "b", What: wire.Who, To: wire.Yes})
			}
			if got := a.decide(x.session, x.act); got != answers[want] {
				t.Errorf("%s: %s, %s: %s, want %s (%s)", mode, x.session, x.what, got, want, a.why(x.session, x.act))
			}
			if mode == wire.ModeAsk {
				let(t, a, wire.Change{Folder: w, What: wire.Rules})
			}
		}
	}
}

// A folder that asks can be let go for the session, and not for good.
func TestAFolderThatAsksForTheSession(t *testing.T) {
	a, home := closedTo(t)
	w := filepath.Join(home, "work")
	q := filepath.Join(w, "q")
	put1(t, filepath.Join(q, "x.txt"), "x")
	sessionOf(a, "a", "a", w, wire.Direct)
	write := agent.Action{What: wire.Write, Paths: []string{filepath.Join(q, "x.txt")}}
	for _, act := range []agent.Action{write, {What: wire.Run, Command: "cat q/x.txt"}} {
		if got := a.kindsOf("a", act); !slices.Equal(got, []string{kinds.Folder + q}) {
			t.Errorf("it offers %q", got)
		}
		if why := a.why("a", act); !strings.Contains(why, "a rule of its own") || !strings.Contains(why, q) {
			t.Errorf("it says %q", why)
		}
	}
	if err := a.Change("me", true, false, wire.Change{Folder: w, Account: "a", What: wire.Always, Allow: kinds.Folder + q, To: wire.Yes}); err == nil {
		t.Error("for good")
	}
	a.works.change("a", func(w *work) { w.Allow = []string{"a " + kinds.Folder + q} })
	if a.decide("a", write) != wire.Yes || runIn(a, "a", "cat q/x.txt") != wire.Yes || a.decide("a", agent.Action{What: "Read", Paths: write.Paths}) != wire.Yes {
		t.Error("it asks after a yes for the session")
	}
	sessionOf(a, "other", "a", w, wire.Direct)
	if a.decide("other", write) != wire.Asks {
		t.Error("the yes counts for another session")
	}
	// A yes for the session is not more than a no that comes later.
	let(t, a, wire.Change{Folder: q, Account: "a", What: wire.Who, To: wire.No})
	if a.decide("a", write) != wire.No || runIn(a, "a", "cat q/x.txt") != wire.No {
		t.Error("the yes for the session counts after a no")
	}
}

func TestAlwaysCountsForTheProject(t *testing.T) {
	a, dir := hasAll(t)
	home := filepath.Dir(dir)
	other := project(t, "me/site", home, "site")
	a.LinkFolder(other)
	let(t, a, all(other, "c")...)
	let(t, a, all(dir, "c")...)
	a.works.change("other", func(w *work) { *w = work{Folder: other, Account: "c", Place: wire.Direct} })
	a.works.change("c", func(w *work) { *w = work{Folder: dir, Account: "c", Place: wire.Direct} })
	check := func(when, want string, sessions ...string) {
		t.Helper()
		for _, s := range sessions {
			for _, c := range []string{"gh pr merge 3 -R me/shop", "gh pr merge 3 -R ME/Shop && git status", "cd " + filepath.ToSlash(dir) + " && git push origin main", "git -C " + filepath.ToSlash(dir) + " push origin main"} {
				if got := runIn(a, s, c); got != want {
					t.Errorf("%s: %s: %s, want %s: %s", when, s, got, want, c)
				}
			}
		}
	}
	check("before", wire.Asks, "here", "copy", "c", "other")

	land := func(to string) wire.Change {
		return wire.Change{Folder: dir, What: wire.Always, Allow: "land me/shop", To: to}
	}
	if err := a.Change("phone", false, false, land(wire.Yes)); err != errWider {
		t.Errorf("from a phone: %v", err)
	}
	mine := land(wire.Yes)
	mine.Account = "o"
	if err := a.Change("me", true, false, mine); err == nil {
		t.Error("for one account")
	}
	if err := a.Change("me", true, false, wire.Change{Folder: dir, What: wire.Always, Allow: kinds.Any, To: wire.Yes}); err == nil {
		t.Error("all commands for all accounts")
	}
	if got := a.call("here", "", "propose_setup", []byte(`{"reason":"x","changes":[{"what":"always","allow":"land me/shop","to":"yes"}]}`)); got.OK || rights.Lands(a.Config().Folders, "me/shop") {
		t.Errorf("an agent did it: %s", got.Text)
	}
	let(t, a, land(wire.Yes))
	if h := strings.Join(a.History(1)[0].Text, "\n"); !strings.Contains(h, "every account may always, without a question: merge, and push to the main branch, in me/shop") {
		t.Errorf("the history says %q", h)
	}
	check("after always", wire.Yes, "here", "copy", "c", "other")
	for command, want := range map[string]string{
		"gh pr merge 3 -R me/site": wire.Asks, "gh pr merge 3 && gh pr merge 3 -R me/site": wire.Asks, "git push origin main && npm publish": wire.Asks, "git push --mirror": wire.Asks, "git push": wire.Yes,
		// What cannot be named does not count as this project.
		"git push elsewhere main": wire.Asks, "git push https://gitlab.example.com/me/shop.git main": wire.Asks, "cd $X && gh pr merge 3": wire.Asks, "GH_REPO=me/site gh pr merge 3": wire.Asks,
	} {
		if got := runIn(a, "here", command); got != want {
			t.Errorf("after always: %s, want %s: %s", got, want, command)
		}
	}
	if got := runIn(a, "other", "git push origin main"); got != wire.Asks {
		t.Errorf("another project: %s", got)
	}
	// Rules of its own do not make a second one, so it can be taken back.
	inner := folder(t, dir, "inner")
	a.LinkFolder(inner)
	if err := a.Change("phone", false, false, land(wire.No)); err != nil {
		t.Fatal(err)
	}
	check("taken back on a phone", wire.Asks, "here", "copy", "c", "other")
	let(t, a, land(wire.Yes))
	a.narrow(wire.Cut{N: 7, By: "phone", Folder: "work", What: wire.Always, Allow: "land me/shop", To: wire.No})
	check("taken back by the server", wire.Asks, "here")

	// For one session it counts in that one.
	a.works.change("here", func(w *work) { w.Allow = []string{"o land me/shop"} })
	check("for the session", wire.Yes, "here")
	check("for another session", wire.Asks, "copy")
}

// A question names the project of the merge or the push itself, and Always counts
// only for that one, however the command names it.
func TestEachProjectOfACommand(t *testing.T) {
	a, dir := hasAll(t)
	site := project(t, "me/site", filepath.Dir(dir), "site")
	a.LinkFolder(site)
	let(t, a, all(site, "o")...)
	to, back := filepath.ToSlash(site), filepath.ToSlash(filepath.Join(dir, ".workmate", "one"))
	const text = "https://github.com/me/site/pull/3"
	asks := func(when, session, command string, want ...string) {
		t.Helper()
		act := agent.Action{What: wire.Run, Command: command, Now: begins(a, session)}
		if got := a.decide(session, act); got != wire.Asks {
			t.Errorf("%s: %s: %s", when, got, command)
		} else if got := a.kindsOf(session, act); !slices.Equal(got, want) {
			t.Errorf("%s: it offers %q, want %q: %s", when, got, want, command)
		}
	}
	goes := func(when, session, command string) {
		t.Helper()
		if got := runIn(a, session, command); got != wire.Yes {
			t.Errorf("%s: %s: %s", when, got, command)
		}
	}
	for _, c := range []string{"gh pr merge 3 --body " + text, "gh pr merge 3 -R me/shop -t " + text, "gh pr merge https://github.com/me/shop/pull/3 -b " + text, "gh pr merge 3 -sR me/shop", "(cd " + to + " && git status); gh pr merge 3"} {
		asks("a merge", "here", c, "land me/shop")
	}
	asks("two merges", "here", "gh pr merge 3; cd "+to+"; gh pr merge 3", "land me/shop", "land me/site")
	asks("in a loop", "here", "for r in shop site; do gh pr merge 3 -R me/$r; done", "land me/shop", "land me/site")
	asks("the branch of another", "copy", "git switch -c y && git -C "+to+" push", "land me/site")
	asks("the branch of another", "here", "git -C "+to+" switch -c y && git push", "land me/shop")
	asks("back again", "here", "cd "+to+" && git switch -c y && git push && cd "+filepath.ToSlash(dir)+" && git push", "land me/shop")
	asks("each in turn", "copy", "for r in "+to+" "+back+"; do git -C $r push; done", "land me/site")
	// These asked because of the branch of the other one.
	goes("the main branch of another", "copy", "git -C "+to+" switch main && git push")
	goes("back again", "copy", "cd "+to+" && git switch main && cd "+back+" && git push")
	goes("in a shell of its own", "copy", "(cd "+to+" && git status); git push")

	let(t, a, wire.Change{Folder: dir, What: wire.Always, Allow: "land me/site", To: wire.Yes})
	goes("after always", "here", "gh pr merge 3 -R me/site")
	goes("after always", "here", "gh pr merge "+text)
	for _, c := range []string{"gh pr merge 3 -b " + text, "gh pr merge 3 -R me/shop -b " + text, "gh pr merge 3 -R me/shop -t '-R me/site'"} {
		asks("after always for the other", "here", c, "land me/shop")
	}
	asks("after always for the other", "here", "gh pr merge 3 -R me/shop; gh pr merge 3 -R me/site", "land me/shop")
	for _, c := range []string{"gh pr merge 3 -R example.com/me/site", "gh pr merge https://example.com/me/site/pull/3", "gh pr merge " + text + " -R me/shop", "gh pr merge $(cat x) -R me/site"} {
		asks("it cannot be told", "here", c)
	}

	// What may not have run does not count as done, whatever the last step says.
	for _, c := range []string{"f() { pushd " + to + "; git pull || return 1; popd; }; f; git push", "pushd " + to + "; pushd ../gone; popd; gh pr merge 3", "sync() { git switch main; }; cd " + to + "; sync; git push", "cd \"$X/..\"; git push"} {
		asks("it may not have run", "copy", c)
	}
	asks("it may not have run", "copy", "git switch main; ls x && git switch -c y; git -C "+to+" switch main; git push", "land me/shop")
	for _, c := range []string{"function Sync { git switch main }; cd " + to + "; Sync; git push", "foreach ($i in 1, 2) { git switch main; cd " + to + " }; git push", "gh pr merge 3 --body \"see `\" -R me/site\"", "try { Push-Location " + to + "; git pull; Pop-Location } catch { }; git push"} {
		if got := a.decide("copy", agent.Action{What: wire.Run, Command: c, Power: true, Now: begins(a, "copy")}); got != wire.Asks {
			t.Errorf("it may not have run: %s: %s", got, c)
		}
	}
	goes("the branch of now", "copy", "git push -u origin HEAD")
	if got := a.decide("copy", agent.Action{What: wire.Run, Command: "git push -u origin (git branch --show-current)", Power: true, Now: begins(a, "copy")}); got != wire.Yes {
		t.Errorf("the branch of now in PowerShell: %s", got)
	}

	// Where pushing is never allowed, nobody can approve it either.
	let(t, a, wire.Change{Folder: site, Account: "o", What: wire.Push, To: wire.No})
	for _, x := range []struct {
		power bool
		list  []string
	}{
		{false, []string{"cd ../../../site; git push", "for i in 1 2; do git switch -c b; cd ../../../site; done; git push", "while ls x; do git switch -c b; cd ../../../site; done; git push", "go() { cd ../../../site; }; cd web; go; git push", "put() { git push; }; cd ../../../site; put", "cd ../../../site; pushd web; popd; git push"}},
		{true, []string{"foreach ($i in 1, 2) { git switch -c b; cd ../../../site }; git push", "cmd /c 'for /L %i in (1,1,2) do (git switch -c b & cd ../../../site) & git push'", "function Go { cd ../../../site }; cd web; Go; git push", "function Put { git push }; cd ../../../site; Put", "cd ../../../site; Push-Location web; Pop-Location; git push"}},
	} {
		for _, c := range x.list {
			if got := a.decide("copy", agent.Action{What: wire.Run, Command: c, Power: x.power, Now: begins(a, "copy")}); got != wire.No {
				t.Errorf("pushing is never allowed there: %s: %s", got, c)
			}
		}
	}
	goes("nothing is pushed there", "copy", "git push; pushd ../../../site; ls; popd")
}

func TestTheMainBranch(t *testing.T) {
	a, dir := hasAll(t)
	gitIn(t, dir, "branch", "x")
	gitIn(t, dir, "tag", "autumn")
	check := func(when string, want map[string]string) {
		t.Helper()
		for c, want := range want {
			if got := runIn(a, "copy", c); got != want {
				t.Errorf("%s: %s, want %s: %s", when, got, want, c)
			}
		}
	}
	check("without origin/HEAD", map[string]string{"git push origin master": wire.Asks, "git push origin develop": wire.Yes, "git push origin autumn": wire.Asks, "git switch x && git push": wire.Yes, "git switch main && git push": wire.Asks, "git checkout file.txt && git push": wire.Yes, "git push origin $B": wire.Asks, "git push origin $(git branch --show-current)": wire.Yes, "git switch main && git push origin $(git branch --show-current)": wire.Asks, "git push origin $(cat x)": wire.Asks})
	gitIn(t, dir, "update-ref", "refs/remotes/origin/develop", "HEAD")
	gitIn(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/develop")
	check("with origin/HEAD", map[string]string{"git push origin main": wire.Yes, "git push origin develop": wire.Asks, "git push": wire.Yes})
	gitIn(t, dir, "config", "push.default", "upstream")
	gitIn(t, dir, "branch", "-q", "--set-upstream-to=origin/develop", "workmate/abc")
	check("a branch that pushes to it", map[string]string{"git push": wire.Asks, "git push origin workmate/abc": wire.Asks, "git push origin HEAD": wire.Yes, `git push -u origin "$(git branch --show-current)"`: wire.Asks})
}

// What git does not say asks: a push may reach the main branch, or be of a tag.
func TestWhatGitDoesNotSayAsks(t *testing.T) {
	a, dir := hasAll(t)
	gitIn(t, dir, "branch", "x")
	gitIn(t, dir, "tag", "autumn")
	gitIn(t, dir, "update-ref", "refs/remotes/origin/trunk", "HEAD")
	gitIn(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	gitIn(t, dir, "remote", "add", "fork", "https://github.com/me/fork.git")
	home := filepath.Dir(dir)
	folder(t, home, "plain")
	const unsure = whyRelease + ": git did not say whether "
	asks := func(t *testing.T, command, why string, offers ...string) {
		t.Helper()
		act := agent.Action{What: wire.Run, Command: command, Now: begins(a, "copy")}
		if got := a.decide("copy", act); got != wire.Asks {
			t.Errorf("%s: %s", got, command)
		} else if got := a.why("copy", act); !strings.HasPrefix(got, why) {
			t.Errorf("it says %q, want %q: %s", got, why, command)
		} else if got := a.kindsOf("copy", act); !slices.Equal(got, offers) {
			t.Errorf("it offers %q, want %q: %s", got, offers, command)
		}
	}
	goes := func(t *testing.T, commands ...string) {
		t.Helper()
		for _, c := range commands {
			if got := runIn(a, "copy", c); got != wire.Yes {
				t.Errorf("%s: %s", got, c)
			}
		}
	}
	always := func(t *testing.T, project, to string) {
		t.Helper()
		let(t, a, wire.Change{Folder: dir, What: wire.Always, Allow: kinds.Land + project, To: to})
	}
	known := func(t *testing.T) {
		t.Helper()
		asks(t, "git push origin trunk", whyLand, "land me/shop")
		asks(t, "git push origin autumn", whyRelease+": the tag autumn")
		goes(t, "git push origin x", "git push", "git push https://github.com/me/shop x")
	}
	known(t)

	// Also after Always for the project, because then it is not known which that is.
	always(t, "me/shop", wire.Yes)
	t.Run("no time left", func(t *testing.T) {
		long := longSeen
		defer func() { longSeen = long }()
		longSeen = -1
		asks(t, "git push origin trunk", unsure+"trunk is a tag")
		asks(t, "git push origin autumn", unsure+"autumn is a tag")
		asks(t, "git push", whyLand)
		asks(t, "git push origin HEAD", whyLand)
	})
	t.Run("git refuses the repository", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
		asks(t, "git push origin trunk", unsure+"trunk is a tag")
		asks(t, "git push origin autumn", unsure+"autumn is a tag")
		asks(t, "git push", whyLand)
	})
	at := filepath.ToSlash(home)
	for when, before := range map[string]string{
		"the command makes the folder": "git clone https://github.com/me/shop " + at + "/new && cd " + at + "/new && ", "the folder cannot be told": "cd $X && ", "no repository": "cd " + at + "/plain && ",
	} {
		t.Run(when, func(t *testing.T) {
			asks(t, before+"git push origin trunk", unsure+"trunk is a tag")
			asks(t, before+"git push origin autumn", unsure+"autumn is a tag")
			asks(t, before+"git push", whyLand)
		})
	}
	always(t, "me/shop", wire.No)
	known(t)

	// Of another remote only a branch is known, and not whether it is the main one.
	gitIn(t, dir, "update-ref", "refs/remotes/fork/stable", "HEAD")
	asks(t, "git push fork stable", whyLand, "land me/fork")
	asks(t, "git push fork autumn", whyRelease+": the tag autumn")
	always(t, "me/fork", wire.Yes)
	goes(t, "git push fork stable")
	asks(t, "git push fork autumn", whyRelease+": the tag autumn")
	always(t, "me/fork", wire.No)
	gitIn(t, dir, "symbolic-ref", "refs/remotes/fork/HEAD", "refs/remotes/fork/stable")
	asks(t, "git push fork stable", whyLand, "land me/fork")
	asks(t, "git push fork trunk", whyLand, "land me/fork")
	goes(t, "git push fork x")
	known(t)
}

// A project that is not at GitHub goes by its address, or by its folder.
func TestAProjectThatIsNotAtGitHub(t *testing.T) {
	a, dir := hasAll(t)
	for remote, kind := range map[string]string{"https://me:plum@gitlab.example.com/me/shop.git": "land https://gitlab.example.com/me/shop", "git@example.com:me/shop.git": "land example.com:me/shop", "../bare/shop.git": "/bare/shop"} {
		gitIn(t, dir, "remote", "set-url", "origin", remote)
		push := agent.Action{What: wire.Run, Command: "git push origin main"}
		got := a.kindsOf("here", push)
		if len(got) != 1 || !strings.HasPrefix(got[0], "land ") || !strings.HasSuffix(got[0], kind) {
			t.Fatalf("%s: it offers %q", remote, got)
		}
		kind = got[0] // with the whole path
		if got := runIn(a, "here", "git push origin x"); got != wire.Yes {
			t.Errorf("%s: another branch: %s", remote, got)
		}
		for _, to := range []string{wire.No, wire.Yes, wire.No} {
			let(t, a, wire.Change{Folder: dir, What: wire.Always, Allow: kind, To: to})
			want := wire.Asks
			if to == wire.Yes {
				want = wire.Yes
			}
			for _, c := range []string{"git push origin main", "git push " + remote + " main"} {
				if got := runIn(a, "here", c); got != want {
					t.Errorf("%s: always %s: %s: %s", remote, to, got, c)
				}
			}
			if got := runIn(a, "here", "git push https://github.com/me/shop main"); got != wire.Asks {
				t.Errorf("%s: always %s: at GitHub: %s", remote, to, got)
			}
		}
	}
}

// The file tools, and the tool of Workmate to read.
func TestTheFolderOfASessionIsNotOutside(t *testing.T) {
	a, dir := hasAll(t)
	home := filepath.Dir(dir)
	files := map[string]string{}
	for name, at := range map[string]string{"plain": slash(dir, "x.txt"), "ignored": slash(dir, ".env"), "asks": slash(dir, "careful", "x.txt"), "refuses": slash(dir, "shut", "deeper", "x.txt"), "elsewhere": slash(home, "elsewhere", "x.txt"), "refuses elsewhere": slash(home, "never", "x.txt"), "a sign-in": slash(home, ".ssh", "id"), "beside it": slash(home, "work2", "x.txt")} {
		files[name] = put1(t, filepath.FromSlash(at), "plum")
	}
	for path, to := range map[string]string{filepath.Join(dir, "careful"): wire.Asks, filepath.Join(dir, "shut"): wire.No, filepath.Join(home, "never"): wire.No} {
		a.LinkFolder(path)
		let(t, a, wire.Change{Folder: path, Account: "o", What: wire.Who, To: to})
	}
	if runtime.GOOS != "windows" {
		os.Symlink(filepath.Join(home, "elsewhere"), filepath.Join(dir, "link"))
		files["through a link"] = slash(dir, "link", "x.txt")
	}
	reads := func(session, path string) string {
		in, _ := json.Marshal(map[string]string{"path": filepath.FromSlash(path), "reason": "x"})
		got := a.call(session, "", "read_outside", in)
		text, ok := got.Text, got.OK
		switch {
		case ok && text == "plum":
			return "goes"
		case strings.Contains(text, "did not allow"): // there is nobody to ask
			return "asks"
		case strings.Contains(text, "may never") || strings.Contains(text, "stays closed"):
			return "refused"
		}
		return text
	}
	for name, want := range map[string][4]string{ // read_outside in the sandbox; and directly read_outside, reading and writing
		"plain": {"goes", "goes", "goes", "goes"}, "ignored": {"goes", "goes", "goes", "goes"}, "elsewhere": {"asks", "goes", "goes", "goes"}, "beside it": {"asks", "goes", "goes", "goes"}, "through a link": {"asks", "goes", "goes", "goes"},
		"asks": {"asks", "asks", "refused", "asks"}, "refuses": {"refused", "refused", "refused", "refused"}, "refuses elsewhere": {"refused", "refused", "refused", "refused"}, "a sign-in": {"refused", "refused", "refused", "refused"},
	} {
		path := files[name]
		if path == "" {
			continue
		}
		if got := reads("box", path); got != want[0] {
			t.Errorf("the sandbox reads %s: %s, want %s", name, got, want[0])
		}
		for _, s := range []string{"here", "copy"} {
			if got := reads(s, path); got != want[1] {
				t.Errorf("%s: read_outside of %s: %s, want %s", s, name, got, want[1])
			}
			for i, what := range []string{"Read", wire.Write} {
				if got := a.decide(s, agent.Action{What: what, Paths: []string{filepath.FromSlash(path)}}); got != answers[want[2+i]] {
					t.Errorf("%s: %s of %s: %s, want %s", s, what, name, got, want[2+i])
				}
			}
		}
	}
	if w := a.works.get("box"); w.Out != "" || len(w.Reads) > 0 {
		t.Errorf("that counts as leaving: %+v", w)
	}
	// A place with sign-ins in the linked folder itself is closed too.
	a.keep(func(c *Config) { c.Accounts[0].Dir = folder(t, dir, "seat") })
	if got := reads("box", put1(t, filepath.Join(dir, "seat", "x.txt"), "plum")); got != "refused" {
		t.Errorf("a sign-in in the folder: %s", got)
	}
	if got := a.decide("copy", agent.Action{What: wire.Write, Paths: []string{filepath.Join(dir, "seat", "x.txt")}}); got != wire.No {
		t.Errorf("writing a sign-in in the folder: %s", got)
	}
}

// A push follows the rights of the linked folder where it runs.
func TestAPushInAnotherFolder(t *testing.T) {
	a, dir := hasAll(t)
	other := project(t, "me/site", filepath.Dir(dir), "site")
	a.LinkFolder(other)
	let(t, a, all(other, "o")...)
	for level, c := range map[string]wire.Change{
		wire.Yes: {}, wire.Asks: {Account: "o", What: wire.Push, To: wire.Asks}, wire.No: {Account: "o", What: wire.Push, To: wire.No},
		"never there": {Account: "o", What: wire.Who, To: wire.No}, "only here": {What: wire.Local, To: wire.Yes},
	} {
		want := level
		let(t, a, append(all(other, "o"), wire.Change{Folder: other, What: wire.Local, To: wire.No})...)
		if c.What != "" {
			c.Folder = other
			let(t, a, c)
		}
		if len(level) > 3 {
			want = wire.No
		}
		for _, c := range []string{"cd " + filepath.ToSlash(other) + " && git push origin x", "git -C ../site push origin x"} {
			if got := runIn(a, "here", c); got != want {
				t.Errorf("%s: %s: %s", level, got, c)
			}
		}
		if got := runIn(a, "here", "git push origin x"); got != wire.Yes {
			t.Errorf("%s: its own folder: %s", level, got)
		}
	}
}

// Whoever lacks one part does not go on.
func TestWithoutOnePartItAsks(t *testing.T) {
	a, dir := hasAll(t)
	secret := put1(t, filepath.Join(dir, "x.txt"), "plum")
	for name, x := range map[string]struct {
		off  wire.Change
		want string
	}{
		"auto mode":      {always(dir, kinds.Auto, wire.No), wire.Asks},
		"all commands":   {always(dir, kinds.Any, wire.No), wire.Asks},
		"the internet":   {wire.Change{Folder: dir, Account: "o", What: wire.Net, To: wire.Asks}, wire.Asks},
		"pushing":        {wire.Change{Folder: dir, Account: "o", What: wire.Push, To: wire.Asks}, wire.Asks},
		"commands":       {wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.Asks}, wire.Asks},
		"changing files": {wire.Change{Folder: dir, Account: "o", What: wire.Write, To: wire.Asks}, wire.Asks},
		"direct work":    {wire.Change{Folder: dir, What: wire.Direct, To: wire.No}, wire.No},
	} {
		let(t, a, all(dir, "o")...)
		if !a.hasAll(a.works.get("box")) {
			t.Fatal("it does not have it all")
		}
		let(t, a, x.off)
		for _, c := range []string{"git status", "npm publish", "gh pr merge 3"} {
			if got := runIn(a, "here", c); got != x.want {
				t.Errorf("without %s: %s, want %s: %s", name, got, x.want, c)
			}
		}
		if a.hasAll(a.works.get("box")) {
			t.Errorf("without %s it still has it all", name)
		}
		in, _ := json.Marshal(map[string]string{"path": filepath.FromSlash(secret), "reason": "x"})
		if got := a.call("box", "", "read_outside", in); got.OK {
			t.Errorf("without %s the sandbox reads the folder: %s", name, got.Text)
		}
		if got := runIn(a, "box", "npm publish"); got == wire.Asks && x.off.What != wire.Run && x.off.What != wire.Write && name != "auto mode" {
			t.Errorf("without %s the sandbox asks for a release", name)
		}
	}
	// A model that came later asks first, so it does not have it all.
	let(t, a, all(dir, "o")...)
	a.keep(func(c *Config) { c.Folders[0].Known = map[string][]string{"o": {"m-1"}} })
	a.works.change("box", func(w *work) { w.Real = "m-2" })
	in, _ := json.Marshal(map[string]string{"path": filepath.FromSlash(secret), "reason": "x"})
	if got := a.call("box", "", "read_outside", in); got.OK {
		t.Errorf("a model that came later reads the folder: %s", got.Text)
	}
}

// The tool to merge asks until a person says that this may always go on there.
func TestTheMergeToolGoesByTheProject(t *testing.T) {
	a, dir := hasAll(t)
	inner := folder(t, dir, "inner")
	a.LinkFolder(inner)
	let(t, a, all(inner, "o")...)
	merged, where, sha := 0, dir, "abc"
	looks := 0
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/app/lead":
			json.NewEncoder(w).Encode(wire.SupervisorAnswer{Folder: where})
		case r.Method == http.MethodPut:
			merged++
			io.WriteString(w, `{"merged":true}`)
		case r.URL.Path == "/repos/me/shop/pulls/7":
			looks++
			now := sha
			if sha == "moves" && looks%2 == 0 {
				now = "other"
			}
			io.WriteString(w, `{"title":"x","state":"open","head":{"ref":"x","sha":"`+now+`"},"base":{"ref":"main"}}`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	defer hs.Close()
	a.opt.Client = hs.Client()
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(hs.URL, "http://") })
	a.opt.GitHub = &github.Client{URL: hs.URL, Token: func(context.Context) (string, error) { return "x", nil }}
	land := wire.Change{Folder: dir, What: wire.Always, Allow: "land me/shop", To: wire.Yes}
	for _, x := range []struct {
		what   string
		change []wire.Change
		in     string
		moves  bool
		says   string
	}{
		{what: "before always", in: dir, says: "did not approve"},
		{what: "always for another project", change: []wire.Change{{Folder: dir, What: wire.Always, Allow: "land me/site", To: wire.Yes}}, in: dir, says: "did not approve"},
		{what: "after always", change: []wire.Change{land}, in: dir, says: "Merged"},
		{what: "it changed meanwhile", in: dir, moves: true, says: "changed in the meantime"},
		{what: "a folder in it", in: inner, says: "Merged"},
		{what: "where pushing asks", change: []wire.Change{{Folder: inner, Account: "o", What: wire.Push, To: wire.Asks}}, in: inner, says: "did not approve"},
		{what: "where pushing is never", change: []wire.Change{{Folder: inner, Account: "o", What: wire.Push, To: wire.No}}, in: inner, says: "may not push"},
		{what: "a folder that refuses", change: []wire.Change{{Folder: inner, Account: "o", What: wire.Push, To: wire.Yes}, {Folder: inner, Account: "o", What: wire.Who, To: wire.No}}, in: inner, says: "may not push"},
	} {
		let(t, a, x.change...)
		if where, sha = x.in, "abc"; x.moves {
			sha = "moves"
		}
		for _, s := range []string{"here", "box"} {
			a.works.change(s, func(w *work) { w.Role = wire.Coordinator })
			merged, looks = 0, 0
			text, ok := a.merge(s, json.RawMessage(`{"repo":"me/shop","number":7}`))
			if goes := x.says == "Merged"; !strings.Contains(text, x.says) || ok != goes || (merged == 1) != goes {
				t.Errorf("%s, %s: %s, merged %d", x.what, s, text, merged)
			}
		}
	}
}
