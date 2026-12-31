package server

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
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
	Now      bool                `json:"now,omitempty"`    // a person updates at once, so what runs is cut off
	Back     string              `json:"back,omitempty"`   // the new version did not work, and why; the old one is there again
	Left     string              `json:"left,omitempty"`   // what of the old one is not there again
	Closed   bool                `json:"closed,omitempty"` // somebody saw how it went, so the pages show it no more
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

	stopped map[string]time.Time // when a person stopped a step, by stepKey
	settled map[string][2]string // state and why of the sessions of which wentOn knows the end, by message
	sent    []byte               // what the pages have of it; needs latest of the server
}

// stopTakes is how long a step may take to end before it can be stopped once more.
const stopTakes = 30 * time.Second

func stepKey(y wire.Step) string { return y.ID + " " + strconv.FormatInt(y.Since, 10) }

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
	ErrStopping   = errors.New("this is being stopped already")
	ErrNoChoice   = errors.New("nobody has to choose now; somebody may have done that already")
	ErrGoesOn     = errors.New("this update still goes on")
	ErrNotReady   = errors.New("the sessions are not ready for that")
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
		u.now, u.stopped, u.settled = x, nil, nil
	}
	u.mu.Unlock()
	u.change(x.ID, func(x *update) { x.Tries, x.Quiet = 0, 0 })
	l.send(wire.Command{Type: wire.Pausing, Pause: &wire.Pause{ID: x.ID, Do: wire.PauseGather}})
	if fresh {
		s.beside(func() { s.watchUpdate(x.ID) })
	}
	s.pushUpdate()
	return nil
}

// StopStep ends one piece of long work, because a person says so.
func (s *Server) StopStep(id string) error { return s.stopStep(s.updates.get().ID, id) }

// stopStep does it for the update that the person saw.
func (s *Server) stopStep(update, id string) error {
	x := s.updates.get()
	l := s.linkOf(x.Computer)
	i := slices.IndexFunc(x.Steps, func(y wire.Step) bool { return y.ID == id })
	if x.ID != update || !x.active() || l == nil || i < 0 {
		return ErrNoStep
	}
	s.updates.see()
	if !s.updates.stops(stepKey(x.Steps[i])) {
		return ErrStopping // the session would hear of it twice
	}
	defer s.pushUpdate()
	if s.stopFars("The user stopped this for an update of Workmate. "+unsure, func(y *far) bool { return y.ID == id }) {
		return nil
	}
	if s.toolCalls.stop("The user stopped this for an update of Workmate.", func(y *toolCall) bool { return y.id == id }) {
		return nil
	}
	l.send(wire.Command{Type: wire.Pausing, Pause: &wire.Pause{ID: x.ID, Do: wire.PauseStop, Only: []string{id}, By: "the user"}})
	return nil
}

// stops notes that a person stops a step, and reports whether nobody just did.
func (u *updates) stops(key string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if time.Since(u.stopped[key]) < stopTakes {
		return false
	}
	if u.stopped == nil {
		u.stopped = map[string]time.Time{}
	}
	u.stopped[key] = time.Now()
	return true
}

// CallOff lets all go on.
func (s *Server) CallOff() error { return s.callOff(s.updates.get().ID) }

func (s *Server) callOff(id string) error {
	if !s.endUpdate(id, wire.UpdateOff, "a person called it off") {
		return ErrNoUpdate
	}
	return nil
}

// waitOn is the wish of a person to wait on, and to be asked again later.
func (s *Server) waitOn(id string) error {
	u, now := s.updates, time.Now()
	asked, vain := false, false
	x, _ := u.change(id, func(x *update) {
		if asked = x.active() && len(x.choose(now, u.times)) > 0; asked {
			vain = x.Tries >= mostVain
			x.Tries, x.Quiet = 0, now.Add(u.times.Again).UnixMilli()
		}
	})
	switch {
	case x.ID != id || !x.active():
		return ErrNoUpdate
	case !asked:
		return ErrNoChoice
	}
	u.see()
	u.hearsOn() // what somebody heard before has its answer now
	if l := s.linkOf(x.Computer); l != nil && vain {
		l.send(wire.Command{Type: wire.Pausing, Pause: &wire.Pause{ID: x.ID, Do: wire.PauseGather}})
	}
	s.pushUpdate()
	return nil
}

// QuitApp asks the app to close, once its sessions are at a safe point, so that it
// can be replaced. An app that does not know this goes on.
func (s *Server) QuitApp() error {
	x := s.updates.get()
	l := s.linkOf(x.Computer)
	switch {
	case x.Phase != wire.UpdateReady:
		return ErrNotReady
	case l == nil || l.hello.Run != x.Run:
		return ErrNoComputer
	}
	s.updates.see()
	l.send(wire.Command{Type: wire.Pausing, Pause: &wire.Pause{ID: x.ID, Do: wire.PauseQuit}})
	return nil
}

// WentBack is told by the program that replaces: the new version did not work, so the
// old one comes back.
func (s *Server) WentBack(why string) error { return s.wentBack(why, "") }

// NotBack is told instead if not all of the old version came back, with what did not.
func (s *Server) NotBack(why, left string) error {
	return s.wentBack(why, cmp.Or(clip(left, 600), "nobody said what"))
}

func (s *Server) wentBack(why, left string) error {
	x := s.updates.get()
	if x.ID == "" {
		return ErrNoUpdate
	}
	s.updates.change(x.ID, func(x *update) {
		x.Back, x.Left, x.Closed = cmp.Or(clip(why, 600), "nobody said why"), left, false
	})
	s.pushUpdate()
	return nil
}

func (u *updates) see() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.seen = time.Now()
}

// UpdateState is what a script and a person see of an update.
type UpdateState struct {
	Phase      string       `json:"phase"` // of the last update; empty if there was none
	Code       int          `json:"code"`  // UpdateReadyNow and the others
	Computer   string       `json:"computer,omitempty"`
	ComputerID string       `json:"computerID,omitempty"` // two can have the same name
	Run        string       `json:"run,omitempty"`        // the start of the app that it is about
	Linked     bool         `json:"linked"`
	Since      int64        `json:"since,omitempty"`
	Why        string       `json:"why,omitempty"`
	Tries      int          `json:"tries,omitempty"`
	Steps      []UpdateStep `json:"steps"`
	Went       []UpdateWent `json:"went,omitempty"`
	Apps       []UpdateApp  `json:"apps"`
	Server     string       `json:"server"` // its version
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
	ID      string `json:"id,omitempty"`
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
// outside model can read this too, so of a session on a local model it only says that there
// is one. The page is for people, and shows all of it; see updateShown.
func (s *Server) UpdateState(on bool) UpdateState {
	u := s.updates
	u.see()
	if on && u.hearsOn() {
		s.waitOn(u.get().ID)
	}
	x, now := u.get(), time.Now()
	out := UpdateState{Phase: x.Phase, Run: x.Run, ComputerID: x.Computer, Code: UpdateWaits, Since: x.Since, Why: x.Why, Tries: x.Tries, Steps: []UpdateStep{}, Apps: []UpdateApp{}, Server: Version()}
	look := x.choose(now, u.times)
	away := s.awayFor(x, now)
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
	list := s.store.List()
	title, open := titles(list), map[string]bool{}
	for _, sum := range list {
		if open[sum.ID] = !sum.Own; sum.Own {
			title[sum.ID] = "A session on a local model"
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
			out.Apps = append(out.Apps, UpdateApp{d.Name, d.ID, l.hello.Version, l.hello.Run, l.hello.Pauses})
		}
	}
	out.Went = s.howWent(x, list, title)
	for i, y := range out.Went {
		if y.Why != "" && !open[y.Session] {
			out.Went[i].Why = "the page says why"
		}
	}
	return out
}

func titles(list []wire.Session) map[string]string {
	title := map[string]string{}
	for _, sum := range list {
		title[sum.ID] = sum.Title
	}
	return title
}

// awayFor reports whether the app is away for long. Nothing happens then, and nobody
// knows for how long that is.
func (s *Server) awayFor(x update, now time.Time) bool {
	return x.active() && s.linkOf(x.Computer) == nil && x.Since <= now.Add(-s.updates.times.Long).UnixMilli()
}

// howWent tells of each session how it went on after an update.
func (s *Server) howWent(x update, list []wire.Session, title map[string]string) (out []UpdateWent) {
	for _, y := range x.Went {
		if title[y.Session] != "" {
			state, why := s.wentOn(y)
			out = append(out, UpdateWent{y.Session, title[y.Session], state, why})
		}
	}
	for _, sum := range list {
		if x.ID != "" && !x.active() && sum.Cut && sum.Computer == x.Computer && sum.Updated >= x.Since && sum.Updated <= x.Over+time.Minute.Milliseconds() && !slices.ContainsFunc(x.Went, func(y went) bool { return y.Session == sum.ID }) {
			out = append(out, UpdateWent{sum.ID, title[sum.ID], "not", "it was cut off in the middle of a step, so somebody has to press Go on"})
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
	u := s.updates
	u.mu.Lock()
	known, is := u.settled[x.Message]
	u.mu.Unlock()
	if is {
		return known[0], known[1]
	}
	evs, err := s.store.Events(x.Session, x.Seq, 0, 2000)
	if err != nil {
		return "not", err.Error()
	}
	defer func() {
		if state != "waiting" {
			u.mu.Lock()
			defer u.mu.Unlock()
			if u.settled == nil {
				u.settled = map[string][2]string{}
			}
			u.settled[x.Message] = [2]string{state, why}
		}
	}()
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
		s.supervisorFor(w, q, c)
		return
	}
	if x := s.updates.get(); q.Now && x.active() && x.ID == q.ID && x.Computer == c.id && x.Run == q.Run {
		s.stopFars("The user updated Workmate at once. "+unsure, func(*far) bool { return true })
		s.toolCalls.stop("The user updated Workmate at once.", func(*toolCall) bool { return true })
	}
	far := append(s.farSteps(), s.toolCalls.steps()...)
	// Any word but these is of a newer app: it does something, but is not ready.
	phase := wire.UpdateGathering
	switch q.Phase {
	case wire.UpdateHolding, wire.UpdateParked:
		phase = q.Phase
	}
	if phase == wire.UpdateParked && len(far) == 0 {
		phase = wire.UpdateReady
	}
	s.privates.leaveOut(&q)
	ok, was := false, update{}
	x, _ := s.updates.change(q.ID, func(x *update) {
		was = *x
		if ok = x.active() && x.Computer == c.id && x.Run == q.Run; !ok {
			return
		}
		x.Phase, x.Tries, x.Ended, x.Steps, x.Looks, x.Now = phase, q.Tries, q.Ended, q.Steps, q.Looks, x.Now || q.Now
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
	if was.holds() != x.holds() { // at its end the pages get every row
		s.pushUnread(c.id)
	}
	s.pushUpdate()
	reply(w, map[string]any{"far": far})
}

// pushUnread gives every page the rows of a computer in which something waits, because that waits for
// another reason now.
func (s *Server) pushUnread(computer string) {
	for _, x := range s.store.List() {
		if x.Computer == computer && len(x.Unread) > 0 {
			s.pushRow(x.ID)
		}
	}
}

// supervisorFor answers who leads a session that cannot tell of its long work, with all
// that the app needs to ask that one. Without a supervisor that may know, it is for a
// person.
func (s *Server) supervisorFor(w http.ResponseWriter, q wire.Paused, c caller) {
	if x := s.updates.get(); !x.active() || x.ID != q.ID || x.Computer != c.id || x.Run != q.Run {
		http.Error(w, "this update does not go on any more", http.StatusGone)
		return
	}
	var out struct {
		Supervisor *wire.Command `json:"lead"`
	}
	if supervisor, err := s.asksSupervisor(q.Ask, s.linkOf(c.id)); err == nil {
		out.Supervisor = &supervisor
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
			s.deliverAgain(sum.ID)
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

// ---- What the pages show ----

// shownUpdate is what a page shows of an update. Steps are in the order to show them.
type shownUpdate struct {
	ID       string       `json:"id"`
	Computer string       `json:"computer"` // its ID
	Phase    string       `json:"phase"`
	Choose   bool         `json:"choose"` // a person has to
	Vain     bool         `json:"vain"`   // because holding failed too often
	Away     bool         `json:"away"`   // the app is, for long
	Since    int64        `json:"since"`
	Over     int64        `json:"over,omitempty"`
	Quiet    int64        `json:"quiet,omitempty"` // nobody is asked before then
	Why      string       `json:"why,omitempty"`
	Now      bool         `json:"now,omitempty"`
	Back     string       `json:"back,omitempty"`
	Left     string       `json:"left,omitempty"`
	Steps    []shownStep  `json:"steps"`
	Went     []UpdateWent `json:"went"`
}

type shownStep struct {
	UpdateStep
	Stopping bool `json:"stopping,omitempty"`
}

// updateShown gives nothing if there is nothing to show. Unlike UpdateState it does
// not count as somebody who waits: a page can be open for days.
func (s *Server) updateShown() *shownUpdate {
	u, now := s.updates, time.Now()
	x := u.get()
	if x.ID == "" || x.Closed {
		return nil
	}
	look, list := x.choose(now, u.times), s.store.List()
	title := titles(list)
	out := &shownUpdate{ID: x.ID, Computer: x.Computer, Phase: x.Phase, Choose: len(look) > 0, Vain: look[""], Away: s.awayFor(x, now),
		Since: x.Since, Over: x.Over, Why: x.Why, Now: x.Now, Back: x.Back, Left: x.Left, Steps: []shownStep{}, Went: []UpdateWent{}}
	if x.active() && now.UnixMilli() < x.Quiet {
		out.Quiet = x.Quiet
	}
	for _, y := range x.Steps {
		u.mu.Lock()
		stopping := time.Since(u.stopped[stepKey(y)]) < stopTakes
		u.mu.Unlock()
		y.Tool, y.Text, y.Why = clip(y.Tool, 100), clip(y.Text, 300), clip(y.Why, 600)
		if y.Kind == wire.StepTidying {
			y.Since = 0 // it is another one each time
		}
		if !look[y.ID] {
			y.Sign = 0 // each sign would be news
		}
		out.Steps = append(out.Steps, shownStep{UpdateStep{y, title[y.Session], look[y.ID]}, stopping})
	}
	slices.SortStableFunc(out.Steps, func(a, b shownStep) int {
		first := func(x bool) int {
			if x {
				return 0
			}
			return 1
		}
		return cmp.Or(first(a.Long)-first(b.Long), first(a.Since > 0)-first(b.Since > 0), cmp.Compare(a.Since, b.Since), cmp.Compare(a.ID, b.ID))
	})
	if !x.active() {
		out.Went = append(out.Went, s.howWent(x, list, title)...)
		for _, sum := range list {
			if sum.Parked && sum.State == wire.Asking && sum.Computer == x.Computer {
				out.Went = append(out.Went, UpdateWent{sum.ID, sum.Title, "asks", ""})
			}
		}
	}
	return out
}

// pushUpdate tells every page how the update is, if that is news.
func (s *Server) pushUpdate() {
	s.latest.Lock()
	defer s.latest.Unlock()
	if b := sse("update", s.updateShown()); !bytes.Equal(b, s.updates.sent) {
		s.updates.sent = b
		s.push(b)
	}
}

// updateMoved looks at new steps of a session: one of them can say how it went on
// after an update.
func (s *Server) updateMoved(evs []wire.Event) {
	x := s.updates.get()
	if x.ID == "" || x.Closed || x.active() || !slices.ContainsFunc(evs, func(ev wire.Event) bool {
		return slices.Contains([]string{wire.Got, wire.Done, wire.Stopped, wire.User}, ev.Kind)
	}) {
		return
	}
	s.pushUpdate()
}

// updateWord carries out a button of a person. A computer that runs agents has none,
// because an agent there could press it.
func (s *Server) updateWord(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove {
		http.Error(w, "a computer that runs agents cannot do this; use a phone, or the Workmate window of the computer that is updated", http.StatusForbidden)
		return
	}
	s.pressed(w, r, "")
}

// updateHere takes the same from the window of the computer that is updated. The app
// signs with its key, and the window is on no port.
func (s *Server) updateHere(w http.ResponseWriter, r *http.Request, c caller) { s.pressed(w, r, c.id) }

// pressed does what the commands of the same name do, for the update that the person
// saw. With a computer it only does that for an update of that one.
func (s *Server) pressed(w http.ResponseWriter, r *http.Request, computer string) {
	var q struct{ ID, Do, Step string }
	if !read(w, r, 4<<10, &q) {
		return
	}
	if q.Do == wire.UpdateStart || q.Do == wire.UpdateNow {
		// The app does that itself, for who sits at its window, and asks nothing here.
		http.Error(w, "only the Workmate window on the computer that is updated can begin an update", http.StatusForbidden)
		return
	}
	if q.ID == "" {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	if x := s.updates.get(); computer != "" && x.ID == q.ID && x.Computer != computer {
		http.Error(w, "this is an update of another computer; use a phone, or the Workmate window there", http.StatusForbidden)
		return
	}
	var err error
	switch q.Do {
	case "stop":
		err = s.stopStep(q.ID, q.Step)
	case "wait":
		err = s.waitOn(q.ID)
	case "cancel":
		err = s.callOff(q.ID)
	case "close":
		err = s.closeUpdate(q.ID)
	default:
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	switch err {
	case nil:
		w.WriteHeader(http.StatusNoContent)
		return
	case ErrNoUpdate:
		err = errors.New("this update is over already")
	case ErrNoStep:
		err = errors.New("the update does not wait for this any more, or its computer is off")
	}
	http.Error(w, err.Error(), http.StatusConflict)
}

// closeUpdate is for a person who saw how an update went.
func (s *Server) closeUpdate(id string) error {
	goes := false
	x, _ := s.updates.change(id, func(x *update) {
		if goes = x.active(); !goes {
			x.Closed = true
		}
	})
	switch {
	case x.ID != id:
		return ErrNoUpdate
	case goes:
		return ErrGoesOn
	}
	s.pushUpdate()
	return nil
}

// ---- Its end ----

// watchUpdate calls an update off that nobody waits for any more.
func (s *Server) watchUpdate(id string) {
	u := s.updates
	for s.rests(u.times.Look) {
		u.mu.Lock()
		x, seen, done := u.now, u.seen, u.done
		u.mu.Unlock()
		// Who waits on without a script is asked again first, and then has as long to choose.
		if asks := time.UnixMilli(x.Quiet); asks.After(seen) {
			seen = asks
		}
		switch {
		case x.ID != id || !x.active():
			return
		case x.Phase == wire.UpdateReady && time.Since(done) > u.times.Stale:
			s.endUpdate(id, wire.UpdateOff, "nothing was replaced for too long")
		case x.Phase != wire.UpdateReady && time.Since(seen) > u.times.Gone:
			s.endUpdate(id, wire.UpdateOff, "nobody waited for it any more")
		}
		s.pushUpdate() // a person can have to choose because of the time alone
	}
}

// endUpdate ends an update while the same app is there, or is away. It reports
// whether that was still to do.
func (s *Server) endUpdate(id, phase, why string) bool {
	x := s.updates.get()
	if !s.finishUpdate(id, phase, why) {
		return false
	}
	if l := s.linkOf(x.Computer); l != nil {
		l.send(wire.Command{Type: wire.Pausing, Pause: &wire.Pause{ID: id, Do: wire.PauseLift}})
		s.deliverAll(x.Computer)
		s.lookHeld(x.Computer)
	}
	return true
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
		sum, err := s.store.Session(id)
		if err != nil || parked[id] || sum.Computer != x.Computer || sum.State == wire.Failed || len(x.Ended[id]) == 0 {
			continue // it hears that with its turn, or it has a button
		}
		s.choosing.Lock()
		evs, err := s.store.AfterUpdate(id, wire.EndedText+"\n- "+strings.Join(x.Ended[id], "\n- "), s.full(sum, s.store.Going(id))...)
		s.choosing.Unlock()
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
	s.pushUpdate()
	return true
}

// goOnParked lets the parked sessions of a computer go on, each once. For the update that
// is the end of it, also for one that waits then because its account is used up.
func (s *Server) goOnParked(computer string) (on []went) {
	for _, sum := range s.store.List() {
		if sum.Computer != computer || !sum.Parked {
			continue
		}
		s.choosing.Lock()
		evs, err := s.store.GoOnParked(sum.ID, s.full(sum, s.store.Going(sum.ID))...)
		s.choosing.Unlock()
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
		s.deliverAgain(x.Session)
	}
	s.lookHeld(computer)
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
	s.choosing.Lock()
	evs, err := s.store.GoOnParked(id, s.full(sum, s.store.Going(id))...)
	s.choosing.Unlock()
	if err != nil {
		log.Printf("storage: %v", err)
	}
	if len(evs) > 0 {
		s.pushEvents(id, evs)
		s.deliverAgain(id)
		s.lookHeld(sum.Computer)
	}
}

func byMessage(id string, evs []wire.Event) (out []went) {
	for _, ev := range evs {
		if !store.ForAgent(ev.Kind) {
			continue // it waits for a usage limit
		}
		out = append(out, went{id, ev.ID, ev.Seq})
	}
	return out
}
