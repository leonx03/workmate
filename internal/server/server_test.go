package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/filetest"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

type net struct {
	t   testing.TB
	srv *Server
	url string
}

// The test network believes the header X-Peer. The real one asks Tailscale.
func newNet(t testing.TB) *net { return newNetIn(t, t.TempDir()) }

func newNetIn(t testing.TB, dir string) *net {
	srv, err := New(Options{Dir: dir, DriveOf: noDriveHere, HostOK: func(h string) bool { return h == "workmate" },
		Identify: func(r *http.Request) (wire.Peer, error) {
			id := r.Header.Get("X-Peer")
			return wire.Peer{ID: id, Name: id, Owner: "me", Addr: "addr-of-" + id}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	t.Cleanup(hs.CloseClientConnections)
	return &net{t, srv, hs.URL}
}

func (n *net) request(ctx context.Context, peer, key, method, path string, body any) *http.Response {
	n.t.Helper()
	b, _ := json.Marshal(body)
	r, _ := http.NewRequestWithContext(ctx, method, n.url+path, bytes.NewReader(b))
	r.Host = "workmate"
	r.Header.Set("X-Peer", peer)
	r.Header.Set("X-Workmate", "1")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		n.t.Fatal(err)
	}
	return resp
}

func (n *net) do(peer, key, method, path string, body any) int {
	n.t.Helper()
	resp := n.request(n.t.Context(), peer, key, method, path, body)
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

func (n *net) join(peer, key string) string {
	n.t.Helper()
	n.do(peer, key, "GET", "/api/me", nil)
	for _, d := range n.srv.Devices() {
		if d.Name == peer && d.Waiting && d.Computer == (key != "") {
			if err := n.srv.Approve(d.ID); err != nil {
				n.t.Fatal(err)
			}
			return d.ID
		}
	}
	n.t.Fatal("no waiting device")
	return ""
}

// connect links a computer and waits until it is on: the server has gone through the sessions
// that were there. Its first line comes before that, and a session made in between gets its
// message too, before what the test sends.
func (n *net) connect(peer, key string, h wire.Hello) (commands *bufio.Reader, cut func()) {
	n.t.Helper()
	n.srv.mu.Lock()
	before := maps.Clone(n.srv.computers)
	n.srv.mu.Unlock()
	b, _ := json.Marshal(h)
	ctx, cancel := context.WithCancel(n.t.Context())
	resp := n.request(ctx, peer, key, "GET", "/api/app/link?hello="+url.QueryEscape(string(b)), nil)
	if resp.StatusCode != 200 {
		n.t.Fatal(resp.Status)
	}
	n.until("the link of "+peer+" is open", func() bool {
		n.srv.mu.Lock()
		defer n.srv.mu.Unlock()
		for id, l := range n.srv.computers {
			if l != before[id] && l.open.Load() {
				return true
			}
		}
		return false
	})
	return bufio.NewReader(resp.Body), cancel
}

func command(t *testing.T, r *bufio.Reader) (c wire.Command) {
	t.Helper()
	for {
		l, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if v, ok := strings.CutPrefix(l, "data: "); ok {
			json.Unmarshal([]byte(v), &c)
			return c
		}
	}
}

func TestOtherWebsitesGetNothing(t *testing.T) {
	n := newNet(t)
	n.join("phone", "")
	r, _ := http.NewRequest("GET", n.url+"/api/me", nil)
	r.Host = "evil.example"
	r.Header.Set("X-Peer", "phone")
	resp, _ := http.DefaultClient.Do(r)
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("another host name: %s", resp.Status)
	}
	r, _ = http.NewRequest("POST", n.url+"/api/sessions", strings.NewReader("{}"))
	r.Host = "workmate"
	r.Header.Set("X-Peer", "phone")
	resp, _ = http.DefaultClient.Do(r)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("a form of another website: %s", resp.Status)
	}
}

func TestOnlyLinkedDevices(t *testing.T) {
	n := newNet(t)
	paths := []struct{ method, path string }{{"GET", "/api/live"}, {"GET", "/api/sessions/x/events"}, {"GET", "/api/sessions/x/diagnostics"}, {"GET", "/api/sessions/x/memory"}, {"GET", "/api/diagnostics"}, {"POST", "/api/sessions"}, {"POST", "/api/sessions/x/messages"},
		{"POST", "/api/sessions/x/answer"}, {"POST", "/api/sessions/x/stop"}, {"POST", "/api/sessions/x/go-on"}, {"POST", "/api/sessions/x/archive"}, {"DELETE", "/api/sessions/x"}, {"POST", "/api/devices/x/approve"}, {"DELETE", "/api/devices/x"},
		{"GET", "/api/app/link"}, {"POST", "/api/app/events"}, {"POST", "/api/app/ping"}, {"GET", "/api/repos"},
		{"POST", "/api/arrivals"}, {"GET", "/api/arrivals/x"}, {"POST", "/api/arrivals/x"}, {"POST", "/api/app/arrival"}, {"POST", "/api/app/move"}, {"POST", "/api/app/disk"}, {"POST", "/api/drives/close"}, {"GET", "/api/notices"}, {"POST", "/api/notices"}, {"DELETE", "/api/notices"}, {"POST", "/api/notices/shown"},
		{"GET", "/api/tools"}, {"POST", "/api/tools"}, {"POST", "/api/tools/finish"}, {"POST", "/api/tools/x"}, {"DELETE", "/api/tools/x"}, {"POST", "/api/tools/x/ended"}, {"POST", "/api/tools/x/begin"}, {"POST", "/api/tools/x/same"}, {"POST", "/api/tools/x/try"},
		{"GET", "/api/app/tools"}, {"POST", "/api/app/tools/calls"}, {"GET", "/api/app/tools/calls/x"}, {"DELETE", "/api/app/tools/calls/x"}}
	for _, p := range paths {
		for _, key := range []string{"", "key"} {
			if got := n.do("stranger", key, p.method, p.path, nil); got != 403 {
				t.Errorf("%s %s: %d", p.method, p.path, got)
			}
		}
	}
	n.join("pc", "right")
	if got := n.do("pc", "wrong", "POST", "/api/app/ping", nil); got != 403 {
		t.Errorf("wrong key: %d", got)
	}
	if got := n.do("other", "right", "POST", "/api/app/ping", nil); got != 403 {
		t.Errorf("right key from another computer: %d", got)
	}
}

func TestARemovedComputerIsCutOff(t *testing.T) {
	n := newNet(t)
	id := n.join("pc", "key")
	n.join("phone", "")
	cmds, _ := n.connect("pc", "key", wire.Hello{})
	if got := n.do("phone", "", "DELETE", "/api/devices/"+id, nil); got != 204 {
		t.Fatal(got)
	}
	if _, err := io.Copy(io.Discard, cmds); err != nil {
		t.Fatal(err)
	}
	if got := n.do("pc", "key", "POST", "/api/app/ping", nil); got != 403 {
		t.Errorf("the old key still works: %d", got)
	}
}

// A browser on a computer with agents may look and send, but an agent there
// could use it too, so it cannot approve.
func TestABrowserBesideAnAgentCannotApprove(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	n.join("browser-on-pc", "")
	cmds, _ := n.connect("pc", "key", wire.Hello{Accounts: []wire.Account{{ID: "a"}}, Folders: []string{"/x"}, Addrs: []string{"addr-of-browser-on-pc"}})
	resp := n.request(t.Context(), "browser-on-pc", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/x", "account": "a", "text": "go"})
	var made struct{ ID string }
	json.NewDecoder(resp.Body).Decode(&made)
	if c := command(t, cmds); c.Text != "go" || c.Session != made.ID {
		t.Fatalf("%+v", c)
	}
	n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: made.ID, Event: wire.Event{Kind: wire.Ask, ID: "q", Src: "r", N: 1}}})
	yes := map[string]any{"id": "q", "ok": true}
	if got := n.do("browser-on-pc", "", "POST", "/api/sessions/"+made.ID+"/answer", yes); got != 403 {
		t.Errorf("browser on the computer: %d", got)
	}
	if got := n.do("phone", "", "POST", "/api/sessions/"+made.ID+"/answer", map[string]any{"id": "q", "ok": true, "keep": wire.Always}); got != 403 {
		t.Errorf("a phone approved for good: %d", got)
	}
	yes["keep"] = wire.ThisSession
	if got := n.do("phone", "", "POST", "/api/sessions/"+made.ID+"/answer", yes); got != 204 {
		t.Errorf("phone: %d", got)
	}
	if c := command(t, cmds); c.Type != wire.Answer || !c.OK || c.ID != "q" || c.Keep != wire.ThisSession {
		t.Fatalf("%+v", c)
	}
	if got := n.do("phone", "", "POST", "/api/sessions/"+made.ID+"/answer", yes); got != 409 {
		t.Errorf("a second answer: %d", got)
	}
}

// A person answers in the conversation of a coordinator what its threads ask. That goes
// to the thread itself, so the same limits hold. The conversation of the coordinator only gets the
// steps that say which question there was and how it ended, and nothing else changes in it.
func TestWhoMayAnswerUnderACoordinator(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	n.join("browser-on-pc", "")
	cmds, _ := n.connect("pc", "key", wire.Hello{Live: []string{}, Accounts: []wire.Account{{ID: "a"}}, Folders: []string{"/x"}, Addrs: []string{"addr-of-browser-on-pc"}})
	begin := func(role, parent string) string {
		id, _, err := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/x", Account: "a", Role: role, Parent: parent}, "go", "me")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	boss := begin(wire.Coordinator, "")
	man := begin(wire.Lead, boss)
	near, deep := begin("", boss), begin("", man)
	n.finish(boss, "They are at work.")
	kept := func() (rest string, marks []wire.Event) {
		evs, err := n.srv.store.Events(boss, 0, 0, 100)
		if err != nil || len(evs) == 0 {
			t.Fatal(evs, err)
		}
		var others []wire.Event
		for _, ev := range evs {
			if ev.Kind == wire.Asked {
				marks = append(marks, ev)
			} else {
				others = append(others, ev)
			}
		}
		b, _ := json.Marshal(others)
		return string(b), marks
	}
	before, marks := kept()
	if len(marks) > 0 {
		t.Fatalf("something was asked already: %+v", marks)
	}
	open := func() (count int) {
		code, raw := n.text("phone", "GET", "/api/sessions/"+boss+"/waiting", nil)
		var got struct{ Asks []waitingAsk }
		if code != 200 || json.Unmarshal([]byte(raw), &got) != nil {
			t.Fatal(code, raw)
		}
		return len(got.Asks)
	}
	press := func(peer, id, ask string, ok bool, want int) {
		t.Helper()
		if code := n.do(peer, "", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask, "ok": ok}); code != want {
			t.Errorf("%s says %v to %s: %d, not %d", peer, ok, ask, code, want)
		}
	}
	for _, id := range []string{near, deep} {
		n.happen(id, wire.Event{Kind: wire.Ask, ID: "yes", Tool: "Bash", Text: "x"}, wire.Event{Kind: wire.Ask, ID: "no", Tool: "Bash", Text: "x"}, wire.Event{Kind: wire.Ask, ID: "right", Tool: "Bash", Text: "x", Here: true})
		if got := open(); got != 3 {
			t.Fatalf("%d wait", got)
		}
		for _, ask := range []string{"yes", "no", "right"} { // an agent could press there
			press("browser-on-pc", id, ask, true, 403)
			press("browser-on-pc", id, ask, false, 403)
		}
		press("phone", id, "right", true, 403)
		if got := open(); got != 3 {
			t.Fatalf("%d wait after what may not", got)
		}
		press("phone", boss, "yes", true, 409) // it is not a question of the coordinator
		for _, x := range []struct {
			ask string
			ok  bool
		}{{"yes", true}, {"no", false}, {"right", false}} {
			press("phone", id, x.ask, x.ok, 204)
			if c := command(t, cmds); c.Type != wire.Answer || c.Session != id || c.ID != x.ask || c.OK != x.ok || c.Keep != "" {
				t.Fatalf("%+v", c)
			}
			press("phone", id, x.ask, true, 409)
		}
		if got := open(); got != 0 {
			t.Fatalf("%d wait after the answers", got)
		}
	}
	after, marks := kept()
	if after != before {
		t.Errorf("the coordinator got\n%s\nafter\n%s", after, before)
	}
	// Of each question one step that it was asked, and then one for how it ended. What was refused
	// above, or came too late, left no trace.
	became := map[string][]string{}
	for _, ev := range marks {
		m := *ev.Asked
		became[m.Session+" "+m.ID] = append(became[m.Session+" "+m.ID], strings.TrimSpace(m.How+" "+m.By))
		if bare := (wire.Event{Seq: ev.Seq, At: ev.At, Kind: ev.Kind, Asked: ev.Asked}); !reflect.DeepEqual(ev, bare) {
			t.Errorf("the step has more than which question it is: %+v", ev)
		}
	}
	want := map[string][]string{}
	for _, id := range []string{near, deep} {
		want[id+" yes"], want[id+" no"], want[id+" right"] = []string{"", "approved phone"}, []string{"", "refused phone"}, []string{"", "refused phone"}
	}
	if !reflect.DeepEqual(became, want) {
		t.Errorf("what was asked became %v, not %v", became, want)
	}
}

func TestAComputerCannotTouchSessionsOfAnother(t *testing.T) {
	n := newNet(t)
	a := n.join("a", "ka")
	n.join("b", "kb")
	n.connect("a", "ka", wire.Hello{Accounts: []wire.Account{{ID: "a"}}, Folders: []string{"/x"}})
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t", Computer: a, Folder: "/x"}, "hi", "me")
	n.do("b", "kb", "POST", "/api/app/events", []wire.Posted{{Session: id, Event: wire.Event{Kind: wire.Text, Text: "forged", Src: "r", N: 1}}})
	evs, _ := n.srv.store.Events(id, 0, 0, 100)
	if slices.ContainsFunc(evs, func(e wire.Event) bool { return e.Text == "forged" }) {
		t.Error("another computer wrote in this session")
	}
}

func TestUnconfirmedMessagesComeAgain(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	cmds, cut := n.connect("pc", "key", wire.Hello{Accounts: []wire.Account{{ID: "a"}}, Folders: []string{"/x"}})
	n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/x", "account": "a", "text": "one"})
	first := command(t, cmds)
	cut()
	cmds, _ = n.connect("pc", "key", wire.Hello{Accounts: []wire.Account{{ID: "a"}}, Folders: []string{"/x"}})
	if again := command(t, cmds); again.ID != first.ID {
		t.Fatalf("%+v", again)
	}
}

// The plan allows 5 milliseconds in Workmate between the agent and the screen.
func TestRelayIsFast(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/x"}, "hi", "me")
	resp := n.request(t.Context(), "phone", "", "GET", "/api/live", nil)
	live := bufio.NewReader(resp.Body)
	live.ReadString('}')
	var took []time.Duration
	var sent sync.WaitGroup
	for i := range 300 {
		mark := fmt.Sprintf("piece-%d.", i)
		start := time.Now()
		sent.Go(func() {
			n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: id, Event: wire.Event{Kind: wire.Delta, Text: mark}}})
		})
		for {
			l, err := live.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(l, mark) {
				break
			}
		}
		took = append(took, time.Since(start))
		sent.Wait()
	}
	slices.Sort(took)
	t.Logf("median %v, slowest 1 percent %v", took[150], took[297])
	if took[150] > 5*time.Millisecond {
		t.Error("too slow")
	}
}

func TestArchiveAndDelete(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	n.join("browser-on-pc", "")
	hello := wire.Hello{Accounts: []wire.Account{{ID: "a"}}, Folders: []string{"/x"}, Addrs: []string{"addr-of-browser-on-pc"}}
	cmds, cut := n.connect("pc", "key", hello)
	n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/x", "account": "a", "text": "one"})
	c := command(t, cmds)
	path := "/api/sessions/" + c.Session
	try := func(what, peer, key, method, path string, want int) {
		t.Helper()
		if got := n.do(peer, key, method, path, map[string]bool{"ok": true}); got != want {
			t.Errorf("%s: %d, want %d", what, got, want)
		}
	}
	try("archive at work", "phone", "", "POST", path+"/archive", 409)
	try("delete at work", "phone", "", "DELETE", path, 409)
	tell := func(evs ...wire.Event) {
		batch := []wire.Posted{}
		for _, ev := range evs {
			batch = append(batch, wire.Posted{Session: c.Session, Event: ev})
		}
		n.do("pc", "key", "POST", "/api/app/events", batch)
	}
	tell(wire.Event{Kind: wire.Got, ID: wire.User + ":" + c.ID, Src: "r", N: 1}, wire.Event{Kind: wire.Done, Src: "r", N: 2})
	try("archive", "browser-on-pc", "", "POST", path+"/archive", 204)
	if s, _ := n.srv.store.Session(c.Session); !s.Archived {
		t.Error("not archived")
	}
	try("the app of the agent deletes", "pc", "key", "DELETE", path, 403)
	try("a browser beside the agent deletes", "browser-on-pc", "", "DELETE", path, 403)
	try("delete", "phone", "", "DELETE", path, 204)
	try("delete again", "phone", "", "DELETE", path, 404)
	try("read it", "phone", "", "GET", path+"/events", 404)
	if got := command(t, cmds); got.Type != wire.Forget || got.Session != c.Session {
		t.Fatalf("%+v", got)
	}

	// Not confirmed, so it comes again.
	cut()
	cmds, cut = n.connect("pc", "key", hello)
	got := command(t, cmds)
	if got.Type != wire.Forget || got.Session != c.Session {
		t.Fatalf("%+v", got)
	}
	tell(wire.Event{Kind: wire.Text, Text: "late", Src: "r", N: 3}, wire.Event{Kind: wire.Got, ID: got.Type + ":" + got.ID, Src: "r", N: 4})
	if left := n.srv.store.Deleted(pc); len(left) != 0 {
		t.Errorf("still to clean up: %q", left)
	}
	cut()
}

// A session that seems at work without an agent does not stay so: a restart of
// the app ends it, and then it can be put away or deleted.
func TestNothingIsAtWorkAfterRestart(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	hello := wire.Hello{Accounts: []wire.Account{{ID: "a"}}, Folders: []string{"/x"}}
	cmds, cut := n.connect("pc", "key", hello)
	n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/x", "account": "a", "text": "one"})
	c := command(t, cmds)
	path := "/api/sessions/" + c.Session
	n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{
		{Session: c.Session, Event: wire.Event{Kind: wire.Got, ID: wire.User + ":" + c.ID, Src: "r", N: 1}},
		{Session: c.Session, Event: wire.Event{Kind: wire.Done, Src: "r", N: 2}},
		{Session: c.Session, Event: wire.Event{Kind: wire.Text, Text: "after the end", Src: "r", N: 3}},
	})
	if got := n.do("phone", "", "POST", path+"/archive", map[string]bool{"ok": true}); got != 409 {
		t.Fatalf("archive at work: %d", got)
	}
	if got := n.do("phone", "", "POST", path+"/stop", nil); got != 204 {
		t.Errorf("stop: %d", got)
	}
	if got := command(t, cmds); got.Type != "stop" || got.Session != c.Session {
		t.Errorf("%+v", got)
	}
	cut()
	_, cut = n.connect("pc", "key", hello)
	defer cut()
	for end := time.Now().Add(inTime); ; time.Sleep(10 * time.Millisecond) {
		if s, _ := n.srv.store.Session(c.Session); s.State == wire.Failed {
			break
		} else if time.Now().After(end) {
			t.Fatalf("it stays %s", s.State)
		}
	}
	if got := n.do("phone", "", "POST", path+"/archive", map[string]bool{"ok": true}); got != 204 {
		t.Errorf("archive: %d", got)
	}
	if got := n.do("phone", "", "DELETE", path, nil); got != 204 {
		t.Errorf("delete: %d", got)
	}
}

// A summary is asked for once, of a session at rest, and the choice for a
// model reaches the computer.
func TestCompact(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	hello := wire.Hello{Accounts: []wire.Account{{ID: "a", Kind: wire.Own}}, Folders: []string{"/x"}}
	cmds, cut := n.connect("pc", "key", hello)
	if got := n.do("phone", "", "POST", "/api/rooms", map[string]any{"kind": "own", "model": "m", "limit": 30000}); got != 204 {
		t.Fatal(got)
	}
	n.do("phone", "", "POST", "/api/rooms", map[string]any{"kind": "own", "model": "other", "manual": true})
	if got := n.do("phone", "", "POST", "/api/rooms", map[string]any{"kind": "own", "model": "m", "limit": -1}); got != 400 {
		t.Error("a limit below zero: ", got)
	}
	n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/x", "account": "a", "model": "m", "text": "one"})
	c := command(t, cmds)
	if c.Room == nil || *c.Room != (wire.Room{Limit: 30000}) {
		t.Fatalf("%+v", c.Room)
	}
	i := int64(0)
	tell := func(evs ...wire.Event) wire.Session {
		for _, ev := range evs {
			i++
			ev.Src, ev.N = "r", i
			n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: c.Session, Event: ev}})
		}
		s, _ := n.srv.store.Session(c.Session)
		return s
	}
	ask := func(want int) {
		t.Helper()
		if got := n.do("phone", "", "POST", "/api/sessions/"+c.Session+"/compact", map[string]string{"text": "the names"}); got != want {
			t.Fatalf("%d, want %d", got, want)
		}
	}
	tell(wire.Event{Kind: wire.Got, ID: wire.User + ":" + c.ID}, wire.Event{Kind: wire.Agent, ID: "talk", Account: "a"})
	ask(409) // at work
	tell(wire.Event{Kind: wire.Done})
	ask(409) // nothing known of how full it is
	if s := tell(wire.Event{Kind: wire.Measured, Context: &wire.Context{Used: 20000, Size: 65536, Stop: 44344}}); s.Context == nil || s.Context.Used != 20000 {
		t.Fatalf("%+v", s.Context)
	}
	ask(204)
	ask(409) // once is enough
	c2 := command(t, cmds)
	if c2.Type != wire.Compact || c2.Text != "the names" || c2.Agent != "talk" || c2.Model != "m" {
		t.Fatalf("%+v", c2)
	}
	if s := tell(wire.Event{Kind: wire.Got, ID: wire.Compact + ":" + c2.ID}); !s.Compacting || s.State != wire.Running || s.Queued {
		t.Fatalf("%+v", s)
	}
	s := tell(wire.Event{Kind: wire.Compacted, OK: true, Before: 20000, After: 5000}, wire.Event{Kind: wire.Done},
		wire.Event{Kind: wire.Measured, Context: &wire.Context{Used: 5000, Size: 65536}})
	if s.Compacting || s.State != wire.Idle || s.Context.Stop != 44344 {
		t.Fatalf("%+v %+v", s, s.Context)
	}
	// One that Workmate began itself does not stay open after a restart.
	tell(wire.Event{Kind: wire.Compacting})
	cut()
	cmds, _ = n.connect("pc", "key", hello)
	for range 200 {
		if s, _ = n.srv.store.Session(c.Session); !s.Compacting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s.Compacting || s.State != wire.Idle {
		t.Fatalf("%+v", s)
	}
}

// The page keeps the last state it hears, so an older one may never come after
// a newer one.
func TestThePageEndsWithTheLatestState(t *testing.T) {
	n := newNet(t)
	pcs := []string{}
	for i := range 8 {
		name := fmt.Sprintf("pc-%d", i)
		pcs = append(pcs, n.join(name, name))
		n.connect(name, name, wire.Hello{Folders: []string{"/x"}})
	}
	page := &watcher{out: make(chan []byte, 256), stop: make(chan struct{})}
	n.srv.mu.Lock()
	n.srv.watchers[page] = true
	n.srv.mu.Unlock()
	for round := range 2000 {
		var all sync.WaitGroup
		for _, pc := range pcs {
			all.Go(func() {
				body := strings.NewReader(fmt.Sprintf(`[{"id": "a%d"}]`, round))
				n.srv.accounts(httptest.NewRecorder(), httptest.NewRequest("POST", "/", body), caller{id: pc})
			})
		}
		all.Wait()
		var last []byte
		for len(page.out) > 0 {
			last = <-page.out
		}
		if want := sse("state", n.srv.state()); !bytes.Equal(last, want) {
			t.Fatalf("round %d: the page ends with an older state", round)
		}
	}
}

func TestASmallModelGetsLessHistory(t *testing.T) {
	n := newNet(t)
	n.connect("pc", func() string { n.join("pc", "key"); return "key" }(), wire.Hello{Accounts: []wire.Account{{ID: "a", Kind: wire.Own, Models: []wire.Model{{ID: "small", Size: 32768}, {ID: "middle", Size: 65536}, {ID: "unknown"}}}}})
	l := n.srv.linkOf(n.srv.Devices()[0].ID)
	small, middle, unknown := n.srv.historyFor(l, "a", "small", 0), n.srv.historyFor(l, "a", "middle", 0), n.srv.historyFor(l, "a", "unknown", 0)
	if small != 4<<10 || middle <= small || middle >= store.MaxHistory || unknown != store.MaxHistory {
		t.Error(small, middle, unknown)
	}
	n.srv.rooms.set("own/unknown", wire.Room{Size: 65536})
	if got := n.srv.historyFor(l, "a", "unknown", 0); got != middle {
		t.Error("the size that a person gave does not count: ", got)
	}
}

// A newer app can tell something that this server does not know. It is kept, all
// of it, and does not disturb the rest. What an app may not say is refused.
func TestAStepOfANewerAppIsKept(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/x"}, "hi", "me")
	batch := []map[string]any{}
	for i, kind := range []string{"text", "weather", "user", "archive", "", "weather", "text"} {
		batch = append(batch, map[string]any{"session": id, "event": map[string]any{"kind": kind, "text": fmt.Sprint(i), "ok": true, "sun": map[string]int{"hours": 7}, "src": "r", "n": i + 1}})
	}
	if got := n.do("pc", "key", "POST", "/api/app/events", batch); got != 204 {
		t.Fatal(got)
	}
	evs, _ := n.srv.store.Events(id, 0, 0, 100)
	got := []string{}
	for _, ev := range evs[2:] {
		b, _ := json.Marshal(ev)
		got = append(got, ev.Kind+ev.Text)
		if (ev.Kind == "weather") != strings.Contains(string(b), `"hours":7`) {
			t.Errorf("%s", b)
		}
	}
	if fmt.Sprint(got) != "[text0 weather1 weather5 text6]" {
		t.Error(got)
	}
	if s, _ := n.srv.store.Session(id); s.State != wire.Running || s.Archived {
		t.Errorf("%+v", s)
	}
}

// inTime is how long a test waits for what has to come. A wait ends as soon as that is there, so
// this only counts on a slow computer, and for a test that fails. It is less than a minute,
// because after that the server looks again by itself, and a test has to notice that something
// did not go at once.
const inTime = 30 * time.Second

func (n *net) until(what string, ok func() bool) {
	n.t.Helper()
	for end := time.Now().Add(inTime); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			n.t.Fatal("waited in vain: " + what)
		}
	}
}

// When the reply gets lost, a person sends the message again. It is the same one.
func TestAMessageSentAgainIsThereOnce(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	n.connect("pc", "key", wire.Hello{Accounts: []wire.Account{{ID: "a"}}, Folders: []string{"/x"}})
	names := []string{"abcdefghij0123456789", "bbbbbbbbbb0123456789", "../../../a/bad/name"}
	for _, name := range names {
		for range 2 {
			if got := n.do("phone", "", "POST", "/api/sessions", map[string]string{"id": name, "computer": pc, "folder": "/x", "account": "a", "text": "one"}); got != 200 {
				t.Fatal(got)
			}
		}
	}
	if list := n.srv.store.List(); len(list) != 4 { // a bad name is no name
		t.Errorf("%d sessions", len(list))
	}
	path := "/api/sessions/" + names[0]
	for range 2 {
		n.do("phone", "", "POST", path+"/messages", map[string]string{"id": names[1], "text": "two"})
	}
	n.do("phone", "", "POST", path+"/messages", map[string]string{"text": "two"})
	n.do("phone", "", "POST", path+"/messages", map[string]string{"text": "two"})
	if evs, _ := n.srv.store.Events(names[0], 0, 0, 100); len(evs) != 5 {
		t.Errorf("%d steps", len(evs))
	}
	n.srv.store.Delete(names[0])
	if got := n.do("phone", "", "POST", "/api/sessions", map[string]string{"id": names[0], "computer": pc, "folder": "/x", "account": "a", "text": "one"}); got != 404 {
		t.Errorf("a deleted session came back: %d", got)
	}
}

// The page compares its own name with that of the server, to load itself again.
func TestThePageKnowsWhichOneItIs(t *testing.T) {
	n := newNet(t)
	n.join("phone", "")
	resp := n.request(t.Context(), "phone", "", "GET", "/api/me", nil)
	var me struct{ Page string }
	json.NewDecoder(resp.Body).Decode(&me)
	resp.Body.Close()
	resp = n.request(t.Context(), "phone", "", "GET", "/", nil)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if me.Page == "" || !strings.Contains(string(b), `<html data-page="`+me.Page+`" `) {
		t.Errorf("%q, and the page begins with %.80s", me.Page, b)
	}
}

// The app crashes after a person got the answer that it stops. Nothing of that
// goes on, and an app that did not hear of the stop hears it again.
func TestAStopIsKept(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	hello := wire.Hello{Accounts: []wire.Account{{ID: "a"}}, Folders: []string{"/x"}}
	cmds, cut := n.connect("pc", "key", hello)
	n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/x", "account": "a", "text": "one"})
	c := command(t, cmds)
	n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: c.Session, Event: wire.Event{Kind: wire.Got, ID: wire.User + ":" + c.ID, OK: true, Src: "r", N: 1}}})
	if got := n.do("phone", "", "POST", "/api/sessions/"+c.Session+"/stop", nil); got != 204 {
		t.Fatal(got)
	}
	cut()
	hello.Live = []string{c.Session}
	cmds, cut = n.connect("pc", "key", hello)
	if got := command(t, cmds); got.Type != "stop" {
		t.Errorf("%+v", got)
	}
	cut()
	hello.Live = nil
	_, cut = n.connect("pc", "key", hello)
	defer cut()
	for end := time.Now().Add(inTime); ; time.Sleep(10 * time.Millisecond) {
		if s, _ := n.srv.store.Session(c.Session); s.State == wire.Failed && !s.Cut {
			break
		} else if time.Now().After(end) {
			t.Fatalf("%+v", s)
		}
	}
}

// Somebody stops a turn while the connection is dead, and writes something new.
// The stop comes first, and says what it is about.
func TestAStopComesBeforeWhatFollows(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	hello := wire.Hello{Accounts: []wire.Account{{ID: "a"}}, Folders: []string{"/x"}}
	cmds, cut := n.connect("pc", "key", hello)
	n.do("phone", "", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/x", "account": "a", "text": "one"})
	c := command(t, cmds)
	one := wire.User + ":" + c.ID
	n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: c.Session, Event: wire.Event{Kind: wire.Got, ID: one, OK: true, Src: "r", N: 1}}})
	path := "/api/sessions/" + c.Session
	n.do("phone", "", "POST", path+"/stop", nil)
	if got := command(t, cmds); got.Type != "stop" || len(got.Only) != 1 || got.Only[0] != one {
		t.Errorf("%+v", got)
	}
	n.do("phone", "", "POST", path+"/messages", map[string]string{"text": "two"})
	cut()
	hello.Live = []string{c.Session}
	cmds, cut = n.connect("pc", "key", hello)
	defer cut()
	if got := command(t, cmds); got.Type != "stop" || len(got.Only) != 1 || got.Only[0] != one {
		t.Errorf("first came %+v", got)
	}
	if got := command(t, cmds); got.Type != wire.User || got.Text != "two" {
		t.Errorf("then came %+v", got)
	}
}

// An app that does not say whether there is a VPN counts as one without.
func TestTheStateSaysWhetherAComputerHasAVPN(t *testing.T) {
	n := newNet(t)
	n.join("pc", "key")
	for _, x := range []struct {
		hello wire.Hello
		want  bool
	}{{wire.Hello{VPN: true}, true}, {wire.Hello{}, false}} {
		_, cut := n.connect("pc", "key", x.hello)
		if got := n.srv.state().Computers[0].VPN; got != x.want {
			t.Errorf("%v, want %v", got, x.want)
		}
		cut()
	}
}

// While a computer is away the page knows since when, also after the server
// stopped in order. After a hard stop nobody knows it.
func TestWhenAComputerWasLastThere(t *testing.T) {
	n := newNet(t)
	n.join("pc", "key")
	now := func(s *Server) wire.Computer { return s.state().Computers[0] }
	// again is what a server that starts now finds.
	again := func() wire.Computer {
		b, err := os.ReadFile(filepath.Join(n.srv.opt.Dir, "devices.json"))
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "devices.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := New(Options{Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		return now(s)
	}
	if c := now(n.srv); c.Online || c.Seen != 0 {
		t.Errorf("never there: %+v", c)
	}
	began := time.Now().UnixMilli()
	_, cut := n.connect("pc", "key", wire.Hello{})
	if c := now(n.srv); !c.Online || c.Seen != 0 {
		t.Errorf("while it is there: %+v", c)
	}
	cut()
	n.until("the time that it went away", func() bool { return now(n.srv).Seen >= began })
	was := now(n.srv).Seen
	if c := again(); c.Online || c.Seen != was {
		t.Errorf("after the server starts again: %+v, want %d", c, was)
	}
	_, cut = n.connect("pc", "key", wire.Hello{})
	defer cut()
	if c := now(n.srv); !c.Online || c.Seen != 0 {
		t.Errorf("back again: %+v", c)
	}
	if c := again(); c.Seen != 0 {
		t.Errorf("after a hard stop: %+v", c)
	}
	n.srv.Close()
	if c := again(); c.Seen < was {
		t.Errorf("after a stop in order: %+v", c)
	}
}

// The end of an old connection that comes late does not count for the new one.
func TestAComputerThatConnectsAgainIsThere(t *testing.T) {
	n := newNet(t)
	n.join("pc", "key")
	old, _ := n.connect("pc", "key", wire.Hello{})
	_, cut := n.connect("pc", "key", wire.Hello{})
	defer cut()
	if _, err := io.Copy(io.Discard, old); err != nil {
		t.Fatal(err)
	}
	if got := n.srv.devices.seen(n.srv.state().Computers[0].ID); !got.IsZero() {
		t.Errorf("it is there, and was last there at %v", got)
	}
}

// The page asks for the steps of the session itself, or for those of one subagent.
func TestStepsOfSubagentsApart(t *testing.T) {
	srv, err := New(Options{Dir: t.TempDir(), HostOK: func(string) bool { return true }, Identify: func(*http.Request) (wire.Peer, error) {
		return wire.Peer{ID: "phone", Name: "phone", Owner: "me"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	// Without a port: only what the server answers counts here.
	get := func(path string) (code int, kinds []string, first, last int64) {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		var got struct {
			Events      []wire.Event
			First, Last int64
		}
		json.Unmarshal(w.Body.Bytes(), &got)
		for _, ev := range got.Events {
			kinds = append(kinds, fmt.Sprint(ev.Kind, ev.Seq))
		}
		return w.Code, kinds, got.First, got.Last
	}
	get("/api/me")
	for _, d := range srv.Devices() {
		srv.Approve(d.ID)
	}
	id, _, _ := srv.store.Create(wire.Session{Title: "t", Computer: "pc", Folder: "/x"}, "hi", "me") // 1 and 2
	begin := wire.Event{Kind: wire.Tool, ID: "toolu_1", Tool: wire.Subagent, Text: "Look"}
	evs := []wire.Event{begin} // 3
	for range 100 {            // 4 to 103
		evs = append(evs, wire.Event{Kind: wire.Tool, ID: "in", Parent: "toolu_1", Tool: "Read"})
	}
	srv.store.Append(id, append(evs, wire.Event{Kind: wire.Text, Text: "It looks."}, wire.Event{Kind: wire.Got, ID: "x"})...) // 104, 105
	at := "/api/sessions/" + id + "/events"
	for _, c := range []struct {
		path        string
		n           int
		begins      string
		first, last int64
	}{
		{at, 59, "tool46", 46, 105},
		{at + "?before=46", 44, "user2", 1, 45},
		{at + "?own=1", 3, "user2", 1, 105},
		{at + "?of=toolu_1", 61, "tool3", 44, 105},
		{at + "?of=toolu_1&before=44", 41, "tool3", 1, 105},
		{at + "?of=unknown", 0, "", 1, 105},
	} {
		code, kinds, first, last := get(c.path)
		if code != 200 || len(kinds) != c.n || c.n > 0 && kinds[0] != c.begins || first != c.first || last != c.last {
			t.Errorf("%s: %d, %d steps %v from %d to %d", c.path, code, len(kinds), kinds, first, last)
		}
	}
	if code, _, _, _ := get("/api/sessions/nothere/events?of=toolu_1"); code != 404 {
		t.Errorf("a session that is not there: %d", code)
	}
}

// A page gets a list of steps that became one line with the message that did that: when it reads back,
// and live with the step that begins the turn. Nothing is there any more once that list goes on.
func TestAnOldListComesWithItsMessage(t *testing.T) {
	n, pc := supervisorNet(t)
	id := n.begin(pc, "/w", "c", "big", "")
	keep := func(list ...wire.Task) {
		t.Helper()
		if _, why := n.ask(wire.SupervisorAsk{Session: id, Do: "tasks", Tasks: list}); why != "" {
			t.Fatal(why)
		}
	}
	takes := func(ok bool) {
		t.Helper()
		for _, p := range n.srv.store.Pending(id) {
			n.happen(id, wire.Event{Kind: wire.Got, ID: store.CommandID(p), OK: ok})
		}
	}
	says := func(text string) int64 {
		t.Helper()
		if code := n.do("phone", "", "POST", "/api/sessions/"+id+"/messages", map[string]string{"text": text, "account": "c", "model": "big"}); code >= 300 {
			t.Fatal(code)
		}
		return n.last(id).Seq
	}
	reads := func(query string) map[int64]*wire.ShutList {
		t.Helper()
		resp := n.request(t.Context(), "phone", "", "GET", "/api/sessions/"+id+"/events"+query, nil)
		defer resp.Body.Close()
		var got struct{ Events []wire.Event }
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		out := map[int64]*wire.ShutList{}
		for _, ev := range got.Events {
			if ev.Closes != nil {
				out[ev.Seq] = ev.Closes
			}
		}
		return out
	}
	takes(true)
	keep(wire.Task{Text: "one", State: "done", Note: "it is blue"}, wire.Task{Text: "two", State: "busy"})
	list := *n.session(id).List
	n.happen(id, wire.Event{Kind: wire.Text, Text: "I stop here.", Closes: &wire.ShutList{ID: 1}}, wire.Event{Kind: wire.Done})
	first := says("and now this")
	if got := reads(""); len(got) != 0 {
		t.Errorf("before its turn: %+v", got)
	}
	takes(true)
	began := n.last(id)
	want := &wire.ShutList{ID: list.ID, Tasks: []wire.Task{{Text: "one", State: "done", Note: "it is blue"}, {Text: "two", State: "busy"}}}
	for _, query := range []string{"", "?own=1", fmt.Sprintf("?before=%d", first+1)} {
		if got := reads(query); !reflect.DeepEqual(got, map[int64]*wire.ShutList{first: want}) {
			t.Errorf("read back with %q: %+v", query, got)
		}
	}
	if got := n.srv.forPage(id, []wire.Event{began}); len(got) != 1 || !reflect.DeepEqual(got[0].Closes, want) {
		t.Errorf("live: %+v", got)
	}
	if x := n.session(id); x.List == nil || !x.List.Shut || len(x.Tasks) != 2 {
		t.Errorf("the row: %+v %+v", x.List, x.Tasks)
	}
	keep(wire.Task{Text: "one", State: "done"}, wire.Task{Text: "two", State: "done"})
	if got := reads(""); len(got) != 0 || n.session(id).List.Shut {
		t.Errorf("it went on: %+v", got)
	}
}

// all gives what is in a folder, by name.
func all(t *testing.T, dir string) map[string]string {
	t.Helper()
	walks, err := filetest.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	return walks[len(walks)-1]
}

// Two servers on one folder would write over each other. The second one is refused
// before it reads or repairs anything.
func TestOneServerForOneFolder(t *testing.T) {
	opt := Options{Dir: t.TempDir()}
	s, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, _, err := s.store.Create(wire.Session{Title: "t", Computer: "pc", Folder: "/x"}, "hi", "me")
	if err != nil {
		t.Fatal(err)
	}
	// The first one is halfway a step, and a file came that is not in the list yet.
	path := filepath.Join(opt.Dir, "sessions", id+".jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"kind":"te`)
	f.Close()
	if err := os.WriteFile(filepath.Join(opt.Dir, "files", "coming"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	was := all(t, opt.Dir)
	if _, err := New(opt); !errors.Is(err, store.ErrTaken) {
		t.Errorf("a second server: %v", err)
	}
	if now := all(t, opt.Dir); !maps.Equal(was, now) {
		t.Errorf("the second one changed something: %q, was %q", now, was)
	}
	s.Close()
	again, err := New(opt)
	if err != nil {
		t.Fatalf("after the first one closed: %v", err)
	}
	again.Close()
}

// What cannot be read stays as it is, and says which file it is. The folder is free
// after that, so that a next try can go well.
func TestADamagedFileStaysAsItIs(t *testing.T) {
	for _, name := range []string{"devices.json", "rooms.json", "starts.json", "arrivals.json", "stops.json", "notices.json", "drives.json", "files/list.json", "added/list.json"} {
		dir := t.TempDir()
		s, err := New(Options{Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.store.Create(wire.Session{Title: "t", Computer: "pc", Folder: "/x"}, "hi", "me"); err != nil {
			t.Fatal(err)
		}
		s.Close()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.WriteFile(path, []byte("{ no"), 0o600); err != nil {
			t.Fatal(err)
		}
		was := all(t, dir)
		var bad *Unreadable
		if _, err := New(Options{Dir: dir}); !errors.As(err, &bad) || bad.Name != name {
			t.Errorf("%s: %v", name, err)
		}
		if now := all(t, dir); !maps.Equal(was, now) {
			t.Errorf("%s: something changed", name)
		}
		os.Remove(path)
		if s, err = New(Options{Dir: dir}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(s.store.List()) != 1 {
			t.Errorf("%s: the session is gone", name)
		}
		s.Close()
	}
}

// Close ends the streams and what runs beside the requests. After it nothing gets in,
// so nothing writes in the folder of the next server.
func TestAClosedServerIsDone(t *testing.T) {
	d := newDoor(t)
	d.on(d.pc, allows())
	ended := make(chan struct{})
	r := httptest.NewRequest("GET", "/api/live", nil)
	r.Header.Set("X-Peer", "phone")
	go func() { d.srv.ServeHTTP(httptest.NewRecorder(), r); close(ended) }()
	for end := time.Now().Add(inTime); ; time.Sleep(time.Millisecond) {
		d.srv.mu.Lock()
		n := len(d.srv.watchers)
		d.srv.mu.Unlock()
		if n == 1 {
			break
		} else if time.Now().After(end) {
			t.Fatal("the page does not look")
		}
	}
	d.srv.updates.now = update{ID: "u", Computer: d.pc, Phase: wire.UpdateGathering}
	d.srv.beside(func() { d.srv.watchUpdate("u") })
	d.srv.watchLimits(false)
	d.srv.later(time.Millisecond, func() {})
	closed := make(chan struct{})
	go func() { d.srv.Close(); d.srv.Close(); close(closed) }()
	for what, done := range map[string]chan struct{}{"the page": ended, "the server": closed} {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal(what + " does not end")
		}
	}
	if code, _ := d.call("phone", "GET", "/api/me", nil); code != http.StatusServiceUnavailable {
		t.Errorf("after it: %d", code)
	}
	w := httptest.NewRecorder()
	d.srv.UpdateHandler().ServeHTTP(w, httptest.NewRequest("GET", "/update", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("an update after it: %d", w.Code)
	}
	d.srv.beside(func() { t.Error("something began after it") })
}

// A reply from the conversation of a coordinator is a message in the thread, so who may send one
// there may send this, and nobody else. It gives nobody the right to approve.
func TestWhoMayReplyUnderACoordinator(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	n.join("browser-on-pc", "")
	cmds, _ := n.connect("pc", "key", wire.Hello{Live: []string{}, Accounts: []wire.Account{{ID: "a"}}, Folders: []string{"/x"}, Addrs: []string{"addr-of-browser-on-pc"}})
	begin := func(role, parent string) string {
		id, _, err := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/x", Account: "a", Role: role, Parent: parent}, "go", "me")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	boss := begin(wire.Coordinator, "")
	kid := begin("", boss)
	n.finish(kid, "done")
	send := func(peer, key, text string, via bool) int {
		body := map[string]string{"text": text}
		if via {
			body["via"] = boss
		}
		return n.do(peer, key, "POST", "/api/sessions/"+kid+"/messages", body)
	}
	for _, x := range []struct {
		peer, key string
		want      int
	}{{"phone", "", 204}, {"browser-on-pc", "", 204}, {"pc", "key", 204}, {"pc", "wrong", 403}, {"stranger", "", 403}} {
		last := n.session(kid).Last
		if there := send(x.peer, x.key, "typed there", false); there != x.want {
			t.Fatalf("%s in the thread: %d", x.peer, there)
		}
		if got := send(x.peer, x.key, "from "+x.peer, true); got != x.want {
			t.Errorf("%s: %d, not %d", x.peer, got, x.want)
		}
		if x.want != 204 {
			if n.session(kid).Last != last {
				t.Errorf("%s left something", x.peer)
			}
			continue
		}
		for _, text := range []string{"typed there", "from " + x.peer} {
			if c := command(t, cmds); c.Type != wire.User || c.Session != kid || c.Text != text {
				t.Errorf("%s: the agent gets %+v", x.peer, c)
			}
		}
	}
	n.happen(kid, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "x"})
	if got := send("browser-on-pc", "", "yes, do that", true); got != 204 {
		t.Error(got)
	}
	if got := n.do("browser-on-pc", "", "POST", "/api/sessions/"+kid+"/answer", map[string]any{"id": "q", "ok": true}); got != 403 {
		t.Errorf("it approves with it: %d", got)
	}
	if n.srv.store.Asked(kid, "q").ID == "" {
		t.Error("the reply answered the question")
	}
}
