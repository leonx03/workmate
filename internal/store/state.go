package store

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// What a lead keeps outside its conversation, besides its list of steps: lines that it wrote and that
// never change, and what a person struck out of those and of what was asked. All of it follows from the
// steps in the file of that session.

// Strike says who struck something out, and when.
type Strike struct {
	By  string
	At  int64
	seq int64
}

// LeadState is that. It is never changed, only replaced.
type LeadState struct {
	Lines  []wire.StateLine  // in the order of their names, with those that another one took the place of
	Struck map[string]Strike // what is struck out now, by the ID of a line or OfMessage, with each copy of a message
	Keeps  wire.Keeps
}

// Live reports whether a line counts: it is not struck out, and no other one took its place.
func (x LeadState) Live(l wire.StateLine) bool { return l.Off == "" && !l.Over }

// NextLine is the name of the line after n new ones.
func (x LeadState) NextLine(n int) string { return fmt.Sprintf("k%d", len(x.Lines)+n+1) }

// OfMessage is how a message is named when it is struck out.
func OfMessage(seq int64) string { return "m" + strconv.FormatInt(seq, 10) }

func ofName(id string) (seq int64, is bool) {
	text, is := strings.CutPrefix(id, "m")
	seq, err := strconv.ParseInt(text, 10, 64)
	return seq, is && err == nil
}

// ErrNoLine says that nothing with that name can be struck out, and ErrReplaced that something cannot
// count again.
var (
	ErrNoLine   = errors.New("this is not in the state of this session")
	ErrReplaced = errors.New("it wrote another line in the place of this one, so this one stays struck out")
)

// StruckNow is a change by a person that the lead did not hear of yet.
type StruckNow struct {
	ID  string
	Off bool
}

// leading is the state of a lead as the session follows it.
type leading struct {
	LeadState
	again   map[int64]int64 // of a message that was sent again, the one before it
	changes []change
	heard   int64 // place of the last message that brought the changes before it
	was     struct{ by, heard int64 }
	last    int64 // the time of the last step
}

type change struct {
	seq int64
	StruckNow
}

// leads follows the state with one step. It comes before the step changes anything else.
func (s *session) leads(ev wire.Event) {
	if ev.Kind == wire.Created && ev.Role == wire.Lead {
		s.lead = &leading{last: ev.At}
		s.lead.Keeps.Since = ev.At
		s.keeps()
	}
	x := s.lead
	if x == nil {
		return
	}
	// Only work counts, so while it rests or waits for a person the time stands still.
	if ev.At > x.last {
		if s.sum.State != wire.Running || s.sum.Parked {
			x.Keeps.Since += ev.At - x.last
			s.keeps()
		}
		x.last = ev.At
	}
	switch ev.Kind {
	case wire.User:
		if ev.Again > 0 {
			if x.again == nil {
				x.again = map[int64]int64{}
			}
			x.again[ev.Seq] = ev.Again
		}
		return
	case wire.Tasks:
		x.Keeps.At, x.Keeps.Since = ev.At, ev.At
	case wire.KeptLine:
		l := ev.Line
		if l == nil {
			return
		}
		x.Lines = slices.Clone(x.Lines) // the one before can be in use
		if i := x.at(l.Replaces); i >= 0 {
			x.Lines[i].Over = true
		}
		x.Lines = append(x.Lines, wire.StateLine{Line: *l, At: ev.At})
		x.Keeps.At, x.Keeps.Since = ev.At, ev.At
	case wire.Struck:
		if x.Struck = maps.Clone(x.Struck); x.Struck == nil {
			x.Struck = map[string]Strike{}
		}
		if delete(x.Struck, ev.ID); ev.OK {
			x.Struck[ev.ID] = Strike{ev.By, ev.At, ev.Seq}
		}
		if i := x.at(ev.ID); i >= 0 {
			x.Lines = slices.Clone(x.Lines)
			x.Lines[i].Off = x.Struck[ev.ID].By
		}
		x.changes = append(x.changes, change{ev.Seq, StruckNow{ev.ID, ev.OK}})
	case wire.Took: // what came before it is of the earlier lead, and this one gets all of that as it is
		if ev.Took == nil {
			return
		}
		x.Keeps.At, x.Keeps.Since, x.heard = ev.Took.Kept, ev.At, ev.Seq
	default:
		return
	}
	x.Keeps.N, x.Keeps.Decided, x.Keeps.Avoid, x.Keeps.After = ev.Seq, 0, 0, 0
	for _, l := range x.Lines {
		if n := map[string]*int{wire.LineDecided: &x.Keeps.Decided, wire.LineAvoid: &x.Keeps.Avoid, wire.LineAfter: &x.Keeps.After}[l.Part]; n != nil && x.Live(l) {
			*n++
		}
	}
	s.keeps()
}

func (x *leading) at(id string) int {
	return slices.IndexFunc(x.Lines, func(l wire.StateLine) bool { return id != "" && l.ID == id })
}

// first is the message that this one is a copy of, or itself.
func (x *leading) first(seq int64) int64 {
	for x.again[seq] > 0 {
		seq = x.again[seq]
	}
	return seq
}

// struckBy names what a person struck out so that this message does not count: itself, or a copy of it. Who
// sends a message again after that wants it to count, so that copy does.
func (x *leading) struckBy(id string) (ids []string) {
	if _, off := x.Struck[id]; off {
		ids = append(ids, id)
	}
	seq, is := ofName(id)
	if !is || len(x.again) == 0 {
		return ids
	}
	for other, by := range x.Struck {
		if n, is := ofName(other); is && other != id && seq < by.seq && x.first(n) == x.first(seq) {
			ids = append(ids, other)
		}
	}
	return ids
}

// withCopies is the state in which each copy of a struck message is struck out too.
func (x *leading) withCopies() LeadState {
	out := x.LeadState
	if len(x.Struck) == 0 || len(x.again) == 0 {
		return out
	}
	out.Struck = maps.Clone(x.Struck)
	for seq, before := range x.again {
		for _, id := range []string{OfMessage(seq), OfMessage(before)} {
			if by := x.struckBy(id); len(by) > 0 {
				out.Struck[id] = x.Struck[by[0]]
			}
		}
	}
	return out
}

func (s *session) keeps() {
	k := s.lead.Keeps
	s.sum.Keeps = &k
}

// tellsStruck reports whether a message brings what a person struck out. A command has to begin with its
// own words, so the message after it does.
func tellsStruck(ev wire.Event) bool { return ev.Kind == wire.User && !IsCommand(ev.Text) }

// hearsStruck takes that the agent has a message.
func (s *session) hearsStruck(msg wire.Event) {
	if x := s.lead; x != nil && tellsStruck(msg) && msg.Seq > x.heard {
		x.was.by, x.was.heard, x.heard = msg.Seq, x.heard, msg.Seq
	}
}

// withoutPresses takes out what a person pressed in the state: nobody has to send that again. If a
// message did not come to the agent after all, the next one brings what was struck out.
func (s *session) withoutPresses(undone []wire.Undone) []wire.Undone {
	if s.lead == nil {
		return undone
	}
	return slices.DeleteFunc(undone, func(u wire.Undone) bool {
		if x := s.lead; !u.Sent && u.Seq == x.was.by {
			x.heard = x.was.heard
		}
		return s.pressed[u.Seq]
	})
}

// LeadState gives the state of a lead.
func (s *Store) LeadState(id string) LeadState {
	ses, err := s.get(id)
	if err != nil {
		return LeadState{}
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.lead == nil {
		return LeadState{}
	}
	return ses.lead.withCopies()
}

// StruckBefore gives what a person struck out or took back, as it is before a message, and that no
// message before it brought to the lead.
func (s *Store) StruckBefore(id string, ev wire.Event) (list []StruckNow) {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.lead == nil || !tellsStruck(ev) {
		return nil
	}
	first := map[string]bool{}
	for _, c := range ses.lead.changes {
		if c.seq < ses.lead.heard || c.seq > ev.Seq {
			continue
		}
		if _, is := first[c.ID]; !is {
			first[c.ID] = c.Off
		}
		list = append(slices.DeleteFunc(list, func(x StruckNow) bool { return x.ID == c.ID }), c.StruckNow)
	}
	// What was struck out and taken back again is as the lead knows it.
	return slices.DeleteFunc(list, func(x StruckNow) bool { return x.Off != first[x.ID] })
}

// Strike strikes something out of the state of a lead, or takes that back. If that is so already nothing
// happens. Is says that it is a message that counts as what was asked, and else it has to be a line. While
// the lead is at work it hears of it by press. At rest nothing begins, and a lead that was stopped does not go on.
func (s *Store) Strike(id string, ev wire.Event, is bool, press func(wire.Session) wire.Event) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.gone {
		return nil, ErrUnknown
	}
	x := ses.lead
	if x == nil {
		return nil, ErrNoLine
	}
	i := x.at(ev.ID)
	if !is && i < 0 {
		return nil, ErrNoLine
	}
	struck := x.struckBy(ev.ID)
	if len(struck) > 0 == ev.OK {
		return nil, nil
	}
	if i >= 0 && x.Lines[i].Over {
		if ev.OK {
			return nil, ErrNoLine
		}
		return nil, ErrReplaced
	}
	evs := []wire.Event{ev}
	if !ev.OK { // what was struck out can be a copy of it
		evs = nil
		for _, ev.ID = range struck {
			evs = append(evs, ev)
		}
	}
	if AtWork(ses.sum) && ses.sum.Halter == "" {
		evs = append(evs, press(ses.sum))
	}
	return ses.addLocked(evs)
}

// AtWork reports whether something goes on in a session that a message can join.
func AtWork(x wire.Session) bool { return x.State == wire.Running || x.State == wire.Asking }

// PressKeep asks a lead that is at work to bring its state up to date. If that waits already nothing
// happens, and at rest or once it was stopped it says ErrRests.
func (s *Store) PressKeep(id string, press func(wire.Session) wire.Event) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	switch {
	case ses.gone:
		return nil, ErrUnknown
	case ses.lead == nil || !AtWork(ses.sum) || ses.sum.Halter != "":
		return nil, ErrRests
	case slices.ContainsFunc(ses.pending, func(p wire.Event) bool { return p.OfState() && p.Pressed == wire.PressedKeep }):
		return nil, nil
	}
	return ses.addLocked([]wire.Event{press(ses.sum)})
}

// ErrRests says that a lead has no turn to do that in.
var ErrRests = errors.New("it is at rest, so there is nothing to bring up to date")

// WithoutStruck takes the words of messages that were struck out from a text of Workmate that has them
// whole, such as of a turn that goes on.
func (s *Store) WithoutStruck(id, text string) string {
	x := s.LeadState(id)
	if len(x.Struck) == 0 || !strings.Contains(text, AskedText) {
		return text
	}
	s.Walk(id, func(ev wire.Event) {
		if _, off := x.Struck[OfMessage(ev.Seq)]; off && strings.TrimSpace(ev.Text) != "" {
			text = strings.ReplaceAll(text, AskedText+ev.Text, AskedText+"(The user struck this message out, so it does not count any more.)")
		}
	})
	return text
}
