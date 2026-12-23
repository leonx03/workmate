package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/notes"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	maxNote  = 1 << 20 // of a request; the text itself has a lower limit
	versions = 50      // that the page gets to choose from
)

// noteBook is every version of every note, one line each, only ever added to.
type noteBook struct {
	path string
	mu   sync.Mutex
	all  []wire.Note
}

func openNotes(path string) (*noteBook, error) {
	b := &noteBook{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	} else if err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(nil, len(data)+1)
	for sc.Scan() {
		var n wire.Note
		if json.Unmarshal(sc.Bytes(), &n) == nil && n.N > 0 {
			b.all = append(b.all, n)
		}
	}
	return b, sc.Err()
}

// now lists the notes as they are, in the order in which they were first made.
func (b *noteBook) now() []wire.Note {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.DeleteFunc(b.lastOfEach(), func(n wire.Note) bool { return n.Gone })
}

// lastOfEach also has the notes that were removed, as such. The caller holds
// the lock.
func (b *noteBook) lastOfEach() []wire.Note {
	out := []wire.Note{}
	for _, n := range b.all {
		if i := slices.IndexFunc(out, func(x wire.Note) bool { return notes.Same(x, n) }); i >= 0 {
			out[i] = n
		} else {
			out = append(out, n)
		}
	}
	return out
}

// titles is the same without the texts.
func (b *noteBook) titles() []wire.Note {
	list := b.now()
	for i := range list {
		list[i].Text, list[i].Files = "", nil
	}
	return list
}

// last lists the last versions, the newest first.
func (b *noteBook) last(n int) []wire.Note {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := slices.Clone(b.all[max(len(b.all)-n, 0):])
	slices.Reverse(out)
	return out
}

// since gives the last version of every note, also of those that were removed,
// unless there is nothing newer than a version.
func (b *noteBook) since(known string) wire.AllNotes {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := wire.AllNotes{Notes: []wire.Note{}}
	if len(b.all) > 0 {
		out.N = b.all[len(b.all)-1].N
	}
	if known != fmt.Sprint(out.N) {
		out.Notes, out.New = b.lastOfEach(), true
	}
	return out
}

var errOtherNote = errors.New("this was changed meanwhile; look at it again")

func (b *noteBook) add(c wire.NoteChange) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := slices.DeleteFunc(b.lastOfEach(), func(n wire.Note) bool { return n.Gone })
	was := notes.Find(list, c.Note)
	if was.N != c.Was || c.Gone && was.N == 0 {
		return errOtherNote
	}
	if was.N == 0 {
		if err := notes.Room(list, c.Note); err != nil {
			return err
		}
	}
	c.N = 1
	if len(b.all) > 0 {
		c.N = b.all[len(b.all)-1].N + 1
	}
	line, err := json.Marshal(c.Note)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(b.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return errors.Join(errStorage, err)
	}
	// A line end in front, so that a line that was cut off spoils only itself.
	_, err = f.Write(append(append([]byte{'\n'}, line...), '\n'))
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return errors.Join(errStorage, err)
	}
	b.all = append(b.all, c.Note)
	return nil
}

var errStorage = errors.New("storage")

func (s *Server) readNotes(w http.ResponseWriter, r *http.Request, _ caller) {
	reply(w, map[string]any{"notes": s.notes.now(), "versions": s.notes.last(versions)})
}

// appNotes gives a computer what counts in one folder, or all notes if it does
// not know the version it names.
func (s *Server) appNotes(w http.ResponseWriter, r *http.Request, _ caller) {
	if q := r.URL.Query(); q.Has("since") {
		reply(w, s.notes.since(q.Get("since")))
		return
	}
	reply(w, notes.For(s.notes.now(), r.URL.Query().Get("folder")))
}

// writeNote keeps a new version. It comes from a person: on a phone, in the
// window of the app, or by approving what an agent proposed.
func (s *Server) writeNote(w http.ResponseWriter, r *http.Request, c caller) {
	// The app signs with its key. Whoever comes from its computer without that
	// key can be an agent.
	if !c.mayApprove && !c.isComputer {
		http.Error(w, "on a computer that runs agents, use the Workmate window", http.StatusForbidden)
		return
	}
	var q wire.NoteChange
	if !read(w, r, maxNote, &q) {
		return
	}
	n, err := notes.Tidy(q.Note)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	n.At, n.By = time.Now().UnixMilli(), c.name
	switch err := s.notes.add(wire.NoteChange{Note: n, Was: q.Was}); {
	case errors.Is(err, errStorage):
		fail(w, err)
		return
	case err != nil:
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	s.pushState()
	reply(w, map[string]bool{"ok": true})
}
