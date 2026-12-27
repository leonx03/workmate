package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// An update replaces the server, the app or both while sessions are at work. The
// app brings them to a safe point and stops their agents; see internal/app/update.go.
// The server keeps how far that is, holds back what would begin something, and lets
// the sessions go on afterwards. A script leads it with workmate-server update.

// UpdateTimes are fields, so that a test can make them short.
type UpdateTimes struct {
	Long  time.Duration // work that takes longer is for a person to look at
	Again time.Duration // when to ask the same person once more
	Gone  time.Duration // nobody waits any more, so it is called off
	Stale time.Duration // the same, once all is ready
	Look  time.Duration
}

var usualTimes = UpdateTimes{Long: 10 * time.Minute, Again: 30 * time.Minute, Gone: 30 * time.Minute, Stale: 10 * time.Minute, Look: 5 * time.Second}

const mostVain = 3 // how often holding may fail before a person has to look

var errUpdating = errors.New("Workmate is being updated; this question comes back in a moment")

const tryLater = "Workmate is being updated; try again in a few minutes"

// update is one of them, as it is on disk.
type update struct {
	ID       string              `json:"id"`
	Computer string              `json:"computer"`
	Run      string              `json:"run"` // the start of the app that it is about
	Phase    string              `json:"phase"`
	Since    int64               `json:"since"` // Unix milliseconds
	Over     int64               `json:"over,omitempty"`
	Why      string              `json:"why,omitempty"`
	Tries    int                 `json:"tries,omitempty"`
	Quiet    int64               `json:"quiet,omitempty"` // until then a person does not have to look again
	Steps    []wire.Step         `json:"steps"`
	Ended    map[string][]string `json:"ended,omitempty"`
	Looks    bool                `json:"looks,omitempty"` // the sessions look at their long work themselves
	Went     []went              `json:"went,omitempty"`
}

// went is a session that goes on after an update, with the message for that.
type went struct {
	Session string `json:"session"`
	Message string `json:"message"`
	Seq     int64  `json:"seq"`
}

func (x update) active() bool {
	return slices.Contains([]string{wire.UpdateGathering, wire.UpdateHolding, wire.UpdateParked, wire.UpdateReady}, x.Phase)
}

// holds reports whether nothing new may begin.
func (x update) holds() bool { return x.active() && x.Phase != wire.UpdateGathering }

// updates keeps the last one.
type updates struct {
	path  string
	times UpdateTimes

	turn sync.Mutex // held while one begins or ends; taken before mu
	mu   sync.Mutex
	now  update
	seen time.Time // when somebody last waited for it
	done time.Time // since when it is ready, as far as this start of the server knows
	told bool      // somebody heard that a person has to look
}

func openUpdates(path string, times UpdateTimes) (*updates, error) {
	if times == (UpdateTimes{}) {
		times = usualTimes
	}
	u := &updates{path: path, times: times, seen: time.Now(), done: time.Now()}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return u, nil
	} else if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &u.now); err != nil {
		// Without it, parked sessions go on when their computer links.
		log.Printf("%s cannot be read, so no update goes on: %v", path, err)
		u.now = update{}
	}
	return u, nil
}

func (u *updates) get() update {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.now
}

// change alters the update with this ID, and reports whether it was there.
func (u *updates) change(id string, f func(*update)) (update, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.now.ID != id {
		return u.now, false
	}
	was := u.now.Phase
	f(&u.now)
	if u.now.Phase == wire.UpdateReady && was != wire.UpdateReady {
		u.done = time.Now()
	}
	b, err := json.Marshal(u.now)
	if err == nil {
		err = store.WriteFile(u.path, b)
	}
	if err != nil {
		log.Printf("storage: %v", err)
	}
	return u.now, true
}

// heldFor reports whether nothing new may begin on a computer.
func (s *Server) heldFor(computer string) bool {
	x := s.updates.get()
	return x.holds() && x.Computer == computer
}

// maySend reports whether something goes to an agent now. What does not stays in
// Pending. A step that runs may still wait for an answer, and an app that keeps the
// others for later gets those too.
func (s *Server) maySend(sum wire.Session, ev wire.Event) bool {
	x := s.updates.get()
	held := x.holds() && x.Computer == sum.Computer
	if ev.Kind == wire.Answer {
		return !held || x.asksWithin(ev.ID) || s.keeps(sum.Computer)
	}
	return !held && !sum.Parked
}

// keeps reports whether the app on a computer takes answers while it is held.
func (s *Server) keeps(computer string) bool {
	l := s.linkOf(computer)
	return l != nil && l.hello.Keeps
}

func (x update) asksWithin(id string) bool {
	return slices.ContainsFunc(x.Steps, func(y wire.Step) bool { return y.ID == id && y.Kind == wire.StepQuestion })
}

// ---- What the script asks ----

// Errors of an update that the caller can do something about.
var (
	ErrNoComputer = errors.New("no such computer is linked now")
	ErrWhich      = errors.New("more than one computer is linked; say which one")
	ErrOldApp     = errors.New("the app on that computer is too old for this; close its sessions and update it by hand, once")
	ErrNoUpdate   = errors.New("no update goes on")
	ErrNoStep     = errors.New("nothing that an update waits for has this ID")
	ErrOther      = errors.New("an update of another computer goes on; call that off first")
)

// Prepare begins an update of a computer, by its name if there is more than one. If
// one goes on already, that is tried again.
func (s *Server) Prepare(name string) error {
	u := s.updates
	u.turn.Lock()
	defer u.turn.Unlock()
	names := map[string]string{}
	for _, d := range s.devices.list() {
		names[d.ID] = d.Name
	}
	s.mu.Lock()
	var on []*link
	for id, l := range s.computers {
		if name == "" || name == id || name == names[id] {
			on = append(on, l)
		}
	}
	s.mu.Unlock()
	switch {
	case len(on) == 0:
		return ErrNoComputer
	case len(on) > 1:
		return ErrWhich
	case !on[0].hello.Pauses || on[0].hello.Run == "":
		return ErrOldApp
	}
	l, now := on[0], time.Now()
	x := u.get()
	if x.active() && x.Computer != l.id {
		return ErrOther
	}
	u.mu.Lock()
	u.seen = now
	fresh := !x.active() || x.Run != l.hello.Run
	if fresh {
		x = update{ID: store.NewID(), Computer: l.id, Run: l.hello.Run, Phase: wire.UpdateGathering, Since: now.UnixMilli(), Steps: []wire.Step{}}
		u.now = x
	}
	u.mu.Unlock()
	u.change(x.ID, func(x *update) { x.Tries, x.Quiet = 0, 0 })
	l.send(wire.Command{Type: wire.Pausing, Pause: &wire.Pause{ID: x.ID, Do: wire.PauseGather}})
	if fresh {
		go s.watchUpdate(x.ID)
	}
	return nil
}

// StopStep ends one piece of long work, because a person says so.
func (s *Server) StopStep(id string) error {
	x := s.updates.get()
	l := s.linkOf(x.Computer)
	if !x.active() || l == nil || !slices.ContainsFunc(x.Steps, func(y wire.Step) bool { return y.ID == id }) {
		return ErrNoStep
	}
	s.updates.see()
	if s.stopFars("The user stopped this for an update of Workmate. "+unsure, func(y *far) bool { return y.ID == id }) {
		return nil
	}
	l.send(wire.Command{Type: wire.Pausing, Pause: &wire.Pause{ID: x.ID, Do: wire.PauseStop, Only: []string{id}, By: "the user"}})
	return nil
}

// CallOff lets all go on.
func (s *Server) CallOff() error {
	x := s.updates.get()
	if !x.active() {
		return ErrNoUpdate
	}
	s.endUpdate(x.ID, wire.UpdateOff, "a person called it off")
	return nil
}

func (u *updates) see() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.seen = time.Now()
}

// UpdateState is what a script and a person see of an update.
type UpdateState struct {
	Phase    string       `json:"phase"` // of the last update; empty if there was none
	Code     int          `json:"code"`  // UpdateReadyNow and the others
	Computer string       `json:"computer,omitempty"`
	Linked   bool         `json:"linked"`
	Since    int64        `json:"since,omitempty"`
	Why      string       `json:"why,omitempty"`
	Tries    int          `json:"tries,omitempty"`
	Steps    []UpdateStep `json:"steps"`
	Went     []UpdateWent `json:"went,omitempty"`
	Apps     []UpdateApp  `json:"apps"`
	Server   string       `json:"server"` // its version
}

// hearsOn reports whether a wish to wait on is an answer to something.
func (u *updates) hearsOn() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	told := u.told
	u.told = false
	return told
}

// UpdateStep is one thing that it waits for.
type UpdateStep struct {
	wire.Step
	Title string `json:"title,omitempty"`  // of the session
	Long  bool   `json:"choose,omitempty"` // a person has to look at this one
}

// UpdateWent is how one session went on. State is "on", "waiting" or "not".
type UpdateWent struct {
	Session string `json:"session"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Why     string `json:"why,omitempty"`
}

// UpdateApp is one linked app.
type UpdateApp struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Run     string `json:"run"`
	Pauses  bool   `json:"pauses"` // it can be updated like this
}

// How an update is doing, as an exit code.
const (
	UpdateReadyNow = 0 // or it is done
	UpdateOffNow   = 1 // or there is none
	UpdateWaits    = 3
	UpdateChoose   = 4
)

// UpdateState tells how the last update is doing. Whoever asks is there, so it is
// not called off. With on, a person looked and wants to wait on. An agent with an
// outside model can read this too, so of a private session it only says that there
// is one.
func (s *Server) UpdateState(on bool) UpdateState {
	u := s.updates
	u.see()
	x := u.get()
	now := time.Now()
	if on && u.hearsOn() && len(x.choose(now, u.times)) > 0 {
		vain := x.Tries >= mostVain
		x, _ = u.change(x.ID, func(x *update) { x.Tries, x.Quiet = 0, now.Add(u.times.Again).UnixMilli() })
		if l := s.linkOf(x.Computer); l != nil && vain {
			l.send(wire.Command{Type: wire.Pausing, Pause: &wire.Pause{ID: x.ID, Do: wire.PauseGather}})
		}
	}
	out := UpdateState{Phase: x.Phase, Code: UpdateWaits, Since: x.Since, Why: x.Why, Tries: x.Tries, Steps: []UpdateStep{}, Apps: []UpdateApp{}, Server: Version()}
	look := x.choose(now, u.times)
	// Nothing happens while the app is away, and nobody knows for how long that is.
	away := x.active() && s.linkOf(x.Computer) == nil && x.Since <= now.Add(-u.times.Long).UnixMilli()
	switch {
	case x.Phase == wire.UpdateReady || x.Phase == wire.UpdateDone:
		out.Code = UpdateReadyNow
	case !x.active():
		out.Code = UpdateOffNow
	case len(look) > 0 || away:
		out.Code = UpdateChoose
		u.mu.Lock()
		u.told = true
		u.mu.Unlock()
	}
	title, open := map[string]string{}, map[string]bool{}
	list := s.store.List()
	for _, sum := range list {
		title[sum.ID], open[sum.ID] = sum.Title, !sum.Own
		if sum.Own {
			title[sum.ID] = "A private session"
		}
	}
	for _, y := range x.Steps {
		switch {
		case !open[y.Session]: // also one that is gone, because nobody knows what it was
			if y.Tool, y.Text, y.Why = "", "at work", ""; y.Kind == wire.StepQuestion {
				y.Text = "waits for an answer"
			}
		case y.Asked != "" && !open[y.Asked]:
			y.Why = ""
		}
		out.Steps = append(out.Steps, UpdateStep{y, title[y.Session], look[y.ID]})
	}
	for _, d := range s.devices.list() {
		s.mu.Lock()
		l := s.computers[d.ID]
		s.mu.Unlock()
		if d.ID == x.Computer {
			out.Computer, out.Linked = d.Name, l != nil
		}
		if l != nil {
			out.Apps = append(out.Apps, UpdateApp{d.Name, l.hello.Version, l.hello.Run, l.hello.Pauses})
		}
	}
	for _, y := range x.Went {
		if title[y.Session] != "" {
			state, why := s.wentOn(y)
			if why != "" && !open[y.Session] {
				why = "its turn ended"
			}
			out.Went = append(out.Went, UpdateWent{y.Session, title[y.Session], state, why})
		}
	}
	for _, sum := range list {
		if x.ID != "" && !x.active() && sum.Cut && sum.Computer == x.Computer && sum.Updated >= x.Since && sum.Updated <= x.Over+time.Minute.Milliseconds() && !slices.ContainsFunc(x.Went, func(y went) bool { return y.Session == sum.ID }) {
			out.Went = append(out.Went, UpdateWent{sum.ID, title[sum.ID], "not", "it was cut off in the middle of a step, so somebody has to press Go on"})
		}
	}
	return out
}

// choose names what a person has to look at, now that it takes so long.
func (x update) choose(now time.Time, t UpdateTimes) map[string]bool {
	look, long := map[string]bool{}, now.Add(-t.Long).UnixMilli()
	if x.Phase != wire.UpdateGathering || now.UnixMilli() < x.Quiet {
		return look
	}
	for _, y := range x.Steps {
		late := wire.Long(y.Kind) && x.Since <= long && y.Since <= long
		if x.Looks { // then only where none of them knows
			late = y.Person
		}
		if x.Tries >= mostVain || late {
			look[y.ID] = true
		}
	}
	if x.Tries >= mostVain {
		look[""] = true // also if nothing of it is left just now
	}
	return look
}

// wentOn looks whether a session got the message to go on, and what came of that.
func (s *Server) wentOn(x went) (state, why string) {
	evs, err := s.store.Events(x.Session, x.Seq, 0, 2000)
	if err != nil {
		return "not", err.Error()
	}
	for _, ev := range evs {
		switch {
		case ev.Kind == wire.Got && ev.ID == wire.User+":"+x.Message && ev.OK:
			return "on", ""
		case ev.Kind == wire.Done || ev.Kind == wire.Stopped:
			return "not", cmp.Or(clip(ev.Text, 300), "it was stopped before it began")
		}
	}
	return "waiting", ""
}

// ---- What the app tells ----

// paused hears how far the app is. It answers what else goes on through this server.
func (s *Server) paused(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.Paused
	if !read(w, r, 1<<20, &q) {
		return
	}
	if q.Ask != "" {
		s.leadFor(w, q, c)
		return
	}
	far := s.farSteps()
	// Any word but these is of a newer app: it does something, but is not ready.
	phase := wire.UpdateGathering
	switch q.Phase {
	case wire.UpdateHolding, wire.UpdateParked:
		phase = q.Phase
	}
	if phase == wire.UpdateParked && len(far) == 0 {
		phase = wire.UpdateReady
	}
	ok := false
	was := s.updates.get()
	x, _ := s.updates.change(q.ID, func(x *update) {
		if ok = x.active() && x.Computer == c.id && x.Run == q.Run; !ok {
			return
		}
		x.Phase, x.Tries, x.Ended, x.Steps, x.Looks = phase, q.Tries, q.Ended, q.Steps, q.Looks
		if x.Steps == nil {
			x.Steps = []wire.Step{}
		}
		if x.holds() || x.Tries > 0 {
			for _, y := range far {
				if !slices.ContainsFunc(x.Steps, func(z wire.Step) bool { return z.ID == y.ID }) {
					x.Steps = append(x.Steps, y)
				}
			}
		}
	})
	if !ok {
		http.Error(w, "this update does not go on any more", http.StatusGone)
		return
	}
	if was.Phase != x.Phase {
		log.Printf("update: %s", x.Phase)
	}
	if was.holds() && !x.holds() { // in vain, so what was held back goes on its way
		s.deliverAll(c.id)
	}
	reply(w, map[string]any{"far": far})
}

// leadFor answers who leads a session that cannot tell of its long work, with all
// that the app needs to ask that one. Without a lead that may know, it is for a
// person.
func (s *Server) leadFor(w http.ResponseWriter, q wire.Paused, c caller) {
	if x := s.updates.get(); !x.active() || x.ID != q.ID || x.Computer != c.id || x.Run != q.Run {
		http.Error(w, "this update does not go on any more", http.StatusGone)
		return
	}
	var out struct {
		Lead *wire.Command `json:"lead"`
	}
	if lead, err := s.asksLead(q.Ask, s.linkOf(c.id)); err == nil {
		out.Lead = &lead
	}
	reply(w, out)
}

// farSteps lists what goes on between computers. It ends if this server is replaced.
func (s *Server) farSteps() []wire.Step {
	s.fars.mu.Lock()
	defer s.fars.mu.Unlock()
	out := []wire.Step{}
	for id, x := range s.fars.all {
		if x.over.IsZero() {
			kind := wire.StepFar
			if x.ask != "" {
				kind = wire.StepQuestion
			}
			out = append(out, wire.Step{ID: id, Session: x.Session, Kind: kind, Tool: x.Do, Text: clip(cmp.Or(x.Command, x.Path), 300), Since: x.began.UnixMilli()})
		}
	}
	return out
}

// deliverAll sends all that a computer still has to get. What it has it knows.
func (s *Server) deliverAll(computer string) {
	for _, sum := range s.store.List() {
		if sum.Computer == computer {
			s.deliver(sum.ID, s.store.Pending(sum.ID))
		}
	}
}

// linkedFor is told that an app links, before it gets anything. Another start of
// the app is the end of an update, however far that was.
func (s *Server) linkedFor(l *link) {
	x := s.updates.get()
	switch {
	case x.active() && x.Computer == l.id && x.Run != l.hello.Run:
		if x.Phase == wire.UpdateReady {
			s.finishUpdate(x.ID, wire.UpdateDone, "")
		} else {
			s.finishUpdate(x.ID, wire.UpdateOff, "the app started anew before all was ready")
		}
	case x.active() && x.Computer == l.id:
		if l.hello.Paused != x.ID { // it let all go on, or never heard of it
			s.updates.change(x.ID, func(x *update) { x.Phase, x.Steps = wire.UpdateGathering, []wire.Step{} })
			l.send(wire.Command{Type: wire.Pausing, Pause: &wire.Pause{ID: x.ID, Do: wire.PauseGather}})
		}
		return
	case l.hello.Paused != "":
		l.send(wire.Command{Type: wire.Pausing, Pause: &wire.Pause{ID: l.hello.Paused, Do: wire.PauseLift}})
	}
	s.goOnParked(l.id) // also without a word of an update on disk
}

// ---- Its end ----

// watchUpdate calls an update off that nobody waits for any more.
func (s *Server) watchUpdate(id string) {
	u := s.updates
	for {
		time.Sleep(u.times.Look)
		u.mu.Lock()
		x, seen, done := u.now, u.seen, u.done
		u.mu.Unlock()
		switch {
		case x.ID != id || !x.active():
			return
		case x.Phase == wire.UpdateReady && time.Since(done) > u.times.Stale:
			s.endUpdate(id, wire.UpdateOff, "nothing was replaced for too long")
		case x.Phase != wire.UpdateReady && time.Since(seen) > u.times.Gone:
			s.endUpdate(id, wire.UpdateOff, "nobody waited for it any more")
		}
	}
}

// endUpdate ends an update while the same app is there, or is away.
func (s *Server) endUpdate(id, phase, why string) {
	x := s.updates.get()
	if !s.finishUpdate(id, phase, why) {
		return
	}
	if l := s.linkOf(x.Computer); l != nil {
		l.send(wire.Command{Type: wire.Pausing, Pause: &wire.Pause{ID: id, Do: wire.PauseLift}})
		s.deliverAll(x.Computer)
	}
}

// finishUpdate lets each session go on, on paper: sending that is for the caller.
func (s *Server) finishUpdate(id, phase, why string) bool {
	u := s.updates
	u.turn.Lock()
	defer u.turn.Unlock()
	x := u.get()
	if x.ID != id || !x.active() {
		return false
	}
	parked := map[string]bool{}
	for _, sum := range s.store.List() {
		parked[sum.ID] = sum.Parked
	}
	on := s.goOnParked(x.Computer)
	for _, id := range slices.Sorted(maps.Keys(x.Ended)) {
		if sum, err := s.store.Session(id); err != nil || parked[id] || sum.Computer != x.Computer || sum.State == wire.Failed || len(x.Ended[id]) == 0 {
			continue // it hears that with its turn, or it has a button
		}
		evs, err := s.store.AfterUpdate(id, wire.EndedText+"\n- "+strings.Join(x.Ended[id], "\n- "))
		if err != nil {
			log.Printf("storage: %v", err)
		}
		s.pushEvents(id, evs)
		on = append(on, byMessage(id, evs)...)
	}
	u.change(x.ID, func(x *update) {
		x.Phase, x.Why, x.Steps, x.Ended, x.Went, x.Over = phase, why, []wire.Step{}, nil, on, time.Now().UnixMilli()
	})
	log.Printf("update: %s %s", phase, why)
	s.pushState()
	return true
}

// goOnParked lets the parked sessions of a computer go on, each once.
func (s *Server) goOnParked(computer string) (on []went) {
	for _, sum := range s.store.List() {
		if sum.Computer != computer || !sum.Parked {
			continue
		}
		evs, err := s.store.GoOnParked(sum.ID)
		if err != nil {
			log.Printf("storage: %v", err)
		}
		s.pushEvents(sum.ID, evs)
		on = append(on, byMessage(sum.ID, evs)...)
	}
	return on
}

// parkedLate lets a session go on that was parked when its update had ended. The app
// may still be at that then, or its word of it was on its way.
func (s *Server) parkedLate(computer string) {
	u := s.updates
	u.turn.Lock() // else it could come between the look at what is parked and the end
	defer u.turn.Unlock()
	if x := u.get(); x.active() && x.Computer == computer {
		return // it goes on at the end of that one
	}
	for _, x := range s.goOnParked(computer) {
		s.deliver(x.Session, s.store.Pending(x.Session))
	}
}

// answeredParked lets a parked session go on once it has the last answer that it
// waited for. During an update that is for the end of it.
func (s *Server) answeredParked(id string) {
	u := s.updates
	u.turn.Lock()
	defer u.turn.Unlock()
	sum, err := s.store.Session(id)
	if err != nil || !sum.Parked || s.heldFor(sum.Computer) {
		return
	}
	evs, err := s.store.GoOnParked(id)
	if err != nil {
		log.Printf("storage: %v", err)
	}
	if len(evs) > 0 {
		s.pushEvents(id, evs)
		s.deliver(id, s.store.Pending(id))
	}
}

func byMessage(id string, evs []wire.Event) (out []went) {
	for _, ev := range evs {
		out = append(out, went{id, ev.ID, ev.Seq})
	}
	return out
}
