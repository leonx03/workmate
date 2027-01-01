package store

import (
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// A message of a person can join the turn that runs. Until the model read it, it is pending as
// any other one: the server has it, and sends it again if the app or the agent goes away. All
// of it follows from the steps, so it is the same after a new start.

// reach is how far a message is that did not begin a turn and was not read yet.
type reach struct {
	given bool   // an agent had it, so it can have been read. That stays so, whatever happens to that agent
	fixed bool   // the agent has it now and cannot give it back
	cuts  bool   // Send now works for it
	why   string // why it waits for the end of the turn, as the app says
}

// TwiceText comes before a message that an agent had before, without a word that it read it.
const TwiceText = "This comes from Workmate, not from the user. The agent or the computer stopped just when you got the message below, so you may have read it already. " +
	"If you did, do not do it a second time: look at what is there, and go on from that.\n\nThe message:\n\n"

// MayJoin reports whether a message may join a turn that runs with its account, model and
// effort: a person wrote it, and it is no command. What they only pressed waits for the end of that turn, unless it is about
// the state of a lead: that is for the work that goes on.
func MayJoin(ev wire.Event) bool {
	return fromPerson(ev) && (ev.Pressed == "" || ev.OfState()) && !IsCommand(ev.Text)
}

// IsCommand reports whether an agent takes a text as a command, which needs a turn of its own.
func IsCommand(text string) bool { return strings.HasPrefix(strings.TrimSpace(text), "/") }

func (s *session) reaches(name string, r reach) {
	if !slices.Contains(wire.UnreadWhys, r.why) {
		r.why = ""
	}
	if s.reach == nil {
		s.reach = map[string]reach{}
	}
	s.reach[name] = r
}

// lets takes that no agent has a message any more. Only that one had it stays.
func (s *session) lets(name string) {
	if s.sends[name].done {
		delete(s.sends, name)
	}
	if s.reach[name].given {
		s.reach[name] = reach{given: true}
	} else {
		delete(s.reach, name)
	}
}

func (s *session) waitsFor(name string) (wire.Event, bool) {
	i := slices.IndexFunc(s.pending, func(p wire.Event) bool { return p.Kind == wire.User && CommandID(p) == name })
	if i < 0 {
		return wire.Event{}, false
	}
	return s.pending[i], true
}

// isGiven takes that the agent gets a message. One that is not pending was read, taken back or
// began a turn, so a late word of it changes nothing.
func (s *session) isGiven(ev wire.Event) {
	if _, is := s.waitsFor(ev.ID); !is {
		return
	}
	s.bare = false
	s.there[ev.ID] = true
	s.gives(ev.ID, false)
	if s.had == nil {
		s.had = map[string]bool{}
	}
	s.had[ev.ID] = true
	s.reaches(ev.ID, reach{given: true, fixed: !ev.OK, cuts: ev.Cuts, why: ev.Why})
}

// isRead takes that the model read a message. It joins the turn that runs, and adds no end.
func (s *session) isRead(ev wire.Event) {
	msg, is := s.waitsFor(ev.ID)
	if !is {
		return
	}
	s.bare = false
	s.drops(ev.ID)
	s.hearsStruck(msg)
	b := s.now
	if !s.halts[ev.ID] && (b == nil || !b.halt) {
		s.goesWith(msg)
	}
	if b == nil && s.sum.Parked {
		b = s.cut
	}
	if b == nil { // the agent began by itself, so what it had open counts for this one too
		own := s.alone
		s.begin(msg, true)
		s.turns++
		if own != nil {
			s.now.open, s.now.desk, s.now.sure = own.open, own.desk, own.sure
		}
		return
	}
	delete(s.halts, ev.ID)
	b.turns = append(slices.Clone(b.turns), msg.Seq)
	b.joined = append(slices.Clone(b.joined), joined{msg, true})
	b.from = allFrom(b.from, s.writers(msg))
	s.mixes(msg, b.from, false)
}

// unread gives the messages of a person that wait while the session is at work. The first one
// without a turn before it does not: that begins now.
func (s *session) unread() (list []wire.Unread) {
	if len(s.pending) == 0 {
		return nil
	}
	turn, going := wire.Event{}, true
	switch {
	case s.sum.Parked && s.cut != nil:
		turn = s.cut.msg
	case s.now != nil:
		turn = s.now.msg
	case s.alone != nil:
		turn = s.alone.msg
	default:
		going = false
	}
	behind := false
	for _, p := range s.inOrder() {
		name := CommandID(p)
		if !ForAgent(p.Kind) || s.halts[name] || p.OfState() { // the state shows a press in it
			continue
		}
		r := s.reach[name]
		if !going {
			if turn, going = p, true; !r.given {
				continue
			}
		}
		if !fromPerson(p) {
			behind = true
			continue
		}
		x := wire.Unread{ID: p.ID, Seq: p.Seq, Why: r.why, Given: r.given && s.there[name], Back: !r.fixed}
		switch {
		case x.Why != "":
		case !MayJoin(p):
			x.Why = wire.UnreadCommand
		case turn.Kind == wire.Compact:
			x.Why = wire.UnreadCompact
		case p.Account != turn.Account || p.Model != turn.Model || p.Effort != turn.Effort:
			x.Why = wire.UnreadModel
		case behind:
			x.Why = wire.UnreadBehind
		}
		behind = behind || x.Why != ""
		x.Now = x.Why == "" && r.cuts
		taking, takes := s.taking[name]
		sends, sent := s.sends[name]
		if takes || sent {
			x.Back, x.Now, x.Taking, x.Sending = false, false, takes, sent
			if x.Order = taking.order; !takes && !sends.done {
				x.Order = sends.order
			}
		}
		list = append(list, x)
	}
	return list
}

// Twice reports whether an agent had this message before and did not say that it read it.
func (s *Store) Twice(id, name string) bool {
	ses, err := s.get(id)
	if err != nil {
		return false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.reach[name].given
}

// Unsent gives the messages that never went to the computer, or that it does not have any
// more, in the order in which they have to go.
func (s *Store) Unsent(id string) []wire.Event {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return slices.DeleteFunc(ses.inOrder(), func(p wire.Event) bool {
		_, gave := ses.gave[CommandID(p)]
		return !ForAgent(p.Kind) || gave || ses.there[CommandID(p)]
	})
}

// Passing is held while the messages of a session go to its computer, so that they go in the
// order of the log, whoever sends them. The caller lets go with what it returns.
func (s *Store) Passing(id string) (done func()) {
	ses, err := s.get(id)
	if err != nil {
		return func() {}
	}
	ses.passing.Lock()
	return ses.passing.Unlock
}
