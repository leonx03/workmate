package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// After a summary of its conversation an agent gets again what was asked of it, also in the
// middle of a turn. Host.GiveBack makes the text at that moment. Nothing here waits for it but
// Claude Code itself, and that for a moment only: the turn goes on without it, and gets it later.

const (
	giveTime  = 3 * time.Second  // the most that an agent waits for it
	giveEvery = 10 * time.Second // how often it is asked for again, as long as there is a turn
	hookTime  = 30               // seconds, after which Claude Code goes on if this app went away

	afterSummary = "after a summary" // the name of that hook
	injectItems  = "thread/inject_items"
	itsMessage   = "---\n\nThe message:\n\n" // as notes.News ends
	refusedIt    = "Codex did not take it; it goes along with the next message"
)

// Again is what an agent gets again. An empty text is nothing to give.
type Again struct {
	Text string
	More int    // as in wire.GaveBack
	From string // the same

	n    int  // the summary that it is for
	told bool // the line about it is there
}

// giving is how far a run is with that. The lock of the run guards it.
type giving struct {
	n    int               // how many summaries this run saw
	open bool              // it is asked for the first time after the last one
	has  bool              // the agent got it since the last one
	late *Again            // it came late, or was refused, and waits for the next step or message
	sent map[string]*Again // by request: what Codex did not say yet that it took
	hush bool              // the summary itself was not told yet
	told []wire.Event      // what comes behind that
}

// busy reports whether nobody could say now what the agent got.
func (g *giving) busy() bool { return g.open || g.hush || len(g.sent) > 0 }

// shortened begins after a summary. The first text goes to first, with the lock held; that gets
// nothing if there is none in time. Hush says that the summary was not told yet.
func (r *run) shortened(hush bool, first func(*Again)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g := &r.given
	g.n++
	g.open, g.has, g.late, g.hush, g.told = true, false, nil, hush, nil
	go r.giveBack(g.n, first)
}

// giveBack asks for the text until the agent can have it, there is none, or the turn is over.
// Then the server sees that it is missing, and sends it with the next message.
func (r *run) giveBack(n int, first func(*Again)) {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), cmp.Or(r.host.GiveTime, giveTime))
		x, err := r.host.GiveBack(ctx, r.session)
		cancel()
		x.n = n
		r.mu.Lock()
		g := &r.given
		switch {
		case g.n != n || g.has || r.stdin == nil: // another summary, or it went with a message
			err = nil
			if first != nil {
				first(nil)
			}
		case first != nil && (err != nil || x.Text == ""):
			if first(nil); err != nil {
				r.tellGiven(wire.Event{Why: whyNot(err)})
			}
		case err != nil || x.Text == "":
		case first != nil:
			first(&x)
		default:
			r.givesLate(&x)
		}
		if first = nil; g.n == n {
			g.open = false
		}
		r.mu.Unlock()
		if err == nil {
			return
		}
		select {
		case <-r.gone:
			return
		case <-time.After(cmp.Or(r.host.GiveEvery, giveEvery)):
		}
		r.mu.Lock()
		goes := g.n == n && !g.has && r.turns > 0 && r.stdin != nil
		r.mu.Unlock()
		if !goes {
			return
		}
	}
}

func whyNot(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf("the server did not answer within %d seconds", giveTime/time.Second)
	}
	return strings.TrimSuffix(err.Error(), ".")
}

// givesLate is for a text that came after the agent went on. The caller holds the lock.
func (r *run) givesLate(x *Again) {
	if c, ok := r.p.(*codex); ok {
		c.inject(x)
		return
	}
	r.given.late = x // Claude Code lets a hook tell it at the next step
}

// got is told that the agent has this now. The caller holds the lock.
func (r *run) got(x *Again) {
	if x.n == r.given.n {
		r.given.has, r.given.late = true, nil
	}
	if !x.told {
		x.told = true
		r.tellGiven(wire.Event{OK: true, Text: x.Text, More: x.More, From: x.From})
	}
}

// tellGiven writes the line about it, behind that of the summary. The caller holds the lock.
func (r *run) tellGiven(ev wire.Event) {
	ev.Kind = wire.GaveBack
	if r.given.hush {
		r.given.told = append(r.given.told, ev)
		return
	}
	r.emit(ev)
}

// packed is called once a summary was told, or why there is none.
func (r *run) packed(ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g := &r.given
	if !g.hush {
		return
	}
	told := g.told
	g.hush, g.told = false, nil
	if !ok { // the conversation is as it was
		g.n++
		g.open, g.late = false, nil
		return
	}
	for _, ev := range told {
		r.emit(ev)
	}
}

// before gives what the agent still has to get again, to stand before a message, or nothing. The
// message brings it if the server saw that it was missing. The caller holds the lock.
func (r *run) before(t *turn) string {
	x := r.given.late
	if t.job != nil && t.job.Again != nil && t.job.History == "" {
		x = t.job.Again
		x.n = r.given.n
	}
	if x == nil || x.Text == "" || r.given.has || t.compact || strings.HasPrefix(strings.TrimSpace(t.text), "/") { // a command stands alone
		return ""
	}
	if t.job != nil {
		t.job.Again = x // for a new agent, if this one ends before it has the message
	}
	r.got(x)
	return x.Text + "\n\n"
}

// ---- Claude Code ----

// shortened answers the hook that comes between a summary and the first request after it.
func (c *claude) shortened(l line) {
	var in struct {
		Agent string `json:"agent_id"`
	}
	answer := func(x *Again) {
		out := map[string]any{}
		if x != nil {
			out["hookSpecificOutput"] = map[string]any{"hookEventName": "SessionStart", "additionalContext": x.Text}
		}
		err := c.r.sendLocked(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "success", "request_id": l.RequestID, "response": out}})
		if x != nil && err == nil {
			c.r.got(x)
		}
	}
	if json.Unmarshal(l.Request.Input, &in); in.Agent != "" || c.r.host.GiveBack == nil { // of a helper it is not the conversation
		c.r.mu.Lock()
		defer c.r.mu.Unlock()
		answer(nil)
		return
	}
	c.r.shortened(c.r.gauge.packs(), answer)
}

// ---- Codex ----

// shortened gives it at once. A turn that runs has it one request later.
func (c *codex) shortened() {
	if c.r.host.GiveBack != nil {
		c.r.shortened(false, func(x *Again) {
			if x != nil {
				c.inject(x)
			}
		})
	}
}

// inject puts it in the conversation, as a message that falls away at the next summary. One of the
// user would stay. The caller holds the lock.
func (c *codex) inject(x *Again) {
	if c.call(injectItems, map[string]any{"threadId": c.thread, "items": []any{map[string]any{"type": "message", "role": "developer",
		"content": []any{map[string]any{"type": "input_text", "text": x.Text}}}}}) != nil {
		return
	}
	g := &c.r.given
	if g.sent == nil {
		g.sent = map[string]*Again{}
	}
	g.has, g.sent[fmt.Sprint(c.n)] = true, x // so that no message brings it too
}

// injected takes the answer to that. The caller holds the lock.
func (c *codex) injected(call string, ok bool) {
	g := &c.r.given
	x := g.sent[call]
	delete(g.sent, call)
	switch {
	case x == nil:
	case ok:
		c.r.got(x)
	case x.n == g.n:
		g.has, g.late = false, x
		c.r.tellGiven(wire.Event{Why: refusedIt})
	}
}
