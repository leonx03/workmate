package server

import (
	"context"
	"net/http"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// lookTime is how long a computer may take to look on its disk. One that slept
// has to wake up.
const lookTime = 15 * time.Second

// look tells which folders are in a folder on a computer, and what else the page
// of it asks.
func (s *Server) look(w http.ResponseWriter, r *http.Request, _ caller) {
	q := r.URL.Query()
	c := wire.Command{Type: wire.Look, Folder: q.Get("folder")}
	if about := q.Get("about"); about == wire.AskGitHub || about == wire.AskUnsent {
		c.Text = about
	}
	s.askDisk(w, r, q.Get("computer"), c)
}

// makeFolder makes a folder in another one.
func (s *Server) makeFolder(w http.ResponseWriter, r *http.Request, _ caller) {
	var q struct{ Computer, Folder, Name string }
	if read(w, r, 8<<10, &q) {
		s.askDisk(w, r, q.Computer, wire.Command{Type: wire.Make, Folder: q.Folder, Text: q.Name})
	}
}

// askDisk sends a command to a computer and waits for the answer. The computer
// itself decides whether it may; this only saves it the questions that it would
// refuse anyway.
func (s *Server) askDisk(w http.ResponseWriter, r *http.Request, computer string, c wire.Command) {
	l := s.linkOf(computer)
	if l == nil {
		off(w)
		return
	}
	c.ID = store.NewID()
	key, answer := computer+" "+c.ID, make(chan wire.Looked, 1)
	s.mu.Lock()
	known := l.hello.Looks && rights.Around(l.hello.Rights, c.Folder) != nil
	if known {
		s.looking[key] = answer
	}
	s.mu.Unlock()
	if !known {
		http.Error(w, "this folder is not in one that Workmate may work in", http.StatusBadRequest)
		return
	}
	defer func() {
		s.mu.Lock()
		delete(s.looking, key)
		s.mu.Unlock()
	}()
	l.send(c)
	ctx, cancel := context.WithTimeout(r.Context(), lookTime)
	defer cancel()
	select {
	case x := <-answer:
		if x.Problem != "" {
			http.Error(w, x.Problem, http.StatusBadRequest)
			return
		}
		reply(w, x)
	case <-l.stop:
		off(w)
	case <-ctx.Done():
		http.Error(w, "this computer does not answer", http.StatusGatewayTimeout)
	}
}

// looked takes the answer of a computer to askDisk.
func (s *Server) looked(w http.ResponseWriter, r *http.Request, c caller) {
	var x wire.Looked
	if !read(w, r, 1<<20, &x) {
		return
	}
	s.mu.Lock()
	answer := s.looking[c.id+" "+x.ID]
	delete(s.looking, c.id+" "+x.ID)
	s.mu.Unlock()
	if answer != nil {
		answer <- x
	}
	w.WriteHeader(http.StatusNoContent)
}
