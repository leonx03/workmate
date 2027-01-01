package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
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
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/toolbox"
	outside "github.com/leonx03/workmate/internal/toolbox/made"
	"github.com/leonx03/workmate/internal/wire"
)

// tooled is an app with a session in the sandbox and a server with tools, a stand-in for Docker
// and the made-up service.
type tooled struct {
	*keeper
	made *outside.Service
	here string // of that Docker
	pc   *http.Client
}

func newTooled(t *testing.T, change ...func(*App)) *tooled {
	t.Helper()
	m, err := outside.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	wait := toolPause
	toolPause = 10 * time.Millisecond
	t.Cleanup(func() { toolPause = wait })
	x := &tooled{made: m, here: t.TempDir()}
	var apps []*App    // one for each start
	t.Cleanup(func() { // after they end: an app takes old images away beside its work, and each call makes a file in the folder that goes now
		eventually(t, "the last call of the made-up Docker", func() bool {
			cleans := 0
			for _, a := range apps {
				s := a.sandboxState()
				if s["busy"] == true || len(a.boxNames()) > 0 {
					return false
				}
				if s["ready"] == true {
					cleans++
				}
			}
			b, _ := os.ReadFile(filepath.Join(x.here, "calls"))
			return strings.Count(string(b), "docker builder prune") >= 2*cleans
		})
	})
	putDocker(t, x.here)
	for _, name := range []string{"image", "agent"} {
		putFile(t, filepath.Join(x.here, name))
	}
	t.Setenv("PATH", x.here+string(os.PathListSeparator)+os.Getenv("PATH"))
	x.keeper = newKeeper(t, func(k *keeper) {
		k.way = &toolbox.Way{Dial: m.Dial, Roots: m.Roots()}
		k.open()
		k.before = func(a *App) {
			apps = append(apps, a)
			a.boxes.ready = false
			a.opt.Sandbox = &box.Engine{}
			a.keep(func(c *Config) {
				c.Accounts[0].Sandbox = true
				c.Accounts = append(c.Accounts[:1], agent.Account{ID: "d", Name: "Second", Kind: wire.Claude, Sandbox: true, Dir: folder(t, k.dir, "second")})
			})
			(&memoryTest{App: a}).names("c", "big", "big-1")
			(&memoryTest{App: a}).names("d", "big", "big-1")
			for _, f := range change {
				f(a)
			}
		}
	})
	gitIn(t, x.work, "init", "-q", "-b", "main")
	gitIn(t, x.work, "commit", "-q", "--allow-empty", "-m", "first")
	if err := x.app.Change("me", true, false, wire.Change{Folder: x.work, What: wire.Sandbox, To: wire.Yes}, wire.Change{Folder: x.work, Account: "d", What: wire.Who, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // nothing that a person or a session gets has a sign-in in it
		x.leaks("the events", x.events(x.phone, x.id))
		filepath.WalkDir(x.app.opt.Dir, func(path string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				b, _ := os.ReadFile(path)
				x.leaks(path, string(b))
			}
			return nil
		})
	})
	return x
}

// newFolder makes one under the path that Workmate keeps when it is linked. Windows can give a short
// name of it.
func newFolder(t *testing.T, name string) string {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	ok(t, err)
	return folder(t, top, name)
}

func (x *tooled) leaks(where string, what any) {
	b, _ := json.Marshal(what)
	for _, v := range x.made.Values() {
		if strings.Contains(string(b), v) {
			x.t.Errorf("%s has a value of the sign-in", where)
		}
	}
}

// window sends what the window of this computer does.
func (x *tooled) window(method, path string, body, out any) {
	x.t.Helper()
	b, _ := json.Marshal(body)
	resp, _, err := x.app.fetch(x.t.Context(), method, path, bytes.NewReader(b))
	if err != nil {
		x.t.Fatal(path, err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		x.t.Fatal(path, err)
	}
}

// adds puts a tool on for the folder work and the account Seat, with a yes of this computer.
func (x *tooled) adds(name string) (v toolbox.View, r toolbox.Rules) {
	x.t.Helper()
	x.window("POST", "/api/tools", map[string]string{"address": x.made.Address(), "name": name}, &v)
	var begun struct{ Page string }
	x.window("POST", "/api/tools/"+v.ID+"/begin", map[string]string{"back": "http://127.0.0.1:34567/tools/back"}, &begun)
	to, err := x.made.Agree(begun.Page)
	if err != nil {
		x.t.Fatal(err)
	}
	q := to.Query()
	x.window("POST", "/api/tools/finish", map[string]string{"state": q.Get("state"), "code": q.Get("code"), "iss": q.Get("iss")}, &v)
	return x.sets(v)
}

// rulesOf puts a tool on for the folder work and the account Seat, as the window proposes it.
func rulesOf(v toolbox.View) toolbox.Rules {
	r := toolbox.Rules{Seen: v.Seq, Knows: wire.ToolRules, Name: v.Name, Computers: v.Computers, Actions: map[string]toolbox.Choice{}, Folders: []string{"work"}, Who: []toolbox.Who{{Kind: wire.Claude, Name: "Seat", Models: []string{"big-1"}}}}
	for _, a := range v.Actions {
		if r.Actions[a.Sum] = toolbox.Off; a.Reads {
			r.Actions[a.Sum] = toolbox.Once
		}
	}
	return r
}

func (x *tooled) sets(v toolbox.View) (toolbox.View, toolbox.Rules) {
	x.t.Helper()
	r := rulesOf(v)
	x.window("POST", "/api/tools/"+v.ID, r, &v)
	x.yes(v, r)
	return v, r
}

// yes is what a person says in the window of this computer.
func (x *tooled) yes(v toolbox.View, r toolbox.Rules) {
	x.t.Helper()
	ok(x.t, x.app.saysYes(x.app.toolLink(), yesToAll(x.app, v, r)))
}

// yesToAll is a yes to all of these rules, as on the page of a tool that nobody looked at yet.
func yesToAll(a *App, v toolbox.View, r toolbox.Rules) toolbox.Act {
	v.Looked = false
	return toolbox.Act{Computer: a.ownID(), Tool: v, Chose: r}
}

// keepYes puts a yes in the file, or takes it out, as no person does.
func keepYes(t *testing.T, a *App, id string, y *toolbox.Yes) {
	t.Helper()
	ok(t, a.yesHere.change(a.toolLink(), func(f *toolFile) bool {
		if delete(f.Tools, id); y != nil {
			f.Tools[id] = *y
		}
		return true
	}))
}

// starts begins a session in the sandbox, that is at work after this.
func (x *tooled) starts(account, text string) {
	x.t.Helper()
	var made struct{ ID string }
	eventually(x.t, "a session begins", func() bool {
		code, _ := x.do(x.phone, "POST", "/api/sessions", map[string]string{"computer": x.app.ownID(), "folder": x.work, "account": account, "model": "big", "place": wire.Sandbox, "text": text}, &made)
		return code == 200
	})
	x.id = made.ID
	// A turn that ends by itself can be over before anybody looks.
	eventually(x.t, "it is at work, or was", func() bool { return x.app.opt.Agent.Working(x.id) || x.count(wire.Done) > 0 })
}

func (x *tooled) goes() {
	x.t.Helper()
	eventually(x.t, "it is at work", func() bool { return x.app.opt.Agent.Working(x.id) })
}

func (x *tooled) rests() {
	x.t.Helper()
	eventually(x.t, "it rests", func() bool { return !x.app.opt.Agent.Working(x.id) && x.count(wire.Done) > 0 })
}

const seeks = "notes__search_notes"

// uses is what the agent does, and gives what it gets.
func (x *tooled) uses(tool, input string) chan agent.Reply { return x.useIn(x.id, tool, input) }

func (x *tooled) useIn(session, tool, input string) chan agent.Reply {
	out := make(chan agent.Reply, 1)
	go func() { out <- x.app.call(session, "", tool, json.RawMessage(input)) }()
	return out
}

func (x *tooled) hears(c chan agent.Reply) agent.Reply {
	x.t.Helper()
	select {
	case r := <-c:
		x.leaks("an answer", r.Text)
		return r
	case <-time.After(inTime):
		x.t.Fatal("no answer")
	}
	return agent.Reply{}
}

// asked waits for a question with this number, from 1.
func (x *tooled) asked(n int) (ev wire.Event) {
	x.t.Helper()
	eventually(x.t, "a question", func() bool {
		i := 0
		for _, e := range x.events(x.phone, x.id) {
			if e.Kind == wire.Ask {
				if i++; i == n {
					ev = e
				}
			}
		}
		return ev.ID != ""
	})
	return ev
}

func (x *tooled) says(ev wire.Event, ok bool) {
	x.t.Helper()
	if code, text := x.do(x.phone, "POST", "/api/sessions/"+x.id+"/answer", map[string]any{"id": ev.ID, "ok": ok}, nil); code != 204 {
		x.t.Fatal(code, text)
	}
}

func (x *tooled) calls(n int) {
	x.t.Helper()
	if got := x.made.Calls(); len(got) != n {
		x.t.Errorf("%d calls went out, not %d: %+v", len(got), n, got)
	}
}

func TestToolOfASession(t *testing.T) {
	x := newTooled(t)
	v, _ := x.adds("Notes")
	x.starts("c", "think")
	w := x.app.works.get(x.id)
	tools := x.app.toolsFor(t.Context(), x.id, w, 0)
	if len(tools) != 1 || tools[0].Name != seeks || tools[0].Input["type"] != "object" || !strings.Contains(tools[0].Description, "Notes") || tools[0].Sum == "" {
		t.Fatalf("%+v", tools)
	}
	got := x.uses(seeks, "{\"words\":\"tea\u202e\"}")
	ev := x.asked(1)
	if ev.Tool != seeks || !strings.HasPrefix(ev.Text, "Notes: ") || !strings.Contains(ev.Detail, `"words": "tea<U+202E>"`) || ev.Of != v.ID+":"+v.Actions[slices.IndexFunc(v.Actions, func(r toolbox.Rule) bool { return r.Reads })].Sum || ev.Here {
		t.Errorf("%+v", ev)
	}
	x.calls(0)
	x.says(ev, true)
	if r := x.hears(got); !r.OK || !strings.Contains(r.Text, "From Notes, a service outside Workmate.") {
		t.Errorf("%+v", r)
	}
	// One yes is for this session, also after a start of the app.
	if r := x.hears(x.uses(seeks, `{"words":"coffee"}`)); !r.OK {
		t.Errorf("%+v", r)
	}
	x.calls(2)
	if w := x.app.works.get(x.id); len(w.Tools) != 1 || w.Tools[0].Tool != v.ID || w.Tools[0].Real != "big-1" {
		t.Errorf("%+v", w.Tools)
	}
	// Two times the same tool, or an old answer that did not arrive, is not in doubt.
	if r := x.hears(x.uses(seeks, `{"words":"coffee"}`)); !r.OK {
		t.Errorf("%+v", r)
	}
	// What is not in the list, and what is too much to show.
	for name, input := range map[string]string{"notes__add_note": `{"text":"x"}`, "notes__nothing": `{}`, "other__search_notes": `{}`, seeks: `{"words":"` + strings.Repeat("a", 33<<10) + `"}`} {
		if r := x.hears(x.uses(name, input)); r.OK || name != seeks && r.Text != toolOff {
			t.Errorf("%s: %+v", name, r)
		}
	}
	x.calls(3)
	if x.count(wire.Ask) != 1 {
		t.Error("it asked more than once")
	}
}

func TestANoToATool(t *testing.T) {
	x := newTooled(t)
	x.adds("Notes")
	x.starts("c", "think")
	got := x.uses(seeks, `{}`)
	x.says(x.asked(1), false)
	if r := x.hears(got); r.OK || r.Text != toolNo {
		t.Errorf("%+v", r)
	}
	if len(x.app.works.get(x.id).Tools) != 0 {
		t.Error("a no is kept as a yes")
	}
	x.calls(0)
}

// What changes while a person looks at the question counts, also after a yes.
func TestARuleThatChangesDuringTheQuestion(t *testing.T) {
	for name, change := range map[string]func(*tooled, toolbox.View, toolbox.Rules){
		"off at the server": func(x *tooled, v toolbox.View, r toolbox.Rules) {
			r.Seen, r.Folders = v.Seq, []string{"other"}
			x.window("POST", "/api/tools/"+v.ID, r, &v)
		},
		"gone": func(x *tooled, v toolbox.View, _ toolbox.Rules) {
			x.window("DELETE", "/api/tools/"+v.ID, nil, &struct{}{})
		},
		"no yes here any more": func(x *tooled, v toolbox.View, _ toolbox.Rules) {
			keepYes(t, x.app, v.ID, nil)
		},
		"another model": func(x *tooled, _ toolbox.View, _ toolbox.Rules) {
			x.app.works.change(x.id, func(w *work) { w.Real = "small-1" })
		},
		"another account": func(x *tooled, _ toolbox.View, _ toolbox.Rules) {
			x.app.works.change(x.id, func(w *work) { w.Account = "d" })
		},
		"another place": func(x *tooled, _ toolbox.View, _ toolbox.Rules) {
			x.app.works.change(x.id, func(w *work) { w.Place = wire.Direct })
		},
		"the account may not work there": func(x *tooled, _ toolbox.View, _ toolbox.Rules) {
			if err := x.app.Change("me", true, false, wire.Change{Folder: x.work, Account: "c", What: wire.Who, To: wire.No}); err != nil {
				x.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTooled(t)
			v, r := x.adds("Notes")
			x.starts("c", "think")
			got := x.uses(seeks, `{}`)
			ev := x.asked(1)
			change(x, v, r)
			if name == "the account may not work there" { // that ends the turn, and with it the question
				if r := x.hears(got); r.OK {
					t.Errorf("%+v", r)
				}
			} else if x.says(ev, true); true {
				if r := x.hears(got); r.OK || r.Text != toolOff {
					t.Errorf("%+v", r)
				}
			}
			x.calls(0)
		})
	}
}

// Who gets no tools at all.
func TestSessionsWithoutTools(t *testing.T) {
	x := newTooled(t)
	v, _ := x.adds("Notes")
	x.starts("c", "think")
	w := x.app.works.get(x.id)
	o := x.app.toolsOffered(t.Context(), x.id, w, 0).offers[0]
	if x.app.mayHere(w, o) == toolbox.Off {
		t.Fatal("not even as it should be")
	}
	for name, change := range map[string]func(*work, *toolbox.Offer){
		"no folder":             func(w *work, _ *toolbox.Offer) { w.Apart = true },
		"no folder here":        func(w *work, _ *toolbox.Offer) { w.Folder = filepath.Dir(w.Folder) },
		"another computer":      func(w *work, _ *toolbox.Offer) { w.list = []wire.Folder{} },
		"directly":              func(w *work, _ *toolbox.Offer) { w.Place = wire.Direct },
		"no place":              func(w *work, _ *toolbox.Offer) { w.Place = "" },
		"an unknown model":      func(w *work, _ *toolbox.Offer) { w.Real = "" },
		"another model":         func(w *work, _ *toolbox.Offer) { w.Real = "small-1" },
		"another account":       func(w *work, _ *toolbox.Offer) { w.Account = "d" },
		"no account":            func(w *work, _ *toolbox.Offer) { w.Account = "x" },
		"another address":       func(_ *work, o *toolbox.Offer) { o.At = "x" },
		"another account there": func(_ *work, o *toolbox.Offer) { o.Round, o.Since = o.Round+1, o.Round+1 },
		"another action":        func(_ *work, o *toolbox.Offer) { o.Action.Sum = "x" },
		"another tool":          func(_ *work, o *toolbox.Offer) { o.Tool = "x" },
	} {
		w, o := w, o
		change(&w, &o)
		if x.app.mayHere(w, o) != toolbox.Off {
			t.Errorf("%s: it may", name)
		}
	}
	// An older server, and one that says that there is nothing.
	x.app.toolRules.Store(0)
	if got := x.app.toolsFor(t.Context(), x.id, w, 0); len(got) != 0 {
		t.Errorf("an older server: %+v", got)
	}
	if r := x.hears(x.uses(seeks, `{}`)); r.OK || r.Text != toolOff {
		t.Errorf("an older server: %+v", r)
	}
	x.app.toolRules.Store(wire.ToolRules)
	if got := x.app.toolsFor(t.Context(), "nothing", w, 0); len(got) != 0 {
		t.Errorf("a session that the server does not know: %+v", got)
	}
	// A private thread has only its own tools.
	x.app.threads.mu.Lock()
	x.app.threads.all = map[string]*PrivateThread{"thread": nil, "private": {}}
	x.app.threads.mu.Unlock()
	if r := x.app.call("private", "", seeks, json.RawMessage(`{}`)); r.OK || strings.Contains(r.Text, "Settings, Tools") {
		t.Errorf("a private thread: %+v", r)
	}
	x.app.threads.mu.Lock()
	x.app.threads.all = nil
	x.app.threads.mu.Unlock()
	// A yes of before this link, and one for another server.
	was := x.app.toolLink()
	x.app.comes.mu.Lock()
	own := x.app.comes.own
	x.app.comes.own = "another"
	x.app.comes.mu.Unlock()
	if x.app.toolLink() == was || x.app.mayHere(w, o) != toolbox.Off {
		t.Error("a yes stays after another link")
	}
	x.app.comes.mu.Lock()
	x.app.comes.own = own
	x.app.comes.mu.Unlock()
	// Without the file, or with one that cannot be read, there is no yes, and it is no error.
	path := filepath.Join(x.app.opt.Dir, "toolbox.json")
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"", "{", `[]`, `{"tools":{"` + v.ID + `":{}}}`, strings.Replace(string(good), `"link":"`, `"link":"0`, 1)} {
		if text == "" {
			os.Remove(path)
		} else {
			os.WriteFile(path, []byte(text), 0o600)
		}
		if x.app.mayHere(w, o) != toolbox.Off || len(x.app.toolsFor(t.Context(), x.id, w, 0)) != 0 {
			t.Errorf("a yes with %q", text)
		}
		if r := x.hears(x.uses(seeks, `{}`)); r.OK || r.Text != toolOff {
			t.Errorf("%q: %+v", text, r)
		}
	}
	os.WriteFile(path, good, 0o600)
	if x.app.mayHere(w, o) == toolbox.Off {
		t.Error("the file that was there does not count")
	}
	x.calls(0)
}

// Two mailboxes at one service: a yes for the one is none for the other.
func TestTwoToolsOfOneService(t *testing.T) {
	x := newTooled(t)
	one, _ := x.adds("Notes")
	two, _ := x.adds("Work notes")
	if one.At != two.At || one.ID == two.ID {
		t.Fatalf("%+v %+v", one, two)
	}
	x.starts("c", "think")
	tools := x.app.toolsFor(t.Context(), x.id, x.app.works.get(x.id), 0)
	if len(tools) != 2 || tools[0].Sum == tools[1].Sum {
		t.Fatalf("%+v", tools)
	}
	got := x.uses(tools[0].Name, `{}`)
	x.says(x.asked(1), true)
	if r := x.hears(got); !r.OK {
		t.Errorf("%+v", r)
	}
	got = x.uses(tools[1].Name, `{}`)
	ev := x.asked(2)
	if !strings.HasPrefix(ev.Text, "Work notes: ") {
		t.Errorf("%+v", ev)
	}
	x.calls(1)
	x.says(ev, false)
	x.hears(got)
	x.calls(1)
	// The yes for the first one still counts, and the yes of the computer is by tool too.
	keepYes(t, x.app, one.ID, nil)
	if r := x.hears(x.uses(tools[0].Name, `{}`)); r.OK || r.Text != toolOff {
		t.Errorf("%+v", r)
	}
	if got := x.app.toolsFor(t.Context(), x.id, x.app.works.get(x.id), 0); len(got) != 1 || got[0].Name != tools[1].Name {
		t.Errorf("%+v", got)
	}
}

// An agent at rest gets a new sandbox for a tool that is new, and for one that changed.
func TestARestingSessionGetsATool(t *testing.T) {
	x := newTooled(t)
	runs := func() int { return (&dockerTest{here: x.here}).called("docker run ") }
	x.starts("c", "a (ends)")
	x.rests()
	begun := runs()
	next := func(text string) {
		t.Helper()
		was := x.count(wire.Done)
		x.say(text)
		eventually(t, "the end of "+text, func() bool { return x.count(wire.Done) > was })
		eventually(t, "it rests", func() bool { return !x.app.opt.Agent.Working(x.id) })
	}
	next("b (ends)")
	if runs() != begun {
		t.Fatal("a new sandbox without a reason")
	}
	v, _ := x.adds("Notes")
	next("c (ends)")
	if runs() != begun+1 {
		t.Errorf("%d new sandboxes for a new tool", runs()-begun)
	}
	next("d (ends)")
	if runs() != begun+1 {
		t.Error("one more, with the same tool")
	}
	// The service says something else of it: it is off until a person looked, and then it is new.
	x.made.Set(func(s *outside.Service) {
		for i := range s.Actions {
			if s.Actions[i].Name == "search_notes" {
				s.Actions[i].Text = "Searches, and more."
			}
		}
	})
	x.window("POST", "/api/tools/"+v.ID+"/try", nil, &v)
	if o := x.app.toolsFor(t.Context(), x.id, x.app.works.get(x.id), 0); len(o) != 0 {
		t.Errorf("a changed action is still on: %+v", o)
	}
	x.sets(v)
	next("e (ends)")
	if runs() != begun+2 {
		t.Errorf("%d new sandboxes after a change", runs()-begun)
	}
}

// The server goes by who began the turn, so it first has to know which turn this is.
func TestACallComesAfterTheSteps(t *testing.T) {
	x := newTooled(t)
	x.adds("Notes")
	x.starts("c", "think")
	got := x.uses(seeks, `{}`)
	x.says(x.asked(1), true)
	x.hears(got)
	x.calls(1)
	held := atomic.Bool{}
	held.Store(true)
	x.loses.Store(func(path string) bool { return held.Load() && path == "/api/app/events" })
	if err := x.app.record(x.id, wire.Event{Kind: wire.Text, Text: "I look."}); err != nil {
		t.Fatal(err)
	}
	got = x.uses(seeks, `{"words":"one"}`)
	time.Sleep(300 * time.Millisecond)
	x.calls(1)
	held.Store(false)
	if r := x.hears(got); !r.OK {
		t.Errorf("%+v", r)
	}
	x.calls(2)
}

// Only the steps of the session itself hold it up, and those until now.
func TestAWaitForTheStepsOfOneSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.jsonl")
	o, err := openOutbox(path)
	if err != nil {
		t.Fatal(err)
	}
	o.add("s", wire.Event{Kind: wire.Text, Text: "before the app began"})
	o.file.Close()
	if o, err = openOutbox(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { o.file.Close() })
	life, end := context.WithCancel(t.Context())
	var mu sync.Mutex
	got, stuck := []string{}, atomic.Bool{}
	over := make(chan struct{})
	go func() {
		defer close(over)
		o.run(life, func(ctx context.Context, b []byte) error {
			pause(ctx, 30*time.Millisecond)
			if stuck.Load() {
				return errors.New("no connection")
			}
			var batch []wire.Posted
			json.Unmarshal(b, &batch)
			mu.Lock()
			defer mu.Unlock()
			for _, p := range batch {
				if p.Session == "s" {
					got = append(got, p.Event.Text)
				}
			}
			return nil
		}, func(ctx context.Context) { pause(ctx, 10*time.Millisecond) })
	}()
	streams := make(chan struct{})
	go func() { // another session says something all the time
		defer close(streams)
		for i := 0; life.Err() == nil; i++ {
			kind := wire.Delta
			if i%10 == 0 {
				kind = wire.Text
			}
			o.add("other", wire.Event{Kind: kind, Text: "a word "})
			time.Sleep(3 * time.Millisecond)
		}
	}()
	t.Cleanup(func() { end(); <-streams; <-over })
	takes := func(ctx context.Context, session string, want bool, most time.Duration) {
		t.Helper()
		began, out := time.Now(), make(chan bool, 1)
		go func() { out <- o.hears(ctx, session) }()
		select {
		case is := <-out:
			if took := time.Since(began); is != want || took > most {
				t.Errorf("%s: %v after %s", session, is, took)
			}
		case <-time.After(most):
			t.Errorf("%s: not back after %s", session, most)
		}
	}
	within := func(d time.Duration) context.Context {
		ctx, cancel := context.WithTimeout(t.Context(), d)
		t.Cleanup(cancel)
		return ctx
	}
	takes(within(10*time.Second), "s", true, 5*time.Second)
	for i := range 3 {
		o.add("s", wire.Event{Kind: wire.Text, Text: fmt.Sprint(i)})
		takes(within(10*time.Second), "s", true, 5*time.Second)
		mu.Lock()
		if len(got) != i+2 || got[i+1] != fmt.Sprint(i) {
			t.Errorf("it is told of what the server does not have: %q", got)
		}
		mu.Unlock()
	}
	// The steps cannot arrive: it ends at its limit, or at once with a Stop.
	stuck.Store(true)
	o.add("s", wire.Event{Kind: wire.Text, Text: "stuck"})
	takes(within(200*time.Millisecond), "s", false, 3*time.Second)
	ctx, stop := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, stop)
	takes(ctx, "s", false, 3*time.Second)
	takes(within(10*time.Second), "quiet", true, 2*time.Second)
	stuck.Store(false)
	takes(within(10*time.Second), "s", true, 5*time.Second)
}

// holdsSteps holds back the steps on their way to the server, while the link stays up.
func (x *tooled) holdsSteps() (free func()) {
	x.t.Helper()
	x.deaf.Lock()
	free = sync.OnceFunc(x.deaf.Unlock)
	x.t.Cleanup(free)
	if err := x.app.record(x.id, wire.Event{Kind: wire.Text, Text: "I look."}); err != nil {
		x.t.Fatal(err)
	}
	return free
}

func toolLimit(t *testing.T, d time.Duration) {
	was := toolLag
	toolLag = d
	t.Cleanup(func() { toolLag = was })
}

// takes looks how long something of the app takes at most.
func (x *tooled) takes(what string, most time.Duration, do func()) {
	x.t.Helper()
	out := make(chan struct{})
	go func() { defer close(out); do() }()
	select {
	case <-out:
	case <-time.After(most):
		x.t.Fatalf("%s: not back after %s", what, most)
	}
}

// Without the steps before it a message begins all the same, and has no tools then.
func TestAMessageBeginsWithoutTheSteps(t *testing.T) {
	toolLimit(t, 500*time.Millisecond)
	x := newTooled(t)
	x.adds("Notes")
	x.starts("c", "think")
	if w := x.app.works.get(x.id); len(x.app.toolsFor(t.Context(), x.id, w, 0)) != 1 {
		t.Fatal("no tools as it should be")
	}
	free := x.holdsSteps()
	w := x.app.works.get(x.id)
	x.takes("the list", 10*time.Second, func() {
		if l := x.app.toolsFor(t.Context(), x.id, w, 0); len(l) != 0 {
			t.Errorf("a list on an old state: %+v", l)
		}
	})
	if l, had := x.app.toolLists.get(x.id); had {
		t.Errorf("it keeps the old list: %+v", l)
	}
	free()
	x.starts("c", "a (ends)")
	x.rests()
	eventually(t, "the server has all", x.app.outbox.told)
	free = x.holdsSteps()
	x.say("think")
	x.takes("the message", 30*time.Second, x.goes)
	x.takes("a call", 10*time.Second, func() {
		if r := x.hears(x.uses(seeks, `{"words":"one"}`)); r.OK {
			t.Errorf("%+v", r)
		}
	})
	x.calls(0)
	free()
	eventually(t, "the server has all", x.app.outbox.told)
	if l := x.app.toolsFor(t.Context(), x.id, x.app.works.get(x.id), 0); len(l) != 1 {
		t.Errorf("no tools once the server has the steps: %+v", l)
	}
}

// A call that waits for the steps before it ends at its limit and with a Stop, and surely was not sent.
func TestACallEndsWithoutTheSteps(t *testing.T) {
	toolLimit(t, 500*time.Millisecond)
	x := newTooled(t)
	x.adds("Notes")
	x.starts("c", "think")
	got := x.uses(seeks, `{}`)
	x.says(x.asked(1), true)
	x.hears(got)
	free := x.holdsSteps()
	x.takes("the call", 10*time.Second, func() {
		if r := x.hears(x.uses(seeks, `{"words":"one"}`)); r.OK || !strings.Contains(r.Text, "Notes did not get this") || strings.Contains(r.Text, "cannot reach") {
			t.Errorf("%+v", r)
		}
	})
	toolLag = time.Minute
	got = x.uses(seeks, `{"words":"two"}`)
	time.Sleep(100 * time.Millisecond)
	select {
	case r := <-got:
		t.Errorf("it did not wait: %+v", r)
	default:
	}
	x.app.halt(x.id)
	x.takes("a call after a Stop", 10*time.Second, func() {
		if r := x.hears(got); r.OK || !strings.Contains(r.Text, "Notes did not get this") {
			t.Errorf("%+v", r)
		}
	})
	free()
	eventually(t, "the server has all", x.app.outbox.told)
	x.calls(1)
}

// A Stop also ends the wait of a message that did not begin, and leaves what the session had.
func TestAStopEndsTheWaitOfAMessage(t *testing.T) {
	toolLimit(t, time.Minute)
	x := newTooled(t)
	x.adds("Notes")
	x.starts("c", "a (ends)")
	x.rests()
	x.holdsSteps()
	ctx, stop := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, stop)
	x.takes("the list", 10*time.Second, func() {
		if l := x.app.toolsFor(ctx, x.id, x.app.works.get(x.id), 0); len(l) != 0 {
			t.Errorf("%+v", l)
		}
	})
	if _, had := x.app.toolLists.get(x.id); !had {
		t.Error("a message that was taken back takes the tools of the turn that goes on")
	}
}

// Where this computer has no yes that fits, nothing waits and nobody asks.
func TestNoWaitWithoutATool(t *testing.T) {
	toolLimit(t, time.Minute)
	x := newTooled(t)
	x.starts("c", "a (ends)")
	x.rests()
	asked := atomic.Int32{}
	x.loses.Store(func(path string) bool {
		if path == "/api/app/tools" {
			asked.Add(1)
		}
		return false
	})
	free := x.holdsSteps()
	w := x.app.works.get(x.id)
	x.takes("no tool at all", 5*time.Second, func() { x.app.toolsFor(t.Context(), x.id, w, 0) })
	x.say("think")
	x.takes("the message", 30*time.Second, x.goes)
	free()
	x.adds("Notes")
	eventually(t, "the server has all", x.app.outbox.told)
	x.holdsSteps()
	for name, change := range map[string]func(*work){
		"another model": func(w *work) { w.Real = "small-1" }, "another account": func(w *work) { w.Account = "d" }, "another folder": func(w *work) { w.Folder = filepath.Dir(w.Folder) },
	} {
		w := x.app.works.get(x.id)
		change(&w)
		x.takes(name, 5*time.Second, func() {
			if l := x.app.toolsFor(t.Context(), x.id, w, 0); len(l) != 0 {
				t.Errorf("%s: %+v", name, l)
			}
		})
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the server was asked %d times", n)
	}
}

func TestToolWithoutAServer(t *testing.T) {
	x := newTooled(t)
	x.adds("Notes")
	x.starts("c", "think")
	got := x.uses(seeks, `{}`)
	x.says(x.asked(1), true)
	x.hears(got)
	x.calls(1)
	wait := toolWaits
	toolWaits = 300 * time.Millisecond
	defer func() { toolWaits = wait }()

	// It did not get there, and the server says so when it is back.
	var lost atomic.Int32
	x.loses.Store(func(path string) bool { return strings.HasPrefix(path, "/api/app/tools/calls") && lost.Add(1) < 4 })
	if r := x.hears(x.uses(seeks, `{"words":"one"}`)); r.OK || !strings.Contains(r.Text, "did not get this") {
		t.Errorf("before: %+v", r)
	}
	x.calls(1)
	// It got there, and then the server is gone: nobody knows.
	in, out := make(chan struct{}, 1), make(chan struct{})
	x.made.Set(func(s *outside.Service) {
		s.Say = func(string, string) any { in <- struct{}{}; <-out; return outside.Text("late") }
	})
	gone := atomic.Bool{}
	x.loses.Store(func(path string) bool { return gone.Load() && strings.HasPrefix(path, "/api/app/tools") })
	slow := x.uses(seeks, `{"words":"two"}`)
	<-in
	gone.Store(true)
	x.hs.CloseClientConnections()
	if r := x.hears(slow); r.OK || !strings.Contains(r.Text, toolUnknown) {
		t.Errorf("after: %+v", r)
	}
	close(out)
	x.made.Set(func(s *outside.Service) { s.Say = nil })
	x.loses.Store(func(string) bool { return false })
	x.calls(2)
	eventually(t, "the app is linked again", func() bool { return x.app.LinkState() == Linked })
	eventually(t, "the call has ended", func() bool { return len(x.srv.ToolSteps()) == 0 })
	// The same once more first asks, and says why. Anything else does not.
	again := x.uses(seeks, `{"words":"two"}`)
	ev := x.asked(2)
	if !strings.Contains(ev.Why, "may have been done already") {
		t.Errorf("%+v", ev)
	}
	x.calls(2)
	x.says(ev, false)
	if r := x.hears(again); r.OK || r.Text != toolNo {
		t.Errorf("%+v", r)
	}
	if r := x.hears(x.uses(seeks, `{"words":"three"}`)); !r.OK {
		t.Errorf("%+v", r)
	}
	again = x.uses(seeks, `{"words":"two"}`)
	x.says(x.asked(3), true)
	if r := x.hears(again); !r.OK {
		t.Errorf("%+v", r)
	}
	x.calls(4)
	// No server at all: it surely was not sent.
	a, _ := newApp(t)
	a.keep(func(c *Config) { c.Server = "127.0.0.1:1" })
	if res, _ := a.sendTool(t.Context(), "Notes", wire.ToolCall{Session: x.id}); res.End != toolbox.NotSent || !strings.Contains(res.Text, "cannot reach its server") {
		t.Errorf("%+v", res)
	}
}

// An app that stops in the middle of a call does not know how it ended. The agent does the step
// again, and then a person decides.
func TestAnUpdateInTheMiddleOfACall(t *testing.T) {
	x := newTooled(t)
	x.adds("Notes")
	x.starts("c", "think")
	got := x.uses(seeks, `{"words":"tea"}`)
	x.says(x.asked(1), true)
	x.hears(got)
	in, out := make(chan struct{}, 9), make(chan struct{})
	x.made.Set(func(s *outside.Service) {
		s.Say = func(string, string) any { in <- struct{}{}; <-out; return outside.Text("late") }
	})
	wait := toolWaits
	toolWaits = 50 * time.Millisecond
	defer func() { toolWaits = wait }()
	first := x.uses(seeks, `{"words":"milk"}`)
	<-in
	id := x.id
	x.loses.Store(func(path string) bool { return strings.HasPrefix(path, "/api/app/tools/calls") }) // the app that stops hears nothing more
	x.stopApp()
	x.hears(first)
	close(out)
	eventually(t, "the call has ended", func() bool { return len(x.srv.ToolSteps()) == 0 })
	x.loses.Store(func(string) bool { return false })
	x.boot()
	if w := x.app.works.get(id); len(w.Tools) != 1 {
		t.Errorf("the yes is gone: %+v", w.Tools)
	}
	x.rests() // the turn that was cut off went on by itself, and is over
	was := x.count(wire.Ask)
	x.say("think on")
	x.goes()
	eventually(t, "the server knows that it is at work", func() bool { return len(x.app.toolsFor(t.Context(), id, x.app.works.get(id), 0)) == 1 })
	again := x.uses(seeks, `{"words":"milk"}`)
	ev := x.asked(was + 1)
	if !strings.Contains(ev.Why, "may have been done already") {
		t.Errorf("%+v", ev)
	}
	x.calls(2)
	x.says(ev, false)
	x.hears(again)
	x.calls(2)
}

func TestPictureOfATool(t *testing.T) {
	in := image.NewNRGBA(image.Rect(0, 0, 2560, 640))
	for y := range 640 {
		for x := range 1280 {
			in.Set(x, y, color.NRGBA{200, 0, 0, 255}) // the other half is see-through
		}
	}
	var b bytes.Buffer
	png.Encode(&b, in)
	out, err := smaller(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	got, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil || got.Bounds().Dx() != 1280 || got.Bounds().Dy() != 320 {
		t.Fatal(got.Bounds(), err)
	}
	if r, g, _, _ := got.At(300, 100).RGBA(); r>>8 < 190 || g>>8 > 15 {
		t.Error("the colour is another one", r>>8, g>>8)
	}
	if r, g, bl, _ := got.At(1000, 100).RGBA(); min(r, g, bl)>>8 < 245 {
		t.Error("what is see-through is not white")
	}
	huge, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAw1AAAMNQCAYAAAAAAAAA")
	for name, x := range map[string][]byte{"nothing": nil, "text": []byte("hello"), "huge": huge} {
		if _, err := smaller(x); err == nil {
			t.Errorf("%s is a picture", name)
		}
	}
}

// The name of an action of a tool has two underscores, and so Workmate knows that it is one.
func TestNoToolOfWorkmateLooksLikeOneOfOutside(t *testing.T) {
	list := slices.Concat(tools, []agent.Tool{deskTool})
	for _, role := range []string{"", wire.Coordinator, wire.Lead} {
		list = append(list, roleTools(role)...)
	}
	for _, x := range list {
		if isToolName(x.Name) {
			t.Errorf("%s", x.Name)
		}
	}
	if len(list) < 10 {
		t.Error("the list is not all of them")
	}
}
