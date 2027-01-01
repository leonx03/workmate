package server

import (
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// Files that a person adds to a message are kept as the shared files are, but in
// a list of their own: they belong to one session, only who has that message
// gets them, and they go when the session goes.
//
// A page first brings a file and then sends the message that names it. Until
// then the file waits, without a session, and only the device that brought it
// can use it. An arrival has its files under its own ID, which is also that of the
// session that comes of it.

const (
	waitTime    = time.Hour          // a file without a message goes after this
	mostWaiting = 3 * wire.MostAdded // of one device; then the oldest goes
)

const errNoFile = errFile("a file of this message is not on the server any more; add it again")

// tidyName makes a name that goodName accepts of the one that a device gives.
func tidyName(name string) string {
	name = strings.ToValidUTF8(name, "")
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune(`:*?"<>|`, r):
			return '_'
		case !unicode.IsPrint(r): // also what reorders text
			return -1
		}
		return r
	}, name)
	name = strings.TrimRight(strings.TrimSpace(name), " .")
	if ext := filepath.Ext(name); len(name) > 150 {
		if len(ext) > 20 {
			ext = ""
		}
		name = name[:150-len(ext)]
		for !utf8.ValidString(name) {
			name = name[:len(name)-1]
		}
		name = strings.TrimRight(name, " .") + ext
	}
	if name == "" {
		return "file"
	}
	if goodName(name) != nil { // a hidden file, or the name of a device
		name = "_" + name
	}
	return name
}

// bring keeps a file for the next message of a device.
func (f *files) bring(device, by, name string, from io.Reader) (wire.File, error) {
	x := wire.File{ID: store.NewID(), Name: tidyName(name), At: time.Now().UnixMilli(), By: by, Device: device}
	if err := goodName(x.Name); err != nil {
		return x, err
	}
	kept := false
	path := filepath.Join(f.dir, x.ID)
	var err error
	if x.Size, err = f.write(x.ID, from); err != nil {
		return x, err
	}
	defer func() {
		if !kept {
			os.Remove(path)
		}
	}()
	if x.Type, err = f.typeOf(x.ID); err != nil {
		return x, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	waiting := 0
	var gone []string
	list := slices.Clone(f.list)
	for i := len(list) - 1; i >= 0; i-- { // the newest first
		y := list[i]
		if y.Session != "" {
			continue
		}
		if y.Device == device {
			waiting++
		}
		if time.Since(time.UnixMilli(y.At)) > waitTime || y.Device == device && waiting >= mostWaiting {
			gone = append(gone, y.ID)
			list = slices.Delete(list, i, i+1)
		}
	}
	if err := f.fits(list, x.Size); err != nil {
		return x, err
	}
	if err := f.save(append(list, x)); err != nil {
		return x, err
	}
	kept = true
	f.wipe(gone)
	return x, nil
}

// typeOf looks at the first bytes of a file.
func (f *files) typeOf(id string) (string, error) {
	in, err := os.Open(filepath.Join(f.dir, id))
	if err != nil {
		return "", err
	}
	defer in.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(in, head)
	return wire.ImageType(head[:n]), nil
}

func (f *files) wipe(ids []string) {
	for _, id := range ids {
		if err := os.Remove(filepath.Join(f.dir, id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("storage: %v", err) // the next start tries again
		}
	}
}

// old removes what waited too long.
func (f *files) old() {
	f.oldParts()
	if err := f.drop(func(x wire.File) bool { return x.Session == "" && time.Since(time.UnixMilli(x.At)) > waitTime }); err != nil {
		log.Printf("storage: %v", err) // the next file or the next start tries again
	}
}

// give puts files that wait with a session, all of them or none.
func (f *files) give(session string, all []wire.File) error {
	if len(all) == 0 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	list := slices.Clone(f.list)
	for _, x := range all {
		i := slices.IndexFunc(list, func(y wire.File) bool { return y.ID == x.ID && y.Session == "" })
		if i < 0 {
			return errNoFile // another message was first
		}
		list[i].Session, list[i].Device = session, ""
	}
	return f.save(list)
}

// back lets files wait again for a message of a device, because the one that they were
// for could not be stored.
func (f *files) back(device string, all []wire.File) error {
	if len(all) == 0 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	list := slices.Clone(f.list)
	for i, x := range list {
		if slices.ContainsFunc(all, func(y wire.File) bool { return y.ID == x.ID }) {
			list[i].Session, list[i].Device, list[i].At = "", device, time.Now().UnixMilli()
		}
	}
	return f.save(list)
}

// drop removes the files that a rule is about.
func (f *files) drop(rule func(wire.File) bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var gone []string
	list := slices.DeleteFunc(slices.Clone(f.list), func(x wire.File) bool {
		if rule(x) {
			gone = append(gone, x.ID)
			return true
		}
		return false
	})
	if len(gone) == 0 {
		return nil
	}
	if err := f.save(list); err != nil {
		return err
	}
	f.wipe(gone)
	return nil
}

// addFile takes a file in one piece: from a browser beside agents, and from an older page.
func (s *Server) addFile(w http.ResponseWriter, r *http.Request, c caller) {
	if r.ContentLength > s.added.one {
		http.Error(w, s.added.tooLarge().Error(), http.StatusRequestEntityTooLarge)
		return
	}
	http.NewResponseController(w).SetReadDeadline(time.Now().Add(fileTime))
	x, err := s.added.bring(c.id, c.name, r.URL.Query().Get("name"), r.Body)
	var bad errFile
	switch {
	case errors.Is(err, s.added.tooLarge()):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	case errors.As(err, &bad):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case err != nil:
		fail(w, err)
	default:
		s.later(waitTime+time.Second, s.added.old) // nobody may add another one
		reply(w, inMessage([]wire.File{x})[0])
	}
}

// addedFile gives a file of a session to whoever may read that session. It must
// never run as a page here: then it could approve what an agent asks.
func (s *Server) addedFile(w http.ResponseWriter, r *http.Request, _ caller) {
	x, ok := s.added.get(r.PathValue("file"))
	if !ok || x.Session == "" || x.Session != r.PathValue("id") {
		http.Error(w, "this file is gone", http.StatusNotFound)
		return
	}
	s.sendFrom(s.added, w, r, x)
}

// sendFrom gives a file, always as a download: it may be a page. Only an image
// that somebody added says what it is, so that the conversation can show it.
func (s *Server) sendFrom(from *files, w http.ResponseWriter, r *http.Request, x wire.File) {
	f, err := os.Open(filepath.Join(from.dir, x.ID))
	if err != nil {
		http.Error(w, "this file is gone", http.StatusNotFound)
		return
	}
	defer f.Close()
	kind := "application/octet-stream"
	if x.Type != "" {
		kind = x.Type
	}
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": x.Name}))
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	http.ServeContent(w, r, "", time.Time{}, struct { // also a piece of it, for who goes on after a break
		io.Reader
		io.Seeker
	}{&steady{Reader: f, more: func() { rc.SetWriteDeadline(time.Now().Add(quietTime)) }}, f})
}

// forMessage looks up what goes with a message. If it cannot go, it says why,
// and writes that as the answer.
// fresh are the files that are not with the session yet.
func (s *Server) forMessage(w http.ResponseWriter, c caller, l *link, acc *wire.Account, model, session string, ids []string) (all, fresh []wire.File, ok bool) {
	if len(ids) == 0 {
		return nil, nil, true
	}
	all, fresh, err := s.added.chosen(c, session, ids)
	if no := s.takes(l, acc, model, all); no != nil {
		refuse(w, no)
		return nil, nil, false
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, nil, false
	}
	return all, fresh, true
}

// takes says why a computer or a model does not take these files, if that is so.
func (s *Server) takes(l *link, acc *wire.Account, model string, list []wire.File) error {
	s.mu.Lock()
	takes, anySize := l.hello.Files, l.hello.AnyFiles
	s.mu.Unlock()
	if !takes {
		return refusal{http.StatusConflict, "Workmate on that computer is too old to take files; update it there first"}
	}
	if !anySize && (len(list) > wire.MostAdded || slices.ContainsFunc(list, func(x wire.File) bool { return x.Size > wire.MaxAdded })) {
		return refusal{http.StatusConflict, fmt.Sprintf("Workmate on that computer is too old for files above %d MB, or for more than %d in one message; update it there first", wire.MaxAdded>>20, wire.MostAdded)}
	}
	image := slices.ContainsFunc(list, func(x wire.File) bool { return x.Type != "" })
	i := slices.IndexFunc(acc.Models, func(m wire.Model) bool { return m.ID == model })
	if image && i >= 0 && acc.Models[i].Images == wire.No {
		return refusal{http.StatusBadRequest, acc.Models[i].Name + " cannot see images; choose another model or remove them"}
	}
	return nil
}

// stillThere says which files of a message that goes again are gone.
func (s *Server) stillThere(session string, list []wire.File) error {
	gone := []string{}
	for _, f := range list {
		x, ok := s.added.get(f.ID)
		if ok = ok && x.Session == session; ok {
			_, err := os.Stat(filepath.Join(s.added.dir, f.ID))
			ok = err == nil
		}
		if !ok {
			gone = append(gone, f.Name)
		}
	}
	switch len(gone) {
	case 0:
		return nil
	case 1:
		return refusal{http.StatusConflict, gone[0] + " is not on the server any more. Choose Edit to send it without that file"}
	}
	return refusal{http.StatusConflict, strings.Join(gone, ", ") + " are not on the server any more. Choose Edit to send it without those files"}
}

// giveFiles puts them with the session, and writes the answer if that fails.
func (s *Server) giveFiles(w http.ResponseWriter, session string, list []wire.File) bool {
	err := s.added.give(session, list)
	if errors.Is(err, errNoFile) {
		http.Error(w, err.Error(), http.StatusBadRequest)
	} else if err != nil {
		fail(w, err)
	}
	return err == nil
}

// backFiles lets a device send files again that were for a message that was refused, without
// bringing them anew.
func (s *Server) backFiles(c caller, session string, list []wire.File) {
	s.choosing.Lock()
	defer s.choosing.Unlock()
	if err := s.added.back(c.id, s.unnamed(session, list)); err != nil {
		log.Printf("storage: %v", err)
	}
	s.later(waitTime+time.Second, s.added.old)
}

func (s *Server) dropFiles(session string, list []wire.File) {
	s.choosing.Lock()
	defer s.choosing.Unlock()
	list = s.unnamed(session, list)
	if err := s.added.drop(func(x wire.File) bool {
		return slices.ContainsFunc(list, func(y wire.File) bool { return x.ID == y.ID })
	}); err != nil {
		log.Printf("storage: %v", err)
	}
}

// unnamed are those files that no stored message of a session names. The same message can come
// twice at once, and then the other one can have been stored with them. It is for who holds
// s.choosing, under which messages with files are stored.
func (s *Server) unnamed(session string, list []wire.File) []wire.File {
	if len(list) == 0 {
		return nil
	}
	list = slices.Clone(list)
	err := s.store.Walk(session, func(ev wire.Event) {
		list = slices.DeleteFunc(list, func(x wire.File) bool {
			return slices.ContainsFunc(ev.Files, func(y wire.File) bool { return x.ID == y.ID })
		})
	})
	if err != nil && !errors.Is(err, store.ErrUnknown) { // then they stay until the session goes
		log.Printf("storage: %v", err)
		return nil
	}
	return list
}

// has says whether all these files are still with a session.
func (f *files) has(session string, list []wire.File) bool {
	return !slices.ContainsFunc(list, func(x wire.File) bool {
		now, ok := f.get(x.ID)
		return !ok || now.Session != session
	})
}

// inMessage leaves out what only the server needs to know.
func inMessage(list []wire.File) (out []wire.File) {
	for _, x := range list {
		out = append(out, wire.File{ID: x.ID, Name: x.Name, Size: x.Size, Type: x.Type})
	}
	return out
}

// titleOf names a session by its first message.
func titleOf(text string, list []wire.File) string {
	if strings.TrimSpace(text) == "" {
		names := []string{}
		for _, x := range list {
			names = append(names, x.Name)
		}
		text = strings.Join(names, ", ")
	}
	return clip(text, 60)
}
