//go:build !windows

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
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
	a, err := Open(Options{Dir: filepath.Join(dir, "app"), Client: &http.Client{Transport: peer{name, n.url}}, Agent: &agent.Host{Claude: quiet}, Desk: d})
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
		code, text = n.do(phone, "POST", "/api/sessions", map[string]string{"computer": id, "folder": dir, "account": account, "model": "m", "place": wire.Direct, "text": "hello"}, &made)
		return code == 200
	})
	eventually(n.t, "at work: "+text, func() bool {
		return len(a.opt.Agent.Live()) > 0 && a.works.get(made.ID).Folder != "" && a.opt.Agent.Ready(made.ID, account, "")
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

func (n *network) answer(phone *http.Client, id, ask string, ok bool) (int, string) {
	return n.do(phone, "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask, "ok": ok}, nil)
}

type result struct {
	text string
	ok   bool
}

// use calls a tool as the agent of a session does.
func use(a *App, session, tool string, in map[string]any) chan result {
	out := make(chan result, 1)
	b, _ := json.Marshal(in)
	go func() { got := a.call(session, tool, b); out <- result{got.Text, got.OK} }()
	return out
}

func get(t *testing.T, c chan result) result {
	t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(15 * time.Second):
		t.Fatal("no answer")
	}
	return result{}
}

func atWindow(a *App, method, path string, body any) int {
	return atHandler(a.Window(Desktop{LoginURL: func() string { return "" }}), method, path, body)
}

func atHandler(h http.Handler, method, path string, body any) int {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("X-Workmate", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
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
	there.fars.mu.Lock()
	there.fars.reads = map[string][]string{s2: {place}}
	there.fars.mu.Unlock()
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

	// With the questions switched off, a session that works directly here asks
	// nothing, and the conversation shows each step and why it went on.
	run := func(text string) chan result {
		return use(a, s, "use_computer", map[string]any{"do": "run", "computer": "pc", "command": "echo " + text})
	}
	on := wire.Change{Folder: shop, Account: "c", What: wire.Always, Allow: kinds.Any, To: wire.Yes}
	let(t, a, on)
	if r := get(t, run("free")); !r.ok || r.text != "free\n" {
		t.Errorf("%+v", r)
	}
	eventually(t, "the conversation shows it", func() bool {
		evs := n.events(phone, s)
		i := slices.IndexFunc(evs, func(e wire.Event) bool { return e.Tool == wire.Self && strings.Contains(e.Detail, "echo free") })
		return i >= 0 && slices.ContainsFunc(evs, func(e wire.Event) bool {
			return e.Kind == wire.Result && e.ID == evs[i].ID && strings.Contains(e.Text, "All commands directly on the computer") && strings.Contains(e.Text, shop)
		})
	})

	// In the sandbox it asks once, on a phone too, also for two at once.
	a.works.change(s, func(w *work) { w.Place = wire.Sandbox })
	c, c2 := run("one"), run("two")
	q = n.ask(phone, s, 2)
	if q.Tool != "Leave" || !strings.Contains(q.Detail, "whole session") || !strings.Contains(q.Detail, "no wall") {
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

	// The yes ends when the session goes on with another account.
	if a.works.get(s).Out == "" {
		t.Error("the yes is not kept")
	}
	a.works.change(s, func(w *work) { w.Place = wire.Direct })
	a.do(t.Context(), wire.Command{Type: wire.User, Session: s, ID: "two", Folder: shop, Place: wire.Direct, Account: "o", Text: "go on"})
	eventually(t, "another account", func() bool { return a.works.get(s).Account == "o" })
	if got := a.works.get(s).Out; got != "" {
		t.Errorf("the yes counts for %q", got)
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
	let(t, there, wire.Change{Folder: work2, Account: "c", What: wire.Always, Allow: kinds.Any, To: wire.Yes})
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
	there.fars.mu.Lock()
	there.fars.reads = map[string][]string{s: {place}}
	there.fars.mu.Unlock()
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
	if r := share(own, "p.txt", "secret", nil); !r.ok {
		t.Fatalf("%+v", r)
	}
	c := use(a, sTop, "shared_files", map[string]any{"do": "take", "name": "p.txt", "folder": "top/left"})
	n.answer(phone, sTop, n.ask(phone, sTop, 1).ID, false)
	if r := get(t, c); r.ok {
		t.Errorf("%+v", r)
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
