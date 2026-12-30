package server

import (
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A lead gets to the pull requests of the sessions that it started itself, and
// to no other, also where a coordinator does.
func TestALeadMergesOnlyOfItsOwnSessions(t *testing.T) {
	s, err := New(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	who := func(c, d string) map[string]wire.Rule {
		return map[string]wire.Rule{"c": {Use: c, Push: wire.Yes}, "d": {Use: d, Push: wire.Yes}}
	}
	l := &link{id: "pc", stop: make(chan struct{}), hello: wire.Hello{Accounts: []wire.Account{{ID: "c"}, {ID: "d"}},
		Rights: []wire.Folder{{Path: "/w", Direct: true, Who: who(wire.Yes, wire.Yes)}, {Path: "/w/closed", Direct: true, Who: who(wire.No, wire.Yes)}, {Path: "/other", Direct: true, Who: who(wire.Yes, wire.Yes)}}}}
	begin := func(parent, role, folder, account string, prs ...int) string {
		t.Helper()
		id, _, err := s.store.Create(wire.Session{ID: store.NewID(), Parent: parent, Role: role, Computer: "pc", Place: wire.Direct, Folder: folder, Account: account, Model: "m"}, "go", "me")
		if err != nil {
			t.Fatal(err)
		}
		list := []wire.PR{}
		for _, n := range prs {
			list = append(list, wire.PR{Repo: "me/shop", Number: n, State: wire.Review})
		}
		if _, err := s.store.Append(id, wire.Event{Kind: wire.PRs, PRs: list}, wire.Event{Kind: wire.Got, ID: wire.User + ":" + s.store.Pending(id)[0].ID, OK: true}, wire.Event{Kind: wire.Done}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	boss := begin("", wire.Coordinator, "/w", "c", 1)
	man := begin(boss, wire.Lead, "/w", "d", 2)
	begin(man, "", "/w", "d", 3, 4, 5)
	begin(man, "", "/w", "d", 3)
	begin(man, "", "/w/closed", "d", 6)
	begin(boss, "", "/w", "c", 4, 7)
	second := begin(boss, wire.Lead, "/w", "d")
	begin(second, "", "/w", "d", 8)
	begin("", "", "/w", "c", 5, 9)
	alone := begin("", wire.Lead, "/w", "c")
	begin(alone, "", "/w", "c", 10)
	begin(alone, "", "/other", "c", 11)

	ask := func(id, do, repo string, number int) (wire.SupervisorAnswer, error) {
		me, err := s.store.Session(id)
		if err != nil {
			t.Fatal(err)
		}
		return s.supervised(me, l, wire.SupervisorAsk{Session: id, Do: do, Repo: repo, Number: number})
	}
	for _, x := range []struct {
		what, id string
		number   int
		goes     bool
	}{
		{"of its own sessions", man, 3, true},
		{"of its coordinator", man, 1, false},
		{"of itself alone", man, 2, false},
		{"that a session beside it works on too", man, 4, false},
		{"that a session of a person works on too", man, 5, false},
		{"where its coordinator may not work", man, 6, false},
		{"of a session beside it", man, 7, false},
		{"of another lead", man, 8, false},
		{"of a person", man, 9, false},
		{"of nobody", man, 99, false},
		{"of its own, without a coordinator", alone, 10, true},
		{"in another folder", alone, 11, false},
		{"of a lead, without a coordinator", alone, 3, false},
		{"of a coordinator, without one", alone, 1, false},
		{"of a session of a person, without a coordinator", alone, 9, false},
	} {
		got, err := ask(x.id, "merge", "Me/Shop", x.number)
		if (err == nil) != x.goes {
			t.Errorf("a pull request %s: %+v %v", x.what, got, err)
		} else if x.goes && (got.Folder != "/w" || (got.Over == boss) != (x.id == man) || x.id == alone && got.Over != "") {
			t.Errorf("a pull request %s: %+v", x.what, got)
		}
		// So asks an older app, which does not look at the rights of a coordinator.
		if got, err := ask(x.id, "pr", "me/shop", x.number); err == nil {
			t.Errorf("an older app, a pull request %s: %+v", x.what, got)
		}
	}
	if _, err := ask(man, "merge", "me/other", 3); err == nil {
		t.Error("the same number in another repository")
	}

	// A coordinator keeps what it had, also under its leads, and only that.
	for number, goes := range map[int]bool{1: false, 2: true, 3: true, 4: true, 6: false, 7: true, 8: true, 9: true, 10: true, 11: false, 99: false} {
		if got, err := ask(boss, "pr", "me/shop", number); (err == nil) != goes || got.Over != "" {
			t.Errorf("a coordinator and %d: %+v %v", number, got, err)
		}
		if got, err := ask(boss, "merge", "me/shop", number); err == nil {
			t.Errorf("a coordinator asks like a lead: %+v", got)
		}
	}

	if err := s.store.Delete(boss); err != nil {
		t.Fatal(err)
	}
	if got, err := ask(man, "merge", "me/shop", 3); err == nil || !strings.Contains(err.Error(), "is gone") {
		t.Errorf("without its coordinator: %+v %v", got, err)
	}
}

// What a session still commits would not be in the merge, so that waits until it is
// done, whoever gave it that work.
func TestNoMergeWhileASessionWorksOnIt(t *testing.T) {
	m := newWithLead(t)
	kid := m.kid()
	m.finish(m.man, "I wait")
	m.finish(kid, "ready")
	m.pulls(kid, wire.PR{Repo: "a/b", Number: 1, State: wire.Review})
	m.write(m.boss, "merge it") // only one at work can ask it
	merges := func(when string, goes bool) {
		t.Helper()
		for id, do := range map[string]string{m.man: "merge", m.boss: "pr"} {
			_, why := m.ask(wire.SupervisorAsk{Session: id, Do: do, Repo: "a/b", Number: 1})
			if (why == "") != goes || !goes && !strings.Contains(why, "still at work on that pull request") {
				t.Errorf("%s, %s: %q", when, do, why)
			}
		}
	}
	merges("at rest", true)
	m.write(kid, "one more thing")
	merges("while the user has it work", false)
	m.finish(kid, "done")
	merges("after that", true)
}

// Who waits can do so for days, and a computer that is off does nothing. Neither
// holds up a merge that has all of their work.
func TestAMergeDoesNotWaitForOneThatDoesNothing(t *testing.T) {
	s, err := New(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l := &link{id: "pc", stop: make(chan struct{}), hello: wire.Hello{Accounts: []wire.Account{{ID: "c"}}, Rights: []wire.Folder{{Path: "/w", Direct: true, Who: map[string]wire.Rule{"c": {Use: wire.Yes, Push: wire.Yes}}}}}}
	s.computers["pc"] = l
	begin := func(parent, role, computer string) string {
		t.Helper()
		id, _, err := s.store.Create(wire.Session{ID: store.NewID(), Parent: parent, Role: role, Computer: computer, Place: wire.Direct, Folder: "/w", Account: "c", Model: "m"}, "go", "me")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	told := func(id string, evs ...wire.Event) {
		t.Helper()
		for _, ev := range s.store.Pending(id) {
			evs = append([]wire.Event{{Kind: wire.Got, ID: store.CommandID(ev), OK: true}}, evs...)
		}
		if _, err := s.store.Append(id, evs...); err != nil {
			t.Fatal(err)
		}
	}
	at := func(commit string) wire.Event {
		return wire.Event{Kind: wire.PRs, PRs: []wire.PR{{Repo: "me/shop", Number: 3, State: wire.Review, Commit: commit}}}
	}
	done, step, asks := wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Tool, ID: "e", Tool: "Edit", Text: "a.go"}, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Edit", Text: "a.go"}
	next, more, third := wire.Event{Kind: wire.User, ID: "next", Text: "and now this"}, wire.Event{Kind: wire.User, ID: "more", Text: "more"}, wire.Event{Kind: wire.User, ID: "third", Text: "again"}
	back := wire.Event{Kind: wire.TakeBack, ID: wire.User + ":next", OK: true, Why: wire.OrderStopped}
	tool := func(id, name, parent string) wire.Event {
		return wire.Event{Kind: wire.Tool, ID: id, Tool: name, Parent: parent}
	}
	ask := func(id, name, parent string) wire.Event {
		return wire.Event{Kind: wire.Ask, ID: id, Tool: name, Parent: parent}
	}
	result := func(id string) wire.Event { return wire.Event{Kind: wire.Result, ID: id, OK: true} }

	man := begin("", wire.Lead, "pc")
	told(begin(man, "", "pc"), at("new"), done)
	merges := func(when, commit string, goes bool) {
		t.Helper()
		me, err := s.store.Session(man)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.supervised(me, l, wire.SupervisorAsk{Session: man, Do: "merge", Repo: "Me/Shop", Number: 3, Commit: commit})
		if (err == nil) != goes || !goes && !strings.Contains(err.Error(), "still at work on that pull request") {
			t.Errorf("%s: %v", when, err)
		}
	}
	merges("nobody is at work", "new", true)

	for _, x := range []struct {
		what   string
		turn   []wire.Event // after a turn in which it made the pull request
		commit string       // as GitHub says
		goes   bool
	}{
		{"it is at work", []wire.Event{next}, "new", false},
		{"it asks, and changed nothing since it began", []wire.Event{next, step, asks}, "new", true},
		{"an older app does not say which commit it is", []wire.Event{next, step, asks}, "", false},
		{"it asks, and GitHub has something newer", []wire.Event{next, step, asks}, "newer", false},
		{"it asks after it sent something", []wire.Event{next, at("newer"), step, asks}, "newer", false},
		{"it had its answer", []wire.Event{next, step, asks, {Kind: wire.Answer, ID: "q", OK: true}}, "new", false},
		{"a message comes while it works", []wire.Event{next, at("newer"), more, step, asks}, "newer", false},
		{"an update cut it off after it sent something", []wire.Event{next, at("newer"), {Kind: wire.Stopped, Cut: wire.CutUpdate}, {Kind: wire.User, ID: "on", Text: "go on", Cut: wire.CutUpdate}, step, asks}, "newer", false},
		{"it goes on with a turn that broke off after it sent something", []wire.Event{next, at("newer"), {Kind: wire.Stopped, Cut: wire.CutOff}, {Kind: wire.User, ID: "on", Text: "go on", Cut: wire.CutOff}, step, asks}, "newer", false},
		{"a turn after that one", []wire.Event{next, at("newer"), done, third, step, asks}, "newer", true},
		{"a message waited while it sent something, and another came", []wire.Event{next, more, done, {Kind: wire.Text, Text: "now the second"}, at("newer"), third, step, asks}, "newer", false},
		{"it began by itself, sent something, and a message came", []wire.Event{next, done, {Kind: wire.Tool, ID: "p", Tool: "Bash", Text: "git push"}, at("newer"), {Kind: wire.Result, ID: "p", OK: true}, third, step, asks}, "newer", false},
		{"it began by itself, sent something, and asks", []wire.Event{next, done, {Kind: wire.Text, Text: "the tests ended"}, at("newer"), step, asks}, "newer", false},
		{"a message waited, and it changed nothing since", []wire.Event{next, more, at("newer"), done, step, asks}, "newer", true},
		{"GitHub said it only after the turn", []wire.Event{next, done, at("newer"), third, step, asks}, "newer", true},
		{"another step of it still runs", []wire.Event{next, tool("t", "Bash", ""), step, asks}, "new", false},
		{"another step of it that has ended", []wire.Event{next, tool("t", "Bash", ""), result("t"), step, asks}, "new", true},
		{"an equal step of it still runs", []wire.Event{next, tool("t", "Edit", ""), step, asks}, "new", false},
		{"two steps, each with a question", []wire.Event{next, tool("t", "Edit", ""), ask("tq", "Edit", ""), step, asks}, "new", true},
		{"of two questions one is answered, so that step runs", []wire.Event{next, tool("t", "Edit", ""), ask("tq", "Edit", ""), step, asks, {Kind: wire.Answer, ID: "tq", OK: true}}, "new", false},
		{"a subagent asks and another one is at work", []wire.Event{next, tool("a", wire.Subagent, ""), tool("b", wire.Subagent, ""), tool("t", "Edit", "a"), ask("tq", "Edit", "a")}, "new", false},
		{"the session asks and a subagent is at work", []wire.Event{next, tool("a", wire.Subagent, ""), step, asks}, "new", false},
		{"its only subagent asks", []wire.Event{next, tool("a", wire.Subagent, ""), tool("t", "Edit", "a"), ask("tq", "Edit", "a")}, "new", true},
		{"its only subagent asks, and does something else too", []wire.Event{next, tool("a", wire.Subagent, ""), tool("u", "Bash", "a"), tool("t", "Edit", "a"), ask("tq", "Edit", "a")}, "new", false},
		{"a subagent asks, and the other one has ended", []wire.Event{next, tool("a", wire.Subagent, ""), tool("b", wire.Subagent, ""), tool("t", "Edit", "a"), ask("tq", "Edit", "a"), tool("u", "Bash", "b"), result("b")}, "new", true},
		{"a command of the turn before still runs in the background", []wire.Event{next, {Kind: wire.Tool, ID: "t", Tool: "Bash", Behind: true}, result("t"), done, third, step, asks}, "new", false},
		{"that command went with its agent", []wire.Event{next, {Kind: wire.Tool, ID: "t", Tool: "Bash", Behind: true}, result("t"), {Kind: wire.Stopped}, third, step, asks}, "new", true},
		{"a message was stopped before its turn began, and it sent something in the next", []wire.Event{next, back, at("newer"), third, step, asks}, "newer", true},
		{"that one was only asked back", []wire.Event{next, {Kind: wire.TakeBack, ID: wire.User + ":next"}, at("newer"), third, step, asks}, "newer", false},
		{"it did something before that one came back", []wire.Event{next, {Kind: wire.Text, Text: "the tests ended"}, back, at("newer"), third, step, asks}, "newer", false},
		{"it asks to push", []wire.Event{next, {Kind: wire.Tool, ID: "t", Tool: "Bash", Text: "git push"}, {Kind: wire.Ask, ID: "tq", Tool: "Bash", Text: "git push"}}, "new", false},
		{"it asks for a command that can push without saying so", []wire.Event{next, tool("t", "Command", ""), ask("tq", "Command", "")}, "new", false},
		{"it asks for a tool that the server does not know", []wire.Event{next, tool("t", "github", ""), ask("tq", "github", "")}, "new", false},
		{"its subagent asks to push", []wire.Event{next, tool("a", wire.Subagent, ""), tool("t", "PowerShell", "a"), ask("tq", "PowerShell", "a")}, "new", false},
		{"it asks to change a file and to push", []wire.Event{next, step, asks, tool("t", "Bash", ""), ask("tq", "Bash", "")}, "new", false},
		{"it asks to read a page on the web", []wire.Event{next, tool("t", "WebFetch", ""), ask("tq", "WebFetch", "")}, "new", true},
		{"a question of which the step is not known", []wire.Event{next, asks}, "new", false},
	} {
		kid := begin(man, "", "pc")
		told(kid, at("new"), done)
		if _, err := s.store.Append(kid, x.turn...); err != nil {
			t.Fatal(err)
		}
		merges(x.what, x.commit, x.goes)
		if err := s.store.Delete(kid); err != nil {
			t.Fatal(err)
		}
	}
	first := begin(man, "", "pc")
	told(first, at("new"), step, asks)
	merges("it asks in the turn that made the pull request", "new", false)
	if err := s.store.Delete(first); err != nil {
		t.Fatal(err)
	}

	told(begin(man, "", "off"), at("new"))
	merges("this server has just started, so its computer can come yet", "new", false)
	s.began = time.Now().Add(-time.Hour)
	merges("its computer is off", "new", true)
	merges("its computer is off, for an older app", "", true)
	s.left = map[string]time.Time{"off": time.Now().Add(-time.Second)}
	merges("its computer was there a moment ago", "new", false)
	s.left["off"] = time.Now().Add(-awayFor)
	merges("its computer is off since a while", "new", true)
	s.computers["off"] = &link{id: "off", stop: make(chan struct{})}
	merges("its computer is back", "new", false)
}

// Who hears that a session is in the way can only do something about it if it
// knows which one. What it may not see keeps its name.
func TestARefusedMergeSaysWhichSessionIsInTheWay(t *testing.T) {
	s, err := New(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	who := map[string]wire.Rule{"c": {Use: wire.Yes, Push: wire.Yes}}
	l := &link{id: "pc", stop: make(chan struct{}), hello: wire.Hello{Accounts: []wire.Account{{ID: "c"}}, Rights: []wire.Folder{{Path: "/w", Direct: true, Who: who}, {Path: "/other", Direct: true, Who: who}}}}
	s.computers["pc"] = l
	begin := func(x wire.Session, evs ...wire.Event) wire.Session {
		t.Helper()
		x.ID, x.Computer, x.Place, x.Account, x.Model = store.NewID(), "pc", wire.Direct, "c", "m"
		id, _, err := s.store.Create(x, "go", "me")
		if err == nil {
			_, err = s.store.Append(id, append([]wire.Event{{Kind: wire.PRs, PRs: []wire.PR{{Repo: "me/shop", Number: 3, State: wire.Review}}}}, evs...)...)
		}
		if err != nil {
			t.Fatal(err)
		}
		if x, err = s.store.Session(id); err != nil {
			t.Fatal(err)
		}
		return x
	}
	boss := begin(wire.Session{Title: "boss", Role: wire.Coordinator, Folder: "/w"})
	own := begin(wire.Session{Title: "boss with an own model", Role: wire.Coordinator, Folder: "/w", Own: true})
	for _, x := range []wire.Session{boss, own} { // these are at work, but not on that one
		if _, err := s.store.Append(x.ID, wire.Event{Kind: wire.PRs}); err != nil {
			t.Fatal(err)
		}
	}
	for _, x := range []struct {
		what   string
		me     wire.Session
		in     wire.Session
		evs    []wire.Event
		named  bool
		asking bool
	}{
		{"one in its folder", boss, wire.Session{Title: "the hall", Folder: "/w"}, nil, true, false},
		{"one that asks", boss, wire.Session{Title: "the hall", Folder: "/w"}, []wire.Event{{Kind: wire.Ask, ID: "q", Tool: "Bash"}}, true, true},
		{"one in another folder", boss, wire.Session{Title: "the hall", Folder: "/other"}, nil, false, false},
		{"a private one, for an outside model", boss, wire.Session{Title: "the hall", Folder: "/w", Own: true}, nil, false, false},
		{"a private one, for an own model", own, wire.Session{Title: "the hall", Folder: "/w", Own: true}, nil, true, false},
	} {
		done := begin(wire.Session{Title: "ready", Folder: "/w"})
		if _, err := s.store.Append(done.ID, wire.Event{Kind: wire.Got, ID: store.CommandID(s.store.Pending(done.ID)[0]), OK: true}, wire.Event{Kind: wire.Done}); err != nil {
			t.Fatal(err)
		}
		in := begin(x.in, x.evs...)
		_, err := s.supervised(x.me, l, wire.SupervisorAsk{Session: x.me.ID, Do: "pr", Repo: "me/shop", Number: 3})
		if err == nil {
			t.Fatalf("%s: it goes on", x.what)
		}
		why := err.Error()
		if !strings.Contains(why, "still at work on that pull request") || strings.Contains(why, x.in.Title) != x.named || strings.Contains(why, in.ID) != x.named || strings.Contains(why, "may not see") == x.named {
			t.Errorf("%s: %s", x.what, why)
		}
		if strings.Contains(why, "waits for an answer") != x.asking {
			t.Errorf("%s, does it ask: %s", x.what, why)
		}
		for _, id := range []string{in.ID, done.ID} {
			if err := s.store.Delete(id); err != nil {
				t.Fatal(err)
			}
		}
	}
}
