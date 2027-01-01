package store

import (
	"maps"
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// news is what a message of Workmate told a lead, so that it can be told again if a Stop took that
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
}

// hearsNews takes what a message of Workmate tells a supervisor. Of a lead it also keeps what that
// changed, as long as the message waits.
func (s *session) hearsNews(ev wire.Event) {
	x := news{seq: ev.Seq, name: CommandID(ev), from: ev.From, about: ev.About > 0, wait: ev.Waits > 0,
		heard: s.heard[ev.From], upto: s.upto[ev.From], waited: s.waited[ev.From]}
	if x.about {
		if s.heard == nil {
			s.heard, s.upto = map[string]int64{}, map[string]int64{}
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
	if s.sum.Role == wire.Lead && ev.ByWorkmate() {
		s.news = slices.DeleteFunc(s.news, func(y news) bool { _, waits := s.waitsFor(y.name); return !waits })
		s.news = append(s.news, x)
	}
}

// unhears is for such a message that a Stop named and that no model got: the lead did not hear it.
func (s *session) unhears(seq int64) {
	i := slices.IndexFunc(s.news, func(x news) bool { return x.seq == seq })
	if i < 0 || !s.untell[seq] {
		return
	}
	x := s.news[i]
	s.news = slices.Delete(s.news, i, i+1)
	delete(s.untell, seq)
	// What came before this message is then what came before the next one about the same session.
	next := func(is func(news) bool) *news {
		if j := slices.IndexFunc(s.news[i:], func(y news) bool { return y.from == x.from && is(y) }); j >= 0 {
			return &s.news[i+j]
		}
		return nil
	}
	if x.about {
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

// stoppedLead reports whether somebody stopped this lead and nobody wrote in it since. Until then
// Workmate lets nothing go on here.
func (s *session) stoppedLead() bool { return s.sum.Role == wire.Lead && s.sum.Halter != "" }

// toldNow names what Workmate itself wrote to a lead, or somebody pressed in its state, and no model read
// yet. That goes with each Stop of the lead, or it would begin the next turn by itself. A note about what
// an update ended is not told again. In any session it goes with what lets the work go on after a card.
func (s *session) toldNow() (names []string) {
	lead := s.sum.Role == wire.Lead
	for _, p := range s.pending {
		if name := CommandID(p); p.Kind == wire.User && (p.Pressed == wire.PressedTool || lead && (p.ByWorkmate() || p.Cut != "" || p.OfState())) && !s.halts[name] {
			names = append(names, name)
		}
	}
	return names
}
