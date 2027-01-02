package store

import (
	"errors"
	"log"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// A person can take a waiting message back, or let the model read it at once. The first press
// counts, and this decides which one that is. What the app has, the app decides about: it gets
// an order, that stays here until it answered. All of it follows from the steps.

// pressed is what a person pressed for a waiting message that the app has.
type pressed struct {
	order, by string
	done      bool // of a Send now: the app did it, and now the model has to read the message
}

// presses is what a session keeps of that, and of what it needs for it.
type presses struct {
	taking  map[string]pressed // of pending, those that a person takes back
	sends   map[string]pressed // of pending, those of which a person pressed Send now
	removed map[int64]bool     // by place: messages that a person took back; see wire.Past
	fell    bool               // the last end of a turn was no good one
	stayed  bool               // nothing is left to do but a question that is still open

	never  map[int64]bool  // by place: messages that were stopped before a model got them; see Never
	whose  []addressed     // who the row was of before each of the last messages; see turnsTo
	ofSubs map[string]bool // of once, whether that question can outlive its turn

	heardYet map[string][2]int64 // by its question, an answer from a phone that the agent may not have heard yet: the place of that, and of the question
	void     map[int64]int64     // of those that it never heard; see Withdrawn
	signs    []sign              // each message, each answer of a person to a question, and each wire.Counted; see counts

	uncounted map[string]bool // of a coordinator, by ID: messages that counted for its leads, and that a person took back
	unlifted  map[string]bool // the same of answers that lifted the lock of a lead, and whose choice waits again
	gaveOut   int64           // of a lead: the step with which it gave out work itself while it waited for a message
}

// addressed is a message, and what the row said before it that a message changes.
type addressed struct {
	msg          wire.Event
	aside, wrote bool
	asker        string
	asked        int64
	account      string
	model        string
	effort       string
	auto, own    bool
	context      *wire.Context

	looked, anew, whole int64
}

// sign is a step that says whether a person is there: a message, or their answer to a question. Of is the ID
// of a message to the coordinator that counts here too, and with lifted it lifted the lock. Wakes is of one
// that ends the wait after that: whoever leads it or a person wrote it here, or a person answered a question.
type sign struct {
	seq    int64
	person bool
	of     string
	lifted bool
	wakes  bool
}

// counts takes such a step for the number of messages in a row that did not come from a person.
func (s *session) counts(seq int64, person, wakes bool) {
	s.signs = append(s.signs, sign{seq: seq, person: person, wakes: wakes})
	s.inARow()
}

// counted takes that a message to the coordinator counts here too, or no more; or that this lead gave out
// work.
func (s *session) counted(ev wire.Event) {
	switch {
	case ev.ID == "":
		s.gaveOut = ev.Seq
	case ev.OK:
		s.signs = append(s.signs, sign{seq: ev.Seq, person: true, of: ev.ID, lifted: ev.Lifted})
	default:
		s.signs = slices.DeleteFunc(s.signs, func(x sign) bool { return x.of == ev.ID })
	}
	s.inARow()
}

// lock is the mark of the lock that holds now, or would: the place of the last sign of a person. So each
// lock has its own, and one that holds again because an answer was taken back has the one of before.
func (s *session) lock() string {
	for _, x := range slices.Backward(s.signs) {
		if x.person {
			return strconv.FormatInt(x.seq, 10)
		}
	}
	return "0"
}

// Lock gives a session with the mark of its lock, both of the same moment.
func (s *Store) Lock(id string) (x wire.Session, mark string, err error) {
	ses, err := s.get(id)
	if err != nil {
		return x, "", err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return s.row(ses), ses.lock(), nil
}

// SayAnswer stores an answer to a choice, unless the session has it already. With the mark of a lock the
// message says what became of that. It is lifted if this answer closes the choice, and the thread of the
// choice has that mark and may says so of how it is at that moment. Then the step for it goes into that
// thread. Both sessions are held meanwhile, so nothing comes in between; only here, the thread first.
func (s *Store) SayAnswer(id string, ev wire.Event, may func(wire.Session) bool) (evs, lifted []wire.Event, err error) {
	a := *ev.Answers
	a.Lock, ev.Answers = "", &a
	if a.Lets == "" {
		evs, err = s.Say(id, ev)
		return evs, nil, err
	}
	a.Lock = wire.LockLeft
	thread := s.Choice(id, a.ID).Session
	lead, err := s.get(thread)
	if err != nil || thread == id { // about none, or one that is deleted
		evs, err = s.Say(id, ev)
		return evs, nil, err
	}
	ses, err := s.get(id)
	if err != nil {
		return nil, nil, err
	}
	lead.mu.Lock()
	defer lead.mu.Unlock()
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if ses.isOpen(a.ID) == nil && !lead.gone && lead.lock() == a.Lets && may(s.row(lead)) {
		a.Lock = wire.LockLifted
	}
	if evs, err = ses.press(ev, nil); err != nil || evs == nil || a.Lock != wire.LockLifted {
		return evs, nil, err
	}
	if lifted, err = lead.addLocked([]wire.Event{{Kind: wire.Counted, ID: ev.ID, OK: true, Lifted: true}}); err != nil {
		log.Printf("storage: %v", err) // the answer is there, and the next start tries this again
	}
	return evs, lifted, nil
}

// Lift writes the step of an answer that lifted the lock of a lead, if it is not there: the server stopped
// before it was. It looks at the lead in the same way.
func (s *Store) Lift(c Choice, may func(wire.Session) bool) ([]wire.Event, error) {
	ses, err := s.get(c.Session)
	if err != nil || c.Lifter == "" {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if slices.ContainsFunc(ses.signs, func(x sign) bool { return x.of == c.Lifter }) || ses.lock() != c.Mark || !may(s.row(ses)) {
		return nil, nil
	}
	return ses.addLocked([]wire.Event{{Kind: wire.Counted, ID: c.Lifter, OK: true, Lifted: true}})
}

// GivesOut writes that a session gives out work itself, if it waited for a message. So it hears again.
func (s *Store) GivesOut(id string) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if !ses.sum.Awaits {
		return nil, nil
	}
	return ses.addLocked([]wire.Event{{Kind: wire.Counted}})
}

// Count writes in a lead that this message to its coordinator counts there too, once, if may says so of how
// the lead is at that moment.
func (s *Store) Count(id, message string, may func(wire.Session) bool) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	if slices.ContainsFunc(ses.signs, func(x sign) bool { return x.of == message }) || !may(s.row(ses)) {
		return nil, nil
	}
	return ses.addLocked([]wire.Event{{Kind: wire.Counted, ID: message, OK: true}})
}

// Uncount writes in a lead that these messages to its coordinator count no more, as far as they did.
func (s *Store) Uncount(id string, messages map[string]bool) ([]wire.Event, error) {
	return s.uncount(id, func(x sign) bool { return messages[x.of] })
}

// Unlift does so for the answers that lifted its lock. So that holds again, with the mark of before.
func (s *Store) Unlift(id string, messages map[string]bool) ([]wire.Event, error) {
	return s.uncount(id, func(x sign) bool { return x.lifted && messages[x.of] })
}

func (s *Store) uncount(id string, gone func(sign) bool) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	var evs []wire.Event
	for _, x := range ses.signs {
		if x.of != "" && gone(x) {
			evs = append(evs, wire.Event{Kind: wire.Counted, ID: x.of})
		}
	}
	return ses.addLocked(evs)
}

// Uncounted gives the messages to a coordinator, by their ID, that counted for its leads until a person took
// them back.
func (s *Store) Uncounted(id string) map[string]bool {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return maps.Clone(ses.uncounted)
}

// Unlifted gives the answers, by their ID, that lifted the lock of a lead until no model got them: a person
// took them back, or stopped them. Their choice waits again.
func (s *Store) Unlifted(id string) map[string]bool {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return maps.Clone(ses.unlifted)
}

// uncounts is for a step that counts for nothing any more: a message that no model gets, or an
// answer that no agent heard.
func (s *session) uncounts(seq int64) {
	s.signs = slices.DeleteFunc(s.signs, func(x sign) bool { return x.seq == seq })
	s.inARow()
	s.unlifts(seq)
}

func (s *session) inARow() {
	s.sum.Alone, s.sum.Awaits = 0, false
	for _, x := range slices.Backward(s.signs) {
		if x.person {
			break
		}
		s.sum.Alone++
	}
	for _, x := range slices.Backward(s.signs) {
		if x.wakes || x.seq < s.gaveOut {
			return
		} else if x.lifted {
			s.sum.Awaits = true
			return
		}
	}
}

// turnsTo takes from a message whose work this is now, and which model does it.
func (s *session) turnsTo(ev wire.Event) {
	x, was := &s.sum, s.sum
	defer func() {
		if x.Asker != was.Asker || was.Aside && !x.Aside || was.Own && !x.Own {
			s.whole = ev.Seq
		}
	}()
	if ev.Pressed == wire.PressedTool { // the same work, by who did it
		s.asked = ev.Seq
		return
	}
	if ev.Cut == "" {
		// A reply is a part of the work that goes on here, and gives a session that a
		// person had taken over back to who led it.
		x.Aside = ev.From == "" && !ev.Reply() && x.Role != "" && x.Parent != ""
		x.Wrote = !ev.Reply() && (ev.From == "" || x.Wrote && !s.givesWork(ev))
	}
	if !x.Aside { // else the end of the work before it still has to be told
		if s.asked = ev.Seq; ev.Cut == "" {
			s.texts = nil
		}
	}
	if (ev.Cut == "" || ev.Cut == wire.CutLimit) && ev.Account != x.Account {
		x.Context = nil // the other one starts anew
	}
	switch {
	case ev.Cut == wire.CutLimit: // it can go on with another account, that stays from now on
		x.Account, x.Auto = ev.Account, ev.Auto
		return
	case ev.Cut != "":
		return
	}
	x.Account, x.Model, x.Effort, x.Auto, x.Own = ev.Account, ev.Model, ev.Effort, ev.Auto, ev.Own
	if ev.Reply() {
		// Only who is between this session and that coordinator hears of it. The coordinator
		// can have given this work itself, and else it is who started the session.
		if x.Asker != ev.Via {
			x.Asker = x.Parent
		}
	} else {
		x.Asker = ev.From
	}
	if x.Role != "" && (ev.From == "" || ev.ByWorkmate()) { // who leads answers to who started it, not to who else writes in it
		x.Asker = x.Parent
	}
}

// keepsWhose comes before turnsTo. It only goes back to the oldest message that still waits,
// because one that does not is never taken back.
func (s *session) keepsWhose(ev wire.Event) {
	waits := func(a addressed) bool { _, is := s.waitsFor(CommandID(a.msg)); return is }
	if s.whose = s.whose[max(slices.IndexFunc(s.whose, waits), 0):]; len(s.whose) > 0 && !waits(s.whose[0]) {
		s.whose = nil
	}
	x := s.sum
	s.whose = append(slices.Clone(s.whose), addressed{ev, x.Aside, x.Wrote, x.Asker, s.asked, x.Account, x.Model, x.Effort, x.Auto, x.Own, x.Context, s.looked, s.anew, s.whole})
}

// asIfNever puts the row back as it was before a message that no model gets, with what the
// messages after it changed.
func (s *session) asIfNever(seq int64) {
	i := slices.IndexFunc(s.whose, func(a addressed) bool { return a.msg.Seq == seq })
	if i < 0 {
		return
	}
	s.unlooks(seq)
	s.uncounts(seq)
	a, x, after, measured := s.whose[i], &s.sum, s.whose[i+1:], s.sum.Context
	s.whose = slices.Clone(s.whose[:i])
	x.Aside, x.Wrote, x.Asker, s.asked, s.whole = a.aside, a.wrote, a.asker, a.asked, a.whole
	x.Account, x.Model, x.Effort, x.Auto, x.Own, x.Context = a.account, a.model, a.effort, a.auto, a.own, a.context
	for _, b := range after {
		s.keepsWhose(b.msg)
		last := &s.whose[len(s.whose)-1]
		last.looked, last.anew = b.looked, b.anew
		s.turnsTo(b.msg)
	}
	if measured != nil { // that is newer
		x.Context = measured
	}
}

// unlooks is for a message that no agent got: what a person missed before it waits again, as if they
// had not written it. What they did since then still counts.
func (s *session) unlooks(seq int64) {
	i := slices.IndexFunc(s.whose, func(a addressed) bool { return a.msg.Seq == seq })
	if i < 0 {
		return
	}
	s.whose = slices.Clone(s.whose)
	a := s.whose[i]
	back := func(looked, anew *int64) {
		if *looked == seq {
			*looked = a.looked
		}
		if *anew == seq {
			*anew = a.anew
		}
	}
	for j := range s.whose[i+1:] {
		b := &s.whose[i+1+j]
		back(&b.looked, &b.anew)
	}
	back(&s.looked, &s.anew)
}

// outlives reports whether a question can stay open after the end of its turn: only one of a
// subagent, that goes on. What is asked about another computer ends with the turn.
func outlives(ask wire.Event) bool { return ask.Parent != "" && ask.Computer == "" }

func (s *session) neverGot(seq int64) {
	if s.never == nil {
		s.never = map[int64]bool{}
	}
	s.never[seq] = true
	s.unhears(seq)
}

// Never gives the messages, by their place, that were stopped before a model got them. No later
// model gets their words either.
func (s *Store) Never(id string) map[int64]bool {
	out := map[int64]bool{}
	ses, err := s.get(id)
	if err != nil {
		return out
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	maps.Copy(out, ses.never)
	for _, p := range ses.pending {
		if ses.halts[CommandID(p)] {
			out[p.Seq] = true
		}
	}
	return out
}

// Why a press does nothing.
var (
	ErrTooLate = errors.New("the agent has read this already, or somebody took it back")
	ErrTaking  = errors.New("somebody is taking this back already")
	ErrSending = errors.New("somebody pressed Send now for this already")
	ErrNotNow  = errors.New("this cannot be read at once, so it waits for the end of the turn")
	ErrFixed   = errors.New("the agent has this already and cannot give it back; it reads it after the step that runs")
)

// past is what is left of a step that says nothing any more.
func past(ev wire.Event) wire.Event { return wire.Event{Seq: ev.Seq, At: ev.At, Kind: wire.Past} }

// forOlder gives what a server from before Read has to see after a step with which a message was
// dealt with: that a turn began with it, or none did, and an end of that. In a turn that goes on
// it counts one more and one less then. In a session that is parked it would end that turn, so
// there an older server does send the message again.
func (s *session) forOlder(ev wire.Event, dealt map[string]bool) []wire.Event {
	switch {
	case ev.Kind == wire.Got:
		dealt[ev.ID] = true // and that says it all
		return nil
	case ev.Kind != wire.Read && !(ev.Kind == wire.TakeBack && ev.OK), ev.Why == wire.OrderStopped && !s.halts[ev.ID]:
		return nil
	}
	if _, is := s.waitsFor(ev.ID); !is || dealt[ev.ID] || s.sum.Parked {
		return nil
	}
	dealt[ev.ID] = true
	return []wire.Event{{At: ev.At, Kind: wire.Got, ID: ev.ID, OK: ev.Kind == wire.Read, Past: true}, {At: ev.At, Kind: wire.Done, Past: true}}
}

// here reports whether a message never went to the computer, or is with the server again.
func (s *session) here(name string) bool {
	_, gave := s.gave[name]
	return !gave && !s.there[name]
}

// drops forgets a message that does not wait any more.
func (s *session) drops(name string) {
	delete(s.there, name)
	delete(s.had, name)
	delete(s.gave, name)
	delete(s.reach, name)
	delete(s.taking, name)
	delete(s.sends, name)
	s.pending = slices.DeleteFunc(s.pending, func(p wire.Event) bool { return CommandID(p) == name })
}

// halting takes that a person stopped a message before the model got it. That goes before a
// Send now.
func (s *session) halting(name string) {
	if s.halts == nil {
		s.halts = map[string]bool{}
	}
	s.halts[name] = true
	delete(s.sends, name)
}

// stoppable names the messages of a person that wait for the turn that is stopped now: all of
// them, or only what the server holds back because the session is parked. If there is no turn,
// stop is about what waits.
func (s *session) stoppable(all bool) (names []string) {
	if s.turns == 0 && !s.sum.Parked {
		return nil
	}
	for _, p := range s.pending {
		if name := CommandID(p); fromPerson(p) && !s.halts[name] && (all || s.sum.Parked && s.here(name)) {
			names = append(names, name)
		}
	}
	return names
}

func (s *session) takesBack(ev wire.Event) {
	msg, is := s.waitsFor(ev.ID)
	switch {
	case !is:
	case ev.OK:
		s.isBack(msg, ev)
	case ev.Why == "":
		if s.taking == nil {
			s.taking = map[string]pressed{}
		}
		s.taking[ev.ID] = pressed{order: ev.Order, by: ev.By}
	case s.taking[ev.ID].order == ev.Order:
		delete(s.taking, ev.ID)
	}
}

// isBack takes that the model never gets a message. If a person took it back it is gone, and
// after a Stop it can be sent again. That is only so if somebody stopped it: an app cannot
// take away what nobody did.
func (s *session) isBack(msg, ev wire.Event) {
	name, sent := ev.ID, false
	if ev.Why != wire.OrderStopped {
		if s.removed == nil {
			s.removed = map[int64]bool{}
		}
		s.removed[msg.Seq] = true
		if msg.Counts {
			if s.uncounted == nil {
				s.uncounted = map[string]bool{}
			}
			s.uncounted[msg.ID] = true
		}
		s.asIfNever(msg.Seq)
		s.reopens(msg.Seq, ev.Seq)
	} else if !s.halts[name] {
		return
	} else {
		sent = s.reach[name].given && ev.Src == "" // else the app says that no agent read it
		if s.stops == nil {
			s.stops = map[int64]bool{}
		}
		s.neverGot(msg.Seq)
		s.unlooks(msg.Seq)
		s.reopens(msg.Seq, ev.Seq)
		if s.stops[msg.Seq] = true; fromPerson(msg) {
			s.addUndone(s.withoutPresses([]wire.Undone{{Seq: msg.Seq, End: ev.Seq, Sent: sent, By: s.sum.Halter}})...)
		}
	}
	s.drops(name)
	delete(s.halts, name)
	for _, r := range s.replies {
		if r.Seq == msg.Seq {
			if r.End, r.How = ev.Seq, wire.ReplyUndone; sent {
				r.How = wire.ReplyStopped
			}
		}
	}
	// A question can still be open without a turn: it was asked for this message, or the last end
	// left it. Then it is the answer to that which brings the session to rest.
	if s.sum.State == wire.Asking && s.turns == 0 && s.alone == nil && !s.sum.Parked && !s.atWork() {
		s.stayed, s.sum.Ended = true, ev.Seq
	} else if s.rests() {
		s.sum.Ended = ev.Seq
	}
}

func (s *session) addUndone(list ...wire.Undone) {
	s.sum.Undone = append(slices.Clone(s.sum.Undone), list...)
	if n := len(s.sum.Undone) - wire.MostUndone; n > 0 {
		s.sum.Undone = s.sum.Undone[n:]
	}
}

// rests brings the session to rest if nothing is left to do after the end of its last turn, and
// says so. That turn ended as it did.
func (s *session) rests() bool {
	if s.sum.State != wire.Running || s.turns > 0 || s.alone != nil || s.sum.Parked || s.atWork() {
		return false
	}
	if s.cut != nil && s.cut.atLimit && s.wait == nil && !s.sum.Archived && s.sum.Halter == "" { // the message waited behind it
		s.wait = s.cut.at
	}
	if s.sum.State = wire.Idle; s.fell || s.wait != nil {
		s.sum.State = wire.Failed
	}
	return true
}

func (s *session) sendsNow(ev wire.Event) {
	for _, name := range ev.Names {
		x, is := s.sends[name]
		switch {
		case is && x.order == ev.Order && ev.OK:
			x.done = true
			s.sends[name] = x
		case is && x.order == ev.Order && ev.Why != "":
			delete(s.sends, name)
		case !is && !ev.OK && ev.Why == "" && !s.halts[name]:
			if _, waits := s.waitsFor(name); !waits {
				continue
			}
			if s.sends == nil {
				s.sends = map[string]pressed{}
			}
			s.sends[name] = pressed{order: ev.Order, by: ev.By}
		}
	}
}

// withdrawn takes that a question was gone before the agent heard what a person said to it. So
// that counts for nothing, and the next agent does not hear of a yes or a no.
func (s *session) withdrawn(id string) {
	if x, is := s.heardYet[id]; is {
		if s.void == nil {
			s.void = map[int64]int64{}
		}
		s.void[x[0]] = x[1]
		s.uncounts(x[0])
		delete(s.heardYet, id)
	}
	for _, b := range []*begun{s.now, s.cut, s.last} {
		if b != nil {
			b.told = slices.DeleteFunc(slices.Clone(b.told), func(x told) bool { return x.id == id })
		}
	}
}

// Withdrawn gives the answers, by their place, that count for nothing: their question was
// withdrawn before the agent heard them. With each stands the place of that question.
func (s *Store) Withdrawn(id string) map[int64]int64 {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	return maps.Clone(ses.void)
}

func find(list []wire.Unread, id string) (wire.Unread, error) {
	i := slices.IndexFunc(list, func(x wire.Unread) bool { return x.ID == id })
	switch {
	case i < 0:
		return wire.Unread{}, ErrTooLate
	case list[i].Taking:
		return list[i], ErrTaking
	case list[i].Sending:
		return list[i], ErrSending
	}
	return list[i], nil
}

// TakeBack takes waiting messages back for a person: all of these, or with an error none. What
// is with the server is back at once. For the others it writes orders for the app.
func (s *Store) TakeBack(id, by string, ids []string) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	list, evs := ses.unread(), []wire.Event{}
	for i, one := range ids {
		if slices.Contains(ids[:i], one) {
			continue
		}
		x, err := find(list, one)
		if err != nil {
			return nil, err
		} else if !x.Back {
			return nil, ErrFixed
		}
		ev := wire.Event{Kind: wire.TakeBack, ID: wire.User + ":" + one, By: by}
		if ev.OK = ses.here(ev.ID); !ev.OK {
			ev.Order = NewID()
		}
		evs = append(evs, ev)
	}
	return ses.addLocked(evs)
}

// SendNow writes an order to let the model read these messages at once, as far as they still
// wait and can. If that was asked for all of those already it writes nothing.
func (s *Store) SendNow(id, by string, ids []string) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	list, names, sent, why := ses.unread(), []string{}, false, ErrTooLate
	for i, one := range ids {
		if slices.Contains(ids[:i], one) {
			continue
		}
		switch x, err := find(list, one); {
		case err == ErrSending:
			sent = true
		case err == nil && x.Now:
			names = append(names, wire.User+":"+one)
		case err == nil:
			why = ErrNotNow
		case err == ErrTaking && why == ErrTooLate:
			why = err
		}
	}
	if len(names) > 0 {
		return ses.addLocked([]wire.Event{{Kind: wire.SendNow, Order: NewID(), Names: names, By: by}})
	} else if sent {
		return nil, nil
	}
	return nil, why
}

// orders gives what the app did not answer yet, in the order of the messages. The caller holds
// the lock.
func (s *session) orders() (list []wire.Event) {
	for _, p := range s.pending {
		name := CommandID(p)
		if x, is := s.taking[name]; is {
			list = append(list, wire.Event{Kind: wire.TakeBack, ID: name, Order: x.order, Names: []string{name}, By: x.by})
		}
		if x, is := s.sends[name]; is && !x.done {
			i := slices.IndexFunc(list, func(ev wire.Event) bool { return ev.Kind == wire.SendNow && ev.Order == x.order })
			if i < 0 {
				list = append(list, wire.Event{Kind: wire.SendNow, Order: x.order, Names: []string{name}, By: x.by})
			} else {
				list[i].Names = append(list[i].Names, name)
			}
		}
	}
	return list
}

// Orders gives what the app of a session has to do and did not answer yet.
func (s *Store) Orders(id string) (list []wire.Command) {
	ses, err := s.get(id)
	if err != nil {
		return nil
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	for _, x := range ses.orders() {
		list = append(list, wire.Command{Type: x.Kind, Session: id, ID: x.Order, Only: x.Names})
	}
	return list
}

// SettleOrders is for a computer that links, after Settle. What is with the server again is taken
// back here, and an app that does not know orders gets none.
func (s *Store) SettleOrders(id string, knows bool) ([]wire.Event, error) {
	ses, err := s.get(id)
	if err != nil {
		return nil, err
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	var evs []wire.Event
	for _, x := range ses.orders() {
		if back := x.Kind == wire.TakeBack; back {
			x.Names, x.OK = nil, ses.here(x.ID)
		}
		if !x.OK && knows {
			continue
		} else if !x.OK {
			x.Why = wire.OrderLate
		}
		evs = append(evs, x)
	}
	return ses.addLocked(evs)
}

// Answered gives the step for a Got with which an app answers an order. Of what is no order, or
// not any more, it is that Got itself.
func (s *Store) Answered(id string, got wire.Event) wire.Event {
	kind, order, _ := strings.Cut(got.ID, ":")
	ses, err := s.get(id)
	if err != nil || got.Kind != wire.Got || order == "" {
		return got
	}
	ses.mu.Lock()
	defer ses.mu.Unlock()
	for _, x := range ses.orders() {
		if x.Kind != kind || x.Order != order {
			continue
		}
		if x.Kind == wire.TakeBack {
			x.Names = nil
		}
		if x.OK = got.OK; !x.OK {
			x.Why = wire.OrderLate
		}
		x.At, x.Src, x.N = got.At, got.Src, got.N
		return x
	}
	return got
}
