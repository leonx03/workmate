package server

import (
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A turn that ended on the usage limit of its account goes on by itself: at once with
// another account of the same kind that has room, or else when the limit starts again.
// What waits is in the steps on disk. This only looks whether its time has come.

const (
	// limitGrace is how long after its time a limit counts as started again, because
	// clocks and rounding differ.
	limitGrace = 2 * time.Minute
	limitLook  = time.Minute

	// firstLook is how long an app that just started can take to look at its accounts.
	// Until then it tells of them as if they were signed out.
	firstLook = 10 * time.Minute
)

// limits is about what waits for room.
type limits struct {
	now func() time.Time // a test turns it

	mu   sync.Mutex // taken last
	on   bool       // somebody looks
	held bool       // a message of Workmate did not go to an account that is used up
	late bool       // a report on what an agent did by itself waits; see lull
}

func (s *Server) now() time.Time {
	if s.limits.now == nil {
		return time.Now()
	}
	return s.limits.now()
}

// watchLimits looks each minute, as long as something waits.
func (s *Server) watchLimits(held bool) {
	w := &s.limits
	w.mu.Lock()
	defer w.mu.Unlock()
	w.held = w.held || held
	if w.on {
		return
	}
	w.on = true
	s.beside(func() {
		for s.rests(limitLook) && s.minute() {
		}
	})
}

// minute is one look at all that waits. It reports whether there has to be another.
func (s *Server) minute() bool {
	w := &s.limits
	w.mu.Lock()
	held, late := w.held, w.late
	w.held, w.late = false, false
	w.mu.Unlock()
	s.lookLimits("")
	if held {
		s.mu.Lock()
		all := []string{}
		for id := range s.computers {
			all = append(all, id)
		}
		s.mu.Unlock()
		for _, id := range all {
			s.tellHeld(id)
		}
	}
	if late {
		s.tellLate()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	// Looked up with the lock, so that what begins to wait now begins a new look.
	w.on = w.held || w.late || slices.ContainsFunc(s.store.List(), func(x wire.Session) bool { return x.Limit.MayGo() })
	return w.on
}

// isLimit reports whether a turn ended on a usage limit, with what its error says of
// that. Too many requests at once pass by themselves in a moment.
func isLimit(ev wire.Event) (text string, is bool) {
	text = passing.ReplaceAllString(ev.Text, "")
	return text, ev.Text != "" && why(wire.Event{Kind: ev.Kind, Text: text}, true) == wire.WhyLimit
}

// endsAtLimit reports whether a step is the ordinary end of a turn, on a usage limit.
func endsAtLimit(ev wire.Event) bool {
	_, is := isLimit(ev)
	return is && ev.Kind == wire.Done
}

// endAtLimit stores the end of a turn on a usage limit, with what becomes of that turn.
func (s *Server) endAtLimit(sum wire.Session, ev wire.Event) ([]wire.Event, error) {
	text, _ := isLimit(ev)
	turn := s.store.Turn(sum.ID) // the session can have a newer message already, with another model
	if turn.Seq == 0 {
		return s.store.Append(sum.ID, ev)
	}
	if ev.At == 0 {
		ev.At = s.now().UnixMilli()
	}
	l := s.linkOf(sum.Computer)
	kind := s.kindOf(l, turn.Account)
	h := s.hitLimit(seat{sum.Computer, turn.Account}, turn.Model, text, time.UnixMilli(ev.At))
	if turn.Own || kind == wire.Own {
		return s.store.Append(sum.ID, ev) // it has no such limit, whatever its server says
	}
	x := wire.AtLimit{Account: turn.Account, Kind: kind, Model: turn.Model, Name: h.limit, Only: h.only, At: ev.At, Why: wire.LimitUnknown}
	if h.sure {
		x.Until, x.Goes, x.Why = h.until.UnixMilli(), h.until.Add(limitGrace).UnixMilli(), ""
	}
	sum.Account, sum.Model, sum.Auto = turn.Account, turn.Model, turn.Auto
	evs, err := s.store.EndAtLimit(sum.ID, ev, s.goesOn(l, sum, kind).in(x, s.now()))
	if len(evs) > 0 {
		s.watchLimits(false)
	}
	return evs, err
}

// kindOf gives the kind of an account, or nothing if its computer is off or does not have
// it any more.
func (s *Server) kindOf(l *link, account string) string {
	if l == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range l.hello.Accounts {
		if a.ID == account {
			return a.Kind
		}
	}
	return ""
}

// goes is what is the best for a turn that ended on a limit.
type goes struct {
	may   bool          // an account may do this work without asking
	fresh bool          // nothing is known yet of an account that perhaps may
	to    *wire.Account // that has room now
	at    time.Time     // else: when the first one has it again
	known bool          // somebody knows that
}

// in brings what is known of a wait up to date.
func (g goes) in(x wire.AtLimit, now time.Time) wire.AtLimit {
	switch {
	case !x.MayGo() || !g.may: // it is looked up again when its time has come
	case g.to != nil:
		x.Goes, x.Why = now.UnixMilli(), ""
	case g.known:
		x.Goes, x.Why = g.at.UnixMilli(), ""
	default:
		x.Goes, x.Why = 0, wire.LimitUnknown
	}
	return x
}

// goesOn looks which account can go on with a turn, without a person. That is only one
// of the same kind that may do this work now: its own one, and on Automatic also another
// one with a plain yes there.
func (s *Server) goesOn(l *link, x wire.Session, kind string) (g goes) {
	if l == nil || kind == "" || kind == wire.Own || x.Own || !x.Apart && !s.isLinked(l, x.Folder) {
		return g
	}
	now, work := s.now(), s.busyOn(l.id)
	s.mu.Lock()
	defer s.mu.Unlock()
	var best standing
	for _, a := range l.hello.Accounts {
		own := a.ID == x.Account
		level := s.levelOf(l, &a, x)
		if a.Kind != kind || !own && !x.Auto {
			continue
		}
		if level == wire.No && a.Checked == 0 && now.Sub(l.since) < firstLook {
			g.fresh = true
		}
		if level == wire.No || level != wire.Yes && !own {
			continue // its own one got its yes in this session
		}
		g.may = true
		at, known := s.roomAt(l.id, &a, x.Model, now)
		if !known {
			continue
		}
		if !at.IsZero() {
			if !g.known || at.Before(g.at) {
				g.at = at
			}
			g.known = true
			continue
		}
		if own { // it knows the conversation
			g.to, g.known = &a, true
			return g
		}
		week, hours, seen := left(&a, x.Model, now)
		if y := stands(week, hours, seen, false, work[a.ID]); g.to == nil || y.before(best) {
			g.to, best = &a, y
		}
	}
	return g
}

// levelOf says whether an account may do the work of a session now. It needs the lock.
func (s *Server) levelOf(l *link, a *wire.Account, x wire.Session) string {
	if !a.SignedIn || !has(a, x.Model) || x.Place == wire.Sandbox && !a.Sandbox {
		return wire.No
	}
	if x.Apart && (l.hello.Apart == nil || !slices.Contains(l.hello.Apart.Accounts, a.ID)) { // a person chose who may
		return wire.No
	}
	if l.hello.Rights == nil { // an older app does not say it, and refuses what may not
		return wire.Asks
	}
	f := rights.Around(l.hello.Rights, x.Folder)
	switch {
	case f == nil && x.Apart: // the choice for that computer counts, and only its app knows whether that asks
		return wire.Asks
	case f == nil || x.Apart && !f.Direct:
		return wire.No
	}
	return rights.Level(f, a.ID, rights.Real(a, x.Model))
}

// roomAt says when Workmate itself may send something to an account: now, which is no
// time at all, or some time after its limit starts again. Not known means never, until a
// look tells it or a turn on it ends well. It needs the lock.
func (s *Server) roomAt(computer string, a *wire.Account, model string, now time.Time) (at time.Time, known bool) {
	if a.Kind == wire.Own {
		return at, true
	}
	s.usedUp(computer, a, model, now) // it learns from the last look
	known = true
	later := func(t time.Time) {
		if t = t.Add(limitGrace); t.After(now) && t.After(at) {
			at = t
		}
	}
	for _, h := range s.spent[seat{computer, a.ID}] {
		switch {
		case !h.counts(model):
		case h.sure:
			later(h.until)
		case h.until.After(now) || !h.over(a):
			known = false
		}
	}
	for _, x := range a.Limits {
		if x.Used < 100 || !counts(x, model) {
			continue
		}
		if t, err := time.Parse(time.RFC3339, x.Resets); err == nil {
			later(t)
		} else {
			known = false
		}
	}
	return at, known
}

// over reports whether a look after the turn shows that a limit without a known end
// started again.
func (h *hit) over(a *wire.Account) bool {
	if h.only || a.Checked <= h.at.UnixMilli() {
		return false
	}
	seen := false
	for _, l := range a.Limits {
		if h.limit != "" && l.Name != h.limit || !counts(l, h.model) {
			continue
		}
		if seen = true; l.Used >= 90 {
			return false
		}
	}
	return seen
}

// hasRoomFor is roomAt for a message that Workmate sends by itself.
func (s *Server) hasRoomFor(l *link, account, model string) bool {
	if l == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range l.hello.Accounts {
		if a := &l.hello.Accounts[i]; a.ID == account {
			at, known := s.roomAt(l.id, a, model, s.now())
			return known && at.IsZero()
		}
	}
	return true
}

// full says how a turn waits that Workmate itself would let go on now with this message,
// if its account is used up: as one that ended on that limit. If it is not, there is
// nothing in it. It needs choosing, until the store has what comes of it.
func (s *Server) full(x wire.Session, ev wire.Event) []wire.AtLimit {
	if ev.Seq == 0 || ev.Own {
		return nil
	}
	l, now, a := s.linkOf(x.Computer), s.now(), wire.Account{ID: ev.Account}
	s.mu.Lock()
	if l != nil {
		for _, y := range l.hello.Accounts {
			if y.ID == a.ID {
				a = y
			}
		}
	}
	at, known := s.roomAt(x.Computer, &a, ev.Model, now)
	h, _ := s.usedUp(x.Computer, &a, ev.Model, now)
	s.mu.Unlock()
	if known && at.IsZero() {
		return nil
	}
	out := wire.AtLimit{Account: a.ID, Kind: a.Kind, Model: ev.Model, Name: h.limit, Only: h.only, At: now.UnixMilli(), Why: wire.LimitUnknown, Held: true}
	if known {
		out.Until, out.Goes, out.Why = at.Add(-limitGrace).UnixMilli(), at.UnixMilli(), ""
	}
	x.Account, x.Model, x.Auto, x.Own = ev.Account, ev.Model, ev.Auto, false
	return []wire.AtLimit{s.goesOn(l, x, a.Kind).in(out, now)}
}

// lookHeld is for turns that began to wait without an end: what can go on does that at
// once, and of the others the supervisor hears if it takes long.
func (s *Server) lookHeld(computer string) {
	s.lookLimits(computer)
	for _, x := range s.store.List() {
		if x.Computer == computer && x.Limit.Long() {
			s.report(x.ID)
		}
	}
}

// lookLimits looks at each session that waits for a limit, on one computer or on all.
// Who waits the longest goes first.
func (s *Server) lookLimits(computer string) {
	list := slices.DeleteFunc(s.store.List(), func(x wire.Session) bool {
		return !x.Limit.MayGo() || computer != "" && x.Computer != computer
	})
	if len(list) > 0 {
		s.watchLimits(false)
	}
	inorder.SortStable(list, func(a, b wire.Session) int { return int(a.Limit.At - b.Limit.At) })
	computers := map[string]bool{}
	for _, x := range list {
		if s.lookLimit(x.ID) && x.Role != "" {
			computers[x.Computer] = true
		}
	}
	for computer := range computers { // after all of them, so that none hears of a wait that ends just now
		s.tellHeld(computer)
	}
}

// lookLimit lets the turn of a session go on if its time has come. All is looked up
// again here, and the store takes it once. It says whether that turn went on.
func (s *Server) lookLimit(id string) bool {
	evs, err := s.chooseAfterLimit(id)
	if err != nil {
		if !errors.Is(err, store.ErrNotCut) && !errors.Is(err, store.ErrUnknown) {
			log.Printf("storage: %v", err)
		}
		return false
	}
	if len(evs) == 0 {
		return false
	}
	s.pushEvents(id, evs)
	if store.ForAgent(evs[0].Kind) {
		s.deliver(id, evs)
		return true
	}
	s.report(id) // it can have to wait for long now
	return false
}

func (s *Server) chooseAfterLimit(id string) (evs []wire.Event, err error) {
	s.choosing.Lock()
	defer s.choosing.Unlock()
	x, err := s.store.Session(id)
	if err != nil || !x.Limit.MayGo() {
		return nil, err
	}
	l, now, was := s.linkOf(x.Computer), s.now(), *x.Limit
	if l == nil || s.heldFor(x.Computer) || s.moves.at(x.Computer, x.Folder) != nil { // it is looked at once that is over, because this can change meanwhile
		return nil, nil
	}
	if was.Kind == "" { // the computer was gone just then
		was.Kind = s.kindOf(l, was.Account)
	}
	g := s.goesOn(l, x, was.Kind)
	if g.to != nil {
		return s.store.GoOnLimited(id, was.Seq, wire.Self, g.to.ID, x.Auto)
	}
	is := g.in(was, now)
	if !g.may && !g.fresh && was.Goes > 0 && was.Goes <= now.UnixMilli() {
		is.Why, is.Goes = wire.LimitBarred, 0
	}
	// When its own limit starts again, if a look tells that only now.
	s.mu.Lock()
	for _, h := range s.spent[seat{x.Computer, was.Account}] {
		if h.sure && h.counts(was.Model) && was.Until == 0 {
			is.Until, is.Name = h.until.UnixMilli(), h.limit
		}
	}
	s.mu.Unlock()
	// Each look can say it a little differently, and that is no news.
	moved := time.Duration(is.Goes-was.Goes) * time.Millisecond
	if is.Why == was.Why && is.Until == was.Until && is.Long() == was.Long() && moved.Abs() < limitGrace {
		return nil, nil
	}
	return s.store.LimitNews(id, is)
}

// wentOnAfterLimit is for a turn that goes on again, with what waited for that session.
func (s *Server) wentOnAfterLimit(x wire.Session, evs []wire.Event) {
	s.deliver(x.ID, evs)
	if x.Role != "" {
		s.tellHeld(x.Computer)
	}
}

// knownLimits brings back which accounts are used up, from the steps on disk.
func (s *Server) knownLimits() {
	now, all := s.now(), s.store.Used()
	for _, x := range all {
		for _, y := range x.Limits {
			h := hit{limit: y.Name, model: y.Model, only: y.Only, at: time.UnixMilli(y.At), until: time.UnixMilli(y.Until), sure: y.Until > 0}
			if !h.sure {
				h.until = h.at.Add(guess)
			}
			well := func(z store.Used) bool {
				for of, at := range z.Fine {
					if z.Computer == x.Computer && of[0] == y.Account && h.counts(of[1]) && at > y.At {
						return true
					}
				}
				return false
			}
			if h.sure && !h.until.Add(limitGrace).After(now) || slices.ContainsFunc(all, well) {
				continue
			}
			at := seat{x.Computer, y.Account}
			s.mu.Lock()
			if i := slices.IndexFunc(s.spent[at], h.same); i < 0 {
				s.keepHit(at, h)
			} else if s.spent[at][i].at.Before(h.at) {
				s.spent[at][i] = h
			}
			s.mu.Unlock()
		}
	}
	if slices.ContainsFunc(s.store.List(), func(x wire.Session) bool { return x.Limit.MayGo() }) {
		s.watchLimits(false)
	}
}

// goOnNow lets a turn go on that waits for a limit, because a person wants that: with
// its own account, also if that is used up, or with another one that they chose.
func (s *Server) goOnNow(id, account string, c caller) (x wire.Session, evs []wire.Event, err error) {
	no := func(why string) (wire.Session, []wire.Event, error) {
		return x, nil, refusal{http.StatusConflict, why}
	}
	s.choosing.Lock()
	defer s.choosing.Unlock()
	if x, err = s.store.Session(id); err != nil {
		return x, nil, err
	}
	l := s.linkOf(x.Computer)
	if x.Limit == nil {
		return x, nil, store.ErrNotCut
	} else if l == nil {
		return no("this computer is not reachable")
	}
	to, auto, kind := x.Account, x.Auto, x.Limit.Kind
	if kind == "" {
		kind = s.kindOf(l, x.Limit.Account)
	}
	if account != "" && account != to {
		to, auto = account, false // the session stays with that one
	} else if g := s.goesOn(l, x, kind); account == "" && g.to != nil {
		to = g.to.ID
	}
	s.mu.Lock()
	var a *wire.Account
	for _, y := range l.hello.Accounts {
		if y.ID == to && y.Kind == kind {
			a = &y
		}
	}
	may := a != nil && a.Kind != wire.Own && s.levelOf(l, a, x) != wire.No
	at, known := time.Time{}, true
	if may && to != x.Account {
		at, known = s.roomAt(l.id, a, x.Model, s.now())
	}
	s.mu.Unlock()
	switch {
	case !may:
		return no("this account cannot do this work now: it may not work in this folder, is not signed in there, or does not have this model. Choose another account, or write with another model.")
	case !known:
		return no("this account has used up its limit too, and it is not known until when")
	case !at.IsZero():
		return no("this account has used up its limit too; there is room again in " + inWords(at.Sub(s.now())))
	}
	evs, err = s.store.GoOnLimited(id, x.Limit.Seq, c.name, to, auto)
	return x, evs, err
}

// goesIn says in words when a turn goes on that waits for a limit.
func (s *Server) goesIn(x *wire.AtLimit) string { return inWords(time.UnixMilli(x.Goes).Sub(s.now())) }

// limitSays tells a supervisor how it is with one that waits for a limit.
func (s *Server) limitSays(x *wire.AtLimit) string {
	says := "reached the usage limit of its account"
	switch x.Why {
	case "":
		return says + " and goes on by itself in " + s.goesIn(x)
	case wire.LimitUnknown:
		return says + ", and it is not known when that starts again; the user has to look"
	case wire.LimitOpen:
		return says + " while a command or a change may have been open; the user has to look"
	case wire.LimitAgain:
		return says + " again before it did anything; the user has to look"
	}
	return says + ", and no account may do this work there now; the user has to look"
}

// waitsForLimit refuses a message of a supervisor.
func (s *Server) waitsForLimit(x wire.Session) error {
	return errors.New("this session " + s.limitSays(x.Limit) + ". A new message would push away the work that was cut off, so nothing was sent. To give it other work, stop it first; you can also give the work to a new session with another model")
}

// waitOf tells a supervisor that work it gave out waits for long. That is no end.
func (s *Server) waitOf(me, x wire.Session) wire.Event {
	text := "A session that you gave work has not ended it, but waits:\n" + s.row(me, x) + "\n\n"
	if x.Limit.ByItself() {
		text += "You get a message when it has really ended. "
	} else if x.Limit.MayGo() {
		text += "It goes on once that is over, or once the user lets it. After that you get a message when it has really ended. "
	} else {
		text += "It does not go on before the user lets it. After that you get a message when it has really ended. "
	}
	text += "If that takes too long, stop it and give the work to another model."
	if me.Role == wire.Lead {
		text += "\n\n" + taskList(me.Tasks)
	}
	return wire.Event{Text: text, From: x.ID, Threads: []string{x.ID}, Waits: x.Limit.Seq}
}

// stillWaits adds to a refusal that what was cut off goes on by itself.
func (s *Server) stillWaits(x wire.Session, err error) error {
	var r refusal
	if x.Limit.ByItself() && errors.As(err, &r) {
		r.why = strings.TrimSpace(r.why + " What was cut off goes on by itself in " + s.goesIn(x.Limit) + ".")
		return r
	}
	return err
}
