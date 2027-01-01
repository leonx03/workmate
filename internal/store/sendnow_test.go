package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// atTheApp is a message of a person that the app has, and that the model can read at once.
func atTheApp(name string) []wire.Event {
	return []wire.Event{wrote(name), {Kind: wire.Got, ID: wire.Has + ofUser + name, Cuts: true, Src: "app", N: int64(len(name)) + nextN()}}
}

var steps int64

func nextN() int64 { steps += 100; return steps }

// does is what the app answers to all that it was asked.
func does(t *testing.T, s *Store, id string, ok bool) {
	t.Helper()
	list := s.Orders(id)
	if len(list) == 0 {
		t.Fatal("nothing was asked")
	}
	for _, c := range list {
		add(t, s, id, s.Answered(id, wire.Event{Kind: wire.Got, ID: c.Type + ":" + c.ID, OK: ok, Src: "app", N: nextN()}))
	}
}

func waiting(t *testing.T, s *Store, id string) (names []string) {
	t.Helper()
	for _, p := range s.Pending(id) {
		if ForAgent(p.Kind) {
			names = append(names, p.ID)
		}
	}
	return names
}

// asBefore is the log as a server from before Read takes it: it does not know the newer steps,
// nor that a step says nothing any more. Also names more steps that it does not know.
func asBefore(t *testing.T, dir, id string, also ...string) *Store {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, id+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	to, lines := t.TempDir(), []string{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatal(err)
		}
		if kind, _ := ev["kind"].(string); slices.Contains(append(also, wire.Given, wire.Read, wire.TakeBack, wire.SendNow), kind) {
			ev = map[string]any{"kind": "of a later version", "at": ev["at"]}
		}
		delete(ev, "past")
		delete(ev, "names")
		b, _ := json.Marshal(ev)
		lines = append(lines, string(b))
	}
	if err := os.WriteFile(filepath.Join(to, id+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return open(t, to)
}

// The first press counts, whatever it is, and the one after it hears why it does nothing.
func TestTheFirstPressCounts(t *testing.T) {
	s, id := begunOne(t, t.TempDir())
	add(t, s, id, slices.Concat(atTheApp("two"), atTheApp("three"), atTheApp("four"))...)
	press := func(what string, evs []wire.Event, err error, want int, why error) {
		t.Helper()
		if len(evs) != want || !errors.Is(err, why) {
			t.Errorf("%s: %+v %v, not %d steps and %v", what, evs, err, want, why)
		}
	}
	evs, err := s.TakeBack(id, "phone", []string{"two", "two"})
	press("take back", evs, err, 1, nil)
	evs, err = s.TakeBack(id, "tablet", []string{"two"})
	press("take back again", evs, err, 0, ErrTaking)
	evs, err = s.SendNow(id, "tablet", []string{"two"})
	press("Send now after take back", evs, err, 0, ErrTaking)
	evs, err = s.TakeBack(id, "tablet", []string{"three", "two"})
	press("take back of one that is free and one that is not", evs, err, 0, ErrTaking)

	evs, err = s.SendNow(id, "phone", []string{"two", "three"})
	if press("Send now", evs, err, 1, nil); err == nil && !slices.Equal(evs[0].Names, []string{ofUser + "three"}) {
		t.Errorf("Send now is about %q", evs[0].Names)
	}
	evs, err = s.SendNow(id, "phone", []string{"three"})
	press("a double Send now", evs, err, 0, nil)
	evs, err = s.TakeBack(id, "tablet", []string{"three"})
	press("take back after Send now", evs, err, 0, ErrSending)

	x, _ := s.Session(id)
	if u := x.Unread; len(u) != 3 || !u[0].Taking || u[0].Back || u[0].Now || !u[1].Sending || u[1].Back || u[1].Now || u[2].Taking || u[2].Sending || !u[2].Back || !u[2].Now {
		t.Errorf("%+v", u)
	}
	does(t, s, id, true)
	if got := waiting(t, s, id); !slices.Equal(got, []string{"three", "four"}) {
		t.Errorf("still waiting: %q", got)
	}
	if x, _ := s.Session(id); !x.Unread[0].Sending || len(s.Orders(id)) != 0 {
		t.Errorf("until the model read it, it is being sent: %+v", x.Unread[0])
	}
	add(t, s, id, readOf("three"))
	for _, late := range []string{"two", "three", "nobody"} {
		evs, err = s.TakeBack(id, "phone", []string{late})
		press("a late take back of "+late, evs, err, 0, ErrTooLate)
		evs, err = s.SendNow(id, "phone", []string{late})
		press("a late Send now of "+late, evs, err, 0, ErrTooLate)
	}
}

// The server can start again after each step. Until the app answered it has the same to ask, with
// the same ID, and after that nothing.
func TestAnOrderOutlivesTheServer(t *testing.T) {
	for _, now := range []bool{false, true} {
		for _, ok := range []bool{false, true} {
			dir := t.TempDir()
			s, id := begunOne(t, dir)
			add(t, s, id, atTheApp("two")...)
			press := s.TakeBack
			if now {
				press = s.SendNow
			}
			if _, err := press(id, "phone", []string{"two"}); err != nil {
				t.Fatal(err)
			}
			asked := s.Orders(id)
			if len(asked) != 1 || asked[0].ID == "" || !slices.Equal(asked[0].Only, []string{ofUser + "two"}) {
				t.Fatalf("%+v", asked)
			}
			s = open(t, dir)
			if !reflect.DeepEqual(s.Orders(id), asked) {
				t.Errorf("now %v: %+v, not %+v", now, s.Orders(id), asked)
			}
			s.Settle(id, true) // the same app links
			if evs, err := s.SettleOrders(id, true); evs != nil || err != nil || !reflect.DeepEqual(s.Orders(id), asked) {
				t.Errorf("now %v, a new link: %+v %v", now, evs, err)
			}
			if s.Leaves(id, ofUser+"two") && !now {
				t.Error("what is taken back goes to the app again")
			}
			does(t, s, id, ok)
			was, _ := s.Session(id)
			s = open(t, dir)
			x, _ := s.Session(id)
			if len(s.Orders(id)) != 0 || !reflect.DeepEqual(x.Unread, was.Unread) {
				t.Errorf("now %v, answered %v: %+v, not %+v", now, ok, x.Unread, was.Unread)
			}
			// The same answer once more, for an app that did not hear that it was kept.
			add(t, s, id, s.Answered(id, wire.Event{Kind: wire.Got, ID: asked[0].Type + ":" + asked[0].ID, OK: ok, Src: "app", N: nextN()}))
			left := waiting(t, s, id)
			switch {
			case !now && ok:
				if len(left) != 0 || x.State != wire.Running {
					t.Errorf("taken back: %q %s", left, x.State)
				}
			case ok:
				if len(left) != 1 || !x.Unread[0].Sending {
					t.Errorf("sent now: %q %+v", left, x.Unread)
				}
			default: // it was too late, or the app could not: it waits as before
				if len(left) != 1 || x.Unread[0].Sending || x.Unread[0].Taking || !x.Unread[0].Back || !x.Unread[0].Now {
					t.Errorf("now %v, and the app could not: %+v", now, x.Unread)
				}
			}
			add(t, s, id, wire.Event{Kind: wire.Done})
			if x, _ := s.Session(id); (x.State == wire.Idle) != (len(left) == 0) {
				t.Errorf("after the end it is %s with %q", x.State, left)
			}
		}
	}
}

// An app that is another one now, or that is older, never leaves a press without an end.
func TestAnOrderForAnotherApp(t *testing.T) {
	for name, c := range map[string]struct {
		known, knows bool
		left         []string
		asks         int
	}{
		"the same app":                         {true, true, []string{"two", "three"}, 2},
		"a new start: take back is done here":  {false, true, []string{"three"}, 1},
		"an older one that has them":           {true, false, []string{"two", "three"}, 0},
		"an older one that does not have them": {false, false, []string{"three"}, 0},
	} {
		s, id := begunOne(t, t.TempDir())
		add(t, s, id, slices.Concat(atTheApp("two"), atTheApp("three"))...)
		if _, err := s.TakeBack(id, "phone", []string{"two"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SendNow(id, "phone", []string{"three"}); err != nil {
			t.Fatal(err)
		}
		s.Settle(id, c.known)
		if _, err := s.SettleOrders(id, c.knows); err != nil {
			t.Fatal(err)
		}
		if got := waiting(t, s, id); !slices.Equal(got, c.left) || len(s.Orders(id)) != c.asks {
			t.Errorf("%s: %q wait and %+v is asked", name, got, s.Orders(id))
		}
	}
}

// What never left the server is back at once, also after a new start, and its words are gone for
// every model and page. Only what is with the server is.
func TestTakenBackOnTheServer(t *testing.T) {
	dir := t.TempDir()
	s, id := begunOne(t, dir)
	add(t, s, id, wrote("two"), wrote("three"))
	if evs, err := s.TakeBack(id, "phone", []string{"two"}); err != nil || len(evs) == 0 || !evs[0].OK || len(s.Orders(id)) != 0 {
		t.Fatalf("%+v %v", evs, err)
	}
	for how, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
		if got := waiting(t, s, id); !slices.Equal(got, []string{"three"}) || s.Leaves(id, ofUser+"two") {
			t.Errorf("%s: %q wait", how, got)
		}
		said := []string{s.History(id, 1000, 1<<20)}
		if err := s.Walk(id, func(ev wire.Event) { said = append(said, ev.Text) }); err != nil {
			t.Fatal(err)
		}
		evs, err := s.Events(id, 0, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for i, ev := range evs {
			if said = append(said, ev.Text); ev.Seq != int64(i)+1 {
				t.Errorf("%s: step %d is at place %d", how, i+1, ev.Seq)
			}
		}
		all := strings.Join(said, "\n")
		if strings.Contains(all, "text of two") || !strings.Contains(all, "text of three") {
			t.Errorf("%s: %s", how, all)
		}
	}
}

// A Stop takes back all that waits, and wins over what was pressed before it. The model gets none
// of it, and a person can send it again.
func TestAStopTakesBackWhatWaits(t *testing.T) {
	for _, pressed := range []string{"", wire.SendNow, wire.TakeBack} {
		dir := t.TempDir()
		s, id := begunOne(t, dir)
		add(t, s, id, atTheApp("two")...)
		add(t, s, id, wrote("three"))
		if pressed == wire.SendNow {
			s.SendNow(id, "phone", []string{"two"})
		} else if pressed == wire.TakeBack {
			s.TakeBack(id, "phone", []string{"two"})
		}
		halt, err := s.HaltAll(id, "tablet")
		if err != nil || len(halt) != 1 || !slices.Equal(halt[0].Names, []string{ofUser + "two", ofUser + "three"}) {
			t.Fatalf("%q: %+v %v", pressed, halt, err)
		}
		if _, err := s.SettleHere(id); err != nil {
			t.Fatal(err)
		}
		x, _ := s.Session(id)
		if got := waiting(t, s, id); !slices.Equal(got, []string{"two"}) || s.Leaves(id, ofUser+"two") || x.Unread != nil || x.State != wire.Running {
			t.Errorf("%q: %q wait, %s, %+v", pressed, got, x.State, x.Unread)
		}
		for _, c := range s.Orders(id) {
			if c.Type == wire.SendNow {
				t.Errorf("%q: after a Stop it still asks %+v", pressed, c)
			}
		}
		if evs, err := s.SendNow(id, "phone", []string{"two", "three"}); evs != nil || !errors.Is(err, ErrTooLate) {
			t.Errorf("%q: Send now after a Stop: %+v %v", pressed, evs, err)
		}
		s = open(t, dir)
		add(t, s, id, wire.Event{Kind: wire.TakeBack, ID: ofUser + "two", OK: true, Why: wire.OrderStopped, Src: "app", N: nextN()}, turned(true), wire.Event{Kind: wire.Done})
		for how, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir), "on a server from before": asBefore(t, dir, id)} {
			x, _ := s.Session(id)
			if x.State != wire.Idle || len(s.Pending(id)) != 0 || s.Busy(id) {
				t.Errorf("%q, %s: %s with %+v", pressed, how, x.State, s.Pending(id))
			}
			if how != "on a server from before" && len(x.Undone) != 3 {
				t.Errorf("%q, %s: %+v can be sent again", pressed, how, x.Undone)
			}
		}
	}
}

// An app cannot end a message that nobody stopped by saying that it did not go.
func TestAnAppTakesNothingBackByItself(t *testing.T) {
	s, id := begunOne(t, t.TempDir())
	add(t, s, id, atTheApp("two")...)
	add(t, s, id, wire.Event{Kind: wire.TakeBack, ID: ofUser + "two", OK: true, Why: wire.OrderStopped, Src: "app", N: nextN()})
	if x, _ := s.Session(id); len(x.Unread) != 1 || len(x.Undone) != 0 {
		t.Errorf("%+v %+v", x.Unread, x.Undone)
	}
}

// If the last thing that waits goes away after the end of the turn, the session is at rest, as that
// turn ended.
func TestNothingLeftIsAtRest(t *testing.T) {
	for text, state := range map[string]string{"": wire.Idle, "Not logged in": wire.Failed} {
		dir := t.TempDir()
		s, id := begunOne(t, dir)
		add(t, s, id, wrote("two"), wrote("three"), wire.Event{Kind: wire.Done, Text: text})
		// The next turn is that of two, so only three waits.
		if _, err := s.TakeBack(id, "phone", []string{"three"}); err != nil {
			t.Fatal(err)
		}
		if x, _ := s.Session(id); x.State != wire.Running {
			t.Errorf("%q: %s, and there is one more", text, x.State)
		}
		if _, err := s.TakeBack(id, "phone", []string{"two"}); !errors.Is(err, ErrTooLate) {
			t.Errorf("%q: the message that begins now was taken back: %v", text, err)
		}
		add(t, s, id, wire.Event{Kind: wire.Got, ID: ofUser + "two", OK: true}, wire.Event{Kind: wire.Done, Text: text})
		for how, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			if x, _ := s.Session(id); x.State != state || s.Busy(id) {
				t.Errorf("%q, %s: %s, not %s", text, how, x.State, state)
			}
		}
	}

	// The app took it back just when the turn had ended.
	for text, state := range map[string]string{"": wire.Idle, "Not logged in": wire.Failed} {
		s, id := begunOne(t, t.TempDir())
		add(t, s, id, atTheApp("two")...)
		s.TakeBack(id, "phone", []string{"two"})
		add(t, s, id, wire.Event{Kind: wire.Done, Text: text})
		if x, _ := s.Session(id); x.State != wire.Running {
			t.Errorf("%q: %s before the app said it", text, x.State)
		}
		does(t, s, id, true)
		if x, _ := s.Session(id); x.State != state || s.Busy(id) || x.Ended == 0 {
			t.Errorf("%q: %s, not %s", text, x.State, state)
		}
	}
}

// A server from before Read does not know the steps that say how a message ended. It must not send
// one again that was dealt with, and has to see the same end.
func TestAServerFromBeforeSeesWhatWasDealtWith(t *testing.T) {
	for name, c := range map[string]struct {
		does func(s *Store, id string)
		left []string
	}{
		"nothing yet":                  {func(*Store, string) {}, []string{"two", "three"}},
		"read":                         {func(s *Store, id string) { add(t, s, id, given("two"), readOf("two")) }, []string{"three"}},
		"both read":                    {func(s *Store, id string) { add(t, s, id, readOf("two"), readOf("three")) }, nil},
		"read, and told twice at once": {func(s *Store, id string) { add(t, s, id, readOf("two"), readOf("two")) }, []string{"three"}},
		"taken back here":              {func(s *Store, id string) { s.TakeBack(id, "phone", []string{"three"}) }, []string{"two"}},
		"taken back by the app": {func(s *Store, id string) {
			s.TakeBack(id, "phone", []string{"two"})
			does(t, s, id, true)
		}, []string{"three"}},
		"only asked": {func(s *Store, id string) { s.TakeBack(id, "phone", []string{"two"}) }, []string{"two", "three"}},
	} {
		dir := t.TempDir()
		s, id := begunOne(t, dir)
		add(t, s, id, atTheApp("two")...)
		add(t, s, id, wrote("three"))
		c.does(s, id)
		look := func(when, state string, left []string) {
			t.Helper()
			for how, s := range map[string]*Store{"this one": s, "this one again": open(t, dir), "one from before": asBefore(t, dir, id)} {
				if x, _ := s.Session(id); x.State != state || !slices.Equal(waiting(t, s, id), left) {
					t.Errorf("%s, %s, %s: %s and %q wait, not %s and %q", name, when, how, x.State, waiting(t, s, id), state, left)
				}
			}
		}
		look("in the turn", wire.Running, c.left)
		add(t, s, id, wire.Event{Kind: wire.Done})
		if len(c.left) > 0 {
			look("after its end", wire.Running, c.left)
		}
		for _, one := range c.left {
			add(t, s, id, wire.Event{Kind: wire.Got, ID: ofUser + one, OK: true}, wire.Event{Kind: wire.Done})
		}
		look("at the end", wire.Idle, nil)
	}
}

// A question of a subagent stays open over the end of the turn if that end names it. Any other one
// is closed, as always. One that was withdrawn is closed and is no yes.
func TestAQuestionStaysOverTheEnd(t *testing.T) {
	ask := func(id string) wire.Event { return wire.Event{Kind: wire.Ask, ID: id, Tool: "Bash", Text: "run " + id} }
	for text, state := range map[string]string{"": wire.Idle, "Not logged in": wire.Failed} {
		dir := t.TempDir()
		s, id := begunOne(t, dir)
		sub, far := ask("sub"), ask("far")
		sub.Parent, far.Parent, far.Computer = "helper", "helper", "laptop"
		// The app names them all, and only that of a subagent about this computer can go on.
		add(t, s, id, ask("own"), sub, far, wire.Event{Kind: wire.Done, Text: text, Asks: []string{"own", "sub", "far", "nothing"}})
		for how, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			if x, _ := s.Session(id); x.State != wire.Asking || s.Asked(id, "sub").ID == "" || s.Asked(id, "own").ID != "" || s.Asked(id, "far").ID != "" {
				t.Errorf("%s: %s", how, x.State)
			}
			for name, want := range map[string]string{"own": wire.AskGone, "far": wire.AskGone} {
				m := wire.AskMark{Session: id, ID: name, Seq: map[string]int64{"own": 5, "far": 7}[name]}
				if got, _ := s.EndOfAsk(m); got != want {
					t.Errorf("%s: the mark of %s says %s", how, name, got)
				}
			}
		}
		s = open(t, dir)
		if evs, open, _, err := s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "own", OK: true, By: "phone"}); evs != nil || open || err != nil {
			t.Errorf("the one that is closed takes %+v", evs)
		}
		if evs, open, _, err := s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "sub", OK: true, By: "phone"}); len(evs) != 1 || !open || err != nil {
			t.Errorf("%+v %v %v", evs, open, err)
		}
		if x, _ := s.Session(id); x.State != state {
			t.Errorf("answered, and it is %s, not %s", x.State, state)
		}
	}

	// Send now withdraws it: before a person answered, and just after.
	for _, answered := range []bool{false, true} {
		s := open(t, t.TempDir())
		id, _, _ := s.Create(wire.Session{Title: "T", Computer: "pc", Folder: "/x", Account: "a", Model: "m"}, "one", "phone")
		add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(s.Pending(id)[0]), OK: true}, ask("q"))
		if answered {
			if _, open, _, err := s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "q", OK: true, By: "phone"}); !open || err != nil {
				t.Fatal(open, err)
			}
		}
		add(t, s, id, wire.Event{Kind: wire.Answer, ID: "q", By: "cancelled", Src: "app", N: nextN()})
		if evs, open, _, _ := s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "q", OK: true, By: "phone"}); evs != nil || open {
			t.Errorf("a withdrawn question takes %+v", evs)
		}
		if x, _ := s.Session(id); x.State != wire.Running {
			t.Errorf("%s", x.State)
		}
		evs, err := s.CutOff(id, "gone")
		if x, _ := s.Session(id); err == nil && x.Cut {
			evs, err = s.GoOn(id, "phone")
		}
		if err != nil || len(evs) == 0 || !strings.Contains(evs[len(evs)-1].Text, "cut off") {
			t.Fatalf("it does not go on: %+v %v", evs, err)
		}
		for _, ev := range evs {
			if strings.Contains(ev.Text, "approved") || strings.Contains(ev.Text, "refused") {
				t.Errorf("answered %v: the next agent hears %q", answered, ev.Text)
			}
		}
	}
}

// Of a parked session a Stop takes back what the server holds, for every app: it goes nowhere
// until that turn goes on, and that was stopped.
func TestAStopOfAParkedSessionTakesBackWhatIsHeld(t *testing.T) {
	for _, all := range []bool{false, true} {
		s, id := begunOne(t, t.TempDir())
		add(t, s, id, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "x"}, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{"q"}}, wrote("two"))
		stop := s.Halt
		if all {
			stop = s.HaltAll
		}
		if _, err := stop(id, "phone"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SettleHere(id); err != nil {
			t.Fatal(err)
		}
		x, _ := s.Session(id)
		if x.State != wire.Idle || len(s.Pending(id)) != 0 || !slices.ContainsFunc(x.Undone, func(u wire.Undone) bool { return u.Seq == 7 && !u.Sent }) {
			t.Errorf("all %v: %s %+v %+v", all, x.State, s.Pending(id), x.Undone)
		}
	}
}

// An answer that is with the computer when the turn ends stays only for a subagent that goes on.
func TestAnAnswerStaysForASubagent(t *testing.T) {
	s, id := begunOne(t, t.TempDir())
	add(t, s, id, wire.Event{Kind: wire.Ask, ID: "own", Tool: "Bash"}, wire.Event{Kind: wire.Ask, ID: "sub", Tool: "Bash", Parent: "helper"})
	for _, q := range []string{"own", "sub"} {
		if _, open, _, err := s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: q, OK: true, By: "phone"}); !open || err != nil {
			t.Fatal(open, err)
		}
	}
	add(t, s, id, wire.Event{Kind: wire.Done, Asks: []string{"own", "sub"}})
	if list := s.Pending(id); len(list) != 1 || list[0].ID != "sub" {
		t.Errorf("%+v", list)
	}
}

// What a message changed in the row goes with it when a person takes it back, but not what a
// newer message changed.
func TestATakeBackPutsTheRowBack(t *testing.T) {
	const boss = "bossbossboss"
	work := func(name string) wire.Event {
		return wire.Event{Kind: wire.User, ID: name, Text: name, From: boss, By: "agent", Account: "a", Model: "m", Effort: "low"}
	}
	mine := wire.Event{Kind: wire.User, ID: "mine", Text: "x", By: "phone", Account: "b", Model: "other", Effort: "high", Auto: true, Own: true}
	for what, x := range map[string]struct {
		role  string
		after []wire.Event // the message
		back  []string
		as    []wire.Event // the row is as if only these came
	}{
		"the only one":           {"", nil, []string{"mine"}, nil},
		"in a lead":              {wire.Lead, nil, []string{"mine"}, nil},
		"work came after it":     {"", []wire.Event{work("more")}, []string{"mine"}, []wire.Event{work("more")}},
		"a person wrote again":   {"", []wire.Event{wrote("again")}, []string{"mine"}, []wire.Event{wrote("again")}},
		"the last of two":        {"", []wire.Event{wrote("again")}, []string{"again"}, []wire.Event{mine}},
		"both, the oldest first": {"", []wire.Event{wrote("again")}, []string{"mine", "again"}, nil},
		"both, the newest first": {"", []wire.Event{wrote("again")}, []string{"again", "mine"}, nil},
	} {
		dir := t.TempDir()
		row := func(s *Store, evs ...wire.Event) string {
			id, _, err := s.Create(wire.Session{Title: "T", Role: x.role, Parent: boss, Computer: "pc", Folder: "/x"}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			first := work("first")
			add(t, s, id, first, wire.Event{Kind: wire.Got, ID: ofUser + "first", OK: true}, wire.Event{Kind: wire.Measured, Context: &wire.Context{Used: 5, Size: 9}})
			add(t, s, id, evs...)
			return id
		}
		says := func(s *Store, id string) string {
			y, _ := s.Session(id)
			ses, _ := s.get(id)
			asked := ""
			if ses.asked > 0 { // by name, because the places differ
				evs, _ := s.Events(id, ses.asked-1, ses.asked+1, 1)
				asked = evs[0].ID
			}
			return strings.Join([]string{y.Account, y.Model, y.Effort, y.Asker, asked, strings.Repeat("alone ", y.Alone), map[bool]string{true: "aside"}[y.Aside],
				map[bool]string{true: "wrote"}[y.Wrote], map[bool]string{true: "auto"}[y.Auto], map[bool]string{true: "own"}[y.Own], map[bool]string{true: "measured"}[y.Context != nil]}, "|")
		}
		s := open(t, dir)
		id := row(s, append([]wire.Event{mine}, x.after...)...)
		want := says(s, row(s, x.as...))
		for _, name := range x.back {
			if _, err := s.TakeBack(id, "phone", []string{name}); err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		}
		for how, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			if got := says(s, id); got != want {
				t.Errorf("%s, %s: %s\nnot %s", what, how, got, want)
			}
		}
	}
}

// A question that was asked for a message before its turn can end just before or just after the
// message is gone. Both ways nothing is left to do.
func TestNothingLeftAfterAQuestion(t *testing.T) {
	for _, stop := range []bool{false, true} {
		for _, first := range []string{"back", "question"} {
			dir := t.TempDir()
			s, id := begunOne(t, dir)
			add(t, s, id, atTheApp("two")...)
			add(t, s, id, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "x"}, wire.Event{Kind: wire.Given, ID: ofUser + "two", OK: true, Src: "app", N: nextN()})
			var err error
			if stop {
				_, err = s.HaltAll(id, "phone")
			} else {
				_, err = s.TakeBack(id, "phone", []string{"two"})
			}
			if err != nil {
				t.Fatal(err)
			}
			back := func() {
				if stop {
					add(t, s, id, wire.Event{Kind: wire.TakeBack, ID: ofUser + "two", OK: true, Why: wire.OrderStopped, Src: "app", N: nextN()})
				} else {
					does(t, s, id, true)
				}
			}
			if first == "back" {
				back()
			}
			add(t, s, id, wire.Event{Kind: wire.Answer, ID: "q", By: "cancelled", Src: "app", N: nextN()})
			if first != "back" {
				back()
			}
			for how, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
				if x, _ := s.Session(id); x.State != wire.Idle || x.Ended == 0 || s.Busy(id) {
					t.Errorf("stop %v, the %s first, %s: %s, ended at %d", stop, first, how, x.State, x.Ended)
				}
			}
		}
	}
}

// What was stopped before a model got it goes to no later model.
func TestStoppedWordsGoToNoModel(t *testing.T) {
	for how, ends := range map[string][]wire.Event{
		"it still waits":        {},
		"the app says so":       {{Kind: wire.TakeBack, ID: ofUser + "two", OK: true, Why: wire.OrderStopped}},
		"an older app says so":  {{Kind: wire.Got, ID: wire.Has + ofUser + "two"}, {Kind: wire.Done}, {Kind: wire.Got, ID: ofUser + "two"}, {Kind: wire.Done}},
		"the server ends it":    nil,
		"the model read it yet": {{Kind: wire.Read, ID: ofUser + "two"}},
	} {
		dir := t.TempDir()
		s, id := begunOne(t, dir)
		add(t, s, id, wrote("two"))
		if _, err := s.HaltAll(id, "phone"); err != nil {
			t.Fatal(err)
		}
		if ends == nil {
			if evs, err := s.SettleHere(id); err != nil || len(evs) == 0 {
				t.Fatal(evs, err)
			}
		}
		add(t, s, id, ends...)
		for when, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			got := s.History(id, 0, MaxHistory)
			if strings.Contains(got, "text of two") != (how == "the model read it yet") || !strings.Contains(got, "User: one") {
				t.Errorf("%s, %s:\n%s", how, when, got)
			}
		}
	}
}

// An older app does not say whether a turn still began after a Stop. What the agent does says it.
func TestStoppedBeforeAnOlderAppBegan(t *testing.T) {
	for how, has := range map[string]bool{"nothing came": false, "the agent did it": true} {
		dir, num := t.TempDir(), int64(0)
		s, id := begunOne(t, dir)
		app := func(evs ...wire.Event) {
			for _, ev := range evs {
				num++
				ev.Src, ev.N = "pc", num
				add(t, s, id, ev)
			}
		}
		app(wire.Event{Kind: wire.Done})
		add(t, s, id, wrote("two"))
		if _, err := s.Halt(id, "phone"); err != nil {
			t.Fatal(err)
		}
		app(wire.Event{Kind: wire.Got, ID: ofUser + "two"})
		if has {
			app(wire.Event{Kind: wire.Text, Text: "I began."})
		}
		app(wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Text, Text: "By itself."}, wire.Event{Kind: wire.Done})
		for when, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			if got := s.History(id, 0, MaxHistory); strings.Contains(got, "text of two") != has || !strings.Contains(got, "By itself.") {
				t.Errorf("%s, %s:\n%s", how, when, got)
			}
		}
	}
}

// A Stop of a session that leads this one is about its turn, and not about what a person wrote.
func TestAStopOfALeaderTakesNothingBack(t *testing.T) {
	s, id := begunOne(t, t.TempDir())
	add(t, s, id, atTheApp("two")...)
	add(t, s, id, wrote("three"))
	halt, err := s.HaltTurn(id, wire.Lead)
	if err != nil || len(halt) != 1 || len(halt[0].Names) != 0 {
		t.Fatalf("%+v %v", halt, err)
	}
	if evs, err := s.SettleHere(id); evs != nil || err != nil {
		t.Errorf("%+v %v", evs, err)
	}
	add(t, s, id, turned(true), wire.Event{Kind: wire.Done})
	if x, _ := s.Session(id); x.State != wire.Running || !slices.Equal(waiting(t, s, id), []string{"two", "three"}) || !s.Leaves(id, ofUser+"three") {
		t.Errorf("%s, %q wait", x.State, waiting(t, s, id))
	}
}

// A message that no agent got ends beside what goes on. It closes no question there that the app
// names, and does not end what the agent began by itself.
func TestARefusedMessageEndsAlone(t *testing.T) {
	ask := wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "run it"}
	for _, itself := range []bool{false, true} {
		dir := t.TempDir()
		s, id := begunOne(t, dir)
		if itself {
			add(t, s, id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{}}, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Text, Text: "I go on."})
		}
		evs, err := s.Append(id, ask)
		if err != nil {
			t.Fatal(err)
		}
		mark := wire.AskMark{Session: id, ID: "q", Seq: evs[0].Seq}
		if _, err := s.Say(id, wrote("two")); err != nil {
			t.Fatal(err)
		}
		add(t, s, id, wire.Event{Kind: wire.Got, ID: wire.Has + ofUser + "two", Src: "app", N: nextN()}, wire.Event{Kind: wire.Got, ID: ofUser + "two", Src: "app", N: nextN()},
			wire.Event{Kind: wire.Done, Text: "this folder was closed", Asks: []string{"q"}, Src: "app", N: nextN()})
		for how, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			if x, _ := s.Session(id); x.State != wire.Asking || s.Asked(id, "q").ID == "" || len(x.Undone) != 1 {
				t.Errorf("by itself %v, %s: %s, undone %+v", itself, how, x.State, x.Undone)
			}
		}
		s = open(t, dir)
		if evs, open, _, err := s.AnswerAsk(id, wire.Event{Kind: wire.Answer, ID: "q", OK: true, By: "phone"}); len(evs) != 1 || !open || err != nil {
			t.Fatalf("%+v %v %v", evs, open, err)
		}
		if how, by := s.EndOfAsk(mark); how != wire.AskApproved || by != "phone" {
			t.Errorf("by itself %v: the question ended as %s by %s", itself, how, by)
		}
		if x, _ := s.Session(id); x.State != wire.Running {
			t.Errorf("by itself %v: answered, and it is %s", itself, x.State)
		}
		add(t, s, id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{}}, wire.Event{Kind: wire.Done})
		if x, _ := s.Session(id); x.State != wire.Idle {
			t.Errorf("by itself %v: at its end it is %s", itself, x.State)
		}
	}

	// Without names, as an older app tells it, and at the end of the turn itself, they close.
	s, id := begunOne(t, t.TempDir())
	add(t, s, id, ask, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{}}, wire.Event{Kind: wire.Done, Asks: []string{"q"}})
	if x, _ := s.Session(id); x.State != wire.Idle || s.Asked(id, "q").ID != "" {
		t.Errorf("the end of the turn: %s", x.State)
	}
}
