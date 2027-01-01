package store

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// What a session was given stays with it, and the next lead has what the one before was given. What comes with
// the row of a takeover does not count.
func TestWhatWasGivenStays(t *testing.T) {
	s, dir, lead := aLead(t)
	given := []wire.ToolAlong{{Tool: "a"}, {Tool: "b", Reads: true}}
	boss, _, err := s.Create(wire.Session{Title: "boss", Role: wire.Coordinator, Computer: "pc", Folder: "/w"}, "think", "me")
	if err != nil {
		t.Fatal(err)
	}
	under, _, err := s.Create(wire.Session{Parent: boss, Role: wire.Lead, Title: "lead", Computer: "pc", Folder: "/w", Along: given}, "do it", "me")
	if err != nil {
		t.Fatal(err)
	}
	gotAll(t, s, boss)
	gotAll(t, s, under)
	puts(t, s, under, wire.Event{Kind: wire.Done})
	row := wire.Session{Title: "next", Computer: "pc", Folder: "/w", Along: []wire.ToolAlong{{Tool: "more"}}}
	first := wire.Event{Text: "go on", By: "phone", Pressed: wire.PressedTake}
	next, _, _, err := s.TakeOver(under, row, first)
	if err != nil {
		t.Fatal(err)
	}
	gotAll(t, s, lead)
	puts(t, s, lead, wire.Event{Kind: wire.Done})
	own, _, _, err := s.TakeOver(lead, row, first)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range []*Store{s, again} {
		for id, want := range map[string][]wire.ToolAlong{under: given, next: given, boss: nil, own: nil} {
			if x, err := s.Session(id); err != nil || !slices.Equal(x.Along, want) {
				t.Errorf("%d: %s: %+v %v", i, x.Title, x.Along, err)
			}
		}
		if got := s.BegunBy(next); !slices.Equal(got, []string{under, boss}) {
			t.Errorf("%d: the first turn of a next lead has the words of the one before, and of who wrote there: %v", i, got)
		}
	}
}

// All that wrote in a turn count, and with very many it is as if nobody knows them.
func TestManyBeganATurn(t *testing.T) {
	s, _, id := aLead(t)
	gotAll(t, s, id)
	first := ""
	for i := range mostFrom + 1 {
		from := ofAPerson(t, s)
		if i == 0 {
			first = from
		} else if i == mostFrom {
			if got := s.BegunBy(id); len(got) != mostFrom || got[0] != first {
				t.Errorf("%v", got)
			}
		}
		m := fmt.Sprint("m", i)
		puts(t, s, id, wire.Event{Kind: wire.User, ID: m, Text: "a report", By: wire.Self, From: from},
			wire.Event{Kind: wire.Given, ID: wire.User + ":" + m, OK: true}, wire.Event{Kind: wire.Read, ID: wire.User + ":" + m})
	}
	if got := s.BegunBy(id); !slices.Equal(got, []string{nobodyKnows}) || s.OfPerson(id) {
		t.Errorf("%v", got)
	}
	if got := s.BegunBy("gone"); !slices.Equal(got, []string{nobodyKnows}) {
		t.Errorf("%v", got)
	}
}

// ofAPerson is a session that a person began.
func ofAPerson(t *testing.T, s *Store) string {
	t.Helper()
	id, _, err := s.Create(wire.Session{Title: "t", Computer: "pc", Folder: "/w"}, "do it", "me")
	if err != nil {
		t.Fatal(err)
	}
	gotAll(t, s, id)
	return id
}

func isBegunBy(t *testing.T, what string, s *Store, id string, want ...string) {
	t.Helper()
	got := slices.Sorted(slices.Values(s.BegunBy(id)))
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s: %q, and not %q", what, got, want)
	}
}

// A message says who wrote in the turn in which it was sent, as that was then, and a report who wrote in the
// work that it is about.
func TestWordsGoOn(t *testing.T) {
	s, dir, _ := aLead(t)
	a, b, c, d := ofAPerson(t, s), ofAPerson(t, s), ofAPerson(t, s), ofAPerson(t, s)
	sends := func(from, to, by string, about int64) {
		t.Helper()
		puts(t, s, to, wire.Event{Kind: wire.Done})
		puts(t, s, to, wire.Event{Kind: wire.User, ID: NewID(), Text: "look", By: by, From: from, About: about})
		gotAll(t, s, to)
	}
	person := func(id string) {
		t.Helper()
		puts(t, s, id, wire.Event{Kind: wire.Done})
		puts(t, s, id, wire.Event{Kind: wire.User, ID: NewID(), Text: "look", By: "phone"})
		gotAll(t, s, id)
	}
	sends(a, b, wire.Coordinator, 0)
	isBegunBy(t, "a message", s, b, a)
	sends(b, c, wire.Coordinator, 0)
	isBegunBy(t, "with a step in between", s, c, a, b)
	sends(c, d, wire.Self, 1)
	isBegunBy(t, "a report with two in between", s, d, a, b, c)
	sends(d, a, wire.Self, 1)
	isBegunBy(t, "back at the first, which is not one of the others", s, a, b, c, d)

	person(b)
	sends(b, c, wire.Coordinator, 0)
	isBegunBy(t, "sent in a turn of a person", s, c, b)
	isBegunBy(t, "what was sent before stays as it was", s, d, a, b, c)
	sends(b, d, wire.Self, 1)
	isBegunBy(t, "a report, while the agent still has the words of before", s, d, a, b)

	// The agent of b is gone, and a person began its next one.
	puts(t, s, b, wire.Event{Kind: wire.Stopped, Text: "ended"})
	person(b)
	x, err := s.Session(b)
	if err != nil {
		t.Fatal(err)
	}
	sends(b, d, wire.Self, 1)
	isBegunBy(t, "a late report on work of before", s, d, a, b)
	sends(b, d, wire.Self, x.Last)
	isBegunBy(t, "a report on work since", s, d, b)

	// A report that comes while a person wrote there since.
	sends(a, b, wire.Coordinator, 0)
	person(b)
	sends(b, d, wire.Self, 1)
	isBegunBy(t, "a report during a turn of a person", s, d, a, b, c)

	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	isBegunBy(t, "after a start", s, c, b)
}

// A message of Workmate about more sessions has the words of each of them, and one of before this was kept
// does not say whose it has.
func TestWordsOfMoreAndOfBefore(t *testing.T) {
	s, dir, lead := aLead(t)
	a, b, c := ofAPerson(t, s), ofAPerson(t, s), ofAPerson(t, s)
	puts(t, s, a, wire.Event{Kind: wire.User, ID: "x", Text: "look", By: wire.Coordinator, From: c})
	gotAll(t, s, a)
	puts(t, s, lead, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.User, ID: "n", Text: "Checks have ended", By: wire.Self, From: b, Threads: []string{b, a}})
	isBegunBy(t, "about two sessions", s, lead, a, b, c)

	f, err := os.OpenFile(filepath.Join(dir, b+".jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(f, `{"kind":"done","at":5}`)
	fmt.Fprintln(f, `{"kind":"user","id":"old","at":5,"text":"look","by":"coordinator","from":"`+a+`"}`)
	f.Close()
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	isBegunBy(t, "a message of before", s, b, a, nobodyKnows)
	gotAll(t, s, b)
	isBegunBy(t, "a turn of before", s, b, a, nobodyKnows)
}

// The first turn of a next lead always has what the one before it kept, whoever began that.
func TestFirstTurnOfANextLead(t *testing.T) {
	for what, pressed := range map[string]string{"a person": wire.PressedTake, "a coordinator": ""} {
		s, _, lead, kid := rests(t)
		boss := ofAPerson(t, s)
		puts(t, s, lead, wire.Event{Kind: wire.User, ID: "r", Text: "a report", By: wire.Self, From: kid})
		gotAll(t, s, lead)
		puts(t, s, lead, wire.Event{Kind: wire.Done})
		first, want := wire.Event{Text: "go on", By: "phone", Pressed: pressed}, []string{lead, kid}
		if pressed == "" {
			first.By, first.From, want = wire.Coordinator, boss, append(want, boss)
		}
		next, _, _, err := s.TakeOver(lead, wire.Session{Title: "next", Computer: "pc", Folder: "/w"}, first)
		if err != nil {
			t.Fatal(err)
		}
		isBegunBy(t, what+", before it begins", s, next, want...)
		// Another message goes first: what the lead before kept comes with that one.
		puts(t, s, next, wire.Event{Kind: wire.TakeBack, ID: CommandID(s.Pending(next)[0]), OK: true})
		if n := len(s.Pending(next)); n != 0 {
			t.Fatal(n)
		}
		puts(t, s, next, wire.Event{Kind: wire.User, ID: "p", Text: "go on", By: "phone"})
		isBegunBy(t, what+", and a person writes first", s, next, lead, kid)
		gotAll(t, s, next)
		puts(t, s, next, wire.Event{Kind: wire.Agent, ID: "conversation"}, wire.Event{Kind: wire.Text, Text: "I look."})
		isBegunBy(t, what+", in that turn", s, next, lead, kid)
		puts(t, s, next, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.User, ID: "q", Text: "and now", By: "phone"})
		gotAll(t, s, next)
		isBegunBy(t, what+", and the turn after it", s, next)
	}
}
