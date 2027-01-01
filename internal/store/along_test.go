package store

import (
	"fmt"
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
		if got := s.BegunBy(next); !slices.Equal(got, []string{under}) {
			t.Errorf("%d: the first turn of a next lead has the words of the one before: %v", i, got)
		}
	}
}

// All that wrote in a turn count, and with very many it is as if nobody knows them.
func TestManyBeganATurn(t *testing.T) {
	s, _, id := aLead(t)
	gotAll(t, s, id)
	for i := range mostFrom + 1 {
		if i == mostFrom {
			if got := s.BegunBy(id); len(got) != mostFrom || got[0] != "s0" {
				t.Errorf("%v", got)
			}
		}
		m := fmt.Sprint("m", i)
		puts(t, s, id, wire.Event{Kind: wire.User, ID: m, Text: "a report", By: wire.Self, From: fmt.Sprint("s", i)},
			wire.Event{Kind: wire.Given, ID: wire.User + ":" + m, OK: true}, wire.Event{Kind: wire.Read, ID: wire.User + ":" + m})
	}
	if got := s.BegunBy(id); !slices.Equal(got, []string{nobodyKnows}) || s.OfPerson(id) {
		t.Errorf("%v", got)
	}
	if got := s.BegunBy("gone"); !slices.Equal(got, []string{nobodyKnows}) {
		t.Errorf("%v", got)
	}
}
