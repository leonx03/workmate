package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	prsEvery = time.Minute
	prsFor   = 7 * 24 * time.Hour // how long to look for a first pull request after the last turn
	copyTime = 5 * time.Minute    // for making a copy of a large repository
)

// work is what this computer knows of the files of one session.
type work struct {
	Dir      string    `json:"dir,omitempty"`    // its own copy
	Folder   string    `json:"folder,omitempty"` // the linked one
	Account  string    `json:"account,omitempty"`
	Real     string    `json:"real,omitempty"` // the full name of its model
	Uses     []string  `json:"uses,omitempty"` // the accounts and models that a person let in
	Out      string    `json:"out,omitempty"`  // the account and model that a person let out of the sandbox, to use this computer
	Wide     string    `json:"wide,omitempty"` // the same, for all that is outside it; a yes from before there was one question for that has none
	Place    string    `json:"place,omitempty"`
	Box      string    `json:"box,omitempty"`      // its own copy in the sandbox
	Allow    []string  `json:"allow,omitempty"`    // an account and a kind of thing, that a person approved for this session
	Reads    []string  `json:"reads,omitempty"`    // elsewhere, that a person let it read
	Base     string    `json:"base,omitempty"`     // the last commit that is outside the sandbox
	Put      string    `json:"put,omitempty"`      // of a folder without git: the commit that is in the folder
	Branch   string    `json:"branch,omitempty"`   // that the copy is on
	Repos    []string  `json:"repos,omitempty"`    // on GitHub
	Branches []string  `json:"branches,omitempty"` // that the session committed on
	Made     []wire.PR `json:"made,omitempty"`     // pull requests it made with gh; only the place
	PRs      []wire.PR `json:"prs,omitempty"`
	Active   int64     `json:"active,omitempty"`   // Unix milliseconds
	Added    []string  `json:"addedIDs,omitempty"` // of the files that people added; each names a folder

	Role   string            `json:"role,omitempty"` // of a supervisor
	Model  string            `json:"model,omitempty"`
	Seen   map[string]string `json:"seen,omitempty"`   // files of such a folder that somebody else changed, as a hash
	Told   map[string]string `json:"told,omitempty"`   // the notes that the conversation of each account has, as a hash; empty if that is not sure
	First  map[string]string `json:"first,omitempty"`  // the same, of what each began with, which a summary leaves there; none if it is from before this was kept
	Packed map[string]bool   `json:"packed,omitempty"` // those where a summary took the place of what changed since First
	Copies []repoCopy        `json:"copies,omitempty"` // of the linked repositories, if the folder has those
	Hosts  []string          `json:"hosts,omitempty"`  // that a person let its sandbox reach
	Places []string          `json:"places,omitempty"` // here, that a person let it read with use_computer; also of a session on another computer
	Kept   []agent.Kept      `json:"kept,omitempty"`   // what it asked when it was stopped for an update
	Temp   string            `json:"temp,omitempty"`   // the folder for temporary files that its last agent here started with, if that is its own
	Apart  bool              `json:"apart,omitempty"`  // it has no linked folder; Folder is one of its own
	Been   map[string]string `json:"been,omitempty"`   // where that was as the conversation of each account knows it, empty once that heard of the new place; under "" for each account that is not named
	Was    string            `json:"was,omitempty"`    // the same of one from before this went by account; open makes it Been
	Lands  []toLand          `json:"lands,omitempty"`  // pull requests that it wants merged once their checks are green; never changed, only replaced

	Tools []sessionTool `json:"tools,omitempty"` // of outside, that a person let it use
	Cards []askedCard   `json:"cards,omitempty"` // that it asked for a tool with, and that brought no yes

	Outside bool `json:"outside,omitempty"` // its conversation surely never had an own model; not known of one from before this was kept

	list  []wire.Folder // of who comes from another computer: the folders here, with its rights in them
	waits bool          // for one that asks before each thing it does here
	now   []wire.Folder // for one without a linked folder: the rules of one judgement; see judging
	use   string        // for a tool that is carried out: what the agent calls that; see agent.Host.AnsweredOr
	id    string        // of the session, if it is known here
	only  bool          // for the turn that begins: its agent only uses this model; see agent.Job.Only
}

// guest reports whether this is not a session of this computer, but one on another
// that asks something here; see App.visit.
func (w work) guest() bool { return w.list != nil }

// outside is a session as it is where it left its sandbox.
func (w work) outside() work {
	w.Place = wire.Direct
	return w
}

// rules gives the linked folders with the rights that count for a session. One
// without a linked folder has its own one among them; see withOwn.
func (a *App) rules(w work) []wire.Folder {
	if w.guest() {
		return w.list
	}
	if w.now != nil {
		return w.now
	}
	return a.withOwn(a.Config().Folders, w)
}

// judging gives a session for one judgement about it, with one list of rules for all of
// that. For a session without a linked folder each list is a new one. It is not for what
// waits for a person: after that other rules can count.
func (a *App) judging(session string) work {
	w := a.works.get(session)
	if w.Apart {
		w.now = a.rules(w)
	}
	return w
}

// works keeps the work of all sessions, also on disk.
type works struct {
	mu      sync.Mutex
	path    string
	all     map[string]*work
	fresh   map[string]bool          // sessions to look at now
	bring   map[string]bool          // of those, the ones whose commits still have to leave the sandbox
	making  map[string]bool          // tools that make a pull request
	last    map[string]chan struct{} // closed when the last message of a session is on its way
	rests   map[string]bool          // of those sessions, the ones that only wait for room on a drive; see App.onTheWay
	halts   []*halting               // messages on their way to an agent
	wake    chan struct{}
	pending underway
	behind  bool            // the disk still has what is gone here
	leaving map[string]bool // sessions that were deleted, as long as Workmate cleans up after them
	offs    int             // how often the use from sessions was switched off
	asked   map[string]int  // by session, how often that was when it last asked to leave its sandbox

	at func(place string) // for tests: it can hold up who is at atLooked or atCounts
}

// underway counts what is not done yet, as a WaitGroup does. But that panics if something
// begins just when a wait for the rest ends. Here it can: a message comes in at any
// moment, and while the app closes, an update can still wake an agent.
type underway struct {
	mu   sync.Mutex
	n    int
	none chan struct{} // closed when n is 0 again
}

func (u *underway) Go(f func()) {
	u.mu.Lock()
	if u.n++; u.n == 1 {
		u.none = make(chan struct{})
	}
	u.mu.Unlock()
	go func() {
		defer func() {
			u.mu.Lock()
			defer u.mu.Unlock()
			if u.n--; u.n == 0 {
				close(u.none)
			}
		}()
		f()
	}()
}

// Wait returns once nothing is left, also of what began while it waited.
func (u *underway) Wait() {
	for {
		u.mu.Lock()
		n, none := u.n, u.none
		u.mu.Unlock()
		if n == 0 {
			return
		}
		<-none
	}
}

func (w *works) open(path string) error {
	w.path, w.all, w.fresh, w.bring, w.making, w.last = path, map[string]*work{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]chan struct{}{}
	w.wake = make(chan struct{}, 1)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &w.all); err != nil {
		return err
	}
	for _, x := range w.all {
		if x != nil { // the server cannot refuse a merge without a name
			x.Lands = slices.DeleteFunc(x.Lands, func(y toLand) bool { return y.ID == "" })
			if x.Was != "" {
				x.Been, x.Was = map[string]string{"": x.Was}, ""
			}
		}
	}
	return nil
}

// change alters what is known of a session, and returns a copy of it.
func (w *works) change(session string, f func(*work)) work {
	w.mu.Lock()
	defer w.mu.Unlock()
	x := w.all[session]
	if x == nil {
		x = &work{}
		w.all[session] = x
	}
	f(x)
	// If this fails, it is found again after the next turn.
	if b, err := json.Marshal(w.all); err == nil {
		store.WriteFile(w.path, b)
	}
	return *x
}

// surely is change for what must be on disk. Otherwise nothing changes.
func (w *works) surely(session string, f func(*work)) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	old, now := w.all[session], &work{}
	if old != nil {
		*now = *old
	}
	f(now)
	w.all[session] = now
	b, err := json.Marshal(w.all)
	if err == nil {
		err = store.WriteFile(w.path, b)
	}
	if err != nil {
		if w.all[session] = old; old == nil {
			delete(w.all, session)
		}
	}
	return err
}

// gone is surely for what is taken away. Here that is always so. With an error the
// disk still has it, and each next write takes it off there too.
func (w *works) gone(session string, f func(*work)) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if x := w.all[session]; x != nil {
		now := *x
		f(&now)
		w.all[session] = &now
	}
	b, err := json.Marshal(w.all)
	if err == nil {
		err = store.WriteFile(w.path, b)
	}
	w.behind = err != nil
	return err
}

// stays reports whether something that is gone here can still be on disk.
func (w *works) stays() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.behind
}

// leaves notes that Workmate cleans up after a session that was deleted, or that
// this ended.
func (w *works) leaves(session string, on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.leaving == nil {
		w.leaving = map[string]bool{}
	}
	if w.leaving[session] = on; !on {
		delete(w.leaving, session)
	}
}

// drop forgets a session.
func (w *works) drop(session string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.all, session)
	delete(w.fresh, session)
	delete(w.bring, session)
	delete(w.asked, session)
	if b, err := json.Marshal(w.all); err == nil {
		store.WriteFile(w.path, b)
	}
}

func (w *works) get(session string) work {
	w.mu.Lock()
	defer w.mu.Unlock()
	if x := w.all[session]; x != nil {
		y := *x
		y.id = session
		return y
	}
	return work{id: session}
}

// told gives the hashes of all notes that a conversation has, or began with.
func (w *works) told() map[string]bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	all := map[string]bool{}
	for _, x := range w.all {
		for _, list := range []map[string]string{x.Told, x.First} {
			for _, hash := range list {
				all[hash] = true
			}
		}
	}
	return all
}

// preparing lists the sessions whose agent is about to start.
func (a *App) preparing() []string {
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	return slices.Collect(maps.Keys(a.works.last))
}

// onTheWay is preparing without the sessions that only wait for room on a drive. That can take
// days, and until it ends nothing of them is here. Who goes by this keeps them from beginning
// first, and looks after that: a session is in here again before it looks whether it may go on.
func (a *App) onTheWay() []string {
	defer a.works.isAt(atLooked) // once the lock is free
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	return slices.DeleteFunc(slices.Collect(maps.Keys(a.works.last)), func(id string) bool { return a.works.rests[id] })
}

// The two places where the order counts.
const (
	atLooked = "looked" // somebody knows who is on the way, and did nothing with it yet
	atCounts = "counts" // a session that waited for room on a drive is about to be on the way again
)

func (w *works) isAt(place string) {
	if w.at != nil {
		w.at(place)
	}
}

// resting notes that a session only waits for room on a drive, or that this is over.
func (w *works) resting(session string, on bool) {
	if !on {
		w.isAt(atCounts)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.rests == nil {
		w.rests = map[string]bool{}
	}
	if w.rests[session] = on; !on {
		delete(w.rests, session)
	}
}

// working lists the sessions that would notice it if they were stopped now,
// each once and always in the same order.
func (a *App) working() []string {
	all := append(a.preparing(), slices.DeleteFunc(a.opt.Agent.Live(), func(id string) bool { return !a.opt.Agent.Working(id) })...)
	slices.Sort(all)
	return slices.Compact(all)
}

// errDropped is why the preparation of a message ends when a person takes it back or stops it, or
// when the server has it again, and not because the app stops.
var errDropped = errors.New("a person took this back or stopped it, or it comes again")

// halting takes a message back that is on its way to an agent.
type halting struct {
	session string
	message string
	folder  string // where it will work; a new session has nothing else yet
	apart   bool   // that is no linked folder
	cancel  context.CancelFunc

	begun   bool          // its turn came, after what was asked before it
	back    bool          // a person takes it back, so nothing is told of an end
	kept    bool          // that worked: no agent has it, or gets it
	again   bool          // the server has it again and sends it once more, so nothing of this one counts
	remains bool          // it never goes back to the server, because its end is told here
	over    chan struct{} // closed when it is with an agent, or ended
}

// errComesAgain is for a message that went back to the server while it was made ready. Nobody hears it.
var errComesAgain = errors.New("this message comes again")

// sendsBack leaves the messages of a session that are still being made ready to the server, and
// names them. What a person has back already does not come again.
func (w *works) sendsBack(all *held, session string) (ids []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, h := range w.halts {
		if h.session == session && !h.remains && !h.kept && all.leave(session, h.message) {
			h.again = true
			h.cancel()
			ids = append(ids, h.message)
		}
	}
	return ids
}

// begins takes a message off the list of what waits here, unless the server has it again.
func (w *works) begins(all *held, session, id string) (was, again bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if h := w.first(session, id); h != nil && h.again {
		return false, true
	}
	return all.leave(session, id), false
}

// comesAgain reports whether the server has a message again that an agent would get now.
func (w *works) comesAgain(session, id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	h := w.first(session, id)
	return h != nil && h.again
}

// remains keeps a message here, because its end is told now.
func (w *works) remains(session, id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if h := w.first(session, id); h != nil {
		h.remains = true
	}
}

// ends is that for who makes it ready. It says no if the server has the message again: then
// nothing is told of an end.
func (w *works) ends(h *halting) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	h.remains = !h.again
	return h.remains
}

// first finds who makes a message ready now. The same one can be there twice, once the server sent
// it again, and they go in order. The caller holds the lock.
func (w *works) first(session, id string) *halting {
	for _, h := range w.halts {
		if h.session == session && h.message == id {
			return h
		}
	}
	return nil
}

// prepare gives the session its own copy of the folder, and then the message to
// its agent. A copy of a large repository takes a while, so the connection does
// not wait for it. The messages of one session keep their order.
func (a *App) prepare(life context.Context, c wire.Command, job agent.Job) {
	a.prepareFor(life, c, job, nil)
}

// prepareFor is prepare. With woke there is no message: the agent only has to be
// there, woke hears once whether it is, and the session shows nothing of it.
func (a *App) prepareFor(life context.Context, c wire.Command, job agent.Job, woke func(error)) {
	a.prepareSince(life, c, job, woke, a.moves.finished(), false)
}

// prepareSince is that for a message that came when so many folders had got another name. With
// later nobody looked yet whether it may start in its folder.
func (a *App) prepareSince(life context.Context, c wire.Command, job agent.Job, woke func(error), since int, later bool) {
	ctx, ends := context.WithCancelCause(life)
	cancel := func() { ends(errDropped) }
	mine := &halting{session: c.Session, message: job.Message, folder: c.Folder, apart: c.Apart, cancel: cancel, over: make(chan struct{})}
	a.works.mu.Lock()
	a.works.halts = append(a.works.halts, mine)
	a.works.mu.Unlock()
	a.mu.Lock()
	if a.comesAnew(c.Session) { // others were given back just when this one came
		a.returns(c.Session)
	}
	a.mu.Unlock()
	a.works.inOrder(c.Session, func() {
		defer func() {
			a.works.mu.Lock()
			a.works.halts = slices.DeleteFunc(a.works.halts, func(h *halting) bool { return h == mine })
			a.works.mu.Unlock()
			cancel()
			close(mine.over)
		}()
		if !a.works.comes(mine) {
			return
		}
		// halted tells that a person stopped this before the agent had the
		// message. If it is the app that stops, the server still has it, and
		// sends it again.
		halted := func() {
			if woke != nil {
				woke(context.Canceled)
			} else if life.Err() == nil && !a.works.keeps(mine, true) && a.works.ends(mine) {
				a.stopped(c.Session, job.Message)
			}
		}
		refuse := func(why string) {
			if woke != nil {
				woke(errors.New(why))
				return
			}
			if a.works.ends(mine) {
				a.refuse(c.Session, job.Message, why)
			}
		}
		defer a.update.leave(c.Session)
		if a.update.enter(ctx, c.Session) != nil {
			halted()
			return
		}
		if woke == nil { // first, so that all below is looked at after it
			waited, err := a.waitForDrive(ctx, c, job.Account)
			if err != nil && ctx.Err() != nil {
				halted()
				return
			} else if err != nil {
				refuse(err.Error())
				return
			}
			later = later || waited
		}
		if waited, err := a.passes(ctx, since, &c, &job, mine); err != nil {
			halted()
			return
		} else if err := a.moves.heldAt(c.Folder); err != nil && !c.Apart {
			refuse(err.Error())
			return
		} else if later || waited || a.moves.finished() > since {
			if err := a.startable(c); err != nil {
				refuse(err.Error())
				return
			}
		}
		if c.Place == wire.Direct {
			if a.passGate(ctx, c.Session, woke != nil) != nil {
				halted()
				return
			}
		}
		// The rights follow from these two, so a session keeps them, whatever
		// the server says.
		if w := a.works.get(c.Session); w.Folder != "" && (w.Folder != c.Folder || w.Place != c.Place || w.Apart != c.Apart) {
			refuse("a session cannot move to another folder or place")
			return
		}
		if c.Apart {
			if err := a.ownFolder(c); err != nil {
				refuse(err.Error())
				return
			}
		}
		real := a.realModel(ctx, job.Account, c.Model)
		if c.Model == "" && real == "" {
			// The agent gets the name of the model that it would take. So it is known for
			// the rules of each folder that the session reaches, also on another computer.
			real = a.usualModel(ctx, job.Account)
			job.Model = real
		}
		only := false                                                                   // known just before the agent gets the message
		first := woke == nil && c.Type == wire.User && c.Agent == "" && c.History == "" // nothing was said before
		turn := func(w *work) {
			w.Outside = job.Account.Kind != wire.Own && (w.Outside || first && w.Account == "")
			if was, now := w.Account+" ", c.Account+" "+real; w.Account == c.Account && w.Real == "" && w.Model == "" && c.Model == "" {
				// The same model as before, and only its name is new: a yes to leave the sandbox stays.
				w.Out, w.Wide = strings.Replace(w.Out, was, now, 1), strings.Replace(w.Wide, was, now, 1)
			} else if w.Account != c.Account || w.Real != real {
				w.Out, w.Wide = "", ""
			}
			w.Folder, w.Account, w.Place, w.Model, w.Real, w.Role, w.Apart = c.Folder, c.Account, c.Place, c.Model, real, c.Role, c.Apart
			w.only = only
		}
		a.held.changes(c.Session, job.Message, turn)
		then := func() work { // the session as it is in the turn of this message
			w := a.works.get(c.Session)
			turn(&w)
			return w
		}
		// An agent at work goes by what is in the session, so before the turn
		// that only changes when no agent is left.
		change := func() bool {
			w := a.works.get(c.Session)
			same := w.Folder == c.Folder && w.Account == c.Account && w.Place == c.Place && w.Model == c.Model && w.Real == real
			if !same && !a.opt.Agent.Leave(ctx, c.Session) {
				return false
			}
			if w.Account != c.Account {
				a.forgetYes(c.Session)
			}
			a.works.change(c.Session, turn)
			if a.desks.hasAll(c.Session) && !a.mayWide(a.works.get(c.Session)) {
				a.forgetYes(c.Session)
			}
			return true
		}
		begins := func() bool {
			if change() {
				return true
			} else if ctx.Err() != nil {
				halted()
			} else {
				refuse(agent.ErrOther.Error())
			}
			return false
		}
		// The agent of another account can rest while something of it still runs. So that one
		// only goes once it is clear that this account may work here.
		other, busy := a.opt.Agent.Beside(c.Session, c.Account)
		if other && busy {
			refuse(agent.ErrOther.Error())
			return
		} else if !other && !a.opt.Agent.Has(c.Session, c.Account) && !begins() {
			return
		}
		letIn := a.letIn
		if woke != nil { // a person is not asked for this
			letIn = func(_ context.Context, _ string, w work) error { return may(a.rules(w), w) }
		}
		if err := letIn(ctx, c.Session, then()); err != nil && ctx.Err() != nil {
			halted()
			return
		} else if err != nil {
			refuse(err.Error())
			return
		}
		var b *box.Box
		var err error
		var news func(*string) string
		job.Boxed = c.Place != wire.Direct
		signed := job.Account.Kind == wire.Own || job.Account.Sandbox // for the sandbox
		c.Text, news, err = a.withNotes(ctx, c, &job)
		a.held.tells(c.Session, job.Message, news)
		if err == nil && job.Boxed && !signed {
			err = errors.New(job.Account.Name + " did not sign in for the sandbox of this computer yet. Open Workmate there, choose Settings, Sandbox, and then Sign in for the sandbox")
		}
		if other && err == nil && !job.Boxed {
			err = a.mendCopies(ctx, c.Session)
		}
		if other && err == nil && !begins() { // with an error it stays, and only this message is refused
			return
		}
		if a.mayDesk(then()) == nil {
			job.Tools = append(slices.Clone(job.Tools), deskTool)
		}
		if a.mayAskTool(then()) {
			job.Tools = append(slices.Clone(job.Tools), askTool)
		}
		if err == nil {
			job.Tools = append(slices.Clone(job.Tools), a.toolsFor(ctx, c.Session, then(), job.Room.Size)...)
		}
		letGo := func() {}
		ready := func() bool { // one that rests makes place for a new conversation
			return (!job.Anew || a.opt.Agent.Working(c.Session)) && a.opt.Agent.Ready(c.Session, c.Account, job.Notes, job.Tools)
		}
		if err == nil && len(c.Files) > 0 && ready() {
			// An idle agent stays while its files come in, and so does its sandbox.
			letGo = a.opt.Agent.Hold(c.Session)
			defer letGo()
		}
		if err == nil && !ready() {
			change() // a new agent starts with it; one at work refuses the message below
			if woke != nil {
				if why := a.noRoom(ctx, job.Boxed); why != "" {
					refuse(why)
					return
				}
			}
			// First, because it can take minutes, and the room that it gets now is
			// kept for only a moment.
			if job.Boxed && woke != nil {
				err = a.haveImage(ctx) // the conversation does not show it
			} else if job.Boxed {
				err = a.imageFor(ctx, c.Session)
			}
			if err == nil && woke != nil {
				if why := a.noRoom(ctx, job.Boxed); why != "" { // the image can have taken a while
					refuse(why)
					return
				}
				a.memory.starts(c.Session)
			} else if err == nil && a.waitForRoom(ctx, c.Session, job.Boxed) != nil {
				halted()
				return
			}
		}
		if err == nil { // that can have taken long
			err = a.settleOpened(ctx, c.Folder)
		}
		if err != nil {
			// What went wrong is told below.
		} else if !job.Boxed {
			job.Linked = c.Folder
			job.Local = a.staysHere(a.works.get(c.Session))
			job.Folder, err = a.place(ctx, c)
			job.Hidden, job.Copies = a.toldPlaces(then(), job.Folder)
			job.Rules = a.rulesAt(c.Session)
			job.Temp = func() string { return a.tempFor(c.Session) }
		} else if !a.opt.Agent.Ready(c.Session, c.Account, job.Notes, job.Tools) {
			b, job.Folder, err = a.openBox(ctx, c, job)
		}
		if err == nil && job.Boxed && len(c.Files) > 0 && b == nil && a.boxOf(c.Session) == nil { // it stopped just now
			letGo()
			change()
			b, job.Folder, err = a.openBox(ctx, c, job)
		}
		if err == nil {
			in := b
			if in == nil {
				in = a.boxOf(c.Session)
			}
			var done func()
			job.Added, done, err = a.bringAdded(ctx, c, in)
			defer done()
			letGo()
		}
		if err == nil && len(a.works.get(c.Session).Added) > 0 {
			if job.Earlier = boxShared; !job.Boxed {
				job.Earlier, err = takenAt(c.Folder, c.Session)
			}
		}
		if c.Again != nil {
			job.Again = a.withFiles(*c.Again, job.Earlier)
		}
		if err == nil {
			if err = ctx.Err(); err == nil {
				list := a.rules(then())
				if err = may(list, then()); err == nil && strict(list, then()) {
					// The name that was checked. The agent could look up another one for a
					// short name, just after an update of it.
					job.Model, job.Only, only = real, true, true
				}
			}
			if err == nil && c.Apart { // it can have waited long since that was looked at
				err = a.ownThere(c.Folder)
			}
		}
		if b != nil {
			job.Box = b
			if err != nil {
				b.Close()
			}
		}
		give := a.opt.Agent.Send
		if c.Type == wire.Compact {
			give = a.opt.Agent.Compact
		} else if woke != nil {
			give = a.opt.Agent.Wake
		}
		if err == nil {
			err = give(job, c.Text)
			if errors.Is(err, agent.ErrNoBox) { // it stopped just now
				change()
				if b, job.Folder, err = a.openBox(ctx, c, job); err == nil {
					job.Box = b
					err = give(job, c.Text)
				}
			}
			if w := then(); !only { // the folder can have become kept since the last look, before there was an agent to end
				a.binds(c.Session, a.rules(w), w)
			}
		}
		if err != nil && ctx.Err() != nil {
			halted()
			return
		} else if err != nil {
			refuse(err.Error())
			return
		}
		if woke != nil {
			woke(nil)
			return
		}
		if a.works.comesAgain(c.Session, job.Message) {
			// It went back just before the agent got it, so there it can only wait for a turn.
			a.opt.Agent.TakeBack(ctx, c.Session, job.Message)
			return
		}
		if ctx.Err() != nil && life.Err() == nil && !a.works.wants(mine) { // stopped just as the agent got it
			a.interrupt(c.Session, job.Message)
		}
	})
}

// halt ends what a session does: these messages, or without names whatever it
// is. A later message goes on, also if the stop only comes now. If nothing here knows of
// work, the server hears that too, so a session cannot stay at work for ever.
//
// A message that is not here ends too: it was given back, or did not come. An older server
// can still send it, so it counts as carried out from here on. That also keeps a stop that
// comes twice from telling a second end, which could be taken for that of a later turn.
func (a *App) halt(session string, only ...string) {
	gone := []string{}
	a.mu.Lock()
	for _, id := range only {
		if !a.taken[session+id] {
			a.taken[session+id] = true
			gone = append(gone, id)
		}
	}
	a.mu.Unlock()
	a.held.halt(session, only)
	has := a.has(session, only...) // before they are taken back
	a.takeBack(session, only...)
	busy := slices.Contains(append(a.preparing(), a.opt.Agent.Live()...), session)
	a.interruptIf(session, has, only...)
	for _, id := range gone {
		a.held.join(session, id, false)
		a.endsBeside(session, id, "")
	}
	if !busy && (len(only) == 0 || len(gone) < len(only)) {
		a.record(session, wire.Event{Kind: wire.Done, At: time.Now().UnixMilli()})
	}
}

// takeBack takes back the messages of a session that are on their way to its
// agent, whatever they wait for: those with these names, or all.
func (a *App) takeBack(session string, only ...string) {
	if len(only) == 0 {
		a.memory.stop(session)
	}
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	for _, h := range a.works.halts {
		if h.session == session && (len(only) == 0 || slices.Contains(only, h.message)) {
			h.cancel()
		}
	}
}

// inOrder does something for a session beside the connection, after what was
// asked for that session before.
func (w *works) inOrder(session string, f func()) {
	mine := make(chan struct{})
	w.mu.Lock()
	before := w.last[session]
	w.last[session] = mine
	w.mu.Unlock()
	w.pending.Go(func() {
		if before != nil {
			<-before
		}
		f()
		w.mu.Lock()
		if w.last[session] == mine {
			delete(w.last, session)
		}
		w.mu.Unlock()
		close(mine)
	})
}

// ownBranch is the name of the copy of a session, and of the branch made for it.
func ownBranch(session string) (name, branch string) {
	name = session[:min(len(session), 8)]
	return name, "workmate/" + name
}

// forget cleans up after a session that was deleted. Its copy goes too, unless
// that holds work that is nowhere else.
func (a *App) forget(ctx context.Context, c wire.Command) {
	a.takeBack(c.Session) // nobody can answer or stop them any more
	if len(a.works.get(c.Session).Lands) > 0 {
		a.works.gone(c.Session, func(w *work) { w.Lands = nil }) // nor hear how these end
	}
	a.works.leaves(c.Session, true)
	a.works.inOrder(c.Session, func() {
		defer a.works.leaves(c.Session, false)
		a.forgetYes(c.Session)
		a.endDesk(c.Session, "", closedNow)
		a.SetAdmin(wire.AdminWord{Session: c.Session, Do: wire.AdminDrop}, "", false)
		a.opt.Agent.Stop(c.Session)
		a.sweepAdded()
		w := a.works.get(c.Session)
		// Only in a linked folder, and only what Workmate made there.
		if w.Folder == "" && w.Dir != "" { // from before the folder was kept
			w.Folder = filepath.Dir(filepath.Dir(w.Dir))
		}
		folder, linked := w.Folder, !w.Apart && rights.Around(a.Config().Folders, w.Folder) != nil
		// The image can be gone by now. Making it takes longer than all below may.
		if boxed := w.Place == wire.Sandbox; linked && (w.Box != "" || boxed && len(w.Copies) > 0) || !linked && boxed && len(w.Added) > 0 {
			if err := a.haveImage(ctx); err != nil {
				log.Printf("the files of a deleted session stay in the sandbox: %v; %v", err, errLater)
				return // the server asks again
			}
		}
		name, branch := ownBranch(c.Session)
		short, cancel := context.WithTimeout(ctx, copyTime)
		defer cancel()
		later := false // something stays that another try can remove
		clean := func(err error) {
			later = later || errors.Is(err, errLater)
			if err != nil && !errors.Is(err, git.ErrWork) {
				log.Printf("the copy of a deleted session stays: %v", err)
			}
		}
		if err := os.RemoveAll(a.rulesAt(c.Session)); err != nil {
			log.Printf("the list of what was closed to a deleted session stays: %v", err)
			later = true
		}
		if linked {
			dir := filepath.Join(w.Folder, git.Dir, name)
			if err := dropGiven(w.Folder, c.Session); err != nil {
				log.Printf("files that a deleted session was given stay: %v", err)
				later = true
			}
			if len(w.Copies) > 0 {
				clean(a.forgetCopies(short, c.Session, w))
			} else if w.Dir == dir {
				clean(git.Remove(short, w.Folder, dir, branch, a.copiesOf(w.Folder)))
			} else if w.Box != "" {
				err := a.emptyBox(short, c.Session, w)
				if err == nil && w.Put != "" {
					err = os.RemoveAll(a.looseAt(c.Session))
				} else if err == nil {
					err = git.Remove(short, w.Folder, dir, branch, a.copiesOf(w.Folder))
				}
				clean(err)
			}
		} else if err := a.dropAdded(short, c.Session, w); err != nil {
			log.Printf("files that were added to a deleted session stay: %v", err)
			later = true
		} else if w.Apart {
			a.dropOwn(c.Session, w)
		}
		if ctx.Err() != nil {
			return // the server asks again
		}
		a.dropFiles(c.Session)
		if later {
			// Without an answer the server asks again, and after a new start of
			// the app that counts. A copy on this computer had its turn: what
			// stays of it holds work.
			if w.Box == "" {
				a.works.change(c.Session, func(w *work) { w.Folder, w.Dir, w.Copies = folder, "", nil })
			}
			return
		}
		a.works.drop(c.Session)
		a.forgetTools(c.Session)
		if w.Apart {
			go a.tellMissing(context.Background(), false) // its folder can stay, and then the person hears where that is
		}
		a.record(c.Session, wire.Event{Kind: wire.Got, ID: wire.Forget + ":" + c.ID, At: time.Now().UnixMilli()})
	})
}

// tempFor makes the temporary folder of a session, for an agent that starts directly on this computer.
// If that fails or takes long, the agent starts all the same, with the ordinary one.
func (a *App) tempFor(session string) string {
	dir, err := a.temps.soon(session)
	if err != nil {
		a.journal.write("an agent of session " + session + " starts with the ordinary temporary folder: " + err.Error())
	}
	if a.works.get(session).Temp != dir { // before the agent gets its notes, which name it
		a.works.change(session, func(w *work) { w.Temp = dir })
	}
	return dir
}

// place returns the folder in which a session works: its own copy, or the
// linked folder itself if that has no git.
func (a *App) place(ctx context.Context, c wire.Command) (string, error) {
	if c.Apart { // whatever git there is around it
		return c.Folder, a.ownThere(c.Folder) // files that people added come in it next
	}
	if a.withRepos(ctx, c) {
		return a.placeRepos(ctx, c)
	}
	known := a.works.get(c.Session)
	if c.Branch == "" && known.Dir == "" {
		if c.Agent != "" {
			return c.Folder, nil // it began in the folder itself, and its agent goes on there
		}
		if ready, err := git.Ready(ctx, c.Folder); err != nil || !ready {
			return c.Folder, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, copyTime)
	defer cancel()
	name, branch := ownBranch(c.Session)
	if c.Branch != "" {
		branch = c.Branch
	}
	dir, from := filepath.Join(c.Folder, git.Dir, name), ""
	if c.Branch == "" && !git.HasBranch(ctx, c.Folder, branch) {
		from = git.At(ctx, c.Folder)
	}
	if err := a.mend(ctx, c.Folder, dir); err != nil {
		return "", err
	}
	now, err := git.Worktree(ctx, c.Folder, dir, branch, a.copiesOf(c.Folder), marker) // hidden, for folders that were linked before 0.3
	if err != nil {
		return "", errors.New("this session could not get its own copy of the folder. " + err.Error())
	}
	a.works.change(c.Session, func(w *work) { w.Dir = dir })
	a.onBranch(c.Session, now, c.Branch, dir, c.Dir, from)
	return dir, nil
}

// copiesOf tells which copies on this computer sessions have of a repository, also those
// that are archived, and which deleted folders can hold one.
func (a *App) copiesOf(repo string) func() git.Known {
	return func() (out git.Known) {
		is := func(path string) bool { return path != "" && within(repo, path) && within(path, repo) }
		a.works.mu.Lock()
		for _, w := range a.works.all {
			if w.Place == wire.Sandbox {
				continue // git here knows nothing of those
			}
			if w.Dir != "" && len(w.Copies) == 0 && is(w.Folder) {
				out.At = append(out.At, w.Dir)
			}
			for _, x := range w.Copies {
				if is(x.Clone) {
					out.At = append(out.At, x.Dir)
				}
			}
		}
		a.works.mu.Unlock()
		slices.Sort(out.At)
		for _, x := range a.Config().Deleted {
			out.Away = append(out.Away, git.Waiting{From: x.Path, To: filepath.Join(x.Dir, filepath.Base(x.Path))})
		}
		return out
	}
}

// mend makes a copy whole again that is broken because it or its repository got another
// place. If git cannot do that, the turn goes on as it is, and the next one tries it again. Only
// if git takes the copy for that of another session, no turn may begin in it: that is the error.
func (a *App) mend(ctx context.Context, repo, dir string) error {
	err := git.Mend(ctx, repo, a.copiesOf(repo), dir)
	if err == nil {
		return nil
	}
	log.Printf("the copy of a session is broken: %v", err)
	if git.Mistaken(dir) {
		return errors.New("git takes the copy of this session for that of another one, so its commits would land on the branch of that one. Nothing in it was changed: its files are still in " + dir + ". Go on in a new session, and let it take over from there what you need")
	}
	return nil
}

// onBranch tells the server on which branch a session is, and where its copy is,
// if that is news. from is what a new copy was made from.
func (a *App) onBranch(session, now, known, dir, knownDir, from string) {
	if now != "" && (now != known || dir != knownDir) {
		a.record(session, wire.Event{Kind: wire.Branch, Text: now, Folder: dir, Detail: from, At: time.Now().UnixMilli()})
	}
	a.works.change(session, func(w *work) { w.Branch = now })
}

var (
	makesPR = regexp.MustCompile(`\bgh\s+pr\s+create\b`)
	madePR  = regexp.MustCompile(`https://github\.com/([\w.-]+/[\w.-]+)/pull/(\d+)`)
)

// madeAt remembers a pull request whose address is in a text, so that it is
// followed.
func (w *works) madeAt(session, text string) {
	m := madePR.FindStringSubmatch(text)
	if m == nil {
		return
	}
	n, _ := strconv.Atoi(m[2])
	w.change(session, func(x *work) {
		if p := (wire.PR{Repo: m[1], Number: n}); !slices.ContainsFunc(x.Made, p.Same) {
			x.Made = append(slices.Clone(x.Made), p)
		}
	})
}

// notice sees what an agent does. It must be quick: the agent waits.
func (a *App) notice(session string, ev wire.Event) {
	w := &a.works
	switch ev.Kind {
	case wire.Tool:
		if makesPR.MatchString(ev.Text) || makesPR.MatchString(ev.Detail) {
			w.mu.Lock()
			w.making[session+ev.ID] = true
			w.mu.Unlock()
		}
	case wire.Result:
		w.mu.Lock()
		making := w.making[session+ev.ID]
		delete(w.making, session+ev.ID)
		w.mu.Unlock()
		if making && ev.OK {
			w.madeAt(session, ev.Text)
		}
	case wire.Done, wire.Stopped:
		if ev.Cut == wire.CutUpdate { // that turn goes on
			a.deskTurn(session, false)
			a.admins.stop(session)
			return
		}
		w.mu.Lock()
		w.fresh[session] = true
		if x := w.all[session]; x != nil && x.Box != "" {
			w.bring[session] = true
		}
		w.mu.Unlock()
		a.deskTurn(session, false)
		a.admins.stop(session)
		select {
		case w.wake <- struct{}{}:
		default:
		}
	}
}

// watchPRs keeps the state of the pull requests fresh: after a turn, and every
// minute while one is open.
func (a *App) watchPRs(ctx context.Context) {
	tick := time.NewTicker(prsEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		a.lookAtPRs(ctx)
		select {
		case <-a.works.wake:
		case <-tick.C:
		case <-ctx.Done():
		}
	}
}

// lookSoon lets the list show soon what just changed at GitHub.
func (a *App) lookSoon() {
	select {
	case a.works.wake <- struct{}{}:
	default:
	}
}

func openPR(p wire.PR) bool { return p.State != wire.Merged && p.State != wire.Closed }

func (a *App) lookAtPRs(ctx context.Context) {
	w := &a.works
	w.mu.Lock()
	fresh := slices.Collect(maps.Keys(w.fresh))
	clear(w.fresh)
	w.mu.Unlock()
	for _, id := range fresh {
		a.lookAtBranches(ctx, id)
		w.mu.Lock()
		delete(w.bring, id)
		w.mu.Unlock()
	}

	w.mu.Lock()
	since := time.Now().Add(-prsFor).UnixMilli()
	look := []string{}
	for id, x := range w.all {
		if slices.Contains(fresh, id) || slices.ContainsFunc(x.PRs, openPR) || len(x.PRs) == 0 && x.Active > since {
			look = append(look, id)
		}
	}
	w.mu.Unlock()

	refs, of := []github.Ref{}, []string{}
	for _, id := range look {
		r := a.refsOf(id)
		refs = append(refs, r...)
		of = append(of, slices.Repeat([]string{id}, len(r))...)
	}
	if len(refs) == 0 {
		return
	}
	answers, failed, err := a.opt.GitHub.Look(ctx, refs)
	if errors.Is(err, github.ErrNoSignIn) {
		return
	} else if err != nil {
		failed = slices.Repeat([]bool{true}, len(refs))
	}
	w.mu.Lock() // try again in a minute
	for i, id := range of {
		if failed[i] && slices.Contains(fresh, id) && w.all[id] != nil {
			w.fresh[id] = true
		}
	}
	w.mu.Unlock()
	if err != nil {
		return
	}
	found, unsure := map[string][]wire.PR{}, map[string]bool{}
	for i, list := range answers {
		unsure[of[i]] = unsure[of[i]] || list == nil
		found[of[i]] = append(found[of[i]], list...)
	}
	for _, id := range slices.Compact(of) {
		was := w.get(id).PRs
		now := merge(found[id], was, unsure[id])
		if slices.EqualFunc(now, was, wire.PR.Same) {
			continue
		}
		w.change(id, func(x *work) { x.PRs = now })
		a.record(id, wire.Event{Kind: wire.PRs, PRs: now, At: time.Now().UnixMilli()})
	}
}

// refsOf are the questions to GitHub about a session, without those about work
// that stays on this computer. What the list still showed of that goes.
func (a *App) refsOf(id string) []github.Ref {
	x := a.works.get(id)
	list := a.rules(x)
	if only := rights.Around(list, x.Folder); only != nil && rights.IsOnly(only) {
		other := func(r string) bool { return !strings.EqualFold(r, only.OnlyFor) }
		x.Repos = slices.DeleteFunc(slices.Clone(x.Repos), other)
		x.Made = slices.DeleteFunc(slices.Clone(x.Made), func(p wire.PR) bool { return other(p.Repo) })
	}
	if !stays(list, x) {
		return x.refs()
	}
	if rights.Local(list, x.Folder) {
		x.Copies, x.Repos, x.Made = nil, nil, nil
	}
	x.Made = slices.DeleteFunc(slices.Clone(x.Made), func(p wire.PR) bool {
		return slices.ContainsFunc(x.Copies, func(y repoCopy) bool { return localCopy(list, y) && strings.EqualFold(y.Repo, p.Repo) })
	})
	x.Copies = slices.DeleteFunc(slices.Clone(x.Copies), func(y repoCopy) bool { return localCopy(list, y) })
	r := x.refs()
	if len(r) == 0 && len(x.PRs) > 0 {
		a.works.change(id, func(w *work) { w.PRs = nil })
		a.record(id, wire.Event{Kind: wire.PRs, At: time.Now().UnixMilli()})
	}
	return r
}

// lookAtBranches reads what a session did in its copy.
func (a *App) lookAtBranches(ctx context.Context, id string) {
	a.moves.looks.RLock() // not while the folder goes to another place
	defer a.moves.looks.RUnlock()
	a.bringAndTell(ctx, id)
	x := a.works.get(id)
	if len(x.Copies) > 0 {
		if x.Place != wire.Sandbox {
			a.lookAtCopies(ctx, id, x)
		}
		a.works.change(id, func(w *work) { w.Active = time.Now().UnixMilli() })
		return
	}
	if x.Dir != "" && x.Place != wire.Sandbox {
		if now := git.Branch(ctx, x.Dir); now != x.Branch {
			a.onBranch(id, now, x.Branch, "", "", "")
		}
		branches, err := git.Worked(ctx, x.Dir)
		repos, err2 := git.GitHub(ctx, x.Dir)
		if err == nil && err2 == nil {
			x.Repos = repos
			for _, b := range branches {
				if !slices.Contains(x.Branches, b) {
					x.Branches = append(slices.Clone(x.Branches), b)
				}
			}
		}
	}
	if x.Dir == "" && x.Box == "" && len(x.Made) == 0 {
		return // nothing to follow
	}
	a.works.change(id, func(w *work) { w.Repos, w.Branches, w.Active = x.Repos, x.Branches, time.Now().UnixMilli() })
}

// refs are the questions to GitHub about a session.
func (x work) refs() []github.Ref {
	out := []github.Ref{}
	// A branch only counts for the repository that it is in.
	for _, y := range append([]repoCopy{{Repos: x.Repos, Branches: x.Branches}}, x.Copies...) {
		owners := []string{}
		for _, r := range y.Repos {
			owner, _, _ := strings.Cut(r, "/")
			owners = append(owners, owner)
		}
		for _, r := range y.Repos {
			for _, b := range y.Branches {
				out = append(out, github.Ref{Repo: r, Branch: b, Owners: owners})
			}
		}
	}
	for _, p := range x.Made {
		out = append(out, github.Ref{Repo: p.Repo, Number: p.Number})
	}
	return out
}

// merge puts what was found in order, each pull request once. What GitHub could
// not tell now stays as it was, also whether it can be merged, as long as the
// rest of what that goes by is the same.
func merge(found, was []wire.PR, unsure bool) []wire.PR {
	if unsure {
		found = append(found, was...)
	}
	out := []wire.PR{}
	for _, p := range found {
		if p.Merge == github.MergeUnsure {
			p.Merge = ""
			if i := slices.IndexFunc(was, func(q wire.PR) bool {
				return q.Repo == p.Repo && q.Number == p.Number && q.Commit == p.Commit && q.State == p.State && q.Checks == p.Checks
			}); i >= 0 {
				p.Merge = was[i].Merge
			}
		}
		if !slices.ContainsFunc(out, func(q wire.PR) bool { return q.Repo == p.Repo && q.Number == p.Number }) {
			out = append(out, p)
		}
	}
	inorder.Sort(out, func(p, q wire.PR) int {
		if c := strings.Compare(p.Repo, q.Repo); c != 0 {
			return c
		}
		return p.Number - q.Number
	})
	return out
}
