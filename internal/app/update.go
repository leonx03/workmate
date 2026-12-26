package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// For an update of Workmate the app brings all sessions to a safe point and stops
// their agents there. It goes from gathering to holding to parked by itself, and
// tells the server each time. All goes on when the server says so, or when a new
// app links.

// updateTimes are fields, so that a test can make them short.
type updateTimes struct {
	Look  time.Duration // how often to see how far it is
	Tell  time.Duration // how often the server hears of it, also without news
	Hold  time.Duration // how long agents may be held in vain
	Alone time.Duration // without a server that knows of the update, all goes on after this
}

var usualTimes = updateTimes{Look: 500 * time.Millisecond, Tell: 5 * time.Second, Hold: 10 * time.Minute, Alone: 30 * time.Minute}

var (
	errUpdating = errors.New("Workmate is being updated; this question comes back in a moment")
	errOldHost  = errors.New("this server does not know of updates")
)

// updating is how far that is.
type updating struct {
	times updateTimes
	run   string // this start of the app, and no other

	mu     sync.Mutex
	now    *wire.Paused // nothing if there is no update
	shut   chan struct{}
	inside map[string]int // by session, the messages that are being made ready for its agent
	end    context.CancelFunc
	again  chan struct{} // the server asks to try holding once more
	vain   []string      // what made holding fail; not again before it is gone
	order  sync.Mutex    // held while all agents begin to gather or go on
}

// mostVain is how often holding may fail before a person has to look.
const mostVain = 3

func (u *updating) open() {
	u.times, u.run = usualTimes, store.NewID()
	u.inside, u.again = map[string]int{}, make(chan struct{}, 1)
}

// id is the update that goes on, or nothing.
func (u *updating) id() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.now == nil {
		return ""
	}
	return u.now.ID
}

// held reports whether nothing new may begin.
func (u *updating) held() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.shut != nil
}

// enter waits until something for a session may begin, and counts it. It does so too
// when ctx ended, so leave always follows.
func (u *updating) enter(ctx context.Context, session string) error {
	for {
		u.mu.Lock()
		shut := u.shut
		if shut == nil || ctx.Err() != nil {
			u.inside[session]++
			u.mu.Unlock()
			return ctx.Err()
		}
		u.mu.Unlock()
		select {
		case <-shut:
		case <-ctx.Done():
		}
	}
}

// leave says that it is done, or that it waits for something else.
func (u *updating) leave(session string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.inside[session]--; u.inside[session] <= 0 {
		delete(u.inside, session)
	}
}

// close lets nothing new begin.
func (u *updating) close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.shut == nil {
		u.shut = make(chan struct{})
	}
}

func (u *updating) reopen() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.shut != nil {
		close(u.shut)
		u.shut = nil
	}
}

// pausing takes the words of the server about an update.
func (a *App) pausing(life context.Context, p wire.Pause) {
	u := &a.update
	switch p.Do {
	case wire.PauseGather:
		u.mu.Lock()
		if u.now != nil && u.now.ID == p.ID {
			u.now.Tries = 0
			u.vain = nil
			u.mu.Unlock()
			select {
			case u.again <- struct{}{}:
			default:
			}
			return
		}
		before := u.end
		ctx, cancel := context.WithCancel(life)
		done := make(chan struct{})
		u.now = &wire.Paused{ID: p.ID, Run: u.run, Phase: wire.UpdateGathering, Steps: []wire.Step{}, Ended: map[string][]string{}}
		u.vain = nil
		u.end = func() { cancel(); <-done }
		u.mu.Unlock()
		go func() {
			defer close(done)
			if before != nil {
				before()
			}
			a.getReady(ctx)
		}()
	case wire.PauseStop:
		for _, id := range p.Only {
			a.endWork(id, p.By)
		}
	case wire.PauseLift:
		a.lift(p.ID)
	}
}

// lift lets all go on in this app.
func (a *App) lift(id string) {
	u := &a.update
	u.mu.Lock()
	if u.now == nil || id != "" && u.now.ID != id {
		u.mu.Unlock()
		return
	}
	end := u.end
	u.now, u.end = nil, nil
	u.mu.Unlock()
	go func() {
		end()
		u.order.Lock()
		defer u.order.Unlock()
		if u.id() == "" { // else a new one began already
			a.opt.Agent.Lift()
			u.reopen()
		}
	}()
}

// getReady goes on until ctx ends.
func (a *App) getReady(ctx context.Context) {
	u, h := &a.update, a.opt.Agent
	u.order.Lock()
	if ctx.Err() == nil {
		u.reopen()
		h.Gather()
	}
	u.order.Unlock()
	log.Print("an update of Workmate: gathering")
	var rest time.Time // when holding may be tried again
	told, heard := time.Time{}, time.Now()
	last := []byte(nil)
	// tell says how far it is, and hears what else goes on through the server.
	tell := func(always bool) (far []wire.Step, ok bool) {
		u.mu.Lock()
		b, _ := json.Marshal(u.now)
		u.mu.Unlock()
		if !always && bytes.Equal(b, last) && time.Since(told) < u.times.Tell {
			return nil, true
		}
		far, err := a.tellPause(ctx, b)
		if errors.Is(err, errOldHost) {
			a.lift("")
			return nil, false
		}
		if err != nil {
			return nil, false
		}
		told, heard, last = time.Now(), time.Now(), b
		return far, true
	}
	set := func(phase string, steps []wire.Step) {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.now != nil && ctx.Err() == nil {
			u.now.Phase, u.now.Steps = phase, steps
		}
	}
	for ctx.Err() == nil {
		steps := a.waitsFor()
		set(wire.UpdateGathering, steps)
		tell(false)
		if time.Since(heard) > u.times.Alone {
			log.Print("an update of Workmate: the server does not know of it any more, so all goes on")
			a.lift("")
			return
		}
		waits := u.tries() >= mostVain || time.Now().Before(rest) || a.LinkState() != Linked ||
			slices.ContainsFunc(steps, func(s wire.Step) bool { return wire.Long(s.Kind) || u.inVain(s.ID) })
		if waits || !a.holdAll(ctx, set, tell) {
			if !waits {
				rest = time.Now().Add(u.times.Hold / 10) // so that all of them get somewhere
			}
			select {
			case <-time.After(u.times.Look):
			case <-u.again:
				rest = time.Time{}
			case <-ctx.Done():
			}
			continue
		}
		for ctx.Err() == nil { // parked: the server keeps the rest
			tell(false)
			pause(ctx, u.times.Look)
		}
	}
}

func (u *updating) tries() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.now0().Tries
}

// inVain reports whether holding failed because of this.
func (u *updating) inVain(id string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Contains(u.vain, id)
}

// holdAll lets no new step begin, and parks all agents once each is at a safe point.
// If that takes too long, all go on.
func (a *App) holdAll(ctx context.Context, set func(string, []wire.Step), tell func(bool) ([]wire.Step, bool)) bool {
	u, h := &a.update, a.opt.Agent
	u.close()
	h.Pause()
	set(wire.UpdateHolding, a.waitsFor())
	began, seen := time.Now(), map[string]bool{}
	for ctx.Err() == nil {
		steps := a.waitsFor()
		set(wire.UpdateHolding, steps)
		far, ok := tell(len(steps) == 0)
		if len(steps) == 0 && ok && len(far) == 0 && ctx.Err() == nil {
			// The server sends nothing any more, so what is safe now stays so.
			if steps = a.waitsFor(); len(steps) == 0 {
				a.park(ctx, set, tell)
				return true
			}
		}
		steps = append(steps, far...)
		// Only a person ends long work, so others are not held for what becomes that
		// now. A command that was there already may still end in time.
		long := slices.ContainsFunc(steps, func(s wire.Step) bool { return wire.Long(s.Kind) && !seen[s.ID] })
		for _, s := range steps {
			seen[s.ID] = true
		}
		if long || time.Since(began) > u.times.Hold {
			u.mu.Lock()
			if !long && u.now != nil {
				u.now.Tries++
				u.vain = nil
				for _, s := range steps {
					u.vain = append(u.vain, s.ID)
				}
			}
			u.mu.Unlock()
			break
		}
		select {
		case <-time.After(u.times.Look):
		case <-u.again:
		case <-ctx.Done():
		}
	}
	if ctx.Err() == nil {
		h.Gather()
		u.reopen()
	}
	return false
}

// park stops all agents. The server hears it when it has all that they did.
func (a *App) park(ctx context.Context, set func(string, []wire.Step), tell func(bool) ([]wire.Step, bool)) {
	u := &a.update
	u.mu.Lock()
	ended := map[string][]string{}
	for id, list := range u.now0().Ended {
		ended[id] = slices.Clone(list)
	}
	u.mu.Unlock()
	a.opt.Agent.Park(ended)
	a.takeQuestionsBack()
	a.outbox.drained(ctx)
	set(wire.UpdateParked, []wire.Step{})
	log.Print("an update of Workmate: all sessions are parked")
	tell(true)
}

// now0 is now, also when it just ended. The caller holds the lock.
func (u *updating) now0() *wire.Paused {
	if u.now == nil {
		return &wire.Paused{}
	}
	return u.now
}

// tellPause tells the server how far it is. The answer is what else goes through the
// server for this computer.
func (a *App) tellPause(ctx context.Context, b []byte) ([]wire.Step, error) {
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	resp, code, err := a.fetch(ctx, http.MethodPost, "/api/app/pause", bytes.NewReader(b))
	if code == http.StatusNotFound || code == http.StatusMethodNotAllowed || code == http.StatusGone {
		return nil, errOldHost
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var got struct{ Far []wire.Step }
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		return nil, err
	}
	return got.Far, nil
}

// waitsFor is all that keeps this computer from a safe point.
func (a *App) waitsFor() []wire.Step {
	out := a.opt.Agent.Steps()
	a.fars.mu.Lock()
	for id, x := range a.fars.all {
		s := wire.Step{ID: id, Session: x.Session, Kind: wire.StepFar, Tool: x.Do, Text: line(strings.TrimSpace(x.Command + " " + x.Path)), Since: x.began.UnixMilli()}
		if x.asks {
			s.Kind = wire.StepQuestion
		}
		out = append(out, s)
	}
	a.fars.mu.Unlock()
	u := &a.update
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.shut == nil {
		return out // what is made ready now can still begin
	}
	tidies := func(id, session, text string) {
		out = append(out, wire.Step{ID: wire.StepTidying + "-" + id + "-" + session, Session: session, Kind: wire.StepTidying, Text: text, Since: time.Now().UnixMilli()})
	}
	for session := range u.inside {
		tidies("ready", session, "make a message ready for its agent")
	}
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	for session := range a.works.bring {
		tidies("bring", session, "take the commits out of the sandbox")
	}
	return out
}

// endWork ends one piece of long work, or refuses a question in the middle of a step.
func (a *App) endWork(id, by string) {
	a.fars.mu.Lock()
	x := a.fars.all[id]
	a.fars.mu.Unlock()
	if x != nil {
		x.stop()
		return
	}
	got, ok := a.opt.Agent.EndWork(id, by)
	if !ok {
		return
	}
	log.Printf("an update of Workmate: %s ended one thing that a session waited for", by)
	if got.Text != "" {
		u := &a.update
		u.mu.Lock()
		if u.now != nil {
			ended := map[string][]string{} // the old one can be on its way to the server
			for k, v := range u.now.Ended {
				ended[k] = v
			}
			ended[got.Session] = append(slices.Clone(ended[got.Session]), got.Text)
			u.now.Ended = ended
		}
		u.mu.Unlock()
	}
}

// takeQuestionsBack closes the questions of Workmate before a turn. Nobody said no:
// they come again with the message.
func (a *App) takeQuestionsBack() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, q := range a.asks {
		delete(a.asks, id)
		close(q.done)
		a.record(q.session, wire.Event{Kind: wire.Answer, ID: id, By: "cancelled", At: time.Now().UnixMilli()})
	}
}

// refusesAnswer reports whether an answer has to wait for the update. In the middle
// of a step that runs it does not, or that would never end.
func (a *App) refusesAnswer(session, id string) bool {
	if !a.update.held() || a.opt.Agent.Within(session, id) {
		return false
	}
	return !strings.HasPrefix(id, "far-")
}
