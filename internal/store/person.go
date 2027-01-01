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

	// Of agents that are gone: a report can still be about a turn of then, which is one before this step.
	older   []string
	olderTo int64

	tookOver bool // an agent had what the lead before this one kept, and a turn ended since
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
		s.older, s.olderTo = allFrom(s.older, s.mix), msg.Seq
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

// writers gives whose words a message has, other than of a person: of the session that sent it, and of those
// that wrote in the turn in which it did. In its first turn a new lead gets what the one before it kept,
// whoever let it take over and whoever writes then.
func (s *session) writers(msg wire.Event) (out []string) {
	if s.took != nil && !s.tookOver {
		out = wordsOf(s.took.From, s.took.Words)
	}
	switch {
	case msg.Pressed == wire.PressedTake && s.took != nil, fromPerson(msg) && msg.Pressed != wire.PressedTake:
	case msg.Kind != wire.User || msg.From == s.sum.ID: // Workmate itself wrote it, about no other session
		out = allFrom(out, []string{nobodyKnows}, msg.Words)
	default:
		out = allFrom(out, wordsOf(msg.From, msg.Words)) // also without a name
	}
	return slices.DeleteFunc(out, func(id string) bool { return id == s.sum.ID }) // what it said itself
}

// wordsOf reads what a step says of whose words came with it.
func wordsOf(from string, words []string) []string {
	if len(words) == 0 { // from before this was kept
		return allFrom([]string{from, nobodyKnows})
	}
	return allFrom([]string{from}, words)
}

// agentWords gives whose words this session can pass on with what its agent sends now: of all that wrote in the
// turn that goes on.
func (s *session) agentWords() []string {
	switch {
	case s.now != nil:
		return allFrom([]string{s.sum.ID}, s.now.from)
	case s.alone != nil:
		return allFrom([]string{s.sum.ID}, s.alone.from)
	}
	return allFrom([]string{s.sum.ID}, s.soFar(), s.waiting()) // an agent can have what waits already
}

// soFar gives who wrote in what the agent still has, and before its first turn who wrote what waits for it.
func (s *session) soFar() []string {
	if s.last == nil && len(s.pending) > 0 {
		return allFrom(s.mix, s.waiting())
	}
	return s.itselfFrom()
}

func (s *session) waiting() (out []string) {
	for _, p := range s.pending {
		if ForAgent(p.Kind) {
			out = allFrom(out, s.beganBy(p))
		}
	}
	return out
}

// toldWords gives whose words can be in what Workmate tells of this session, from that step on: of all that
// wrote in it while its agent was there.
func (s *session) toldWords(since int64) []string {
	out := allFrom([]string{s.sum.ID}, s.soFar())
	for _, b := range []*begun{s.now, s.alone, s.cut} {
		if b != nil {
			out = allFrom(out, b.from)
		}
	}
	if since < s.olderTo {
		out = allFrom(out, s.older)
	}
	return out
}

// WordsOf gives whose words can be in what Workmate tells of a session, as Event.Words.
func (s *Store) WordsOf(id string) []string {
	ses, err := s.get(id)
	if err != nil {
		return []string{id, nobodyKnows}
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.toldWords(0)
}

// signs writes in a message of a session whose words it has, as that is at this moment. It needs no lock of
// a session.
func (s *Store) signs(to string, ev *wire.Event) {
	if ev.Kind != wire.User || ev.From == "" {
		return
	}
	about := []string{ev.From}
	if ev.By == wire.Self {
		about = allFrom(about, ev.Threads)
	}
	for _, id := range about {
		if id == to {
			continue
		}
		words := []string{id, nobodyKnows}
		if ses, err := s.get(id); err == nil {
			ses.mu.Lock()
			if ev.By != wire.Self {
				words = ses.agentWords()
			} else if id == ev.From {
				words = ses.toldWords(ev.About)
			} else {
				words = ses.toldWords(0)
			}
			ses.mu.Unlock()
		}
		ev.Words = allFrom(ev.Words, words)
	}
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
