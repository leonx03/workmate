package store

import (
	"slices"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// A lead at rest keeps that a person stopped it, once, until somebody writes in it. Any other
// session has nothing to stop then.
func TestAStopOfALeadAtRest(t *testing.T) {
	for _, role := range []string{wire.Lead, wire.Coordinator, ""} {
		dir := t.TempDir()
		s := open(t, dir)
		id, evs, _ := s.Create(wire.Session{Role: role}, "one", "me")
		add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Done})
		want, by := 0, ""
		if role == wire.Lead {
			want, by = 1, "phone"
		}
		for i, n := range []int{want, 0} {
			if got, err := s.Halt(id, "phone"); err != nil || len(got) != n {
				t.Errorf("%q, press %d: %+v %v", role, i+1, got, err)
			}
			s = open(t, dir)
			if x, _ := s.Session(id); x.Halter != by || x.State != wire.Idle || len(s.Halting(id)) != 0 {
				t.Errorf("%q, press %d: stopped by %q, %s", role, i+1, x.Halter, x.State)
			}
		}
		add(t, s, id, wrote("two"))
		if x, _ := s.Session(id); x.Halter != "" {
			t.Errorf("%q: still stopped by %q", role, x.Halter)
		}
	}
}

// So does one that is stopped in a turn that its agent began by itself.
func TestAStopOfALeadInATurnOfItsOwn(t *testing.T) {
	s := open(t, t.TempDir())
	id, evs, _ := s.Create(wire.Session{Role: wire.Lead}, "one", "me")
	add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Text, Text: "I go on."})
	if got, err := s.Halt(id, "phone"); err != nil || len(got) != 1 || s.HaltsOwn(id) == "" {
		t.Errorf("%+v %v", got, err)
	}
	add(t, s, id, wire.Event{Kind: wire.Done})
	if x, _ := s.Session(id); x.Halter != "phone" || x.State != wire.Idle {
		t.Errorf("stopped by %q, %s", x.Halter, x.State)
	}
}

// What its agent begins by itself after the Stop gets a Stop of its own, once for each turn, and who
// stopped the lead stays the same. A message that waits, and that nobody stopped, lets it go on.
func TestAStopOfWhatAStoppedLeadBegins(t *testing.T) {
	said, done := wire.Event{Kind: wire.Text, Text: "I go on."}, wire.Event{Kind: wire.Done}
	for _, role := range []string{wire.Lead, wire.Coordinator, ""} {
		dir := t.TempDir()
		s := open(t, dir)
		id, evs, _ := s.Create(wire.Session{Role: role}, "one", "me")
		begins := func(what string, want int, evs ...wire.Event) {
			t.Helper()
			add(t, s, id, evs...)
			s = open(t, dir)
			for i, n := range []int{want, 0} {
				if got, err := s.HaltOwn(id); err != nil || len(got) != n || n > 0 && got[0].By != "phone" {
					t.Errorf("%q, %s, look %d: %+v %v", role, what, i+1, got, err)
				}
				s = open(t, dir)
			}
		}
		add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
		if _, err := s.Halt(id, "phone"); err != nil {
			t.Fatal(err)
		}
		one := 0
		if role == wire.Lead {
			one = 1
		}
		begins("the turn that was stopped", 0, said)
		begins("at rest", 0, done)
		begins("only a subagent", 0, wire.Event{Kind: wire.Tool, ID: "1", Parent: "task", Tool: "Read"})
		begins("a turn of its own", one, said)
		begins("the app has that Stop", 0, wire.Event{Kind: wire.Got, ID: "stop:" + s.HaltsOwn(id)}, said)
		begins("the next one", one, done, said)
		if x, _ := s.Session(id); x.Halter != "phone" {
			t.Errorf("%q: stopped by %q", role, x.Halter)
		}
		begins("with a message", 0, done, wrote("two"), said)
	}
	// Its coordinator stopped the turn, and what a person wrote before that still waits.
	s := open(t, t.TempDir())
	id, evs, _ := s.Create(wire.Session{Role: wire.Lead}, "one", "me")
	add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wrote("two"))
	if _, err := s.HaltTurn(id, wire.Coordinator); err != nil {
		t.Fatal(err)
	}
	add(t, s, id, done, said)
	if got, err := s.HaltOwn(id); err != nil || len(got) != 0 {
		t.Errorf("a message waits: %+v %v", got, err)
	}
}

// What Workmate told a lead goes with a Stop too if no model read it yet, and then the lead did not
// hear it. What it read, it heard.
func TestAStopTakesBackWhatALeadWasTold(t *testing.T) {
	fault, checked := wire.Fault{Repo: "me/shop", Number: 3, Commit: "c1"}, wire.Checked{Repo: "me/shop", Number: 3, Commit: "c1", State: wire.ChecksPassed}
	report := func(name string, about, upto int64) wire.Event {
		return wire.Event{Kind: wire.User, ID: name, Text: "a report", By: wire.Self, From: "kid", About: about, Upto: upto, Account: "a", Model: "m"}
	}
	last := report("last", 9, 12)
	last.Faults, last.Checks = []wire.Fault{fault}, []wire.Checked{checked}
	waits := wire.Event{Kind: wire.User, ID: "waits", Text: "a wait", By: wire.Self, From: "kid", Waits: 7, Account: "a", Model: "m"}
	ended := wire.Event{Kind: wire.User, ID: "ended", Text: "a merge", By: wire.Self, From: "kid", Lands: []string{"l1"}, Account: "a", Model: "m"}
	land := wire.Land{ID: "l1", Repo: "me/shop", Number: 4, Commit: "d1", State: wire.LandAsked}
	over := land
	over.State = wire.LandMerged

	for what, turn := range map[string]bool{"in a turn": true, "before its turn": false} {
		for _, all := range []bool{false, true} {
			dir := t.TempDir()
			s := open(t, dir)
			id, evs, _ := s.Create(wire.Session{Role: wire.Lead, Account: "a", Model: "m"}, "one", "phone")
			add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true},
				wire.Event{Kind: wire.Landing, Landing: &land}, wire.Event{Kind: wire.Landing, Landing: &over}, wire.Event{Kind: wire.Done},
				report("first", 2, 5), wire.Event{Kind: wire.Got, ID: ofUser + "first", OK: true})
			if !turn {
				add(t, s, id, wire.Event{Kind: wire.Done})
			}
			add(t, s, id, report("second", 6, 8), waits, ended, last)
			hears := func(when string, about, upto, wait int64, told bool) {
				t.Helper()
				for how, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
					left, _ := s.Landed(id)
					if s.Heard(id, "kid") != about || s.HeardUpto(id, "kid") != upto || s.HeardWait(id, "kid") != wait || s.Told(id, fault) != told || s.Knows(id, checked) != told || (len(left) == 0) != told {
						t.Errorf("%s, all %v, %s, %s: %d %d %d %v %v %+v", what, all, when, how, s.Heard(id, "kid"), s.HeardUpto(id, "kid"), s.HeardWait(id, "kid"), s.Told(id, fault), s.Knows(id, checked), left)
					}
				}
			}
			hears("before", 9, 12, 7, true)
			halt := s.Halt
			if all {
				halt = s.HaltAll
			}
			if evs, err := halt(id, "phone"); err != nil || len(evs) != 1 || len(evs[0].Names) != 4 {
				t.Fatalf("%+v %v", evs, err)
			}
			if _, err := s.SettleHere(id); err != nil {
				t.Fatal(err)
			}
			if turn {
				add(t, s, id, turned(true), wire.Event{Kind: wire.Done})
			}
			hears("after", 2, 5, 0, false)
			if x, _ := s.Session(id); x.State != wire.Idle || x.Halter != "phone" || len(x.Undone) != 0 || len(s.Pending(id)) != 0 {
				t.Errorf("%s: %s, stopped by %q, %+v can be sent again, %+v waits", what, x.State, x.Halter, x.Undone, s.Pending(id))
			}
			add(t, s, id, report("again", 9, 12))
			if s.Heard(id, "kid") != 9 {
				t.Errorf("%s: told again, it heard %d", what, s.Heard(id, "kid"))
			}
		}
	}
}

// A Stop from before it named those says nothing of them, so no lead wakes up for an old one.
func TestAnOldStopOfALeadTellsNothingAgain(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Role: wire.Lead}, "one", "phone")
	add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Done},
		wire.Event{Kind: wire.User, ID: "r", By: wire.Self, From: "kid", About: 2}, wire.Event{Kind: wire.Halt, By: "phone"},
		wire.Event{Kind: wire.Got, ID: ofUser + "r"}, wire.Event{Kind: wire.Done})
	for _, s := range []*Store{s, open(t, dir)} {
		if got := s.Heard(id, "kid"); got != 2 {
			t.Errorf("it heard %d", got)
		}
	}
}

// What somebody wrote before the Stop, and that still gets a turn after it, ends the stop.
func TestALeadGoesOnWithWhatWaited(t *testing.T) {
	s := open(t, t.TempDir())
	id, evs, _ := s.Create(wire.Session{Role: wire.Lead, Parent: "boss"}, "one", "phone")
	task := wire.Event{Kind: wire.User, ID: "t", Text: "and this", By: wire.Coordinator, From: "boss"}
	add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, task)
	if got, err := s.HaltAll(id, "phone"); err != nil || len(got) != 1 || slices.Contains(got[0].Names, ofUser+"t") {
		t.Fatalf("%+v %v", got, err)
	}
	add(t, s, id, turned(true), wire.Event{Kind: wire.Done})
	if x, _ := s.Session(id); x.Halter != "phone" {
		t.Errorf("before its turn: stopped by %q", x.Halter)
	}
	add(t, s, id, wire.Event{Kind: wire.Got, ID: ofUser + "t", OK: true})
	if x, _ := s.Session(id); x.Halter != "" || x.State != wire.Running {
		t.Errorf("at work with it: stopped by %q, %s", x.Halter, x.State)
	}
}

// What Workmate let wait behind the turn that is stopped begins no turn after it either: here what
// was ended for an update.
func TestAStopTakesBackANoteToALead(t *testing.T) {
	for _, all := range []bool{false, true} {
		dir := t.TempDir()
		s := open(t, dir)
		id, evs, _ := s.Create(wire.Session{Role: wire.Lead}, "one", "phone")
		add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
		note, err := s.AfterUpdate(id, "This was ended: serve")
		if err != nil || len(note) != 1 {
			t.Fatal(note, err)
		}
		halt := s.Halt
		if all {
			halt = s.HaltAll
		}
		if got, err := halt(id, "phone"); err != nil || len(got) != 1 || !slices.Contains(got[0].Names, CommandID(note[0])) {
			t.Fatalf("%+v %v", got, err)
		}
		if _, err := s.SettleHere(id); err != nil {
			t.Fatal(err)
		}
		add(t, s, id, turned(true), wire.Event{Kind: wire.Done})
		for _, s := range []*Store{s, open(t, dir)} {
			if x, _ := s.Session(id); x.State != wire.Idle || x.Halter != "phone" || s.Leaves(id, CommandID(note[0])) {
				t.Errorf("all %v: %s, stopped by %q", all, x.State, x.Halter)
			}
		}
	}
}

// What waits for a limit until the turn before it has ended, waits on while a lead is stopped, also
// after a summary.
func TestANoteBehindALimitWaitsForAMessage(t *testing.T) {
	s := open(t, t.TempDir())
	id, evs, _ := s.Create(wire.Session{Role: wire.Lead, Account: "a", Model: "m"}, "one", "phone")
	add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
	if got, err := s.AfterUpdate(id, "This was ended: serve", wire.AtLimit{Account: "a", Model: "m", Goes: 1}); err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	if _, err := s.Halt(id, "phone"); err != nil {
		t.Fatal(err)
	}
	add(t, s, id, turned(true), wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Compact, ID: "c"},
		wire.Event{Kind: wire.Got, ID: "compact:c", OK: true}, wire.Event{Kind: wire.Compacted}, wire.Event{Kind: wire.Done})
	if x, _ := s.Session(id); x.Limit != nil || x.Halter != "phone" || x.State != wire.Idle {
		t.Errorf("%s, waits %+v, stopped by %q", x.State, x.Limit, x.Halter)
	}
	add(t, s, id, wrote("two"), wire.Event{Kind: wire.Got, ID: ofUser + "two", OK: true}, wire.Event{Kind: wire.Done})
	if x, _ := s.Session(id); x.Limit == nil {
		t.Error("after a message it does not hear it")
	}
}

// A turn that ended on a limit while a message waited behind it does not wait again once a Stop took
// that message back.
func TestAStopOfWhatWaitedBehindALimit(t *testing.T) {
	for role, waits := range map[string]bool{wire.Lead: false, "": true} {
		s := open(t, t.TempDir())
		id, evs, _ := s.Create(wire.Session{Role: role, Account: "a", Model: "m"}, "one", "phone")
		add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Text, Text: "I begin."}, wrote("two"))
		if _, err := s.EndAtLimit(id, wire.Event{Kind: wire.Done, Text: "limit"}, wire.AtLimit{Account: "a", Model: "m", Goes: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.HaltAll(id, "phone"); err != nil {
			t.Fatal(err)
		}
		add(t, s, id, wire.Event{Kind: wire.TakeBack, ID: ofUser + "two", OK: true, Why: wire.OrderStopped, Src: "app", N: nextN()})
		if x, _ := s.Session(id); busyNow(x) || (x.Limit != nil) != waits || x.Halter != "phone" {
			t.Errorf("%q: %s, waits %+v, stopped by %q", role, x.State, x.Limit, x.Halter)
		}
	}
}

func busyNow(x wire.Session) bool { return x.State == wire.Running || x.State == wire.Asking }
