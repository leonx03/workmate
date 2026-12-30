package store

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

func leave(t *testing.T, s *Store, id string, c wire.Choice) {
	t.Helper()
	if _, err := s.Append(id, wire.Event{Kind: wire.LeftChoice, Choice: &c}); err != nil {
		t.Fatal(err)
	}
}

func answers(id, name string, a wire.AnswerTo) wire.Event {
	return wire.Event{Kind: wire.User, ID: name, Text: "an answer", By: "phone", Answers: &a}
}

func newChoices(t *testing.T) (dir string, s *Store, id string) {
	t.Helper()
	dir = t.TempDir()
	s = open(t, dir)
	id, _, err := s.Create(wire.Session{Title: "T", Role: wire.Coordinator, Computer: "pc", Folder: "/x"}, "one", "phone")
	if err != nil {
		t.Fatal(err)
	}
	return dir, s, id
}

func TestAChoiceClosesWithItsAnswer(t *testing.T) {
	dir, s, id := newChoices(t)
	before, _ := s.Session(id)
	leave(t, s, id, wire.Choice{ID: "c1", Question: "First?", Options: []string{"A", "B"}, Session: "thread"})
	leave(t, s, id, wire.Choice{ID: "c2", Question: "Second?", Options: []string{"A", "B"}})
	sum, _ := s.Session(id)
	if !reflect.DeepEqual(sum.Choices, []string{"thread", ""}) || sum.Chosen != 4 || sum.Updated != before.Updated {
		t.Fatalf("the row: %+v", sum)
	}

	// Many at the same moment, each with a name of its own.
	var wg sync.WaitGroup
	got := make(chan error, 20)
	for i := range cap(got) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Say(id, answers(id, NewID(), wire.AnswerTo{ID: "c1", Option: i%2 + 1}))
			got <- err
		}()
	}
	wg.Wait()
	close(got)
	stored := 0
	for err := range got {
		if err == nil {
			stored++
		} else if !errors.Is(err, ErrAnswered) {
			t.Errorf("an answer that came later: %v", err)
		}
	}
	if stored != 1 {
		t.Fatalf("%d answers were stored", stored)
	}
	for when, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
		sum, _ := s.Session(id)
		if c := s.Choice(id, "c1"); c.How != wire.ChoiceAnswered || c.By != "phone" || c.Answer != 5 || c.Seq != 3 || c.Option == 0 {
			t.Errorf("%s: %+v", when, c)
		}
		if !reflect.DeepEqual(sum.Choices, []string{""}) || sum.Chosen != 4 || sum.Last != 5 {
			t.Errorf("%s, the row: %+v", when, sum)
		}
	}
	if _, err := s.EndChoice(id, wire.Choice{ID: "c1", How: wire.ChoiceTaken}); !errors.Is(err, ErrAnswered) {
		t.Errorf("an answered one was taken back: %v", err)
	}
}

func TestAnAnswerThatIsSentAgain(t *testing.T) {
	_, s, id := newChoices(t)
	leave(t, s, id, wire.Choice{ID: "c1", Question: "First?", Options: []string{"A", "B"}})
	said := answers(id, "answer", wire.AnswerTo{ID: "c1", Option: 2})
	if evs, err := s.Say(id, said); err != nil || len(evs) != 1 {
		t.Fatal(evs, err)
	}
	if evs, err := s.Say(id, said); err != nil || evs != nil { // the reply got lost
		t.Errorf("the same one again: %v %v", evs, err)
	}
	if evs, err := s.Say(id, answers(id, "other", wire.AnswerTo{ID: "c1", Option: 1})); !errors.Is(err, ErrAnswered) || evs != nil {
		t.Errorf("another one: %v %v", evs, err)
	}
	if _, err := s.Say(id, answers(id, "none", wire.AnswerTo{ID: "c9", Option: 1})); !errors.Is(err, ErrNoChoice) {
		t.Errorf("to one that is not there: %v", err)
	}
	if c := s.Choice(id, "c1"); c.Option != 2 {
		t.Errorf("%+v", c)
	}
}

func TestAChoiceThatIsTakenBack(t *testing.T) {
	dir, s, id := newChoices(t)
	leave(t, s, id, wire.Choice{ID: "c1", Question: "First?", Options: []string{"A", "B"}})
	if _, err := s.EndChoice(id, wire.Choice{ID: "c1", How: wire.ChoiceTaken}); err != nil {
		t.Fatal(err)
	}
	last, _ := s.Session(id)
	for when, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
		if _, err := s.Say(id, answers(id, "late", wire.AnswerTo{ID: "c1", Option: 1})); !errors.Is(err, ErrTakenBack) {
			t.Errorf("%s: %v", when, err)
		}
		if _, err := s.EndChoice(id, wire.Choice{ID: "c1", How: wire.ChoiceTaken}); !errors.Is(err, ErrTakenBack) {
			t.Errorf("%s, twice: %v", when, err)
		}
		if sum, _ := s.Session(id); sum.Last != last.Last || sum.Choices != nil || sum.Chosen != 0 {
			t.Errorf("%s: %+v", when, sum)
		}
	}
}

// A choice of a local model is only for outside ones once a person let the conversation go
// there.
func TestAChoiceOfALocalModel(t *testing.T) {
	_, s, id := newChoices(t)
	leave(t, s, id, wire.Choice{ID: "c1", Question: "First?", Options: []string{"A", "B"}, Own: true})
	say := func(ev wire.Event) {
		t.Helper()
		ev.Kind, ev.ID = wire.User, NewID()
		if _, err := s.Say(id, ev); err != nil {
			t.Fatal(err)
		}
	}
	say(wire.Event{Text: "more", By: "phone", Own: true})
	say(wire.Event{Text: "a report", By: wire.Self, From: "thread"})
	if !s.Choice(id, "c1").Own {
		t.Error("a report lets it out")
	}
	say(wire.Event{Text: "go on there", By: "phone"})
	if s.Choice(id, "c1").Own {
		t.Error("a person let it out")
	}
}

// Whoever takes their answer back before the coordinator got it can answer again. Nothing of the
// first answer stays.
func TestAChoiceOpensAgainWithItsAnswerTakenBack(t *testing.T) {
	own := wire.AnswerTo{ID: "c1", Words: "MY WORDS", With: true}
	for what, x := range map[string]struct {
		before []wire.Event // the same answer, that went first
		open   bool
	}{
		"the only one": {nil, true},
		"sent again after it was stopped": {[]wire.Event{answers("", "first", own), {Kind: wire.Halt, By: "phone", Names: []string{ofUser + "first"}},
			{Kind: wire.TakeBack, ID: ofUser + "first", OK: true, Why: wire.OrderStopped}}, true},
		"the coordinator got one": {[]wire.Event{answers("", "first", own), {Kind: wire.Read, ID: ofUser + "first"}}, false},
	} {
		dir, s, id := newChoices(t)
		add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(s.Pending(id)[0]), OK: true})
		leave(t, s, id, wire.Choice{ID: "c1", Question: "First?", Options: []string{"A", "B"}, Session: "thread"})
		leave(t, s, id, wire.Choice{ID: "c2", Question: "Second?", Options: []string{"A", "B"}})
		add(t, s, id, x.before...)
		add(t, s, id, answers("", "mine", own))
		evs, err := s.TakeBack(id, "phone", []string{"mine"})
		if err != nil || len(evs) == 0 {
			t.Fatal(what, evs, err)
		}
		for when, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
			c, row := s.Choice(id, "c1"), []string{""}
			if x.open {
				row = []string{"thread", ""}
			}
			if sum, _ := s.Session(id); !reflect.DeepEqual(sum.Choices, row) {
				t.Errorf("%s, %s: the row has %q", what, when, sum.Choices)
			}
			if x.open != (c.How == "") || x.open && (c.Words != "" || c.By != "" || c.Answer != 0 || c.With || len(c.In) != 0 || c.Anew[len(c.Anew)-1] != evs[0].Seq) || !x.open && (c.Words == "" || c.Answer != 6) {
				t.Errorf("%s, %s: %+v", what, when, c)
			}
		}
		_, err = s.Say(id, answers("", "new", wire.AnswerTo{ID: "c1", Option: 2}))
		if x.open != (err == nil) || !x.open && !errors.Is(err, ErrAnswered) {
			t.Errorf("%s, a new answer: %v", what, err)
		} else if c := s.Choice(id, "c1"); x.open && c.Option != 2 {
			t.Errorf("%s: %+v", what, c)
		}
	}
}

// An answer that was stopped before the coordinator got it leaves the choice open, once that is
// certain. It can be sent again as long as that choice waits.
func TestAChoiceOpensAgainWithItsAnswerStopped(t *testing.T) {
	name, halt, done := ofUser+"mine", wire.Event{Kind: wire.Halt, By: "phone", Names: []string{ofUser + "mine"}}, wire.Event{Kind: wire.Done}
	for what, x := range map[string]struct {
		steps []wire.Event // after the end of the turn before it, unless it waits in that
		waits bool
		at    int // which of them opens it, or 0
	}{
		"it waited behind a turn":     {[]wire.Event{halt, {Kind: wire.TakeBack, ID: name, OK: true, Why: wire.OrderStopped}}, true, 2},
		"before its own turn":         {[]wire.Event{{Kind: wire.Got, ID: wire.Has + name}, halt, {Kind: wire.Got, ID: name, Src: "r", N: 1}, done}, false, 3},
		"it never left the server":    {[]wire.Event{halt, {Kind: wire.Got, ID: name}, done}, false, 2},
		"an older app":                {[]wire.Event{halt, {Kind: wire.Got, ID: name, Src: "r", N: 1}, done}, false, 3},
		"an older app, got after all": {[]wire.Event{halt, {Kind: wire.Got, ID: name, Src: "r", N: 1}, {Kind: wire.Text, Text: "Yes."}, done}, false, 0},
		"the coordinator got it":      {[]wire.Event{{Kind: wire.Got, ID: name, OK: true}, halt, turned(true), done}, false, 0},
	} {
		for _, next := range []string{"sent again", "another answer", "taken back", "something else"} {
			dir, s, id := newChoices(t)
			add(t, s, id, wire.Event{Kind: wire.Got, ID: CommandID(s.Pending(id)[0]), OK: true})
			leave(t, s, id, wire.Choice{ID: "c1", Question: "First?", Options: []string{"A", "B"}})
			if !x.waits {
				add(t, s, id, done)
			}
			add(t, s, id, answers("", "mine", wire.AnswerTo{ID: "c1", Words: "MY WORDS"}))
			sum, _ := s.Session(id)
			add(t, s, id, x.steps...)
			for when, s := range map[string]*Store{"at once": s, "after a new start": open(t, dir)} {
				c, row := s.Choice(id, "c1"), []string(nil)
				if x.at > 0 {
					row = []string{""}
				}
				if sum, _ := s.Session(id); !reflect.DeepEqual(sum.Choices, row) {
					t.Errorf("%s, %s: the row has %q", what, when, sum.Choices)
				}
				if x.at > 0 && (c.How != "" || c.Words != "" || !reflect.DeepEqual(c.Anew, []int64{sum.Last + int64(x.at)})) || x.at == 0 && (c.Words != "MY WORDS" || c.Anew != nil) {
					t.Errorf("%s, %s: %+v", what, when, c)
				}
			}
			again := answers("", "again", wire.AnswerTo{ID: "c1", Words: "MY WORDS"})
			again.Again = sum.Last
			if _, err := s.Undone(id, sum.Last); err != nil { // the agent went on with it
				continue
			}
			var want error
			switch next {
			case "another answer":
				if _, err := s.Say(id, answers("", "new", wire.AnswerTo{ID: "c1", Option: 2})); (err == nil) != (x.at > 0) {
					t.Errorf("%s, a new answer: %v", what, err)
				} else if err == nil {
					want = ErrWentOn
				}
			case "taken back":
				if _, err := s.EndChoice(id, wire.Choice{ID: "c1", How: wire.ChoiceTaken}); (err == nil) != (x.at > 0) {
					t.Errorf("%s, taken back: %v", what, err)
				} else if err == nil {
					want = ErrTakenBack
				}
			case "something else":
				add(t, s, id, wrote("two"))
				if want = ErrWentOn; (s.Choice(id, "c1").How == "") != (x.at > 0) {
					t.Errorf("%s: %+v", what, s.Choice(id, "c1"))
				}
			}
			if _, err := s.Say(id, again); !errors.Is(err, want) {
				t.Errorf("%s, %s, and then sent again: %v, not %v", what, next, err, want)
			} else if c := s.Choice(id, "c1"); next == "sent again" && (c.Words != "MY WORDS" || c.How != wire.ChoiceAnswered) {
				t.Errorf("%s, sent again: %+v", what, c)
			}
		}
	}
}
