package store

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/seal"
	"github.com/leonx03/workmate/internal/sift"
	"github.com/leonx03/workmate/internal/wire"
)

// Private threads are kept apart from the ordinary sessions: in a folder, a list and types of
// their own. What Store does never meets one. In the folder are:
//
//	keys/<id>      the key of a thread, locked for this user of this computer
//	keys/<id>.now  how much text there is, locked with that key
//	keys/user      what opens the keys, only where Windows does not do that
//	threads/<id>   the text, in parts that are only added, locked with that key
//
// Only a mark in the place of a key says that the rest of a thread may go. Create begins with that
// mark and writes the key over it last. Delete begins by writing it over the key, and removes its
// file last. So a thread is there from the moment that its key is, and until that is written over.
// Whatever else is gone or damaged, also a key, refuses the thread, and all of it stays as it is.
//
// Each part is locked together with the ID, its place and the part before it, and <id>.now says
// which part is the last. So a part cannot be changed, swapped, repeated, left out or moved to
// another thread, and the text cannot be cut or put back to what it was. What nobody can see is
// that all files of a thread were put back together.

var (
	// ErrPrivate is a thread of which something is missing or was changed, also if a newer
	// version wrote it.
	ErrPrivate = errors.New("this thread is damaged or was changed, so it is not opened")
	// ErrNoKey is a thread without the file of its key. That can come back, so nothing is removed,
	// and the next start has the thread again.
	ErrNoKey = errors.New("the key of this thread is not there")
	// ErrRest says that a thread is deleted and nobody can open it any more, but that a file of
	// it is still there. Deleting it again, Sweep and the next start try that again. Only if the
	// mark could not be written does the next start give ErrNoKey, and a person deletes it again.
	ErrRest = errors.New("this thread is deleted, but a locked rest of it could not be removed yet")

	ErrPrivateLarge = errors.New("this is too large for one part of a thread")
	errPrivateText  = errors.New("this cannot be written in a thread")
	errPrivateJSON  = errors.New("a private thread is only written out by PrivateJSON")
)

// PrivateID names a private thread. It is not a string, so the compiler refuses it for a
// function of ordinary sessions.
type PrivateID struct{ id string }

func (x PrivateID) String() string { return x.id }

// ReadPrivateID reads one that came from outside. It does not say that there is such a thread.
func ReadPrivateID(s string) (x PrivateID, ok bool) {
	if !goodID.MatchString(s) {
		return x, false
	}
	return PrivateID{s}, true
}

// PrivateAbout is what is known of a private thread besides its steps. All of it is locked.
type PrivateAbout struct {
	Title    string          `json:"title,omitempty"`
	Computer string          `json:"computer,omitempty"`
	Account  string          `json:"account,omitempty"`
	Model    string          `json:"model,omitempty"`
	Files    []string        `json:"files,omitempty"`   // their names
	Choices  []laid.Question `json:"choices,omitempty"` // that were laid down
	Waits    bool            `json:"waits,omitempty"`   // the app did not say yet that it began
	Talk     string          `json:"talk,omitempty"`    // how its agent calls the conversation
	Ask      *PrivateAsk     `json:"ask,omitempty"`     // if another thread asked for it
	Key      string          `json:"key,omitempty"`     // the key change in which it chooses, if it is for that
	Once     string          `json:"once,omitempty"`    // of the press that started it, so that one that is sent again does not
	Keep     bool            `json:"keep,omitempty"`    // a person wants it to stay, also a day after its end
}

// PrivateAsk is what a private thread has to do with the one that asked for it.
type PrivateAsk struct {
	ID     string        `json:"id"`
	Part   int           `json:"part"`             // its number of those that began with the same yes, from 1
	Tries  int           `json:"tries,omitempty"`  // how often it gave no good answer
	Asked  bool          `json:"asked,omitempty"`  // Workmate asked for the answer last, and not a person for something else
	Answer []laid.Answer `json:"answer,omitempty"` // in the texts that were laid down
	Done   bool          `json:"done,omitempty"`   // there comes no answer any more
}

// Format keeps it out of logs and errors.
func (PrivateAsk) Format(f fmt.State, _ rune) { io.WriteString(f, "(not shown)") }

// Over says whether the one that asked has nothing to wait for.
func (a *PrivateAsk) Over() bool { return a == nil || a.Done || len(a.Answer) > 0 }

// Format keeps it out of logs and errors, whatever verb somebody uses. It cannot do that for one in
// a field with a small letter: fmt shows those itself. So nothing prints a struct that has one.
func (PrivateAbout) Format(f fmt.State, _ rune) { io.WriteString(f, "(not shown)") }

// These are never JSON by accident, such as in an answer to an ordinary request: PrivateJSON is the
// only way.
func (PrivateID) MarshalJSON() ([]byte, error)    { return nil, errPrivateJSON }
func (PrivateAbout) MarshalJSON() ([]byte, error) { return nil, errPrivateJSON }
func (PrivateEvent) MarshalJSON() ([]byte, error) { return nil, errPrivateJSON }

// PrivateStep is a step on its way to a person, after the check. With a Stop it has none of its words.
type PrivateStep struct {
	wire.Event
	Stop *PrivateStop `json:"stop,omitempty"`
}

// PrivateStop is why the check held a step back: what it found, or that it could not look.
type PrivateStop struct {
	Found []sift.Found `json:"found,omitempty"`
	Blind bool         `json:"blind,omitempty"`
}

// PrivateJSON writes a private thread and steps of it for the page of a person who may read it. goes
// is when it clears itself up, in Unix milliseconds, or nothing, busy that a turn goes on, and holds
// that who asked did not hear its answer yet.
func PrivateJSON(x PrivateThread, steps []PrivateStep, goes int64, busy, holds bool) ([]byte, error) {
	x.Once, x.Talk = "", ""
	return json.Marshal(struct {
		ID string `json:"id"`
		keptAbout
		Began   int64         `json:"began"`
		Updated int64         `json:"updated"`
		Last    int64         `json:"last"`
		Goes    int64         `json:"goes,omitempty"`
		Busy    bool          `json:"busy,omitempty"`
		Holds   bool          `json:"holds,omitempty"`
		Steps   []PrivateStep `json:"steps,omitempty"`
	}{x.ID.id, keptAbout(x.PrivateAbout), x.Began, x.Updated, x.Last, goes, busy, holds, steps})
}

// keptAbout is PrivateAbout as it is written in a part, before that is locked.
type keptAbout PrivateAbout

func (a PrivateAbout) clone() PrivateAbout {
	a.Files, a.Choices = slices.Clone(a.Files), slices.Clone(a.Choices)
	for i := range a.Choices {
		a.Choices[i].Choices = slices.Clone(a.Choices[i].Choices)
	}
	if a.Ask != nil {
		ask := *a.Ask
		ask.Answer = slices.Clone(ask.Answer)
		a.Ask = &ask
	}
	return a
}

// PrivateThread is one in the list.
type PrivateThread struct {
	PrivateAbout
	ID             PrivateID
	Began, Updated int64 // Unix milliseconds
	Last           int64 // the number of the last step
}

// PrivateEvent is a step of a private thread. It has a type of its own, so that it does not go
// to an ordinary session by accident.
type PrivateEvent struct{ wire.Event }

// Format keeps it out of logs and errors.
func (PrivateEvent) Format(f fmt.State, _ rune) { io.WriteString(f, "(not shown)") }

// PrivateRefused is a thread that is there and cannot be opened. It can be deleted.
type PrivateRefused struct {
	ID  PrivateID
	Err error
}

// Private is a folder of private threads.
type Private struct {
	text, keys string // folders
	unlock     func()
	alone      bool // the disk has locks, so no other server has the folders

	using sync.RWMutex // held for reading by each call until it is done, so that Close waits for those

	// look is held while a new thread looks at the file that opens the keys, so that one at a time
	// does. It is taken before mu.
	look sync.Mutex

	// mu is never held while a file is read or written, or another program has one, except for the
	// file that opens the keys if that is not as it should be. It is not taken by who has the lock
	// of a thread, except at the end of deleting that one.
	mu      sync.RWMutex
	here    *seal.Here // nil as long as there is none
	why     error      // that here could not be opened
	busy    int        // how many calls use here just now, for a thread that is in no list yet
	all     map[PrivateID]*private
	refused map[PrivateID]error
	rests   map[PrivateID]bool          // deleted, with a file that is still there
	going   map[PrivateID]chan struct{} // being deleted, and in no other list; closed once that worked or did not
	closed  bool
}

type private struct {
	mu    sync.Mutex
	id    PrivateID
	key   []byte // nil once it is deleted
	parts []privatePart
	size  int64
	tag   []byte // of the last part
	row   PrivateThread
	seen  map[string]int64 // highest N per Src
}

// privatePart is where a part of the text is.
type privatePart struct {
	at, size int64
	after    []byte // the tag of the part before it
	first, n int64  // its steps
}

// inPart is what a part has in it. Steps stay as they were written, so that one of a newer
// version is not lost.
type inPart struct {
	At    int64             `json:"at"`
	About *keptAbout        `json:"about,omitempty"`
	Steps []json.RawMessage `json:"steps,omitempty"`
}

// privateNow is what <id>.now has in it: the parts that were kept for certain.
type privateNow struct {
	Parts int    `json:"parts"`
	Size  int64  `json:"size"`
	Tag   []byte `json:"tag"`
}

const (
	nowExt   = ".now"
	hereFile = "user"
	padTo    = 256      // so that a short answer cannot be told from another one by its size
	largest  = 64 << 20 // of one part
	partHead = 4 + chacha20poly1305.NonceSizeX
)

// maxPatient is how long a file may be in use by another program. A test makes it shorter.
var maxPatient = 2 * time.Second

// erased is the mark in the place of a key. Nothing that is locked begins like this.
var erased = []byte("deleted\n")

// privateDisk is all that changes something in the folder. A test puts a full disk in its place,
// or looks what a crash would leave behind.
var privateDisk = struct {
	replace func(path string, data []byte) error
	// write puts data at a place in a file that is there, and cuts off what was behind it.
	write  func(path string, at int64, data []byte) error
	remove func(path string) error
}{WriteFile, writeEnd, os.Remove}

func writeEnd(path string, at int64, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return err
	} else if st.Size() < at { // else it would be filled up with nothing
		return ErrPrivate
	}
	if at > 0 {
		if err := f.Truncate(at); err != nil {
			return err
		}
	}
	if _, err := f.WriteAt(data, at); err != nil {
		return err
	}
	return f.Sync()
}

// inUse reports whether Windows says that another program has a file open.
func inUse(err error) bool {
	return runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(5)) || errors.Is(err, syscall.Errno(32)) || errors.Is(err, syscall.Errno(33)))
}

// quietly does something with a file. It waits a moment for another program, such as a scanner,
// and leaves the names of folders out of the error.
func quietly(do func() error) error {
	err := do()
	for began := time.Now(); inUse(err) && time.Since(began) < maxPatient; err = do() {
		time.Sleep(20 * time.Millisecond)
	}
	if p := (*os.PathError)(nil); errors.As(err, &p) {
		return p.Err
	}
	if l := (*os.LinkError)(nil); errors.As(err, &l) {
		return l.Err
	}
	return err
}

func readQuietly(path string) (b []byte, err error) {
	err = quietly(func() (err error) { b, err = os.ReadFile(path); return err })
	return b, err
}

// OpenPrivate opens the folder of private threads, for one program at a time, and finishes what
// was being deleted. The keys have a folder of their own, which can be in that one. A thread that
// cannot be opened does not stop the others: see List.
func OpenPrivate(dir, keys string) (_ *Private, err error) {
	var unlock func()
	var alone bool
	if err := quietly(func() (err error) { unlock, alone, err = lockDir(dir); return err }); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			unlock()
		}
	}()
	p := &Private{text: filepath.Join(dir, "threads"), keys: keys, unlock: unlock, alone: alone,
		all: map[PrivateID]*private{}, refused: map[PrivateID]error{}, rests: map[PrivateID]bool{}, going: map[PrivateID]chan struct{}{}}
	for _, d := range []string{p.keys, p.text} {
		if err := quietly(func() error { return os.MkdirAll(d, 0o700) }); err != nil {
			return nil, err
		}
	}
	for _, d := range []string{dir, filepath.Dir(dir), filepath.Dir(p.keys)} { // each has a new name in it at the first start
		syncDir(d)
	}
	locks, err := inFolder(p.keys)
	if err != nil {
		return nil, err
	}
	text, err := inFolder(p.text)
	if err != nil {
		return nil, err
	}
	p.here, p.why = seal.OpenHere(filepath.Join(p.keys, hereFile))
	for _, name := range locks {
		if id, ok := ReadPrivateID(name); ok {
			if t, err := p.load(id); errors.Is(err, errErased) {
				p.rests[id] = true
			} else if err != nil {
				p.refused[id] = err
			} else {
				p.all[id] = t
			}
		}
	}
	for _, name := range append(slices.Clone(locks), text...) {
		if id, ok := ReadPrivateID(strings.TrimSuffix(name, nowExt)); ok && p.all[id] == nil && p.refused[id] == nil && !p.rests[id] {
			p.refused[id] = ErrNoKey
		}
	}
	for d, names := range map[string][]string{p.keys: locks, p.text: text} {
		for _, name := range names {
			if strings.HasPrefix(name, ".new-") { // of a write that was cut off
				quietly(func() error { return privateDisk.remove(filepath.Join(d, name)) })
			}
		}
	}
	p.sweep()
	return p, nil
}

func inFolder(dir string) (names []string, err error) {
	var list []os.DirEntry
	err = quietly(func() (err error) { list, err = os.ReadDir(dir); return err })
	for _, x := range list {
		names = append(names, x.Name())
	}
	return names, err
}

// PrivateThere reports whether there is something of a private thread in these folders, without
// opening them. If nobody can see that, there is.
func PrivateThere(dir, keys string) bool {
	for _, d := range []string{keys, filepath.Join(dir, "threads")} {
		names, err := inFolder(d)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return true
		}
		for _, name := range names {
			if _, ok := ReadPrivateID(strings.TrimSuffix(name, nowExt)); ok && name != hereFile {
				return true
			}
		}
	}
	return false
}

// enter is the begin of each call. Without an error, leave comes at its end.
func (p *Private) enter() error {
	p.using.RLock()
	if p.closed {
		p.using.RUnlock()
		return os.ErrClosed
	}
	return nil
}

func (p *Private) leave() { p.using.RUnlock() }

// Close lets go of the folder and forgets the keys, once all calls are done. Who comes later hears
// that it is closed, and never that a thread is not there.
func (p *Private) Close() {
	p.using.Lock()
	defer p.using.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, t := range p.all {
		t.mu.Lock()
		t.forget()
		t.mu.Unlock()
	}
	p.here.Forget()
	p.unlock()
}

func (t *private) forget() {
	clear(t.key)
	t.key = nil
}

// aKey is told of each key of a thread that comes into memory. A test looks whether it goes again.
var aKey = func([]byte) {}

var errErased = errors.New("this key was removed")

// load reads all of a thread that has a key. It changes nothing.
func (p *Private) load(id PrivateID) (_ *private, err error) {
	locked, err := readQuietly(p.keyFile(id))
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(locked, erased) {
		return nil, errErased
	}
	p.mu.RLock()
	here, why := p.here, p.why
	p.mu.RUnlock()
	if errors.Is(why, seal.ErrNoFile) {
		return nil, seal.ErrOther
	} else if why != nil {
		return nil, why
	}
	t := &private{id: id, seen: map[string]int64{}, row: PrivateThread{ID: id}}
	defer func() {
		if err != nil {
			t.forget()
		}
	}()
	if t.key, err = here.Open(locked); err != nil {
		return nil, err
	}
	aKey(t.key)
	if len(t.key) != chacha20poly1305.KeySize {
		return nil, seal.ErrOther
	}
	b, err := readQuietly(p.nowFile(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrPrivate
	} else if err != nil {
		return nil, err
	}
	var now privateNow
	if b, _, err = t.open("now", 0, nil, b); err != nil || strictly(b, &now) != nil || now.Parts < 1 {
		return nil, ErrPrivate
	}

	var f *os.File
	err = quietly(func() (err error) { f, err = os.Open(p.textFile(id)); return err })
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrPrivate
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, quietly(func() error { return err })
	}
	for t.size < st.Size() {
		size, in, tag, err := t.next(f, st.Size())
		if errors.Is(err, ErrPrivate) && len(t.parts) >= now.Parts {
			break // a write that broke off: nobody heard that it was kept, and the next one goes over it
		} else if err != nil {
			return nil, err
		}
		if len(t.parts) == 0 && in.About == nil {
			return nil, ErrPrivate
		}
		t.apply(in, size, tag)
		if len(t.parts) == now.Parts && (t.size != now.Size || !bytes.Equal(t.tag, now.Tag)) {
			return nil, ErrPrivate
		}
	}
	if len(t.parts) < now.Parts {
		return nil, ErrPrivate
	}
	return t, nil
}

// next reads the part behind the last one. It gives ErrPrivate if there is no whole one, and
// another error if the disk does not give it.
func (t *private) next(f *os.File, end int64) (size int64, in inPart, tag []byte, err error) {
	var head [4]byte
	if end-t.size < partHead {
		return 0, in, nil, ErrPrivate
	}
	if _, err := f.ReadAt(head[:], t.size); err != nil {
		return 0, in, nil, quietly(func() error { return err })
	}
	size = 4 + int64(binary.LittleEndian.Uint32(head[:]))
	if size > end-t.size || size > largest {
		return 0, in, nil, ErrPrivate
	}
	in, tag, err = t.read(f, privatePart{at: t.size, size: size, after: t.tag}, len(t.parts))
	return size, in, tag, err
}

// read opens part i.
func (t *private) read(f *os.File, x privatePart, i int) (in inPart, tag []byte, err error) {
	b := make([]byte, x.size)
	if _, err := f.ReadAt(b, x.at); errors.Is(err, io.EOF) {
		return in, nil, ErrPrivate
	} else if err != nil {
		return in, nil, quietly(func() error { return err })
	}
	plain, tag, err := t.open("part", i, x.after, b)
	if err != nil {
		return in, nil, err
	}
	if strictly(plain, &in) != nil {
		return in, nil, ErrPrivate
	}
	return in, tag, nil
}

// strictly refuses what this version does not know, because leaving it out would lose it.
func strictly(b []byte, to any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(to)
}

// apply moves the thread on by a part that is on disk.
func (t *private) apply(in inPart, size int64, tag []byte) {
	t.parts = append(t.parts, privatePart{at: t.size, size: size, after: t.tag, first: t.row.Last + 1, n: int64(len(in.Steps))})
	t.size += size
	t.tag = tag
	if t.row.Last += int64(len(in.Steps)); t.row.Began == 0 {
		t.row.Began = in.At
	}
	t.row.Updated = max(t.row.Updated, in.At)
	if in.About != nil {
		t.row.PrivateAbout = PrivateAbout(*in.About).clone()
	}
	for _, b := range in.Steps {
		if ev := decode(b); ev.Src != "" {
			t.seen[ev.Src] = max(t.seen[ev.Src], ev.N)
		}
	}
}

// about is what a part is locked together with.
func (t *private) about(what string, i int, after []byte) []byte {
	b := fmt.Appendf(nil, "workmate thread 1\n%s\n%s\n%d\n", what, t.id.id, i)
	return append(b, after...)
}

// shut locks a text: its size, a nonce, and the rest, of which the end is the tag.
func (t *private) shut(what string, i int, after []byte, v any) ([]byte, error) {
	plain, err := json.Marshal(v)
	if err != nil {
		return nil, errPrivateText // the other one can have a part of the text
	}
	defer clear(plain)
	if len(plain) > largest/2 {
		return nil, ErrPrivateLarge
	}
	plain = append(plain, bytes.Repeat([]byte{' '}, padTo-len(plain)%padTo)...)
	defer clear(plain)
	lock, err := chacha20poly1305.NewX(t.key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, partHead, partHead+len(plain)+lock.Overhead())
	binary.LittleEndian.PutUint32(out, uint32(cap(out)-4))
	rand.Read(out[4:])
	return lock.Seal(out, out[4:], plain, t.about(what, i, after)), nil
}

// open gives a text that was locked, and its tag.
func (t *private) open(what string, i int, after, b []byte) (plain, tag []byte, err error) {
	lock, err := chacha20poly1305.NewX(t.key)
	if err != nil {
		return nil, nil, err
	}
	if len(b) < partHead+lock.Overhead() || int64(binary.LittleEndian.Uint32(b)) != int64(len(b)-4) {
		return nil, nil, ErrPrivate
	}
	if plain, err = lock.Open(nil, b[4:partHead], b[partHead:], t.about(what, i, after)); err != nil {
		return nil, nil, ErrPrivate
	}
	return plain, tagOf(b), nil
}

func tagOf(b []byte) []byte { return bytes.Clone(b[len(b)-chacha20poly1305.Overhead:]) }

func (p *Private) textFile(id PrivateID) string { return filepath.Join(p.text, id.id) }
func (p *Private) keyFile(id PrivateID) string  { return filepath.Join(p.keys, id.id) }
func (p *Private) nowFile(id PrivateID) string  { return filepath.Join(p.keys, id.id+nowExt) }

// steps makes a part of what is new, and gives that as it can be told.
func (t *private) steps(about *PrivateAbout, evs []wire.Event) (in inPart, out []PrivateEvent, err error) {
	in = inPart{At: time.Now().UnixMilli(), About: (*keptAbout)(about)}
	seen := map[string]int64{}
	for _, ev := range evs {
		if ev.Src != "" {
			if ev.N <= max(t.seen[ev.Src], seen[ev.Src]) {
				continue // it came before
			}
			seen[ev.Src] = ev.N
		}
		if ev.At == 0 {
			ev.At = in.At
		}
		ev.Seq = 0
		b, err := json.Marshal(ev)
		if err != nil {
			return in, nil, errPrivateText
		}
		in.Steps = append(in.Steps, b)
		ev.Seq = t.row.Last + int64(len(in.Steps))
		out = append(out, PrivateEvent{ev})
	}
	return in, out, nil
}

// locks gives what locks the key of a new thread, and that is always what is in the file now.
// Without an error, done comes once that thread is in a list or taken back.
func (p *Private) locks() (*seal.Here, error) {
	p.look.Lock()
	defer p.look.Unlock()
	p.mu.RLock()
	here, err := p.here, p.why
	p.mu.RUnlock()
	if err == nil { // then nobody else puts another one in its place
		err = here.In(filepath.Join(p.keys, hereFile))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		if here, err = p.another(err); err != nil {
			return nil, err
		}
		p.here.Forget()
		p.here, p.why = here, nil
	}
	p.busy++
	return here, nil
}

func (p *Private) done() {
	p.mu.Lock()
	p.busy--
	p.mu.Unlock()
}

// another gives what is in the file, if that is not what is in memory. err says what is wrong. It
// makes the file if there is none or it is damaged, but only if no thread can need the one that
// was there. p.mu is held.
func (p *Private) another(err error) (*seal.Here, error) {
	file := filepath.Join(p.keys, hereFile)
	here := (*seal.Here)(nil)
	needed := len(p.all)+len(p.refused)+len(p.going)+p.busy > 0
	if !needed {
		needed = p.others()
		here, err = seal.OpenHere(file) // a person can have repaired it, or another server made it
	}
	none, damaged := errors.Is(err, seal.ErrNoFile), errors.Is(err, seal.ErrOther) || errors.Is(err, seal.ErrShown)
	switch {
	case none && needed: // it was there, and may come back
		err = seal.ErrOther
	case none:
		if here, err = seal.NewHere(file); errors.Is(err, seal.ErrOther) { // another server was first
			here, err = seal.OpenHere(file)
		}
	case damaged && !needed && p.alone: // else another server could be at it too
		here, err = seal.RenewHere(file)
	}
	return here, err // also if it could not be read just now: then it can be a good one
}

// others reports whether the folders can have a thread that is in no list here: on a disk without
// locks another server can have made one. p.mu is held.
func (p *Private) others() bool {
	for _, d := range []string{p.keys, p.text} {
		names, err := inFolder(d)
		if err != nil {
			return true
		}
		for _, name := range names {
			if id, ok := ReadPrivateID(strings.TrimSuffix(name, nowExt)); ok && name != hereFile && !p.rests[id] {
				return true
			}
		}
	}
	return false
}

// Create makes a private thread with its first steps. When it returns, all of it is on disk.
func (p *Private) Create(about PrivateAbout, evs ...wire.Event) (PrivateThread, []PrivateEvent, error) {
	none := func(err error) (PrivateThread, []PrivateEvent, error) { return PrivateThread{}, nil, err }
	if err := p.enter(); err != nil {
		return none(err)
	}
	defer p.leave()
	here, err := p.locks()
	if err != nil {
		return none(err)
	}
	defer p.done()
	id := PrivateID{NewID()}
	t := &private{id: id, key: make([]byte, chacha20poly1305.KeySize), seen: map[string]int64{}, row: PrivateThread{ID: id}}
	kept := false
	defer func() {
		if !kept {
			t.forget()
		}
	}()
	rand.Read(t.key)
	aKey(t.key)
	in, out, err := t.steps(&about, evs)
	if err != nil {
		return none(err)
	}
	part, err := t.shut("part", 0, nil, in)
	if err != nil {
		return none(err)
	}
	now, err := t.now(1, int64(len(part)), tagOf(part))
	if err != nil {
		return none(err)
	}
	key, err := here.Lock(t.key)
	if err != nil {
		return none(err)
	}
	for _, x := range []struct {
		path string
		data []byte
	}{{p.keyFile(id), erased}, {p.nowFile(id), now}, {p.textFile(id), part}, {p.keyFile(id), key}} {
		if err = quietly(func() error { return privateDisk.replace(x.path, x.data) }); err != nil {
			break
		}
	}
	if err == nil {
		// Windows can lose a new name if the power goes, and then the mark would be there again. This
		// syncs the key under its own name, and changes nothing.
		err = quietly(func() error { return privateDisk.write(p.keyFile(id), int64(len(key)), nil) })
	}
	if err == nil {
		// The file can have changed since the look at it. From here on the folder shows that there is a
		// thread that needs it.
		if err = here.In(filepath.Join(p.keys, hereFile)); errors.Is(err, seal.ErrNoFile) {
			err = seal.ErrOther
		}
	}
	if err != nil {
		if p.erase(id) == nil { // else the disk refuses all, and it can be there after the next start
			p.mu.Lock()
			p.rests[id] = true
			p.mu.Unlock()
			p.clear(id)
		}
		return none(err)
	}
	t.apply(in, int64(len(part)), tagOf(part))
	row := t.told()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.all[id], kept = t, true
	return row, out, nil
}

func (t *private) now(parts int, size int64, tag []byte) ([]byte, error) {
	return t.shut("now", 0, nil, privateNow{parts, size, tag})
}

func (t *private) told() PrivateThread {
	row := t.row
	row.PrivateAbout = row.clone()
	return row
}

// get gives a thread with its lock held. One that is being deleted is waited for, because nobody
// knows before whether that works.
func (p *Private) get(id PrivateID) (*private, error) {
	for {
		p.mu.RLock()
		t, refused, going := p.all[id], p.refused[id], p.going[id]
		p.mu.RUnlock()
		switch {
		case going != nil:
			<-going
		case refused != nil:
			if !passes(refused) {
				return nil, refused
			} else if err := p.again(id); err != nil {
				return nil, err
			}
		case t == nil:
			return nil, ErrUnknown
		default:
			t.mu.Lock()
			if t.key != nil {
				return t, nil
			}
			t.mu.Unlock() // it was deleted meanwhile, or refused
		}
	}
}

// PrivatePasses says of an error with which a thread was refused whether it can be over by itself: the
// disk gave one, or another program had a file. What is damaged or not there stays so until a start.
func PrivatePasses(err error) bool { return passes(err) }

// PrivateAway says of such an error that the key is not there or does not open here. That can be over
// at another start, so it is no proof that the thread is damaged.
func PrivateAway(err error) bool {
	return err != nil && !passes(err) && !errors.Is(err, ErrPrivate)
}

func passes(err error) bool {
	return err != nil && !slices.ContainsFunc([]error{ErrPrivate, ErrNoKey, seal.ErrOther, seal.ErrShown, seal.ErrNoFile}, func(x error) bool { return errors.Is(err, x) })
}

// again loads a refused thread once more.
func (p *Private) again(id PrivateID) error {
	p.mu.Lock()
	if passes(p.why) {
		p.here, p.why = seal.OpenHere(filepath.Join(p.keys, hereFile))
	}
	p.busy++ // somebody can delete it meanwhile, and then it is in no list
	p.mu.Unlock()
	defer p.done()
	t, err := p.load(id)
	if errors.Is(err, os.ErrNotExist) {
		err = ErrNoKey
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refused[id] == nil { // somebody else did this just now, or deletes it
		if t != nil {
			t.forget()
		}
		return nil
	} else if err != nil {
		p.refused[id] = err
		return err
	}
	delete(p.refused, id)
	p.all[id] = t
	return nil
}

// add keeps a part. If that fails, the thread is as it was before. Only if the disk refuses even to
// take the part away again, and nothing is added before the next start, it can be there after that.
func (p *Private) add(t *private, in inPart) error {
	b, err := t.shut("part", len(t.parts), t.tag, in)
	if err != nil {
		return err
	}
	now, err := t.now(len(t.parts)+1, t.size+int64(len(b)), tagOf(b))
	if err != nil {
		return err
	}
	path := p.textFile(t.id)
	err = quietly(func() error { return privateDisk.write(path, t.size, b) })
	if err == nil {
		err = quietly(func() error { return privateDisk.replace(p.nowFile(t.id), now) })
	}
	if err != nil {
		if !errors.Is(err, ErrPrivate) {
			quietly(func() error { return privateDisk.write(path, t.size, nil) }) // else the next one does it
		}
		if errors.Is(err, os.ErrNotExist) {
			return ErrPrivate // somebody took the text away, and nothing is made in its place
		}
		return err
	}
	t.apply(in, int64(len(b)), tagOf(b))
	return nil
}

// Append keeps steps, all or none, and returns the new ones with their number. One that came
// before from the same Src is left out. When it returns, they are on disk.
func (p *Private) Append(id PrivateID, evs ...wire.Event) ([]PrivateEvent, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	t, err := p.get(id)
	if err != nil {
		return nil, err
	}
	defer t.mu.Unlock()
	in, out, err := t.steps(nil, evs)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	if err := p.add(t, in); err != nil {
		return nil, err
	}
	return out, nil
}

// Change keeps something else of a thread, such as another title.
func (p *Private) Change(id PrivateID, change func(*PrivateAbout)) error {
	if err := p.enter(); err != nil {
		return err
	}
	defer p.leave()
	t, err := p.get(id)
	if err != nil {
		return err
	}
	defer t.mu.Unlock()
	about := t.row.clone()
	change(&about)
	return p.add(t, inPart{At: time.Now().UnixMilli(), About: (*keptAbout)(&about)})
}

// Thread gives one of the list. Its error says whether there is none or it cannot be opened.
func (p *Private) Thread(id PrivateID) (PrivateThread, error) {
	if err := p.enter(); err != nil {
		return PrivateThread{}, err
	}
	defer p.leave()
	t, err := p.get(id)
	if err != nil {
		return PrivateThread{}, err
	}
	defer t.mu.Unlock()
	return t.told(), nil
}

// Empty reports whether nothing of any thread is here: also none that is refused, that is being
// deleted, or of which a rest stayed.
func (p *Private) Empty() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.all)+len(p.refused)+len(p.going)+len(p.rests) == 0
}

// List gives all threads, the last used first, and those that cannot be opened. One that is being
// deleted just now is in neither; Empty counts it.
func (p *Private) List() (list []PrivateThread, refused []PrivateRefused) {
	p.mu.RLock()
	all := slices.Collect(maps.Values(p.all))
	for _, id := range inOrder(maps.Keys(p.refused)) {
		refused = append(refused, PrivateRefused{id, p.refused[id]})
	}
	closed := p.closed
	p.mu.RUnlock()
	rows := []*PrivateThread{} // sorting these themselves would put a copy of all that sorts in the program
	for _, t := range all {
		t.mu.Lock()
		if t.key != nil || closed {
			x := t.told()
			rows = append(rows, &x)
		}
		t.mu.Unlock()
	}
	slices.SortFunc(rows, func(a, b *PrivateThread) int {
		if a.Updated != b.Updated {
			return int(min(max(b.Updated-a.Updated, -1), 1))
		}
		return strings.Compare(a.ID.id, b.ID.id)
	})
	for _, x := range rows {
		list = append(list, *x)
	}
	return list, refused
}

// inOrder sorts IDs as plain texts, for the same reason.
func inOrder(ids iter.Seq[PrivateID]) (list []PrivateID) {
	plain := []string{}
	for id := range ids {
		plain = append(plain, id.id)
	}
	slices.Sort(plain)
	for _, s := range plain {
		list = append(list, PrivateID{s})
	}
	return list
}

// Events returns at most limit steps with a number between after and before, in the same way as
// those of a Store.
func (p *Private) Events(id PrivateID, after, before int64, limit int) ([]PrivateEvent, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	t, err := p.get(id)
	if err != nil {
		return nil, err
	}
	defer t.mu.Unlock()
	from, to := max(after, 0), t.row.Last
	if before > 0 {
		to = min(before-1, to)
	}
	if to-from > int64(limit) {
		if after > 0 {
			to = from + int64(limit)
		} else {
			from = to - int64(limit)
		}
	}
	out := []PrivateEvent{}
	if from >= to {
		return out, nil
	}
	var f *os.File
	if err := quietly(func() (err error) { f, err = os.Open(p.textFile(id)); return err }); errors.Is(err, os.ErrNotExist) {
		return nil, ErrPrivate
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	for i, x := range t.parts {
		if x.n == 0 || x.first+x.n-1 <= from || x.first > to {
			continue
		}
		in, _, err := t.read(f, x, i)
		if err != nil {
			return nil, err
		}
		for j, b := range in.Steps {
			if seq := x.first + int64(j); seq > from && seq <= to {
				ev := decode(b)
				ev.Seq = seq
				out = append(out, PrivateEvent{ev})
			}
		}
	}
	return out, nil
}

// Delete removes a thread, also one that cannot be opened: first its key, and then the rest. With
// any error but ErrRest it is not deleted. If the disk then left something else in the place of its
// key, it is refused from now on, so that it takes no steps that the next start would not have.
// Nothing remembers that it had to go: who wants that calls it until it works.
func (p *Private) Delete(id PrivateID) error {
	if err := p.enter(); err != nil {
		return err
	}
	defer p.leave()
	p.mu.Lock()
	for p.going[id] != nil {
		going := p.going[id]
		p.mu.Unlock()
		<-going
		p.mu.Lock()
	}
	t, refused, rest := p.all[id], p.refused[id], p.rests[id]
	if t == nil && refused == nil {
		p.mu.Unlock()
		if !rest {
			return ErrUnknown
		}
		return p.clear(id)
	}
	done := make(chan struct{})
	p.going[id] = done
	delete(p.all, id)
	delete(p.refused, id)
	p.mu.Unlock()

	if t != nil {
		t.mu.Lock() // what is being added to it goes first
	}
	err := p.erase(id)
	stands := err != nil && t != nil && p.stands(t)
	if t != nil {
		if !stands {
			t.forget()
		}
		t.mu.Unlock()
	}
	p.mu.Lock()
	switch {
	case err == nil:
		p.rests[id] = true
	case stands:
		p.all[id] = t
	case t != nil:
		p.refused[id] = ErrPrivate
	default:
		p.refused[id] = refused
	}
	delete(p.going, id)
	close(done)
	p.mu.Unlock()
	if err != nil {
		return err
	}
	return p.clear(id)
}

// erase puts the mark in the place of a key. It writes over the key itself, because a small file
// that only loses its name can often be read back. If that fails, removing the file is enough.
func (p *Private) erase(id PrivateID) error {
	path := p.keyFile(id)
	err := quietly(func() error {
		st, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			return privateDisk.replace(path, erased)
		} else if err != nil {
			return err
		}
		over := make([]byte, max(st.Size(), int64(len(erased))))
		copy(over, erased)
		return privateDisk.write(path, 0, over)
	})
	if err == nil {
		return nil
	}
	err = quietly(func() error { return privateDisk.remove(path) })
	if err == nil || errors.Is(err, os.ErrNotExist) {
		syncDir(p.keys)
		return nil
	}
	// The mark can be there although the disk gave an error, and the next start goes by the file.
	if b, e := readQuietly(path); e == nil && bytes.HasPrefix(b, erased) {
		return nil
	}
	return err
}

// stands reports whether the key of a thread is still in its file.
func (p *Private) stands(t *private) bool {
	b, err := readQuietly(p.keyFile(t.id))
	if err != nil {
		return false
	}
	p.mu.RLock()
	here := p.here
	p.mu.RUnlock()
	key, err := here.Open(b)
	defer clear(key)
	return err == nil && bytes.Equal(key, t.key)
}

// clear removes what is left of a deleted thread, or gives ErrRest. The file with the mark goes last,
// because without it the next start would not know that the rest may go.
func (p *Private) clear(id PrivateID) error {
	for _, path := range []string{p.textFile(id), p.nowFile(id), p.keyFile(id)} {
		err := quietly(func() error { return privateDisk.remove(path) })
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return ErrRest
		}
		syncDir(filepath.Dir(path))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.rests, id)
	return nil
}

func (p *Private) sweep() (left int) {
	p.mu.RLock()
	rests := slices.Collect(maps.Keys(p.rests))
	p.mu.RUnlock()
	for _, id := range rests {
		if p.clear(id) != nil {
			left++
		}
	}
	return left
}

// Sweep tries again to remove what is left of deleted threads, and says of how many that did not
// work. Nobody can open those.
func (p *Private) Sweep() int {
	if p.enter() != nil {
		p.mu.RLock()
		defer p.mu.RUnlock()
		return len(p.rests)
	}
	defer p.leave()
	return p.sweep()
}
