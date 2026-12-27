package store

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// A turn that was cut off, by a crash, a power cut or a restart, is marked. What
// it had open says whether it may go on by itself.

// begun is a turn that the agent began.
type begun struct {
	msg  wire.Event // with which it began
	text string     // what the person asked, also when it goes on after a cut
	seq  int64      // of that
	said bool       // the agent did something since
	did  bool       // the same, but not counting what it did before a cut
	last *begun     // what was cut off before this one, to go back to if no agent gets this
	sure bool       // each step of it was kept before it happened
	open map[string]string
	note string // what the agent has to hear after an update; it did once it does something
	halt bool   // a person stopped it
	desk bool   // it used the desktop
	told []told // the answers to its questions; after an update only to those that stayed open
}

// told is an answer that a person gave, for an agent that was stopped before it
// could hear that.
type told struct {
	id, step string
	ok       bool
	nobody   bool // nobody gave it in time
}

func (s *session) begin(msg wire.Event, sure bool) {
	halt := s.halts[CommandID(msg)]
	delete(s.halts, CommandID(msg))
	if s.turns > 0 { // from an older app: which step belongs to which message is not known
		s.now.sure = false
		return
	}
	was := s.cut
	s.now, s.cut = &begun{msg: msg, text: msg.Text, seq: msg.Seq, sure: sure, last: was, halt: halt, open: map[string]string{}}, nil
	if msg.Cut != "" && was != nil {
		s.now.text, s.now.seq, s.now.said = was.text, was.seq, was.said
		if !was.did {
			s.now.note = was.heard()
		}
	}
	if msg.Kind == wire.User {
		s.last = s.now
	}
}

// follow keeps which tools are at work.
func (s *session) follow(ev wire.Event) {
	s.behind = s.behind || ev.Behind
	if s.now == nil || ev.Tool == wire.Self {
		return
	}
	switch ev.Kind {
	case wire.Tool:
		s.now.said, s.now.did, s.now.open[ev.ID] = true, true, ev.Tool
		s.now.desk = s.now.desk || ev.Tool == wire.DeskUse
	case wire.Result:
		delete(s.now.open, ev.ID)
	default:
		s.now.said, s.now.did = true, true
	}
}

// end comes before the count of the turns goes down.
func (s *session) end(ev wire.Event) {
	if s.now != nil && s.now.halt {
		s.stopped(s.now)
	}
	if s.sum.Parked { // a person ended it, or something went wrong with it
		s.sum.Parked = false
		if ev.Kind == wire.Done {
			s.stopped(s.cut)
			s.cut = nil
		}
		return
	}
	if ev.Kind == wire.Stopped && ev.Cut == wire.CutUpdate && s.park(ev.Detail, ev.Asks) {
		return
	}
	if ev.Kind == wire.Stopped {
		if ev.Cut != "" && s.now != nil && s.now.msg.Kind == wire.User && !s.now.halt {
			s.cut, s.now.last = s.now, nil
		} else if ev.Cut == "" && s.now != nil && !s.now.sure && !s.now.did {
			// Refused, for example because the rights changed. What was cut off
			// before can still go on, once that is allowed again.
			s.cut = s.now.last
		}
		s.now, s.behind = nil, false // with the agent went what it began
	} else if s.turns > 1 {
		s.now.sure, s.now.halt = false, false
	} else {
		s.now = nil
	}
}

func (s *session) stopped(b *begun) {
	if b == nil {
		return
	}
	if s.stops == nil {
		s.stops = map[int64]bool{}
	}
	s.stops[b.seq] = !b.said
}

// Stops says which messages a person stopped, by their number: true if the agent did
// nothing with it yet, also when its computer still has to hear of that.
func (s *Store) Stops(id string) map[int64]bool {
	out := map[int64]bool{}
	ses, err := s.get(id)
	if err != nil {
		return out
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	maps.Copy(out, ses.stops)
	for _, p := range ses.pending {
		if ses.halts[CommandID(p)] {
			out[p.Seq] = true
		}
	}
	return out
}

// park keeps a turn that Workmate itself stopped between two steps. A turn that
// the agent began by itself goes on as the last one of a message did.
func (s *session) park(note string, asks []string) bool {
	b := s.now
	if b == nil && s.last != nil {
		own := *s.last
		own.said, own.did, own.note, own.halt = true, true, "", false
		b = &own
	}
	if b == nil || b.halt || b.msg.Kind != wire.User {
		return false
	}
	if !b.did && b.note != "" { // it did not hear of the update before this one
		note = strings.TrimSpace(b.note + "\n\n" + note)
	}
	b.told = slices.DeleteFunc(slices.Clone(b.told), func(x told) bool { return !slices.Contains(asks, x.id) })
	b.note, b.did, b.last = note, false, nil
	s.cut, s.now, s.behind, s.sum.Parked = b, nil, false, true
	return true
}

// answered keeps what a person said to a question, in case the agent is stopped
// before it hears that, or is gone already.
func (s *session) answered(ask, ev wire.Event) {
	b := s.now
	if s.sum.Parked {
		b = s.cut
	} else if b == nil {
		b = s.last // it began to answer by itself
	}
	if b == nil || ask.Computer != "" || ev.By == "cancelled" {
		return
	}
	b.told = append(b.told, told{ask.ID, stepOf(ask), ev.OK, ev.Nobody})
}

// stepOf is what a question is about, in one line.
func stepOf(ask wire.Event) string {
	step := ask.Tool
	if text := strings.Join(strings.Fields(cmp.Or(ask.Text, ask.Detail)), " "); text != "" {
		step += ": " + short(text, 300)
	}
	return step
}

// heard is what the agent has to hear first when a turn goes on.
func (b *begun) heard() string {
	yes, no, nobody := "", "", ""
	for _, x := range b.told {
		if x.ok {
			yes += "\n- " + x.step
		} else if x.nobody {
			nobody += "\n- " + x.step
		} else {
			no += "\n- " + x.step
		}
	}
	parts := []string{b.note}
	if yes != "" {
		parts = append(parts, "The user approved this, but it did not run yet. Do exactly the same step now. Anything else is asked again:"+yes)
	}
	if no != "" {
		parts = append(parts, "The user refused this. Do not do it, also if it is named above:"+no)
	}
	if nobody != "" {
		parts = append(parts, wire.NobodyText+" This is about:"+nobody)
	}
	return strings.TrimSpace(strings.Join(parts, "\n\n"))
}

// loose reports whether something was open that must not simply happen again.
func (s *session) loose() bool {
	// On the desktop a step can be cut off and still have an answer. Somebody has
	// to look first what is on that screen.
	if !s.now.sure || s.now.desk || s.behind || len(s.asks) > 0 {
		return true
	}
	for _, tool := range s.now.open {
		if !wire.Reads(tool) {
			return true
		}
	}
	return false
}

// CutOff marks that the agent of a session is gone in the middle of its turn.
// That turn goes on by itself if nothing was open, but not twice in a row.
func (s *Store) CutOff(id, why string) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.sum.Parked {
		return nil, nil // it was stopped at a safe point, and goes on; see GoOnParked
	}
	evs := []wire.Event{{Kind: wire.Stopped, Text: why}}
	if now := ses.now; now != nil && now.msg.Kind == wire.User && !now.halt {
		evs[0].Cut = wire.CutOff
		if ses.loose() {
			evs[0].Cut = wire.CutOpen
		} else if again := now.msg.Cut != "" && now.msg.Cut != wire.CutUpdate && now.msg.By == wire.Self; !again && !ses.sum.Archived {
			evs = append(evs, now.goOn(wire.Self, wire.CutOff))
		}
	}
	return ses.addLocked(evs)
}

// stop is about the turn that goes on, or else about the messages that no agent
// has yet.
func (s *session) stop() {
	if s.sum.Parked {
		return // Done follows
	}
	if s.turns > 0 && s.now != nil {
		s.now.halt = true
		return
	}
	for _, p := range s.pending {
		if ForAgent(p.Kind) {
			if s.halts == nil {
				s.halts = map[string]bool{}
			}
			s.halts[CommandID(p)] = true
		}
	}
}

// Halt keeps that a person stopped what a session does, if it does something
// that was not stopped yet. A pull request that waits for its checks counts too, and
// so does one that may begin to.
func (s *Store) Halt(id, by string) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.sum.Parked { // no agent has to hear of it
		return ses.addLocked([]wire.Event{{Kind: wire.Halt, By: by}, {Kind: wire.Done}})
	}
	if slices.ContainsFunc(ses.lands, landed.open) {
		return ses.addLocked([]wire.Event{{Kind: wire.Halt, By: by}})
	} else if ses.turns > 0 {
		if ses.now == nil || ses.now.halt {
			return nil, nil
		}
	} else if !slices.ContainsFunc(ses.pending, func(p wire.Event) bool { return ForAgent(p.Kind) && !ses.halts[CommandID(p)] }) {
		return nil, nil
	}
	return ses.addLocked([]wire.Event{{Kind: wire.Halt, By: by}})
}

// Halting names the messages that were stopped, and of which the end did not
// come yet.
func (s *Store) Halting(id string) []string {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	list := slices.Sorted(maps.Keys(ses.halts))
	if ses.now != nil && ses.now.halt {
		list = append(list, CommandID(ses.now.msg))
	}
	return list
}

// Settle ends the messages that a person stopped and that their computer does
// not have. If it knows the session, it may still have those that it told of.
func (s *Store) Settle(id string, known bool) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	var evs []wire.Event
	for _, p := range ses.pending {
		if name := CommandID(p); ses.halts[name] && !(known && ses.there[name]) {
			evs = append(evs, wire.Event{Kind: wire.Got, ID: name}, wire.Event{Kind: wire.Done})
		}
	}
	if evs == nil {
		return nil, nil
	}
	return ses.addLocked(evs)
}

// ErrNotCut says that there is nothing to go on with.
var ErrNotCut = errors.New("nothing was cut off here, or it goes on already")

// GoOn lets a turn that was cut off go on, because a person wants that.
func (s *Store) GoOn(id, by string) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if !ses.sum.Cut {
		return nil, ErrNotCut
	}
	// Whether something was open is on the page; the agent looks in any case.
	return ses.addLocked([]wire.Event{ses.cut.goOn(by, wire.CutOpen)})
}

// GoOnParked lets a turn go on that was stopped for an update, once. With a
// question that is still open it waits for the answer.
func (s *Store) GoOnParked(id string) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if !ses.sum.Parked || ses.cut == nil || len(ses.asks) > 0 {
		return nil, nil
	}
	return ses.addLocked([]wire.Event{ses.cut.goOn(wire.Self, wire.CutUpdate)})
}

// AfterUpdate tells the agent of a session without a turn what was ended for an
// update. A turn that goes on heard it already.
func (s *Store) AfterUpdate(id, note string) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.last == nil || ses.sum.Archived || ses.sum.Parked {
		return nil, nil
	}
	own := *ses.last
	own.said, own.note, own.told = true, note, nil
	ev := own.goOn(wire.Self, wire.CutUpdate)
	ev.Text = "This comes from Workmate, not from the user. " + note
	return ses.addLocked([]wire.Event{ev})
}

// CutAt is the number of the message whose turn was cut off, or 0.
func (s *Store) CutAt(id string) int64 {
	ses, err := s.get(id)
	if err != nil {
		return 0
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.cut == nil {
		return 0
	}
	return ses.cut.seq
}

// AskedText comes before the message of a turn that was cut off before it did anything.
const AskedText = "\n\nYou had just got this message:\n\n"

func (b *begun) goOn(by, cut string) wire.Event {
	text := "This comes from Workmate, not from the user. Your turn was cut off, because the agent or the computer stopped. " +
		"Go on where you were. What was finished is done, so do not do it again. What ran in the background has ended."
	if cut == wire.CutUpdate {
		text = "This comes from Workmate, not from the user. Workmate was updated, so you were stopped between two steps. " +
			"Go on where you were. What has a result is done, so do not do it again."
	}
	if note := b.heard(); note != "" && !b.did {
		text += "\n\n" + note
	}
	if cut == wire.CutOpen {
		text += " A command, a change or a question may have been open. Nobody knows how far that got, so look at what is there first, and do not simply run it again."
	}
	if !b.said {
		text += AskedText + b.text
	}
	m := b.msg
	ev := wire.Event{Kind: wire.User, ID: NewID(), Text: text, By: by, Cut: cut, Account: m.Account, Model: m.Model, Effort: m.Effort, Auto: m.Auto, Own: m.Own}
	if !b.said {
		ev.Files = m.Files // the agent did not see those either
	}
	return ev
}
