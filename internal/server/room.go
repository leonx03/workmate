package server

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// rooms is what people chose for the conversations of each model. It counts
// for every session and every account with that model.
type rooms struct {
	path string
	mu   sync.Mutex
	all  map[string]wire.Room // by kind of account and model
}

const maxRooms = 500

func openRooms(path string) (*rooms, error) {
	r := &rooms{path: path, all: map[string]wire.Room{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	} else if err != nil {
		return nil, err
	}
	return r, json.Unmarshal(b, &r.all)
}

func (r *rooms) list() map[string]wire.Room {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.all)
}

func (r *rooms) set(key string, to wire.Room) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	all := maps.Clone(r.all)
	if to == (wire.Room{}) {
		delete(all, key)
	} else if all[key] = to; len(all) > maxRooms {
		return errors.New("too many models")
	}
	b, err := json.Marshal(all)
	if err == nil {
		err = store.WriteFile(r.path, b)
	}
	if err == nil {
		r.all = all
	}
	return err
}

// roomFor looks up what holds for a model of an account.
func (s *Server) roomFor(l *link, account, model string) *wire.Room {
	kind := ""
	s.mu.Lock()
	for _, a := range l.hello.Accounts {
		if a.ID == account {
			kind = a.Kind
		}
	}
	s.mu.Unlock()
	if r, ok := s.rooms.list()[kind+"/"+model]; ok {
		return &r
	}
	return nil
}

// historyFor says how many bytes of an earlier conversation a model can get.
// In a small window the instructions, the tools and the answer already take
// most of the room, and a new conversation must not begin almost full. Less is what
// comes along besides that.
func (s *Server) historyFor(l *link, account, model string, less int) int {
	size := 0
	s.mu.Lock()
	for _, a := range l.hello.Accounts {
		for _, m := range a.Models {
			if a.ID == account && m.ID == model {
				size = m.Size
			}
		}
	}
	s.mu.Unlock()
	if r := s.roomFor(l, account, model); size == 0 && r != nil {
		size = r.Size
	}
	if size == 0 {
		return store.MaxHistory
	}
	const fixed, perToken = 30000, 3 // roughly: instructions, tools and what is kept free
	return min(store.MaxHistory, max(4<<10, (size-size/8-fixed)/2*perToken-less))
}

func (s *Server) setRoom(w http.ResponseWriter, r *http.Request, _ caller) {
	var q struct {
		Kind, Model string
		wire.Room
	}
	if !read(w, r, 4<<10, &q) {
		return
	}
	known := q.Kind == wire.Claude || q.Kind == wire.OpenAI || q.Kind == wire.Own
	if !known || len(q.Model) > 200 || q.Limit < 0 || q.Size < 0 || q.Limit > 100e6 || q.Size > 100e6 {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	if err := s.rooms.set(q.Kind+"/"+q.Model, q.Room); err != nil {
		fail(w, err)
		return
	}
	s.pushState()
	w.WriteHeader(http.StatusNoContent)
}

// compact asks the agent of a session for a summary. It is made by the model
// that knows the conversation already, so nothing goes anywhere else.
func (s *Server) compact(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct{ Text string }
	if !read(w, r, 8<<10, &q) {
		return
	}
	sum, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if s.apartStops(w, c, sum) {
		return
	}
	switch {
	case s.linkOf(sum.Computer) == nil:
		off(w)
		return
	case sum.State == wire.Running || sum.State == wire.Asking || sum.Compacting:
		http.Error(w, "wait until this answer is finished", http.StatusConflict)
		return
	case sum.Limit != nil:
		http.Error(w, "this session waits for the usage limit of its account; it can be summarised after that", http.StatusConflict)
		return
	case sum.Context == nil || s.store.Conversation(sum.ID, sum.Account) == "":
		http.Error(w, "there is nothing to summarise yet", http.StatusConflict)
		return
	}
	evs, err := s.store.Append(sum.ID, wire.Event{Kind: wire.Compact, ID: store.NewID(), Text: strings.TrimSpace(q.Text), By: c.name, Account: sum.Account, Model: sum.Model, Effort: sum.Effort})
	if err != nil {
		fail(w, err)
		return
	}
	s.pushEvents(sum.ID, evs)
	s.deliver(sum.ID, evs)
	w.WriteHeader(http.StatusNoContent)
}
