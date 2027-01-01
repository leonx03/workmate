//go:build !windows

package app

import (
	"cmp"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/wire"
)

func answerAll() map[string]any { return map[string]any{"ok": true, "keep": wire.ThisComputer} }

// newWide is a session whose commands go on by themselves, so that a person can let it use
// the computer.
func newWide(t *testing.T) *deskRuns {
	c := newDesk(t)
	c.goOn()
	eventually(t, "it is linked again", func() bool { return c.a.LinkState() == Linked })
	return &deskRuns{deskCase: c}
}

// may reports whether the session may use the computer, and that the page says the same.
func (r *deskRuns) may(when string, want bool) {
	r.t.Helper()
	if want { // what a phone says takes a moment
		eventually(r.t, when+": it may", func() bool { return r.a.desks.hasAll(r.id) })
	}
	if got := r.a.desks.hasAll(r.id); got != want {
		r.t.Fatalf("%s: it may use the computer: %v, want %v", when, got, want)
	}
	eventually(r.t, when+": the page knows", func() bool { return r.state(r.id).Wide == want })
}

func (r *deskRuns) window(path string, body map[string]any) int {
	return atHandler(r.win, "POST", "/api/sessions/"+r.id+path, body)
}

func (r *deskRuns) front(i int) { r.m.set(func() { r.m.front = i }) }

func (r *deskRuns) later(d time.Duration) { r.m.set(func() { r.m.later = d }) }

// TestWideAsksOnce: one question, and then each program in each next turn, for as long as it
// takes.
func TestWideAsksOnce(t *testing.T) {
	r := newWide(t)
	r.asks("at first", "notes", answerAll())
	r.may("after the yes", true)
	eventually(t, "the page has no time", func() bool {
		d := r.state(r.id)
		return d.State == wire.DeskLive && d.Until == 0 && d.Program == "Notes"
	})
	if got := r.act(click(5, 5)); !got.ok || !strings.Contains(got.text, "Did 1") || strings.Contains(got.text, "minutes") {
		t.Errorf("in the first program: %+v", got)
	}
	r.goesOn("another program in the same turn", "mail")
	if got := r.act(click(150, 5)); !got.ok || !strings.Contains(got.text, "Did 1") || !strings.Contains(got.text, "Mail") {
		t.Errorf("there: %+v", got)
	}
	eventually(t, "the page has the other program", func() bool { return r.state(r.id).Program == "Mail" })
	r.later(40 * time.Minute)
	if got := r.act(click(180, 5)); !got.ok || !strings.Contains(got.text, "Did 1") {
		t.Errorf("after 40 minutes: %+v", got)
	}
	if r.m.most != 1 {
		t.Errorf("%d drivers at once", r.m.most)
	}
	for turn, program := range []string{"notes", "mail"} {
		r.ends()
		eventually(t, "the page says that it still may", func() bool { d := r.state(r.id); return d.State == wire.DeskRest && d.Wide })
		if got := r.act(click(5, 5)); got.ok {
			t.Errorf("a step without start: %+v", got)
		}
		r.goesOn("in a later turn", program)
		if got := r.act(click(5+turn*100, 5)); !got.ok || !strings.Contains(got.text, "Did 1") {
			t.Errorf("a step in turn %d: %+v", turn+2, got)
		}
	}
	r.front(0) // a click there brought up another program
	if got := get(t, r.use(r.id, map[string]any{"do": "look"})); !got.ok || !strings.Contains(got.text, "This is Notes") {
		t.Errorf("another program in front: %+v", got)
	}
	if n := r.count(wire.Ask); n != 1 {
		t.Errorf("%d questions", n)
	}
	if n := r.m.done(); len(n) != 5 {
		t.Errorf("%d steps: %+v", len(n), n)
	}
}

// TestWideBeforeAQuestion: a person can say it in the menu of the session too, and also of one
// that already uses a program.
func TestWideBeforeAQuestion(t *testing.T) {
	r := newWide(t)
	r.press(r.id, wire.DeskAll)
	eventually(t, "it may", func() bool { return r.state(r.id).State == wire.DeskRest })
	r.goesOn("without a question", "notes")
	r.ends()
	r.press(r.id, wire.DeskStop)
	eventually(t, "it is taken back", func() bool { return r.state(r.id).State == "" })
	r.may("taken back", false)

	r.asks("again", "notes", answerRun())
	eventually(t, "the yes for one program has a time", func() bool { d := r.state(r.id); return d.Until > 0 && !d.Wide })
	if code := r.window("/desk", map[string]any{"do": wire.DeskAll}); code != 403 {
		t.Errorf("in the window of a computer in use: %d", code)
	}
	r.may("from that window", false)
	r.press(r.id, wire.DeskAll)
	eventually(t, "it has no time any more", func() bool { d := r.state(r.id); return d.Wide && d.Until == 0 && d.State == wire.DeskLive })
	r.later(31 * time.Minute)
	if got := r.act(click(5, 5)); !got.ok || !strings.Contains(got.text, "Did 1") {
		t.Errorf("after the time of before: %+v", got)
	}
	r.goesOn("another program", "mail")
	if code := r.window("/desk", map[string]any{"do": wire.DeskStop}); code != 204 {
		t.Errorf("Stop in the window: %d", code)
	}
	r.over()
	r.may("after Stop in the window", false)
	if code := r.window("/desk", map[string]any{"do": wire.DeskAll}); code != 204 {
		t.Errorf("in the window: %d", code)
	}
	r.may("from the window", true)
}

// TestWideEnds: what else ends it than a person who stops it. After that the session asks again.
func TestWideEnds(t *testing.T) {
	r := newWide(t)
	c := r.deskCase
	other := c.session(c.phone, c.a, c.dir, "c")
	asksFirst := func(to string) {
		t.Helper()
		if err := c.a.Change("me", true, true, wire.Change{Folder: c.dir, Account: "c", What: wire.Run, To: to}); err != nil {
			t.Fatal(err)
		}
		if c.a.free(c.a.works.get(c.id)) != (to == wire.Yes) {
			t.Fatalf("with %s for commands", to)
		}
	}
	for _, x := range []struct {
		name string
		rest bool // nothing happens on the desktop at that moment
		do   func()
	}{
		{"Stop of a turn at rest", true, func() { c.a.interruptIf(c.id, false, "nothing") }},
		{"a late Stop while it is at work", false, func() { c.a.interruptIf(c.id, false, "nothing") }},
		{"the switch", true, func() { c.a.SetDesk(false); c.a.SetDesk(true) }},
		{"the switch while it is at work", false, func() { c.a.SetDesk(false); c.a.SetDesk(true) }},
		{"never", true, func() { c.right("c", wire.No); c.right("c", wire.Asks) }},
		{"commands that ask", true, func() { asksFirst(wire.Asks); asksFirst(wire.Yes) }},
		{"commands that ask while it is at work", false, func() { asksFirst(wire.Asks); asksFirst(wire.Yes) }},
		{"another session that takes over", false, func() {
			out := c.use(other, map[string]any{"do": "start", "program": "mail", "task": "x"})
			eventually(t, "the other one waits", func() bool { return c.state(other).State == wire.DeskTaken })
			c.press(other, wire.DeskTake)
			q := c.ask(c.phone, other, 1)
			c.answer(c.phone, other, q.ID, false)
			get(t, out)
		}},
	} {
		r.asks("before "+x.name, "notes", answerAll())
		if r.may("before "+x.name, true); x.rest {
			r.ends()
			eventually(t, "it rests", func() bool { return c.state(c.id).State == wire.DeskRest })
		}
		x.do()
		r.over()
		eventually(t, "it is linked", func() bool { return c.a.LinkState() == Linked })
		eventually(t, x.name+" takes it away", func() bool { return !c.a.desks.hasAll(c.id) })
		r.may("after "+x.name, false)
		if got := r.act(click(5, 5)); got.ok {
			t.Errorf("a step after %s: %+v", x.name, got)
		}
	}

	r.asks("before a rule that changes at once", "notes", answerAll())
	c.a.mu.Lock()
	c.a.cfg.Mode = wire.ModeAsk // so that nothing looks at it but the step itself
	c.a.cfg.Folders = append([]wire.Folder{}, c.a.cfg.Folders...)
	for i := range c.a.cfg.Folders {
		who := map[string]wire.Rule{}
		for id, x := range c.a.cfg.Folders[i].Who {
			x.Run = wire.Asks
			who[id] = x
		}
		c.a.cfg.Folders[i].Who = who
	}
	c.a.mu.Unlock()
	if c.a.free(c.a.works.get(c.id)) {
		t.Fatal("its commands still go on by themselves")
	}
	before := len(c.m.done())
	if got := r.act(click(5, 5)); got.ok || len(c.m.done()) != before {
		t.Errorf("a step without the right: %+v", got)
	}
	r.may("without the right", false)
	r.over()
	c.goOn()
	r.may("with the right back", false)

	c.a.opt.Agent.Stop(c.id)
	eventually(t, "its turn ended", func() bool { return !c.a.atWork(c.id) })
	c.press(c.id, wire.DeskAll)
	r.may("before it is put away", true)
	eventually(t, "it is put away", func() bool {
		code, _ := c.do(c.phone, "POST", "/api/sessions/"+c.id+"/archive", map[string]any{"ok": true}, nil)
		return code == 204
	})
	eventually(t, "that takes it away", func() bool { return !c.a.desks.hasAll(c.id) })

	c.do(c.phone, "POST", "/api/sessions/"+c.id+"/archive", map[string]any{"ok": false}, nil)
	c.press(c.id, wire.DeskAll)
	r.may("again", true)
	if code, text := c.do(c.phone, "DELETE", "/api/sessions/"+c.id, nil, nil); code != 204 {
		t.Fatal(code, text)
	}
	eventually(t, "deleting takes it away", func() bool { return !c.a.desks.hasAll(c.id) })
}

// TestWideEndsWithTheUse: a Stop for a use, or for the wait before it, takes the yes too,
// whichever of the two was there first, and also if it comes once that use is over.
func TestWideEndsWithTheUse(t *testing.T) {
	r := newWide(t)
	c := r.deskCase
	other := c.session(c.phone, c.a, c.dir, "c")
	during := func(meanwhile func()) { // a question for one program is open then
		r.asked++
		out := r.start("notes")
		q := c.ask(c.phone, c.id, r.asked)
		c.press(c.id, wire.DeskAll)
		r.may("during the question", true)
		meanwhile()
		c.answer(c.phone, c.id, q.ID, true)
		if c.a.desks.of(other) == nil { // else it waits for that one
			get(t, out)
		}
	}
	for _, x := range []struct {
		name string
		at   string // what the page shows then
		use  func()
	}{
		{"the yes comes before the use", wire.DeskLive, func() { // as while a model is tried out first
			c.m.mu.Lock()
			number := func() int64 { c.a.desks.mu.Lock(); defer c.a.desks.mu.Unlock(); return c.a.desks.wait }
			was := number()
			out := r.start("notes")
			for end := time.Now().Add(inTime); number() == was && time.Now().Before(end); {
				time.Sleep(time.Millisecond)
			}
			err := c.a.letAll(c.id)
			c.m.mu.Unlock()
			if got := get(t, out); err != nil || !got.ok {
				t.Fatalf("%v, %+v", err, got)
			}
		}},
		{"the yes comes during the question", wire.DeskLive, func() { during(func() {}) }},
		{"the yes comes during the use", wire.DeskLive, func() {
			r.asks("for one program", "notes", answerRun())
			c.press(c.id, wire.DeskAll)
		}},
		{"the yes comes before the wait", wire.DeskTaken, func() {
			during(func() {
				out := c.use(other, map[string]any{"do": "start", "program": "mail", "task": "x"})
				c.answer(c.phone, other, c.ask(c.phone, other, 1).ID, true)
				if got := get(t, out); !got.ok {
					t.Fatalf("%+v", got)
				}
			})
		}},
	} {
		for _, late := range []bool{false, true} {
			if late && x.at != wire.DeskLive {
				continue
			}
			x.use()
			eventually(t, x.name+": the page has it", func() bool { d := c.state(c.id); return d.Wide && d.State == x.at })
			run := c.state(c.id).Run
			if late {
				r.ends()
				c.a.deskWord(c.id, wire.DeskStop, run)
			} else {
				c.press(c.id, wire.DeskStop)
				if x.at == wire.DeskLive {
					r.over()
				}
			}
			eventually(t, x.name+": a Stop takes it", func() bool { return !c.a.desks.hasAll(c.id) })
			r.may(x.name, false)
			eventually(t, x.name+": it is over", func() bool { return c.state(c.id).State != x.at })

			// The same Stop once more does nothing to a yes that a person gives after it.
			c.press(c.id, wire.DeskAll)
			r.may("given again", true)
			c.a.deskWord(c.id, wire.DeskStop, run)
			r.may("after a Stop from before it", true)
			c.a.forgetYes(c.id)
			c.a.endDesk(other, "", closedNow)
			r.over()
		}
	}

	r.asks("for one program", "notes", answerRun())
	eventually(t, "the page has the use", func() bool { return c.state(c.id).State == wire.DeskLive })
	run := c.state(c.id).Run
	c.m.mu.Lock() // so that its driver does not close yet
	c.a.notice(c.id, wire.Event{Kind: wire.Done})
	eventually(t, "it counts no more", func() bool { return c.a.desks.of(c.id) == nil })
	err := c.a.letAll(c.id)
	c.a.deskWord(c.id, wire.DeskStop, run)
	c.m.mu.Unlock()
	if err != nil || c.a.desks.hasAll(c.id) {
		t.Errorf("a yes while the use closes, and a Stop for that: %v", err)
	}
	r.over()
}

// TestWideEndsHoweverItIsStopped: each way to stop it, for each thing that the session can be at,
// with and without the server, from the window of the computer and from a phone, with a yes for the
// computer and with one for a program. The page does not know which of these it is, and what it
// shows can be old. No step comes after it. Only with a yes for a program a step can wait for a yes
// of its own; a Stop also counts while that is on its way, and during the step after it.
func TestWideEndsHoweverItIsStopped(t *testing.T) {
	// Each of them waits many times for the app to connect again.
	for _, wide := range []bool{true, false} {
		for _, linked := range []bool{true, false} {
			sideBySide(t, fmt.Sprintf("the-computer-%v,-with-a-server-%v", wide, linked), func(t *testing.T) {
				quietFor(t, 2*inTime)
				deskBusy = time.Millisecond
				endsHoweverItIsStopped(t, wide, linked)
			})
		}
	}
}

func endsHoweverItIsStopped(t *testing.T, wide, linked bool) {
	r := newWide(t)
	c := r.deskCase
	const picture, turn, escape = "Stop or Take back", "Stop of the turn", "Escape twice"
	const work, closing, rest, behind = "at work", "while the use closes", "at rest", "with an end that the page did not hear"
	const busy, counting, line, starts = "in a pause", "during the countdown", "while it waits after a break", "while another driver starts"
	const typing = "halfway a text"
	const asking, given, goes, doing = "while a step waits for a yes", "after that yes, while somebody is busy", "after that yes, while Hands starts", "during the step after that yes"
	const window, phone, keys = "the window", "a phone", "the keyboard"
	notes := c.m.window(0).Program
	may := func() bool { return c.a.desks.hasAll(r.id) || r.let(r.id, "c", notes) || c.a.desks.of(r.id) != nil }
	cuts := func(path string) bool { return strings.HasPrefix(path, "/api/app/") } // a phone still reaches the server
	try := func(way, from, at string) {
		name := fmt.Sprintf("%s, %s, from %s", way, at, from)
		c.a.memory.mu.Lock()
		clear(c.a.memory.fresh) // else many agents in a short time wait for memory
		c.a.memory.mu.Unlock()
		r.id, r.asked = c.session(c.phone, c.a, c.dir, "c"), 0
		defer c.a.opt.Agent.Stop(r.id)
		if wide {
			c.press(r.id, wire.DeskAll)
			r.may(name, true)
		}
		if at != rest || !wide {
			if wide {
				r.goesOn(name, "notes")
			} else {
				r.asks(name, "notes", answerRest())
			}
			eventually(t, name+": the page has it", func() bool { return c.state(r.id).State == wire.DeskLive })
		}
		if at == rest && !wide {
			r.ends()
			eventually(t, name+": the page has the end", func() bool { return c.state(r.id).State != wire.DeskLive })
		}
		if at == behind {
			c.loses.Store(func(path string) bool { return path == "/api/app/sessions/"+r.id+"/desk" })
			r.ends()
			if d := c.state(r.id); d.State != wire.DeskLive {
				t.Fatalf("%s: the page knows it: %+v", name, d)
			}
		}
		free := func() {}
		var out chan result
		shows := func(what string, is func(wire.Desktop) bool) {
			eventually(t, name+": "+what, func() bool {
				c.a.desks.mu.Lock()
				defer c.a.desks.mu.Unlock()
				v := c.a.desks.views[r.id]
				return v != nil && v.now.State == wire.DeskPaused && v.now.Itself && is(v.now)
			})
		}
		was := len(c.m.done())
		c.m.mu.Lock()
		who := c.m.somebody
		c.m.mu.Unlock()
		stays := func() { // is at it all the time
			who.mu.Lock()
			who.last = time.Now().Add(time.Hour)
			who.mu.Unlock()
		}
		// waits is a driver that is about to start, until free.
		waits := func(begin func()) {
			begins, goesOn := make(chan bool), make(chan bool)
			c.m.set(func() { c.m.starts = func() { close(begins); <-goesOn } })
			begin()
			select {
			case <-begins:
			case <-time.After(inTime):
				t.Fatalf("%s: no other one starts", name)
			}
			c.m.set(func() { c.m.starts = nil })
			free = func() { close(goesOn) }
		}
		switch at {
		case typing:
			c.m.set(func() { c.m.slow = true })
			out = c.use(r.id, map[string]any{"do": "act", "steps": []any{map[string]any{"do": "type", "text": "a long text"}}})
			eventually(t, name+": it types", func() bool { return len(c.m.done()) == was+1 })
			was++
			defer c.m.set(func() { c.m.slow = false })
		case asking, given, goes, doing:
			c.m.set(func() { c.m.screen = func(*madeUp) []byte { return drawnAs(100) } }) // it stays the same, so the yes counts
			defer c.m.set(func() { c.m.screen, c.m.slow = nil, false })
			out = c.use(r.id, map[string]any{"do": "act", "steps": cardSteps()[:1]})
			eventually(t, name+": it waits", func() bool { return c.state(r.id).State == wire.DeskReview })
			yes := func() {
				if code, text := c.do(c.phone, "POST", "/api/sessions/"+r.id+"/desk", map[string]any{"do": wire.DeskApprove, "wait": c.state(r.id).Wait}, nil); code != 204 {
					t.Fatalf("%s: the yes: %d %s", name, code, text)
				}
			}
			switch at {
			case given:
				stays()
				yes()
				shows("a pause", func(d wire.Desktop) bool { return d.Back == 0 })
			case goes:
				waits(yes)
			case doing:
				c.m.set(func() { c.m.slow = true })
				yes()
				eventually(t, name+": it is at the step", func() bool { return len(c.m.done()) == was+1 })
				was++
			}
		}
		if slices.Contains([]string{busy, counting, line, starts}, at) {
			if at == busy {
				stays()
			}
			c.m.set(func() {
				if c.m.slow = at == line; !c.m.slow {
					c.m.state = desk.Paused
				}
			})
			step := click(5, 5)
			if at == line { // a text ends with the line
				step = map[string]any{"do": "type", "text": "a long text"}
			}
			out = c.use(r.id, map[string]any{"do": "act", "steps": []any{step}})
			switch at {
			case busy:
				shows("a pause", func(d wire.Desktop) bool { return d.Back == 0 })
			case counting, starts:
				shows("a countdown", func(d wire.Desktop) bool { return d.Back > 0 })
			case line:
				eventually(t, name+": it is at a step", func() bool { return len(c.m.done()) == was+1 })
				was++
				c.loses.Store(cuts)
				c.hs.CloseClientConnections()
				shows("a break", func(d wire.Desktop) bool { return d.Now == serverBroke })
				stays()
				c.m.set(func() { c.m.slow = false })
				if linked {
					c.loses.Store(func(string) bool { return false })
					eventually(t, name+": it is back", func() bool { return c.a.LinkState() == Linked && c.state(r.id).State == wire.DeskPaused })
				}
			}
			if at == starts {
				waits(func() { c.a.deskWord(r.id, wire.DeskResume, 0) })
			}
		}
		if !linked {
			c.loses.Store(func(path string) bool { return from != phone || cuts(path) })
			c.hs.CloseClientConnections()
			http.DefaultClient.CloseIdleConnections() // else it can press on one that is gone
			away := ""
			if wide {
				away = wire.DeskRest
			}
			eventually(t, name+": the line is gone", func() bool { return c.a.LinkState() != Linked && c.state(r.id).State == away })
		}
		if at == closing {
			c.m.mu.Lock() // so that its driver does not close yet
			free = c.m.mu.Unlock
			c.a.notice(r.id, wire.Event{Kind: wire.Done})
			eventually(t, name+": it counts no more", func() bool { return c.a.desks.of(r.id) == nil })
		}
		path, body := "/desk", map[string]any{"do": wire.DeskStop}
		if way == turn {
			path, body = "/stop", nil
		}
		code := 204
		switch {
		case way == escape:
			who.escapes()
		case from == window:
			code = r.window(path, body)
			if c.a.desks.hasAll(r.id) {
				t.Errorf("%s: it still may once the window has its answer", name)
			}
		default:
			code, _ = c.do(c.phone, "POST", "/api/sessions/"+r.id+path, body, nil)
		}
		if good := linked || way != turn; good != (code == 204) { // without the server the turn itself goes on, and who pressed hears it
			t.Errorf("%s: %d", name, code)
		}
		if from == phone && linked {
			for end := time.Now().Add(inTime); c.a.desks.hasAll(r.id) && time.Now().Before(end); {
				time.Sleep(time.Millisecond)
			}
		}
		if (at == starts || at == goes) && (linked || from != phone) {
			eventually(t, name+": the task is over", func() bool { return c.a.desks.of(r.id) == nil })
		}
		free()
		if from == keys {
			eventually(t, name+": it ends", func() bool { return !c.a.desks.hasAll(r.id) })
		}
		c.loses.Store(func(string) bool { return false })
		eventually(t, name+": it is linked again", func() bool { return c.a.LinkState() == Linked })
		for end := time.Now().Add(inTime); (c.a.desks.hasAll(r.id) || r.let(r.id, "c", notes)) && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		eventually(t, name+": nothing goes on", func() bool { return c.a.desks.of(r.id) == nil })
		if may() {
			t.Errorf("%s: it still may", name)
			c.a.forgetYes(r.id)
			c.a.endDesk(r.id, "", closedNow)
		}
		if out != nil {
			if got := get(t, out); got.ok || !strings.Contains(got.text, "The user stopped") {
				t.Errorf("%s: the model hears %+v", name, got)
			}
		}
		r.over()
		r.may(name, false)
		if n := len(c.m.done()) - was; n != 0 {
			t.Errorf("%s: %d steps after it", name, n)
		}
	}
	for _, at := range []string{work, closing, rest, behind, busy, counting, line, starts, typing, asking, given, goes, doing} {
		if (at == typing || at == doing) && !linked { // that is the wait after a break then
			continue
		}
		if wide && slices.Contains([]string{asking, given, goes, doing}, at) {
			continue // no step waits for a yes
		}
		if at == closing || at == rest || at == behind {
			if !wide && !linked {
				continue // the server knows of no use that a Stop could be for
			}
		}
		for _, from := range []string{window, phone} {
			try(picture, from, at)
			try(turn, from, at)
		}
		if at != rest && at != behind {
			try(escape, keys, at)
		}
	}
	r.id, r.asked = c.session(c.phone, c.a, c.dir, "c"), 0
	r.asks("after all of that", "notes", answerRefuse())
}

// TestWideEndsWithTheAccount: the yes is about who does the work.
func TestWideEndsWithTheAccount(t *testing.T) {
	r := newWide(t)
	r.a.keep(func(x *Config) {
		x.Accounts = append(x.Accounts, agent.Account{ID: "d", Name: "Seat 2", Kind: wire.Claude, Dir: t.TempDir()})
	})
	for _, what := range []string{wire.Who, wire.Write, wire.Run, wire.Net, wire.Push, wire.Desk} {
		to := map[string]string{wire.Desk: wire.Asks}[what]
		if err := r.a.Change("me", true, true, wire.Change{Folder: r.dir, Account: "d", What: what, To: cmp.Or(to, wire.Yes)}); err != nil {
			t.Fatal(what, err)
		}
	}
	r.goOn()
	eventually(t, "it is linked again", func() bool { return r.a.LinkState() == Linked })
	if w := r.a.works.get(r.id); !r.a.mayWide(work{Folder: w.Folder, Account: "d", Real: "m", Place: wire.Direct}) {
		t.Fatal("the other account may not")
	}
	r.press(r.id, wire.DeskAll)
	r.may("at first", true)
	notes := r.m.window(0).Program
	if !r.let(r.id, "c", notes) || r.let(r.id, "d", notes) || r.let(r.id, "", notes) {
		t.Error("it counts for another account")
	}
	r.a.notice(r.id, wire.Event{Kind: wire.Done})
	r.a.opt.Agent.Stop(r.id)
	r.a.do(t.Context(), wire.Command{Type: wire.User, Session: r.id, ID: "x", Folder: r.dir, Place: wire.Direct, Account: "d", Model: "m", Text: "go on"})
	eventually(t, "it is gone", func() bool { return !r.a.desks.hasAll(r.id) })
}

// TestWideEndsWithAMove: a folder that moves can come under other rules.
func TestWideEndsWithAMove(t *testing.T) {
	x := newRenaming(t)
	d := &x.app.desks
	d.mu.Lock()
	d.gives(x.id, grant{all: true, run: 1, account: "c"})
	d.mu.Unlock()
	if _, err := x.app.MoveFolder(t.Context(), x.from, "", filepath.Base(x.to), false, ToMove{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it is gone after the move", func() bool { return !d.hasAll(x.id) })
}

// TestWideOnlyWhereCommandsGoOn: else the yes for one program is all that there is.
func TestWideOnlyWhereCommandsGoOn(t *testing.T) {
	c := newDesk(t)
	r := &deskRuns{deskCase: c}
	r.asked++
	out := r.start("notes")
	q := c.ask(c.phone, c.id, 1)
	if q.Wide {
		t.Error("a session that asks for its commands can get it")
	}
	answer := func(where string, want int, code int) {
		t.Helper()
		if code != want {
			t.Errorf("%s: %d, want %d", where, code, want)
		}
	}
	yes := map[string]any{"id": q.ID, "ok": true, "keep": wire.ThisComputer}
	code, _ := c.do(c.phone, "POST", "/api/sessions/"+c.id+"/answer", yes, nil)
	answer("on the phone", 400, code)
	answer("in the window", 409, r.window("/answer", yes))
	answer("the menu in the window", 409, r.window("/desk", map[string]any{"do": wire.DeskAll}))
	c.press(c.id, wire.DeskAll) // the computer decides
	c.a.answeredFor(c.id, q.ID, true, false, 0, wire.ThisComputer)
	if got := get(t, out); !got.ok || !strings.Contains(got.text, "for 10 minutes") {
		t.Errorf("an answer that was not offered: %+v", got)
	}
	r.may("without the right", false)
	r.ends()

	c.goOn()
	eventually(t, "it is linked again", func() bool { return c.a.LinkState() == Linked })
	free := c.a.works.get(c.id)
	if !c.a.mayWide(free) {
		t.Fatal("it may not where its commands go on")
	}
	guest, boxed := free, free
	guest.list, boxed.Place = c.a.Config().Folders, wire.Sandbox
	if c.a.mayWide(guest) || c.a.mayWide(boxed) {
		t.Error("a session of another computer, or one in the sandbox")
	}
	c.m.set(func() { c.m.admin = true })
	if c.a.mayWide(free) {
		t.Error("while Workmate runs as administrator")
	}
	r.asked++
	out = r.start("notes")
	if q = c.ask(c.phone, c.id, r.asked); q.Wide {
		t.Error("the question offers it then")
	}
	c.answer(c.phone, c.id, q.ID, false)
	get(t, out)
	c.m.set(func() { c.m.admin = false })

	// What a person saw can be old by the time that they answer.
	r.asked++
	out = r.start("notes")
	if q = c.ask(c.phone, c.id, r.asked); !q.Wide {
		t.Fatalf("it is not offered: %+v", q)
	}
	c.a.SetMode(wire.ModeAsk, nil)
	eventually(t, "it is linked again", func() bool { return c.a.LinkState() == Linked })
	c.a.answeredFor(c.id, q.ID, true, false, 0, wire.ThisComputer)
	if got := get(t, out); got.ok {
		t.Errorf("after the rules changed: %+v", got)
	}
	r.may("after the rules changed", false)
}

// TestWideStaysInItsSession: no other session gets anything of it, whatever it has to do
// with this one.
func TestWideStaysInItsSession(t *testing.T) {
	r := newWide(t)
	c := r.deskCase
	r.asks("at first", "notes", answerAll())
	out := c.use(c.id, map[string]any{"do": "stop"})
	get(t, out)
	r.over()
	other := c.session(c.phone, c.a, c.dir, "c")
	for _, role := range []string{"", wire.Coordinator, wire.Lead} {
		c.a.works.change(other, func(w *work) { w.Role = role })
		if c.a.desks.hasAll(other) || r.let(other, "c", c.m.window(0).Program) {
			t.Errorf("a session %q has it too", role)
		}
	}
	got := c.use(other, map[string]any{"do": "start", "program": "notes", "task": "x"})
	c.answer(c.phone, other, c.ask(c.phone, other, 1).ID, false)
	if x := get(t, got); x.ok {
		t.Errorf("another session: %+v", x)
	}
	// One that waits gets the desktop when it is free, and calls no person.
	c.press(other, wire.DeskAll)
	r.goesOn("the first one", "notes")
	got = c.use(other, map[string]any{"do": "start", "program": "mail", "task": "x"})
	eventually(t, "the other one waits", func() bool { d := c.state(other); return d.State == wire.DeskTaken && d.Wide && !d.Asks })
	c.a.notice(c.id, wire.Event{Kind: wire.Done})
	if x := get(t, got); !x.ok || !c.a.desks.hasAll(c.id) || !c.a.desks.hasAll(other) {
		t.Errorf("after that: %+v", x)
	}
}

// TestWideNeverUses tries each kind of window that is never used, by its name, in front and
// under a click.
func TestWideNeverUses(t *testing.T) {
	r := newWide(t)
	c := r.deskCase
	r.asks("at first", "notes", answerAll())
	c.m.set(func() { c.m.above = 2 })
	for _, name := range []string{"Workmate", "cmd", "Prompt", "Mail", "Calculator"} {
		if got := get(t, r.start(name)); got.ok {
			t.Errorf("%s was started", name)
		}
	}
	none := func(name string, steps ...map[string]any) {
		t.Helper()
		before := len(c.m.done())
		if got := c.act(steps...); strings.Contains(got.text, "Did 1") || len(c.m.done()) != before {
			t.Errorf("%s: %+v", name, got)
		}
	}
	for i, name := range map[int]string{1: "a program of an administrator", 2: "Workmate itself"} {
		none("a click on "+name, click(i*100+50, 5))
		r.front(i)
		none("typing in "+name, map[string]any{"do": "type", "text": "x"})
		r.front(i)
		if got := get(t, r.use(c.id, map[string]any{"do": "look"})); !got.ok || !strings.Contains(got.text, "This is Notes") {
			t.Errorf("with %s in front: %+v", name, got)
		}
		c.m.set(func() { c.m.front, c.m.fixed = i, true })
		if got := get(t, r.use(c.id, map[string]any{"do": "look"})); got.ok || !strings.Contains(got.text, "does not come to the front") {
			t.Errorf("with %s that stays in front: %+v", name, got)
		}
		c.m.set(func() { c.m.fixed = false })
	}
	r.front(0)
	c.m.set(func() { c.m.class = []string{"ConsoleWindowClass"} })
	none("a click in a terminal", click(5, 5))
	none("typing in a terminal", map[string]any{"do": "type", "text": "x"})
	c.m.set(func() { c.m.class = nil })
	if n := r.count(wire.Ask); n != 1 {
		t.Errorf("%d questions", n)
	}

	// The program of the question can change too.
	c.m.set(func() { c.m.above = 1 })
	before := len(c.m.done())
	if got := c.act(click(5, 5)); strings.Contains(got.text, "Did 1") || len(c.m.done()) != before {
		t.Errorf("once that runs as administrator: %+v", got)
	}
	c.press(c.id, wire.DeskStop)
	r.over()
	r.may("after Stop", false)
	r.asked++
	out := r.start("notes")
	q := c.ask(c.phone, c.id, r.asked)
	if q.Wide {
		t.Error("the question about such a program offers it")
	}
	c.answer(c.phone, c.id, q.ID, false)
	get(t, out)
}

// TestWideIsNotKept: it is in no file as something that counts, and gone after a new start.
func TestWideIsNotKept(t *testing.T) {
	r := newWide(t)
	c := r.deskCase
	r.asks("at first", "notes", answerAll())
	r.ends()
	r.may("at rest", true)
	nowhere := func(when string) {
		t.Helper()
		filepath.WalkDir(c.a.opt.Dir, func(path string, _ fs.DirEntry, _ error) error {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), `"computer"`) || strings.Contains(string(b), `"all":`) {
				t.Errorf("%s it is in %s", when, filepath.Base(path))
			}
			return nil
		})
	}
	nowhere("at rest")

	// During an update an answer is written down. It counts as a yes for one program then.
	c.a.deskTurn(c.id, true)
	c.a.update.mu.Lock()
	c.a.update.shut = make(chan struct{})
	c.a.update.mu.Unlock()
	kept := keeps{&c.a.works}
	if err := kept.Keep(c.id, agent.Kept{ID: "q", Hash: "h", First: true, Got: &agent.Said{OK: true, All: true}}); err != nil {
		t.Fatal(err)
	}
	if err := kept.Keep(c.id, agent.Kept{ID: "p", Hash: "g"}); err != nil {
		t.Fatal(err)
	}
	if !c.a.answeredFor(c.id, "p", true, false, 0, wire.ThisComputer) {
		t.Fatal("the answer is not taken")
	}
	for _, hash := range []string{"h", "g"} {
		if got, there := kept.Answer(c.id, hash, nil); !there || !got.OK || got.All || got.Rest {
			t.Errorf("a kept answer: %+v %v", got, there)
		}
	}
	if c.a.letAll(c.id) == nil || c.a.desks.hasAll(c.id) {
		t.Error("it can be given during an update")
	}
	nowhere("during an update")
	c.a.update.mu.Lock()
	close(c.a.update.shut)
	c.a.update.shut = nil
	c.a.update.mu.Unlock()

	c.press(c.id, wire.DeskAll)
	r.may("before a restart", true)
	c.again()
	eventually(t, "the page has it no more", func() bool { d := c.state(c.id); return !d.Wide && d.State == "" })
	if c.a.desks.hasAll(c.id) {
		t.Error("it counts after a new start")
	}
	if code, text := c.do(c.phone, http.MethodPost, "/api/sessions/"+c.id+"/messages", map[string]string{"text": "and the next field"}, nil); code != 204 {
		t.Fatal(code, text)
	}
	c.needsYes(r.asked + 1)
}
