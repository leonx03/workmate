package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// Private threads at the server: see "What happens at the end of a private thread" in the plan.
// Nothing can start one yet: no request leads to NewPrivate.
//
// They are not in s.store, so nothing that goes over the ordinary sessions meets one. The requests
// here are for the app on the computer that a thread runs on, and for nobody else. Each other one
// hears that there is no such thread, as for an ID that was never given.

const (
	privateDir      = "private"
	privateKeys     = "keys" // in that folder
	privateBookFile = "private.json"

	// Under which words the book has a thread. It is written down before anything is deleted, so
	// that this is finished after a crash.
	privateGoes = "over" // its conversation has to go
	privateGone = "gone" // that went, and the app may still have something of it
)

// clearAgain is how long it takes until the server tries again to delete what a disk held on to.
var clearAgain = time.Minute

type privateShelf struct {
	dir  string
	book *store.PrivateBook

	mu       sync.Mutex
	st       *store.Private // nothing as long as there is no folder, or it could not be opened
	closed   bool
	clearing bool // a goroutine is at it
}

var (
	errNoPrivate   = errors.New("there is no such thread")
	errPrivateGone = errors.New("this thread is over")
	errPrivateWait = errors.New("the server cannot store or read this now")
	errPrivateApp  = errors.New("Workmate on that computer is off or older, and cannot have a private thread")
	errPrivateNo   = errors.New("a person did not switch this model on for private work")
)

// open gives the store. Without make it is nil if there never was a private thread here. What goes
// wrong is tried again the next time, and all else of the server works meanwhile.
func (p *privateShelf) open(make bool) (*store.Private, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.st != nil {
		return p.st, nil
	} else if p.closed {
		return nil, os.ErrClosed
	}
	if _, err := os.Stat(p.dir); errors.Is(err, os.ErrNotExist) && !make {
		return nil, nil
	}
	st, err := store.OpenPrivate(p.dir, filepath.Join(p.dir, privateKeys))
	if err != nil {
		return nil, err
	}
	p.st = st
	return st, nil
}

func (p *privateShelf) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed = true; p.st != nil {
		p.st.Close()
	}
}

// empty says that nothing would be lost. What cannot be opened counts as something. That the server
// still has to tell an app of an end does not: that app has its own list, and asks.
func (p *privateShelf) empty() bool {
	p.mu.Lock()
	st, closed := p.st, p.closed
	p.mu.Unlock()
	if p.book.Err() != nil || len(p.book.Of(privateGoes)) > 0 {
		return false
	}
	if st != nil {
		return st.Empty()
	}
	if closed {
		return !store.PrivateThere(p.dir, filepath.Join(p.dir, privateKeys))
	}
	st, err := p.open(false)
	return err == nil && (st == nil || st.Empty())
}

// PrivateThere says whether a data folder has something of a private thread, without opening it.
func PrivateThere(dir string) bool {
	return store.PrivateThere(filepath.Join(dir, privateDir), filepath.Join(dir, privateDir, privateKeys))
}

// has says whether an ID is that of a private thread, also of one that is over or refused.
func (p *privateShelf) has(s string) bool {
	id, ok := store.ReadPrivateID(s)
	if !ok {
		return false
	} else if p.book.Is(id) != "" {
		return true
	}
	st, err := p.open(false)
	if err != nil || st == nil {
		return false
	}
	_, err = st.Thread(id)
	return !errors.Is(err, store.ErrUnknown)
}

// leaveOut takes all of private threads out of what an app tells of an update, before it is written
// down or shown. The app says no more than that one is at work; this holds it to that.
func (p *privateShelf) leaveOut(q *wire.Paused) {
	for i, y := range q.Steps {
		if y.ID == wire.PrivateStepID || y.Session != "" && p.has(y.Session) || y.Asked != "" && p.has(y.Asked) {
			q.Steps[i] = wire.Step{ID: wire.PrivateStepID, Kind: wire.StepTidying, Text: wire.PrivateStepText, Since: y.Since}
		}
	}
	for id := range q.Ended {
		if p.has(id) {
			delete(q.Ended, id)
		}
	}
}

// mayPrivately says whether a model is on for private work, by the accounts that its app told.
func mayPrivately(accounts []wire.Account, account, model string) bool {
	return slices.ContainsFunc(accounts, func(a wire.Account) bool {
		return a.ID == account && slices.ContainsFunc(a.Private, func(p wire.Privately) bool { return p.Model == model })
	})
}

// NewPrivate makes a private thread for a computer that is linked and knows them, with a model that
// is on there. No request leads to it yet.
func (s *Server) NewPrivate(about store.PrivateAbout) (store.PrivateThread, error) {
	if l := s.linkOf(about.Computer); l == nil || !l.hello.Private {
		return store.PrivateThread{}, errPrivateApp
	}
	s.mu.Lock()
	l := s.computers[about.Computer]
	may := l != nil && mayPrivately(l.hello.Accounts, about.Account, about.Model)
	s.mu.Unlock()
	if !may {
		return store.PrivateThread{}, errPrivateNo
	}
	if err := s.privates.book.Err(); err != nil { // else nothing could be written down at its end
		return store.PrivateThread{}, err
	}
	st, err := s.privates.open(true)
	if err != nil {
		return store.PrivateThread{}, err
	}
	x, _, err := st.Create(about)
	return x, err
}

// ---- What the app tells ----

// readPrivate reads one of these requests, strictly: what else is in it is refused, also a
// "session". The window of an app that is its own server is a person, and not the app.
func readPrivate(w http.ResponseWriter, r *http.Request, c caller, limit int64, v any) bool {
	if c.person {
		http.Error(w, "only for the app", http.StatusForbidden)
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		code := http.StatusBadRequest
		if large := (*http.MaxBytesError)(nil); errors.As(err, &large) {
			code = http.StatusRequestEntityTooLarge
		}
		http.Error(w, "unreadable request", code)
		return false
	}
	return true
}

// privateOf looks up a thread for the computer that it runs on. Without an error it is there.
func (s *Server) privateOf(raw string, c caller) (store.PrivateID, *store.Private, error) {
	id, ok := store.ReadPrivateID(raw)
	if !ok {
		return id, nil, errNoPrivate
	}
	if s.privates.book.Is(id) != "" {
		return id, nil, errPrivateGone
	}
	st, err := s.privates.open(false)
	if err != nil {
		return id, nil, errPrivateWait
	} else if st == nil {
		return id, nil, errNoPrivate
	}
	x, err := st.Thread(id)
	if errors.Is(err, store.ErrUnknown) || err == nil && x.Computer != c.id {
		return id, nil, errNoPrivate
	}
	return id, st, err
}

// refusePrivate answers in fixed words. Nothing about it goes in the log.
func refusePrivate(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNoPrivate):
		http.Error(w, errNoPrivate.Error(), http.StatusNotFound)
	case errors.Is(err, errPrivateGone):
		http.Error(w, errPrivateGone.Error(), http.StatusGone)
	case errors.Is(err, store.ErrPrivateLarge):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	case store.Full(err):
		http.Error(w, "the disk with the data of Workmate is full; make room", http.StatusInsufficientStorage)
	default:
		http.Error(w, errPrivateWait.Error(), http.StatusServiceUnavailable)
	}
}

// ofPrivate are the kinds of steps that such a thread can have from its app. It has no branch,
// pull request or merge, and what people say comes from people.
var ofPrivate = []string{wire.Text, wire.Tool, wire.Result, wire.Ask, wire.Answer, wire.Done, wire.Stopped, wire.Agent, wire.Got, wire.Measured, wire.Turned, wire.Compacting, wire.Compacted}

// privateSteps keeps finished steps of a thread, all or none. Those that came before are left out.
func (s *Server) privateSteps(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct { // as wire.PrivateSteps. A step of a newer app can have more in it
		Thread string
		Steps  []json.RawMessage
	}
	if !readPrivate(w, r, c, 32<<20, &q) {
		return
	}
	id, st, err := s.privateOf(q.Thread, c)
	if err != nil {
		refusePrivate(w, err)
		return
	}
	steps := []wire.Event{}
	for _, b := range q.Steps {
		var ev wire.Event
		if json.Unmarshal(b, &ev) == nil && ev.Src != "" && ev.N > 0 && slices.Contains(ofPrivate, ev.Kind) {
			steps = append(steps, ev)
		}
	}
	if _, err := st.Append(id, steps...); errors.Is(err, store.ErrUnknown) { // it was deleted just now
		refusePrivate(w, errPrivateGone)
	} else if err != nil {
		refusePrivate(w, err)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

// privateOver is the end of a thread at the app. The conversation goes, and the answer says whether
// all of it did. A thread that cannot be opened does not say on which computer it runs. Then its
// random ID is enough to delete it, and for nothing else: only its own computer ever had that.
func (s *Server) privateOver(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.PrivateOver
	if !readPrivate(w, r, c, 4<<10, &q) {
		return
	}
	id, st, err := s.privateOf(q.Thread, c)
	if q.Last {
		if s.privates.book.Is(id) == privateGone {
			if err := s.privates.book.Put(id, ""); err != nil {
				refusePrivate(w, err)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if errors.Is(err, errNoPrivate) || errors.Is(err, errPrivateWait) {
		refusePrivate(w, err)
		return
	}
	if st != nil || !errors.Is(err, errPrivateGone) {
		s.privates.book.Put(id, privateGoes) // also if the disk does not take that, it goes now
	}
	done := s.privates.clear(id)
	if !done {
		s.goOnClearing()
	}
	reply(w, wire.PrivateDone{Done: done})
}

// privateHere tells an app which of its threads are over, also if it was off when that happened.
// It names no other ones, and nothing of those that it does not know.
func (s *Server) privateHere(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.PrivateHere
	if !readPrivate(w, r, c, 1<<20, &q) {
		return
	}
	out := wire.PrivateHere{Threads: []string{}}
	for _, raw := range q.Threads {
		if id, ok := store.ReadPrivateID(raw); ok && s.privates.book.Is(id) != "" {
			out.Threads = append(out.Threads, raw)
		}
	}
	reply(w, out)
}

// privateUses says whether an ordinary session of that computer is at work with an account, or has
// something to do for which it needs that: a message that waits, for whatever reason.
func (s *Server) privateUses(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.PrivateUses
	if !readPrivate(w, r, c, 4<<10, &q) {
		return
	}
	used := slices.ContainsFunc(s.store.List(), func(x wire.Session) bool {
		return x.Computer == c.id && (busy(x) || x.Parked || x.Queued || x.Cut || x.Limit != nil || len(s.store.Pending(x.ID)) > 0) &&
			(x.Account == q.Account || slices.ContainsFunc(s.store.Pending(x.ID), func(ev wire.Event) bool { return ev.Account == q.Account }))
	}) || slices.ContainsFunc(s.arrivals.list(), func(x arrival) bool { return x.Computer == c.id && x.Account == q.Account })
	reply(w, wire.PrivateUsed{Used: used})
}

// ---- Clearing up ----

// clear deletes the conversation of a thread that is over, its key first, and says whether nothing
// of it is left. Only then is that written down.
func (p *privateShelf) clear(id store.PrivateID) bool {
	if p.book.Is(id) == privateGone {
		return p.book.Save() == nil
	}
	st, err := p.open(false)
	if err != nil {
		return false
	}
	if st != nil {
		if err := st.Delete(id); err != nil && !errors.Is(err, store.ErrUnknown) {
			return false
		}
	}
	return p.book.Put(id, privateGone) == nil
}

// goOnClearing deletes what still has to go, until all of it went.
func (s *Server) goOnClearing() {
	p := &s.privates
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.clearing || len(p.book.Of(privateGoes)) == 0 {
		return
	}
	p.clearing = true
	s.beside(func() {
		for first := true; first || s.rests(clearAgain); first = false {
			for _, id := range p.book.Of(privateGoes) {
				p.clear(id)
			}
			p.mu.Lock()
			if p.clearing = len(p.book.Of(privateGoes)) > 0; !p.clearing {
				p.mu.Unlock()
				return
			}
			p.mu.Unlock()
		}
	})
}

// endPrivates ends the threads for which this holds, because what they need is gone, and lets their
// computers clear up. One that cannot be opened now does not say of which computer it is, so it stays
// until a person deletes it.
func (s *Server) endPrivates(is func(store.PrivateThread) bool) {
	st, err := s.privates.open(false)
	if err != nil || st == nil {
		return
	}
	list, refused := st.List()
	for _, x := range refused { // it can open by now
		if y, err := st.Thread(x.ID); err == nil {
			list = append(list, y)
		}
	}
	for _, x := range list {
		if s.privates.book.Is(x.ID) == "" && is(x) {
			s.privates.book.Put(x.ID, privateGoes)
			s.lookPrivate(x.Computer)
		}
	}
	s.goOnClearing()
}

// EndPrivate ends one thread because a person deletes it, also one that cannot be opened. All of it
// is gone once the app says so too. No request leads to it yet.
func (s *Server) EndPrivate(id store.PrivateID) error {
	if s.privates.book.Is(id) != "" {
		return nil
	}
	st, err := s.privates.open(false)
	if err != nil {
		return err
	} else if st == nil {
		return store.ErrUnknown
	}
	x, err := st.Thread(id)
	if errors.Is(err, store.ErrUnknown) {
		return err
	}
	if err := s.privates.book.Put(id, privateGoes); err != nil {
		return err // else a crash would forget that it has to go
	}
	if x.Computer != "" {
		s.lookPrivate(x.Computer)
	} else { // it does not say where it is
		for _, d := range s.devices.list() {
			s.lookPrivate(d.ID)
		}
	}
	s.goOnClearing()
	return nil
}

// lookPrivate lets an app ask which of its threads are over. One that is off does so when it links.
func (s *Server) lookPrivate(computer string) {
	if l := s.linkOf(computer); l != nil && l.hello.Private {
		l.send(wire.Command{Type: wire.LookPrivate})
	}
}

// privateAccounts ends the threads of a computer whose account is not there any more, or whose model
// is not on any more: the app does not know the model of a thread that is not open.
func (s *Server) privateAccounts(computer string, now []wire.Account) {
	if len(now) == 0 { // there is always one, so this says nothing
		return
	}
	s.endPrivates(func(x store.PrivateThread) bool {
		return x.Computer == computer && !mayPrivately(now, x.Account, x.Model)
	})
}
