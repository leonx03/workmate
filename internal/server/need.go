package server

import (
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// need says whether a session needs a person, for what, and since which step. It
// is decided here alone: a page follows it, and has no rule of its own. In doubt
// there is none, because the list shows the session in any case.
//
// screen is the step at which its desktop began to wait for a person, or 0.
// Untold says that no session hears how its work ended, although one gave it that,
// and leads that work which it gave out itself is still going on.
func need(x wire.Session, screen int64, untold, leads bool) *wire.Need {
	if x.Archived || x.Parked && x.State != wire.Asking {
		return nil
	}
	ask := screen
	if x.State == wire.Asking {
		ask = max(ask, x.Asks)
	}
	led := x.Asker != "" && !x.Aside
	switch {
	case ask > 0: // also of one that is led: only a person can answer
		return &wire.Need{Kind: wire.NeedAsk, Seq: ask}
	case x.Halter != "" || x.Ended == 0: // who stopped it knows that
		return nil
	case x.State == wire.Failed && (!led || untold):
		return &wire.Need{Kind: wire.NeedStuck, Seq: x.Ended}
	case x.State == wire.Idle && !led && !leads:
		return &wire.Need{Kind: wire.NeedReady, Seq: x.Ended}
	}
	return nil
}

// withNeeds adds to rows that go to a page what each needs. leads says which of
// them have work out. A computer that is off can do nothing with an answer.
func (s *Server) withNeeds(list []wire.Session, leads map[string]bool) {
	screens := s.desks.waits()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range list {
		if x := &list[i]; s.computers[x.Computer] != nil {
			x.Need = need(*x, screens[x.ID], x.Ended != 0 && s.untold[x.ID] == x.Ended, leads[x.ID])
		}
	}
}

// allWithNeeds does it for every session there is.
func (s *Server) allWithNeeds() []wire.Session {
	list := s.store.List()
	leads := map[string]bool{}
	for _, x := range list {
		if busy(x) {
			leads[x.Asker] = true
		}
	}
	s.withNeeds(list, leads)
	return list
}

// pushRow gives every page the row of a session as it is now.
func (s *Server) pushRow(id string) {
	s.latest.Lock()
	defer s.latest.Unlock()
	x, err := s.store.Session(id)
	if err != nil {
		return
	}
	list := []wire.Session{x}
	s.withNeeds(list, map[string]bool{id: x.Role != "" && x.State == wire.Idle && slices.ContainsFunc(s.workOf(id), busy)})
	s.push(sse("session", list[0]))
}

// noLead looks at new steps of a session. If its turn ended and the session that
// gave it that work is deleted, no report follows.
func (s *Server) noLead(id string, evs []wire.Event) {
	if !slices.ContainsFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.Done || ev.Kind == wire.Stopped }) {
		return
	}
	x, err := s.store.Session(id)
	if err != nil || x.Asker == "" {
		return
	}
	if _, err := s.store.Session(x.Asker); err != nil {
		s.mark(x, true)
	}
}

// mark keeps whether no leading session hears how the work of a session ended. It
// says whether that is news.
func (s *Server) mark(x wire.Session, untold bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if at, is := s.untold[x.ID]; (is && at == x.Ended) == untold {
		return false
	}
	if untold {
		s.untold[x.ID] = x.Ended
	} else {
		delete(s.untold, x.ID)
	}
	return true
}

// heard keeps how a report went. The pages get that with pushHeard, after
// everything that follows from it: so none sees a need that is taken back at
// once. It needs reports.
func (s *Server) heard(x wire.Session, ok bool) {
	if s.mark(x, !ok) {
		s.again = append(s.again, x.ID, x.Asker) // the one that leads may have no work out any more
	}
}

// pushHeard needs reports.
func (s *Server) pushHeard() {
	list := s.again
	s.again = nil
	for i, id := range list {
		if !slices.Contains(list[:i], id) {
			s.pushRow(id)
		}
	}
}
