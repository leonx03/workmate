package server

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// piped is an answer that goes on, in the memory of this program.
type piped struct {
	h http.Header
	*io.PipeWriter
}

func (p piped) Header() http.Header { return p.h }
func (p piped) WriteHeader(int)     {}
func (p piped) Flush()              {}

// pressing is a server without a network, with a computer and a session on its desktop.
type pressing struct {
	t   *testing.T
	srv *Server
	pc  string
	id  string
	n   int64 // events that the app told
	opt Options
}

func newPressing(t *testing.T) *pressing {
	was := hearsIn
	hearsIn = 20 * time.Millisecond
	t.Cleanup(func() { hearsIn = was })
	opt := Options{Dir: t.TempDir(), HostOK: func(string) bool { return true }, Identify: func(r *http.Request) (wire.Peer, error) {
		id := r.Header.Get("X-Peer")
		return wire.Peer{ID: id, Name: id, Addr: "addr-of-" + id}, nil
	}}
	srv, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	p := &pressing{t: t, srv: srv, opt: opt}
	t.Cleanup(func() { p.srv.Close() })
	p.do("pc", "GET", "/api/me", nil)
	p.do("phone", "GET", "/api/me", nil)
	for _, d := range srv.Devices() {
		srv.Approve(d.ID)
		if d.Computer {
			p.pc = d.ID
		}
	}
	p.id, _, err = srv.store.Create(wire.Session{Title: "t", Computer: p.pc, Folder: "/shop"}, "hi", "me")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *pressing) ask(peer, method, path string, body any) *http.Request {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, strings.NewReader(string(b)))
	r.Header.Set("X-Peer", peer)
	r.Header.Set("X-Workmate", "1")
	if peer == "pc" {
		r.Header.Set("Authorization", "Bearer key")
	}
	return r
}

func (p *pressing) do(peer, method, path string, body any) int {
	w := httptest.NewRecorder()
	p.srv.ServeHTTP(w, p.ask(peer, method, path, body))
	return w.Code
}

// line links the computer, and gives what comes on that line for its desktop: the words,
// and the marks as they are. A Stop for its turn comes too.
func (p *pressing) line(h wire.Hello) (next func() wire.Command) {
	b, _ := json.Marshal(h)
	r, w := io.Pipe()
	before := p.srv.linkOf(p.pc)
	p.t.Cleanup(func() { r.Close() })
	go func() {
		p.srv.ServeHTTP(piped{http.Header{}, w}, p.ask("pc", "GET", "/api/app/link?hello="+url.QueryEscape(string(b)), nil))
		w.Close()
	}()
	got := make(chan wire.Command, 100)
	go func() {
		for in := bufio.NewReader(r); ; {
			l, err := in.ReadString('\n')
			if err != nil {
				return
			}
			c := wire.Command{}
			if n, is := strings.CutPrefix(l, wire.MarkLine); is {
				got <- wire.Command{Type: wire.Mark, ID: strings.TrimSpace(n)}
			} else if v, is := strings.CutPrefix(l, "data: "); is && json.Unmarshal([]byte(v), &c) == nil && (c.Type == wire.UseDesk || c.Type == "stop") {
				got <- c
			}
		}
	}()
	p.soon("the line is there", func() bool { l := p.srv.linkOf(p.pc); return l != before && l.open.Load() })
	if got := p.do("pc", "POST", "/api/app/ping?mark=1", nil); got != 202 {
		p.t.Fatal(got)
	}
	return func() wire.Command {
		p.t.Helper()
		select {
		case c := <-got:
			return c
		case <-time.After(inTime):
			p.t.Fatal("nothing comes")
			return wire.Command{}
		}
	}
}

func (p *pressing) soon(what string, is func() bool) {
	p.t.Helper()
	for end := time.Now().Add(inTime); !is(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			p.t.Fatal("not in time: " + what)
		}
	}
}

func (p *pressing) press(do string) {
	p.t.Helper()
	if got := p.do("phone", "POST", "/api/sessions/"+p.id+"/desk", map[string]string{"do": do}); got != 204 {
		p.t.Fatal(do, got)
	}
}

func (p *pressing) shows(d wire.Desktop) {
	p.t.Helper()
	if got := p.do("pc", "POST", "/api/app/sessions/"+p.id+"/desk", d); got != 200 {
		p.t.Fatal(got)
	}
}

func (p *pressing) unheard() string { return p.srv.Desktops()[p.id].Unheard }

func (p *pressing) row() wire.Session {
	p.t.Helper()
	for _, x := range p.srv.allWithNeeds() {
		if x.ID == p.id {
			return x
		}
	}
	p.t.Fatal("no row")
	return wire.Session{}
}

func (p *pressing) posts(ev wire.Event) {
	p.t.Helper()
	p.n++
	ev.Src, ev.N = "r", p.n
	if got := p.do("pc", "POST", "/api/app/events", []wire.Posted{{Session: p.id, Event: ev}}); got != 204 {
		p.t.Fatal(got)
	}
}

// begins has the agent begin with the first message that waits.
func (p *pressing) begins(h wire.Hello) (*pressing, func() wire.Command, wire.Hello) {
	h.Live = []string{p.id}
	next := p.line(h)
	next()
	p.posts(wire.Event{Kind: wire.Got, ID: store.CommandID(p.srv.store.Pending(p.id)[0]), OK: true})
	return p, next, h
}

func (p *pressing) confirms(c wire.Command, n int64) {
	p.t.Helper()
	if got := p.do("pc", "POST", "/api/app/events", []wire.Posted{{Session: p.id, Event: wire.Event{Kind: wire.Got, ID: wire.UseDesk + ":" + c.ID, Src: "r", N: n}}}); got != 204 {
		p.t.Fatal(got)
	}
}

// TestWhatIsPressedIsKeptUntilTheAppHasIt: over a new line it comes again, before the
// first mark, and about the same use. Once the app has it, it does not.
func TestWhatIsPressedIsKeptUntilTheAppHasIt(t *testing.T) {
	p := newPressing(t)
	next := p.line(wire.Hello{Presses: true})
	next()
	p.shows(wire.Desktop{State: wire.DeskPaused, Run: 5, Wait: 6, Unheard: "stop"})
	if p.unheard() != "" {
		t.Error("the app says itself that it did not hear something")
	}
	p.press(wire.DeskResume)
	if c := next(); c.Text != wire.DeskResume || c.About != 6 || c.ID == "" {
		t.Errorf("%+v", c)
	}
	p.soon("the page says that Go on is late", func() bool { return p.unheard() == wire.DeskResume })
	p.press(wire.DeskStop)
	c := next()
	if c.Text != wire.DeskStop || c.About != 5 || c.ID == "" {
		t.Errorf("%+v", c)
	}
	p.press(wire.DeskResume) // does not take the place of the Stop
	next()
	p.soon("the page says that Stop is late", func() bool { return p.unheard() == wire.DeskStop })

	next = p.line(wire.Hello{Presses: true})
	if again := next(); again.ID != c.ID || again.Text != c.Text || again.About != c.About {
		t.Errorf("%+v, and before %+v", again, c)
	}
	if m := next(); m.Type != wire.Mark || m.ID != "1" {
		t.Errorf("%+v", m)
	}
	p.shows(wire.Desktop{State: wire.DeskLive, Run: 5})
	if p.unheard() != wire.DeskStop {
		t.Error("the page forgot that Stop is late")
	}
	p.shows(wire.Desktop{State: wire.DeskLive, Run: 7})
	if p.unheard() != "" {
		t.Error("the page says it of a later use")
	}
	p.shows(wire.Desktop{State: wire.DeskLive, Run: 5})
	p.confirms(c, 1)
	if p.unheard() != "" {
		t.Error("the page still says it")
	}
	next = p.line(wire.Hello{Presses: true})
	if m := next(); m.Type != wire.Mark {
		t.Errorf("after the app had it: %+v", m)
	}
}

// TestAStopAfterTheEndIsForWhatThereIsNow: the page can still show the use before, while
// the next one has begun.
func TestAStopAfterTheEndIsForWhatThereIsNow(t *testing.T) {
	p := newPressing(t)
	next := p.line(wire.Hello{Presses: true})
	next()
	for _, state := range []string{wire.DeskOver, wire.DeskEnded} {
		p.shows(wire.Desktop{State: state, Run: 5})
		p.press(wire.DeskStop)
		if c := next(); c.Text != wire.DeskStop || c.About != 0 || c.ID != "" {
			t.Errorf("%s: %+v", state, c)
		}
	}
}

// TestAnOlderAppGetsAPressOnce: it does not know what that is about, so a second time
// could stop something newer.
func TestAnOlderAppGetsAPressOnce(t *testing.T) {
	p := newPressing(t)
	next := p.line(wire.Hello{})
	next()
	p.shows(wire.Desktop{State: wire.DeskLive})
	p.press(wire.DeskStop)
	if c := next(); c.Text != wire.DeskStop || c.ID != "" || c.About != 0 {
		t.Errorf("%+v", c)
	}
	time.Sleep(3 * hearsIn)
	if p.unheard() != "" {
		t.Error("the page says something that it cannot know")
	}
	next = p.line(wire.Hello{})
	if c := next(); c.Type != wire.Mark {
		t.Errorf("it came again: %+v", c)
	}
	if got := p.do("pc", "POST", "/api/app/ping", nil); got != 204 {
		t.Errorf("an app that asks for no mark: %d", got)
	}
}

// TestAnOrdinaryStopIsLateUntilTheAppHasIt: that the agent takes a while to end is no
// reason to say it, and once its turn is over there is none either.
func TestAnOrdinaryStopIsLateUntilTheAppHasIt(t *testing.T) {
	row := (*pressing).row
	begin, posts := (*pressing).begins, (*pressing).posts
	stop := func(p *pressing, next func() wire.Command) wire.Command {
		p.t.Helper()
		if got := p.do("phone", "POST", "/api/sessions/"+p.id+"/stop", nil); got != 204 {
			p.t.Fatal(got)
		}
		c := next()
		if c.Type != "stop" || len(c.Only) != 1 {
			p.t.Fatalf("%+v", c)
		}
		return c
	}
	t.Run("it arrives late", func(t *testing.T) {
		p, next, h := begin(newPressing(t), wire.Hello{Presses: true})
		first := stop(p, next)
		if first.ID == "" || row(p).Unheard {
			t.Errorf("at once: %+v", first)
		}
		p.soon("the page says it", func() bool { return row(p).Unheard })
		stop(p, next)
		if !row(p).Unheard {
			t.Error("a second time takes it away")
		}
		next = p.line(h)
		again := next()
		if again.Type != "stop" || again.ID == "" || !row(p).Unheard {
			t.Errorf("over a new line: %+v", again)
		}
		posts(p, wire.Event{Kind: wire.Got, ID: "stop:" + again.ID})
		if x := row(p); x.Unheard || x.State != wire.Running {
			t.Errorf("the app has it: %+v", x)
		}
		time.Sleep(3 * hearsIn)
		if x := row(p); x.Unheard || x.State != wire.Running {
			t.Errorf("the agent takes a while: %+v", x)
		}
		next() // the mark
		stop(p, next)
		time.Sleep(3 * hearsIn)
		if row(p).Unheard {
			t.Error("the app has the first one, so a second one says nothing new")
		}
	})
	t.Run("the turn ends by itself", func(t *testing.T) {
		p, next, _ := begin(newPressing(t), wire.Hello{Presses: true})
		stop(p, next)
		p.soon("the page says it", func() bool { return row(p).Unheard })
		posts(p, wire.Event{Kind: wire.Done})
		if row(p).Unheard {
			t.Error("the page still says it")
		}
	})
	t.Run("an older app", func(t *testing.T) {
		p, next, _ := begin(newPressing(t), wire.Hello{})
		if c := stop(p, next); c.ID != "" {
			t.Errorf("%+v", c)
		}
		time.Sleep(3 * hearsIn)
		if row(p).Unheard {
			t.Error("the page says something that it cannot know")
		}
	})
}

// TestAStopForTheDesktopIsLateUntilTheAppHasIt: whatever happens on the desktop meanwhile,
// also the next use, and a Stop for that one.
func TestAStopForTheDesktopIsLateUntilTheAppHasIt(t *testing.T) {
	p := newPressing(t)
	next := p.line(wire.Hello{Presses: true})
	next()
	p.shows(wire.Desktop{State: wire.DeskLive, Run: 5})
	p.press(wire.DeskStop)
	first := next()
	if p.row().Unheard {
		t.Error("at once")
	}
	p.soon("the page says it", func() bool { return p.row().Unheard })
	for _, d := range []wire.Desktop{{State: wire.DeskOver, Run: 5}, {}, {State: wire.DeskLive, Run: 7}} {
		if p.shows(d); !p.row().Unheard {
			t.Errorf("the page forgot it with %+v", d)
		}
	}
	p.press(wire.DeskStop)
	second := next()
	if !p.row().Unheard {
		t.Error("the page forgot it with a second Stop")
	}
	p.confirms(first, 1)
	if !p.row().Unheard {
		t.Error("the second Stop did not arrive yet")
	}
	p.confirms(second, 2)
	if p.row().Unheard || p.unheard() != "" {
		t.Error("the page still says it")
	}
}

// again starts the server again, with what it has on disk.
func (p *pressing) again() {
	p.t.Helper()
	p.srv.Close()
	srv, err := New(p.opt)
	if err != nil {
		p.t.Fatal(err)
	}
	p.srv = srv
}

// TestAStopForTheDesktopOutlivesTheServer: after a new start the page says at once that it
// did not arrive, and it goes over the next line, until the app has it.
func TestAStopForTheDesktopOutlivesTheServer(t *testing.T) {
	pressed := func(t *testing.T, word string) (*pressing, wire.Command) {
		p := newPressing(t)
		next := p.line(wire.Hello{Presses: true})
		next()
		p.shows(wire.Desktop{State: wire.DeskPaused, Run: 5, Wait: 6})
		p.press(word)
		return p, next()
	}
	t.Run("until the app has it", func(t *testing.T) {
		p, c := pressed(t, wire.DeskStop)
		p.again()
		if !p.row().Unheard {
			t.Error("the page does not say it")
		}
		next := p.line(wire.Hello{Presses: true})
		if got := next(); got.Type != wire.UseDesk || got.Text != wire.DeskStop || got.ID != c.ID || got.About != 5 || got.Session != p.id {
			t.Fatalf("%+v, and before %+v", got, c)
		}
		p.shows(wire.Desktop{State: wire.DeskPaused, Run: 5, Wait: 6})
		if p.unheard() != wire.DeskStop {
			t.Error("the line with Stop does not say it")
		}
		p.confirms(c, 1)
		if p.row().Unheard || p.unheard() != "" {
			t.Error("the page still says it")
		}
		p.again()
		if p.row().Unheard {
			t.Error("it came back")
		}
		if m := p.line(wire.Hello{Presses: true})(); m.Type != wire.Mark {
			t.Errorf("it goes on trying: %+v", m)
		}
	})
	for name, gone := range map[string]func(*pressing){
		"the session is deleted": func(p *pressing) {
			p.posts(wire.Event{Kind: wire.Got, ID: store.CommandID(p.srv.store.Pending(p.id)[0]), OK: true})
			p.posts(wire.Event{Kind: wire.Done})
			if got := p.do("phone", "POST", "/api/sessions/"+p.id+"/archive", map[string]bool{"archived": true}); got != 204 {
				p.t.Fatal(got)
			}
			if got := p.do("phone", "DELETE", "/api/sessions/"+p.id, nil); got != 204 {
				p.t.Fatal(got)
			}
		},
		"the computer is removed": func(p *pressing) {
			if err := p.srv.Remove(p.pc); err != nil {
				p.t.Fatal(err)
			}
		},
		"an older app comes": func(p *pressing) { p.line(wire.Hello{}) },
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := pressed(t, wire.DeskStop)
			if gone(p); len(p.srv.desks.kept) > 0 {
				t.Errorf("on disk: %+v", p.srv.desks.kept)
			}
			if p.again(); len(p.srv.desks.pressed) > 0 {
				t.Errorf("after a new start: %+v", p.srv.desks.pressed)
			}
		})
	}
	t.Run("a Go on is not kept", func(t *testing.T) {
		p, _ := pressed(t, wire.DeskResume)
		if p.again(); len(p.srv.desks.pressed) > 0 {
			t.Errorf("%+v", p.srv.desks.pressed)
		}
	})
}

// TestMarksLeaveRoomOnTheLine: something big can keep a line busy for long, while the app
// goes on to ask for marks. What a person wants still goes on it.
func TestMarksLeaveRoomOnTheLine(t *testing.T) {
	p := newPressing(t)
	l := &link{id: p.pc, hello: wire.Hello{Presses: true}, out: make(chan wire.Command, 256), stop: make(chan struct{})}
	l.open.Store(true)
	p.srv.mu.Lock()
	p.srv.computers[p.pc] = l
	p.srv.mu.Unlock()
	for range 2 * cap(l.out) {
		if got := p.do("pc", "POST", "/api/app/ping?mark=1", nil); got != 202 {
			t.Fatal(got)
		}
	}
	p.shows(wire.Desktop{State: wire.DeskLive, Run: 5})
	p.press(wire.DeskStop)
	select {
	case <-l.stop:
		t.Fatal("the line ended")
	default:
	}
	n, last := 0, wire.Command{}
	for len(l.out) > 0 {
		n, last = n+1, <-l.out
	}
	if n < 2 || last.Text != wire.DeskStop {
		t.Errorf("%d on the line, and at the end %+v", n, last)
	}
}

// TestAStopWhileANewLineBegins: it goes over the line that there is once it is on disk, and
// whichever of the two the app confirms last, the page is right.
func TestAStopWhileANewLineBegins(t *testing.T) {
	t.Run("the line began before the Stop was on disk", func(t *testing.T) {
		p, _, h := newPressing(t).begins(wire.Hello{Presses: true})
		old := p.srv.linkOf(p.pc)
		next := p.line(h)
		if c := next(); c.Type != wire.Mark {
			t.Fatalf("%+v", c)
		}
		if err := p.srv.halt(old, p.id, "phone"); err != nil {
			t.Fatal(err)
		}
		c := next()
		if c.Type != "stop" || c.ID == "" || len(c.Only) != 1 {
			t.Fatalf("%+v", c)
		}
		p.soon("the page says it", func() bool { return p.row().Unheard })
		p.posts(wire.Event{Kind: wire.Got, ID: "stop:" + c.ID})
		if p.row().Unheard {
			t.Error("the page still says it")
		}
	})
	t.Run("the line began after that", func(t *testing.T) {
		p, _, h := newPressing(t).begins(wire.Hello{Presses: true})
		old := p.srv.linkOf(p.pc)
		if _, err := p.srv.store.Halt(p.id, "phone"); err != nil {
			t.Fatal(err)
		}
		next := p.line(h)
		first := next()
		p.srv.stop(old, p.id)
		next() // the mark
		second := next()
		if first.Type != "stop" || second.Type != "stop" || second.ID == "" {
			t.Fatalf("%+v, and %+v", first, second)
		}
		for _, c := range []wire.Command{first, second} {
			p.posts(wire.Event{Kind: wire.Got, ID: "stop:" + c.ID})
		}
		time.Sleep(3 * hearsIn)
		if p.row().Unheard {
			t.Error("the page says it, and the app has both")
		}
	})
	t.Run("nothing is left to stop", func(t *testing.T) {
		p, _, h := newPressing(t).begins(wire.Hello{Presses: true})
		old := p.srv.linkOf(p.pc)
		next := p.line(h)
		next()
		p.srv.stop(old, p.id)
		p.do("pc", "POST", "/api/app/ping?mark=2", nil)
		if c := next(); c.Type != wire.Mark {
			t.Errorf("a Stop without a name: %+v", c)
		}
	})
}

// TestALateStopSaysNothingOfTheNextOne: one that did not arrive says so for its own turn,
// and nothing about a turn that is stopped after that. An older app in the place of a newer
// one confirms nothing, so nothing is late there.
func TestALateStopSaysNothingOfTheNextOne(t *testing.T) {
	late := func(t *testing.T) (*pressing, wire.Hello) {
		p, _, h := newPressing(t).begins(wire.Hello{Presses: true})
		if _, err := p.srv.store.Halt(p.id, "phone"); err != nil {
			t.Fatal(err)
		}
		p.srv.stop(p.srv.linkOf(p.pc), p.id)
		p.soon("the page says it", func() bool { return p.row().Unheard })
		return p, h
	}
	// another ends the turn, begins the next one, and stops that on disk.
	another := func(p *pressing) {
		p.t.Helper()
		p.posts(wire.Event{Kind: wire.Done})
		if _, err := p.srv.store.Append(p.id, wire.Event{Kind: wire.User, ID: "next", Text: "and this", By: "phone"}); err != nil {
			p.t.Fatal(err)
		}
		p.posts(wire.Event{Kind: wire.Got, ID: store.CommandID(p.srv.store.Pending(p.id)[0]), OK: true})
		if evs, err := p.srv.store.Halt(p.id, "phone"); err != nil || len(evs) != 1 {
			p.t.Fatal(evs, err)
		}
	}
	t.Run("the same app", func(t *testing.T) {
		p, _ := late(t)
		another(p)
		if p.row().Unheard {
			t.Error("the page says it of the next turn at once")
		}
		p.srv.stop(p.srv.linkOf(p.pc), p.id)
		if p.row().Unheard {
			t.Error("the next Stop is late at once")
		}
		p.soon("the next one is late", func() bool { return p.row().Unheard })
	})
	t.Run("an older app, in the same turn", func(t *testing.T) {
		p, h := late(t)
		h.Presses = false
		p.line(h)
		time.Sleep(3 * hearsIn)
		if p.row().Unheard {
			t.Error("the page says something that it cannot know")
		}
	})
	t.Run("an older app, in the next turn", func(t *testing.T) {
		p, h := late(t)
		h.Presses = false
		p.line(h)
		another(p)
		p.srv.stop(p.srv.linkOf(p.pc), p.id)
		time.Sleep(3 * hearsIn)
		if p.row().Unheard {
			t.Error("the page says something that it cannot know")
		}
	})
	t.Run("an older app, after a Stop for the desktop", func(t *testing.T) {
		p := newPressing(t)
		p.line(wire.Hello{Presses: true})
		p.shows(wire.Desktop{State: wire.DeskLive, Run: 5})
		p.press(wire.DeskStop)
		p.soon("the page says it", func() bool { return p.row().Unheard })
		p.line(wire.Hello{})
		if p.row().Unheard {
			t.Error("the page says something that it cannot know")
		}
	})
	t.Run("one more message is stopped", func(t *testing.T) {
		p, _ := late(t)
		x := p.srv.desks.stops[p.id]
		if !x.lateFor(append([]string{"user:one more"}, x.Only...)) || x.lateFor([]string{"user:one more"}) {
			t.Errorf("%+v", x)
		}
	})
}

// TestAStopOfATurnOfItsOwnIsToldAgain: a turn that the agent began by itself has no message that
// a Stop can name. It is told again all the same, before all else on the next line, until the
// app has it or that turn is over. The next one has a Stop of its own.
func TestAStopOfATurnOfItsOwnIsToldAgain(t *testing.T) {
	itself := func(t *testing.T, h wire.Hello) (*pressing, func() wire.Command, wire.Hello, wire.Command) {
		p, next, h := newPressing(t).begins(h)
		p.posts(wire.Event{Kind: wire.Done})
		p.posts(wire.Event{Kind: wire.Text, Text: "I go on."})
		if got := p.do("phone", "POST", "/api/sessions/"+p.id+"/stop", nil); got != 204 {
			t.Fatal(got)
		}
		c := next()
		if c.Type != "stop" || len(c.Only) != 0 || (c.ID != "") != h.Presses {
			t.Fatalf("%+v", c)
		}
		return p, next, h, c
	}
	marks := func(t *testing.T, next func() wire.Command) {
		t.Helper()
		if c := next(); c.Type != wire.Mark {
			t.Errorf("it comes again: %+v", c)
		}
	}
	t.Run("until the app has it", func(t *testing.T) {
		p, _, h, first := itself(t, wire.Hello{Presses: true})
		p.soon("the page says it", func() bool { return p.row().Unheard })
		next := p.line(h)
		if c := next(); c.Type != "stop" || c.ID != first.ID || !p.row().Unheard {
			t.Errorf("over a new line: %+v", c)
		}
		marks(t, next)
		p.posts(wire.Event{Kind: wire.Got, ID: "stop:" + first.ID})
		if x := p.row(); x.Unheard || x.State != wire.Running {
			t.Errorf("the app has it: %+v", x)
		}
		marks(t, p.line(h))
	})
	t.Run("until that turn is over", func(t *testing.T) {
		p, _, h, first := itself(t, wire.Hello{Presses: true})
		p.soon("the page says it", func() bool { return p.row().Unheard })
		p.posts(wire.Event{Kind: wire.Done})
		p.posts(wire.Event{Kind: wire.Text, Text: "And once more."})
		if p.row().Unheard {
			t.Error("the page says it of the next turn")
		}
		next := p.line(h)
		if c := next(); c.Type != "stop" || c.ID == "" || c.ID == first.ID || len(c.Only) != 0 {
			t.Errorf("the next turn: %+v", c)
		}
		marks(t, next)
	})
	t.Run("not once the app started again", func(t *testing.T) {
		p, _, h, _ := itself(t, wire.Hello{Presses: true})
		if _, err := p.srv.store.Append(p.id, wire.Event{Kind: wire.User, ID: "next", Text: "and this", By: "phone"}); err != nil {
			t.Fatal(err)
		}
		h.Live = nil
		marks(t, p.line(h))
		if x := p.srv.store.Pending(p.id); len(x) != 1 || x[0].ID != "next" || p.row().Unheard {
			t.Errorf("the message after it: %+v, late %v", x, p.row().Unheard)
		}
		h.Live = []string{p.id} // that message is made ready
		marks(t, p.line(h))
	})
	t.Run("also if the server ended before it stopped what a stopped session began", func(t *testing.T) {
		p := newPressing(t)
		var err error
		if p.id, _, err = p.srv.store.Create(wire.Session{Title: "t", Role: wire.Lead, Computer: p.pc, Folder: "/shop"}, "hi", "me"); err != nil {
			t.Fatal(err)
		}
		p, _, h := p.begins(wire.Hello{Presses: true})
		p.posts(wire.Event{Kind: wire.Done})
		if got := p.do("phone", "POST", "/api/sessions/"+p.id+"/stop", nil); got != 204 {
			t.Fatal(got)
		}
		if _, err := p.srv.store.Append(p.id, wire.Event{Kind: wire.Text, Text: "My command has ended."}); err != nil {
			t.Fatal(err)
		}
		p.again()
		if c := p.line(h)(); c.Type != "stop" || c.Session != p.id || c.ID == "" || len(c.Only) != 0 {
			t.Errorf("%+v", c)
		}
	})
	t.Run("an older app hears it once", func(t *testing.T) {
		p, _, h, _ := itself(t, wire.Hello{})
		marks(t, p.line(h))
	})
}
