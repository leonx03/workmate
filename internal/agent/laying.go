package agent

import (
	"context"
	"encoding/json"
	"sync/atomic"
)

// laying is how files are put ready in a sandbox before the message of a turn goes out. All
// but off goes with the lock of the run.
type laying struct {
	cancel context.CancelFunc
	off    atomic.Bool // the message does not go out any more
	ends   bool        // its agent ends, and that tells what became of the turn
}

// lays puts these files ready, and holds up only this turn. If that fails, or a person stops
// the turn meanwhile, only that message is off. The agent never had it, and stays with all
// that it still runs. The caller holds the lock.
func (r *run) lays(files func(context.Context, Place) error, unsent func()) {
	ctx, cancel := context.WithCancel(context.Background())
	x := &laying{cancel: cancel}
	r.laying = x
	r.feed.first(func() error {
		defer cancel()
		err := files(ctx, r.box)
		r.work.Lock() // as when the agent says that a turn is over
		defer r.work.Unlock()
		r.mu.Lock()
		its := r.laying == x && r.begun
		if r.laying == x {
			r.laying = nil
		}
		if err == nil && !(its && r.halted) || x.ends {
			if its {
				r.more() // the message goes out now, so others can join it
			}
			r.mu.Unlock()
			return err
		}
		x.off.Store(true)
		if !its { // that turn is over already
			r.mu.Unlock()
			return nil
		}
		own := r.unsent()
		r.mu.Unlock()
		if unsent != nil {
			unsent()
		}
		problem := ""
		if err != nil {
			problem = err.Error()
		}
		r.finish(problem, r.emit)
		if own {
			r.itself() // unless the next message began
			r.mu.Lock()
			if c, ok := r.p.(*claude); ok {
				c.still = false
			}
			r.mu.Unlock()
		}
		return nil
	})
}

// callsOff stops putting files ready for the turn, if that is still going on. The message
// did not go out then, so the agent has nothing to stop. The caller holds the lock.
func (r *run) callsOff() bool {
	if r.laying == nil {
		return false
	}
	r.laying.cancel()
	return true
}

// leavesOff is that for an agent that ends. The caller holds the lock.
func (r *run) leavesOff() {
	if r.laying != nil {
		r.laying.ends = true
		r.laying.cancel()
	}
}

// sendAfter sends what goes out only if the files get there. The caller holds the lock.
func (r *run) sendAfter(x *laying, v any) error {
	if r.stdin == nil {
		return errStopped
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return r.feed.unless(&x.off, append(b, '\n'))
}

// unsent takes back what begin noted of a message that did not go out. It reports whether
// the agent is in a turn that it began by itself meanwhile. The caller holds the lock.
func (r *run) unsent() (own bool) {
	switch p := r.p.(type) {
	case *claude:
		own = p.first && !p.began
		p.sent, p.first, p.still = "", false, own
	case *codex:
		own = p.turn != ""
		if p.waiting != nil { // its conversation did not begin yet, and that goes on without a message
			p.waiting, p.woken = nil, true
		}
	}
	return own
}
