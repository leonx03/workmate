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
	was map[string]waited // of a connection that broke; the app says it again with the next one
}

// waited is a desktop that waited for a person, and the step at which that began.
type waited struct {
	state string
	seq   int64
}

type desktop struct {
	wire.Desktop
	jpeg []byte
	by   *link // it came with, of the computer
	seq  int64 // the last step of the session when this began to wait for a person, or 0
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

// waits gives the desktops that wait for a person, each with the step at which that began.
func (d *desktops) waits() map[string]int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]int64{}
	for id, x := range d.all {
		if x.seq > 0 {
			out[id] = x.seq
		}
	}
	return out
}

func (s *Server) pushDesk(session string, now wire.Desktop) {
	s.push(sse("desk", map[string]any{"session": session, "desk": now}))
}

// forget is for a session that is deleted, also while its computer is off.
func (d *desktops) forget(session string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.was, session)
}

// setDesk keeps what a session does now. What is over has no picture any more.
// Without a connection of its computer it takes nothing: that comes too late,
// and nobody would take it away again.
func (s *Server) setDesk(computer, session string, now wire.Desktop) bool {
	d := &s.desks
	d.mu.Lock()
	by := s.linkOf(computer) // with the lock held, so that deskOff comes before or after
	if by == nil {
		d.mu.Unlock()
		return false
	}
	old, before := d.all[session], d.was[session]
	delete(d.was, session)
	if now.State == "" {
		delete(d.all, session)
		d.mu.Unlock()
		if old != nil {
			s.pushDesk(session, wire.Desktop{})
			if old.seq > 0 {
				s.pushRow(session)
			}
		}
		return true
	}
	x := &desktop{Desktop: now, by: by}
	if x.Shot = 0; old != nil && slices.Contains(using, now.State) {
		x.Shot, x.jpeg = old.Shot, old.jpeg
	}
	if now.State == wire.DeskStuck || now.State == wire.DeskReview || now.State == wire.DeskPaused && now.Asks {
		// A step that is called off while it waits is still the same wait.
		same := func(state string, seq int64) bool {
			return seq > 0 && (state == now.State || now.State == wire.DeskPaused)
		}
		if sum, err := s.store.Session(session); err == nil {
			x.seq = sum.Last
			if same(before.state, before.seq) && before.seq > sum.Ended { // the same turn still waits for it
				x.seq = before.seq
			}
		}
		if old != nil && same(old.State, old.seq) {
			x.seq = old.seq
		}
	}
	d.all[session] = x
	now = x.Desktop
	d.mu.Unlock()
	s.pushDesk(session, now)
	if x.seq > 0 || old != nil && old.seq > 0 {
		s.pushRow(session)
	}
	return true
}

// deskOff forgets what came with an earlier connection of a computer, when that
// goes away or another one takes its place.
func (s *Server) deskOff(computer string) {
	for id := range s.desks.list() {
		if sum, err := s.store.Session(id); err == nil && sum.Computer != computer {
			continue
		}
		s.desks.mu.Lock()
		x := s.desks.all[id]
		gone := x != nil && x.by != s.linkOf(computer)
		if gone {
			delete(s.desks.all, id)
			if x.seq > 0 {
				s.desks.was[id] = waited{x.State, x.seq}
			}
		}
		s.desks.mu.Unlock()
		if gone {
			s.pushDesk(id, wire.Desktop{})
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
	if !s.setDesk(c.id, id, now) {
		off(w)
		return
	}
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
	if l := s.linkOf(c.id); l == nil || x != nil && x.by != l {
		d.mu.Unlock()
		off(w)
		return
	}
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

// showScreen gives the last picture to a page, on a device that may approve. A
// picture can hold anything, and a computer that runs agents has agents. In the window
// of that computer nobody needs it: who sits there sees the screen.
func (s *Server) showScreen(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove || c.person {
		http.Error(w, "only a device that may approve sees this screen; use a phone", http.StatusForbidden)
		return
	}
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
// it; the rest lets an agent go on, so that is for who may approve. The window is on
// that desktop itself, so an agent with the mouse could press it there.
func (s *Server) deskWord(w http.ResponseWriter, r *http.Request, c caller) {
	var q struct{ Do string }
	if !read(w, r, 1<<10, &q) {
		return
	}
	switch q.Do {
	case wire.DeskStop:
	case wire.DeskResume, wire.DeskSkip, wire.DeskTake:
		if !c.mayApprove || c.person {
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
