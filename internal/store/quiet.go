package store

import (
	"log"
	"os"
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// A turn of a coordinator that brought nothing for the user is marked with a step behind its end.
// The server has the rule for that. Here is only what the steps say for certain of such a turn, and
// that nobody ever sees its end without that mark: both come in one go.

// MostQuiet is how many steps a turn can have that does not show. A longer one always shows.
const MostQuiet = 500

// Ended is a turn that ended just now. The store only tells of one that a message began, that ended
// well, and of which it is certain that nothing else is a part of it.
type Ended struct {
	Msg   wire.Event   // the message that began it
	Steps []wire.Event // all of them, from its Got up to its Done

	Shown  int64 // the end of the last turn before it that shows
	Hidden bool  // one after that did not show, and Ready is what that said of it: see QuietTurn.Ready
	Ready  bool
	Rested bool // the session was at rest since then

	first, last int64 // its Got and its Done
}

// lastShown is the last turn that shows.
type lastShown struct {
	end    int64
	well   bool // it ended well, and nobody stopped it
	rested bool // the session was at rest after it
}

// endsForSure gives the turn that ends with this step. It comes before all that forgets the turn.
// Whatever is not in this list is not certain, and then there is none.
func (s *session) endsForSure(ev wire.Event) *Ended {
	b := s.now
	if b == nil || s.turns != 1 || !b.sure || b.halt || b.got == 0 || b.last != nil || len(b.prior) > 0 || b.held || b.tells || b.note != "" {
		return nil
	}
	if b.msg.Kind != wire.User || b.msg.Cut != "" || !slices.Equal(b.turns, []int64{b.msg.Seq}) {
		return nil
	}
	if s.well.at != ev.Seq { // it did not end well, somebody stopped it, or the app did not say
		return nil
	}
	if len(s.asks) > 0 || len(s.back) > 0 || s.later != nil || s.cut != nil || s.sum.Parked || s.behind || !s.shows.well {
		return nil
	}
	if slices.ContainsFunc(s.pending, func(p wire.Event) bool { return fromPerson(p) || !ForAgent(p.Kind) || p.Kind == wire.Compact }) {
		return nil
	}
	return &Ended{Msg: b.msg, Shown: s.shows.end, Hidden: s.sum.Shown != 0, Ready: s.sum.Ready, Rested: s.shows.rested, first: b.got, last: ev.Seq}
}

// hide takes that the turn that ended just before this step does not show.
func (s *session) hide(ev wire.Event) {
	if q := ev.Quiet; q == nil || q.Last != s.ended || q.Last != ev.Seq-1 || s.showed.end == 0 {
		return
	}
	s.shows = s.showed
	s.sum.Shown, s.sum.Ready = s.shows.end, ev.Quiet.Ready
}

// AppendHiding is Append for steps of an app of which only the last one can end a turn. It asks
// whether that turn shows before anybody can see its end. The rule may not ask this store anything.
func (s *Store) AppendHiding(id string, hides func(Ended) *wire.Event, evs ...wire.Event) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	kept, err := ses.addLocked(evs)
	if err != nil || len(kept) == 0 || ses.ending == nil || !ses.stepsOf(ses.ending) {
		return kept, err
	}
	if ev := hides(*ses.ending); ev != nil {
		out, err := ses.addLocked([]wire.Event{*ev})
		if err != nil { // then it shows
			log.Printf("storage: %v", err)
		}
		kept = append(kept, out...)
	}
	return kept, nil
}

// stepsOf reads the steps of a turn, if there are not too many.
func (s *session) stepsOf(t *Ended) bool {
	n := t.last - t.first + 1
	if n > MostQuiet {
		return false
	}
	f, err := os.Open(s.path)
	if err != nil {
		return false
	}
	defer f.Close()
	t.Steps, err = s.read(f, nil, t.first-1, t.last)
	return err == nil && int64(len(t.Steps)) == n
}

// TurnOf gives the step with which the turn that goes on began, or 0.
func (s *Store) TurnOf(id string) int64 {
	ses, err := s.get(id)
	if err != nil {
		return 0
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.now == nil {
		return 0
	}
	return ses.now.got
}
