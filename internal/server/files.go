package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	maxFile  = 100 << 20 // of one shared file
	maxFiles = 10 << 30  // of all of them together
	fileTime = 10 * time.Minute
)

// files are the shared files of all folders: a list, and each file under a
// name of its own.
type files struct {
	dir  string
	mu   sync.Mutex
	list []wire.File
}

func openFiles(dir string) (*files, error) {
	f := &files{dir: dir}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, "list.json"))
	if err == nil {
		err = json.Unmarshal(b, &f.list)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	// What a crash left behind has no place in the list.
	there, err := os.ReadDir(dir)
	for _, e := range there {
		if e.Name() != "list.json" && !slices.ContainsFunc(f.list, func(x wire.File) bool { return x.ID == e.Name() }) {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	return f, err
}

func (f *files) all() []wire.File {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]wire.File{}, f.list...)
}

func (f *files) get(id string) (wire.File, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := slices.IndexFunc(f.list, func(x wire.File) bool { return x.ID == id }); i >= 0 {
		return f.list[i], true
	}
	return wire.File{}, false
}

func (f *files) save(list []wire.File) error {
	b, err := json.Marshal(list)
	if err == nil {
		err = store.WriteFile(filepath.Join(f.dir, "list.json"), b)
	}
	if err == nil {
		f.list = list
	}
	return err
}

// errFile is what the one who shares a file did wrong.
type errFile string

func (e errFile) Error() string { return string(e) }

// goodName keeps to what every system takes as the name of a file.
func goodName(name string) error {
	bad := strings.ContainsFunc(name, func(r rune) bool { return strings.ContainsRune(`/\:*?"<>|`, r) || !unicode.IsPrint(r) })
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	device := slices.Contains([]string{"CON", "PRN", "AUX", "NUL"}, stem) || len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT"))
	if name == "" || len(name) > 200 || bad || device || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") || strings.TrimSpace(name) != name {
		return errFile("this cannot be the name of a shared file; use a plain name without folders")
	}
	return nil
}

func (f *files) find(folder, name string) int {
	return slices.IndexFunc(f.list, func(x wire.File) bool { return x.Folder == folder && strings.EqualFold(x.Name, name) })
}

// put keeps a file. A session only replaces a file that it made itself. With
// beside, a name that is taken gets a number.
func (f *files) put(x wire.File, beside bool, from io.Reader) (wire.File, error) {
	if err := goodName(x.Name); err != nil {
		return x, err
	}
	x.ID, x.At = store.NewID(), time.Now().UnixMilli()
	path := filepath.Join(f.dir, x.ID)
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return x, err
	}
	kept := false
	defer func() {
		if !kept {
			os.Remove(path)
		}
	}()
	x.Size, err = io.Copy(out, io.LimitReader(from, maxFile+1))
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return x, err
	}
	if x.Size > maxFile {
		return x, errFile("this file is larger than 100 MB")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	total := x.Size
	for _, y := range f.list {
		total += y.Size
	}
	if total > maxFiles {
		return x, errFile("the shared files take 10 GB, and that is the most; delete some first")
	}
	list := slices.Clone(f.list)
	old := ""
	if beside {
		ext := filepath.Ext(x.Name)
		stem := strings.TrimSuffix(x.Name, ext)
		for n := 2; f.find(x.Folder, x.Name) >= 0; n++ {
			x.Name = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
	} else if i := f.find(x.Folder, x.Name); i >= 0 {
		if x.Session == "" || list[i].Session != x.Session {
			return x, errFile("there is a file with this name already; choose another name")
		}
		old = list[i].ID
		list = slices.Delete(list, i, i+1)
	}
	if err := f.save(append(list, x)); err != nil {
		return x, err
	}
	kept = true
	if old != "" {
		os.Remove(filepath.Join(f.dir, old))
	}
	return x, nil
}

func (f *files) remove(id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.list, func(x wire.File) bool { return x.ID == id })
	if i < 0 {
		return false, nil
	}
	if err := f.save(slices.Delete(slices.Clone(f.list), i, i+1)); err != nil {
		return false, err
	}
	os.Remove(filepath.Join(f.dir, id))
	return true, nil
}

// send gives a file, always as a download: it may be a page that an agent made.
func (s *Server) send(w http.ResponseWriter, x wire.File) {
	f, err := os.Open(filepath.Join(s.files.dir, x.ID))
	if err != nil {
		http.Error(w, "this file is gone", http.StatusNotFound)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.FormatInt(x.Size, 10))
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": x.Name}))
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "no-store")
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(fileTime))
	io.Copy(w, f)
}

func (s *Server) kept(w http.ResponseWriter, x wire.File, err error) {
	var bad errFile
	switch {
	case errors.As(err, &bad):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case err != nil:
		fail(w, err)
	default:
		s.pushState()
		reply(w, x)
	}
}

// ---- For people ----

func (s *Server) download(w http.ResponseWriter, r *http.Request, _ caller) {
	x, ok := s.files.get(r.PathValue("id"))
	if !ok {
		http.Error(w, "this file is gone", http.StatusNotFound)
		return
	}
	s.send(w, x)
}

// upload takes a file from a person, for a folder that is linked somewhere.
func (s *Server) upload(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove && !c.isComputer {
		http.Error(w, "on a computer that runs agents, use the Workmate window", http.StatusForbidden)
		return
	}
	l, path := s.linkOf(r.URL.Query().Get("computer")), r.URL.Query().Get("folder")
	if l == nil {
		off(w)
		return
	}
	s.mu.Lock()
	list := l.hello.Rights
	s.mu.Unlock()
	if rights.Around(list, path) == nil {
		http.Error(w, "this folder is not linked", http.StatusBadRequest)
		return
	}
	x, err := s.files.put(wire.File{Folder: rights.Name(list, path), Name: r.URL.Query().Get("name"), By: c.name}, true, r.Body)
	s.kept(w, x, err)
}

func (s *Server) deleteFile(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove {
		http.Error(w, "a computer that runs agents cannot delete shared files; use a phone", http.StatusForbidden)
		return
	}
	if _, err := s.files.remove(r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	s.pushState()
	w.WriteHeader(http.StatusNoContent)
}

// ---- For sessions ----

// atWorkOn returns a session that works on this computer now.
func (s *Server) atWorkOn(id string, c caller) (sum wire.Session, l *link, err error) {
	sum, err = s.store.Session(id)
	l = s.linkOf(c.id)
	if err != nil || sum.Computer != c.id || l == nil || sum.State != wire.Running && sum.State != wire.Asking {
		return sum, nil, errors.New("this session is not at work on this computer")
	}
	return sum, l, nil
}

// reach says whose shared files a session may use: those of its own folder and
// of what is in it. The rights of the nearest linked folder count, so its
// model must be allowed to work there without a question, or have had its yes. The names are those for the files.
func (s *Server) reach(sum wire.Session, l *link) (here string, may func(name string) bool) {
	s.mu.Lock()
	list, accounts := l.hello.Rights, l.hello.Accounts
	s.mu.Unlock()
	own := rights.Around(list, sum.Folder)
	if own == nil {
		return "", func(string) bool { return false }
	}
	here = rights.Name(list, sum.Folder)
	may = func(name string) bool {
		if name != here && !strings.HasPrefix(name, here+"/") {
			return false
		}
		most, ok := -1, false
		for i := range list {
			f := &list[i]
			at := rights.Name(list, f.Path)
			if len(at) < most || name != at && !strings.HasPrefix(name, at+"/") {
				continue
			}
			ok = opens(f, own, accounts, sum) && (ok || len(at) > most) // folders with one name must all allow it
			most = len(at)
		}
		return ok
	}
	if !may(here) {
		here = ""
	}
	return here, may
}

func (s *Server) appFiles(w http.ResponseWriter, r *http.Request, c caller) {
	sum, l, err := s.atWorkOn(r.URL.Query().Get("session"), c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	_, may := s.reach(sum, l)
	reply(w, slices.DeleteFunc(s.files.all(), func(x wire.File) bool { return !may(x.Folder) }))
}

func (s *Server) appTake(w http.ResponseWriter, r *http.Request, c caller) {
	sum, l, err := s.atWorkOn(r.URL.Query().Get("session"), c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	_, may := s.reach(sum, l)
	x, ok := s.files.get(r.PathValue("id"))
	if !ok || !may(x.Folder) {
		http.Error(w, "there is no such shared file for this session", http.StatusNotFound)
		return
	}
	if x.Own && !sum.Own && r.URL.Query().Get("ok") == "" {
		http.Error(w, "this file comes from a private session", http.StatusPreconditionRequired)
		return
	}
	s.send(w, x)
}

func (s *Server) appShare(w http.ResponseWriter, r *http.Request, c caller) {
	q := r.URL.Query()
	sum, l, err := s.atWorkOn(q.Get("session"), c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	here, may := s.reach(sum, l)
	if f := q.Get("folder"); f != "" {
		here = strings.ToLower(f)
	}
	if here == "" || !may(here) {
		http.Error(w, "a session only shares files in its own folder and the folders in it", http.StatusForbidden)
		return
	}
	x, err := s.files.put(wire.File{Folder: here, Name: q.Get("name"), By: c.name, Session: sum.ID, Own: sum.Own}, false, r.Body)
	if err == nil { // the file is there, also if the conversation does not show it
		if evs, err := s.store.Append(sum.ID, wire.Event{Kind: wire.Shared, ID: x.ID, Text: x.Name, Folder: x.Folder}); err != nil {
			log.Printf("storage: %v", err)
		} else {
			s.pushEvents(sum.ID, evs)
		}
	}
	s.kept(w, x, err)
}
