package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// What counts as the question of a session. Each case comes after a first message "one", of which the
// turn ended, unless it says that the turn runs.
func TestAskedIsWhatWasAsked(t *testing.T) {
	done := wire.Event{Kind: wire.Done}
	got := func(name string) wire.Event { return wire.Event{Kind: wire.Got, ID: ofUser + name, OK: true} }
	like := func(name string, more func(*wire.Event)) wire.Event { ev := wrote(name); more(&ev); return ev }
	for _, x := range []struct {
		what string
		runs bool
		evs  []wire.Event
		want string // * is a turn that did not end, and ^ the session that leads this one
	}{
		{"nothing more", false, nil, "one"},
		{"its turn runs", true, nil, "one*"},
		{"a later change", false, []wire.Event{wrote("two"), got("two"), done}, "one, text of two"},
		{"a report", false, []wire.Event{like("r", func(ev *wire.Event) { ev.From, ev.About, ev.By = "kid", 2, wire.Self }), got("r"), done}, "one"},
		{"a wait for a limit", false, []wire.Event{like("r", func(ev *wire.Event) { ev.From, ev.Waits = "kid", 2 }), got("r"), done}, "one"},
		{"failed checks", false, []wire.Event{like("r", func(ev *wire.Event) { ev.From, ev.Faults = "kid", []wire.Fault{{}} }), got("r"), done}, "one"},
		{"another message of Workmate", false, []wire.Event{like("r", func(ev *wire.Event) { ev.From, ev.By = "kid", wire.Self }), got("r"), done}, "one"},
		{"a turn that goes on", false, []wire.Event{like("r", func(ev *wire.Event) { ev.By, ev.Cut = wire.Self, wire.CutOpen }), got("r"), done}, "one"},
		{"a button", false, []wire.Event{like("r", func(ev *wire.Event) { ev.Pressed = wire.PressedOn }), got("r"), done}, "one"},
		{"a task of the one that leads it", false, []wire.Event{like("task", func(ev *wire.Event) { ev.From, ev.By = "boss", wire.Lead }), got("task"), done}, "one, text of task^"},
		{"from the conversation of the coordinator", false, []wire.Event{like("via", func(ev *wire.Event) { ev.Via = "boss" }), got("via"), done}, "one, text of via"},
		{"what has to stay in a summary", false, []wire.Event{{Kind: wire.Compact, ID: "c", Text: "keep the names", By: "phone"}, {Kind: wire.Got, ID: wire.Compact + ":c", OK: true}, done}, "one, keep the names"},
		{"a summary without words", false, []wire.Event{{Kind: wire.Compact, ID: "c", By: "phone"}, {Kind: wire.Got, ID: wire.Compact + ":c", OK: true}, done}, "one"},
		{"one that waits", true, []wire.Event{wrote("two")}, "one*"},
		{"one that joined the turn", true, []wire.Event{wrote("two"), given("two"), readOf("two")}, "one*, text of two*"},
		{"one that joined, and the turn ended", true, []wire.Event{wrote("two"), given("two"), readOf("two"), done}, "one, text of two"},
		{"one that was stopped before the agent got it", true, []wire.Event{wrote("two"), {Kind: wire.Halt, By: "phone", Names: []string{ofUser + "two"}}, done}, "one"},
		{"one that was sent again", false, []wire.Event{like("two", func(ev *wire.Event) { ev.Again, ev.Text = 2, "one" }), got("two"), done}, "one"},
		{"files", false, []wire.Event{like("two", func(ev *wire.Event) { ev.Files = []wire.File{{ID: "f", Name: "a.png"}} }), got("two"), done}, "one, text of two+a.png"},
		{"a step of a newer version", false, []wire.Event{{Kind: "tomorrow", Text: "?", Src: "app", N: 1}, wrote("two"), got("two"), done}, "one, text of two"},
	} {
		dir := t.TempDir()
		s, id := begunOne(t, dir)
		if !x.runs {
			add(t, s, id, done)
		}
		add(t, s, id, x.evs...)
		for how, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			list, err := s.Questions(id, 1000)
			if err != nil {
				t.Fatal(err)
			}
			said := []string{}
			for _, q := range list {
				text := q.Text
				for _, f := range q.Files {
					text += "+" + f.Name
				}
				if q.Led {
					text += "^"
				}
				if q.Open {
					text += "*"
				}
				if said = append(said, text); q.At == 0 {
					t.Errorf("%s: %q has no time", x.what, text)
				}
			}
			if got := strings.Join(said, ", "); got != x.want {
				t.Errorf("%s, %s: %q, not %q", x.what, how, got, x.want)
			}
		}
	}
}

func TestAskedTakesBackAndSkips(t *testing.T) {
	s, id := begunOne(t, t.TempDir())
	add(t, s, id, wrote("two"))
	if _, err := s.TakeBack(id, "phone", []string{"two"}); err != nil {
		t.Fatal(err)
	}
	add(t, s, id, wire.Event{Kind: wire.Done}, wrote("three"), wire.Event{Kind: wire.Got, ID: ofUser + "three", OK: true}, wire.Event{Kind: wire.Done})
	texts := func(before int64, skip ...int64) (out []string) {
		list, _ := s.Questions(id, before, skip...)
		for _, q := range list {
			out = append(out, q.Text)
		}
		return out
	}
	if got := texts(1000); !slices.Equal(got, []string{"one", "text of three"}) {
		t.Errorf("one that was taken back: %q", got)
	}
	three, _ := s.Questions(id, 1000)
	if got := texts(three[1].Seq); !slices.Equal(got, []string{"one"}) {
		t.Errorf("before the third: %q", got)
	}
	if got := texts(1000, three[0].Seq); !slices.Equal(got, []string{"text of three"}) {
		t.Errorf("without the first: %q", got)
	}
	if _, err := s.Questions("nobody", 1000); err == nil {
		t.Error("a session that is not there has questions")
	}
	if err := os.Remove(filepath.Join(s.dir, id+".jsonl")); err != nil {
		t.Skip("the file is in use: ", err)
	}
	if list, err := s.Questions(id, 1000); err == nil {
		t.Errorf("without its file: %v", list)
	}
}

// History says which messages stand in it whole, and only names those that stand above it.
func TestHistoryNamesWhatStandsAbove(t *testing.T) {
	s, id := begunOne(t, t.TempDir())
	add(t, s, id, wrote("two"), wire.Event{Kind: wire.Text, Text: strings.Repeat("b", 500)}, wrote("three"))
	all := func(size int, above ...int64) (string, []int64) { return s.HistoryFor(false, id, 0, size, above) }
	text, whole := all(MaxHistory)
	if text != s.History(id, 0, MaxHistory) || len(whole) != 3 || !slices.Contains(whole, 2) {
		t.Fatalf("%v: %q", whole, text)
	}
	if _, whole := all(520); len(whole) != 1 {
		t.Errorf("of a full one: %v", whole)
	}
	at := ""
	if list, _ := s.Questions(id, 1000); len(list) > 0 {
		at = Stamp(list[0].At)
	}
	named, whole := all(MaxHistory, 2)
	if want := strings.Replace(text, "User: one", "User: (the message of "+at+", above)", 1); named != want || slices.Contains(whole, 2) || len(whole) != 2 {
		t.Errorf("%v: %q, not %q", whole, named, want)
	}
	add(t, s, id, wire.Event{Kind: wire.Compacted, OK: true, Text: "short"})
	if text, whole := all(MaxHistory); len(whole) != 0 || text != "Summary of what came before: short" {
		t.Errorf("after a summary: %v %q", whole, text)
	}
}
