package agent

import (
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/leonx03/workmate/internal/wire"
)

// gauge measures the turns of one agent, from the events that pass by. It
// works the same for every kind of agent, and keeps numbers and names of tools,
// never what was said. Its lock comes after that of the run.
type gauge struct {
	mu      sync.Mutex
	now     func() time.Time // for tests
	t       wire.Turn
	on      bool // a turn is going on
	awake   bool // the agent finished starting
	asks    int  // that are open
	packing bool // it makes a summary
	since   time.Time
	began   time.Time
	tools   map[string]running

	line  time.Time     // the last sign of life in this turn
	wrote bool          // there was one since the last round
	quiet time.Duration // how long there was none, in rounds
}

// silentAfter is how long an agent gives no sign of life before a person hears of
// it. That is a guess: Silent of each turn shows what is normal.
const silentAfter = 10 * time.Minute

// running is a tool that was not finished yet.
type running struct {
	at    time.Time
	asked int64 // what a person had taken by then
	name  string
}

func (g *gauge) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

// tick gives the time that passed to the one who took it. Every moment counts
// once, so the parts add up to the whole turn.
func (g *gauge) tick() time.Time {
	now := g.clock()
	if g.on {
		part := &g.t.Model
		switch {
		case g.asks > 0:
			part = &g.t.Asked
		case !g.awake:
			part = &g.t.Start
		case g.packing:
			part = &g.t.Compact
		case len(g.tools) > 0:
			part = &g.t.Tools
		}
		ms := now.Sub(g.since).Milliseconds()
		*part += ms
		g.since = g.since.Add(time.Duration(ms) * time.Millisecond) // nothing gets lost in rounding
	}
	return now
}

// begin starts a turn. Prep went by before the agent could have the message,
// and queue while it was busy with another one.
func (g *gauge) begin(prep, queue time.Duration, own bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.on, g.packing, g.tools = true, false, map[string]running{}
	g.began = g.clock()
	g.since = g.began
	g.lifeLocked()
	g.t = wire.Turn{Prep: max(prep, 0).Milliseconds(), Queue: max(queue, 0).Milliseconds(), Own: own, Name: g.t.Name, Agent: g.t.Agent}
}

// end returns what the turn took. Took is without the time of a person.
func (g *gauge) end() (t wire.Turn, took int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tick()
	g.on = false
	return g.t, g.t.Start + g.t.Model + g.t.Tools + g.t.Compact
}

// asking says how many questions are open.
func (g *gauge) asking(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tick()
	g.t.Asks += max(n-g.asks, 0)
	g.asks = n
}

// still says how many questions stay open after a turn. They were counted in that.
func (g *gauge) still(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tick()
	g.asks = n
}

// loose says whether something is going on that may leave a change.
func (g *gauge) loose() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, x := range g.tools {
		if !wire.Reads(x.name) {
			return true
		}
	}
	return g.asks > 0
}

// packs says whether a summary is being made.
func (g *gauge) packs() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.on && g.packing
}

// decided counts what the rights of the folder answered.
func (g *gauge) decided(may string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if may == wire.Yes {
		g.t.Allowed++
	} else {
		g.t.Denied++
	}
}

// sign notes the first sign of the model in this turn.
func (g *gauge) sign() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.signLocked(g.tick())
}

// life notes that the agent wrote something, whatever it is.
func (g *gauge) life() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lifeLocked()
}

func (g *gauge) lifeLocked() { g.line, g.wrote, g.quiet = g.clock(), true, 0 }

// round is called each time that so much time went by, and tells since when the
// agent has been silent, if that is too long. The rounds are counted and not the
// clock, so a computer that slept is no silence. While something goes on that can
// take long without a word, it is not silent either.
func (g *gauge) round(d time.Duration, goesOn bool) (since time.Time, silent bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.on || goesOn || g.asks > 0 || g.packing || len(g.tools) > 0 {
		g.lifeLocked()
		return
	}
	if g.wrote { // somewhere in this round
		g.wrote = false
		return
	}
	g.quiet += d
	g.t.Silent = max(g.t.Silent, g.quiet.Milliseconds())
	return g.line, g.quiet >= silentAfter
}

func (g *gauge) signLocked(now time.Time) {
	if g.on && g.t.First == 0 {
		g.t.First = max(now.Sub(g.began).Milliseconds(), 1)
	}
}

// spent adds the tokens of one or more requests. In is all that went in,
// cached what of that the provider still knew.
func (g *gauge) spent(in, cached, out, calls int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.t.In, g.t.Cached, g.t.Out, g.t.Calls = g.t.In+in, g.t.Cached+cached, g.t.Out+out, g.t.Calls+calls
}

// retry notes that the agent asks the model again, after a fault.
func (g *gauge) retry(why string, wait int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.t.Retries++
	g.t.RetryWait += wait
	g.t.Retry = word(why)
}

// who notes which model answers, and which version of the agent asks it.
func (g *gauge) who(model, version string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if model != "" && model[0] != '<' { // Claude Code calls its own messages <synthetic>
		g.t.Name = word(model)
	}
	if version != "" {
		g.t.Agent = word(version)
	}
}

// others tells which models worked beside the one of the session.
func (g *gauge) others(names []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, name := range names {
		g.t.Others = append(g.t.Others, word(name))
	}
}

// word keeps a name short and in one piece, so that nothing else hides in it.
func word(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" .-_:/[]@", r) {
			return r
		}
		return -1
	}, s)
	return cut(s, 80)
}

// see takes an event that goes to the server. A result gets the time that the
// tool took, without the time that a person needed to approve it.
func (g *gauge) see(ev *wire.Event) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.tick()
	switch ev.Kind {
	case wire.Agent:
		g.awake = true
	case wire.Delta, wire.Text:
		g.awake = true
		g.signLocked(now)
	case wire.Tool:
		g.awake = true
		g.signLocked(now)
		if g.on {
			g.tools[ev.ID] = running{now, g.t.Asked, ev.Tool}
		}
	case wire.Result:
		if r, ok := g.tools[ev.ID]; ok {
			ev.MS = max(now.Sub(r.at).Milliseconds()-(g.t.Asked-r.asked), 0)
			delete(g.tools, ev.ID)
		}
	case wire.Compacting:
		g.packing = true
	case wire.Compacted:
		g.packing = false
	}
}
