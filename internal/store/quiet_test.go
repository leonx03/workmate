package store

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// hiding ends a turn, and gives what the rule of the server heard of it.
func (w *work) hiding(hides bool, evs ...wire.Event) *Ended {
	w.Helper()
	var got *Ended
	for i := range evs {
		w.at += 1000
		evs[i].At, evs[i].Src = w.at, "app"
		evs[i].N = w.at
	}
	if _, err := w.s.AppendHiding(w.id, func(e Ended) *wire.Event {
		if got = &e; !hides {
			return nil
		}
		return &wire.Event{At: w.at + 5, Kind: wire.Quiet, Threads: []string{"k"}, Quiet: &wire.QuietTurn{First: e.Steps[0].Seq, Last: e.Steps[len(e.Steps)-1].Seq}}
	}, evs...); err != nil {
		w.Fatal(err)
	}
	return got
}

// ready is a session at rest after a turn that shows, in which a report began a turn.
func readyToHide(t *testing.T) *work {
	w := atWork(t)
	w.step(wire.Event{Kind: wire.Text, Text: "It is at work."}, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 1}}, wire.Event{Kind: wire.Done, MS: 5})
	w.next(wire.Event{From: "k", By: "Workmate", Text: "It ended.", About: 3, Fine: true})
	return w
}

func theEnd() []wire.Event {
	return []wire.Event{{Kind: wire.Text, Text: "Nothing."}, {Kind: wire.Turned, Turn: &wire.Turn{Out: 1}}, {Kind: wire.Done, MS: 5}}
}

func (w *work) sum() wire.Session {
	w.Helper()
	x, err := w.s.Session(w.id)
	if err != nil {
		w.Fatal(err)
	}
	return x
}

// The mark comes back after a restart, with all that is in it, and the row says what it said before.
func TestAHiddenTurnComesBack(t *testing.T) {
	w := readyToHide(t)
	w.at = 9e12 // later than now, so that a step with the time of now is seen
	w.step(wire.Event{Kind: wire.Measured})
	before := w.sum()
	e := w.hiding(true, theEnd()...)
	if e == nil || len(e.Steps) != 5 || e.Steps[0].Kind != wire.Got || e.Steps[4].Kind != wire.Done || !e.Msg.Fine {
		t.Fatalf("%+v", e)
	}
	x := w.sum()
	if x.State != wire.Idle || x.Shown != 6 || x.Ended != 12 || w.now().Text != "It is at work." {
		t.Errorf("%+v %+v", x, w.now())
	}
	if x.Updated != w.at || x.Updated <= before.Updated { // the mark itself is no news
		t.Errorf("it changed at %d, not at %d", x.Updated, w.at)
	}
	read := func(s *Store) []wire.Event {
		evs, err := s.Events(w.id, 0, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		return evs
	}
	evs := read(w.s)
	if again := read(open(t, w.dir)); !reflect.DeepEqual(evs, again) {
		t.Errorf("after a restart it is %+v, not %+v", again, evs)
	}
	last := evs[len(evs)-1]
	if last.Kind != wire.Quiet || !slices.Equal(last.Threads, []string{"k"}) || last.Quiet == nil || *last.Quiet != (wire.QuietTurn{First: 8, Last: 12}) || !evs[6].Fine {
		t.Errorf("%+v %+v", last, evs[6])
	}
	// A second one still counts from the last that shows.
	w.next(wire.Event{From: "k", By: "Workmate", Text: "It ended.", About: 3, Fine: true})
	if e := w.hiding(true, theEnd()...); e == nil || w.sum().Shown != 6 || w.now().Text != "It is at work." {
		t.Errorf("%+v %+v", e, w.sum())
	}
	w.next(wire.Event{From: "k", By: "Workmate", Text: "It ended.", About: 3, Fine: true})
	if e := w.hiding(false, theEnd()...); e == nil {
		t.Error("the store does not tell of it")
	}
	if x := w.sum(); x.Shown != 0 || w.now().Text != "Nothing." {
		t.Errorf("after one that shows: %+v", x)
	}
}

// A server from before reads what a newer one kept: it skips each step that it does not know, and
// the turn that the newer one hides counts as any other.
func TestAnOlderServerShowsAHiddenTurn(t *testing.T) {
	w := readyToHide(t)
	w.step(wire.Event{Kind: wire.Asked, Text: "push", Asked: &wire.AskMark{Session: "k", ID: "a1", Seq: 3}},
		wire.Event{Kind: wire.Told, Text: "paint it", Told: &wire.ReplyMark{Session: "k", Seq: 2}},
		wire.Event{Kind: wire.LeftChoice, Choice: &wire.Choice{ID: "c1", Question: "Which colour?", Options: []string{"Red", "Blue"}}})
	w.hiding(true, theEnd()...)
	if x := w.sum(); x.Shown == 0 || w.now().Text != "It is at work." {
		t.Fatalf("this server does not hide it: %+v %+v", x, w.now())
	}
	evs, err := w.s.Events(w.id, 0, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	newer := []string{wire.Asked, wire.Told, wire.LeftChoice, wire.Quiet}
	old := asBefore(t, w.dir, w.id, newer...)
	x, err := old.Session(w.id)
	if err != nil || x.State != wire.Idle || x.Shown != 0 || x.Now == nil || x.Now.Text != "Nothing." {
		t.Errorf("%+v %+v %v", x, x.Now, err)
	}
	got, err := old.Events(w.id, 0, 0, 100)
	if err != nil || len(got) != len(evs) {
		t.Fatalf("%d steps, not %d: %v", len(got), len(evs), err)
	}
	skipped := 0
	for i, ev := range evs {
		if slices.Contains(newer, ev.Kind) {
			skipped++
		} else if got[i].Kind != ev.Kind || got[i].Seq != ev.Seq || got[i].Text != ev.Text {
			t.Errorf("step %d is %+v, not %+v", ev.Seq, got[i], ev)
		}
	}
	if skipped != len(newer) {
		t.Errorf("%d newer steps, not %d", skipped, len(newer))
	}
	if _, err := old.Append(w.id, wire.Event{Kind: wire.User, ID: "next", Text: "and now?"}); err != nil {
		t.Errorf("it does not go on: %v", err)
	}
}

// The mark counts only right behind the end that it is about.
func TestAMarkInAnotherPlaceDoesNothing(t *testing.T) {
	for name, q := range map[string]*wire.QuietTurn{"none": nil, "another end": {First: 8, Last: 6}, "the step before it": {First: 8, Last: 10}} {
		w := readyToHide(t)
		w.step(theEnd()...)
		if w.step(wire.Event{Kind: wire.Quiet, Quiet: q}); w.sum().Shown != 0 {
			t.Errorf("%s: %+v", name, w.sum())
		}
	}
	w := readyToHide(t)
	w.step(theEnd()...)
	w.step(wire.Event{Kind: wire.Measured}, wire.Event{Kind: wire.Quiet, Quiet: &wire.QuietTurn{First: 8, Last: 11}})
	if w.sum().Shown != 0 {
		t.Error("a step lies between them, and it counts")
	}
	if w.step(wire.Event{Kind: wire.Measured}, wire.Event{Kind: wire.Quiet, Quiet: &wire.QuietTurn{First: 8, Last: 14}}); w.sum().Shown != 0 {
		t.Error("it is about a step that is no end, and it counts")
	}
	w = atWork(t) // nothing showed before it, so there is nothing to go back to
	w.step(theEnd()...)
	if w.step(wire.Event{Kind: wire.Quiet, Quiet: &wire.QuietTurn{First: 3, Last: 6}}); w.sum().Shown != 0 {
		t.Error("the first end counts as hidden")
	}
}

// Each thing that the store knows of a turn and that makes it uncertain, by itself.
func TestWhatIsNotCertainIsNotTold(t *testing.T) {
	msg := wire.Event{Seq: 3, Kind: wire.User, From: "k"}
	for name, change := range map[string]func(*session){
		"":                               func(s *session) {},
		"no turn":                        func(s *session) { s.now = nil },
		"two turns":                      func(s *session) { s.turns = 2 },
		"a step came too late":           func(s *session) { s.now.sure = false },
		"a person stopped it":            func(s *session) { s.now.halt = true },
		"nobody knows where it began":    func(s *session) { s.now.got = 0 },
		"another was cut before it":      func(s *session) { s.now.last = &begun{} },
		"others wait behind it":          func(s *session) { s.now.prior = []*begun{{}} },
		"something was open":             func(s *session) { s.now.held = true },
		"it only hears a note":           func(s *session) { s.now.tells = true },
		"a note comes with it":           func(s *session) { s.now.note = "x" },
		"no message began it":            func(s *session) { s.now.msg.Kind = wire.Compact },
		"it goes on after a cut":         func(s *session) { s.now.msg.Cut = "update" },
		"it finishes another turn too":   func(s *session) { s.now.turns = append(slices.Clone(s.now.turns), 2) },
		"a question is open":             func(s *session) { s.asks = map[string]wire.Event{"q": {}} },
		"a message got no turn":          func(s *session) { s.back = []givenBack{{}} },
		"it hears something after it":    func(s *session) { s.later = &begun{} },
		"a turn is cut off":              func(s *session) { s.cut = &begun{} },
		"it waits for an update":         func(s *session) { s.sum.Parked = true },
		"something runs behind it":       func(s *session) { s.behind = true },
		"the turn before it went wrong":  func(s *session) { s.shows.well = false },
		"a person waits":                 func(s *session) { s.pending = append(s.pending, wire.Event{Kind: wire.User, By: "phone"}) },
		"an answer waits":                func(s *session) { s.pending = append(s.pending, wire.Event{Kind: wire.Answer, From: "k"}) },
		"a summary waits":                func(s *session) { s.pending = append(s.pending, wire.Event{Kind: wire.Compact, From: "k"}) },
		"another report waits, and that": func(s *session) { s.pending = append(s.pending, msg) },
	} {
		w := readyToHide(t)
		w.step(theEnd()[:2]...)
		ses, err := w.s.get(w.id)
		if err != nil {
			t.Fatal(err)
		}
		change(ses)
		ses.well.at = 11 // that it ended well
		if got := ses.endsForSure(wire.Event{Seq: 11, Kind: wire.Done}); (got != nil) != (name == "" || strings.HasPrefix(name, "another report")) {
			t.Errorf("%q: %+v", name, got)
		}
		if ses.well.at = 6; ses.endsForSure(wire.Event{Seq: 11, Kind: wire.Done}) != nil {
			t.Errorf("%q: it did not end well", name)
		}
	}
}

// A stop shows also when the turn itself ends well, and so does the turn after it.
func TestAStopAlwaysShows(t *testing.T) {
	w := readyToHide(t)
	w.step(wire.Event{Kind: wire.Halt, By: "phone"})
	if e := w.hiding(true, theEnd()...); e != nil {
		t.Errorf("%+v", e)
	}
	w.next(wire.Event{From: "k", By: "Workmate", Text: "It ended.", About: 3, Fine: true})
	if e := w.hiding(true, theEnd()...); e != nil {
		t.Errorf("the one after it: %+v", e)
	}
	w = readyToHide(t) // at rest, before the turn begins, it is a stop of what comes next
	w.hiding(false, theEnd()...)
	w.step(wire.Event{Kind: wire.Halt, By: "phone"})
	w.next(wire.Event{From: "k", By: "Workmate", Text: "It ended.", About: 3, Fine: true})
	if e := w.hiding(true, theEnd()...); e != nil {
		t.Errorf("after a stop at rest: %+v", e)
	}
	// The stop still counts at the end of a turn whose message waited already, so that end needs nobody. A
	// turn that does not show would take that away.
	report := func() wire.Event {
		return wire.Event{Kind: wire.User, ID: NewID(), From: "k", By: "Workmate", Text: "It ended.", About: 3, Fine: true}
	}
	for _, early := range []bool{false, true} { // whether the next message comes before that end
		w = readyToHide(t)
		wait, next := report(), report()
		w.step(wait, wire.Event{Kind: wire.Halt, By: "phone"})
		w.hiding(false, theEnd()...)
		if early {
			w.step(next)
		}
		w.step(wire.Event{Kind: wire.Got, ID: CommandID(wait), OK: true})
		w.hiding(false, theEnd()...)
		if x := w.sum(); !early && (x.State != wire.Idle || x.Halter == "") {
			t.Fatalf("%+v", x)
		}
		if !early {
			w.step(next)
		}
		w.step(wire.Event{Kind: wire.Got, ID: CommandID(next), OK: true})
		if e := w.hiding(false, theEnd()...); e != nil {
			t.Errorf("early %v: after a turn that waited at a stop: %+v", early, e)
		}
		w.next(report())
		if e := w.hiding(false, theEnd()...); e == nil {
			t.Errorf("early %v: and the one after that is not as always", early)
		}
	}
	w = readyToHide(t) // the same for a turn that the agent begins by itself after that
	w.step(wire.Event{Kind: wire.Halt, By: "phone"})
	w.hiding(false, theEnd()...)
	w.hiding(false, theEnd()...)
	w.next(report())
	if e := w.hiding(false, theEnd()...); e != nil {
		t.Errorf("after a turn that began by itself after a stop: %+v", e)
	}
}

func TestAVeryLongTurnShows(t *testing.T) {
	for n, want := range map[int]bool{MostQuiet - 4: true, MostQuiet - 3: false} {
		w := readyToHide(t)
		evs := make([]wire.Event, n)
		for i := range evs {
			evs[i] = wire.Event{Kind: wire.Measured}
		}
		if e := w.hiding(true, append(evs, theEnd()...)...); (e != nil) != want {
			t.Errorf("with %d steps more: %v", n, e != nil)
		}
	}
}
