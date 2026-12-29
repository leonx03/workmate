package store

import (
	"regexp"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// A message of Workmate itself is no work: a note about what has ended for an update, a report about
// another session, a merge that ended. What an agent says to it goes on with work that somebody gave
// before, and that may not be for the one that leads the session. So this keeps whose work that is.
// Where the steps do not say it, it is of everybody who can have given it.

// Writer is who gave work to a session: the session From, a person from the conversation of the
// coordinator Via, or with neither a person in the session itself.
type Writer struct{ From, Via string }

// given is work that a session gave out: for whom, and whether it heard since then how that ended.
type given struct {
	whose []Writer
	heard bool
}

// both gives each of two lists once, and changes neither.
func both(a, b []Writer) []Writer {
	a = slices.Clip(a)
	for _, w := range b {
		if !slices.Contains(a, w) {
			a = append(a, w)
		}
	}
	return a
}

// everyone is who gave the work of a turn, and of those that it finishes too.
func (b *begun) everyone() []Writer {
	list := b.whose
	for _, p := range b.prior {
		list = both(list, p.whose)
	}
	return list
}

func (s *session) whoseIs(msg wire.Event) []Writer {
	if w := s.whose[msg.Seq]; w != nil {
		return w
	}
	return []Writer{{msg.From, msg.Via}}
}

// goesBack takes in a message, before anything else of it changes the turn that was cut off.
func (s *session) goesBack(ev wire.Event) {
	var list []Writer
	switch {
	case s.onward[ev.Seq] != nil:
		list = s.cut.everyone()
	case ev.Cut != "":
		if s.cut != nil {
			list = s.cut.everyone()
		}
		if s.last != nil {
			list = both(list, s.last.everyone())
		}
		list, s.ran = both(list, s.ran), nil // it says what has ended
	case ev.ByWorkmate():
		about := ev.Lands
		if len(about) == 0 {
			if about = ev.Threads; len(about) == 0 {
				about = []string{ev.From}
			}
		}
		for _, id := range about {
			g := s.gaveOut[id]
			if g == nil { // no step says who
				list = both(list, s.wrote)
				continue
			}
			list = both(list, g.whose)
			g.heard = g.heard || ev.About > 0
		}
		if g := s.gaveOut[""]; g != nil {
			list = both(list, g.whose)
		}
	default:
		s.wrote = both(s.wrote, []Writer{{ev.From, ev.Via}})
		return
	}
	if s.whose == nil {
		s.whose = map[int64][]Writer{}
	}
	s.whose[ev.Seq] = list
}

// by is who gave the work that the agent does now.
func (s *session) by() []Writer {
	if s.now != nil {
		return s.now.everyone()
	} else if s.last != nil {
		return s.last.everyone()
	}
	return s.wrote
}

func (s *session) givesTo(id string) {
	g := s.gaveOut[id]
	if g == nil || g.heard && id != "" {
		if g = new(given); s.gaveOut == nil {
			s.gaveOut = map[string]*given{}
		}
		s.gaveOut[id] = g
	}
	g.whose = both(g.whose, s.by())
}

// asksToMerge takes that a pull request waits for its checks. Its later steps are news about that.
func (s *session) asksToMerge(id string) {
	if s.gaveOut[id] == nil {
		s.givesTo(id)
	}
}

var (
	wroteTo = regexp.MustCompile(`(?:^|\n)session: (\w+)`)
	started = regexp.MustCompile(`^Started as (\w+)\.`)
)

// givesOut follows what an agent leaves for later: work for another session, and what goes on in the
// background. A helper can do that too, and does not say so in its step.
func (s *session) givesOut(ev wire.Event) {
	if ev.Behind || ev.Kind == wire.Tool && slices.Contains([]string{"Agent", "Monitor", "Workflow"}, ev.Tool) {
		s.ran = both(s.ran, s.by())
	}
	switch {
	case ev.Kind == wire.Tool && strings.HasSuffix(ev.Tool, "message_session"):
		id := "" // it can be any of them
		if m := wroteTo.FindStringSubmatch(ev.Detail); m != nil {
			id = m[1]
		}
		s.givesTo(id)
	case ev.Kind == wire.Tool && strings.HasSuffix(ev.Tool, "start_session"):
		if s.opens == nil {
			s.opens = map[string]bool{}
		}
		s.opens[ev.ID] = true
	case ev.Kind == wire.Result && s.opens[ev.ID]:
		delete(s.opens, ev.ID)
		if m := started.FindStringSubmatch(ev.Text); m != nil && ev.OK {
			s.givesTo(m[1])
		}
	}
}
