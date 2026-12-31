package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// peer sends requests as one device of a made-up network.
type peer struct{ name, url string }

func (p peer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host, r.URL.Host = "workmate", p.url
	r.Header.Set("X-Peer", p.name)
	return http.DefaultTransport.RoundTrip(r)
}

type network struct {
	t   *testing.T
	srv *server.Server
	dir string       // of the server
	mu  sync.RWMutex // guards srv
	hs  *httptest.Server
	url string

	deaf sync.RWMutex // locked while the server does not hear what agents do

	loses atomic.Value // func(path string) bool: a request that does not reach the server
	addrs atomic.Value // []string: more addresses of a computer that boot starts

	times server.UpdateTimes
}

func (n *network) do(client *http.Client, method, path string, body, out any) (int, string) {
	n.t.Helper()
	b, _ := json.Marshal(body)
	r, _ := http.NewRequest(method, "http://workmate"+path, bytes.NewReader(b))
	r.Header.Set("X-Workmate", "1")
	resp, err := client.Do(r)
	if err != nil {
		n.t.Fatal(err)
	}
	defer resp.Body.Close()
	text, _ := io.ReadAll(resp.Body)
	if out != nil {
		json.Unmarshal(text, out)
	}
	return resp.StatusCode, string(text)
}

func (n *network) approveAll() {
	for _, d := range n.srv.Devices() {
		if d.Waiting {
			n.srv.Approve(d.ID)
		}
	}
}

// inTime is how long a test waits for what has to come. A wait ends as soon as that is there, so
// this only counts on a slow computer, and for a test that fails. An agent may take 10 seconds to
// wait for the holder and 12 to start in there, with all other sessions behind it. It is less
// than a minute, because after that the server or the app looks again by itself, and a test has
// to notice that something did not go at once.
const inTime = 30 * time.Second

// stopsItself fails a test in which Workmate had to end an agent, because that did not stop when
// asked. The turn ends then too, but only after 10 seconds, so who waits for its end sees nothing.
func stopsItself(t *testing.T, a *App) {
	var ended atomic.Bool
	emit := a.opt.Agent.Emit
	a.opt.Agent.Emit = func(session string, ev wire.Event) {
		if strings.HasPrefix(ev.Text, "The agent did not stop by itself") {
			ended.Store(true)
		}
		emit(session, ev)
	}
	t.Cleanup(func() {
		if ended.Load() {
			t.Error("a Stop did not reach the agent, and Workmate ended it after a while")
		}
	})
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(inTime); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("waited in vain: " + what)
}

// run starts an app that is approved, and returns when it is linked.
func (n *network) run(a *App) (stop func()) {
	// The app asks once a second whether it is approved. Known and approved
	// before it starts, only TestAnAppWaitsForApproval waits for that.
	if r, err := a.request(context.Background(), http.MethodGet, "/api/me", nil); err == nil {
		if resp, err := a.opt.Client.Do(r); err == nil {
			resp.Body.Close()
			n.approveAll()
		}
	}
	stop = n.start(a)
	eventually(n.t, "linked", func() bool { n.approveAll(); return a.LinkState() == Linked })
	return stop
}

// start starts an app, and does not wait for anything.
func (n *network) start(a *App) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	stop = func() {
		cancel()
		<-done
		// Run kills the agents, but does not wait until all that they said is read.
		eventually(n.t, "the agents are gone", func() bool { return noAgents(a) })
		a.outbox.file.Close()
	}
	n.t.Cleanup(stop)
	return stop
}

// noAgents says that the agents of an app ended, and that the app knows it. A program that
// ended uses no memory, but until the app has seen its end a new message still goes to it.
func noAgents(a *App) bool {
	h := a.opt.Agent
	return h.Busy()+h.Idle() == 0 && len(h.Memory()) == 0
}

// oneHome is that the parts of a test share the home folder of that test. A part that sets its own
// cannot go at the same time as another one.
var oneHome bool

func ownHome(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
}

func newNetwork(t *testing.T) (*network, *http.Client) {
	if !oneHome {
		ownHome(t)
	}
	n := &network{t: t, dir: t.TempDir()}
	n.open()
	t.Cleanup(func() { n.srv.Close() }) // the last one, after a test has told what it saw there
	n.hs = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/app/events" {
			n.deaf.RLock()
			n.deaf.RUnlock()
		}
		if f, _ := n.loses.Load().(func(string) bool); f != nil && f(r.URL.Path) {
			http.Error(w, "lost", http.StatusBadGateway)
			return
		}
		n.mu.RLock()
		srv := n.srv
		n.mu.RUnlock()
		srv.ServeHTTP(w, r)
	}))
	n.url = strings.TrimPrefix(n.hs.URL, "http://")
	t.Cleanup(n.hs.Close)
	t.Cleanup(n.hs.CloseClientConnections)
	phone := &http.Client{Transport: peer{"phone", n.url}}
	n.do(phone, "GET", "/api/me", nil, nil)
	n.approveAll()
	return n, phone
}

// open starts the server on its folder, also once more after a stop. What comes in
// between waits for the new one: a message that gets no answer then would not start.
func (n *network) open() {
	n.t.Helper()
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.srv != nil {
		n.srv.Close()
	}
	srv, err := server.New(server.Options{Dir: n.dir, Update: n.times, HostOK: func(string) bool { return true }, Identify: func(r *http.Request) (wire.Peer, error) {
		id := r.Header.Get("X-Peer")
		return wire.Peer{ID: id, Name: id, Owner: "me", Addr: "addr-of-" + id}, nil
	}})
	if err != nil {
		n.t.Fatal(err)
	}
	n.srv = srv
}

func (n *network) events(phone *http.Client, id string) []wire.Event {
	var r struct{ Events []wire.Event }
	n.do(phone, "GET", "/api/sessions/"+id+"/events", nil, &r)
	return r.Events
}

// full makes the disk of an app full, just as a step of this session comes. The
// server does not hear of that step either: once it has it, the step is written
// down there. It lasts until room is called.
func (n *network) full(a *App, session string) (room func()) {
	n.t.Helper()
	bad, err := os.Open(filepath.Join(a.opt.Dir, "outbox.jsonl")) // every write fails
	if err != nil {
		n.t.Fatal(err)
	}
	n.deaf.Lock()
	a.outbox.disk.Lock()
	good := a.outbox.file
	a.outbox.file = bad
	a.outbox.disk.Unlock()
	again := sync.OnceFunc(func() {
		a.outbox.disk.Lock()
		a.outbox.file = good
		a.outbox.disk.Unlock()
		bad.Close()
		n.deaf.Unlock()
	})
	n.t.Cleanup(again) // before the server closes, which waits for its requests
	if err := a.outbox.add(session, wire.Event{Kind: wire.Text, Text: "does not fit"}); err == nil || !a.outbox.broken() {
		n.t.Fatal("the disk is not full")
	}
	return func() {
		n.t.Helper()
		again()
		eventually(n.t, "the server has the step", func() bool { return !a.outbox.broken() })
	}
}

// linkDirect links a folder in which both accounts work directly.
func linkDirect(t *testing.T, a *App, dir string) {
	t.Helper()
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	if err := a.Change("me", true, false, wire.Change{Folder: dir, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: dir, Account: "c", What: wire.Who, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
}
