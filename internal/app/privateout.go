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
	"runtime"
	"runtime/debug"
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
	mostFiles  = 200  // in a list, and also of projects
	mostPath   = 4096 // of a file in it
	mostOfName = 400  // characters of a name, which the page cuts too
	mostToSift = 16<<20 + 1
	outNote    = "private-out" // where git puts commits aside, for if the app stops in the middle of that
)

// outRests is how long it waits for a thread that says that it is done and still tells its last steps.
var outRests = 2 * time.Second

// mostHeld is how many places one answer names, and how many lines of each.
var mostHeld = 50

var (
	errOutWorks   = errors.New("this thread is at work. Wait until its turn ends, or stop it first")
	errOutBusy    = errors.New("something is being taken out of a private thread just now; try it again in a moment")
	errOutLook    = errors.New("Workmate does not know this check any more; look again first")
	errOutFound   = errors.New("the check found something in this, or could not look; say that you want it all the same")
	errOutChanged = errors.New("this changed since the check, so nothing was taken out; look again")
	errOutPlace   = errors.New("nobody chose a place for this file in the Workmate window of this computer; choose it there")
	errOutThere   = errors.New("there is something with that name already, and Workmate does not write over it; choose another name")
	errOutDisk    = errors.New("the file could not be written there; choose another place")
	errOutUntold  = errors.New("the server did not take the answer about this; try it again")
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
	sum    string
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
		got = &wire.PrivateOutcome{Problem: whyShort(err)}
	}
	said := *got // the app can keep the other one
	said.ID = q.ID
	ctx, cancel = context.WithTimeout(a.orders.lives(), silence)
	defer cancel()
	// If the line is gone, the person presses again. If the server refuses the answer, nobody has to wait.
	if code, _ := a.tellPrivate(ctx, to, "out", said, nil); code >= 300 {
		a.tellPrivate(ctx, to, "out", wire.PrivateOutcome{ID: q.ID, Problem: errOutUntold.Error()}, nil)
	}
}

func (a *App) takesOut(ctx context.Context, id store.PrivateID, q wire.PrivateOut) (*wire.PrivateOutcome, error) {
	if !wire.PrivatesOpen(wire.PrivateReading) {
		return nil, errPrivateShut
	}
	o, got, l := &a.outs, &wire.PrivateOutcome{}, &outLook{thread: id.String()}
	if !o.one.TryLock() {
		return nil, errOutBusy
	}
	defer func() {
		debug.FreeOSMemory() // it can be much, so the next one does not come on top of it
		o.one.Unlock()
	}()
	var err error
	switch q.Do {
	case wire.OutFiles:
		err = a.filesOf(ctx, id, "", func(_ *box.Box, list []*outFile, n int) error {
			outFiles(got, list)
			got.More = n - len(list)
			return nil
		})
	case wire.OutFile:
		err = a.checkFile(ctx, id, q.File, got, l)
	case wire.OutCommits:
		err = a.checkCommits(ctx, id, got, l)
	case wire.OutTake:
		return a.takeOut(ctx, id, q)
	default:
		err = errPrivateBegin
	}
	if err != nil {
		return nil, err
	} else if q.Do == wire.OutFiles {
		return got, nil
	}
	all := got.All
	got.All = nil
	for _, f := range all {
		if f.Number > 0 {
			got.All = append(got.All, f)
		}
	}
	l.held, l.at = len(got.Held) > 0, a.ends.now()
	got.Look = o.keep(l)
	return got, nil
}

func (a *App) takeOut(ctx context.Context, id store.PrivateID, q wire.PrivateOut) (*wire.PrivateOutcome, error) {
	l, err := a.outs.look(q.Look, a.ends.now())
	if err != nil {
		return nil, err
	} else if l.thread != id.String() {
		return nil, errOutLook
	} else if l.did != nil { // the answer got lost
		return l.did, nil
	} else if l.held && !q.Anyway {
		return nil, errOutFound
	}
	got := &wire.PrivateOutcome{Took: true}
	if l.path != "" {
		err = a.takeOutFile(ctx, id, l)
	} else {
		got.Branch, err = a.takeCommits(ctx, id, l, q.Folder)
	}
	if err != nil {
		return nil, err
	}
	a.outs.mu.Lock()
	defer a.outs.mu.Unlock()
	l.did = got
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

// heldIn adds a place to an answer if there is something to say about it, and says whether there was. All
// that is found counts, and the gravest stands first: a model can put much in front of what matters.
func heldIn(got *wire.PrivateOutcome, at wire.PrivateHeld, text []byte) bool {
	var found []sift.Found
	if at.In == wire.HeldModule {
		at.Blind = true
		got.Apart++
	} else if found, at.Blind = sifts(text); at.Blind {
		got.Blind++
	}
	for kind := sift.PrivateKey; kind.String() != ""; kind++ {
		if len(got.All) < int(kind) {
			got.All = append(got.All, sift.Found{Kind: kind})
		}
		for _, f := range found {
			if f.Kind != kind {
				continue
			}
			if got.All[kind-1].Number += f.Number; len(at.Found) < mostHeld {
				at.Found = append(at.Found, f)
			} else {
				at.More++
			}
		}
	}
	if len(at.Found) == 0 && !at.Blind {
		return false
	}
	all := append(got.Held, at)
	for i := len(all) - 1; i > 0 && grave(all[i]) < grave(all[i-1]); i-- {
		all[i], all[i-1] = all[i-1], all[i]
	}
	if len(all) > mostHeld {
		all = all[:mostHeld]
		got.More++
	}
	got.Held = all
	return true
}

// grave says how soon a place has to stand in an answer: the kinds go from the gravest on.
func grave(h wire.PrivateHeld) int {
	if len(h.Found) > 0 {
		return int(h.Found[0].Kind)
	} else if h.In == wire.HeldModule {
		return 101
	}
	return 100
}

type outFile struct {
	wire.PrivateOutFile
	path string
}

// readFiles reads the list of a sandbox, in which a path can have any byte but a zero. It gives those
// that were written last, or only the one with this ID, and how many there are.
func readFiles(b []byte, id string) (last []*outFile, n int) {
	for {
		line, rest, whole := bytes.Cut(b, []byte{0})
		if !whole { // the last one can be cut off
			return last, n
		}
		b = rest
		f := strings.SplitN(string(line), " ", 3)
		if len(f) != 3 || !fs.ValidPath(strings.ToValidUTF8(f[2], "?")) || f[2] == "." || f[2] == "files/all" { // that says that the chosen files are whole
			continue
		}
		if n++; len(f[2]) > mostPath {
			continue
		}
		size, _ := strconv.ParseInt(f[0], 10, 64)
		at, _ := strconv.ParseFloat(f[1], 64)
		sum := sha256.Sum256([]byte(f[2]))
		x := &outFile{wire.PrivateOutFile{ID: hex.EncodeToString(sum[:16]), Size: size, At: int64(at * 1000), Given: strings.HasPrefix(f[2], "files/")}, f[2]}
		if id != "" {
			if x.ID == id {
				return []*outFile{x}, n
			}
			continue
		}
		last = append(last, x)
		for i := len(last) - 1; i > 0 && last[i-1].At < last[i].At; i-- {
			last[i], last[i-1] = last[i-1], last[i]
		}
		last = last[:min(len(last), mostFiles)]
	}
}

// outFiles gives them, with their names as far as those may show. It can be asked again, for a sandbox
// that went meanwhile.
func outFiles(got *wire.PrivateOutcome, all []*outFile) {
	got.Files = nil
	for _, x := range all {
		if found, blind := sifts([]byte(x.path)); len(found) == 0 && !blind {
			x.Name = short(x.path, mostOfName)
		}
		got.Files = append(got.Files, x.PrivateOutFile)
	}
}

// short takes the middle out of a long name. Only what was looked at as a whole goes through this.
func short(name string, most int) string {
	all := []rune(name)
	if len(all) <= most {
		return name
	}
	end := most * 2 / 5
	return string(all[:most-end-1]) + "…" + string(all[len(all)-end:])
}

// filesOf reads the list, or one of it, and gives it to then while the sandbox is there.
func (a *App) filesOf(ctx context.Context, id store.PrivateID, file string, then func(b *box.Box, list []*outFile, n int) error) error {
	return a.inPrivate(ctx, id, func(b *box.Box) error {
		var all bytes.Buffer
		if err := b.ListOut(ctx, &all); err != nil {
			return err
		}
		list, n := readFiles(all.Bytes(), file)
		return then(b, list, n)
	}, nil)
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

func (a *App) checkFile(ctx context.Context, id store.PrivateID, file string, got *wire.PrivateOutcome, l *outLook) error {
	var w *weighs
	err := a.filesOf(ctx, id, cmp.Or(file, "none"), func(b *box.Box, list []*outFile, _ int) error {
		if len(list) == 0 {
			return box.ErrNoFile
		}
		l.path, w = list[0].path, &weighs{sum: sha256.New()}
		return b.FileOut(ctx, l.path, w)
	})
	if err != nil {
		return err
	}
	got.Size, l.size, l.sum, l.name = w.n, w.n, string(w.sum.Sum(nil)), "taken out"
	heldIn(got, wire.PrivateHeld{In: wire.HeldName}, []byte(l.path))
	if len(got.Held) == 0 {
		got.Name, l.name = short(l.path, mostOfName), nameFor(path.Base(l.path))
	}
	heldIn(got, wire.PrivateHeld{In: wire.HeldFile}, w.first)
	return nil
}

// nameFor makes a name that each system takes as the name of a file and as nothing else.
func nameFor(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" .-_()", r) {
			return r
		}
		return '_'
	}, name)
	name = strings.Trim(short(name, 100), " .")
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	if stem = strings.TrimSpace(stem); name == "" || slices.Contains([]string{"CON", "PRN", "AUX", "NUL"}, stem) || len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) {
		name = "_" + name
	}
	return name
}

// grows takes a quarter more room each time, where a buffer takes twice as much.
type grows []byte

func (g *grows) Write(b []byte) (int, error) {
	*g = append(*g, b...)
	return len(b), nil
}

func (a *App) commitsOf(ctx context.Context, id store.PrivateID, then func(*git.History) error) error {
	var all grows
	return a.inPrivate(ctx, id, func(b *box.Box) error { all = nil; return b.CommitsOut(ctx, &all) }, func() error {
		h, err := git.ReadHistory(all)
		if err != nil {
			return err
		}
		return then(h)
	})
}

var outIn = []string{git.PartMessage: wire.HeldMessage, git.PartPeople: wire.HeldPeople, git.PartName: wire.HeldName, git.PartFile: wire.HeldFile, git.PartModule: wire.HeldModule}

func (a *App) checkCommits(ctx context.Context, id store.PrivateID, got *wire.PrivateOutcome, l *outLook) error {
	got.Folders = a.projects()
	return a.commitsOf(ctx, id, func(h *git.History) error {
		got.Commits, l.sum = h.Commits, h.Sum
		names := map[string]bool{} // those that do not show
		for _, x := range h.Parts {
			at := wire.PrivateHeld{In: outIn[x.Is], Commit: x.Commit[:7]}
			if x.Is != git.PartName && !names[x.Name] { // the name itself came before it
				at.Name = short(x.Name, mostOfName)
			}
			if heldIn(got, at, x.Text) && x.Is == git.PartName {
				names[x.Name] = true
			}
			if ctx.Err() != nil {
				return box.ErrNotRead
			}
		}
		return nil
	})
}

// projects gives the folders with a repository that a person linked, or that are right in one. There a
// link, or a repository that is kept elsewhere, does not count: an agent can make one.
func (a *App) projects() (list []string) {
	for _, f := range a.Config().Folders {
		all := []string{f.Path}
		inside, _ := os.ReadDir(f.Path)
		for _, x := range inside {
			if x.IsDir() {
				all = append(all, filepath.Join(f.Path, x.Name()))
			}
		}
		for i, dir := range all {
			if is, err := os.Lstat(filepath.Join(dir, ".git")); err == nil && (i == 0 || is.IsDir()) && !slices.Contains(list, dir) && len(list) < mostFiles {
				if list = append(list, dir); i == 0 {
					break
				}
			}
		}
	}
	slices.Sort(list)
	return list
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
		if sum := sha256.Sum256(all.Bytes()); string(sum[:]) != l.sum {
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
	if runtime.GOOS == "windows" { // so that it warns before it opens this. A disk that does not take it gets the file all the same
		os.WriteFile(place+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o666)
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

// notesAside writes down where git has commits that are not in a project yet, beside what could not be
// cleared before. That it tries once more.
func (a *App) notesAside(dir string) error {
	at := filepath.Join(a.opt.Dir, outNote)
	b, err := os.ReadFile(at)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var left []string
	for x := range strings.SplitSeq(string(b), "\x00") {
		if x != "" && git.ClearAside(x) != nil {
			left = append(left, x)
		}
	}
	if dir != "" {
		left = append(left, dir)
	}
	if len(left) > 0 {
		return store.WriteFile(at, []byte(strings.Join(left, "\x00")))
	} else if err != nil {
		return nil
	}
	return os.Remove(at)
}

// clearsAside is at the start of the app, for one that stopped in the middle of that.
func (a *App) clearsAside() { a.notesAside("") }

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
