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
	got  int64      // the step with which it began
	// turns are the messages with which it really began: its own first, and then those of the turns
	// that it finishes too. It is empty for what no message began, such as a note of Workmate or what
	// the agent does by itself, and 0 stands for that in a list.
	turns []int64
	own   bool     // a person asked it, and no other session or Workmate
	from  []string // the other sessions that began it, or what it finishes too; see BegunBy. Replaced, never changed
	said  bool     // the agent did something since
	did   bool     // the same, but not counting what it did before a cut
	last  *begun   // what was cut off before this one, to go back to if no agent gets this
	sure  bool     // each step of it was kept before it happened
	open  map[string]string
	note  string // what the agent has to hear after an update; it did once it does something
	halt  bool   // a person stopped it
	stop  string // of what the agent does by itself: the Stop for it that the app did not confirm yet
	ends  bool   // of that too: there was a Stop for it, also if the app confirmed it
	main  bool   // of that too: the agent itself did something, and not only a subagent that still ran
	was   int64  // of that too: session.itself before it
	// unsure: a person stopped it before it began, and its older app does not say whether it still did.
	unsure bool
	desk   bool   // it used the desktop
	told   []told // the answers to its questions; after an update only to those that stayed open

	// The rest is for a turn that ended on the usage limit of its account.
	prior   []*begun      // turns that ended on it while this one waited behind them, the oldest first
	limited bool          // that happened to this turn, so another account may have done a part of it
	atLimit bool          // it is why the turn was cut off last
	held    bool          // something may have been open before this, and no agent went on since it heard that; of a turn that ended: also in it
	at      *wire.AtLimit // the last limit that it ended on
	tells   bool          // it has nothing to go on with: the agent only has to hear the note
	idle    bool          // Workmate let it go on after a limit by itself, and the agent did nothing before that
	moves   bool          // the account that goes on does not know the conversation
	words   words         // the last text, if nothing came after it
	hide    []int64       // steps that only say that there was a limit

	joined []joined // messages that the model read while this went on, in that order. Replaced, never changed

	wrote  bool // a person wrote the message that it is about, and did not only press something
	showed bool // the list of what waits for the user stands in it
}

// joined is a message that the model read in the turn of another one.
type joined struct {
	msg   wire.Event
	fresh bool // the agent did nothing since, so after a cut it goes along once more
}

// holds reports whether this is the turn of a message: it began with it, or that joined it.
func (b *begun) holds(seq int64) bool {
	return b.seq == seq || slices.ContainsFunc(b.joined, func(j joined) bool { return j.msg.Seq == seq })
}

// worked gives the joined messages once the agent did something after them.
func worked(list []joined) []joined {
	if !slices.ContainsFunc(list, func(j joined) bool { return j.fresh }) {
		return list
	}
	list = slices.Clone(list)
	for i := range list {
		list[i].fresh = false
	}
	return list
}

// unheard gives the messages of a turn with which the agent did nothing yet.
func (b *begun) unheard() (list []wire.Event) {
	if !b.said {
		m := b.msg
		m.Text, m.Seq = b.text, b.seq
		list = append(list, m)
	}
	for _, j := range b.joined {
		if j.fresh {
			list = append(list, j.msg)
		}
	}
	return list
}

// words is a text of the agent, with said and did from before it.
type words struct {
	text      string
	seq       int64
	said, did bool
	joined    []joined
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
	s.hearsStruck(msg)
	if s.turns > 0 { // from an older app: which step belongs to which message is not known
		s.now.sure = false
		s.now.turns = append(s.now.turns, msg.Seq)
		s.now.from = s.beganBy(msg)
		s.mixes(msg, s.now.from, false)
		return
	}
	was, from := s.cut, s.beganBy(msg)
	s.mixes(msg, from, sure)
	s.now, s.cut, s.alone = &begun{msg: msg, text: msg.Text, seq: msg.Seq, own: fromPerson(msg), from: from, wrote: writes(msg), sure: sure, last: was, halt: halt, open: map[string]string{}}, nil, nil
	if s.now.turns = slices.Clone(s.onward[msg.Seq]); len(s.now.turns) == 0 {
		s.now.turns = []int64{0}
	}
	if s.now.turns[0] == 0 { // it begins here
		s.now.turns[0] = msg.Seq
	}
	s.wait = nil
	if was != nil && (was.limited || msg.Cut != "") {
		s.now.prior, s.now.hide = was.earlier(), was.hide
		if msg.Cut == "" { // it waited behind that one
			s.now.prior = append(s.now.prior, was)
		}
	}
	if msg.Cut == "" {
		s.now.held, s.taken = s.taken, false
	}
	if msg.Cut != "" && was != nil {
		s.now.held, s.now.at = was.held, was.at
		s.now.text, s.now.seq, s.now.own, s.now.said, s.now.limited = was.text, was.seq, was.own, was.said, was.limited
		s.now.joined, s.now.wrote, s.now.showed = was.joined, was.wrote, was.showed
		s.now.idle = msg.By == wire.Self && (msg.Cut == wire.CutLimit || was.idle && !was.did)
		if !was.did {
			s.now.tells = was.tells
			s.now.note = was.heard()
		}
	}
	if msg.Kind == wire.User {
		s.last = s.now
	}
}

// earlier gives the turns before this one that still have to be finished.
func (b *begun) earlier() (list []*begun) {
	for _, p := range b.prior {
		one := *p
		one.said = one.said || b.did  // it got that message with this turn
		if b.did && b.msg.Cut != "" { // and it went on after it heard the rest
			one.did, one.held = true, false
		}
		if b.did {
			one.joined = worked(one.joined)
		}
		list = append(list, &one)
	}
	return list
}

// unlooked reports whether something may have been open before this turn, or in one
// that it waited behind, and no agent went on since it heard that.
func (b *begun) unlooked() bool {
	return b.held && !b.did || slices.ContainsFunc(b.earlier(), func(p *begun) bool { return p.held })
}

// reached is the last limit that a turn ended on, or one that it waited behind.
func (b *begun) reached() *wire.AtLimit {
	at := b.at
	for _, p := range b.prior {
		at = cmp.Or(at, p.at)
	}
	return at
}

// follow keeps which tools are at work.
func (s *session) follow(ev wire.Event) {
	s.behind = s.behind || ev.Behind
	if ev.Tool == wire.Self {
		return
	}
	b := s.now
	if b == nil {
		if s.alone == nil && s.last != nil && ev.Kind != wire.Result {
			own := *s.last
			own.said, own.did, own.halt, own.desk, own.idle, own.note, own.told = true, false, false, false, false, "", nil
			own.turns, own.prior, own.words, own.open, own.held, own.joined = nil, nil, words{}, map[string]string{}, false, nil
			own.from, own.was = s.itselfFrom(), s.itself
			s.alone = &own
		}
		if b = s.alone; b == nil {
			return
		}
	}
	b.main = b.main || b == s.alone && ev.Parent == "" && ev.Kind != wire.Result
	if b == s.now && b.unsure && ev.Kind != wire.Result { // the agent got it after all
		b.unsure = false
		delete(s.never, b.msg.Seq)
	}
	switch ev.Kind {
	case wire.Tool:
		b.said, b.did, b.open[ev.ID], b.words = true, true, ev.Tool, words{}
		b.desk = b.desk || ev.Tool == wire.DeskUse
	case wire.Result:
		delete(b.open, ev.ID)
	default:
		if b.words.seq == 0 || ev.Text != b.words.text {
			b.words = words{ev.Text, ev.Seq, b.said, b.did, b.joined}
		}
		b.said, b.did = true, true
	}
	if ev.Kind != wire.Result && ev.Parent == "" { // a subagent did not read them
		b.joined = worked(b.joined)
	}
}

// end comes before the count of the turns goes down. Beside is that this is the end of a message that
// no agent got.
func (s *session) end(ev wire.Event, beside bool) {
	s.mixGone = s.mixGone || ev.Kind == wire.Stopped
	s.over = nil
	if ev.Kind == wire.Done && ev.Text != "" {
		s.over = s.overLimit(ev.Text)
	}
	if s.wait != nil && s.alone != nil && s.loose(s.alone) {
		s.cut.held = true
		w := *s.wait
		w.Why, w.Goes = wire.LimitOpen, 0
		w.Seq = s.waitSeq(ev, w)
		s.wait = &w
	}
	stopped := s.alone != nil && s.alone.stop != "" || s.sum.Halter != ""
	s.alone = nil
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
	if ev.Kind == wire.Stopped && ev.Cut == wire.CutUpdate && !stopped && s.park(ev.Detail, ev.Asks) {
		return
	}
	if ev.Kind == wire.Stopped {
		if ev.Cut != "" && s.now != nil && s.now.msg.Kind == wire.User && !s.now.halt {
			s.now.held = ev.Cut == wire.CutOpen || s.now.unlooked()
			s.cut, s.now.last = s.now, nil
		} else if ev.Cut == "" && s.now != nil && !s.now.sure && !s.now.did {
			s.putsBack()
		}
		s.now, s.behind = nil, false // with the agent went what it began
	} else if s.turns > 1 {
		s.now.sure, s.now.halt = false, false
	} else {
		if beside && ev.Text != "" && s.now != nil && !s.now.halt {
			s.putsBack()
		} else {
			s.leaves(ev)
		}
		s.now = nil
	}
}

// putsBack is for a message that was refused, for example because the rights changed. What was cut
// off before can still go on, once that is allowed again. If that waited for a limit it waits again,
// unless it is its own going on that was refused: then a person has to look.
func (s *session) putsBack() {
	b := s.now
	s.cut = b.last
	s.behindIt = s.cut != nil && s.cut.atLimit && b.msg.Cut == "" && !b.halt
}

// leaves is for a turn that ended well while one that ended on a limit before it was not
// finished: its message was on its way already then. The agent never heard that it still
// has to do that, so that one waits again.
func (s *session) leaves(ev wire.Event) {
	b := s.now
	if b == nil || ev.Text != "" || b.halt || s.turned != nil && s.turned.Halted {
		return
	}
	if n := len(b.prior); n > 0 && b.msg.Cut == "" {
		list := b.earlier()
		s.cut = list[n-1]
		s.cut.prior = list[:n-1]
		s.behindIt = true
	} else if s.later != nil && s.sum.Halter == "" {
		s.cut, s.later, s.behindIt = s.later, nil, true
	}
}

// tell is a turn that only gives the agent this note.
func (b *begun) tell(note string) *begun {
	own := *b
	own.said, own.did, own.tells, own.note = true, false, true, note
	own.told, own.prior, own.held, own.halt, own.idle = nil, nil, false, false, false
	own.turns, own.joined = nil, nil
	return &own
}

// goesOn gives the messages of the turns that a message goes on with, the one that was cut
// off first. For what no message began there is a 0.
func (b *begun) goesOn() []int64 {
	of := func(b *begun) []int64 {
		if len(b.turns) == 0 {
			return []int64{0}
		}
		return b.turns
	}
	list := slices.Clone(of(b))
	for _, p := range b.prior {
		for _, seq := range of(p) {
			if !slices.Contains(list, seq) {
				list = append(list, seq)
			}
		}
	}
	return list
}

func (s *session) stopped(b *begun) {
	if b == nil {
		return
	}
	if s.stops == nil {
		s.stops = map[int64]bool{}
	}
	for _, p := range append([]*begun{b}, b.prior...) {
		s.stops[p.seq] = !p.said
		for _, j := range p.joined {
			s.stops[j.msg.Seq] = j.fresh
		}
	}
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
	if b == nil && s.wait != nil && s.cut != nil { // the agent began by itself while this waited
		b = s.cut
		b.turns = append(slices.Clone(b.turns), 0)
		b.from = allFrom(b.from, s.itselfFrom())
	} else if b == nil && s.last != nil {
		own := *s.last
		own.turns, own.joined = nil, nil
		own.said, own.did, own.note, own.halt, own.held = true, true, "", false, false
		own.from = s.itselfFrom()
		b = &own
	} else if b != nil {
		b.held = b.unlooked()
	}
	if b == nil || b.halt || b.msg.Kind != wire.User {
		return false
	}
	if !b.did && b.note != "" { // it did not hear of the update before this one
		note = strings.TrimSpace(b.note + "\n\n" + note)
	}
	b.idle, b.prior = b.idle && !b.did, b.earlier()
	b.told = slices.DeleteFunc(slices.Clone(b.told), func(x told) bool { return !slices.Contains(asks, x.id) })
	b.note, b.did, b.last = note, false, nil
	s.cut, s.wait, s.now, s.behind, s.sum.Parked = b, nil, nil, false, true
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
	b.told = append(b.told, told{ask.ID, stepOf(ask, s.sum.Own), ev.OK, ev.Nobody})
}

// stepOf is what a question is about, in one line. An agent hears this; own says that it
// has an own model.
func stepOf(ask wire.Event, own bool) string {
	if !own {
		ask = ask.Unnamed()
	}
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

// loose reports whether something was open in a turn that must not simply happen again.
func (s *session) loose(b *begun) bool {
	// On the desktop a step can be cut off and still have an answer. Somebody has
	// to look first what is on that screen.
	if !b.sure || b.desk || len(s.asks) > 0 {
		return true
	}
	for _, tool := range b.open {
		if !wire.Reads(tool) {
			return true
		}
	}
	return false
}

// CutOff marks that the agent of a session is gone in the middle of its turn.
// That turn goes on by itself if nothing was open, but not twice in a row.
// It waits instead if its account is used up: full says how.
func (s *Store) CutOff(id, why string, full ...wire.AtLimit) ([]wire.Event, error) {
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
		if ses.behind || ses.loose(now) || now.reached() != nil && now.unlooked() {
			evs[0].Cut = wire.CutOpen
		} else if again := now.msg.Cut != "" && now.msg.Cut != wire.CutUpdate && now.msg.Cut != wire.CutLimit && now.msg.By == wire.Self; !again && !ses.sum.Archived {
			b := *now
			b.held = now.unlooked()
			evs = append(evs, b.onOrWaits(wire.CutOff, full))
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
			s.halting(CommandID(p))
		}
	}
}

// Halt keeps that a person stopped what a session does, if it does something
// that was not stopped yet. A pull request that waits for its checks counts too, and
// so does one that may begin to. A turn that the agent began by itself has no message to name, so
// that Stop has an ID of its own, until the app says that it has it. It is kept also at rest, because
// what still comes back would let the session go on.
func (s *Store) Halt(id, by string) ([]wire.Event, error) {
	return s.halt(id, by, func(ses *session) []string { return ses.stoppable(false) })
}

// HaltAll is that for an app that lets messages join. It also takes back what waits for the
// turn: with an older app each of those has a turn of its own, that nobody stopped.
func (s *Store) HaltAll(id, by string) ([]wire.Event, error) {
	return s.halt(id, by, func(ses *session) []string { return ses.stoppable(true) })
}

// HaltTurn is that for another session that leads this one. It takes back nothing that a person
// wrote: that waits for a turn of its own.
func (s *Store) HaltTurn(id, by string) ([]wire.Event, error) {
	return s.halt(id, by, func(*session) []string { return nil })
}

func (s *Store) halt(id, by string, names func(*session) []string) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	halt := wire.Event{Kind: wire.Halt, By: by, Names: names(ses)}
	for _, name := range ses.toldNow() {
		if !slices.Contains(halt.Names, name) {
			halt.Names = append(halt.Names, name)
		}
	}
	if ses.sum.Parked || ses.sum.Limit != nil { // no agent has to hear of it
		return ses.addLocked([]wire.Event{halt, {Kind: wire.Done}})
	}
	if ses.turns == 0 && ses.alone != nil && ses.alone.stop == "" && !slices.ContainsFunc(ses.pending, func(p wire.Event) bool { return ForAgent(p.Kind) }) {
		halt.ID = NewID()
	}
	if ses.wait != nil || slices.ContainsFunc(ses.lands, landed.open) {
		return ses.addLocked([]wire.Event{halt})
	} else if ses.turns > 0 {
		if (ses.now == nil || ses.now.halt) && len(halt.Names) == 0 {
			return nil, nil
		}
	} else if !ses.hasMessage() && halt.ID == "" && ses.sum.Halter != "" {
		return nil, nil
	}
	return ses.addLocked([]wire.Event{halt})
}

// HaltOwn keeps a Stop for what a stopped session does without a message: a turn that its agent began by
// itself, once for each, and what Workmate told it. That was told before the Stop held again, because
// somebody took their message back. If a message waits that was not stopped, the session goes on with
// that, so then there is none.
func (s *Store) HaltOwn(id string) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	halt := wire.Event{Kind: wire.Halt, By: ses.sum.Halter, Names: ses.toldNow()}
	if halt.By == "" || slices.ContainsFunc(ses.pending, func(p wire.Event) bool {
		return ForAgent(p.Kind) && !ses.halts[CommandID(p)] && !slices.Contains(halt.Names, CommandID(p))
	}) {
		return nil, nil
	}
	if ses.turns == 0 && ses.alone != nil && ses.alone.main && !ses.alone.ends {
		halt.ID = NewID()
	}
	told := ses.turns > 0 && ses.now != nil && !ses.now.halt && ses.now.msg.Kind == wire.User && !wakes(ses.now.msg)
	if halt.Alone = len(halt.Names) == 0 && !told; halt.Alone && halt.ID == "" {
		return nil, nil
	}
	return ses.addLocked([]wire.Event{halt})
}

// hasMessage reports whether something waits for the agent that nobody stopped.
func (s *session) hasMessage() bool {
	return slices.ContainsFunc(s.pending, func(p wire.Event) bool { return ForAgent(p.Kind) && !s.halts[CommandID(p)] })
}

// HaltsOwn gives the ID of a Stop for a turn that the agent began by itself, as long as that goes on
// and the app did not say that it has it.
func (s *Store) HaltsOwn(id string) string {
	ses, err := s.get(id)
	if err != nil {
		return ""
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.alone == nil {
		return ""
	}
	return ses.alone.stop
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

// Settle is for a computer that links. It ends the messages that a person stopped and that
// it does not have. If it knows the session, it may still have those that it told of. The
// others are with the server again, so a later stop ends them here.
func (s *Store) Settle(id string, known bool) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	for _, p := range ses.pending {
		if name := CommandID(p); !(known && ses.there[name]) {
			delete(ses.gave, name)
			delete(ses.there, name)
			ses.lets(name)
		}
	}
	ses.sum.Unread = ses.unread()
	return ses.settle(func(name string) bool { return !ses.there[name] })
}

// settle ends the messages that a person stopped before their turn, by this rule. The
// caller holds the lock.
func (s *session) settle(rule func(name string) bool) ([]wire.Event, error) {
	var evs []wire.Event
	for _, p := range s.pending {
		if name := CommandID(p); !s.halts[name] || !rule(name) {
			continue
		} else if p.Kind == wire.User && (s.turns > 0 || s.sum.Parked) { // an end would be that of the turn
			evs = append(evs, wire.Event{Kind: wire.TakeBack, ID: name, OK: true, Why: wire.OrderStopped})
		} else {
			evs = append(evs, wire.Event{Kind: wire.Got, ID: name}, wire.Event{Kind: wire.Done})
		}
	}
	if evs == nil {
		return nil, nil
	}
	return s.addLocked(evs)
}

// Leaves reports whether a message may go to the computer now, and keeps that it does, so
// that the agent can get it. One that a person stopped, or
// takes back, never goes.
func (s *Store) Leaves(id, name string) bool {
	ses, err := s.get(id)
	if err != nil {
		return false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if _, takes := ses.taking[name]; takes || ses.halts[name] || !slices.ContainsFunc(ses.pending, func(p wire.Event) bool { return CommandID(p) == name }) {
		return false
	}
	if _, is := ses.gave[name]; !is { // else it went before, and the app tells of it only once
		ses.gives(name, true)
	}
	return true
}

func (s *session) gives(name string, now bool) {
	if s.gave == nil {
		s.gave = map[string]bool{}
	}
	s.gave[name] = now
}

// SettleHere ends the messages that a person stopped before they went to the computer.
func (s *Store) SettleHere(id string) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.settle(func(name string) bool {
		return ses.here(name)
	})
}

// SettleBare is for an app from before it named what it does not have. That answers a stop
// with only an end if it has no work for the session, so what a person stopped there is not
// with it any more. A message that it did not tell of yet can still be on its way to it.
func (s *Store) SettleBare(id string) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if !ses.bare {
		return nil, nil
	}
	ses.bare = false
	return ses.settle(func(name string) bool { return !ses.gave[name] })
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
	if ses.cut.atLimit { // it waited for that, until somebody put it away
		return ses.addLocked([]wire.Event{ses.cut.goOn(by, wire.CutLimit)})
	}
	// Whether something was open is on the page; the agent looks in any case.
	return ses.addLocked([]wire.Event{ses.cut.goOn(by, wire.CutOpen)})
}

// ---- A turn that ended on the usage limit of its account ----

// overLimit gives the turn that ends now as it goes on later, if its error is that of a
// limit. The agent can have said that error as a text too: that is nothing that it did.
func (s *session) overLimit(problem string) *begun {
	b := s.now
	if b == nil {
		b = s.alone
	}
	if b == nil || b.msg.Kind != wire.User || b.halt || s.sum.Halter != "" || s.sum.Parked || s.turned != nil && s.turned.Halted {
		return nil
	}
	over := *b
	if w := over.words; w.seq > 0 && sameError(w.text, problem) {
		over.said, over.did, over.joined = w.said, w.did, w.joined
		over.hide = append(slices.Clone(over.hide), w.seq)
	}
	over.held = s.loose(b) || over.unlooked()
	return &over
}

// sameError reports whether a text says no more than an error does.
func sameError(text, problem string) bool {
	text, problem = strings.Join(strings.Fields(text), " "), strings.Join(strings.Fields(problem), " ")
	return text == problem || len(text) >= 10 && strings.Contains(problem, text)
}

// SameError is that, for whoever reads the steps.
func SameError(text, problem string) bool { return sameError(text, problem) }

// limit takes a step about a limit: of the turn that ended just before it, or news about
// the one that waits.
func (s *session) limit(ev wire.Event) {
	if ev.Limited == nil {
		return
	}
	x, over := *ev.Limited, s.over
	s.over = nil
	s.hits = append(slices.DeleteFunc(slices.Clone(s.hits), func(y wire.AtLimit) bool {
		return y.Account == x.Account && (y.At == x.At || y.Name == x.Name && y.Only == x.Only && (!x.Only || y.Model == x.Model))
	}), x)
	if x.Held {
		s.holds(ev, x)
		return
	}
	x.Seq = ev.Seq
	switch {
	case over != nil && s.ended == ev.Seq-1:
		if s.wait != nil { // the agent began to work by itself meanwhile; what waits stays the same
			s.cut.held = s.cut.held || over.held
			s.cut.turns = append(slices.Clone(s.cut.turns), 0)
			s.cut.from = allFrom(s.cut.from, over.from)
		} else {
			over.limited, over.atLimit, over.last, over.at = true, true, nil, &x
			s.cut = over
		}
		s.wait = nil
		if s.sum.State == wire.Failed && !s.sum.Archived { // else a message waits behind it, or a person has no more need of it
			s.wait = &x
		}
	case s.wait != nil:
		x.Seq = s.waitSeq(ev, x)
		s.wait = &x
		if s.cut != nil {
			s.cut.at = &x
		}
	}
}

// waitSeq is the number of the wait after news about it. That stays the same, unless the
// wait would end by itself until now and needs a person from this step on: who heard of it
// has to hear that too.
func (s *session) waitSeq(ev wire.Event, x wire.AtLimit) int64 {
	if s.wait.ByItself() && !x.ByItself() {
		return ev.Seq
	}
	return s.wait.Seq
}

// holds takes that Workmate did not let a turn go on, because its account is used up: one
// that was parked, one that was cut off just before, or with a note only that.
func (s *session) holds(ev wire.Event, x wire.AtLimit) {
	b := s.cut
	switch {
	case s.wait != nil: // news
		x.Seq = s.waitSeq(ev, x)
		s.wait, b.at = &x, &x
		return
	case ev.Detail != "":
		if s.last == nil {
			return
		}
		b = s.last.tell(ev.Detail)
		b.from = s.itselfFrom()
	case b == nil || !s.sum.Parked && s.ended != ev.Seq-1:
		return
	}
	x.Seq = ev.Seq
	b.limited, b.atLimit, b.last, b.at = true, true, nil, &x
	if ev.Detail != "" && (s.turns > 0 || s.cut != nil) {
		s.later = b
		return
	}
	s.cut, s.sum.Parked, s.sum.Archived, s.sum.Halter, s.lifted = b, false, false, "", lifted{}
	if s.atWork() { // a message waits behind it
		s.sum.State = wire.Running
		return
	}
	s.wait = &x
	if s.sum.State != wire.Failed {
		s.sum.State, s.sum.Ended = wire.Failed, ev.Seq
	}
}

// onOrWaits lets a turn go on by Workmate itself, or gives the step with which it waits:
// because its account is used up, or because something was open when it ended on a limit
// before, and no agent looked at that since.
func (b *begun) onOrWaits(cut string, full []wire.AtLimit) wire.Event {
	var x wire.AtLimit
	if at := b.reached(); len(full) > 0 {
		x = full[0]
	} else if b.held && at != nil {
		x = *at
	} else {
		return b.goOn(wire.Self, cut)
	}
	if b.held {
		x.Why, x.Goes = wire.LimitOpen, 0
	}
	x.Held, x.Seq = true, 0
	return wire.Event{Kind: wire.Limited, Limited: &x}
}

// Going returns the message of the turn that Workmate itself lets go on, if it does that
// now: of one that is parked, or that is cut off now, or else of the last one.
func (s *Store) Going(id string) wire.Event {
	ses, err := s.get(id)
	if err != nil {
		return wire.Event{}
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	for _, b := range []*begun{ses.now, ses.last} {
		if ses.sum.Parked {
			b = ses.cut
		}
		if b != nil {
			return b.msg
		}
	}
	return wire.Event{}
}

// EndAtLimit stores the end of a turn on a usage limit, and in the same write what
// becomes of that turn. An end that was stored before is not stored again.
func (s *Store) EndAtLimit(id string, end wire.Event, x wire.AtLimit) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if end.Src != "" && end.N <= ses.seen[end.Src] {
		return nil, nil
	}
	if b := ses.overLimit(end.Text); b != nil && b.held {
		x.Why = wire.LimitOpen
	} else if b != nil && b.idle && !b.did {
		x.Why = wire.LimitAgain
	}
	if w := ses.wait; w != nil && !w.MayGo() {
		x.Why = w.Why
	}
	if x.Why != "" {
		x.Goes = 0
	}
	return ses.addLocked([]wire.Event{end, {Kind: wire.Limited, At: end.At, Limited: &x}})
}

// LimitNews stores what changed about a wait, if that is still the same one. A wait that
// begins to need a person gets a new Seq with it.
func (s *Store) LimitNews(id string, x wire.AtLimit) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.sum.Limit == nil || ses.wait.Seq != x.Seq {
		return nil, nil
	}
	x.Seq = 0 // the steps say that
	return ses.addLocked([]wire.Event{{Kind: wire.Limited, Limited: &x}})
}

// GoOnLimited lets a turn go on that waits for a limit, once, with this account. Wait is
// the Seq of that wait. Workmate itself only does it if no person has to look first.
func (s *Store) GoOnLimited(id string, wait int64, by, account string, auto bool) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	x := ses.sum.Limit
	if x == nil || x.Seq != wait || ses.cut == nil || by == wire.Self && !x.MayGo() {
		return nil, ErrNotCut
	}
	b := *ses.cut
	b.moves = ses.agentOf != "" && ses.agentOf != account
	ev := b.goOn(by, wire.CutLimit)
	ev.Account, ev.Auto = account, auto
	return ses.addLocked([]wire.Event{ev})
}

// Turn returns the message of the turn that goes on, also of one that the agent began
// by itself: then it is the message before that. Without a turn it returns nothing.
func (s *Store) Turn(id string) wire.Event {
	ses, err := s.get(id)
	if err != nil {
		return wire.Event{}
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	switch {
	case ses.now != nil:
		return ses.now.msg
	case ses.alone != nil:
		return ses.alone.msg
	}
	return wire.Event{}
}

// EndedWell returns the message of the turn that ended well with this step, if an agent
// did something in it.
func (s *Store) EndedWell(id string, end wire.Event) (msg wire.Event, is bool) {
	ses, err := s.get(id)
	if err != nil {
		return msg, false
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return ses.well.msg, ses.well.at == end.Seq && end.Seq > 0
}

// Used is what the steps of a session say of the accounts that it had.
type Used struct {
	Computer string
	Limits   []wire.AtLimit      // on which its turns ended
	Fine     map[[2]string]int64 // by account and model: when a turn last ended well
}

// Used returns that for each session that ever ended on a limit, or since then ended well.
func (s *Store) Used() (list []Used) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ses := range s.all {
		ses.mu.Lock()
		if len(ses.hits)+len(ses.fine) > 0 {
			list = append(list, Used{ses.sum.Computer, slices.Clone(ses.hits), maps.Clone(ses.fine)})
		}
		ses.mu.Unlock()
	}
	return list
}

// CutFrom says what a message leaves out that goes on with a turn, of what was said
// before it: all from this place on, and these steps. What comes along with the message
// itself does not have to be told twice.
func (s *Store) CutFrom(id string, ev wire.Event) (before int64, skip []int64) {
	ses, err := s.get(id)
	if err != nil {
		return ev.Seq, nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	b := ses.cut
	if ev.Cut == "" || b == nil {
		return ev.Seq, nil
	} else if !b.limited {
		return b.seq, nil
	}
	return ev.Seq, b.with() // another account can have done a part of this turn, so that has to be in it
}

// CutWith gives those steps alone, for who tells all else of what came before the message.
func (s *Store) CutWith(id string, ev wire.Event) []int64 {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ev.Cut == "" || ses.cut == nil {
		return nil
	}
	return ses.cut.with()
}

// with gives the messages that are in the text with which this turn goes on, as goOn makes it,
// and what only says that there was a limit.
func (b *begun) with() []int64 {
	skip := slices.Clone(b.hide)
	for _, p := range append(b.earlier(), b) {
		for _, m := range p.unheard() {
			skip = append(skip, m.Seq)
		}
	}
	return skip
}

// GoOnParked lets a turn go on that was stopped for an update, once. With a
// question that is still open it waits for the answer. If its account is used up, it waits
// for that: full says how.
func (s *Store) GoOnParked(id string, full ...wire.AtLimit) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if !ses.sum.Parked || ses.cut == nil || len(ses.asks) > 0 {
		return nil, nil
	}
	return ses.addLocked([]wire.Event{ses.cut.onOrWaits(wire.CutUpdate, full)})
}

// AfterUpdate tells the agent of a session without a turn what was ended for an
// update. A turn that goes on heard it already. If its account is used up, that waits:
// full says how. A session that was stopped does not hear it, because it would go on with that.
func (s *Store) AfterUpdate(id, note string, full ...wire.AtLimit) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.last == nil || ses.sum.Archived || ses.sum.Parked || ses.sum.Halter != "" {
		return nil, nil
	}
	if len(full) > 0 {
		x := full[0]
		x.Held, x.Seq = true, 0
		return ses.addLocked([]wire.Event{{Kind: wire.Limited, Detail: note, Limited: &x}})
	}
	return ses.addLocked([]wire.Event{ses.last.tell(note).goOn(wire.Self, wire.CutUpdate)})
}

// AskedText comes before the message of a turn that was cut off before it did anything.
const AskedText = "\n\nYou had just got this message:\n\n"

func (b *begun) goOn(by, cut string) wire.Event {
	text := "This comes from Workmate, not from the user. Your turn was cut off, because the agent or the computer stopped. " +
		"Go on where you were. What was finished is done, so do not do it again. What ran in the background has ended."
	if cut == wire.CutUpdate {
		text = "This comes from Workmate, not from the user. Workmate was updated, so you were stopped. " +
			"Go on where you were. What has a result is done, so do not do it again."
	}
	if cut == wire.CutLimit {
		text = "This comes from Workmate, not from the user. Your turn was cut off, because your account reached its usage limit. " +
			"Go on where you were. What has a result is done, so do not do it again. What ran in the background may have ended, so look at that first."
		if b.moves {
			text += " You go on with another account now. You get what was said and which tools were used, but not what those gave, so look at the files first."
		}
	}
	if b.tells && !b.did {
		text = "This comes from Workmate, not from the user."
		if b.moves {
			text += " You go on with another account now, and get what was said before."
		}
	}
	if len(b.prior) > 0 {
		text += " Before the last message another turn was cut off by a limit too. Finish that as well."
	}
	for _, p := range append(b.earlier(), b) {
		if note := p.heard(); note != "" && !p.did {
			text += "\n\n" + note
		}
	}
	if cut == wire.CutOpen || b.held && b.reached() != nil {
		text += " A command, a change or a question may have been open. Nobody knows how far that got, so look at what is there first, and do not simply run it again."
	}
	files := []wire.File{}
	for _, p := range append(b.earlier(), b) {
		for _, m := range p.unheard() {
			text += AskedText + m.Text
			for _, f := range m.Files { // the agent did not see those either
				if !slices.ContainsFunc(files, func(x wire.File) bool { return x.ID == f.ID }) { // a turn that went on before has them already
					files = append(files, f)
				}
			}
		}
	}
	m := b.msg
	ev := wire.Event{Kind: wire.User, ID: NewID(), Text: text, By: by, Cut: cut, Account: m.Account, Model: m.Model, Effort: m.Effort, Auto: m.Auto, Own: m.Own}
	if len(files) > 0 {
		ev.Files = files
	}
	return ev
}
