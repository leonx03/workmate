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
	"strings"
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
	may  func(folder string) error // says why nothing changes in a folder now; nil if there is nobody to ask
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
// unless there is nothing newer than a version. An app that does not know what went along
// with a folder would remove its file for it. It gets no trace of those, and then it takes
// its file for the last one that is left.
func (b *noteBook) since(known string, moved bool) wire.AllNotes {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := wire.AllNotes{Notes: []wire.Note{}}
	if len(b.all) > 0 {
		out.N = b.all[len(b.all)-1].N
	}
	if known != fmt.Sprint(out.N) {
		out.Notes, out.New = b.lastOfEach(), true
		if !moved {
			out.Notes = slices.DeleteFunc(out.Notes, func(n wire.Note) bool { return n.Moved != "" })
		}
	}
	return out
}

var errOtherNote = errors.New("this was changed meanwhile; look at it again")

func (b *noteBook) add(c wire.NoteChange) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.may != nil {
		if err := b.may(c.Folder); err != nil {
			return err
		}
	}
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
	return b.keep([]wire.Note{c.Note})
}

// keep numbers versions and writes them down, all or none. The caller holds the lock.
func (b *noteBook) keep(list []wire.Note) error {
	last, lines := int64(0), []byte{}
	if len(b.all) > 0 {
		last = b.all[len(b.all)-1].N
	}
	for i := range list {
		last++
		list[i].N = last
		line, err := json.Marshal(list[i])
		if err != nil {
			return err
		}
		// A line end in front, so that a line that was cut off spoils only itself.
		lines = append(append(append(lines, '\n'), line...), '\n')
	}
	f, err := os.OpenFile(b.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return errors.Join(errStorage, err)
	}
	was, err := f.Stat()
	if err != nil {
		return errors.Join(errStorage, err, f.Close())
	}
	_, err = f.Write(lines)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return errors.Join(errStorage, err, os.Truncate(b.path, was.Size()))
	}
	b.all = append(b.all, list...)
	return nil
}

// inName gives the rest of a name behind that of a folder which it is, or is in. It goes by
// whole parts: "work/shop" is not in "work/sh".
func inName(folder, name string) (rest string, is bool) {
	rest, is = strings.CutPrefix(name, folder)
	return rest, is && (rest == "" || rest[0] == '/')
}

// clash lists what has another text under the new name than under the old one.
func (b *noteBook) clash(from, to string) (out []wire.InWay) {
	list := b.now()
	for _, n := range list {
		if rest, in := inName(from, n.Folder); in {
			n.Folder = to + rest
			if there := notes.Find(list, n); there.N != 0 && !notes.Equal(there, n) {
				out = append(out, wire.InWay{What: wire.WayNote, Kind: n.Kind, Name: n.Name, Folder: n.Folder})
			}
		}
	}
	return out
}

// move gives all notes of a folder, and of those in it, another name. Under the old one
// comes a version that says so. If it stopped halfway, the same once more does the rest.
func (b *noteBook) move(from, to, by string, at int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := slices.DeleteFunc(b.lastOfEach(), func(n wire.Note) bool { return n.Gone })
	list := []wire.Note{}
	for _, n := range now {
		rest, in := inName(from, n.Folder)
		if !in {
			continue
		}
		old := n
		if n.Folder = to + rest; notes.Find(now, n).N == 0 { // else it is there with the same text
			list = append(list, n)
		}
		list = append(list, wire.Note{Kind: old.Kind, Folder: old.Folder, Name: old.Name, Gone: true, Moved: n.Folder, At: at, By: by})
	}
	if len(list) == 0 {
		return nil
	}
	return b.keep(list)
}

var errStorage = errors.New("storage")

func (s *Server) readNotes(w http.ResponseWriter, r *http.Request, _ caller) {
	reply(w, map[string]any{"notes": s.notes.now(), "versions": s.notes.last(versions)})
}

// appNotes gives a computer what counts in one folder, or all notes if it does
// not know the version it names.
func (s *Server) appNotes(w http.ResponseWriter, r *http.Request, _ caller) {
	if q := r.URL.Query(); q.Has("since") {
		reply(w, s.notes.since(q.Get("since"), q.Get("moved") != ""))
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
	n.At, n.By, n.Moved = time.Now().UnixMilli(), c.name, "" // only the server says that it went along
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
