package toolbox

import (
	"context"
	"errors"
	"log"
	"time"
)

const (
	freshFor = time.Minute      // so long a list counts as just read, before a call
	readFor  = 15 * time.Minute // and so long for a session that only sees the names
	idleFor  = 5 * time.Minute  // after that a connection is closed
	perTool  = 4                // calls at once
)

// desk is what there is of a tool only while the server runs.
type desk struct {
	signing chan struct{} // held by who renews the sign-in, or takes it away
	joining chan struct{} // held by who connects or reads the list
	calls   chan struct{} // a place for each call

	// The rest goes with the lock of the box.
	line    *line
	read    time.Time
	fails   int       // in a row
	rounds  int       // how often it was away since it last worked
	away    time.Time // until then nothing is tried
	over    bool      // it is being taken away
	anew    bool      // the next sign-in registers Workmate again
	stale   bool      // the service refused the token, whatever its time says
	unsaved *signIn
	cuts    map[int]func()
	last    int
}

func newDesk() *desk {
	return &desk{signing: make(chan struct{}, 1), joining: make(chan struct{}, 1), calls: make(chan struct{}, perTool), cuts: map[int]func(){}}
}

func take(ctx context.Context, c chan struct{}) error {
	select {
	case c <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ErrSlow
	}
}

func (d *desk) hold(ctx context.Context) error { return take(ctx, d.signing) }
func (d *desk) let()                           { <-d.signing }

func (d *desk) cutAll() { // with the lock of the box
	for _, cut := range d.cuts {
		cut()
	}
}

// drop lets go of the connection. Calls that still use it go on, or are cut off by who asked.
func (d *desk) drop() { // with the lock of the box
	if l := d.line; l != nil {
		d.line, l.gone = nil, true
		if l.users == 0 {
			l.close()
		}
	}
}

// waits gives how long a tool counts as away, the first time and after that.
func waits(rounds int) time.Duration {
	return []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute}[min(rounds, 4)-1]
}

// ready gives a connection whose list was just read, so that a call goes by what the service
// says of the action now. Only this part is tried again, never a call.
func (b *Box) ready(ctx context.Context, id string) (*line, error) {
	b.mu.Lock()
	d := b.desks[id]
	b.mu.Unlock()
	if d == nil {
		return nil, ErrNoTool
	}
	if take(ctx, d.joining) != nil {
		return nil, ErrSlow
	}
	defer func() { <-d.joining }()
	b.mu.Lock()
	l, away := d.line, b.opt.Now().Before(d.away)
	good := l != nil && b.opt.Now().Sub(d.read) < freshFor && !l.changed.Load()
	b.mu.Unlock()
	switch {
	case good:
		return l, nil
	case away:
		return nil, ErrAway
	}
	if l != nil {
		if b.list(ctx, id, d, l) == nil {
			return l, nil
		}
		b.mu.Lock()
		if d.line == l {
			d.drop()
		}
		b.mu.Unlock()
	}
	var err error
	for i := range 3 {
		if i > 0 {
			select {
			case <-time.After(b.pause << i):
			case <-ctx.Done():
				return nil, ErrSlow
			}
		}
		if l, err = b.join(ctx, id, d); err == nil {
			return l, nil
		}
		if errors.Is(err, ErrSignIn) { // once more with a new token, and then a person has to do it
			b.mu.Lock()
			again := !d.stale && b.tool(id) != nil && !b.tool(id).SignedOut
			d.stale = d.stale || again
			b.mu.Unlock()
			if again {
				if l, err = b.join(ctx, id, d); err == nil {
					return l, nil
				}
			}
			if errors.Is(err, ErrSignIn) {
				b.signedOut(id)
			}
		}
		if ctx.Err() != nil || !errors.Is(err, ErrAway) {
			break
		}
	}
	if errors.Is(err, ErrAway) || errors.Is(err, ErrSlow) {
		b.mu.Lock()
		if errors.Is(err, ErrSlow) {
			d.fails++
		}
		if d.fails >= 3 {
			d.rounds++
			d.away = b.opt.Now().Add(waits(d.rounds))
			b.seq++
		}
		b.mu.Unlock()
	}
	return nil, err
}

// join connects and reads the list.
func (b *Box) join(ctx context.Context, id string, d *desk) (*line, error) {
	t, err := b.find(id)
	if err != nil {
		return nil, err
	}
	l, err := connect(ctx, b.client, t.Address, func(ctx context.Context) (Secret, error) { return b.token(ctx, id) })
	if err == nil {
		if err = b.list(ctx, id, d, l); err != nil {
			l.close()
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		if errors.Is(err, ErrAway) {
			d.fails++
		}
		return nil, err
	}
	if d.over || b.closed || b.desks[id] != d {
		l.close()
		return nil, ErrNoTool
	}
	d.drop()
	if d.line = l; d.fails > 0 {
		b.seq++
	}
	d.fails, d.rounds, d.away = 0, 0, time.Time{}
	return l, nil
}

// list reads the actions, and puts off what is new or another one.
func (b *Box) list(ctx context.Context, id string, d *desk, l *line) error {
	b.mu.Lock()
	var values []Secret
	if t := b.tool(id); t != nil {
		in, _ := b.unlock(t)
		values = in.values()
	}
	b.mu.Unlock()
	actions, err := l.actions(ctx, values)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tool(id)
	if t == nil {
		return ErrNoTool
	}
	if t = t.clone(); t.merge(actions) {
		if err := b.put(id, t); err != nil {
			log.Printf("tools: the list of actions cannot be written")
			return ErrAway
		}
	}
	d.read = b.opt.Now()
	return nil
}

// merge takes over what a service says now, and reports whether that is anything new. An action
// that is not exactly what the person saw goes off.
func (t *Tool) merge(now []Action) (news bool) {
	out := []Rule{}
	for _, a := range now {
		r := Rule{a, Off, true}
		if was := t.rule(a.Name); was != nil && was.Sum == a.Sum {
			r = *was
		} else {
			news = true
		}
		out = append(out, r)
	}
	news = news || len(out) != len(t.Actions)
	t.Actions = out
	return news
}

// lease uses a connection for one call.
func (b *Box) lease(id string, l *line, cut func()) (free func(broken bool), ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	d := b.desks[id]
	if d == nil || d.over || b.closed || l.gone {
		return nil, false
	}
	d.last++
	n := d.last
	d.cuts[n] = cut
	l.users++
	return func(broken bool) {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(d.cuts, n)
		l.users--
		switch {
		case broken && d.line == l:
			d.drop()
		case l.gone && l.users == 0:
			l.close()
		case l.users == 0:
			time.AfterFunc(idleFor, func() {
				b.mu.Lock()
				defer b.mu.Unlock()
				if d.line == l && l.users == 0 && b.opt.Now().Sub(d.read) >= freshFor {
					d.drop()
				}
			})
		}
	}, true
}

// Refresh reads the list of a tool again if that is long ago. A session does not wait for it.
func (b *Box) Refresh(id string) {
	b.mu.Lock()
	d := b.desks[id]
	old := d != nil && b.opt.Now().Sub(d.read) > readFor && !b.opt.Now().Before(d.away)
	b.mu.Unlock()
	if !old || !b.work() {
		return
	}
	go func() {
		defer b.works.Done()
		ctx, cancel := context.WithTimeout(b.life, connectTakes)
		defer cancel()
		b.ready(ctx, id)
	}()
}

// Again tries a tool that is away at once.
func (b *Box) Again(ctx context.Context, id string) (View, error) {
	b.mu.Lock()
	if d := b.desks[id]; d != nil {
		d.away, d.read = time.Time{}, time.Time{}
	}
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, connectTakes)
	defer cancel()
	if _, err := b.ready(ctx, id); err != nil {
		return View{}, err
	}
	return b.View(id)
}
