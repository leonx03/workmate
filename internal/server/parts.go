package server

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A file that a person adds to a message has no limit of Workmate. It comes in parts, so
// that neither the page nor the server holds more of it than one buffer, and it goes on where
// it was after a connection that broke. Its parts wait as a file without a message does, and
// go with a new start of the server.

const (
	quietTime = time.Minute // in which at least something of a part or a download has to go
	stretch   = 16 << 20    // of a part, before the disk is looked at again
)

const errNoPart = errFile("this file is not on the server any more; send it again")

// errPlace says that a part does not begin where the file ends now.
var errPlace = errors.New("this part does not begin where the file ends")

// coming is a file that is not whole yet.
type coming struct {
	file wire.File  // its At, under files.mu, is when something came last
	mu   sync.Mutex // held while something comes in; for the two below
	got  int64
	gone bool

	side sync.Mutex
	stop func() // ends the request that brings something now
}

// take waits until nobody else brings something. A request on a connection that broke can
// hang for long, and the page is here again already, so that one ends.
func (p *coming) take() {
	p.side.Lock()
	if p.stop != nil {
		p.stop()
	}
	p.side.Unlock()
	p.mu.Lock()
}

func (p *coming) stops(f func()) {
	p.side.Lock()
	p.stop = f
	p.side.Unlock()
}

// begin makes room for a file of this size.
func (f *files) begin(device, by, name string, size int64) (*coming, error) {
	if size < 0 {
		return nil, errFile("say how large the file is")
	}
	p := &coming{file: wire.File{ID: store.NewID(), Name: tidyName(name), Size: size, At: time.Now().UnixMilli(), By: by, Device: device}}
	if err := goodName(p.file.Name); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := store.Fits(f.disk, f.dir, size); err != nil {
		return nil, err
	}
	out, err := os.OpenFile(filepath.Join(f.dir, p.file.ID), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	if f.parts == nil {
		f.parts = map[string]*coming{}
	}
	f.parts[p.file.ID] = p
	return p, nil
}

// part finds one of this device.
func (f *files) part(device, id string) (*coming, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p := f.parts[id]; p != nil && p.file.Device == device {
		return p, nil
	}
	return nil, errNoPart
}

// stays keeps all that a device brings for one message, as long as something of it comes in.
func (f *files) stays(device string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now().UnixMilli()
	for _, p := range f.parts {
		if p.file.Device == device {
			p.file.At = now
		}
	}
	for i := range f.list { // not on disk: these do not outlive this start
		if f.list[i].Session == "" && f.list[i].Device == device {
			f.list[i].At = now
		}
	}
}

// more adds what comes in to a file, from the byte that it is at. What came before a
// connection broke counts. Only for who took the part.
func (f *files) more(p *coming, at int64, from io.Reader) error {
	switch {
	case p.gone:
		return errNoPart
	case at != p.got:
		return errPlace
	}
	out, err := os.OpenFile(filepath.Join(f.dir, p.file.ID), os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := out.Seek(p.got, io.SeekStart); err != nil {
		return err
	}
	for {
		left := p.file.Size - p.got
		if err := store.Fits(f.disk, f.dir, min(left, stretch)); err != nil {
			return err
		}
		n, err := io.CopyN(out, from, min(left+1, stretch))
		if n > left {
			return errFile("this file grew while it was sent; send it again")
		}
		if n > 0 {
			if err := out.Sync(); err != nil { // also so that it does not pile up in memory
				return err
			}
			p.got += n
			f.stays(p.file.Device)
		}
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// whole lets a file that has all its parts wait for its message.
func (f *files) whole(p *coming) error {
	kind, err := f.typeOf(p.file.ID)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	x := p.file
	x.Type, x.At = kind, time.Now().UnixMilli()
	if err := f.save(append(slices.Clone(f.list), x)); err != nil {
		return err
	}
	delete(f.parts, x.ID)
	p.gone = true
	return nil
}

// away removes what there is of a file. Only for who took the part.
func (f *files) away(p *coming) {
	f.mu.Lock()
	delete(f.parts, p.file.ID)
	f.mu.Unlock()
	if !p.gone {
		p.gone = true
		f.wipe([]string{p.file.ID})
	}
}

// oldParts removes those of which nothing came for too long.
func (f *files) oldParts() {
	f.mu.Lock()
	var old []*coming
	for _, p := range f.parts {
		if time.Since(time.UnixMilli(p.file.At)) > waitTime {
			old = append(old, p)
		}
	}
	f.mu.Unlock()
	for _, p := range old {
		p.take()
		f.away(p)
		p.mu.Unlock()
	}
}

// anyFiles says who adds files without a limit: a person, on a phone or in the window. A
// browser beside agents can be used by one of them.
func anyFiles(c caller) bool { return c.mayApprove || c.isComputer }

func (s *Server) partFails(w http.ResponseWriter, err error) {
	var short *store.Short
	var bad errFile
	switch {
	case errors.As(err, &short):
		http.Error(w, "the disk with the data of Workmate "+short.Error(), http.StatusInsufficientStorage)
	case errors.Is(err, errNoPart):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, errPlace):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.As(err, &bad):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		fail(w, err)
	}
}

func (s *Server) beginPart(w http.ResponseWriter, r *http.Request, c caller) {
	if !anyFiles(c) {
		http.Error(w, "on a computer that runs agents, use the Workmate window", http.StatusForbidden)
		return
	}
	size, err := strconv.ParseInt(r.URL.Query().Get("size"), 10, 64)
	if err != nil {
		size = -1
	}
	p, err := s.added.begin(c.id, c.name, r.URL.Query().Get("name"), size)
	if err != nil {
		s.partFails(w, err)
		return
	}
	s.later(waitTime+time.Second, s.added.old)
	reply(w, wire.Part{ID: p.file.ID})
}

// addPart takes the next part of a file.
func (s *Server) addPart(w http.ResponseWriter, r *http.Request, c caller) {
	at, err := strconv.ParseInt(r.URL.Query().Get("at"), 10, 64)
	if err != nil {
		http.Error(w, "say where this part begins", http.StatusBadRequest)
		return
	}
	p, err := s.added.part(c.id, r.PathValue("id"))
	if err != nil {
		s.partFails(w, err)
		return
	}
	p.take()
	defer p.mu.Unlock()
	rc := http.NewResponseController(w)
	p.stops(func() { rc.SetReadDeadline(time.Now()) })
	in := &steady{Reader: r.Body, more: func() { rc.SetReadDeadline(time.Now().Add(quietTime)) }}
	err = s.added.more(p, at, in)
	p.stops(nil)
	done := err == nil && p.got == p.file.Size
	if done {
		err = s.added.whole(p)
	}
	var bad errFile
	switch {
	case err == nil:
		s.later(waitTime+time.Second, s.added.old)
		reply(w, wire.Part{ID: p.file.ID, Got: p.got, Done: done})
	case in.broke: // most often nobody hears this; the page asks how far it came
		http.Error(w, "the connection broke", http.StatusRequestTimeout)
	case errors.Is(err, errPlace):
		s.partFails(w, err)
	default: // nothing can come of it, and its room is needed
		if !errors.As(err, &bad) {
			log.Printf("a file that was on its way is gone: %v", err)
		}
		s.added.away(p)
		s.partFails(w, err)
	}
}

// partAt says how far a file is, also when the answer to its last part got lost.
func (s *Server) partAt(w http.ResponseWriter, r *http.Request, c caller) {
	if p, err := s.added.part(c.id, r.PathValue("id")); err == nil {
		p.take()
		now, gone := wire.Part{ID: p.file.ID, Got: p.got}, p.gone
		p.mu.Unlock()
		if !gone {
			reply(w, now)
			return
		}
	}
	x, ok := s.added.get(r.PathValue("id"))
	if !ok || x.Session != "" || x.Device != c.id {
		s.partFails(w, errNoPart)
		return
	}
	s.added.stays(c.id)
	reply(w, wire.Part{ID: x.ID, Got: x.Size, Done: true})
}

// dropPart is for a person who does not want to send a file any more.
func (s *Server) dropPart(w http.ResponseWriter, r *http.Request, c caller) {
	id := r.PathValue("id")
	if p, err := s.added.part(c.id, id); err == nil {
		p.take()
		s.added.away(p)
		p.mu.Unlock()
	}
	// It can have become whole just now. One that is in a message stays.
	if err := s.added.drop(func(x wire.File) bool { return x.ID == id && x.Session == "" && x.Device == c.id }); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// steady calls more before each read, so that a time limit is about silence and not about
// the whole. It remembers whether reading failed.
type steady struct {
	io.Reader
	more  func()
	broke bool
}

func (s *steady) Read(b []byte) (int, error) {
	s.more()
	n, err := s.Reader.Read(b)
	s.broke = s.broke || err != nil && err != io.EOF
	return n, err
}

// chosen looks up the files that a device names for a message in a session: those that it
// brought, and those that the session has already, from a message that was taken back.
// fresh are the ones that it brought.
func (f *files) chosen(c caller, session string, ids []string) (all, fresh []wire.File, err error) {
	if len(ids) > wire.MostAdded && !anyFiles(c) {
		return nil, nil, errFile(fmt.Sprintf("too many files; at most %d in one message", wire.MostAdded))
	}
	seen := map[string]bool{}
	for _, id := range ids {
		x, ok := f.get(id)
		waits := x.Session == "" && x.Device == c.id
		if !ok || seen[id] || !waits && (session == "" || x.Session != session) {
			return nil, nil, errNoFile
		}
		seen[id] = true
		if all = append(all, x); waits {
			fresh = append(fresh, x)
		}
	}
	return all, fresh, nil
}
