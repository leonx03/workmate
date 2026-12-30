package app

import (
	"cmp"
	"slices"
	"sort"
	"time"

	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/wire"
)

// Reasons why a task on the desktop waits or stops. What is kept says no more than
// these words and the time, because all else can tell what somebody does.
const (
	haltAsked     = "question"    // for a yes, before it begins
	haltTaken     = "taken"       // another session has the desktop, or took it over
	haltCard      = "card"        // for a click at the computer
	haltExpired   = "expired"     // nobody clicked there in time
	haltCalledOff = "called-off"  // DeskDive ended the step that waited there
	haltPerson    = "person"      // somebody used the mouse or keyboard
	haltStuck     = "unchanged"   // the last steps changed nothing
	haltFront     = "window"      // another window came to the front
	haltBehind    = "behind"      // the program did not come to the front
	haltSilent    = "no-answer"   // of DeskDive
	haltServer    = "server"      // the connection broke, or was gone for too long
	haltTime      = "time"        // the approved time was over
	haltStopped   = "stopped"     // by a person
	haltRight     = "not-allowed" // any more
)

// haltOf is the reason for each state in which DeskDive waits.
var haltOf = map[string]string{desk.Reviewing: haltCard, desk.Expired: haltExpired, desk.CalledOff: haltCalledOff, desk.Paused: haltPerson, desk.Stuck: haltStuck}

// halt is one time that a task waited or stopped.
type halt struct {
	At   int64  `json:"at"`
	Why  string `json:"why"`
	Took int64  `json:"took,omitempty"` // milliseconds that it waited
	End  bool   `json:"end,omitempty"`  // the task ended by it
}

func (h halt) when() int64 { return h.At }

// halts keeps those.
type halts struct{ filed[halt] }

// waited keeps a wait that is over.
func (h *halts) waited(why string, since time.Time, end bool) {
	h.add(halt{At: since.UnixMilli(), Why: why, Took: time.Since(since).Milliseconds(), End: end})
}

// counts says that a task waits from now on, for another reason than before; empty is
// that it goes on. The caller holds the lock for calls.
func (a *App) counts(t *task, why string) {
	if t.waits != "" {
		a.halts.waited(t.waits, t.since, false)
	}
	t.waits, t.since = why, time.Now()
}

// countEnd keeps why a task ended, unless its agent was ready or the turn was over.
func (a *App) countEnd(state, why string) {
	reason := ""
	switch {
	case state == wire.DeskOver:
		reason = haltTime
	case why == stoppedBy:
		reason = haltStopped
	case why == tookOver:
		reason = haltTaken
	case why == a.lonely():
		reason = haltServer
	case state == wire.DeskEnded:
		reason = haltRight
	default:
		return
	}
	a.halts.add(halt{At: time.Now().UnixMilli(), Why: reason, End: true})
}

// haltSum is how often one reason came, and how long that took.
type haltSum struct {
	Why   string `json:"why"`
	Times int    `json:"times"`
	Ends  int    `json:"ends"` // of those, that ended the task
	Took  int64  `json:"took"` // milliseconds, of all together
}

func (h *halts) sums(now time.Time) []haltSum {
	h.mu.Lock()
	all := h.read()
	h.mu.Unlock()
	out, old := []haltSum{}, now.Add(-clicksFor).UnixMilli()
	for _, x := range all {
		if x.At < old {
			continue
		}
		i := slices.IndexFunc(out, func(s haltSum) bool { return s.Why == x.Why })
		if i < 0 {
			i, out = len(out), append(out, haltSum{Why: x.Why})
		}
		out[i].Times++
		out[i].Took += x.Took
		if x.End {
			out[i].Ends++
		}
	}
	// Not slices.SortFunc: that makes a sort for this type alone, 12 kB for some ten lines.
	sort.Slice(out, func(i, j int) bool {
		return cmp.Or(out[j].Times-out[i].Times, cmp.Compare(out[i].Why, out[j].Why)) < 0
	})
	return out
}
