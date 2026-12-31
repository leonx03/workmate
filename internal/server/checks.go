package server

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// tellChecks tells leads how the checks of pull requests of their threads ended: once for
// each commit and each way to end, and not if a report or the end of a merge said it. That
// is information, and lets nothing happen. It waits until the lead and each thread of it
// with that pull request are at rest, and while something waits to merge it. What was
// stopped or put away does not count, and neither does a thread that a person went on with.
// This looks at all the work on a computer, so what cannot be told now is told later, if it
// is still so. It needs reports.
func (s *Server) tellChecks(l *link) {
	list := s.store.List()
	for _, me := range list {
		if me.Computer == l.id && me.Role == wire.Lead {
			s.tellChecksTo(me.ID, l, list)
		}
	}
}

func (s *Server) tellChecksTo(lead string, l *link, list []wire.Session) {
	// This first, because nearly always nothing is new.
	work, news := s.workOf(lead), map[string][]wire.Checked{}
	for _, x := range work {
		for c, seen := range s.store.Checked(x.ID) {
			if seen && !s.store.Knows(lead, c) {
				news[x.ID] = append(news[x.ID], c)
			}
		}
	}
	if len(news) == 0 {
		return
	}
	rests := func(x wire.Session) bool { return !busy(x) && x.Limit == nil }
	about, ended := []string{}, []wire.Checked{}
	for _, x := range work {
		if len(news[x.ID]) == 0 || !rests(x) || x.Archived || x.Halter != "" || x.Aside || s.reportWaits(x) {
			continue
		}
		me, err := s.store.Session(lead) // a report can have come just now
		if _, still := s.store.Landed(lead); err != nil || still || !rests(me) || s.hears(me, l, x) != nil {
			continue
		}
		n := len(ended)
		for _, c := range news[x.ID] {
			q := wire.SupervisorAsk{Repo: c.Repo, Number: c.Number}
			if slices.ContainsFunc(work, func(y wire.Session) bool { return !rests(y) && hasPR(y, q) }) ||
				slices.ContainsFunc(list, func(y wire.Session) bool { return s.store.Merges(y.ID, c) }) ||
				s.landTells(me, wire.Fault{Repo: c.Repo, Number: c.Number, Commit: c.Commit}) {
				continue
			}
			if !slices.Contains(ended, c) {
				ended = append(ended, c)
			}
		}
		if len(ended) > n {
			about = append(about, x.ID)
		}
	}
	if len(ended) == 0 {
		return
	}
	slices.SortFunc(ended, func(a, b wire.Checked) int {
		return cmp.Or(cmp.Compare(a.Repo, b.Repo), a.Number-b.Number)
	})
	text := "Checks have ended in work that you gave out:\n"
	for _, c := range ended {
		text += fmt.Sprintf("- %s#%d at commit %s: %s\n", c.Repo, c.Number, clip(c.Commit, 10), c.State)
	}
	evs, err := s.write(lead, l, func(wire.Session) wire.Event {
		return wire.Event{From: about[0], Threads: about, Checks: ended, Text: text}
	})
	if err != nil {
		return // later, once an account has room
	}
	s.pushEvents(lead, evs)
	s.deliver(lead, evs)
}
