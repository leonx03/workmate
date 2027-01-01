package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// rests is a lead with a state, at rest, and a session under it with a pull request.
func rests(t *testing.T) (s *Store, dir, lead, kid string) {
	t.Helper()
	s, dir, lead = aLead(t)
	puts(t, s, lead,
		line("k1", wire.LineDecided, "blue", ""), line("k2", wire.LineAvoid, "red", ""), line("k3", wire.LineDecided, "green", "k1"),
		wire.Event{Kind: wire.Tasks, Tasks: []wire.Task{{Text: "a", State: "busy"}}},
		wire.Event{Kind: wire.Done})
	kid, _, err := s.Create(wire.Session{Parent: lead, Title: "kid", Computer: "pc", Folder: "/w", Account: "a", Model: "m"}, "do it", wire.Lead)
	if err != nil {
		t.Fatal(err)
	}
	gotAll(t, s, kid)
	puts(t, s, kid, wire.Event{Kind: wire.Done})
	return s, dir, lead, kid
}

func takes(s *Store, before, id string) (string, error) {
	id, _, _, err := s.TakeOver(before, wire.Session{ID: id, Title: "next", Account: "b", Model: "n", Computer: "other", Folder: "/other", Parent: "other"}, wire.Event{Text: "go on", By: "phone", Pressed: wire.PressedTake})
	return id, err
}

// inCharge names who leads that session, and fails unless exactly one of the two leads does.
func inCharge(t *testing.T, s *Store, kid string) string {
	t.Helper()
	x, err := s.Session(kid)
	if err != nil {
		t.Fatal(err)
	}
	lead := x.Parent
	for _, y := range s.List() {
		if y.Role == wire.Lead && (y.Next == "") != (y.ID == lead) {
			t.Errorf("%s leads the session, and %s has next %q", lead, y.ID, y.Next)
		}
	}
	if x.Asker != lead {
		t.Errorf("it answers to %s and is under %s", x.Asker, lead)
	}
	return lead
}

func TestTakeoverGivesACopyOfTheState(t *testing.T) {
	s, dir, old, kid := rests(t)
	strike := func(id, what string, off, is bool) {
		t.Helper()
		if _, err := s.Strike(id, wire.Event{Kind: wire.Struck, ID: what, OK: off, By: "phone"}, is, aPress); err != nil {
			t.Fatal(err)
		}
	}
	strike(old, "k2", true, false)
	puts(t, s, old, wire.Event{Kind: wire.User, ID: "two", Text: "two", By: "phone", At: 1000, Files: []wire.File{{Name: "a.png"}}})
	gotAll(t, s, old)
	puts(t, s, old, wire.Event{Kind: wire.Done})
	asked, err := s.Questions(old, 1<<40)
	if err != nil || len(asked) != 2 {
		t.Fatal(asked, err)
	}
	strike(old, OfMessage(asked[0].Seq), true, true)
	was := s.LeadState(old)
	next, err := takes(s, old, "")
	if err != nil {
		t.Fatal(err)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range []*Store{s, again} {
		now := s.LeadState(next)
		if lives(now) != lives(was) || lives(now) != "-k2 k3" || now.Lines[0].At != was.Lines[0].At || now.NextLine(0) != "k4" {
			t.Errorf("%d: the lines are %s, and were %s", i, lives(now), lives(was))
		}
		if now.Keeps.At != was.Keeps.At || now.Keeps.Decided != 1 {
			t.Errorf("%d: %+v, and was %+v", i, now.Keeps, was.Keeps)
		}
		list, err := s.Questions(next, 1<<40)
		if err != nil || len(list) != 2 || list[0].Text != "one" || !list[0].Off || list[1].Text != "two" || list[1].Off || list[1].At != 1000 || list[1].Files[0].Name != "a.png" {
			t.Errorf("%d: asked %+v %v", i, list, err)
		}
		x, _ := s.Session(next)
		if x.Parent != "" || x.Computer != "pc" || x.Folder != "/w" || x.Role != wire.Lead || x.Model != "n" || len(x.Tasks) != 1 || x.Took == nil || x.Took.From != old || x.Took.Title != "lead" || x.Took.Kept != 0 {
			t.Errorf("%d: the row: %+v", i, x)
		}
		if got := s.StruckBefore(next, wire.Event{Kind: wire.User, Seq: x.Last + 1}); len(got) > 0 {
			t.Errorf("%d: it hears of what was struck out before its time: %v", i, got)
		}
		if inCharge(t, s, kid) != next {
			t.Errorf("%d: the new lead does not lead", i)
		}
	}
	// What is struck out later in the one is not in the other.
	strike(next, "k3", true, false)
	if lives(s.LeadState(old)) != "-k2 k3" || lives(s.LeadState(next)) != "-k2 -k3" {
		t.Errorf("%s and %s", lives(s.LeadState(old)), lives(s.LeadState(next)))
	}
}

func TestTakeoverStopsHalfwayAndOneLeads(t *testing.T) {
	for _, step := range []string{"begin", "written", "there", "told"} {
		s, dir, old, kid := rests(t)
		s.halfway = step
		if _, err := takes(s, old, "thenewleadwithalongname"); !errors.Is(err, errStopped) {
			t.Fatal(step, err)
		}
		want := "new"
		if step == "begin" || step == "written" {
			want = "old"
		}
		for range 2 { // and after the start after that
			again, err := Open(dir)
			if err != nil {
				t.Fatal(step, err)
			}
			if lead := inCharge(t, again, kid); (lead == old) != (want == "old") {
				t.Errorf("%s: %s leads, and it has to be the %s one", step, lead, want)
			}
			if x, _ := again.Session(old); (x.Next != "") != (want == "new") {
				t.Errorf("%s: next is %q", step, x.Next)
			}
			n := 0
			again.Walk(old, func(ev wire.Event) {
				if ev.Kind == wire.Passed {
					n++
				}
			})
			if want == "new" && n != 1 || want == "old" && n != 0 {
				t.Errorf("%s: the earlier one says it %d times", step, n)
			}
		}
		if left, _ := filepath.Glob(filepath.Join(dir, "*"+takingExt)); len(left) > 0 {
			t.Errorf("%s: %v is left", step, left)
		}
	}
}

func TestTakeoverIsRefused(t *testing.T) {
	s, _, old, kid := rests(t)
	refused := func(what, id string, want error) {
		t.Helper()
		before := len(s.List())
		if _, err := takes(s, id, ""); !errors.Is(err, want) {
			t.Errorf("%s: %v", what, err)
		}
		if len(s.List()) != before {
			t.Errorf("%s: a lead was made", what)
		}
	}
	refused("an ordinary session", kid, ErrNoLead)
	refused("one that is not there", "nobody", ErrUnknown)
	boss, _, err := s.Create(wire.Session{Title: "x", Computer: "pc", Folder: "/w", Role: wire.Coordinator}, "hello", "phone")
	if err != nil {
		t.Fatal(err)
	}
	refused("a coordinator", boss, ErrNoLead)
	puts(t, s, old, wire.Event{Kind: wire.User, ID: "w", Text: "wait", By: "phone"})
	refused("a message waits", old, ErrWorks)
	gotAll(t, s, old)
	refused("at work", old, ErrWorks)
	puts(t, s, old, wire.Event{Kind: wire.Done})
	next, err := takes(s, old, "")
	if err != nil {
		t.Fatal(err)
	}
	refused("one that another took over from", old, ErrPassed)
	refused("the new one, at work", next, ErrWorks)
}

func TestTakeoverAtTheSameTimeIsOne(t *testing.T) {
	s, _, old, kid := rests(t)
	const n = 8
	errs := make(chan error, n)
	for i := range n {
		go func() {
			_, err := takes(s, old, fmt.Sprintf("newleadnumber%dwithalongname", i))
			errs <- err
		}()
	}
	went := 0
	for range n {
		if err := <-errs; err == nil {
			went++
		} else if !errors.Is(err, ErrPassed) {
			t.Error(err)
		}
	}
	if leads := slices.DeleteFunc(s.List(), func(x wire.Session) bool { return x.Role != wire.Lead }); went != 1 || len(leads) != 2 {
		t.Errorf("%d took over, and there are %d leads", went, len(leads))
	}
	inCharge(t, s, kid)
}

func TestTakeoverOnceForTheSamePress(t *testing.T) {
	s, _, old, _ := rests(t)
	id := "samepresswithalongnamehere"
	first, err := takes(s, old, id)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := takes(s, old, id); err != nil || second != first || len(s.List()) != 3 {
		t.Errorf("%s %v, and %d sessions", second, err, len(s.List()))
	}
}

// A lead can take over from one that did so itself. Whatever is deleted, no earlier one leads again.
func TestTakeoverInARow(t *testing.T) {
	for _, gone := range []string{"", "0", "1", "2", "01", "12", "012"} {
		s, dir, old, kid := rests(t)
		leads := []string{old}
		for range 2 {
			next, err := takes(s, leads[len(leads)-1], "")
			if err != nil {
				t.Fatal(err)
			}
			gotAll(t, s, next)
			puts(t, s, next, wire.Event{Kind: wire.Done})
			leads = append(leads, next)
		}
		if got := s.Earlier(leads[2]); !slices.Equal(got, []string{leads[1], leads[0]}) {
			t.Errorf("before it were %v", got)
		}
		state := lives(s.LeadState(leads[2]))
		for _, i := range gone {
			if err := s.Delete(leads[i-'0']); err != nil {
				t.Fatal(err)
			}
		}
		again, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []*Store{s, again} {
			x, _ := s.Session(kid)
			if strings.Contains(gone, "2") {
				for _, y := range leads[:2] {
					if _, err := s.Session(y); err == nil && x.Parent == y {
						t.Errorf("without %s an earlier lead leads again", gone)
					}
				}
			} else if x.Parent != leads[2] || lives(s.LeadState(leads[2])) != state {
				t.Errorf("without %s: under %s, with the state %s", gone, x.Parent, lives(s.LeadState(leads[2])))
			}
			for _, y := range leads[:2] {
				if z, err := s.Session(y); err == nil && z.Next == "" {
					t.Errorf("without %s the lead %s leads again", gone, y)
				}
			}
		}
	}
}

// What the earlier one heard is not told once more, and what it did not hear the new one still does.
func TestTakeoverKnowsWhatWasTold(t *testing.T) {
	s, dir, old, kid := rests(t)
	about := s.Unheard(kid)
	if about == 0 {
		t.Fatal("nothing to tell")
	}
	next, err := takes(s, old, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.Unheard(kid) != about {
		t.Error("what nobody heard is gone")
	}
	gotAll(t, s, next)
	puts(t, s, next, wire.Event{Kind: wire.Done})
	puts(t, s, next, wire.Event{Kind: wire.User, ID: "r", Text: "report", By: "Workmate", From: kid, About: about, Upto: about})
	gotAll(t, s, next)
	puts(t, s, next, wire.Event{Kind: wire.Done})
	if s.Unheard(kid) != 0 {
		t.Fatal("it was told and still counts")
	}
	third, err := takes(s, next, "")
	if err != nil {
		t.Fatal(err)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Store{s, again} {
		if s.Unheard(kid) != 0 || s.Heard(third, kid) != about {
			t.Errorf("the next one hears it once more: %d %d", s.Unheard(kid), s.Heard(third, kid))
		}
	}
}

// The first message of a new lead is a press, and what it gets with that can come from a session.
func TestTakeoverBeginsNoTurnOfAPerson(t *testing.T) {
	s, _, old, _ := rests(t)
	next, err := takes(s, old, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.OfPerson(next) {
		t.Error("it counts as the words of a person")
	}
	gotAll(t, s, next)
	if s.OfPerson(next) {
		t.Error("at work it counts as the words of a person")
	}
}

// A file from before has no takeover, and a damaged step makes nobody lead.
func TestTakeoverOfAnOlderFile(t *testing.T) {
	s, dir, old, kid := rests(t)
	f, err := os.OpenFile(filepath.Join(dir, kid+".jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(f, `{"kind":"took","at":5}`)
	fmt.Fprintln(f, `{"kind":"took","at":5,"took":{"from":"`+old+`"}}`)
	f.Close()
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	if x, _ := s.Session(old); x.Next != "" || inCharge(t, s, kid) != old {
		t.Errorf("an ordinary session took over: %q", x.Next)
	}
}
