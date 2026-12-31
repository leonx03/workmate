package server

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// Private threads at the server: see "What happens at the end of a private thread" in the plan.
// Who starts and reads one is in privateasks.go.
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

	// This one is not over: its key is away, so nobody knows whose it is. These computers asked to
	// delete it, or were removed. If it is of one of them, it goes once the key is there.
	privateAsked = "asked"
)

// clearAgain is how long it takes until the server tries again to delete what a disk held on to.
var clearAgain = time.Minute

type privateShelf struct {
	dir  string
	book *store.PrivateBook

	mu       sync.Mutex
	st       *store.Private // nothing as long as there is no folder, or it could not be opened
	closed   bool
	clearing bool                       // a goroutine is at it
	more     chan struct{}              // says to that one that there is more, so that this does not wait for its next look
	behind   bool                       // threads of computers that are not linked can still be there
	removed  map[string]bool            // of those, the ones that were removed since the start
	whose    map[store.PrivateID]string // the computers of threads, as far as those could be read since the start
}

var (
	errNoPrivate   = errors.New("there is no such thread")
	errPrivateGone = errors.New("this thread is over")
	errPrivateWait = errors.New("the server cannot store or read this now")
	errPrivateAway = errors.New("there is no such thread, or it is one whose key is away")
	errPrivateHeld = errors.New("this thread cannot be opened now")
	errPrivateLost = errors.New("this thread is damaged, and nobody knows where it was")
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
	p.st, p.whose = st, map[store.PrivateID]string{}
	list, _ := st.List()
	for _, x := range list {
		p.whose[x.ID] = x.Computer
	}
	return st, nil
}

// thread reads one, and gives its computer also if it cannot be read now but could be before.
func (p *privateShelf) thread(st *store.Private, id store.PrivateID) (x store.PrivateThread, computer string, err error) {
	x, err = st.Thread(id)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		p.whose[id] = x.Computer
	}
	return x, p.whose[id], err
}

// not is what somebody hears who asks for a thread that is not there or not theirs. As long as one
// cannot be read now and nobody knows whose it is, each of them has to wait: else that one would be
// the only one for which the answer is another. A key that is away can stay away for good, so for that
// nobody waits. Then each of them hears that nobody knows.
func (p *privateShelf) not(st *store.Private) error {
	no := errNoPrivate
	_, refused := st.List()
	for _, x := range refused {
		if _, computer, err := p.thread(st, x.ID); computer != "" {
			continue
		} else if store.PrivatePasses(err) {
			return errPrivateWait
		} else if store.PrivateAway(err) {
			no = errPrivateAway
		}
	}
	return no
}

// ended gives the word of a thread that is over, and its computer if that is known.
func (p *privateShelf) ended(id store.PrivateID) (word, computer string) {
	if word, computer = p.book.Whose(id); word == privateAsked {
		return "", ""
	}
	return word, computer
}

// asks writes down that a computer wants to delete a thread, if that is one whose key is away and
// nobody knows whose it is.
func (p *privateShelf) asks(id store.PrivateID, by string) {
	st, err := p.open(false)
	if err != nil || st == nil {
		return
	}
	if _, computer, err := p.thread(st, id); computer != "" || !store.PrivateAway(err) {
		return
	}
	p.book.Change(id, func(word, of string) (string, string) { // if the disk does not take it, it is known all the same
		if word != "" && word != privateAsked || slices.Contains(strings.Fields(of), by) {
			return word, of
		}
		return privateAsked, strings.TrimSpace(of + " " + by)
	})
}

// asksAll does that for all such threads, because a computer was removed.
func (p *privateShelf) asksAll(by string) {
	if st, err := p.open(false); err == nil && st != nil {
		_, refused := st.List()
		for _, x := range refused {
			p.asks(x.ID, by)
		}
	}
}

// asked ends the threads that their own computer asked to delete, as far as their keys are there now,
// and forgets what others asked. It says whether it has to look again; a key that is away is no reason
// for that, because only a start looks for it.
func (p *privateShelf) asked() (again bool) {
	ids := p.book.Of(privateAsked)
	if len(ids) == 0 {
		return false
	}
	st, err := p.open(false)
	if err != nil {
		return true
	}
	for _, id := range ids {
		computer, err := "", store.ErrUnknown
		if st != nil {
			_, computer, err = p.thread(st, id)
		}
		damaged, gone := errors.Is(err, store.ErrPrivate), errors.Is(err, store.ErrUnknown)
		if computer == "" && !damaged && !gone {
			again = again || store.PrivatePasses(err)
			continue
		}
		p.book.Change(id, func(word, of string) (string, string) {
			by := strings.Fields(of)
			switch {
			case word != privateAsked: // it ended meanwhile
				return word, of
			case !gone && slices.Contains(by, computer):
				return privateGoes, computer
			case damaged && computer == "" && len(by) == 1: // then its ID is enough
				return privateGoes, of
			case damaged && computer == "":
				return privateGoes, ""
			}
			return "", ""
		})
	}
	return again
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
		return a.ID == account && a.Kind == wire.Own && slices.ContainsFunc(a.Private, func(p wire.Privately) bool { return p.Model == model })
	})
}

// NewPrivate makes a private thread for a computer that is linked and knows them, with a model that
// is on there, with its first steps. A model of a service never is.
func (s *Server) NewPrivate(about store.PrivateAbout, first ...wire.Event) (store.PrivateThread, error) {
	kind := wire.PrivateReading
	if about.Key != "" {
		kind = wire.PrivateKeys
	}
	if !wire.PrivatesOpen(kind) || about.Key != "" && (len(about.Files) > 0 || about.Ask != nil) {
		return store.PrivateThread{}, errPrivateShut
	}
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
	if err := s.privates.book.Ready(); err != nil { // else nothing could be written down at its end
		return store.PrivateThread{}, err
	}
	st, err := s.privates.open(true)
	if err != nil {
		return store.PrivateThread{}, err
	}
	x, _, err := st.Create(about, first...)
	if err == nil {
		s.privates.thread(st, x.ID)
	}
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
	return strictly(w, r, limit, v)
}

func strictly(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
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

// privateOf looks up a thread for the computer that it runs on. Without an error it is there. Each
// other computer gets the same error as for an ID that was never given, whatever became of the thread.
// Only of one that is damaged and was not read since the start nobody knows the computer:
// errPrivateLost. If only its key is away, each computer hears errPrivateAway, for whatever ID.
func (s *Server) privateOf(raw string, c caller) (id store.PrivateID, st *store.Private, err error) {
	p := &s.privates
	id, ok := store.ReadPrivateID(raw)
	if p.book.Ready() != nil {
		return id, nil, errPrivateWait
	}
	word, computer := p.ended(id)
	if ok && word != "" && (computer == c.id || computer == "") {
		return id, nil, errPrivateGone
	}
	if st, err = p.open(false); err != nil {
		return id, nil, errPrivateWait
	} else if st == nil {
		return id, nil, errNoPrivate
	}
	if ok && word == "" {
		_, computer, err = p.thread(st, id)
		switch known := computer == c.id && c.id != ""; {
		case errors.Is(err, store.ErrUnknown):
		case known && err != nil:
			return id, nil, errPrivateHeld
		case known:
			return id, st, nil
		case computer == "" && errors.Is(err, store.ErrPrivate):
			return id, nil, errPrivateLost
		}
	}
	return id, nil, p.not(st)
}

// refusePrivate answers in fixed words. Nothing about it goes in the log.
func refusePrivate(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNoPrivate), errors.Is(err, errPrivateLost), errors.Is(err, errPrivateAway):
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
	kept, err := st.Append(id, steps...)
	if err == nil {
		err = keepTalk(st, id, steps)
	}
	if errors.Is(err, store.ErrUnknown) { // it was deleted just now
		refusePrivate(w, errPrivateGone)
		return
	} else if err != nil {
		refusePrivate(w, err)
		return
	}
	if slices.ContainsFunc(kept, func(ev store.PrivateEvent) bool { return ev.Kind == wire.Done || ev.Kind == wire.Stopped }) {
		how := ""
		for _, ev := range kept {
			if ev.Kind == wire.Done || ev.Kind == wire.Stopped {
				how = ev.Kind
			}
		}
		s.privateTurn(id, how)
	} else if len(kept) > 0 {
		s.privateNews(c.id)
	}
	w.WriteHeader(http.StatusNoContent)
}

// keepTalk keeps how the agent of a thread calls the conversation, to go on with it later.
func keepTalk(st *store.Private, id store.PrivateID, steps []wire.Event) error {
	for _, ev := range slices.Backward(steps) {
		if ev.Kind != wire.Agent {
			continue
		}
		if x, err := st.Thread(id); err != nil || x.Talk == ev.ID {
			return err
		}
		return st.Change(id, func(a *store.PrivateAbout) { a.Talk = ev.ID })
	}
	return nil
}

// privateOver is the end of a thread at the app. The conversation goes, and the answer says whether
// all of it did. One that is damaged does not say on which computer it runs. Then its random ID is
// enough to delete it, and for nothing else: only its own computer ever had that. One whose key is
// away is not damaged. It stays, and that its computer asked for this is written down.
func (s *Server) privateOver(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.PrivateOver
	if !readPrivate(w, r, c, 4<<10, &q) {
		return
	}
	id, st, err := s.privateOf(q.Thread, c)
	if q.Last {
		if errors.Is(err, errPrivateGone) && s.privates.book.Is(id) == privateGone {
			err = s.privates.book.Put(id, "")
		} else if !errors.Is(err, errPrivateWait) {
			err = nil // there is nothing to forget, and nobody hears which of the reasons that has
		}
		if err != nil {
			refusePrivate(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if errors.Is(err, errNoPrivate) || errors.Is(err, errPrivateWait) {
		refusePrivate(w, err)
		return
	}
	if errors.Is(err, errPrivateAway) {
		if s.privates.asks(id, c.id); s.privates.book.Save() != nil { // the same for each ID
			refusePrivate(w, errPrivateWait)
			return
		}
		reply(w, wire.PrivateDone{Later: true})
		return
	}
	defer s.privateNews(c.id)
	if !errors.Is(err, errPrivateGone) {
		s.privateLeaves(id, st)
		s.privates.book.PutOf(id, privateGoes, c.id) // also if the disk does not take that, it goes now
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
	if s.privates.book.Ready() != nil {
		refusePrivate(w, errPrivateWait)
		return
	}
	out := wire.PrivateHere{Threads: []string{}}
	for _, raw := range q.Threads {
		id, ok := store.ReadPrivateID(raw)
		if word, computer := s.privates.ended(id); ok && word != "" && (computer == c.id || computer == "") {
			out.Threads = append(out.Threads, raw)
		}
	}
	reply(w, out)
}

// privateUses says whether an ordinary session is at work with the server of a model on that computer,
// or has something to do for which it needs that: a message that waits, for whatever reason. A session
// on another computer counts unless its model is surely not there.
func (s *Server) privateUses(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.PrivateUses
	if !readPrivate(w, r, c, 4<<10, &q) {
		return
	}
	there := func(computer, account string) bool {
		if computer == c.id {
			return slices.Contains(q.Accounts, account)
		}
		return s.devices.reaches(computer, account)
	}
	used := slices.ContainsFunc(s.store.List(), func(x wire.Session) bool {
		waits := s.store.Pending(x.ID)
		return (busy(x) || x.Parked || x.Queued || x.Cut || x.Limit != nil || len(waits) > 0) &&
			(there(x.Computer, x.Account) || slices.ContainsFunc(waits, func(ev wire.Event) bool { return ev.Account != "" && there(x.Computer, ev.Account) }))
	}) || slices.ContainsFunc(s.arrivals.list(), func(x arrival) bool { return there(x.Computer, x.Account) })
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
	p.mu.Lock()
	delete(p.whose, id)
	p.mu.Unlock()
	return p.book.Put(id, privateGone) == nil
}

// goOnClearing ends and deletes what still has to go, until all of it went.
func (s *Server) goOnClearing() {
	p := &s.privates
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.clearing {
		select {
		case p.more <- struct{}{}:
		default:
		}
		return
	} else if !p.behind && len(p.book.Of(privateGoes)) == 0 {
		return
	}
	p.clearing = true
	s.beside(func() {
		for first := true; first || s.restsUntil(clearAgain, p.more); first = false {
			p.mu.Lock()
			behind, removed := p.behind, maps.Clone(p.removed)
			p.behind = false // before it looks: another computer can go meanwhile
			p.mu.Unlock()
			asked := p.asked()
			known := s.devices.any()
			if behind {
				for id := range removed {
					p.asksAll(id)
				}
				err := s.putsOver(func(x store.PrivateThread) bool { return removed[x.Computer] || known && !s.devices.has(x.Computer) })
				p.mu.Lock()
				if err != nil {
					p.behind = true
				} else {
					maps.DeleteFunc(p.removed, func(id string, _ bool) bool { return removed[id] }) // it can be let in again
				}
				p.mu.Unlock()
			}
			for _, id := range p.book.Of(privateGoes) {
				p.clear(id)
			}
			p.mu.Lock()
			if p.clearing = p.behind || asked || len(p.book.Of(privateGoes)) > 0; !p.clearing {
				p.mu.Unlock()
				return
			}
			p.mu.Unlock()
		}
	})
}

// endRemoved ends the threads of all computers that are not linked any more, and of the one that is
// removed now, and tries that again for as long as they cannot be read. If nothing is linked at all,
// only what is removed ends: then the list of devices can be lost, and a computer that is let in again
// gets its old ID and its threads.
func (s *Server) endRemoved(now ...string) {
	p := &s.privates
	p.mu.Lock()
	p.behind = true
	for _, id := range now {
		if p.removed == nil {
			p.removed = map[string]bool{}
		}
		p.removed[id] = true
	}
	p.mu.Unlock()
	s.goOnClearing()
}

// endPrivates ends the threads for which this holds, because what they need is gone, and lets their
// computers clear up. An error says that not all could be looked at now. One that is damaged or whose
// key is away does not say of which computer it is. That is no error, because it can stay so for good:
// the next start looks again, or a person deletes it.
func (s *Server) endPrivates(is func(store.PrivateThread) bool) error {
	defer s.goOnClearing()
	return s.putsOver(is)
}

// putsOver is that without the deleting, for who does that next.
func (s *Server) putsOver(is func(store.PrivateThread) bool) (err error) {
	st, err := s.privates.open(false)
	if err != nil || st == nil {
		return err
	}
	list, refused := st.List()
	for _, x := range refused { // it can open by now
		if y, _, no := s.privates.thread(st, x.ID); no == nil {
			list = append(list, y)
		} else if store.PrivatePasses(no) {
			err = no
		}
	}
	for _, x := range list {
		if word, _ := s.privates.ended(x.ID); word == "" && is(x) {
			s.asks.mu.Lock() // else the one that asked can hear of the end before it says whether this one began
			no := s.privates.book.PutOf(x.ID, privateGoes, x.Computer)
			if no != nil && s.privates.book.Err() != nil {
				s.asks.mu.Unlock()
				err = no
				continue
			}
			s.partGoes(x)
			s.asks.mu.Unlock()
			s.lookPrivate(x.Computer)
			s.privateNews(x.Computer)
		}
	}
	return err
}

// EndPrivate ends one thread because a person deletes it, also one that cannot be opened. All of it
// is gone once the app says so too.
func (s *Server) EndPrivate(id store.PrivateID) error {
	s.asks.mu.Lock()
	defer s.asks.mu.Unlock()
	return s.endPrivate(id)
}

// endPrivate is that for who has the lock of the asks.
func (s *Server) endPrivate(id store.PrivateID) error {
	if word, _ := s.privates.ended(id); word != "" {
		return nil
	}
	st, err := s.privates.open(false)
	if err != nil {
		return err
	} else if st == nil {
		return store.ErrUnknown
	}
	x, computer, err := s.privates.thread(st, id)
	if errors.Is(err, store.ErrUnknown) {
		return err
	}
	if err := s.privates.book.PutOf(id, privateGoes, computer); err != nil {
		return err // else a crash would forget that it has to go
	}
	s.partGoes(x)
	s.privateNews(computer)
	if computer != "" {
		s.lookPrivate(computer)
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
