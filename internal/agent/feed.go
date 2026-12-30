package agent

import (
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// feedTime is how long a write waits to hear whether the agent is still there.
const feedTime = 250 * time.Millisecond

// settleTime is how long the last write to an agent that is gone can take to end.
const settleTime = 2 * time.Second

// feed is the way in of an agent. A pipe holds only a few kilobytes, and an agent
// can wait with reading until Workmate has read what it says. Workmate writes with
// locks held that the reading needs too, so a write here never waits for the agent:
// what does not fit goes on by itself, in order.
type feed struct {
	to    io.WriteCloser
	fresh atomic.Bool // the agent only just started and does not read yet, so nothing waits for it

	mu     sync.Mutex
	left   []func() (int, error) // what goes out, or has to happen before the rest does
	busy   chan struct{}         // closed when all is written; nothing if nothing is being written
	closed bool
	err    error
	in     int64 // bytes that came in
	out    int64 // and of those, the ones that the agent's process took
}

// Write reports that the agent is gone if that shows at once. If it shows later, the
// end of the agent itself tells it, and read looks what the agent did not get.
func (f *feed) Write(b []byte) (int, error) { return f.put(b, nil) }

// unless is Write for what is left out if off says so once it is its turn. It counts as
// taken then, because nobody has to send it again.
func (f *feed) unless(off *atomic.Bool, b []byte) error {
	_, err := f.put(b, off)
	return err
}

func (f *feed) put(b []byte, off *atomic.Bool) (int, error) {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return 0, errStopped
	}
	if f.err != nil {
		defer f.mu.Unlock()
		return 0, f.err
	}
	behind := f.busy != nil
	b = append([]byte(nil), b...)
	f.in += int64(len(b))
	busy := f.addLocked(func() (int, error) {
		if off != nil && off.Load() {
			return len(b), nil
		}
		return f.to.Write(b)
	})
	f.mu.Unlock()
	if behind || f.fresh.Load() { // behind: the one before this waited already
		return len(b), nil
	}
	late := time.NewTimer(feedTime)
	defer late.Stop()
	select {
	case <-busy:
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.err != nil {
			return 0, f.err
		}
	case <-late.C:
	}
	return len(b), nil
}

// first does something before all that is written from now on goes out. Nobody waits for
// it with a lock held. If it fails, the agent gets nothing more.
func (f *feed) first(do func() error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addLocked(func() (int, error) { return 0, do() })
}

func (f *feed) addLocked(do func() (int, error)) (busy chan struct{}) {
	f.left = append(f.left, do)
	if f.busy == nil {
		f.busy = make(chan struct{})
		go f.write(f.busy)
	}
	return f.busy
}

func (f *feed) write(done chan struct{}) {
	defer close(done)
	for {
		f.mu.Lock()
		if f.err != nil || len(f.left) == 0 {
			f.left, f.busy = nil, nil
			if f.closed {
				f.to.Close()
			}
			f.mu.Unlock()
			return
		}
		do := f.left[0]
		f.left = f.left[1:]
		f.mu.Unlock()
		n, err := do()
		f.mu.Lock()
		f.err = err
		f.out += int64(n)
		f.mu.Unlock()
	}
}

// came is how much came in so far.
func (f *feed) came() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.in
}

// rests gives how much came in, and whether the agent took all of that.
func (f *feed) rests() (int64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.in, f.busy == nil && f.err == nil && !f.closed
}

// lacks reports whether an agent that is gone surely did not get all of the first so
// many bytes.
func (f *feed) lacks(upto int64) bool {
	f.mu.Lock()
	busy := f.busy
	f.mu.Unlock()
	if busy != nil { // the pipe is closed, so this ends now
		select {
		case <-busy:
		case <-time.After(settleTime):
			return false
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.out < upto
}

// Close lets the agent know that nothing more comes, once it has the rest.
func (f *feed) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	if f.busy != nil {
		return nil // write closes it
	}
	return f.to.Close()
}
