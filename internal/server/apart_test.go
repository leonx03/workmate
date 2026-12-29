package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// door is a server that opens no port, with a phone, a computer with agents and a browser
// on that computer.
type door struct {
	t   *testing.T
	dir string
	srv *Server
	pc  string
	n   int64
}

func newDoor(t *testing.T) *door {
	d := &door{t: t, dir: t.TempDir()}
	d.open()
	d.join("phone", "")
	d.join("browser", "")
	d.pc = d.join("pc", "key")
	if err := d.srv.devices.addrs(d.pc, []string{"addr-of-browser"}); err != nil {
		t.Fatal(err)
	}
	return d
}

func (d *door) open() {
	d.t.Helper()
	if d.srv != nil {
		d.srv.Close()
	}
	srv, err := New(Options{Dir: d.dir, HostOK: func(string) bool { return true }, Identify: func(r *http.Request) (wire.Peer, error) {
		id := r.Header.Get("X-Peer")
		return wire.Peer{ID: id, Name: id, Owner: "me", Addr: "addr-of-" + id}, nil
	}})
	if err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(srv.Close)
	d.srv = srv
}

func (d *door) call(peer, method, path string, body any) (code int, text string) {
	d.t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, strings.NewReader(string(b)))
	r.Header.Set("X-Peer", peer)
	r.Header.Set("X-Workmate", "1")
	if peer == "pc" || peer == "laptop" {
		r.Header.Set("Authorization", "Bearer key")
	}
	w := httptest.NewRecorder()
	d.srv.ServeHTTP(w, r)
	return w.Code, strings.TrimSpace(w.Body.String())
}

func (d *door) join(peer, key string) string {
	d.t.Helper()
	d.call(peer, "GET", "/api/me", nil)
	for _, x := range d.srv.Devices() {
		if x.Name == peer && x.Waiting && x.Computer == (key != "") {
			if err := d.srv.Approve(x.ID); err != nil {
				d.t.Fatal(err)
			}
			return x.ID
		}
	}
	d.t.Fatal("no waiting device")
	return ""
}

const apartIn = "/home/me/workmate-sessions"

// allows is a computer where a person let c and o work without a folder, and not d.
func allows() wire.Hello {
	models := []wire.Model{{ID: "big"}, {ID: "small"}}
	return wire.Hello{Looks: true, Files: true, Rights: []wire.Folder{}, Apart: &wire.Apart{In: apartIn, Accounts: []string{"c", "o"}},
		Accounts: []wire.Account{{ID: "c", Name: "Seat", Kind: wire.Claude, SignedIn: true, Models: models}, {ID: "d", Name: "Second", Kind: wire.Claude, SignedIn: true, Models: append(models, wire.Model{ID: "rare"})},
			{ID: "o", Name: "Home", Kind: wire.Own, SignedIn: true, Models: []wire.Model{{ID: "qwen"}}}}}
}

// on links the computer, as it says this.
func (d *door) on(id string, h wire.Hello) *link {
	l := &link{id: id, hello: h, out: make(chan wire.Command, 256), stop: make(chan struct{}), heard: time.Now()}
	d.srv.mu.Lock()
	d.srv.computers[id] = l
	d.srv.mu.Unlock()
	return l
}

func (l *link) got() (list []wire.Command) {
	for len(l.out) > 0 {
		list = append(list, <-l.out)
	}
	return list
}

type ask map[string]any

// start is a request for a session without a folder, with these changes.
func (d *door) start(peer string, more ask) (code int, text string) {
	d.t.Helper()
	q := ask{"computer": d.pc, "account": "c", "model": "big", "text": "go", "apart": true}
	for k, v := range more {
		q[k] = v
	}
	return d.call(peer, "POST", "/api/sessions", q)
}

func (d *door) begun(peer string, more ask) wire.Session {
	d.t.Helper()
	code, text := d.start(peer, more)
	var made struct{ ID string }
	if code != 200 || json.Unmarshal([]byte(text), &made) != nil {
		d.t.Fatalf("%s starts one: %d %s", peer, code, text)
	}
	return d.session(made.ID)
}

func (d *door) session(id string) wire.Session {
	d.t.Helper()
	x, err := d.srv.store.Session(id)
	if err != nil {
		d.t.Fatal(err)
	}
	return x
}

// happens is what the app tells of a session.
func (d *door) happens(id string, evs ...wire.Event) {
	d.t.Helper()
	list := []wire.Posted{}
	for _, ev := range evs {
		d.n++
		ev.Src, ev.N = "run", d.n
		list = append(list, wire.Posted{Session: id, Event: ev})
	}
	if code, text := d.call("pc", "POST", "/api/app/events", list); code != 204 {
		d.t.Fatal(code, text)
	}
}

// rests lets the turn of a session end.
func (d *door) rests(id string) {
	d.t.Helper()
	for _, p := range d.srv.store.Pending(id) {
		d.happens(id, wire.Event{Kind: wire.Got, ID: store.CommandID(p)})
	}
	d.happens(id, wire.Event{Kind: wire.Agent, ID: "talk", Account: d.session(id).Account}, wire.Event{Kind: wire.Text, Text: "done"}, wire.Event{Kind: wire.Done})
}

func TestAPersonStartsASessionWithoutAFolder(t *testing.T) {
	d := newDoor(t)
	laptop := d.join("laptop", "key") // another linked computer, with its window
	l := d.on(d.pc, allows())
	other := d.on(laptop, wire.Hello{})
	for _, peer := range []string{"phone", "pc", "laptop"} {
		x := d.begun(peer, ask{"id": "abcdefgh12345678" + peer[:2]})
		if want := apartIn + "/abcdefgh"; !x.Apart || x.Folder != want || x.Place != wire.Direct || x.Role != "" || x.Computer != d.pc || x.Account != "c" {
			t.Errorf("%s started %+v", peer, x)
		}
		if got := l.got(); len(got) != 1 || !got[0].Apart || got[0].Folder != x.Folder || got[0].Place != wire.Direct || got[0].Session != x.ID || got[0].Text != "go" {
			t.Errorf("the computer gets %+v", got)
		}
		d.rests(x.ID)
		if code, text := d.call(peer, "POST", "/api/sessions/"+x.ID+"/messages", ask{"text": "more"}); code != 204 {
			t.Errorf("%s writes in it: %d %s", peer, code, text)
		}
		if got := l.got(); len(got) != 1 || !got[0].Apart || got[0].Folder != x.Folder || got[0].Agent != "talk" {
			t.Errorf("the computer gets %+v", got)
		}
	}
	if len(other.got()) > 0 {
		t.Error("another computer heard of it")
	}
	if x := d.begun("phone", ask{"id": "abc", "place": wire.Direct}); x.Folder != apartIn+"/"+x.ID[:8] || len(x.ID) < 10 {
		t.Errorf("a name that cannot be one: %+v", x)
	}
	h := allows()
	h.Apart.In = `C:\Users\me\workmate-sessions`
	d.on(d.pc, h)
	if x := d.begun("phone", nil); x.Folder != h.Apart.In+`\`+x.ID[:8] {
		t.Errorf("on Windows it works in %s", x.Folder)
	}
	for _, c := range d.srv.state().Computers {
		if c.ID == d.pc && (c.Apart == nil || c.Apart.In != h.Apart.In || !slices.Equal(c.Apart.Accounts, []string{"c", "o"})) || c.ID == laptop && c.Apart != nil {
			t.Errorf("the page hears %+v", c.Apart)
		}
	}
	if b, _ := json.Marshal(d.srv.state()); !strings.Contains(string(b), `"apart":true`) {
		t.Error("the page does not see which sessions these are")
	}
}

// An agent can use a browser on its own computer.
func TestABrowserBesideAnAgentStartsNothingWithoutAFolder(t *testing.T) {
	d := newDoor(t)
	l := d.on(d.pc, allows())
	x := d.begun("phone", nil)
	d.rests(x.ID)
	d.happens(x.ID, wire.Event{Kind: wire.Measured, Context: &wire.Context{Used: 1, Size: 2}})
	l.got()
	before := len(d.srv.store.List())
	if code, text := d.start("browser", nil); code != http.StatusForbidden || !strings.Contains(text, "Workmate window") {
		t.Errorf("it starts one: %d %s", code, text)
	}
	for path, body := range map[string]any{"messages": ask{"text": "x"}, "compact": ask{"text": "x"}, "go-on": nil} {
		if code, text := d.call("browser", "POST", "/api/sessions/"+x.ID+"/"+path, body); code != http.StatusForbidden || !strings.Contains(text, "Workmate window") {
			t.Errorf("%s: %d %s", path, code, text)
		}
	}
	if got := l.got(); len(got) > 0 || len(d.srv.store.List()) != before {
		t.Errorf("the computer gets %+v", got)
	}
	if code, text := d.call("phone", "POST", "/api/sessions/"+x.ID+"/compact", ask{}); code != 204 { // or the test proves nothing
		t.Errorf("a phone: %d %s", code, text)
	}
}

func TestWhyNoSessionStartsWithoutAFolder(t *testing.T) {
	d := newDoor(t)
	hello := func(f func(h *wire.Hello)) *wire.Hello {
		h := allows()
		f(&h)
		return &h
	}
	good := hello(func(*wire.Hello) {})
	x := d.begunOn(*good)
	const notYet = "This is not switched on yet. Without a folder, a session can reach everything on NAME. So it has to be switched on once, on NAME itself: in Workmate there, under Settings."
	const notThis = "This account may not work without a folder on NAME. A person chooses that on NAME itself: in Workmate there, under Settings."
	const none = "no account that may work without a folder on NAME can use this model there"
	around := func(f wire.Folder) *wire.Hello {
		f.Path = "/home/me"
		return hello(func(h *wire.Hello) { h.Rights = []wire.Folder{f} })
	}
	yes := map[string]wire.Rule{"c": rights.Default, "d": rights.Default, "o": rights.Default}
	for _, on := range []string{"this computer", "pc"} { // first it is the only one, and has no name
		if on == "pc" {
			d.join("laptop", "key")
		}
		for what, y := range map[string]struct {
			hello   *wire.Hello
			more    ask
			code    int
			why     string
			message bool // the same for a message in one that is there
		}{
			"a folder":                {good, ask{"folder": "/home/me"}, 400, "works directly on the computer", false},
			"its own folder":          {good, ask{"folder": apartIn + "/abcdefgh", "id": "abcdefgh12345678"}, 400, "works directly on the computer", false},
			"a coordinator":           {good, ask{"role": wire.Coordinator}, 400, "leads no others", false},
			"a manager":               {good, ask{"role": wire.Manager}, 400, "leads no others", false},
			"the sandbox":             {good, ask{"place": wire.Sandbox}, 400, "works directly on the computer", false},
			"no message":              {good, ask{"text": " "}, 400, "the message is empty", false},
			"a computer that is off":  {nil, nil, 409, "NAME is not reachable", true},
			"an older app":            {hello(func(h *wire.Hello) { h.Apart = nil }), nil, 409, "Update Workmate on NAME first.", true},
			"switched off":            {hello(func(h *wire.Hello) { h.Apart.Accounts = nil }), nil, 409, notYet, true},
			"no home folder":          {hello(func(h *wire.Hello) { h.Apart.In = "" }), nil, 409, "NAME does not say where its home folder is", true},
			"an account not chosen":   {good, ask{"account": "d"}, 409, notThis, true},
			"one that is not there":   {good, ask{"account": "nobody"}, 409, notThis, true},
			"no account":              {good, ask{"account": ""}, 409, notThis, false},
			"automatic for that":      {good, ask{"account": "auto:claude", "model": "rare"}, 409, none, false},
			"automatic of a kind":     {good, ask{"account": "auto:openai"}, 409, none, false},
			"never in the home":       {around(wire.Folder{Direct: true, Who: map[string]wire.Rule{"c": {Use: wire.No}, "d": rights.Default}}), nil, 409, none, true},
			"that, and automatic":     {around(wire.Folder{Direct: true, Who: map[string]wire.Rule{"c": {Use: wire.No}, "d": rights.Default}}), ask{"account": "auto:claude"}, 409, none, true},
			"the home in the sandbox": {around(wire.Folder{Sandbox: true, Who: yes}), nil, 409, none, true},
		} {
			t.Run(on+", "+what, func(t *testing.T) {
				var l *link
				if y.hello != nil {
					l = d.on(d.pc, *y.hello)
				} else {
					d.srv.mu.Lock()
					delete(d.srv.computers, d.pc)
					d.srv.mu.Unlock()
				}
				before, why := len(d.srv.store.List()), strings.ReplaceAll(y.why, "NAME", on)
				if code, text := d.start("phone", y.more); code != y.code || !strings.Contains(text, why) {
					t.Errorf("%d %s", code, text)
				}
				if y.message {
					q := ask{"text": "more"}
					if a := y.more["account"]; a != nil {
						q["account"], q["model"] = a, "big"
					}
					if code, text := d.call("phone", "POST", "/api/sessions/"+x.ID+"/messages", q); code != y.code || !strings.Contains(text, why) {
						t.Errorf("a message: %d %s", code, text)
					}
				}
				if len(d.srv.store.List()) != before || d.session(x.ID).State != wire.Idle || l != nil && len(l.got()) > 0 {
					t.Error("something went on")
				}
			})
		}
	}
	d.on(d.pc, *good)
	if code, text := d.call("phone", "POST", "/api/sessions/"+x.ID+"/messages", ask{"text": "more"}); code != 204 {
		t.Errorf("both are right again: %d %s", code, text)
	}
}

// begunOn gives a session that is at rest, on the computer as it says this.
func (d *door) begunOn(h wire.Hello) wire.Session {
	d.t.Helper()
	d.on(d.pc, h)
	x := d.begun("phone", nil)
	d.rests(x.ID)
	return d.session(x.ID)
}

// Automatic takes the account with the most left, and that is often the one that a
// person did not choose for this.
func TestAutomaticStaysWithWhoMayWorkWithoutAFolder(t *testing.T) {
	d := newDoor(t)
	h := allows()
	h.Accounts[0].Limits, h.Accounts[1].Limits = week(90), week(1)
	h.Rights = []wire.Folder{{Path: "/work", Direct: true, Who: map[string]wire.Rule{"c": rights.Default, "d": rights.Default}}}
	d.on(d.pc, h)
	code, text := d.call("phone", "POST", "/api/sessions", ask{"id": "control123", "computer": d.pc, "folder": "/work", "account": "auto:claude", "model": "big", "text": "go"})
	if code != 200 || d.session("control123").Account != "d" {
		t.Fatalf("the test proves nothing: %d %s", code, text)
	}
	x := d.begun("phone", ask{"account": "auto:claude"})
	if x.Account != "c" || !x.Auto {
		t.Errorf("it chose %+v", x)
	}
	d.rests(x.ID)
	if code, text := d.call("phone", "POST", "/api/sessions/"+x.ID+"/messages", ask{"text": "x", "account": "auto:claude", "model": "big"}); code != 204 || d.session(x.ID).Account != "c" {
		t.Errorf("for the next message it chose %s: %d %s", d.session(x.ID).Account, code, text)
	}
	d.rests(x.ID)
	if a, err := d.srv.next(d.srv.linkOf(d.pc), d.session(x.ID), false); err != nil || a == nil || a.ID != "c" {
		t.Errorf("for what no person sends it chose %+v: %v", a, err)
	}

	h.Accounts[0].Limits = week(100) // nothing left
	d.on(d.pc, h)
	d.srv.hitLimit(seat{d.pc, "c"}, "big", "You hit your weekly limit", time.Now())
	if code, text := d.start("phone", ask{"account": "auto:claude"}); code != http.StatusConflict {
		t.Errorf("with nothing left it goes on: %d %s", code, text)
	}
	h.Apart.Accounts = []string{"o"}
	d.on(d.pc, h)
	if code, text := d.start("phone", ask{"account": "auto:claude"}); code != http.StatusConflict {
		t.Errorf("with none of that kind chosen: %d %s", code, text)
	}
	if a, err := d.srv.next(d.srv.linkOf(d.pc), d.session(x.ID), false); a != nil {
		t.Errorf("its account was taken out, and it goes on with %s: %v", a.ID, err)
	}
}

// What it is stays, over a restart of the server, and an app from before this never
// gets anything of it: that would take it for a session in a linked folder.
func TestASessionWithoutAFolderStaysOne(t *testing.T) {
	d := newDoor(t)
	d.on(d.pc, allows())
	x := d.begun("phone", nil)
	d.open()
	if got := d.session(x.ID); !got.Apart || got.Folder != x.Folder || got.Place != wire.Direct {
		t.Fatalf("after a restart it is %+v", got)
	}
	older := allows()
	older.Apart, older.Rights = nil, []wire.Folder{{Path: "/home/me", Direct: true}}
	l := d.on(d.pc, older)
	d.srv.deliver(x.ID, d.srv.store.Pending(x.ID))
	if got := l.got(); len(got) > 0 {
		t.Errorf("an older app gets %+v", got)
	}
	l = d.on(d.pc, allows())
	d.srv.deliver(x.ID, d.srv.store.Pending(x.ID))
	if got := l.got(); len(got) != 1 || !got[0].Apart {
		t.Errorf("once it was updated it gets %+v", got)
	}

	// A page from before this names a folder, and nothing changes for it.
	h := allows()
	h.Rights = []wire.Folder{{Path: "/work", Direct: true, Who: map[string]wire.Rule{"c": rights.Default}}}
	l = d.on(d.pc, h)
	q := ask{"id": "plainplain", "computer": d.pc, "folder": "/work", "account": "c", "model": "big", "text": "go"}
	if code, text := d.call("browser", "POST", "/api/sessions", q); code != 200 || d.session("plainplain").Apart {
		t.Errorf("in a folder: %d %s", code, text)
	}
	if got := l.got(); len(got) != 1 || got[0].Apart || got[0].Folder != "/work" {
		t.Errorf("the computer gets %+v", got)
	}
	if b, _ := json.Marshal(d.session("plainplain")); strings.Contains(string(b), "apart") {
		t.Errorf("a page hears of it: %s", b)
	}
	delete(q, "folder")
	q["id"] = "nofolder123"
	if code, _ := d.call("phone", "POST", "/api/sessions", q); code != 400 {
		t.Errorf("no folder and no mark: %d", code)
	}
}

// No session that leads others starts one, reaches one, or gets into its folder. That
// has to hold too with the home folder linked, because its folder is in there.
func TestNoAgentReachesASessionWithoutAFolder(t *testing.T) {
	for _, linked := range []string{"/home/me", "/work"} {
		for _, role := range []string{wire.Coordinator, wire.Manager} {
			t.Run(linked+" "+role, func(t *testing.T) {
				d := newDoor(t)
				h := allows()
				h.Rights = []wire.Folder{{Path: linked, Direct: true, Sandbox: true, Who: map[string]wire.Rule{"c": rights.Default}}}
				l := d.on(d.pc, h)
				x := d.begun("phone", ask{"text": "SECRET", "id": "abcdefgh12345678"})
				d.rests(x.ID)
				code, text := d.call("phone", "POST", "/api/sessions", ask{"id": "leadleadlead", "computer": d.pc, "folder": linked, "account": "c", "model": "big", "role": role, "text": "lead"})
				if code != 200 {
					t.Fatal(code, text)
				}
				code, text = d.call("phone", "POST", "/api/sessions", ask{"id": "friend12345", "computer": d.pc, "folder": linked, "account": "c", "model": "big", "text": "beside it"})
				if code != 200 {
					t.Fatal(code, text)
				}
				d.rests("friend12345")
				l.got()
				supervise := func(q wire.SupervisorAsk) (int, string) {
					q.Session = "leadleadlead"
					return d.call("pc", "POST", "/api/app/lead", q)
				}
				before := len(d.srv.store.List())
				for _, q := range []wire.SupervisorAsk{
					{Do: "start", Folder: x.Folder, Text: "x"}, {Do: "start", Folder: x.Folder + "/deeper", Text: "x"}, {Do: "start", Folder: strings.ToUpper(x.Folder), Text: "x"},
					{Do: "manage", Folder: x.Folder, Text: "x"}, {Do: "folders", Folder: x.Folder},
					{Do: "send", To: x.ID, Text: "x"}, {Do: "read", To: x.ID}, {Do: "stop", To: x.ID}, {Do: "archive", To: x.ID},
				} {
					if strings.HasPrefix(q.Folder, "/HOME") && linked == "/home/me" && !rights.Within(x.Folder, q.Folder) {
						continue // another folder on this system
					}
					if code, text := supervise(q); code != 400 {
						t.Errorf("%s %s%s: %d %s", q.Do, q.Folder, q.To, code, text)
					}
				}
				for _, do := range []string{"look", "archived"} {
					if code, text := supervise(wire.SupervisorAsk{Do: do}); code != 200 || strings.Contains(text, x.ID) || strings.Contains(text, "SECRET") || strings.Contains(text, "abcdefgh") {
						t.Errorf("%s: %d %s", do, code, text)
					}
				}
				if got := l.got(); len(got) > 0 || len(d.srv.store.List()) != before || d.session(x.ID).Archived {
					t.Errorf("the computer gets %+v", got)
				}
				// It does reach what is beside it, or this proves nothing.
				if code, text := supervise(wire.SupervisorAsk{Do: "send", To: "friend12345", Text: "x"}); code != 200 {
					t.Errorf("a session beside it: %d %s", code, text)
				}
				if code, text := supervise(wire.SupervisorAsk{Do: "start", Folder: linked, Text: "x"}); code != 200 && role != wire.Manager {
					t.Errorf("a new one in its folder: %d %s", code, text)
				}
			})
		}
	}
}

// Its folder is no linked one, also with a linked one around it: nothing is shared with
// it, no other session goes in it, and it does not keep that folder linked.
func TestTheFolderOfASessionWithoutOneIsNotLinked(t *testing.T) {
	d := newDoor(t)
	h := allows()
	h.Rights = []wire.Folder{{Path: "/home/me", Direct: true, Who: map[string]wire.Rule{"c": rights.Default}}}
	d.on(d.pc, h)
	x := d.begun("phone", nil) // at work
	list, may := d.srv.reach(x, d.srv.linkOf(d.pc))
	if list != "" || may("me") || may("me/workmate-sessions/"+x.ID[:8]) {
		t.Errorf("it has shared files: %q", list)
	}
	plain := x
	plain.Apart = false
	if list, _ := d.srv.reach(plain, d.srv.linkOf(d.pc)); list == "" {
		t.Error("the test proves nothing")
	}
	if code, text := d.call("pc", "POST", "/api/app/files?name=x.txt&session="+x.ID, "x"); code != http.StatusForbidden {
		t.Errorf("it shares a file: %d %s", code, text)
	}
	upload := func(folder string) int {
		code, _ := d.call("phone", "POST", "/api/files?name=x.txt&computer="+d.pc+"&folder="+folder, "x")
		return code
	}
	if up, in := upload("/home/me"), upload(x.Folder); up != 200 || in != 400 {
		t.Errorf("a file for the folder around it: %d, and for its own: %d", up, in)
	}
	in := func(folder string) (int, string) {
		return d.call("phone", "POST", "/api/sessions", ask{"computer": d.pc, "folder": folder, "account": "c", "model": "big", "text": "go"})
	}
	for _, folder := range []string{x.Folder, x.Folder + "/deeper"} {
		if code, text := in(folder); code != 400 || !strings.Contains(text, "belongs to a session without a linked folder") {
			t.Errorf("another session in %s: %d %s", folder, code, text)
		}
	}
	if code, text := in("/home/me/else"); code != 200 {
		t.Errorf("next to it: %d %s", code, text)
	}
	for _, y := range d.srv.store.List() {
		if y.ID != x.ID {
			d.rests(y.ID)
		}
	}
	if code, text := d.call("phone", "POST", "/api/folders", ask{"computer": d.pc, "folder": "/home/me", "what": wire.Link, "to": wire.No}); code != 204 {
		t.Errorf("it keeps the folder around it linked: %d %s", code, text)
	}
	h.Rights = append(h.Rights, wire.Folder{Path: x.Folder, Direct: true, Who: map[string]wire.Rule{"c": rights.Default}})
	d.on(d.pc, h)
	if code, text := in(x.Folder); code != 200 {
		t.Errorf("a person linked it by itself: %d %s", code, text)
	}
}

// The folder of a deleted session can stay, and the page has to know where, also while
// that computer is off.
func TestWhichFoldersStay(t *testing.T) {
	d := newDoor(t)
	d.on(d.pc, allows())
	x := d.begunOn(allows())
	l := d.srv.linkOf(d.pc)
	l.got()
	if code, text := d.call("phone", "DELETE", "/api/sessions/"+x.ID, nil); code != 204 {
		t.Fatal(code, text)
	}
	if got := l.got(); len(got) != 1 || got[0].Type != wire.Forget {
		t.Errorf("the computer gets %+v", got)
	}
	left := func() []string {
		for _, c := range d.srv.state().Computers {
			if c.ID == d.pc {
				return c.Left
			}
		}
		return nil
	}
	tell := func(peer string, list ...string) int {
		code, _ := d.call(peer, "POST", "/api/app/left", append([]string{}, list...))
		return code
	}
	if code := tell("phone", "/x"); code != http.StatusForbidden || left() != nil {
		t.Errorf("a phone says it: %d", code)
	}
	if code := tell("pc", x.Folder); code != 204 || !slices.Equal(left(), []string{x.Folder}) {
		t.Errorf("%d, the page hears %q", code, left())
	}
	d.open()
	if !slices.Equal(left(), []string{x.Folder}) {
		t.Errorf("after a restart, with the computer off: %q", left())
	}
	if tell("pc"); len(left()) != 0 {
		t.Errorf("it was cleared away: %q", left())
	}
	if text := fmt.Sprint(d.srv.state().Computers); strings.Contains(text, x.Folder) {
		t.Error("something still names it")
	}
}
