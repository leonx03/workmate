package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A folder on the disk gets another name, with all that Workmate knows about it, or nothing
// changes at all. The disk says what is true: the folder is at the old place or at the new
// one. Around that the app writes down what it is doing, in move.json in its own folder, and
// puts a mark in the folder, because a path does not say which folder it is. As long as the
// folder is at the old place all is taken back. Once it is at the new one the rest follows,
// and each step of that can be done twice. An app that starts looks at this first.

// shift is that, as move.json has it.
type shift struct {
	ID     string   `json:"id"` // at the server too, and in the mark
	From   string   `json:"from"`
	To     string   `json:"to"`
	At     int64    `json:"at"`
	Repos  []string `json:"repos,omitempty"`  // the repositories in it, or with a copy in it, where they belonged before
	Made   bool     `json:"made,omitempty"`   // the folder of Workmate in it is there only for the mark
	Marked bool     `json:"marked,omitempty"` // the mark is in it; before that nothing moved
	There  bool     `json:"there,omitempty"`  // it is at the new place, and all here follows that; only the server still has to
	Back   string   `json:"back,omitempty"`   // the earlier one that it puts back
	Phone  bool     `json:"phone,omitempty"`  // a person asked it on a phone
	Tools  []string `json:"tools,omitempty"`  // that the new name had a choice for already, by ID: they wait in it for Use here
	Anew   bool     `json:"anew,omitempty"`   // the server lost it: a hold by this ID has to be asked, or was, and this app does not know yet what was taken away until then

	// Only of one that gets another folder around it; see place.go.
	Keep   bool                 `json:"keep,omitempty"`   // with the rules that counted at the old place
	Bare   bool                 `json:"bare,omitempty"`   // it had no rules of its own when it began; see own
	Wide   map[string]bool      `json:"wide,omitempty"`   // which folders hold a home folder or a whole disk
	Before []wire.Folder        `json:"before,omitempty"` // of one that puts a move back: its rules just before that move, by the place where it goes
	After  []wire.Folder        `json:"after,omitempty"`  // and just after it, by the place where it is
	Was    []wire.Folder        `json:"was,omitempty"`    // its own rules at the old place, once they go
	Now    []wire.Folder        `json:"now,omitempty"`    // and those that it gets
	Ends   map[string]lostYeses `json:"ends,omitempty"`   // yeses that sessions lose by it

	set  bool // the setup has the rules at the new place, and none at the old one
	flat bool // move.json has it in the form of a rename; see readShift

	told map[string][]string // what agents heard is closed, from before the first try to have all follow
}

// otherPlace is the form that move.json has for one that gets another folder around it. An app of before that
// could be does not find what it looks for there, so it says that it cannot read the file, and does not
// start. In the form of a rename it would take it for one, and give the folder the rules for that.
type otherPlace struct {
	Move *shift `json:"move"`
}

func (x shift) written() ([]byte, error) {
	if x.crosses() {
		return json.Marshal(otherPlace{&x})
	}
	return json.Marshal(x)
}

// readShift reads both forms. The first app that knew another place wrote that in the form of a rename.
func readShift(b []byte) (x shift, err error) {
	var y otherPlace
	if err = json.Unmarshal(b, &y); err == nil && y.Move != nil {
		x = *y.Move
	} else if err == nil {
		err, x.flat = json.Unmarshal(b, &x), true
	}
	if err == nil && (x.ID == "" || !filepath.IsAbs(x.From) || !filepath.IsAbs(x.To)) {
		err = errors.New("it is not whole")
	}
	return x, err
}

// shifts is the one that goes on, if there is one.
type shifts struct {
	path  string
	turn  sync.Mutex         // held for one move, and for each try to finish one
	looks sync.RWMutex       // held while git looks at what a session did, outside its turn
	step  func(string) error // for tests: with an error the app is gone after that step
	seeks atomic.Bool        // while a look at where the folder is did not end yet; see whereIs

	mu    sync.Mutex    // taken last
	now   *shift        // as it is in move.json, or nothing
	busy  chan struct{} // while the steps go on, so that no turn begins; closed when they end
	rest  chan struct{} // until the server was told too, or that did not go well; a turn in the folder itself waits for that
	bars  *Hold         // a hold that ended for this app, and nothing begins there until it knows what was taken away meanwhile; see Hold
	asks  string        // why it does not know that yet
	shut  *shift        // the one that rest is about, once nothing began in its folder any more; also if it stays where it is
	ends  bool          // the rules at the new place do not follow those at the old one any more
	said  bool          // the server has it
	why   string        // what it waits for
	frees bool          // the server can still hold a folder that this app let go
	cut   bool          // for tests: the app is gone
	last  []shift       // what was finished since this start

	not    *wire.NotRenamed // why the folder of bars keeps its name, for who asked it on a phone
	wishes map[string]bool  // what phones asked since this start, so that nothing is done twice
	shown  []shownLook      // the last looks that went to a phone
}

var (
	errMoves      = errors.New("another folder gets another name now; try it again after that")
	errOnlyName   = errors.New("a phone can only give a folder another name, and not another place")
	errMoveCut    = errors.New("stopped by a test")
	errDisk       = errors.New("The disk does not answer.")
	errUnheard    = errors.New("a right that was taken away on another device did not come through yet")
	errNamedSince = errors.New("this folder got another name again since then")
	errOlder      = errors.New("it is older than this app, and does not say whether a right was taken away on another device meanwhile. Update the server")
)

const (
	moveMark = "move"     // the file in the folder of Workmate
	moveSure = "move.new" // a second one for a moment, see sureOf
	moveStep = "-move-"
)

// How long each part may take. A test makes them shorter.
var (
	shiftLook  = 3 * time.Minute  // the look at all that is in the folder, before anything is held
	shiftWait  = 10 * time.Second // for the server, and for what else goes on in the app
	shiftTurn  = 10 * time.Second // a turn, until it is known what was taken away on another device
	shiftLeave = 20 * time.Second // for the agents to go: one that does not is ended after 10
	shiftTry   = 3 * time.Second  // for the disk, because a virus scanner can hold a file for a moment
	shiftAgain = 5 * time.Second  // between two tries to finish one
)

// Moved is what became of it.
type Moved struct {
	ToMove
	ID    string   `json:"id,omitempty"`
	More  bool     `json:"more,omitempty"`  // nothing changed, because more is lost now than the person saw
	Done  bool     `json:"done"`            // it has its new name
	Waits string   `json:"waits,omitempty"` // that is not finished: what for
	Mends []string `json:"mends,omitempty"` // repositories of which git does not know all copies at their new place; that is tried again before a turn there
}

// ---- What others see of it ----

func (m *shifts) open(path string) error {
	m.path, m.frees = path, true
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	x, err := readShift(b)
	if err != nil {
		// The mark goes last, when all is done or taken back. So without one nothing waits for this file.
		return errors.New("Workmate does not start, because it cannot read " + path + " (" + err.Error() + "). That file says which folder was getting another name. " +
			"Look for a file named " + moveMark + " in the folder " + git.Dir + " of your folders. If there is one, that is the folder: leave both as they are, and put an earlier copy of the unreadable file in its place. " +
			"If there is none, no folder was on its way: move the unreadable file somewhere else. Then start Workmate again")
	}
	m.now = &x
	return nil
}

// note changes what is written down.
func (m *shifts) note(f func(*shift)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	x := *m.now
	f(&x)
	b, err := x.written()
	if err == nil {
		err = store.WriteFile(m.path, b)
	}
	if err == nil {
		x.flat = false
		m.now = &x
	}
	return err
}

func (m *shifts) get() (x shift, is bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.now == nil {
		return x, false
	}
	return *m.now, true
}

// sameName reports whether the two names are one to the rules: only other capitals, on a
// system where those make no difference.
func (x shift) sameName() bool { return rights.Within(x.From, x.To) }

// has reports whether a place is in the folder, at its old or its new place.
func (x shift) has(path string) bool { return rights.Within(x.From, path) || under(x.To, path) }

func (x shift) at(path string) string { return rights.Rebase(x.From, x.To, path) }

// heldAt says so for a place in a folder that gets another name.
func (m *shifts) heldAt(path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.now != nil && m.now.has(path) {
		return m.whyLocked()
	} else if m.bars.has(path) {
		return m.barsLocked()
	}
	return nil
}

// barsLocked is that for a folder that keeps its name, or has the new one by now.
func (m *shifts) barsLocked() error {
	text := "nothing begins in this folder now: it was about to get another name, and Workmate does not know yet whether a right was taken away on another device meanwhile. It asks the server again"
	if m.asks != "" {
		text += ". " + m.asks
	}
	return errors.New(text)
}

// around says it for a folder that holds it as well.
func (m *shifts) around(path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	in := func(from, to string) bool { return under(path, from) || under(path, to) }
	if m.now != nil && (m.now.has(path) || in(m.now.From, m.now.To)) {
		return m.whyLocked()
	} else if m.bars != nil && (m.bars.has(path) || in(m.bars.From, m.bars.To)) {
		return m.barsLocked()
	}
	return nil
}

func (m *shifts) whyLocked() error {
	text := "this folder gets " + m.now.gets() + " now: " + m.now.From + " becomes " + m.now.To
	if m.why != "" {
		text += ". " + m.why
	}
	return errors.New(text)
}

// Underway is a folder that gets another name and is not finished, as the page shows it.
type Underway struct {
	From  string `json:"from"`
	To    string `json:"to"`
	There bool   `json:"there"` // it has its new name, and only the server still has to know it
	Stays bool   `json:"stays"` // it keeps its name, and nothing begins in it until the app knows what was taken away meanwhile
	Why   string `json:"why"`   // what it waits for; empty while it just goes on
}

func (m *shifts) underway() *Underway {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.now != nil {
		return &Underway{From: m.now.From, To: m.now.To, There: m.now.There, Why: m.why}
	} else if m.bars != nil {
		return &Underway{From: m.bars.From, To: m.bars.To, Stays: true, Why: m.asks}
	}
	return nil
}

func (m *shifts) waitsFor(why string) {
	m.mu.Lock()
	m.why = why
	m.mu.Unlock()
}

// beside keeps the rules for the new place beside those for the old one, so that they count
// from the first moment, whatever a person changes meanwhile. old is the list before that
// change. If the folder has no rules of its own there is nothing to keep.
func (m *shifts) beside(old, now []wire.Folder, s rights.Setting) []wire.Folder {
	m.mu.Lock()
	defer m.mu.Unlock()
	x := m.now
	if x == nil || !x.Marked || x.There || m.ends || x.sameName() {
		return now
	} else if x.crosses() {
		if x.set {
			return now
		}
		return x.placed(old, now, withWide(s, x.Wide))
	} else if !x.rules(old) && !x.rules(now) {
		return now
	}
	mine := slices.DeleteFunc(rights.Clone(now), func(f wire.Folder) bool { return !rights.Within(x.From, f.Path) })
	others := slices.DeleteFunc(slices.Clone(now), func(f wire.Folder) bool { return rights.Within(x.To, f.Path) }) // also if the old ones are gone just now
	return append(others, rights.Rename(mine, x.From, x.To)...)
}

// ruled gives the path by which the rules of a folder are kept now, whichever of its two names
// it is called by. As long as nobody knows where a folder on its way is, those at its old place
// count and the ones at the new place are made from them, so a change of only the new ones
// would be lost. The caller holds a.setup.
func (m *shifts) ruled(list []wire.Folder, path string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	x := m.now
	if x == nil {
		return path
	}
	has := func(top string) bool {
		return slices.ContainsFunc(list, func(f wire.Folder) bool {
			// By the letter: the two can differ in capitals only.
			return f.Path == top || strings.HasPrefix(f.Path, strings.TrimRight(top, `/\`)+string(filepath.Separator))
		})
	}
	if x.There || x.set || !x.crosses() && !has(x.From) && has(x.To) {
		return rights.Rebase(x.From, x.To, path)
	}
	return rights.Rebase(x.To, x.From, path)
}

// changes gives changes of the rules with those paths. Nothing new is linked in or around a
// folder on its way: the server would take that for the folder that moves.
func (m *shifts) changes(list []wire.Folder, changes []wire.Change) ([]wire.Change, error) {
	changes = slices.Clone(changes)
	for i := range changes {
		c := &changes[i]
		if c.What == wire.Link && c.To == wire.Yes {
			if err := m.around(c.Folder); err != nil {
				return nil, err
			}
		}
		c.Folder = m.ruled(list, c.Folder)
	}
	return changes, nil
}

// waits says no to what is about all folders at once and cannot tell the two names apart.
func (m *shifts) waits() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.now == nil {
		return nil
	}
	return m.whyLocked()
}

// rules reports whether there are any for the old place.
func (x shift) rules(list []wire.Folder) bool {
	return slices.ContainsFunc(list, func(f wire.Folder) bool { return rights.Within(x.From, f.Path) })
}

// without leaves out the rules for the new place, as long as those for the old one are there.
func (x shift) without(list []wire.Folder) []wire.Folder {
	if x.sameName() || !x.rules(list) && (x.set || !x.crosses()) {
		return list
	}
	return x.others(list)
}

// told gives the folders as the server has to know them. It hears of the new place in one
// message with all that belongs to it, so until then the folder is at the old one for it.
func (m *shifts) told(list []wire.Folder) []wire.Folder {
	m.mu.Lock()
	defer m.mu.Unlock()
	x := m.now
	if x == nil || m.said || !x.Marked {
		return list
	} else if x.rules(list) && !x.sameName() {
		return x.without(list)
	} else if x.crosses() { // what it had there does not follow from what it has now
		if list = x.others(list); x.set || x.There {
			list = append(list, rights.Clone(x.Was)...)
		}
		return list
	}
	return rights.Rename(list, x.To, x.From)
}

// here gives the folders without those that are only the new place of one that is not there yet.
func (m *shifts) here(list []wire.Folder) []wire.Folder {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.now == nil || !m.now.Marked {
		return list
	}
	return m.now.without(list)
}

// passes lets a turn begin, once no steps go on. A message can have come before them, so then
// it goes to where its folder is now. since is how many were finished when it came. If a folder
// stays where it is, a turn in it waits as well until the server let it go: what somebody took
// away meanwhile counts first. If that takes long the turn does not wait for it, but it does not
// begin either: see heldAt. waited reports that something was in between.
func (a *App) passes(ctx context.Context, since int, c *wire.Command, job *agent.Job, mine *halting) (waited bool, err error) {
	m := &a.moves
	var began time.Time
	for {
		m.mu.Lock()
		busy, last := m.busy, slices.Clone(m.last[min(since, len(m.last)):])
		if busy == nil && (m.now != nil && m.now.has(c.Folder) || m.shut != nil && m.shut.has(c.Folder)) {
			busy = m.rest
		}
		unheard := busy == nil && m.unheard(c.Folder)
		m.mu.Unlock()
		if unheard && (began.IsZero() || time.Since(began) < shiftTurn) {
			if waited = true; began.IsZero() {
				began = time.Now()
			}
			if pause(ctx, 20*time.Millisecond); ctx.Err() != nil {
				return waited, ctx.Err()
			}
			continue
		}
		if busy != nil {
			select {
			case <-busy:
				waited = true
				continue
			case <-ctx.Done():
				return waited, ctx.Err()
			}
		}
		for _, x := range last {
			c.Folder, job.Folder = x.at(c.Folder), x.at(job.Folder)
			if c.Place != wire.Sandbox { // there it is a place in the sandbox
				c.Dir = x.at(c.Dir)
			}
		}
		a.works.mu.Lock()
		mine.folder = c.Folder
		a.works.mu.Unlock()
		return waited, nil
	}
}

// goes reports whether a folder is on its way just now, or got there since so many were.
func (m *shifts) goes(since int, folder string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return (m.busy != nil || m.rest != nil) && m.now != nil && m.now.has(folder) || m.unheard(folder) || len(m.last) > since
}

// unheard reports whether only a word of the server is missing before something can begin in a
// folder. The caller has the lock.
func (m *shifts) unheard(folder string) bool {
	return m.now != nil && m.now.There && m.now.has(folder) || m.bars.has(folder)
}

func (m *shifts) finished() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.last)
}

// ---- The steps ----

// after is called when a step is done. With an error the app is gone, for a test.
func (m *shifts) after(step string) error {
	if m.step == nil || m.step(step) == nil {
		return nil
	}
	m.mu.Lock()
	m.cut = true
	m.mu.Unlock()
	return errMoveCut
}

func (m *shifts) isCut() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cut
}

// MoveFolder gives a folder another name, or a place in another folder. A person asked for it in
// the window of this computer, after the look that saw is. If something is in the way, or more is lost
// or allowed than that look said, nothing changed. An error says that it could not even look.
func (a *App) MoveFolder(ctx context.Context, path, in, name string, keep bool, saw ToMove) (Moved, error) {
	return a.moveFolder(ctx, wanted{goal: inOther(path, in, name, keep), saw: saw})
}

// inOther is what a person asks, where the folder that it is in is no other one.
func inOther(path, in, name string, keep bool) goal {
	if in == "" || sameRuled(filepath.Clean(in), filepath.Dir(path)) {
		return goal{path: path, name: name}
	}
	return goal{path: path, in: filepath.Clean(in), name: cmp.Or(name, filepath.Base(path)), keep: keep}
}

// PutNameBack gives a folder the name that it had before one of these. It is the same the other
// way round, with all that is looked at and all that can be in the way.
func (a *App) PutNameBack(ctx context.Context, id string, saw ToMove) (Moved, error) {
	return a.moveFolder(ctx, wanted{goal: goal{back: id}, saw: saw})
}

// wanted is what a person asked. With back the rest follows from that move.
type wanted struct {
	goal
	saw  ToMove
	wish string // the ID of the wire.Wish, if they asked it on a phone. Then no rule may change
}

func (a *App) moveFolder(ctx context.Context, q wanted) (Moved, error) {
	m, g, saw := &a.moves, q.goal, q.saw
	if !m.turn.TryLock() {
		return Moved{}, errMoves
	}
	defer m.turn.Unlock()
	if m.isCut() {
		return Moved{}, errMoveCut
	}
	if x, waits := m.get(); waits {
		if err := m.heldAt(g.path); err != nil {
			return Moved{}, err
		}
		return Moved{}, errors.New("the folder " + x.From + " still gets " + x.gets() + "; that has to be finished first")
	}
	if g.back != "" { // with the turn, so that it does not get another name in between
		var err error
		if g, err = a.goesBack(g.back); err != nil {
			return Moved{}, err
		} else if q.wish != "" && g.path != q.path {
			return Moved{}, errNamedSince
		}
	}
	if g.in != "" && q.wish != "" { // only a person in the window of this computer moves one
		return Moved{}, errOnlyName
	}
	back := g.back
	// The page can be closed meanwhile, and the app waits for this before it closes.
	life, ended, err := a.untilQuit(context.WithoutCancel(ctx))
	if err != nil {
		return Moved{}, errors.New("Workmate closes now")
	}
	defer ended()
	rest := make(chan struct{})
	m.mu.Lock()
	m.rest = rest
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.rest, m.shut = nil, nil
		m.mu.Unlock()
		close(rest)
	}()

	look, holds := a.looksAtMove(life, shiftLook, g)
	if q.wish != "" {
		look.InWay = append(a.onlyHere(look, back), look.InWay...)
	}
	out := Moved{ToMove: look}
	stops := func(list ...Hurdle) (Moved, error) {
		out.InWay = append(out.InWay, list...)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.bars != nil {
			out.Waits = m.barsLocked().Error()
		}
		return out, nil
	}
	if len(out.InWay) > 0 {
		return out, nil
	}
	if out.To == "" || !holds.done || slices.ContainsFunc(out.Unseen, func(s string) bool { return s != seenOpen && s != seenFiles && s != seenOffer }) {
		return stops(hurdle(wayPlace, "Workmate could not look everywhere in time, so nothing changed. Try it again."))
	}
	if out.More = out.losesMore(saw); out.More {
		return out, nil
	}
	if !a.update.passes(a.opt.Dir, moveStep) {
		return stops(hurdle(wire.WayUpdate, updatingText))
	}
	left := false
	leave := func() {
		if !left {
			left = true
			a.update.leave(moveStep)
		}
	}
	defer leave()

	// 1. The server holds the folder. First it hears all that it did not hear yet.
	x := shift{ID: cmp.Or(q.wish, store.NewID()), From: g.path, To: out.To, At: max(time.Now().UnixMilli(), a.lastName()+1), Repos: holds.repos, Back: back, Keep: g.keep, Phone: q.wish != ""}
	held, list := a.holdsMove(life, x, q.wish != "")
	if len(list) > 0 {
		return stops(list...)
	}
	cut := held.Cut
	for _, t := range held.Tools {
		x.Tools = append(x.Tools, t.ID)
	}
	if err := m.after("held"); err != nil {
		return out, err
	}
	free := func(list ...Hurdle) (Moved, error) {
		a.letMoveGo(life, x, a.notFor(list))
		return stops(list...)
	}
	// Another computer can have got such a folder since the look. While this one is held no text changes.
	out.holds(held)
	if q.wish != "" {
		if list := a.onlyHere(out.ToMove, back); len(list) > 0 {
			return free(list...)
		}
	}
	again := func() (Moved, error) {
		a.letMoveGo(life, x, &wire.NotRenamed{More: true})
		out.More = true
		out.ToMove, _ = a.looksAtMove(life, moveTime, g) // that one asks the others too
		return stops()
	}
	if out.losesMore(saw) {
		return again()
	}
	if !a.waits(life, func() bool { return a.knowsCut(cut) }) {
		return free(hurdle(wayServer, "A change of rights from another device did not come through yet, so nothing changed. Try it again."))
	}

	// 2. Nothing else begins, and then it looks once more. The agents go before that, as a real one
	// can need seconds for it, and a right that is taken away does not wait behind them.
	if list := a.lets(life, x); len(list) > 0 {
		return free(list...)
	}
	m.mu.Lock()
	m.shut = &x
	m.mu.Unlock()
	open, list := a.closesFor(life, x)
	if len(list) > 0 {
		return free(list...)
	}
	var then []wire.Folder // the rules after it
	if x.crosses() {
		if err := x.undoes(a.Config().Went); err != nil {
			open()
			return free(hurdle(wayPlace, "Workmate cannot read which rules it had before: "+err.Error()))
		}
		now, table, sum, err := a.tableOf(x)
		if err != nil {
			open()
			return free(hurdle(wayNew, err.Error()))
		}
		then, out.Table, out.Rules = now, &table, sum
		x.Bare = x.itself(a.Config().Folders) == nil
		if _, x.Wide = a.movingSetting(x); out.moreThan(saw) { // with all locked: nobody can change a rule any more
			open()
			return again()
		}
	}
	list = a.stillInWay(life, x, g, then, cut)
	if q.wish != "" { // now the rules cannot change any more
		list = append(a.onlyHere(out.ToMove, back), list...)
	}
	if err := m.after("locked"); err != nil {
		open()
		return out, err
	}
	if len(list) > 0 || life.Err() != nil { // the app closes
		open()
		return free(list...)
	}
	x.Repos = a.reposOf(x)

	// 3 to 7.
	out.ID = x.ID
	quits := life
	life = context.WithoutCancel(life) // from here on it goes to its end, or back
	mends, err := a.goesOver(life, x)
	open()
	if errors.Is(err, errMoveCut) {
		return out, err
	}
	if _, is := m.get(); !is { // it is where it was, and all is taken back
		h := hurdleError(hurdle(wayPlace, "Nothing changed: "+err.Error()))
		errors.As(err, &h)
		a.letMoveGo(quits, x, a.notFor([]Hurdle{Hurdle(h)}))
		return stops(Hurdle(h))
	}
	now, _ := m.get()
	if out.Done, out.Mends = now.There, mends; !now.There {
		text := err.Error()
		m.waitsFor(text)
		out.Waits = text
		return out, nil
	}
	leave() // the rest can wait long for the server, and an update may go on meanwhile
	a.startRepos()

	// 8 and 9.
	if err := a.finishes(life); errors.Is(err, errMoveCut) {
		return out, err
	} else if err != nil {
		out.Waits = err.Error()
	}
	return out, nil
}

// hurdleError is something in the way that only showed when it was done.
type hurdleError Hurdle

func (h hurdleError) Error() string { return h.Text }

// waits gives something a moment to become so.
func (a *App) waits(ctx context.Context, f func() bool) bool {
	for began := time.Now(); !f(); time.Sleep(20 * time.Millisecond) {
		if ctx.Err() != nil || time.Since(began) > shiftWait {
			return false
		}
	}
	return true
}

func (a *App) knowsCut(n int64) bool {
	cut := a.Config().Cut
	return n == 0 || cut != nil && *cut >= n
}

// moveSays sends a word about a move to the server.
func (a *App) moveSays(ctx context.Context, q wire.MoveAsk) (out wire.Moving, code int, err error) {
	ctx, cancel := context.WithTimeout(ctx, shiftWait)
	defer cancel()
	cfg := a.Config()
	if q.Knows = q.Do == wire.MoveHold; cfg.Cut != nil {
		q.Cut = *cfg.Cut
	}
	if cfg.Hold != nil {
		q.Was = cfg.Hold.As
	}
	b, err := json.Marshal(q)
	if err != nil {
		return out, 0, err
	}
	resp, code, err := a.fetch(ctx, http.MethodPost, "/api/app/move", strings.NewReader(string(b)))
	if err != nil {
		return out, code, err
	}
	defer resp.Body.Close()
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out, code, err
}

// holdsMove has the server hold the folder, and gives what it says then. In it is the last narrowing
// that this app has to know before it goes on.
func (a *App) holdsMove(ctx context.Context, x shift, wish bool) (held wire.Moving, list []Hurdle) {
	not := func(why string) (wire.Moving, []Hurdle) {
		return wire.Moving{}, []Hurdle{hurdle(wayServer, "This needs the server, because sessions and instructions are kept there. "+why)}
	}
	if err := a.freesAll(ctx, ctx); errors.Is(err, errUnheard) || errors.Is(err, errOlder) {
		return not("It waits for the server: " + err.Error() + ".")
	} else if err != nil {
		return not("It cannot be reached now.")
	}
	a.sendCuts(ctx)
	if len(a.Config().Pending) > 0 || !a.waits(ctx, a.outbox.told) {
		return not("It does not have all yet that happened here. Try it again in a moment.")
	}
	a.comes.mu.Lock()
	own := a.comes.own
	a.comes.mu.Unlock()
	if err := a.keep(func(c *Config) { c.Hold = &Hold{ID: x.ID, From: x.From, To: x.To, As: own} }); err != nil {
		return wire.Moving{}, []Hurdle{hurdle(wayPlace, "Workmate could not write down what it does, so nothing changed: "+err.Error())}
	}
	out, _, err := a.moveSays(ctx, wire.MoveAsk{Do: wire.MoveHold, ID: x.ID, From: x.From, To: x.To, Back: x.Back, Wish: wish})
	if list = hurdlesOf(out.InWay); err != nil { // it can have heard that all the same
		_, list = not("It says: " + err.Error())
	} else if len(list) == 0 && out.Last == nil {
		_, list = not("It is older than this app. Update the server first.")
	}
	if len(list) > 0 {
		a.letMoveGo(ctx, x, a.notFor(list))
	}
	return out, list
}

// Hold is a folder that this app asked a server to hold. It is written down before that, and goes
// once the app knows everything that anybody took away while the folder was held. The server says
// which was the last: that does not follow from what arrives, or in which order, because a connection
// can break and an answer can get lost. Until then nothing begins in the folder.
type Hold struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
	As   string `json:"as,omitempty"` // the ID that this computer had there
}

func (h *Hold) has(path string) bool {
	return h != nil && shift{From: h.From, To: h.To}.has(path)
}

// letMoveGo tells the server that a folder stays where it is, and waits until this app knows what was
// taken away meanwhile. If either does not come through nothing begins in the folder, and the app asks
// it again later. not is why, for a person who asked it on a phone.
func (a *App) letMoveGo(ctx context.Context, x shift, not *wire.NotRenamed) {
	a.moves.bar(x)
	a.moves.mu.Lock()
	a.moves.not = not
	a.moves.mu.Unlock()
	for began := time.Now(); ; pause(ctx, 100*time.Millisecond) {
		err := a.freesAll(context.WithoutCancel(ctx), ctx) // the server hears it also if the app closes
		if err == nil || ctx.Err() != nil || a.LinkState() != Linked || time.Since(began) > shiftWait {
			return
		}
	}
}

func (m *shifts) bar(x shift) {
	m.mu.Lock()
	m.bars, m.asks, m.frees, m.not = &Hold{ID: x.ID, From: x.From, To: x.To}, "", true, nil
	m.mu.Unlock()
}

// knowsLast waits until this app knows the last narrowing that the server keeps for it. Without a
// connection it does not come, so then there is nothing to wait for, and the app still does not know it.
func (a *App) knowsLast(ctx context.Context, last *int64) error {
	if last == nil {
		return errOlder
	}
	knows := func() bool { return a.knowsCut(*last) }
	if knows() || a.LinkState() == Linked && a.waits(ctx, knows) {
		return nil
	}
	return errUnheard
}

// unbars is that the app knows all of it.
func (a *App) unbars() error {
	if a.Config().Hold != nil {
		if err := a.keep(func(c *Config) { c.Hold = nil }); err != nil {
			return err
		}
	}
	a.moves.mu.Lock()
	a.moves.bars, a.moves.asks, a.moves.not = nil, "", nil
	a.moves.mu.Unlock()
	return nil
}

// freesAll lets go what the server can still hold from before: of an app that stopped, or of
// a word that did not arrive. say is how long that may be said, and ctx how long it waits after it.
func (a *App) freesAll(say, ctx context.Context) error {
	m := &a.moves
	m.mu.Lock()
	frees, bars, q := m.frees && m.now == nil, m.bars, wire.MoveAsk{Do: wire.MoveLetGo, Not: m.not}
	m.mu.Unlock()
	if !frees {
		return nil
	}
	if bars != nil {
		q.ID = bars.ID
	}
	out, code, err := a.moveSays(say, q)
	older := code == http.StatusNotFound || code == http.StatusMethodNotAllowed
	if bars != nil {
		if older {
			err = errOlder
		}
		if err == nil {
			err = a.knowsLast(ctx, out.Last)
		}
		if err == nil {
			err = a.unbars()
		}
		if err != nil {
			m.mu.Lock()
			m.asks = "It waits for the server: " + err.Error()
			m.mu.Unlock()
		}
	} else if older { // it holds nothing, and this app asked for nothing
		err = nil
	}
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.frees = false
	m.mu.Unlock()
	return nil
}

// closesFor lets nothing begin that has to do with a folder that moves, and waits a moment for
// what goes on. The function opens all of it again.
func (a *App) closesFor(ctx context.Context, x shift) (open func(), list []Hurdle) {
	m := &a.moves
	m.mu.Lock()
	busy := make(chan struct{})
	m.busy = busy
	m.mu.Unlock()
	undo := []func(){func() {
		m.mu.Lock()
		m.busy = nil
		m.mu.Unlock()
		close(busy)
	}}
	open = func() {
		for _, f := range slices.Backward(undo) {
			f()
		}
	}
	short, cancel := context.WithTimeout(ctx, shiftWait)
	defer cancel()
	places := []string{}
	for _, f := range a.Config().Folders {
		for _, r := range f.Repos {
			if clone := clonePath(f.Path, r); x.has(clone) {
				places = append(places, strings.ToLower(clone), strings.ToLower(x.at(clone)))
			}
		}
	}
	slices.Sort(places)
	for _, place := range slices.Compact(places) { // always before the setup
		done, err := a.awaitClone(short, place)
		if err != nil {
			open()
			return nil, []Hurdle{{InWay: wire.InWay{What: waySending}, Path: place, Text: "A repository in it is being fetched from GitHub. Wait until that is done."}}
		}
		undo = append(undo, done)
	}
	for _, l := range []struct {
		try  func() bool
		done func()
	}{{a.setup.TryLock, a.setup.Unlock}, {a.files.mu.TryLock, a.files.mu.Unlock}, {m.looks.TryLock, m.looks.Unlock}} {
		if !a.waits(short, l.try) {
			open()
			return nil, []Hurdle{hurdle(wayPlace, "Workmate is at work with this folder or its setup now. Nothing changed; try it again in a moment.")}
		}
		undo = append(undo, l.done)
	}
	return open, nil
}

// stillInWay looks once more when nothing can begin any more, and lets the agents without work
// go. What is in the folder, and what the server says, was seen while it was held.
func (a *App) stillInWay(ctx context.Context, x shift, g goal, then []wire.Folder, cut int64) (list []Hurdle) {
	if err := a.workable(x.From); err != nil {
		return []Hurdle{hurdle(wayPlace, err.Error())}
	}
	to, err := a.newPlaceOf(g)
	if err != nil {
		return []Hurdle{hurdle(wayNew, err.Error())}
	} else if to != x.To {
		return []Hurdle{hurdle(wayNew, "The new name leads to another place now. Try it again.")}
	}
	list = append(a.staysPut(x.From), a.keptAt(x.From, x.To)...)
	if x.crosses() {
		list = append(list, a.restsIn(x.From)...)
	}
	_, _, more := a.tiedTo(x.From, x.To, then)
	list = append(list, more...)
	if named, err := a.offerNames(x.From, x.To); err == nil { // one that cannot be read is never begun
		list = append(list, named...)
	}
	if len(a.Config().Pending) > 0 || !a.knowsCut(cut) {
		list = append(list, hurdle(wayServer, "A right changed just now, and the server does not know that yet. Try it again in a moment."))
	}
	in := a.sessionsAt(x.From)
	a.works.mu.Lock()
	for id := range a.works.bring {
		if slices.Contains(in, id) {
			list = append(list, concerns(wayCleans, id, "Workmate still takes the commits of this session out of its sandbox. Try it again in a moment."))
		}
	}
	a.works.mu.Unlock()
	if len(list) > 0 {
		return list
	}
	return a.lets(ctx, x) // one can have begun something by itself just now
}

// lets has the agents of the sessions there go, all at the same time, and tells which one did not.
func (a *App) lets(ctx context.Context, x shift) (list []Hurdle) {
	ctx, cancel := context.WithTimeout(ctx, shiftLeave)
	defer cancel()
	in := a.sessionsAt(x.From)
	gone := make([]bool, len(in))
	var all sync.WaitGroup
	for i, id := range in {
		all.Go(func() { gone[i] = a.opt.Agent.Leave(ctx, id) })
	}
	all.Wait()
	for i, id := range in {
		if !gone[i] {
			list = append(list, atWorkIn(id))
		}
	}
	return list
}

// reposOf gives the repositories that git has to be told about, where they belong now: those that
// were found, and those of which a session has a copy.
func (a *App) reposOf(x shift) []string {
	out := slices.Clone(x.Repos)
	add := func(repo string, places ...string) {
		if repo != "" && !slices.Contains(out, repo) && slices.ContainsFunc(append(places, repo), func(p string) bool { return rights.Within(x.From, p) }) {
			out = append(out, repo)
		}
	}
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	for _, w := range a.works.all {
		if w == nil || w.Place == wire.Sandbox {
			continue
		}
		if w.Dir != "" && w.Dir != w.Folder && len(w.Copies) == 0 {
			add(w.Folder, w.Dir)
		}
		for _, c := range w.Copies {
			add(c.Clone, c.Dir)
		}
	}
	slices.Sort(out)
	return out
}

// goesOver does the steps between the last look and the word to the server. The caller holds
// all that closesFor holds. After an error the folder is where it was and nothing of it is left,
// or something waits, and then get says what.
func (a *App) goesOver(ctx context.Context, x shift) (mends []string, err error) {
	m := &a.moves
	back := func(err error) ([]string, error) {
		if errors.Is(err, errMoveCut) {
			return nil, err
		}
		if bad := a.takesBack(); errors.Is(bad, errMoveCut) {
			return nil, bad
		} else if bad != nil {
			return nil, errors.New("Workmate could not take all of it back, and tries that again: " + bad.Error())
		}
		return nil, err
	}
	// 3. What it does is written down, and then the folder gets its mark.
	_, none := os.Lstat(filepath.Join(x.From, git.Dir))
	if x.Made = errors.Is(none, fs.ErrNotExist); x.Made {
		if err := git.Hide(ctx, x.From); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	m.now, m.ends, m.said, m.why = &x, false, false, ""
	m.mu.Unlock()
	if err := m.note(func(*shift) {}); err != nil {
		m.mu.Lock()
		m.now = nil
		m.mu.Unlock()
		os.Remove(m.path) // it is not there, or not known
		return nil, err
	}
	if err := m.after("noted"); err != nil {
		return nil, err
	}
	if err := m.putMark(x); err != nil {
		return back(err)
	}
	if err := m.after("mark"); err != nil {
		return nil, err
	}
	if err := m.note(func(x *shift) { x.Marked = true }); err != nil {
		return back(err)
	}
	if err := m.after("marked"); err != nil {
		return nil, err
	}
	// 4. The rules for the new place.
	if err := a.keep(func(*Config) {}); err != nil {
		return back(err)
	}
	if err := m.after("rules"); err != nil {
		return nil, err
	}
	// 5 and 6. In between git may not forget a copy.
	went := false
	err = git.Moving(func() error {
		if err := renames(x); err != nil {
			// A disk on the network can do it and still give an error. The mark went along, so that
			// says where the folder is. If nobody can tell, it waits.
			now, _ := m.get() // with what was written down since
			there, unsure := m.whereIs(now)
			if went = there || unsure != nil; unsure != nil {
				return unsure
			} else if !there {
				return err
			}
		}
		went = true
		if err := m.after("renamed"); err != nil {
			return err
		}
		if err := m.sureOf(x); errors.Is(err, errMoveCut) { // the mark went along
			return err
		} else if err != nil {
			log.Printf("the disk may not know the new name of a folder for sure yet: %v", err)
		}
		if err := m.after("renamed for sure"); err != nil {
			return err
		}
		mends = a.tellsGit(ctx, x)
		return m.after("git")
	})
	if errors.Is(err, git.ErrBusy) {
		err = hurdleError(hurdle(wayPlace, "Workmate is still at work on a copy of a repository, so nothing changed. That can take some minutes; try it again after that."))
	}
	if err != nil && !went {
		return back(err)
	} else if err != nil {
		return mends, err
	}
	return mends, a.follows()
}

// renames gives the folder its new name on the disk.
func renames(x shift) error {
	for began := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		err := renameNew(x.From, x.To)
		if err == nil {
			return nil
		}
		there, bad := os.Lstat(x.To)
		is, bad2 := os.Lstat(x.From)
		if errors.Is(err, fs.ErrExist) || bad == nil && (bad2 != nil || !os.SameFile(there, is)) {
			return hurdleError(hurdle(wayNew, errTaken.Error()))
		}
		if runtime.GOOS != "windows" || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if time.Since(began) > shiftTry {
			return hurdleError(hurdle(wayOpen, openText))
		}
	}
}

// tellsGit tells git the new places of all copies, and gives the repositories where that did
// not go well. Those are tried again before each turn.
func (a *App) tellsGit(ctx context.Context, x shift) (mends []string) {
	for _, repo := range x.Repos {
		known := func() (out git.Known) {
			for _, r := range []string{repo, x.at(repo)} { // the second if the sessions followed already
				k := a.copiesOf(r)()
				for _, p := range k.At {
					if p = x.at(p); !slices.Contains(out.At, p) {
						out.At = append(out.At, p)
					}
				}
				for _, w := range k.Away {
					if w = (git.Waiting{From: x.at(w.From), To: x.at(w.To)}); !slices.Contains(out.Away, w) {
						out.Away = append(out.Away, w)
					}
				}
			}
			return out
		}
		short, cancel := context.WithTimeout(ctx, copyTime)
		if err := git.Moved(short, x.at(repo), x.From, x.To, known); err != nil {
			mends = append(mends, x.at(repo))
			log.Printf("git does not know all copies of a repository at their new place: %v", err)
		}
		cancel()
	}
	return mends
}

// follows is step 7: all that the app keeps by the path of the folder goes to the new one. The
// caller holds what closesFor holds, or is the start of the app.
func (a *App) follows() error {
	m := &a.moves
	x, _ := m.get()
	s, list := withWide(a.setting(), x.Wide), x.without(a.Config().Folders)
	if x.crosses() {
		if err := a.settles(s); err != nil {
			return err
		}
		x, _ = m.get()
		list = x.others(a.Config().Folders) // those for the new place are there already
	}
	if x.told == nil {
		x.told = a.toldAll(list)
		m.mu.Lock()
		m.now.told = x.told
		m.mu.Unlock()
	}
	if err := a.works.rebase(x.at, func(id string, w *work) *work { return x.drops(x.Ends[id], w) }); err != nil {
		return err
	}
	a.forgetsYeses(x.Ends)
	if err := m.after("works"); err != nil {
		return err
	}
	f := &a.files
	a.readWritten()
	if now := rebase(x.From, x.To, tied{Files: f.written}).Files; now != nil {
		b, err := json.Marshal(now)
		if err == nil {
			err = store.WriteFile(a.writtenFile(), b)
		}
		if err != nil {
			return err
		}
		f.written, f.drafts = now, nil
		f.waiting.Store(0)
	}
	if err := m.after("files"); err != nil {
		return err
	}
	if err := a.offerFollows(x); err != nil {
		return err
	}
	if err := m.after("offer"); err != nil {
		return err
	}
	if err := a.notesName(x.At); err != nil {
		return err
	}
	if err := a.toolsFollow(x); err != nil {
		return err
	}
	if err := m.after("tools"); err != nil {
		return err
	}
	old := a.Config().Folders
	ends := func(on bool) {
		m.mu.Lock()
		m.ends = on
		m.mu.Unlock()
	}
	set := func(on bool) {
		m.mu.Lock()
		m.now.set = on
		m.mu.Unlock()
	}
	ends(true)
	if err := a.keep(func(c *Config) {
		// If this was done before, only the rules for the new place are left.
		if !x.crosses() {
			c.Folders = x.without(c.Folders)
		} else if !x.set {
			c.Folders = x.arrived(c.Folders, s)
		}
		*c = rebaseConfig(x.From, x.To, *c)
		c.Went = x.wentIn(c.Went)
		c.toolsWait(x)
		set(true)
	}); err != nil {
		ends(false)
		set(x.set)
		return err
	}
	if err := m.after("setup"); err != nil {
		return err
	}
	if err := m.note(func(x *shift) { x.There = true }); err != nil {
		return err // ends stays, because the old rules are gone; the next try does all of it once more
	}
	if err := m.after("there"); err != nil {
		return err
	}
	m.mu.Lock()
	m.last, m.why = append(m.last, x), "It waits for the server."
	m.mu.Unlock()
	a.forgets(x)
	a.enforce(old, a.Config().Folders)
	a.recheckDesk()
	why := "" // one that began a turn meanwhile ends that first
	if x.crosses() {
		why = "the linked folders inside this one changed; your next message goes on with that"
	}
	a.tellsClosed(x.told, why)
	return nil
}

// rebase gives what is known of all sessions other places, on the disk first. Before that, drops takes
// off what a session may not go on with.
func (w *works) rebase(at func(string) string, drops func(id string, w *work) *work) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	all := make(map[string]*work, len(w.all))
	for id, x := range w.all {
		all[id] = drops(id, x).rebased(at)
	}
	b, err := json.Marshal(all)
	if err == nil {
		err = store.WriteFile(w.path, b)
	}
	if err == nil {
		w.all = all
	}
	return err
}

// offerFollows does it for an update that was put ready in the folder. It is read as it is: one
// that is not proved stays that at its new place.
func (a *App) offerFollows(x shift) error {
	b, err := os.ReadFile(ready.Path(a.opt.Dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var o ready.Offer
	if json.Unmarshal(b, &o) != nil {
		return nil // nobody can use it
	}
	now := rebase(x.From, x.To, tied{Offer: &o}).Offer
	was, _ := json.Marshal(o)
	if b, _ := json.Marshal(now); string(b) == string(was) {
		return nil
	}
	if err := now.Write(a.opt.Dir); err != nil {
		return err
	}
	a.update.offers.mu.Lock()
	a.update.offers.mark = ""
	a.update.offers.mu.Unlock()
	return nil
}

// forgets drops what is only in memory about the old place. It is made anew when needed.
func (a *App) forgets(x shift) {
	a.repos.mu.Lock()
	for dir := range a.repos.all {
		if rights.Within(x.From, dir) {
			delete(a.repos.all, dir)
		}
	}
	a.repos.mu.Unlock()
	s := &a.sends
	s.mu.Lock()
	for path := range s.all {
		if rights.Within(x.From, path) {
			delete(s.all, path)
			delete(s.inner, path)
			delete(s.was, path)
			delete(s.late, path)
		}
	}
	s.mu.Unlock()
}

// takesBack leaves nothing of a move while the folder is at its old place. The caller holds what
// closesFor holds, or is the start of the app.
func (a *App) takesBack() error {
	m := &a.moves
	x, is := m.get()
	if !is {
		return nil
	}
	m.mu.Lock()
	m.ends = true
	m.mu.Unlock()
	list := a.Config().Folders
	if now := x.without(list); x.Marked && len(now) != len(list) {
		if err := a.keep(func(c *Config) { c.Folders = x.without(c.Folders) }); err != nil {
			return err
		}
	}
	if x.Marked { // without the mark nobody could tell where it is
		if err := m.note(func(x *shift) { x.Marked = false }); err != nil {
			return err
		}
	}
	if err := m.after("no mark counts"); err != nil {
		return err
	}
	if err := m.known(); err != nil {
		return err
	}
	dropMark(x.From, x)
	if err := m.after("mark taken back"); err != nil {
		return err
	}
	return m.gone()
}

// gone is the end of it.
func (m *shifts) gone() error {
	if err := os.Remove(m.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	syncFolder(filepath.Dir(m.path))
	if err := m.after("forgotten"); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now, m.ends, m.said, m.why = nil, false, false, ""
	return nil
}

// finishes is step 8 and 9: the server changes its part, and then nothing is left to do. If the
// server cannot be reached, the folder stays held on both sides, and the app tries it again.
func (a *App) finishes(ctx context.Context) error {
	m := &a.moves
	last, err := a.tellsMoved(ctx)
	if err == nil {
		err = a.knowsLast(ctx, last)
	}
	if err == nil {
		err = a.unbars()
	}
	if err != nil {
		if !errors.Is(err, errMoveCut) {
			err = errors.New("It waits for the server: " + err.Error())
			m.waitsFor(err.Error())
		}
		return err
	}
	if err := m.after("server"); err != nil {
		return err
	}
	if err := m.known(); err != nil {
		if !errors.Is(err, errMoveCut) {
			m.waitsFor(err.Error())
		}
		return err
	}
	x, _ := m.get()
	dropMark(x.To, x)
	if err := m.after("mark gone"); err != nil {
		return err
	}
	if err := m.gone(); err != nil {
		if !errors.Is(err, errMoveCut) {
			m.waitsFor(err.Error())
		}
		return err
	}
	a.missing.mu.Lock()
	a.missing.gone.known, a.missing.left.known = false, false
	a.missing.mu.Unlock()
	go a.tellMissing(context.Background(), false)
	return nil
}

// tellsMoved gives the last narrowing that this app has to know before anything begins there.
func (a *App) tellsMoved(ctx context.Context) (last *int64, err error) {
	m := &a.moves
	a.telling.Lock() // so that no older list of folders comes after it
	defer a.telling.Unlock()
	x, _ := m.get()
	says := func(id string) (int, error) {
		folders := a.Config().Folders
		if folders == nil {
			folders = []wire.Folder{}
		}
		out, code, err := a.moveSays(ctx, wire.MoveAsk{Do: wire.MoveDone, ID: id, Folders: folders, Missing: a.notFound(), Left: a.leftOwn()})
		if err == nil && !out.Done {
			err = errors.New("it did not say that it is done")
		}
		last = out.Last
		return code, err
	}
	if !x.Anew {
		code, err := says(x.ID)
		if code != http.StatusConflict {
			if err == nil {
				m.hasSaid()
			}
			return last, err
		}
		// It does not know this one, such as after an older copy of its data was put back. It still has
		// all under the old name, so it holds that once more. The new ID is written down before that:
		// else a hold of which the answer got lost, or at which this app closes, would stay for good.
		if err := m.anew(); err != nil {
			return nil, err
		}
	}
	if err := a.holdsAnew(ctx); err != nil {
		return nil, err
	}
	x, _ = m.get()
	if _, err = says(x.ID); err == nil {
		m.hasSaid()
	}
	return last, err
}

func (m *shifts) hasSaid() {
	m.mu.Lock()
	m.said = true
	m.mu.Unlock()
}

// anew gives the move another ID, for a hold that is still to be asked.
func (m *shifts) anew() error {
	return m.note(func(x *shift) { x.ID, x.Anew = store.NewID(), true })
}

// holdsAnew has a server that lost the move hold the folder once more, until this app knows what was taken
// away by the old name: it only goes by that before "done". Each try is about the same ID, and the server
// answers the same as before if it holds that already. Nothing lets go in between: the folder is at its
// new place, so the only way is on.
func (a *App) holdsAnew(ctx context.Context) error {
	m := &a.moves
	x, _ := m.get()
	hold := func(back string) (wire.Moving, int, error) {
		return a.moveSays(ctx, wire.MoveAsk{Do: wire.MoveHold, ID: x.ID, From: x.From, To: x.To, Back: back})
	}
	out, code, err := hold(x.Back)
	if code == http.StatusConflict {
		// It can hold this folder by an ID that nobody here knows, as an older copy of its data can. Or it let
		// this ID go when the computer was removed. No other folder is on its way here, so all of them can go.
		if _, _, err := a.moveSays(ctx, wire.MoveAsk{Do: wire.MoveLetGo}); err != nil {
			return err
		}
		if err := m.anew(); err != nil {
			return err
		}
		x, _ = m.get()
		if out, code, err = hold(x.Back); x.Back != "" && code == http.StatusConflict { // it does not know that one either; the folder is there, so then all goes along
			out, _, err = hold("")
		}
	}
	if err != nil {
		return err
	} else if list := hurdlesOf(out.InWay); len(list) > 0 {
		return errors.New(list[0].Text)
	} else if err := a.knowsLast(ctx, out.Last); err != nil {
		return err
	}
	// A tool can have got a choice for the new name since the copy that the server goes by now.
	for _, t := range out.Tools {
		if !slices.Contains(x.Tools, t.ID) {
			x.Tools = append(slices.Clone(x.Tools), t.ID)
		}
	}
	if err := m.note(func(now *shift) { now.Tools = x.Tools }); err != nil {
		return err
	}
	if err := a.keep(func(c *Config) { // else the server would not know which one is put back
		c.toolsWait(x)
		c.Went = each(c.Went, func(w Went) Went {
			if w.At == x.At {
				w.ID = x.ID
			}
			return w
		})
	}); err != nil {
		return err
	}
	go a.tellTools(context.Background())
	return m.note(func(x *shift) { x.Anew = false })
}

// ---- Going on with one that stopped ----

// resumes looks at what an app before this one was doing, before anything else begins. It takes
// it back, or brings the app in line with the disk. The server hears it with the connection.
func (a *App) resumes() {
	x, is := a.moves.get()
	if is {
		a.moves.mu.Lock() // the list has it since the rules are at the new place
		a.moves.now.set = slices.ContainsFunc(a.cfg.Went, func(w Went) bool { return w.At == x.At })
		a.moves.mu.Unlock()
	}
	if !is || x.There {
		if is {
			if err := a.takesOver(); err != nil {
				log.Printf("the form of a move stays as an earlier app wrote it: %v", err)
			}
			a.moves.waitsFor("It waits for the server.")
		}
		return
	}
	a.settlesMove(context.Background())
}

// settlesMove does that. The caller holds what closesFor holds, or is the start of the app.
func (a *App) settlesMove(ctx context.Context) {
	m := &a.moves
	if err := a.takesOver(); err != nil { // before any rule is worked out again
		m.waitsFor(err.Error())
		return
	}
	x, _ := m.get()
	there, err := m.whereIs(x)
	if err == nil && !there {
		if err = a.takesBack(); err == nil {
			a.journal.write("a folder stays as it was, because Workmate stopped just before it got " + x.gets() + ": " + x.From)
			m.bar(x)
			return
		}
	} else if err == nil {
		if bad := m.sureOf(x); errors.Is(bad, errMoveCut) {
			return
		} else if bad != nil {
			log.Printf("the disk may not know the new name of a folder for sure yet: %v", bad)
		}
		if err = git.Moving(func() error { a.tellsGit(ctx, x); return nil }); err != nil {
			log.Printf("git did not hear of the new place of a folder: %v", err) // it does before the next turn
		}
		if err = a.follows(); err == nil {
			a.journal.write("a folder got " + x.gets() + ", and Workmate finished that now: " + x.To)
			return
		}
	}
	if !errors.Is(err, errMoveCut) {
		m.waitsFor(err.Error())
	}
}

// goesOn tries to finish what waits, and to say what the server did not hear. The caller has the
// turn.
func (a *App) goesOn(ctx context.Context) {
	m := &a.moves
	x, is := m.get()
	if is && !x.There {
		// Before anything is locked: while a disk is silent all other folders go on.
		if _, err := m.whereIs(x); err != nil {
			m.waitsFor(err.Error())
			return
		}
		open, list := a.closesFor(ctx, x)
		if len(list) > 0 {
			return
		}
		a.settlesMove(context.WithoutCancel(ctx))
		open()
		if x, is = m.get(); is && x.There {
			a.startRepos()
		}
	}
	if is && x.There {
		a.finishes(ctx)
	}
	a.freesAll(ctx, ctx)
}

// settlesFirst does it before the app connects, so that the server has the folder at its new
// place before it hears of the folders here.
func (a *App) settlesFirst(ctx context.Context) {
	m := &a.moves
	if !m.turn.TryLock() {
		return
	}
	defer m.turn.Unlock()
	if x, is := m.get(); m.isCut() || is && !x.There {
		return // the disk says more later; that can take long
	}
	a.goesOn(ctx)
}

func (a *App) watchMove(ctx context.Context) {
	m := &a.moves
	for ctx.Err() == nil {
		pause(ctx, shiftAgain)
		linked := a.LinkState() == Linked
		m.mu.Lock()
		waits := !m.cut && (m.now != nil && (!m.now.There || linked) || m.now == nil && m.frees && linked)
		m.mu.Unlock()
		if waits && ctx.Err() == nil && m.turn.TryLock() {
			a.goesOn(ctx)
			m.turn.Unlock()
		}
		if linked && !m.isCut() {
			a.tellsLeft(ctx)
		}
	}
}

// ---- Putting it back ----

// Went is a folder that got another name. These stay as they were written, also after the next
// one: an earlier setup, and the folder of one that is put back, follow them in this order.
type Went struct {
	ID   string `json:"id"` // at the server too
	From string `json:"from"`
	To   string `json:"to"`
	At   int64  `json:"at"`             // no two have the same
	Over bool   `json:"over,omitempty"` // nobody puts it back: a person left it, it put another one back, or the folder is gone
	Tell bool   `json:"tell,omitempty"` // a person left it, and the server does not know that yet

	// Of one that got another folder around it: whether it kept its rules, and its own rules just before
	// it and just after it, as long as it can be put back.
	Keep bool            `json:"keep,omitempty"`
	Was  json.RawMessage `json:"was,omitempty"`
	Now  json.RawMessage `json:"now,omitempty"`
	Back string          `json:"back,omitempty"` // the one that this puts back

	Tools []string `json:"tools,omitempty"` // those that wait in it since this one, by ID; see Config.toolsWait
}

// wentIn gives the list with this one in it, once.
func (x shift) wentIn(list []Went) []Went {
	if slices.ContainsFunc(list, func(w Went) bool { return w.At == x.At }) {
		return list
	}
	w := Went{ID: x.ID, From: x.From, To: x.To, At: x.At, Over: x.Back != ""}
	if x.crosses() {
		if w.Keep, w.Back = x.Keep, x.Back; !w.Over {
			w.Was, _ = json.Marshal(x.Was)
			w.Now, _ = json.Marshal(x.Now)
		}
	}
	return append(slices.Clone(list), w)
}

// sameRuled goes by the capitals of the system that the path is of, as the rules do.
func sameRuled(a, b string) bool { return rights.Within(a, b) && rights.Within(b, a) }

// wentTo tells where the folder of one of them is by now. No, if that folder got another name
// once more, or another one got its place.
func (c Config) wentTo(i int) (path string, is bool) {
	path = c.Went[i].To
	for _, w := range c.Went[i+1:] {
		if sameRuled(w.From, path) || sameRuled(w.To, path) {
			return "", false
		}
		path = rights.Rebase(w.From, w.To, path)
	}
	return path, true
}

// binned reports whether a folder is in the bin, by itself or with one around it.
func (c Config) binned(path string) bool {
	return slices.ContainsFunc(c.Deleted, func(d Deleted) bool { return rights.Within(d.Path, path) })
}

// CanGoBack is a folder that got another name and can get its old one again.
type CanGoBack struct {
	ID   string `json:"id"`
	Path string `json:"path"`         // as it is now
	Name string `json:"name"`         // the old one
	In   string `json:"in,omitempty"` // where it was, if that is in another folder
	At   int64  `json:"at"`
}

// canGoBack lists them for the page. Whether something is in the way of one is for LookAtBack.
func (a *App) canGoBack() []CanGoBack {
	cfg, out := a.Config(), []CanGoBack{}
	for i, w := range cfg.Went {
		if path, is := cfg.wentTo(i); is && !w.Over && !cfg.binned(path) && a.moves.heldAt(path) == nil {
			out = append(out, CanGoBack{ID: w.ID, Path: path, Name: filepath.Base(w.From), In: cfg.goesTo(i, path).in, At: w.At})
		}
	}
	return out
}

// goesBack gives the folder of one of them as it is now, and the name and place that it had.
func (a *App) goesBack(id string) (g goal, err error) {
	cfg := a.Config()
	i := slices.IndexFunc(cfg.Went, func(w Went) bool { return w.ID == id })
	if i < 0 || cfg.Went[i].Over {
		return g, errors.New("this new name cannot be put back any more; give the folder its old name yourself")
	}
	path, is := cfg.wentTo(i)
	if !is {
		return g, errNamedSince
	} else if cfg.binned(path) {
		return g, errors.New("this folder was deleted: " + path + ". Put that back first, in Settings under Deleted folders")
	}
	return cfg.goesTo(i, path), nil
}

// LookAtBack is LookAtMove for one that a person wants to put back.
func (a *App) LookAtBack(ctx context.Context, id string) (ToMove, error) {
	g, err := a.goesBack(id)
	if err != nil {
		return ToMove{}, err
	}
	out, _ := a.looksAtMove(ctx, moveTime, g)
	return out, nil
}

// LeaveName is that a person leaves the new name as it is, so nothing offers the old one any more.
func (a *App) LeaveName(id string) error {
	err := a.keep(func(c *Config) {
		c.Went = each(c.Went, func(w Went) Went {
			if w.ID == id && !w.Over {
				w.Over, w.Tell, w.Was, w.Now = true, true, nil, nil
			}
			return w
		})
	})
	if err == nil && a.LinkState() == Linked {
		go a.tellsLeft(context.Background())
	}
	return err
}

// tellsLeft says it to the server, so that no phone offers the old name either. Until that heard it,
// also after a new start, each connection says it once more. This app says no in any case.
func (a *App) tellsLeft(ctx context.Context) {
	for _, w := range a.Config().Went {
		if !w.Tell {
			continue
		}
		// An answer is enough, also that it does not know this one. Then it offers nothing.
		if _, code, _ := a.moveSays(ctx, wire.MoveAsk{Do: wire.MoveLeft, ID: w.ID}); code == 0 || code >= 500 || code == http.StatusForbidden {
			return
		}
		if err := a.keep(func(c *Config) {
			c.Went = each(c.Went, func(x Went) Went { x.Tell = x.Tell && x.ID != w.ID; return x })
		}); err != nil {
			return
		}
	}
}

// leftWith is the list after a folder was removed for good: another one can get its place.
func (c Config) leftWith(gone string) []Went {
	out := slices.Clone(c.Went)
	for i := range out {
		if path, is := c.wentTo(i); is && rights.Within(gone, path) {
			out[i].Over = true
		}
	}
	return out
}

// namesFile has the time of each new name that a folder got here, and nothing else. An older version of
// Workmate drops the list in the settings, and leaves this. So it shows that a new name is missing there.
func (a *App) namesFile() string { return filepath.Join(a.opt.Dir, "renamed.json") }

func (a *App) names() (list []int64, err error) {
	b, err := os.ReadFile(a.namesFile())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err == nil {
		err = json.Unmarshal(b, &list)
	}
	if err != nil {
		return nil, errors.New("Workmate cannot read " + a.namesFile() + " (" + err.Error() + "), which says when folders got another name")
	}
	return list, nil
}

// notesName writes one down, before the list in the settings has it.
func (a *App) notesName(at int64) error {
	list, err := a.names()
	if err != nil || slices.Contains(list, at) {
		return err
	}
	b, err := json.Marshal(append(list, at))
	if err != nil {
		return err
	}
	return store.WriteFile(a.namesFile(), b)
}

// lastName is the last new name that all here follows, for what is written down now: so it tells
// apart what an earlier setup knows of and what came after it.
func (a *App) lastName() (last int64) {
	list, _ := a.names() // without it no earlier setup is put back
	x, going := a.moves.get()
	for _, w := range a.Config().Went {
		last = max(last, w.At)
	}
	for _, at := range list {
		if !going || at != x.At { // else that one can still be to come
			last = max(last, at)
		}
	}
	return last
}

// sinceThen gives the folders of an earlier setup as they are called now. after is the last new name
// that it knew of, or 0. What was at a new place before a folder came there is not that folder,
// so its rules do not count for it.
func (a *App) sinceThen(list []wire.Folder, after int64) ([]wire.Folder, error) {
	names, err := a.names()
	if err != nil {
		return nil, err
	}
	went := a.Config().Went
	known := func(at int64) bool { return slices.ContainsFunc(went, func(w Went) bool { return w.At == at }) }
	if after != 0 && !known(after) && !slices.Contains(names, after) || slices.ContainsFunc(names, func(at int64) bool { return at > after && !known(at) }) {
		return nil, errors.New("Workmate does not know any more which folders got another name since that setup, so it cannot put it back")
	}
	s, had, tops := a.setting(), map[string]hadRules{}, []string{}
	s.Wide = once(a.wide)
	for _, w := range went {
		if w.At <= after {
			continue
		}
		for i := range tops {
			tops[i] = rights.Rebase(w.From, w.To, tops[i])
		}
		if apartFolders(w.From, w.To) {
			list, tops = w.sinceMoved(list, had, s), append(tops, w.To)
			continue
		}
		if !rights.Within(w.From, w.To) { // else only the capitals differ
			list = slices.DeleteFunc(slices.Clone(list), func(f wire.Folder) bool { return rights.Within(w.To, f.Path) })
		}
		list = rights.Rename(list, w.From, w.To)
	}
	// What is away from GitHub in a folder that got another place stays that.
	cfg := a.Config()
	for _, f := range cfg.Folders {
		if f.Local && slices.ContainsFunc(tops, func(top string) bool { return rights.Within(top, f.Path) }) {
			list = rights.Shut(list, f.Path, s)
		}
	}
	return list, nil
}

// ---- From a phone ----

// A person on a linked phone asks the server, and that passes it on as a wire.Rename. There is only a
// name in it. This app looks and decides as for its own window, and does no more than that: a new
// name from a phone may change no rule, also not one that a person would see before the press.

// wishSays is how often the server hears that this app is still at work on it. A test makes it shorter.
var wishSays = 8 * time.Second

const mostShown = 20

// shownLook is a look as a phone got it. The press names it, so nobody can say that they saw another one.
type shownLook struct {
	id, path, name, back string
	look                 ToMove
}

// looksForPhone answers a look of a person on a phone.
func (a *App) looksForPhone(ctx context.Context, c wire.Command) {
	out, err := wire.Looked{ID: c.ID, Folders: []wire.Entry{}}, error(nil)
	x := shownLook{id: store.NewID(), path: c.Folder, name: c.Rename.Name, back: c.Rename.Back}
	g := goal{path: x.path, name: x.name}
	// The server says that one is done a moment before this app put all away. Who looks then does not
	// have to hear of that.
	soon, cancel := context.WithTimeout(ctx, 3*time.Second)
	a.waits(soon, func() bool { return a.moves.heldAt(x.path) == nil })
	cancel()
	if x.back != "" {
		if g, err = a.goesBack(x.back); err == nil && g.path != x.path {
			err = errNamedSince
		} else if err == nil && g.in != "" {
			err = errOnlyName
		}
	}
	if err == nil {
		x.look, _ = a.looksAtMove(ctx, moveTime, g)
		x.look.InWay = append(a.onlyHere(x.look, x.back), x.look.InWay...)
		m := &a.moves
		m.mu.Lock()
		m.shown = append(m.shown, x)
		m.shown = m.shown[max(0, len(m.shown)-mostShown):]
		m.mu.Unlock()
		far := x.look
		far.InWay = a.fromAfar(far.InWay)
		out.Rename, err = json.Marshal(struct {
			ToMove
			Look string `json:"look"`
		}{far, x.id})
	}
	if err != nil {
		out.Problem = err.Error()
	}
	if b, err := json.Marshal(out); err == nil {
		a.post(ctx, "/api/app/looked", b)
	}
}

// renamesForPhone does what a person asked there. The server knows from the move itself that it is
// done. If nothing changed, it hears why.
func (a *App) renamesForPhone(ctx context.Context, c wire.Command) {
	m, q := &a.moves, wanted{goal: goal{path: c.Folder, name: c.Rename.Name, back: c.Rename.Back}, wish: c.ID}
	if c.ID == "" || (q.name == "") == (q.back == "") {
		return
	}
	m.mu.Lock()
	again := m.wishes[c.ID]
	if m.wishes == nil {
		m.wishes = map[string]bool{}
	}
	m.wishes[c.ID] = true
	for _, x := range m.shown { // one that this app does not know any more said nothing
		if x.id == c.Rename.Saw && x.path == q.path && x.name == q.name && x.back == q.back {
			q.saw = x.look
		}
	}
	m.mu.Unlock()
	if again {
		return
	}
	busy, done := context.WithCancel(ctx)
	go func() { // a look can take longer than the server waits for an app that is silent
		for busy.Err() == nil {
			if pause(busy, wishSays); busy.Err() == nil {
				a.moveSays(busy, wire.MoveAsk{Do: wire.MoveBusy, ID: c.ID})
			}
		}
	}()
	out, err := a.moveFolder(ctx, q)
	done()
	var not *wire.NotRenamed
	switch {
	case errors.Is(err, errMoveCut):
		return
	case err != nil:
		not = &wire.NotRenamed{Why: "Nothing changed: " + err.Error()}
	case out.More:
		not = &wire.NotRenamed{More: true}
	case len(out.InWay) > 0:
		not = a.notFor(out.InWay)
	default: // it has its new name, or nobody can tell yet and the app goes on with it
		return
	}
	// If the server held it, it heard this already.
	a.moveSays(context.WithoutCancel(ctx), wire.MoveAsk{Do: wire.MoveLetGo, ID: c.ID, Not: not})
}

// notFor is what is in the way in words. The page looks again for the rest.
func (a *App) notFor(list []Hurdle) *wire.NotRenamed {
	if len(list) == 0 { // the app closes
		return &wire.NotRenamed{Why: "Nothing changed, because Workmate closed."}
	}
	return &wire.NotRenamed{Why: a.fromAfar(list)[0].Text}
}

// fromAfar gives what is in the way in words for who reads it on a phone, and is not at this computer.
func (a *App) fromAfar(list []Hurdle) []Hurdle {
	out, name := slices.Clone(list), a.Config().Name
	for i := range out {
		if out[i].What == wayOpen {
			out[i].Text = "Another program on " + name + " has a file open in it. Nothing changed. Close it there, and try again."
		}
		out[i].Text = strings.ReplaceAll(out[i].Text, "on this computer", "on "+name)
	}
	return out
}

// renameRules is what a new name does with the rules. A test has one that changes more.
var renameRules = rights.Rename

// sameRules reports whether a new name changes nothing in the rules of a folder and of all in it,
// but for their paths.
func sameRules(list []wire.Folder, from, to string) bool {
	now, want := renameRules(list, from, to), rights.Clone(list)
	for i := range want {
		want[i].Path = rights.Rebase(from, to, want[i].Path)
	}
	if !rights.Same(want, now) || !slices.EqualFunc(want, now, sameOff) || slices.ContainsFunc(list, func(f wire.Folder) bool { return !rights.Within(from, f.Path) && under(to, f.Path) }) {
		return false
	}
	// If it has none of its own, those of the folder around it count, and that has to be the same one.
	was, is := rights.Around(want, to), rights.Around(now, to)
	old := rights.Around(list, from)
	return was != nil && is != nil && old != nil && is.Path == was.Path && was.Path == rights.Rebase(from, to, old.Path)
}

// sameOff compares what rights.Same leaves out, because it gives no right by itself: where auto
// mode is off. If that got lost, agents would go on by themselves again.
func sameOff(f, g wire.Folder) bool { return maps.Equal(f.Off, g.Off) }

// onlyHere says why a person cannot give this name on a phone: it would change a rule, or
// something would count here that did not. back is the ID of the one that is put back.
func (a *App) onlyHere(look ToMove, back string) (out []Hurdle) {
	cfg := a.Config()
	add := func(why string) {
		out = append(out, hurdle(wayWindow, "Do this in the Workmate window on "+cfg.Name+", because "+why+"."))
	}
	if i := slices.IndexFunc(cfg.Went, func(w Went) bool { return w.ID == back }); back != "" && (i < 0 || filepath.Dir(cfg.Went[i].From) != filepath.Dir(cfg.Went[i].To)) {
		add("it also gives the folder another place")
	}
	for _, f := range cfg.Folders {
		if rights.IsOnly(&f) && rights.Within(look.Path, f.Path) {
			add(filepath.Base(f.Path) + " is open for one repository on GitHub, and a new name closes that")
			break
		}
	}
	if look.To == "" {
		return out
	}
	// Who had the old name when the folder lost it, gets back what it lost. Anybody else is new.
	// Where it only can be there, nothing is kept for it, and the person reads that before the press.
	joins := slices.ContainsFunc(look.Joined, func(o wire.HasToo) bool {
		return o.Sure && !slices.ContainsFunc(look.before, func(b wire.HasToo) bool { return b.Computer == o.Computer && b.Path == o.Path })
	})
	kept := look.Joins
	kept.Tools = 0 // none of those counts here before somebody in that window says so
	if joins || kept != (wire.Along{}) {
		add("there is a folder with the name " + filepath.Base(look.To) + " already, and what Workmate keeps for that would count here too")
	}
	if len(out) == 0 && !sameRules(cfg.Folders, look.Path, look.To) {
		add("it would change what may be done in this folder")
	}
	return out
}

// ---- The mark ----

// markIn opens the folder of Workmate in a folder, and not what a link in its place leads to.
func markIn(folder string, made bool) (*os.Root, error) {
	outer, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	defer outer.Close()
	return openReal(outer, git.Dir, made)
}

// putMark puts the mark in the folder, and waits until the disk has it. That is only done as long
// as move.json says that nothing has a mark: from then on nobody writes or removes it until all
// is done, because it is the only thing that says where the folder is. What is there before is
// of another move, which left it.
func (m *shifts) putMark(x shift) error {
	in, err := markIn(x.From, true)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := in.Remove(moveMark); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := m.writes(in, moveMark, x.ID, "mark begun"); err != nil {
		return err
	}
	syncFolder(filepath.Join(x.From, git.Dir))
	syncFolder(x.From)
	return nil
}

// sureOf waits until the disk has the new name of the folder. Not every system can ask that of a
// folder. But a disk that keeps a list of what it does writes that in order, so a file that is
// made in the folder after it and is there for sure says it too. That is a second file, and the
// mark stays as it is.
func (m *shifts) sureOf(x shift) error {
	defer syncFolder(filepath.Dir(x.To))
	if x.crosses() {
		defer syncFolder(filepath.Dir(x.From))
	}
	in, err := markIn(x.To, false)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := in.Remove(moveSure); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := m.writes(in, moveSure, x.ID, "sure begun"); err != nil {
		return err
	}
	return in.Remove(moveSure)
}

// writes makes a new file with this in it, and waits until the disk has it. A test can stop it
// while the file is empty.
func (m *shifts) writes(in *os.Root, name, text, step string) error {
	f, err := in.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := m.after(step); err != nil {
		f.Close()
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Sync(), f.Close())
}

// known waits until the disk has what move.json says now, before the mark goes. The folder can be on
// another disk, and after a power cut that one can have lost the mark while this one still has the
// move.json that counts on it. Not every system can ask that of a folder: see sureOf.
func (m *shifts) known() error {
	in, err := os.OpenRoot(filepath.Dir(m.path))
	if err != nil {
		return err
	}
	defer in.Close()
	if err := in.Remove(moveSure); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := m.writes(in, moveSure, "move.json is on the disk", "known begun"); err != nil {
		return err
	}
	return in.Remove(moveSure)
}

// dropMark takes the mark away. If that cannot be, it stays: it says nothing without move.json.
func dropMark(folder string, x shift) {
	in, err := markIn(folder, false)
	if err != nil {
		return
	}
	in.Remove(moveSure) // of one that stopped
	err = in.Remove(moveMark)
	in.Close()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("the mark of a folder that got another name stays: %v", err)
	}
	if x.Made {
		os.Remove(filepath.Join(folder, git.Dir)) // only if nothing is in it
	}
}

// marked reports whether a folder has the mark of a move. An error says that nobody can tell.
func marked(folder, id string) (bool, error) {
	if st, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	} else if !st.IsDir() {
		return false, nil
	}
	in, err := markIn(folder, false)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errAway) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	defer in.Close()
	st, err := in.Lstat(moveMark)
	if errors.Is(err, fs.ErrNotExist) || err == nil && (!st.Mode().IsRegular() || st.Size() > 100) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	b, err := in.ReadFile(moveMark)
	return string(b) == id, err
}

// whereIs tells whether a folder that was on its way is at its new place. An error says that
// this is not known now, such as when its disk is away. As long as a disk did not answer one
// look, there is no next one: each would hang in the system too.
func (m *shifts) whereIs(x shift) (there bool, err error) {
	if !x.Marked {
		return false, nil // nothing was renamed before that was written down
	}
	if !m.seeks.CompareAndSwap(false, true) {
		return false, errDisk
	}
	type answer struct {
		there bool
		err   error
	}
	got := make(chan answer, 1)
	go func() { // a disk can be silent for as long as it likes
		there, err := lookWhere(x)
		m.seeks.Store(false) // first, or who asks at once hears that this one still goes on
		got <- answer{there, err}
	}()
	select {
	case x := <-got:
		return x.there, x.err
	case <-time.After(shiftWait):
		return false, errDisk
	}
}

// lookWhere is where. A test has one that does not answer.
var lookWhere = shift.where

func (x shift) where() (there bool, err error) {
	old, err := marked(x.From, x.ID)
	now, err2 := marked(x.To, x.ID)
	if err := errors.Join(err, err2); err != nil {
		return false, errors.New("Workmate cannot see where it is: " + err.Error())
	}
	if old && now {
		a, err := os.Lstat(x.From)
		b, err2 := os.Lstat(x.To)
		if err != nil || err2 != nil || !os.SameFile(a, b) {
			return false, errors.New("There are two folders that say they are it, at the old and at the new place. Put one of them somewhere else.")
		}
		// Only other capitals, and both names lead to it. The list has the name that it has.
		list, err := os.ReadDir(filepath.Dir(x.To))
		if err != nil {
			return false, err
		}
		return slices.ContainsFunc(list, func(e fs.DirEntry) bool { return e.Name() == filepath.Base(x.To) }), nil
	}
	if !old && !now {
		return false, errors.New("It is not at its old place and not at its new one. If its disk is not connected, connect it. If it is there, put a file named " + moveMark + " in its folder " + git.Dir + " that only says " + x.ID)
	}
	return now, nil
}

// syncFolder has the disk keep the names in a folder, where a system can do that.
func syncFolder(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}
