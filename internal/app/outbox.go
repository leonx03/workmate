package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"sync"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const maxBatch = 500

// outbox holds what the server has not confirmed yet. Finished steps are also
// on disk, so they outlive the app.
type outbox struct {
	mu    sync.Mutex
	file  *os.File
	size  int64  // of what is on disk and not confirmed
	src   string // this run of the app
	n     int64
	queue []wire.Posted
	wake  chan struct{}
	empty *sync.Cond
}

func openOutbox(path string) (*outbox, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	o := &outbox{file: f, src: store.NewID(), wake: make(chan struct{}, 1)}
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
		}
	}
	return o, nil
}

func (o *outbox) add(session string, ev wire.Event) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if ev.Kind == wire.Delta {
		if n := len(o.queue); n > 0 && o.queue[n-1].Session == session && o.queue[n-1].Event.Kind == wire.Delta {
			o.queue[n-1].Event.Text += ev.Text
		} else {
			o.queue = append(o.queue, wire.Posted{Session: session, Event: ev})
		}
	} else {
		o.n++
		ev.Src, ev.N = o.src, o.n
		p := wire.Posted{Session: session, Event: ev}
		o.queue = append(o.queue, p)
		if b, err := json.Marshal(p); err == nil {
			// Not opened for appending: Windows then refuses to empty the file.
			n, _ := o.file.WriteAt(append(b, '\n'), o.size)
			o.size += int64(n)
		}
	}
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// run sends until ctx ends. send must return nil only once the server has it.
func (o *outbox) run(ctx context.Context, send func(context.Context, []byte) error, wait func(context.Context)) {
	stop := context.AfterFunc(ctx, func() { o.mu.Lock(); o.empty.Broadcast(); o.mu.Unlock() })
	defer stop()
	for ctx.Err() == nil {
		o.mu.Lock()
		// Copied, because add may still lengthen the last piece of text.
		batch := append([]wire.Posted(nil), o.queue[:min(len(o.queue), maxBatch)]...)
		o.queue = o.queue[len(batch):]
		o.mu.Unlock()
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
		o.mu.Lock()
		if err != nil {
			// Text of an unfinished answer is no use later: the finished
			// answer follows.
			keep := []wire.Posted{}
			for _, p := range batch {
				if p.Event.Kind != wire.Delta {
					keep = append(keep, p)
				}
			}
			o.queue = append(keep, o.queue...)
		} else if len(o.queue) == 0 {
			o.queue = nil
			o.file.Truncate(0)
			o.size = 0
			o.empty.Broadcast()
		}
		o.mu.Unlock()
		if err != nil {
			wait(ctx)
		}
	}
}

// drained waits until everything was sent once.
func (o *outbox) drained(ctx context.Context) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for o.size > 0 && ctx.Err() == nil {
		o.empty.Wait()
	}
}

func eachLine(b []byte, prefix string, do func([]byte)) {
	for _, l := range bytes.Split(b, []byte{'\n'}) {
		if v, ok := bytes.CutPrefix(l, []byte(prefix)); ok {
			do(v)
		}
	}
}
