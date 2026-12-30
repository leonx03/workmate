package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/server"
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

	Long   time.Duration // long work that takes longer is looked at; also when it gives no sign of life for this long
	Again  time.Duration // when it is looked at once more
	Answer time.Duration // how long a session may think about it, and how long what was ended may take to be gone

	Tidy  time.Duration // for what Workmate itself does, when a person updates at once
	Offer time.Duration // how often to see whether a new version was put ready
	Start time.Duration // for the program that updates, until the update goes on

	Mend time.Duration // how often to see whether an update was cut off, and from the start to the first time
	Cold time.Duration // how long a server that does not answer yet may take to come up before that is ended
}

var usualTimes = updateTimes{Look: 500 * time.Millisecond, Tell: 5 * time.Second, Hold: 10 * time.Minute, Alone: 30 * time.Minute,
	Long: 10 * time.Minute, Again: 30 * time.Minute, Answer: 2 * time.Minute, Tidy: 15 * time.Second, Offer: 3 * time.Second, Start: 3 * time.Minute,
	Mend: 30 * time.Second, Cold: 10 * time.Minute}

var (
	errOldHost  = errors.New("this server does not know of updates")
	errUpdates  = errors.New("an update goes on already")
	errStarting = errors.New("an update is being started already")
	errOver     = errors.New("this update is over already")
	errPutting  = errors.New("another version is being put ready, or this one is taken away; look once more in a moment")
	errNoOffer  = errors.New("this version is not ready any more, or another one was put ready since; look once more")
)

// updating is how far that is.
type updating struct {
	times updateTimes
	run   string // this start of the app, and no other

	mu     sync.Mutex
	now    *wire.Paused // nothing if there is no update
	shut   chan struct{}
	missed bool           // messages were given back since it is shut; see App.dropped
	inside map[string]int // by session, the messages that are being made ready for its agent
	end    context.CancelFunc
	again  chan struct{} // the server asks to try holding once more
	vain   []string      // what made holding fail; not again before it is gone
	order  sync.Mutex    // held while all agents begin to gather or go on

	telling sync.Mutex          // held while the server is told, so that it hears it in order; taken before mu
	looks   map[string]*finding // what was found of long work, by session and work
	asking  map[string]struct{} // the sessions whose long work is looked at now
	numbers int                 // how many pieces of long work were asked about; each question has its own

	offers offers
	begun  time.Time                             // when a person pressed the button, until the update goes on
	wants  bool                                  // and that it is at once
	which  string                                // the ID of that version
	puts   bool                                  // a release is being put ready or taken away, so none can begin
	start  func(x ready.Offer, dir string) error // the program that updates
	mends  bool                                  // the app ends one that was cut off; see cutoff.go
	cut    string                                // why such a one is not ended, for Settings
}

// offers keeps what a person put ready, so that not each look reads whole programs.
type offers struct {
	mu   sync.Mutex
	mark string       // the size and time of each file in it, when it was last looked at
	now  *ready.Offer // only if it can be put there
	open bool         // a file could not be read then, so the next look reads it anew
	said string       // the ID that the server heard of
}

// finding is what a session found of one piece of long work.
type finding struct {
	at               time.Time // when it was last asked
	asked, said, why string
	person           bool // nobody in charge knows, or it cannot be ended

	ended time.Time // when Workmate first ended it, or tried to
	since int64     // which work that was: another one can come under the same name
}

// mostVain is how often holding may fail before a person has to look.
const mostVain = 3

func (u *updating) open() {
	u.times, u.run = usualTimes, store.NewID()
	u.inside, u.again = map[string]int{}, make(chan struct{}, 1)
	u.start = func(x ready.Offer, dir string) error { return x.Begin(dir, server.Release) }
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

// passes is enter for something that does not wait: with an update it does not begin at all.
func (u *updating) passes(dir, step string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.now != nil || u.shut != nil || u.starting(dir) {
		return false
	}
	u.inside[step]++
	return true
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

// reopen lets it begin again, and reports whether messages were given back meanwhile.
func (u *updating) reopen() (missed bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.shut != nil {
		close(u.shut)
		u.shut = nil
	}
	missed, u.missed = u.missed, false
	return missed
}

// asksLater reports whether nothing new may begin, and then keeps that the server has to
// be asked for messages once more.
func (u *updating) asksLater() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.missed = u.missed || u.shut != nil
	return u.shut != nil
}

// reopen also asks the server for what was given back meanwhile. It can have sent that
// already, but perhaps just before it was given back, and then it did not count.
func (a *App) reopen() {
	if a.update.reopen() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.relink()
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
		// What a person wants at once is only this update, if it comes of their button.
		atOnce := u.starting(a.opt.Dir) && u.wants
		u.begun, u.wants = time.Time{}, false
		u.now = &wire.Paused{ID: p.ID, Run: u.run, Phase: wire.UpdateGathering, Steps: []wire.Step{}, Ended: map[string][]string{}, Looks: true, Now: atOnce}
		u.vain = nil
		u.looks, u.asking = map[string]*finding{}, map[string]struct{}{}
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
	case wire.PauseQuit:
		u.mu.Lock()
		parked := u.now != nil && u.now.ID == p.ID && u.now.Phase == wire.UpdateParked
		u.mu.Unlock()
		if parked && a.opt.Close != nil {
			log.Print("an update of Workmate: it closes, to be replaced")
			go a.opt.Close() // that ends this connection too
		}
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
			a.reopen()
		}
	}()
}

// getReady goes on until ctx ends.
func (a *App) getReady(ctx context.Context) {
	u, h := &a.update, a.opt.Agent
	u.order.Lock()
	if ctx.Err() == nil {
		a.reopen()
		h.Gather()
	}
	u.order.Unlock()
	log.Print("an update of Workmate: gathering")
	began := time.Now()
	var looking sync.WaitGroup
	defer looking.Wait() // so that nothing ends once all goes on
	var rest time.Time   // when holding may be tried again
	told, heard := time.Time{}, time.Now()
	last := []byte(nil)
	// tell says how far it is, and hears what else goes on through the server.
	tell := func(always bool) (far []wire.Step, ok bool) {
		u.telling.Lock()
		defer u.telling.Unlock()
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
		if u.atOnce() && a.LinkState() == Linked && a.cutOff(ctx, set, tell) {
			a.staysParked(ctx, tell)
			return
		}
		steps := a.waitsFor()
		a.lookAt(ctx, &looking, began, steps)
		set(wire.UpdateGathering, steps)
		tell(false)
		if time.Since(heard) > u.times.Alone {
			log.Print("an update of Workmate: the server does not know of it any more, so all goes on")
			a.lift("")
			return
		}
		waits := u.tries() >= mostVain || time.Now().Before(rest) || a.LinkState() != Linked ||
			slices.ContainsFunc(steps, func(s wire.Step) bool { return forLong(s) || u.inVain(s.ID) })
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
		a.staysParked(ctx, tell)
	}
}

// staysParked tells the server that it is, which keeps the rest.
func (a *App) staysParked(ctx context.Context, tell func(bool) ([]wire.Step, bool)) {
	for ctx.Err() == nil {
		tell(false)
		pause(ctx, a.update.times.Look)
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
		if u.atOnce() {
			return false // the caller sees that too; nothing begins until then
		}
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
		long := slices.ContainsFunc(steps, func(s wire.Step) bool { return forLong(s) && !seen[s.ID] })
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
		a.reopen()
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
	if u.atOnce() {
		u.adds(a.opt.Agent.CutOff(ended))
	} else {
		a.opt.Agent.Park(ended)
	}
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

// A key change can wait for a person, for an hour or without end, and what it waits for is only
// for a device that may approve. So its step says the same whatever goes on, and as long as it is
// there the agents are not held.
const (
	keyStepID   = wire.StepTidying + "-key"
	keyStepText = "change a key. The update waits until that rests, also if a person has to answer something for it first"
)

// forLong says whether nobody may be held for this step, because it can take long.
func forLong(s wire.Step) bool {
	return wire.Long(s.Kind) || s.ID == keyStepID || s.ID == wire.PrivateStepID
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
	private := a.privateAtWork()
	u := &a.update
	u.mu.Lock()
	defer u.mu.Unlock()
	if private || u.inside[privateStep] > 0 {
		out = append(out, wire.Step{ID: wire.PrivateStepID, Kind: wire.StepTidying, Text: wire.PrivateStepText, Since: time.Now().UnixMilli()})
	}
	if u.inside[keyStep] > 0 {
		out = append(out, wire.Step{ID: keyStepID, Kind: wire.StepTidying, Text: keyStepText, Since: time.Now().UnixMilli()})
	}
	if u.inside[moveStep] > 0 { // soon done, but nothing may close the app in the middle of it
		out = append(out, wire.Step{ID: wire.StepTidying + "-move", Kind: wire.StepTidying, Text: "give a folder another name", Since: time.Now().UnixMilli()})
	}
	if u.shut == nil {
		return out // what is made ready now can still begin
	}
	tidies := func(id, session, text string) {
		out = append(out, wire.Step{ID: wire.StepTidying + "-" + id + "-" + session, Session: session, Kind: wire.StepTidying, Text: text, Since: time.Now().UnixMilli()})
	}
	for session := range u.inside {
		if session == keyStep || session == moveStep || session == privateStep {
			continue
		}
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
	if id == wire.PrivateStepID {
		a.stopPrivates(errPrivateHalt)
		return
	}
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

// ---- Looking at long work ----

func lookKey(s wire.Step) string { return s.Session + " " + s.ID }

// lookAt adds to the steps what was found of them, and lets the sessions look at
// long work that goes on for long: all that a session has in one question.
func (a *App) lookAt(ctx context.Context, wg *sync.WaitGroup, began time.Time, steps []wire.Step) {
	u, now := &a.update, time.Now()
	u.mu.Lock()
	defer u.mu.Unlock()
	long, due := map[string][]wire.Step{}, map[string]bool{}
	for i, s := range steps {
		x := u.looks[lookKey(s)]
		if x == nil {
			x = &finding{}
		}
		if !x.ended.IsZero() && x.since == s.Since && now.Sub(x.ended) >= u.times.Answer {
			x.person = true // it cannot be ended
		}
		steps[i].Asked, steps[i].Said, steps[i].Why, steps[i].Person = x.asked, x.said, x.why, x.person
		// A command that made holding fail counts too.
		if s.Session == "" || !wire.Long(s.Kind) && !(s.Kind == wire.StepRuns && slices.Contains(u.vain, s.ID)) {
			continue
		}
		if now.Sub(began) < u.times.Long || now.Sub(time.UnixMilli(s.Since)) < u.times.Long {
			continue
		}
		long[s.Session] = append(long[s.Session], s)
		quiet := s.Sign > 0 && now.Sub(time.UnixMilli(s.Sign)) >= u.times.Long && now.Sub(x.at) >= u.times.Long
		if x.at.IsZero() || now.Sub(x.at) >= u.times.Again || quiet {
			due[s.Session] = true
		}
	}
	for session := range due {
		if _, busy := u.asking[session]; busy {
			continue
		}
		u.asking[session] = struct{}{}
		for _, s := range long[session] {
			if u.looks[lookKey(s)] == nil {
				u.looks[lookKey(s)] = &finding{}
			}
			u.looks[lookKey(s)].at = now
		}
		wg.Go(func() {
			a.judge(ctx, session, long[session])
			u.mu.Lock()
			defer u.mu.Unlock()
			delete(u.asking, session)
		})
	}
}

// judge asks the session that started this long work about it, then the supervisor
// of that session, and else leaves it to a person.
func (a *App) judge(ctx context.Context, session string, steps []wire.Step) {
	ask := func(of string, answer func(ctx context.Context, question string) (string, error)) []agent.Judged {
		ids := []string{}
		for _, s := range steps {
			ids = append(ids, s.ID)
		}
		u := &a.update
		u.mu.Lock()
		first := u.numbers + 1
		u.numbers += len(steps)
		u.mu.Unlock()
		one, cancel := context.WithTimeout(ctx, u.times.Answer)
		defer cancel()
		text, err := answer(one, agent.Question(a.opt.Agent.Facts(session, ids), of, first))
		if err != nil && ctx.Err() == nil {
			log.Printf("an update of Workmate: a session did not say how its long work goes: %v", err)
		}
		return agent.Judge(text, first, len(steps))
	}
	// open leaves the steps of which this one knows nothing clear.
	open := func(whom, by string, found []agent.Judged, last bool) {
		left := []wire.Step{}
		for i, s := range steps {
			if ctx.Err() != nil {
				return
			}
			if !a.decided(ctx, s, whom, by, found[i], last) {
				left = append(left, s)
			}
		}
		steps = left
	}
	found := ask("", func(ctx context.Context, q string) (string, error) { return a.opt.Agent.AskBeside(ctx, session, q) })
	open(session, "you", found, false)
	if len(steps) == 0 || ctx.Err() != nil {
		return
	}
	supervisor, err := a.supervisorOf(ctx, session)
	if err != nil || supervisor == nil {
		a.forPerson(steps)
		return
	}
	found = ask(supervisor.Text, func(ctx context.Context, q string) (string, error) { return a.askSupervisor(ctx, *supervisor, q) })
	open(supervisor.Session, "the session that gave you this work", found, true)
}

// decided does what a session decided about one piece of long work, and only that.
// It reports false if there was no clear word. After the last one that is for a person.
func (a *App) decided(ctx context.Context, s wire.Step, whom, by string, found agent.Judged, last bool) bool {
	why := map[string]string{wire.LookStuck: "it was stuck", wire.LookEndless: "it never ends by itself"}[found.Said]
	clear := why != "" || found.Said == wire.LookWorks
	u := &a.update
	u.mu.Lock()
	if x := u.looks[lookKey(s)]; x != nil {
		if why == "" {
			x.ended = time.Time{}
		}
		// What could not be ended stays for a person while it is tried again.
		still := x.person && !x.ended.IsZero() && x.since == s.Since
		x.asked, x.said, x.why, x.person = whom, found.Said, found.Why, !clear && last || still
	}
	u.mu.Unlock()
	if why != "" {
		if found.Why != "" {
			why += ", " + found.Why
		}
		a.endLooked(ctx, s, by+": "+why)
		u.mu.Lock()
		if x := u.looks[lookKey(s)]; x != nil && (x.ended.IsZero() || x.since != s.Since) {
			x.ended, x.since = time.Now(), s.Since
		}
		u.mu.Unlock()
	}
	return clear
}

func (a *App) forPerson(steps []wire.Step) {
	u := &a.update
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, s := range steps {
		if x := u.looks[lookKey(s)]; x != nil {
			x.person = true
		}
	}
}

// endLooked ends one piece of long work because a session says so. The server hears
// it first: if the update is over just then, the session still hears to start it
// again, and what the server cannot hear does not end.
func (a *App) endLooked(ctx context.Context, s wire.Step, by string) {
	u, h := &a.update, a.opt.Agent
	got, ok := h.EndIn(s.Session, s.ID, by, false)
	if !ok {
		return // it ended by itself
	}
	keep := func(on bool) {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.now == nil {
			return
		}
		ended := maps.Clone(u.now.Ended) // the old one can be on its way to the server
		list := slices.DeleteFunc(slices.Clone(ended[got.Session]), func(x string) bool { return x == got.Text })
		if on {
			list = append(list, got.Text)
		}
		if ended[got.Session] = list; len(list) == 0 {
			delete(ended, got.Session)
		}
		u.now.Ended = ended
	}
	keep(true)
	for {
		err := a.tellNow(ctx)
		if err == nil {
			break
		}
		if errors.Is(err, errOldHost) || ctx.Err() != nil {
			keep(false)
			return
		}
		pause(ctx, u.times.Look)
	}
	if _, ok := h.EndIn(s.Session, s.ID, by, true); !ok {
		keep(false)
		return
	}
	log.Print("an update of Workmate: a session ended long work of its own or of a session under it")
}

// tellNow tells the server at once how far it is.
func (a *App) tellNow(ctx context.Context) error {
	u := &a.update
	u.telling.Lock()
	defer u.telling.Unlock()
	u.mu.Lock()
	if u.now == nil {
		u.mu.Unlock()
		return errOldHost
	}
	b, _ := json.Marshal(u.now)
	u.mu.Unlock()
	_, err := a.tellPause(ctx, b)
	return err
}

// supervisorOf asks the server who leads a session, or gets nothing if there is nobody
// that may know of its work.
func (a *App) supervisorOf(ctx context.Context, session string) (*wire.Command, error) {
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	u := &a.update
	u.mu.Lock()
	q := *u.now0()
	u.mu.Unlock()
	q.Ask = session // the rest is for an older server, which takes it as it always does
	b, _ := json.Marshal(q)
	resp, _, err := a.fetch(ctx, http.MethodPost, "/api/app/pause", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var got struct {
		Supervisor *wire.Command `json:"lead"`
	}
	err = json.NewDecoder(resp.Body).Decode(&got)
	return got.Supervisor, err
}

// askSupervisor asks a supervisor something beside its work. If that rests, its
// agent starts for it in the usual way.
func (a *App) askSupervisor(ctx context.Context, c wire.Command, question string) (string, error) {
	if !a.opt.Agent.Has(c.Session, c.Account) {
		if err := a.wake(ctx, c); err != nil {
			return "", err
		}
	}
	return a.opt.Agent.AskBeside(ctx, c.Session, question)
}

// wake starts the agent of a session without a message. Nothing of it is in the
// session, and nobody is asked anything: what may not start by itself does not.
func (a *App) wake(ctx context.Context, c wire.Command) error {
	job := agent.Job{Session: c.Session, Folder: c.Folder, Model: c.Model, Effort: c.Effort, Conversation: c.Agent, Since: time.Now(), Tools: roleTools(c.Role)}
	if c.Room != nil {
		job.Room = *c.Room
	}
	c.Text = "" // that was who it is about
	if c.Place == "" {
		c.Place = wire.Direct
	}
	list := a.Config().Accounts
	i := slices.IndexFunc(list, func(x agent.Account) bool { return x.ID == c.Account })
	if i < 0 {
		return errors.New("this account is not on this computer any more")
	}
	job.Account = list[i]
	woke := make(chan error, 1)
	a.runs.using.RLock()
	err := errors.Join(a.startable(c), a.answers(job.Account))
	if err == nil {
		a.prepareFor(ctx, c, job, func(err error) { woke <- err })
	}
	a.runs.using.RUnlock()
	if err != nil {
		return err
	}
	select {
	case err := <-woke:
		return err
	case <-ctx.Done(): // an earlier message of that session can still wait for something
		return ctx.Err()
	}
}

// takeQuestionsBack writes down the questions of Workmate before a turn. They stay
// open, and are the same ones when the message comes again.
func (a *App) takeQuestionsBack() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, q := range a.asks {
		delete(a.asks, id)
		if (keeps{&a.works}).Keep(q.session, agent.Kept{ID: id, Hash: q.hash, First: true}) != nil {
			a.record(q.session, wire.Event{Kind: wire.Answer, ID: id, By: "cancelled", At: time.Now().UnixMilli()})
		}
		close(q.done)
	}
}

// ---- The button ----

// atOnce reports whether a person does not want to wait.
func (u *updating) atOnce() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.now0().Now
}

// adds puts what was cut off with what a session has to hear after the update.
func (u *updating) adds(lost map[string][]string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.now == nil {
		return
	}
	ended := maps.Clone(u.now.Ended) // the old one can be on its way to the server
	for id, list := range lost {
		ended[id] = append(slices.Clone(ended[id]), list...)
	}
	u.now.Ended = ended
}

// starting reports whether the program that a person started did not come as far as
// the update yet. The caller holds the lock.
func (u *updating) starting(dir string) bool {
	if u.begun.IsZero() {
		return false
	}
	x := ready.Last(dir)
	if (x.Step == ready.Over || x.Left != "") && x.Offer == u.which && x.Ended >= u.begun.UnixMilli() || time.Since(u.begun) > u.times.Start {
		u.begun, u.wants = time.Time{}, false
	}
	return !u.begun.IsZero()
}

// quiet reports whether no update is busy. One that was cut off is not: nothing may wait
// for that, because nobody may ever end it. The caller holds the lock.
func (u *updating) quiet(dir string) bool {
	return u.now == nil && !u.starting(dir) && !u.mends && !updaterRuns(dir)
}

// atRest does something with what is ready, and lets no person begin an update meanwhile.
// It reports false, and does nothing, if one goes on.
func (u *updating) atRest(dir string, do func()) bool {
	u.mu.Lock()
	ok := !u.puts && u.quiet(dir)
	u.puts = u.puts || ok
	u.mu.Unlock()
	if ok {
		defer func() {
			u.mu.Lock()
			defer u.mu.Unlock()
			u.puts = false
		}()
		do()
	}
	return ok
}

// beginUpdate does what a person pressed in the window: begin with the version that
// they saw, or, with id, no longer wait for the update that goes on, whoever began it.
func (a *App) beginUpdate(atOnce bool, id, which string) error {
	u := &a.update
	u.mu.Lock()
	switch {
	case u.now != nil && (id == "" || id == u.now.ID):
		defer u.mu.Unlock()
		if !atOnce {
			return errUpdates
		}
		u.now.Now = true
		select {
		case u.again <- struct{}{}:
		default:
		}
		return nil
	case id != "":
		u.mu.Unlock()
		return errOver
	case u.starting(a.opt.Dir):
		defer u.mu.Unlock()
		if !atOnce || which != u.which {
			return errStarting
		}
		u.wants = true
		return nil
	case u.puts:
		u.mu.Unlock()
		return errPutting
	case u.mends:
		u.mu.Unlock()
		return errUpdates
	}
	u.begun, u.wants, u.which = time.Now(), atOnce, which
	u.mu.Unlock()
	x, err := a.offered(), errNoOffer
	if x != nil && x.ID == which {
		log.Printf("an update of Workmate: a person begins it, with %s", cmp.Or(x.Version, "a new version"))
		a.untilTold(which)
		err = u.start(*x, a.opt.Dir)
	}
	if err != nil {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.begun, u.wants = time.Time{}, false
	}
	return err
}

// updateHere is what the window shows of a new version, besides the update itself.
func (a *App) updateHere() any {
	out := struct {
		Offer    *wire.Offer `json:"offer"`
		Starting bool        `json:"starting"`
		Work     int         `json:"work"` // how many sessions something would be cut off of now
		Failed   string      `json:"failed,omitempty"`
	}{Offer: a.offerSays(), Work: len(a.wouldCut())}
	if a.privateAtWork() {
		out.Work++ // one, however many there are
	}
	u := &a.update
	u.mu.Lock()
	out.Starting = u.starting(a.opt.Dir)
	tried := u.which
	u.mu.Unlock()
	// Why it is not there, although a person tried. If somebody called it off, they know.
	if x := ready.Last(a.opt.Dir); x.Offer != "" && (x.Offer == tried || out.Offer != nil && x.Offer == out.Offer.ID) {
		if x.Left != "" {
			out.Failed = line(x.Why + ". And not all of the old version is back: " + x.Left)
		} else if x.Step == ready.Over && x.Code != 0 && (x.Code != ready.Off || x.Outcome == ready.Half) {
			out.Failed = line(x.Why)
		}
	}
	return out
}

// wouldCut names the sessions of which something would be cut off now.
func (a *App) wouldCut() []string {
	all := append(a.preparing(), a.opt.Agent.AtWork()...)
	slices.Sort(all)
	return slices.Compact(all)
}

// offered gives the version that a person put ready, if it can take the place of this
// app and all of it is as it was then. The version that runs is no new one, unless going
// back from it stopped halfway: then beginning once more goes on with that.
func (a *App) offered() *ready.Offer {
	o := &a.update.offers
	o.mu.Lock()
	defer o.mu.Unlock()
	x, err := ready.Read(a.opt.Dir)
	if err != nil || x == nil {
		o.mark, o.now = "", nil
		return nil
	}
	last := ready.Last(a.opt.Dir)
	half := last.Offer == x.ID && last.Left != ""
	if !half && x.Newer(a.opt.Dir, server.Build()) != nil {
		o.mark, o.now = "", nil
		return nil // a release that is not newer than this app, or than one that was proved here
	}
	mark := fmt.Sprint(x.ID, " ", half)
	for _, f := range append(x.All(), x.App) {
		if i, err := os.Stat(f.Path); err == nil {
			mark += fmt.Sprint(" ", i.Size(), " ", i.ModTime().UnixNano())
		}
	}
	news := mark != o.mark
	if !news && !o.open {
		return o.now
	}
	// A virus scanner can have a new file for itself just now. That says nothing of the
	// version, and nothing in the mark changes when it is over.
	refused := func(err error) bool {
		return err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, ready.ErrChanged)
	}
	o.mark, o.now, o.open = mark, nil, false
	self, err := os.Executable()
	if err != nil {
		return nil
	}
	here, err := os.Stat(self)
	if place, err2 := os.Stat(x.App.Path); err != nil || err2 != nil || !os.SameFile(here, place) {
		o.open = refused(err) || refused(err2)
		return nil // it is for another app
	}
	if err := ready.Same(x.All()...); err != nil {
		if o.open = refused(err); news || !o.open { // not at each look
			log.Printf("an update of Workmate: what was put ready is not used: %v", err)
		}
		return nil
	}
	if sum, err := ready.Sum(x.App.Path); err != nil || sum == x.New.Sum && x.Replace == "" && !half {
		o.open = refused(err)
		return nil
	}
	o.now = x
	return x
}

// offerSays is what the window and each other device hear of it. What a release says
// comes only out of the list that was proved.
func (a *App) offerSays() *wire.Offer {
	x := a.offered()
	if x == nil {
		return nil
	}
	out := wire.Offer{ID: x.ID, Version: x.Version, At: x.At, Docker: x.Docker}
	if l := x.List; l != nil {
		news := newsSince(l, server.Build())
		n := min(len(news), wire.OfferLines)
		out.Version, out.Name, out.News, out.More = l.Commit[:7], l.Version, news[:n], len(news)-n
	}
	return server.ShortOffer(&out)
}

// newsSince is each line of what is new since this build, and then of what was repaired.
// An own build has only a time. A release of that day can be from before or after it, so
// its lines are there too: better one too many than one that nobody hears.
func newsSince(l *release.List, now release.Build) (lines []string) {
	last := now.Number
	if day := now.Time.UTC(); last == 0 && !now.Time.IsZero() {
		last, _ = release.Number(day.Format("2006.01.02"))
		last-- // the first one of that day counts
	}
	var fixed []string
	for _, x := range l.News {
		if n, err := release.Number(x.Version); x.Version == l.Version || err == nil && n > last {
			lines, fixed = append(lines, x.New...), append(fixed, x.Fixed...)
		}
	}
	return append(lines, fixed...)
}

// offersTo is offerSays for the server, and keeps that it heard this.
func (a *App) offersTo() *wire.Offer {
	x, o := a.offerSays(), &a.update.offers
	o.mu.Lock()
	defer o.mu.Unlock()
	o.said = ""
	if x != nil {
		o.said = x.ID
	}
	return x
}

// untilTold waits until the server heard of this version and the app is linked. It
// links anew to tell that, and an update cannot begin just then. Without a server the
// program itself says what is wrong, so this takes a moment only.
func (a *App) untilTold(which string) {
	for o, began := &a.update.offers, time.Now(); time.Since(began) < 10*time.Second; time.Sleep(20 * time.Millisecond) {
		o.mu.Lock()
		told := o.said == which
		o.mu.Unlock()
		if told && a.LinkState() == Linked {
			return
		}
	}
}

// watchOffer tells the server when a version is put ready, or is not there any more.
// While an update goes on that waits, so that nothing breaks the link.
func (a *App) watchOffer(ctx context.Context) {
	for o := &a.update.offers; ctx.Err() == nil; pause(ctx, a.update.times.Offer) {
		id := ""
		if x := a.offered(); x != nil {
			id = x.ID
		}
		o.mu.Lock()
		news := id != o.said
		o.mu.Unlock()
		if news && a.update.id() == "" && a.LinkState() == Linked {
			a.mu.Lock()
			a.relink()
			a.mu.Unlock()
		}
	}
}

// cutOff stops all agents without waiting for their steps, because a person wants to
// update at once. It reports false if that is not so any more.
func (a *App) cutOff(ctx context.Context, set func(string, []wire.Step), tell func(bool) ([]wire.Step, bool)) bool {
	u := &a.update
	u.close()
	a.opt.Agent.Pause()
	log.Print("an update of Workmate: a person does not want to wait, so what runs is cut off")
	for began := time.Now(); ; pause(ctx, u.times.Look) { // once it knows, the server sends nothing new
		set(wire.UpdateHolding, a.waitsFor())
		if _, ok := tell(true); ctx.Err() != nil {
			return false
		} else if ok {
			break
		}
		if time.Since(began) > u.times.Hold {
			log.Print("an update of Workmate: the server cannot be reached, so all goes on")
			a.lift("")
			return false
		}
	}
	a.fars.mu.Lock()
	for _, x := range a.fars.all {
		x.stop()
	}
	a.fars.mu.Unlock()
	a.stopPrivates(errPrivateHalt) // the app that comes clears up
	// What Workmate itself does is no step of a session: bringing commits out of a
	// sandbox, for example. That takes a moment, and what does not end counts no more.
	for began := time.Now(); a.tidies() && ctx.Err() == nil && time.Since(began) < u.times.Tidy; pause(ctx, u.times.Look) {
	}
	if ctx.Err() != nil {
		return false
	}
	a.park(ctx, set, tell)
	return true
}

func (a *App) tidies() bool {
	a.fars.mu.Lock()
	n := len(a.fars.all)
	a.fars.mu.Unlock()
	a.update.mu.Lock()
	n += len(a.update.inside)
	a.update.mu.Unlock()
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	return n+len(a.works.bring) > 0
}
