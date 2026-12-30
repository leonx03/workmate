package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/wire"
)

// manyCards is a carded desktop on which each task gets a DeskDive of its own.
type manyCards struct {
	carded
	plain bool // a text needs no click
	runs  int  // drivers that began
}

func (m *manyCards) Fetch(context.Context) error { return nil }
func (m *manyCards) Programs() ([]desk.Program, error) {
	return []desk.Program{notesOpen.Program, mailOpen.Program}, nil
}
func (m *manyCards) Start(context.Context) (d DeskDriver, err error) {
	x := newCard(&m.carded)
	m.set(func() {
		m.runs, m.drive, d = m.runs+1, x, x
		if m.plain {
			d = plainDriver{x}
		}
	})
	return d, nil
}

// plainDriver types without a click, until it is ended.
type plainDriver struct{ *cardDriver }

func (d plainDriver) Do(context.Context, desk.Step) error {
	d.c.set(func() { d.c.got = append(d.c.got, d.c.front.Program.Name) })
	<-d.gone
	var tells error
	d.c.set(func() { tells = d.c.tells })
	return cmp.Or(tells, errors.New("DeskDive stopped"))
}

// TestAloneATaskEndsForAPerson: in an app that works alone nobody can let a task go on
// after a person may have taken over. So it ends there, everybody hears why, and a next
// one needs a new yes. It goes all the way through the app, and opens no port.
func TestAloneATaskEndsForAPerson(t *testing.T) {
	looksFast(t, 40*time.Millisecond)
	d := &manyCards{carded: carded{front: notesOpen, yes: make(chan bool, 1)}}
	a := aloneIn(t, t.TempDir(), Options{Ask: true, Desk: d})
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
	if err := a.SetHome(HomeHere, ""); err != nil {
		t.Fatal(err)
	}
	stop := goes(t, a)
	t.Cleanup(func() { stop(); a.opt.Agent.Close() })
	eventually(t, "it is linked", func() bool { return a.LinkState() == Linked })
	home, err := filepath.EvalSymlinks(t.TempDir()) // Windows can give a short name of it
	if err != nil {
		t.Fatal(err)
	}
	linkDirect(t, a, folder(t, home, "work"))
	if err := a.SetDesk(true); err != nil {
		t.Fatal(err)
	}
	var me, made struct{ ID string }
	inWindow(a, "GET", "/api/me", nil, &me)
	eventually(t, "a session begins", func() bool {
		code, _ := inWindow(a, "POST", "/api/sessions", map[string]any{"computer": me.ID, "folder": a.Config().Folders[0].Path, "account": "c", "place": wire.Direct, "text": "think"}, &made)
		return code == 200
	})
	id := made.ID
	eventually(t, "it is at work", func() bool { return a.atWork(id) && a.opt.Agent.Ready(id, "c", "") })

	use := func(in map[string]any) chan agent.Reply {
		out := make(chan agent.Reply, 1)
		b, _ := json.Marshal(in)
		go func() { out <- a.call(id, "", deskTool.Name, b) }()
		return out
	}
	hears := func(out chan agent.Reply) agent.Reply {
		t.Helper()
		select {
		case r := <-out:
			return r
		case <-time.After(10 * time.Second):
			t.Fatal("the model hears nothing")
			return agent.Reply{}
		}
	}
	asked := 0
	starts := func(more map[string]any) {
		t.Helper()
		out := use(map[string]any{"do": "start", "program": "notes", "task": "fill in a field"})
		q := wire.Event{}
		asked++
		eventually(t, "it asks for a new yes", func() bool {
			var got struct{ Events []wire.Event }
			inWindow(a, "GET", "/api/sessions/"+id+"/events", nil, &got)
			n := 0
			for _, ev := range got.Events {
				if ev.Kind == wire.Ask {
					n, q = n+1, ev
				}
			}
			return n == asked
		})
		answer := map[string]any{"id": q.ID, "ok": true}
		for k, v := range more {
			answer[k] = v
		}
		if code, why := inWindow(a, "POST", "/api/sessions/"+id+"/answer", answer, nil); code != 204 {
			t.Fatal(code, why)
		}
		if r := hears(out); !r.OK || !strings.Contains(r.Text, "Approved: Notes") {
			t.Fatalf("%+v", r)
		}
	}
	typing := func() { soon(t, "it types", func() bool { return d.typed() > 0 }) }
	other := func() { d.set(func() { d.front = mailOpen }) }
	text := map[string]any{"do": "type", "text": command.Text}
	key := map[string]any{"do": "key", "keys": []string{"enter"}}
	for _, x := range []struct {
		name     string
		plain    bool
		step, as map[string]any // what is done, and how it was approved
		do       func()
		why      string
	}{
		{"a text without a click", true, text, nil, func() { typing(); other() }, sawOther},
		{"an approved text", false, text, nil, func() { d.yes <- true; typing(); other() }, sawOther},
		{"a text before the click", false, text, nil, other, sawOther},
		{"a key before the click", false, key, map[string]any{"keep": wire.ThisSession}, other, sawOther},
		{"no answer about a text", false, text, nil, func() { d.drive.Kill() }, noAnswer},
		{"no answer about a key", false, key, nil, func() { d.drive.Kill() }, noAnswer},
	} {
		t.Log(x.name)
		d.set(func() { d.front, d.state, d.got, d.plain = notesOpen, "running", nil, x.plain })
		starts(x.as)
		task := a.desks.of(id)
		out := use(map[string]any{"do": "act", "steps": []any{x.step, key}})
		if !x.plain {
			soon(t, "it waits for a click", func() (yes bool) { d.set(func() { yes = d.state == desk.Reviewing }); return })
		}
		x.do()
		r := hears(out)
		why := strings.ToUpper(x.why[:1]) + x.why[1:] + ", so the task on the desktop ended."
		if x.step["do"] == "type" {
			why += " A part of the text can be there."
		}
		if r.OK || !strings.Contains(r.Text, why+" A person may use the computer now.") || !strings.Contains(r.Text, "they can ask for it again") || strings.Contains(r.Text, partThere) != (x.step["do"] == "type") {
			t.Errorf("%s: the model hears: %s", x.name, r.Text)
		}
		<-task.shut
		n := d.typed()
		d.set(func() {
			if d.runs != d.ends {
				t.Errorf("%s: %d DeskDives began, and %d ended", x.name, d.runs, d.ends)
			}
		})
		if a.desks.of(id) != nil || a.guarded() || !a.atWork(id) {
			t.Errorf("%s: task %v, guarded %v, the turn goes on: %v", x.name, a.desks.of(id), a.guarded(), a.atWork(id))
		}
		var now wire.Desktop
		soon(t, "the page hears it", func() bool {
			a.desks.mu.Lock()
			defer a.desks.mu.Unlock()
			now = a.desks.views[id].now
			return now.State == wire.DeskEnded
		})
		if now.Now != why {
			t.Errorf("%s: the page says %q", x.name, now.Now)
		}
		if r := hears(use(map[string]any{"do": "act", "steps": []any{key}})); r.OK || !strings.Contains(r.Text, "no approved task") || d.typed() != n {
			t.Errorf("%s: it goes on: %+v", x.name, r)
		}
	}
	d.set(func() { d.front, d.state, d.got, d.plain = notesOpen, "running", nil, false })
	starts(nil)

	// A desktop that waits again in the same call is news for a page, also when no step
	// of the session came in between.
	needs := func(state string) *wire.Need {
		var got struct {
			Sessions []wire.Session
			Desktops map[string]wire.Desktop
		}
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond) // it goes on without an end
		defer cancel()
		r := httptest.NewRequestWithContext(ctx, "GET", "/api/live", nil)
		r.Header.Set("X-Workmate", "1")
		page := httptest.NewRecorder()
		a.Window(Desktop{LoginURL: func() string { return "" }}).ServeHTTP(page, r)
		_, list, _ := strings.Cut(page.Body.String(), "event: state\ndata: ")
		list, _, _ = strings.Cut(list, "\n")
		json.Unmarshal([]byte(list), &got)
		for _, s := range got.Sessions {
			if s.ID == id && got.Desktops[id].State == state {
				return s.Need
			}
		}
		return nil
	}
	shows := func(state string) (n wire.Need) {
		t.Helper()
		eventually(t, "the page hears that it is at "+state, func() bool {
			x := needs(state)
			if x != nil {
				n = *x
			}
			return x != nil
		})
		return n
	}
	out := use(map[string]any{"do": "act", "steps": []any{text}})
	first := shows(wire.DeskReview)
	d.yes <- true
	typing()
	d.set(func() { d.state = desk.Stuck })
	if next := shows(wire.DeskStuck); next == first || next != shows(wire.DeskStuck) {
		t.Errorf("a page cannot tell a second wait %+v from the first %+v", next, first)
	}
	d.set(func() { d.state = "running" })
	hears(out)
}

// TestAServerThatIsAwayForAMoment: a person can still let the task go on from there, so
// it keeps waiting for that.
func TestAServerThatIsAwayForAMoment(t *testing.T) {
	c, out, _ := waits(t, command)
	c.set(func() { c.front = mailOpen })
	d := &c.app.desks
	soon(t, "it waits for Go on", func() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.views["s"].now.State == wire.DeskPaused })
	links := func(to string) { c.app.mu.Lock(); defer c.app.mu.Unlock(); c.app.link = to }
	links("")
	time.Sleep(5 * deskPace)
	links(Linked)
	c.goesOn(t, out)
}
