package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/notes"
	"github.com/leonx03/workmate/internal/store"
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

// goneAlong is the line of a note that went along with its folder: what stands under the old
// name. It is not a note at the top, so an earlier server, which would take it for one that
// was removed, skips it and still has the note under both names.
type goneAlong struct {
	Went *wire.Note `json:"went,omitempty"`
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
		var x struct {
			wire.Note
			goneAlong
		}
		if json.Unmarshal(sc.Bytes(), &x) != nil {
			continue
		}
		if x.Went != nil {
			x.Note = *x.Went
		}
		if x.N > 0 {
			b.all = append(b.all, x.Note)
		}
	}
	return b, sc.Err()
}

// newest is the highest number of a version, or 0. The caller holds the lock.
func (b *noteBook) newest() (n int64) {
	for _, x := range b.all {
		n = max(n, x.N)
	}
	return n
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

// last lists the last versions, the newest first. The two that a move of a folder writes for a note are
// not in it: nobody wrote those, and the text is that of the version before.
func (b *noteBook) last(n int) []wire.Note {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []wire.Note{}
	for i := len(b.all) - 1; i >= 0 && len(out) < n; i-- {
		x := b.all[i]
		if x.Moved == "" {
			out = append(out, x)
		} else if i > 0 && b.all[i-1].Kind == x.Kind && b.all[i-1].Name == x.Name && b.all[i-1].Folder == x.Moved {
			i-- // keep wrote that one with it
		}
	}
	return out
}

// since gives the last version of every note, also of those that were removed,
// unless there is nothing newer than a version. An app that does not know what went along
// with a folder would remove its file for it. It gets no trace of those, and then it takes
// its file for the last one that is left.
//
// Went is how many of those an app has that does know them, or nothing if it did not say.
// After an earlier server, which skips them, it can have the last number without them.
func (b *noteBook) since(known string, moved bool, went string) wire.AllNotes {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := wire.AllNotes{N: b.newest(), Notes: []wire.Note{}}
	list := b.lastOfEach()
	left := slices.DeleteFunc(slices.Clone(list), func(n wire.Note) bool { return n.Moved != "" })
	if !moved {
		list = left
	}
	if known != fmt.Sprint(out.N) || moved && went != "" && went != fmt.Sprint(len(list)-len(left)) {
		out.Notes, out.New = list, true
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
//
// What says that a note went along comes right behind its version under the new name, and has
// the lower number of the two. An earlier server goes on from the last number that it sees,
// so it gives none of these away again.
func (b *noteBook) keep(list []wire.Note) error {
	last, lines := b.newest(), []byte{}
	for i := range list {
		if list[i].N = last + int64(i) + 1; list[i].Moved != "" {
			list[i].N, list[i-1].N = list[i-1].N, list[i].N
		}
	}
	for i := range list {
		var row any = list[i]
		if list[i].Moved != "" {
			row = goneAlong{&list[i]}
		}
		line, err := json.Marshal(row)
		if err != nil {
			return err
		}
		// A line end in front, so that a line that was cut off spoils only itself.
		lines = append(append(append(lines, '\n'), line...), '\n')
	}
	f, err := store.OpenToWrite(b.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND)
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

// clash lists what has another text under the new name than under the old one, but for what stays.
func (b *noteBook) clash(from, to string, stay *had) (out []wire.InWay) {
	list := b.now()
	for _, n := range list {
		rest, in := inName(from, n.Folder)
		if is, both := stay.has(noteKey(n, rest)); in && (!is || both) {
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
//
// A folder is only held if no text differs. But an earlier server that ran in between has
// each note under both names, and somebody can have changed one there. Then both stay as
// they are: no text goes without a person who saw it.
//
// If this puts an earlier one back, what was under this name before that one stays. What both names
// had then, both get.
func (b *noteBook) move(from, to string, stay *had, by string, at int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := slices.DeleteFunc(b.lastOfEach(), func(n wire.Note) bool { return n.Gone })
	list := []wire.Note{}
	for _, n := range now {
		rest, in := inName(from, n.Folder)
		is, both := stay.has(noteKey(n, rest))
		if !in || is && !both {
			continue
		}
		old := n
		n.Folder = to + rest
		if there := notes.Find(now, n); there.N != 0 {
			if !notes.Equal(there, n) {
				log.Printf("a folder got the name %s, and a %s there has another text than the one that was in %s. Both stay, each under its own name. The one of %s counts in the folder now", to, n.Kind, from, to)
				continue
			}
			n = there
		}
		if is {
			if n.N == old.N { // else it is there already
				list = append(list, n)
			}
			continue
		}
		list = append(list, n, wire.Note{Kind: old.Kind, Folder: old.Folder, Name: old.Name, Gone: true, Moved: n.Folder, At: at, By: by})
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
		reply(w, s.notes.since(q.Get("since"), q.Get("moved") != "", q.Get("went")))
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
