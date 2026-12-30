package app

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/sift"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A person takes one file, or the commits of now, out of a private thread: see "Taking something out" in
// the plan. The server says that a person wants it. The app reads it out of the sandbox, looks in it, and
// after the yes reads it once more and only goes on if that is the same to the last byte. Nothing of it is
// in a file, a log or an error before it is where the person wants it.

const (
	outTime    = 3 * time.Minute
	outKeeps   = time.Hour // how long the yes to a check counts
	mostLooks  = 20
	mostFiles  = 200 // in a list, and also of projects
	mostHeld   = 50  // places in one answer
	mostToSift = 16<<20 + 1
	outNote    = "private-out" // where git puts commits aside, for if the app stops in the middle of that
)

// outRests is how long it waits for a thread that says that it is done and still tells its last steps.
var outRests = 2 * time.Second

var (
	errOutWorks   = errors.New("this thread is at work. Wait until its turn ends, or stop it first")
	errOutBusy    = errors.New("something is being taken out of a private thread just now; try it again in a moment")
	errOutLook    = errors.New("Workmate does not know this check any more; look again first")
	errOutFound   = errors.New("the check found something in this, or could not look; say that you want it all the same")
	errOutChanged = errors.New("this changed since the check, so nothing was taken out; look again")
	errOutPlace   = errors.New("nobody chose a place for this file in the Workmate window of this computer; choose it there")
	errOutThere   = errors.New("there is something with that name already, and Workmate does not write over it; choose another name")
	errOutDisk    = errors.New("the file could not be written there; choose another place")
	errOutProject = errors.New("this is not a project on this computer that can get a branch")
)

type privateOuts struct {
	one sync.Mutex // held for one at a time, so that no more than one is in memory

	mu    sync.Mutex
	looks map[string]*outLook
}

// outLook is a check that a person saw. Of what was checked it has the fingerprint, and the place.
type outLook struct {
	thread string
	path   string // of a file in the sandbox; empty for commits
	size   int64
	sum    [sha256.Size]byte
	held   bool
	at     time.Time

	name  string // for the window of the system
	place string // where the person wants the file, as chosen in that window
	did   *wire.PrivateOutcome
}

func (o *privateOuts) keep(l *outLook) (id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.looks == nil {
		o.looks = map[string]*outLook{}
	}
	for len(o.looks) >= mostLooks {
		oldest := ""
		for id, x := range o.looks {
			if oldest == "" || x.at.Before(o.looks[oldest].at) {
				oldest = id
			}
		}
		delete(o.looks, oldest)
	}
	id = rand.Text()
	o.looks[id] = l
	return id
}

// look gives a check of not too long ago.
func (o *privateOuts) look(id string, now time.Time) (*outLook, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	l := o.looks[id]
	if l == nil || now.Sub(l.at) > outKeeps {
		delete(o.looks, id)
		return nil, errOutLook
	}
	return l, nil
}

// puts sets where a file goes. Only the window here calls it with a place.
func (o *privateOuts) puts(l *outLook, place string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	l.place = place
}

// orderOut does what a person wants, and tells how that went.
func (a *App) orderOut(id store.PrivateID, q wire.PrivateOut) {
	to := a.privateServer()
	ctx, cancel := context.WithTimeout(a.orders.lives(), outTime)
	defer cancel()
	got, err := a.takesOut(ctx, id, q)
	if err != nil {
		got = wire.PrivateOutcome{Problem: whyShort(err)}
	}
	got.ID = q.ID
	ctx, cancel = context.WithTimeout(a.orders.lives(), silence)
	defer cancel()
	a.tellPrivate(ctx, to, "out", got, nil) // if the line is gone, the person presses again
}

func (a *App) takesOut(ctx context.Context, id store.PrivateID, q wire.PrivateOut) (got wire.PrivateOutcome, err error) {
	if !wire.PrivatesOpen(wire.PrivateReading) {
		return got, errPrivateShut
	}
	o := &a.outs
	if !o.one.TryLock() {
		return got, errOutBusy
	}
	defer o.one.Unlock()
	switch q.Do {
	case wire.OutFiles:
		var all bytes.Buffer
		if err := a.inPrivate(ctx, id, func(b *box.Box) error { all.Reset(); return b.ListOut(ctx, &all) }, nil); err != nil {
			return got, err
		}
		got.Files, got.More = outFiles(all.Bytes())
	case wire.OutFile:
		return a.checkFile(ctx, id, q.File)
	case wire.OutCommits:
		return a.checkCommits(ctx, id)
	case wire.OutTake:
		l, err := o.look(q.Look, a.ends.now())
		if err != nil {
			return got, err
		} else if l.thread != id.String() {
			return got, errOutLook
		} else if l.did != nil { // the answer got lost
			return *l.did, nil
		} else if l.held && !q.Anyway {
			return got, errOutFound
		}
		if l.path != "" {
			err = a.takeOutFile(ctx, id, l)
		} else {
			got.Branch, err = a.takeCommits(ctx, id, l, q.Folder)
		}
		if err != nil {
			return wire.PrivateOutcome{}, err
		}
		got.Took = true
		o.mu.Lock()
		l.did = &got
		o.mu.Unlock()
	default:
		return got, errPrivateBegin
	}
	return got, nil
}

// inPrivate reads something in the sandbox of a thread that rests, and then does what comes after it.
// Meanwhile the thread gets no message, no update begins, and nothing of it is cleared up. If its sandbox
// is not there, one starts in which nothing runs and that reaches nothing, also not the model.
func (a *App) inPrivate(ctx context.Context, id store.PrivateID, read func(*box.Box) error, then func() error) error {
	if err := a.privateBook(); err != nil {
		return err
	}
	leave, err := a.enters(id)
	if err != nil {
		return err
	}
	defer leave()
	s, x := id.String(), &a.orders
	x.mu.Lock()
	busy, closes := x.busy[s] > 0, x.closes == s
	if !busy && !closes {
		x.outOf = s
	}
	x.mu.Unlock()
	if busy {
		return errOutWorks
	} else if closes { // that takes a moment
		return errOutBusy
	}
	defer func() {
		x.mu.Lock()
		x.outOf = ""
		x.mu.Unlock()
	}()
	for soon := time.Now().Add(outRests); a.ends.book.Is(id) == privateWorks && time.Now().Before(soon) && ctx.Err() == nil; {
		pause(ctx, 20*time.Millisecond)
	}
	switch a.ends.book.Is(id) {
	case privateRests:
	case privateWorks:
		return errOutWorks
	default:
		return errPrivateOver
	}
	var b *box.Box
	if t := a.threads.get(s); t != nil {
		if t.host.Bare {
			return errPrivateBegin
		}
		t.mu.Lock()
		b = t.box
		t.mu.Unlock()
	}
	if b != nil && !b.Over() {
		err = read(b)
	}
	if !a.ends.over(id) && (b == nil || b.Over()) { // it also goes by itself, for want of work
		err = a.beside(ctx, id, read)
	}
	if a.ends.over(id) {
		return errPrivateOver
	} else if err != nil || then == nil {
		return err
	}
	return then()
}

func (a *App) beside(ctx context.Context, id store.PrivateID, read func(*box.Box) error) error {
	if why := a.noRoom(ctx, true); why != "" {
		return errors.New(why)
	}
	b, err := a.withImage(ctx, a.haveImage, func() (*box.Box, error) {
		return a.opt.Sandbox.StartPrivate(ctx, id.String(), &box.Gate{Private: &box.Answers{}})
	})
	if err != nil {
		return err
	}
	defer func() {
		b.Close()
		short, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		for !b.Over() && short.Err() == nil { // its name is taken until then
			pause(short, 20*time.Millisecond)
		}
	}()
	if begun, err := b.HasBegun(ctx); err != nil || !begun {
		return cmp.Or(err, box.ErrNotWhole)
	}
	return read(b)
}

// ---- The check ----

// sifts looks in one text.
func sifts(b []byte) (found []sift.Found, blind bool) {
	found, err := sift.Look(bytes.NewReader(b))
	return found, err != nil
}

// holdsBack says whether a name does not show, because it has something in it or nobody can tell.
func holdsBack(name string) bool {
	found, blind := sifts([]byte(name))
	return blind || len(found) > 0
}

// heldIn adds a place to an answer if there is something to say about it.
func heldIn(got *wire.PrivateOutcome, at wire.PrivateHeld, text []byte) {
	at.Found, at.Blind = sifts(text)
	if len(at.Found) > 0 || at.Blind {
		heldAt(got, at)
	}
}

func heldAt(got *wire.PrivateOutcome, at wire.PrivateHeld) {
	if len(got.Held) == mostHeld {
		got.More++
		return
	}
	at.Found = at.Found[:min(len(at.Found), mostHeld)]
	got.Held = append(got.Held, at)
}

type outFile struct {
	wire.PrivateOutFile
	path string
}

// readFiles reads the list of a sandbox. A path in it can have any byte but a zero.
func readFiles(b []byte) (all []outFile) {
	for {
		line, rest, whole := bytes.Cut(b, []byte{0})
		if !whole { // the last one can be cut off
			break
		}
		b = rest
		f := strings.SplitN(string(line), " ", 3)
		if len(f) != 3 || !fs.ValidPath(strings.ToValidUTF8(f[2], "?")) || f[2] == "." || f[2] == "files/all" { // that says that the chosen files are whole
			continue
		}
		size, _ := strconv.ParseInt(f[0], 10, 64)
		at, _ := strconv.ParseFloat(f[1], 64)
		sum := sha256.Sum256([]byte(f[2]))
		all = append(all, outFile{wire.PrivateOutFile{ID: hex.EncodeToString(sum[:16]), Size: size, At: int64(at * 1000), Given: strings.HasPrefix(f[2], "files/")}, f[2]})
	}
	slices.SortStableFunc(all, func(a, b outFile) int { return cmp.Compare(b.At, a.At) })
	return all
}

// outFiles gives those that were written last, with their names as far as those may show.
func outFiles(b []byte) (list []wire.PrivateOutFile, more int) {
	all := readFiles(b)
	for _, x := range all[:min(len(all), mostFiles)] {
		if !holdsBack(x.path) {
			x.Name = x.path
		}
		list = append(list, x.PrivateOutFile)
	}
	return list, len(all) - len(list)
}

// weighs takes the fingerprint of what goes by, and keeps the first part for the check.
type weighs struct {
	sum   hash.Hash
	n     int64
	first []byte
}

func (w *weighs) Write(b []byte) (int, error) {
	w.sum.Write(b)
	w.n += int64(len(b))
	w.first = append(w.first, b[:min(len(b), mostToSift-len(w.first))]...)
	return len(b), nil
}

func (a *App) checkFile(ctx context.Context, id store.PrivateID, file string) (got wire.PrivateOutcome, err error) {
	l, w := &outLook{thread: id.String()}, &weighs{}
	err = a.inPrivate(ctx, id, func(b *box.Box) error {
		var all bytes.Buffer
		if err := b.ListOut(ctx, &all); err != nil {
			return err
		}
		list := readFiles(all.Bytes())
		i := slices.IndexFunc(list, func(x outFile) bool { return x.ID == file })
		if i < 0 {
			return box.ErrNoFile
		}
		l.path, w = list[i].path, &weighs{sum: sha256.New()}
		return b.FileOut(ctx, l.path, w)
	}, nil)
	if err != nil {
		return got, err
	}
	got.Size, l.size, l.name = w.n, w.n, "taken out"
	w.sum.Sum(l.sum[:0])
	heldIn(&got, wire.PrivateHeld{In: wire.HeldName}, []byte(l.path))
	if len(got.Held) == 0 {
		got.Name, l.name = l.path, nameFor(path.Base(l.path))
	}
	heldIn(&got, wire.PrivateHeld{In: wire.HeldFile}, w.first)
	l.held, l.at = len(got.Held) > 0, a.ends.now()
	got.Look = a.outs.keep(l)
	return got, nil
}

// nameFor makes a name that each system takes as the name of a file and as nothing else.
func nameFor(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" .-_()", r) {
			return r
		}
		return '_'
	}, name)
	if long := []rune(name); len(long) > 100 {
		name = string(long[:60]) + "…" + string(long[len(long)-39:])
	}
	name = strings.Trim(name, " .")
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	if stem = strings.TrimSpace(stem); name == "" || slices.Contains([]string{"CON", "PRN", "AUX", "NUL"}, stem) || len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) {
		name = "_" + name
	}
	return name
}

func (a *App) commitsOf(ctx context.Context, id store.PrivateID, then func(*git.History) error) error {
	var all bytes.Buffer
	return a.inPrivate(ctx, id, func(b *box.Box) error { all.Reset(); return b.CommitsOut(ctx, &all) }, func() error {
		h, err := git.ReadHistory(all.Bytes())
		if err != nil {
			return err
		}
		return then(h)
	})
}

func (a *App) checkCommits(ctx context.Context, id store.PrivateID) (got wire.PrivateOutcome, err error) {
	l := &outLook{thread: id.String()}
	err = a.commitsOf(ctx, id, func(h *git.History) error {
		got.Commits, l.sum = h.Commits, h.Sum
		names := map[string]bool{} // those that do not show
		for _, x := range h.Parts {
			if ctx.Err() != nil {
				return box.ErrNotRead
			}
			at := wire.PrivateHeld{In: []string{wire.HeldMessage, wire.HeldPeople, wire.HeldName, wire.HeldFile, wire.HeldModule}[x.Is], Commit: x.Commit[:7]}
			was := len(got.Held) + got.More
			switch x.Is {
			case git.PartFile, git.PartModule: // its name came before it
				if !names[x.Name] {
					at.Name = x.Name
				}
				if x.Is == git.PartModule {
					at.Blind = true
					heldAt(&got, at)
					continue
				}
			}
			heldIn(&got, at, x.Text)
			if x.Is == git.PartName && len(got.Held)+got.More > was {
				names[x.Name] = true
			}
		}
		return nil
	})
	if err != nil {
		return wire.PrivateOutcome{}, err
	}
	got.Folders = a.projects()
	l.held, l.at = len(got.Held) > 0, a.ends.now()
	got.Look = a.outs.keep(l)
	return got, nil
}

// projects gives the folders with a repository that a person linked, or that are right in one.
func (a *App) projects() (list []string) {
	is := func(dir string) bool { _, err := os.Lstat(filepath.Join(dir, ".git")); return err == nil }
	for _, f := range a.Config().Folders {
		if is(f.Path) {
			list = append(list, f.Path)
			continue
		}
		inside, _ := os.ReadDir(f.Path)
		for _, x := range inside {
			if dir := filepath.Join(f.Path, x.Name()); x.IsDir() && is(dir) && !slices.Contains(list, dir) {
				list = append(list, dir)
			}
		}
	}
	slices.Sort(list)
	list = slices.Compact(list)
	return list[:min(len(list), mostFiles)]
}

// ---- Taking it out ----

func (a *App) takeOutFile(ctx context.Context, id store.PrivateID, l *outLook) error {
	a.outs.mu.Lock()
	place := l.place
	a.outs.mu.Unlock()
	if place == "" {
		return errOutPlace
	}
	all := bytes.NewBuffer(make([]byte, 0, l.size+bytes.MinRead))
	err := a.inPrivate(ctx, id, func(b *box.Box) error { all.Reset(); return b.FileOut(ctx, l.path, all) }, func() error {
		if sha256.Sum256(all.Bytes()) != l.sum {
			return errOutChanged
		}
		return writeNew(place, all.Bytes())
	})
	if errors.Is(err, errOutThere) || errors.Is(err, errOutDisk) {
		a.outs.puts(l, "")
	}
	return err
}

// writeNew makes a file that is not there yet. Its errors do not name the place.
func writeNew(place string, b []byte) error {
	f, err := os.OpenFile(place, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if errors.Is(err, fs.ErrExist) {
		return errOutThere
	} else if err != nil {
		return errOutDisk
	}
	_, err = f.Write(b)
	if errors.Join(err, f.Sync(), f.Close()) != nil {
		os.Remove(place)
		return errOutDisk
	}
	return nil
}

func (a *App) takeCommits(ctx context.Context, id store.PrivateID, l *outLook, folder string) (branch string, err error) {
	if !slices.Contains(a.projects(), folder) {
		return "", errOutProject
	} else if ready, err := git.Ready(ctx, folder); err != nil || !ready {
		return "", errOutProject
	}
	branch = "workmate/out-" + strings.ToLower(rand.Text()[:8])
	return branch, a.commitsOf(ctx, id, func(h *git.History) error {
		if h.Sum != l.sum {
			return errOutChanged
		}
		return h.PutIn(ctx, folder, branch, a.notesAside)
	})
}

// notesAside writes down where git has commits that are not in a project yet.
func (a *App) notesAside(dir string) error {
	at := filepath.Join(a.opt.Dir, outNote)
	if dir == "" {
		return os.Remove(at)
	}
	return store.WriteFile(at, []byte(dir))
}

// clearsAside is at the start of the app, for one that stopped in the middle of that.
func (a *App) clearsAside() {
	dir, err := os.ReadFile(filepath.Join(a.opt.Dir, outNote))
	if err == nil && git.ClearAside(string(dir)) == nil {
		a.notesAside("")
	}
}

// placeRoute lets the person choose where a checked file goes, in the window of the system. The page and
// the server only hear that it was chosen.
func (a *App) placeRoute(d Desktop, w http.ResponseWriter, r *http.Request) error {
	var q struct{ Look string }
	if json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&q) != nil {
		return errOutLook
	}
	l, err := a.outs.look(q.Look, a.ends.now())
	if err != nil {
		return err
	} else if l.path == "" {
		return errOutLook
	}
	a.outs.mu.Lock()
	place, done := l.place, l.did != nil // the answer got lost, and it goes out once
	a.outs.mu.Unlock()
	if !done {
		place, err = d.SaveFile("Take a copy out of the private thread", l.name)
		if err != nil || place == "" {
			return err
		}
		a.outs.puts(l, place)
	}
	w.Header().Set("Cache-Control", "no-store")
	return json.NewEncoder(w).Encode(map[string]string{"place": place})
}
