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
		if err := git.Hide(ctx, c.Folder); err != nil {
			return nil, done, err
		}
	}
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
	a.works.change(c.Session, func(w *work) { w.Added = true })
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
	resp, _, err := a.fetch(ctx, http.MethodGet, "/api/sessions/"+session+"/files/"+f.ID, nil)
	if err != nil {
		return x, err
	}
	defer resp.Body.Close()
	at := filepath.Join(dir, f.ID)
	if err := keepAt(at, f.Name, io.LimitReader(resp.Body, wire.MaxAdded+1)); err != nil {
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
