package server

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// starts is what a new session begins with in each folder. It fills in the page,
// and its account also counts for a session that another one starts. Who may
// work where is up to the rights, for every session again.
type starts struct {
	path string
	mu   sync.Mutex
	all  map[string]wire.Start     // by the name of the folder, as in rights.Name
	may  func(folder string) error // says why nothing changes in a folder now; nil if there is nobody to ask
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
	if err := json.Unmarshal(b, &s.all); err != nil {
		return nil, err
	}
	for name, x := range s.all {
		s.all[name] = apart(x)
	}
	return s, nil
}

// apart takes the account out of a start from before it went by itself. An own
// model keeps it: that is the server it is on.
func apart(x wire.Start) wire.Start {
	if x.Account != "" && x.Kind != wire.Own {
		if x.Seat == nil {
			x.Seat = &wire.Seat{Kind: x.Kind, Name: x.Account}
		}
		x.Account = ""
	}
	return x
}

// seat is the account of the nearest folder that has a choice for it: this one,
// or one around it. Automatic is a choice too.
func (s *starts) seat(folder string) (wire.Seat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if x := s.all[folder].Seat; x != nil {
			return *x, true
		}
		i := strings.LastIndexByte(folder, '/')
		if i < 0 {
			return wire.Seat{}, false
		}
		folder = folder[:i]
	}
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
	if s.may != nil {
		if err := s.may(folder); err != nil {
			return err
		}
	}
	all := maps.Clone(s.all)
	if to == nil {
		delete(all, folder)
	} else if all[folder] = *to; len(all) > maxStarts {
		return errManyStarts
	}
	return s.keep(all)
}

// keep writes them down. The caller holds the lock.
func (s *starts) keep(all map[string]wire.Start) error {
	b, err := json.Marshal(all)
	if err == nil {
		err = store.WriteFile(s.path, b)
	}
	if err == nil {
		s.all = all
	}
	return err
}

// clash lists the folders where new sessions begin with something else under the new name
// than under the old one, but for what stays.
func (s *starts) clash(from, to string, stay *had) (out []wire.InWay) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range slices.Sorted(maps.Keys(s.all)) {
		rest, in := inName(from, name)
		if is, both := stay.has(startKey(rest)); in && (!is || both) {
			if x, there := s.all[to+rest]; there && !reflect.DeepEqual(x, s.all[name]) {
				out = append(out, wire.InWay{What: wire.WayStart, Folder: to + rest})
			}
		}
	}
	return out
}

// move gives what a folder begins with another name, with that of the folders in it. For what
// stays see noteBook.move.
func (s *starts) move(from, to string, stay *had) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, moved := map[string]wire.Start{}, map[string]wire.Start{}
	for name, x := range s.all {
		rest, in := inName(from, name)
		is, both := stay.has(startKey(rest))
		if in && (!is || both) {
			moved[to+rest] = x
		}
		if !in || is {
			all[name] = x
		}
	}
	if len(moved) == 0 {
		return nil
	}
	maps.Copy(all, moved)
	return s.keep(all)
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
			slices.Contains([]string{"", wire.Coordinator, wire.Lead}, x.Role) &&
			slices.Contains([]string{"", wire.Claude, wire.OpenAI, wire.Own}, x.Kind) &&
			(x.Kind == "") == (x.Model == "") && (x.Kind != "" || x.Account == "" && x.Effort == "") &&
			len(x.Account) <= 200 && len(x.Model) <= 200 && len(x.Effort) <= 50 &&
			(x.Seat == nil || known(*x.Seat))
	}
	if !ok {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	if q.Start != nil {
		if q.Start.Account != "" && q.Start.Kind != wire.Own {
			q.Start.Seat = nil // a page from before: a person chose this now, and the seat is what was there
		}
		*q.Start = apart(*q.Start)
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

// known reports whether a choice of account can be one. Whether that account is
// there, and may do the work, is looked up for each session.
func known(x wire.Seat) bool {
	return x == wire.Seat{} || (x.Kind == wire.Claude || x.Kind == wire.OpenAI) && x.Name != "" && len(x.Name) <= 200
}

// setSeat sets the account for new sessions on the computer that asks. Only its
// own app can: nobody else, also not a phone, has a way to name a computer here.
func (s *Server) setSeat(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.Seat
	if !read(w, r, 4<<10, &q) {
		return
	}
	if !known(q) {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	if err := s.devices.setSeat(c.id, q); err != nil {
		fail(w, err)
		return
	}
	s.pushState()
	w.WriteHeader(http.StatusNoContent)
}
