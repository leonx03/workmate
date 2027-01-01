package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// aLead is a store with one lead, at work on its first message.
func aLead(t *testing.T) (s *Store, dir, id string) {
	t.Helper()
	dir = t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	id, _, err = s.Create(wire.Session{Title: "lead", Computer: "pc", Folder: "/w", Account: "a", Model: "m", Role: wire.Lead}, "one", "phone")
	if err != nil {
		t.Fatal(err)
	}
	gotAll(t, s, id)
	return s, dir, id
}

func puts(t *testing.T, s *Store, id string, evs ...wire.Event) []wire.Event {
	t.Helper()
	out, err := s.Append(id, evs...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func gotAll(t *testing.T, s *Store, id string) {
	t.Helper()
	for _, p := range s.Pending(id) {
		puts(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(p), OK: true})
	}
}

func line(id, part, text, replaces string) wire.Event {
	return wire.Event{Kind: wire.KeptLine, Line: &wire.Line{ID: id, Part: part, Text: text, Why: "so", Replaces: replaces}}
}

func aPress(x wire.Session) wire.Event {
	return wire.Event{Kind: wire.User, ID: NewID(), By: "phone", Pressed: wire.PressedStruck, Text: "pressed", Account: x.Account, Model: x.Model}
}

// lives names the lines that count, and behind a - those that are struck out.
func lives(x LeadState) string {
	out := []string{}
	for _, l := range x.Lines {
		if x.Live(l) {
			out = append(out, l.ID)
		} else if l.Off != "" {
			out = append(out, "-"+l.ID)
		}
	}
	return strings.Join(out, " ")
}

func TestStateOfALeadIsWhatItsStepsSay(t *testing.T) {
	s, dir, id := aLead(t)
	puts(t, s, id, line("k1", wire.LineDecided, "blue", ""), line("k2", wire.LineAvoid, "red", ""), line("k3", wire.LineDecided, "green", "k1"), line("k4", wire.LineAfter, "ask", ""))
	before := s.LeadState(id)
	strike := func(what string, off bool) error {
		_, err := s.Strike(id, wire.Event{Kind: wire.Struck, ID: what, OK: off, By: "phone"}, strings.HasPrefix(what, "m"), aPress)
		return err
	}
	if err := strike("k2", true); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		what string
		off  bool
		want error
	}{{"k9", true, ErrNoLine}, {"", true, ErrNoLine}, {"k1", true, ErrNoLine}, {"k2", true, nil}, {"k4", false, nil}, {"m2", true, nil}} {
		if err := strike(x.what, x.off); err != x.want {
			t.Errorf("%s %v: %v", x.what, x.off, err)
		}
	}
	// Another line takes the place of a struck one: that stays, and cannot count again.
	puts(t, s, id, line("k5", wire.LineAvoid, "dark red", "k2"))
	if err := strike("k2", false); err != ErrReplaced {
		t.Error(err)
	}
	if lives(before) != "k2 k3 k4" {
		t.Errorf("what was read changes: %s", lives(before))
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Store{s, again} {
		x, _ := s.Session(id)
		if now := s.LeadState(id); lives(now) != "-k2 k3 k4 k5" || now.Struck["m2"].By != "phone" || now.NextLine(1) != "k7" {
			t.Errorf("%s %+v", lives(now), now.Struck)
		}
		if k := x.Keeps; k == nil || k.Decided != 1 || k.Avoid != 1 || k.After != 1 || k.N == 0 || k.At == 0 {
			t.Errorf("the row: %+v", k)
		}
	}
	plain, _, err := s.Create(wire.Session{Title: "x", Computer: "pc", Folder: "/w"}, "hello", "phone")
	if err != nil {
		t.Fatal(err)
	}
	if x, _ := s.Session(plain); x.Keeps != nil {
		t.Error("an ordinary session has a state")
	}
	if _, err := s.Strike(plain, wire.Event{Kind: wire.Struck, ID: "m2", OK: true}, true, aPress); err != ErrNoLine {
		t.Error(err)
	}
}

// A press tells a lead at work, once, and at rest nothing begins. What a person struck out comes with the
// first message after it.
func TestStateStrikesAreToldOnce(t *testing.T) {
	s, _, id := aLead(t)
	puts(t, s, id, line("k1", wire.LineDecided, "blue", ""), line("k2", wire.LineAvoid, "red", ""))
	strike := func(what string, off bool, want int) (last wire.Event) {
		t.Helper()
		evs, err := s.Strike(id, wire.Event{Kind: wire.Struck, ID: what, OK: off, By: "phone"}, false, aPress)
		if err != nil || len(evs) != want {
			t.Fatalf("%d steps, %v", len(evs), err)
		}
		if want > 0 {
			last = evs[len(evs)-1]
		}
		return last
	}
	tells := func(ev wire.Event) string { return fmt.Sprint(s.StruckBefore(id, ev)) }
	press := strike("k1", true, 2)
	strike("k1", true, 0)
	x, _ := s.Session(id)
	if len(x.Unread) != 0 || !MayJoin(press) {
		t.Errorf("%+v", x.Unread)
	}
	if got := tells(press); got != "[{k1 true}]" {
		t.Error(got)
	}
	puts(t, s, id, wire.Event{Kind: wire.Given, ID: CommandID(press), OK: true}, wire.Event{Kind: wire.Read, ID: CommandID(press)}, wire.Event{Kind: wire.Done})
	if x, _ = s.Session(id); x.State != wire.Idle || len(x.Undone) != 0 {
		t.Fatalf("%s %+v", x.State, x.Undone)
	}
	strike("k2", true, 1)
	strike("k1", false, 1)
	strike("k2", false, 1)
	if x, _ = s.Session(id); x.State != wire.Idle || len(s.Pending(id)) != 0 {
		t.Errorf("at rest something begins: %s", x.State)
	}
	if _, err := s.PressKeep(id, aPress); err != ErrRests {
		t.Error(err)
	}
	command := puts(t, s, id, wire.Event{Kind: wire.User, ID: "c", Text: "/tidy", By: "phone"})[0]
	next := puts(t, s, id, wire.Event{Kind: wire.User, ID: "n", Text: "go on", By: "phone"})[0]
	if a, b := tells(command), tells(next); a != "[]" || b != "[{k1 false}]" {
		t.Errorf("%s, %s", a, b)
	}
	gotAll(t, s, id)
	if got := tells(puts(t, s, id, wire.Event{Kind: wire.User, ID: "o", Text: "more", By: "phone"})[0]); got != "[]" {
		t.Errorf("twice: %s", got)
	}
}

// A message that no agent got after all brought nothing, so the next one does.
func TestStateStrikesComeAfterAMessageThatWasRefused(t *testing.T) {
	s, _, id := aLead(t)
	puts(t, s, id, line("k1", wire.LineDecided, "blue", ""), wire.Event{Kind: wire.Done})
	if _, err := s.Strike(id, wire.Event{Kind: wire.Struck, ID: "k1", OK: true, By: "phone"}, false, aPress); err != nil {
		t.Fatal(err)
	}
	no := puts(t, s, id, wire.Event{Kind: wire.User, ID: "a", Text: "refused", By: "phone"})[0]
	puts(t, s, id, wire.Event{Kind: wire.Got, ID: wire.Has + CommandID(no)}, wire.Event{Kind: wire.Got, ID: CommandID(no)}, wire.Event{Kind: wire.Done, Text: "no room"})
	next := puts(t, s, id, wire.Event{Kind: wire.User, ID: "b", Text: "next", By: "phone"})[0]
	if got := fmt.Sprint(s.StruckBefore(id, next)); got != "[{k1 true}]" {
		x, _ := s.Session(id)
		t.Errorf("%s %+v", got, x.Undone)
	}
}

// A press is no work of a person, so who leads the lead stays the same.
func TestStatePressesLeaveTheWorkAsItIs(t *testing.T) {
	s, _, id := aLead(t)
	boss, _, err := s.Create(wire.Session{Title: "boss", Computer: "pc", Folder: "/w", Role: wire.Coordinator}, "x", "phone")
	if err != nil {
		t.Fatal(err)
	}
	id, _, err = s.Create(wire.Session{Title: "lead", Computer: "pc", Folder: "/w", Role: wire.Lead, Parent: boss, Account: "a", Model: "m"}, "one", wire.Coordinator)
	if err != nil {
		t.Fatal(err)
	}
	gotAll(t, s, id)
	was, _ := s.Session(id)
	about := s.Unheard(id)
	for range 2 {
		if _, err := s.PressKeep(id, func(x wire.Session) wire.Event {
			ev := aPress(x)
			ev.Pressed = wire.PressedKeep
			return ev
		}); err != nil {
			t.Fatal(err)
		}
	}
	x, _ := s.Session(id)
	if n := len(s.Pending(id)); n != 1 {
		t.Errorf("%d presses wait", n)
	}
	if x.Asker != was.Asker || x.Aside != was.Aside || x.Wrote != was.Wrote || s.Unheard(id) != about {
		t.Errorf("%+v, and it was %+v", x, was)
	}
}

// Only a message lets a lead go on that was stopped, and no press in its state. What was struck out comes
// with that message then.
func TestStatePressesLetNoStoppedLeadGoOn(t *testing.T) {
	for what, halt := range map[string]func(s *Store, id string) ([]wire.Event, error){
		"by a person":         func(s *Store, id string) ([]wire.Event, error) { return s.Halt(id, "phone") },
		"with all that waits": func(s *Store, id string) ([]wire.Event, error) { return s.HaltAll(id, "phone") },
		"by the coordinator":  func(s *Store, id string) ([]wire.Event, error) { return s.HaltTurn(id, wire.Coordinator) },
	} {
		s, dir, id := aLead(t)
		var first int64 // the message that was stopped can be sent again, and no press
		s.Walk(id, func(ev wire.Event) {
			if ev.Kind == wire.User {
				first = ev.Seq
			}
		})
		puts(t, s, id, line("k1", wire.LineDecided, "blue", ""), line("k2", wire.LineDecided, "green", ""))
		strike := func(line string) (n int) {
			t.Helper()
			evs, err := s.Strike(id, wire.Event{Kind: wire.Struck, ID: line, OK: true, By: "phone"}, false, aPress)
			if err != nil {
				t.Fatal(what, err)
			}
			return len(evs)
		}
		if strike("k1") != 2 {
			t.Fatalf("%s: no press while it is at work", what)
		}
		evs, err := halt(s, id)
		if err != nil || len(evs) != 1 || len(evs[0].Names) != 1 {
			t.Fatalf("%s: %+v %v", what, evs, err)
		}
		if n := strike("k2"); n != 1 {
			t.Errorf("%s: %d steps for a strike after the stop", what, n)
		}
		if _, err := s.PressKeep(id, aPress); !errors.Is(err, ErrRests) {
			t.Errorf("%s: asked to bring it up to date: %v", what, err)
		}
		if _, err := s.SettleHere(id); err != nil {
			t.Fatal(err)
		}
		puts(t, s, id, wire.Event{Kind: wire.Done})
		if s, err = Open(dir); err != nil {
			t.Fatal(err)
		}
		if x, _ := s.Session(id); x.State != wire.Idle || x.Halter == "" || len(x.Undone) != 1 || x.Undone[0].Seq != first || len(s.Pending(id)) != 0 {
			t.Errorf("%s: %s, stopped by %q, %+v can be sent again, %+v waits", what, x.State, x.Halter, x.Undone, s.Pending(id))
		}
		next := puts(t, s, id, wire.Event{Kind: wire.User, ID: "next", Text: "go on", By: "phone", Account: "a", Model: "m"})[0]
		if got := s.StruckBefore(id, next); len(got) != 2 {
			t.Errorf("%s: the next message brings %+v", what, got)
		}
		if x, _ := s.Session(id); x.Halter != "" || x.State != wire.Running {
			t.Errorf("%s: a message does not let it go on: %+v", what, x)
		}
	}
}

// Only the time at work counts for a state that is out of date.
func TestStateCountsWorkAlone(t *testing.T) {
	s, _, id := aLead(t)
	x, _ := s.Session(id)
	at := x.Keeps.Since
	since := func(ev wire.Event, plus int64) int64 {
		t.Helper()
		at += plus
		ev.At = at
		puts(t, s, id, ev)
		x, _ := s.Session(id)
		return at - x.Keeps.Since
	}
	for i, x := range []struct {
		ev         wire.Event
		plus, want int64
	}{
		{line("k1", wire.LineDecided, "blue", ""), 5000, 0},
		{wire.Event{Kind: wire.Text, Text: "busy"}, 7000, 7000},
		{wire.Event{Kind: wire.Done}, 1000, 8000},
		{wire.Event{Kind: wire.User, ID: "n", Text: "next", By: "phone"}, 90000, 8000},
		{wire.Event{Kind: wire.Got, ID: wire.User + ":n", OK: true}, 10, 8010},
		{wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash"}, 10, 8020},
		{wire.Event{Kind: wire.Answer, ID: "q", OK: true}, 50000, 8020},
		{wire.Event{Kind: wire.Tasks, Tasks: []wire.Task{{Text: "a", State: "busy"}}}, 500, 0},
	} {
		if got := since(x.ev, x.plus); got != x.want {
			t.Errorf("%d, %s: %d, not %d", i, x.ev.Kind, got, x.want)
		}
	}
}

// What is struck out is in no later text for a model, whoever makes that.
func TestStateLeavesStruckWordsOut(t *testing.T) {
	s, _, id := aLead(t)
	seq := puts(t, s, id, wire.Event{Kind: wire.User, ID: "s", Text: "PAINT IT RED", By: "phone"})[0].Seq
	gotAll(t, s, id)
	puts(t, s, id, wire.Event{Kind: wire.User, ID: "c", By: wire.Self, Cut: wire.CutOpen, Text: "Go on." + AskedText + "PAINT IT RED"})
	if text, _ := s.HistoryFor(true, id, 100, MaxHistory, nil); strings.Count(text, "PAINT IT RED") != 2 {
		t.Fatal(text)
	}
	if _, err := s.Strike(id, wire.Event{Kind: wire.Struck, ID: OfMessage(seq), OK: true, By: "phone", Text: "PAINT IT RED"}, true, aPress); err != nil {
		t.Fatal(err)
	}
	if text, _ := s.HistoryFor(true, id, 100, MaxHistory, nil); strings.Contains(text, "PAINT IT RED") || strings.Contains(text, "pressed") || !strings.Contains(text, "User: one") {
		t.Error(text)
	}
	list, err := s.Questions(id, 100)
	if err != nil || len(list) != 2 || list[0].Off || !list[1].Off {
		t.Errorf("%+v %v", list, err)
	}
}

// A file from before this has no such step, and a server from before it goes over them.
func TestStateOfAnOlderFile(t *testing.T) {
	s, dir, id := aLead(t)
	puts(t, s, id, wire.Event{Kind: wire.Tasks, Tasks: []wire.Task{{Text: "a", State: "busy"}}})
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if x := again.LeadState(id); len(x.Lines) != 0 || x.Keeps.At == 0 {
		t.Errorf("%+v", x)
	}
	path := filepath.Join(dir, id+".jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(f, `{"kind":"line","at":5}`)
	fmt.Fprintln(f, `{"kind":"struck","id":"k77","ok":true,"at":5}`)
	f.Close()
	if again, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	if x := again.LeadState(id); len(x.Lines) != 0 {
		t.Errorf("%+v", x)
	}
}
