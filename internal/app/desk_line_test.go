package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
	"tailscale.com/net/memnet"
)

// lined is an app with a task on the desktop and its server, over connections in the
// memory of this program. The test decides what the line for commands brings.
type lined struct {
	*breaking
	srv   *server.Server
	ends  http.RoundTripper
	id    string
	asked int // questions so far

	mu    sync.Mutex
	lines []*gate
	shut  chan struct{} // no new line begins until this closes
	older bool          // the server does not know of marks
	first time.Duration // that something on the way keeps back the beginning of each line
	holds time.Duration // and what comes after that
	loses bool          // no mark comes through, on each line
	drips bool          // a big message is under way, on each line
	slow  time.Duration // that the server takes for an answer
	beats atomic.Int64  // that were answered
}

// gate is a line, with what the test does to it.
type gate struct {
	io.ReadCloser
	mu    sync.Mutex
	hung  bool // nothing comes any more, without an error
	skips int  // marks that get lost
	drips bool // a big message is under way: something comes all the time, and no mark
	holds time.Duration
	over  chan struct{}
	once  sync.Once
	rest  []byte
}

func (g *gate) set(f func()) { g.mu.Lock(); defer g.mu.Unlock(); f() }

func (g *gate) hangs() (is bool) { g.set(func() { is = g.hung }); return }

func (g *gate) Close() error {
	g.once.Do(func() { close(g.over) })
	return g.ReadCloser.Close()
}

func (g *gate) Read(p []byte) (int, error) {
	for len(g.rest) == 0 {
		var holds time.Duration
		g.set(func() { holds = g.holds })
		select {
		case <-g.over:
			return 0, net.ErrClosed
		case <-time.After(holds): // and then all that came meanwhile, at once
		}
		b := make([]byte, 64<<10)
		n, err := g.ReadCloser.Read(b)
		if err != nil {
			return 0, err
		}
		hung, drips := false, false
		g.set(func() {
			if hung, drips = g.hung, g.drips; g.skips > 0 && bytes.HasPrefix(b, []byte(wire.MarkLine)) {
				g.skips--
				n = 0
			}
		})
		if hung {
			<-g.over
			return 0, net.ErrClosed
		}
		if g.rest = b[:n]; drips {
			g.rest = []byte{'.'} // of a line that is not whole yet
			time.Sleep(5 * time.Millisecond)
		}
	}
	n := copy(p, g.rest)
	g.rest = g.rest[n:]
	return n, nil
}

func (l *lined) Programs() ([]desk.Program, error) { return []desk.Program{notesOpen.Program}, nil }
func (l *lined) Fetch(context.Context) error       { return nil }

func (l *lined) RoundTrip(r *http.Request) (*http.Response, error) {
	l.mu.Lock()
	shut, older, slow, first := l.shut, l.older, l.slow, l.first
	l.mu.Unlock()
	link, beat := r.URL.Path == "/api/app/link", r.URL.Path == "/api/app/ping" && r.ContentLength == 0
	if link && shut != nil {
		select {
		case <-shut:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	if beat && older {
		r = r.Clone(r.Context())
		r.URL.RawQuery = ""
	}
	if beat {
		time.Sleep(slow)
	}
	resp, err := l.ends.RoundTrip(r)
	if link {
		time.Sleep(first)
	}
	if err == nil && link {
		g := &gate{ReadCloser: resp.Body, over: make(chan struct{})}
		l.mu.Lock()
		if g.holds, g.drips = l.holds, l.drips; l.loses {
			g.skips = 1 << 30
		}
		l.mu.Unlock()
		context.AfterFunc(r.Context(), func() { g.once.Do(func() { close(g.over) }) })
		l.mu.Lock()
		l.lines = append(l.lines, g)
		l.mu.Unlock()
		resp.Body = g
	}
	if err == nil && beat {
		l.beats.Add(1)
	}
	return resp, err
}

func newLined(t *testing.T) *lined {
	t.Helper()
	looksFast(t, 20*time.Millisecond)
	was := deskBeat
	deskBeat = 20 * time.Millisecond
	t.Cleanup(func() { deskBeat = was })
	l := &lined{breaking: &breaking{t: t, carded: carded{front: notesOpen, state: "running", yes: make(chan bool, 1)}}}
	srv, err := server.New(server.Options{Dir: t.TempDir(), HostOK: func(string) bool { return true }, Identify: func(r *http.Request) (wire.Peer, error) {
		if r.Header.Get("Authorization") != "" {
			return wire.Peer{ID: "pc", Name: "pc", Addr: "1"}, nil
		}
		return wire.Peer{ID: "phone", Name: "phone", Addr: "2"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	ln := memnet.Listen("server")
	hs := &http.Server{Handler: srv}
	go hs.Serve(ln)
	l.srv, l.ends = srv, &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return ln.Dial(ctx, "tcp", "server") }}
	t.Cleanup(func() { hs.Close(); ln.Close(); srv.Close() })

	a := aloneIn(t, t.TempDir(), Options{Desk: l, Client: &http.Client{Transport: l}})
	l.app = a
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a.opt.Agent.Claude, a.opt.Agent.Env = self, []string{actsAsAgent + "=1"}
	a.boxes.ready = true // no Docker
	a.opt.Memory = func() (memory.Room, error) { return memory.Room{Free: 64 << 30, Total: 64 << 30}, nil }
	a.keep(func(c *Config) {
		c.Accounts = []agent.Account{{ID: "c", Name: "Seat", Kind: wire.Claude, Dir: t.TempDir()}}
	})
	var me struct{ ID string }
	l.phone("GET", "/api/me", nil, nil)
	r, _ := a.request(t.Context(), "GET", "/api/me", nil)
	resp, err := a.client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	json.NewDecoder(resp.Body).Decode(&me)
	resp.Body.Close()
	for _, d := range srv.Devices() {
		if err := srv.Approve(d.ID); err != nil {
			t.Fatal(err)
		}
	}
	stop := goes(t, a)
	t.Cleanup(func() { stop(); a.opt.Agent.Close() })
	soon(t, "it is linked", func() bool { return a.LinkState() == Linked })
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	linkDirect(t, a, folder(t, home, "work"))
	if err := a.SetDesk(true); err != nil {
		t.Fatal(err)
	}
	var made struct{ ID string }
	soon(t, "a session begins", func() bool {
		return l.phone("POST", "/api/sessions", map[string]any{"computer": me.ID, "folder": a.Config().Folders[0].Path, "account": "c", "place": wire.Direct, "text": "think"}, &made) == 200
	})
	l.id = made.ID
	soon(t, "it is at work", func() bool { return a.atWork(l.id) && a.opt.Agent.Ready(l.id, "c", "", nil) })
	return l
}

func (l *lined) phone(method, path string, body, out any) int {
	b, _ := json.Marshal(body)
	r, _ := http.NewRequest(method, "http://workmate"+path, bytes.NewReader(b))
	r.Header.Set("X-Workmate", "1")
	resp, err := l.ends.RoundTrip(r)
	if err != nil {
		l.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

// press does it again while the server says that the app is not reachable, which is so for
// a moment when a line is made anew.
func (l *lined) press(do string) {
	l.t.Helper()
	soon(l.t, do+" is taken", func() bool {
		code := l.phone("POST", "/api/sessions/"+l.id+"/desk", map[string]string{"do": do}, nil)
		if code != 204 && code != 409 {
			l.t.Fatal(do, code)
		}
		return code == 204
	})
}

func (l *lined) uses(in map[string]any) chan agent.Reply {
	out := make(chan agent.Reply, 1)
	b, _ := json.Marshal(in)
	go func() { out <- l.app.call(l.id, "", deskTool.Name, b) }()
	return out
}

func (l *lined) key(n int) chan agent.Reply {
	return l.uses(map[string]any{"do": "act", "steps": slices.Repeat([]map[string]any{{"do": "key", "keys": []string{"a"}}}, n)})
}

// starts begins a task, with a yes from the phone, and waits until the page knows and a
// mark came.
func (l *lined) starts() *task { l.t.Helper(); return l.startsFor("") }

// startsFor is the same with a yes for longer, see wire.Event.Keep.
func (l *lined) startsFor(keep string) *task {
	l.t.Helper()
	out := l.uses(map[string]any{"do": "start", "program": "notes", "task": "fill in a field"})
	l.asked++
	q := wire.Event{}
	soon(l.t, "it asks", func() bool {
		var got struct{ Events []wire.Event }
		l.phone("GET", "/api/sessions/"+l.id+"/events", nil, &got)
		n := 0
		for _, ev := range got.Events {
			if ev.Kind == wire.Ask {
				n, q = n+1, ev
			}
		}
		return n == l.asked
	})
	soon(l.t, "the answer is taken", func() bool { // as in press
		code := l.phone("POST", "/api/sessions/"+l.id+"/answer", map[string]any{"id": q.ID, "ok": true, "keep": keep}, nil)
		if code != 204 && code != 409 {
			l.t.Fatal(code)
		}
		return code == 204
	})
	return l.began(out)
}

// startsAgain begins a task on a yes from before.
func (l *lined) startsAgain() *task {
	l.t.Helper()
	return l.began(l.uses(map[string]any{"do": "start", "program": "notes", "task": "fill in another field"}))
}

func (l *lined) began(out chan agent.Reply) *task {
	l.t.Helper()
	if r := l.hears(out); !r.OK {
		l.t.Fatal(r.Text)
	}
	l.task = l.app.desks.of(l.id)
	soon(l.t, "the page knows", func() bool { return l.page().Run == l.task.run })
	if _, g := l.last(); !g.hangs() {
		l.proven()
	}
	return l.task
}

// lets has the agent let the desktop go.
func (l *lined) lets() {
	l.t.Helper()
	l.hears(l.uses(map[string]any{"do": "stop"}))
	soon(l.t, "it ended", func() bool { return l.page().State == "" })
}

// proven waits until the server was there after now, and after the last step.
func (l *lined) proven() {
	l.t.Helper()
	at := time.Now()
	soon(l.t, "the server is there", func() bool {
		l.task.mu.Lock()
		defer l.task.mu.Unlock()
		return l.task.sure.After(at)
	})
}

// rows gives the row of the session, as a page has it that stays open.
func (l *lined) rows() func() wire.Session {
	l.t.Helper()
	r, _ := http.NewRequestWithContext(l.t.Context(), "GET", "http://workmate/api/live", nil)
	resp, err := l.ends.RoundTrip(r)
	if err != nil {
		l.t.Fatal(err)
	}
	l.t.Cleanup(func() { resp.Body.Close() })
	var now atomic.Pointer[wire.Session]
	go func() {
		kind := ""
		for in := bufio.NewReader(resp.Body); ; {
			line, err := in.ReadString('\n')
			if err != nil {
				return
			}
			if k, is := strings.CutPrefix(line, "event: "); is {
				kind = strings.TrimSpace(k)
			}
			b, is := strings.CutPrefix(line, "data: ")
			var all wire.State
			var one wire.Session
			if is && kind == "state" && json.Unmarshal([]byte(b), &all) == nil {
				for _, x := range all.Sessions {
					if x.ID == l.id {
						now.Store(&x)
					}
				}
			} else if is && kind == "session" && json.Unmarshal([]byte(b), &one) == nil && one.ID == l.id {
				now.Store(&one)
			}
		}
	}()
	soon(l.t, "the page is there", func() bool { return now.Load() != nil })
	return func() wire.Session { return *now.Load() }
}

func (l *lined) page() wire.Desktop { return l.srv.Desktops()[l.id] }

func (l *lined) last() (n int, g *gate) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.lines), l.lines[len(l.lines)-1]
}

// hangs has the line fall silent. No other one begins until the test calls again.
func (l *lined) hangs() (again func()) {
	_, g := l.last()
	g.set(func() { g.hung = true })
	shut := make(chan struct{})
	l.mu.Lock()
	l.shut = shut
	l.mu.Unlock()
	return sync.OnceFunc(func() { close(shut) })
}

func lateAfter(t *testing.T, line time.Duration) {
	was := lineLate
	lineLate = line
	t.Cleanup(func() { lineLate = was })
}

// TestASilentLineIsMadeAnew: the server answers all else, and only the line for commands
// brings nothing. That is a break for a step, and not for a task that did nothing.
func TestASilentLineIsMadeAnew(t *testing.T) {
	lateAfter(t, 500*time.Millisecond)
	t.Run("during a step", func(t *testing.T) {
		l := newLined(t)
		l.starts()
		l.set(func() {
			l.at = func(do string) {
				if do != desk.Key {
					return
				}
				l.set(func() { l.at = nil })
				n, _ := l.last()
				l.hangs()()
				soon(t, "another line", func() bool { m, _ := l.last(); return m > n })
			}
		})
		out := l.key(2)
		soon(t, "it waits for Go on", func() bool { x := l.page(); return x.State == wire.DeskPaused && x.Now == serverBroke })
		l.press(wire.DeskResume)
		if r := l.hears(out); !r.OK || !strings.Contains(r.Text, "The user let it go on") {
			t.Errorf("%+v", r)
		}
		l.only(desk.Key)
	})
	t.Run("between steps", func(t *testing.T) {
		l := newLined(t)
		l.starts()
		l.hears(l.key(1))
		l.proven()
		n, _ := l.last()
		l.hangs()()
		soon(t, "another line", func() bool { m, _ := l.last(); return m > n })
		if r := l.hears(l.key(1)); !r.OK || !strings.Contains(r.Text, "Did 1 of 1") {
			t.Errorf("%+v", r)
		}
		l.only(desk.Key, desk.Key)
	})
	// The line does not work since before the step, and the server answered after it.
	t.Run("just after a step", func(t *testing.T) {
		l := newLined(t)
		task := l.starts()
		again := l.hangs()
		l.hears(l.key(1))
		soon(t, "it is alone", func() bool { return l.app.alone(task) })
		again()
		out := l.key(1)
		soon(t, "it waits for Go on", func() bool { x := l.page(); return x.State == wire.DeskPaused && x.Now == serverBroke })
		l.press(wire.DeskResume)
		l.hears(out)
		l.only(desk.Key)
	})
}

// TestAPressInASilentLine: it arrives with the next line, before anything else happens.
// Until then the page says that it did not.
func TestAPressInASilentLine(t *testing.T) {
	lateAfter(t, 500*time.Millisecond)
	t.Run("Stop between steps", func(t *testing.T) {
		l := newLined(t)
		task := l.starts()
		again := l.hangs()
		l.press(wire.DeskStop)
		soon(t, "it is alone", func() bool { return l.app.alone(task) })
		out := l.key(1)
		soon(t, "the step waits for the line", task.held.Load) // else the Stop can end the task before it
		again()
		if r := l.hears(out); r.OK || !strings.Contains(r.Text, stoppedBy) {
			t.Errorf("%+v", r)
		}
		l.only()
	})
	t.Run("Stop during a step", func(t *testing.T) {
		l := newLined(t)
		l.starts()
		l.set(func() {
			l.at = func(do string) {
				if do == desk.Key {
					again := l.hangs()
					l.press(wire.DeskStop)
					again()
					soon(t, "it stopped", func() bool { return l.app.desks.of(l.id) == nil })
				}
			}
		})
		if r := l.hears(l.key(2)); r.OK || !strings.Contains(r.Text, stoppedBy) {
			t.Errorf("%+v", r)
		}
		l.only(desk.Key)
	})
	t.Run("Go on", func(t *testing.T) {
		l := newLined(t)
		l.starts()
		l.set(func() { l.state = desk.Paused })
		out := l.uses(map[string]any{"do": "look"})
		soon(t, "it is paused", func() bool { return l.page().State == wire.DeskPaused })
		again := l.hangs()
		l.press(wire.DeskResume)
		soon(t, "it is alone", func() bool { return l.app.alone(l.task) })
		again()
		if r := l.hears(out); !r.OK || !strings.Contains(r.Text, "look well at what is there now") {
			t.Errorf("%+v", r)
		}
	})
}

// TestThePageSaysThatAStopDidNotArrive: until it does, and only of the word that is late.
func TestThePageSaysThatAStopDidNotArrive(t *testing.T) {
	lateAfter(t, time.Hour) // the app notices nothing by itself
	l := newLined(t)
	l.starts()
	l.hangs()()
	l.press(wire.DeskStop)
	if x := l.page(); x.State != wire.DeskLive || x.Unheard != "" {
		t.Errorf("at once: %+v", x)
	}
	soon(t, "the page says it", func() bool { return l.page().Unheard == wire.DeskStop })
	l.press(wire.DeskStop)
	if x := l.page(); x.Unheard != wire.DeskStop {
		t.Errorf("after a second time: %+v", x)
	}
	l.app.mu.Lock()
	l.app.relink()
	l.app.mu.Unlock()
	soon(t, "the page is right again", func() bool { x := l.page(); return x.State == wire.DeskEnded && x.Unheard == "" })
}

// TestALinePastItsMarks: what is no silent line. Nothing breaks, and the task goes on.
func TestALinePastItsMarks(t *testing.T) {
	for name, x := range map[string]struct {
		late time.Duration
		do   func(*lined, *gate)
	}{
		"two marks get lost":  {time.Second, func(_ *lined, g *gate) { g.set(func() { g.skips = goneMarks - 1 }) }},
		"a slow server":       {time.Second, func(l *lined, _ *gate) { l.mu.Lock(); l.slow = 3 * deskBeat; l.mu.Unlock() }},
		"an older server":     {50 * time.Millisecond, func(l *lined, _ *gate) { l.mu.Lock(); l.older = true; l.mu.Unlock() }},
		"a big message comes": {time.Second, func(_ *lined, g *gate) { g.set(func() { g.drips = true }) }},
	} {
		t.Run(name, func(t *testing.T) {
			lateAfter(t, x.late)
			l := newLined(t)
			task := l.starts()
			n, g := l.last()
			x.do(l, g)
			from, end := l.beats.Load(), time.Now().Add(3*x.late/2)
			soon(t, "some time passes", func() bool { return l.beats.Load() >= from+10 && time.Now().After(end) })
			if m, _ := l.last(); m != n || l.app.alone(task) || !task.broke().IsZero() {
				t.Errorf("%d lines, and before %d; alone %v", m, n, l.app.alone(task))
			}
			if r := l.hears(l.key(1)); !r.OK || !strings.Contains(r.Text, "Did 1 of 1") {
				t.Errorf("%+v", r)
			}
		})
	}
}

// TestALineThatHoldsBack: something between the app and the server keeps back what comes,
// or lets no mark through. Another line is no better, so after two of them the task goes on
// without. A line that is silent after that is still noticed.
func TestALineThatHoldsBack(t *testing.T) {
	for name, x := range map[string]struct {
		first time.Duration // before the beginning of each line
		holds time.Duration // on each line; or else no mark comes
		lone  time.Duration
	}{
		"all comes late": {500 * time.Millisecond, 500 * time.Millisecond, deskLone},
		"no mark comes":  {0, 0, deskLone},
		// Longer than one line takes to begin, also on a slow computer, and not as long as two.
		"a task may not wait long": {4 * time.Second, time.Second, 8 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			lateAfter(t, 100*time.Millisecond)
			was, lone := lineGone, deskLone
			lineGone, deskLone = 8*time.Second+x.first, x.lone // from before a line begins
			t.Cleanup(func() { lineGone, deskLone = was, lone })
			l := newLined(t)
			task := l.starts()
			n, g := l.last()
			l.mu.Lock()
			l.first, l.holds, l.loses = x.first, x.holds, x.holds == 0
			l.mu.Unlock()
			g.set(func() {
				if g.holds = x.holds; x.holds == 0 {
					g.skips = 1 << 30
				}
			})
			soon(t, "another line, and one more", func() bool { m, _ := l.last(); return m == n+2 })
			soon(t, "the task goes on", func() bool { return !l.app.alone(task) })
			if r := l.hears(l.key(1)); !r.OK || !strings.Contains(r.Text, "Did 1 of 1") {
				t.Errorf("%+v", r)
			}
			from, end := l.beats.Load(), time.Now().Add(max(5*x.holds/2, time.Second))
			soon(t, "some time passes", func() bool { return l.beats.Load() >= from+10 && time.Now().After(end) })
			if m, _ := l.last(); m != n+2 || l.app.alone(task) || l.app.desks.of(l.id) != task {
				t.Errorf("%d lines, and before %d; alone %v", m, n, l.app.alone(task))
			}
			if x.lone != lone {
				return
			}
			l.hangs()()
			soon(t, "a silent line is noticed", func() bool { m, _ := l.last(); return m == n+3 })
			soon(t, "the task goes on once more", func() bool { return !l.app.alone(task) })
		})
	}
}

// TestHowPatienceGrows: with each silent line, and it goes back one step only after many
// marks in a row that came in time.
func TestHowPatienceGrows(t *testing.T) {
	var p patience
	is := func(want time.Duration) {
		t.Helper()
		if got := p.limit(); got != want {
			t.Errorf("%s, and not %s", got, want)
		}
	}
	row := func(n int) {
		for range n {
			p.came(lineLate - 1)
		}
	}
	is(lineLate)
	p.silent()
	is(2 * lineLate)
	p.silent()
	p.silent()
	is(0)
	row(goodRow - 1)
	p.came(lineLate)
	row(goodRow - 1)
	is(0)
	row(1)
	is(2 * lineLate)
	p.silent()
	is(0)
	row(3 * goodRow)
	is(lineLate)
}

// TestThePageSaysThatAnOrdinaryStopDidNotArrive: the same for the Stop of a turn, without
// a task on the desktop.
func TestThePageSaysThatAnOrdinaryStopDidNotArrive(t *testing.T) {
	l := newLined(t)
	row := l.rows()
	l.hangs()()
	if code := l.phone("POST", "/api/sessions/"+l.id+"/stop", nil, nil); code != 204 {
		t.Fatal(code)
	}
	if x := row(); x.State != wire.Running || x.Unheard {
		t.Errorf("at once: %+v", x)
	}
	soon(t, "the page says it", func() bool { return row().Unheard })
	l.app.mu.Lock()
	l.app.relink()
	l.app.mu.Unlock()
	soon(t, "it arrived, and the page is right again", func() bool { return !row().Unheard })
	if x := row(); x.State != wire.Running {
		t.Errorf("this agent takes a while to end, and that is no reason to say it: %+v", x)
	}
}

// TestOneMissingMarkIsNoSilentLine: however long nothing came, the app asks for some marks
// before it makes another line.
func TestOneMissingMarkIsNoSilentLine(t *testing.T) {
	lateAfter(t, 1)
	was := deskBeat
	deskBeat = time.Millisecond
	t.Cleanup(func() { deskBeat = was })
	b := newBreaks(t)
	var asked atomic.Int64
	b.app.opt.Client = &http.Client{Transport: trips(func(r *http.Request) (*http.Response, error) {
		asked.Add(1)
		return &http.Response{StatusCode: http.StatusAccepted, Body: http.NoBody, Request: r}, nil
	})}
	from, to := io.Pipe()
	defer to.Close()
	after := make(chan int64, 100)
	on := &downlink{from: from, came: func() {}, anew: func() { after <- asked.Load() }}
	go on.Read(make([]byte, 1))
	soon(t, "the app listens", func() bool { return on.silent(lineLate) })
	b.app.mu.Lock()
	b.app.line = on
	b.app.mu.Unlock()
	over := make(chan struct{})
	go func() { b.app.tend(b.task, time.Hour); close(over) }()
	if n := <-after; n != goneMarks {
		t.Errorf("another line after %d marks", n)
	}
	b.app.endDesk("s", "", "the test is over")
	<-over
}

// TestAStopFromBefore: what comes late does nothing to a use, a wait or a turn that began
// after it, and twice is the same as once.
func TestAStopFromBefore(t *testing.T) {
	l := newLined(t)
	word := func(do string, about int64) {
		l.app.do(t.Context(), wire.Command{Type: wire.UseDesk, Session: l.id, Text: do, About: about, ID: "x"})
	}
	first := l.starts()
	l.hears(l.uses(map[string]any{"do": "stop"}))
	soon(t, "it ended", func() bool { return l.page().State == "" })
	second := l.starts()
	if second.run <= first.run {
		t.Fatalf("the number of the first is %d, and of the second %d", first.run, second.run)
	}
	word(wire.DeskStop, first.run)
	word(wire.DeskStop, first.run)
	l.app.do(t.Context(), wire.Command{Type: "stop", Session: l.id, Only: []string{wire.User + ":of a turn before"}})
	if r := l.hears(l.key(1)); !r.OK || l.app.desks.of(l.id) != second {
		t.Errorf("a Stop from before: %+v", r)
	}

	l.set(func() { l.state = desk.Paused })
	out := l.uses(map[string]any{"do": "look"})
	soon(t, "it is paused", func() bool { return l.page().Wait != 0 })
	word(wire.DeskResume, l.page().Wait-1)
	select {
	case r := <-out:
		t.Errorf("a Go on from before: %+v", r)
	case <-time.After(5 * deskPace):
	}
	word(wire.DeskResume, l.page().Wait)
	if r := l.hears(out); !r.OK {
		t.Errorf("%+v", r)
	}

	word(wire.DeskStop, second.run)
	word(wire.DeskStop, second.run)
	if l.app.desks.of(l.id) != nil {
		t.Error("its own Stop does not end it")
	}
	soon(t, "the page knows", func() bool { return l.page().State == wire.DeskEnded })

	// The same while it waits for another session that has the desktop.
	others := &task{session: "another", done: make(chan struct{})}
	has := func(x *task) { l.app.desks.mu.Lock(); defer l.app.desks.mu.Unlock(); l.app.desks.task = x }
	has(others)
	out = l.uses(map[string]any{"do": "start", "program": "notes", "task": "fill in a field"})
	soon(t, "it waits for the desktop", func() bool { return l.page().State == wire.DeskTaken })
	run := l.page().Run
	word(wire.DeskStop, run-1)
	select {
	case r := <-out:
		t.Errorf("a Stop from before ends the wait: %+v", r)
	case <-time.After(5 * deskPace):
	}
	word(wire.DeskStop, run)
	if r := l.hears(out); r.OK || !strings.Contains(r.Text, "go on without it") {
		t.Errorf("its own Stop does not end the wait: %+v", r)
	}
	has(nil)

	l.starts()
	l.app.do(t.Context(), wire.Command{Type: "stop", Session: l.id})
	if l.app.desks.of(l.id) != nil {
		t.Error("the Stop of an older server does not end it")
	}
}

// TestALateStopWhileAMessageComes: what is on its way to the agent has nothing to do with a
// Stop for a turn before. A Stop for that message itself lets the mouse rest.
func TestALateStopWhileAMessageComes(t *testing.T) {
	l := newLined(t)
	task := l.starts()
	goes := make(chan struct{})
	defer sync.OnceFunc(func() { close(goes) })()
	l.app.works.inOrder(l.id, func() { <-goes }) // so that the message stays on its way
	l.app.do(t.Context(), wire.Command{Type: wire.User, Session: l.id, ID: "next", Text: "and this", Folder: l.app.Config().Folders[0].Path, Place: wire.Direct, Account: "c"})
	if !slices.Contains(l.app.preparing(), l.id) {
		t.Fatal("no message is on its way")
	}
	stop := func(id string) {
		l.app.do(t.Context(), wire.Command{Type: "stop", Session: l.id, Only: []string{wire.User + ":" + id}})
	}
	stop("of a turn before")
	if r := l.hears(l.key(1)); !r.OK || l.app.desks.of(l.id) != task {
		t.Errorf("a Stop from before ends the task: %+v", r)
	}
	stop("next")
	if l.app.desks.of(l.id) != nil {
		t.Error("a Stop for the message that comes does not end the task")
	}
	soon(t, "the page knows", func() bool { return l.page().State == wire.DeskEnded })
}

// TestALineBetweenTwoQuestions: it ends and another one begins before the app asks the
// server again, so no question tells of it. All the same no step begins before a mark came:
// what a person pressed meanwhile comes before that.
func TestALineBetweenTwoQuestions(t *testing.T) {
	lateAfter(t, time.Hour) // the app gives up no line by itself
	l := newLined(t)
	deskBeat = time.Second // newLined puts it back
	l.starts()
	anew := func(loses bool) {
		t.Helper()
		l.mu.Lock()
		l.loses = loses
		l.mu.Unlock()
		n, _ := l.last()
		l.app.mu.Lock()
		l.app.relink()
		l.app.mu.Unlock()
		soon(t, "another line", func() bool { m, _ := l.last(); return m > n && l.app.LinkState() == Linked })
	}
	l.proven()
	anew(true)
	out := l.key(1)
	select {
	case r := <-out:
		t.Errorf("a step without a mark: %+v", r)
	case <-time.After(deskBeat / 2):
	}
	l.only()
	anew(false)
	if r := l.hears(out); !r.OK {
		t.Errorf("%+v", r)
	}
	l.only(desk.Key)
}

// TestAStopAlsoEndsAUseThatBeganOnItsYes: a Stop takes the yes for longer away that there
// was, and what began on that alone ends with it. The page says that the Stop did not
// arrive until it did, whatever the agent does meanwhile.
func TestAStopAlsoEndsAUseThatBeganOnItsYes(t *testing.T) {
	lateAfter(t, time.Hour) // the app notices nothing by itself
	l := newLined(t)
	row := l.rows()
	first := l.startsFor(wire.ThisSession)
	l.hangs()()
	l.press(wire.DeskStop)
	soon(t, "the page says it", func() bool { return row().Unheard })
	l.lets()
	if !row().Unheard {
		t.Error("the page forgot it once the agent let go")
	}
	second := l.startsAgain()
	if second.run <= first.run || second.yes != first.run {
		t.Fatalf("the first is %d, and the second %d on the yes for %d", first.run, second.run, second.yes)
	}
	time.Sleep(10 * deskBeat)
	if !row().Unheard || l.app.desks.of(l.id) != second {
		t.Error("the page forgot it, or the use ended by itself")
	}
	l.app.mu.Lock()
	l.app.relink()
	l.app.mu.Unlock()
	soon(t, "it ended", func() bool { return l.app.desks.of(l.id) == nil })
	if r := l.hears(l.key(1)); r.OK {
		t.Errorf("%+v", r)
	}
	soon(t, "the page is right again", func() bool { return l.page().State == wire.DeskEnded && !row().Unheard })
	l.only()
	l.starts() // it asks again
}

// TestALateStopAndAYes: both kinds of Stop end a use that began on the yes from before
// them, and not one that a person allowed apart.
func TestALateStopAndAYes(t *testing.T) {
	l := newLined(t)
	first := int64(0)
	stops := map[string]func(){
		"for the desktop": func() {
			l.app.do(t.Context(), wire.Command{Type: wire.UseDesk, Session: l.id, Text: wire.DeskStop, About: first, ID: "x"})
		},
		"of a turn before": func() {
			l.app.do(t.Context(), wire.Command{Type: "stop", Session: l.id, Only: []string{wire.User + ":of a turn before"}})
		},
	}
	for name, stop := range stops {
		first = l.startsFor(wire.ThisSession).run
		l.lets()
		last := l.startsAgain()
		stop()
		if l.app.desks.of(l.id) != nil || l.app.whyEnded(last).Error() != stoppedBy {
			t.Errorf("a Stop %s does not end a use on the yes from before it", name)
		}
		soon(t, "the page knows", func() bool { return l.page().State == wire.DeskEnded })

		for _, keep := range []string{"", wire.ThisSession} {
			apart := l.startsFor(keep) // the yes is gone, so it asks
			stop()
			if r := l.hears(l.key(1)); !r.OK || l.app.desks.of(l.id) != apart {
				t.Errorf("a Stop %s ends a use that a person allowed after it: %+v", name, r)
			}
			l.lets()
			l.app.forgetYes(l.id)
		}
	}
}

// TestABigMessageAfterABreak: the marks stand behind it. The server answers and the line
// is not silent, so the task stays, and no step begins until a mark came. Its own time
// still ends it.
func TestABigMessageAfterABreak(t *testing.T) {
	was := deskLone
	deskLone = 5 * time.Second // the task rightly ends if another line takes longer than this to begin
	t.Cleanup(func() { deskLone = was })
	lateAfter(t, 500*time.Millisecond)
	for name, over := range map[string]bool{"the mark comes": false, "the time is over": true} {
		t.Run(name, func(t *testing.T) {
			l := newLined(t)
			task := l.starts()
			n, _ := l.last()
			l.mu.Lock()
			l.drips = true
			l.mu.Unlock()
			l.hangs()()
			soon(t, "another line", func() bool { m, _ := l.last(); return m == n+1 })
			out := l.key(1)
			from, end := l.beats.Load(), time.Now().Add(deskLone+time.Second)
			soon(t, "some time passes", func() bool {
				if l.app.desks.of(l.id) != task {
					t.Fatalf("the task ended: %v", l.app.whyEnded(task))
				}
				return l.beats.Load() >= from+10 && time.Now().After(end)
			})
			if m, _ := l.last(); m != n+1 || l.app.desks.of(l.id) != task || !l.app.alone(task) {
				t.Fatalf("%d lines, and before %d; alone %v, %v", m, n, l.app.alone(task), l.app.whyEnded(task))
			}
			l.only()
			if over {
				task.timer.Reset(0)
				if r := l.hears(out); r.OK || !strings.Contains(r.Text, timeUp) {
					t.Errorf("%+v", r)
				}
				soon(t, "the page knows", func() bool { return l.page().State == wire.DeskOver })
				l.only()
				return
			}
			_, g := l.last()
			g.set(func() { g.drips = false })
			if r := l.hears(out); !r.OK || !strings.Contains(r.Text, "Did 1 of 1") {
				t.Errorf("%+v", r)
			}
			l.only(desk.Key)
		})
	}
}
