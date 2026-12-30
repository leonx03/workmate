package store

import (
	"errors"
	"slices"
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
	stayed  bool               // that end left a question open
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
	} else if !s.halts[name] {
		return
	} else {
		sent = s.reach[name].given && ev.Src == "" // else the app says that no agent read it
		if s.stops == nil {
			s.stops = map[int64]bool{}
		}
		if s.stops[msg.Seq] = true; fromPerson(msg) {
			s.addUndone(wire.Undone{Seq: msg.Seq, End: ev.Seq, Sent: sent, By: s.sum.Halter})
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
	if s.rests() {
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
	if s.cut != nil && s.cut.atLimit && s.wait == nil && !s.sum.Archived { // the message waited behind it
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
	for _, b := range []*begun{s.now, s.cut, s.last} {
		if b != nil {
			b.told = slices.DeleteFunc(slices.Clone(b.told), func(x told) bool { return x.id == id })
		}
	}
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
