package store

import (
	"errors"
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// The choices that a coordinator left for the user. What a person answers closes one in the
// same step as the message itself, so there is no moment in which only one of the two is there.

// Why a choice is not open any more.
var (
	ErrAnswered  = errors.New("this was answered already")
	ErrTakenBack = errors.New("this choice was taken back, so nothing was sent")
	ErrNoChoice  = errors.New("there is no such choice in this session")
)

// Choice is one as it is now, with what only the server uses. Neither goes to a page, so they
// are not in wire.Choice.
type Choice struct {
	wire.Choice
	With bool    `json:"-"` // of the answer: see wire.AnswerTo
	In   []int64 `json:"-"` // each message with that answer: more than one if it was sent again
	Anew []int64 `json:"-"` // the steps with which it opened again, because no model gets the answer

	Lifter string `json:"-"` // the ID of the answer, if that lifted the lock of the thread
	Mark   string `json:"-"` // of that lock
}

// Choices gives all of them, the oldest first, as they are now. The words of an answer are
// in there too, so who shows one looks first who may have them.
func (s *Store) Choices(id string) []Choice {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.choices
}

// Choice gives one of them, with an empty ID if it is not there.
func (s *Store) Choice(id, choice string) Choice {
	for _, c := range s.Choices(id) {
		if c.ID == choice {
			return c
		}
	}
	return Choice{}
}

// EndChoice closes one without an answer, if it is still open.
func (s *Store) EndChoice(id string, end wire.Choice) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if err := ses.isOpen(end.ID); err != nil {
		return nil, err
	}
	return ses.addLocked([]wire.Event{{Kind: wire.LeftChoice, Choice: &end}})
}

// mayAnswer reports why an answer does not count any more. Sent again it can have closed its choice
// itself, if an agent had it.
func (s *session) mayAnswer(ev wire.Event) error {
	err, a := s.isOpen(ev.Answers.ID), ev.Answers
	if ev.Again > 0 && err == ErrAnswered && slices.ContainsFunc(s.choices, func(c Choice) bool { return c.ID == a.ID && c.Option == a.Option && c.Words == a.Words }) {
		return nil
	}
	return err
}

func (s *session) isOpen(choice string) error {
	i := slices.IndexFunc(s.choices, func(c Choice) bool { return c.ID == choice })
	switch {
	case i < 0:
		return ErrNoChoice
	case s.choices[i].How == wire.ChoiceAnswered:
		return ErrAnswered
	case s.choices[i].How != "":
		return ErrTakenBack
	}
	return nil
}

// choose is for a step that says something of a choice. Each time there is a new list,
// because the one before can be in use.
func (s *session) choose(ev wire.Event) {
	change := func(id string, with func(*Choice)) {
		if i := slices.IndexFunc(s.choices, func(c Choice) bool { return c.ID == id }); i >= 0 {
			s.choices = slices.Clone(s.choices)
			with(&s.choices[i])
		}
	}
	switch c, a := ev.Choice, ev.Answers; {
	case ev.Kind == wire.LeftChoice && c != nil && c.Question != "":
		if slices.ContainsFunc(s.choices, func(x Choice) bool { return x.ID == c.ID }) {
			break
		}
		fresh := Choice{Choice: *c}
		fresh.Seq, fresh.At = ev.Seq, ev.At
		s.choices = append(slices.Clone(s.choices), fresh)
	case ev.Kind == wire.LeftChoice && c != nil:
		change(c.ID, func(x *Choice) {
			x.Left = x.Left || c.Left
			if x.How == "" && c.How != "" {
				x.How, x.Why = c.How, c.Why
			}
		})
	case ev.Kind == wire.User && ev.From == "" && ev.Cut == "":
		if !ev.Own && slices.ContainsFunc(s.choices, func(x Choice) bool { return x.Own }) {
			// A person let this conversation go on with an outside model.
			s.choices = slices.Clone(s.choices)
			for i := range s.choices {
				s.choices[i].Own = false
			}
		}
		if a != nil {
			change(a.ID, func(x *Choice) {
				if x.How == wire.ChoiceAnswered || x.How == "" {
					x.In = append(slices.Clone(x.In), ev.Seq)
				}
				if x.How == "" { // else it is the same answer, sent again
					x.How, x.By, x.Answer, x.Option, x.Words, x.With = wire.ChoiceAnswered, ev.By, ev.Seq, a.Option, a.Words, a.With
					if x.Lock = a.Lock; a.Lock == wire.LockLifted {
						x.Lifter, x.Mark = ev.ID, a.Lets
					}
				}
			})
		}
	default:
		return
	}
	s.choicesInRow()
}

// reopens is for a message that no model gets, since the step at: a person took it back, or stopped
// it. If that was the answer to a choice, and no model got the same one with another message, the
// choice waits again.
func (s *session) reopens(seq, at int64) {
	i := slices.IndexFunc(s.choices, func(c Choice) bool { return slices.Contains(c.In, seq) })
	if i < 0 {
		return
	}
	s.choices = slices.Clone(s.choices)
	x := &s.choices[i]
	x.In = slices.DeleteFunc(slices.Clone(x.In), func(in int64) bool { return in == seq })
	if j := slices.IndexFunc(x.In, func(in int64) bool { return !s.never[in] }); j >= 0 {
		x.Answer = x.In[j]
		return
	}
	x.In, x.Anew = nil, append(slices.Clone(x.Anew), at)
	x.How, x.By, x.Answer, x.Option, x.Words, x.With = "", "", 0, 0, "", false
	if x.Lifter != "" {
		if s.unlifted == nil {
			s.unlifted = map[string]bool{}
		}
		s.unlifted[x.Lifter] = true
	}
	x.Lock, x.Lifter, x.Mark = "", "", ""
	s.choicesInRow()
}

func (s *session) choicesInRow() {
	s.sum.Choices, s.sum.Chosen = nil, 0
	for _, c := range s.choices {
		if c.How == "" {
			s.sum.Choices, s.sum.Chosen = append(s.sum.Choices, c.Session), c.Seq
		}
	}
}
