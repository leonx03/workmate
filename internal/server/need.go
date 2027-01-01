package server

import (
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/leonx03/workmate/internal/wire"
)

// need says whether a session needs a person, for what, and since which step. It
// is decided here alone: a page follows it, and has no rule of its own. In doubt
// there is none, because the list shows the session in any case.
//
// screen is the step at which its desktop began to wait for a person, or 0, and
// quiet is about an agent that gives no sign of life. Untold says that no session
// hears how its work ended, although one gave it that, and supervises that work
// which it gave out itself is still going on, or that it still has to hear how that ended.
func need(x wire.Session, screen int64, quiet hush, untold, supervises bool) *wire.Need {
	if x.Archived || x.Parked && x.State != wire.Asking {
		return nil
	}
	ask := screen
	if x.State == wire.Asking {
		ask = max(ask, x.Asks)
	}
	supervised := x.Asker != "" && !x.Aside
	switch {
	case ask > 0: // also of one that is led: only a person can answer
		return &wire.Need{Kind: wire.NeedAsk, Seq: ask}
	case x.State == wire.Idle && x.Chosen > 0: // whatever else goes on, and the same choice is news only once
		return &wire.Need{Kind: wire.NeedReady, Seq: max(x.Chosen, x.Answered)} // the answer to a reply is news too, and no turn after that
	case x.Halter != "": // who stopped it knows that
		return nil
	case quiet.since > 0 && x.State == wire.Running: // also of one that is led, because that is no end that is reported
		return &wire.Need{Kind: wire.NeedStuck, Seq: quiet.seq, Since: quiet.since}
	case x.Ended == 0:
		return nil
	case x.Limit != nil: // also of one that is led, if it takes long: work that stands still should not go unseen
		if x.Limit.Long() { // a wait that only now needs a person has a newer step
			return &wire.Need{Kind: wire.NeedStuck, Seq: max(x.Ended, x.Limit.Seq)}
		}
		return nil
	case x.State == wire.Failed && (!supervised || untold):
		return &wire.Need{Kind: wire.NeedStuck, Seq: x.Ended}
	case x.State == wire.Idle && !supervised && !supervises:
		if x.Shown > 0 { // what came after that does not show, so it asks for nobody, and takes nothing away
			return &wire.Need{Kind: wire.NeedReady, Seq: x.Shown}
		}
		return &wire.Need{Kind: wire.NeedReady, Seq: x.Ended}
	}
	return nil
}

// halted reports whether a session is at rest because somebody stopped it. It goes on after a message, and
// until then it shows that: also if its last turn had ended by itself.
func halted(x wire.Session) bool { return x.State == wire.Idle && x.Halter != "" }

// withNeeds adds to rows that go to a page what each needs. supervises says which of
// them have work out. A computer that is off can do nothing with an answer.
func (s *Server) withNeeds(list []wire.Session, supervises map[string]bool) {
	screens, update, joins := s.desks.waits(), s.updates.get(), s.devices.joining()
	for i := range list {
		list[i].Unheard, list[i].Keeps = s.unstopped(list[i].ID), s.keepsFor(list[i])
		list[i].Halted = halted(list[i])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range list {
		list[i].Unread = unread(list[i], joins[list[i].Computer], update.holds() && update.Computer == list[i].Computer)
		for j := range list[i].Unread {
			x := &list[i].Unread[j]
			x.Late = x.Order != "" && !s.fresh[x.Order]
		}
		if x := &list[i]; s.computers[x.Computer] != nil {
			quiet := hush{}
			if h := s.hushed[x.ID]; h != nil && !h.over && h.by == s.computers[x.Computer] {
				quiet = *h
			}
			x.Need = need(*x, screens[x.ID].seq, quiet, x.Ended != 0 && s.untold[x.ID] == x.Ended, supervises[x.ID])
			if n := x.Need; n != nil && n.Kind == wire.NeedAsk && n.Seq == screens[x.ID].seq { // else a question came later
				n.Wait = screens[x.ID].wait
			}
			if y := s.stalled[x.ID]; y != nil && y.at.Long() && !x.Archived && !x.Parked && x.Limit == nil {
				x.Need = y.need(x.Need)
			}
			if x.Need == nil || x.Need.Kind == wire.NeedReady { // else it needs something itself first
				if n := s.keys.need(x.ID); n != nil && !x.Archived {
					x.Need = n
				}
			}
		}
	}
}

// stall is a supervisor for which reports wait, because its account is used up.
type stall struct {
	computer string
	seq      int64        // its last step when that began
	at       wire.AtLimit // how it waits, since then
	old      bool         // nothing waits any more, unless it is tried in vain again
}

// need adds that to what the session needs already. Only a person can end it if nobody
// knows until when, and work that stands still for long should not go unseen.
func (x *stall) need(n *wire.Need) *wire.Need {
	at := x.at
	if n == nil || n.Kind == wire.NeedReady {
		return &wire.Need{Kind: wire.NeedStuck, Seq: x.seq, Held: &at}
	}
	more := *n
	more.Held = &at
	return &more
}

// stalls keeps that a message of Workmate to a supervisor has to wait. It needs
// reports and choosing.
func (s *Server) stalls(me wire.Session) {
	at := wire.AtLimit{Account: me.Account, Model: me.Model, Why: wire.LimitUnknown, Held: true}
	if x := s.full(me, wire.Event{Seq: me.Last, Account: me.Account, Model: me.Model, Auto: me.Auto, Own: me.Own}); len(x) > 0 {
		at = x[0]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.stalled[me.ID]
	x := &stall{computer: me.Computer, seq: me.Last, at: at}
	if x.at.At = s.now().UnixMilli(); was != nil {
		x.seq, x.at.At = was.seq, was.at.At
	}
	if s.stalled == nil {
		s.stalled = map[string]*stall{}
	}
	if s.stalled[me.ID] = x; was == nil || was.at != x.at {
		s.again = append(s.again, me.ID)
	}
}

// unstall is for those for which nothing waits any more. It needs reports.
func (s *Server) unstall(over func(id string, x *stall) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, x := range s.stalled {
		if over(id, x) {
			delete(s.stalled, id)
			s.again = append(s.again, id)
		}
	}
}

// unread gives what waits in a session, for a page. The steps say most of it. Whether the app
// lets a message join a turn is as it said when it last linked, also before this server began:
// without that nothing can be taken back or sent now.
func unread(x wire.Session, joins, held bool) []wire.Unread {
	list := slices.Clone(x.Unread) // the one in the store can be in use
	for i := range list {
		y := &list[i]
		switch {
		case !joins:
			y.Why, y.Back, y.Now = wire.UnreadOlder, false, false
		case held || x.Parked:
			y.Why, y.Now = wire.UnreadUpdate, false
		}
	}
	return list
}

// allWithNeeds does it for every session there is.
func (s *Server) allWithNeeds() []wire.Session {
	list := s.store.List()
	supervises := map[string]bool{}
	for _, x := range list {
		if x.Asker != "" && !supervises[x.Asker] && s.comes(x) {
			supervises[x.Asker] = true
		}
		if s.landsOut(x) {
			supervises[x.ID] = true
		}
	}
	for i := range list {
		list[i].Until = s.until(list[i])
	}
	s.withNeeds(list, supervises)
	return list
}

// comes reports whether the supervisor of a session still hears of its work: that is
// going on, or its end waits to be told. It is out for one session, but does not
// need reports: of what was put away it does not know whether that end waits.
func (s *Server) comes(x wire.Session) bool {
	if busy(x) || x.Limit.ByItself() {
		return true
	}
	if x.Archived || s.unheard(x.ID) == 0 {
		return false
	}
	me, err := s.store.Session(x.Asker)
	var no deaf
	return err == nil && !errors.As(s.hears(me, s.linkOf(me.Computer), x), &no)
}

// pushRow gives every page the row of a session as it is now.
func (s *Server) pushRow(id string) {
	s.latest.Lock()
	defer s.latest.Unlock()
	x, err := s.store.Session(id)
	if err != nil {
		return
	}
	x.Until = s.until(x)
	list := []wire.Session{x}
	s.withNeeds(list, map[string]bool{id: x.Role != "" && x.State == wire.Idle && (s.landsOut(x) || slices.ContainsFunc(s.workOf(id), s.comes))})
	s.push(sse("session", list[0]))
}

// noSupervisor looks at new steps of a session. If its turn ended and the session that
// gave it that work is deleted, no report follows.
func (s *Server) noSupervisor(id string, evs []wire.Event) {
	if !slices.ContainsFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.Done || ev.Kind == wire.Stopped }) {
		return
	}
	x, err := s.store.Session(id)
	if err != nil || x.Asker == "" {
		return
	}
	if _, err := s.store.Session(x.Asker); err != nil {
		s.mark(x, true)
	}
}

// mark keeps whether no supervisor hears how the work of a session ended. It
// says whether that is news.
func (s *Server) mark(x wire.Session, untold bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, is := s.untold[x.ID]
	if (is && at == x.Ended) == untold || is && at == -x.Ended {
		return false
	}
	if untold {
		s.untold[x.ID] = x.Ended
	} else {
		delete(s.untold, x.ID)
	}
	return true
}

// heard keeps how a report went. The pages get that with pushHeard, after
// everything that follows from it: so none sees a need that is taken back at
// once. It needs reports.
func (s *Server) heard(x wire.Session, ok bool) {
	if !ok && s.toldAbove(x) {
		return // also after a new start of the server
	}
	if s.mark(x, !ok) {
		s.again = append(s.again, x.ID, x.Asker) // the supervisor may have no work out any more
	}
}

// heardAbove is for work of which the one that gave it could not hear the end, while
// the supervisor of that one hears of it. That stays so for this end. It needs reports.
func (s *Server) heardAbove(x wire.Session) {
	s.mu.Lock()
	at, is := s.untold[x.ID]
	if is = is && at == x.Ended; is {
		s.untold[x.ID] = -x.Ended
	}
	s.mu.Unlock()
	if is {
		s.again = append(s.again, x.ID, x.Asker)
	}
}

// toldAbove reports whether the store has that the one above the one that gave this
// work heard of its end.
func (s *Server) toldAbove(x wire.Session) bool {
	man, err := s.store.Session(x.Asker)
	return err == nil && x.Ended != 0 && slices.ContainsFunc([]string{man.Asker, man.Parent}, func(id string) bool {
		return id != "" && s.store.HeardUnder(id, x.ID) == x.Ended
	})
}

// deafTo lists the ends that a supervisor could not hear itself, for the report
// about that one. It needs reports.
func (s *Server) deafTo(id string) (out []wire.Ending) {
	work := s.workOf(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range work {
		if !busy(x) && x.Ended != 0 && s.untold[x.ID] == x.Ended {
			out = append(out, wire.Ending{Session: x.ID, Seq: x.Ended})
		}
	}
	return out
}

// hush is an agent that gives no sign of life for too long, as its app tells. It is
// only in memory, because the app tells it every few seconds.
type hush struct {
	computer string
	by       *link // it was last told with; with another one it is not known whether it goes on
	since    int64 // in Unix milliseconds
	seq      int64 // the last step of the session when this server heard of it
	over     bool  // a step came after it, so the same silence is no news any more
}

// ping takes that an app is there, and which of its agents give no sign of life.
func (s *Server) ping(w http.ResponseWriter, r *http.Request, c caller) {
	if n, _ := strconv.ParseInt(r.URL.Query().Get("mark"), 10, 64); n > 0 {
		// Without a line here the app has one that brings nothing. It finds that out
		// because the mark does not come.
		status := http.StatusAccepted
		if l := s.linkOf(c.id); l != nil && !l.open.Load() {
			status = http.StatusOK
		} else if l != nil && len(l.out) < cap(l.out)/2 { // with more than that before it, a mark is not missed, and may not fill the line
			l.send(wire.Command{Type: wire.Mark, ID: strconv.FormatInt(n, 10)})
		}
		w.WriteHeader(status)
		return
	}
	var now wire.Ping
	if r.ContentLength != 0 && !read(w, r, 64<<10, &now) {
		return
	}
	if now.Addrs != nil {
		if err := s.devices.more(c.id, now.Addrs); err != nil {
			fail(w, err)
			return
		}
		s.siftNotices() // as after a hello
	}
	if now.Silent != nil { // else it is an older app, or only says that it is there
		s.silent(c.id, now.Silent)
	}
	w.WriteHeader(http.StatusNoContent)
}

// silent keeps the silent sessions of a computer, which are all that there are. The
// same silence keeps its step, also over a connection that broke.
func (s *Server) silent(computer string, now map[string]int64) {
	last := map[string]int64{}
	for id, since := range now {
		if x, err := s.store.Session(id); err == nil && x.Computer == computer && since > 0 {
			last[id] = x.Last
		}
	}
	var news []string
	s.mu.Lock()
	l := s.computers[computer]
	for id, seq := range last {
		h := s.hushed[id]
		if h != nil && h.since == now[id] && h.by == l {
			continue
		}
		if h == nil || h.since != now[id] {
			h = &hush{computer: computer, since: now[id], seq: seq}
			s.hushed[id] = h
		}
		h.by = l
		news = append(news, id)
	}
	for id, h := range s.hushed {
		if _, still := last[id]; !still && h.computer == computer {
			delete(s.hushed, id)
			news = append(news, id)
		}
	}
	s.mu.Unlock()
	for _, id := range news {
		s.pushRow(id)
	}
}

// bySelf are the steps that an app adds by itself, so they are no sign of the agent.
var bySelf = []string{wire.Got, wire.Given, wire.TakeBack, wire.Branch, wire.PRs, wire.Measured}

// signs ends the silence of the sessions of which an app sends steps.
func (s *Server) signs(computer string, batch []wire.Posted) {
	var news []string
	s.mu.Lock()
	for _, p := range batch {
		if h := s.hushed[p.Session]; h != nil && !h.over && h.computer == computer && !slices.Contains(bySelf, p.Event.Kind) {
			h.over = true
			news = append(news, p.Session)
		}
	}
	s.mu.Unlock()
	for _, id := range news {
		s.pushRow(id)
	}
}

// pushHeard needs reports.
func (s *Server) pushHeard() {
	list := s.again
	s.again = nil
	for i, id := range list {
		if !slices.Contains(list[:i], id) {
			s.pushRow(id)
		}
	}
}
