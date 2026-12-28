package app

import (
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
	Desk
	app   *App
	mu    sync.Mutex
	front desk.Window
	state string
	yes   chan bool // the click
	got   []string  // the program that was in front, for each letter, key or drag
	ends  int       // drivers that closed or were killed
	shows int       // pictures that were given
}

var (
	mailOpen  = desk.Window{ID: 2, Program: desk.Program{Path: `C:\Apps\Mail.exe`, Name: "Mail"}}
	notesMore = desk.Window{ID: 3, Program: notesOpen.Program}
	theCard   = desk.Window{ID: 4, Program: desk.Program{Path: `C:\Apps\deskdive.exe`, Name: "DeskDive"}}
)

func (c *carded) set(f func())                              { c.mu.Lock(); defer c.mu.Unlock(); f() }
func (c *carded) Here() bool                                { return true }
func (c *carded) Now() time.Time                            { return time.Now() }
func (c *carded) Front() (w desk.Window, err error)         { c.set(func() { w = c.front }); return }
func (c *carded) At(int, int) (desk.Window, error)          { return notesOpen, nil }
func (c *carded) Raise(desk.Program) (desk.Window, error)   { return notesOpen, nil }
func (c *carded) Start(context.Context) (DeskDriver, error) { return nil, errors.New("no other one") }
func (c *carded) typed() (n int)                            { c.set(func() { n = len(c.got) }); return }

type cardDriver struct {
	c    *carded
	once sync.Once
	gone chan struct{}
	idle chan struct{} // closed when nothing is done any more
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
		case <-d.c.yes:
		}
		d.c.set(func() { d.c.state = "running" })
		for range n {
			select {
			case <-d.gone:
				return
			case <-time.After(time.Millisecond):
			}
			halt := false
			d.c.set(func() {
				if halt = d.c.state != "running"; !halt {
					d.c.got = append(d.c.got, d.c.front.Program.Name)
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
		return desk.Picture{}, ctx.Err()
	}
	if s, err := d.State(ctx); err != nil || s != "running" {
		return desk.Picture{}, errors.Join(err, &desk.Halt{State: s})
	}
	d.c.set(func() { d.c.shows++ })
	return desk.Picture{JPEG: []byte("x"), Width: 10, Height: 10, Bounds: desk.Rect{Width: 10, Height: 10}}, nil
}
func (d *cardDriver) Closer(context.Context, int, int) (desk.Picture, error) {
	return desk.Picture{}, errors.New("not here")
}
func (d *cardDriver) State(context.Context) (s string, err error) {
	select {
	case <-d.gone:
		return "", errors.New("DeskDive stopped")
	default:
	}
	d.c.set(func() { s = d.c.state })
	return s, nil
}
func (d *cardDriver) Kill()  { d.once.Do(func() { close(d.gone); d.c.set(func() { d.c.ends++ }) }) }
func (d *cardDriver) Close() { d.Kill() }

// waits begins a step that waits for a click, and gives what the model hears.
func waits(t *testing.T, s deskStep) (*carded, chan agent.Reply, context.CancelFunc) {
	t.Helper()
	for _, x := range []struct {
		is *time.Duration
		to time.Duration
	}{{&deskPace, 40 * time.Millisecond}, {&deskEye, 5 * time.Millisecond}} {
		if was := *x.is; was != x.to {
			*x.is = x.to
			t.Cleanup(func() { *x.is = was })
		}
	}
	c := &carded{front: notesOpen, yes: make(chan bool, 1)}
	a := &App{link: Linked, outbox: &outbox{}}
	c.app, a.opt.Desk, a.opt.Agent = a, c, &agent.Host{}
	a.desks.quit = make(chan struct{})
	a.desks.views = map[string]*view{"s": {sending: true}} // so nothing goes to a server
	d := &cardDriver{c: c, gone: make(chan struct{})}
	ctx, stop := context.WithCancel(t.Context())
	task := &task{session: "s", program: notesOpen.Program, until: time.Now().Add(time.Hour), window: notesOpen, way: asIs, poke: make(chan string, 1), done: make(chan struct{}),
		driver: d, turn: ctx, stop: stop, shown: desk.Picture{JPEG: []byte("x"), Width: 10, Height: 10, Bounds: desk.Rect{Width: 10, Height: 10}}}
	a.desks.task = task
	a.desks.run.Lock() // as who starts a driver does
	a.guard(1)
	a.cfg = Config{Desk: true, Accounts: []agent.Account{{ID: "c", Kind: wire.Claude}},
		Folders: []wire.Folder{{Path: "/shop", Direct: true, Who: map[string]wire.Rule{"c": {Use: wire.Yes, Desk: wire.Asks}}}}}
	a.works.all = map[string]*work{"s": {Folder: "/shop", Account: "c", Place: wire.Direct}}
	out := make(chan agent.Reply, 1)
	go func() {
		task.call.Lock()
		defer task.call.Unlock()
		err := a.deskStep(ctx, task, d, 1, s)
		out <- a.halted(ctx, task, d, err, fell(1, err))
	}()
	soon(t, "it waits for a click", func() (yes bool) { c.set(func() { yes = c.state == desk.Reviewing }); return })
	return c, out, stop
}

func soon(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !is(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not in time: " + what)
		}
	}
}

func modelHears(t *testing.T, out chan agent.Reply) string {
	t.Helper()
	select {
	case r := <-out:
		return r.Text
	case <-time.After(10 * time.Second):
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
	text := modelHears(t, out)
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
	c, out, _ := waits(t, command)
	c.yes <- true
	text := modelHears(t, out)
	if strings.Contains(text, sawOther) || c.typed() != len(command.Text) || slices.ContainsFunc(c.got, func(p string) bool { return p != "Notes" }) {
		t.Errorf("%d of %d letters: %s", c.typed(), len(command.Text), text)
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
				text := modelHears(t, out)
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

// TestATextThatWaitsEndsWithTheConnection: nobody could stop it from afar then. An
// app that works alone names no server.
func TestATextThatWaitsEndsWithTheConnection(t *testing.T) {
	for home, want := range map[string]string{"": "The connection with the server was gone for a while", HomeHere: lostData} {
		c, out, _ := waits(t, command)
		links := func(to string) { c.app.mu.Lock(); defer c.app.mu.Unlock(); c.app.cfg.Home, c.app.link = home, to }
		links("")
		soon(t, "it ends", func() (yes bool) { c.set(func() { yes = c.ends == 1 }); return })
		links(Linked)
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
