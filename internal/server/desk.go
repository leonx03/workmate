package server

import (
	"bytes"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

const maxScreen = 2 << 20 // of one picture

// desktops is what the sessions do on the desktop of their computer now, with
// the last picture. It is only in memory: a picture can hold anything.
type desktops struct {
	mu  sync.Mutex
	all map[string]*desktop
}

type desktop struct {
	wire.Desktop
	jpeg []byte
}

// using are the states with a picture.
var using = []string{wire.DeskLive, wire.DeskPaused, wire.DeskStuck, wire.DeskReview}

func (d *desktops) list() map[string]wire.Desktop {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]wire.Desktop{}
	for id, x := range d.all {
		out[id] = x.Desktop
	}
	return out
}

func (s *Server) pushDesk(session string, now wire.Desktop) {
	s.push(sse("desk", map[string]any{"session": session, "desk": now}))
}

// setDesk keeps what a session does now. What is over has no picture any more.
func (s *Server) setDesk(session string, now wire.Desktop) {
	d := &s.desks
	d.mu.Lock()
	old := d.all[session]
	if now.State == "" {
		delete(d.all, session)
		d.mu.Unlock()
		if old != nil {
			s.pushDesk(session, wire.Desktop{})
		}
		return
	}
	x := &desktop{Desktop: now}
	if x.Shot = 0; old != nil && slices.Contains(using, now.State) {
		x.Shot, x.jpeg = old.Shot, old.jpeg
	}
	d.all[session] = x
	now = x.Desktop
	d.mu.Unlock()
	s.pushDesk(session, now)
}

// deskOff forgets what the sessions of a computer did, when it goes away.
func (s *Server) deskOff(computer string) {
	for id := range s.desks.list() {
		if sum, err := s.store.Session(id); err != nil || sum.Computer == computer {
			s.setDesk(id, wire.Desktop{})
		}
	}
}

// watched tells the app whether anybody has a page open, apart from the window
// of that computer itself.
func (s *Server) watched(w http.ResponseWriter, c caller) {
	s.mu.Lock()
	defer s.mu.Unlock()
	any := false
	for x := range s.watchers {
		any = any || x.id != c.id
	}
	reply(w, map[string]bool{"watched": any})
}

// mine returns a session of the computer that asks.
func (s *Server) mine(w http.ResponseWriter, r *http.Request, c caller) (id string, ok bool) {
	sum, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return "", false
	}
	if sum.Computer != c.id {
		http.Error(w, "this session is on another computer", http.StatusForbidden)
		return "", false
	}
	return sum.ID, true
}

// deskNow takes from the app what a session does on the desktop.
func (s *Server) deskNow(w http.ResponseWriter, r *http.Request, c caller) {
	id, ok := s.mine(w, r, c)
	var now wire.Desktop
	if !ok || !read(w, r, 8<<10, &now) {
		return
	}
	if !slices.Contains(append([]string{"", wire.DeskTaken, wire.DeskOver, wire.DeskEnded}, using...), now.State) {
		http.Error(w, "unknown state", http.StatusBadRequest)
		return
	}
	now.Program, now.Task, now.Now = clip(now.Program, 100), clip(now.Task, 300), clip(now.Now, 300)
	s.setDesk(id, now)
	s.watched(w, c)
}

// screen takes one picture from the app, in place of the last one.
func (s *Server) screen(w http.ResponseWriter, r *http.Request, c caller) {
	id, ok := s.mine(w, r, c)
	if !ok {
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxScreen))
	if err != nil || !bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}) {
		http.Error(w, "this is not a picture", http.StatusBadRequest)
		return
	}
	d := &s.desks
	d.mu.Lock()
	x := d.all[id]
	if x == nil || !slices.Contains(using, x.State) {
		d.mu.Unlock()
		http.Error(w, "this session does not use the desktop", http.StatusConflict)
		return
	}
	// Never the number of another picture, so that a page does not keep an old one.
	x.jpeg, x.Shot = b, max(x.Shot+1, time.Now().UnixMilli())
	now := x.Desktop
	d.mu.Unlock()
	s.pushDesk(id, now)
	s.watched(w, c)
}

// showScreen gives the last picture to a page.
func (s *Server) showScreen(w http.ResponseWriter, r *http.Request, _ caller) {
	s.desks.mu.Lock()
	var b []byte
	if x := s.desks.all[r.PathValue("id")]; x != nil {
		b = x.jpeg
	}
	s.desks.mu.Unlock()
	if b == nil {
		http.Error(w, "there is no picture", http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	h.Set("Cache-Control", "no-store")
	w.Write(b)
}

// deskWord passes on what a person wants with the desktop. Everybody can stop
// it; the rest lets an agent go on, so that is for who may approve.
func (s *Server) deskWord(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct{ Do string }
	if !read(w, r, 1<<10, &q) {
		return
	}
	switch q.Do {
	case wire.DeskStop:
	case wire.DeskResume, wire.DeskSkip, wire.DeskTake:
		if !c.mayApprove {
			http.Error(w, "a computer that runs agents cannot do this; use a phone", http.StatusForbidden)
			return
		}
	default:
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	sum, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	l := s.linkOf(sum.Computer)
	if l == nil {
		off(w)
		return
	}
	l.send(wire.Command{Type: wire.UseDesk, Session: sum.ID, Text: q.Do})
	w.WriteHeader(http.StatusNoContent)
}

// Desktops tells what the sessions do on the desktop now.
func (s *Server) Desktops() map[string]wire.Desktop { return s.desks.list() }
