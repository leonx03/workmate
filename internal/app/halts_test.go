package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/wire"
)

// noting has an app keep why a task waits, and gives the reasons so far.
func (c *carded) noting(t *testing.T) func() []string {
	h := &c.app.halts
	h.mu.Lock()
	h.path = filepath.Join(t.TempDir(), "halts.jsonl")
	h.mu.Unlock()
	return func() (all []string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, x := range h.read() {
			if x.End {
				x.Why += ", the end"
			}
			all = append(all, x.Why)
		}
		return all
	}
}

// approve gives the session of the task a yes for longer, and tells whether it is there.
func (c *carded) approve() (let func() bool) {
	d := &c.app.desks
	d.mu.Lock()
	defer d.mu.Unlock()
	d.yes = map[string][]grant{"s": {{account: "c", program: notesOpen.Program, until: time.Now().Add(time.Hour)}}}
	return func() bool { _, ok := d.let("s", "c", notesOpen.Program, time.Now()); return ok }
}

// TestACardThatRanOut: the step was not done, everybody hears that, a yes for some hours
// stays, and it is a person who lets the task go on, on the page or at the computer.
func TestACardThatRanOut(t *testing.T) {
	for _, s := range []deskStep{command, {Do: desk.Key, Keys: []string{"enter"}}} {
		for _, by := range []string{wire.DeskResume, wire.DeskSkip, "the computer", "the computer, alone"} {
			t.Run(s.Do+", "+by, func(t *testing.T) {
				c, out, _ := waits(t, s)
				reasons, let := c.noting(t), c.approve()
				if strings.HasSuffix(by, "alone") {
					c.app.mu.Lock()
					c.app.cfg.Home = HomeHere
					c.app.mu.Unlock()
				}
				soon(t, "the page hears of the card", func() bool { return c.shows() == wire.DeskReview })
				card := c.now().Wait
				c.over <- true
				soon(t, "the page hears that it is gone", func() bool { return c.now().Card })
				now := c.now()
				if now.State != wire.DeskPaused || now.Now != cardGone || !now.Asks || now.Wait <= card {
					t.Errorf("the page has %+v, after wait %d", now, card)
				}
				c.set(func() { c.asked = 0 })
				soon(t, "it looks some more times", func() (yes bool) { c.set(func() { yes = c.asked > 5 }); return })
				c.set(func() {
					if len(out) != 0 || c.ends != 0 || c.next != 0 || len(c.got) != 0 || c.state != desk.Expired {
						t.Errorf("without a person: %d replies, %d ended, %d times on its way again, %d done, at %q", len(out), c.ends, c.next, len(c.got), c.state)
					}
				})
				if after := c.now(); after != now {
					t.Errorf("it changed: %+v", after)
				}
				want := onceMore
				switch by {
				case wire.DeskSkip:
					want = skipped
					fallthrough
				case wire.DeskResume:
					c.app.desks.of("s").poke <- by
				default:
					c.set(func() { c.state = "running" })
				}
				text := modelHears(t, out)
				if !strings.Contains(text, notDone) || !strings.Contains(text, want) || strings.Contains(text, partThere) || strings.Contains(text, noAnswer) {
					t.Errorf("the model hears: %s", text)
				}
				if c.typed() != 0 || !let() {
					t.Errorf("%d done, the yes is there: %v", c.typed(), let())
				}
				if got := reasons(); !slices.Equal(got, []string{haltCard, haltExpired}) {
					t.Errorf("kept: %q", got)
				}
			})
		}
	}
}

// TestACardThatRanOutKeepsTheYes also when the task ends while it waits.
func TestACardThatRanOutKeepsTheYes(t *testing.T) {
	for state, want := range map[string]bool{desk.Expired: true, desk.CalledOff: true, desk.Stopped: false} {
		c := &carded{front: notesOpen, state: state}
		c.drive = newCard(c)
		task, _, _ := c.begins(t, c, c.drive)
		let := c.approve()
		c.app.endTask(task, wire.DeskOver, timeUp)
		if let() != want {
			t.Errorf("%s: the yes is there: %v", state, let())
		}
	}
}

// TestAStepThatDeskDiveCalledOff: that is no person who uses the mouse, and nobody says so.
func TestAStepThatDeskDiveCalledOff(t *testing.T) {
	c, out, _ := waits(t, deskStep{Do: desk.Key, Keys: []string{"enter"}})
	c.set(func() { c.state = desk.CalledOff })
	soon(t, "the page hears it", func() bool {
		now := c.now()
		return now.State == wire.DeskPaused && now.Now == calledOff && now.Asks && !now.Card
	})
	c.app.desks.of("s").poke <- wire.DeskResume
	if text := modelHears(t, out); !strings.Contains(text, "called it off") || strings.Contains(text, notDone) {
		t.Errorf("the model hears: %s", text)
	}
}

// TestATextThatClosesItsWindow: an approved text can do that by its end, so the click has
// to be seen at once. The wait itself looks so seldom here that it never sees it first.
func TestATextThatClosesItsWindow(t *testing.T) {
	c, out, _ := waitsAt(t, command, time.Hour)
	// The page also shows a step that began as at work, before it shows the card.
	soon(t, "the page hears of the card", func() bool { return c.shows() == wire.DeskReview })
	c.yes <- true
	soon(t, "the click is seen", func() bool { return c.shows() == wire.DeskLive })
	c.set(func() { c.front = notesMore })
	text := modelHears(t, out)
	if c.typed() != len(command.Text) || c.ends != 0 || strings.Contains(text, sawOther) {
		t.Errorf("%d of %d letters, %d ended: %s", c.typed(), len(command.Text), c.ends, text)
	}
}

// TestATextThatMayBeComplete: after the click nobody knows how far it was, and before it
// nothing was typed. The first letter still needs the very same window.
func TestATextThatMayBeComplete(t *testing.T) {
	for state, want := range map[string]bool{"running": true, desk.Reviewing: false} {
		for _, front := range []desk.Window{mailOpen, notesMore} {
			c, out, _ := waits(t, command)
			reasons := c.noting(t)
			c.set(func() { c.state, c.front = state, front })
			text := c.goesOn(t, out)
			if strings.Contains(text, "may be complete") != want || !strings.Contains(text, sawOther) || !strings.Contains(text, partThere) {
				t.Errorf("%s, %s: the model hears: %s", state, front.Program.Name, text)
			}
			if got := reasons(); !slices.Equal(got, []string{haltCard, haltFront}) {
				t.Errorf("%s: kept: %q", state, got)
			}
		}
	}
	if !strings.Contains(fell(1, errFront), "may be complete") {
		t.Error("a text that needed no click:", fell(1, errFront))
	}
}

// TestATextThatBreaksOffMayBeComplete: after the click the model hears that when the
// connection breaks too, and before the click it does not.
func TestATextThatBreaksOffMayBeComplete(t *testing.T) {
	const half = 100
	for _, home := range []string{"", HomeHere} {
		for _, click := range []bool{true, false} {
			c, out, _ := waits(t, command)
			c.app.mu.Lock()
			c.app.cfg.Home = home
			c.app.mu.Unlock()
			letters := 0
			if c.set(func() { c.upto = half }); click {
				letters = half
				c.yes <- true
				soon(t, "it is typing", func() bool { return c.shows() == wire.DeskLive && c.typed() == half })
			}
			c.links("")
			soon(t, "it ends", func() (yes bool) { c.set(func() { yes = c.ends == 1 }); return })
			if home == "" { // before the page says that it waits, a Go on is of something else
				soon(t, "the page says that it waits", func() bool { return c.shows() == wire.DeskPaused })
			}
			c.links(Linked)
			if home == "" {
				c.app.desks.of("s").poke <- wire.DeskResume
			}
			text := modelHears(t, out)
			if strings.Contains(text, "The text may be complete.") != click || !strings.Contains(text, "so the last step was called off") || !strings.Contains(text, partThere) || c.typed() != letters {
				t.Errorf("%q, a click: %v, %d letters: %s", home, click, c.typed(), text)
			}
		}
	}
}

// TestWhyATaskEnded goes through the ends that are kept, and looks for what may not be in
// the file.
func TestWhyATaskEnded(t *testing.T) {
	for _, x := range []struct{ state, why, want string }{
		{wire.DeskOver, timeUp, haltTime}, {wire.DeskEnded, stoppedBy, haltStopped}, {wire.DeskEnded, tookOver, haltTaken},
		{wire.DeskEnded, (&App{}).lonely(), haltServer}, {wire.DeskEnded, "the desktop is switched off", haltRight},
		{"", "you let the desktop go", ""}, {"", turnOver, ""}, {"", closedNow, ""},
	} {
		c := &carded{front: notesOpen}
		c.drive = newCard(c)
		task, _, _ := c.begins(t, c, c.drive)
		task.goal = "fill in a field"
		reasons := c.noting(t)
		c.app.endTask(task, x.state, x.why)
		want := []string{x.want + ", the end"}
		if x.want == "" {
			want = nil
		}
		if got := reasons(); !slices.Equal(got, want) {
			t.Errorf("%s: %q", x.why, got)
		}
		b, _ := os.ReadFile(c.app.halts.path)
		for _, no := range []string{"Notes", "field", `C:\`, "switched", "user", `"s"`} {
			if strings.Contains(string(b), no) {
				t.Errorf("%q is in what is kept: %s", no, b)
			}
		}
	}
}

func TestHaltsAddUp(t *testing.T) {
	now := time.Now()
	h := &halts{filed[halt]{path: filepath.Join(t.TempDir(), "halts.jsonl")}}
	at := now.UnixMilli()
	for _, x := range []halt{{At: now.Add(-clicksFor - time.Minute).UnixMilli(), Why: haltTime}, {At: at, Why: haltCard, Took: 4000}, {At: at, Why: haltFront, Took: 100, End: true}, {At: at, Why: haltFront, Took: 200}} {
		h.add(x)
	}
	want := []haltSum{{haltFront, 2, 1, 300}, {haltCard, 1, 0, 4000}}
	if got := h.sums(now); !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
	h.sweep(now)
	if h.n != 3 {
		t.Errorf("%d lines are left", h.n)
	}
	if got := (&halts{}).sums(now); got == nil || len(got) != 0 {
		t.Errorf("of nothing: %+v", got)
	}
}
