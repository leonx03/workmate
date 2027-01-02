package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestMergingGoesByTheRules asks the merge tool about a pull request in a folder, for a session in
// another one, with a yes for good for that repository.
func TestMergingGoesByTheRules(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	outer, inner, clone, far := folder(t, home, "all"), folder(t, home, "all", "client"), filepath.Join(home, "all", "shop"), folder(t, home, "far")
	for _, dir := range []string{outer, inner, far} {
		a.LinkFolder(dir)
	}
	let(t, a, link(outer, "me/shop", wire.Yes))
	a.getRepos(t.Context())
	a.LinkFolder(clone)
	rule := func(dir, account, what, to string) wire.Change {
		return wire.Change{Folder: dir, Account: account, What: what, To: to}
	}
	for id, x := range map[string]work{"lead": {Folder: far, Account: "o"}, "boss": {Folder: far, Account: "c"}, "own": {Folder: clone, Account: "o"}} {
		x.Place, x.Role = wire.Direct, wire.Coordinator
		a.works.change(id, func(w *work) { *w = x })
	}
	for _, x := range []struct {
		name  string
		rules []wire.Change
		over  string
		want  string
		of    string // whose rule it is, where it is refused
		asks  string // the folder that the question names
		own   bool   // it is about a session whose own folder is the clone, and a pull request of one there
	}{
		{name: "pushing is never for the clone", rules: []wire.Change{rule(clone, "o", wire.Push, wire.No)}, want: wire.No, of: clone},
		{name: "changing files is never for the clone", rules: []wire.Change{rule(clone, "o", wire.Push, wire.Asks), rule(clone, "o", wire.Write, wire.No)}, want: wire.No, of: clone},
		{name: "pushing asks for the clone", rules: []wire.Change{rule(clone, "o", wire.Push, wire.Asks)}, want: wire.Asks, asks: clone},
		{name: "changing files asks for the clone", rules: []wire.Change{rule(clone, "o", wire.Write, wire.Asks)}, want: wire.Asks, asks: clone},
		{name: "pushing is never for the clone, for its coordinator", rules: []wire.Change{rule(clone, "c", wire.Push, wire.No)}, over: "boss", want: wire.No, of: clone},
		{name: "pushing is never for the clone, for another account", rules: []wire.Change{rule(clone, "c", wire.Push, wire.No)}, want: wire.Yes},
		{name: "in the clone, all on yes", own: true, want: wire.Yes},
		{name: "nobody set anything, in the clone", own: true, want: wire.Yes},
		{name: "in the clone, pushing is never there", rules: []wire.Change{rule(clone, "o", wire.Push, wire.No)}, own: true, want: wire.No, of: clone},
		{name: "nobody set anything", want: wire.Yes},
		{name: "nobody set anything, under a coordinator", over: "boss", want: wire.Yes},
		{name: "all on yes", want: wire.Yes},
		{name: "all on yes, under a coordinator", over: "boss", want: wire.Yes},
		{name: "changing files is never, and pushing asks", rules: []wire.Change{rule(inner, "o", wire.Push, wire.Asks), rule(inner, "o", wire.Write, wire.No)}, want: wire.No, of: inner},
		{name: "changing files is never where it is linked", rules: []wire.Change{rule(outer, "o", wire.Push, wire.Asks), rule(outer, "o", wire.Write, wire.No)}, want: wire.No, of: outer},
		{name: "changing files asks", rules: []wire.Change{rule(inner, "o", wire.Write, wire.Asks)}, want: wire.Asks},
		{name: "changing files asks where it is linked", rules: []wire.Change{rule(outer, "o", wire.Write, wire.Asks)}, want: wire.Asks},
		{name: "pushing is never", rules: []wire.Change{rule(inner, "o", wire.Push, wire.No)}, want: wire.No, of: inner},
		{name: "pushing is never where it is linked", rules: []wire.Change{rule(outer, "o", wire.Push, wire.No)}, want: wire.No, of: outer},
		{name: "pushing asks", rules: []wire.Change{rule(inner, "o", wire.Push, wire.Asks)}, want: wire.Asks},
		{name: "pushing is never in its own folder", rules: []wire.Change{rule(far, "o", wire.Push, wire.No)}, want: wire.No, of: far},
		{name: "changing files is never in its own folder", rules: []wire.Change{rule(far, "o", wire.Write, wire.No)}, want: wire.No, of: far},
		{name: "its own folder is not linked", rules: []wire.Change{{Folder: far, What: wire.Local, To: wire.Yes}}, want: wire.No, of: far},
		{name: "pushing asks in its own folder", rules: []wire.Change{rule(far, "o", wire.Push, wire.Asks)}, want: wire.Asks},
		{name: "pushing is never for its coordinator", rules: []wire.Change{rule(far, "c", wire.Push, wire.No)}, over: "boss", want: wire.No, of: far},
		{name: "changing files is never for its coordinator", rules: []wire.Change{rule(inner, "c", wire.Write, wire.No)}, over: "boss", want: wire.No, of: inner},
		{name: "pushing is never for another account", rules: []wire.Change{rule(far, "c", wire.Push, wire.No), rule(inner, "c", wire.Write, wire.No)}, want: wire.Yes},
	} {
		forget(t, a)
		for _, dir := range []string{outer, inner, clone, far} {
			if let(t, a, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}); strings.HasPrefix(x.name, "nobody") {
				let(t, a, rule(dir, "o", wire.Who, wire.Yes), rule(dir, "c", wire.Who, wire.Yes))
				continue
			}
			let(t, a, all(dir, "o")...)
			let(t, a, all(dir, "c")...)
			let(t, a, wire.Change{Folder: dir, What: wire.Local, To: wire.No})
		}
		let(t, a, landsBy(outer, wire.Yes))
		let(t, a, x.rules...)
		session, in := "lead", inner
		if x.own {
			session, in = "own", clone
		}
		free, _, why, err := a.mergesIn(session, in, x.over, "me/shop")
		got := wire.Asks
		if err != nil {
			got = wire.No
		} else if free {
			got = wire.Yes
		}
		if got != x.want {
			t.Errorf("%s: %s, want %s (%v)", x.name, got, x.want, err)
		} else if x.of != "" && !strings.HasSuffix(err.Error(), " "+x.of) {
			t.Errorf("%s: it says %v, and it is the rule of %s", x.name, err, x.of)
		} else if x.asks != "" && why != whyRule(x.asks) {
			t.Errorf("%s: it asks because %q, and it is the rule of %s", x.name, why, x.asks)
		}
	}
}

// forget takes away what somebody set.
func forget(t *testing.T, a *App) {
	t.Helper()
	a.mu.Lock()
	for i := range a.cfg.Folders {
		a.cfg.Folders[i].Set = nil
	}
	a.mu.Unlock()
	mode(t, a, wire.ModeAuto)
}

// TestACommandThatMergesGoesByTheRules asks about a merge with a command, for a session in a folder
// whose repository is linked to the one around it, with a yes for good for that repository.
func TestACommandThatMergesGoesByTheRules(t *testing.T) {
	const at = "abcdefghij"
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop", "me/site")
	outer, inner, far := folder(t, home, "all"), folder(t, home, "all", "client"), folder(t, home, "far")
	for _, dir := range []string{outer, inner, far} {
		a.LinkFolder(dir)
	}
	rule := func(dir, what, to string) wire.Change {
		return wire.Change{Folder: dir, Account: "o", What: what, To: to}
	}
	let(t, a, link(outer, "me/shop", wire.Yes), link(outer, "me/site", wire.Yes))
	for _, dir := range []string{outer, inner, far} {
		let(t, a, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}, rule(dir, wire.Who, wire.Yes))
	}
	a.getRepos(t.Context())
	clone := filepath.Join(outer, "shop")
	a.LinkFolder(clone)
	a.works.change(at, func(w *work) { w.Folder, w.Account, w.Place = inner, "o", wire.Direct })
	if _, err := a.place(t.Context(), wire.Command{Session: at, Folder: inner, Account: "o", Place: wire.Direct}); err != nil {
		t.Fatal(err)
	}
	a.works.change("far", func(w *work) { w.Folder, w.Account, w.Place = far, "o", wire.Direct })
	a.works.change("own", func(w *work) { w.Folder, w.Account, w.Place = clone, "o", wire.Direct })
	named := []string{"gh pr merge 3 -R me/shop", "gh pr merge 3 --squash --repo Me/Shop", "gh pr merge https://github.com/me/shop/pull/3", "gh api -X PUT repos/me/shop/pulls/3/merge"}
	there := []string{"cd " + filepath.ToSlash(clone) + " && gh pr merge 3 -R me/shop", "cd " + filepath.ToSlash(clone) + " && gh pr merge --squash https://github.com/me/shop/pull/3"}
	for _, x := range []struct {
		name  string
		rules []wire.Change
		want  string
		of    string
		site  string // about the other repository
	}{
		{"nobody set anything", nil, wire.Yes, "", wire.Yes},
		{"linked folder is on never", []wire.Change{rule(outer, wire.Push, wire.No)}, wire.No, outer, wire.No},
		{"linked folder is on never for files, and asks for pushing", []wire.Change{rule(outer, wire.Push, wire.Asks), rule(outer, wire.Write, wire.No)}, wire.No, outer, wire.No},
		{"linked folder is on never, and the clone has a yes of its own", append([]wire.Change{rule(outer, wire.Push, wire.No)}, onward(clone)...), wire.No, outer, wire.No},
		{"linked folder asks, and the clone has a yes of its own", append([]wire.Change{rule(outer, wire.Push, wire.Asks)}, onward(clone)...), wire.Asks, "", wire.Asks},
		{"clone is on never", []wire.Change{rule(clone, wire.Push, wire.No)}, wire.No, clone, wire.Yes},
		{"clone asks", []wire.Change{rule(clone, wire.Push, wire.Asks)}, wire.Asks, "", wire.Yes},
	} {
		forget(t, a)
		for _, dir := range []string{outer, inner, clone, far} {
			let(t, a, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}, rule(dir, wire.Who, wire.Yes))
		}
		let(t, a, landsBy(outer, wire.Yes), wire.Change{Folder: outer, What: wire.Always, Allow: "land me/site", To: wire.Yes})
		for _, c := range x.rules {
			let(t, a, c)
		}
		let(t, a, onward(inner)...)
		let(t, a, onward(far)...)
		look := func(session, c, want string) {
			t.Helper()
			if got := runIn(a, session, c); got != want {
				t.Errorf("%s: %s: %s: %s, want %s", x.name, session, c, got, want)
			} else if why := a.why(session, agent.Action{What: wire.Run, Command: c, Now: begins(a, session)}); got == wire.No && want == x.want && !strings.HasSuffix(why, " "+x.of) {
				t.Errorf("%s: %s: %s: it says %q, and it is the rule of %s", x.name, session, c, why, x.of)
			}
		}
		if !a.free(a.works.get(at)) || !a.free(a.works.get("far")) {
			t.Fatalf("%s: commands do not go on, so this tests nothing", x.name)
		}
		for _, c := range named {
			look(at, c, x.want)
		}
		look(at, "gh pr view 3 -R me/shop", wire.Yes)
		if got := runIn(a, at, "gh pr merge 3 -R me/site"); got != x.site {
			t.Errorf("%s: the other repository: %s, want %s", x.name, got, x.site)
		}
		for _, c := range there {
			look(at, c, x.want)
			look("far", c, x.want)
		}
		// A session whose own folder is the clone goes by that folder alone.
		if own := a.works.get("own"); a.free(own) {
			look("own", "gh pr merge 3 -R me/shop", a.mayPush(own))
		}
	}
}

// TestAMergeThatWaitsGoesByTheRulesOfThen changes a rule while a merge waits for its checks.
func TestAMergeThatWaitsGoesByTheRulesOfThen(t *testing.T) {
	for _, x := range []struct {
		name      string
		rules     []wire.Change
		elsewhere bool // the one that asked works in another folder
		merged    bool
	}{
		{"all stays", nil, false, true},
		{"elsewhere, and all stays", nil, true, true},
		{"changing files is never", []wire.Change{{What: wire.Push, To: wire.Asks}, {What: wire.Write, To: wire.No}}, false, false},
		{"elsewhere, and changing files is never", []wire.Change{{What: wire.Push, To: wire.Asks}, {What: wire.Write, To: wire.No}}, true, false},
		{"elsewhere, and pushing is never in its own folder", []wire.Change{{Folder: "far", What: wire.Push, To: wire.No}}, true, false},
	} {
		for _, asks := range []bool{false, true} { // a person approved this one
			d := newDock(t)
			far := folder(t, filepath.Dir(d.dir), "far")
			d.a.LinkFolder(far)
			let(t, d.a, all(far, "o")...)
			if asks {
				let(t, d.a, landsBy(d.dir, wire.No))
				d.person = func(wire.Event) (bool, bool) { return true, true }
			}
			if x.elsewhere {
				d.a.works.change("s", func(w *work) { w.Folder = far })
			}
			d.begin("s", greenAsk)
			for _, c := range x.rules {
				if c.Account = "o"; c.Folder == "" {
					c.Folder = d.dir
				} else {
					c.Folder = far
				}
				let(t, d.a, c)
			}
			d.green(7)
			d.later(0)
			d.later(30 * time.Second)
			if x.merged {
				d.is("s", wire.LandMerged, "", "7:abc:merge")
			} else {
				d.is("s", wire.LandEnded, "may not push")
			}
			if t.Failed() {
				t.Fatalf("%s, approved by a person: %v", x.name, asks)
			}
		}
	}
}

// TestWhereAShellIsGoesByTheRules asks about commands that say no folder, from a shell that is in
// another linked folder than that of the session.
func TestWhereAShellIsGoesByTheRules(t *testing.T) {
	a, home := newApp(t)
	here, there := folder(t, home, "here"), project(t, "me/shop", home, "there")
	a.LinkFolder(here)
	a.LinkFolder(there)
	a.works.change("s", func(w *work) { *w = work{Folder: here, Account: "o", Place: wire.Direct} })
	rule := func(what, to string) wire.Change {
		return wire.Change{Folder: there, Account: "o", What: what, To: to}
	}
	for _, x := range []struct {
		name  string
		rules []wire.Change
		want  string
	}{
		{"nobody set anything", nil, wire.Yes},
		{"changing files is never, and pushing asks", []wire.Change{rule(wire.Push, wire.Asks), rule(wire.Write, wire.No)}, wire.No},
		{"pushing is never", []wire.Change{rule(wire.Push, wire.No)}, wire.No},
		{"pushing asks", []wire.Change{rule(wire.Push, wire.Asks)}, wire.Asks},
		{"changing files asks", []wire.Change{rule(wire.Write, wire.Asks)}, wire.Asks},
	} {
		forget(t, a)
		for _, dir := range []string{here, there} {
			let(t, a, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: dir, Account: "o", What: wire.Who, To: wire.Yes})
		}
		let(t, a, landsBy(here, wire.Yes))
		let(t, a, x.rules...)
		let(t, a, onward(here)...)
		for _, c := range []string{"git push origin x", "gh issue create -t x -b y", "gh pr create --fill", "gh pr merge 3"} {
			if got := a.decide("s", agent.Action{What: wire.Run, Command: c, Now: there}); got != x.want {
				t.Errorf("%s: %s: %s, want %s", x.name, c, got, x.want)
			}
		}
	}
}

// TestACommandNamesARepositoryOfAnotherFolder asks about a merge, an issue and a pull request in a
// repository that is linked to another folder, for sessions without a copy of it, and the merge tool
// about the same.
func TestACommandNamesARepositoryOfAnotherFolder(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	top := folder(t, home, "ws")
	one, two, far := folder(t, top, "one"), folder(t, top, "two"), folder(t, home, "far")
	for _, dir := range []string{top, one, two, far} {
		a.LinkFolder(dir)
	}
	let(t, a, link(one, "me/shop", wire.Yes))
	a.getRepos(t.Context())
	clone := filepath.Join(one, "shop")
	a.LinkFolder(clone)
	for id, in := range map[string]string{"top": top, "far": far} {
		a.works.change(id, func(w *work) { *w = work{Folder: in, Account: "o", Place: wire.Direct, Role: wire.Coordinator} })
	}
	rule := func(dir, what, to string) wire.Change {
		return wire.Change{Folder: dir, Account: "o", What: what, To: to}
	}
	merges := []string{"gh pr merge 3 -R me/shop", "gh pr merge 3 --squash --repo=Me/Shop", "gh pr merge https://github.com/me/shop/pull/3", "gh api -X PUT repos/me/shop/pulls/3/merge"}
	changes := []string{"gh issue create -R me/shop -t x -b y", "gh pr edit 3 --repo=me/shop --add-label x", "gh api repos/me/shop/issues -f title=x"}
	for _, x := range []struct {
		name   string
		rules  []wire.Change
		want   string
		of     string // the folder that it names
		second bool   // it is linked to another folder too, where all is on yes
	}{
		{name: "nobody set anything", want: wire.Yes},
		{name: "another account", rules: []wire.Change{{Folder: one, Account: "c", What: wire.Push, To: wire.No}}, want: wire.Yes},
		{name: "pushing is never", rules: []wire.Change{rule(one, wire.Push, wire.No)}, want: wire.No, of: one},
		{name: "changing files is never, and pushing asks", rules: []wire.Change{rule(one, wire.Push, wire.Asks), rule(one, wire.Write, wire.No)}, want: wire.No, of: one},
		{name: "pushing asks", rules: []wire.Change{rule(one, wire.Push, wire.Asks)}, want: wire.Asks, of: one},
		{name: "pushing is never for the clone", rules: []wire.Change{rule(clone, wire.Push, wire.No)}, want: wire.No, of: clone},
		{name: "pushing asks for the clone", rules: []wire.Change{rule(clone, wire.Push, wire.Asks)}, want: wire.Asks, of: clone},
		{name: "it may never work there", rules: []wire.Change{rule(one, wire.Push, wire.No), rule(one, wire.Who, wire.No)}, want: wire.No},
		{name: "two folders, and nobody set anything", want: wire.Yes, second: true},
		{name: "two folders, and pushing is never in one", rules: []wire.Change{rule(one, wire.Push, wire.No)}, want: wire.No, of: one, second: true},
	} {
		forget(t, a)
		for _, dir := range []string{top, one, two, clone, far} {
			let(t, a, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}, rule(dir, wire.Who, wire.Yes))
		}
		if x.second {
			let(t, a, link(two, "me/shop", wire.Yes))
			a.getRepos(t.Context())
		}
		let(t, a, landsBy(top, wire.Yes))
		let(t, a, x.rules...)
		let(t, a, onward(far)...)
		for _, session := range []string{"top", "far"} {
			free, _, tells, err := a.mergesIn(session, one, "", "me/shop")
			tool := map[bool]string{true: wire.Yes, false: wire.Asks}[free]
			if err != nil {
				tool, tells = wire.No, err.Error()
			}
			if tool != x.want || x.of != "" && !strings.Contains(tells, x.of) || x.of == "" && strings.Contains(tells, one) {
				t.Errorf("%s: %s: the tool: %s, want %s: %s", x.name, session, tool, x.want, tells)
			}
			for _, c := range append(slices.Clone(merges), changes...) {
				got := runIn(a, session, c)
				if got != x.want {
					t.Errorf("%s: %s: %s: %s, want %s", x.name, session, c, got, x.want)
					continue
				}
				why := a.why(session, agent.Action{What: wire.Run, Command: c, Now: begins(a, session)})
				switch named := strings.HasSuffix(why, x.of) || why == whyRule(x.of); {
				case x.of == "" && strings.Contains(why, one):
					t.Errorf("%s: %s: %s: it names the folder: %s", x.name, session, c, why)
				case x.of != "" && !named && slices.Contains(merges, c):
					t.Errorf("%s: %s: %s: it says %q, and it is the rule of %s", x.name, session, c, why, x.of)
				}
			}
			if x.second { // there it is about the repository of that folder
				if free, _, _, err := a.mergesIn(session, two, "", "me/shop"); err != nil || !free {
					t.Errorf("%s: %s: the tool in the second folder: %v, %v", x.name, session, free, err)
				}
				for _, c := range append(slices.Clone(merges), changes...) {
					if got := runIn(a, session, "cd "+filepath.ToSlash(two)+" && "+c); got != wire.Yes {
						t.Errorf("%s: %s: in the second folder: %s: %s", x.name, session, c, got)
					}
				}
			}
			if got := runIn(a, session, "gh pr view 3 -R me/shop"); got != wire.Yes {
				t.Errorf("%s: %s: reading: %s", x.name, session, got)
			}
		}
	}
}
