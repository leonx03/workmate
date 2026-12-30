package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	laiddown "github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// What people and threads want of private threads: see "Who reads, who asks, who hears" in the plan.
// The server says what a person wants, the app does it here and tells how that goes. A thread that
// leads asks with a tool. All of it stands behind wire.PrivateDoor.

type privateOrders struct {
	knows atomic.Bool // the server on the line has its door open too
	wake  chan struct{}

	opens sync.Mutex // held while direct work goes on, from the count of the threads here until it is on. No start comes in meanwhile
	reads sync.Mutex // for one file at a time

	mu     sync.Mutex
	life   context.Context // until the app stops; nothing before it runs
	waits  []*privateWaits
	busy   map[string]int       // orders that are under way or wait, by thread
	closes string               // the thread that is closed now, because another one waits
	outOf  string               // the thread out of which something is taken now
	seen   map[string]bool      // the threads of which a person knows that they become Shielded
	picked []wire.PrivateChosen // the files that a person picked in the window here and that no thread has yet
	asked  map[string]int64     // the threads that the server asks after, with their last step there
}

// privateWaits is an order to start that waits for its turn, with its file as it was when it came in.
type privateWaits struct {
	wire.PrivateOrder
	files []box.Chosen
	err   error
	read  chan struct{} // closed once those two are there
}

var (
	errPrivateShut  = errors.New("this version cannot do that yet")
	errPrivateLost  = errors.New("Workmate stopped on this computer before it could begin")
	errPrivateCount = errors.New("the number of these threads changed since you looked; look again")
	errNotPicked    = errors.New("nobody chose this file in the Workmate window of this computer; choose it there")
	errPrivateOpen  = errors.New("agents may work directly on this computer since the yes, so this thread would only be shielded")
)

const mostPicked = 200 // files that wait for a yes; the oldest go first

const orderAgain = 2 * time.Second // until what the server did not take is told again

// orderPrivate takes an order of the server.
func (a *App) orderPrivate(o wire.PrivateOrder) {
	id, ok := store.ReadPrivateID(o.Thread)
	if !wire.PrivatesOpen(wire.PrivateReading) {
		return
	} else if o.Do == wire.PrivateOnly {
		a.onlySites(o.Sites)
		return
	} else if !ok {
		return
	}
	x := &a.orders
	switch o.Do {
	case wire.PrivateLook:
		go a.tellHow(id, o.Last)
	case wire.PrivateTake:
		if o.Out != nil {
			go a.orderOut(id, *o.Out)
		}
	case wire.PrivateOpen:
		a.asksSite(id, o)
	case wire.PrivateShut:
		a.shutSitesOf(o.Thread)
		if o.Site != nil {
			go a.tellShut(o.Thread, o.Site.ID, a.privateServer()) // also if it was shut already
		}
	case wire.PrivateStop:
		a.shutSitesOf(o.Thread)
		if t := a.threads.get(o.Thread); t != nil {
			go t.Stop()
		}
	case wire.PrivateSay:
		x.begins(o.Thread)
		go func() {
			defer x.ends(o.Thread)
			a.sayOrdered(x.lives(), id, o)
		}()
	case wire.PrivateStart:
		x.opens.Lock()
		defer x.opens.Unlock()
		x.mu.Lock()
		defer x.mu.Unlock()
		if x.busy[o.Thread] > 0 || a.isPrivate(o.Thread) { // it came twice
			return
		}
		w := &privateWaits{PrivateOrder: o, read: make(chan struct{})}
		x.count(o.Thread, 1)
		x.waits = append(x.waits, w)
		chosen := o.File == nil || x.takes(*o.File)
		opened := o.Word == wire.WordPrivate && a.Config().worksHere()
		go func() {
			defer close(w.read)
			x.reads.Lock()
			defer x.reads.Unlock()
			if opened {
				w.err = errPrivateOpen
			} else if !chosen {
				w.err = errNotPicked
			} else if o.File != nil {
				f, err := choseThen(*o.File)
				w.files, w.err = []box.Chosen{f}, err
			}
		}()
		select {
		case x.wake <- struct{}{}:
		default:
		}
	}
}

// pick keeps that a person picked a file here. Only the window gives one, so what a page, a phone or
// the server names by itself goes into no thread.
func (x *privateOrders) pick(f wire.PrivateChosen) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.picked = append(x.picked, f)
	x.picked = slices.Clone(x.picked[max(0, len(x.picked)-mostPicked):])
}

// takes says whether a person picked this one, and takes it out. It needs the lock.
func (x *privateOrders) takes(f wire.PrivateChosen) bool {
	i := slices.Index(x.picked, f)
	if i >= 0 {
		x.picked = slices.Delete(x.picked, i, i+1)
	}
	return i >= 0
}

// choseThen takes a file only if it is still as it was when the person chose it in the window. It looks
// after the fingerprint is taken, so that covers no later one either.
func choseThen(was wire.PrivateChosen) (box.Chosen, error) {
	f, err := ChoosePrivateFile(was.Path)
	if err != nil {
		return f, err
	}
	now, err := lookPrivateFile(was.Path)
	if err != nil {
		return box.Chosen{}, err
	} else if now != was || f.Size != was.Size {
		return box.Chosen{}, errAnotherFile
	}
	return f, nil
}

func lookPrivateFile(path string) (wire.PrivateChosen, error) {
	in, err := openChosen(path)
	if err != nil {
		return wire.PrivateChosen{}, err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return wire.PrivateChosen{}, errNoFile
	} else if st.Size() > box.MaxChosen {
		return wire.PrivateChosen{}, errLargeFile
	}
	return wire.PrivateChosen{Path: path, Size: st.Size(), At: st.ModTime().UnixNano()}, nil
}

func (x *privateOrders) lives() context.Context {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.life == nil {
		return context.Background()
	}
	return x.life
}

// count needs the lock.
func (x *privateOrders) count(thread string, n int) {
	if x.busy == nil {
		x.busy = map[string]int{}
	}
	if x.busy[thread] += n; x.busy[thread] == 0 {
		delete(x.busy, thread)
	}
}

func (x *privateOrders) begins(thread string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.count(thread, 1)
}

func (x *privateOrders) ends(thread string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.count(thread, -1)
}

// next gives the first one, once the fingerprint of each file that waits is taken.
func (x *privateOrders) next(ctx context.Context) (w *privateWaits) {
	x.mu.Lock()
	all := slices.Clone(x.waits)
	x.mu.Unlock()
	for _, w := range all {
		select {
		case <-w.read:
		case <-ctx.Done():
			return nil
		}
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(all) == 0 { // only who calls this takes one out
		return nil
	}
	x.waits = x.waits[1:]
	return all[0]
}

func (x *privateOrders) many() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return len(x.waits)
}

// startsPrivates starts new threads, one after the other, until ctx ends: with twenty files there are
// not twenty sandboxes at work with one model. The next one begins once this one rests.
func (a *App) startsPrivates(ctx context.Context) {
	x := &a.orders
	x.mu.Lock()
	x.life = ctx
	x.mu.Unlock()
	for ctx.Err() == nil {
		o := x.next(ctx)
		if o == nil {
			select {
			case <-x.wake:
			case <-ctx.Done():
			}
			continue
		}
		t := a.startOrdered(ctx, o)
		x.ends(o.Thread)
		if t == nil {
			continue
		}
		for ctx.Err() == nil && !t.closed() && !a.rested(t) {
			pause(ctx, 200*time.Millisecond)
		}
		if x.closing(t.id) {
			t.Close() // it opens again for the next message
			x.mu.Lock()
			x.closes = ""
			x.mu.Unlock()
		}
	}
}

// rested says whether a thread has nothing to do, also no message that is on its way. If another one
// waits to start, it closes from then on, and a message waits until that is done.
func (a *App) rested(t *PrivateThread) bool {
	x := &a.orders
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.busy[t.id] > 0 || x.outOf == t.id || a.ends.book.Is(t.ID) == privateWorks {
		return false
	}
	if len(x.waits) > 0 {
		x.closes = t.id
	}
	return true
}

func (x *privateOrders) closing(thread string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.closes == thread
}

// held says whether a message has to wait for something that goes on with its thread.
func (x *privateOrders) held(thread string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.closes == thread || x.outOf == thread
}

func (a *App) startOrdered(ctx context.Context, o *privateWaits) *PrivateThread {
	id, _ := store.ReadPrivateID(o.Thread)
	if !a.tellState(ctx, wire.PrivateState{Thread: o.Thread, Word: wire.PrivateBegins}) {
		return nil // a person deleted it while it waited, or it may not start any more
	}
	s := a.orderedAs(id, o.PrivateOrder)
	var t *PrivateThread
	err := o.err
	if s.Files = o.files; err == nil {
		t, err = a.StartPrivate(ctx, s)
	}
	if err != nil {
		a.tellState(ctx, wire.PrivateState{Thread: o.Thread, Word: wire.PrivateFailed, Why: whyShort(err)})
		a.DropPrivate(ctx, id)
		return nil
	}
	go a.tellState(ctx, wire.PrivateState{Thread: o.Thread, Word: wire.PrivateBegan})
	if err := t.Say(ctx, o.Text); err != nil {
		a.tellState(ctx, wire.PrivateState{Thread: o.Thread, Word: wire.PrivateSilent, Why: whyShort(err)})
	}
	return t
}

func (a *App) sayOrdered(ctx context.Context, id store.PrivateID, o wire.PrivateOrder) {
	for ctx.Err() == nil && a.orders.held(o.Thread) {
		pause(ctx, 20*time.Millisecond)
	}
	t, err := a.threads.get(o.Thread), error(nil)
	if t == nil {
		s := a.orderedAs(id, o)
		s.Again = true
		if aTalk.MatchString(o.Talk) {
			s.Talk = o.Talk
		}
		t, err = a.StartPrivate(ctx, s)
	}
	if err == nil {
		err = t.Say(ctx, o.Text)
	}
	if err != nil {
		a.tellState(ctx, wire.PrivateState{Thread: o.Thread, Word: wire.PrivateSilent, Why: whyShort(err)})
	}
}

// orderedAs is a thread with the tool to answer, if it was asked something, and no other.
func (a *App) orderedAs(id store.PrivateID, o wire.PrivateOrder) PrivateStart {
	to, s := a.privateServer(), PrivateStart{ID: id, Account: o.Account, Model: o.Model}
	s.Over = func(why error) {
		if errors.Is(why, errPrivateEnded) || errors.Is(why, errPrivateHalt) { // a person did that
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		a.tellPrivate(ctx, to, "state", wire.PrivateState{Thread: o.Thread, Word: wire.PrivateEnded, Why: whyShort(why)}, nil)
	}
	if form, err := laiddown.Read(o.Form); err == nil {
		s.Tools = []agent.Tool{answerTool(form)}
		s.Call = func(_ string, in json.RawMessage) agent.Reply {
			q, got := wire.PrivateAnswer{Thread: o.Thread}, wire.PrivateAnswered{}
			if json.Unmarshal(in, &q) != nil {
				return agent.Reply{Text: "unreadable input"}
			}
			q.Thread = o.Thread // whatever the input says
			if _, err := a.tellPrivate(context.Background(), to, "answer", q, &got); err != nil {
				return agent.Reply{Text: "Your answer could not be given now. Try it again in a minute."}
			}
			return agent.Reply{Text: got.Text, OK: got.OK}
		}
	}
	return s
}

func answerTool(form laiddown.Form) agent.Tool {
	names, choices := []string{}, []string{laiddown.CannotTell}
	for _, q := range form.Questions() {
		names = append(names, q.Name)
		for _, c := range q.Choices {
			if !slices.Contains(choices, c) {
				choices = append(choices, c)
			}
		}
	}
	return agent.Tool{Name: wire.AnswerTool, Always: true, Description: fmt.Sprintf("Gives your answer to the questions of your task, all of them in one call. For each question take exactly one of its own choices, or %q. Only the choices go out, so do not add anything. You can give it once.", laiddown.CannotTell),
		Input: input([]string{"answers"}, map[string]any{"answers": map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"question", "choice"}, "properties": map[string]any{
			"question": map[string]any{"type": "string", "enum": names}, "choice": map[string]any{"type": "string", "enum": choices}}}}})}
}

// tellState tells the server how a thread is, until it took that. Without ok it refused: it does not
// have the thread any more, or that may not go on.
func (a *App) tellState(ctx context.Context, x wire.PrivateState) (ok bool) {
	to := a.privateServer()
	for ctx.Err() == nil {
		code, err := a.tellPrivate(ctx, to, "state", x, nil)
		if err == nil {
			return true
		} else if code >= 400 && code < 500 {
			return false
		}
		pause(ctx, orderAgain)
		if now := a.privateServer(); to == (privateHome{}) {
			to = now
		} else if now != to && now != (privateHome{}) { // another server never hears of it
			return false
		}
	}
	return false
}

// tellHow answers what the server asks after a new connection, where last is the last step that it had
// then. One with an order under way says by itself how that goes, and one that is over does too. One
// that works or still has something to tell says that, and once more when it rests: a message that got
// lost before counts at the server as if it is at work on that.
func (a *App) tellHow(id store.PrivateID, last int64) {
	s, o := id.String(), &a.orders
	unread := a.privateBook()
	o.mu.Lock()
	ctx := o.life
	_, under := o.asked[s]
	if ctx == nil || unread != nil {
		o.mu.Unlock()
		return
	}
	if o.asked == nil {
		o.asked = map[string]int64{}
	}
	o.asked[s] = last
	o.mu.Unlock()
	if under {
		return
	}
	for began := false; ; pause(ctx, 200*time.Millisecond) {
		o.mu.Lock()
		if o.busy[s] > 0 || ctx.Err() != nil || a.ends.book.Is(id) != privateWorks {
			break // with the lock
		}
		o.mu.Unlock()
		if !began {
			began = a.tellState(ctx, wire.PrivateState{Thread: s, Word: wire.PrivateBegan})
		}
	}
	busy, last := o.busy[s] > 0, o.asked[s]
	delete(o.asked, s)
	o.mu.Unlock()
	if busy || ctx.Err() != nil {
		return
	}
	switch x := (wire.PrivateState{Thread: s}); a.ends.book.Is(id) {
	case privateRests:
		x.Word, x.Last = wire.PrivateRests, last
		a.tellState(ctx, x)
	case "":
		x.Word, x.Why = wire.PrivateFailed, errPrivateLost.Error()
		a.tellState(ctx, x)
	}
}

func whyShort(err error) string {
	why := strings.ToValidUTF8(err.Error(), "")
	if len(why) > 1000 {
		why = strings.ToValidUTF8(why[:1000], "") + "…"
	}
	return why
}

// ---- The thread that asks ----

var privateTool = agent.Tool{Name: "ask_private", Description: "Asks for a private task: something with files of the user that you may not see, such as sorting letters. It goes to a thread of its own, on a local model and in a closed sandbox without internet. The user chooses the files and the model, and says whether it starts. You lay down the questions and their choices beforehand, and at the end you get for each file only which of those choices it took. You never get a file, its name or what that thread said. do ask: with task and questions. do stop: you do not need it any more. You get a message when it is at work and when it ended, so end your turn instead of waiting.",
	Input: input([]string{"do"}, map[string]any{
		"do":   map[string]any{"type": "string", "enum": []string{"ask", "stop"}},
		"task": text("For ask: what the thread has to do with each file, at most 4,000 characters. Plain text, without tabs. It knows nothing of this conversation. The user reads it first."),
		"questions": map[string]any{"type": "array", "description": "For ask: 1 to 6 questions, each with 2 to 8 choices. Cannot tell is always one of them, so leave that out.", "items": map[string]any{"type": "object", "required": []string{"name", "choices"}, "properties": map[string]any{
			"name": text("Such as kind or paid, at most 40 characters."), "choices": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Each at most 40 characters, such as invoice."}}}},
	})}

const (
	privateAskedText = "The user is asked. You get a message when it is at work, and when it ended. End your turn instead of waiting."
	privateStopText  = "It stops, if it can still stop. You get a message with how it ended."
)

// asksPrivates says whether a thread that leads can ask for one here at all.
func (a *App) asksPrivates() bool {
	return wire.PrivatesOpen(wire.PrivateReading) && a.orders.knows.Load() && slices.ContainsFunc(a.Config().Privates, func(p PrivateModel) bool { return p.On })
}

func (a *App) privateTools(role string) []agent.Tool {
	if role == "" || !a.asksPrivates() {
		return nil
	}
	return []agent.Tool{privateTool}
}

func (a *App) threadPrivate(session string, in json.RawMessage) (string, bool) {
	if !a.asksPrivates() {
		return "unknown tool", false
	}
	var q struct {
		Do, Task  string
		Questions []laiddown.Question
	}
	if json.Unmarshal(in, &q) != nil {
		return "unreadable input", false
	}
	ask, said := wire.SupervisorAsk{Session: session, Do: wire.AskPrivate, Text: q.Task, Form: q.Questions}, privateAskedText
	switch q.Do {
	case "ask":
	case "stop":
		ask, said = wire.SupervisorAsk{Session: session, Do: wire.StopPrivate}, privateStopText
	default:
		return "do can only be ask or stop", false
	}
	if _, err := a.askAsSupervisor(ask); err != nil {
		if err.Error() == "there is no such session under this one" { // so an older one says it
			return "The server is older than Workmate on this computer and cannot do this yet, so nothing was asked.", false
		}
		return err.Error(), false
	}
	return said, true
}

// ---- The window ----

// privatesHere counts the threads of this computer that are not over, also those that still have to
// begin, and what is left of a model that chose a key.
func (a *App) privatesHere() (ids []string) {
	ids = a.helpLeft()
	for _, id := range a.ends.book.Of(privateRests, privateWorks) {
		ids = append(ids, id.String())
	}
	x := &a.orders
	x.mu.Lock()
	defer x.mu.Unlock()
	for id := range x.busy {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// mayOpen is before something lets agents work directly on this computer. With private threads here a
// person first has to know that those become Shielded by it, or delete them. The setting itself can come
// from a proposal of an agent or from an older window, so this does not depend on which way it goes.
// Without an error no start comes in until changed is called, once the setting is as it will be.
func (a *App) mayOpen(old, now Config) (changed func(), err error) {
	if !wire.PrivatesOpen(wire.PrivateAny) || old.worksHere() || !now.worksHere() {
		return func() {}, nil
	}
	x := &a.orders
	x.opens.Lock()
	defer func() {
		if err != nil {
			x.opens.Unlock()
		}
	}()
	if a.helpsPrivately() { // nobody can confirm that one: it is over within minutes
		return nil, errHelpBusy
	}
	ids, left := a.privatesHere(), len(a.helpLeft())
	x.mu.Lock()
	defer x.mu.Unlock()
	if slices.ContainsFunc(ids, func(id string) bool { return !x.seen[id] }) {
		if len(ids) == left {
			return nil, fmt.Errorf("private threads on this computer in which a local model chose a key, and that are not cleared up yet: %d. Once agents may work directly here, what is left of those is only shielded: such an agent could read it. Start Docker and wait until it is gone, or confirm that in the Workmate window on this computer", left)
		} else if !wire.PrivatesOpen(wire.PrivateReading) { // the window shows none of the others
			return nil, errHelpBusy
		}
		return nil, fmt.Errorf("private threads on this computer: %d. Once agents may work directly here, those are only shielded: such an agent could read what is in them. Delete them first, or confirm that in the Workmate window on this computer", len(ids))
	}
	x.seen = nil // that was for this time
	return sync.OnceFunc(x.opens.Unlock), nil
}

// saw is a person who confirms that this many threads become Shielded.
func (a *App) saw(number int) error {
	ids := a.privatesHere()
	if number != len(ids) {
		return errPrivateCount
	}
	x := &a.orders
	x.mu.Lock()
	defer x.mu.Unlock()
	x.seen = map[string]bool{}
	for _, id := range ids {
		x.seen[id] = true
	}
	return nil
}

// orderRoutes are the requests of the window here about the threads on this computer. The app passes
// them on with its own name, because the server refuses the browser of a computer with agents.
func (a *App) orderRoutes(mux *http.ServeMux, d Desktop, fail func(http.ResponseWriter, error)) {
	open := func(w http.ResponseWriter, kinds int) bool {
		if !wire.PrivatesOpen(kinds) {
			http.Error(w, errPrivateShut.Error(), http.StatusForbidden)
			return false
		} else if a.guarded() { // a session sees the screen now
			http.Error(w, a.guardedText("look at it on another device"), http.StatusForbidden)
			return false
		}
		return true
	}
	mux.HandleFunc("GET /app/privates", func(w http.ResponseWriter, r *http.Request) {
		if open(w, wire.PrivateReading) {
			q := struct {
				Thread string          `json:"thread,omitempty"`
				After  json.RawMessage `json:"after,omitempty"`
				Before json.RawMessage `json:"before,omitempty"`
				Show   json.RawMessage `json:"show,omitempty"`
			}{Thread: r.URL.Query().Get("thread")}
			for name, to := range map[string]*json.RawMessage{"after": &q.After, "before": &q.Before, "show": &q.Show} {
				if s := r.URL.Query().Get(name); s != "" && json.Valid([]byte(s)) {
					*to = json.RawMessage(s)
				}
			}
			b, _ := json.Marshal(q)
			a.passPrivate(w, r, "look", b, silence)
		}
	})
	mux.HandleFunc("POST /app/privates", func(w http.ResponseWriter, r *http.Request) {
		if !open(w, wire.PrivateReading) {
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		wait, q := silence, struct{ Out json.RawMessage }{}
		if json.Unmarshal(b, &q) == nil && q.Out != nil { // the answer is that of this app itself, and it can have much to read
			wait = outTime + silence
		}
		a.passPrivate(w, r, "word", b, wait)
	})
	// The person picks a file in the window of the system. Its size and time go along with the yes.
	mux.HandleFunc("POST /app/privates/file", func(w http.ResponseWriter, r *http.Request) {
		if !open(w, wire.PrivateReading) {
			return
		}
		path, err := d.PickFile("Choose a file for the private thread")
		if err != nil || path == "" {
			fail(w, err)
			return
		}
		f, err := lookPrivateFile(path)
		if err != nil {
			fail(w, err)
			return
		}
		a.orders.pick(f)
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(f)
	})
	mux.HandleFunc("POST /app/privates/place", func(w http.ResponseWriter, r *http.Request) {
		if open(w, wire.PrivateReading) {
			if err := a.placeRoute(d, w, r); err != nil || w.Header().Get("Content-Type") == "" {
				fail(w, err)
			}
		}
	})
	mux.HandleFunc("POST /app/privates/clear", func(w http.ResponseWriter, r *http.Request) {
		if open(w, wire.PrivateReading) {
			fail(w, a.clearLeft(r.Context()))
		}
	})
	// With only the door for keys open, this is there for what is left of a model that chose one.
	left := func() int {
		if len(a.helpLeft()) > 0 {
			return wire.PrivateAny
		}
		return wire.PrivateReading
	}
	mux.HandleFunc("GET /app/privates/shielded", func(w http.ResponseWriter, r *http.Request) {
		if open(w, left()) {
			json.NewEncoder(w).Encode(map[string]any{"threads": len(a.privatesHere()), "closed": !a.Config().worksHere()})
		}
	})
	mux.HandleFunc("POST /app/privates/shielded", func(w http.ResponseWriter, r *http.Request) {
		if !open(w, left()) {
			return
		}
		var q struct{ Threads *int }
		if json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q) != nil || q.Threads == nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		fail(w, a.saw(*q.Threads))
	})
	mux.HandleFunc("/api/privates", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the window asks its own computer: /app/privates", http.StatusForbidden)
	})
}

func (a *App) passPrivate(w http.ResponseWriter, from *http.Request, what string, body []byte, wait time.Duration) {
	ctx, cancel := context.WithTimeout(from.Context(), wait)
	defer cancel()
	away := func() { http.Error(w, errPrivateServer.Error(), http.StatusBadGateway) }
	r, err := a.request(ctx, http.MethodPost, "/api/app/private/"+what, bytes.NewReader(body))
	if err != nil {
		away()
		return
	}
	resp, err := a.client().Do(r)
	if err != nil {
		away()
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}
