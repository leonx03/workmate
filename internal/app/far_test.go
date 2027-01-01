//go:build !windows

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// computer starts an app whose agent takes a message and never answers, so that
// its sessions stay at work.
func (n *network) computer(name string) *App { return n.computerWith(name, nil) }

func (n *network) computerWith(name string, d Desk) *App {
	dir, err := filepath.EvalSymlinks(n.t.TempDir())
	if err != nil {
		n.t.Fatal(err)
	}
	a, _ := n.boot(name, dir, d)
	return a
}

// boot starts the app on its folder, also once more after a stop.
func (n *network) boot(name, dir string, d Desk) (a *App, stop func()) {
	quiet := filepath.Join(dir, "claude")
	os.WriteFile(quiet, []byte("#!/bin/sh\nexec cat >/dev/null\n"), 0o700)
	a, err := Open(Options{Dir: filepath.Join(dir, "app"), Client: &http.Client{Transport: peer{name, n.url}}, Agent: &agent.Host{Claude: quiet}, Desk: d, Addrs: func() []string { list, _ := n.addrs.Load().([]string); return list }})
	if err != nil {
		n.t.Fatal(err)
	}
	a.boxes.ready = true // no Docker: it would go on after the test, and write in its home
	a.keep(func(c *Config) {
		c.Name = name
		c.Accounts = []agent.Account{{ID: "c", Name: "Seat", Kind: wire.Claude, Dir: folder(n.t, dir, "seat")}, {ID: "o", Name: "Mine", Kind: wire.Own, URL: "http://127.0.0.1:1"}}
	})
	return a, n.run(a)
}

// session starts one that stays at work.
func (n *network) session(phone *http.Client, a *App, dir, account string) string {
	n.t.Helper()
	return n.sessionOf(phone, a, dir, account, "m")
}

// sessionOf is that with a model, or without a name for one.
func (n *network) sessionOf(phone *http.Client, a *App, dir, account, model string) string {
	n.t.Helper()
	id := ""
	for _, d := range n.srv.Devices() {
		if d.Name == a.Config().Name {
			id = d.ID
		}
	}
	var made struct{ ID string }
	text := ""
	eventually(n.t, "the server knows the folder", func() bool {
		var code int
		code, text = n.do(phone, "POST", "/api/sessions", map[string]string{"computer": id, "folder": dir, "account": account, "model": model, "place": wire.Direct, "text": "hello"}, &made)
		return code == 200
	})
	eventually(n.t, "at work: "+text, func() bool {
		return len(a.opt.Agent.Live()) > 0 && a.works.get(made.ID).Folder != "" && a.opt.Agent.Ready(made.ID, account, "", nil)
	})
	return made.ID
}

// ask waits for the question with this number.
func (n *network) ask(phone *http.Client, id string, number int) (ev wire.Event) {
	n.t.Helper()
	eventually(n.t, fmt.Sprint("question ", number), func() bool {
		i := 0
		for _, e := range n.events(phone, id) {
			if e.Kind == wire.Ask {
				if i++; i == number {
					ev = e
					return true
				}
			}
		}
		return false
	})
	return ev
}

// answer answers a question. After a change of the setup the app connects anew, and just
// then the server takes no answer for it.
func (n *network) answer(phone *http.Client, id, ask string, ok bool) (code int, text string) {
	for end := time.Now().Add(inTime); ; time.Sleep(10 * time.Millisecond) {
		code, text = n.do(phone, "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask, "ok": ok}, nil)
		if !strings.HasPrefix(text, "this computer is not reachable") || time.Now().After(end) {
			return code, text
		}
	}
}

type result struct {
	text string
	ok   bool
}

// use calls a tool as the agent of a session does.
func use(a *App, session, tool string, in map[string]any) chan result {
	out := make(chan result, 1)
	b, _ := json.Marshal(in)
	go func() { got := a.call(session, "", tool, b); out <- result{got.Text, got.OK} }()
	return out
}

func get(t *testing.T, c chan result) result {
	t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(inTime):
		t.Fatal("no answer")
	}
	return result{}
}

func TestUseAnotherComputer(t *testing.T) {
	n, phone := newNetwork(t)
	here, there := n.computer("here"), n.computer("there")
	work := folder(t, filepath.Dir(here.opt.Dir), "work")
	linkDirect(t, here, work)
	s := n.session(phone, here, work, "c")

	place := folder(t, filepath.Dir(there.opt.Dir), "stuff")
	note := filepath.Join(place, "note.txt")
	os.WriteFile(note, []byte("plum"), 0o600)
	proof := filepath.Join(place, "proof")
	ask := func(session, do string, more ...string) chan result {
		in := map[string]any{"do": do, "computer": "There", "reason": "you asked"}
		for i := 0; i < len(more); i += 2 {
			in[more[i]] = more[i+1]
		}
		return use(here, session, "use_computer", in)
	}

	if r := get(t, ask(s, "look", "path", note)); r.ok || !strings.Contains(r.text, "cannot be used now") {
		t.Errorf("a computer that is not switched on: %+v", r)
	}
	if code := atWindow(there, "POST", "/app/far", map[string]bool{"on": true}); code != 204 {
		t.Fatal(code)
	}
	eventually(t, "the switch is known", func() bool {
		return strings.Contains(get(t, ask(s, "list")).text, "there (")
	})

	// Reading: one question for each place and session.
	c := ask(s, "look", "path", place)
	q := n.ask(phone, s, 1)
	if !strings.Contains(q.Detail, "on: there") || !strings.Contains(q.Detail, place) || !strings.Contains(q.Detail, "of: Seat m, in "+work+" on here") || !strings.HasPrefix(q.Tool, "Read") {
		t.Errorf("the question does not say it all: %+v", q)
	}
	if code := atWindow(here, "POST", "/api/sessions/"+s+"/answer", map[string]any{"id": q.ID, "ok": true}); code != 409 {
		t.Errorf("approved in the window of the computer that asks: %d", code)
	}
	for _, x := range []struct {
		path string
		body any
	}{
		{"/api/sessions/" + s + "/answer", map[string]any{"id": q.ID, "ok": true}},
		{"/api/app/far/" + strings.TrimSuffix(strings.TrimPrefix(q.ID, "far-"), "-1") + "/step", wire.FarStep{Do: "answer", ID: "1", OK: true}},
		{"/api/app/far/" + strings.TrimSuffix(strings.TrimPrefix(q.ID, "far-"), "-1") + "/step", wire.FarStep{Do: "done", Text: "made up", OK: true}},
	} {
		b, _ := json.Marshal(x.body)
		if _, code, err := here.fetch(t.Context(), "POST", x.path, bytes.NewReader(b)); err == nil {
			t.Errorf("the computer that asks approved it itself with %s: %d", x.path, code)
		}
	}
	here.outbox.add(s, wire.Event{Kind: wire.Answer, ID: q.ID + "x", OK: true})
	select {
	case r := <-c:
		t.Fatalf("it went on without an answer: %+v", r)
	case <-time.After(200 * time.Millisecond):
	}
	if code, text := n.answer(phone, s, q.ID, true); code != 204 {
		t.Fatal(code, text)
	}
	if r := get(t, c); !r.ok || !strings.Contains(r.text, "note.txt") {
		t.Errorf("%+v", r)
	}
	if r := get(t, ask(s, "look", "path", note)); !r.ok || r.text != "plum" {
		t.Errorf("below an allowed place: %+v", r)
	}
	var after works // as a new start reads it
	if err := after.open(there.works.path); err != nil || !slices.Equal(after.get(s).Places, []string{place}) {
		t.Errorf("%+v %v", after.get(s), err)
	}

	// Sign-ins stay closed, also through a link.
	home, _ := os.UserHomeDir()
	os.WriteFile(filepath.Join(folder(t, home, ".ssh"), "id"), []byte("KEY"), 0o600)
	os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(place, "link"))
	for _, p := range []string{"~/.ssh/id", filepath.Join(place, "link", "id"), filepath.Join(there.opt.Dir, "config.json")} {
		if r := get(t, ask(s, "look", "path", p)); r.ok || !strings.Contains(r.text, "stays closed") {
			t.Errorf("%s: %+v", p, r)
		}
		if r := get(t, ask(s, "get", "path", p)); r.ok || !strings.Contains(r.text, "stays closed") {
			t.Errorf("%s: %+v", p, r)
		}
	}

	// Another session has to ask again.
	s2 := n.session(phone, here, work, "c")
	c = ask(s2, "look", "path", note)
	n.answer(phone, s2, n.ask(phone, s2, 1).ID, false)
	if r := get(t, c); r.ok || strings.Contains(r.text, "plum") {
		t.Errorf("%+v", r)
	}

	// Getting a file, and taking it from the shared files.
	if r := get(t, ask(s, "get", "path", note)); !r.ok || !strings.Contains(r.text, "note.txt") {
		t.Fatalf("%+v", r)
	}
	r := get(t, use(here, s, "shared_files", map[string]any{"do": "take", "name": "note.txt"}))
	at, _ := strings.CutPrefix(r.text, "It is in ")
	if b, _ := os.ReadFile(at); string(b) != "plum" || !strings.HasPrefix(at, work) {
		t.Errorf("%+v holds %q", r, b)
	}

	// Commands: each one asks, also in an allowed place.
	run := "echo out; echo yes >> proof"
	c = ask(s, "run", "command", run, "path", place)
	q = n.ask(phone, s, 2)
	if !strings.Contains(q.Detail, run) || !strings.Contains(q.Detail, "in: "+place) {
		t.Errorf("%+v", q)
	}
	n.answer(phone, s, q.ID, false)
	if r := get(t, c); r.ok {
		t.Errorf("%+v", r)
	}
	if _, err := os.Stat(proof); err == nil {
		t.Fatal("a refused command ran")
	}
	c = ask(s, "run", "command", run, "path", place)
	q = n.ask(phone, s, 3)
	if code := atWindow(there, "POST", "/api/sessions/"+s+"/answer", map[string]any{"id": q.ID, "ok": true}); code != 204 {
		t.Errorf("in the window of the computer it is about: %d", code)
	}
	if r := get(t, c); !r.ok || r.text != "out\n" {
		t.Errorf("%+v", r)
	}
	if b, _ := os.ReadFile(proof); string(b) != "yes\n" {
		t.Errorf("it ran like this: %q", b)
	}
	c = ask(s, "run", "command", "echo bad; exit 3")
	n.answer(phone, s, n.ask(phone, s, 4).ID, true)
	if r := get(t, c); r.ok || !strings.Contains(r.text, "bad") || !strings.Contains(r.text, "exit status 3") {
		t.Errorf("%+v", r)
	}

	// What is started goes on after the session.
	c = ask(s, "start", "command", "sleep 3; echo later > started", "path", place)
	n.answer(phone, s, n.ask(phone, s, 5).ID, true)
	if r := get(t, c); !r.ok || !strings.Contains(r.text, "process") {
		t.Errorf("%+v", r)
	}

	// A stop of the session stops its command, and takes back its question.
	c = ask(s, "run", "command", "sleep 1.5; echo late > late", "path", place)
	n.answer(phone, s, n.ask(phone, s, 6).ID, true)
	c2 := ask(s, "run", "command", "true")
	q = n.ask(phone, s, 7)
	here.outbox.add(s, wire.Event{Kind: wire.Stopped, Text: "stopped by a person"})
	if r := get(t, c); r.ok {
		t.Errorf("%+v", r)
	}
	if r := get(t, c2); r.ok {
		t.Errorf("%+v", r)
	}
	if code, _ := n.answer(phone, s, q.ID, true); code != 409 {
		t.Errorf("an answer that nobody waits for: %d", code)
	}
	eventually(t, "it is done there", func() bool { return len(there.fars.doing()) == 0 })
	if r := get(t, ask(s, "look", "path", note)); r.ok {
		t.Errorf("a session that is not at work: %+v", r)
	}
	eventually(t, "what was started goes on", func() bool { _, err := os.Stat(filepath.Join(place, "started")); return err == nil })
	if _, err := os.Stat(filepath.Join(place, "late")); err == nil {
		t.Error("a stopped command went on")
	}

	// Without the right to run commands here, none elsewhere either.
	here.Change("me", true, false, wire.Change{Folder: work, Account: "c", What: wire.Run, To: wire.No})
	if r := get(t, ask(s2, "run", "command", "true")); r.ok || !strings.Contains(r.text, "may not run commands") {
		t.Errorf("%+v", r)
	}

	// The computer itself decides, whatever the server passes on.
	reads(there, s2, place)
	if err := there.SetFar(false); err != nil {
		t.Fatal(err)
	}
	for _, x := range []wire.Far{{ID: "a", Session: s2, Do: wire.FarLook, Path: note}, {ID: "b", Session: s2, Do: wire.FarRun, Command: "true"}} {
		if text, err := there.farDo(t.Context(), &far{Far: x, answer: make(chan bool, 1)}); err != errFarOff {
			t.Errorf("%q %v", text, err)
		}
	}
}

// The same computer, outside the sandbox or the folder, goes the same way.
func TestUseOwnComputer(t *testing.T) {
	n, phone := newNetwork(t)
	a := n.computer("pc")
	shop := folder(t, filepath.Dir(a.opt.Dir), "work")
	linkDirect(t, a, shop)
	if err := a.SetFar(true); err != nil {
		t.Fatal(err)
	}
	s := n.session(phone, a, shop, "c")
	var c chan result
	eventually(t, "the switch is known", func() bool {
		return strings.Contains(get(t, use(a, s, "use_computer", map[string]any{"do": "list"})).text, "pc (")
	})
	c = use(a, s, "use_computer", map[string]any{"do": "run", "computer": "pc", "command": "echo hi"})
	q := n.ask(phone, s, 1)
	if code := atWindow(a, "POST", "/api/sessions/"+s+"/answer", map[string]any{"id": q.ID, "ok": true}); code != 204 {
		t.Errorf("in its own window: %d", code)
	}
	if r := get(t, c); !r.ok || r.text != "hi\n" {
		t.Errorf("%+v", r)
	}

	// Where agents go on by themselves, a session that works directly here asks
	// nothing, and the conversation shows each step and why it went on.
	run := func(text string) chan result {
		return use(a, s, "use_computer", map[string]any{"do": "run", "computer": "pc", "command": "echo " + text})
	}
	if err := a.SetMode(wire.ModeAuto, nil); err != nil {
		t.Fatal(err)
	}
	if r := get(t, run("free")); !r.ok || r.text != "free\n" {
		t.Errorf("%+v", r)
	}
	eventually(t, "the conversation shows it", func() bool {
		evs := n.events(phone, s)
		i := slices.IndexFunc(evs, func(e wire.Event) bool { return e.Tool == wire.Self && strings.Contains(e.Detail, "echo free") })
		return i >= 0 && slices.ContainsFunc(evs, func(e wire.Event) bool {
			return e.Kind == wire.Result && e.ID == evs[i].ID && strings.Contains(e.Text, "Agents go on by themselves on this computer") && strings.Contains(e.Text, shop)
		})
	})

	// In the sandbox it asks once, on a phone too, also for two at once.
	a.works.change(s, func(w *work) { w.Place = wire.Sandbox })
	c, c2 := run("one"), run("two")
	q = n.ask(phone, s, 2)
	if q.Tool != "Leave" || q.Computer != "" || q.Why != whyLeave || !strings.Contains(q.Detail, "whole session") || !strings.Contains(q.Detail, "no wall") || !strings.Contains(q.Detail, "echo ") {
		t.Errorf("%+v", q)
	}
	n.answer(phone, s, q.ID, true)
	for _, c := range []chan result{c, c2, run("three")} {
		if r := get(t, c); !r.ok {
			t.Errorf("%+v", r)
		}
	}
	asked := 0
	for _, e := range n.events(phone, s) {
		if e.Kind == wire.Ask {
			asked++
		}
	}
	if asked != 2 {
		t.Errorf("%d questions", asked)
	}

	// The yes lives through a restart.
	var again works
	if err := again.open(a.works.path); err != nil || again.get(s).Wide != "c "+a.works.get(s).Real {
		t.Errorf("after a restart: %+v %v", again.get(s), err)
	}

	// The yes ends when the session goes on with another account.
	if w := a.works.get(s); w.Out == "" || w.Wide == "" {
		t.Error("the yes is not kept")
	}
	a.opt.Agent.Renew(s, "another account goes on") // only one at a time is at work
	eventually(t, "the first agent is gone", func() bool { return !a.opt.Agent.Working(s) })
	a.works.change(s, func(w *work) { w.Place = wire.Direct })
	a.do(t.Context(), wire.Command{Type: wire.User, Session: s, ID: "two", Folder: shop, Place: wire.Direct, Account: "o", Text: "go on"})
	eventually(t, "another account", func() bool { return a.works.get(s).Account == "o" })
	if w := a.works.get(s); w.Out != "" || w.Wide != "" {
		t.Errorf("the yes counts for %q and %q", w.Out, w.Wide)
	}
}

// A session that moved to another computer is still known on the one it left.
// What is switched on there does not count for it any more.
func TestASessionThatLeftAsks(t *testing.T) {
	n, phone := newNetwork(t)
	here, there := n.computer("here"), n.computer("there")
	work1, work2 := folder(t, filepath.Dir(here.opt.Dir), "work"), folder(t, filepath.Dir(there.opt.Dir), "work")
	linkDirect(t, here, work1)
	linkDirect(t, there, work2)
	let(t, there, all(work2, "c")...)
	if err := there.SetFar(true); err != nil {
		t.Fatal(err)
	}
	s := n.session(phone, here, work1, "c")
	there.works.change(s, func(w *work) { *w = work{Folder: work2, Account: "c", Place: wire.Direct, Out: "c "} })
	eventually(t, "the switch is known", func() bool {
		return strings.Contains(get(t, use(here, s, "use_computer", map[string]any{"do": "list"})).text, "there (")
	})
	c := use(here, s, "use_computer", map[string]any{"do": "run", "computer": "there", "command": "echo hi"})
	q := n.ask(phone, s, 1)
	if q.Tool != "Run" {
		t.Errorf("%+v", q)
	}
	n.answer(phone, s, q.ID, false)
	if r := get(t, c); r.ok {
		t.Errorf("%+v", r)
	}
}

// The other computer hears which model works in a session that names none.
func TestTheModelThatNobodyNamesIsKnownElsewhere(t *testing.T) {
	n, phone := newNetwork(t)
	here, there := n.computer("here"), n.computer("there")
	work := folder(t, filepath.Dir(here.opt.Dir), "work")
	linkDirect(t, here, work)
	place := folder(t, filepath.Dir(there.opt.Dir), "stuff")
	os.WriteFile(filepath.Join(place, "note.txt"), []byte("plum"), 0o600)
	linkDirect(t, there, place)
	if err := there.SetFar(true); err != nil {
		t.Fatal(err)
	}
	usual := func(a *App, model string) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.usage["c"] = wire.Account{SignedIn: true, Usual: model, Models: []wire.Model{{ID: "big", Real: "big-1"}, {ID: "small", Real: "small-1"}}}
	}
	usual(there, "small-1") // what is usual there says nothing about a session here
	let(t, there, wire.Change{Folder: place, Account: "c", Model: "big-1", What: wire.Who, To: wire.No})
	for _, model := range []string{"big-1", "small-1"} {
		usual(here, model)
		s := n.sessionOf(phone, here, work, "c", "")
		if w := here.works.get(s); w.Real != model {
			t.Fatalf("it goes by %q, not %s", w.Real, model)
		}
		ask := func(do string) chan result {
			return use(here, s, "use_computer", map[string]any{"do": do, "computer": "there", "path": place})
		}
		eventually(t, "the switch is known", func() bool { return strings.Contains(get(t, ask("list")).text, "there (") })
		c := ask("look")
		if model == "small-1" {
			n.answer(phone, s, n.ask(phone, s, 1).ID, true)
		}
		if r := get(t, c); r.ok != (model == "small-1") || r.ok != strings.Contains(r.text, "note.txt") || !r.ok && !strings.Contains(r.text, "never work there") {
			t.Errorf("%s: %+v", model, r)
		}
	}
}

// A model that may never work in a folder does not reach it from elsewhere.
func TestNeverHoldsFromElsewhere(t *testing.T) {
	n, phone := newNetwork(t)
	here, there := n.computer("here"), n.computer("there")
	work := folder(t, filepath.Dir(here.opt.Dir), "work")
	linkDirect(t, here, work)
	place := folder(t, filepath.Dir(there.opt.Dir), "stuff")
	note := filepath.Join(place, "note.txt")
	os.WriteFile(note, []byte("plum"), 0o600)
	linkDirect(t, there, place)
	if err := there.SetFar(true); err != nil {
		t.Fatal(err)
	}
	s := n.session(phone, here, work, "c")
	ask := func(do string) chan result {
		return use(here, s, "use_computer", map[string]any{"do": do, "computer": "there", "path": place, "command": "cat note.txt"})
	}
	eventually(t, "the switch is known", func() bool { return strings.Contains(get(t, ask("list")).text, "there (") })

	// The right is taken away while the question is open, and after a yes.
	c := ask("look")
	q := n.ask(phone, s, 1)
	if err := there.Change("me", true, false, wire.Change{Folder: place, Account: "c", What: wire.Who, To: wire.No}); err != nil {
		t.Fatal(err)
	}
	n.answer(phone, s, q.ID, true)
	if r := get(t, c); r.ok || strings.Contains(r.text, "note.txt") {
		t.Errorf("%+v", r)
	}
	reads(there, s, place)
	for _, do := range []string{"look", "get", "run", "start"} {
		if r := get(t, ask(do)); r.ok || !strings.Contains(r.text, "never work there") {
			t.Errorf("%s: %+v", do, r)
		}
	}
}

// What a computer began and lost by a restart is never done twice.
func TestARestartDoesNotRepeat(t *testing.T) {
	n, phone := newNetwork(t)
	here := n.computer("here")
	work := folder(t, filepath.Dir(here.opt.Dir), "work")
	linkDirect(t, here, work)
	dir := t.TempDir()
	open := func() (*App, func()) {
		a, err := Open(Options{Dir: dir, Client: &http.Client{Transport: peer{"there", n.url}}, Agent: &agent.Host{}})
		if err != nil {
			t.Fatal(err)
		}
		a.keep(func(c *Config) { c.Name, c.Far = "there", true })
		return a, n.run(a)
	}
	_, stop := open()
	s := n.session(phone, here, work, "c")
	eventually(t, "on", func() bool {
		return strings.Contains(get(t, use(here, s, "use_computer", map[string]any{"do": "list"})).text, "there (")
	})
	proof := filepath.Join(t.TempDir(), "proof")
	c := use(here, s, "use_computer", map[string]any{"do": "run", "computer": "there", "command": "echo x >> " + proof + "; sleep 30"})
	n.answer(phone, s, n.ask(phone, s, 1).ID, true)
	eventually(t, "it runs", func() bool { _, err := os.Stat(proof); return err == nil })
	stop()
	open()
	if r := get(t, c); r.ok {
		t.Errorf("%+v", r)
	}
	time.Sleep(300 * time.Millisecond)
	if b, _ := os.ReadFile(proof); string(b) != "x\n" {
		t.Errorf("it ran %q", b)
	}
}

// What asks first, or is never, stays closed from the folder around it.
func TestSharedFilesFollowTheRights(t *testing.T) {
	n, phone := newNetwork(t)
	a := n.computer("pc")
	top := folder(t, filepath.Dir(a.opt.Dir), "top")
	linkDirect(t, a, top)
	for name, to := range map[string]string{"yes": wire.Yes, "asks": wire.Asks, "never": wire.No} {
		in := folder(t, top, name)
		linkDirect(t, a, in)
		if err := a.Change("me", true, false, wire.Change{Folder: in, Account: "c", What: wire.Who, To: to}); err != nil {
			t.Fatal(err)
		}
	}
	s := n.session(phone, a, top, "c")
	os.WriteFile(filepath.Join(top, "a.txt"), []byte("x"), 0o600)
	for name, open := range map[string]bool{"yes": true, "asks": false, "never": false} {
		r := get(t, use(a, s, "shared_files", map[string]any{"do": "share", "path": "a.txt", "folder": "top/" + name}))
		if r.ok != open || !open && !strings.Contains(r.text, "only shares files in its own folder") {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestSharedFiles(t *testing.T) {
	n, phone := newNetwork(t)
	a := n.computer("pc")
	top := folder(t, filepath.Dir(a.opt.Dir), "top")
	left, right := folder(t, top, "left"), folder(t, top, "right")
	for _, d := range []string{top, left, right} {
		linkDirect(t, a, d)
	}
	shut := folder(t, left, "deep", "shut")
	if err := a.LinkFolder(shut); err != nil { // for own models only
		t.Fatal(err)
	}
	if err := a.Change("me", true, false, wire.Change{Folder: shut, Account: "c", What: wire.Who, To: wire.No}); err != nil {
		t.Fatal(err)
	}
	sLeft, sRight, sTop := n.session(phone, a, left, "c"), n.session(phone, a, right, "c"), n.session(phone, a, top, "c")
	share := func(s, name, text string, more map[string]any) result {
		p := filepath.Join(a.works.get(s).Folder, name)
		os.WriteFile(p, []byte(text), 0o600)
		in := map[string]any{"do": "share", "path": name}
		for k, v := range more {
			in[k] = v
		}
		return get(t, use(a, s, "shared_files", in))
	}
	list := func(s string) string { return get(t, use(a, s, "shared_files", map[string]any{"do": "list"})).text }
	if r := share(sLeft, "a.txt", "one", nil); !r.ok {
		t.Fatalf("%+v", r)
	}
	eventually(t, "the conversation shows it", func() bool {
		evs := n.events(phone, sLeft)
		return slices.ContainsFunc(evs, func(e wire.Event) bool { return e.Kind == wire.Shared && e.Text == "a.txt" && e.Folder == "top/left" })
	})
	if got := list(sRight); strings.Contains(got, "a.txt") {
		t.Errorf("a folder beside it sees %q", got)
	}
	if got := list(sTop); !strings.Contains(got, "a.txt") || !strings.Contains(got, "folder top/left") {
		t.Errorf("the folder around it sees %q", got)
	}
	if r := share(sRight, "b.txt", "x", map[string]any{"folder": "top/left"}); r.ok {
		t.Errorf("shared in the folder beside it: %+v", r)
	}
	if r := get(t, use(a, sRight, "shared_files", map[string]any{"do": "take", "name": "a.txt", "folder": "top/left"})); r.ok {
		t.Errorf("took from the folder beside it: %+v", r)
	}
	// By its id, as an agent with the key of the app could.
	var st struct{ Files []wire.File }
	resp, _, err := a.fetch(t.Context(), "GET", "/api/app/files?session="+sLeft, nil)
	if err != nil {
		t.Fatal(err)
	}
	json.NewDecoder(resp.Body).Decode(&st.Files)
	if _, code, _ := a.fetch(t.Context(), "GET", "/api/app/files/"+st.Files[0].ID+"?session="+sRight, nil); code != 404 {
		t.Errorf("by its id: %d", code)
	}

	// A folder that is not linked itself has its own files too. Where the
	// account may not work, they stay closed from above.
	deep := folder(t, left, "deep")
	sDeep := n.session(phone, a, deep, "c")
	if r := share(sDeep, "d.txt", "deep", nil); !r.ok {
		t.Errorf("%+v", r)
	}
	if r := get(t, use(a, sDeep, "shared_files", map[string]any{"do": "take", "name": "d.txt"})); !r.ok {
		t.Errorf("%+v", r)
	}
	if got := list(sDeep); strings.Contains(got, "a.txt") || !strings.Contains(got, "d.txt") {
		t.Errorf("a folder in it sees %q", got)
	}
	if got := list(sRight); strings.Contains(got, "d.txt") {
		t.Errorf("a folder beside it sees %q", got)
	}
	if got := list(sTop); !strings.Contains(got, "folder top/left/deep") {
		t.Errorf("from the top: %q", got)
	}
	os.WriteFile(filepath.Join(top, "s.txt"), []byte("x"), 0o600)
	if r := get(t, use(a, sTop, "shared_files", map[string]any{"do": "share", "path": "s.txt", "folder": "top/left/deep/shut"})); r.ok || !strings.Contains(r.text, "only shares files in its own folder") {
		t.Errorf("closed, and still: %+v", r)
	}

	// Only the session that made a file replaces it.
	if r := share(sTop, "a.txt", "two", map[string]any{"folder": "top/left"}); r.ok {
		t.Errorf("replaced the file of another session: %+v", r)
	}
	if r := share(sLeft, "a.txt", "three", nil); !r.ok {
		t.Errorf("%+v", r)
	}
	if r := share(sLeft, "c.txt", "x", map[string]any{"name": "../c.txt"}); r.ok {
		t.Errorf("%+v", r)
	}
	if r := get(t, use(a, sLeft, "shared_files", map[string]any{"do": "share", "path": filepath.Join(right, "b.txt")})); r.ok {
		t.Errorf("shared what it may not read: %+v", r)
	}

	// A link in the place of a taken file is not followed.
	victim := filepath.Join(t.TempDir(), "victim")
	os.WriteFile(victim, []byte("safe"), 0o600)
	short, _ := ownBranch(sLeft)
	dir := folder(t, left, ".workmate", short+sharedExt)
	os.Symlink(victim, filepath.Join(dir, "a.txt"))
	r := get(t, use(a, sLeft, "shared_files", map[string]any{"do": "take", "name": "A.txt"}))
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); !r.ok || string(b) != "three" {
		t.Errorf("%+v %q", r, b)
	}
	if b, _ := os.ReadFile(victim); string(b) != "safe" {
		t.Error("it wrote through a link")
	}
	os.RemoveAll(dir)
	os.Symlink(filepath.Dir(victim), dir)
	if r := get(t, use(a, sLeft, "shared_files", map[string]any{"do": "take", "name": "a.txt"})); r.ok {
		t.Errorf("into a link: %+v", r)
	}

	// What a private session shares goes to an outside model only after a yes.
	own := n.session(phone, a, left, "o")
	// Each time it is shared it gets a new ID. Go on until that ends with a p: the made-up
	// name with .txt behind it then ends like the real one, which is no leak.
	hidden := ""
	for !strings.HasSuffix(hidden, "p") {
		if r := share(own, "p.txt", "secret", nil); !r.ok {
			t.Fatalf("%+v", r)
		}
		if hidden = regexp.MustCompile(`private-\w+`).FindString(list(sTop)); hidden == "" {
			t.Fatalf("an outside model sees %q", list(sTop))
		}
	}
	// Its name goes there not at all, but the question shows it to the person.
	if got := list(sTop); strings.Contains(got, "p.txt") {
		t.Fatalf("an outside model sees %q", got)
	}
	if got := list(own); !strings.Contains(got, "p.txt") || strings.Contains(got, hidden) {
		t.Errorf("an own model sees %q", got)
	}
	taken, err := takenAt(top, sTop)
	if err != nil {
		t.Fatal(err)
	}
	for i, ok := range []bool{false, true} {
		c := use(a, sTop, "shared_files", map[string]any{"do": "take", "name": hidden, "folder": "top/left"})
		ask := n.ask(phone, sTop, i+1)
		if strings.Contains(ask.Text, "p.txt") || !strings.HasPrefix(ask.Detail, "file: p.txt\n") {
			t.Errorf("the question: %+v", ask)
		}
		n.answer(phone, sTop, ask.ID, ok)
		if r := get(t, c); r.ok != ok || ok && r.text != "It is in "+filepath.Join(taken, hidden+".txt") || !ok && strings.Contains(r.text, "p.txt") {
			t.Errorf("after %v: %+v", ok, r)
		}
	}

	// People: anyone linked reads, a computer with agents does not delete.
	id := st.Files[0].ID
	resp, _, _ = a.fetch(t.Context(), "GET", "/api/app/files?session="+sLeft, nil)
	st.Files = nil
	json.NewDecoder(resp.Body).Decode(&st.Files)
	id = st.Files[slices.IndexFunc(st.Files, func(x wire.File) bool { return x.Name == "a.txt" })].ID
	if _, code, _ := a.fetch(t.Context(), "DELETE", "/api/files/"+id, nil); code != 403 {
		t.Errorf("deleted by a computer: %d", code)
	}
	if code, text := n.do(phone, "GET", "/api/files/"+id, nil, nil); code != 200 || text != "three" {
		t.Errorf("%d %q", code, text)
	}
	path, err := a.saveFile(t.Context(), "", id, "a.txt")
	if b, _ := os.ReadFile(path); err != nil || string(b) != "three" {
		t.Errorf("%q %v", b, err)
	}
	if code, _ := n.do(phone, "DELETE", "/api/files/"+id, nil, nil); code != 204 {
		t.Error(code)
	}
	if got := list(sLeft); strings.Contains(got, "a.txt") {
		t.Errorf("after deleting: %q", got)
	}
}

// two are computers where agents go on by themselves, or as far as mode says on the
// first. The session is at work on the first, in the sandbox or directly. There is no
// Docker, so its agent runs beside the sandbox; the rights go by what it should be.
func two(t *testing.T, mode, place string) (n *network, phone *http.Client, here, there *App, s, dir string) {
	n, phone = newNetwork(t)
	here, there = n.computer("here"), n.computer("there")
	dir = project(t, "me/shop", filepath.Dir(here.opt.Dir), "work")
	os.WriteFile(filepath.Join(dir, ".env"), []byte("pear"), 0o600)
	linkDirect(t, here, dir)
	for _, a := range []*App{here, there} {
		if err := a.SetMode(wire.ModeAuto, nil); err != nil {
			t.Fatal(err)
		}
	}
	s = n.session(phone, here, dir, "c")
	here.works.change(s, func(w *work) { w.Place = place })
	if err := here.SetMode(mode, seen(here, mode)); err != nil {
		t.Fatal(err)
	}
	if mode != wire.ModeSandbox {
		eventually(t, "both can be used", func() bool {
			list := get(t, use(here, s, "use_computer", map[string]any{"do": "list"})).text
			return strings.Contains(list, "there (") && strings.Contains(list, "here (")
		})
	}
	return n, phone, here, there, s, dir
}

// told waits for a tool, answers what is asked meanwhile, and gives those questions.
func (n *network) told(phone *http.Client, s string, ok bool, c chan result) (r result, asked []string) {
	n.t.Helper()
	open := func() (ids []string) {
		evs := n.events(phone, s)
		for _, e := range evs {
			if e.Kind == wire.Ask && !slices.ContainsFunc(evs, func(a wire.Event) bool { return a.Kind == wire.Answer && a.ID == e.ID }) {
				if ids = append(ids, e.ID); !slices.Contains(asked, e.Tool+": "+e.Why) {
					asked = append(asked, e.Tool+": "+e.Why)
				}
			}
		}
		return ids
	}
	for end := time.Now().Add(inTime); time.Now().Before(end); {
		select {
		case r = <-c:
			return r, asked
		case <-time.After(10 * time.Millisecond):
		}
		for _, id := range open() {
			n.answer(phone, s, id, ok)
		}
	}
	n.t.Fatal("no answer")
	return
}

// The way out of the sandbox is asked once in a session, whichever tool it begins
// with and whichever tools and computers it uses after that.
func TestOneQuestionToLeave(t *testing.T) {
	const leave = "Leave: " + whyLeave
	outside := func(a *App, name string) string {
		p := filepath.Join(filepath.Dir(a.opt.Dir), name)
		os.WriteFile(p, []byte("plum"), 0o600)
		return p
	}
	steps := []string{"run here", "run there", "look there", "read_outside", "start_session", "message_session"}
	do := func(a, there *App, s, step string) chan result {
		switch step {
		case "run here", "run there":
			return use(a, s, "use_computer", map[string]any{"do": "run", "computer": strings.TrimPrefix(step, "run "), "command": "echo plum"})
		case "look there":
			return use(a, s, "use_computer", map[string]any{"do": "look", "computer": "there", "path": outside(there, "a.txt")})
		case "read_outside":
			return use(a, s, "read_outside", map[string]any{"path": outside(a, "b.txt"), "reason": "you asked"})
		}
		out := make(chan result, 1) // the server says that this one asks; see TestASupervisorThatLeavesTheSandbox
		go func() {
			err := a.letGive(s, map[string]string{"start_session": "start", "message_session": "send"}[step], wire.SupervisorAnswer{Ask: "Start a session\n\nThe message:\nx", Leaves: true})
			out <- result{"plum", err == nil}
		}()
		return out
	}
	n, phone, here, there, s, dir := two(t, wire.ModeAuto, wire.Sandbox)
	for i, first := range steps {
		t.Run("yes, first "+first, func(t *testing.T) {
			anew(here, s)
			for j := range steps {
				step := steps[(i+j)%len(steps)]
				r, asked := n.told(phone, s, true, do(here, there, s, step))
				if want := map[bool][]string{true: {leave}}[j == 0]; !r.ok || !strings.Contains(r.text, "plum") || !slices.Equal(asked, want) {
					t.Errorf("%s: %+v, it asked %q", step, r, asked)
				}
			}
		})
	}
	for i, first := range steps[:4] {
		t.Run("no, first "+first, func(t *testing.T) {
			anew(here, s)
			for j := range steps {
				step := steps[(i+j)%len(steps)]
				r, asked := n.told(phone, s, false, do(here, there, s, step))
				if want := map[bool][]string{true: {leave}}[j == 0]; r.ok || !slices.Equal(asked, want) {
					t.Errorf("%s: %+v, it asked %q", step, r, asked)
				}
			}
			// Its own linked folder is not outside.
			if r, asked := n.told(phone, s, false, use(here, s, "read_outside", map[string]any{"path": filepath.Join(dir, ".env")})); r.text != "pear" || asked != nil {
				t.Errorf("its own folder: %+v %q", r, asked)
			}
		})
	}
	// A yes from before this counts for commands on its own computer, and the rest asks
	// once more. A no then ends it.
	for _, first := range steps[1:] {
		for _, yes := range []bool{true, false} {
			t.Run(fmt.Sprintf("an older yes, first %s, then %v", first, yes), func(t *testing.T) {
				anew(here, s)
				here.works.change(s, func(w *work) { w.Out = w.Account + " " + w.Real })
				if r, asked := n.told(phone, s, false, do(here, there, s, "run here")); !r.ok || asked != nil {
					t.Errorf("its own computer: %+v, it asked %q", r, asked)
				}
				if r, asked := n.told(phone, s, yes, do(here, there, s, first)); r.ok != yes || !slices.Equal(asked, []string{leave}) {
					t.Errorf("%+v, it asked %q", r, asked)
				}
				for _, step := range steps {
					if r, asked := n.told(phone, s, false, do(here, there, s, step)); r.ok != yes || asked != nil {
						t.Errorf("after that %s: %+v, it asked %q", step, r, asked)
					}
				}
				if w := here.works.get(s); yes != (w.Out != "") || w.Out != w.Wide {
					t.Errorf("kept: %q and %q", w.Out, w.Wide)
				}
			})
		}
	}
	// Another computer with its name can only get a step while this one is closed.
	anew(here, s)
	here.keep(func(c *Config) { c.Far = false })
	here.works.change(s, func(w *work) { w.Out = w.Account + " " + w.Real })
	if _, asked := n.told(phone, s, false, do(here, there, s, "run here")); !slices.Equal(asked, []string{leave}) {
		t.Errorf("while it is closed: it asked %q", asked)
	}
	here.keep(func(c *Config) { c.Far = true })
	// A yes that cannot be written down is no answer, so it is not kept as a no.
	anew(here, s)
	c := do(here, there, s, "read_outside")
	var id string
	eventually(t, "it asks", func() bool {
		evs := n.events(phone, s)
		id = evs[len(evs)-1].ID
		return evs[len(evs)-1].Kind == wire.Ask
	})
	room := n.full(here, s)
	here.answered(s, id, true, false)
	room()
	if r := get(t, c); r.ok || r.text != errNoTurn.Error() {
		t.Errorf("a yes that is lost: %+v", r)
	}
	here.fars.mu.Lock()
	kept := here.fars.stays[s]
	here.fars.mu.Unlock()
	if w := here.works.get(s); kept != "" || w.Out != "" || w.Wide != "" {
		t.Errorf("a yes that is lost: no for %q, yes for %q", kept, w.Wide)
	}
	n.answer(phone, s, id, false) // the page still has it
	if r, asked := n.told(phone, s, true, do(here, there, s, "read_outside")); !r.ok || !slices.Equal(asked, []string{leave}) {
		t.Errorf("after a yes that was lost: %+v %q", r, asked)
	}
	anew(here, s)
	n.told(phone, s, false, do(here, there, s, "read_outside"))
	// Switching the use of this computer off and on takes the no back.
	here.SetFar(false)
	here.SetFar(true)
	if r, asked := n.told(phone, s, true, do(here, there, s, "read_outside")); !r.ok || !slices.Equal(asked, []string{leave}) {
		t.Errorf("after switching it off and on: %+v %q", r, asked)
	}
}

// reads makes it as if a person let a session read a place.
func reads(a *App, session, place string) {
	a.works.change(session, func(w *work) { w.Places = []string{place} })
}

// anew forgets what a person said about leaving the sandbox.
func anew(a *App, session string) {
	a.works.change(session, func(w *work) { w.Out, w.Wide, w.Reads, w.Places = "", "", nil, nil })
	a.fars.mu.Lock()
	a.fars.stays = nil
	a.fars.mu.Unlock()
}

// What a session does outside its files, under each choice, as in the plan of this.
func TestOutsideUnderEachChoice(t *testing.T) {
	const box, direct = wire.Sandbox, wire.Direct
	type pair struct {
		n               *network
		phone           *http.Client
		here, there     *App
		session, folder string
	}
	pairs := map[string]pair{}
	for _, x := range []struct {
		mode, place, what string
		want              []string // what it asks; nothing: it goes on
		refused           bool
	}{
		{mode: wire.ModeAuto, place: box, what: "home"},
		{mode: wire.ModeAuto, place: box, what: "run here", want: []string{"Leave: " + whyLeave}},
		{mode: wire.ModeAuto, place: direct, what: "run here"},
		{mode: wire.ModeAuto, place: direct, what: "run there"},
		{mode: wire.ModeAuto, place: direct, what: "elsewhere"},
		{mode: wire.ModeAuto, place: direct, what: "there asks first", want: []string{"Run: " + whyFirst}},
		{mode: wire.ModeAuto, place: box, what: "there asks first", want: []string{"Leave: " + whyLeave, "Run: " + whyFirst}},
		{mode: wire.ModeAuto, place: direct, what: "a release", want: []string{"Run: " + whyRelease + ": npm publish"}},
		{mode: wire.ModeAuto, place: direct, what: "a merge", want: []string{"Run: " + whyLand}},
		{mode: wire.ModeAuto, place: direct, what: "a push of its branch"},

		{mode: wire.ModeAsk, place: box, what: "home", want: []string{"Read outside the folder: " + whyFirst}},
		{mode: wire.ModeAsk, place: box, what: "elsewhere", want: []string{"Read outside the folder: " + whyFirst}},
		{mode: wire.ModeAsk, place: box, what: "run here", want: []string{"Run: " + whyFirst}},
		{mode: wire.ModeAsk, place: box, what: "run there", want: []string{"Run: Where this session runs, it does not go on by itself with this"}},
		{mode: wire.ModeAsk, place: direct, what: "run here", want: []string{"Run: " + whyFirst}},

		{mode: wire.ModeSandbox, place: box, what: "home", want: []string{"Read outside the folder: " + whyBoxed}},
		{mode: wire.ModeSandbox, place: box, what: "elsewhere", refused: true},
		{mode: wire.ModeSandbox, place: box, what: "run here", refused: true},
		{mode: wire.ModeSandbox, place: box, what: "run there", refused: true},
		{mode: wire.ModeSandbox, place: box, what: "start a session", refused: true},
	} {
		p, known := pairs[x.mode+x.place]
		if !known {
			p.n, p.phone, p.here, p.there, p.session, p.folder = two(t, x.mode, x.place)
			pairs[x.mode+x.place] = p
		}
		n, phone, here, there, s, work := p.n, p.phone, p.here, p.there, p.session, p.folder
		t.Run(strings.Join([]string{x.mode, x.place, x.what}, ", "), func(t *testing.T) {
			anew(here, s)
			run := func(computer, command string) chan result {
				return use(here, s, "use_computer", map[string]any{"do": "run", "computer": computer, "command": command, "path": work})
			}
			var c chan result
			switch x.what {
			case "home":
				c = use(here, s, "read_outside", map[string]any{"path": filepath.Join(work, ".env")})
			case "elsewhere":
				p := filepath.Join(filepath.Dir(work), "x.txt")
				os.WriteFile(p, []byte("plum"), 0o600)
				c = use(here, s, "read_outside", map[string]any{"path": p})
			case "there asks first":
				there.keep(func(c *Config) { c.Mode = wire.ModeAsk })
				defer there.keep(func(c *Config) { c.Mode = wire.ModeAuto })
				c = run("there", "true")
			case "a release":
				c = run("here", "true || npm publish")
			case "a merge":
				c = run("here", "true || gh pr merge 3")
			case "a push of its branch":
				c = run("here", "true || git push origin workmate/x")
			case "start a session":
				c = make(chan result, 1)
				c <- result{ok: here.letGive(s, "start", wire.SupervisorAnswer{Ask: "x", Leaves: true}) == nil}
			default:
				c = run(strings.TrimPrefix(x.what, "run "), "true")
			}
			r, asked := n.told(phone, s, true, c)
			if r.ok == x.refused || !slices.Equal(asked, x.want) {
				t.Errorf("%+v, it asked %q, not %q", r, asked, x.want)
			}
		})
	}
}

// Where pushing is never allowed, it is not through this tool either, and nobody is
// asked about it. A folder that asks keeps asking also after a yes to leave, and one
// that refuses the account refuses it.
func TestTheRulesOfFoldersHoldOutside(t *testing.T) {
	n, phone, here, _, s, work := two(t, wire.ModeAuto, wire.Sandbox)
	for name, to := range map[string]string{"asks": wire.Asks, "never": wire.No} {
		in := folder(t, filepath.Dir(work), name)
		os.WriteFile(filepath.Join(in, "x.txt"), []byte("plum"), 0o600)
		linkDirect(t, here, in)
		let(t, here, wire.Change{Folder: in, Account: "c", What: wire.Who, To: to})
	}
	leave, rule := "Leave: "+whyLeave, whyRule(filepath.Join(filepath.Dir(work), "asks"))
	for i, x := range []struct {
		tool, folder string
		ok           bool
		want         []string
	}{
		{"read_outside", "never", false, nil},
		{"read_outside", "asks", true, []string{leave, "Read outside the folder: " + rule}},
		{"look", "never", false, nil},
		{"look", "asks", true, []string{"Read: " + rule}},
		{"run", "never", false, nil},
		{"run", "asks", true, []string{"Run: " + rule}},
	} {
		in := map[string]any{"do": x.tool, "computer": "here", "command": "cat x.txt", "path": filepath.Join(filepath.Dir(work), x.folder)}
		tool := "use_computer"
		if x.tool == "read_outside" {
			tool = x.tool
		}
		if r, asked := n.told(phone, s, true, use(here, s, tool, in)); r.ok != x.ok || !slices.Equal(asked, x.want) {
			t.Errorf("%d: %+v %+v, it asked %q", i, x, r, asked)
		}
	}
	let(t, here, wire.Change{Folder: work, Account: "c", What: wire.Push, To: wire.No})
	for _, computer := range []string{"here", "there"} {
		for _, command := range []string{"git push origin x", "cd /tmp && git push"} {
			r, asked := n.told(phone, s, true, use(here, s, "use_computer", map[string]any{"do": "run", "computer": computer, "command": command}))
			if r.ok || asked != nil || r.text != whyNever+"." {
				t.Errorf("%s, %s: %+v, it asked %q", computer, command, r, asked)
			}
		}
	}
	// Where the folder says that each step asks, the setting does not change that.
	let(t, here, wire.Change{Folder: work, Account: "c", What: wire.Net, To: wire.Asks})
	if r, asked := n.told(phone, s, true, use(here, s, "read_outside", map[string]any{"path": filepath.Dir(work)})); !r.ok || !slices.Equal(asked, []string{"Read outside the folder: " + whyRule(work)}) {
		t.Errorf("a right that asks: %+v %q", r, asked)
	}
}

// TestAQuestionAboutTheOwnCopy: a person is asked with the rules of the folder that was
// copied, by both tools of Workmate that read. What is never, is not asked.
func TestAQuestionAboutTheOwnCopy(t *testing.T) {
	n, phone := newNetwork(t)
	here := n.computer("here")
	dir := project(t, "me/shop", filepath.Dir(here.opt.Dir), "work")
	own := filepath.Join(dir, ".workmate", "one")
	linkDirect(t, here, dir)
	if err := here.SetMode(wire.ModeAuto, seen(here, wire.ModeAuto)); err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]string{"asks": wire.Asks, "never": wire.No} { // before its turn, which a change ends
		made(t, own, name, "x.txt")
		in := folder(t, dir, name)
		linkDirect(t, here, in)
		let(t, here, wire.Change{Folder: in, Account: "c", What: wire.Who, To: to})
	}
	s := n.session(phone, here, dir, "c")
	here.works.change(s, func(w *work) { w.Dir = own })
	eventually(t, "it can be used", func() bool {
		return strings.Contains(get(t, use(here, s, "use_computer", map[string]any{"do": "list"})).text, "here (")
	})
	rule := whyRule(filepath.Join(dir, "asks"))
	for _, x := range []struct {
		tool, folder string
		want         []string
	}{
		{"read_outside", "never", nil},
		{"read_outside", "asks", []string{"Read outside the folder: " + rule}},
		{"read_outside", "asks", nil}, // after the yes
		{"use_computer", "never", nil},
		{"use_computer", "asks", []string{"Read: " + rule}},
	} {
		in := map[string]any{"do": "look", "computer": "here", "path": filepath.Join(own, x.folder, "x.txt")}
		if r, asked := n.told(phone, s, true, use(here, s, x.tool, in)); r.ok != (x.folder == "asks") || !slices.Equal(asked, x.want) {
			t.Errorf("%s, %s: %+v, it asked %q", x.tool, x.folder, r, asked)
		}
	}
}
