package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/sift"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// Who starts a private thread, who reads it, and what the thread that asked for it hears: see "Who
// reads, who asks, who hears" in the plan. All of it stands behind wire.PrivateDoor.
//
//   - A person starts, reads, stops and deletes one, on a device that may approve, or in the window of
//     the computer that the thread is on. Nobody can while a session uses the desktop there.
//   - A thread that leads can ask for one. It hears how that is, and at the end the choices that it laid
//     down. Everything else, also why something went wrong, is only for a person.
//
// What a thread asked is in a file of its own. Once a person said yes, the task and the questions are
// only in the locked store, with what came of them.

const (
	privateAsksFile  = "asks.json"
	mostPrivateAsks  = 50        // open ones together; each thread has one at most
	mostPrivateText  = 100 << 10 // bytes of one message
	mostPrivatePage  = 200       // steps
	mostPrivateEnds  = 50
	mostPrivateTries = 3
)

// askAgain is how long it takes until a thread that could not hear something gets it again. After
// mostPrivateFails of those in a row nobody waits any more for the answer of a private one.
var (
	askAgain         = time.Minute
	mostPrivateFails = 60
)

// privateStays is how long a thread stays after its last step, unless a person keeps it. The server
// looks at least each privateLookAgain, because a timer stands still while a computer sleeps.
var (
	privateStays     = 24 * time.Hour
	privateLookAgain = 10 * time.Minute
)

type privateAsk struct {
	ID       string          `json:"id"`
	Session  string          `json:"session"` // that asked
	Computer string          `json:"computer"`
	At       int64           `json:"at"`
	Task     string          `json:"task,omitempty"` // only until a person said something
	Form     []laid.Question `json:"form,omitempty"`

	Parts  int   `json:"parts,omitempty"`  // how many threads it became; 0 is that it waits for a person
	Files  bool  `json:"files,omitempty"`  // each of them has a file
	Failed []int `json:"failed,omitempty"` // those that did not start
	Gone   []int `json:"gone,omitempty"`   // those that began and went before their answer was told
	Began  bool  `json:"began,omitempty"`  // the one that asked heard that it is at work
	No     bool  `json:"no,omitempty"`     // it does not start any more
}

// privateEnd is why one did not start or ended by itself, for a person. It is in memory alone, and of
// the thread it has only the name of its file.
type privateEnd struct {
	Computer string `json:"computer"`
	Session  string `json:"session,omitempty"` // that asked for it
	Part     int    `json:"part,omitempty"`
	File     string `json:"file,omitempty"`
	At       int64  `json:"at"`
	Why      string `json:"why"`

	thread string
}

type privateAsks struct {
	path string
	loop sync.Once
	wake chan struct{}

	mu    sync.Mutex // held for one word about an ask or a thread, from the first look until all of it is stored
	known bool       // the file was read
	all   []privateAsk
	did   []privateDid
	ends  []privateEnd
	owes  map[store.PrivateID]*privateOwes
}

// privateOwes is a private thread that Workmate asked for its answer, or has to ask again.
type privateOwes struct {
	at   time.Time // when; nothing if it was asked
	said bool      // it is in the conversation
	n    int       // how often in a row that did not lead to a whole turn
}

// privateDid is a word that a page can send again, because its answer got lost.
type privateDid struct {
	once    string
	threads []string
}

var (
	errPrivateShut   = errors.New("this version cannot do that yet")
	errPrivatePerson = errors.New("a computer that runs agents cannot see or do this; use a phone, or the Workmate window of the computer that it is on")
	errPrivateSeen   = errors.New("a session uses the screen of this computer now, so this is not shown and nothing is done; use another device, or stop it first")
	errPrivateWord   = errors.New("unreadable request")
	errPrivateOther  = errors.New("this is not what was asked, or it was answered already; look at it again")
	errPrivateFiles  = fmt.Errorf("at most %d files can go with one task", wire.MostPrivateFiles)
	errPrivateWindow = errors.New("only the Workmate window on that computer can choose files")
	errPrivateSoon   = errors.New("this thread did not begin yet")
	errPrivateOpen   = errors.New("agents may work directly there by now, so this thread would only be shielded; look at it again")
	errPrivateClosed = errors.New("this thread would not only be shielded by now; look at it again")
	errPrivateValue  = errors.New("a choice has something in it that looks like a key, a token, or the number of a card or a bank account")
)

func privatesShut(w http.ResponseWriter) bool {
	if wire.PrivatesOpen(wire.PrivateReading) {
		return false
	}
	http.Error(w, errPrivateShut.Error(), http.StatusForbidden)
	return true
}

// ---- The list on disk ----

// ready reads it the first time. The caller has the lock, as for all here.
func (p *privateAsks) ready() error {
	if p.known {
		return nil
	}
	b, err := os.ReadFile(p.path)
	if err == nil {
		err = json.Unmarshal(b, &p.all)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		p.all = nil
		return errPrivateWait
	}
	p.known = true
	return nil
}

// keep writes down how it is after f, or leaves all as it was.
func (p *privateAsks) keep(f func(all []privateAsk) []privateAsk) error {
	was := p.all
	if err := p.told(f); err != nil {
		p.all = was
		return err
	}
	return nil
}

// told is keep for what happened already, so it counts also if the disk does not take it.
func (p *privateAsks) told(f func(all []privateAsk) []privateAsk) error {
	all := slices.Clone(p.all)
	for i := range all {
		all[i].Failed, all[i].Gone = slices.Clone(all[i].Failed), slices.Clone(all[i].Gone)
	}
	p.all = f(all)
	b, err := json.Marshal(p.all)
	if err != nil {
		return err
	}
	return store.WriteFile(p.path, b)
}

func (p *privateAsks) at(id string) int {
	return slices.IndexFunc(p.all, func(x privateAsk) bool { return x.ID == id })
}

func (p *privateAsks) ended(x privateEnd) {
	x.At = time.Now().UnixMilli()
	if i := slices.IndexFunc(p.ends, func(y privateEnd) bool { return y.thread == x.thread }); i >= 0 {
		if x.Why != "" {
			p.ends[i].Why = x.Why
		}
		return
	}
	p.ends = append(p.ends, x)
	p.ends = p.ends[max(0, len(p.ends)-mostPrivateEnds):]
}

func (p *privateAsks) twice(once string) ([]string, bool) {
	i := slices.IndexFunc(p.did, func(x privateDid) bool { return x.once == once })
	if i < 0 {
		return nil, false
	}
	return p.did[i].threads, true
}

func (p *privateAsks) does(once string, threads []string) {
	p.did = append(p.did, privateDid{once, threads})
	p.did = p.did[max(0, len(p.did)-200):]
}

// ---- Private or Shielded ----

// privateWord says which of the two a thread on that computer is now. It is worked out each time and
// kept nowhere. It is only Private if no agent can work directly on that computer, and also not where
// the server is. A server knows that second one only if it is in the app of that same computer.
func (s *Server) privateWord(computer string) string {
	if l := s.linkOf(computer); l == nil || !l.hello.Closed || !s.isHere(computer) {
		return wire.WordShielded
	}
	return wire.WordPrivate
}

// isHere says whether this server is in the app of that computer.
func (s *Server) isHere(computer string) bool {
	return s.opt.Own != "" && s.devices.is(computer, s.opt.Own)
}

// ---- What a thread asks ----

// unseen says whether a person who reads a text would not see a character of it as it is: one that is
// not there, or that puts what comes after it in another order.
func unseen(r rune) bool {
	return r != '\n' && !unicode.IsPrint(r) || unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point)
}

// asksPrivate takes what a thread that leads wants. Its errors are for that thread, so they only say
// what is wrong with its own words.
func (s *Server) asksPrivate(me wire.Session, q wire.SupervisorAsk) error {
	p := &s.asks
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ready() != nil {
		return errors.New(laid.DidNotStart.String())
	}
	mine := slices.IndexFunc(p.all, func(x privateAsk) bool { return x.Session == me.ID })
	if q.Do == wire.StopPrivate {
		if mine >= 0 {
			s.stopAsk(p.all[mine])
		}
		return nil
	}
	form, err := laid.Read(q.Form)
	task := strings.TrimSpace(q.Text)
	hidden := strings.IndexFunc(task, unseen)
	switch {
	case err != nil:
		return fmt.Errorf("nothing was asked, because of the questions: %w", err)
	case hidden >= 0:
		r, _ := utf8.DecodeRuneInString(task[hidden:])
		return fmt.Errorf("nothing was asked: the task has a character that a person does not see as it is (U+%04X). Use only characters that can be printed, and new lines", r)
	case task == "":
		return errors.New("nothing was asked, because there is no task")
	case utf8.RuneCountInString(task) > wire.MostPrivateTask:
		return fmt.Errorf("nothing was asked: a task can have at most %d characters", wire.MostPrivateTask)
	case mine >= 0:
		return errors.New("you asked for one already, and that did not end yet")
	case len(p.all) >= mostPrivateAsks:
		return errors.New(laid.DidNotStart.String())
	}
	if p.keep(func(all []privateAsk) []privateAsk {
		return append(all, privateAsk{ID: store.NewID(), Session: me.ID, Computer: me.Computer, At: time.Now().UnixMilli(), Task: task, Form: form.Questions()})
	}) != nil {
		return errors.New(laid.DidNotStart.String())
	}
	s.privateNews(me.Computer)
	s.noticePrivate(noticeThreadNeeds)
	return nil
}

// stopAsk ends what a thread asked for. What a person can read of it stays.
func (s *Server) stopAsk(x privateAsk) {
	defer s.privateNews(x.Computer)
	if x.Parts == 0 {
		s.asks.told(func(all []privateAsk) []privateAsk { return noTo(all, x.ID) })
		return
	}
	threads, _ := s.askThreads(x.ID)
	for _, t := range threads {
		if t.Waits {
			s.endPrivate(t.ID)
		} else if !t.Ask.Over() {
			s.haltPrivate(t)
		}
	}
}

// noTo is after a person or the thread itself said no: nothing of what it asked is kept.
func noTo(all []privateAsk, id string) []privateAsk {
	for i := range all {
		if all[i].ID == id {
			all[i].No, all[i].Task, all[i].Form = true, "", nil
		}
	}
	return all
}

// haltPrivate stops the answer that a thread works on. The one that asked gets no answer then.
func (s *Server) haltPrivate(t store.PrivateThread) error {
	s.shutSite(t)
	st, err := s.privates.open(false)
	if err != nil {
		return err
	}
	if !t.Ask.Over() {
		if err := st.Change(t.ID, func(a *store.PrivateAbout) { a.Ask.Done = true }); err != nil {
			return err
		}
	}
	return s.orders(t, wire.PrivateOrder{Do: wire.PrivateStop})
}

// orders sends the app of a thread what a person wants of it.
func (s *Server) orders(t store.PrivateThread, o wire.PrivateOrder) error {
	l := s.linkOf(t.Computer)
	if l == nil || !l.hello.Orders {
		return errPrivateApp
	}
	o.Thread = t.ID.String()
	l.send(wire.Command{Type: wire.DoPrivate, Order: &o})
	return nil
}

// asker says whether the thread that asked can still hear something of it.
func (s *Server) asker(x privateAsk) bool {
	me, err := s.store.Session(x.Session)
	return err == nil && me.Computer == x.Computer && me.Role != "" && me.Next == "" && !me.Archived && me.Halter != wire.Coordinator && s.devices.has(x.Computer)
}

// askThreads gives the threads that an ask became, by their number. Without sure one of them can be
// there and cannot be opened now.
func (s *Server) askThreads(id string) (threads map[int]store.PrivateThread, sure bool) {
	threads = map[int]store.PrivateThread{}
	st, err := s.privates.open(false)
	if err != nil || st == nil {
		return threads, err == nil
	}
	list, refused := st.List()
	for _, x := range list {
		if word, _ := s.privates.ended(x.ID); word == "" && x.Ask != nil && x.Ask.ID == id {
			threads[x.Ask.Part] = x
		}
	}
	return threads, !slices.ContainsFunc(refused, func(x store.PrivateRefused) bool {
		word, _ := s.privates.ended(x.ID)
		return word == ""
	})
}

const (
	noAnswer = "finished without an answer"
	finished = "finished"
)

// askNews is what the thread that asked has to hear now: a fixed line, or the texts that were laid
// down. It names no file and gives no reason. over is that nothing comes after it.
func (s *Server) askNews(x privateAsk) (text string, over, sure bool) {
	if x.No {
		return laid.DidNotStart.String(), true, true
	} else if x.Parts == 0 {
		return "", false, true
	}
	threads, sure := s.askThreads(x.ID)
	lines, open, began := []string{finished}, false, false
	for i := 1; i <= x.Parts; i++ {
		t, there := threads[i]
		line := noAnswer
		switch {
		case slices.Contains(x.Failed, i):
			line = laid.DidNotStart.String()
		case slices.Contains(x.Gone, i):
		case !there && !sure:
			return "", false, false
		case !there:
		case len(t.Ask.Answer) > 0:
			said := []string{}
			for _, a := range t.Ask.Answer {
				said = append(said, a.Question+": "+a.Choice)
			}
			line = strings.Join(said, "; ") // no choice can have one of these in it
		case !t.Ask.Done:
			open = true
		}
		began = began || there && !t.Waits
		if x.Files {
			line = "file " + strconv.Itoa(i) + ": " + line
		}
		lines = append(lines, line)
	}
	switch {
	case !open && len(x.Failed) == x.Parts:
		return laid.DidNotStart.String(), true, sure
	case !open:
		return strings.Join(lines, "\n"), true, sure
	case began && !x.Began:
		return laid.AtWork.String(), false, sure
	}
	return "", false, sure
}

// privateNews is after each change: the threads that asked hear what is for them, and the pages that
// may see it look again. Those get no word of what it is.
func (s *Server) privateNews(computer string) {
	if !wire.PrivatesOpen(wire.PrivateReading) {
		return
	}
	s.mu.Lock()
	for w := range s.watchers {
		if w.approves || w.id == computer {
			select {
			case w.out <- []byte("event: privates\ndata: 0\n\n"):
			default:
				w.close()
			}
		}
	}
	s.mu.Unlock()
	s.asks.loop.Do(func() { s.beside(s.tellsAsks) })
	select {
	case s.asks.wake <- struct{}{}:
	default:
	}
}

func (s *Server) tellsAsks() {
	for {
		var again <-chan time.Time
		if s.tellAsks() {
			again = time.After(askAgain)
		}
		goes := time.After(s.clearOld())
		select {
		case <-s.asks.wake:
		case <-again:
		case <-goes:
		case <-s.closing.life.Done():
			return
		}
	}
}

// goesAt is when a thread clears itself up, or nothing if it does not. One that did not begin yet has
// no end, and one for a key change ends in another way. Each step and each word of a person counts.
// It does not look whether the thread is at work, which can be that old if its computer is away, or
// whether its answer still has to be told: see goes.
func goesAt(x store.PrivateThread) int64 {
	if x.Waits || x.Keep || x.Key != "" {
		return 0
	}
	return x.Updated + privateStays.Milliseconds()
}

// goes is that for one of which this is known. The caller has the lock of the asks.
func (s *Server) goes(x store.PrivateThread, busy bool) int64 {
	if busy || s.holds(x) {
		return 0
	}
	return goesAt(x)
}

// holds says whether a thread has an answer that who asked did not hear yet, such as while another file
// of the same task goes on. Only the thread has that answer, so it stays until then.
func (s *Server) holds(x store.PrivateThread) bool {
	return x.Ask != nil && len(x.Ask.Answer) > 0 && (s.asks.ready() != nil || s.asks.at(x.Ask.ID) >= 0)
}

// atWork says whether a turn of a thread goes on, as far as the server heard. If it cannot read that,
// it counts as at work.
func atWork(st *store.Private, x store.PrivateThread) bool {
	if x.Waits {
		return false
	} else if !x.Ask.Over() && x.Ask.Asked { // also if a first message is sent again, which is no step
		return true
	}
	ev, err := lastOfTurn(st, x)
	return err != nil || ev.Kind != "" && ev.Kind != wire.Done && ev.Kind != wire.Stopped
}

// lastOfTurn gives the last step of a turn, or its end. After that the app can still send what was
// measured and the like.
func lastOfTurn(st *store.Private, x store.PrivateThread) (wire.Event, error) {
	evs, err := st.Events(x.ID, 0, 0, 20)
	for _, ev := range slices.Backward(evs) {
		if slices.Contains([]string{wire.Done, wire.Stopped, wire.User, wire.Text, wire.Tool, wire.Result}, ev.Kind) {
			return ev.Event, err
		}
	}
	return wire.Event{}, err
}

// dayLeft says how long a thread of the list still stays, and whether it goes at all. Steps come in
// without the lock of the asks, so the turn can have ended after the list was made. Then the time in x
// is that of a step before the end, and the day would be over at once. So once the turn is over, the
// time is read again. The caller has the lock of the asks.
func (s *Server) dayLeft(st *store.Private, x store.PrivateThread) (left time.Duration, goes bool) {
	at := goesAt(x)
	if at != 0 && time.Until(time.UnixMilli(at)) <= 0 {
		if s.goes(x, atWork(st, x)) == 0 {
			return 0, false
		}
		now, err := st.Thread(x.ID)
		if err != nil {
			return 0, false
		}
		at = goesAt(now)
	}
	return time.Until(time.UnixMilli(at)), at != 0
}

// clearOld ends the threads whose day is over, also those that gave no answer, and says when to look
// again. One at work stays, however long its computer is away: once that is back the server hears
// whether the turn goes on or is over, and the day begins at that end. The time of the last step is in
// the locked store, so this holds after a new start too.
func (s *Server) clearOld() time.Duration {
	next := privateLookAgain
	st, err := s.privates.open(false)
	if err != nil || st == nil {
		return next
	}
	s.asks.mu.Lock() // so that no word of a person comes in between, such as that it has to stay
	defer s.asks.mu.Unlock()
	for len(s.asks.ends) > 0 && time.Since(time.UnixMilli(s.asks.ends[0].At)) >= privateStays { // the oldest is the first
		s.asks.ends[0] = privateEnd{} // it has the name of a file
		s.asks.ends = s.asks.ends[1:]
	}
	list, _ := st.List()
	for _, x := range list {
		if word, _ := s.privates.ended(x.ID); word != "" {
			continue
		}
		if left, goes := s.dayLeft(st, x); !goes {
			continue // what ends that wakes this
		} else if left > 0 {
			next = min(next, left)
		} else if s.endPrivate(x.ID) != nil {
			next = min(next, askAgain)
		}
	}
	return max(next, time.Millisecond)
}

// tellAsks tells what can be told now, and says whether it has to try again.
func (s *Server) tellAsks() (left bool) {
	p := &s.asks
	p.mu.Lock()
	if p.ready() != nil {
		p.mu.Unlock()
		return true
	}
	left = s.remindsAgain()
	all := slices.Clone(p.all)
	p.mu.Unlock()
	for _, x := range all {
		text, over, sure := "", !s.asker(x), true
		if !over {
			p.mu.Lock() // so that no part goes while it looks
			if i := p.at(x.ID); i >= 0 {
				text, over, sure = s.askNews(p.all[i])
			}
			p.mu.Unlock()
			if text == "" {
				left = left || !sure
				continue
			} else if !s.tellAsker(x, text) {
				left = true
				continue
			}
		}
		p.mu.Lock()
		p.told(func(all []privateAsk) []privateAsk {
			if over {
				return slices.DeleteFunc(all, func(y privateAsk) bool { return y.ID == x.ID })
			}
			for i := range all {
				all[i].Began = all[i].Began || all[i].ID == x.ID
			}
			return all
		})
		p.mu.Unlock()
	}
	return left
}

func (s *Server) tellAsker(x privateAsk, text string) bool {
	s.reports.Lock()
	defer s.reports.Unlock()
	defer s.pushHeard()
	me, err := s.store.Session(x.Session)
	l := s.linkOf(x.Computer)
	if err != nil || l == nil || me.Next != "" || me.Alone >= maxAlone || me.Awaits || me.Halter != "" { // the last one until a person wrote something there
		return false
	}
	evs, err := s.write(me.ID, l, func(wire.Session) wire.Event { return wire.Event{Text: "The private task that you asked for: " + text} })
	if err != nil || evs == nil {
		return false
	}
	s.pushEvents(me.ID, evs)
	s.deliver(me.ID, evs)
	return true
}

// ---- What a person says and sees ----

// privateSays is one word of a person. A place for another model, for an account of a service or for
// giving it to others is not there.
type privateSays struct {
	Do     string `json:"do"`             // start, refuse, say, stop, keep, delete, take, open or shut
	Once   string `json:"once,omitempty"` // of its own for each start and message, so that one that is sent again counts once
	Ask    string `json:"ask,omitempty"`
	Thread string `json:"thread,omitempty"`
	Text   string `json:"text,omitempty"`

	// For a start. With Ask the computer, the task and the questions are those that the person saw.
	Computer string               `json:"computer,omitempty"`
	Account  string               `json:"account,omitempty"`
	Model    string               `json:"model,omitempty"`
	Task     string               `json:"task,omitempty"`
	Form     []laid.Question      `json:"form,omitempty"`
	Files    []wire.PrivateChosen `json:"files,omitempty"` // each of them gets a thread of its own
	Word     string               `json:"word,omitempty"`  // Private or Shielded, as the person saw it

	Keep bool `json:"keep,omitempty"` // for keep: whether it stays

	Out  *wire.PrivateOut  `json:"out,omitempty"`  // for take
	Site *wire.PrivateSite `json:"site,omitempty"` // for open
}

// privateLooks asks for the list, or with a Thread for that one and its steps.
type privateLooks struct {
	Thread string `json:"thread,omitempty"`
	After  int64  `json:"after,omitempty"`
	Before int64  `json:"before,omitempty"`
	Show   int64  `json:"show,omitempty"` // the number of one step that a person wants to see all the same
}

// mayPrivates lets a person through on a device that may approve, unless a session has its screen.
func (s *Server) mayPrivates(w http.ResponseWriter, c caller) bool {
	switch {
	case privatesShut(w):
		return false
	case !c.mayApprove:
		http.Error(w, errPrivatePerson.Error(), http.StatusForbidden)
		return false
	}
	return s.unwatched(w, c)
}

func (s *Server) unwatched(w http.ResponseWriter, c caller) bool {
	if s.desks.usedOn(c.id) {
		http.Error(w, errPrivateSeen.Error(), http.StatusForbidden)
		return false
	}
	return true
}

func (s *Server) seePrivates(w http.ResponseWriter, r *http.Request, c caller) {
	if !s.mayPrivates(w, c) {
		return
	}
	q := privateLooks{Thread: r.URL.Query().Get("thread")}
	q.After, _ = strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	q.Before, _ = strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	q.Show, _ = strconv.ParseInt(r.URL.Query().Get("show"), 10, 64)
	s.showPrivates(w, q, "")
}

func (s *Server) sayPrivates(w http.ResponseWriter, r *http.Request, c caller) {
	var q privateSays
	if s.mayPrivates(w, c) && strictly(w, r, 1<<20, &q) {
		s.doesPrivates(w, r, q, c, "")
	}
}

// These two are for the window of the computer that a thread is on, which goes by its app. It gets
// what is on that computer and nothing else.
func (s *Server) seePrivatesHere(w http.ResponseWriter, r *http.Request, c caller) {
	var q privateLooks
	if !privatesShut(w) && s.unwatched(w, c) && readPrivate(w, r, c, 4<<10, &q) {
		s.showPrivates(w, q, c.id)
	}
}

func (s *Server) sayPrivatesHere(w http.ResponseWriter, r *http.Request, c caller) {
	var q privateSays
	if !privatesShut(w) && s.unwatched(w, c) && readPrivate(w, r, c, 1<<20, &q) {
		s.doesPrivates(w, r, q, c, c.id)
	}
}

// doesPrivates keeps apart what an app has to look up first: nothing else waits for that.
func (s *Server) doesPrivates(w http.ResponseWriter, r *http.Request, q privateSays, c caller, only string) {
	switch q.Do {
	case "take":
		s.takeOut(w, r, q, c, only)
	case "open":
		s.openSite(w, r, q, c, only)
	default:
		s.doPrivates(w, q, c.name, only)
	}
}

// privateFor looks up a thread for a person: any one, or only those of one computer.
func (s *Server) privateFor(raw, only string) (*store.Private, store.PrivateThread, error) {
	id, ok := store.ReadPrivateID(raw)
	st, err := s.privates.open(false)
	switch {
	case err != nil:
		return nil, store.PrivateThread{}, errPrivateWait
	case !ok || st == nil:
		return nil, store.PrivateThread{}, errNoPrivate
	}
	if word, computer := s.privates.ended(id); word != "" && (only == "" || computer == only) {
		return nil, store.PrivateThread{}, errPrivateGone
	}
	x, err := st.Thread(id)
	if errors.Is(err, store.ErrUnknown) || err == nil && (only != "" && x.Computer != only || x.Key != "") { // that of a key change is not for reading
		return nil, store.PrivateThread{}, errNoPrivate
	} else if err != nil {
		return nil, store.PrivateThread{ID: id}, errPrivateHeld
	}
	return st, x, nil
}

type shownAsk struct {
	ID       string          `json:"id"`
	Session  string          `json:"session"`
	Title    string          `json:"title"` // of that session
	Computer string          `json:"computer"`
	At       int64           `json:"at"`
	Task     string          `json:"task"`
	Form     []laid.Question `json:"form"`
}

// outward is what a page gets of a step: only what it shows, and of what the thread said nothing in
// which the check finds something or at which it cannot look, until a person asks for that one step.
// It says which kind, how many and on which line, and it keeps nothing of that. Of a result it also
// says of which call it is, if that has nothing in it either: else that call seems to wait for it.
func outward(ev wire.Event, anyway bool) store.PrivateStep {
	out := store.PrivateStep{Event: wire.Event{Seq: ev.Seq, At: ev.At, Kind: ev.Kind, OK: ev.OK}}
	if ev.Kind != wire.User && ev.Kind != wire.PrivateSiteStep && !anyway { // those are of a person
		stop := store.PrivateStop{}
		for _, text := range []string{ev.Text, ev.Detail, ev.Tool + "\n" + ev.ID + "\n" + ev.Parent} {
			found, err := sift.Look(strings.NewReader(text))
			if stop.Blind = stop.Blind || err != nil; len(stop.Found) == 0 { // the detail often has the text once more
				stop.Found = found
			}
		}
		if stop.Blind || len(stop.Found) > 0 {
			if out.Stop = &stop; ev.Kind == wire.Result && !holdsValue(ev.ID) {
				out.ID = ev.ID
			}
			return out
		}
	}
	out.ID, out.Text, out.Detail, out.Tool, out.Parent, out.By, out.MS = ev.ID, ev.Text, ev.Detail, ev.Tool, ev.Parent, ev.By, ev.MS
	return out
}

func holdsValue(text string) bool {
	found, err := sift.Look(strings.NewReader(text))
	return err != nil || len(found) > 0
}

func (s *Server) showPrivates(w http.ResponseWriter, q privateLooks, only string) {
	if q.Thread != "" {
		st, x, err := s.privateFor(q.Thread, only)
		if err != nil {
			refusePrivate(w, err)
			return
		}
		most := mostPrivatePage
		if q.Show > 0 {
			q.After, q.Before, most = 0, q.Show+1, 1
		}
		evs, err := st.Events(x.ID, q.After, q.Before, most)
		if err != nil {
			refusePrivate(w, err)
			return
		}
		steps := []store.PrivateStep{}
		for _, ev := range evs {
			steps = append(steps, outward(ev.Event, ev.Seq == q.Show))
		}
		busy := atWork(st, x)
		s.asks.mu.Lock()
		goes, holds := s.goes(x, busy), s.holds(x)
		s.asks.mu.Unlock()
		b, err := store.PrivateJSON(x, steps, goes, busy, holds)
		if err != nil {
			refusePrivate(w, err)
			return
		}
		reply(w, json.RawMessage(b))
		return
	}
	out := struct {
		Asks    []shownAsk        `json:"asks"`
		Threads []json.RawMessage `json:"threads"`
		Refused []string          `json:"refused"` // that cannot be opened now; they can be deleted
		Words   map[string]string `json:"words"`   // Private or Shielded, by computer
		Closed  []string          `json:"closed"`  // the computers on which no agent may work directly, to say why it is Shielded
		On      []string          `json:"on"`      // those where one can start now
		Out     []string          `json:"out"`     // those where a person can take something out of one
		Opens   []string          `json:"opens"`   // those where a person can open a site for one
		Sites   []shownSite       `json:"sites"`   // that can be open now
		Ends    []privateEnd      `json:"ends"`
	}{[]shownAsk{}, []json.RawMessage{}, []string{}, map[string]string{}, []string{}, []string{}, []string{}, []string{}, s.sitesOf(only), []privateEnd{}}
	st, err := s.privates.open(false)
	p := &s.asks
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil || p.ready() != nil {
		refusePrivate(w, errPrivateWait)
		return
	}
	for _, x := range p.all {
		if x.Parts == 0 && !x.No && s.asker(x) && (only == "" || x.Computer == only) {
			me, _ := s.store.Session(x.Session)
			title := strings.Map(func(r rune) rune { // an agent can have given it
				if unseen(r) {
					return -1
				}
				return r
			}, me.Title)
			out.Asks = append(out.Asks, shownAsk{x.ID, x.Session, title, x.Computer, x.At, x.Task, x.Form})
		}
	}
	for _, x := range p.ends {
		if only == "" || x.Computer == only {
			if holdsValue(x.Why) { // it can have the words of a program that the model used
				x.Why = "the reason has something in it that the check holds back"
			}
			out.Ends = append(out.Ends, x)
		}
	}
	for _, d := range s.devices.list() {
		if d.Computer && (only == "" || d.ID == only) {
			out.Words[d.ID] = s.privateWord(d.ID)
			if l := s.linkOf(d.ID); l != nil && l.hello.Orders {
				if out.On = append(out.On, d.ID); l.hello.Takes {
					out.Out = append(out.Out, d.ID)
				}
				if l.hello.Sites {
					out.Opens = append(out.Opens, d.ID)
				}
				if l.hello.Closed {
					out.Closed = append(out.Closed, d.ID)
				}
			}
		}
	}
	if st != nil {
		list, refused := st.List()
		for _, x := range list {
			if word, _ := s.privates.ended(x.ID); word != "" || only != "" && x.Computer != only || x.Key != "" {
				continue
			}
			busy := atWork(st, x)
			b, err := store.PrivateJSON(x, nil, s.goes(x, busy), busy, s.holds(x))
			if err != nil {
				refusePrivate(w, err)
				return
			}
			out.Threads = append(out.Threads, b)
		}
		for _, x := range refused {
			if word, _ := s.privates.ended(x.ID); word == "" && only == "" { // it does not say where it is
				out.Refused = append(out.Refused, x.ID.String())
			}
		}
	}
	reply(w, out)
}

func (s *Server) doPrivates(w http.ResponseWriter, q privateSays, by, only string) {
	p := &s.asks
	p.mu.Lock()
	defer p.mu.Unlock()
	threads, err := []string{}, p.ready()
	if err == nil && (q.Do == "start" || q.Do == "say") {
		if q.Once == "" || len(q.Once) > 100 {
			err = errPrivateWord
		} else if ids, was := s.twice(q, only); was {
			reply(w, map[string][]string{"threads": ids})
			return
		}
	}
	if err == nil {
		switch q.Do {
		case "start":
			threads, err = s.startPrivates(q, by, only)
		case "refuse":
			err = s.refuseAsk(q.Ask, only)
		case "say", "stop", "keep", "delete", "shut":
			err = s.onPrivate(q, by, only)
		default:
			err = errPrivateWord
		}
	}
	if err != nil {
		refuseWord(w, err)
		return
	}
	if q.Once != "" {
		p.does(q.Once, threads)
	}
	s.notices.said() // who does something here saw what there is
	reply(w, map[string][]string{"threads": threads})
}

// twice gives what came of the same press before. Of a start each thread knows that by itself, so that
// holds after a new start of the server too.
func (s *Server) twice(q privateSays, only string) (ids []string, was bool) {
	if ids, was := s.asks.twice(q.Once); was || q.Do != "start" {
		return ids, was
	}
	if st, err := s.privates.open(false); err == nil && st != nil {
		list, _ := st.List()
		for _, x := range list {
			if word, _ := s.privates.ended(x.ID); word == "" && x.Once == q.Once && (only == "" || x.Computer == only) {
				ids = append(ids, x.ID.String())
			}
		}
	}
	return ids, len(ids) > 0
}

func (s *Server) refuseAsk(id, only string) error {
	p := &s.asks
	i := p.at(id)
	if i < 0 || p.all[i].Parts > 0 || p.all[i].No || only != "" && p.all[i].Computer != only {
		return errPrivateOther
	}
	computer := p.all[i].Computer
	defer s.privateNews(computer)
	return p.keep(func(all []privateAsk) []privateAsk { return noTo(all, id) })
}

// startPrivates is the yes of a person: for one task and each file that they chose with it.
func (s *Server) startPrivates(q privateSays, by, only string) (ids []string, err error) {
	p := &s.asks
	task, ask := strings.TrimSpace(q.Task), privateAsk{}
	switch {
	case task == "" || len(task) > mostPrivateText || q.Computer == "" || q.Thread != "" || q.Text != "" || q.Ask == "" && len(q.Form) > 0:
		return nil, errPrivateWord
	case len(q.Files) > wire.MostPrivateFiles:
		return nil, errPrivateFiles
	case only == "" && len(q.Files) > 0: // the app looks too, whether the person picked them there
		return nil, errPrivateWindow
	case slices.ContainsFunc(q.Files, func(f wire.PrivateChosen) bool {
		return f.Path == "" || len(f.Path) > 4<<10 || strings.ContainsRune(f.Path, 0) || f.Size < 0 || f.At == 0
	}):
		return nil, errPrivateWord
	case only != "" && q.Computer != only:
		return nil, errPrivateOther
	case q.Word != wire.WordPrivate && q.Word != wire.WordShielded:
		return nil, errPrivateWord
	}
	if q.Ask != "" {
		i := p.at(q.Ask)
		if i < 0 {
			return nil, errPrivateOther
		}
		if ask = p.all[i]; ask.Parts > 0 || ask.No || !s.asker(ask) || q.Computer != ask.Computer || q.Task != ask.Task || !reflect.DeepEqual(q.Form, ask.Form) {
			return nil, errPrivateOther
		}
	}
	if l := s.linkOf(q.Computer); l == nil || !l.hello.Orders {
		return nil, errPrivateApp
	}
	if q.Word != s.privateWord(q.Computer) {
		if q.Word == wire.WordPrivate {
			return nil, errPrivateOpen
		}
		return nil, errPrivateClosed
	}
	text := task
	if len(ask.Form) > 0 {
		text += "\n\n" + answerText(ask.Form)
	}
	made, files := []store.PrivateThread{}, []*wire.PrivateChosen{}
	for i := range q.Files {
		files = append(files, &q.Files[i])
	}
	if len(files) == 0 {
		files = append(files, nil)
	}
	defer func() {
		if err != nil {
			for _, x := range made {
				s.endPrivate(x.ID)
			}
		}
	}()
	for i, f := range files {
		about := store.PrivateAbout{Title: clip(task, 80), Computer: q.Computer, Account: q.Account, Model: q.Model, Choices: ask.Form, Waits: true, Once: q.Once}
		if f != nil {
			name := f.Path[strings.LastIndexAny(f.Path, `/\`)+1:]
			about.Title, about.Files = clip(name, 80), []string{name}
		}
		if q.Ask != "" {
			about.Ask = &store.PrivateAsk{ID: q.Ask, Part: i + 1, Asked: true}
		}
		x, err := s.NewPrivate(about, wire.Event{Kind: wire.User, ID: store.NewID(), At: time.Now().UnixMilli(), By: by, Text: text})
		if err != nil {
			return nil, err
		}
		made, ids = append(made, x), append(ids, x.ID.String())
	}
	if q.Ask != "" {
		if err := p.keep(func(all []privateAsk) []privateAsk {
			x := &all[slices.IndexFunc(all, func(x privateAsk) bool { return x.ID == q.Ask })]
			x.Parts, x.Files, x.Task, x.Form = len(made), len(q.Files) > 0, "", nil
			return all
		}); err != nil {
			return nil, err
		}
	}
	for i, x := range made { // if the connection broke just now, the app is asked about them with the next one
		s.orders(x, wire.PrivateOrder{Do: wire.PrivateStart, Account: x.Account, Model: x.Model, File: files[i], Word: q.Word, Text: text, Form: ask.Form})
	}
	s.privateNews(q.Computer)
	return ids, nil
}

func answerText(form []laid.Question) string {
	text := "Give your answer with the tool " + wire.AnswerTool + ", and choose for each question one of its choices:"
	for _, q := range form {
		text += "\n- " + q.Name + ": " + strings.Join(append(slices.Clone(q.Choices), laid.CannotTell), " | ")
	}
	return text
}

// onPrivate is a word about one thread.
func (s *Server) onPrivate(q privateSays, by, only string) error {
	st, x, err := s.privateFor(q.Thread, only)
	if q.Do == "delete" && (err == nil || only == "" && errors.Is(err, errPrivateHeld)) {
		return s.endPrivate(x.ID) // also one that cannot be opened
	} else if err != nil {
		return err
	}
	defer s.privateNews(x.Computer)
	text := strings.TrimSpace(q.Text)
	if q.Do == "keep" { // without it the day begins anew
		return st.Change(x.ID, func(a *store.PrivateAbout) { a.Keep = q.Keep })
	}
	switch {
	case x.Waits:
		return errPrivateSoon
	case q.Do == "shut":
		s.shutSite(x)
		return nil
	case q.Do == "stop":
		return s.haltPrivate(x)
	case text == "" || len(text) > mostPrivateText:
		return errPrivateWord
	}
	if !x.Ask.Over() { // this turn is no try; it is asked for its answer after it
		if err := st.Change(x.ID, func(a *store.PrivateAbout) { a.Ask.Asked = false }); err != nil {
			return err
		}
		delete(s.asks.owes, x.ID)
	}
	return s.tellThread(x, by, text)
}

// tellThread gives a thread a message, and keeps it in its conversation first.
func (s *Server) tellThread(x store.PrivateThread, by, text string) error {
	if l := s.linkOf(x.Computer); l == nil || !l.hello.Orders {
		return errPrivateApp
	}
	st, err := s.privates.open(false)
	if err != nil {
		return err
	}
	if _, err := st.Append(x.ID, wire.Event{Kind: wire.User, ID: store.NewID(), At: time.Now().UnixMilli(), By: by, Text: text}); err != nil {
		return err
	}
	return s.orders(x, wire.PrivateOrder{Do: wire.PrivateSay, Account: x.Account, Model: x.Model, Talk: x.Talk, Text: text, Form: x.Choices})
}

// ---- What the app says ----

// privateAnswer takes what a thread answers. What it wrote is compared and kept nowhere, and only the
// thread itself hears what is wrong with it.
func (s *Server) privateAnswer(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.PrivateAnswer
	if privatesShut(w) || !readPrivate(w, r, c, 64<<10, &q) {
		return
	}
	id, st, err := s.privateOf(q.Thread, c)
	if err != nil {
		refusePrivate(w, err)
		return
	}
	s.asks.mu.Lock()
	defer s.asks.mu.Unlock()
	x, err := st.Thread(id)
	if err != nil {
		refusePrivate(w, errPrivateWait)
		return
	}
	no := func(text string) { reply(w, wire.PrivateAnswered{Text: text}) }
	switch {
	case x.Ask == nil:
		no("Nobody asked for an answer.")
		return
	case len(x.Ask.Answer) > 0:
		no("You gave your answer already, and it cannot change.")
		return
	case x.Ask.Done:
		no("No answer is taken any more.")
		return
	}
	form, err := laid.Read(x.Choices)
	var got []laid.Answer
	if err == nil {
		got, err = form.Compare(q.Answers)
	}
	if slices.ContainsFunc(got, func(a laid.Answer) bool { return holdsValue(a.Question + ": " + a.Choice) }) { // who asked wrote it, and it does not go back
		got, err = nil, errPrivateValue
	}
	tries := x.Ask.Tries
	if err != nil {
		tries++
	}
	if no := st.Change(id, func(a *store.PrivateAbout) {
		a.Ask.Answer, a.Ask.Tries, a.Ask.Done = got, tries, tries >= mostPrivateTries
	}); no != nil {
		refusePrivate(w, no)
		return
	}
	defer s.privateNews(c.id)
	if i := s.asks.at(x.Ask.ID); i >= 0 && (err == nil || tries >= mostPrivateTries) {
		if _, over, _ := s.askNews(s.asks.all[i]); err != nil {
			s.noticePrivate(noticeThreadFailed)
		} else if over {
			s.noticePrivate(noticeThreadWorked)
		}
	}
	if err == nil {
		reply(w, wire.PrivateAnswered{Text: "Your answer is given.", OK: true})
	} else if left := mostPrivateTries - tries; left > 0 {
		no(fmt.Sprintf("This is not taken: %v. Tries that are left: %d.", err, left))
	} else {
		no(fmt.Sprintf("This is not taken: %v. No answer is taken any more.", err))
	}
}

// privateTurn is after a thread came to rest. One that owes an answer is asked for it, a few times. how
// is Done after a turn that its model ended. Only that is a try, and only if Workmate asked for it. It
// is Stopped if something broke off or did not arrive: then it is asked again later. PrivateRests says
// nothing of a turn: the server heard of those before, but the last order can be lost.
func (s *Server) privateTurn(id store.PrivateID, how string) {
	st, err := s.privates.open(false)
	if err != nil || st == nil || !wire.PrivatesOpen(wire.PrivateReading) {
		return
	}
	s.asks.mu.Lock()
	defer s.asks.mu.Unlock()
	x, err := st.Thread(id)
	if err != nil {
		return
	}
	defer s.privateNews(x.Computer)
	if x.Ask.Over() {
		if how == wire.Done && !s.begunBeside(st, x) {
			s.noticePrivate(noticeThreadWorked)
		}
		return
	}
	tries, owes := x.Ask.Tries, s.asks.owed(id)
	switch how {
	case wire.Done:
		if x.Ask.Asked {
			tries++
		}
		*owes = privateOwes{}
	case wire.Stopped:
		owes.n++
		owes.at = time.Now().Add(askAgain)
	}
	over := tries >= mostPrivateTries || owes.n > mostPrivateFails
	if err := st.Change(id, func(a *store.PrivateAbout) { a.Ask.Tries, a.Ask.Done, a.Ask.Asked = tries, over, false }); err != nil {
		owes.at = time.Now().Add(askAgain)
	} else if over {
		delete(s.asks.owes, id)
		s.noticePrivate(noticeThreadFailed)
	} else if how != wire.Stopped {
		s.remind(st, x, owes)
	}
}

// begunBeside says whether other threads of the same press still have to begin. A person hears of all
// of those together.
func (s *Server) begunBeside(st *store.Private, x store.PrivateThread) bool {
	list, _ := st.List()
	return slices.ContainsFunc(list, func(y store.PrivateThread) bool { return y.Once == x.Once && y.Waits })
}

func (p *privateAsks) owed(id store.PrivateID) *privateOwes {
	if p.owes == nil {
		p.owes = map[store.PrivateID]*privateOwes{}
	}
	if p.owes[id] == nil {
		p.owes[id] = &privateOwes{}
	}
	return p.owes[id]
}

// remind asks a thread for its answer. One whose agent never began a conversation did not get its task
// yet, so it gets that. If its app is off, that is asked how the thread is once it is back.
func (s *Server) remind(st *store.Private, x store.PrivateThread, owes *privateOwes) {
	owes.at = time.Time{}
	if l := s.linkOf(x.Computer); l == nil || !l.hello.Orders {
		return
	}
	text := "You did not give your answer yet. " + answerText(x.Choices)
	err := st.Change(x.ID, func(a *store.PrivateAbout) { a.Ask.Asked = true })
	if err == nil && x.Talk == "" {
		var first []store.PrivateEvent
		if first, err = st.Events(x.ID, 0, 2, 1); len(first) == 1 {
			text = first[0].Text
		}
	} else if err == nil && !owes.said {
		_, err = st.Append(x.ID, wire.Event{Kind: wire.User, ID: store.NewID(), At: time.Now().UnixMilli(), By: "Workmate", Text: text})
		owes.said = err == nil
	}
	if err != nil {
		owes.at = time.Now().Add(askAgain)
		return
	}
	s.orders(x, wire.PrivateOrder{Do: wire.PrivateSay, Account: x.Account, Model: x.Model, Talk: x.Talk, Text: text, Form: x.Choices})
}

// remindsAgain does that for those that did not get it before, and says whether some still have to wait.
func (s *Server) remindsAgain() (left bool) {
	for id, owes := range s.asks.owes {
		if owes.at.IsZero() {
			continue
		} else if time.Now().Before(owes.at) {
			left = true
			continue
		}
		st, err := s.privates.open(false)
		if err != nil || st == nil {
			left = true
			continue
		}
		if x, err := st.Thread(id); err != nil || x.Ask.Over() {
			delete(s.asks.owes, id)
		} else {
			s.remind(st, x, owes)
			left = left || !owes.at.IsZero()
		}
	}
	return left
}

// privateIs takes how a thread is at the app.
func (s *Server) privateIs(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.PrivateState
	if privatesShut(w) || !readPrivate(w, r, c, 16<<10, &q) {
		return
	}
	id, st, err := s.privateOf(q.Thread, c)
	why := privateEnd{thread: q.Thread, Computer: c.id, Why: q.Why}
	if err != nil && (q.Word == wire.PrivateFailed || q.Word == wire.PrivateEnded) {
		s.asks.mu.Lock() // the app can have cleared all of it up before it tells why
		if errors.Is(err, errPrivateGone) || slices.ContainsFunc(s.asks.ends, func(x privateEnd) bool { return x.thread == q.Thread && x.Computer == c.id }) {
			s.asks.ended(why)
			s.noticePrivate(noticeThreadFailed)
		}
		s.asks.mu.Unlock()
		s.privateNews(c.id)
	}
	if err != nil {
		refusePrivate(w, err)
		return
	}
	turn := ""
	defer func() {
		if turn != "" {
			s.privateTurn(id, turn)
		} else {
			s.privateNews(c.id)
		}
	}()
	s.asks.mu.Lock()
	defer s.asks.mu.Unlock()
	x, err := st.Thread(id)
	if err != nil {
		refusePrivate(w, errPrivateWait)
		return
	}
	switch q.Word {
	case wire.PrivateBegins:
		l := s.linkOf(c.id)
		if l == nil || !s.privateOn(l, x) {
			err = errPrivateGone
		}
	case wire.PrivateBegan, wire.PrivateRests:
		if x.Waits {
			err = st.Change(id, func(a *store.PrivateAbout) { a.Waits = false })
			x.Waits = false
		}
		if q.Word != wire.PrivateRests || err != nil {
		} else if q.Last != x.Last { // something came in since the server asked, so this can be of before that
			s.orders(x, wire.PrivateOrder{Do: wire.PrivateLook, Last: x.Last})
		} else {
			turn = q.Word
			if lostSay(st, x) {
				_, err = st.Append(id, wire.Event{Kind: wire.Stopped, At: time.Now().UnixMilli(), Text: "the last message did not arrive on that computer; send it again"})
			}
		}
	case wire.PrivateFailed:
		if x.Waits {
			s.notBegun(x, q.Why)
		} else { // its app knows nothing of it any more
			s.asks.ended(s.endOf(x, q.Why))
		}
		s.noticePrivate(noticeThreadFailed)
		err = s.endPrivate(id)
	case wire.PrivateSilent:
		_, err = st.Append(id, wire.Event{Kind: wire.Stopped, At: time.Now().UnixMilli(), Text: q.Why})
		if err == nil {
			turn = wire.Stopped
		}
	case wire.PrivateEnded:
		s.asks.ended(s.endOf(x, q.Why))
		s.noticePrivate(noticeThreadFailed)
	default:
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	if err != nil {
		refusePrivate(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// lostSay says of a thread that rests at its app whether the last message got lost with the connection.
// One that owes an answer gets the word of Workmate again by itself, and so its task.
func lostSay(st *store.Private, x store.PrivateThread) bool {
	ev, err := lastOfTurn(st, x)
	if x.Ask.Over() {
		return err == nil && atWork(st, x)
	}
	return err == nil && ev.Kind == wire.User && ev.By != "Workmate" && x.Talk != ""
}

func (s *Server) privateOn(l *link, x store.PrivateThread) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return mayPrivately(l.hello.Accounts, x.Account, x.Model)
}

// notBegun keeps that a thread did not start. Only a person gets the reason.
func (s *Server) notBegun(x store.PrivateThread, why string) {
	x.Waits = true
	s.partGoes(x)
	s.asks.ended(s.endOf(x, why))
}

func (s *Server) endOf(x store.PrivateThread, why string) privateEnd {
	end := privateEnd{thread: x.ID.String(), Computer: x.Computer, Why: why}
	if len(x.Files) > 0 {
		end.File = x.Files[0]
	}
	if x.Ask != nil {
		end.Part = x.Ask.Part
		if i := s.asks.at(x.Ask.ID); i >= 0 {
			end.Session = s.asks.all[i].Session
		}
	}
	return end
}

// partGoes writes down that a thread goes, for the one that asked for it: whether it did not start, or
// began and gives no answer any more. The caller has the lock.
func (s *Server) partGoes(x store.PrivateThread) {
	p := &s.asks
	if x.Ask == nil || p.ready() != nil {
		return
	}
	i := p.at(x.Ask.ID)
	if i < 0 || p.all[i].Parts == 0 || slices.Contains(p.all[i].Failed, x.Ask.Part) || slices.Contains(p.all[i].Gone, x.Ask.Part) {
		return
	}
	p.told(func(all []privateAsk) []privateAsk {
		to := &all[i].Gone
		if x.Waits {
			to = &all[i].Failed
		}
		*to = append(*to, x.Ask.Part)
		return all
	})
}

// privateLeaves is before the app of a thread ends it.
func (s *Server) privateLeaves(id store.PrivateID, st *store.Private) {
	if st == nil || !wire.PrivatesOpen(wire.PrivateReading) {
		return
	}
	if x, err := st.Thread(id); err == nil {
		s.asks.mu.Lock()
		defer s.asks.mu.Unlock()
		if s.partGoes(x); x.Waits {
			s.asks.ended(s.endOf(x, ""))
		}
	}
}

// askAfterPrivates asks an app that linked how its threads are that did not begin yet, owe an answer or
// are at work. A word to or about those can have been lost with the connection before.
func (s *Server) askAfterPrivates(l *link) {
	if !wire.PrivatesOpen(wire.PrivateReading) || !l.hello.Orders {
		return
	}
	s.onlySites(l)
	if st, err := s.privates.open(false); err == nil && st != nil {
		list, _ := st.List()
		for _, x := range list {
			if x.Computer == l.id && x.Key == "" && (x.Waits || !x.Ask.Over() || atWork(st, x)) {
				s.orders(x, wire.PrivateOrder{Do: wire.PrivateLook, Last: x.Last})
			}
		}
	}
	s.privateNews(l.id)
}
