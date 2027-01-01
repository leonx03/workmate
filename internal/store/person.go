package store

import (
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// Who began a turn stays with it, in whatever way it goes on: after a cut, a limit or an update,
// and with a message that joined it. It follows from the steps, so nothing more is on disk, and a
// session from before has it too. What is not known counts as not of a person.

// mixed is what a session keeps of that for what its agent does by itself.
type mixed struct {
	mix     bool // a turn began that is not only of persons. What the agent does by itself later can come from that
	mixGone bool // the agent that had it is gone, so the next turn of a person ends that
}

// mixes takes who began a turn. Sure is that the agent has its message.
func (s *session) mixes(msg wire.Event, pure, sure bool) {
	switch {
	case msg.Kind != wire.User:
	case !pure:
		s.mix, s.mixGone = true, false
	case sure && s.mixGone:
		s.mix, s.mixGone = false, false
	}
}

// itselfPure reports whether what the agent does by itself comes only from persons.
func (s *session) itselfPure() bool { return s.last != nil && s.last.pure && !s.mix }

// isPure reports whether the turn that this message begins, or that it joins, is only of persons.
func (s *session) isPure(msg wire.Event) bool {
	if s.now != nil && !s.now.pure || s.alone != nil && !s.alone.pure {
		return false
	}
	switch {
	case msg.Kind == wire.Compact || msg.Pressed == wire.PressedTool || msg.Cut != "" && s.cut == nil: // it goes on with what was there
		return s.itselfPure()
	case msg.Cut != "": // and it finishes what ended on a limit before that too
		return s.cut.pure && !slices.ContainsFunc(s.cut.prior, func(p *begun) bool { return !p.pure })
	}
	return fromPerson(msg) && msg.Pressed != wire.PressedTake // the new lead gets what the one before it kept
}

// OfPerson reports whether only persons began the turn that goes on, for its whole length. Before a
// turn it is about the message that waits first, and without one about what the agent does by itself.
func (s *Store) OfPerson(id string) bool {
	ses, err := s.get(id)
	if err != nil {
		return false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	switch {
	case ses.now != nil:
		return ses.now.pure
	case ses.alone != nil:
		return ses.alone.pure
	}
	for _, p := range ses.inOrder() {
		if ForAgent(p.Kind) && !ses.halts[CommandID(p)] {
			return ses.isPure(p)
		}
	}
	return ses.itselfPure()
}
