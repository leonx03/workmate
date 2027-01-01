package store

import (
	"errors"
	"slices"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

var everyRole = []string{"", wire.Lead, wire.Coordinator}

// halting is a session that a person stopped, of which the turn did not end yet.
func halting(t *testing.T, role string) (again func() *Store, id string) {
	t.Helper()
	dir := t.TempDir()
	s := open(t, dir)
	id, evs, _ := s.Create(wire.Session{Role: role, Account: "a", Model: "m"}, "one", "phone")
	add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Text, Text: "I begin."})
	if got, err := s.HaltAll(id, "phone"); err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	return func() *Store { t.Helper(); return open(t, dir) }, id
}

// isStopped holds a session to whether the Stop of that person counts, also after a new start.
func isStopped(t *testing.T, what string, again func() *Store, id string, want bool) {
	t.Helper()
	s, by := again(), ""
	if want {
		by = "phone"
	}
	x, _ := s.Session(id)
	if _, still := s.Landed(id); x.Halter != by || still != want {
		t.Errorf("%q, %s: stopped by %q, hears nothing %t", x.Role, what, x.Halter, still)
	}
}

// takenBack takes a message back, and the app agrees.
func takenBack(t *testing.T, again func() *Store, id, name string) {
	t.Helper()
	s := again()
	evs, err := s.TakeBack(id, "phone", []string{name})
	if err != nil || len(evs) != 1 {
		t.Fatal(evs, err)
	}
	if order := evs[0].Order; order != "" {
		add(t, s, id, s.Answered(id, wire.Event{Kind: wire.Got, ID: wire.TakeBack + ":" + order, OK: true, Src: "app", N: nextN()}))
	}
}

// A message lifts the Stop, but not if it is taken back before the model read it.
func TestAMessageThatIsTakenBackLiftsNoStop(t *testing.T) {
	said, done := wire.Event{Kind: wire.Text, Text: "I go on."}, wire.Event{Kind: wire.Done}
	for _, role := range everyRole {
		again, id := halting(t, role)
		add(t, again(), id, wrote("two"), wrote("three"))
		isStopped(t, "with two messages", again, id, false)
		takenBack(t, again, id, "two")
		isStopped(t, "with one of them", again, id, false)
		takenBack(t, again, id, "three")
		isStopped(t, "with none", again, id, true)
		add(t, again(), id, wrote("four"))
		isStopped(t, "with a new one", again, id, false)
		takenBack(t, again, id, "four")
		add(t, again(), id, done, said)
		isStopped(t, "in a turn of its own", again, id, true)
		if evs, err := again().HaltOwn(id); err != nil || len(evs) != 1 || evs[0].ID == "" {
			t.Errorf("%q: %+v %v", role, evs, err)
		}

		// As long as the app did not give it back, the model can still read it.
		again, id = halting(t, role)
		add(t, again(), id, wrote("two"), wire.Event{Kind: wire.Got, ID: wire.Has + ofUser + "two", Cuts: true})
		if evs, err := again().TakeBack(id, "phone", []string{"two"}); err != nil || len(evs) != 1 || evs[0].Order == "" {
			t.Fatal(evs, err)
		}
		isStopped(t, "asked back", again, id, false)

		// The model got the first one, so the session goes on.
		again, id = halting(t, role)
		add(t, again(), id, wrote("two"), turned(true), done, wire.Event{Kind: wire.Got, ID: ofUser + "two", OK: true}, wrote("three"))
		takenBack(t, again, id, "three")
		isStopped(t, "at work with a message", again, id, false)
	}
}

// Workmate can have told something behind such a message. That goes with the Stop that holds again, also
// if the agent is at work with it already, and it is told again later.
func TestWhatStoodBehindAMessageThatIsTakenBack(t *testing.T) {
	report := wire.Event{Kind: wire.User, ID: "r", Text: "a report", By: wire.Self, From: "kid", About: 2, Upto: 5, Account: "a", Model: "m"}
	for _, role := range []string{wire.Lead, wire.Coordinator} {
		again, id := halting(t, role)
		add(t, again(), id, wrote("two"), report)
		takenBack(t, again, id, "two")
		for i, n := range []int{1, 0} {
			if evs, err := again().HaltOwn(id); err != nil || len(evs) != n || n > 0 && !slices.Equal(evs[0].Names, []string{ofUser + "r"}) {
				t.Errorf("%q, look %d: %+v %v", role, i+1, evs, err)
			}
		}
		add(t, again(), id, wire.Event{Kind: wire.TakeBack, ID: ofUser + "r", OK: true, Why: wire.OrderStopped, Src: "app", N: nextN()})
		if n := again().Heard(id, "kid"); n != 0 {
			t.Errorf("%q: it heard of %d", role, n)
		}
		if l := again().Retell(id); len(l) != 1 || !slices.Equal(l[0].Words, []string{"kid", nobodyKnows}) {
			t.Errorf("%q: it does not keep whose words that had: %+v", role, l)
		}

		again, id = halting(t, role)
		add(t, again(), id, wrote("two"), report)
		takenBack(t, again, id, "two")
		add(t, again(), id, turned(true), wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Got, ID: ofUser + "r", OK: true})
		if evs, err := again().HaltOwn(id); err != nil || len(evs) != 1 || !slices.Equal(again().Halting(id), []string{ofUser + "r"}) {
			t.Errorf("%q, at work with it: %+v %v, stops %q", role, evs, err, again().Halting(id))
		}
		isStopped(t, "at work with a report", again, id, true)
	}
}

// What a person answers to a question is a message too. An end of the question without them is not, and
// neither is an answer that no agent heard.
func TestAnAnswerLiftsTheStop(t *testing.T) {
	ask := wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "x", Parent: "task"}
	for _, role := range everyRole {
		for _, ok := range []bool{true, false} {
			again, id := halting(t, role)
			add(t, again(), id, ask)
			isStopped(t, "a question", again, id, true)
			if _, open, _, err := again().AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "q", OK: ok, By: "phone"}); err != nil || !open {
				t.Fatal(open, err)
			}
			isStopped(t, "answered", again, id, false)
			add(t, again(), id, wire.Event{Kind: wire.Answer, ID: "q", By: "cancelled", Src: "app", N: nextN()})
			isStopped(t, "withdrawn before the agent heard it", again, id, true)
		}
		again, id := halting(t, role)
		add(t, again(), id, ask, wire.Event{Kind: wire.Answer, ID: "q", By: "cancelled", Src: "app", N: nextN()})
		isStopped(t, "nobody answered", again, id, true)
	}
}

// Somebody can press Stop while only a subagent works. What the agent itself does once that ends is not
// stopped by it yet, so that gets a Stop too.
func TestAStopWhileOnlyASubagentWorks(t *testing.T) {
	sub, said := wire.Event{Kind: wire.Tool, ID: "1", Parent: "task", Tool: "Read"}, wire.Event{Kind: wire.Text, Text: "My subagent has ended."}
	for _, role := range everyRole {
		dir := t.TempDir()
		s := open(t, dir)
		id, evs, _ := s.Create(wire.Session{Role: role}, "one", "phone")
		add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Done}, sub)
		if evs, err := s.Halt(id, "phone"); err != nil || len(evs) != 1 || evs[0].ID == "" {
			t.Fatalf("%q: %+v %v", role, evs, err)
		}
		again := func() *Store { return open(t, dir) }
		isStopped(t, "only a subagent", again, id, true)
		sub.ID = "2"
		for i, x := range []struct {
			ev   wire.Event
			want int
		}{{wire.Event{Kind: wire.Got, ID: "stop:" + evs[0].ID}, 0}, {sub, 0}, {said, 1}, {said, 0}} {
			add(t, again(), id, x.ev)
			if evs, err := again().HaltOwn(id); err != nil || len(evs) != x.want {
				t.Errorf("%q, step %d: %+v %v", role, i+1, evs, err)
			}
		}
		add(t, again(), id, wire.Event{Kind: wire.Done})
		isStopped(t, "at the end", again, id, true)
	}
}

// Workmate tells a stopped session nothing, and looks at that in the same moment.
func TestWorkmateTellsAStoppedSessionNothing(t *testing.T) {
	report := wire.Event{Kind: wire.User, ID: "r", Text: "a report", By: wire.Self, From: "kid", About: 2, Account: "a", Model: "m"}
	for _, role := range everyRole {
		again, id := halting(t, role)
		if evs, err := again().Tell(id, report); !errors.Is(err, ErrStopped) || len(evs) != 0 {
			t.Errorf("%q: %+v %v", role, evs, err)
		}
		add(t, again(), id, wrote("two"))
		if evs, err := again().Tell(id, report); err != nil || len(evs) != 1 {
			t.Errorf("%q, after a message: %+v %v", role, evs, err)
		}
	}
}

// Only a person, or who leads a session, stops it. Each other way in which a turn ends leaves it as it is.
func TestWhatIsNoStop(t *testing.T) {
	for _, role := range everyRole {
		for what, end := range map[string]wire.Event{
			"it ended by itself":  {Kind: wire.Done},
			"something was wrong": {Kind: wire.Done, Text: "no such model"},
			"the app went away":   {Kind: wire.Stopped, Cut: wire.CutOff},
			"an update":           {Kind: wire.Stopped, Cut: wire.CutUpdate},
		} {
			dir := t.TempDir()
			s := open(t, dir)
			id, evs, _ := s.Create(wire.Session{Role: role, Account: "a", Model: "m"}, "one", "phone")
			add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Text, Text: "I begin."}, end)
			again := func() *Store { return open(t, dir) }
			isStopped(t, what, again, id, false)
			add(t, again(), id, wire.Event{Kind: wire.Text, Text: "My command has ended."})
			if evs, err := again().HaltOwn(id); err != nil || len(evs) != 0 {
				t.Errorf("%q, %s: %+v %v", role, what, evs, err)
			}
		}
	}
}

// Go on is a message that a person wrote with a press. A Stop takes it back too if no agent has it.
func TestAStopAfterGoOn(t *testing.T) {
	for _, role := range everyRole {
		dir := t.TempDir()
		s := open(t, dir)
		id, evs, _ := s.Create(wire.Session{Role: role, Account: "a", Model: "m"}, "one", "phone")
		add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true}, wire.Event{Kind: wire.Text, Text: "I begin."}, wire.Event{Kind: wire.Stopped, Cut: wire.CutOff})
		if _, err := s.GoOn(id, "phone"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.HaltAll(id, "phone"); err != nil {
			t.Fatal(err)
		}
		for _, p := range s.Pending(id) {
			if s.Leaves(id, CommandID(p)) {
				t.Errorf("%q: %q still goes", role, p.Text)
			}
		}
		isStopped(t, "after Go on", func() *Store { return open(t, dir) }, id, true)
	}
}
