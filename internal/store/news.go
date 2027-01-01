package store

import (
	"maps"
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// news is what a message of Workmate told a supervisor, so that it can be told again if a Stop took that
// message back before a model read it.
type news struct {
	seq         int64
	name, from  string
	about, wait bool
	heard, upto int64 // of from, before this message
	waited      int64
	faults      []wire.Fault // those that it did not know yet
	checks      []wire.Checked
	lands       []string
	msg         wire.Event
}

// hearsNews takes what a message of Workmate tells a supervisor. It also keeps what that changed,
// as long as the message waits.
func (s *session) hearsNews(ev wire.Event) {
	s.retell = slices.DeleteFunc(s.retell, func(m wire.Event) bool {
		return m.Seq == ev.Again || m.About > 0 && m.From == ev.From && m.About <= ev.About
	})
	x := news{msg: ev, seq: ev.Seq, name: CommandID(ev), from: ev.From, about: ev.About > 0, wait: ev.Waits > 0,
		heard: s.heard[ev.From], upto: s.upto[ev.From], waited: s.waited[ev.From]}
	if x.about {
		if s.heard == nil {
			s.heard, s.upto = map[string]int64{}, map[string]int64{}
		}
		if s.heard[ev.From] == ev.About { // the same work, so it is about what the agent did by itself
			if s.lately == nil {
				s.lately = map[string]int64{}
			}
			s.lately[ev.From] = ev.At
		}
		s.heard[ev.From], s.upto[ev.From] = ev.About, ev.Upto
	}
	if x.wait {
		if s.waited == nil {
			s.waited = map[string]int64{}
		}
		s.waited[ev.From] = ev.Waits
	}
	for _, f := range ev.Faults {
		if s.told == nil {
			s.told = map[wire.Fault]bool{}
		}
		if !s.told[f] {
			x.faults = append(x.faults, f)
		}
		s.told[f] = true
	}
	for _, c := range ev.Checks {
		if s.knows == nil {
			s.knows = map[wire.Checked]bool{}
		}
		if !s.knows[c] {
			x.checks = append(x.checks, c)
		}
		s.knows[c] = true
	}
	for i := range s.lands {
		if y := &s.lands[i]; !y.told && slices.Contains(ev.Lands, y.ID) {
			y.told, x.lands = true, append(x.lands, y.ID)
		}
	}
	if ev.ByWorkmate() {
		s.news = slices.DeleteFunc(s.news, func(y news) bool { _, waits := s.waitsFor(y.name); return !waits })
		s.news = append(s.news, x)
	}
}

// unhears is for such a message that a Stop named and that no model got: the supervisor did not hear it.
func (s *session) unhears(seq int64) {
	i := slices.IndexFunc(s.news, func(x news) bool { return x.seq == seq })
	if i < 0 || !s.untell[seq] {
		return
	}
	x := s.news[i]
	s.news = slices.Delete(s.news, i, i+1)
	delete(s.untell, seq)
	if x.about || !x.wait && len(x.msg.Faults)+len(x.msg.Checks)+len(x.msg.Lands) == 0 {
		s.retell = append(s.retell, x.msg)
	}
	// What came before this message is then what came before the next one about the same session.
	next := func(is func(news) bool) *news {
		if j := slices.IndexFunc(s.news[i:], func(y news) bool { return y.from == x.from && is(y) }); j >= 0 {
			return &s.news[i+j]
		}
		return nil
	}
	if x.about {
		delete(s.lately, x.from) // so it can be told again soon
		if y := next(func(y news) bool { return y.about }); y != nil {
			y.heard, y.upto = x.heard, x.upto
		} else {
			s.heard[x.from], s.upto[x.from] = x.heard, x.upto
		}
	}
	if x.wait {
		if y := next(func(y news) bool { return y.wait }); y != nil {
			y.waited = x.waited
		} else {
			s.waited[x.from] = x.waited
		}
	}
	maps.DeleteFunc(s.told, func(f wire.Fault, _ bool) bool { return slices.Contains(x.faults, f) })
	maps.DeleteFunc(s.knows, func(c wire.Checked, _ bool) bool { return slices.Contains(x.checks, c) })
	for i := range s.lands {
		if slices.Contains(x.lands, s.lands[i].ID) {
			s.lands[i].told = false
		}
	}
}

// Retell gives the messages of Workmate that a Stop took back and that were not told again: notes, and
// reports on the end of work. How things stand now says all the others. Words says whose are in it.
func (s *Store) Retell(id string) []wire.Event {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	out := slices.Clone(ses.retell)
	for i := range out { // the one that tells it again adds to this how it is then
		out[i].Words = wordsOf(out[i].From, out[i].Words)
	}
	return out
}

// lifted is who stopped a session, and the messages and answers that let it go on since then, by their
// place. The model got none of those yet: once all of them are taken back, the Stop holds again.
type lifted struct {
	by   string
	with []int64
}

// wakes reports whether a message lets a stopped session go on: one of a person, or of whoever leads it.
// What Workmate writes by itself does not.
func wakes(ev wire.Event) bool {
	return ev.Kind == wire.User && !ev.ByWorkmate() && !ev.OfState() && (ev.Cut == "" || ev.By != wire.Self)
}

// lifts takes that a session goes on after a Stop. In steps from before Workmate held back what it writes
// by itself, that did so too, for good.
func (s *session) lifts(seq int64, wakes bool) {
	if s.sum.Halter != "" {
		s.lifted = lifted{by: s.sum.Halter}
		s.sum.Halter = ""
	}
	if s.still = false; !wakes && len(s.lifted.with) == 0 {
		s.lifted = lifted{}
	} else if wakes && s.lifted.by != "" {
		s.lifted.with = append(s.lifted.with, seq)
	}
}

// unlifts is for a message or an answer that counts for nothing any more.
func (s *session) unlifts(seq int64) {
	i := slices.Index(s.lifted.with, seq)
	if i < 0 {
		return
	}
	if s.lifted.with = slices.Delete(s.lifted.with, i, i+1); len(s.lifted.with) == 0 {
		s.sum.Halter, s.still, s.lifted = s.lifted.by, true, lifted{}
	}
}

// goesWith takes that the model got a message that nobody stopped. So no Stop from before holds any more,
// also if the message was there already when somebody else stopped the turn before it.
func (s *session) goesWith(msg wire.Event) {
	if wakes(msg) {
		s.sum.Halter, s.still, s.lifted = "", false, lifted{}
	}
}

// toldNow names what Workmate itself wrote to a session, or somebody pressed in its state, and no model
// read yet. That goes with each Stop, or it would begin the next turn by itself. A note about what an
// update ended is not told again.
func (s *session) toldNow() (names []string) {
	for _, p := range s.pending {
		if name := CommandID(p); p.Kind == wire.User && (!wakes(p) || p.Cut != "" || p.Pressed == wire.PressedTool) && !s.halts[name] {
			names = append(names, name)
		}
	}
	return names
}
