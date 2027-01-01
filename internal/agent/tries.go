package agent

import (
	"cmp"
	"context"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// How often could a session at work be let go within 15 seconds, in ordinary use? This
// takes a try now and then, and only looks: it stops, holds and starts nothing. It goes
// away again once #254 is decided. docs/plan.md says what is kept of it.

const (
	trySoon  = 15 * time.Second     // how long letting go may wait
	tryAgain = 5 * time.Millisecond // between two looks, as in letGo
	tryEach  = 10 * time.Minute     // of work, on average between two tries of one session
	tryRound = 10 * time.Second     // on average between two moments at which some may be tried
)

// Kinds of what keeps a session from being let go.
const (
	TrySummary  = "summary"
	TryTool     = "tool" // of Workmate
	TryQuestion = "question"
	TryOther    = "other" // such as a start or a stop
)

// Tried is what came of one try.
type Tried struct {
	At      time.Time // when it began
	Agent   string    // wire.Claude or wire.OpenAI
	Waiting bool      // at the first look the session did nothing but wait for a person
	Waited  bool      // it was not quiet at the first look
	Held    string    // the kind of what still held it at the end, or nothing if it could be let go
}

// tryKinds has the kind of each reason that quiet gives.
var tryKinds = map[string]string{
	notSummary: TrySummary, notGiven: TrySummary, // that is the last part of one
	notTool: TryTool,
	notLook: TryQuestion, notBeside: TryQuestion, notWithin: TryQuestion, notAlike: TryQuestion, notWords: TryQuestion,
	notSent: TryOther, notKind: TryOther, notBox: TryOther, notThere: TryOther, notReady: TryOther, notHeld: TryOther, notHalted: TryOther, notNamed: TryOther, notBack: TryOther,
}

// TryNowAndThen takes those tries until ctx ends. Each moment that a session works has the
// same chance, because the moments come without a look at any session. Only a session that
// may be counted is looked at, and that has to be so before and after.
func (h *Host) TryNowAndThen(ctx context.Context, may func(session string) bool, count func(Tried)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(rand.ExpFloat64() * float64(tryRound))):
		}
		h.mu.Lock()
		all := slices.Collect(maps.Values(h.all))
		h.mu.Unlock()
		for _, r := range all {
			if rand.Float64() < float64(tryRound)/float64(tryEach) {
				go r.try(ctx, may, count)
			}
		}
	}
}

func (r *run) try(ctx context.Context, may func(string) bool, count func(Tried)) {
	defer func() { recover() }() // a mistake in the counting may not end the app, and so all work
	if r.box != nil || r.account.Kind != wire.Claude && r.account.Kind != wire.OpenAI || !may(r.session) {
		return
	}
	t, works := r.tried(ctx)
	if works && may(r.session) && ctx.Err() == nil && !r.host.closing.Load() {
		count(t)
	}
}

// tried looks until the session is quiet or the time is over. It says no if the session
// did not work at the first look, or if no look got the locks: then nobody knows.
func (r *run) tried(ctx context.Context) (t Tried, works bool) {
	t = Tried{At: time.Now(), Agent: r.account.Kind}
	held := ""
	for end := t.At.Add(trySoon); ctx.Err() == nil; time.Sleep(tryAgain) {
		if x, ok := r.glance(); ok {
			if held == "" {
				if t.Waiting = x.waiting; !x.works {
					return t, false
				}
			}
			if x.why == "" {
				return t, true
			}
			t.Waited, held = true, cmp.Or(tryKinds[x.why], TryOther)
		}
		if !time.Now().Before(end) {
			t.Held = held
			return t, held != ""
		}
	}
	return t, false
}

// glance asks quiet, under the same locks as letGo. It never waits for one, so it stands
// in nobody's way: if one is taken it sees nothing, and the next look comes soon.
func (r *run) glance() (x sight, ok bool) {
	h := r.host
	if !r.work.TryLock() {
		return x, false
	}
	defer r.work.Unlock()
	if !h.mu.TryLock() {
		return x, false
	}
	defer h.mu.Unlock()
	if !r.mu.TryLock() {
		return x, false
	}
	defer r.mu.Unlock()
	if x.why = notThere; h.all[r.session] == r {
		x.why = r.quiet()
	}
	x.works, x.waiting = r.turns > 0, r.onlyWaits()
	return x, true
}

// sight is a session at one look.
type sight struct {
	why            string // it is not quiet
	works, waiting bool   // waiting: it does nothing but wait for a person
}

// onlyWaits reports whether a question is open and nothing runs beside it: no step,
// command, helper or tool of Workmate. The helper that asks waits too, and so do the ones
// around it. The caller holds the lock.
func (r *run) onlyWaits() bool {
	p := &r.pause
	if !r.begun || r.halted || r.now.compact || r.gauge.packs() || p.left != nil && !p.left.let {
		return false
	}
	open, tools := 0, 0
	around := map[string]bool{} // by the names of the helpers, and of the steps that began them
	for _, q := range r.asks {
		switch {
		case q.looks, q.within: // it has its answer, or a command that runs asks it
			return false
		case q.got != nil:
			continue
		case q.done != nil || q.alone:
			tools++
		}
		open++
		x := p.steps[q.step]
		if x == nil {
			continue
		}
		around[x.parent], around[x.outer] = true, true
		t := p.tasks[x.helper]
		for _, y := range p.tasks {
			if t == nil && x.parent != "" && y.use == x.parent {
				t = y
			}
		}
		for n := 0; t != nil && n < 20; n++ { // as in outer
			around[t.id], around[t.use] = true, true
			if t.behind { // the conversation goes on without it
				return false
			}
			t = p.tasks[t.parent]
		}
	}
	if open == 0 || len(r.under) > tools+p.idles {
		return false
	}
	for _, x := range p.steps {
		if x.state == stepGoes && !around[x.id] && !strings.HasPrefix(x.tool, ownTools) { // those are in under
			return false
		}
	}
	for _, t := range p.tasks {
		if !around[t.id] {
			return false
		}
	}
	return true
}
