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
