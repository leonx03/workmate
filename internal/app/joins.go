package app

import (
	"context"
	"slices"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// A message that a person sends while the agent has a turn can join that turn. The agent says
// how far it is, and the server hears that as steps: Given is on disk before the agent gets the
// message, and Read ends the wait. Taking it back, and letting the model read it at once, are
// orders of the server. Each gets one answer.

// backIn is how long an agent may take to give a message back. After that it is too late.
const backIn = 10 * time.Second

// may keeps that a message came with Joins, so that the server knows the steps about it.
func (h *held) may(session, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.joins = marks(h.joins, session+id)
}

func (h *held) isGiven(session, id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.given[session+id]
}

func (h *held) gives(session, id string, is bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, here := h.all[session+id]; is && here {
		h.given = marks(h.given, session+id)
	} else {
		delete(h.given, session+id)
	}
}

// halt keeps that a person stopped these messages, as far as they are here.
func (h *held) halt(session string, ids []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range ids {
		if _, is := h.all[session+id]; is {
			h.stops = marks(h.stops, session+id)
		}
	}
}

func (h *held) halted(session, id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.joins[session+id] && h.stops[session+id]
}

func marks(all map[string]bool, key string) map[string]bool {
	if all == nil {
		all = map[string]bool{}
	}
	all[key] = true
	return all
}

// ---- What the agent tells ----

// reaches is told how far a message is that waits. Before an agent gets it, the rules are looked
// at as they are for a turn, because they can have changed since the message came. With an error
// the agent does not get it. That is also so for a message that the server has again: the older
// ones that went back with it come first.
func (a *App) reaches(session, id string, r agent.Reach) error {
	if a.works.comesAgain(session, id) {
		return agent.Refused{Why: errComesAgain}
	}
	if !r.Given {
		a.held.gives(session, id, false)
		return a.record(session, wire.Event{Kind: wire.Got, ID: wire.Has + id, Cuts: r.Cuts, Why: r.Why, At: time.Now().UnixMilli()})
	}
	if turn := a.held.get(session, id); turn != nil && !a.held.isGiven(session, id) {
		w := a.works.get(session)
		turn(&w)
		list := a.rules(w)
		if err := may(list, w); err != nil {
			return agent.Refused{Why: err, Tell: func() { a.refuse(session, id, err.Error()) }}
		} else if strict(list, w) && !w.only {
			return errAnew
		}
	}
	if err := a.record(session, wire.Event{Kind: wire.Given, ID: id, OK: r.Back, Cuts: r.Cuts, Why: r.Why, At: time.Now().UnixMilli()}); err != nil {
		return err
	}
	a.held.gives(session, id, true)
	return nil
}

// isRead is told that the model reads a message in the turn that runs.
func (a *App) isRead(session, id string) {
	a.held.leave(session, id)
	a.record(session, wire.Event{Kind: wire.Read, ID: id, At: time.Now().UnixMilli()})
}

// isBack is told that no model gets a message that a person stopped. Who calls holds what endsBeside needs.
func (a *App) isBack(session, id string) {
	if a.held.halted(session, id) {
		a.stopped(session, id)
	} else {
		go a.stopped(session, id)
	}
}

// stopped tells that of a message that did not begin a turn. If a person stopped it by name, the
// server hears just that. Else it can only hear of a turn that did not begin, and its end.
func (a *App) stopped(session, id string) {
	if a.held.halted(session, id) {
		a.held.leave(session, id)
		a.record(session, wire.Event{Kind: wire.TakeBack, ID: id, OK: true, At: time.Now().UnixMilli()})
		return
	}
	a.endsBeside(session, id, "")
}

// ---- What the server asks ----

// order takes a message back, or lets the model read some at once. The server asks until it has
// the answer, so an order that came before gets no second one.
func (a *App) order(ctx context.Context, c wire.Command) {
	name := c.Type + ":" + c.ID
	a.mu.Lock()
	again := a.taken[c.Session+name]
	a.taken[c.Session+name] = true
	a.mu.Unlock()
	if again || c.ID == "" {
		return
	}
	if c.Type == wire.SendNow {
		next, later := a.works.named(c.Session, c.Only)
		a.works.pending.Go(func() { a.confirm(c.Session, name, a.readsNow(c.Session, c.Only, next, later)) })
		return
	}
	a.works.pending.Go(func() {
		ok := len(c.Only) == 1 && a.givesBack(ctx, c.Session, c.Only[0])
		a.mu.Lock()
		if !ok && len(c.Only) == 1 && !a.taken[c.Session+c.Only[0]] {
			if a.comesAnew(c.Session) {
				// The server has it again. With the next link it either takes it back there, or
				// sends it here, and then this once more.
				delete(a.taken, c.Session+name)
				a.mu.Unlock()
				return
			}
			// That link is there, and the message did not come before this. So no agent has it, and
			// one that comes after all counts as carried out.
			ok, a.taken[c.Session+c.Only[0]] = true, true
		}
		a.mu.Unlock()
		if ctx.Err() == nil { // else the app stops, and the next one gets both again
			a.confirm(c.Session, name, ok)
		}
	})
}

// readsNow lets the model read these messages at once, as soon as an agent has one of them. Another
// message can wait for the end of the turn itself, so this only waits for one if that comes before all
// of these.
func (a *App) readsNow(session string, ids []string, next, later []*halting) bool {
	for _, h := range next {
		<-h.over
	}
	ok := a.opt.Agent.Cut(session, ids...)
	if ok || len(later) == 0 {
		return ok
	}
	for _, h := range later {
		<-h.over
	}
	return a.opt.Agent.Cut(session, ids...)
}

// named gives those of these messages that are still on their way to an agent. Later are the ones
// that have to wait for another message before them.
func (w *works) named(session string, ids []string) (next, later []*halting) {
	w.mu.Lock()
	defer w.mu.Unlock()
	behind := false
	for _, h := range w.halts {
		switch {
		case h.session != session:
		case !slices.Contains(ids, h.message):
			behind = true
		case behind:
			later = append(later, h)
		default:
			next = append(next, h)
		}
	}
	return next, later
}

// givesBack takes back a message that no model read. After a yes none ever does.
func (a *App) givesBack(ctx context.Context, session, id string) (ok bool) {
	if h := a.works.takes(session, id); h != nil {
		if ok = a.works.keeps(h, false); !ok {
			<-h.over
			ok = a.works.keeps(h, false)
		}
	}
	if !ok {
		ctx, cancel := context.WithTimeout(ctx, backIn)
		defer cancel()
		ok = a.opt.Agent.TakeBack(ctx, session, id)
	}
	if ok {
		a.held.leave(session, id)
	}
	return ok
}

// takes wants a message back that is on its way to an agent. One whose turn did not come yet is
// back at once. One that the server has again is not on its way any more.
func (w *works) takes(session, id string) *halting {
	w.mu.Lock()
	defer w.mu.Unlock()
	i := slices.IndexFunc(w.halts, func(h *halting) bool { return h.session == session && h.message == id && !h.again })
	if i < 0 {
		return nil
	}
	h := w.halts[i]
	h.back, h.kept = true, !h.begun
	h.cancel()
	return h
}

// comes reports whether what is prepared can begin now: nobody took it back while it waited.
func (w *works) comes(h *halting) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	h.begun = true
	return !h.kept
}

// keeps reports whether a message was taken back before an agent had it. With ended it surely does not
// go to one any more, so if somebody wants it back they have it.
func (w *works) keeps(h *halting, ended bool) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	h.kept = h.kept || ended && h.back
	return h.kept
}

func (w *works) wants(h *halting) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return h.back
}
