package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/wire"
)

// breaking is a desktop on which the test decides at which moment the connection breaks.
type breaking struct {
	carded
	t     *testing.T
	task  *task
	at    func(do string) // DeskDive is at a step now, takes a "picture" or tells its "state"
	card  bool            // a step waits for a click
	fails error           // what comes of a step
	did   []string
	runs  int // drivers that began after the first
	hands int // of those, how many are Hands
	shots int

	raises bool          // a program that is asked for comes to the front
	starts func()        // happens once, while the next driver starts
	paints func() []byte // what a picture shows, if it can be looked at
}

type breakDriver struct {
	*cardDriver
	b *breaking
}

func (b *breaking) Start(context.Context) (DeskDriver, error) {
	d := breakDriver{newCard(&b.carded), b}
	var starts func()
	b.set(func() { b.runs++; b.state, b.drive = "running", d.cardDriver; starts, b.starts = b.starts, nil })
	if starts != nil {
		starts()
	}
	return d, nil
}

// breakHands asks before each step, and says itself that a person came, as Hands does.
type breakHands struct {
	breakDriver
	may  desk.May
	who  DeskPerson
	from time.Time
}

func (b *breaking) Hands(ctx context.Context, who DeskPerson, may desk.May) (DeskDriver, error) {
	b.set(func() { b.hands++ })
	from := time.Now()
	d, err := b.Start(ctx)
	return breakHands{d.(breakDriver), may, who, from}, err
}

func (d breakHands) Do(ctx context.Context, s desk.Step) error {
	if state, _ := d.State(ctx); state != "running" {
		return &desk.Halt{State: state}
	}
	w, _ := d.b.Front()
	if err := d.may(w); err != nil {
		return err
	}
	return d.breakDriver.Do(ctx, s)
}

func (d breakHands) State(ctx context.Context) (string, error) {
	if !d.who.Last().Before(d.from) {
		return desk.Paused, nil
	}
	return d.breakDriver.State(ctx)
}

func (d breakHands) Look(ctx context.Context, part desk.Rect) (desk.Picture, error) {
	if state, _ := d.State(ctx); state == desk.Paused {
		return desk.Picture{}, &desk.Halt{State: state}
	}
	return d.breakDriver.Look(ctx, part)
}

func (b *breaking) Programs() ([]desk.Program, error) {
	return []desk.Program{notesOpen.Program, mailOpen.Program}, nil
}

func (b *breaking) Raise(p desk.Program) (desk.Window, error) {
	b.set(func() {
		if b.raises && p.Same(mailOpen.Program) {
			b.front = mailOpen
		} else if b.raises {
			b.front = notesOpen
		}
	})
	return b.carded.Raise(p)
}

func (b *breaking) tell(do string) {
	var at func(string)
	b.set(func() { at = b.at })
	if at != nil {
		at(do)
	}
}

func (d breakDriver) Do(ctx context.Context, s desk.Step) error {
	b, card, fails := d.b, false, error(nil)
	b.set(func() { b.did = append(b.did, s.Do); b.uses(time.Now()); card, fails = b.card, b.fails })
	if card {
		return d.cardDriver.Do(ctx, s)
	}
	b.tell(s.Do)
	if s.Do == desk.Type {
		<-d.gone // it types until it is ended
		return errors.New("DeskDive stopped")
	}
	return fails
}

func (d breakDriver) State(ctx context.Context) (string, error) {
	d.b.tell("state")
	return d.cardDriver.State(ctx)
}

func (d breakDriver) Look(ctx context.Context, part desk.Rect) (desk.Picture, error) {
	d.b.tell("picture")
	p, err := d.cardDriver.Look(ctx, part)
	d.b.set(func() {
		if d.b.shots++; d.b.paints != nil && err == nil {
			p.JPEG = d.b.paints()
		} else {
			p.JPEG = fmt.Append(nil, "picture ", d.b.shots)
		}
	})
	return p, err
}

// newBreaks has a task at work, with a picture that the model saw.
func newBreaks(t *testing.T) *breaking {
	t.Helper()
	looksFast(t, 20*time.Millisecond)
	b := &breaking{t: t, carded: carded{front: notesOpen, state: "running", yes: make(chan bool, 1)}}
	d := breakDriver{newCard(&b.carded), b}
	b.drive = d.cardDriver
	b.task, _, _ = b.begins(t, b, d)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	host := &agent.Host{Claude: self, Env: []string{actsAsAgent + "=1"}, Emit: func(string, wire.Event) {}}
	b.app.opt.Agent = host
	if err := host.Send(agent.Job{Session: "s", Folder: t.TempDir(), Account: agent.Account{ID: "c", Kind: wire.Claude, Dir: t.TempDir()}}, "think"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		b.app.endDesk("s", "", "the test is over")
		host.Close()
		soon(t, "the agent is gone", func() bool { return host.Busy()+host.Idle() == 0 && len(host.Memory()) == 0 })
	})
	soon(t, "the turn began", func() bool { return b.app.atWork("s") })
	return b
}

func (b *breaking) act(steps ...deskStep) chan agent.Reply {
	out := make(chan agent.Reply, 1)
	go func() { out <- b.app.deskSteps(b.task, steps) }()
	return out
}

func (b *breaking) hears(out chan agent.Reply) agent.Reply {
	b.t.Helper()
	select {
	case r := <-out:
		return r
	case <-time.After(inTime):
		b.t.Fatalf("the model hears nothing, and the page has %+v", b.now())
		return agent.Reply{}
	}
}

// breaksAt breaks the connection once, while DeskDive is at that. If back, it is there
// again before DeskDive is ready.
func (b *breaking) breaksAt(what string, back bool, first ...func()) {
	b.set(func() {
		b.at = func(do string) {
			if do != what {
				return
			}
			b.set(func() { b.at = nil })
			for _, f := range first {
				f()
			}
			b.links("")
			if back {
				b.links(Linked)
			}
		}
	})
}

// proves has the server there for certain after the last step. It is for who has the
// call, or after it.
func (b *breaking) proves() {
	for !time.Now().After(b.task.last) {
	}
	b.task.mu.Lock()
	defer b.task.mu.Unlock()
	b.task.sure = time.Now()
}

func (b *breaking) somebody(at time.Time) { b.set(func() { b.uses(at) }) }

// waits sees that the task waits for Go on because of the break, with no DeskDive, and
// gives how the page has it.
func (b *breaking) waits(out chan agent.Reply) wire.Desktop {
	b.t.Helper()
	soon(b.t, "it waits for Go on", func() bool {
		select {
		case r := <-out:
			b.t.Fatalf("it goes on by itself: %s", r.Text)
		default:
		}
		now := b.now()
		return now.State == wire.DeskPaused && now.Now == serverBroke
	})
	soon(b.t, "DeskDive is gone", func() (gone bool) { b.set(func() { gone = b.ends == b.runs+1 }); return })
	return b.now()
}

// asks is waits, once the page has it as a question.
func (b *breaking) asks(out chan agent.Reply) wire.Desktop {
	b.t.Helper()
	b.waits(out)
	soon(b.t, "it asks", func() bool { return b.now().Asks })
	return b.waits(out)
}

// goesOnAnew presses Go on, and sees that another DeskDive gives a new picture.
func (b *breaking) goesOnAnew(out chan agent.Reply) string {
	b.t.Helper()
	runs, shots, next := 0, 0, 0
	b.set(func() { runs, shots, next = b.runs, b.shots, b.next })
	if next != 0 {
		b.t.Errorf("the program came to the front %d times", next)
	}
	b.app.desks.of("s").poke <- wire.DeskResume
	r := b.hears(out)
	b.set(func() {
		if !r.OK || string(r.Image) != fmt.Sprint("picture ", shots+1) || b.runs != runs+1 {
			b.t.Errorf("after Go on: %d DeskDives, picture %q: %s", b.runs-runs, r.Image, r.Text)
		}
	})
	if b.now().Asks {
		b.t.Error("it still asks")
	}
	return r.Text
}

func (b *breaking) only(did ...string) {
	b.t.Helper()
	b.set(func() {
		if !slices.Equal(b.did, did) {
			b.t.Errorf("done: %v, and not %v", b.did, did)
		}
	})
}

var (
	aKey  = deskStep{Do: desk.Key, Keys: []string{"a"}}
	aText = deskStep{Do: desk.Type, Text: "a long text"}
)

// TestABreakDuringAStepWaits: whatever DeskDive was at, a person lets the task go on.
// The page hears of that wait once, however often the connection breaks after that.
func TestABreakDuringAStepWaits(t *testing.T) {
	looksFast(t, 20*time.Millisecond)
	for _, s := range []deskStep{aText, aKey, {Do: desk.Click, X: 1, Y: 1}, {Do: desk.Drag, X: 1, Y: 1, ToX: 5, ToY: 5}, {Do: desk.Scroll, X: 1, Y: 1, Down: 1}, {Do: desk.Move, X: 1, Y: 1}} {
		for _, back := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, back at once %v", s.Do, back), func(t *testing.T) {
				b := newBreaks(t)
				b.breaksAt(s.Do, back)
				out := b.act(s, aKey)
				b.waits(out)
				b.links(Linked)
				first := b.asks(out)
				for range 2 {
					b.links("")
					time.Sleep(3 * deskPace)
					b.links(Linked)
					time.Sleep(3 * deskPace)
					if now := b.waits(out); now != first {
						t.Errorf("a second break changed %+v to %+v", first, now)
					}
				}
				b.somebody(time.Now()) // who was there before Go on is not asked again
				text := b.goesOnAnew(out)
				if strings.Contains(text, partThere) != (s.Do == desk.Type) || !strings.Contains(text, "The user let it go on") || !strings.Contains(text, "connection with the server") {
					t.Errorf("the model hears: %s", text)
				}
				b.only(s.Do)
				if r := b.hears(b.act(aKey)); !r.OK || !strings.Contains(r.Text, "Did 1 of 1") {
					t.Errorf("after that: %+v", r)
				}
			})
		}
	}
	t.Run("a text after a yes", func(t *testing.T) {
		b := newBreaks(t)
		b.set(func() { b.card, b.upto = true, 20 })
		out := b.act(command)
		soon(t, "it waits for a click", func() bool { return b.shows() == wire.DeskReview })
		b.yes <- true
		soon(t, "it types", func() bool { return b.typed() == 20 && b.shows() == wire.DeskLive })
		b.links("")
		b.links(Linked)
		b.asks(out)
		if text := b.goesOnAnew(out); !strings.Contains(text, partThere) || b.typed() != 20 {
			t.Errorf("%d letters, and the model hears: %s", b.typed(), text)
		}
	})
	t.Run("a key that waits for a yes", func(t *testing.T) {
		b := newBreaks(t)
		b.set(func() { b.card = true })
		out := b.act(aKey)
		soon(t, "it waits for a click", func() bool { return b.shows() == wire.DeskReview })
		b.links("")
		b.links(Linked)
		b.asks(out)
		if text := b.goesOnAnew(out); !strings.Contains(text, "it is not known whether it was done") {
			t.Errorf("the model hears: %s", text)
		}
	})
}

// TestAStepThatNobodyKnowsOf: the model does not hear that it was not done.
func TestAStepThatNobodyKnowsOf(t *testing.T) {
	b := newBreaks(t)
	b.set(func() { b.fails = errors.New("DeskDive did not finish this") })
	b.breaksAt(desk.Key, true)
	out := b.act(aKey, aKey)
	b.waits(out)
	if text := b.goesOnAnew(out); !strings.Contains(text, "It is not known whether step 1 was done") || strings.Contains(text, "was not done") {
		t.Errorf("the model hears: %s", text)
	}
	b.only(desk.Key)
}

// TestABreakWithoutAStep: the task goes on by itself, unless somebody was at the computer
// or it is not certain that DeskDive did nothing.
func TestABreakWithoutAStep(t *testing.T) {
	looksFast(t, 20*time.Millisecond)
	for _, who := range []string{"nobody", "somebody", "somebody who left"} {
		comes := func(b *breaking) {
			switch who {
			case "somebody":
				b.somebody(time.Now().Add(time.Hour)) // and goes on with it
			case "somebody who left":
				time.Sleep(2 * deskTick)
				b.somebody(time.Now())
				time.Sleep(deskHand + deskTick)
			}
		}
		sees := func(t *testing.T, b *breaking, out chan agent.Reply, hears string) {
			t.Helper()
			switch who {
			case "nobody":
				if r := b.hears(out); !r.OK || !strings.Contains(r.Text, hears) || b.runs != 0 || b.ends != 0 {
					t.Errorf("%d DeskDives more, %d ended: %+v", b.runs, b.ends, r)
				}
				return
			case "somebody":
				b.waits(out)
				time.Sleep(2 * deskHand)
				if b.waits(out).Asks {
					t.Error("it asks who is there already")
				}
			default:
				b.asks(out)
			}
			b.goesOnAnew(out)
		}
		t.Run("between two calls, "+who, func(t *testing.T) {
			b := newBreaks(t)
			b.hears(b.act(aKey))
			b.proves()
			b.links("")
			comes(b)
			b.links(Linked)
			sees(t, b, b.act(aKey), "Did 1 of 1")
			if who == "nobody" {
				b.only(desk.Key, desk.Key)
			} else {
				b.only(desk.Key)
			}
		})
		t.Run("before the first step, "+who, func(t *testing.T) {
			b := newBreaks(t)
			b.links("")
			comes(b)
			out := b.act()
			b.links(Linked)
			sees(t, b, out, "Work only in Notes")
			b.only()
		})
		t.Run("during the picture after a step, "+who, func(t *testing.T) {
			b := newBreaks(t)
			b.breaksAt("picture", false, b.proves)
			out := b.act(aKey, aKey)
			soon(t, "it is alone", func() bool { return b.app.alone(b.task) })
			comes(b)
			b.links(Linked)
			sees(t, b, out, "Did 1 of 2")
			b.only(desk.Key)
		})
	}
	t.Run("just after a step", func(t *testing.T) {
		b := newBreaks(t)
		b.hears(b.act(aKey))
		b.links("")
		b.links(Linked)
		out := b.act(aKey)
		b.asks(out)
		if text := b.goesOnAnew(out); !strings.Contains(text, "Nothing was done.") {
			t.Errorf("the model hears: %s", text)
		}
		b.only(desk.Key)
	})
}

// TestTheEndsOfAWaitAfterABreak: it has the same ends as any other wait.
func TestTheEndsOfAWaitAfterABreak(t *testing.T) {
	looksFast(t, 20*time.Millisecond)
	begins := func(t *testing.T) (*breaking, chan agent.Reply) {
		b := newBreaks(t)
		b.breaksAt(desk.Key, true)
		out := b.act(aKey)
		b.waits(out)
		return b, out
	}
	t.Run("Skip", func(t *testing.T) {
		b, out := begins(t)
		b.app.deskWord("s", wire.DeskSkip, 0)
		if r := b.hears(out); !r.OK || !strings.Contains(r.Text, skipped) {
			t.Errorf("%+v", r)
		}
	})
	for name, x := range map[string]struct {
		do  func(*App)
		why string
	}{
		"Stop":                   {func(a *App) { a.deskWord("s", wire.DeskStop, 0) }, stoppedBy},
		"the end of the time":    {func(a *App) { a.endTask(a.desks.of("s"), wire.DeskOver, timeUp) }, timeUp},
		"the end of the turn":    {func(a *App) { a.deskTurn("s", false) }, turnOver},
		"a break that lasts":     {func(a *App) { a.setLink(Connecting); a.tend(a.desks.of("s"), time.Millisecond) }, "gone for too long"},
		"the end of the session": {func(a *App) { a.deskTurn("s", true) }, stoppedBy},
	} {
		t.Run(name, func(t *testing.T) {
			b, out := begins(t)
			x.do(b.app)
			if r := b.hears(out); r.OK || !strings.Contains(r.Text, x.why) || b.runs != 0 || b.app.desks.of("s") != nil {
				t.Errorf("%d DeskDives more: %+v", b.runs, r)
			}
		})
	}
	t.Run("a new break as a person lets it go on", func(t *testing.T) {
		b, out := begins(t)
		first := b.asks(out)
		b.links("")
		b.app.deskWord("s", wire.DeskResume, 0)
		soon(t, "it goes on", func() bool { return !b.now().Asks })
		b.somebody(time.Now().Add(time.Hour))
		b.links(Linked)
		soon(t, "it waits again", func() bool { return b.now().Wait > first.Wait })
		b.goesOnAnew(out)
	})
	t.Run("Escape twice during the break", func(t *testing.T) {
		b := newBreaks(t)
		b.breaksAt(desk.Key, true, func() { b.set(func() { b.state = desk.Stopped }) })
		if r := b.hears(b.act(aKey)); r.OK || !strings.Contains(r.Text, stoppedBy) || b.app.desks.of("s") != nil {
			t.Errorf("%+v", r)
		}
	})
	t.Run("a person who lets it go on at the computer", func(t *testing.T) {
		b := newBreaks(t)
		b.set(func() { b.state = desk.Paused })
		out := b.act()
		soon(t, "it is paused", func() bool { return b.shows() == wire.DeskPaused })
		b.links("")
		time.Sleep(2 * deskTick)
		b.set(func() { b.uses(time.Now()); b.state = "running" })
		time.Sleep(3 * deskPace)
		b.links(Linked)
		if r := b.hears(out); !r.OK || b.runs != 0 {
			t.Errorf("%d DeskDives more: %+v", b.runs, r)
		}
	})
	// That person ended the wait, so a break from before it asks for no second one.
	t.Run("the same after a step and a break", func(t *testing.T) {
		b := newBreaks(t)
		b.hears(b.act(aKey))
		b.set(func() { b.state = desk.Paused })
		out := b.act()
		soon(t, "it is paused", func() bool { return b.shows() == wire.DeskPaused })
		b.links("")
		b.links(Linked)
		time.Sleep(2 * deskTick)
		b.set(func() { b.uses(time.Now()); b.state = "running" })
		if r := b.hears(out); !r.OK || b.runs != 0 || b.now().Asks {
			t.Errorf("%d DeskDives more, the page has %+v: %+v", b.runs, b.now(), r)
		}
	})
}

// TestASilentServerIsABreak: also if the link itself stays, and only the questions
// whether the server is there tell.
func TestASilentServerIsABreak(t *testing.T) {
	was := deskBeat
	deskBeat = 20 * time.Millisecond
	t.Cleanup(func() { deskBeat = was })
	for _, during := range []bool{true, false} {
		t.Run(fmt.Sprintf("during a step %v", during), func(t *testing.T) {
			b := newBreaks(t)
			var silent atomic.Bool
			b.app.opt.Client = &http.Client{Transport: trips(func(r *http.Request) (*http.Response, error) {
				if silent.Load() {
					return nil, errors.New("no answer")
				}
				return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			})}
			over := make(chan struct{})
			go func() { b.app.tend(b.task, time.Hour); close(over) }()
			t.Cleanup(func() { b.app.endDesk("s", "", "the test is over"); <-over })
			gone := func() {
				silent.Store(true)
				soon(t, "the app knows", func() bool { return b.app.alone(b.task) && !b.task.broke().IsZero() })
				silent.Store(false)
				soon(t, "the server is back", func() bool { return !b.app.alone(b.task) })
			}
			if during {
				b.set(func() {
					b.at = func(do string) {
						if do == desk.Key {
							gone()
						}
					}
				})
				out := b.act(aKey, aKey)
				b.asks(out)
				b.goesOnAnew(out)
				b.only(desk.Key)
				return
			}
			b.hears(b.act(aKey))
			soon(t, "the server is there after the step", func() bool {
				b.task.mu.Lock()
				defer b.task.mu.Unlock()
				return b.task.sure.After(b.task.last)
			})
			gone()
			if r := b.hears(b.act(aKey)); !r.OK || !strings.Contains(r.Text, "Did 1 of 1") || b.runs != 0 {
				t.Errorf("%d DeskDives more: %+v", b.runs, r)
			}
		})
	}
}

// TestAloneABreakChangesNothing: an app that works alone has nobody who can press Go on,
// so what goes on there by itself still does.
func TestAloneABreakChangesNothing(t *testing.T) {
	looksFast(t, 20*time.Millisecond)
	for _, x := range []struct {
		step  deskStep
		back  bool
		hears string
		runs  int
		did   []string
	}{
		{aKey, true, "Did 2 of 2 steps", 0, []string{desk.Key, desk.Key}},
		{aKey, false, "Step 2 was not done: " + lostData, 0, []string{desk.Key}},
		{aText, false, "Step 1 was done in part: " + lostData, 1, []string{desk.Type}},
	} {
		t.Run(fmt.Sprintf("%s, back at once %v", x.step.Do, x.back), func(t *testing.T) {
			b := newBreaks(t)
			b.app.mu.Lock()
			b.app.cfg.Home = HomeHere
			b.app.mu.Unlock()
			b.breaksAt(x.step.Do, x.back, func() { b.somebody(time.Now().Add(time.Hour)) })
			out := b.act(x.step, aKey)
			if !x.back {
				soon(t, "it is alone", func() bool { return b.app.alone(b.task) })
				time.Sleep(3 * deskPace)
				b.links(Linked)
			}
			r := b.hears(out)
			if !r.OK || !strings.Contains(r.Text, x.hears) || b.runs != x.runs || b.now().Wait != 0 {
				t.Errorf("%d DeskDives more, the page has %+v: %+v", b.runs, b.now(), r)
			}
			b.only(x.did...)
		})
	}
	t.Run("a text after a yes", func(t *testing.T) {
		b := newBreaks(t)
		b.app.mu.Lock()
		b.app.cfg.Home = HomeHere
		b.app.mu.Unlock()
		b.set(func() { b.card, b.upto = true, 20 })
		out := b.act(command)
		soon(t, "it waits for a click", func() bool { return b.shows() == wire.DeskReview })
		b.yes <- true
		soon(t, "it types", func() bool { return b.typed() == 20 && b.shows() == wire.DeskLive })
		b.links("")
		soon(t, "it ends", func() (yes bool) { b.set(func() { yes = b.ends == 1 }); return })
		b.links(Linked)
		if r := b.hears(out); !r.OK || !strings.Contains(r.Text, lostData+", so the last step was called off") || b.runs != 1 {
			t.Errorf("%d DeskDives more: %+v", b.runs, r)
		}
	})
}
