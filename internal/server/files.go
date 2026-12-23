package server

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/files"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	waitTime   = time.Hour          // a file without a message goes after this
	maxUploads = 3 * files.MaxCount // that one device may have waiting; then the oldest goes
	uploadTime = 10 * time.Minute
)

// shelf keeps the files that people add to messages. A page first brings a file
// and then sends the message that names it. Until then the file waits, and only
// the device that brought it can use it. Each file is alone in a folder with a
// name that Workmate made: <session>/<file>/<name>.
type shelf struct {
	dir     string
	mu      sync.Mutex
	waiting map[string]upload
}

type upload struct {
	wire.File
	device string
	at     time.Time
}

const newFiles = "new" // cannot be the name of a session

var errNoFile = errors.New("a file of this message is not on the server any more; add it again")

// openShelf throws away what no message or session belongs to any more.
func openShelf(dir string, known func(session string) bool) (*shelf, error) {
	f := &shelf{dir: dir, waiting: map[string]upload{}}
	if err := os.RemoveAll(filepath.Join(dir, newFiles)); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, newFiles), 0o700); err != nil {
		return nil, err
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, x := range list {
		if files.GoodID(x.Name()) && !known(x.Name()) {
			if err := os.RemoveAll(filepath.Join(dir, x.Name())); err != nil {
				return nil, err
			}
		}
	}
	return f, nil
}

var errTooLarge = errors.New("this file is too large; at most 10 MB")

// add takes a file in for a device.
func (f *shelf) add(device, name string, r io.Reader) (wire.File, error) {
	x := wire.File{ID: store.NewID(), Name: files.CleanName(name)}
	dir := filepath.Join(f.dir, newFiles, x.ID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return x, err
	}
	err := func() error {
		out, err := os.OpenFile(filepath.Join(dir, x.Name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err != nil {
			return err
		}
		defer out.Close()
		if x.Size, err = io.Copy(out, io.LimitReader(r, files.MaxSize+1)); err != nil {
			return err
		}
		if x.Size > files.MaxSize {
			return errTooLarge
		}
		x.Type = imageType(out)
		return out.Sync()
	}()
	if err != nil {
		os.RemoveAll(dir)
		return x, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.waiting[x.ID] = upload{x, device, time.Now()}
	f.tidyLocked(device)
	return x, nil
}

func imageType(f io.ReaderAt) string {
	head := make([]byte, 512)
	n, _ := f.ReadAt(head, 0)
	return files.ImageType(head[:n])
}

// tidyLocked removes files that no message came for.
func (f *shelf) tidyLocked(device string) {
	var mine []upload
	for id, x := range f.waiting {
		if time.Since(x.at) > waitTime {
			f.dropLocked(id)
		} else if x.device == device {
			mine = append(mine, x)
		}
	}
	slices.SortFunc(mine, func(a, b upload) int { return a.at.Compare(b.at) })
	for _, x := range mine[:max(0, len(mine)-maxUploads)] {
		f.dropLocked(x.ID)
	}
}

func (f *shelf) dropLocked(id string) {
	delete(f.waiting, id)
	os.RemoveAll(filepath.Join(f.dir, newFiles, id))
}

// look returns the files that a device brought for a message.
func (f *shelf) look(device string, ids []string) ([]wire.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(ids) > files.MaxCount {
		return nil, errors.New("too many files; at most 10 in one message")
	}
	var out []wire.File
	for i, id := range ids {
		x, ok := f.waiting[id]
		if !ok || x.device != device || slices.Contains(ids[:i], id) {
			return nil, errNoFile
		}
		out = append(out, x.File)
	}
	return out, nil
}

// give puts files with a session.
func (f *shelf) give(session string, list []wire.File) error {
	if len(list) == 0 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range list {
		if _, ok := f.waiting[x.ID]; !ok {
			return errNoFile // another message was first
		}
	}
	if err := os.MkdirAll(filepath.Join(f.dir, session), 0o700); err != nil {
		return err
	}
	for i, x := range list {
		if err := os.Rename(filepath.Join(f.dir, newFiles, x.ID), filepath.Join(f.dir, session, x.ID)); err != nil {
			f.takeBack(session, list[:i])
			return err
		}
	}
	for _, x := range list {
		delete(f.waiting, x.ID)
	}
	return nil
}

// takeBack removes files of a message that could not be stored.
func (f *shelf) takeBack(session string, list []wire.File) {
	for _, x := range list {
		os.RemoveAll(filepath.Join(f.dir, session, x.ID))
	}
}

// drop removes all files of a session.
func (f *shelf) drop(session string) error { return os.RemoveAll(filepath.Join(f.dir, session)) }

// open opens a file of a session.
func (f *shelf) open(session, id string) (*os.File, error) {
	if !files.GoodID(session) || !files.GoodID(id) {
		return nil, os.ErrNotExist
	}
	dir := filepath.Join(f.dir, session, id)
	list, err := os.ReadDir(dir)
	if err != nil || len(list) != 1 || !list[0].Type().IsRegular() {
		return nil, os.ErrNotExist
	}
	return os.Open(filepath.Join(dir, list[0].Name()))
}

func (s *Server) addFile(w http.ResponseWriter, r *http.Request, c caller) {
	if r.ContentLength > files.MaxSize {
		http.Error(w, errTooLarge.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	http.NewResponseController(w).SetReadDeadline(time.Now().Add(uploadTime))
	body := &source{r: r.Body}
	x, err := s.shelf.add(c.id, r.URL.Query().Get("name"), body)
	switch {
	case errors.Is(err, errTooLarge):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	case body.err != nil:
		http.Error(w, "the file did not arrive in full", http.StatusBadRequest)
	case err != nil:
		fail(w, err)
	default:
		reply(w, x)
	}
}

// source remembers whether it was the sender that failed.
type source struct {
	r   io.Reader
	err error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && err != io.EOF {
		s.err = err
	}
	return n, err
}

// file gives a file of a session to whoever may read that session. It must
// never run as a page here: then it could approve what an agent asks.
func (s *Server) file(w http.ResponseWriter, r *http.Request, _ caller) {
	sum, err := s.store.Session(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	f, err := s.shelf.open(sum.ID, r.PathValue("file"))
	if err != nil {
		http.Error(w, "unknown file", http.StatusNotFound)
		return
	}
	defer f.Close()
	kind := imageType(f)
	if kind == "" {
		kind = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(f.Name())}))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "no-store") // so that it goes with its session
	http.ServeContent(w, r, "", time.Time{}, f)
}

// files looks up what goes with a message, and says why it cannot. It writes
// the answer itself if so.
func (s *Server) files(w http.ResponseWriter, c caller, l *link, acc *wire.Account, model string, ids []string) ([]wire.File, bool) {
	if len(ids) == 0 {
		return nil, true
	}
	if !l.hello.Files {
		http.Error(w, "Workmate on that computer is too old to take files; update it there first", http.StatusConflict)
		return nil, false
	}
	list, err := s.shelf.look(c.id, ids)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, false
	}
	image := slices.ContainsFunc(list, func(x wire.File) bool { return x.Type != "" })
	i := slices.IndexFunc(acc.Models, func(m wire.Model) bool { return m.ID == model })
	if image && i >= 0 && acc.Models[i].Images == wire.No {
		http.Error(w, acc.Models[i].Name+" cannot see images; choose another model or remove them", http.StatusBadRequest)
		return nil, false
	}
	return list, true
}

// title names a session by its first message.
func title(text string, list []wire.File) string {
	if strings.TrimSpace(text) == "" {
		names := []string{}
		for _, x := range list {
			names = append(names, x.Name)
		}
		text = strings.Join(names, ", ")
	}
	return clip(text, 60)
}
