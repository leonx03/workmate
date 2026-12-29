package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// lookTime is how long a computer may take to look on its disk. One that slept
// has to wake up.
const lookTime = 15 * time.Second

// reposTime is that for the list of repositories: GitHub gives a hundred at a time.
var reposTime = 30 * time.Second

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
		// With the name behind it: the new place of a folder is in one that is not held.
		if err := s.moves.at(q.Computer, strings.TrimRight(q.Folder, `/\`)+"/"+q.Name); err != nil {
			refuse(w, err)
			return
		}
		s.askDisk(w, r, q.Computer, wire.Command{Type: wire.Make, Folder: q.Folder, Text: q.Name})
	}
}

// repos passes on which repositories a computer can reach on GitHub, private ones too.
// They are for a person who asks now: nothing of the answer is kept or logged here.
func (s *Server) repos(w http.ResponseWriter, r *http.Request, c caller) {
	q := r.URL.Query()
	switch {
	case !c.mayApprove && !c.isComputer:
		http.Error(w, "on a computer that runs agents, use the Workmate window", http.StatusForbidden)
		return
	case c.isComputer && q.Get("computer") != c.id:
		http.Error(w, "a computer only sees its own list", http.StatusForbidden)
		return
	}
	l := s.linkOf(q.Get("computer"))
	if l == nil {
		off(w)
		return
	}
	if !s.gets(l) {
		http.Error(w, s.tooOld(l), http.StatusConflict)
		return
	}
	s.askDisk(w, r, l.id, wire.Command{Type: wire.Repos, Folder: q.Get("folder"), Text: q.Get("repo")})
}

// gets reports whether an app can begin a session in a repository from GitHub.
func (s *Server) gets(l *link) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return l.hello.Gets
}

func (s *Server) tooOld(l *link) string {
	return "Update Workmate on " + s.called(l.id) + " first."
}

// askDisk sends a command to a computer, and passes the answer on.
func (s *Server) askDisk(w http.ResponseWriter, r *http.Request, computer string, c wire.Command) {
	x, err := s.asksDisk(r.Context(), computer, c)
	if err != nil {
		refuse(w, err)
		return
	}
	reply(w, x)
}

// asksDisk sends it and waits for the answer. The computer itself decides whether it
// may; this only saves it the questions that it would refuse anyway.
func (s *Server) asksDisk(ctx context.Context, computer string, c wire.Command) (wire.Looked, error) {
	off := refusal{http.StatusConflict, "this computer is not reachable"}
	l := s.linkOf(computer)
	if l == nil {
		return wire.Looked{}, off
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
		return wire.Looked{}, refusal{http.StatusBadRequest, "this folder is not in one that Workmate may work in"}
	}
	defer func() {
		s.mu.Lock()
		delete(s.looking, key)
		s.mu.Unlock()
	}()
	l.send(c)
	wait := lookTime
	if c.Type == wire.Repos {
		wait = reposTime
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	select {
	case x := <-answer:
		if x.Problem != "" {
			return wire.Looked{}, refusal{http.StatusBadRequest, x.Problem}
		}
		return x, nil
	case <-l.stop:
		return wire.Looked{}, off
	case <-ctx.Done():
		return wire.Looked{}, refusal{http.StatusGatewayTimeout, "this computer does not answer"}
	}
}

// looked takes the answer of a computer to askDisk.
func (s *Server) looked(w http.ResponseWriter, r *http.Request, c caller) {
	var x wire.Looked
	if !read(w, r, 4<<20, &x) { // a thousand repositories, with what they are about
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
