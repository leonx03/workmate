package store

import (
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// Who began a turn stays with it, in whatever way it goes on: after a cut, a limit or an update,
// and with a message that joined it. It follows from the steps, so nothing more is on disk, and a
// session from before has it too. What is not known counts as not of a person.

// nobodyKnows stands among the sessions that began a turn for one that is not known: a step that cannot be
// read, or a message that Workmate wrote about no other session.
const nobodyKnows = ""

// mostFrom is how many sessions are told apart there. With more it is as if nobody knows.
const mostFrom = 20

// mixed is what a session keeps of that for what its agent does by itself.
type mixed struct {
	mix     []string // the sessions whose words the agent still has. What it does by itself later can come from those
	mixGone bool     // the agent that had them is gone, so the next turn of a person ends that
}

// allFrom puts lists of such sessions together.
func allFrom(lists ...[]string) (out []string) {
	for _, id := range slices.Concat(lists...) {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if len(out) > mostFrom {
		return []string{nobodyKnows}
	}
	return out
}

// mixes takes who began a turn. Sure is that the agent has its message.
func (s *session) mixes(msg wire.Event, from []string, sure bool) {
	switch {
	case msg.Kind != wire.User:
	case len(from) > 0:
		s.mix, s.mixGone = allFrom(s.mix, from), false
	case sure && s.mixGone:
		s.mix, s.mixGone = nil, false
	}
}

// itselfFrom gives the sessions from which can come what the agent does by itself, and nothing if that is
// only from persons.
func (s *session) itselfFrom() []string {
	if s.last == nil {
		return allFrom([]string{nobodyKnows}, s.mix)
	}
	return allFrom(s.last.from, s.mix)
}

// writers gives whose words a message has, other than of a person. A new lead gets what the one before it
// kept, also if a person let it take over.
func (s *session) writers(msg wire.Event) []string {
	switch {
	case fromPerson(msg) && msg.Pressed != wire.PressedTake:
		return nil
	case msg.Pressed == wire.PressedTake && s.took != nil:
		return []string{s.took.From}
	case msg.Kind != wire.User || msg.From == s.sum.ID: // Workmate itself wrote it, about no other session
		return []string{nobodyKnows}
	}
	return []string{msg.From} // also without a name
}

// beganBy gives the sessions whose words are in the turn that this message begins, or that it joins.
func (s *session) beganBy(msg wire.Event) []string {
	var goes []string
	if s.now != nil {
		goes = s.now.from
	}
	if s.alone != nil {
		goes = allFrom(goes, s.alone.from)
	}
	switch {
	case msg.Kind == wire.Compact || msg.Pressed == wire.PressedTool || msg.Cut != "" && s.cut == nil: // it goes on with what was there
		return allFrom(goes, s.itselfFrom())
	case msg.Cut != "": // and it finishes what ended on a limit before that too
		goes = allFrom(goes, s.cut.from)
		for _, p := range s.cut.prior {
			goes = allFrom(goes, p.from)
		}
		return goes
	}
	return allFrom(goes, s.writers(msg))
}

// BegunBy gives the other sessions that began the turn that goes on, or that wrote in it, for its whole
// length: nothing if only persons did, and an empty name for one that is not known. Before a turn it is about
// the message that waits first, and without one about what the agent does by itself.
func (s *Store) BegunBy(id string) []string {
	ses, err := s.get(id)
	if err != nil {
		return []string{nobodyKnows}
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	switch {
	case ses.now != nil:
		return slices.Clone(ses.now.from)
	case ses.alone != nil:
		return slices.Clone(ses.alone.from)
	}
	for _, p := range ses.inOrder() {
		if ForAgent(p.Kind) && !ses.halts[CommandID(p)] {
			return slices.Clone(ses.beganBy(p))
		}
	}
	return slices.Clone(ses.itselfFrom())
}

// OfPerson reports whether only persons began that.
func (s *Store) OfPerson(id string) bool { return len(s.BegunBy(id)) == 0 }
