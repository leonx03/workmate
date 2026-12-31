package app

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// going is a task on a computer that notices a person, so a pause ends by itself.
type going struct {
	*breaking
	wide bool
}

// eachYes runs a test for a yes for one program and for one for the whole computer, and for an
// app that works alone too if alone is there.
func eachYes(t *testing.T, alone bool, do func(t *testing.T, begins func(t *testing.T) *going)) {
	for _, wide := range []bool{false, true} {
		for _, home := range []string{"", HomeHere} {
			if home != "" && !alone {
				continue
			}
			t.Run(map[bool]string{false: "one program", true: "the computer"}[wide]+map[bool]string{true: ", alone"}[home != ""], func(t *testing.T) {
				do(t, func(t *testing.T) *going { t.Helper(); return newGoing(t, wide, home) })
			})
		}
	}
}

func quietFor(t *testing.T, quiet time.Duration) {
	was, busy := deskQuiet, deskBusy
	deskQuiet, deskBusy = quiet, quiet/4
	t.Cleanup(func() { deskQuiet, deskBusy = was, busy })
}

func newGoing(t *testing.T, wide bool, home string) *going {
	t.Helper()
	quietFor(t, 400*time.Millisecond)
	b := newBreaks(t)
	a := b.app
	b.set(func() { b.who, b.raises, b.marked, b.over = newSomebody(), true, true, make(chan bool, 1) })
	a.mu.Lock()
	a.cfg.Home = home
	if wide {
		a.cfg.Folders = []wire.Folder{{Path: "/shop", Direct: true, Always: map[string][]string{"c": {kinds.Auto}},
			Who: map[string]wire.Rule{"c": {Use: wire.Yes, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes, Desk: wire.Asks}}}}
	}
	a.mu.Unlock()
	d := &a.desks
	d.mu.Lock()
	b.task.person = b.who
	b.task.wide.Store(wide)
	if b.task.hands = wide; wide {
		b.task.driver = breakHands{b.task.driver.(breakDriver), func(w desk.Window) error { return a.handsMay(b.task, w) }, b.who, time.Now()}
	}
	b.task.marked = home == "" // as a server of now does it
	d.gives("s", grant{all: wide, account: "c", program: notesOpen.Program})
	d.mu.Unlock()
	if err := a.stillMay(b.task); err != nil {
		t.Fatal(err)
	}
	go a.escapes(b.task)
	return &going{b, wide}
}

// paused waits until the page has a pause that ends by itself. why is empty for a person. It
// calls nobody, whatever it is about.
func (g *going) paused(out chan agent.Reply, why string) wire.Desktop {
	g.t.Helper()
	soon(g.t, "a pause because of "+why, func() bool {
		select {
		case r := <-out:
			g.t.Fatalf("there was no pause: %+v", r)
		default:
		}
		now := g.now()
		return now.State == wire.DeskPaused && now.Now == why
	})
	now := g.now()
	if !now.Itself || now.Asks {
		g.t.Errorf("the page has %+v", now)
	}
	return now
}

// counts waits until the page has a countdown.
func (g *going) counts() wire.Desktop {
	g.t.Helper()
	soon(g.t, "a countdown", func() bool { return g.now().Back > 0 })
	return g.now()
}

func (g *going) marks(has bool) {
	g.task.mu.Lock()
	defer g.task.mu.Unlock()
	g.task.marked = has
}

// before is what a driver had when it said that somebody came. Hands looks before it does a step,
// and DeskDive has it then.
func (g *going) before() []string {
	if g.wide {
		return nil
	}
	return []string{desk.Key}
}

// anew makes that Hands began just now, so what a person did before that is no reason to pause.
func (g *going) anew() {
	g.task.mu.Lock()
	defer g.task.mu.Unlock()
	if d, ok := g.task.driver.(breakHands); ok {
		d.from = time.Now()
		g.task.driver = d
	}
}

func (g *going) steps() (n int) { g.set(func() { n = len(g.did) }); return n }

// goneOn sees that it went on by itself, with another DeskDive and a new picture.
func (g *going) goneOn(out chan agent.Reply, drivers int) agent.Reply {
	g.t.Helper()
	r := g.hears(out)
	g.set(func() {
		if !r.OK || len(r.Image) == 0 || g.runs != drivers || g.ends != drivers {
			g.t.Errorf("%d DeskDives more, %d ended, picture %q: %s", g.runs, g.ends, r.Image, r.Text)
		}
	})
	if now := g.now(); now.State != wire.DeskLive || now.Itself || now.Back != 0 {
		g.t.Errorf("the page has %+v", now)
	}
	return r
}

// TestGoesOnByItself goes through what a task waits for that needs no person. With a yes for the
// computer it goes on at once if nobody is there, and with one for a program after a countdown.
func TestGoesOnByItself(t *testing.T) {
	enter := deskStep{Do: desk.Key, Keys: []string{"enter"}}
	at := func(state string) func(*going) { return func(g *going) { g.set(func() { g.state = state }) } }
	other := func(g *going) { g.set(func() { g.front = mailOpen }) }
	for _, x := range []struct {
		name  string
		step  deskStep
		card  bool
		first func(g *going)
		do    func(g *going) // once DeskDive has the step
		why   string         // that the page has
		halt  []string       // that is kept
		hears string
	}{
		{"somebody uses the mouse", aKey, false, func(g *going) { g.who.touches(); at(desk.Paused)(g) }, nil, "", []string{haltPerson}, "was at the computer"},
		{"steps that change nothing", aKey, false, at(desk.Stuck), nil, stuckNow, []string{haltStuck}, "Try another way"},
		{"another window during a text", aText, false, nil, other, otherFront, []string{haltFront}, partThere},
		{"another window before the click", enter, true, nil, other, otherFront, []string{haltCard, haltFront}, "so Workmate ended the last step"},
		{"no answer", enter, true, nil, func(g *going) { g.drive.Kill() }, noAnswer, []string{haltCard, haltSilent}, "goes on by itself"},
		{"a card that ran out", enter, true, nil, func(g *going) { g.carded.over <- true }, cardGone, []string{haltCard, haltExpired}, "Go on without that step"},
		{"a card that was called off", enter, true, nil, at(desk.CalledOff), calledOff, []string{haltCard, haltCalledOff}, "called it off"},
	} {
		t.Run(x.name, func(t *testing.T) {
			eachYes(t, true, func(t *testing.T, begins func(t *testing.T) *going) {
				g := begins(t)
				if x.card && g.wide {
					return // Hands has no card, and gives each answer at once
				}
				reasons := g.noting(t)
				g.set(func() { g.card = x.card })
				if x.first != nil {
					x.first(g)
				}
				began := time.Now()
				out := g.act(x.step)
				if x.do != nil {
					soon(t, "DeskDive has the step", func() (yes bool) {
						g.set(func() { yes = len(g.did) == 1 && (!x.card || g.state == desk.Reviewing) })
						return yes && (!x.card || g.shows() == wire.DeskReview)
					})
					began = time.Now()
					x.do(g)
				}
				waits := !g.wide || x.why == ""
				if waits {
					g.paused(out, x.why)
					if now := g.counts(); now.Card != (x.why == cardGone) {
						t.Errorf("the page has %+v", now)
					}
				}
				r := g.goneOn(out, 1)
				if took := time.Since(began); waits != (took >= deskQuiet) {
					t.Errorf("it went on after %v", took)
				}
				if !strings.Contains(r.Text, x.hears) || strings.Contains(r.Text, "user let it go on") {
					t.Errorf("the model hears: %s", r.Text)
				}
				if got := reasons(); !slices.Equal(got, x.halt) {
					t.Errorf("kept: %q", got)
				}
				if want := map[bool]string{true: "Mail", false: "Notes"}[g.wide && x.why == otherFront]; g.now().Program != want {
					t.Errorf("it goes on in %s, and not in %s", g.now().Program, want)
				}
				if x.why == cardGone { // that step is not tried again
					did := g.steps()
					if r := g.hears(g.act(enter)); !strings.Contains(r.Text, "Step 1 was not done") || g.steps() != did {
						t.Errorf("the same step once more: %+v", r)
					}
				}
				g.set(func() { g.card = false })
				if r := g.hears(g.act(aKey)); !strings.Contains(r.Text, "Did 1 of 1") {
					t.Errorf("the next step: %+v", r)
				}
			})
		})
	}
}

// TestGivesWay: each new touch begins the time anew, also while another DeskDive starts.
func TestGivesWay(t *testing.T) {
	eachYes(t, true, func(t *testing.T, begins func(t *testing.T) *going) {
		g := begins(t)
		g.set(func() { g.state = desk.Paused })
		g.who.touches()
		out := g.act(aKey)
		if g.paused(out, ""); g.now().Back != 0 {
			t.Error("a countdown while somebody is busy")
		}
		first := g.counts()
		for range 3 {
			g.who.touches()
			soon(t, "no countdown", func() bool { return g.now().Back == 0 })
			if next := g.counts(); next.Back <= first.Back || next.Wait != first.Wait {
				t.Errorf("after a touch: %+v, and before %+v", next, first)
			}
		}
		g.set(func() {
			if g.runs != 0 || !slices.Equal(g.did, g.before()) || len(out) != 0 {
				t.Errorf("while somebody uses the mouse: %d DeskDives more, done %v", g.runs, g.did)
			}
			g.starts = func() { g.who.touches() }
		})
		at := g.who.Last()
		g.goneOn(out, 2) // the one that began while somebody came did nothing
		if d := time.Since(g.who.Last()); d < deskQuiet || !g.who.Last().After(at) {
			t.Errorf("it went on %v after the last touch", d)
		}
		g.only(g.before()...)
	})
}

// TestStopsInAPause: each way to stop it ends the task in each part of a pause, and no other
// DeskDive does anything after that.
func TestStopsInAPause(t *testing.T) {
	const busy, counting, starts = "while somebody is busy", "during the countdown", "while another DeskDive starts"
	for name, x := range map[string]struct {
		do    func(g *going)
		why   string
		keeps bool // the yes for later turns
	}{
		"Stop or Take back":   {func(g *going) { g.app.deskWord("s", wire.DeskStop, g.task.run) }, stoppedBy, false},
		"Escape twice":        {func(g *going) { g.who.escapes() }, stoppedBy, false},
		"Escape for DeskDive": {func(g *going) { g.set(func() { g.state = desk.Stopped }) }, stoppedBy, false},
		"Stop of the turn":    {func(g *going) { g.app.deskTurn("s", true) }, stoppedBy, false},
		"the end of the turn": {func(g *going) { g.app.deskTurn("s", false) }, turnOver, true},
		"the end of the time": {func(g *going) { g.app.endTask(g.task, wire.DeskOver, timeUp) }, timeUp, true},
	} {
		for _, when := range []string{busy, counting, starts} {
			if name == "Escape for DeskDive" && when == starts {
				continue // it is a new one, that nobody pressed anything for
			}
			t.Run(name+", "+when, func(t *testing.T) {
				eachYes(t, true, func(t *testing.T, begins func(t *testing.T) *going) {
					g := begins(t)
					if g.wide && name == "Escape for DeskDive" {
						return // there is none
					}
					g.set(func() { g.state = desk.Paused })
					g.who.touches()
					if when == starts {
						g.set(func() {
							g.starts = func() { x.do(g); soon(t, "it ends", func() bool { return g.app.desks.of("s") == nil }) }
						})
					}
					out := g.act(aKey)
					if g.paused(out, ""); when != busy {
						g.counts()
					}
					if when != starts {
						x.do(g)
					}
					r := g.hears(out)
					<-g.task.shut
					g.app.desks.mu.Lock()
					_, still := g.app.desks.granted("s", "c", notesOpen.Program, time.Now())
					g.app.desks.mu.Unlock()
					if r.OK || !strings.Contains(r.Text, x.why) || g.app.desks.of("s") != nil || still != x.keeps {
						t.Errorf("task %v, the yes is there: %v, the model hears: %s", g.app.desks.of("s"), still, r.Text)
					}
					g.only(g.before()...)
					g.set(func() {
						if g.ends != g.runs+1 {
							t.Errorf("%d DeskDives began, and %d ended", g.runs+1, g.ends)
						}
					})
					if !g.who.left() {
						t.Error("somebody still listens for a person")
					}
				})
			})
		}
	}
}

// TestEscapeTwiceAlwaysCounts: also when nothing waits, whatever DeskDive says about it.
func TestEscapeTwiceAlwaysCounts(t *testing.T) {
	eachYes(t, true, func(t *testing.T, begins func(t *testing.T) *going) {
		for name, during := range map[string]bool{"while the agent thinks": false, "during a step": true} {
			t.Run(name, func(t *testing.T) {
				g := begins(t)
				out := make(chan agent.Reply, 1)
				if during {
					out = g.act(aText)
					soon(t, "it types", func() bool { return g.steps() == 1 })
				}
				g.who.escapes()
				<-g.task.shut
				if during {
					if r := g.hears(out); r.OK || !strings.Contains(r.Text, stoppedBy) {
						t.Errorf("%+v", r)
					}
				}
				if _, still := g.app.desks.let("s", "c", notesOpen.Program, time.Now()); still || g.app.desks.of("s") != nil {
					t.Error("it still may")
				}
			})
		}
	})
}

// TestAStopJustBeforeItGoesOn: DeskDive heard Escape twice, and the app hears that only as it
// closes it. Then nothing goes on.
func TestAStopJustBeforeItGoesOn(t *testing.T) {
	eachYes(t, true, func(t *testing.T, begins func(t *testing.T) *going) {
		g := begins(t)
		if g.wide {
			return // there is no DeskDive that can hear it
		}
		g.set(func() {
			g.state = desk.Paused
			g.at = func(do string) {
				g.task.mu.Lock()
				closes := g.task.driver == nil
				g.task.mu.Unlock()
				if do == "state" && closes { // the last answer before that was still a pause
					g.set(func() { g.state = desk.Stopped })
				}
			}
		})
		if r := g.hears(g.act(aKey)); r.OK || !strings.Contains(r.Text, stoppedBy) {
			t.Errorf("%+v", r)
		}
		if _, still := g.app.desks.let("s", "c", notesOpen.Program, time.Now()); still || g.app.desks.of("s") != nil || g.runs != 0 {
			t.Errorf("%d DeskDives more, the yes is there: %v", g.runs, still)
		}
	})
}

// TestASilentDriverIsNoStop: a yes for longer stays when DeskDive gives no answer, because the app
// hears itself whether a person pressed Escape twice.
func TestASilentDriverIsNoStop(t *testing.T) {
	eachYes(t, false, func(t *testing.T, begins func(t *testing.T) *going) {
		g := begins(t)
		if g.wide {
			return // Hands always answers
		}
		g.drive.Kill()
		if r := g.hears(g.act(aKey)); !r.OK {
			t.Errorf("%+v", r)
		}
		if _, still := g.app.desks.let("s", "c", notesOpen.Program, time.Now()); !still {
			t.Error("the yes is gone")
		}
	})
}

// TestAStopDoesNotWaitForAnAnswer: DeskDive can give none until a text is typed, so a Stop closes it
// without asking. That also holds when the end of a pause had just asked.
func TestAStopDoesNotWaitForAnAnswer(t *testing.T) {
	eachYes(t, true, func(t *testing.T, begins func(t *testing.T) *going) {
		for _, x := range []struct {
			name  string
			step  deskStep
			state string
			asked bool // DeskDive was asked before the Stop
		}{
			{"during a text", aText, "running", false},
			{"a pause that ends has just asked", aKey, desk.Stuck, true},
		} {
			for name, stop := range map[string]func(g *going){
				"Stop":         func(g *going) { g.app.deskWord("s", wire.DeskStop, g.task.run) },
				"Escape twice": func(g *going) { g.who.escapes() },
				"a message":    func(g *going) { g.app.deskTurn("s", true) },
			} {
				t.Run(x.name+", "+name, func(t *testing.T) {
					g := begins(t)
					if g.wide && x.asked {
						return // nothing asks Hands before it closes
					}
					deskPace = time.Second // looksFast puts it back
					does, asks, free := make(chan bool, 1), make(chan bool, 9), make(chan bool)
					defer close(free)
					g.set(func() {
						g.state = x.state
						g.at = func(do string) {
							switch do {
							case x.step.Do:
								does <- true
							case "state":
								g.task.mu.Lock()
								closes := g.task.driver == nil
								g.task.mu.Unlock()
								if closes {
									asks <- true
									<-free
								}
							}
						}
					})
					out := g.act(x.step)
					if <-does; x.asked {
						<-asks
					}
					at := time.Now()
					stop(g)
					select {
					case <-g.drive.gone:
					case <-time.After(inTime):
						t.Fatal("DeskDive is still there")
					}
					if took := time.Since(at); took > deskPace/2 {
						t.Errorf("it typed on for %v", took)
					}
					if r := g.hears(out); r.OK {
						t.Errorf("%+v", r)
					}
					if _, still := g.app.desks.let("s", "c", notesOpen.Program, time.Now()); still {
						t.Error("the yes is still there")
					}
				})
			}
		}
	})
}

// TestGoesOnAfterABreak: no person has to come for it, whatever DeskDive was at. It goes on only
// once somebody can reach it again, and a Stop from meanwhile comes first.
func TestGoesOnAfterABreak(t *testing.T) {
	eachYes(t, false, func(t *testing.T, begins func(t *testing.T) *going) {
		for _, s := range []deskStep{aText, aKey, {Do: desk.Click, X: 1, Y: 1}} {
			for _, back := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, back at once %v", s.Do, back), func(t *testing.T) {
					g := begins(t)
					g.breaksAt(s.Do, back)
					out := g.act(s, aKey)
					if !back {
						g.paused(out, serverBroke)
						time.Sleep(2 * deskQuiet)
						if now := g.now(); g.runs != 0 || len(out) != 0 || now.Back != 0 {
							t.Fatalf("it goes on while nobody can reach it: %+v", now)
						}
						g.links(Linked)
					}
					at := time.Now()
					r := g.goneOn(out, 1)
					if took := time.Since(at) + deskPace; g.wide != (took < deskQuiet) { // it looks each pace
						t.Errorf("it went on after %v", took)
					}
					if !strings.Contains(r.Text, "connection with the server") {
						t.Errorf("the model hears: %s", r.Text)
					}
					g.only(s.Do)
				})
			}
		}
		t.Run("somebody was there meanwhile", func(t *testing.T) {
			g := begins(t)
			g.hears(g.act(aKey))
			g.proves()
			g.links("")
			g.who.touches()
			g.links(Linked)
			out := g.act(aKey)
			g.paused(out, serverBroke)
			g.goneOn(out, 1)
			if d := time.Since(g.who.Last()); d < deskQuiet {
				t.Errorf("it went on %v after the last touch", d)
			}
			g.only(desk.Key)
		})
		t.Run("nothing was done, and nobody was there", func(t *testing.T) {
			g := begins(t)
			g.hears(g.act(aKey))
			g.proves()
			g.links("")
			g.links(Linked)
			if r := g.hears(g.act(aKey)); !strings.Contains(r.Text, "Did 1 of 1") || g.runs != 0 {
				t.Errorf("%d DeskDives more: %+v", g.runs, r)
			}
		})
		t.Run("a break during the countdown", func(t *testing.T) {
			g := begins(t)
			g.set(func() { g.state = desk.Paused })
			g.who.touches()
			out := g.act(aKey)
			g.counts()
			g.links("")
			soon(t, "no countdown", func() bool { return g.now().Back == 0 })
			time.Sleep(2 * deskQuiet)
			if len(out) != 0 || g.runs != 0 {
				t.Fatal("it goes on while nobody can reach it")
			}
			at := time.Now()
			g.links(Linked)
			if g.goneOn(out, 1); time.Since(at)+deskPace < deskQuiet {
				t.Errorf("it went on after %v, so nobody could stop it", time.Since(at))
			}
		})
		late := map[string]func(g *going){ // a Stop can come after the connection is back
			"marks do not count": func(g *going) { g.app.patience.silent(); g.app.patience.silent() }, // see patience
			"an older server":    func(g *going) { g.marks(false) },
		}
		for name, has := range late {
			t.Run(name, func(t *testing.T) {
				g := begins(t)
				has(g)
				g.breaksAt(desk.Key, true)
				at := time.Now()
				if g.goneOn(g.act(aKey), 1); time.Since(at) < deskQuiet {
					t.Errorf("it went on after %v", time.Since(at))
				}
			})
			for how, breaks := range map[string]func(g *going){
				"for a while": func(g *going) { g.links(""); time.Sleep(2 * deskPace); g.links(Linked) },
				"at once":     func(g *going) { g.links(""); g.links(Linked) },
			} {
				for why, stop := range map[string]bool{otherFront + ", no Stop": false, otherFront + ", a Stop": true, stuckNow + ", no Stop": false, stuckNow + ", a Stop": true} {
					t.Run(name+", "+why+", a break "+how, func(t *testing.T) {
						why, _, _ := strings.Cut(why, ",")
						g := begins(t)
						has(g)
						g.who.touches() // so there is a pause in which the connection can break
						g.anew()
						step := aText
						if why == stuckNow { // DeskDive is there in this one
							step = aKey
							g.set(func() { g.state = desk.Stuck })
						} else {
							g.set(func() {
								g.at = func(do string) {
									if do == step.Do {
										g.set(func() { g.front = mailOpen })
									}
								}
							})
						}
						out := g.act(step)
						g.paused(out, why)
						time.Sleep(deskQuiet / 2) // else the rest of the countdown would do
						breaks(g)
						at := time.Now()
						if g.counts(); stop { // it was pressed during the break, and comes now
							g.app.deskWord("s", wire.DeskStop, g.task.run)
							if r := g.hears(out); r.OK || g.runs != 0 {
								t.Errorf("after a Stop it goes on, with %d DeskDives more: %+v", g.runs, r)
							}
							return
						}
						if g.goneOn(out, 1); time.Since(at)+deskPace < deskQuiet {
							t.Errorf("it went on after %v, so a Stop would come too late", time.Since(at))
						}
					})
				}
			}
		}
	})
}

// drawnAs is a picture in one shade.
func drawnAs(shade uint8) []byte {
	m := image.NewGray(image.Rect(0, 0, 10, 10))
	for i := range m.Pix {
		m.Pix[i] = shade
	}
	var b bytes.Buffer
	jpeg.Encode(&b, m, nil)
	return b.Bytes()
}

// TestThreeInARowEnds: twice the agent has to find another way, and the third time the call
// ends and the user hears of it. What went well in between begins the count anew.
func TestThreeInARowEnds(t *testing.T) {
	for name, fails := range map[string]func(g *going){
		"nothing changes": func(g *going) { g.state = desk.Stuck },
		"no answer":       func(g *going) { go g.drive.Kill() },
	} {
		t.Run(name, func(t *testing.T) {
			eachYes(t, true, func(t *testing.T, begins func(t *testing.T) *going) {
				quietFor(t, 40*time.Millisecond)
				g := begins(t)
				if g.wide && name == "no answer" {
					return // Hands always gives one
				}
				quietFor(t, 40*time.Millisecond)
				shade := uint8(0)
				g.set(func() { g.paints = func() []byte { return drawnAs(shade) } })
				g.hears(g.act())
				third := func(n int) agent.Reply {
					t.Helper()
					g.set(func() { fails(g) })
					if name == "no answer" {
						<-g.drive.gone
					}
					r := g.hears(g.act(aKey))
					if ends := n == 3; r.OK == ends || strings.Contains(r.Text, "third time in a row") != ends || strings.Contains(r.Text, "ell the user") != ends {
						t.Fatalf("time %d: %+v", n, r)
					}
					return r
				}
				third(1)
				third(2)
				g.set(func() { shade = 200 })
				if r := g.hears(g.act(aKey)); !strings.Contains(r.Text, "Did 1 of 1") {
					t.Fatalf("%+v", r)
				}
				for n := 1; n <= 3; n++ {
					third(n)
				}
				if g.app.desks.of("s") != g.task || g.now().State != wire.DeskLive {
					t.Errorf("the task ended with the call, and the page has %+v", g.now())
				}
				if r := g.hears(g.act()); !r.OK {
					t.Errorf("the next call: %+v", r)
				}
			})
		})
	}
}

// TestAYesWhileACardWaits: a person lets the session use the computer while DeskDive waits for a
// click. That step is not done by it, and it can be done again without one.
func TestAYesWhileACardWaits(t *testing.T) {
	g := newGoing(t, true, "")
	enter := deskStep{Do: desk.Key, Keys: []string{"enter"}}
	g.task.mu.Lock()
	g.task.hands, g.task.driver = false, g.task.driver.(breakHands).breakDriver
	g.task.mu.Unlock()
	g.task.wide.Store(false)
	g.set(func() { g.card = true })
	out := g.act(enter)
	soon(t, "it waits for a click", func() bool { return g.shows() == wire.DeskReview })
	g.task.wide.Store(true)
	g.carded.over <- true
	if r := g.hears(out); !r.OK || !strings.Contains(r.Text, noClicks) || strings.Contains(r.Text, leaveIt) {
		t.Errorf("the model hears %+v", r)
	}
	g.set(func() { g.card = false })
	if r := g.hears(g.act(enter)); !strings.Contains(r.Text, "Did 1 of 1") || g.hands != 1 {
		t.Errorf("%d Hands: %+v", g.hands, r)
	}
}

// dives gives a wide task the DeskDive that it had before its yes for the computer.
func (g *going) dives() {
	g.task.mu.Lock()
	defer g.task.mu.Unlock()
	g.task.hands, g.task.driver = false, g.task.driver.(breakHands).breakDriver
}

// TestATouchBeforeHandsCounts: Hands takes the place of a DeskDive just after a person used the
// mouse. It knows nothing of that itself.
func TestATouchBeforeHandsCounts(t *testing.T) {
	g := newGoing(t, true, "")
	g.dives()
	g.who.touches()
	out := g.act(aKey)
	g.paused(out, "")
	g.goneOn(out, 1)
	g.only()
	if d := time.Since(g.who.Last()); d < deskQuiet {
		t.Errorf("it went on %v after the touch", d)
	}
}

// TestHandsLetGoInAPauseAtTheirStart: a person comes just as Hands takes the place of a DeskDive.
func TestHandsLetGoInAPauseAtTheirStart(t *testing.T) {
	g := newGoing(t, true, "")
	g.dives()
	g.task.wide.Store(false) // that yes comes in the pause
	g.set(func() { g.state = desk.Paused })
	out := g.act(aKey)
	g.paused(out, "")
	g.task.wide.Store(true)
	g.set(func() { g.starts = func() { g.who.touches() } })
	g.task.poke <- wire.DeskResume
	soon(t, "it pauses anew, without a driver", func() (gone bool) {
		g.set(func() { gone = g.runs == 1 && g.ends == 2 })
		return gone && g.now().State == wire.DeskPaused
	})
	g.goneOn(out, 2)
}

// TestNoProgramComesOverAPerson: somebody comes just before the program of a start is brought to
// the front. It comes there once that one is gone.
func TestNoProgramComesOverAPerson(t *testing.T) {
	g := newGoing(t, true, "")
	g.set(func() {
		g.at = func(do string) {
			if do == "state" {
				g.set(func() { g.at = nil })
				g.who.touches()
			}
		}
	})
	out := make(chan agent.Reply, 1)
	go func() { out <- g.app.turnTo(g.task, mailOpen.Program, "read it") }()
	g.paused(out, "")
	if g.set(func() {
		if g.next != 0 {
			t.Errorf("the program came to the front %d times", g.next)
		}
	}); g.now().Program != "Mail" {
		t.Errorf("the page has %+v", g.now())
	}
	g.goneOn(out, 1)
	if g.now().Program != "Mail" {
		t.Errorf("it goes on in %s", g.now().Program)
	}
}

// TestWithoutTheHookItWaits: with a yes for one program a person lets it go on, as before.
func TestWithoutTheHookItWaits(t *testing.T) {
	b := newBreaks(t)
	quietFor(t, 40*time.Millisecond)
	for state, shows := range map[string]string{desk.Paused: wire.DeskPaused, desk.Stuck: wire.DeskStuck} {
		b.set(func() { b.state = state })
		out := b.act()
		soon(t, "it waits", func() bool { return b.shows() == shows })
		time.Sleep(5 * deskQuiet)
		if now := b.now(); len(out) != 0 || now.Itself || now.Back != 0 || now.Wait == 0 {
			t.Errorf("without a person: %d replies, the page has %+v", len(out), now)
		}
		b.app.desks.of("s").poke <- wire.DeskResume
		b.hears(out)
	}
	b.breaksAt(desk.Key, true)
	out := b.act(aKey)
	b.asks(out)
	b.goesOnAnew(out)
	if err := b.app.letAll("s"); err == nil || b.task.wide.Load() {
		t.Errorf("the task can use the whole computer: %v", err)
	}
}

// TestWhenItGoesOn is the rule by itself.
func TestWhenItGoesOn(t *testing.T) {
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	for _, x := range []struct {
		name        string
		wide        bool
		why         string
		began, last time.Time
		want        time.Time
	}{
		{"nobody ever touched it", true, haltFront, now, time.Time{}, now},
		{"nobody did for long", true, haltServer, now, ago(time.Hour), now},
		{"somebody just did", true, haltFront, now, ago(3 * time.Second), now.Add(deskQuiet - 3*time.Second)},
		{"DeskDive says that somebody did", true, haltPerson, now, ago(time.Hour), now.Add(deskQuiet)},
		{"one program, nobody did for long", false, haltFront, now, ago(time.Hour), now.Add(deskQuiet)},
		{"one program, somebody did later", false, haltPerson, ago(time.Minute), now, now.Add(deskQuiet)},
	} {
		got := goesOnAt(x.wide, x.why, x.began, x.last)
		if got.Before(now) {
			got = now
		}
		if !got.Equal(x.want) {
			t.Errorf("%s: in %v, and not %v", x.name, got.Sub(now), x.want.Sub(now))
		}
	}
	if deskQuiet != 10*time.Second {
		t.Errorf("it waits %v", deskQuiet)
	}
}
