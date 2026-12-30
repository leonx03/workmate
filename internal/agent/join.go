package agent

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// A message that a person sends while the agent has a turn can join that turn: the model
// reads it after the step that runs, or at once if the person asks for that. Claude Code gets
// it at once, because it can give it back. Codex cannot, so Workmate keeps it until a step ends.
//
// All of this is off until Host.Reach is set. A message that joined has no end of its own.

// Reach says how far a message is that was sent while the agent had a turn.
type Reach struct {
	Given bool   // the agent has it, or gets it now; else it waits here
	Back  bool   // TakeBack can still work
	Cuts  bool   // Cut works
	Why   string // why it waits for the end of the turn, if that is known
}

// Why a message cannot join the turn that runs.
const (
	WaitsModel   = "model"   // it is for another model or effort
	WaitsCommand = "command" // it is a command for the agent itself
	WaitsCompact = "compact" // the turn only makes a summary
	WaitsBehind  = "behind"  // one before it waits
	WaitsOlder   = "older"   // this agent does not tell when it reads a message
	WaitsUpdate  = "update"  // Workmate is about to be updated
)

// longStep is after how long a step of Codex may not end any more before the model goes on:
// Codex gives the word back to it after 10 seconds, and tells nothing of that.
const longStep = 8 * time.Second

// waiting is a message for the turn that runs, which the model did not read yet.
type waiting struct {
	turn
	name string      // what the agent calls it
	has  bool        // the agent has it
	now  bool        // the model has to read it at once
	stop bool        // a person stopped it
	call string      // the request about it that has no answer yet
	back []chan bool // who wants it back
}

// joiner is an agent that can take a message in the middle of a turn. All of it is called
// with the lock of the run held.
type joiner interface {
	can() (why string, ok bool)
	early() bool             // it gets a message at once, because it can give it back
	join(x *waiting) error   // a message is there for the turn that runs
	unjoin(x *waiting) error // asks a message back that it has
	cuts() bool
	cut() error // lets go of its step, and lets the model read all that waits
}

func (h *Host) joins() bool { return h.Reach != nil }

// ---- What the app asks ----

// TakeBack takes a message back that the model did not read yet. After a yes it never
// does. A no says that it was read, or that it is not here (any more). If that is not known in
// time it is a no too, and then the message stays: it is read, or gets a turn of its own.
func (h *Host) TakeBack(ctx context.Context, session, id string) bool {
	r := h.locked(session)
	if r == nil {
		return false
	}
	if i := slices.IndexFunc(r.queue, func(t turn) bool { return id != "" && t.id == id }); i >= 0 {
		r.queue = slices.Delete(r.queue, i, i+1)
		r.turns--
		r.more()
		r.mu.Unlock()
		return true
	}
	x := r.waiter(func(x *waiting) bool { return id != "" && x.id == id })
	p, _ := r.p.(joiner)
	if x == nil || p == nil || x.has && !p.early() {
		r.mu.Unlock()
		return false
	}
	if !x.has {
		r.unwait(x)
		r.mu.Unlock()
		return true
	}
	got := make(chan bool, 1)
	x.back = append(x.back, got)
	if x.call == "" {
		p.unjoin(x) // if this fails the agent is gone, and read says so
	}
	r.mu.Unlock()
	select {
	case ok := <-got:
		return ok
	case <-ctx.Done():
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	x.back = slices.DeleteFunc(x.back, func(c chan bool) bool { return c == got })
	select {
	case ok := <-got: // just now
		return ok
	default:
		return false
	}
}

// Cut lets the model read all that waits for the turn at once. What runs goes on in the
// background if it can, and an open question about it is withdrawn. It says no if none of these
// messages waits for the turn any more, or if this agent cannot do it. Twice is once.
func (h *Host) Cut(session string, ids ...string) bool {
	r := h.locked(session)
	if r == nil {
		return false
	}
	defer r.mu.Unlock()
	p, ok := r.p.(joiner)
	if !ok || !r.cuts() || r.waiter(func(x *waiting) bool { return !x.stop && slices.Contains(ids, x.id) }) == nil {
		return false
	}
	news := false
	for _, x := range r.joined {
		news, x.now = news || !x.now, true
	}
	if !news {
		return true
	}
	r.unasks()
	return p.cut() == nil
}

// cuts reports whether a person can let the model read at once what waits.
func (r *run) cuts() bool {
	p, ok := r.p.(joiner)
	return ok && r.stdin != nil && r.begun && !r.halted && r.host.stage.Load() != holds && p.cuts()
}

// ---- What waits ----

// waiter finds a message that waits for the turn. The caller holds the lock.
func (r *run) waiter(is func(*waiting) bool) *waiting {
	if i := slices.IndexFunc(r.joined, is); i >= 0 {
		return r.joined[i]
	}
	return nil
}

func (r *run) unwait(x *waiting) {
	r.joined = slices.DeleteFunc(r.joined, func(y *waiting) bool { return y == x })
}

// reach tells how far a message is, if that is news.
func (r *run) reach(t *turn, now Reach) error {
	if t.told != nil && *t.told == now {
		return nil
	}
	if err := r.host.Reach(r.session, t.id, now); err != nil {
		return err
	}
	t.told = &now
	return nil
}

// reaches does that for all that waits. The caller holds the lock.
func (r *run) reaches() {
	if !r.host.joins() || r.stdin == nil {
		return
	}
	p, _ := r.p.(joiner)
	for _, x := range r.joined {
		r.reach(&x.turn, Reach{Given: x.has, Back: !x.has || p.early(), Cuts: r.cuts()})
	}
	for i := range r.queue {
		if t := &r.queue[i]; t.joins {
			why, _ := r.fits(t, !behindOne(r.queue[:i]))
			r.reach(t, Reach{Back: true, Why: why})
		}
	}
}

// behindOne reports whether a message is among these. A summary that Workmate itself wants
// is none.
func behindOne(list []turn) bool {
	return slices.ContainsFunc(list, func(t turn) bool { return !t.own })
}

// fits says whether a message can join the turn that runs, or why it waits for the end of
// that. The caller holds the lock.
func (r *run) fits(t *turn, first bool) (why string, ok bool) {
	p, can := r.p.(joiner)
	switch {
	case t.compact || strings.HasPrefix(strings.TrimSpace(t.text), "/"):
		return WaitsCommand, false
	case r.begun && (t.model != r.now.model || t.effort != r.now.effort), t.job != nil && r.unlike(t.job):
		return WaitsModel, false
	case r.host.stage.Load() == holds || !r.begun:
		return WaitsUpdate, false
	case r.now.compact:
		return WaitsCompact, false
	case !first:
		return WaitsBehind, false
	case r.halted || r.now.shut || !can || r.laying != nil: // without the files the agent does not get the message of this turn, and this one joins once they are there
		return "", false
	}
	return p.can()
}

// comes takes a message that came while there is a turn. The caller holds the lock.
func (r *run) comes(t *turn) error {
	why, ok := r.fits(t, !behindOne(r.queue))
	if ok {
		if err := r.join(*t); err != nil {
			return notBegun{err}
		}
		return nil
	}
	if err := r.reach(t, Reach{Back: true, Why: why}); err != nil {
		return notBegun{err}
	}
	r.queue = append(r.queue, *t)
	r.turns++
	return nil
}

// join lets a message wait for the turn that runs. With an error the agent does not get it.
func (r *run) join(t turn) error {
	p := r.p.(joiner)
	x := &waiting{turn: t, name: newName(), has: p.early()}
	if err := r.reach(&x.turn, Reach{Given: x.has, Back: true, Cuts: r.cuts()}); err != nil {
		return err
	}
	r.joined = append(r.joined, x)
	p.join(x) // if this fails, the agent is gone and read says so
	return nil
}

// more lets what waits for the end of the turn join it, as far as that can by now. The
// caller holds the lock.
func (r *run) more() {
	if !r.host.joins() || r.stdin == nil {
		return
	}
	for i := 0; i < len(r.queue); {
		t := r.queue[i]
		if t.own {
			i++
			continue
		}
		if _, ok := r.fits(&t, true); !ok || !t.joins {
			break
		}
		r.queue = slices.Delete(r.queue, i, i+1)
		r.turns--
		if err := r.join(t); err != nil {
			r.denied(t, err)
		}
	}
	r.reaches()
	if c, ok := r.p.(*codex); ok {
		c.slow()
	}
}

// denied takes a message that the app does not let join this turn. It waits for the end of
// that, where Begin is asked, unless the app refuses it for good. Once more in this turn the answer
// would be the same, without an end. The caller holds the lock.
func (r *run) denied(t turn, err error) {
	if no := (Refused{}); errors.As(err, &no) && no.Tell != nil {
		if !r.host.closing.Load() {
			go no.Tell()
		}
		return
	}
	t.joins = false
	r.reach(&t, Reach{Back: true}) // as far as the app can still note that
	r.keepsFor(t)
}

// reads is told that the model reads a message now. It is about the turn from here on, also
// if the agent began that by itself. The caller holds the lock.
func (r *run) reads(x *waiting) {
	r.unwait(x)
	if r.now.id == "" && !r.now.own {
		r.now.id = x.id
	} else {
		r.now.with = append(r.now.with, x.id)
	}
	x.settles(false)
	if r.host.Read != nil {
		r.host.Read(r.session, x.id)
	}
	if x.stop && !r.halted { // the Stop came first
		r.halt()
	}
}

// settles tells who wants a message back whether they have it, and whether somebody does.
func (x *waiting) settles(ok bool) bool {
	list := x.back
	x.back, x.call = nil, ""
	for _, c := range list {
		c <- ok
	}
	return len(list) > 0
}

// returns takes a message that the model surely does not read in this turn. Unless a person
// did not want it any more it gets a turn of its own, before what came after it. The caller
// holds the lock.
func (r *run) returns(x *waiting) {
	r.unwait(x)
	if x.settles(true) {
		return
	}
	if x.stop {
		if r.host.Back != nil {
			r.host.Back(r.session, x.id)
		}
		return
	}
	r.keepsFor(x.turn)
}

// keepsFor gives a message a turn of its own, before what came after it. The caller holds the lock.
func (r *run) keepsFor(t turn) {
	at := slices.IndexFunc(r.queue, func(y turn) bool { return !y.own && y.said.After(t.said) })
	if at < 0 {
		at = len(r.queue)
	}
	r.queue = slices.Insert(r.queue, at, t)
	r.turns++
}

// stops takes a Stop for what waits for the turn and has one of these names. It gives back what
// the agent does not have, and says whether it has others. A Stop without names is only about
// the turn.
func (r *run) stops(only []string) (back []string, has bool) {
	for _, x := range slices.Clone(r.joined) {
		if !slices.Contains(only, x.id) {
			continue
		}
		if x.has {
			x.stop, has = true, true
			continue
		}
		r.unwait(x)
		back = append(back, x.id)
	}
	return back, has
}

// unjoins asks back what a person stopped while the turn goes on.
func (r *run) unjoins() {
	for _, x := range r.joined {
		if p := r.p.(joiner); x.stop && x.call == "" {
			p.unjoin(x)
		}
	}
}

// about reports whether the turn is about one of these messages.
func (t *turn) about(ids []string) bool {
	return slices.Contains(ids, t.id) || slices.ContainsFunc(t.with, func(id string) bool { return slices.Contains(ids, id) })
}

// ---- What goes on beside the turn ----

// notFirst is what a tool of Workmate says that only waited for another one.
const notFirst = "This did not run, because the user sent a message that has to be read first."

// unasks withdraws the questions of the tools of Workmate, when the agent lets go of its
// step. The agent withdraws its own. That of a subagent stays, and so does one in the middle
// of a command, because those go on. The caller holds the lock.
func (r *run) unasks() {
	for id, q := range r.asks {
		x := r.asker(id)
		if q.done == nil && !q.alone || q.within || q.looks || q.helper || x != nil && r.ofHelper(x) {
			continue
		}
		delete(r.asks, id)
		r.host.Emit(r.session, wire.Event{Kind: wire.Answer, ID: id, By: "cancelled"})
		if q.done != nil {
			close(q.done)
		} else if x != nil {
			if x.ask = ""; x.begin != nil {
				x.begins(&Reply{Text: notFirst})
			}
		}
	}
	r.asksChanged()
}

// stepOf gives the step that a request of Claude Code is about.
func stepOf(raw []byte) string {
	var l struct {
		Request struct {
			ToolID  string `json:"tool_use_id"`
			Message struct {
				Params struct {
					Meta struct {
						Use string `json:"claudecode/toolUseId"`
					} `json:"_meta"`
				} `json:"params"`
			} `json:"message"`
		} `json:"request"`
	}
	json.Unmarshal(raw, &l)
	if l.Request.ToolID != "" {
		return l.Request.ToolID
	}
	return l.Request.Message.Params.Meta.Use
}

// ofHelper reports whether a subagent uses this tool.
func (r *run) ofHelper(x *request) bool {
	s := r.pause.steps[stepOf(x.line)]
	return s != nil && s.outer != ""
}

// helperAsks gives the step that began the subagent whose tool asks this, or nothing if the agent
// itself asks. A question that does not say which use of a tool it is of, is of a subagent if each
// tool of the agent itself has its question already.
func (r *run) helperAsks(use string) string {
	if s := r.pause.steps[use]; s != nil {
		return s.outer
	}
	own, helps := 0, ""
	for i := range r.under {
		if x := &r.under[i]; x.begin != nil || x.over {
			continue
		} else if r.ofHelper(x) {
			helps = r.pause.steps[stepOf(x.line)].outer
		} else {
			own++
		}
	}
	for _, q := range r.asks {
		if q.done != nil && !q.within && !q.helper {
			own--
		}
	}
	if own > 0 {
		return ""
	}
	return helps
}

// helped reports whether a subagent goes on beside the conversation.
func (r *run) helped() bool {
	for _, t := range r.pause.tasks {
		if t.behind && t.kind == wire.StepHelper {
			return true
		}
	}
	return false
}

// apart reports whether a helper goes on beside the conversation, or one around it.
func (p *pausing) apart(t *task) bool {
	for n := 0; t != nil && n < 20; n++ { // what the agent says could go round
		if t.behind {
			return true
		}
		t = p.tasks[t.parent]
	}
	return false
}

// stays reports whether a step is of such a helper.
func (p *pausing) stays(x *step) bool {
	if x == nil {
		return false
	}
	t := p.tasks[x.helper]
	for _, y := range p.tasks {
		if t == nil && x.parent != "" && y.use == x.parent {
			t = y
		}
	}
	return p.apart(t)
}

// aside keeps what is of a subagent that goes on after the turn out of what is forgotten
// with that. The caller holds the lock.
func (r *run) aside(forget func()) {
	if !r.host.joins() || r.halted {
		forget()
		return
	}
	p := &r.pause
	of := func(line []byte) bool { return p.stays(p.steps[stepOf(line)]) }
	asks := pick(r.asks, func(id string, q question) bool {
		switch x := r.asker(id); {
		case q.within: // the server closes it with the turn
			return false
		case x != nil:
			return of(x.line)
		case q.done != nil:
			return q.helper && r.helped()
		}
		return p.stays(p.steps[q.step])
	})
	var under []request
	r.under = slices.DeleteFunc(r.under, func(x request) bool {
		if of(x.line) {
			under = append(under, x)
			return true
		}
		return false
	})
	var held []later
	for _, x := range p.later {
		if of(x.line) {
			held = append(held, x)
		}
	}
	tasks := pick(p.tasks, func(_ string, t *task) bool { return p.apart(t) })
	steps := pick(p.steps, func(_ string, x *step) bool { return (&pausing{tasks: tasks}).stays(x) })
	forget()
	r.asks = putBack(r.asks, asks)
	r.under = append(under, r.under...)
	p.later = append(p.later, held...)
	p.tasks, p.steps = putBack(p.tasks, tasks), putBack(p.steps, steps)
	r.gauge.still(r.waitsForPerson())
}

// stillAsks names the questions that are open. After the end of a turn all of those are of subagents.
func (r *run) stillAsks() []string { return slices.Sorted(maps.Keys(r.asks)) }

// Asking lists the sessions without a turn in which a subagent still waits for a person.
func (h *Host) Asking() (out []string) {
	for _, r := range h.runs() {
		r.mu.Lock()
		if r.turns == 0 && len(r.asks) > 0 {
			out = append(out, r.session)
		}
		r.mu.Unlock()
	}
	return out
}

// Open gives tell the questions of a session that are open. None comes or goes until it returns.
// It may not call the Host.
func (h *Host) Open(session string, tell func(asks []string)) {
	r := h.locked(session)
	if r == nil {
		tell(nil)
		return
	}
	defer r.mu.Unlock()
	tell(r.stillAsks())
}

// pick takes some out of a map.
func pick[T any](from map[string]T, some func(string, T) bool) map[string]T {
	out := map[string]T{}
	for k, v := range from {
		if some(k, v) {
			out[k] = v
		}
	}
	maps.DeleteFunc(from, func(k string, _ T) bool { _, is := out[k]; return is })
	return out
}

// putBack is the way back.
func putBack[T any](to, from map[string]T) map[string]T {
	if len(from) == 0 {
		return to
	}
	if to == nil {
		to = map[string]T{}
	}
	maps.Copy(to, from)
	return to
}

// goes notes since when a step runs. The caller holds the lock.
func (r *run) goes(x *step) {
	if !r.host.joins() {
		return
	}
	x.ran = time.Now()
	if c, ok := r.p.(*codex); ok {
		c.slow()
	}
}

// ---- Claude Code ----

const (
	unjoin  = "cancel_async_message"
	sendNow = "interrupt_send_now_v1" // what Claude Code calls that it can do this
)

func (c *claude) early() bool { return true }
func (c *claude) cuts() bool  { return c.now }

func (c *claude) can() (why string, ok bool) {
	if !c.tells && c.older {
		return WaitsOlder, false
	}
	return "", c.tells
}

// message is a line with what a person sent. Without its origin Claude Code would end
// the step that runs, when it has to let go of that.
func (c *claude) message(name, text string) map[string]any {
	m := map[string]any{"type": "user", "uuid": name, "message": map[string]any{"role": "user", "content": text}}
	if c.r.host.joins() {
		m["origin"] = map[string]any{"kind": "human"}
	}
	return m
}

func (c *claude) join(x *waiting) error { return c.r.sendLocked(c.message(x.name, x.text)) }

func (c *claude) unjoin(x *waiting) error {
	x.call = unjoin + newName()
	return c.r.sendLocked(map[string]any{"type": "control_request", "request_id": x.call, "request": map[string]any{"subtype": unjoin, "message_uuid": x.name}})
}

func (c *claude) cut() error {
	x := c.r.waiter(func(x *waiting) bool { return !x.stop })
	return c.control(map[string]any{"subtype": "interrupt", "send_now": true, "message_uuid": x.name})
}

// greets takes what Claude Code says at the begin of a turn: what it can do.
func (c *claude) greets(l line) {
	r := c.r
	if !r.host.joins() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c.older, c.now = !c.tells, slices.Contains(l.Can, sendNow)
	r.more()
}

// lives takes how far Claude Code is with a message.
func (c *claude) lives(l line, emit func(wire.Event)) {
	r := c.r
	r.mu.Lock()
	news, ends := !c.tells, false
	if c.tells = true; l.About == c.sent && l.State != "queued" {
		// After a Stop that came before it began with the message no result comes.
		if l.State == "cancelled" && !c.began && !c.first && r.begun && r.host.joins() {
			if c.over, c.problem = true, ""; len(r.joined) == 0 {
				c.over, r.now.shut, ends = false, true, true
			}
		}
		c.began = true
	} else if x := r.waiter(func(x *waiting) bool { return x.name == l.About }); x != nil {
		switch l.State {
		case "started", "completed":
			c.over = false
			r.reads(x)
		case "cancelled":
			if r.returns(x); c.over && len(r.joined) == 0 {
				c.over, r.now.shut, ends = false, true, true
			} else {
				r.more()
			}
		}
	}
	if news {
		r.more()
	}
	problem := c.problem
	r.mu.Unlock()
	if ends {
		c.ended(problem, emit)
	}
}

// late takes the answer to a request about a message, if that did not work.
func (c *claude) late(l line) {
	r, id := c.r, l.Response.ID
	var got struct {
		Cancelled bool `json:"cancelled"`
	}
	json.Unmarshal(l.Response.Response, &got)
	r.mu.Lock()
	defer r.mu.Unlock()
	if strings.HasPrefix(id, unjoin) && !got.Cancelled {
		if x := r.waiter(func(x *waiting) bool { return x.call == id }); x != nil {
			x.settles(false) // it is read, or was already
		}
	} else if strings.HasPrefix(id, "interrupt") && l.Response.Subtype == "error" {
		for _, x := range r.joined {
			x.now = false
		}
	}
}

// goesOn reports whether the turn does not end yet, although Claude Code says so: it has a
// message that it did not read, and begins with that by itself. Otherwise no message joins
// this turn any more.
func (c *claude) goesOn(problem string) bool {
	r := c.r
	if !r.host.joins() {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.joined) == 0 {
		c.over, r.now.shut = false, true
		return false
	}
	c.over, c.problem = true, problem
	return true
}

// letsGo reports whether the turn broke off so that the model reads a message at once.
func (c *claude) letsGo() bool {
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	return c.r.waiter(func(x *waiting) bool { return x.now }) != nil
}

// forgets forgets which tools the server heard of, but not those of a subagent that goes on.
func (c *claude) forgets() {
	r := c.r
	r.mu.Lock()
	defer r.mu.Unlock()
	maps.DeleteFunc(c.shown, func(id string, _ bool) bool { return !r.host.joins() || !r.pause.stays(r.pause.steps[id]) })
}

// ---- Codex ----

// How far a Send now is in Codex.
const (
	cutNone  = iota
	cutWants // its turn has to begin first, with its own message
	cutAsked
)

// goOn is what Codex gets if it read the message just before its turn was cut off for that.
const goOn = "Go on with the last message of the user. Workmate broke your turn off for it, just when you had read it."

// cutShort is the result of a step that Codex cannot let go of.
const cutShort = "This was cut off, because the user sent a message that had to be read at once. It can be done in part."

const goesBehind = "This goes on in the background, because the user sent a message that had to be read at once."

func (c *codex) early() bool           { return false }
func (c *codex) cuts() bool            { return true }
func (c *codex) unjoin(*waiting) error { return nil } // nor can it be asked
func (c *codex) join(*waiting) error   { c.slow(); return nil }

// can goes by the first message of a turn. A Codex that does not say which one it read would never
// confirm one that joined, and then that would be carried out twice.
func (c *codex) can() (why string, ok bool) {
	if c.older {
		return WaitsOlder, false
	}
	return "", c.names
}

// named takes whether Codex says which message it reads. The caller holds the lock.
func (c *codex) named(does bool) {
	if c.names || !does && c.older {
		return
	}
	c.names, c.older = does, !does
	c.r.more()
}

func (c *codex) cut() error {
	if c.cutting == cutNone {
		c.cutting = cutWants
	}
	return c.lets()
}

// lets breaks off the turn for a Send now. Before its begin Codex refuses that, and before
// its own message is there that could be lost.
func (c *codex) lets() error {
	if c.cutting != cutWants || c.turn == "" || c.open != "" {
		return nil
	}
	c.cutting = cutAsked
	return c.interrupt()
}

// input is a message as Codex wants it.
func input(t turn) []any {
	list := []any{map[string]any{"type": "text", "text": t.text}}
	for _, url := range t.images {
		list = append(list, map[string]any{"type": "image", "url": url})
	}
	return list
}

// slow gives Codex what waits, if the step that runs may not end before the model goes on.
// If that can still come, it looks again then. The caller holds the lock.
func (c *codex) slow() {
	r := c.r
	if r.stdin == nil || r.waiter(func(x *waiting) bool { return !x.has }) == nil {
		return
	}
	var last time.Time // the model goes on after the last one
	for _, x := range r.pause.steps {
		if x.state == stepGoes && !x.moved && x.ran.After(last) && !x.since.Before(r.began) {
			last = x.ran
		}
	}
	if last.IsZero() {
		return
	}
	if wait := longStep - time.Since(last); wait > 0 {
		time.AfterFunc(wait, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			c.slow()
		})
		return
	}
	c.steers()
}

// steers gives Codex all that waits, for the next request to the model. The caller holds
// the lock.
func (c *codex) steers() {
	r := c.r
	if c.turn == "" || c.cutting != cutNone || r.halted || r.host.stage.Load() == holds {
		return
	}
	for _, x := range c.gives() {
		ask := c.asks("turn/steer", map[string]any{"threadId": c.thread, "expectedTurnId": c.turn, "clientUserMessageId": x.name, "input": input(x.turn)})
		x.call = string(ask.ID)
		r.sendLocked(ask)
	}
}

// gives tells of all that waits here that Codex gets it now, and lists it. What the app does
// not want to be given any more is not in it.
func (c *codex) gives() (list []*waiting) {
	r := c.r
	behind := false
	for _, x := range slices.Clone(r.joined) {
		if x.has {
			continue
		}
		if behind { // one before it waits
			r.unwait(x)
			r.keepsFor(x.turn)
			continue
		}
		if err := r.reach(&x.turn, Reach{Given: true, Cuts: r.cuts()}); err != nil {
			n := len(r.queue)
			r.unwait(x)
			r.denied(x.turn, err)
			behind = len(r.queue) > n
			continue
		}
		x.has = true
		list = append(list, x)
	}
	if behind {
		r.reaches()
	}
	return list
}

// steered takes the answer to that. Codex refuses it if the turn ended just before.
func (c *codex) steered(call string) {
	r := c.r
	if x := r.waiter(func(x *waiting) bool { return x.call == call }); x != nil {
		x.has, x.call = false, ""
		r.reaches()
	}
}

// uncut is told that Codex did not break its turn off. If that ended just before, its end
// comes, and it is as if it did.
func (c *codex) uncut() {
	if c.cutting != cutAsked || c.turn == "" {
		return
	}
	c.cutting = cutNone
	for _, x := range c.r.joined {
		x.now = false
	}
}

// follows takes an item of the conversation itself. A message in it was read. After a step
// Codex asks the model again, so that is when it gets what waits.
func (c *codex) follows(i codexItem, done bool) {
	r := c.r
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case done && slices.Contains([]string{"commandExecution", "fileChange", "mcpToolCall", "dynamicToolCall", "webSearch", "imageView"}, i.Type):
		c.steers()
	case done:
	case i.Type != "userMessage":
		if c.open != "" {
			c.named(false)
		}
		c.open = "" // this comes after it, also in a Codex that does not name it
		c.lets()
	default:
		c.named(i.Client != "")
		if c.open == i.Client {
			c.open = ""
		}
		for _, x := range slices.Clone(r.joined) {
			if x.has && x.name == i.Client {
				r.reads(x)
			}
		}
		if c.cutting == cutWants && len(r.joined) == 0 {
			c.cutting = cutNone
		}
		c.lets()
	}
}

// goesOn begins again after a turn of Codex that ended for a Send now, with all that the
// model did not read. For a person that is still the same turn. Off says that Codex broke it
// off, and broke that this was for a Send now.
func (c *codex) goesOn(off bool, emit func(wire.Event)) (goes, broke bool) {
	r := c.r
	r.mu.Lock()
	was := c.cutting
	c.cutting, c.open = cutNone, ""
	broke = off && was == cutAsked
	if was != cutNone {
		for _, x := range slices.Clone(r.joined) {
			if x.stop { // else Codex would get it once more
				r.returns(x)
			}
		}
	}
	if was == cutNone || r.halted || r.host.stage.Load() == holds || len(r.joined) == 0 && !broke {
		r.mu.Unlock()
		return false, broke
	}
	var behind, short []string
	for id, x := range r.pause.steps {
		if x.state != stepGoes || x.moved || strings.HasPrefix(x.tool, ownTools) || x.since.Before(r.began) {
			continue
		}
		if x.tool == "Command" {
			x.moved = true
			behind = append(behind, id)
		} else {
			short = append(short, id)
		}
	}
	r.mu.Unlock()
	slices.Sort(behind)
	slices.Sort(short)
	for _, id := range behind {
		r.tell(wire.Event{Kind: wire.Result, ID: id, OK: true, Text: goesBehind, Behind: true}) // not emit: its end still comes
	}
	for _, id := range short {
		emit(wire.Event{Kind: wire.Result, ID: id, Text: cutShort})
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.halted { // just now
		return false, broke
	}
	c.gives()
	name, all := newName(), []any{}
	for _, x := range r.joined {
		x.name, x.call = name, ""
		all = append(all, input(x.turn)...)
	}
	if len(all) == 0 {
		all = input(turn{text: goOn})
	}
	r.sendLocked(c.starts(name, all, r.now.model, r.now.effort)) // if this fails, the agent is gone and read says so
	return true, broke
}

// starts is the request for a turn.
func (c *codex) starts(name string, input []any, model, effort string) rpc {
	p := map[string]any{"threadId": c.thread, "input": input}
	if c.r.host.joins() {
		c.open, p["clientUserMessageId"] = name, name
	}
	if model != "" {
		c.r.gauge.who(model, "")
		p["model"] = model
	}
	if effort != "" {
		p["effort"] = effort
	}
	return c.asks("turn/start", p)
}

// endMoved lets the commands end that Send now put in the background in this turn, once a
// person stops it. It reports whether there are any.
func (c *codex) endMoved() bool {
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	if !c.r.halted {
		return false
	}
	for id, x := range c.r.pause.steps {
		if x.moved && !x.since.Before(c.r.began) {
			if c.ends == nil {
				c.ends = map[string]bool{}
			}
			c.ends[id] = true
		}
	}
	return len(c.ends) > 0
}
