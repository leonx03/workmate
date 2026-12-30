package store

import (
	"errors"
	"os"
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// A message that ended before an agent carried it out stays with its session, so that a
// person can send it again. All of it follows from the steps, so it is also there after
// a restart, and for conversations from before.

// givenBack is a message that no agent got.
type givenBack struct {
	msg  wire.Event
	halt bool   // a person stopped it
	sent bool   // an agent had it and never said that it read it
	own  *begun // what the agent did by itself when it was refused; that goes on
}

// ErrWentOn says that a message is not to be sent again.
var ErrWentOn = errors.New("this was sent again already, or the conversation went on")

// isBeside reports whether this step is the end of a message that no agent got. It is not that of what
// goes on beside it, and own is what the agent does there by itself.
func (s *session) isBeside(ev wire.Event) (is bool, own *begun) {
	if ev.Kind != wire.Done || len(s.back) == 0 || s.turned != nil {
		return false, nil
	}
	return true, s.back[0].own
}

// undoes says which messages of a person end with this step without being carried out: more
// than one if they joined a turn. It comes before end, which forgets the turn.
func (s *session) undoes(ev wire.Event) (list []wire.Undone) {
	by := func(halt bool) string {
		if halt {
			return s.sum.Halter
		}
		return ""
	}
	was := s.ends
	s.ends = nil
	// The end of a turn has what that took before it, and that of a message without one not.
	if len(s.back) > 0 && s.turned == nil {
		b := s.back[0]
		if s.back = s.back[1:]; b.msg.Cut == "" {
			if !fromPerson(b.msg) {
				return nil
			}
			return []wire.Undone{{Seq: b.msg.Seq, End: ev.Seq, Sent: b.sent, By: by(b.halt)}}
		}
	}
	if ev.Kind == wire.Stopped {
		s.back = nil
	}
	b := s.now
	if s.sum.Parked {
		b = s.cut
	} else if b == nil {
		b = was
	}
	if b == nil {
		return nil
	}
	halt := b.halt || b == was || s.sum.Parked || s.turned != nil && s.turned.Halted
	if !halt && (ev.Cut != "" || ev.Kind == wire.Done && ev.Text == "") {
		return nil // it can go on, or it ended well
	}
	if b.own {
		list = append(list, wire.Undone{Seq: b.seq, End: ev.Seq, Sent: true, Did: b.said, By: by(halt)})
	}
	for _, j := range b.joined {
		if fromPerson(j.msg) {
			list = append(list, wire.Undone{Seq: j.msg.Seq, End: ev.Seq, Sent: true, Did: !j.fresh, By: by(halt)})
		}
	}
	return list
}

// fromPerson reports whether a person wrote a message.
func fromPerson(ev wire.Event) bool {
	return ev.Kind == wire.User && ev.From == "" && ev.By != wire.Self && ev.Cut == ""
}

// goesOn lets go of what this step makes old. A message that no agent got only goes when a
// person writes: what others send meanwhile, or an agent does by itself, takes no place of it.
// So it is with the others of a turn of which one is sent again: the agent goes on with that one.
func (s *session) goesOn(ev wire.Event) {
	switch ev.Kind {
	case wire.User:
		if i := slices.IndexFunc(s.sum.Undone, func(x wire.Undone) bool { return x.Seq == ev.Again }); i >= 0 {
			for _, x := range s.sum.Undone {
				if x.End == s.sum.Undone[i].End {
					if s.beside == nil {
						s.beside = map[int64]bool{}
					}
					s.beside[x.Seq] = true
				}
			}
		}
		s.keepUndone(func(x wire.Undone) bool {
			return s.outlasts(x) && x.Seq != ev.Again && (ev.Again > 0 || !fromPerson(ev))
		})
	case wire.Text, wire.Tool:
		if ev.Tool == wire.Self || s.now != nil && s.now.halt { // the last words of what was stopped
			return
		}
		fallthrough
	case wire.Compact:
		s.keepUndone(s.outlasts)
	}
}

// hasMore reports whether an agent has something to do yet that no person stopped. What was stopped,
// or came back without a turn, only waits for its end.
func (s *session) hasMore() bool {
	n := s.turns - len(s.back)
	if b := s.now; b != nil && b.halt && !slices.ContainsFunc(s.back, func(x givenBack) bool { return x.msg.Seq == b.msg.Seq }) {
		n--
	}
	return n > 0 || slices.ContainsFunc(s.pending, func(p wire.Event) bool { return ForAgent(p.Kind) && !s.halts[CommandID(p)] })
}

// outlasts reports whether a message can still be sent again after an agent went on.
func (s *session) outlasts(x wire.Undone) bool { return !x.Sent || s.beside[x.Seq] }

func (s *session) keepUndone(rule func(wire.Undone) bool) {
	if !slices.ContainsFunc(s.sum.Undone, func(x wire.Undone) bool { return !rule(x) }) {
		return
	}
	s.sum.Undone = slices.DeleteFunc(slices.Clone(s.sum.Undone), func(x wire.Undone) bool { return !rule(x) })
}

func (s *session) isUndone(seq int64) bool {
	return slices.ContainsFunc(s.sum.Undone, func(x wire.Undone) bool { return x.Seq == seq })
}

// Undone returns a message that was not carried out, as it was sent.
func (s *Store) Undone(id string, seq int64) (wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return wire.Event{}, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.gone {
		return wire.Event{}, ErrUnknown
	} else if !ses.isUndone(seq) {
		return wire.Event{}, ErrWentOn
	}
	f, err := os.Open(ses.path)
	if err != nil {
		return wire.Event{}, err
	}
	defer f.Close()
	evs, err := ses.read(f, nil, seq-1, seq)
	if err != nil {
		return wire.Event{}, err
	}
	return evs[0], nil
}
