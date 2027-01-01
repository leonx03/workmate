package server

import (
	"errors"
	"net/http"
	"slices"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// What a person can do with a message that waits. Both requests name the messages, by the ID
// that they have in unread of the row:
//
//	POST /api/sessions/{id}/back {"ids": [...]}  takes them back, for Remove and Change
//	POST /api/sessions/{id}/now  {"ids": [...]}  lets the model read them at once
//
//	204  they are back, because they never left the server
//	202  the app has them, so it decides. The row says taking or sending until then, and also late
//	     if that takes long. The step back ends a taking: ok, or why "late". A sending ends with the
//	     step read, or with a row in which the message just waits again. Send now pressed twice is one
//	403  who asks may not
//	409  nothing was done, and the text says why: somebody was first, the model read it, or
//	     Workmate on that computer is older or is being updated

const mostNamed = 100 // messages in one request

var (
	errNoJoins  = refusal{http.StatusConflict, "Workmate on that computer is older, so this message waits for the end of the turn"}
	errNotNow   = refusal{http.StatusConflict, "Workmate is being updated on that computer, so nothing is sent now. The message goes on its way after that"}
	errNotTheir = refusal{http.StatusForbidden, "a computer that runs agents cannot do this in a browser; use a phone or that computer's Workmate window"}
	errUsesIt   = refusal{http.StatusForbidden, "a session uses this computer now and could press this itself; do it on another device"}
)

func (s *Server) takeBack(w http.ResponseWriter, r *http.Request, c caller) {
	s.pressWaiting(w, r, c, false)
}
func (s *Server) sendNow(w http.ResponseWriter, r *http.Request, c caller) {
	s.pressWaiting(w, r, c, true)
}

// pressWaiting is for both. The store decides who was first.
func (s *Server) pressWaiting(w http.ResponseWriter, r *http.Request, c caller, now bool) {
	var q struct{ IDs []string }
	if !read(w, r, 16<<10, &q) {
		return
	}
	if len(q.IDs) == 0 || len(q.IDs) > mostNamed {
		http.Error(w, "name the messages", http.StatusBadRequest)
		return
	}
	sum, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	do := s.store.TakeBack
	if now {
		do = s.store.SendNow
	}
	switch {
	case !c.mayApprove && !c.isComputer: // an agent could be using that browser
		err = errNotTheir
	case c.isComputer && s.desks.usedOn(c.id):
		err = errUsesIt
	case !s.letsJoin(sum.Computer):
		err = errNoJoins
	case now && (sum.Parked || s.heldFor(sum.Computer)):
		err = errNotNow
	}
	if err != nil {
		refuse(w, err)
		return
	}
	evs, err := do(sum.ID, c.name, q.IDs)
	if slices.ContainsFunc([]error{store.ErrTooLate, store.ErrTaking, store.ErrSending, store.ErrNotNow, store.ErrFixed}, func(x error) bool { return errors.Is(err, x) }) {
		err = refusal{http.StatusConflict, err.Error()}
	}
	if err != nil {
		refuse(w, err)
		return
	}
	var orders []string
	for _, ev := range evs {
		if ev.Order != "" {
			orders = append(orders, ev.Order)
		}
	}
	s.expects(sum.ID, orders)
	s.pushEvents(sum.ID, evs)
	if len(orders) > 0 {
		s.passOrders(sum.ID, orders...)
	}
	s.stopsOwn(s.linkOf(sum.Computer), sum.ID) // without the message an earlier Stop can hold again
	s.rested(sum.ID)
	if now || len(orders) > 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// letsJoin reports whether the app of a computer lets a message join a turn, as it said when it
// last linked. Then it also knows these orders.
func (s *Server) letsJoin(computer string) bool {
	return s.devices.joining()[computer]
}

// expects gives the app a moment to answer orders. One that is not in fresh is late, so after
// a new start of the server all of them are.
func (s *Server) expects(session string, orders []string) {
	if len(orders) == 0 {
		return
	}
	s.mu.Lock()
	if s.fresh == nil {
		s.fresh = map[string]bool{}
	}
	for _, id := range orders {
		s.fresh[id] = true
	}
	s.mu.Unlock()
	s.later(hearsIn, func() {
		s.mu.Lock()
		for _, id := range orders {
			delete(s.fresh, id)
		}
		s.mu.Unlock()
		if slices.ContainsFunc(s.store.Orders(session), func(x wire.Command) bool { return slices.Contains(orders, x.ID) }) {
			s.pushRow(session)
		}
	})
}

// passOrders sends the app what it did not answer yet about the messages of a session, after
// those messages: all of it, or only these orders. Without a link that goes with the next one.
func (s *Server) passOrders(id string, only ...string) {
	defer s.store.Passing(id)()
	sum, err := s.store.Session(id)
	if err != nil {
		return
	}
	l := s.linkOf(sum.Computer)
	if l == nil || !l.hello.Joins || l.first.before(id) {
		return
	}
	for _, x := range s.store.Orders(id) {
		if len(only) == 0 || slices.Contains(only, x.ID) {
			l.send(x)
		}
	}
}

// aboutWaiting gives a step of an app about a message that waits as the server keeps it. The app
// names a message or an order, and says nothing of who wrote or pressed that.
func (s *Server) aboutWaiting(id string, ev wire.Event) wire.Event {
	switch ev.Kind {
	case wire.Got:
		return s.store.Answered(id, ev)
	case wire.Given, wire.Read:
		return wire.Event{At: ev.At, Kind: ev.Kind, ID: ev.ID, OK: ev.OK, Cuts: ev.Cuts, Why: ev.Why, Src: ev.Src, N: ev.N}
	case wire.TakeBack: // it only counts for what a person stopped
		return wire.Event{At: ev.At, Kind: ev.Kind, ID: ev.ID, OK: true, Why: wire.OrderStopped, Src: ev.Src, N: ev.N}
	}
	return ev
}

// haltFor keeps that somebody stopped a session, and with it what waits there.
func (s *Server) haltFor(sum wire.Session, by string) ([]wire.Event, error) {
	if s.letsJoin(sum.Computer) {
		return s.store.HaltAll(sum.ID, by)
	}
	return s.store.Halt(sum.ID, by)
}

// rested looks at a session of which the last thing to do went away without the end of a turn.
func (s *Server) rested(id string) {
	x, err := s.store.Session(id)
	if err != nil || busy(x) {
		return
	}
	if x.Limit != nil {
		s.watchLimits(false)
		if s.lookLimit(id) && x.Role != "" {
			s.tellHeld(x.Computer)
		}
	}
	s.report(id)
	s.newFaults(x.Computer) // after the report, which can say the same
}
