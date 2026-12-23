package server

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"slices"
	"sync"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// starts is what a new session begins with in each folder. It only fills in
// the page: who may work where is up to the rights, for every session again.
type starts struct {
	path string
	mu   sync.Mutex
	all  map[string]wire.Start // by the name of the folder, as in rights.Name
}

const maxStarts = 1000

func openStarts(path string) (*starts, error) {
	s := &starts{path: path, all: map[string]wire.Start{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	} else if err != nil {
		return nil, err
	}
	return s, json.Unmarshal(b, &s.all)
}

func (s *starts) list() map[string]wire.Start {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.all)
}

var errManyStarts = errors.New("too many folders have a start of their own")

// set keeps a start, or removes it, and then that of the folder around it counts.
func (s *starts) set(folder string, to *wire.Start) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := maps.Clone(s.all)
	if to == nil {
		delete(all, folder)
	} else if all[folder] = *to; len(all) > maxStarts {
		return errManyStarts
	}
	b, err := json.Marshal(all)
	if err == nil {
		err = store.WriteFile(s.path, b)
	}
	if err == nil {
		s.all = all
	}
	return err
}

func (s *Server) setStart(w http.ResponseWriter, r *http.Request, c caller) {
	// As with notes: an agent must not choose how later sessions begin.
	if !c.mayApprove && !c.isComputer {
		http.Error(w, "on a computer that runs agents, use the Workmate window", http.StatusForbidden)
		return
	}
	var q struct {
		Folder string
		Start  *wire.Start
	}
	if !read(w, r, 8<<10, &q) {
		return
	}
	ok := len(q.Folder) <= 1000 // a whole disk can be without a name
	if x := q.Start; ok && x != nil {
		ok = slices.Contains([]string{"", wire.Sandbox, wire.Direct}, x.Place) &&
			slices.Contains([]string{"", wire.Coordinator, wire.Manager}, x.Role) &&
			slices.Contains([]string{"", wire.Claude, wire.OpenAI, wire.Own}, x.Kind) &&
			(x.Kind == "") == (x.Model == "") && (x.Kind != "" || x.Account == "" && x.Effort == "") &&
			len(x.Account) <= 200 && len(x.Model) <= 200 && len(x.Effort) <= 50
	}
	if !ok {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	switch err := s.starts.set(q.Folder, q.Start); {
	case errors.Is(err, errManyStarts):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		fail(w, err)
		return
	}
	s.pushState()
	w.WriteHeader(http.StatusNoContent)
}
