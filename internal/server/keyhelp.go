package server

import (
	"errors"
	"net/http"
	"slices"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A local model that chooses the old key while a key changes. Its private thread is only there as
// long as the app says that this model chooses, and no person or other thread reads or starts it here:
// what it may do is in keyhelp.go of the app.

var (
	errKeyWord = errors.New("agents may work directly there by now, so this thread would only be shielded")
	errKeyNone = errors.New("no key change waits for this model")
)

const keyTitle = "Choose the key that has to go"

// keyWordOf is privateWord for a thread of a key change. How the computer is it says with its key changes.
func (s *Server) keyWordOf(computer string, now wire.KeyState) string {
	if !now.Closed || !s.isHere(computer) {
		return wire.WordShielded
	}
	return wire.WordPrivate
}

// helped says whether that model chooses in it now.
func helped(c wire.KeyChange) bool {
	return c.Help != nil && c.Help.Works() && (c.State == wire.KeyAtWork || c.State == wire.KeyWaits)
}

// privateKey makes the private thread of a key change, for the app on that computer.
func (s *Server) privateKey(w http.ResponseWriter, r *http.Request, c caller) {
	if !wire.PrivatesOpen(wire.PrivateKeys) {
		http.Error(w, errPrivateShut.Error(), http.StatusForbidden)
		return
	}
	var q wire.PrivateKey
	if keysShut(w) || !readPrivate(w, r, c, 4<<10, &q) {
		return
	}
	s.keyHelp.Lock() // one at a time, so that there is never a second one of the same
	defer s.keyHelp.Unlock()
	s.keys.mu.Lock()
	now := s.keys.all[c.id]
	s.keys.mu.Unlock()
	x, ok := s.keys.find(c.id, q.Change)
	switch {
	case !ok || !helped(x) || x.Help.Is != wire.HelpChooses || x.Help.Account != q.Account || x.Help.Model != q.Model || x.Help.Word != q.Word:
		http.Error(w, errKeyNone.Error(), http.StatusConflict)
		return
	case q.Word != s.keyWordOf(c.id, now) && q.Word != wire.WordShielded:
		http.Error(w, errKeyWord.Error(), http.StatusForbidden)
		return
	}
	if s.endPrivates(func(x store.PrivateThread) bool { return x.Computer == c.id && x.Key == q.Change }) != nil { // its answer got lost
		refusePrivate(w, errPrivateWait)
		return
	}
	made, err := s.NewPrivate(store.PrivateAbout{Title: keyTitle, Computer: c.id, Account: q.Account, Model: q.Model, Key: q.Change})
	switch {
	case errors.Is(err, errPrivateNo), errors.Is(err, errPrivateApp):
		http.Error(w, err.Error(), http.StatusForbidden)
	case err != nil:
		refusePrivate(w, err)
	default:
		reply(w, wire.PrivateOver{Thread: made.ID.String()})
	}
}

// endHelpers ends the threads of key changes in which no model chooses any more. The app does that
// itself; this is for one that stopped or broke off in between.
func (s *Server) endHelpers(computer string, now wire.KeyState) {
	s.keyHelp.Lock()
	defer s.keyHelp.Unlock()
	helps := map[string]bool{}
	for _, c := range now.Changes {
		helps[c.ID] = helped(c)
	}
	over := func(x store.PrivateThread) bool { return x.Computer == computer && x.Key != "" && !helps[x.Key] }
	st, err := s.privates.open(false)
	if err != nil || st == nil {
		return // the next word of the app is soon enough
	}
	if list, _ := st.List(); slices.ContainsFunc(list, over) {
		s.endPrivates(over)
	}
}
