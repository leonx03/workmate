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
	"testing"
	"time"

	"tailscale.com/net/memnet"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// chain is a phone, a server, this app and a made-up agent. The app, the server and the line
// between them can stop at any moment, and start again with what they have on their disks.
type chain struct {
	*noted
	id, pc string // the session and the computer

	mu    sync.Mutex
	srv   *server.Server
	conns []net.Conn // of the app
	down  bool       // the line
	apps  int        // how many there were
	died  bool       // an agent was made to end

	ln   *memnet.Listener
	ends *http.Transport // of the phone and the tablet
	stop func()
}

func newChain(t *testing.T) *chain { return newChainOf(t, wire.Claude, nil) }

// joiners are the agents that a message joins in another way: Claude Code gets it at once and can
// give it back, and for Codex the app holds it until a step ends.
var joiners = []string{wire.Claude, wire.OpenAI}

// newChainOf is that with an agent of this kind. Set goes before the session, once its folder is linked.
func newChainOf(t *testing.T, kind string, set func(c *chain, work string)) *chain {
	t.Setenv("PATH", t.TempDir()) // so that no real agent is updated
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := &chain{noted: &noted{t: t, dir: dir, kind: kind, who: "c"}, ln: memnet.Listen("server")}
	c.ends = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return c.ln.Dial(ctx, "tcp", "server") }}
	c.opens()
	hs := &http.Server{Handler: c}
	go hs.Serve(c.ln)
	t.Cleanup(func() { c.stop(); hs.Close(); c.ln.Close(); c.srv.Close() })
	t.Cleanup(func() {
		if t.Failed() {
			x := c.row()
			t.Logf("%s, unread %+v, undone %+v\nagents got %q\nmodels read %q", x.State, x.Unread, x.Undone, c.lines(".all"), c.lines(""))
			for _, ev := range c.log() {
				t.Logf("%d %s %s ok %v %q %s %v %s", ev.Seq, ev.Kind, ev.ID, ev.OK, ev.Text, ev.Why, ev.Names, ev.Order)
			}
		}
	})
	c.starts()
	linkDirect(t, c.a, folder(t, dir, "work"))
	if set != nil {
		set(c, filepath.Join(dir, "work"))
	}
	eventually(t, "the server knows the folder", func() bool { // the app tells of it a moment after the link
		code := c.press("phone", "/api/sessions", map[string]any{"computer": c.pc, "folder": filepath.Join(dir, "work"), "account": "c", "place": wire.Direct, "text": "a (joins)"}, &struct{ ID *string }{&c.id})
		return code < 300
	})
	eventually(t, "it is at work", func() bool { return len(c.lines("")) == 1 })
	return c
}

func (c *chain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	srv := c.srv
	c.mu.Unlock()
	srv.ServeHTTP(w, r)
}

func (c *chain) opens() {
	c.t.Helper()
	srv, err := server.New(server.Options{Dir: filepath.Join(c.dir, "server"), HostOK: func(string) bool { return true }, Identify: func(r *http.Request) (wire.Peer, error) {
		if r.Header.Get("Authorization") != "" {
			return wire.Peer{ID: "pc", Name: "pc", Addr: "1"}, nil
		}
		name := r.Header.Get("X-Device")
		return wire.Peer{ID: name, Name: name, Addr: name}, nil
	}})
	if err != nil {
		c.t.Fatal(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.srv = srv
}

// starts starts the app, and waits until it is linked.
func (c *chain) starts() {
	c.t.Helper()
	c.apps++
	self, err := os.Executable()
	if err != nil {
		c.t.Fatal(err)
	}
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.down {
			return nil, io.ErrClosedPipe
		}
		x, err := c.ln.Dial(ctx, "tcp", "server")
		if err == nil {
			c.conns = append(c.conns, x)
		}
		return x, err
	}
	a, err := Open(Options{Dir: filepath.Join(c.dir, "app"), Version: "test", Client: &http.Client{Transport: &http.Transport{DialContext: dial}},
		Agent:  &agent.Host{Claude: self, Codex: self, Env: []string{actsAsAgent + "=" + c.file()}},
		Memory: func() (memory.Room, error) { return memory.Room{Free: 15 << 30, Total: 16 << 30}, nil }})
	if err != nil {
		c.t.Fatal(err)
	}
	stopsItself(c.t, a)
	c.a, a.boxes.ready = a, true // no Docker
	a.keep(func(x *Config) {
		x.Server, x.Home, x.Accounts = "server", HomeServer, []agent.Account{{ID: "c", Name: "Seat", Kind: c.kind, Dir: folder(c.t, c.dir, "seat")}}
	})
	if c.pc == "" { // the server knows a device once it asked something
		var me struct{ ID string }
		for _, name := range []string{"phone", "tablet"} {
			c.press(name, "/api/me", nil, nil)
		}
		r, _ := a.request(c.t.Context(), "GET", "/api/me", nil)
		resp, err := a.client().Do(r)
		if err != nil {
			c.t.Fatal(err)
		}
		json.NewDecoder(resp.Body).Decode(&me)
		resp.Body.Close()
		c.pc = me.ID
		for _, d := range c.srv.Devices() {
			if err := c.srv.Approve(d.ID); err != nil {
				c.t.Fatal(err)
			}
		}
	}
	ends := goes(c.t, a)
	c.stop = sync.OnceFunc(func() { ends(); a.outbox.file.Close() })
	eventually(c.t, "it is linked", func() bool { return a.LinkState() == Linked })
}

// breaks takes the line of the app away, until heals.
func (c *chain) breaks() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.down = true
	for _, x := range c.conns {
		x.Close()
	}
	c.conns = nil
}

func (c *chain) heals() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.down = false
}

// press asks the server something from a device. Without a body it only reads.
func (c *chain) press(device, path string, body, out any) int {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), inTime) // also after the test, so that it ends and shows its cause
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", "http://workmate"+path, nil)
	if body != nil {
		b, _ := json.Marshal(body)
		r, _ = http.NewRequestWithContext(ctx, "POST", "http://workmate"+path, bytes.NewReader(b))
	}
	r.Header.Set("X-Workmate", "1")
	r.Header.Set("X-Device", device)
	resp, err := c.ends.RoundTrip(r)
	if err != nil {
		c.t.Error(err)
		return 0
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

// long gives a message of the tests an ID that the server takes.
func long(id string) string { return strings.Repeat(id, 26) }

func (c *chain) says(id, text string) {
	c.t.Helper()
	c.saysTo("", id, text)
}

// saysTo is that for another model.
func (c *chain) saysTo(model, id, text string) {
	c.t.Helper()
	if code := c.press("phone", "/api/sessions/"+c.id+"/messages", map[string]string{"id": long(id), "text": text, "account": "c", "model": model}, nil); code != 204 {
		c.t.Fatalf("%s: %d", text, code)
	}
}

// asks presses what a waiting message has: back or now.
func (c *chain) asks(device, what string, ids ...string) int {
	for i := range ids {
		ids[i] = long(ids[i])
	}
	return c.press(device, "/api/sessions/"+c.id+"/"+what, map[string]any{"ids": ids}, nil)
}

func (c *chain) log() []wire.Event {
	var x struct{ Events []wire.Event }
	c.press("phone", "/api/sessions/"+c.id+"/events", nil, &x)
	return x.Events
}

func (c *chain) finds(kind, id string) (ev wire.Event, is bool) {
	for _, x := range c.log() {
		if x.Kind == kind && strings.TrimPrefix(x.ID, wire.User+":") == long(id) {
			ev, is = x, true
		}
	}
	return ev, is
}

func (c *chain) sees(kind, id string) {
	c.t.Helper()
	eventually(c.t, "the page sees "+kind+" of "+id, func() bool { _, is := c.finds(kind, id); return is })
}

// row gives the session as a page sees it.
func (c *chain) row() (out wire.Session) {
	ctx, cancel := context.WithTimeout(context.Background(), inTime) // also after the test, and without a session no row comes
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", "http://workmate/api/live", nil)
	r.Header.Set("X-Device", "phone")
	resp, err := c.ends.RoundTrip(r)
	if err != nil {
		c.t.Error(err)
		return out
	}
	defer resp.Body.Close()
	for in := bufio.NewReader(resp.Body); ; {
		line, err := in.ReadString('\n')
		if err != nil {
			return out
		}
		var x struct{ Sessions []wire.Session }
		if b, is := strings.CutPrefix(line, "data: "); is && json.Unmarshal([]byte(b), &x) == nil && len(x.Sessions) > 0 {
			i := slices.IndexFunc(x.Sessions, func(s wire.Session) bool { return s.ID == c.id })
			return x.Sessions[max(i, 0)]
		}
	}
}

// waits waits until the page sees that this message can be sent now, and taken back.
func (c *chain) waits(id string) {
	c.t.Helper()
	eventually(c.t, id+" waits for the turn", func() bool {
		return slices.ContainsFunc(c.row().Unread, func(x wire.Unread) bool { return x.ID == long(id) && x.Now && x.Back })
	})
}

// given waits until the page sees that an agent has this message.
func (c *chain) given(id string) {
	c.t.Helper()
	eventually(c.t, "an agent has "+id, func() bool {
		if c.kind == wire.OpenAI {
			c.does(".steps")
		}
		return slices.ContainsFunc(c.row().Unread, func(x wire.Unread) bool { return x.ID == long(id) && x.Given })
	})
}

// settles waits until nothing is left to do.
func (c *chain) settles(when string) {
	c.t.Helper()
	eventually(c.t, when+": all is done", func() bool {
		if s := c.row().State; s == wire.Idle || s == wire.Failed {
			return true
		}
		c.does(".goes")
		return false
	})
	c.a.works.pending.Wait()
}

// delivered checks that a model read this message, and that an agent only got it once more with
// a line that says so. If it was refused on the way, a person can send it again. What Codex had when
// its turn was broken off is gone there, so that does not count.
func (c *chain) delivered(when, id, text string) {
	c.t.Helper()
	got, read := 0, 0
	for _, x := range c.lines(".dropped") {
		if strings.Contains(x, text) {
			got--
		}
	}
	for _, x := range c.lines(".all") {
		if strings.Contains(x, text) {
			// An app notes that an agent has it just before that is so. If one of the two ends in between, the line is there too early.
			if got++; strings.Contains(x, "This comes from Workmate, not from the user.") != (got > 1) && (got > 1 || c.apps == 1 && !c.died) {
				c.t.Errorf("%s: the %d. time an agent got %q", when, got, x)
			}
		}
	}
	for _, x := range c.lines("") {
		if strings.Contains(x, text) {
			read++
		}
	}
	row := c.row()
	msg, _ := c.finds(wire.User, id)
	again := slices.ContainsFunc(row.Undone, func(x wire.Undone) bool { return x.Seq == msg.Seq })
	if (got == 0 || read == 0) && !(got == 0 && again) {
		c.t.Errorf("%s: agents got %q %d times, and a model read it %d times", when, text, got, read)
	}
	if n := len(row.Unread); n > 0 {
		c.t.Errorf("%s: %d still wait", when, n)
	}
}

// never checks that no model read this message.
func (c *chain) never(when, text string) {
	c.t.Helper()
	for _, x := range c.lines("") {
		if strings.Contains(x, text) {
			c.t.Errorf("%s: a model read %q", when, x)
		}
	}
}

// A message is never lost, and an agent never gets it twice without a line about that: whatever
// stops, and wherever the message is by then.
func TestAMessageWhateverStops(t *testing.T) {
	for what, stops := range map[string]func(c *chain){
		"the app":    func(c *chain) { c.stop(); c.starts() },
		"the agent":  func(c *chain) { c.died = true; c.does(".dies") },
		"the line":   func(c *chain) { c.breaks(); c.heals() },
		"the server": func(c *chain) { c.srv.Close(); c.opens() },
	} {
		for at, until := range map[string]func(c *chain){
			"on its way": func(c *chain) {},
			"given":      func(c *chain) { c.given("b") },
			"read":       func(c *chain) { c.given("b"); c.reads("b (ends)"); c.sees(wire.Read, "b") },
		} {
			for _, kind := range joiners {
				t.Run(kind+", "+what+", "+at, func(t *testing.T) {
					c := newChainOf(t, kind, nil)
					c.says("b", "b (ends)")
					until(c)
					stops(c)
					c.settles(what)
					c.delivered(what+", "+at, "b", "b (ends)")
				})
			}
		}
	}
}

// A phone and a computer press at the same moment. Whoever is first, the message is either gone
// and no model read it, or a model read it once.
func TestTwoDevicesPressAtOnce(t *testing.T) {
	for _, does := range [][2]string{{"back", "now"}, {"now", "back"}, {"back", "back"}} {
		t.Run(does[0]+" and "+does[1], func(t *testing.T) {
			c := newChain(t)
			for _, id := range []string{"b", "c", "d", "e", "f"} {
				c.says(id, id+" (ends)")
				if id > "c" { // else it can still be on its way
					c.given(id)
				}
				var both sync.WaitGroup
				both.Go(func() { c.asks("phone", does[0], id) })
				both.Go(func() { c.asks("tablet", does[1], id) })
				both.Wait()
				eventually(t, id+" is dealt with", func() bool {
					return !slices.ContainsFunc(c.row().Unread, func(x wire.Unread) bool { return x.ID == long(id) && (x.Taking || x.Sending) })
				})
			}
			c.settles("all")
			for _, id := range []string{"b", "c", "d", "e", "f"} {
				if ev, is := c.finds(wire.TakeBack, id); is && ev.OK {
					c.never(id, id+" (ends)")
				} else if does[1] == does[0] {
					t.Errorf("%s was not taken back", id)
				} else {
					c.delivered(id, id, id+" (ends)")
				}
			}
			if ends := len(slices.DeleteFunc(c.log(), func(ev wire.Event) bool { return ev.Kind != wire.Done })); ends < 1 {
				t.Errorf("%d ends", ends)
			}
		})
	}
}

// An order is carried out once, also if the line breaks or the app ends before the server has the
// answer. As long as the app goes on it is done, because the message waits for the turn. A new app
// begins a turn with it, so it can be too late by then.
func TestAnOrderWhateverStops(t *testing.T) {
	for what, stops := range map[string]func(c *chain, press func()){
		"the line breaks first": func(c *chain, press func()) { c.breaks(); press(); c.heals() },
		"the line breaks after": func(c *chain, press func()) { press(); c.breaks(); c.heals() },
		"the app ends after":    func(c *chain, press func()) { press(); c.stop(); c.starts() },
		"the server ends after": func(c *chain, press func()) { press(); c.srv.Close(); c.opens() },
	} {
		for i := range 4 {
			kind, does := joiners[i/2], []string{"back", "now"}[i%2]
			t.Run(kind+", "+what+", "+does, func(t *testing.T) {
				c := newChainOf(t, kind, nil)
				c.says("b", "b (ends)")
				c.says("c", "c (ends)")
				if c.waits("c"); kind == wire.Claude {
					c.given("c")
				}
				stops(c, func() {
					if code := c.asks("phone", does, "b"); code != 202 {
						t.Fatal(code)
					}
				})
				eventually(t, "it is answered", func() bool {
					return !slices.ContainsFunc(c.row().Unread, func(x wire.Unread) bool { return x.Taking || x.Sending })
				})
				if ev, is := c.finds(wire.TakeBack, "b"); what != "the app ends after" && does == "back" && (!is || !ev.OK) {
					t.Error("it was not taken back")
				} else if what != "the app ends after" && does == "now" {
					c.sees(wire.Read, "b") // nobody told the agent to go on
					c.sees(wire.Read, "c")
					if _, is := c.finds(wire.Done, ""); is {
						t.Error("the turn ended for it")
					}
				}
				c.settles(what)
				c.delivered(what, "c", "c (ends)")
				if ev, is := c.finds(wire.TakeBack, "b"); does == "back" && is && ev.OK {
					c.never(what, "b (ends)")
				} else {
					c.delivered(what, "b", "b (ends)")
				}
			})
		}
	}
}

// A look at an account goes on until the app stops, and then its settings can still change. The
// app has not stopped before that is on disk, or it writes in a folder that somebody else has by then.
// Here such a look ends when the app has begun to end its agents, so after it first waited for
// what is under way.
func TestAnAppThatStoppedWritesNoSettings(t *testing.T) {
	c := newChainOf(t, wire.Claude, otherAsks)
	a := c.a
	known := func() []string { return a.Config().Folders[0].Known["c"] }
	held, over := make(chan struct{}), make(chan struct{})
	now, once := a.ends.now, sync.Once{}
	a.ends.now = func() time.Time { // Run asks for the time between that wait and its agents
		once.Do(func() {
			a.setup.Lock()           // so the settings have to wait
			a.keep(func(x *Config) { // the look of the app itself can have ended sooner
				x.Folders = rights.Clone(x.Folders)
				x.Folders[0].Known = nil
			})
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			a.readUsage(ctx, a.Config().Accounts[0])
			close(held)
		})
		return now()
	}
	go func() { c.stop(); close(over) }()
	select {
	case <-held:
	case <-time.After(inTime):
		t.Fatal("waited in vain: it ends its agents")
	}
	free := sync.OnceFunc(a.setup.Unlock)
	defer free() // also if this fails, or the end of the test waits for the app without end
	eventually(t, "its agents are gone", func() bool { return noAgents(a) })
	select {
	case <-over:
		t.Error("it stopped, and its settings are still to be written")
	case <-time.After(300 * time.Millisecond):
	}
	if len(known()) > 0 {
		t.Fatalf("it knows the models already: %v", known())
	}
	free()
	<-over
	if len(known()) == 0 {
		t.Error("it stopped, and does not know the models yet")
	}
}

// otherAsks lets the model "other" ask first in the folder.
func otherAsks(c *chain, work string) {
	c.a.mu.Lock()
	c.a.usage["c"] = wire.Account{ID: "c", SignedIn: true, Models: []wire.Model{{ID: "", Real: "first-1"}, {ID: "other", Real: "other-1"}}}
	c.a.mu.Unlock()
	let(c.t, c.a, wire.Change{Folder: work, Account: "c", Model: "other-1", What: wire.Who, To: wire.Asks})
}

// A message for a model that asks first in the folder waits for the end of the turn before it
// asks. What a person presses for the message before it does not wait along.
func TestAPressWhileALaterMessageWaitsToAsk(t *testing.T) {
	for _, does := range []string{"now", "back"} {
		t.Run(does, func(t *testing.T) {
			c := newChainOf(t, wire.Claude, otherAsks)
			c.says("b", "b (ends)")
			c.given("b")
			c.saysTo("other", "c", "c (ends)")
			eventually(t, "the later one is on its way", func() bool { return len(c.a.preparing()) == 1 })
			time.Sleep(100 * time.Millisecond) // so that it surely waits for the turn
			if code := c.asks("phone", does, "b"); code != 202 {
				t.Fatal(code)
			}
			eventually(t, "it is answered while the turn goes on", func() bool {
				return !slices.ContainsFunc(c.row().Unread, func(x wire.Unread) bool { return x.Taking || x.Sending })
			})
			if does == "now" {
				c.sees(wire.Read, "b")
			} else if ev, is := c.finds(wire.TakeBack, "b"); !is || !ev.OK {
				t.Error("it was not taken back")
			}
			if !c.a.opt.Agent.Working(c.id) || c.row().State != wire.Running {
				t.Error("the turn is over, so this proves nothing")
			}
			for _, ev := range c.log() {
				if ev.Kind == wire.Ask || ev.Kind == wire.Answer || ev.Kind == wire.Done {
					t.Errorf("a press gave the step %+v", ev)
				}
			}

			c.does(".goes")
			eventually(t, "the later one asks", func() bool { return c.row().State == wire.Asking })
			i := slices.IndexFunc(c.log(), func(ev wire.Event) bool { return ev.Kind == wire.Ask })
			if code := c.press("phone", "/api/sessions/"+c.id+"/answer", map[string]any{"id": c.log()[i].ID, "ok": true}, nil); code >= 300 {
				t.Fatal(code)
			}
			c.settles(does)
			want := []string{"b (ends)", "c (ends)"}
			if does == "back" {
				want = want[1:]
			}
			if got := c.lines("")[1:]; !slices.EqualFunc(got, want, strings.HasSuffix) {
				t.Errorf("the models read %q, not %q", got, want)
			}
		})
	}
}

// Such a message can be taken back itself, and stopped: before it asks, and also just after. Then its
// question goes with it, no model gets it, and the model is not let in.
func TestAMessageThatWaitsToAskGoesAway(t *testing.T) {
	for _, does := range []string{"back", "back, and it asks", "stop", "stop, and it asks"} {
		t.Run(does, func(t *testing.T) {
			c := newChainOf(t, wire.Claude, otherAsks)
			c.saysTo("other", "c", "c (ends)")
			eventually(t, "it is on its way", func() bool { return len(c.a.preparing()) == 1 })
			eventually(t, "it can be taken back", func() bool {
				return slices.ContainsFunc(c.row().Unread, func(x wire.Unread) bool { return x.ID == long("c") && x.Back })
			})
			time.Sleep(100 * time.Millisecond) // so that it surely waits for the turn
			open := func() int {
				c.a.mu.Lock()
				defer c.a.mu.Unlock()
				return len(c.a.asks)
			}
			what, asks := strings.CutSuffix(does, ", and it asks")
			if what == "back" {
				if asks { // the press comes to the app once the turn is over
					c.breaks()
				}
				if code := c.asks("phone", "back", "c"); code != 202 {
					t.Fatal(code)
				}
			}
			if asks {
				c.does(".goes")
				eventually(t, "it asks", func() bool { return open() == 1 })
				c.heals()
			}
			if what == "stop" {
				eventually(t, "the Stop is taken", func() bool { return c.press("phone", "/api/sessions/"+c.id+"/stop", map[string]any{}, nil) == 204 })
			} else {
				c.sees(wire.TakeBack, "c")
				eventually(t, "it is answered", func() bool {
					ev, _ := c.finds(wire.TakeBack, "c")
					return ev.OK || ev.Why != ""
				})
				if ev, _ := c.finds(wire.TakeBack, "c"); !ev.OK {
					t.Errorf("it was not taken back: %s", ev.Why)
				}
			}
			if !asks && what == "back" {
				if c.row().State != wire.Running || !c.a.opt.Agent.Working(c.id) {
					t.Error("the turn did not go on")
				}
				c.does(".goes")
			}
			eventually(t, "it is at rest", func() bool { s := c.row().State; return s == wire.Idle || s == wire.Failed })
			c.a.works.pending.Wait()

			row := c.row()
			msg, _ := c.finds(wire.User, "c")
			again := slices.ContainsFunc(row.Undone, func(x wire.Undone) bool { return x.Seq == msg.Seq })
			if again != (what == "stop") || open() > 0 || row.Asks > 0 || len(row.Unread) > 0 {
				t.Errorf("again %v, %d open, the row has %d and %+v", again, open(), row.Asks, row.Unread)
			}
			for _, ev := range c.log() {
				if ev.OK && ev.Kind == wire.Answer || ev.Kind == wire.Ask && !asks || strings.Contains(ev.Text, "before there was an answer") {
					t.Errorf("%+v", ev)
				}
			}
			if w := c.a.works.get(c.id); len(w.Uses) > 0 {
				t.Errorf("it let in %q", w.Uses)
			}
			c.never(does, "c (ends)")

			c.saysTo("other", "d", "d (ends)") // and the next one asks as if nothing was said
			eventually(t, "the next one asks", func() bool { return c.row().State == wire.Asking })
			c.never(does, "(ends)")
			c.press("phone", "/api/sessions/"+c.id+"/stop", map[string]any{}, nil)
			eventually(t, "that is stopped too", func() bool { s := c.row().State; return s == wire.Idle || s == wire.Failed })
		})
	}
}

// After a Stop no model gets what waited, and each of those can be sent again, also if the app
// ends just then or the line breaks.
func TestAStopWhateverStops(t *testing.T) {
	for what, stops := range map[string]func(c *chain, press func()){
		"nothing":               func(c *chain, press func()) { press() },
		"the line broke":        func(c *chain, press func()) { c.breaks(); c.heals(); press() },
		"the line breaks after": func(c *chain, press func()) { press(); c.breaks(); c.heals() },
		"the app ends after":    func(c *chain, press func()) { press(); c.stop(); c.starts() },
		"the server ends after": func(c *chain, press func()) { press(); c.srv.Close(); c.opens() },
	} {
		t.Run(what, func(t *testing.T) {
			c := newChain(t)
			c.says("b", "b (ends)")
			c.given("b")
			c.says("c", "c (ends)") // that can still be on its way
			stops(c, func() {
				eventually(t, "the Stop is taken", func() bool { return c.press("phone", "/api/sessions/"+c.id+"/stop", map[string]any{}, nil) == 204 })
			})
			eventually(t, "it is at rest", func() bool { s := c.row().State; return s == wire.Idle || s == wire.Failed })
			c.never(what, "b (ends)")
			c.never(what, "c (ends)")
			row := c.row()
			for _, id := range []string{"b", "c"} {
				msg, _ := c.finds(wire.User, id)
				if !slices.ContainsFunc(row.Undone, func(x wire.Undone) bool { return x.Seq == msg.Seq }) {
					t.Errorf("%s cannot be sent again", id)
				}
			}
			if len(row.Unread) > 0 {
				t.Errorf("still wait: %+v", row.Unread)
			}
			eventually(t, "the computer is there", func() bool {
				return c.press("phone", "/api/sessions/"+c.id+"/messages", map[string]string{"id": long("g"), "text": "g (ends)", "account": "c"}, nil) == 204
			})
			eventually(t, "the next one is read", func() bool {
				return slices.ContainsFunc(c.lines(""), func(x string) bool { return strings.Contains(x, "g (ends)") })
			})
			c.settles(what)
			c.never(what, "b (ends)")
			c.never(what, "c (ends)")
		})
	}
}

// The question of a subagent stays open after the turn: also when the line breaks, when a message
// is refused, and when a message comes and goes. Then a person can still answer it.
func TestAQuestionAtRestWhateverHappens(t *testing.T) {
	for what, does := range map[string]func(c *chain){
		"the line breaks":      func(c *chain) { c.breaks(); c.heals() },
		"the server ends":      func(c *chain) { c.srv.Close(); c.opens() },
		"a message is refused": func(c *chain) { c.a.refuse(c.id, "user:"+long("x"), "this folder was closed") },
	} {
		t.Run(what, func(t *testing.T) {
			c := newChain(t)
			c.does(".helps")
			eventually(t, "it asks", func() bool { return c.row().State == wire.Asking })
			c.does(".goes")
			eventually(t, "the turn is over", func() bool { return len(c.a.opt.Agent.Asking()) == 1 })
			c.sees(wire.Done, "")
			line := c.a.line
			if does(c); what != "a message is refused" {
				eventually(t, "it is linked again", func() bool {
					c.a.mu.Lock()
					defer c.a.mu.Unlock()
					return c.a.line != line && c.a.link == Linked
				})
			}
			c.a.outbox.drained(t.Context())
			if s := c.row().State; s != wire.Asking {
				t.Fatalf("the session is %s", s)
			}
			i := slices.IndexFunc(c.log(), func(ev wire.Event) bool { return ev.Kind == wire.Ask })
			eventually(t, "the answer is taken", func() bool {
				code := c.press("phone", "/api/sessions/"+c.id+"/answer", map[string]any{"id": c.log()[i].ID, "ok": true}, nil)
				return code == 204 || code == 200
			})
			eventually(t, "the subagent hears it", func() bool { return slices.Equal(c.lines(".said"), []string{"allow"}) })
		})
	}
}

// When a message is refused, those behind it go back to the server and come again. What a person
// presses in between counts: what they remove or change is gone and never comes back, wherever it was
// by then, and Send now changes no order. "c" waited with the agent, "d" was still on its way because
// a person has to be asked, and "e" comes on the line that is there still.
func TestAPressWhileMessagesComeAgain(t *testing.T) {
	for _, x := range [][2]string{{"back", "c"}, {"back", "d"}, {"back", "e"}, {"now", "e"}} {
		t.Run(x[0]+" "+x[1], func(t *testing.T) {
			c := newChainOf(t, wire.Claude, func(c *chain, work string) {
				otherAsks(c, work)
				c.a.mu.Lock()
				c.a.usage["c"] = wire.Account{ID: "c", SignedIn: true, Models: append(slices.Clone(c.a.usage["c"].Models), wire.Model{ID: "third", Real: "third-1"})}
				c.a.mu.Unlock()
			})
			c.saysTo("third", "b", "b (ends)")
			c.says("c", "c (ends)")
			c.saysTo("other", "d", "d (ends)")
			eventually(t, "the agent has two of them", func() bool {
				return c.a.opt.Agent.Knows(c.id, "user:"+long("c")) && len(c.a.preparing()) == 1
			})
			ok(t, c.a.Change("me", true, false, wire.Change{Folder: filepath.Join(c.dir, "work"), Account: "c", Model: "third-1", What: wire.Who, To: wire.No}))
			eventually(t, "it is linked", func() bool { return c.a.LinkState() == Linked })

			done, first := make(chan struct{}), true
			c.a.mu.Lock()
			relink := c.a.relink
			c.a.relink = func() {
				if first {
					first = false
					go func() {
						defer close(done)
						c.says("e", "e (ends)")
						if code := c.asks("phone", x[0], x[1]); x[0] == "back" && code != 202 {
							t.Errorf("the press: %d", code)
						}
						time.Sleep(200 * time.Millisecond)
						relink()
					}()
				}
			}
			c.a.mu.Unlock()
			c.does(".goes")
			select {
			case <-done:
			case <-time.After(inTime):
				t.Fatal("nothing went back")
			}
			want := []string{"a (joins)"}
			for _, id := range []string{"c", "d", "e"} {
				if x[0] == "now" || id != x[1] {
					want = append(want, id+" (ends)")
				}
			}
			if x[1] != "d" {
				// It can have asked before d went back. The page still shows that for a moment, and an answer to it counts for nothing.
				eventually(t, "d came again", func() bool {
					return c.a.held.anew(c.id, "user:"+long("d")) && !c.a.works.comesAgain(c.id, "user:"+long("d"))
				})
				id := asking(t, c.a)
				eventually(t, "the page asks about d", func() bool {
					i := slices.IndexFunc(c.log(), func(ev wire.Event) bool { return ev.Kind == wire.Ask && ev.ID == id })
					return i >= 0 && c.row().State == wire.Asking
				})
				c.a.answered(c.id, id, true, true)
			}
			eventually(t, "the models read them all", func() bool { return len(c.lines("")) >= len(want) })
			c.settles("all")
			if got := c.lines(".all"); !slices.Equal(got, want) {
				t.Errorf("the agents got %q, want %q", got, want)
			}
			backs := 0
			for _, ev := range c.log() {
				if ev.Kind == wire.TakeBack && ev.OK {
					backs++
				}
			}
			if row := c.row(); x[0] == "back" && backs != 1 || x[0] == "now" && backs != 0 || len(row.Unread) > 0 {
				t.Errorf("%d are back, and the row has %+v", backs, row.Unread)
			}
		})
	}
}
