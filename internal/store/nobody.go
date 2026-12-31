package store

import (
	"cmp"
	"slices"

	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/wire"
)

// A question in a session that another one leads does not wait without end. The
// server decides when the time is over; what was left out then is in the steps on
// disk, and here.

// LeftOut is a step that did not run, because nobody answered in time.
type LeftOut struct {
	ID   string // of the question
	Step string // what it was about, in one line
	Seq  int64  // of the answer that nobody gave
	At   int64
	Own  bool // it was on a local model, so an outside model does not hear what it is about

	Ask   int64  // the step with the question
	same  string // equal for the same tool with the same text
	dealt int64  // the last answer of a person to the same step after this, or 0
}

// place is one of a step.
type place struct{ seq, at int64 }

// mostWaits is how many different questions in one piece of work may wait in vain.
// After that each next one is refused at once.
const mostWaits = 3

func sameStep(ask wire.Event) string {
	ask = ask.Reworded()
	return ask.Tool + "\x00" + cmp.Or(ask.Text, ask.Detail)
}

// leftSince gives what was left out after a place. The caller holds the lock.
func (s *session) leftSince(seq int64) []LeftOut {
	i, _ := slices.BinarySearchFunc(s.left, seq+1, func(x LeftOut, at int64) int { return cmp.Compare(x.Seq, at) })
	return s.left[i:]
}

// ranAfterAll takes a step off the list that a person approved in the window of its
// computer, just before the refusal got there. The app says that.
func (s *session) ranAfterAll(ev wire.Event) {
	i := slices.IndexFunc(s.left, func(x LeftOut) bool { return x.ID == ev.ID })
	if i < 0 {
		return
	}
	s.left, s.anew = slices.Delete(slices.Clone(s.left), i, i+1), ev.Seq
	for _, b := range []*begun{s.now, s.cut, s.last} {
		if b == nil {
			continue
		}
		for j := range b.told {
			if b.told[j].id == ev.ID {
				b.told[j].ok, b.told[j].nobody = true, false
			}
		}
	}
}

// Missed is what waits in a session for a person beside its open questions.
type Missed struct {
	Session wire.Session
	Left    []LeftOut // the questions that they missed: of each step the newest, the oldest first
	Vain    bool      // the same question would be refused at once
	Since   int64     // the step with which a person last wrote there, or put it away
}

// missed gives that. The caller holds the lock.
func (s *session) missed() Missed {
	out, again := Missed{Session: s.sum, Vain: s.sum.Supervised() && len(s.leftSince(s.anew)) > 0, Since: s.looked}, map[string]bool{}
	for _, ask := range s.asks {
		again[sameStep(ask)] = true
	}
	for _, x := range slices.Backward(s.leftSince(s.looked)) {
		_, void := s.void[x.dealt] // no agent heard that answer
		if !again[x.same] && (x.dealt == 0 || void) {
			out.Left = append(out.Left, x)
		}
		again[x.same] = true
	}
	slices.Reverse(out.Left)
	return out
}

// deals keeps that a person answered a step that was missed before.
func (s *session) deals(ask, answer wire.Event) {
	same := sameStep(ask)
	for i, x := range s.left {
		if x.same == same {
			s.left[i].dealt = answer.Seq
		}
	}
}

// Missed gives what a person missed in a session since they last wrote there or put it away.
// A step that was asked again is not in it while that is open, or if a person answered it.
func (s *Store) Missed(id string) (Missed, error) {
	ses, err := s.get(id)
	if err != nil {
		return Missed{}, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.missed(), nil
}

// vain reports whether a new question does not have to wait: the same one, or enough
// others, had no answer in this work. It is about a session that is led.
func (s *session) vain(ask wire.Event) bool {
	if ask.Kind != wire.Ask || s.once[ask.ID] || ask.Src != "" && ask.N <= s.seen[ask.Src] || !s.sum.Supervised() {
		return false
	}
	others, same := map[string]bool{}, sameStep(ask)
	for _, x := range s.leftSince(s.anew) {
		others[x.same] = true
	}
	return others[same] || len(others) >= mostWaits
}

// AppendAsk stores a question. With leaves, one that would wait in vain is refused
// in the same write, so that nobody ever sees it open.
func (s *Store) AppendAsk(id string, ask wire.Event, leaves bool) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	evs := []wire.Event{ask}
	if leaves && ses.vain(ask) {
		evs = append(evs, Nobody(ask.ID))
	}
	return ses.addLocked(evs)
}

// Nobody is the only answer that Workmate gives by itself. It is never a yes.
func Nobody(ask string) wire.Event {
	return wire.Event{Kind: wire.Answer, ID: ask, By: "Workmate", Nobody: true}
}

// Asks gives the open questions of a session, the oldest first.
func (s *Store) Asks(id string) (list []wire.Event) {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	for _, ask := range ses.asks {
		list = append(list, ask)
	}
	inorder.Sort(list, func(a, b wire.Event) int { return cmp.Compare(a.Seq, b.Seq) })
	return list
}

// WasLeft reports whether a question ended because nobody answered it.
func (s *Store) WasLeft(id, ask string) bool {
	ses, err := s.get(id)
	if err != nil {
		return false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return slices.ContainsFunc(ses.left, func(x LeftOut) bool { return x.ID == ask })
}

// LeftOut gives the steps that a session left out since the last report about it, and
// since when that is in Unix milliseconds. Heard is the message that this report was
// about, or 0; see Heard. What came with a later message was not in it.
func (s *Store) LeftOut(id string, heard int64) (list []LeftOut, since int64) {
	ses, err := s.get(id)
	if err != nil {
		return nil, 0
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	i, _ := slices.BinarySearchFunc(ses.begins, heard+1, func(x place, seq int64) int { return cmp.Compare(x.seq, seq) })
	if i == len(ses.begins) {
		return nil, 0
	}
	return slices.Clone(ses.leftSince(ses.begins[i].seq)), ses.begins[i].at
}

// LeftAfter gives the steps that a session left out after one of its steps.
func (s *Store) LeftAfter(id string, seq int64) []LeftOut {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return slices.Clone(ses.leftSince(seq))
}

// LeftSince gives the steps that a session left out since a moment.
func (s *Store) LeftSince(id string, at int64) []LeftOut {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(ses.left), func(x LeftOut) bool { return x.At < at })
}
