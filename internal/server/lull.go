package server

import (
	"maps"
	"slices"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// An agent can go on by itself time after time, for example because it looks each minute how a long
// command goes. Each report on that is a turn of who leads it, and counts as a message without a person.
// So these wait until the session is at rest for a moment, and then come as one. What waits follows from
// the steps on disk, so after a new start it is found again. Here is only since when.

const (
	lullRest  = limitLook / 2    // how long it is at rest first
	lullAgain = 10 * time.Minute // from one of these reports to the next, and the longest wait for that rest
)

// lull is a session with such a report.
type lull struct {
	since time.Time // the first turn that it has to tell of
	ended int64     // the last end of a turn
	at    time.Time // when the server saw that
}

// lulls reports whether a report has to wait, and sees to it that somebody looks again. One about work
// that was given since the last report never does. It needs reports.
func (s *Server) lulls(x wire.Session, about int64) bool {
	if s.store.Heard(x.Asker, x.ID) < about {
		return false
	}
	now, w := s.now(), s.late[x.ID]
	if w == nil {
		if s.late == nil {
			s.late = map[string]*lull{}
		}
		w = &lull{since: now}
		s.late[x.ID] = w
	}
	if w.ended != x.Ended {
		w.ended, w.at = x.Ended, now
	}
	last := now.Sub(time.UnixMilli(s.store.HeardItself(x.Asker, x.ID))) // below 0 if the clock was put back
	if (last < 0 || last >= lullAgain) && (now.Sub(w.at) >= lullRest || now.Sub(w.since) >= lullAgain) {
		return false
	}
	s.watchLate()
	return true
}

func (s *Server) watchLate() {
	s.limits.mu.Lock()
	s.limits.late = true
	s.limits.mu.Unlock()
	s.watchLimits(false)
}

// tellLate looks at all that waits like that.
func (s *Server) tellLate() {
	s.reports.Lock()
	defer s.reports.Unlock()
	defer s.pushHeard()
	for _, id := range slices.Sorted(maps.Keys(s.late)) {
		if _, err := s.store.Session(id); err != nil {
			delete(s.late, id)
			continue
		}
		s.passOn(id, "")
	}
	if len(s.late) > 0 { // also one that is at work now
		s.watchLate()
	}
}
