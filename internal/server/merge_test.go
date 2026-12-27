package server

import (
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A manager gets to the pull requests of the sessions that it started itself, and
// to no other, also where a coordinator does.
func TestAManagerMergesOnlyOfItsOwnSessions(t *testing.T) {
	s, err := New(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	who := func(c, d string) map[string]wire.Rule {
		return map[string]wire.Rule{"c": {Use: c, Push: wire.Yes}, "d": {Use: d, Push: wire.Yes}}
	}
	l := &link{id: "pc", hello: wire.Hello{Accounts: []wire.Account{{ID: "c"}, {ID: "d"}},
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
	man := begin(boss, wire.Manager, "/w", "d", 2)
	begin(man, "", "/w", "d", 3, 4, 5)
	begin(man, "", "/w", "d", 3)
	begin(man, "", "/w/closed", "d", 6)
	begin(boss, "", "/w", "c", 4, 7)
	second := begin(boss, wire.Manager, "/w", "d")
	begin(second, "", "/w", "d", 8)
	begin("", "", "/w", "c", 5, 9)
	alone := begin("", wire.Manager, "/w", "c")
	begin(alone, "", "/w", "c", 10)
	begin(alone, "", "/other", "c", 11)

	ask := func(id, do, repo string, number int) (wire.Led, error) {
		me, err := s.store.Session(id)
		if err != nil {
			t.Fatal(err)
		}
		return s.led(me, l, wire.Lead{Session: id, Do: do, Repo: repo, Number: number})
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
		{"of another manager", man, 8, false},
		{"of a person", man, 9, false},
		{"of nobody", man, 99, false},
		{"of its own, without a coordinator", alone, 10, true},
		{"in another folder", alone, 11, false},
		{"of a manager, without a coordinator", alone, 3, false},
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

	// A coordinator keeps what it had, also under its managers, and only that.
	for number, goes := range map[int]bool{1: false, 2: true, 3: true, 4: true, 6: false, 7: true, 8: true, 9: true, 10: true, 11: false, 99: false} {
		if got, err := ask(boss, "pr", "me/shop", number); (err == nil) != goes || got.Over != "" {
			t.Errorf("a coordinator and %d: %+v %v", number, got, err)
		}
		if got, err := ask(boss, "merge", "me/shop", number); err == nil {
			t.Errorf("a coordinator asks like a manager: %+v", got)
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
	m := newManaged(t)
	kid := m.kid()
	m.finish(m.man, "I wait")
	m.finish(kid, "ready")
	m.pulls(kid, wire.PR{Repo: "a/b", Number: 1, State: wire.Review})
	m.write(m.boss, "merge it") // only one at work can ask it
	merges := func(when string, goes bool) {
		t.Helper()
		for id, do := range map[string]string{m.man: "merge", m.boss: "pr"} {
			_, why := m.ask(wire.Lead{Session: id, Do: do, Repo: "a/b", Number: 1})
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
