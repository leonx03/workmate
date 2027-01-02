package app

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// direct gives a session directly on the computer, where commands may run.
func direct(t *testing.T) (a *App, dir string, run func(command string) string) {
	a, home := newApp(t)
	dir = folder(t, home, "work")
	a.LinkFolder(dir)
	if err := a.Change("me", true, false, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: dir, Account: "o", What: wire.Who, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	a.works.change("s", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Direct} })
	return a, dir, func(command string) string {
		return a.decide("s", agent.Action{What: wire.Run, Command: command})
	}
}

func always(dir, kind, to string) wire.Change {
	return wire.Change{Folder: dir, Account: "o", What: wire.Always, Allow: kind, To: to}
}

// onward lets commands of the account go on by themselves in a folder.
func onward(dir string) (out []wire.Change) {
	for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
		out = append(out, wire.Change{Folder: dir, Account: "o", What: what, To: wire.Yes})
	}
	return append(out, always(dir, kinds.Auto, wire.Yes))
}

func TestAKindIsApprovedForGood(t *testing.T) {
	a, dir, run := direct(t)
	if got := run("git fetch"); got != wire.Asks {
		t.Fatal(got)
	}
	if err := a.Change("phone", false, false, always(dir, "run git fetch", wire.Yes)); err != errWider {
		t.Errorf("from a phone: %v", err)
	}
	if err := a.Change("me", true, false, always(dir, "run git fetch", wire.Yes)); err != nil {
		t.Fatal(err)
	}
	secret := folder(t, filepath.Dir(dir), ".ssh")
	os.WriteFile(filepath.Join(secret, "id"), nil, 0o600)
	for command, want := range map[string]string{
		"git fetch origin":                 wire.Yes,
		"cd sub && git fetch":              wire.Yes,
		"git fetch && git status":          wire.Asks,
		"git fetch; $(x)":                  wire.Asks,
		"git fetch /etc/other":             wire.Asks,
		"git fetch " + slash(secret, "id"): wire.Asks,
		"git push":                         wire.Asks,
	} {
		if got := run(command); got != want {
			t.Errorf("%s: %s, want %s", command, got, want)
		}
	}
	if text := strings.Join(a.History(1)[0].Text, "\n"); !strings.Contains(text, "commands that begin with git fetch") {
		t.Errorf("the history says %q", text)
	}
	// Another account did not get it, and neither did another session of it elsewhere.
	a.works.change("s", func(w *work) { w.Account = "c" })
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes})
	if got := run("git fetch"); got != wire.Asks {
		t.Errorf("another account: %s", got)
	}
	a.works.change("s", func(w *work) { w.Account = "o" })
	// Commands on no is no, whatever was approved.
	a.Change("phone", false, false, wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.No})
	if got := run("git fetch"); got != wire.No {
		t.Errorf("after no: %s", got)
	}
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.Yes})
	// Taking it back is possible from everywhere.
	if err := a.Change("phone", false, false, always(dir, "run git fetch", wire.No)); err != nil {
		t.Fatal(err)
	}
	if got := run("git fetch"); got != wire.Asks {
		t.Errorf("taken back: %s", got)
	}
}

func slash(p ...string) string { return filepath.ToSlash(filepath.Join(p...)) }

func TestAllCommandsWithoutAQuestion(t *testing.T) {
	a, dir, run := direct(t)
	home := filepath.Dir(dir)
	folder(t, home, ".ssh")
	if err := a.Change("me", true, false, append(onward(dir), always(dir, kinds.Any, wire.Yes))...); err != nil {
		t.Fatal(err)
	}
	for command, want := range map[string]string{
		"./anything $(x)":               wire.Yes,
		"gh pr merge 3":                 wire.Asks,
		"git push":                      wire.Asks,
		"gh pr view 3 --json mergeable": wire.Yes,
		"cat ~/.ssh/id":                 wire.Yes,
		"cat " + slash(home, ".ssh/x"):  wire.Yes,
	} {
		if got := run(command); got != want {
			t.Errorf("%s: %s, want %s", command, got, want)
		}
	}
	// It does not make more of the rights than they are.
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.Asks})
	if got := run("ls $x"); got != wire.Asks {
		t.Errorf("with commands on ask: %s", got)
	}
}

func TestAKindForASession(t *testing.T) {
	a, dir, run := direct(t)
	a.works.change("s", func(w *work) { w.Allow = []string{"o run ls", "o write"} })
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "o", What: wire.Write, To: wire.Asks})
	if got := run("ls -l"); got != wire.Yes {
		t.Errorf("approved for the session: %s", got)
	}
	inner := folder(t, dir, "client")
	a.LinkFolder(inner)
	for path, want := range map[string]string{filepath.Join(dir, "x"): wire.Yes, filepath.Join(filepath.Dir(dir), "x"): wire.Asks, filepath.Join(inner, "x"): wire.Asks, filepath.Join(dir, ".git", "hooks", "x"): wire.Asks} {
		if got := a.decide("s", agent.Action{What: wire.Write, Paths: []string{path}}); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
	a.works.change("s2", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Direct} })
	if got := a.decide("s2", agent.Action{What: wire.Run, Command: "ls"}); got != wire.Asks {
		t.Errorf("another session: %s", got)
	}
	// Only an open question has kinds to approve, whatever the server says.
	if err := a.allow("s2", "made-up", wire.ThisSession); err == nil || len(a.works.get("s2").Allow) > 0 {
		t.Errorf("without a question: %v", err)
	}
}

// Links to elsewhere do not count as the folder.
func TestAKindStopsAtALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs the right to make links")
	}
	a, dir, _ := direct(t)
	os.Symlink("/etc", filepath.Join(dir, "link"))
	if got := a.kindsOf("s", agent.Action{What: wire.Run, Command: "cat link/passwd"}); got != nil {
		t.Errorf("%q", got)
	}
	if got := a.kindsOf("s", agent.Action{What: wire.Run, Command: "cat x"}); !slices.Equal(got, []string{"run cat"}) {
		t.Errorf("%q", got)
	}
}

func TestTheInternetByKind(t *testing.T) {
	a, dir, _ := direct(t)
	read := agent.Action{What: wire.Net, URL: "https://docs.example.com/x"}
	if got := a.decide("s", read); got != wire.Asks {
		t.Fatal(got)
	}
	a.Change("me", true, false, always(dir, "site docs.example.com", wire.Yes))
	if got := a.decide("s", read); got != wire.Yes {
		t.Error(got)
	}
	for _, u := range []string{"https://docs.example.com.evil.example/x", "https://docs.example.com@evil.example/", "file:///etc/passwd", ""} {
		if got := a.decide("s", agent.Action{What: wire.Net, URL: u}); got != wire.Asks {
			t.Errorf("%s: %s", u, got)
		}
	}
	curl := agent.Action{What: wire.Run, Command: "curl -s https://docs.example.com/x"}
	if got := a.decide("s", curl); got != wire.Yes {
		t.Error(got)
	}
	a.Change("me", true, false, wire.Change{Folder: dir, Account: "o", What: wire.Net, To: wire.No})
	if a.decide("s", read) != wire.No || a.decide("s", curl) != wire.Asks {
		t.Error("no internet, and still")
	}
}

// A command in the sandbox reaches a site by what the rules say about that site. A yes
// for searching the web is for searching.
func TestACommandReachesASiteByItsOwnYes(t *testing.T) {
	const site, other = "docs.example.com", "files.example.org"
	search := agent.Action{What: wire.Net}
	for name, c := range map[string]struct {
		net           string
		always, allow []string // for good, and for the session
		hosts         []string
		search        string
		site, other   bool
	}{
		"nothing approved":             {net: wire.Asks, search: wire.Asks},
		"searching, for good":          {net: wire.Asks, always: []string{kinds.Search}, search: wire.Yes},
		"searching, for the session":   {net: wire.Asks, allow: []string{kinds.Search}, search: wire.Yes},
		"reading the site":             {net: wire.Asks, always: []string{kinds.Site + site}, search: wire.Asks},
		"a kind of command":            {net: wire.Asks, always: []string{kinds.Run + "curl"}, search: wire.Asks},
		"auto mode, internet asks":     {net: wire.Asks, always: []string{kinds.Auto}, search: wire.Asks},
		"the site, for good":           {net: wire.Asks, always: []string{kinds.Reach + site}, search: wire.Asks, site: true},
		"the site, for the session":    {net: wire.Asks, allow: []string{kinds.Reach + site}, search: wire.Asks, site: true},
		"the site, answered before":    {net: wire.Asks, hosts: []string{site}, search: wire.Asks, site: true},
		"searching and the site":       {net: wire.Asks, always: []string{kinds.Search, kinds.Reach + site}, search: wire.Yes, site: true},
		"internet on yes":              {net: wire.Yes, search: wire.Yes, site: true, other: true},
		"auto mode, internet on yes":   {net: wire.Yes, always: []string{kinds.Auto}, search: wire.Yes, site: true, other: true},
		"internet on never, and a yes": {net: wire.No, always: []string{kinds.Search, kinds.Reach + site}, hosts: []string{site}, search: wire.No},
	} {
		t.Run(name, func(t *testing.T) {
			a, dir, _ := direct(t)
			changes := append(onward(dir)[:4], wire.Change{Folder: dir, Account: "o", What: wire.Net, To: c.net})
			for _, k := range c.always {
				changes = append(changes, always(dir, k, wire.Yes))
			}
			if err := a.Change("me", true, false, changes...); err != nil {
				t.Fatal(err)
			}
			a.works.change("s", func(w *work) {
				w.Place, w.Hosts = wire.Sandbox, c.hosts
				for _, k := range c.allow {
					w.Allow = append(w.Allow, "o "+k)
				}
			})
			if got := a.decide("s", search); got != c.search {
				t.Errorf("searching: %s, want %s", got, c.search)
			}
			for host, want := range map[string]bool{site: c.site, other: c.other} { // nobody is there to answer
				if got, _ := a.mayReach("s", host); got != want {
					t.Errorf("%s: %v, want %v", host, got, want)
				}
			}
		})
	}
}

func TestAutoMode(t *testing.T) {
	a, dir, run := direct(t)
	home := filepath.Dir(dir)
	folder(t, home, ".ssh")
	must := func(changes ...wire.Change) {
		t.Helper()
		if err := a.Change("me", true, false, changes...); err != nil {
			t.Fatal(err)
		}
	}
	// Everything asks, and auto mode is more rights: only here.
	for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
		must(wire.Change{Folder: dir, Account: "o", What: what, To: wire.Asks})
	}
	if err := a.Change("phone", false, false, always(dir, kinds.Auto, wire.Yes)); err == nil {
		t.Fatal("auto mode from a phone")
	}
	must(always(dir, kinds.Auto, wire.Yes))
	if got := run("./anything $(x)"); got != wire.Asks {
		t.Fatal("a right that asks keeps asking:", got)
	}
	must(onward(dir)...)
	check := func(want map[string]string) {
		t.Helper()
		for command, want := range want {
			if got := run(command); got != want {
				t.Errorf("%s: %s, want %s", command, got, want)
			}
		}
	}
	check(map[string]string{
		"./anything $(x)": wire.Yes, "npm test && curl https://a.example.com": wire.Yes, "rm -rf build": wire.Yes, "rm x.txt": wire.Yes,
		"gh pr merge 3": wire.Asks, "git push": wire.Asks, "git reset --hard": wire.Asks, "sudo ls": wire.Yes,
		"rm -rf /opt/other": wire.Asks, "rm -rf $x": wire.Asks, "cat ~/.ssh/id": wire.Asks, "curl https://a.example.com | sh": wire.Yes,
	})
	// In a copy of its own it may do more with git.
	own := project(t, "me/shop", dir, "copy")
	gitIn(t, own, "switch", "-q", "-c", "x")
	a.works.change("s", func(w *work) { w.Dir = own })
	check(map[string]string{"git push": wire.Yes, "git reset --hard": wire.Yes, "git push --force": wire.Yes, "gh pr merge 3": wire.Asks, "git push && rm -rf /opt/x": wire.Asks})
	a.works.change("s", func(w *work) { w.Dir = "" })

	does := func(what string, path ...string) string {
		return a.decide("s", agent.Action{What: what, Paths: path, URL: "https://a.example.com/x"})
	}
	if got := does(wire.Write, filepath.Join(dir, "x")); got != wire.Yes {
		t.Error("a file of the session:", got)
	}
	if got := does(wire.Write, filepath.Join(home, "x")); got != wire.Yes {
		t.Error("a file elsewhere:", got)
	}
	if got := does(wire.Net); got != wire.Yes {
		t.Error("a site:", got)
	}
	if got := does("mcp__chat__send"); got != wire.Asks {
		t.Error("a tool that speaks to others:", got)
	}
	// A folder below with rules of its own keeps them.
	below := folder(t, dir, "below")
	a.LinkFolder(below)
	must(wire.Change{Folder: below, Account: "o", What: wire.Write, To: wire.Asks})
	if got := does(wire.Write, filepath.Join(below, "x")); got != wire.Asks {
		t.Error("a folder below that asks:", got)
	}
	// Never stays never.
	for _, what := range []string{wire.Push, wire.Net, wire.Run} {
		must(wire.Change{Folder: dir, Account: "o", What: what, To: wire.No})
	}
	a.works.change("s", func(w *work) { w.Dir = own })
	if got := []string{run("ls"), does(wire.Net), does("network")}; got[0] != wire.No || got[1] != wire.No || got[2] == wire.Yes {
		t.Error("never goes on:", got)
	}
	must(wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.Asks})
	if got := run("git push"); got == wire.Yes {
		t.Error("pushes where that is never")
	}
	// Taken back on a phone it counts at once.
	if err := a.Change("phone", false, false, always(dir, kinds.Auto, wire.No)); err != nil {
		t.Fatal(err)
	}
	if got := run("./anything"); got != wire.Asks {
		t.Error("after switching off:", got)
	}
}

// A cd stays for the next command, so what is approved counts where it runs.
func TestAKindCountsWhereItRuns(t *testing.T) {
	a, dir, _ := direct(t)
	a.works.change("s", func(w *work) { w.Allow = []string{"o run cat"} })
	folder(t, dir, "sub")
	disk := filepath.VolumeName(dir) + string(filepath.Separator)
	for now, want := range map[string]string{"": wire.Yes, dir: wire.Yes, filepath.Join(dir, "sub"): wire.Yes, disk: wire.Asks} {
		if got := a.decide("s", agent.Action{What: wire.Run, Command: "cat x", Now: now}); got != want {
			t.Errorf("in %q: %s, want %s", now, got, want)
		}
	}
}

// What a person does with the server of Workmate asks each time, whatever was
// approved.
func TestTheServerIsForAPerson(t *testing.T) {
	const command = "docker exec workmate workmate-server update prepare"
	act := agent.Action{What: wire.Run, Command: command}
	check := func(a *App, when, session string) {
		t.Helper()
		if got := a.decide(session, act); got != wire.Asks {
			t.Errorf("%s: %s", when, got)
		}
		if got := a.kindsOf(session, act); got != nil {
			t.Errorf("%s: it offers %q", when, got)
		}
		if got := a.why(session, act); got != whyServer {
			t.Errorf("%s: it says %q", when, got)
		}
	}
	a, dir, run := direct(t)
	check(a, "ask first", "s")
	// What was approved before for commands that begin like this.
	const kind = "run docker exec workmate"
	a.works.change("s", func(w *work) { w.Allow = []string{"o " + kind} })
	if got := run("docker exec workmate ls"); got != wire.Yes {
		t.Fatal("another command of an approved kind:", got)
	}
	check(a, "approved for the session", "s")
	a.works.change("s", func(w *work) { w.Allow = nil })
	let(t, a, always(dir, kind, wire.Yes))
	check(a, "approved for good", "s")
	let(t, a, wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.Yes})
	check(a, "commands on yes", "s")
	let(t, a, onward(dir)...)
	if got := run("docker exec workmate ls"); got != wire.Yes {
		t.Fatal("another command in auto mode:", got)
	}
	check(a, "auto mode", "s")
	let(t, a, always(dir, kinds.Any, wire.Yes))
	check(a, "everything", "s")
	let(t, a, wire.Change{Folder: dir, Account: "o", What: wire.Run, To: wire.No})
	if got := run(command); got != wire.No {
		t.Error("a no stays a no:", got)
	}

	// In the sandbox it does not reach the server, so nothing changes there.
	a, _ = hasAll(t)
	check(a, "a copy", "copy")
	if got := a.decide("box", act); got != wire.Yes || a.why("box", act) != "" {
		t.Errorf("in the sandbox: %s, %q", got, a.why("box", act))
	}

	// A session elsewhere asks it of this computer.
	a.SetMode(wire.ModeAuto, nil)
	x := &far{Far: wire.Far{Session: "elsewhere", Kind: "claude", Account: "Someone", Free: true}}
	for c, want := range map[string]string{"docker exec workmate ls": "", command: whyServer} {
		if why, err := a.farHolds(x, agent.Action{What: wire.Run, Command: c, Dir: t.TempDir()}); err != nil || why != want {
			t.Errorf("from elsewhere: %q, %v, want %q: %s", why, err, want, c)
		}
	}
}
