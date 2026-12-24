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

func runIn(a *App, session, command string) string {
	return a.decide(session, agent.Action{What: wire.Run, Command: command})
}

func TestWhoHasItAllGoesOn(t *testing.T) {
	a, dir := hasAll(t)
	folder(t, filepath.Dir(dir), ".ssh")
	let(t, a, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes})
	a.works.change("asks", func(w *work) { *w = work{Folder: dir, Account: "c", Place: wire.Direct} })
	n := 0
	for _, line := range strings.Split(strings.ReplaceAll(modes, "\r\n", "\n"), "\n") {
		says, command, ok := strings.Cut(line, " | ")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		n++
		want := strings.Fields(says)
		for session, i := range map[string]int{"here": 0, "copy": 0, "asks": 1, "box": 2} {
			act := agent.Action{What: wire.Run, Command: command}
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
	if n < 40 {
		t.Errorf("only %d commands", n)
	}
	// It depends on where the session is: a push that names nothing.
	for _, c := range []string{"git push", "git push origin HEAD", "git push -u origin HEAD", "git add . && git commit -m x && git push", `git push -u origin "$(git branch --show-current)"`, "git push origin $(git rev-parse --abbrev-ref HEAD)", `B=$(git branch --show-current) && git push -u origin "$B"`} {
		if here, copy := runIn(a, "here", c), runIn(a, "copy", c); here != wire.Asks || copy != wire.Yes {
			t.Errorf("%s: on main %s, in a copy %s", c, here, copy)
		}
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
	if got := a.call("here", "propose_setup", []byte(`{"reason":"x","changes":[{"what":"always","allow":"land me/shop","to":"yes"}]}`)); got.OK || rights.Lands(a.Config().Folders, "me/shop") {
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
	check("a branch that pushes to it", map[string]string{"git push": wire.Asks, "git push origin workmate/abc": wire.Yes, "git push origin HEAD": wire.Yes, `git push -u origin "$(git branch --show-current)"`: wire.Yes})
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
		got := a.call(session, "read_outside", in)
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

// Whoever lacks one part keeps what there was, and nobody gets more.
func TestWithoutOnePartNothingChanges(t *testing.T) {
	a, dir := hasAll(t)
	secret := put1(t, filepath.Join(dir, "x.txt"), "plum")
	for name, x := range map[string]struct {
		off                     wire.Change
		status, publish, merges string
	}{
		"auto mode":      {always(dir, kinds.Auto, wire.No), wire.Yes, wire.Yes, wire.Yes},
		"all commands":   {always(dir, kinds.Any, wire.No), wire.Yes, wire.Asks, wire.Asks},
		"the internet":   {wire.Change{Folder: dir, Account: "o", What: wire.Net, To: wire.Asks}, wire.Yes, wire.Yes, wire.Yes},
		"pushing":        {wire.Change{Folder: dir, Account: "o", What: wire.Push, To: wire.Asks}, wire.Yes, wire.Yes, wire.Asks},
		"commands":       {wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.Asks}, wire.Yes, wire.Asks, wire.Asks},
		"changing files": {wire.Change{Folder: dir, Account: "o", What: wire.Write, To: wire.Asks}, wire.Yes, wire.Asks, wire.Asks},
		"direct work":    {wire.Change{Folder: dir, What: wire.Direct, To: wire.No}, wire.No, wire.No, wire.No},
	} {
		let(t, a, all(dir, "o")...)
		if !a.hasAll(a.works.get("box")) {
			t.Fatal("it does not have it all")
		}
		let(t, a, x.off)
		for c, want := range map[string]string{"git status": x.status, "npm publish": x.publish, "gh pr merge 3": x.merges} {
			if got := runIn(a, "here", c); got != want {
				t.Errorf("without %s: %s, want %s: %s", name, got, want, c)
			}
		}
		if a.hasAll(a.works.get("box")) {
			t.Errorf("without %s it still has it all", name)
		}
		in, _ := json.Marshal(map[string]string{"path": filepath.FromSlash(secret), "reason": "x"})
		if got := a.call("box", "read_outside", in); got.OK {
			t.Errorf("without %s the sandbox reads the folder: %s", name, got.Text)
		}
		if got := runIn(a, "box", "npm publish"); got == wire.Asks && x.off.What != wire.Run && x.off.What != wire.Write {
			t.Errorf("without %s the sandbox asks for a release", name)
		}
	}
	// A model that came later asks first, so it does not have it all.
	let(t, a, all(dir, "o")...)
	a.keep(func(c *Config) { c.Folders[0].Known = map[string][]string{"o": {"m-1"}} })
	if a.works.change("here", func(w *work) { w.Real = "m-2" }); a.hasAll(a.works.get("here")) {
		t.Error("a model that came later")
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
			json.NewEncoder(w).Encode(wire.Led{Folder: where})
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
			merged, looks = 0, 0
			text, ok := a.merge(s, json.RawMessage(`{"repo":"me/shop","number":7}`))
			if goes := x.says == "Merged"; !strings.Contains(text, x.says) || ok != goes || (merged == 1) != goes {
				t.Errorf("%s, %s: %s, merged %d", x.what, s, text, merged)
			}
		}
	}
}

// What a session asks of its own computer goes by the same.
func TestTheUseOfItsOwnComputerAsksForTheSame(t *testing.T) {
	for _, place := range []string{wire.Direct, wire.Sandbox} {
		s, dir := leaver(t, place)
		gitIn(t, dir, "init", "-q", "-b", "main")
		gitIn(t, dir, "remote", "add", "origin", "https://github.com/me/shop.git")
		let(t, s.a, all(dir, "o")...)
		s.a.works.change("s", func(w *work) { w.Out = "o m-1" })
		s.yes = false // nothing runs that asks
		asks := func(command string) bool {
			s.asked = nil
			s.step(t, wire.FarRun, dir, command, true)
			return len(s.asked) > 0
		}
		for command, want := range map[string]bool{"echo hi": false, "true # npm publish": false, "true || npm publish": true, "true || gh pr merge 3": true, "true || git push origin main": true, "true || git push origin x": false} {
			if got := asks(command); got != want {
				t.Errorf("%s: %q asks: %v", place, command, got)
			}
		}
		let(t, s.a, wire.Change{Folder: dir, What: wire.Always, Allow: "land me/shop", To: wire.Yes})
		if asks("true || gh pr merge 3") {
			t.Errorf("%s: a merge asks after always", place)
		}
	}
}
