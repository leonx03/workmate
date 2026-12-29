package server

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

func TestTheAccountWithTheMostLeft(t *testing.T) {
	later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	seat := func(id string, limits ...wire.Limit) wire.Account {
		return wire.Account{ID: id, Kind: wire.Claude, SignedIn: true, Models: []wire.Model{{ID: "opus"}}, Limits: limits}
	}
	used := func(name string, percent float64) wire.Limit {
		return wire.Limit{Name: name, Used: percent, Resets: later}
	}
	out := seat("out", used("five_hour", 0))
	out.SignedIn = false
	other := seat("other", used("five_hour", 0))
	other.Kind = wire.OpenAI
	old := seat("old", used("five_hour", 0))
	old.Models = []wire.Model{{ID: "haiku"}}
	both := func(id string, hours, week float64) wire.Account {
		return seat(id, used("five_hour", hours), used("seven_day", week))
	}
	list := func(l ...wire.Account) []wire.Account { return l }
	for _, c := range []struct {
		what, atWork, want string
		list               []wire.Account
		busy               map[string]int // sessions at work
		asks               string         // this one needs a yes first
	}{
		{what: "the most of the week", want: "b", list: list(both("a", 25, 75), both("b", 74, 33))},
		{what: "also with less of the five hours", want: "b", list: list(both("a", 25, 75), both("b", 76, 33))},
		{what: "until those are almost used", want: "a", list: list(both("a", 25, 75), both("b", 90, 33))},
		{what: "and with nothing left of them", want: "a", list: list(both("a", 25, 75), both("b", 100, 33))},
		{what: "all are almost used", want: "b", list: list(both("a", 91, 75), both("b", 97, 33))},
		{what: "almost used is better than nothing", want: "b", list: list(both("a", 10, 100), both("b", 99, 99))},
		{what: "no known limits come after almost used", want: "b", list: list(seat("a"), both("b", 95, 95))},
		{what: "but before nothing left", want: "a", list: list(both("b", 100, 0), seat("a"))},
		{what: "no known limits at all", want: "a", list: list(out, seat("a"))},
		{what: "without a week it is empty", want: "b", list: list(both("a", 0, 1), seat("b", used("five_hour", 80)))},
		{what: "a tie goes by the five hours", want: "b", list: list(both("a", 50, 40), both("b", 20, 40))},
		{what: "and then by the list", want: "a", list: list(both("a", 20, 40), both("b", 20, 40))},
		{what: "only accounts that can do it", want: "b", list: list(out, other, old, seat("b", used("five_hour", 99)))},
		{what: "hours that began again", want: "b", list: list(both("a", 10, 40), seat("b", wire.Limit{Name: "five_hour", Used: 100, Resets: past}, used("seven_day", 30)))},
		{what: "a week that began again", want: "b", list: list(both("a", 10, 40), seat("b", used("five_hour", 50), wire.Limit{Name: "seven_day", Used: 100, Resets: past}))},
		{what: "the week of other models", want: "b", list: list(both("a", 10, 40), seat("b", used("seven_day", 30), used("seven_day_sonnet", 100)))},
		{what: "the week of these models", want: "a", list: list(both("a", 10, 40), seat("b", used("seven_day", 30), used("seven_day_opus", 50)))},
		{what: "one that asks comes last", want: "a", asks: "b", list: list(both("a", 95, 99), both("b", 0, 0))},
		{what: "unless there is no other", want: "b", asks: "b", list: list(out, both("b", 0, 0))},
		{what: "a session stays where it is", atWork: "a", want: "a", list: list(both("a", 95, 99), both("b", 0, 0))},
		{what: "until nothing is left", atWork: "a", want: "b", list: list(both("a", 100, 0), both("b", 20, 20))},
		{what: "or not of the week", atWork: "a", want: "b", list: list(both("a", 0, 100), both("b", 20, 20))},
		{what: "it stays when nobody knows", atWork: "a", want: "a", list: list(seat("a"), both("b", 0, 0))},
		{what: "work counts as five more", want: "b", busy: map[string]int{"a": 2}, list: list(both("a", 0, 31), both("b", 0, 40))},
		{what: "and no more than that", want: "a", busy: map[string]int{"a": 1}, list: list(both("a", 0, 31), both("b", 0, 40))},
		{what: "it counts for the hours too", want: "a", busy: map[string]int{"b": 3}, list: list(both("a", 25, 75), both("b", 75, 33))},
		{what: "it takes nothing really away", want: "a", busy: map[string]int{"a": 9}, list: list(both("a", 60, 60), both("b", 100, 0))},
		{what: "and pushes nobody off", atWork: "a", want: "a", busy: map[string]int{"a": 9}, list: list(both("a", 60, 60), both("b", 0, 0))},
		{what: "it divides where nothing is known", want: "b", busy: map[string]int{"a": 1}, list: list(seat("a"), seat("b"))},
		{what: "nobody", list: list(out, other)},
	} {
		t.Run(c.what, func(t *testing.T) {
			st, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for id, n := range c.busy {
				for range n {
					for _, x := range []wire.Session{{Computer: "pc", Account: id}, {Computer: "another", Account: "b"}} {
						if _, _, err := st.Create(x, "x", "me"); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			hello := wire.Hello{Accounts: c.list}
			if c.asks != "" {
				who := map[string]wire.Rule{c.asks: {Use: wire.Asks}}
				for _, a := range c.list {
					if a.ID != c.asks {
						who[a.ID] = wire.Rule{Use: wire.Yes}
					}
				}
				hello.Rights = []wire.Folder{{Path: "/x", Direct: true, Who: who}}
			}
			got, chosen, _ := (&Server{store: st}).account(&link{id: "pc", hello: hello}, "/x", wire.Direct, "auto:claude", "opus", c.atWork, false)
			if !chosen || got != nil && got.ID != c.want || got == nil && c.want != "" {
				t.Errorf("got %+v, want %q", got, c.want)
			}
		})
	}
}

// together starts sessions of a person at the same moment, and counts them on
// each account.
func (n *net) together(pc string, many int) map[string]int {
	n.t.Helper()
	var wait sync.WaitGroup
	for range many {
		wait.Go(func() {
			if got := n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/w/a", "account": "auto:claude", "model": "big", "text": "x"}); got != 200 {
				n.t.Errorf("it is refused: %d", got)
			}
		})
	}
	wait.Wait()
	on := map[string]int{}
	for _, x := range n.srv.store.List() {
		on[x.Account]++
	}
	return on
}

func week(used float64) []wire.Limit {
	return []wire.Limit{{Name: "five_hour", Used: 10, Resets: in(2 * time.Hour)}, {Name: "seven_day", Used: used, Resets: in(90 * time.Hour)}}
}

func TestSessionsThatStartTogetherAreDivided(t *testing.T) {
	for what, c := range map[string]struct {
		first, second float64 // used of the week
		want          int     // on the first
	}{
		"equal accounts":   {40, 40, 3},
		"one has far more": {10, 70, 6},
		"a little more":    {30, 40, 4},
	} {
		t.Run(what, func(t *testing.T) {
			n, pc := supervisorNet(t)
			n.look(pc, "c", func(a *wire.Account) { a.Limits = week(c.first) })
			n.look(pc, "d", func(a *wire.Account) { a.Limits = week(c.second) })
			if on := n.together(pc, 6); on["c"] != c.want || on["d"] != 6-c.want {
				t.Errorf("%v", on)
			}
		})
	}
}

// The two that a person picks from, and a third that may not work there.
func TestTogetherNobodyGetsWhatMayNot(t *testing.T) {
	n, pc := supervisorNet(t)
	n.rule(pc, "/w/a", "d", wire.Rule{Use: wire.No})
	if on := n.together(pc, 6); on["c"] != 6 {
		t.Errorf("%v", on)
	}
}

// A person, supervisors and reports all choose at the same time. None of
// them waits for another for ever.
func TestChoosingAtTheSameTimeEnds(t *testing.T) {
	n, pc := supervisorNet(t)
	bosses := []string{}
	for _, role := range []string{wire.Coordinator, wire.Manager, wire.Coordinator} {
		bosses = append(bosses, n.begin(pc, "/w/a", "auto:claude", "big", role))
	}
	done := make(chan bool)
	go func() {
		defer close(done)
		var wait sync.WaitGroup
		for _, boss := range bosses {
			wait.Go(func() {
				for range 8 {
					n.srv.supervised(n.session(boss), n.srv.linkOf(pc), wire.SupervisorAsk{Do: "start", Text: "x"})
					for _, x := range n.srv.store.List() {
						if x.Parent != boss {
							continue
						}
						n.srv.store.Append(x.ID, wire.Event{Kind: wire.Done})
						n.srv.report(x.ID)
						n.srv.supervised(n.session(boss), n.srv.linkOf(pc), wire.SupervisorAsk{Do: "send", To: x.ID, Text: "x"})
					}
					n.srv.supervised(n.session(boss), n.srv.linkOf(pc), wire.SupervisorAsk{Do: "look"})
				}
			})
			wait.Go(func() {
				for range 8 {
					n.do("phone", "", "POST", "/api/sessions/"+boss+"/messages", map[string]string{"text": "x", "account": "auto:claude", "model": "big"})
					n.srv.tellHeld(pc)
				}
			})
		}
		wait.Wait()
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("they wait for each other")
	}
	if !slices.ContainsFunc(n.srv.store.List(), func(x wire.Session) bool { return x.Parent != "" }) {
		t.Error("nothing started")
	}
}

// During an update of the app nothing goes to an agent, but the account is chosen
// when the message comes, and what waits counts as work.
func TestWhatWaitsForAnUpdateIsDividedToo(t *testing.T) {
	n, pc := supervisorNet(t)
	boss := n.begin(pc, "/w/a", "auto:claude", "big", wire.Coordinator)
	first := n.begin(pc, "/w/a", "auto:claude", "big", "")
	n.srv.updates.now = update{ID: "u", Computer: pc, Phase: wire.UpdateHolding}
	n.happen(first, wire.Event{Kind: wire.Got, OK: true, ID: wire.User + ":" + n.srv.store.Pending(first)[0].ID}, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
	if x := n.session(first); !x.Parked || x.Account != "d" {
		t.Fatalf("%+v", x)
	}
	on := map[string]int{}
	for range 4 {
		got, why := n.ask(wire.SupervisorAsk{Session: boss, Do: "start", Text: "x"})
		if why != "" {
			t.Fatal(why)
		}
		x := n.started(got)
		if on[x.Account]++; !x.Auto || len(n.srv.store.Pending(x.ID)) != 1 {
			t.Errorf("%+v", x)
		}
	}
	if on["c"] != 2 || on["d"] != 2 {
		t.Errorf("%v", on)
	}
	// It stays where it was, also with more left elsewhere.
	n.look(pc, "d", func(a *wire.Account) { a.Limits = week(98) })
	if code, why := n.say(first, "auto:claude", "big"); code != 204 {
		t.Error(code, why)
	}
	n.srv.finishUpdate("u", wire.UpdateOff, "")
	if x := n.session(first); x.Parked || x.Account != "d" || !x.Auto {
		t.Errorf("%+v", x)
	}
}
