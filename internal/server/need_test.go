package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// open is a page that somebody has open.
type open struct {
	*net
	w *watcher
}

func (n *net) open() open {
	w := &watcher{out: make(chan []byte, 4096), stop: make(chan struct{})}
	n.srv.mu.Lock()
	n.srv.watchers[w] = true
	n.srv.mu.Unlock()
	return open{n, w}
}

// got gives what each row of a session said that came since the last time.
func (p open) got(id string) (list []*wire.Need) {
	p.t.Helper()
	for len(p.w.out) > 0 {
		kind, data, _ := strings.Cut(strings.TrimPrefix(string(<-p.w.out), "event: "), "\ndata: ")
		var rows []wire.Session
		if kind == "session" {
			rows = make([]wire.Session, 1)
			if err := json.Unmarshal([]byte(data), &rows[0]); err != nil {
				p.t.Fatal(err)
			}
		} else if kind == "state" {
			var st wire.State
			if err := json.Unmarshal([]byte(data), &st); err != nil {
				p.t.Fatal(err)
			}
			rows = st.Sessions
		}
		for _, x := range rows {
			if x.ID == id {
				list = append(list, x.Need)
			}
		}
	}
	return list
}

// says holds the page to what a session needs now: its last row says it, the
// whole list says the same, and no row before it said something else than nothing.
func (p open) says(id, kind string, seq int64) {
	p.t.Helper()
	list := p.got(id)
	if len(list) == 0 {
		p.t.Fatal("no row came")
	}
	for i, x := range append(list, p.now(id)) {
		if end := i >= len(list)-1; kind == "" && x != nil || end && kind != "" && x == nil || x != nil && (x.Kind != kind || x.Seq != seq) {
			p.t.Errorf("row %d of %d says %+v, not %q since %d", i+1, len(list), x, kind, seq)
		}
	}
}

func (n *net) now(id string) *wire.Need {
	n.t.Helper()
	for _, x := range n.srv.state().Sessions {
		if x.ID == id {
			return x.Need
		}
	}
	n.t.Fatal("no such session")
	return nil
}

// takes lets the agent of a session begin with what it has to do.
func (n *net) takes(id string) {
	n.t.Helper()
	for _, p := range n.srv.store.Pending(id) {
		n.happen(id, wire.Event{Kind: wire.Got, OK: true, ID: p.Kind + ":" + p.ID})
	}
}

func alone(t *testing.T) (p open, id string) {
	n, pc := supervisorNet(t)
	id = n.begin(pc, "/w", "c", "big", "")
	n.takes(id)
	p = n.open()
	return p, id
}

func TestAQuestionNeedsAPerson(t *testing.T) {
	p, id := alone(t)
	p.happen(id, wire.Event{Kind: wire.Text, Text: "I look"})
	p.says(id, "", 0)
	p.happen(id, wire.Event{Kind: wire.Ask, ID: "one", Tool: "Bash"})
	first := p.session(id).Last
	p.says(id, wire.NeedAsk, first)
	p.happen(id, wire.Event{Kind: wire.Text, Text: "a word in between"})
	p.says(id, wire.NeedAsk, first) // the same thing, so the same number

	p.happen(id, wire.Event{Kind: wire.Ask, ID: "two", Tool: "Bash"})
	second := p.session(id).Last
	p.says(id, wire.NeedAsk, second)
	if got := p.do("phone", "", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "two", "ok": true}); got != 204 {
		t.Fatal(got)
	}
	p.says(id, wire.NeedAsk, first) // lower than what the page knows
	if got := p.do("phone", "", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "one", "ok": true}); got != 204 {
		t.Fatal(got)
	}
	p.says(id, "", 0)
}

func TestAnErrorNeedsAPerson(t *testing.T) {
	p, id := alone(t)
	p.happen(id, wire.Event{Kind: wire.Text, Text: "half"}, wire.Event{Kind: wire.Done, Text: "the model is gone"})
	end := p.session(id).Last
	p.says(id, wire.NeedStuck, end)
	p.happen(id, wire.Event{Kind: wire.Stopped, Text: "and its program too"})
	p.says(id, wire.NeedStuck, end) // it stood still already
	p.write(id, "again")
	p.says(id, "", 0)
	p.takes(id)
	p.got(id)
	p.happen(id, wire.Event{Kind: wire.Stopped, Text: "gone again"})
	p.says(id, wire.NeedStuck, p.session(id).Last)
}

func (n *net) write(id, text string) {
	n.t.Helper()
	if got := n.do("phone", "", "POST", "/api/sessions/"+id+"/messages", map[string]string{"text": text}); got != 204 {
		n.t.Fatal(got)
	}
}

func TestAStopNeedsNobody(t *testing.T) {
	for _, end := range []wire.Event{{Kind: wire.Stopped, Text: "stopped"}, {Kind: wire.Done}} {
		p, id := alone(t)
		if got := p.do("phone", "", "POST", "/api/sessions/"+id+"/stop", nil); got != 204 {
			t.Fatal(got)
		}
		p.happen(id, end)
		p.says(id, "", 0)
	}
}

func TestAReadySession(t *testing.T) {
	p, id := alone(t)
	p.happen(id, wire.Event{Kind: wire.Text, Text: "done"}, wire.Event{Kind: wire.Done})
	p.says(id, wire.NeedReady, p.session(id).Last)
}

func (n *net) putAway(id string, away bool) {
	n.t.Helper()
	if got := n.do("phone", "", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": away}); got != 204 {
		n.t.Fatal(got)
	}
}

func TestPutAwayNeedsNobody(t *testing.T) {
	p, id := alone(t)
	p.happen(id, wire.Event{Kind: wire.Stopped, Text: "an error"})
	end := p.session(id).Last
	p.got(id)
	p.putAway(id, true)
	p.says(id, "", 0)
	p.putAway(id, false)
	p.says(id, wire.NeedStuck, end) // no higher than before
}

func TestATurnThatWasCutOff(t *testing.T) {
	for name, open := range map[string]bool{"it goes on by itself": false, "it waits for Go on": true} {
		t.Run(name, func(t *testing.T) {
			p, id := alone(t)
			if open {
				p.happen(id, wire.Event{Kind: wire.Tool, ID: "x", Tool: "Bash"})
			}
			evs, err := p.srv.store.CutOff(id, "the app restarted")
			if err != nil {
				t.Fatal(err)
			}
			p.got(id)
			p.srv.pushEvents(id, evs)
			if !open {
				p.says(id, "", 0)
				return
			}
			if !p.session(id).Cut {
				t.Fatal("it does not wait")
			}
			p.says(id, wire.NeedStuck, p.session(id).Last)
		})
	}
}

func TestParkedNeedsNobody(t *testing.T) {
	p, id := alone(t)
	p.sets(update{ID: "u", Computer: p.session(id).Computer, Phase: wire.UpdateHolding})
	p.happen(id, wire.Event{Kind: wire.Text, Text: "half"}, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Text: "an update"})
	if !p.session(id).Parked {
		t.Fatal("it is not parked")
	}
	p.srv.setDesk(p.session(id).Computer, id, wire.Desktop{State: wire.DeskStuck}) // whatever is left on its screen
	p.says(id, "", 0)
	p.srv.setDesk(p.session(id).Computer, id, wire.Desktop{})
	p.got(id)
	p.srv.finishUpdate("u", wire.UpdateOff, "")
	p.says(id, "", 0)
}

func TestAComputerThatIsOffNeedsNobody(t *testing.T) {
	p, id := alone(t)
	p.happen(id, wire.Event{Kind: wire.Ask, ID: "one", Tool: "Bash"})
	asked := p.session(id).Last
	p.says(id, wire.NeedAsk, asked)
	pc := p.session(id).Computer
	l := p.srv.linkOf(pc)
	p.srv.mu.Lock()
	delete(p.srv.computers, pc)
	p.srv.mu.Unlock()
	p.srv.pushState()
	p.says(id, "", 0)
	p.srv.mu.Lock()
	p.srv.computers[pc] = l
	p.srv.mu.Unlock()
	p.srv.pushState()
	p.says(id, wire.NeedAsk, asked)
}

func TestADesktopThatWaits(t *testing.T) {
	p, id := alone(t)
	desk := func(state, now string) {
		t.Helper()
		if got := p.do("pc", "key", "POST", "/api/app/sessions/"+id+"/desk", wire.Desktop{State: state, Now: now}); got != 200 {
			t.Fatal(got)
		}
	}
	desk(wire.DeskLive, "clicks")
	if p.now(id) != nil {
		t.Error("a desktop at work needs a person")
	}
	p.got(id)
	at := p.session(id).Last
	desk(wire.DeskStuck, "")
	p.says(id, wire.NeedAsk, at)
	p.happen(id, wire.Event{Kind: wire.Text, Text: "I look at it"})
	desk(wire.DeskStuck, "still")
	p.says(id, wire.NeedAsk, at)
	desk(wire.DeskLive, "clicks")
	if p.now(id) != nil {
		t.Error("it still needs a person")
	}
	p.got(id)
	desk(wire.DeskReview, "")
	p.says(id, wire.NeedAsk, p.session(id).Last)
	desk("", "")
	p.says(id, "", 0)
}

// A pause asks only if the app says that nobody seems to be there. The app numbers each
// wait, so that a second one in the same step of the session is new, and the same one is
// not, also when the connection broke.
func TestAPausedDesktopAsksIfNobodyIsThere(t *testing.T) {
	n, pc := supervisorNet(t)
	id := n.begin(pc, "/w", "c", "big", "")
	n.takes(id)
	hello := n.srv.linkOf(pc).hello
	hello.Live = []string{id}
	desk := func(state string, asks bool, wait int64) {
		t.Helper()
		if got := n.do("pc", "key", "POST", "/api/app/sessions/"+id+"/desk", wire.Desktop{State: state, Asks: asks, Wait: wait}); got != 200 {
			t.Fatal(got)
		}
	}
	word := func() { n.happen(id, wire.Event{Kind: wire.Text, Text: "a word in between"}) }
	again := func() {
		t.Helper()
		old := n.srv.linkOf(pc)
		_, cut := n.connect("pc", "key", hello)
		t.Cleanup(cut)
		n.until("it is linked again", func() bool { return n.srv.linkOf(pc) != old && len(n.srv.Desktops()) == 0 })
	}
	asks := func(at, wait int64) {
		t.Helper()
		if x := n.now(id); x == nil || x.Kind != wire.NeedAsk || x.Seq != at || x.Wait != wait {
			t.Errorf("%+v, not at %d, wait %d", x, at, wait)
		}
	}
	quiet := func() {
		t.Helper()
		if x := n.now(id); x != nil {
			t.Errorf("it needs a person: %+v", x)
		}
	}
	desk(wire.DeskPaused, false, 1)
	quiet()
	word()
	at := n.session(id).Last
	desk(wire.DeskPaused, true, 1)
	asks(at, 1)
	word()
	desk(wire.DeskPaused, true, 1)
	asks(at, 1)
	again()
	desk(wire.DeskPaused, true, 1)
	asks(at, 1)
	desk(wire.DeskPaused, false, 1) // Go on
	quiet()
	// All in one step of the session.
	at = n.session(id).Last
	for wait, state := range []string{wire.DeskReview, wire.DeskPaused, wire.DeskReview, wire.DeskStuck, wire.DeskPaused} {
		desk(state, state == wire.DeskPaused, int64(wait+2))
		asks(at, int64(wait+2))
	}
	desk(wire.DeskReview, false, 7)
	again() // and what came of it meanwhile
	desk(wire.DeskPaused, true, 8)
	asks(at, 8)
	desk(wire.DeskPaused, true, 9) // the server never heard that it went on
	asks(at, 9)
	word() // of a subagent
	n.happen(id, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash"})
	asks(n.session(id).Last, 0)
	n.happen(id, wire.Event{Kind: wire.Answer, ID: "q", OK: true})
	asks(at, 9)
	desk(wire.DeskPaused, false, 9) // a person is there after all
	quiet()
	// An older app gives no number.
	desk(wire.DeskLive, false, 0)
	at = n.session(id).Last
	desk(wire.DeskReview, false, 0)
	word()
	desk(wire.DeskReview, false, 0)
	asks(at, 0)
	again()
	desk(wire.DeskReview, false, 0)
	asks(at, 0)
	desk("", false, 0)
	quiet()
}

// The supervisor hears how work ended, so nobody else has to. Only a person
// can answer a question.
func TestWorkThatIsSupervised(t *testing.T) {
	for _, role := range []string{wire.Coordinator, wire.Manager} {
		t.Run(role, func(t *testing.T) {
			n, _, boss, kid := supervisedNet(t, role)
			p := n.open()
			n.takes(kid)
			n.happen(kid, wire.Event{Kind: wire.Ask, ID: "one", Tool: "Bash"})
			p.says(kid, wire.NeedAsk, n.session(kid).Last)
			if n.now(boss) != nil {
				t.Error("one that only waits for its work is ready")
			}
			n.happen(kid, wire.Event{Kind: wire.Stopped, Text: "an error"})
			end := n.session(kid).Last
			for _, x := range p.got(kid) {
				if x != nil {
					t.Errorf("a page got %+v", x)
				}
			}
			if n.reports(boss) != 1 || n.now(kid) != nil {
				t.Fatalf("%d reports, %+v", n.reports(boss), n.now(kid))
			}
			n.putAway(kid, true) // and what is later does not change what was heard
			n.putAway(kid, false)
			p.says(kid, "", 0)
			// If the supervisor stops too, that one needs a person.
			n.end(boss, "an error")
			p.says(boss, wire.NeedStuck, n.session(boss).Last)
			if n.now(kid) != nil || end == 0 {
				t.Error("and so does its work")
			}
		})
	}
}

func TestWorkOfAnOwnModel(t *testing.T) {
	n, pc := supervisorNet(t)
	p := n.open()
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	kid, evs, err := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/w", Account: "o", Model: "qwen", Own: true, Parent: boss, Asker: boss, Place: wire.Sandbox}, "work", "Workmate")
	if err != nil {
		t.Fatal(err)
	}
	n.srv.pushEvents(kid, evs)
	if x := n.session(kid); !x.Own || x.Asker != boss {
		t.Fatalf("%+v", x)
	}
	n.end(kid, "the server of the model is off") // it hears that, but not what was said
	p.says(kid, "", 0)
	mine := n.begin(pc, "/w", "o", "qwen", "")
	p.got(mine)
	n.end(mine, "the server of the model is off")
	p.says(mine, wire.NeedStuck, n.session(mine).Last)
}

func TestWorkOfOneThatCannotHear(t *testing.T) {
	for name, deafen := range map[string]func(n *net, pc, boss string){
		"put away": func(n *net, pc, boss string) { n.putAway(boss, true) },
		"used up":  func(n *net, pc, boss string) { n.used(pc, "c", "d") },
		"too many reports": func(n *net, pc, boss string) {
			for range maxAlone {
				n.srv.store.Append(boss, wire.Event{Kind: wire.User, Text: "x", From: "someone", Account: "c", Model: "big"}, wire.Event{Kind: wire.Done})
			}
		},
		"deleted": func(n *net, pc, boss string) {
			if got := n.do("phone", "", "DELETE", "/api/sessions/"+boss, nil); got != 204 {
				n.t.Fatal(got)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			n, pc, boss, kid := supervisedNet(t, wire.Coordinator)
			n.takes(kid)
			deafen(n, pc, boss)
			p := n.open()
			n.happen(kid, wire.Event{Kind: wire.Stopped, Text: "an error"})
			p.says(kid, wire.NeedStuck, n.session(kid).Last)
		})
	}
}

// What an account had no room for is told later. Then it needs nobody any more.
func TestWorkThatIsToldLater(t *testing.T) {
	n, pc, boss, kid := supervisedNet(t, wire.Manager)
	n.used(pc, "c", "d")
	n.end(kid, "an error")
	if x := n.now(kid); x == nil || x.Kind != wire.NeedStuck {
		t.Fatalf("%+v", x)
	}
	p := n.open()
	n.srv.mu.Lock()
	n.srv.spent = nil
	n.srv.mu.Unlock()
	n.news(pc)
	if n.reports(boss) != 1 {
		t.Fatal("it was not told")
	}
	if list := p.got(kid); len(list) == 0 || list[len(list)-1] != nil || n.now(kid) != nil {
		t.Errorf("the page still says that it needs a person: %+v", list)
	}
}

func TestAStopByTheSupervisor(t *testing.T) {
	n, _, boss, kid := supervisedNet(t, wire.Coordinator)
	n.takes(kid)
	n.write(boss, "stop it")
	if _, why := n.ask(wire.SupervisorAsk{Session: boss, Do: "stop", To: kid}); why != "" {
		t.Fatal(why)
	}
	n.putAway(boss, false)
	p := n.open()
	n.happen(kid, wire.Event{Kind: wire.Stopped, Text: "stopped"})
	p.says(kid, "", 0)
}

// Nobody hears of the work of a manager that is put away, but its coordinator
// hears that, and why.
func TestAManagerThatCannotHear(t *testing.T) {
	m := newManaged(t)
	kid := m.kid()
	m.finish(m.man, "I wait")
	m.takes(kid)
	m.putAway(m.man, true)
	p := m.open()
	m.happen(kid, wire.Event{Kind: wire.Stopped, Text: "an error"})
	m.heard(1, "it was put away")
	p.says(kid, "", 0)
}

// What a person said to a manager in between is no work of its coordinator.
func TestAPersonInAManagerThatIsSupervised(t *testing.T) {
	m := newManaged(t)
	m.finish(m.man, "done")
	m.heard(1)
	m.write(m.man, "and for me?")
	p := m.open()
	m.end(m.man, "an error")
	p.says(m.man, wire.NeedStuck, m.session(m.man).Last)
}

// The same wait of a desktop does not begin anew with the next connection.
func TestADesktopThatWaitsOverABrokenConnection(t *testing.T) {
	n, pc := supervisorNet(t)
	id := n.begin(pc, "/w", "c", "big", "")
	n.takes(id)
	hello := n.srv.linkOf(pc).hello
	hello.Live = []string{id}
	desk := func(state string) {
		t.Helper()
		if got := n.do("pc", "key", "POST", "/api/app/sessions/"+id+"/desk", wire.Desktop{State: state}); got != 200 {
			t.Fatal(got)
		}
	}
	again := func() {
		t.Helper()
		old := n.srv.linkOf(pc)
		_, cut := n.connect("pc", "key", hello)
		t.Cleanup(cut)
		n.until("it is linked again", func() bool { return n.srv.linkOf(pc) != old && len(n.srv.Desktops()) == 0 })
	}
	desk(wire.DeskReview)
	at := n.session(id).Last
	n.happen(id, wire.Event{Kind: wire.Text, Text: "a word in between"})
	again()
	if n.now(id) != nil {
		t.Error("it waits before the app says so")
	}
	desk(wire.DeskReview)
	if x := n.now(id); x == nil || x.Kind != wire.NeedAsk || x.Seq != at {
		t.Errorf("%+v, not at %d", x, at)
	}
	// Another one is news: after it went on, and in a later turn.
	again()
	desk(wire.DeskLive)
	desk(wire.DeskReview)
	if x := n.now(id); x == nil || x.Seq != n.session(id).Last || x.Seq == at {
		t.Errorf("%+v", x)
	}
	again()
	n.finish(id, "done")
	n.write(id, "again")
	n.takes(id)
	desk(wire.DeskReview)
	if x := n.now(id); x == nil || x.Seq != n.session(id).Last {
		t.Errorf("%+v, not at %d", x, n.session(id).Last)
	}
}

// The coordinator heard of earlier work of a manager. That is not the end of what a
// person let that manager begin after it.
func TestWorkOfAPersonInAManagerThatIsPutAway(t *testing.T) {
	m := newManaged(t)
	m.finish(m.man, "done")
	m.heard(1)
	m.write(m.man, "and one for me")
	kid := m.kid()
	m.finish(m.man, "I wait")
	m.takes(kid)
	m.putAway(m.man, true)
	p := m.open()
	m.happen(kid, wire.Event{Kind: wire.Stopped, Text: "an error"})
	m.heard(0)
	p.says(kid, wire.NeedStuck, m.session(kid).Last)
}

// The coordinator heard of it with the manager. That stays so when the computer
// connects again, and all reports are looked at once more.
func TestWhatTheCoordinatorHeardStaysHeard(t *testing.T) {
	m := newManaged(t)
	kid := m.kid()
	m.finish(m.man, "I wait")
	m.takes(kid)
	m.putAway(m.man, true)
	m.happen(kid, wire.Event{Kind: wire.Stopped, Text: "an error"})
	m.heard(1, "it was put away")
	for range 2 {
		m.off(func() {})
		m.heard(0)
		if x := m.now(kid); x != nil {
			t.Errorf("%+v", x)
		}
	}
}

// That also holds after a new start of the server, for exactly that end: an update
// would otherwise sound for it once more.
func TestWhatTheCoordinatorHeardStaysHeardAfterARestart(t *testing.T) {
	m := newManaged(t)
	kid := m.kid()
	m.finish(m.man, "I wait")
	m.takes(kid)
	m.putAway(m.man, true)
	m.happen(kid, wire.Event{Kind: wire.Stopped, Text: "an error"})
	m.heard(1, "it was put away")
	for range 2 {
		m.again()
		m.heard(0)
		if x := m.now(kid); x != nil {
			t.Errorf("%+v", x)
		}
	}
	// Nobody hears of what a person asks after that, so only the person knows it.
	m.write(kid, "try once more")
	m.end(kid, "another error")
	m.again()
	if x := m.now(kid); x == nil || x.Kind != wire.NeedStuck {
		t.Errorf("another end: %+v", x)
	}
}

// A supervisor is not ready while it still has to hear how work ended.
func TestAnEndThatWaitsIsWorkThatIsOut(t *testing.T) {
	n, pc, boss, kid := supervisedNet(t, wire.Coordinator)
	n.takes(kid)
	n.used(pc, "c", "d")
	p := n.open()
	n.end(kid, "an error")
	if n.reports(boss) != 0 {
		t.Fatal("it was told")
	}
	p.says(boss, "", 0)
	n.srv.mu.Lock()
	n.srv.spent = nil
	n.srv.mu.Unlock()
	n.news(pc)
	if n.reports(boss) != 1 {
		t.Fatal("it was not told")
	}
	n.end(boss, "")
	p.got(boss)
	if x := n.now(boss); x == nil || x.Kind != wire.NeedReady {
		t.Errorf("%+v", x)
	}
}

func TestAnEndThatNeverComesIsNoWorkThatIsOut(t *testing.T) {
	n, _, boss, kid := supervisedNet(t, wire.Coordinator)
	n.takes(kid)
	for range maxAlone {
		n.srv.store.Append(boss, wire.Event{Kind: wire.User, Text: "x", From: "someone", About: 1, Account: "c", Model: "big"})
		n.end(boss, "")
	}
	p := n.open()
	n.end(kid, "an error")
	if n.reports(boss) != 0 {
		t.Fatal("it was told")
	}
	if x := p.now(boss); x == nil || x.Kind != wire.NeedReady {
		t.Errorf("%+v of %+v", x, n.session(boss))
	}
}

// pings says as the app which sessions are silent, and since when.
func (n *net) pings(silent map[string]int64) {
	n.t.Helper()
	if got := n.do("pc", "key", "POST", "/api/app/ping", wire.Ping{Silent: silent}); got != 204 {
		n.t.Fatal(got)
	}
}

// stuck holds the page to a silence, with one row for it.
func (p open) stuck(id string, seq, since int64) {
	p.t.Helper()
	for i, x := range append(p.got(id), p.now(id)) {
		if x == nil || *x != (wire.Need{Kind: wire.NeedStuck, Seq: seq, Since: since}) {
			p.t.Fatalf("row %d: %+v", i, x)
		}
	}
}

func TestAnAgentWithoutASignOfLife(t *testing.T) {
	p, id := alone(t)
	p.happen(id, wire.Event{Kind: wire.Text, Text: "half"})
	p.got(id)
	p.pings(map[string]int64{})
	if rows := p.got(id); len(rows) != 0 {
		t.Errorf("rows without news: %+v", rows)
	}
	at := p.session(id).Last
	p.pings(map[string]int64{id: 5000})
	p.stuck(id, at, 5000)
	p.pings(map[string]int64{id: 5000})
	if rows := p.got(id); len(rows) != 0 {
		t.Errorf("rows without news: %+v", rows)
	}
	p.write(id, "are you there?") // no sign of the agent, and the same silence
	p.happen(id, wire.Event{Kind: wire.Measured, Context: &wire.Context{Used: 5, Size: 10}})
	p.stuck(id, at, 5000)
	if got := p.do("pc", "key", "POST", "/api/app/ping", nil); got != 204 { // an older app, or a look at the connection
		t.Fatal(got)
	}
	p.stuck(id, at, 5000)

	p.happen(id, wire.Event{Kind: wire.Text, Text: "yes"})
	p.says(id, "", 0)
	p.pings(map[string]int64{id: 5000}) // it was under way
	if p.now(id) != nil {
		t.Error("the same silence began again")
	}
	p.pings(map[string]int64{})
	p.pings(map[string]int64{id: 9000})
	if x := p.now(id); x == nil || x.Seq != p.session(id).Last || x.Since != 9000 {
		t.Errorf("%+v", x)
	}
	p.got(id)
	p.pings(map[string]int64{}) // it only thinks, so no step comes
	p.says(id, "", 0)
	if x := p.session(id); x.State != wire.Running {
		t.Errorf("it is %s", x.State) // nothing is stopped for it
	}
}

func TestASilenceThatNeedsNobody(t *testing.T) {
	p, id := alone(t)
	silent := map[string]int64{id: 5000}
	p.happen(id, wire.Event{Kind: wire.Ask, ID: "one", Tool: "Bash"})
	asked := p.session(id).Last
	p.pings(silent)
	p.says(id, wire.NeedAsk, asked)
	if got := p.do("phone", "", "POST", "/api/sessions/"+id+"/stop", nil); got != 204 {
		t.Fatal(got)
	}
	p.happen(id, wire.Event{Kind: wire.Answer, ID: "one", By: "cancelled"})
	p.pings(map[string]int64{})
	p.pings(silent)
	if x := p.now(id); x != nil {
		t.Errorf("one that a person stops: %+v", x)
	}
	p.happen(id, wire.Event{Kind: wire.Done})
	p.pings(map[string]int64{})
	p.pings(silent)
	if x := p.now(id); x != nil {
		t.Errorf("one without a turn: %+v", x)
	}
	for state, x := range map[string]wire.Session{
		"parked":           {State: wire.Running, Parked: true},
		"asking over that": {State: wire.Asking, Parked: true, Asks: 3},
		"put away":         {State: wire.Running, Archived: true},
	} {
		if got := need(x, 0, hush{since: 5000, seq: 9}, false, false); got != nil && got.Kind != wire.NeedAsk {
			t.Errorf("%s: %+v", state, got)
		}
	}
	// Of one that is led nobody else hears it.
	if got := need(wire.Session{State: wire.Running, Asker: "boss"}, 0, hush{since: 5000, seq: 9}, false, false); got == nil || got.Kind != wire.NeedStuck {
		t.Errorf("%+v", got)
	}
}

// A computer can only speak of its own sessions, and once it is off nobody knows.
func TestASilenceAndItsComputer(t *testing.T) {
	n, pc := supervisorNet(t)
	id := n.begin(pc, "/w", "c", "big", "")
	n.takes(id)
	n.srv.silent("other", map[string]int64{id: 5000})
	if x := n.now(id); x != nil {
		t.Errorf("of another computer: %+v", x)
	}
	n.pings(map[string]int64{id: 5000, "nobody": 5000})
	at := n.session(id).Last
	n.srv.silent("other", map[string]int64{id: 7000})
	n.srv.silent("other", map[string]int64{})
	if x := n.now(id); x == nil || x.Since != 5000 {
		t.Errorf("another computer changed it: %+v", x)
	}
	hello := n.srv.linkOf(pc).hello
	hello.Live = []string{id}
	n.srv.mu.Lock()
	delete(n.srv.computers, pc)
	n.srv.mu.Unlock()
	if x := n.now(id); x != nil {
		t.Errorf("while it is off: %+v", x)
	}
	_, cut := n.connect("pc", "key", hello)
	defer cut()
	n.until("it is linked", func() bool { return n.srv.linkOf(pc) != nil })
	n.write(id, "and this")
	if x := n.now(id); x != nil {
		t.Errorf("before it says so again: %+v", x)
	}
	n.pings(map[string]int64{id: 5000})
	if x := n.now(id); x == nil || x.Seq != at || x.Since != 5000 {
		t.Errorf("%+v, not at %d", x, at)
	}
}
