package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/files"
	"github.com/leonx03/workmate/internal/wire"
)

// Files that a person adds to a message come from the server. They are never in
// the folder of the session, so git does not see them. Directly on the computer
// they are with the app's own data, in the sandbox beside the copy.

// boxFiles is where they are in a sandbox. The copy of a repository cannot have
// this name: see plainName.
const boxFiles = box.Work + "/.files"

// filesOf is the folder with the files of a session on this computer.
func (a *App) filesOf(session string) string { return filepath.Join(a.opt.Dir, "files", session) }

// fetch gets the files of a message. What the server says of them is checked,
// because the names become paths here.
func (a *App) fetch(ctx context.Context, c wire.Command) ([]agent.File, error) {
	if len(c.Files) == 0 {
		return nil, nil
	}
	if !files.GoodID(c.Session) || len(c.Files) > files.MaxCount {
		return nil, errors.New("these are not files of this session")
	}
	ctx, cancel := context.WithTimeout(ctx, copyTime)
	defer cancel()
	var out []agent.File
	for _, f := range c.Files {
		if !files.GoodID(f.ID) {
			return nil, errors.New("these are not files of this session")
		}
		x, err := a.fetchOne(ctx, c.Session, f)
		if err != nil {
			return nil, fmt.Errorf("the file %s did not reach this computer, so the agent did not start: %w", files.CleanName(f.Name), err)
		}
		out = append(out, x)
	}
	return out, nil
}

func (a *App) fetchOne(ctx context.Context, session string, f wire.File) (agent.File, error) {
	x := agent.File{}
	r, err := a.request(ctx, http.MethodGet, "/api/sessions/"+session+"/files/"+f.ID, nil)
	if err != nil {
		return x, err
	}
	resp, err := a.opt.Client.Do(r)
	if err != nil {
		return x, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return x, fmt.Errorf("server: %s", resp.Status)
	}
	dir := filepath.Join(a.filesOf(session), f.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return x, err
	}
	x.Path = filepath.Join(dir, files.CleanName(f.Name))
	x.Local = x.Path
	out, err := os.OpenFile(x.Path, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return x, err
	}
	defer out.Close()
	if x.Size, err = io.Copy(out, io.LimitReader(resp.Body, files.MaxSize+1)); err != nil {
		return x, err
	}
	if x.Size != f.Size || x.Size > files.MaxSize {
		return x, errors.New("it is not complete")
	}
	head := make([]byte, 512)
	n, _ := out.ReadAt(head, 0)
	x.Type = files.ImageType(head[:n])
	return x, nil
}

// putIn copies files into the sandbox of a session.
func putIn(ctx context.Context, b *box.Box, list []agent.File) error {
	ctx, cancel := context.WithTimeout(ctx, copyTime)
	defer cancel()
	for i, f := range list {
		id, name := filepath.Base(filepath.Dir(f.Local)), filepath.Base(f.Local)
		in, err := os.Open(f.Local)
		if err != nil {
			return err
		}
		err = b.Put(ctx, boxFiles+"/"+id, name, in)
		in.Close()
		if err != nil {
			return fmt.Errorf("the file %s did not reach the sandbox: %w", name, err)
		}
		list[i].Path = boxFiles + "/" + id + "/" + name
	}
	return nil
}

// added reports whether a path is a file that a person added to this session.
// An agent may read those without a question: the person gave them.
func (a *App) added(w work, session, path string) bool {
	if w.Place == wire.Sandbox {
		b := a.boxOf(session)
		if b == nil || !strings.HasPrefix(path, "/") {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		real, err := b.Real(ctx, path)
		return err == nil && strings.HasPrefix(real, boxFiles+"/")
	}
	if !files.GoodID(session) || !filepath.IsAbs(path) {
		return false
	}
	dir, err := filepath.EvalSymlinks(a.filesOf(session))
	if err != nil {
		return false
	}
	real, err := realPath(path)
	return err == nil && real != dir && within(dir, real)
}

// dropFiles removes the files of a session from this computer.
func (a *App) dropFiles(session string) error {
	if !files.GoodID(session) {
		return nil
	}
	return os.RemoveAll(a.filesOf(session))
}
