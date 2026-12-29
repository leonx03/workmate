package server

import (
	"net/http"
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// Administrator rights on a computer with Windows. The app there decides and keeps how
// it is; the server only passes on what a person wants, and shows what the app says.

// adminNow takes from the app how it is there.
func (s *Server) adminNow(w http.ResponseWriter, r *http.Request, c caller) {
	var now *wire.Admin
	if !read(w, r, 256<<10, &now) {
		return
	}
	if now != nil {
		now.Never, now.Problem = clip(now.Never, 500), clip(now.Problem, 500)
	}
	s.mu.Lock()
	if l := s.computers[c.id]; l != nil {
		l.hello.Admin = now
	}
	s.mu.Unlock()
	s.pushState()
	w.WriteHeader(http.StatusNoContent)
}

// adminWord passes on what a person wants. Everybody can switch it off. On is for a
// device of a person: an agent could otherwise give itself these rights. The window of
// the computer itself has a way of its own, that knows whether an agent has the mouse.
func (s *Server) adminWord(w http.ResponseWriter, r *http.Request, c caller) {
	var q wire.AdminWord
	if !read(w, r, 1<<10, &q) {
		return
	}
	switch q.Do {
	case wire.AdminTurnOff, wire.AdminNone:
		q.Minutes = 0
	case wire.AdminTurnOn:
		if !c.mayApprove || c.person {
			http.Error(w, "a computer that runs agents cannot switch Admin on from here; use a phone, or the Workmate window of the computer that it is for", http.StatusForbidden)
			return
		}
		if !slices.Contains(wire.AdminMinutes, q.Minutes) {
			http.Error(w, "Admin cannot be on for that long", http.StatusBadRequest)
			return
		}
	default:
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	pc := r.PathValue("id")
	if q.Session != "" {
		sum, err := s.store.Session(q.Session)
		if err != nil {
			fail(w, err)
			return
		}
		if sum.Computer != pc || sum.Archived {
			http.Error(w, "this session is not at work on that computer", http.StatusBadRequest)
			return
		}
	}
	l := s.linkOf(pc)
	if l == nil {
		off(w)
		return
	}
	s.mu.Lock()
	now := l.hello.Admin
	s.mu.Unlock()
	switch {
	case now == nil:
		http.Error(w, "that computer cannot give administrator rights: it has no Windows, or its Workmate has to be updated", http.StatusBadRequest)
		return
	case q.Do == wire.AdminTurnOn && !now.Ready:
		http.Error(w, "the first time is at the computer itself: switch Admin on there, in the Workmate window, and choose Yes when Windows asks", http.StatusConflict)
		return
	}
	l.send(wire.Command{Type: wire.UseAdmin, Session: q.Session, Text: q.Do, Minutes: q.Minutes, By: c.name})
	w.WriteHeader(http.StatusNoContent)
}

// adminDrop lets a session that is put away not keep it.
func (s *Server) adminDrop(l *link, session string) {
	if l == nil {
		return
	}
	s.mu.Lock()
	knows := l.hello.Admin != nil
	s.mu.Unlock()
	if knows {
		l.send(wire.Command{Type: wire.UseAdmin, Session: session, Text: wire.AdminDrop})
	}
}

// adminLinked does the same for what was put away while the computer was off.
func (s *Server) adminLinked(l *link) {
	s.mu.Lock()
	ids := []string{}
	if l.hello.Admin != nil {
		for id := range l.hello.Admin.Sessions {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		if sum, err := s.store.Session(id); err != nil || sum.Archived {
			s.adminDrop(l, id)
		}
	}
}
