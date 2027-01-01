package server

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
	"github.com/leonx03/workmate/internal/wordtest"
)

var ownTurn = wire.Event{Kind: wire.Text, Text: "My command has ended."}

// everyKind gives one session of each kind that a person can stop, all at work. Who leads comes first.
func (p *tide) everyKind() [][2]string {
	p.t.Helper()
	boss := p.gives("", wire.Coordinator, "d")
	lead := p.gives(boss, wire.Lead, "d")
	return [][2]string{{"a coordinator", boss}, {"a lead", lead}, {"a thread under a lead", p.gives(lead, "", "d")}, {"an ordinary session", p.gives("", "", "d")}}
}

// shows holds the row of a session to whether it says that somebody stopped it: as a page gets it in the
// list, and by itself when it changes, and as the one that leads it reads it.
func (p *tide) shows(what, id string, stopped bool) {
	p.t.Helper()
	w := &watcher{out: make(chan []byte, 64), stop: make(chan struct{})}
	p.s.mu.Lock()
	p.s.watchers[w] = true
	p.s.mu.Unlock()
	p.s.pushRow(id)
	p.s.mu.Lock()
	delete(p.s.watchers, w)
	p.s.mu.Unlock()
	pushed := (&quiet{page: w}).rows(id)
	if len(pushed) != 1 {
		p.t.Fatalf("%s: %d rows", what, len(pushed))
	}
	me := p.session(id)
	line := p.s.row(me, me)
	if list := p.row(id).Halted; list != stopped || pushed[0].Halted != stopped || strings.Contains(line, "stopped before it was finished") != stopped {
		p.t.Errorf("%s: stopped is %v in the list and %v in its row, want %v, and who leads it reads %q", what, list, pushed[0].Halted, stopped, line)
	}
}

func (p *tide) stop(id string) {
	p.t.Helper()
	p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
}

// What a stopped session left in the background can end, and then its agent begins a turn by itself. That
// is stopped each time, in each kind of session and also after a new start, until somebody writes in it.
func TestNoStoppedSessionGoesOnByItself(t *testing.T) {
	p := newTide(t)
	p.l.hello.Presses = true
	all := p.everyKind()
	for _, x := range all {
		p.shows(x[0]+" at work", x[1], false)
		p.stop(x[1])
		p.shows(x[0]+" that still stops", x[1], false)
		p.halted(x[1])
		p.shows(x[0], x[1], true) // also while those that it leads are still at work
	}
	for _, x := range all {
		what, id := x[0], x[1]
		for _, when := range []string{"the first time", "once more", "after a new start"} {
			if when == "after a new start" {
				p.pier.again()
			}
			drain(p.l)
			p.happen(id, ownTurn)
			if list := p.ownStops(); len(list) != 1 || list[0].Session != id || list[0].ID == "" {
				t.Errorf("%s, %s: the app got %+v", what, when, list)
			}
			p.happen(id, ownTurn)
			if list := p.ownStops(); len(list) != 0 {
				t.Errorf("%s, %s: it is stopped again: %+v", what, when, list)
			}
			p.halted(id)
			if x := p.session(id); x.State != wire.Idle || x.Halter != "phone" {
				t.Errorf("%s, %s: %s, stopped by %q", what, when, x.State, x.Halter)
			}
			p.shows(what+", "+when, id, true)
		}
	}
	slices.Reverse(all) // so that no report comes in between
	for _, x := range all {
		what, id := x[0], x[1]
		p.write(id, "go on")
		p.shows(what+" with a message", id, false)
		p.ends(id)
		p.ends(id)
		p.shows(what+" after a message", id, false)
		drain(p.l)
		p.happen(id, ownTurn)
		if list := p.ownStops(); len(list) != 0 {
			t.Errorf("%s, after a message: %+v", what, list)
		}
		p.happen(id, wire.Event{Kind: wire.Done})
	}
}

// Who leads a session can stop it too, and lets it go on with a message.
func TestAThreadThatItsLeadStopped(t *testing.T) {
	for _, role := range []string{wire.Lead, wire.Coordinator} {
		p := newTide(t)
		p.l.hello.Presses = true
		boss := p.gives("", role, "d")
		kid := p.gives(boss, "", "d")
		ask := func(do string) {
			t.Helper()
			if _, err := p.s.supervised(p.session(boss), p.l, wire.SupervisorAsk{Session: boss, Do: do, To: kid, Text: "go on"}); err != nil {
				t.Fatal(err)
			}
		}
		ask("stop")
		p.halted(kid)
		drain(p.l)
		p.happen(kid, ownTurn)
		if list := p.ownStops(); len(list) != 1 {
			t.Errorf("stopped by a %s: %+v", role, list)
		}
		p.halted(kid)
		ask("send")
		p.ends(kid)
		drain(p.l)
		p.happen(kid, ownTurn)
		if list := p.ownStops(); len(list) != 0 {
			t.Errorf("after a message of a %s: %+v", role, list)
		}
	}
}

// A turn can end in other ways than by a Stop. Then what ends in the background lets the session go on as
// before, also after a new start of the server.
func TestWhoWasNotStoppedGoesOnByItself(t *testing.T) {
	for how, ends := range map[string]func(p *tide, id string){
		"it ended by itself": func(p *tide, id string) { p.ends(id) },
		"the link broke": func(p *tide, id string) {
			p.off()
			p.on()
			p.ends(id)
		},
		"the app started again": func(p *tide, id string) {
			p.happen(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutOff})
		},
		"a usage limit": func(p *tide, id string) {
			p.happen(id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, Text: hitLimit})
			if p.session(id).Limit == nil {
				p.t.Error("there is no limit")
			}
			p.later(51 * time.Hour)
			p.ends(id)
		},
		"an update": func(p *tide, id string) {
			p.updating(nil)
			p.happen(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
			if !p.session(id).Parked {
				p.t.Error("it is not parked")
			}
			p.updated()
			p.ends(id)
		},
	} {
		p := newTide(t)
		p.l.hello.Presses = true
		for _, x := range p.everyKind() {
			what, id := x[0], x[1]
			ends(p, id)
			p.shows(how+", "+what, id, false)
			for _, when := range []string{"at once", "after a new start"} {
				if when == "after a new start" {
					p.pier.again()
				}
				drain(p.l)
				p.happen(id, ownTurn)
				if list, x := p.ownStops(), p.session(id); len(list) != 0 || x.Halter != "" || x.State != wire.Running {
					t.Errorf("%s, %s, %s: %s, stopped by %q, the app got %+v", how, what, when, x.State, x.Halter, list)
				}
				p.happen(id, wire.Event{Kind: wire.Done})
				p.shows(how+", "+what+", "+when, id, false)
			}
		}
		for _, role := range []string{wire.Lead, wire.Coordinator} {
			p := newTide(t)
			boss := p.gives("", role, "d")
			kid := p.gives(boss, "", "d")
			ends(p, boss)
			p.pier.again()
			p.ends(kid)
			if x := p.session(boss); len(p.reports(boss, kid)) != 1 || !busy(x) || x.Halter != "" {
				t.Errorf("%s: a %s is %s, stopped by %q, and heard %d times", how, role, x.State, x.Halter, len(p.reports(boss, kid)))
			}
		}
	}
}

// bossStopped is a coordinator that a person stopped while it waited to merge. That one of its sessions
// has a pull request, and ended. The others are at work.
func bossStopped(t *testing.T) (p *tide, boss string, kids []string, land wire.Land) {
	t.Helper()
	p = newTide(t)
	boss = p.gives("", wire.Coordinator, "d")
	for range 4 {
		kids = append(kids, p.gives(boss, "", "d"))
	}
	p.looks(kids[0], ci(3, "c1", ciRuns))
	p.ends(kids[0])
	p.ends(boss) // with the report
	p.write(boss, "merge it")
	p.takes(boss)
	land = p.starts(boss, 3)
	p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &land})
	p.stop(boss)
	p.halted(boss)
	return p, boss, kids, land
}

// A stopped coordinator hears nothing of what ends under it, or it would go on by itself. That waits, and
// comes once with the next message.
func TestWhatAStoppedCoordinatorHearsLater(t *testing.T) {
	p, boss, kids, land := bossStopped(t)
	p.ends(kids[2])
	p.looks(kids[0], ci(3, "c1", wire.ChecksFailed))
	p.over(boss, land, wire.LandMerged, "") // the app was merging it just then
	p.stop(kids[1])
	p.halted(kids[1])
	p.must("phone", "DELETE", "/api/sessions/"+kids[1], nil)
	heard := func() (ends, gone, merges, faults int) {
		p.s.store.Walk(boss, func(ev wire.Event) {
			for _, is := range []struct {
				n  *int
				is bool
			}{{&ends, ev.From == kids[2] && ev.About > 0}, {&gone, strings.Contains(ev.Text, "The user deleted this session")}, {&merges, len(ev.Lands) > 0}, {&faults, len(ev.Faults) > 0}} {
				if ev.Kind == wire.User && is.is {
					*is.n++
				}
			}
		})
		return
	}
	if a, b, c, d := heard(); a+b+c+d != 0 || busy(p.session(boss)) || p.session(boss).Halter != "phone" {
		t.Errorf("it heard %d %d %d %d, and is %s", a, b, c, d, p.session(boss).State)
	}
	p.write(boss, "how is it?")
	p.ends(boss)
	p.ends(boss)
	if a, b, c, d := heard(); a != 1 || b != 1 || c != 1 || d != 1 {
		t.Errorf("after a message it heard %d of the end, %d of the deleted one, %d of the merge and %d of the checks", a, b, c, d)
	}
	p.ends(kids[3])
	if n := len(p.reports(boss, kids[3])); n != 1 || !busy(p.session(boss)) {
		t.Errorf("what ended after that it heard %d times, %s", n, p.session(boss).State)
	}
}

// What Workmate told just before the Stop goes with it if no model read it. A note, and the end of a
// session that is deleted, nothing else tells again. So those come back as they were, once.
func TestWhatAStopTookBackIsToldAgain(t *testing.T) {
	for _, role := range []string{wire.Lead, wire.Coordinator} {
		for _, own := range []bool{false, true} {
			p := newTide(t)
			p.lets(true)
			boss := p.gives("", role, "d")
			kid := p.gives(boss, "", "d")
			p.ends(kid)
			p.must("phone", "DELETE", "/api/sessions/"+kid, nil)
			if own { // it was told on another kind of model than the one that it has now
				if _, err := p.s.store.Append(boss, wire.Event{Kind: wire.User, ID: "note", From: boss, By: wire.Self, Own: true, Text: store.FromWorkmate + " The secret is out.", Account: "d", Model: "m"}); err != nil {
					t.Fatal(err)
				}
			} else if !p.s.tellAsker(privateAsk{ID: "one", Session: boss, Computer: p.pc}, "it is done") {
				t.Fatal("it was not told")
			}
			told := func() (report, note int) {
				never := p.s.store.Never(boss)
				for _, ev := range p.messages(boss) {
					if never[ev.Seq] {
						continue
					}
					if ev.About > 0 && ev.From == kid {
						report++
					}
					if strings.HasSuffix(ev.Text, "The private task that you asked for: it is done") || own && strings.Contains(ev.Text, "took it back before") {
						note++
					}
					if strings.Count(ev.Text, store.FromWorkmate) > 1 || strings.Count(ev.Text, notSeen) > 1 || own && ev.Again > 0 && wordtest.In(ev.Text, "secret") {
						t.Errorf("a %s was told %q", role, ev.Text)
					}
				}
				return report, note
			}
			p.stop(boss)
			for _, ev := range p.s.store.Pending(boss) {
				p.happen(boss, wire.Event{Kind: wire.TakeBack, ID: store.CommandID(ev), OK: true, Why: wire.OrderStopped})
			}
			p.halted(boss)
			p.pier.again()
			if a, b := told(); a+b != 0 || busy(p.session(boss)) || p.session(boss).Halter != "phone" {
				t.Errorf("a stopped %s has %d and %d, %s", role, a, b, p.session(boss).State)
			}
			p.must("phone", "POST", "/api/sessions/"+boss+"/messages", map[string]any{"text": "how is it?", "share": true})
			for range 2 {
				p.ends(boss)
				p.pier.again()
			}
			if a, b := told(); a != 1 || b != 1 {
				t.Errorf("after a message a %s has %d reports of the deleted one and %d notes", role, a, b)
			}
		}
	}
}

// A stopped coordinator merges, starts and sends nothing: not in a turn that it began by itself, and not
// with what it asked just before the Stop.
func TestAStoppedCoordinatorDoesNothing(t *testing.T) {
	p, boss, kids, _ := bossStopped(t)
	p.ends(kids[2])
	p.looks(kids[0], ci(3, "c1", wire.ChecksPassed))
	asks := []wire.SupervisorAsk{{Session: boss, Do: "pr", Repo: "me/shop", Number: 3, Commit: "c1"},
		{Session: boss, Do: "start", Text: "x"}, {Session: boss, Do: "manage", Text: "x"}, {Session: boss, Do: "send", To: kids[2], Text: "x"}}
	nothing := func(what string, me wire.Session) {
		t.Helper()
		was := p.lasts()
		for _, q := range asks {
			if _, err := p.s.supervised(me, p.l, q); err == nil || !strings.Contains(err.Error(), "was stopped") {
				t.Errorf("%s, %s: %v", what, q.Do, err)
			}
		}
		if p.lasts() != was {
			t.Errorf("%s: something began", what)
		}
	}
	p.happen(boss, ownTurn)
	nothing("in a turn of its own", p.session(boss))
	p.halted(boss)
	p.write(boss, "go on")
	p.takes(boss)
	before := p.session(boss)
	p.stop(boss)
	nothing("stopped while it asked", before)
	p.halted(boss)
	p.write(boss, "go on")
	p.ends(boss) // and what it missed
	p.write(boss, "merge it, and go on")
	p.takes(boss)
	for _, q := range asks {
		if _, err := p.s.supervised(p.session(boss), p.l, q); err != nil {
			t.Errorf("after a message, %s: %v", q.Do, err)
		}
	}
}

// An answer of a person on a choice, or to a question, is a message. So what waited comes right behind it.
func TestAnAnswerLetsAStoppedCoordinatorGoOn(t *testing.T) {
	c := newChooser(t)
	kid := c.begin(c.boss, "", "/w", "c")
	c.ends(c.boss)
	c.write(c.boss, "go on")
	c.takes(c.boss)
	id := c.leaves(wire.SupervisorAsk{Question: "Which one?", Options: []string{"a", "b"}})
	c.must("phone", "POST", "/api/sessions/"+c.boss+"/stop", nil)
	c.halted(c.boss)
	c.speaks(kid, "It is done.")
	if x := c.session(c.boss); busy(x) || x.Halter != "phone" || len(c.reports(c.boss, kid)) != 0 {
		t.Fatalf("%s, stopped by %q, %d reports", x.State, x.Halter, len(c.reports(c.boss, kid)))
	}
	if code, text := c.answers(id, "", "option", 1); code != http.StatusNoContent {
		if code, text = c.answers(id, "a"); code != http.StatusNoContent {
			t.Fatal(code, text)
		}
	}
	if x := c.session(c.boss); !busy(x) || x.Halter != "" || len(c.reports(c.boss, kid)) != 1 {
		t.Errorf("a choice: %s, stopped by %q, %d reports", x.State, x.Halter, len(c.reports(c.boss, kid)))
	}

	p := newTide(t)
	boss := p.gives("", wire.Coordinator, "d")
	kid = p.gives(boss, "", "d")
	p.happen(boss, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "x", Parent: "task"})
	p.stop(boss)
	p.happen(boss, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5, Halted: true}}, wire.Event{Kind: wire.Done, Asks: []string{"q"}})
	p.ends(kid)
	if x := p.session(boss); x.State != wire.Asking || x.Halter != "phone" || len(p.reports(boss, kid)) != 0 {
		t.Fatalf("%s, stopped by %q, %d reports", x.State, x.Halter, len(p.reports(boss, kid)))
	}
	p.must("phone", "POST", "/api/sessions/"+boss+"/answer", map[string]any{"id": "q", "ok": true})
	if x := p.session(boss); x.Halter != "" || len(p.reports(boss, kid)) != 1 {
		t.Errorf("a question: %s, stopped by %q, %d reports", x.State, x.Halter, len(p.reports(boss, kid)))
	}
}

// A message that is taken back before the model read it lifts no Stop. What came behind it goes back too.
func TestAMessageTakenBackLeavesASessionStopped(t *testing.T) {
	p := newTide(t)
	p.lets(true)
	p.l.hello.Presses = true
	boss := p.gives("", wire.Coordinator, "d")
	kid := p.gives(boss, "", "d")
	p.stop(boss)
	p.ends(kid)
	p.write(boss, "go on") // the report comes right behind it
	all := p.messages(boss)
	name := all[slices.IndexFunc(all, func(ev wire.Event) bool { return ev.Text == "go on" })].ID
	for _, ev := range p.s.store.Pending(boss) {
		p.happen(boss, wire.Event{Kind: wire.Got, ID: wire.Has + store.CommandID(ev), Cuts: true})
	}
	drain(p.l)
	if x := p.session(boss); x.Halter != "" || len(p.reports(boss, kid)) != 1 {
		t.Fatalf("with a message: stopped by %q, %d reports", x.Halter, len(p.reports(boss, kid)))
	}
	p.shows("with a message", boss, false)
	if code, text := p.press("phone", boss, "back", name); code != http.StatusAccepted {
		t.Fatal(code, text)
	}
	orders, _ := p.orders()
	p.happen(boss, wire.Event{Kind: wire.Got, ID: wire.TakeBack + ":" + orders[0].ID, OK: true})
	if x := p.session(boss); x.Halter != "phone" {
		t.Errorf("taken back: stopped by %q", x.Halter)
	}
	stop := slices.DeleteFunc(drain(p.l), func(c wire.Command) bool { return c.Type != "stop" || len(c.Only) == 0 })
	if len(stop) == 0 {
		t.Fatal("the app does not hear that the report is stopped")
	}
	for _, ev := range p.s.store.Pending(boss) {
		if !slices.Contains(stop[len(stop)-1].Only, store.CommandID(ev)) {
			t.Errorf("%q is not stopped", ev.Text)
		}
		p.happen(boss, wire.Event{Kind: wire.TakeBack, ID: store.CommandID(ev), OK: true, Why: wire.OrderStopped})
	}
	p.halted(boss)
	if x := p.session(boss); busy(x) {
		t.Errorf("it goes on with the report: %s", x.State)
	}
	p.shows("taken back", boss, true)
	drain(p.l)
	p.happen(boss, ownTurn)
	if list := p.ownStops(); len(list) != 1 {
		t.Errorf("in a turn of its own: %+v", list)
	}
	p.halted(boss)
	p.write(boss, "how is it?")
	p.ends(boss)
	if n := len(p.reports(boss, kid)); n != 2 { // the first one no model got
		t.Errorf("after a message it has %d reports", n)
	}
}
