package app

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/wire"
)

// carded is a desktop on which each step waits for a click on a card. As the
// real one, it gives a picture only after the step.
type carded struct {
	marked bool // a mark comes on each new line at once
	Desk
	app   *App
	mu    sync.Mutex
	front desk.Window
	state string
	yes   chan bool // the click
	over  chan bool // nobody clicked in time, so the card goes
	got   []string  // the program that was in front, for each letter, key or drag
	ends  int       // drivers that closed or were killed
	next  int       // times that another driver was asked for, or a window raised
	late  bool      // no answer about the state comes in time
	fails bool      // the question which window is in front
	asked int       // times that somebody asked for the state
	upto  int       // letters after which the typing waits for its end, or 0 for all
	tells error     // what comes of a text that ended while a picture had to wait for it
	drive *cardDriver
	used  time.Time // when the mouse or keyboard was last used
	who   *somebody // notices a person; nil if nothing can

	locked error // why nobody can use the screen
}

var (
	mailOpen  = desk.Window{ID: 2, Program: desk.Program{Path: `C:\Apps\Mail.exe`, Name: "Mail"}}
	notesMore = desk.Window{ID: 3, Program: notesOpen.Program}
	theCard   = desk.Window{ID: 4, Program: desk.Program{Path: `C:\Apps\deskdive.exe`, Name: "DeskDive"}, Process: cardProcess}
)

// cardProcess is that of the DeskDive of the task.
const cardProcess = 400

func (c *carded) set(f func())   { c.mu.Lock(); defer c.mu.Unlock(); f() }
func (c *carded) Here() bool     { return true }
func (c *carded) Elevated() bool { return false }
func (c *carded) Now() time.Time { return time.Now() }
func (c *carded) Used() (at time.Time) {
	c.set(func() { at = c.used })
	return at
}

// uses is for the lock held. What a person does later stays.
func (c *carded) uses(at time.Time) {
	if at.After(c.used) {
		c.used = at
	}
}
func (c *carded) Front() (w desk.Window, err error) {
	c.set(func() {
		if w = c.front; c.fails {
			w, err = desk.Window{}, errors.New("no window is in front")
		}
	})
	return w, err
}
func (c *carded) At(int, int) (desk.Window, error) { return notesOpen, nil }
func (c *carded) Raise(desk.Program) (desk.Window, error) {
	c.set(func() { c.next++ })
	return notesOpen, nil
}
func (c *carded) Start(context.Context) (DeskDriver, error) {
	c.set(func() { c.next++ })
	return nil, errors.New("no other one")
}
func (c *carded) Hands(ctx context.Context, _ DeskPerson, _ desk.May) (DeskDriver, error) {
	return c.Start(ctx)
}
func (c *carded) Locked() (err error) { c.set(func() { err = c.locked }); return err }
func (c *carded) Person() (DeskPerson, error) {
	if c.who == nil {
		return nil, errors.New("no hook")
	}
	return c.who, nil
}

func (c *carded) Sign() (DeskSign, error) { return nil, errors.New("no sign") }

// somebody is a person at the computer, as far as the test says.
type somebody struct {
	mu     sync.Mutex
	last   time.Time
	twice  chan struct{}
	once   sync.Once
	closed int
	marked bool // only what has the mark of Workmate is of no person
}

func newSomebody() *somebody { return &somebody{twice: make(chan struct{})} }

func (s *somebody) Last() time.Time        { s.mu.Lock(); defer s.mu.Unlock(); return s.last }
func (s *somebody) Twice() <-chan struct{} { return s.twice }
func (s *somebody) Close()                 { s.mu.Lock(); defer s.mu.Unlock(); s.closed++ }
func (s *somebody) Marked(only bool)       { s.mu.Lock(); defer s.mu.Unlock(); s.marked = only }
func (s *somebody) marks() bool            { s.mu.Lock(); defer s.mu.Unlock(); return s.marked }
func (s *somebody) touches()               { s.mu.Lock(); defer s.mu.Unlock(); s.last = time.Now() }
func (s *somebody) escapes()               { s.once.Do(func() { close(s.twice) }) }
func (s *somebody) left() bool             { s.mu.Lock(); defer s.mu.Unlock(); return s.closed > 0 }

func (c *carded) typed() (n int) { c.set(func() { n = len(c.got) }); return }

type cardDriver struct {
	c    *carded
	once sync.Once
	gone chan struct{}
	idle chan struct{} // closed when nothing is done any more
}

func newCard(c *carded) *cardDriver {
	d := &cardDriver{c: c, gone: make(chan struct{}), idle: make(chan struct{})}
	close(d.idle)
	return d
}

func (d *cardDriver) Do(_ context.Context, s desk.Step) error {
	d.c.set(func() { d.c.state = desk.Reviewing })
	d.idle = make(chan struct{})
	n := max(len(s.Text), 1)
	go func() {
		defer close(d.idle)
		select {
		case <-d.gone:
			return
		case <-d.c.over:
			d.c.set(func() { d.c.state = desk.Expired })
			return
		case <-d.c.yes:
		}
		d.c.set(func() { d.c.state = "running" })
		for i := range n {
			next := time.After(time.Millisecond)
			d.c.set(func() {
				if d.c.upto > 0 && i >= d.c.upto {
					next = nil
				}
			})
			select {
			case <-d.gone:
				return
			case <-next:
			}
			halt := false
			d.c.set(func() {
				select {
				case <-d.gone: // also if the next letter was due at the same moment
					halt = true
					return
				default:
				}
				if halt = d.c.state != "running"; !halt {
					d.c.got = append(d.c.got, d.c.front.Program.Name)
					d.c.uses(time.Now())
				}
			})
			if halt {
				return
			}
		}
	}()
	return &desk.Halt{State: desk.Reviewing}
}
func (d *cardDriver) Look(ctx context.Context, _ desk.Rect) (desk.Picture, error) {
	select {
	case <-d.idle:
	case <-ctx.Done():
	}
	var tells error
	d.c.set(func() { tells = d.c.tells })
	// The app kills DeskDive first and ends ctx a moment later, so each of them can be seen here
	// alone. What DeskDive says came before both.
	select {
	case <-d.gone:
		return desk.Picture{}, cmp.Or(tells, errors.New("DeskDive stopped"))
	default:
	}
	if ctx.Err() != nil {
		return desk.Picture{}, cmp.Or(tells, ctx.Err())
	}
	if s, err := d.State(ctx); err != nil {
		return desk.Picture{}, err
	} else if s != "running" {
		return desk.Picture{}, &desk.Halt{State: s}
	}
	return desk.Picture{JPEG: []byte("\xff\xd8\xffx"), Width: 10, Height: 10, Bounds: desk.Rect{Width: 10, Height: 10}}, nil
}
func (d *cardDriver) Closer(context.Context, int, int) (desk.Picture, error) {
	return desk.Picture{}, errors.New("not here")
}
func (d *cardDriver) State(ctx context.Context) (s string, err error) {
	late := false
	d.c.set(func() { late = d.c.late; d.c.asked++ })
	if late {
		select {
		case <-d.gone:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	select {
	case <-d.gone:
		return "", errors.New("DeskDive stopped")
	default:
	}
	d.c.set(func() { s = d.c.state })
	return s, nil
}
func (d *cardDriver) Owns(w desk.Window) bool { return w.Process == cardProcess }
func (d *cardDriver) Kill()                   { d.once.Do(func() { close(d.gone); d.c.set(func() { d.c.ends++ }) }) }
func (d *cardDriver) Close()                  { d.Kill() }

// looksFast makes the looks at the window follow each other faster, until the end of
// the test. pace is the time between those of the wait.
func looksFast(t *testing.T, pace time.Duration) {
	for _, x := range []struct {
		is *time.Duration
		to time.Duration
	}{{&deskPace, pace}, {&deskEye, 5 * time.Millisecond}, {&deskHand, 300 * time.Millisecond}} {
		if was := *x.is; was != x.to {
			*x.is = x.to
			t.Cleanup(func() { *x.is = was })
		}
	}
}

// waits begins a step that waits for a click, and gives what the model hears.
func waits(t *testing.T, s deskStep) (*carded, chan agent.Reply, context.CancelFunc) {
	t.Helper()
	return waitsAt(t, s, 40*time.Millisecond)
}

func waitsAt(t *testing.T, s deskStep, pace time.Duration) (*carded, chan agent.Reply, context.CancelFunc) {
	t.Helper()
	c, out, stop := calls(t, pace, func(ctx context.Context, c *carded, task *task) (error, string) {
		err := c.app.deskStep(ctx, task, c.drive, 1, s)
		return err, fell(1, err)
	})
	soon(t, "it waits for a click", func() (yes bool) { c.set(func() { yes = c.state == desk.Reviewing }); return })
	return c, out, stop
}

// calls is a call of the agent that needs a person after what do gives.
func calls(t *testing.T, pace time.Duration, do func(context.Context, *carded, *task) (error, string)) (*carded, chan agent.Reply, context.CancelFunc) {
	t.Helper()
	looksFast(t, pace)
	c := &carded{front: notesOpen, yes: make(chan bool, 1), over: make(chan bool, 1)}
	c.drive = newCard(c)
	task, ctx, stop := c.begins(t, c, c.drive)
	out := make(chan agent.Reply, 1)
	go func() {
		task.call.Lock()
		defer task.call.Unlock()
		err, before := do(ctx, c, task)
		out <- c.app.halted(ctx, task, c.drive, err, before)
	}()
	return c, out, stop
}

// begins makes an app with a task on a desktop, that has this driver already.
func (c *carded) begins(t *testing.T, on Desk, d DeskDriver) (*task, context.Context, context.CancelFunc) {
	a := &App{link: Linked, outbox: &outbox{}}
	c.app, a.opt.Desk, a.opt.Agent = a, on, &agent.Host{}
	a.desks.quit = make(chan struct{})
	a.desks.views = map[string]*view{"s": {sending: true}} // so nothing goes to a server
	a.addrsAt = a.addrs()                                  // and it knows these
	ctx, stop := context.WithCancel(t.Context())
	task := &task{session: "s", program: notesOpen.Program, until: time.Now().Add(time.Hour), sure: time.Now(), window: notesOpen, way: asIs, poke: make(chan string, 1), done: make(chan struct{}), shut: make(chan struct{}), timer: time.NewTimer(time.Hour),
		driver: d, turn: ctx, stop: stop, shown: desk.Picture{JPEG: []byte("x"), Width: 10, Height: 10, Bounds: desk.Rect{Width: 10, Height: 10}}}
	a.desks.task = task
	a.desks.run.Lock() // as who starts a driver does
	a.guard(1)
	a.cfg = Config{Desk: true, Accounts: []agent.Account{{ID: "c", Kind: wire.Claude}},
		Folders: []wire.Folder{{Path: "/shop", Direct: true, Who: map[string]wire.Rule{"c": {Use: wire.Yes, Desk: wire.Asks}}}}}
	a.works.all = map[string]*work{"s": {Folder: "/shop", Account: "c", Place: wire.Direct}}
	return task, ctx, stop
}

func soon(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(inTime); !is(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not in time: " + what)
		}
	}
}

// goesOn sees that the task waits for a person who may have taken over, with no
// DeskDive that could do something, and lets it go on then.
func (c *carded) goesOn(t *testing.T, out chan agent.Reply) string {
	t.Helper()
	d := &c.app.desks
	soon(t, "it waits for Go on", func() bool {
		select {
		case r := <-out:
			t.Fatalf("it goes on by itself: %s", r.Text)
		default:
		}
		return c.shows() == wire.DeskPaused
	})
	time.Sleep(5 * deskPace)
	c.set(func() {
		if c.next != 0 || c.ends != 1 || len(out) != 0 {
			t.Errorf("before Go on: %d times on its way again, %d ended, %d replies", c.next, c.ends, len(out))
		}
	})
	d.of("s").poke <- wire.DeskResume
	text := modelHears(t, out)
	c.set(func() {
		if c.next != 1 {
			t.Errorf("after Go on: %d times on its way again", c.next)
		}
	})
	return text
}

// shows is what the page has of it.
func (c *carded) shows() string {
	d := &c.app.desks
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.views["s"].now.State
}

// now is all that the page has of it.
func (c *carded) now() wire.Desktop {
	d := &c.app.desks
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.views["s"].now
}

func (c *carded) links(to string) {
	c.app.setLink(cmp.Or(to, Connecting))
	if t := c.app.desks.of("s"); t != nil && c.marked && to == Linked {
		t.mute.Store(false)
	}
}

func modelHears(t *testing.T, out chan agent.Reply) string {
	t.Helper()
	select {
	case r := <-out:
		return r.Text
	case <-time.After(inTime):
		t.Fatal("the model hears nothing")
		return ""
	}
}

const (
	partThere = "something of the text can be there; look before you type the rest"
	sawOther  = "another window came to the front"
)

var command = deskStep{Do: desk.Type, Text: strings.Repeat("shutdown ", 100)}

// TestTypingAfterAYesWatchesTheWindow: a text that a person approved at the
// computer has the same watch as any other.
func TestTypingAfterAYesWatchesTheWindow(t *testing.T) {
	c, out, _ := waits(t, command)
	c.set(func() { c.front = theCard }) // which can come to the front for the click
	time.Sleep(10 * deskEye)
	c.set(func() { c.front = notesOpen })
	c.yes <- true
	soon(t, "it types", func() bool { return c.typed() > 20 })
	c.set(func() { c.front = mailOpen })
	text := c.goesOn(t, out)
	if !strings.Contains(text, partThere) || !strings.Contains(text, sawOther) {
		t.Errorf("the model hears: %s", text)
	}
	n := c.typed()
	time.Sleep(50 * time.Millisecond)
	if c.ends != 1 || n == len(command.Text) || c.typed() != n {
		t.Errorf("it typed on: %d letters, and then %d", n, c.typed())
	}
}

func TestATextAfterAYesGoesOnToItsEnd(t *testing.T) {
	short := deskStep{Do: desk.Type, Text: "shutdown now"}
	c, out, _ := waits(t, short)
	c.yes <- true
	text := modelHears(t, out)
	if strings.Contains(text, sawOther) || c.typed() != len(short.Text) || slices.ContainsFunc(c.got, func(p string) bool { return p != "Notes" }) {
		t.Errorf("%d of %d letters: %s", c.typed(), len(short.Text), text)
	}
}

// TestNothingIsTypedInAnotherWindow: a person approves a text for the window
// that it was meant for, so a click does not count for another one.
func TestNothingIsTypedInAnotherWindow(t *testing.T) {
	for name, front := range map[string]desk.Window{"another program": mailOpen, "another window of the program": notesMore} {
		for _, s := range []deskStep{command, {Do: desk.Key, Keys: []string{"enter"}}, {Do: desk.Drag, X: 1, Y: 1, ToX: 5, ToY: 5}} {
			t.Run(name+", "+s.Do, func(t *testing.T) {
				c, out, _ := waits(t, s)
				c.set(func() { c.front = front })
				text := c.goesOn(t, out)
				c.yes <- true
				time.Sleep(20 * time.Millisecond)
				if c.typed() != 0 || c.ends != 1 || !strings.Contains(text, sawOther) || strings.Contains(text, partThere) != (s.Do == desk.Type) {
					t.Errorf("%d done, and the model hears: %s", c.typed(), text)
				}
			})
		}
	}
}

// TestWhatAKeyBringsUp: a key that a person approved can close a window or open
// one, and that is no reason to say that it was called off.
func TestWhatAKeyBringsUp(t *testing.T) {
	c, out, _ := waits(t, deskStep{Do: desk.Key, Keys: []string{"alt", "f4"}})
	c.yes <- true
	soon(t, "the key", func() bool { return c.typed() == 1 })
	c.set(func() { c.front = mailOpen })
	if text := modelHears(t, out); strings.Contains(text, sawOther) || c.ends != 0 {
		t.Errorf("%d ended: %s", c.ends, text)
	}
}

// TestAPersonWhoTakesOverIsNotRushed: DeskDive called the step off by itself
// then, and it is the person who lets it go on.
func TestAPersonWhoTakesOverIsNotRushed(t *testing.T) {
	c, out, stop := waits(t, command)
	c.set(func() { c.state, c.front = desk.Paused, mailOpen })
	select {
	case r := <-out:
		t.Errorf("it goes on: %s", r.Text)
	case <-time.After(10 * deskPace):
	}
	if c.ends != 0 || c.typed() != 0 {
		t.Errorf("%d ended, %d letters", c.ends, c.typed())
	}
	stop()
	modelHears(t, out)
}

// TestAPersonIsNeverOverruled: what DeskDive did not tell can be that somebody
// took over, so a person lets the task go on.
func TestAPersonIsNeverOverruled(t *testing.T) {
	key := deskStep{Do: desk.Key, Keys: []string{"enter"}}
	t.Run("a text after the click", func(t *testing.T) {
		c, out, _ := waits(t, command)
		c.yes <- true
		soon(t, "it types", func() bool { return c.typed() > 20 })
		c.set(func() { c.front = mailOpen }) // the pause itself never comes
		c.goesOn(t, out)
		if n := c.typed(); n == len(command.Text) {
			t.Error("it typed all of it")
		}
	})
	for _, s := range []deskStep{command, key} {
		t.Run("no answer in time, "+s.Do, func(t *testing.T) {
			c, out, _ := waits(t, s)
			c.set(func() { c.late, c.state, c.front = true, desk.Paused, mailOpen })
			c.goesOn(t, out)
		})
		t.Run("no answer at all, "+s.Do, func(t *testing.T) {
			c, out, _ := waits(t, s)
			c.drive.Kill()
			c.goesOn(t, out)
		})
	}
}

// TestAPlainTextTellsWhyItEnded: one that needed no click ends in the same way, and
// then the task waits for a person too.
func TestAPlainTextTellsWhyItEnded(t *testing.T) {
	a := &App{link: Linked}
	c := &carded{front: mailOpen}
	a.opt.Desk = c
	d := &endless{gone: make(chan struct{})}
	err := a.typed(t.Context(), &task{program: notesOpen.Program}, d, desk.Step{Do: desk.Type, Text: "a long text"})
	if !errors.Is(err, errFront) || !strings.Contains(fell(1, err), "Step 1 was done in part: "+sawOther) {
		t.Errorf("%v", err)
	}
	d = &endless{gone: make(chan struct{}), err: &desk.Halt{State: desk.Stopped}}
	if err := a.typed(t.Context(), &task{program: notesOpen.Program}, d, desk.Step{Do: desk.Type, Text: "a long text"}); !stopped(err) || errors.Is(err, errCut) {
		t.Errorf("a person stopped it: %v", err)
	}
}

// endless types until it is ended.
type endless struct {
	DeskDriver
	gone chan struct{}
	err  error
}

func (d *endless) Owns(w desk.Window) bool             { return w.Process == cardProcess }
func (d *endless) Kill()                               { close(d.gone) }
func (d *endless) Do(context.Context, desk.Step) error { <-d.gone; return d.err }

// TestATextThatWaitsEndsWithTheConnection: nobody could stop it from afar then. An
// app that works alone names no server. The wait looks so seldom here that the watch sees it
// first, also on a slow computer. A Go on that comes at that moment still counts.
func TestATextThatWaitsEndsWithTheConnection(t *testing.T) {
	for home, want := range map[string]string{"": "The connection with the server was gone for a while", HomeHere: lostData} {
		c, out, _ := waitsAt(t, command, 10*time.Second)
		c.app.mu.Lock()
		c.app.cfg.Home, c.app.link = home, ""
		c.app.mu.Unlock()
		soon(t, "it ends", func() (yes bool) { c.set(func() { yes = c.ends == 1 }); return })
		if home == "" {
			c.app.desks.of("s").poke <- wire.DeskResume
		}
		c.links(Linked)
		if text := modelHears(t, out); !strings.Contains(text, want+", so the last step was called off") || !strings.Contains(text, partThere) || strings.Contains(text, "server") != (home == "") || c.typed() != 0 {
			t.Errorf("%q, %d letters: %s", home, c.typed(), text)
		}
	}
}

// TestStopEndsATextAfterAYes: it types on by itself, so it has to be ended.
func TestStopEndsATextAfterAYes(t *testing.T) {
	c, out, stop := waits(t, command)
	c.yes <- true
	soon(t, "the model waits for the end of it", func() bool { return c.typed() > 100 })
	stop()
	modelHears(t, out)
	n := c.typed()
	time.Sleep(50 * time.Millisecond)
	if n == len(command.Text) || c.typed() != n {
		t.Errorf("%d letters, and then %d", n, c.typed())
	}
}

// TestOnlyTheCardOfThisTaskMayBeInFront: while a step waits for a click, only
// the approved program and the card of its own DeskDive may be there.
func TestOnlyTheCardOfThisTaskMayBeInFront(t *testing.T) {
	like := func(process uint32) func(*carded) {
		return func(c *carded) { c.front = theCard; c.front.ID, c.front.Process = 5, process }
	}
	for name, other := range map[string]func(*carded){
		"a card of another DeskDive": like(77),
		"nobody knows the process":   like(0),
		"nobody knows the window":    func(c *carded) { c.fails = true },
	} {
		for _, s := range []deskStep{command, {Do: desk.Key, Keys: []string{"enter"}}} {
			t.Run(name+", "+s.Do, func(t *testing.T) {
				c, out, _ := waits(t, s)
				c.set(func() { other(c) })
				soon(t, "the step is called off", func() (yes bool) { c.set(func() { yes = c.ends == 1 }); return })
				if text := c.goesOn(t, out); c.typed() != 0 || !strings.Contains(text, sawOther) {
					t.Errorf("%d done, and the model hears: %s", c.typed(), text)
				}
			})
		}
	}
	for _, s := range []deskStep{command, {Do: desk.Key, Keys: []string{"enter"}}} {
		t.Run("the card itself, "+s.Do, func(t *testing.T) {
			c, out, _ := waits(t, s)
			c.set(func() { c.front, c.asked = theCard, 0 })
			soon(t, "it looks a few times", func() (yes bool) { c.set(func() { yes = c.asked > 5 || c.ends > 0 }); return })
			c.set(func() { c.front = notesOpen })
			c.yes <- true
			if text := modelHears(t, out); c.typed() != max(len(s.Text), 1) || c.ends != 0 || strings.Contains(text, sawOther) {
				t.Errorf("%d done, %d ended: %s", c.typed(), c.ends, text)
			}
		})
	}
}

// TestTypingKnowsTheCard: a text that needs no click has the same rule.
func TestTypingKnowsTheCard(t *testing.T) {
	c := &carded{front: theCard}
	c.front.Process = 77
	a := &App{link: Linked}
	a.opt.Desk = c
	d := &endless{gone: make(chan struct{})}
	time.AfterFunc(10*time.Second, func() { c.set(func() { c.front = mailOpen }) }) // else it never ends
	at := time.Now()
	if err := a.typed(t.Context(), &task{program: notesOpen.Program}, d, desk.Step{Do: desk.Type, Text: "a long text"}); !errors.Is(err, errFront) || time.Since(at) > 9*time.Second {
		t.Errorf("after %v: %v", time.Since(at), err)
	}
}

// TestAPauseStaysOneAfterABreak: only a person ends it, on the page or on the card of
// DeskDive. Whoever works alone has that card, so it stays there.
func TestAPauseStaysOneAfterABreak(t *testing.T) {
	for _, home := range []string{"", HomeHere} {
		for _, x := range []struct{ state, shows string }{{desk.Paused, wire.DeskPaused}, {desk.Stuck, wire.DeskStuck}} {
			for _, by := range []string{"the page", "the card", "the card during a break"} {
				if home == HomeHere && by == "the page" {
					continue
				}
				t.Run(home+" "+x.state+", "+by, func(t *testing.T) {
					c, out, _ := calls(t, 40*time.Millisecond, func(_ context.Context, c *carded, _ *task) (error, string) {
						c.set(func() { c.state = x.state })
						return &desk.Halt{State: x.state}, ""
					})
					c.app.mu.Lock()
					c.app.cfg.Home = home
					c.app.mu.Unlock()
					looks := func(when string) {
						t.Helper()
						c.set(func() { c.asked = 0 })
						soon(t, "it looks "+when, func() (yes bool) { c.set(func() { yes = c.asked > 3 || c.ends > 0 }); return })
						c.set(func() {
							if c.ends != 0 || c.next != 0 || len(out) != 0 || c.shows() != x.shows {
								t.Fatalf("%s: %d ended, %d times on its way again, %d replies, the page shows %q", when, c.ends, c.next, len(out), c.shows())
							}
						})
					}
					looks("before")
					for range 2 {
						c.links("")
						looks("during the break")
						c.links(Linked)
						looks("after the break")
					}
					switch by {
					case "the page":
						c.app.desks.of("s").poke <- wire.DeskResume
					case "the card":
						c.set(func() { c.state = "running" })
					default:
						c.links("")
						looks("during the last break")
						c.set(func() { c.state = "running" })
						time.Sleep(5 * deskPace)
						if len(out) != 0 {
							t.Error("it goes on while nobody can reach it")
						}
						c.links(Linked)
					}
					modelHears(t, out)
					c.set(func() {
						if again := by == "the page"; c.ends != 0 != again || c.next != 0 != again {
							t.Errorf("after %s: %d ended, %d times on its way again", by, c.ends, c.next)
						}
					})
				})
			}
		}
	}
}

// TestAStepThatWaitedStaysAPauseAfterABreak: it is called off, so that nobody clicks
// while it cannot be watched, and then a person lets the task go on. Where nobody
// can, the task ends.
func TestAStepThatWaitedStaysAPauseAfterABreak(t *testing.T) {
	for _, s := range []deskStep{command, {Do: desk.Key, Keys: []string{"enter"}}} {
		t.Run(s.Do, func(t *testing.T) {
			c, out, _ := waits(t, s)
			for range 2 {
				c.links("")
				soon(t, "it is called off", func() (yes bool) { c.set(func() { yes = c.ends == 1 }); return })
				time.Sleep(2 * deskPace)
				c.links(Linked)
				time.Sleep(2 * deskPace)
			}
			if text := c.goesOn(t, out); c.typed() != 0 || !strings.Contains(text, "was gone for a while, so the last step was called off") {
				t.Errorf("%d done, and the model hears: %s", c.typed(), text)
			}
		})
		t.Run("alone, "+s.Do, func(t *testing.T) {
			c, out, _ := waits(t, s)
			d := &c.app.desks
			d.mu.Lock()
			d.yes = map[string][]grant{"s": {{account: "c", program: notesOpen.Program}}}
			d.mu.Unlock()
			c.app.mu.Lock()
			c.app.cfg.Home, c.app.link = HomeHere, ""
			c.app.mu.Unlock()
			text := modelHears(t, out)
			if want := lostData + ", so the task on the desktop ended."; !strings.Contains(text, want) || strings.Contains(text, "server") || c.shows() != wire.DeskEnded {
				t.Errorf("the page shows %q, and the model hears: %s", c.shows(), text)
			}
			if _, let := d.let("s", "c", notesOpen.Program, time.Now()); let || d.of("s") != nil || c.typed() != 0 || c.ends != 1 || c.next != 0 {
				t.Errorf("a yes is left: %v, task %v, %d done, %d ended", let, d.of("s"), c.typed(), c.ends)
			}
		})
	}
}

// approvedText is a text that a person said yes to, and that types until it is ended.
func approvedText(t *testing.T, tells error) (*carded, chan agent.Reply) {
	t.Helper()
	c, out, _ := waits(t, command)
	c.set(func() { c.upto, c.tells = 20, tells })
	c.yes <- true
	soon(t, "it types", func() bool { return c.typed() == 20 && c.shows() == wire.DeskLive })
	return c, out
}

// TestAnApprovedTextWaitsAfterABreak: it was being typed, so a person lets the task go on.
func TestAnApprovedTextWaitsAfterABreak(t *testing.T) {
	c, out := approvedText(t, nil)
	c.links("")
	soon(t, "it ends", func() (yes bool) { c.set(func() { yes = c.ends == 1 }); return })
	time.Sleep(2 * deskPace)
	if c.set(func() { c.upto = 0 }); len(out) != 0 || c.typed() != 20 {
		t.Errorf("during the break: %d replies, %d letters", len(out), c.typed())
	}
	c.links(Linked)
	if text := c.goesOn(t, out); !strings.Contains(text, "so the last step was called off") || !strings.Contains(text, partThere) || !strings.Contains(text, "let it go on") {
		t.Errorf("the model hears: %s", text)
	}
}

// TestAPauseCountsForMoreThanABreak: who takes over decides when the task goes
// on, whatever the connection does.
func TestAPauseCountsForMoreThanABreak(t *testing.T) {
	for _, state := range []string{desk.Paused, desk.Stuck} {
		t.Run(state+", after a click", func(t *testing.T) {
			c, out := approvedText(t, &desk.Halt{State: state})
			c.links("")
			soon(t, "it ends", func() (yes bool) { c.set(func() { yes = c.ends == 1 }); return })
			c.links(Linked)
			c.goesOn(t, out)
		})
		t.Run(state+", without a click", func(t *testing.T) {
			a := &App{}
			a.opt.Desk = oneWindow{}
			d := &endless{gone: make(chan struct{}), err: &desk.Halt{State: state}}
			err := a.typed(t.Context(), &task{program: notesOpen.Program}, d, desk.Step{Do: desk.Type, Text: "a long text"})
			if h := (*desk.Halt)(nil); !errors.As(err, &h) || h.State != state || errors.Is(err, errCut) || !errors.Is(err, errHalfway) {
				t.Errorf("%v", err)
			}
		})
	}
	a := &App{}
	a.opt.Desk = oneWindow{}
	d := &endless{gone: make(chan struct{}), err: errors.New("DeskDive stopped")}
	if err := a.typed(t.Context(), &task{program: notesOpen.Program}, d, desk.Step{Do: desk.Type, Text: "a long text"}); !errors.Is(err, errCut) || errors.Is(err, errFront) {
		t.Errorf("without a pause: %v", err)
	}
}

// TestAWaitThatNobodySeesAsks: another window can come by itself, and DeskDive or the
// connection can fail, while nobody is there. Then a person has to hear that the task
// waits. Who used the mouse or keyboard just before is there and knows.
func TestAWaitThatNobodySeesAsks(t *testing.T) {
	looksFast(t, 20*time.Millisecond) // for all of them, as they run at the same time
	key := deskStep{Do: desk.Key, Keys: []string{"enter"}}
	const broke = "the connection with the server broke"
	pops := func(c *carded) { c.set(func() { c.front = mailOpen }) }
	types := func(c *carded) {
		c.set(func() { c.upto = 30 }) // it does not come to its end first
		c.yes <- true
		// The app has to see the click before the window comes. If it sees both at once, it goes by
		// when somebody used the mouse, and this click is not of a mouse.
		soon(t, "it types, and the app knows that", func() bool { return c.typed() > 20 && c.shows() == wire.DeskLive })
		pops(c)
	}
	for _, x := range []struct {
		name string
		step deskStep
		do   func(*carded)
		why  string
	}{
		{"a key", key, pops, otherFront},
		{"a text", command, pops, otherFront},
		{"an approved text", command, types, otherFront},
		{"no answer", key, func(c *carded) { c.drive.Kill() }, noAnswer},
		{"a break, a key", key, func(c *carded) { c.links("") }, broke},
		{"a break, a text", command, func(c *carded) { c.links("") }, broke},
	} {
		waits := func(t *testing.T, c *carded, do func(*carded), asks bool) {
			t.Helper()
			step := c.now().Wait
			do(c)
			soon(t, "it waits for Go on", func() bool {
				now := c.now()
				return now.State == wire.DeskPaused && now.Now == x.why && now.Asks == asks
			})
			wait := c.now().Wait
			if step == 0 || wait <= step {
				t.Errorf("it is wait %d, after %d for the click", wait, step)
			}
			for _, to := range []string{"", Linked, "", Linked} { // it stays as it is
				c.links(to)
				for end := time.Now().Add(deskHand / 2); time.Now().Before(end); time.Sleep(time.Millisecond) {
					if now := c.now(); now.State != wire.DeskPaused || now.Now != x.why || now.Asks != asks || now.Wait != wait {
						t.Fatalf("it changed: %+v", now)
					}
				}
			}
		}
		for name, itself := range map[string]bool{"nobody is there": false, "DeskDive itself, before the step waited": true} {
			t.Run(x.name+", "+name, func(t *testing.T) {
				t.Parallel()
				before := time.Now()
				c, out, _ := waitsAt(t, x.step, 20*time.Millisecond)
				if itself {
					c.set(func() { c.uses(before) })
				}
				soon(t, "the page hears it", func() bool { return c.shows() == wire.DeskReview })
				waits(t, c, x.do, true)
				c.app.desks.of("s").poke <- wire.DeskResume
				modelHears(t, out)
				if c.now().Asks {
					t.Error("it still asks after Go on")
				}
			})
		}
		t.Run(x.name+", a person is there", func(t *testing.T) {
			t.Parallel()
			c, out, _ := waitsAt(t, x.step, 20*time.Millisecond)
			c.set(func() { c.uses(time.Now().Add(time.Hour)) }) // and goes on with it
			soon(t, "the page hears it", func() bool { return c.shows() == wire.DeskReview })
			waits(t, c, x.do, false)
			c.app.desks.of("s").poke <- wire.DeskResume
			modelHears(t, out)
		})
	}
	t.Run("a person was there long before", func(t *testing.T) {
		t.Parallel()
		c, _, _ := waitsAt(t, key, 20*time.Millisecond)
		time.Sleep(2 * deskTick)
		c.set(func() { c.uses(time.Now()) })
		time.Sleep(deskHand + deskTick)
		pops(c)
		soon(t, "it asks", func() bool { return c.now().Asks })
	})
	t.Run("an ordinary pause", func(t *testing.T) {
		t.Parallel()
		c, _, _ := waitsAt(t, key, 20*time.Millisecond)
		c.set(func() { c.state, c.front = desk.Paused, mailOpen })
		soon(t, "it is paused", func() bool { return c.shows() == wire.DeskPaused })
		for end := time.Now().Add(2 * deskHand); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if now := c.now(); now.State != wire.DeskPaused || now.Now != "" || now.Asks {
				t.Fatalf("%+v", now)
			}
		}
		c.drive.Kill() // a person paused it, whatever comes of DeskDive after that
		soon(t, "it says so", func() bool { return c.now().Now == noAnswer })
		time.Sleep(2 * deskHand)
		if c.now().Asks {
			t.Error("a pause by a person asks")
		}
	})
	t.Run("DeskDive says that a person came, as the window changes", func(t *testing.T) {
		t.Parallel()
		c, _, _ := waitsAt(t, command, 20*time.Millisecond)
		c.set(func() { c.tells = &desk.Halt{State: desk.Paused} })
		soon(t, "the page hears it", func() bool { return c.shows() == wire.DeskReview })
		types(c)
		soon(t, "it waits for Go on", func() bool { return c.now().Now == otherFront })
		time.Sleep(2 * deskHand)
		if c.now().Asks {
			t.Error("a pause by a person asks")
		}
	})
	for name, tells := range map[string]error{"nobody is there": nil, "a person came": &desk.Halt{State: desk.Paused}} {
		t.Run("a text without a click, "+name, func(t *testing.T) {
			t.Parallel()
			c, out, _ := calls(t, 20*time.Millisecond, func(ctx context.Context, c *carded, task *task) (error, string) {
				c.set(func() { c.tells = tells })
				err := c.app.deskStep(ctx, task, plainDriver{c.drive}, 1, command)
				if !errors.Is(err, errFront) {
					t.Errorf("it ended because of %v", err)
				}
				c.app.yielded(task, otherFront, true) // as deskSteps does
				return errors.New("it went on"), ""
			})
			soon(t, "it types", func() bool { return c.typed() > 0 })
			pops(c)
			soon(t, "it waits for Go on", func() bool { return c.now().Now == otherFront })
			if tells == nil {
				soon(t, "it asks", func() bool { return c.now().Asks })
			} else if time.Sleep(2 * deskHand); c.now().Asks {
				t.Error("a pause by a person asks")
			}
			c.app.desks.of("s").poke <- wire.DeskResume
			modelHears(t, out)
		})
	}
}
