package store

import (
	"hash/fnv"
	"strings"
)

// An agent can begin a turn by itself, for example when a command in the background ended. No message
// comes before that, so the message of the last report does not say whether who leads heard of it. The
// place of what it said does.

// oldItself comes before the name of a session in Store.old.
const oldItself = "itself:"

// text is something that the agent said, without the words.
type text struct {
	seq int64
	sum uint64
}

// says takes what the agent said, or how a turn went wrong, at this place. The place only counts in a turn
// that the agent began by itself, while nobody stopped the session and it works for who leads it.
func (s *session) says(seq int64, words string) {
	h := fnv.New64a()
	h.Write([]byte(strings.TrimSpace(words)))
	if sum := h.Sum64(); len(s.texts) == 0 || s.texts[len(s.texts)-1].sum != sum {
		s.texts = append(s.texts, text{seq, sum})
	}
	if s.now == nil && s.alone != nil && s.sum.Halter == "" && !s.sum.Aside && s.sum.Asker != "" {
		s.itself = seq
	}
}

// saysAgain reports whether the newest text is the same as the last one up to a step.
func (s *session) saysAgain(upto int64) bool {
	same := false
	for _, x := range s.texts {
		if x.seq <= upto {
			same = x.sum == s.texts[len(s.texts)-1].sum
		}
	}
	return same
}

// HeardItself says when a supervisor last got a report that was only about what a session did by itself,
// in Unix milliseconds, or 0.
func (s *Store) HeardItself(supervisor, id string) int64 {
	ses, err := s.get(supervisor)
	if err != nil {
		return 0
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.lately[id]
}

// itselfOf is the place of what the agent said last by itself, or 0 if who leads the session now has nothing to hear of it. It needs the lock
// of the session.
func (s *Store) itselfOf(ses *session) int64 {
	if ses.itself <= max(ses.whole, s.old[oldItself+ses.sum.ID]) {
		return 0
	}
	return ses.itself
}

// Itself gives the last thing that the agent of a session said in a turn that it began by itself, if who
// leads the session did not hear it, or 0. All that was said after from is then for that one, and new.
func (s *Store) Itself(id string) (seq, from int64) {
	ses, err := s.get(id)
	if err != nil {
		return 0, 0
	}
	ses.mu.Lock()
	asker, seq, whole := s.LeadNow(ses.sum.Asker), s.itselfOf(ses), ses.whole
	ses.mu.Unlock()
	upto := s.HeardUpto(asker, id)
	if seq <= upto {
		return 0, 0
	}
	return seq, max(upto, whole)
}
