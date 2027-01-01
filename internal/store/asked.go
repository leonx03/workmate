package store

import (
	"maps"
	"slices"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// Question is a message that counts as what was asked of a session.
type Question struct {
	wire.Event
	Led  bool // the session that leads this one wrote it, and no person
	Open bool // its turn did not end, so the agent was at work on it
	Off  bool // a person struck it out in the state of a lead, so no model gets it

	copies []int64 // the messages that this one sent again
}

// Copy reports whether that name is of a message that this one sent again.
func (q Question) Copy(id string) bool {
	return slices.ContainsFunc(q.copies, func(seq int64) bool { return OfMessage(seq) == id })
}

// Stamp is a time as an agent reads it with a message, in UTC.
func Stamp(at int64) string { return time.UnixMilli(at).UTC().Format("2006-01-02 15:04") }

// Questions gives what was asked of a session before a step, from old to new: the messages of a
// person, and the tasks of the session that leads it. Not what Workmate wrote itself, not what the
// agent did not get, and not the steps in skip. Of a message that was sent again only the last counts.
func (s *Store) Questions(id string, before int64, skip ...int64) (list []Question, err error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	never, struck := s.Never(id), s.LeadState(id).Struck
	ses.mu.Lock()
	open := ses.working()
	for _, p := range ses.pending {
		never[p.Seq] = true
	}
	ses.mu.Unlock()
	err = s.Walk(id, func(ev wire.Event) {
		if ev.Seq >= before || never[ev.Seq] || slices.Contains(skip, ev.Seq) || !asks(ev) {
			return
		}
		var copies []int64
		if ev.Again > 0 {
			if i := slices.IndexFunc(list, func(q Question) bool { return q.Seq == ev.Again }); i >= 0 {
				copies = append(list[i].copies, ev.Again)
				list = slices.Delete(list, i, i+1)
			}
		}
		_, off := struck[OfMessage(ev.Seq)]
		list = append(list, Question{Event: ev, Led: ev.From != "", Open: open[ev.Seq], Off: off, copies: copies})
	})
	return list, err
}

// Shortened reports whether the agent made a summary of its conversation, and did not get back what
// was asked since then.
func (s *Store) Shortened(id string) bool {
	ses, err := s.get(id)
	if err != nil {
		return false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.short
}

// shortens follows that.
func (s *session) shortens(ev wire.Event) {
	switch {
	case ev.Kind == wire.Compacted && ev.OK && ev.By != "Workmate": // else only the row of a conversation that began anew
		s.short = true
	case ev.Kind == wire.GaveBack && ev.OK, ev.Kind == wire.Agent && ev.ID != s.agent:
		s.short = false
	}
}

// asks reports whether a step has words of a person, or of the session that leads this one. A press
// has none, and neither has what goes on with a turn.
func asks(ev wire.Event) bool {
	switch ev.Kind {
	case wire.User:
		return ev.Cut == "" && ev.Pressed == "" && !ev.ByWorkmate()
	case wire.WasAsked: // of an earlier lead
		return true
	case wire.Compact: // what has to stay
		return ev.Text != ""
	}
	return false
}

// working gives the messages of the turn that goes on, or that was cut off and goes on later.
func (s *session) working() map[int64]bool {
	out := map[int64]bool{}
	for _, b := range []*begun{s.now, s.cut} {
		if b == nil || b.tells {
			continue
		}
		for _, p := range append(b.earlier(), b) {
			out[p.seq] = true
			for _, j := range p.joined {
				out[j.msg.Seq] = true
			}
		}
	}
	maps.DeleteFunc(out, func(seq int64, _ bool) bool { return seq == 0 })
	return out
}
