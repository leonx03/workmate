package server

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/toolbox/made"
	"github.com/leonx03/workmate/internal/wire"
)

// working makes a session of a person that is at work.
func (n *toolNet) working(pc, folder, account, model, place string) string {
	n.t.Helper()
	x, _, err := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: folder, Account: account, Model: model, Place: place}, "hi", "me")
	if err != nil {
		n.t.Fatal(err)
	}
	return x
}

func (n *toolNet) offers(id string) (out toolbox.Offers) {
	n.t.Helper()
	if code, text := n.says("pc", "key", "GET", "/api/app/tools?session="+id, nil, &out); code != 200 {
		n.t.Fatal(code, text)
	}
	return out
}

func (n *toolNet) call(id string, o toolbox.Offer) wire.ToolCall {
	return wire.ToolCall{ID: strings.ToLower(store.NewID()) + "0123456789abcdef", Session: id, Tool: o.Tool, Action: o.Action.Name, Sum: o.Action.Sum, Use: string(o.Use), Input: []byte(`{"words":"tea"}`)}
}

func (n *toolNet) sends(q wire.ToolCall) (int, string) {
	n.t.Helper()
	return n.says("pc", "key", "POST", "/api/app/tools/calls", q, nil)
}

func (n *toolNet) ends(id string) (out toolbox.Result) {
	n.t.Helper()
	for range 3 {
		if code, text := n.says("pc", "key", "GET", "/api/app/tools/calls/"+id, nil, &out); code == 200 {
			return out
		} else if code != 204 {
			n.t.Fatal(code, text)
		}
	}
	n.t.Fatal("no end")
	return out
}

func TestToolCall(t *testing.T) {
	n := newToolNet(t)
	n.tool("Notes")
	id := n.working(n.pc, "/home/me/Shop/web", "a", "big", wire.Sandbox)
	got := n.offers(id)
	if len(got.Offers) != 1 || got.Rules != wire.ToolRules || got.Offers[0].As != "notes__search_notes" || got.Offers[0].Use != toolbox.Once {
		t.Fatalf("%+v", got)
	}
	q := n.call(id, got.Offers[0])
	if code, text := n.sends(q); code != 200 {
		t.Fatal(code, text)
	}
	if res := n.ends(q.ID); !res.OK || res.End != toolbox.Done || !strings.Contains(res.Text, "Done by the made-up service") {
		t.Errorf("%+v", res)
	}
	// The same ID is never carried out twice, also not after a restart.
	if code, _ := n.sends(q); code != 409 {
		t.Errorf("twice: %d", code)
	}
	if code, _ := n.says("pc", "key", "DELETE", "/api/app/tools/calls/"+q.ID, nil, nil); code != 204 {
		t.Error(code)
	}
	n.again(t, id)
	if code, _ := n.sends(q); code != 409 {
		t.Errorf("twice after a start: %d", code)
	}
	if n := len(n.made.Calls()); n != 1 {
		t.Errorf("%d calls", n)
	}
	// It had its outcome, so the same with another ID asks nothing.
	next := n.call(id, got.Offers[0])
	if code, text := n.sends(next); code != 200 {
		t.Error(code, text)
	}
	n.ends(next.ID)
	for name, change := range map[string]func(*wire.ToolCall){
		"no ID": func(q *wire.ToolCall) { q.ID = "" }, "a path as ID": func(q *wire.ToolCall) { q.ID = "../../../../rules" },
		"too long": func(q *wire.ToolCall) { q.Input = []byte(`{"words":"` + strings.Repeat("a", 33<<10) + `"}`) },
	} {
		q := n.call(id, got.Offers[0])
		change(&q)
		if code, _ := n.sends(q); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
}

// Who gets nothing: the list is empty, and a call that comes all the same is refused.
func TestToolCallThatMayNot(t *testing.T) {
	n := newToolNet(t)
	n.tool("Notes")
	good := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	offer := n.offers(good).Offers[0]
	lead := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	make := func(x wire.Session) string {
		x.Title, x.Computer = "t", n.pc
		id, _, err := n.srv.store.Create(x, "hi", "me")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	turned := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	n.finish(turned, "done")
	if _, err := n.srv.store.Append(turned, wire.Event{Kind: wire.User, Text: "look it up", By: "Lead", From: lead, Account: "a", Model: "big"}); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{
		"another folder":     n.working(n.pc, "/home/me/Other", "a", "big", wire.Sandbox),
		"no linked folder":   n.working(n.pc, "/home/me/else", "a", "big", wire.Sandbox),
		"another model":      n.working(n.pc, "/home/me/Shop", "a", "small", wire.Sandbox),
		"no model":           n.working(n.pc, "/home/me/Shop", "a", "", wire.Sandbox),
		"another account":    n.working(n.pc, "/home/me/Shop", "none", "big", wire.Sandbox),
		"directly":           n.working(n.pc, "/home/me/Shop", "a", "big", wire.Direct),
		"no place":           n.working(n.pc, "/home/me/Shop", "a", "big", ""),
		"an unknown place":   n.working(n.pc, "/home/me/Shop", "a", "big", "sandbox2"),
		"apart":              make(wire.Session{Folder: "/home/me/Shop", Account: "a", Model: "big", Place: wire.Sandbox, Apart: true}),
		"of another session": make(wire.Session{Folder: "/home/me/Shop", Account: "a", Model: "big", Place: wire.Sandbox, Parent: lead}),
		"a turn of another":  turned,
	} {
		if got := n.offers(id); len(got.Offers) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
		if code, text := n.sends(n.call(id, offer)); code != 403 || text != toolOff {
			t.Errorf("%s: %d %s", name, code, text)
		}
	}
	// A session of another computer, one that is not at work, and one that is not there.
	other := n.working(n.laptop, "/home/me/Shop", "a", "big", wire.Sandbox)
	rests := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	n.finish(rests, "done")
	for name, id := range map[string]string{"another computer": other, "at rest": rests, "nothing": "nothing"} {
		if code, _ := n.says("pc", "key", "GET", "/api/app/tools?session="+id, nil, nil); code != 403 {
			t.Errorf("%s: %d", name, code)
		}
		if code, _ := n.sends(n.call(id, offer)); code != 403 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code, _ := n.says("laptop", "key2", "POST", "/api/app/tools/calls", n.call(good, offer), nil); code != 403 {
		t.Errorf("the laptop for a session of the pc: %d", code)
	}
	// An app from before there were tools, and a choice that is stricter by now.
	old := toolHello()
	old.Tools = 0
	n.connect("pc", "key", old)
	if code, _ := n.says("pc", "key", "GET", "/api/app/tools?session="+good, nil, nil); code != 403 {
		t.Errorf("an old app: %d", code)
	}
	if len(n.made.Calls()) != 0 {
		t.Errorf("%+v", n.made.Calls())
	}
}

// holds makes the service wait in the middle of a call.
func (n *toolNet) holds() (in chan struct{}, free func()) {
	in, out := make(chan struct{}, 9), make(chan struct{})
	n.made.Set(func(s *made.Service) {
		s.Say = func(string, string) any { in <- struct{}{}; <-out; return made.Text("late") }
	})
	var once atomic.Bool
	free = func() {
		if once.CompareAndSwap(false, true) {
			close(out)
		}
	}
	n.t.Cleanup(free)
	return in, free
}

func TestUnlinkedDuringACall(t *testing.T) {
	n := newToolNet(t)
	n.tool("Notes")
	id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	offer := n.offers(id).Offers[0]
	// It waits before it is sent: the service is slow with its list, and then the computer goes.
	in, out := make(chan struct{}, 1), make(chan struct{})
	n.srv.tools.Close() // no connection of before
	n.again(t, id)
	n.made.Set(func(s *made.Service) {
		s.Meddle = func(_ http.ResponseWriter, _ *http.Request, method string) bool {
			if method == "tools/list" {
				in <- struct{}{}
				<-out
			}
			return false
		}
	})
	q := n.call(id, offer)
	if code, text := n.sends(q); code != 200 {
		t.Fatal(code, text)
	}
	<-in
	n.do("phone", "", "DELETE", "/api/devices/"+n.pc, nil)
	close(out)
	x := n.srv.toolCalls.get(q.ID)
	<-x.done
	if x.res.End != toolbox.NotSent || len(n.made.Calls()) != 0 {
		t.Errorf("%+v %+v", x.res, n.made.Calls())
	}
	if code, _ := n.says("pc", "key", "GET", "/api/app/tools/calls/"+q.ID, nil, nil); code != 403 {
		t.Errorf("it still hears the outcome: %d", code)
	}
}

// A server that stops before, during and after sending.
func TestAStopAroundACall(t *testing.T) {
	n := newToolNet(t)
	n.tool("Notes")
	id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	offer := n.offers(id).Offers[0]
	// Before: it never came, and does not go any more if it still comes.
	before := n.call(id, offer)
	n.again(t, id)
	if res := n.ends(before.ID); res.End != toolbox.NotSent {
		t.Errorf("before: %+v", res)
	}
	if code, _ := n.sends(before); code != 409 {
		t.Errorf("a call that counts as never sent: %d", code)
	}
	// During: nobody knows, and the same asks a person first.
	in, free := n.holds()
	during := n.call(id, offer)
	n.sends(during)
	<-in
	n.again(t, id)
	free()
	if res := n.ends(during.ID); res.End != toolbox.Unsure || !strings.Contains(res.Text, unsure) {
		t.Errorf("during: %+v", res)
	}
	n.says("pc", "key", "DELETE", "/api/app/tools/calls/"+during.ID, nil, nil) // that takes no doubt away
	n.made.Set(func(s *made.Service) { s.Say = nil })
	same := n.call(id, offer)
	same.Input = []byte(`{ "words" : "tea" }`)
	if code, _ := n.sends(same); code != http.StatusPreconditionRequired {
		t.Errorf("the same after that: %d", code)
	}
	if len(n.made.Calls()) != 1 {
		t.Errorf("%d calls", len(n.made.Calls()))
	}
	other := n.call(id, offer)
	other.Input = []byte(`{"words":"coffee"}`)
	if code, text := n.sends(other); code != 200 {
		t.Errorf("another input: %d %s", code, text)
	}
	n.ends(other.ID)
	same.ID, same.Again = n.call(id, offer).ID, true
	if code, text := n.sends(same); code != 200 {
		t.Errorf("after a yes: %d %s", code, text)
	}
	n.ends(same.ID)
	// After: the outcome was there, but the app did not take it.
	n.again(t, id)
	if res := n.ends(same.ID); res.End != toolbox.Unsure {
		t.Errorf("after: %+v", res)
	}
	if code, _ := n.sends(n.call(id, offer)); code != http.StatusPreconditionRequired {
		t.Errorf("the same, while the app has no outcome: %d", code)
	}
}

func TestAStoppedTurnEndsItsCall(t *testing.T) {
	n := newToolNet(t)
	n.tool("Notes")
	id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	in, _ := n.holds()
	q := n.call(id, n.offers(id).Offers[0])
	n.sends(q)
	<-in
	steps := n.srv.toolCalls.steps()
	if len(steps) != 1 || steps[0].Session != id || steps[0].Tool != "Notes" {
		t.Errorf("%+v", steps)
	}
	n.happen(id, wire.Event{Kind: wire.Stopped})
	x := n.srv.toolCalls.get(q.ID)
	select {
	case <-x.done:
	case <-time.After(5 * time.Second):
		t.Fatal("it goes on")
	}
	if x.res.End != toolbox.Unsure || !strings.Contains(x.res.Text, "The session stopped.") || len(n.srv.toolCalls.steps()) != 0 {
		t.Errorf("%+v", x.res)
	}
}

// An update waits for a call, and takes no new one.
func TestAnUpdateWaitsForACall(t *testing.T) {
	n := newToolNet(t)
	n.tool("Notes")
	id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	offer := n.offers(id).Offers[0]
	in, free := n.holds()
	q := n.call(id, offer)
	n.sends(q)
	<-in
	n.srv.updates.mu.Lock()
	n.srv.updates.now = update{ID: "up", Computer: n.pc, Run: "r1", Phase: wire.UpdateHolding, Since: time.Now().UnixMilli()}
	n.srv.updates.mu.Unlock()
	code, _ := n.asks("/api/app/pause", wire.Paused{ID: "up", Run: "r1", Phase: wire.UpdateParked})
	if got := n.srv.updates.get(); code != 200 || got.Phase != wire.UpdateParked {
		t.Errorf("%d: with a call that goes on it is %s", code, got.Phase)
	}
	if code, text := n.sends(n.call(id, offer)); code != 409 || !strings.Contains(text, tryLater) {
		t.Error(code, text)
	}
	free()
	n.ends(q.ID)
	n.asks("/api/app/pause", wire.Paused{ID: "up", Run: "r1", Phase: wire.UpdateParked})
	if got := n.srv.updates.get(); got.Phase != wire.UpdateReady {
		t.Errorf("without one it is %s", got.Phase)
	}
}
