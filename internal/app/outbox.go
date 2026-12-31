package app

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	maxBatch = 500
	maxBytes = 8 << 20 // of what is sent at once, about; the server takes four times that
)

// outbox holds what the server has not confirmed yet. Finished steps are also
// on disk, so they outlive the app and a power cut.
type outbox struct {
	disk sync.Mutex // held while the file changes; taken before mu
	file *os.File
	size int64  // of what is on disk and not confirmed
	tail []byte // what could not be written; it goes first the next time

	mu    sync.Mutex
	src   string // this run of the app
	n     int64
	queue []wire.Posted
	left  int // finished steps that the server does not have
	wake  chan struct{}
	empty *sync.Cond

	// Finished steps go in order, so a count says which the server has.
	put, got int64
	last     map[string]int64 // of each session with steps that are not there yet: the last of those
	waits    []stepWait
}

// stepWait waits until the server has this many finished steps.
type stepWait struct {
	upto int64
	over chan struct{}
}

func openOutbox(path string) (*outbox, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	o := &outbox{file: f, src: store.NewID(), wake: make(chan struct{}, 1), last: map[string]int64{}}
	o.empty = sync.NewCond(&o.mu)
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			break // the end, or a last line that was cut off
		}
		o.size += int64(len(line))
		var p wire.Posted
		if json.Unmarshal(line, &p) == nil {
			o.queue = append(o.queue, p)
			o.puts(p.Session)
		}
	}
	o.left = len(o.queue)
	return o, nil
}

// add takes a step. When it returns without an error, a finished step is on
// disk. With one it is still sent, if the server can be reached before the app
// stops. A piece of an unfinished answer does not wait for the disk.
func (o *outbox) add(session string, ev wire.Event) error {
	if ev.Kind == wire.Delta {
		o.mu.Lock()
		defer o.mu.Unlock()
		if n := len(o.queue); n > 0 && o.queue[n-1].Session == session && o.queue[n-1].Event.Kind == wire.Delta {
			o.queue[n-1].Event.Text += ev.Text
		} else {
			o.queue = append(o.queue, wire.Posted{Session: session, Event: ev})
		}
		o.ring()
		return nil
	}
	o.disk.Lock()
	defer o.disk.Unlock()
	o.n++
	ev.Src, ev.N = o.src, o.n
	p := wire.Posted{Session: session, Event: ev}
	b, err := json.Marshal(p)
	if err == nil {
		err = o.write(append(b, '\n'))
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.queue = append(o.queue, p)
	o.left++
	o.puts(session)
	o.ring()
	return err
}

// puts counts a finished step. The caller holds the lock.
func (o *outbox) puts(session string) {
	o.put++
	o.last[session] = o.put
}

// write puts a line behind the others. One that is not whole does not count:
// it is written again, in the same place, before the next one.
func (o *outbox) write(line []byte) error {
	o.tail = append(o.tail, line...)
	// Not opened for appending: Windows then refuses to empty the file.
	_, err := o.file.WriteAt(o.tail, o.size)
	if err == nil {
		err = o.file.Sync()
	}
	if err != nil {
		o.file.Truncate(o.size)
		return err
	}
	o.size += int64(len(o.tail))
	o.tail = nil
	return nil
}

// broken reports whether the last step could not be written.
func (o *outbox) broken() bool {
	o.disk.Lock()
	defer o.disk.Unlock()
	return len(o.tail) > 0
}

func (o *outbox) ring() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// batch takes what is sent at once. It is a copy, because add may still
// lengthen the last piece of text.
func (o *outbox) batch() []wire.Posted {
	o.mu.Lock()
	defer o.mu.Unlock()
	n, size := 0, 0
	for n < len(o.queue) && n < maxBatch && (n == 0 || size < maxBytes) {
		size += len(o.queue[n].Event.Text) + len(o.queue[n].Event.Detail)
		n++
	}
	out := append([]wire.Posted(nil), o.queue[:n]...)
	o.queue = o.queue[n:]
	return out
}

// run sends until ctx ends. send must return nil only once the server has it.
func (o *outbox) run(ctx context.Context, send func(context.Context, []byte) error, wait func(context.Context)) {
	stop := context.AfterFunc(ctx, func() { o.mu.Lock(); o.empty.Broadcast(); o.mu.Unlock() })
	defer stop()
	for ctx.Err() == nil {
		batch := o.batch()
		if len(batch) == 0 {
			select {
			case <-o.wake:
			case <-ctx.Done():
			}
			continue
		}
		body, err := json.Marshal(batch)
		if err == nil {
			err = send(ctx, body)
		}
		if err != nil {
			// Text of an unfinished answer is no use later: the finished
			// answer follows.
			keep := []wire.Posted{}
			for _, p := range batch {
				if p.Event.Kind != wire.Delta {
					keep = append(keep, p)
				}
			}
			o.mu.Lock()
			o.queue = append(keep, o.queue...)
			o.mu.Unlock()
			wait(ctx)
			continue
		}
		o.reached(batch)
		o.sent()
	}
}

// reached takes that the server has these steps.
func (o *outbox) reached(batch []wire.Posted) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, p := range batch {
		if p.Event.Kind != wire.Delta {
			o.got++
		}
	}
	maps.DeleteFunc(o.last, func(_ string, n int64) bool { return n <= o.got })
	o.waits = slices.DeleteFunc(o.waits, func(h stepWait) bool {
		if h.upto <= o.got {
			close(h.over)
		}
		return h.upto <= o.got
	})
}

// sent empties the file, once the server has all that is in it.
func (o *outbox) sent() {
	o.disk.Lock() // no step can be on disk and not in the queue now
	defer o.disk.Unlock()
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.queue) > 0 {
		return
	}
	o.queue, o.left = nil, 0
	o.file.Truncate(0)
	o.size, o.tail = 0, nil
	o.empty.Broadcast()
}

// told reports whether the server has every finished step until now.
func (o *outbox) told() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.left == 0
}

// drained waits until everything was sent once.
func (o *outbox) drained(ctx context.Context) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for o.left > 0 && ctx.Err() == nil {
		o.empty.Wait()
	}
}

// hears waits until the server has every finished step of a session until now, whatever others add
// meanwhile. It says no if ctx ended before that.
func (o *outbox) hears(ctx context.Context, session string) bool {
	o.mu.Lock()
	upto := o.last[session]
	if upto <= o.got {
		o.mu.Unlock()
		return true
	}
	h := stepWait{upto, make(chan struct{})}
	o.waits = append(o.waits, h)
	o.mu.Unlock()
	select {
	case <-h.over:
		return true
	case <-ctx.Done():
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.waits = slices.DeleteFunc(o.waits, func(x stepWait) bool { return x.over == h.over })
	return upto <= o.got
}

// unsent has what private threads said and the server does not have yet. It is in memory alone: when
// the app stops it is gone, and then the thread is over.
type unsent struct {
	wake chan struct{}

	mu    sync.Mutex
	src   string // this run of the app
	all   map[string]*unsentOf
	turn  []string // the threads, the one that waits longest first
	bytes int
}

type unsentOf struct {
	n, sent int64
	queue   []json.RawMessage
}

func (u *unsent) open() {
	u.wake, u.src, u.all = make(chan struct{}, 1), store.NewID(), map[string]*unsentOf{}
}

func (u *unsent) rings() {
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

// add takes a step, and says whether there is room for it.
func (u *unsent) add(id string, ev wire.Event) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	x := u.all[id]
	if x == nil {
		x = &unsentOf{}
		u.all[id], u.turn = x, append(u.turn, id)
	}
	x.n++
	ev.Src, ev.N = u.src, x.n
	b, err := json.Marshal(ev)
	if err != nil || u.bytes+len(b) > privateRoom {
		return false
	}
	x.queue = append(x.queue, b)
	u.bytes += len(b)
	u.rings()
	return true
}

// next gives what is sent at once of one thread for which this holds. They take turns.
func (u *unsent) next(may func(id string) bool) (id string, steps []json.RawMessage) {
	u.mu.Lock()
	turn := slices.Clone(u.turn)
	u.mu.Unlock()
	for _, id := range turn {
		if !may(id) {
			continue
		}
		u.mu.Lock()
		x, size := u.all[id], 0
		for x != nil && len(steps) < min(len(x.queue), maxBatch) && (len(steps) == 0 || size < maxBytes) {
			size += len(x.queue[len(steps)])
			steps = append(steps, x.queue[len(steps)])
		}
		if len(steps) > 0 {
			u.turn = append(slices.DeleteFunc(u.turn, func(y string) bool { return y == id }), id)
		}
		u.mu.Unlock()
		if len(steps) > 0 {
			return id, steps
		}
	}
	return "", nil
}

// took is after the server has the first n steps of a thread.
func (u *unsent) took(id string, n int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	x := u.all[id]
	if x == nil { // it was dropped meanwhile
		return
	}
	for _, b := range x.queue[:n] {
		u.bytes -= len(b)
	}
	x.queue, x.sent = slices.Clone(x.queue[n:]), x.sent+int64(n)
}

// drop forgets a thread.
func (u *unsent) drop(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if x := u.all[id]; x != nil {
		for _, b := range x.queue {
			u.bytes -= len(b)
		}
		delete(u.all, id)
		u.turn = slices.DeleteFunc(u.turn, func(y string) bool { return y == id })
	}
}

// waits says whether something of a thread waits, and how many steps the server took.
func (u *unsent) waits(id string) (waits bool, sent int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	x := u.all[id]
	return x != nil && len(x.queue) > 0, cmp.Or(x, &unsentOf{}).sent
}

// record tells what happened in a session, to the server and after a crash. If
// this computer cannot keep it, the session stops: nobody would know later what
// its agent did.
func (a *App) record(session string, ev wire.Event) error {
	err := a.outbox.add(session, ev)
	if err != nil {
		err = errors.New("This computer cannot write down what the agent does, so Workmate stopped it: " + reason(err) + ". Make room on the disk, and then go on.")
		log.Printf("the list of steps cannot be written: %v", err)
		go a.opt.Agent.End(session, err.Error()) // who calls may hold what that needs
	}
	return err
}

// reason is what the system says, without the path.
func reason(err error) string {
	var p *os.PathError
	if errors.As(err, &p) {
		err = p.Err
	}
	return strings.TrimSuffix(err.Error(), ".")
}

func eachLine(b []byte, prefix string, do func([]byte)) {
	for _, l := range bytes.Split(b, []byte{'\n'}) {
		if v, ok := bytes.CutPrefix(l, []byte(prefix)); ok {
			do(v)
		}
	}
}
