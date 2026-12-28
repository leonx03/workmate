package agent

import (
	"cmp"
	"context"
	"maps"
	"math/rand/v2"
	"slices"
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
	At     time.Time // when it began
	Agent  string    // wire.Claude or wire.OpenAI
	Waited bool      // it was not quiet at the first look
	Held   string    // the kind of what still held it at the end, or nothing if it could be let go
}

// tryKinds has the kind of each reason that quiet gives.
var tryKinds = map[string]string{
	notSummary: TrySummary, notTool: TryTool,
	notLook: TryQuestion, notBeside: TryQuestion, notWithin: TryQuestion, notAlike: TryQuestion, notWords: TryQuestion,
	notSent: TryOther, notKind: TryOther, notBox: TryOther, notThere: TryOther, notReady: TryOther, notHeld: TryOther, notHalted: TryOther, notNamed: TryOther,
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
// did not work at the first look.
func (r *run) tried(ctx context.Context) (t Tried, works bool) {
	t = Tried{At: time.Now(), Agent: r.account.Kind}
	held := ""
	for end := t.At.Add(trySoon); ctx.Err() == nil; time.Sleep(tryAgain) {
		if why, works, seen := r.glance(); seen {
			if held == "" && !works {
				return t, false
			}
			if why == "" {
				return t, true
			}
			t.Waited, held = true, cmp.Or(tryKinds[why], TryOther)
		}
		if !time.Now().Before(end) {
			t.Waited, t.Held = true, cmp.Or(held, TryOther) // without a look, one line was handled all that time
			return t, true
		}
	}
	return t, false
}

// glance asks quiet, under the same locks as letGo. It never waits for one, so it stands
// in nobody's way: if one is taken it sees nothing, and the next look comes soon.
func (r *run) glance() (why string, works, seen bool) {
	h := r.host
	if !r.work.TryLock() {
		return "", false, false
	}
	defer r.work.Unlock()
	if !h.mu.TryLock() {
		return "", false, false
	}
	defer h.mu.Unlock()
	if !r.mu.TryLock() {
		return "", false, false
	}
	defer r.mu.Unlock()
	if why = notThere; h.all[r.session] == r {
		why = r.quiet()
	}
	return why, r.turns > 0, true
}
