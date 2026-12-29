package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// How a private thread ends, and what is cleared up then: see "What happens at the end of a private
// thread" in the plan.
//
// The app keeps a book on disk: the random IDs of its own private threads, each under one of the
// words below. So it knows after a crash which ones have to go, and it never touches one of another
// app that uses the same Docker.
const (
	privateRests = "rests" // it waits for a message, and the server has all that it said
	privateWorks = "works" // it is at work, or not all is told. After a crash it is over
	privateOver  = "over"  // all of it has to go
	privateLast  = "last"  // all of it is gone, and only the server still has to hear that
)

const (
	privateBookFile = "private.json"
	privateStep     = "-private-" // for the update, which waits for it

	privateSilence = time.Hour       // without a sign within an answer, or without a line for what waits
	privateGap     = time.Minute     // a longer time between two looks counts as this: the computer slept
	privateRoom    = 16 << 20        // of what waits in memory, of all private threads together
	clearFirst     = 5 * time.Second // until what could not be cleared up is tried again; each time twice as long
	clearMost      = 5 * time.Minute
)

var (
	errPrivateServer = errors.New("the server of Workmate is away, or is older and cannot have a private thread")
	errPrivateUpdate = errors.New("an update of Workmate goes on. Try it again after that")
	errPrivateNote   = errors.New("this computer cannot write down that there is a private thread; make room on the disk")
	errPrivateSilent = errors.New("its model gave no sign for an hour")
	errPrivateLine   = errors.New("the server could not be reached for an hour, or longer than the memory can hold what waits")
	errPrivateEnded  = errors.New("the server does not have this thread any more")
	errPrivateHalt   = errors.New("a person stopped it")
	errPrivateRest   = errors.New("not all of this thread is gone yet; Workmate goes on with it")
)

// privateHome is a server as it was when a thread began. What the thread says goes to no other one.
type privateHome struct{ way, host, own string }

type privateEnds struct {
	book   *store.PrivateBook
	unsent unsent
	ring   chan struct{} // there is something to clear up
	first  chan struct{} // closed once what an earlier run of the app left was looked at
	once   sync.Once
	now    func() time.Time

	clearing sync.Mutex // held by who clears up; taken before mu

	mu    sync.Mutex
	to    privateHome // the server on the line; empty if there is none that knows private threads
	asks  bool        // that server still has to say which are over
	known map[string]*PrivateThread
	busy  map[string]int  // what is under way in a sandbox, by thread; clearing up waits for that
	here  map[string]bool // over, and nothing is left on this computer
	looks time.Time
}

func (a *App) openPrivates(path string) {
	e := &a.ends
	e.book, e.now = store.OpenPrivateBook(path), time.Now
	e.unsent.open()
	e.ring, e.first = make(chan struct{}, 1), make(chan struct{})
	e.known, e.busy, e.here = map[string]*PrivateThread{}, map[string]int{}, map[string]bool{}
	for _, id := range e.book.Of(privateWorks) {
		e.book.Put(id, privateOver)
	}
	if len(e.book.Of(privateOver, privateLast)) == 0 && len(a.runs.privates()) == 0 {
		e.once.Do(func() { close(e.first) })
	}
}

func (e *privateEnds) rings() {
	select {
	case e.ring <- struct{}{}:
	default:
	}
}

func (e *privateEnds) over(id store.PrivateID) bool {
	word := e.book.Is(id)
	return word == privateOver || word == privateLast
}

// isPrivate says whether this is a private thread of this app, open or not. What is for ordinary
// sessions never reaches one.
func (a *App) isPrivate(session string) bool {
	id, ok := store.ReadPrivateID(session)
	return a.threads.has(session) || ok && a.ends.book.Is(id) != ""
}

// enters begins something in the sandbox of a thread, and refuses that during an update or once the
// thread is over. Without an error, what it gives has to be called at the end.
func (a *App) enters(id store.PrivateID) (leave func(), err error) {
	e := &a.ends
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.over(id) {
		return nil, errPrivateOver
	} else if !a.update.passes(a.opt.Dir, privateStep) {
		return nil, errPrivateUpdate
	}
	s := id.String()
	e.busy[s]++
	return func() {
		a.update.leave(privateStep)
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.busy[s]--; e.busy[s] == 0 {
			delete(e.busy, s)
		}
	}, nil
}

// privateBegins writes down that a thread is at work. If the disk does not take that, it is as it was.
// One that ended just now stays over.
func (a *App) privateBegins(id store.PrivateID) error {
	e := &a.ends
	e.mu.Lock()
	defer e.mu.Unlock()
	was := e.book.Is(id)
	if e.over(id) {
		return errPrivateOver
	} else if e.book.Put(id, privateWorks) != nil {
		e.book.Put(id, was)
		return errPrivateNote
	}
	return nil
}

// ---- What the server is told ----

// privateLine keeps which server is on the line. It counts only if that server knows private threads.
func (a *App) privateLine(on bool, own string, knows bool) {
	e := &a.ends
	cfg := a.Config()
	e.mu.Lock()
	if e.to = (privateHome{}); on && knows {
		e.to, e.asks = privateHome{cfg.Home, cfg.host(), own}, true
	}
	e.mu.Unlock()
	if on {
		e.unsent.rings()
		e.rings()
	}
}

func (a *App) privateServer() privateHome {
	a.ends.mu.Lock()
	defer a.ends.mu.Unlock()
	return a.ends.to
}

// tellPrivate sends a request about private threads, only to that one server. Its errors have
// nothing of a thread in them.
func (a *App) tellPrivate(ctx context.Context, to privateHome, what string, body, answer any) (code int, err error) {
	if to == (privateHome{}) || a.privateServer() != to {
		return 0, errPrivateServer
	}
	b, err := json.Marshal(body)
	if err != nil {
		return 0, errors.New("this cannot be told")
	}
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	r, err := a.request(ctx, http.MethodPost, "/api/app/private/"+what, bytes.NewReader(b))
	if err != nil || r.URL.Host != to.host {
		return 0, errPrivateServer
	}
	resp, err := a.client().Do(r)
	if err != nil {
		return 0, errPrivateServer
	}
	defer resp.Body.Close()
	defer io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode >= 300 {
		return resp.StatusCode, errors.New("the server refuses it")
	}
	if answer != nil && json.NewDecoder(resp.Body).Decode(answer) != nil {
		return 0, errPrivateServer
	}
	return resp.StatusCode, nil
}

// sendPrivates tells the server what private threads say, until ctx ends, and looks meanwhile
// whether one rests or has to end.
func (a *App) sendPrivates(ctx context.Context) {
	e := &a.ends
	for ctx.Err() == nil {
		a.lookPrivates(e.now())
		if a.sendPrivate(ctx) {
			continue
		}
		var soon <-chan time.Time
		if e.many() > 0 {
			soon = time.After(time.Second)
		}
		select {
		case <-e.unsent.wake:
		case <-soon:
		case <-ctx.Done():
		}
	}
}

func (e *privateEnds) many() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.known)
}

// sendPrivate sends one bundle, and says whether to go on with the next one. After an error it first
// waits a moment.
func (a *App) sendPrivate(ctx context.Context) bool {
	e := &a.ends
	to := a.privateServer()
	id, steps := e.unsent.next(func(id string) bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		t := e.known[id]
		return t != nil && t.to == to && to != privateHome{}
	})
	if len(steps) == 0 {
		return false
	}
	code, err := a.tellPrivate(ctx, to, "steps", struct { // as wire.PrivateSteps
		Thread string            `json:"thread"`
		Steps  []json.RawMessage `json:"steps"`
	}{id, steps}, nil)
	if err == nil {
		e.unsent.took(id, len(steps))
		return true
	}
	switch code {
	case http.StatusNotFound, http.StatusGone, http.StatusRequestEntityTooLarge, http.StatusBadRequest:
		e.mu.Lock()
		t := e.known[id]
		e.mu.Unlock()
		if t != nil {
			go t.over(errPrivateEnded)
		}
		e.unsent.drop(id)
	default:
		pause(ctx, time.Second)
	}
	return true
}

// lookPrivates notes which threads came to rest, and ends the ones that give no sign for too long or
// whose steps cannot be told. It counts from one look to the next, so that a computer that slept
// does not end them.
func (a *App) lookPrivates(now time.Time) {
	e := &a.ends
	e.mu.Lock()
	past := min(max(now.Sub(e.looks), 0), privateGap)
	if e.looks.IsZero() {
		past = 0
	}
	e.looks = now
	all := make([]*PrivateThread, 0, len(e.known))
	for _, t := range e.known {
		all = append(all, t)
	}
	e.mu.Unlock()
	for _, t := range all {
		says := t.says.Load()
		live := !t.closed() && len(t.host.Live()) > 0 // not with the lock of e: heard can have that of the agent
		waits, sent := e.unsent.waits(t.id)
		e.mu.Lock()
		if signs := t.signs.Load() + says; !live || signs != t.sawSigns {
			t.silent, t.sawSigns = 0, signs
		} else {
			t.silent += past
		}
		if !waits || sent != t.sawSent {
			t.unsent, t.sawSent = 0, sent
		} else {
			t.unsent += past
		}
		silent, unsent := t.silent, t.unsent
		if !live && !waits && e.busy[t.id] == 0 && t.says.Load() == says {
			if e.book.Is(t.ID) == privateWorks {
				if again, _ := e.unsent.waits(t.id); !again {
					e.book.Put(t.ID, privateRests) // else a crash ends it, which leaves nothing either
				}
			}
			if t.closed() && e.known[t.id] == t {
				delete(e.known, t.id)
			}
		}
		e.mu.Unlock()
		if silent >= privateSilence {
			go t.over(errPrivateSilent)
		} else if unsent >= privateSilence {
			go t.over(errPrivateLine)
		}
	}
}

// ---- The end ----

// over ends a thread for good. First it is written down, with nothing but its ID; from then on it is
// cleared up, whatever happens. Who started it hears why, once.
func (t *PrivateThread) over(why error) {
	a := t.app
	a.privateOver(t.ID)
	t.told.Do(func() {
		if t.ends != nil {
			t.ends(why)
		}
	})
	t.Close()
	a.ends.rings()
}

// unticked says whether the yes to its model went. Then StartPrivate ends it, with that as the reason,
// also if the server says at the same time that it is over.
func (t *PrivateThread) unticked() bool {
	select {
	case <-t.way.Over:
		return true
	default:
		return false
	}
}

// privateOver writes down that a thread has to go. What still waited of it is not told any more. If
// the disk does not take the word, the app knows it all the same, and tries again.
func (a *App) privateOver(id store.PrivateID) {
	e := &a.ends
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.over(id) {
		e.book.Put(id, privateOver)
	}
	e.unsent.drop(id.String())
	delete(e.known, id.String())
}

// stopPrivates ends all private threads that are at work, for a person who does not want to wait.
func (a *App) stopPrivates(why error) {
	for _, t := range a.threads.list() {
		if a.ends.book.Is(t.ID) == privateWorks {
			go t.over(why)
		}
	}
	for _, id := range a.ends.book.Of(privateWorks) { // closed, with something that was not told yet
		if !a.threads.has(id.String()) {
			a.privateOver(id)
		}
	}
	a.ends.rings()
}

// privateAtWork says whether an update has to wait for a private thread.
func (a *App) privateAtWork() bool { return len(a.ends.book.Of(privateWorks)) > 0 }

// PrivatesToClear says of how many private threads something still has to go: Docker is off, for
// example, or the server is away.
func (a *App) PrivatesToClear() int { return len(a.ends.book.Of(privateOver)) }

// clearsPrivates clears up what is over, until ctx ends: at once what an earlier run of the app
// left, then each time that a thread ends or the server is there again, and else ever less often.
func (a *App) clearsPrivates(ctx context.Context) {
	e, wait := &a.ends, clearFirst
	for ctx.Err() == nil {
		left := a.clearPrivates(ctx)
		e.once.Do(func() { close(e.first) })
		var again <-chan time.Time
		if left {
			again = time.After(wait)
		}
		select {
		case <-e.ring:
			wait = clearFirst
		case <-again:
			wait = min(2*wait, clearMost)
		case <-ctx.Done():
		}
	}
}

// clearPrivates does all that can be done now, and says whether something is left. During an update
// it does not begin, and an update waits for what it is doing.
func (a *App) clearPrivates(ctx context.Context) (left bool) {
	e := &a.ends
	e.clearing.Lock()
	defer e.clearing.Unlock()
	a.askPrivates(ctx)
	e.mu.Lock()
	asks := e.asks && e.to != privateHome{}
	e.mu.Unlock()
	if len(e.book.Of(privateOver, privateLast)) == 0 && len(a.runs.privates()) == 0 {
		return asks
	}
	if !a.update.passes(a.opt.Dir, privateStep) {
		return true
	}
	defer a.update.leave(privateStep)
	for _, id := range e.book.Of(privateOver, privateLast) {
		if a.clearPrivate(ctx, id) != nil {
			left = true
		}
	}
	return a.stopModels(ctx) || left || asks || len(e.book.Of(privateLast)) > 0
}

// clearPrivate does the table of clearing up for one thread. Each step can be done twice, and only
// when all of them worked is the ID written down as gone. The caller has the lock.
func (a *App) clearPrivate(ctx context.Context, id store.PrivateID) error {
	e, s := &a.ends, id.String()
	if e.book.Is(id) == privateOver {
		if t := a.threads.get(s); t != nil {
			if t.unticked() { // it says so itself, and closes then
				select {
				case <-t.done:
				case <-time.After(10 * time.Second):
				}
			}
			t.Close()
		}
		// First the conversation, with its key: Docker can be off for days.
		done := wire.PrivateDone{}
		_, err := a.tellPrivate(ctx, a.privateServer(), "over", wire.PrivateOver{Thread: s}, &done)
		if err == nil && !done.Done {
			err = errPrivateRest
		}
		if e := a.clearHere(ctx, id); e != nil || err != nil {
			return errors.Join(err, e)
		}
		if err := e.book.Put(id, privateLast); err != nil {
			return err // without this the server may not forget it yet
		}
		e.mu.Lock()
		delete(e.here, s)
		e.mu.Unlock()
	}
	// All is gone. That the server keeps the ID a little longer is no reason to say otherwise.
	if e.book.Save() == nil {
		if _, err := a.tellPrivate(ctx, a.privateServer(), "over", wire.PrivateOver{Thread: s, Last: true}, nil); err == nil {
			e.book.Put(id, "")
		}
	}
	return nil
}

// clearHere removes the sandbox and both volumes, once nothing is under way in there.
func (a *App) clearHere(ctx context.Context, id store.PrivateID) error {
	e, s := &a.ends, id.String()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		e.mu.Lock()
		busy, gone := e.busy[s] > 0, e.here[s]
		e.mu.Unlock()
		if gone {
			return nil
		} else if !busy {
			break
		} else if ctx.Err() != nil {
			return errPrivateRest
		}
		pause(ctx, 20*time.Millisecond)
	}
	if err := a.opt.Sandbox.ForgetPrivate(ctx, s); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.here[s] = true
	return nil
}

// askPrivates asks the server which of the threads of this app are over: a person can have deleted
// one while the app was off.
func (a *App) askPrivates(ctx context.Context) {
	e := &a.ends
	e.mu.Lock()
	asks, to := e.asks, e.to
	e.mu.Unlock()
	if !asks || to == (privateHome{}) {
		return
	}
	q := wire.PrivateHere{Threads: []string{}}
	for _, id := range e.book.Of(privateRests, privateWorks) {
		q.Threads = append(q.Threads, id.String())
	}
	e.mu.Lock()
	e.asks = false // before the question: the server can say meanwhile that there is news
	e.mu.Unlock()
	got := wire.PrivateHere{}
	if len(q.Threads) > 0 {
		if _, err := a.tellPrivate(ctx, to, "here", q, &got); err != nil {
			a.looksPrivate()
			return
		}
	}
	for _, s := range got.Threads {
		id, ok := store.ReadPrivateID(s)
		if !ok || e.book.Is(id) == "" { // it is not of this app
			continue
		}
		if t := a.threads.get(s); t != nil && !t.unticked() {
			t.over(errPrivateEnded)
		}
		a.privateOver(id)
	}
}

// looksPrivate notes that the server has to be asked. It does not ring: that is for who calls it.
func (a *App) looksPrivate() {
	a.ends.mu.Lock()
	defer a.ends.mu.Unlock()
	a.ends.asks = true
}

// DropPrivate ends a private thread and removes its conversation at the server and all that
// PrivatePlaces names. Without an error all of that is gone, and the server of its model goes off
// right after, if that can. After an error Workmate goes on with it by itself, also after a new
// start, and PrivatesToClear counts it.
func (a *App) DropPrivate(ctx context.Context, id store.PrivateID) error {
	e := &a.ends
	t := a.threads.get(id.String())
	if t == nil && e.book.Is(id) == "" {
		return a.dropUnknown(ctx, id)
	}
	if t != nil {
		t.over(errPrivateHalt)
	}
	a.privateOver(id)
	defer e.rings() // for what is left
	e.clearing.Lock()
	defer e.clearing.Unlock()
	if e.book.Is(id) == "" { // somebody else did it meanwhile
		return nil
	}
	if !a.update.passes(a.opt.Dir, privateStep) {
		return errPrivateUpdate
	}
	defer a.update.leave(privateStep)
	return a.clearPrivate(ctx, id)
}

// dropUnknown is for an ID that is not in the book: it was cleared up before, or never began here.
// Nothing of that is written down, or it would stay there for good.
func (a *App) dropUnknown(ctx context.Context, id store.PrivateID) error {
	if err := a.opt.Sandbox.ForgetPrivate(ctx, id.String()); err != nil {
		return err
	}
	done, to := wire.PrivateDone{}, a.privateServer()
	code, err := a.tellPrivate(ctx, to, "over", wire.PrivateOver{Thread: id.String()}, &done)
	if code == http.StatusNotFound {
		return nil
	} else if err != nil {
		return err
	} else if !done.Done {
		return errPrivateRest
	}
	a.tellPrivate(ctx, to, "over", wire.PrivateOver{Thread: id.String(), Last: true}, nil)
	return nil
}

// ---- The server of a model ----

// stopModels stops each model server that Workmate started and a private thread used, if no thread
// or session uses it or is about to. So its memory goes too. It says whether it has to look again.
func (a *App) stopModels(ctx context.Context) (later bool) {
	if slices.ContainsFunc(a.ends.book.Of(privateRests), func(id store.PrivateID) bool { return !a.threads.has(id.String()) }) {
		return false // it can go on, and it does not say with which model. Its end comes back here
	}
	for _, account := range a.runs.privates() {
		if a.threads.uses(account) {
			continue // the end of that one comes back here
		}
		if !a.stopModel(ctx, account) {
			later = true
		}
	}
	return later
}

func (a *App) stopModel(ctx context.Context, account string) (sure bool) {
	x, err := a.accountOf(account)
	if err != nil || !a.runs.ours(account) {
		a.runs.private(account, false) // it stopped already, or the account is gone
		return true
	}
	used := wire.PrivateUsed{}
	if _, err := a.tellPrivate(ctx, a.privateServer(), "uses", wire.PrivateUses{Account: account}, &used); err != nil {
		return false // nobody knows, so it stays on
	}
	a.runs.busy.Lock()
	defer a.runs.busy.Unlock()
	a.runs.using.Lock() // from here on no message gets by answers
	if used.Used || a.opt.Agent.Uses(account) {
		a.runs.using.Unlock()
		a.runs.private(account, false) // it is of that session now
		return true
	} else if len(a.preparing()) > 0 || a.threads.uses(account) {
		a.runs.using.Unlock()
		return false
	}
	a.runs.set(account, wire.RunsOff, "")
	a.runs.using.Unlock()
	err = a.stopServer(x)
	if err != nil {
		a.lookAtServer(ctx, x) // it is still there
	}
	a.tellAccounts(ctx)
	return err == nil
}

// privatePath says whether a request is about private threads. The window passes on none of those:
// they are the word of the app itself.
func privatePath(p string) bool {
	p = path.Clean("/" + p)
	return p == "/api/app/private" || strings.HasPrefix(p, "/api/app/private/")
}

// beginAgain gives the error of a thread that cannot go on, or that is there already.
func beginAgain(word string, again bool) error {
	switch {
	case word == privateOver || word == privateLast:
		return errPrivateOver
	case again && word == "":
		return box.ErrNotWhole
	case !again && word != "":
		return box.ErrTaken
	}
	return nil
}
