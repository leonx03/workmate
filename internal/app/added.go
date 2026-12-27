package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/wire"
)

// Files that a person adds to a message come from the server and land beside
// what the session took from the shared files, outside its copy, so git does not
// see them. Each is alone in a folder with its ID, because names come back:
// every pasted image has the same one.

const addedTemp = "added-*" // in the folder of the app, on the way to a sandbox

// takenAt is the folder on this computer for the files that a session took.
func takenAt(folder, session string) (string, error) {
	real, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return "", err
	}
	short, _ := ownBranch(session)
	return filepath.Join(real, git.Dir, short+sharedExt), nil
}

// bringAdded gets the files of a message for the agent. in is its sandbox, if it
// has one. done removes what is only needed until the agent has the message.
func (a *App) bringAdded(ctx context.Context, c wire.Command, in *box.Box) (list []agent.File, done func(), err error) {
	done = func() {}
	if len(c.Files) == 0 {
		return nil, done, nil
	}
	if !goodID.MatchString(c.Session) || len(c.Files) > wire.MostAdded {
		return nil, done, errors.New("these are not files of this session")
	}
	ctx, cancel := context.WithTimeout(ctx, fileTime)
	defer cancel()
	var dir string
	if c.Place == wire.Sandbox {
		a.sweepAdded()
		if dir, err = os.MkdirTemp(a.opt.Dir, addedTemp); err == nil {
			dir, err = filepath.EvalSymlinks(dir)
		}
		if err != nil {
			return nil, done, err
		}
		done = func() { os.RemoveAll(dir) }
	} else {
		if dir, err = takenAt(c.Folder, c.Session); err != nil {
			return nil, done, err
		}
		if !c.Apart { // its folder has nothing to do with the git around it
			if err := git.Hide(ctx, c.Folder); err != nil {
				return nil, done, err
			}
		}
	}
	for _, f := range c.Files {
		if !goodID.MatchString(f.ID) {
			return nil, done, errors.New("these are not files of this session")
		}
	}
	// Before they are there, so that none is forgotten.
	a.works.change(c.Session, func(w *work) {
		for _, f := range c.Files {
			if !slices.Contains(w.Added, f.ID) {
				w.Added = append(slices.Clone(w.Added), f.ID)
			}
		}
	})
	for _, f := range c.Files {
		x, err := a.fetchAdded(ctx, c.Session, dir, f)
		if err == nil && c.Place == wire.Sandbox {
			x.Path = boxShared + f.ID + "/" + f.Name
			err = putAdded(ctx, in, x)
		}
		if err != nil {
			return nil, done, fmt.Errorf("the file %q did not reach the agent, so it did not start; send this again. %w", f.Name, err)
		}
		list = append(list, x)
	}
	return list, done, nil
}

// sweepAdded removes what a crash left of files on their way to a sandbox.
func (a *App) sweepAdded() {
	left, _ := filepath.Glob(filepath.Join(a.opt.Dir, addedTemp))
	for _, dir := range left {
		if st, err := os.Stat(dir); err == nil && time.Since(st.ModTime()) > time.Hour { // longer than any message takes
			os.RemoveAll(dir)
		}
	}
}

// fetchAdded gets one file. What the server says of it is checked, because the
// names become paths here.
func (a *App) fetchAdded(ctx context.Context, session, dir string, f wire.File) (agent.File, error) {
	x := agent.File{}
	if !goodID.MatchString(f.ID) || !filepath.IsLocal(f.Name) || f.Name != filepath.Base(f.Name) || f.Name != path.Base(f.Name) || strings.HasPrefix(f.Name, ".") {
		return x, errors.New("this name cannot be used here")
	}
	at := filepath.Join(dir, f.ID)
	again, err := a.tryAdded(ctx, session, at, f)
	for _, wait := range addedWaits {
		if err == nil || !again {
			break
		}
		pause(ctx, wait)
		if ctx.Err() != nil {
			break
		}
		again, err = a.tryAdded(ctx, session, at, f)
	}
	if err != nil {
		return x, err
	}
	x.Path = filepath.Join(at, f.Name)
	x.Local = x.Path
	in, err := os.Open(x.Path)
	if err != nil {
		return x, err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return x, err
	}
	if x.Size = st.Size(); x.Size != f.Size || x.Size > wire.MaxAdded {
		os.Remove(x.Path)
		return x, errors.New("it is not complete")
	}
	head := make([]byte, 512)
	n, _ := io.ReadFull(in, head)
	x.Type = wire.ImageType(head[:n])
	return x, nil
}

// addedWaits are the pauses before a file is fetched again. The page has
// cleared the message by then, so a short break must not lose it.
var addedWaits = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second}

// addedQuiet is how long nothing may come in before a try ends. It is not a
// limit on the whole, because a slow connection needs long for a large file.
var addedQuiet = 20 * time.Second

// tryAdded fetches a file once. again says that the connection or the server
// failed, so that another try can help.
func (a *App) tryAdded(ctx context.Context, session, at string, f wire.File) (again bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	quiet := time.AfterFunc(addedQuiet, cancel)
	defer quiet.Stop()
	resp, code, err := a.fetch(ctx, http.MethodGet, "/api/sessions/"+session+"/files/"+f.ID, nil)
	if err != nil {
		return code == 0 || code >= 500 || code == http.StatusTooManyRequests, err
	}
	defer resp.Body.Close()
	body := &heard{from: io.LimitReader(resp.Body, wire.MaxAdded+1), quiet: quiet}
	err = keepAt(at, f.Name, body)
	return body.broke, err
}

// heard remembers whether reading failed, and not the writing after it. The
// time in which nothing comes begins again at each part.
type heard struct {
	from  io.Reader
	quiet *time.Timer
	broke bool
}

func (h *heard) Read(p []byte) (int, error) {
	h.quiet.Reset(addedQuiet)
	n, err := h.from.Read(p)
	h.quiet.Stop() // a slow disk is not a silent server
	h.broke = h.broke || err != nil && err != io.EOF
	return n, err
}

// dropAdded removes the files that people added to a session, and nothing else.
// It is for a folder that is not linked any more: what else is there, also in
// the sandbox, is no longer for Workmate to judge.
func (a *App) dropAdded(ctx context.Context, session string, w work) error {
	if len(w.Added) == 0 {
		return nil
	}
	if w.Place == wire.Sandbox {
		b, err := a.startBox(ctx, session, w.Account, a.gate("", agent.Account{}), a.haveImage)
		if err != nil {
			return err
		}
		defer b.Close()
		return b.Drop(ctx, strings.TrimSuffix(boxShared, "/"), w.Added)
	}
	dir, err := takenAt(w.Folder, session)
	if errors.Is(err, os.ErrNotExist) {
		return nil // the folder itself is gone
	} else if err != nil {
		return err
	}
	if now, err := filepath.EvalSymlinks(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil || now != dir {
		return errors.New("the folder for added files is a link to another one")
	}
	problems := []error{}
	for _, id := range w.Added {
		if goodID.MatchString(id) {
			problems = append(problems, dropTree(filepath.Join(dir, id)))
		}
	}
	os.Remove(dir) // only if nothing is left in it
	return errors.Join(problems...)
}

// dropTree removes a folder and what is in it, also if a folder there is
// read-only. It follows no links.
func dropTree(dir string) error {
	filepath.WalkDir(dir, func(at string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			os.Chmod(at, 0o700) // before what is in it is read
		}
		return nil
	})
	return os.RemoveAll(dir)
}

func putAdded(ctx context.Context, b *box.Box, x agent.File) error {
	if b == nil {
		return errors.New("the sandbox of this session is gone")
	}
	in, err := os.Open(x.Local)
	if err != nil {
		return err
	}
	defer in.Close()
	return b.Put(ctx, path.Dir(x.Path), path.Base(x.Path), in)
}

// tookIn reports whether a path in the sandbox is a file that the session was
// given. The agent reads those with its own tool, which also shows it images.
func (a *App) tookIn(session, file string) bool {
	b := a.boxOf(session)
	if b == nil || !path.IsAbs(file) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	real, err := b.Real(ctx, file)
	return err == nil && strings.HasPrefix(real, boxShared)
}
