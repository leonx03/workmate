package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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
	one  int64 // the most in one file
	mu   sync.Mutex
	list []wire.File
	disk func(dir string) (store.Disk, error)
	// parts are the files that are not whole yet, by ID. They are not in the list.
	parts map[string]*coming
	may   func(wire.File) error // says why a file cannot come in its folder now; nil if there is nobody to ask
}

func openFiles(dir string, one int64) (*files, error) {
	f := &files{dir: dir, one: one, disk: store.DiskOf}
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

func (f *files) named(folder, name string) (wire.File, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := f.find(folder, name); i >= 0 {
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
	stem = strings.TrimRight(stem, " ")
	device := slices.Contains([]string{"CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$"}, stem) || len([]rune(stem)) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) // COM¹ is one too
	if name == "" || len(name) > 200 || bad || device || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") || strings.TrimSpace(name) != name {
		return errFile("this cannot be the name of a shared file; use a plain name without folders")
	}
	return nil
}

func (f *files) find(folder, name string) int { return findFile(f.list, folder, name) }

func findFile(list []wire.File, folder, name string) int {
	return slices.IndexFunc(list, func(x wire.File) bool { return x.Folder == folder && strings.EqualFold(x.Name, name) })
}

// freeName gives a file a number behind its name, if there is one with that name.
func freeName(list []wire.File, x wire.File) string {
	name, ext := x.Name, filepath.Ext(x.Name)
	for n := 2; findFile(list, x.Folder, name) >= 0; n++ {
		name = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(x.Name, ext), n, ext)
	}
	return name
}

// move gives the files of a folder, and of those in it, another name for their folder. One
// whose name is taken there gets a number. For what stays see noteBook.move.
func (f *files) move(from, to string, stay *had) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	goes := func(x wire.File) (rest string, yes bool) {
		rest, in := inName(from, x.Folder)
		is, _ := stay.has(fileKey(x.ID))
		return rest, in && !is
	}
	list, taken := slices.Clone(f.list), []wire.File{}
	for _, x := range list {
		if _, yes := goes(x); !yes {
			taken = append(taken, x)
		}
	}
	if len(taken) == len(list) {
		return nil
	}
	for i, x := range list {
		if rest, yes := goes(x); yes {
			x.Folder = to + rest
			if stay != nil && stay.Names[x.ID] != "" { // as it was called there
				x.Name = stay.Names[x.ID]
			}
			x.Name = freeName(taken, x)
			list[i], taken = x, append(taken, x)
		}
	}
	return f.save(list)
}

// write puts what is in a file on disk, or nothing of it.
func (f *files) write(id string, from io.Reader) (int64, error) {
	path := filepath.Join(f.dir, id)
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	size, err := io.Copy(out, io.LimitReader(from, f.one+1))
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err == nil && size > f.one {
		err = f.tooLarge()
	}
	if err != nil {
		os.Remove(path)
	}
	return size, err
}

func (f *files) tooLarge() error {
	return errFile(fmt.Sprintf("this file is larger than %d MB", f.one>>20))
}

// fits says whether there is room for one more beside those in a list.
func (f *files) fits(list []wire.File, size int64) error {
	for _, y := range list {
		if y.Size <= f.one { // a larger one came from a person, without a limit
			size += y.Size
		}
	}
	if size <= maxFiles {
		return nil
	}
	if f.one == maxFile {
		return errFile("the shared files take 10 GB, and that is the most; delete some first")
	}
	return errFile("the files in messages take 10 GB, and that is the most; delete some sessions first")
}

// put keeps a file. A session only replaces a file that it made itself. With
// beside, a name that is taken gets a number.
func (f *files) put(x wire.File, beside bool, from io.Reader) (wire.File, error) {
	if err := goodName(x.Name); err != nil {
		return x, err
	}
	x.ID, x.At = store.NewID(), time.Now().UnixMilli()
	var err error
	if x.Size, err = f.write(x.ID, from); err != nil {
		return x, err
	}
	kept := false
	defer func() {
		if !kept {
			os.Remove(filepath.Join(f.dir, x.ID))
		}
	}()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.may != nil {
		if err := f.may(x); err != nil {
			return x, err
		}
	}
	if err := f.fits(f.list, x.Size); err != nil {
		return x, err
	}
	list := slices.Clone(f.list)
	old := ""
	if beside {
		x.Name = freeName(f.list, x)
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

func (s *Server) send(w http.ResponseWriter, r *http.Request, x wire.File) {
	s.sendFrom(s.files, w, r, x)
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
	s.send(w, r, x)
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
	if rights.Around(list, path) == nil || s.ofApart(l, path) {
		http.Error(w, "this folder is not linked", http.StatusBadRequest)
		return
	}
	if err := s.moves.at(l.id, path); err != nil { // before the whole file is sent
		fail(w, err)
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
	if x, ok := s.files.get(r.PathValue("id")); ok && s.moves.named(x.Folder) != nil {
		fail(w, errMoving)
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
// A session without a linked folder has none, also with a linked folder around its own one.
func (s *Server) reach(sum wire.Session, l *link) (here string, may func(name string) bool) {
	s.mu.Lock()
	list, accounts := l.hello.Rights, l.hello.Accounts
	s.mu.Unlock()
	own := rights.Around(list, sum.Folder)
	if own == nil || sum.Apart {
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
	list := slices.DeleteFunc(s.files.all(), func(x wire.File) bool { return !may(x.Folder) })
	for i, x := range list {
		list[i].Name = s.nameFor(sum, l, x)
	}
	reply(w, list)
}

// nameFor is the name of a shared file for the model of a session. That of a file from a
// session on a local model is held back as the rest of it: only who may read that session gets it.
func (s *Server) nameFor(sum wire.Session, l *link, x wire.File) string {
	if !x.Own || sum.Own {
		return x.Name
	}
	from, err := s.store.Session(x.Session)
	if err == nil && !from.Own && (from.ID == sum.ID || sum.Role != "" && slices.ContainsFunc(s.reached(sum, l), func(y wire.Session) bool { return y.ID == from.ID })) {
		return x.Name // a person let that session go on with an outside model
	}
	return wire.PrivateName(x.ID)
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
		// The app asks the person, who has to know which file it is.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPreconditionRequired)
		json.NewEncoder(w).Encode(wire.File{ID: x.ID, Name: x.Name})
		return
	}
	s.send(w, r, x)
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
