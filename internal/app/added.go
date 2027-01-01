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
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// Files that a person adds to a message come from the server and land beside
// what the session took from the shared files, outside its copy, so git does not
// see them. Each is alone in a folder with its ID, because names come back:
// every pasted image has the same one.

const addedTemp = "added-*" // in the folder of the app, on the way to a sandbox

// takenAt is the folder on this computer for the files that a session took.
func takenAt(folder, session string) (string, error) {
	real, err := baseOf(folder)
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
	if !goodID.MatchString(c.Session) {
		return nil, done, errors.New("these are not files of this session")
	}
	// There is no time limit on the whole: a large file can take hours, and a person can stop it.
	var base, dir string
	need := int64(0)
	for _, f := range c.Files {
		if !goodID.MatchString(f.ID) || f.Size < 0 {
			return nil, done, errors.New("these are not files of this session")
		}
		need += f.Size
	}
	if c.Place == wire.Sandbox {
		need *= 2 // on its way it is there twice
	}
	if err := a.diskFits(c, need); err != nil {
		return nil, done, err
	}
	if c.Place == wire.Sandbox {
		a.sweepAdded()
		if base, err = baseOf(a.opt.Dir); err == nil {
			dir, err = os.MkdirTemp(a.opt.Dir, addedTemp)
			dir = filepath.Join(base, filepath.Base(dir)) // the same folder, by its real path
		}
		if err != nil {
			return nil, done, err
		}
		a.adding.Store(dir, true)
		done = func() { os.RemoveAll(dir); a.adding.Delete(dir) }
	} else {
		if dir, err = takenAt(c.Folder, c.Session); err != nil {
			return nil, done, err
		}
		base = filepath.Dir(filepath.Dir(dir))
		if !c.Apart { // its folder has nothing to do with the git around it
			if err := git.Hide(ctx, c.Folder); err != nil {
				return nil, done, err
			}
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
		x, err := a.fetchAdded(ctx, c.Session, base, dir, f)
		if err == nil && c.Place == wire.Sandbox {
			x.Path = boxShared + f.ID + "/" + f.Name
			err = a.putAdded(ctx, in, x)
		}
		if short := (*store.Short)(nil); errors.As(err, &short) {
			return nil, done, a.tooFull(short)
		}
		if store.Full(err) || err != nil && strings.Contains(err.Error(), "No space left on device") { // the second is from the sandbox
			err = errors.New("The disk is full; make room first.")
		}
		if err != nil {
			return nil, done, fmt.Errorf("the file %q did not reach the agent, so it did not start; send this again. %w", f.Name, err)
		}
		list = append(list, x)
	}
	if a.brought != nil {
		a.brought()
	}
	return list, done, nil
}

// diskFits says before anything comes in that this computer has no room for the files of a message.
func (a *App) diskFits(c wire.Command, need int64) error {
	dir := c.Folder
	if c.Place == wire.Sandbox {
		dir = a.opt.Dir
	}
	if err := a.roomFor(dir, need); err != nil {
		return a.tooFull(err)
	}
	return nil
}

func (a *App) tooFull(err error) error {
	return fmt.Errorf("the files of this message did not reach the agent, so it did not start. The disk of %s %w, and send this again", a.Config().Name, err)
}

func (a *App) roomFor(dir string, need int64) error {
	look := a.diskOf
	if look == nil {
		look = store.DiskOf
	}
	return store.Fits(look, dir, need)
}

const stretch = 16 << 20 // of a file, before the disk is looked at again

// roomy looks at the disk before each stretch of a file, because something else can fill it
// meanwhile, such as the files of another message.
type roomy struct {
	io.Reader
	fits func(need int64) error
	rest int64 // of the file
	next int64 // of the stretch
	full error // why it stopped
}

func (r *roomy) Read(p []byte) (int, error) {
	if r.next <= 0 && r.rest > 0 {
		r.next = min(r.rest, stretch)
		if r.full = r.fits(r.next); r.full != nil {
			return 0, r.full
		}
	}
	if r.next > 0 && int64(len(p)) > r.next {
		p = p[:r.next]
	}
	n, err := r.Reader.Read(p)
	r.next, r.rest = r.next-int64(n), r.rest-int64(n)
	return n, err
}

// ownRoot opens the folder of the app, and gives its real path.
func (a *App) ownRoot() (string, *os.Root, error) {
	own, err := baseOf(a.opt.Dir)
	if err != nil {
		return "", nil, err
	}
	home, err := os.OpenRoot(own)
	return own, home, err
}

// sweepAdded removes what a crash left of files on their way to a sandbox.
func (a *App) sweepAdded() {
	own, home, err := a.ownRoot()
	if err != nil {
		return
	}
	defer home.Close()
	for _, name := range likeIn(home, addedTemp) {
		if _, now := a.adding.Load(filepath.Join(own, name)); now { // that can take hours
			continue
		}
		if st, err := home.Lstat(name); err == nil && time.Since(st.ModTime()) > time.Hour {
			home.RemoveAll(name)
		}
	}
}

// dropHalves removes what a crash left of files that came in, when the app starts. A whole
// file stays, and so does one that comes in by now.
func (a *App) dropHalves() {
	// These are in the folder of the app, and nothing is on its way before it connects.
	if own, home, err := a.ownRoot(); err == nil {
		for _, name := range likeIn(home, addedTemp) {
			if in, err := openReal(home, name, false); err == nil { // of a link only that itself goes
				for _, x := range likeIn(in, "*") {
					a.dropHalf(own, filepath.Join(own, name, x))
					in.Remove(x) // only if nothing is left in it
				}
				in.Close()
			}
			home.Remove(name)
		}
		home.Close()
	}
	a.works.mu.Lock()
	all := map[string]work{}
	for id, w := range a.works.all {
		if w != nil && w.Folder != "" && w.Place != wire.Sandbox && len(w.Added) > 0 {
			all[id] = *w
		}
	}
	a.works.mu.Unlock()
	go func() { // a linked folder can be on a disk that does not answer
		for id, w := range all {
			dir, err := takenAt(w.Folder, id)
			if err != nil {
				continue
			}
			for _, f := range w.Added {
				if goodID.MatchString(f) {
					a.dropHalf(filepath.Dir(filepath.Dir(dir)), filepath.Join(dir, f))
				}
			}
		}
	}()
}

// dropHalf removes what is not whole in the folder of one file, unless that comes in now.
// base is as in keepAt.
func (a *App) dropHalf(base, at string) {
	in, err := openWay(base, at, false)
	if err != nil { // such as a link, which leads elsewhere
		return
	}
	defer in.Close()
	left := likeIn(in, newFile)
	if _, now := a.adding.Load(at); now { // looked at after the list, so what began since is not in that
		return
	}
	for _, half := range left {
		if st, err := in.Lstat(half); err == nil && st.Mode().IsRegular() {
			in.Remove(half)
		}
	}
}

// fetchAdded gets one file. What the server says of it is checked, because the
// names become paths here.
func (a *App) fetchAdded(ctx context.Context, session, base, dir string, f wire.File) (agent.File, error) {
	x := agent.File{}
	if !goodID.MatchString(f.ID) || !filepath.IsLocal(f.Name) || f.Name != filepath.Base(f.Name) || f.Name != path.Base(f.Name) || strings.HasPrefix(f.Name, ".") {
		return x, errors.New("this name cannot be used here")
	}
	at := filepath.Join(dir, f.ID)
	a.adding.Store(at, true)
	defer a.adding.Delete(at)
	in, err := openKept(base, at)
	if err != nil {
		return x, err
	}
	defer in.Close()
	err = keepIn(in, f.Name, func(out *os.File) error {
		for _, old := range likeIn(in, newFile) { // of a start that broke off
			if old != filepath.Base(out.Name()) {
				in.Remove(old)
			}
		}
		far, most, tries := int64(0), int64(0), 0
		for {
			now, again, err := a.tryAdded(ctx, session, out, far, f)
			if err == nil || !again || ctx.Err() != nil {
				return err
			}
			if far = now; far > most { // it gets on, so a break costs nothing of the tries
				most, tries = far, 0
			}
			if tries == len(addedWaits) {
				return err
			}
			pause(ctx, addedWaits[tries])
			tries++
		}
	})
	if err != nil {
		return x, err
	}
	x.Path = filepath.Join(at, f.Name)
	x.Local = x.Path
	whole, err := in.Open(f.Name)
	if err != nil {
		return x, err
	}
	defer whole.Close()
	st, err := whole.Stat()
	if err != nil {
		return x, err
	}
	if x.Size = st.Size(); x.Size != f.Size {
		in.Remove(f.Name)
		return x, errors.New("it is not complete")
	}
	head := make([]byte, 512)
	n, _ := io.ReadFull(whole, head)
	x.Type = wire.ImageType(head[:n])
	return x, nil
}

// addedWaits are the pauses before a file is fetched again from where it was. The page has
// cleared the message by then, so a short break must not lose it.
var addedWaits = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second}

// addedQuiet is how long nothing may come in before a try ends. It is not a
// limit on the whole, because a slow connection needs long for a large file.
var addedQuiet = 20 * time.Second

// tryAdded fetches a file, or the rest of it from a byte on, and says how far it came. again
// says that the connection or the server failed, so that another try can help.
func (a *App) tryAdded(ctx context.Context, session string, out *os.File, from int64, f wire.File) (far int64, again bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	quiet := time.AfterFunc(addedQuiet, cancel)
	defer quiet.Stop()
	r, err := a.request(ctx, http.MethodGet, "/api/sessions/"+session+"/files/"+f.ID, nil)
	if err != nil {
		return from, false, err
	}
	if from > 0 {
		r.Header.Set("Range", fmt.Sprintf("bytes=%d-", from))
	}
	resp, code, err := a.does(r)
	if err != nil {
		return from, code == 0 || code >= 500 || code == http.StatusTooManyRequests, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent { // an older server begins anew
		from = 0
	} else if !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", from)) {
		return 0, false, errors.New("the server gave another part of it")
	}
	if _, err := out.Seek(from, io.SeekStart); err != nil {
		return from, false, err
	}
	if err := out.Truncate(from); err != nil {
		return from, false, err
	}
	body := &heard{from: io.LimitReader(resp.Body, f.Size-from+1), quiet: quiet}
	n, err := io.Copy(out, &roomy{Reader: body, rest: f.Size - from, fits: func(need int64) error { return a.roomFor(filepath.Dir(out.Name()), need) }})
	if from += n; body.broke && from == f.Size { // it broke after the last byte
		return from, false, nil
	}
	return from, body.broke, err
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
	mark, err := markIn(filepath.Dir(filepath.Dir(dir)), false)
	if err != nil {
		return notKept(err)
	}
	defer mark.Close()
	in, err := openReal(mark, filepath.Base(dir), false)
	if err != nil {
		return notKept(err)
	}
	problems := []error{}
	for _, id := range w.Added {
		if goodID.MatchString(id) {
			problems = append(problems, dropTree(in, id))
		}
	}
	in.Close()
	mark.Remove(filepath.Base(dir)) // only if nothing is left in it
	return errors.Join(problems...)
}

// dropGiven removes all files that a session was given in a linked folder.
func dropGiven(folder, session string) error {
	mark, err := markIn(folder, false)
	if err != nil {
		return notKept(err)
	}
	defer mark.Close()
	name, _ := ownBranch(session)
	return dropTree(mark, name+sharedExt)
}

// notKept says why the folder with the files of a session does not open. If it is not there,
// nothing has to go.
func notKept(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if errors.Is(err, errAway) {
		return errors.New("the folder for added files is a link to another one")
	}
	return err
}

func (a *App) putAdded(ctx context.Context, b *box.Box, x agent.File) error {
	if b == nil {
		return errors.New("the sandbox of this session is gone")
	}
	in, err := os.Open(x.Local)
	if err != nil {
		return err
	}
	defer in.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	quiet := time.AfterFunc(fileTime, cancel) // of no byte that goes in, whatever the size
	defer quiet.Stop()
	from := &roomy{Reader: flowing{in, quiet}, rest: x.Size, fits: func(need int64) error { return a.roomFor(filepath.Dir(x.Local), need) }}
	err = b.PutWhole(ctx, path.Dir(x.Path), path.Base(x.Path), x.Size, from)
	if from.full != nil { // the sandbox only knows that the rest did not come
		return from.full
	}
	return err
}

// flowing begins the time of a timer again at each part that is read.
type flowing struct {
	io.Reader
	quiet *time.Timer
}

func (g flowing) Read(p []byte) (int, error) {
	g.quiet.Reset(fileTime)
	return g.Reader.Read(p)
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
