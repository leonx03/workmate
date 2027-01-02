package server

import (
	"cmp"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/wire"
)

// The app on a computer changes a key, with the keeper. The server only passes on: how far it
// is, to a device that may approve; the word of a person, to the app; and to the thread that
// asked one of the texts of internal/laid. What it knows of a key change is only in memory and
// goes when that computer goes, because the names of keys are in it. No request here has a
// place for a key or a password, and one with something unknown in it is refused.

type keyBook struct {
	mu    sync.Mutex
	all   map[string]wire.KeyState // by computer
	needs map[string]wire.Need     // by the session that asked
	told  map[string]*toldKey      // by key change
}

// toldKey is what a thread heard of one, so that it never gets more than was laid down. A server
// that started again reads it from the conversation.
type toldKey struct {
	began, over bool
	asks        []laid.Ask // by number, with 0 for one that the thread never got
}

var (
	errKeysShut  = errors.New("Workmate cannot change a key yet")
	errKeyStale  = errors.New("this key change went on in the meantime; look at it again")
	errKeyApp    = errors.New("Workmate on that computer is older and cannot change a key; update it")
	errKeyPerson = errors.New("a computer that runs agents cannot see or do this; use a phone, or the Workmate window of the computer with the key change")
)

func keysShut(w http.ResponseWriter) bool {
	if wire.KeyChangesOpen() {
		return false
	}
	http.Error(w, errKeysShut.Error(), http.StatusForbidden)
	return true
}

// waitsForPerson are the states in which nothing goes on without a person.
func waitsForPerson(x wire.KeyChange) bool {
	return slices.Contains([]string{wire.KeyAsked, wire.KeyWaits, wire.KeyHolds, wire.KeyRevokes}, x.State) || x.State == wire.KeyClears && len(x.Needs) > 0
}

func (k *keyBook) need(session string) *wire.Need {
	k.mu.Lock()
	defer k.mu.Unlock()
	if n, ok := k.needs[session]; ok {
		return &n
	}
	return nil
}

func (k *keyBook) atWork() (n int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, x := range k.all {
		for _, c := range x.Changes {
			n += count(c.State != wire.KeyOver)
		}
	}
	return n
}

// set keeps what a computer has now, and gives the sessions whose need changed. seq gives the
// last step of a session of that computer.
func (k *keyBook) set(computer string, now wire.KeyState, seq func(id string) (int64, bool)) (news []string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.all == nil {
		k.all, k.needs = map[string]wire.KeyState{}, map[string]wire.Need{}
	}
	gone := map[string]bool{}
	for _, c := range k.all[computer].Changes {
		gone[c.Session] = true
	}
	next := map[string]wire.Need{}
	for i := range now.Changes {
		c := &now.Changes[i]
		c.Computer = computer
		if last, ok := seq(c.Session); ok && waitsForPerson(*c) && next[c.Session].Wait < c.Since {
			next[c.Session] = wire.Need{Kind: wire.NeedKey, Seq: last, Wait: c.Since}
		}
	}
	for id, n := range next {
		if was, ok := k.needs[id]; !ok || was.Wait != n.Wait {
			k.needs[id] = n // the same wait keeps its step
			news = append(news, id)
		}
	}
	for id := range gone {
		if _, still := next[id]; !still {
			if _, was := k.needs[id]; was {
				delete(k.needs, id)
				news = append(news, id)
			}
		}
	}
	if len(now.Changes)+len(now.Vaults) == 0 {
		delete(k.all, computer)
	} else {
		k.all[computer] = now
	}
	return news
}

// find gives a key change of a computer, as a person can have seen it.
func (k *keyBook) find(computer, id string) (wire.KeyChange, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	list := k.all[computer].Changes
	if i := slices.IndexFunc(list, func(c wire.KeyChange) bool { return c.ID == id }); i >= 0 {
		return list[i], true
	}
	return wire.KeyChange{}, false
}

// keysNow says to the pages that may approve that there is news, and not what: they ask for
// that, and then it is looked at once more who they are.
func (s *Server) keysNow(news []string) {
	s.mu.Lock()
	for w := range s.watchers {
		if w.approves {
			select {
			case w.out <- []byte("event: keys\ndata: 0\n\n"):
			default:
				w.close()
			}
		}
	}
	s.mu.Unlock()
	for _, id := range news {
		s.pushRow(id)
	}
}

func (s *Server) keepKeys(computer string, now wire.KeyState) {
	s.keysNow(s.keys.set(computer, now, func(id string) (int64, bool) {
		x, err := s.store.Session(id)
		return x.Last, id != "" && err == nil && x.Computer == computer
	}))
}

// forgetKeys is for a computer that is gone. It tells all again when it is back.
func (s *Server) forgetKeys(computer string) {
	if wire.KeyChangesOpen() {
		s.keepKeys(computer, wire.KeyState{})
	}
}

// appKeys takes how all key changes of a computer are.
func (s *Server) appKeys(w http.ResponseWriter, r *http.Request, c caller) {
	var now wire.KeyState
	if keysShut(w) || !read(w, r, 4<<20, &now) {
		return
	}
	s.keepKeys(c.id, now)
	s.tellNotices(c.id, now)
	if s.linkOf(c.id) == nil { // it went just before
		s.forgetKeys(c.id)
	}
	s.endHelpers(c.id, now)
	if len(now.Helpers) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	reply(w, wire.KeyState{Word: s.keyWordOf(c.id, now)})
}

// readKeys gives them to a device that may approve.
func (s *Server) readKeys(w http.ResponseWriter, r *http.Request, c caller) {
	if keysShut(w) {
		return
	}
	if !c.mayApprove {
		http.Error(w, errKeyPerson.Error(), http.StatusForbidden)
		return
	}
	s.keys.mu.Lock()
	out := map[string]wire.KeyState{}
	for id, x := range s.keys.all {
		if x.Word = ""; len(x.Helpers) > 0 {
			x.Word = s.keyWordOf(id, x)
		}
		out[id] = x
	}
	s.keys.mu.Unlock()
	reply(w, map[string]any{"computers": out})
}

var keyWords = []string{wire.KeyStart, wire.KeyRefuse, wire.KeyPick, wire.KeyMyself, wire.KeyAgain, wire.KeyStop, wire.KeyDrop, wire.KeyClear, wire.KeyLeave, wire.KeyRevoke, wire.KeyKeep, wire.KeyForget}

// keyWord passes on what a person says. The app looks at all of it again.
func (s *Server) keyWord(w http.ResponseWriter, r *http.Request, c caller) {
	if keysShut(w) {
		return
	}
	if !c.mayApprove {
		http.Error(w, errKeyPerson.Error(), http.StatusForbidden)
		return
	}
	var q wire.KeyWord
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()            // such as a key that a page would send
	if err := d.Decode(&q); err != nil { // whose text could have a part of it
		http.Error(w, "unreadable request; a key or a password can only be typed in the Workmate window of that computer", http.StatusBadRequest)
		return
	}
	l := s.linkOf(q.Computer)
	switch {
	case !slices.Contains(keyWords, q.Do):
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	case l == nil:
		off(w)
		return
	case !l.hello.Keys:
		http.Error(w, errKeyApp.Error(), http.StatusConflict)
		return
	}
	if q.ID != "" || q.Do != wire.KeyStart {
		now, ok := s.keys.find(q.Computer, q.ID)
		if !ok || now.N != q.N && q.Do != wire.KeyStop {
			http.Error(w, errKeyStale.Error(), http.StatusConflict)
			return
		}
		if q.Do == wire.KeyRevoke && (now.State != wire.KeyRevokes || now.Old != nil && (q.Yes == nil || *q.Yes != *now.Old)) {
			http.Error(w, "this is not the key that was shown", http.StatusConflict)
			return
		}
	}
	if q.Help != nil {
		s.keys.mu.Lock()
		now := s.keys.all[q.Computer]
		s.keys.mu.Unlock()
		switch {
		case q.Do != wire.KeyStart || !wire.PrivatesOpen(wire.PrivateKeys):
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		case q.Help.Word != s.keyWordOf(q.Computer, now): // it changed since this person looked
			http.Error(w, errKeyStale.Error(), http.StatusConflict)
			return
		}
	}
	s.notices.said()
	l.send(wire.Command{Type: wire.ChangeKey, Key: &q})
	w.WriteHeader(http.StatusAccepted) // how it went stands with the key change
}

// fitsKey looks at what a thread says about a key change. The app keeps what it is about.
func fitsKey(q wire.SupervisorAsk) error {
	switch text := strings.TrimSpace(q.Text); {
	case q.Do == wire.StopKey:
		return nil
	case text == "":
		return errors.New("the text is empty")
	case !utf8.ValidString(text) || utf8.RuneCountInString(text) > wire.MostHint:
		return errors.New("the text can have at most 1,000 characters")
	}
	return nil
}

const aboutKey = "This is about the key change that you asked for.\n"

// keyText is all that a thread can hear. Without a text it is nothing that was laid down.
func keyText(q wire.KeyTell) string {
	if q.Ask != 0 {
		if !q.Ask.ForThread() {
			return "" // only a person can answer it
		}
		return aboutKey + "Question: " + q.Ask.String() + "\nIf you know something that helps the user to answer it, use change_key with do hint. The user decides."
	}
	if end := q.End.String(); end != "" {
		return aboutKey + end
	}
	return ""
}

const mostKept = 9 // more than there are ever asked

// may says whether a thread may still hear this, and whether it did already. The caller
// holds the lock.
func (x *toldKey) may(q wire.KeyTell) (may, did bool) {
	switch {
	case q.Ask != 0:
		if q.N < 1 {
			return false, false
		}
		if q.N <= len(x.asks) {
			return false, x.asks[q.N-1] == q.Ask
		}
		// The app counts them, also those that a person answered before they came here. So each
		// one before this number counts as asked.
		return !x.over && laid.MayAsk(make([]laid.Ask, min(q.N-1, mostKept)), q.Ask) == nil, false
	case q.End == laid.AtWork:
		return !x.over && !x.began, x.began
	}
	return !x.over, x.over
}

// add takes that the thread has this. Only for what it may hear.
func (x *toldKey) add(q wire.KeyTell) {
	switch {
	case q.Ask != 0:
		x.asks = append(append(x.asks, make([]laid.Ask, q.N-1-len(x.asks))...), q.Ask)
	case q.End == laid.AtWork:
		x.began = true
	default:
		x.over = true
	}
}

// keyMessage is the name of the message with which a thread hears this. The same thing has the same
// name, so the conversation itself says what was told, in the same write. It is a sum, and who does
// not have the random number of the key change learns nothing from it.
func keyMessage(computer string, q wire.KeyTell) string {
	what := "over" // there is one end, whichever it is
	switch {
	case q.Ask != 0:
		what = fmt.Sprintf("question %d %d", q.N, q.Ask)
	case q.End == laid.AtWork:
		what = "began"
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %s", computer, q.ID, what))
	return strings.ToLower(base32.StdEncoding.EncodeToString(sum[:])[:26])
}

// heardKey reads in the conversation what the thread heard of a key change.
func (s *Server) heardKey(computer string, q wire.KeyTell) (*toldKey, error) {
	names := map[string]wire.KeyTell{}
	can := func(y wire.KeyTell) {
		y.ID = q.ID
		names[keyMessage(computer, y)] = y
	}
	can(wire.KeyTell{End: laid.AtWork})
	can(wire.KeyTell{End: laid.DidNotStart}) // stands for each end
	for n := 1; n <= mostKept; n++ {
		for ask := laid.Ask(1); ask.String() != ""; ask++ {
			can(wire.KeyTell{N: n, Ask: ask})
		}
	}
	x := &toldKey{}
	err := s.store.Walk(q.Session, func(ev wire.Event) {
		if y, is := names[ev.ID]; is && ev.Kind == wire.User && ev.By == wire.Self {
			if may, _ := x.may(y); may {
				x.add(y)
			}
		}
	})
	return x, err
}

// tellKey gives the thread that asked for a key change what was laid down. 410 is that it
// will never hear it, and any other error that the app has to try it again.
func (s *Server) tellKey(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.KeyTell
	if keysShut(w) || !read(w, r, 4<<10, &q) {
		return
	}
	text := keyText(q)
	if q.ID == "" || text == "" {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	never := func() { http.Error(w, "this session does not hear it", http.StatusGone) }
	s.reports.Lock()
	defer s.reports.Unlock()
	defer s.pushHeard()
	me, err := s.store.Session(q.Session)
	if err != nil || me.Computer != c.id || me.Role == "" || me.Next != "" || me.Archived || me.Halter == wire.Coordinator {
		never()
		return
	}
	if me.Alone >= maxAlone || me.Awaits || me.Halter != "" { // it hears it once somebody wrote something there
		http.Error(w, "this session does not hear it before somebody writes in it", http.StatusConflict)
		return
	}
	id := c.id + " " + q.ID
	s.keys.mu.Lock()
	x := s.keys.told[id]
	s.keys.mu.Unlock()
	if x == nil { // reports is held, so nothing comes in between
		if x, err = s.heardKey(c.id, q); err != nil {
			http.Error(w, errStorage.Error(), http.StatusConflict)
			return
		}
	}
	s.keys.mu.Lock()
	if s.keys.told == nil {
		s.keys.told = map[string]*toldKey{}
	}
	s.keys.told[id] = x
	may, did := x.may(q)
	s.keys.mu.Unlock()
	switch {
	case did: // its answer got lost
		w.WriteHeader(http.StatusNoContent)
		return
	case !may:
		never()
		return
	}
	l := s.linkOf(c.id)
	if l == nil {
		off(w)
		return
	}
	evs, err := s.write(me.ID, l, func(wire.Session) wire.Event { return wire.Event{ID: keyMessage(c.id, q), Text: text} })
	if err != nil || evs == nil {
		http.Error(w, cmp.Or(err, errStorage).Error(), http.StatusConflict)
		return
	}
	s.keys.mu.Lock() // reports was held, so nothing came in between
	x.add(q)
	s.keys.mu.Unlock()
	s.pushEvents(me.ID, evs)
	s.deliver(me.ID, evs)
	w.WriteHeader(http.StatusNoContent)
}
