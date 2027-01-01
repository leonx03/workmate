package server

import (
	"net/http"
	"slices"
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
	return wire.ToolCall{ID: strings.ToLower(store.NewID()) + "0123456789abcdef", Session: id, Tool: o.Tool, Action: o.Action.Name, Sum: o.Action.Sum, Use: string(o.Use), Round: o.Round, Input: []byte(`{"words":"tea"}`)}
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
	lead := n.working(n.pc, "/home/me/Shop", "a", "small", wire.Sandbox) // which has none itself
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

// A turn that another session began has at most what that one has, for its whole length, in whatever way it
// goes on, and also in what the agent does by itself after it. What a person begins afterwards has all of it.
func TestToolsGoByWhoBeganTheTurn(t *testing.T) {
	n := newToolNet(t)
	n.tool("Notes")
	below := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	offer := n.offers(below).Offers[0]
	none := n.working(n.pc, "/home/me/Shop", "a", "small", wire.Sandbox) // a sender without the tool
	from := none
	st := func() *store.Store { return n.srv.store }
	must := func(evs []wire.Event, err error) {
		t.Helper()
		if err != nil || len(evs) == 0 {
			t.Fatal(evs, err)
		}
	}
	add := func(id string, evs ...wire.Event) { t.Helper(); must(st().Append(id, evs...)) }
	got := func(id string) { // the computer takes what waits, and its turn begins
		t.Helper()
		for _, p := range st().Pending(id) {
			add(id, wire.Event{Kind: wire.Got, ID: store.CommandID(p), OK: true})
		}
	}
	said, done := wire.Event{Kind: wire.Text, Text: "I look."}, wire.Event{Kind: wire.Done}
	open := wire.Event{Kind: wire.Tool, ID: "t", Tool: "Edit"}
	update := wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate}
	by := func(from string) func(string) {
		return func(id string) {
			t.Helper()
			ev := wire.Event{Kind: wire.User, ID: store.NewID(), Text: "look it up", By: "phone", From: from, Account: "a", Model: "big"}
			if from != "" {
				ev.By = wire.Self
			}
			add(id, ev)
		}
	}
	waits, person := func(id string) { t.Helper(); by(from)(id) }, by("") // a report, and a message, that no agent has yet
	report := func(id string) { waits(id); got(id); add(id, said) }
	asks := func(id string) { person(id); got(id); add(id, said) }
	cut := func(id string) { t.Helper(); must(st().CutOff(id, "restarted")) }
	limit := func(id string) {
		t.Helper()
		add(id, wire.Event{Kind: wire.Done, Text: "You reached your limit"}, wire.Event{Kind: wire.Limited, Limited: &wire.AtLimit{Account: "a", Name: "five hours", At: time.Now().UnixMilli()}})
	}
	after := func(id string) { // the limit
		t.Helper()
		x, err := st().Session(id)
		if err != nil || x.Limit == nil {
			t.Fatalf("%+v %v", x, err)
		}
		must(st().GoOnLimited(id, x.Limit.Seq, "phone", "a", false))
		got(id)
	}
	parked := func(id string) { t.Helper(); add(id, update); must(st().GoOnParked(id)); got(id) }
	read := func(id string) {
		t.Helper()
		for _, p := range st().Pending(id) {
			add(id, wire.Event{Kind: wire.Given, ID: store.CommandID(p), OK: true}, wire.Event{Kind: wire.Read, ID: store.CommandID(p)})
		}
	}
	type steps = []func(string)
	is := func(evs ...wire.Event) func(string) { return func(id string) { t.Helper(); add(id, evs...) } }
	ids, may, needs := map[string]string{}, map[string]bool{}, map[string][]string{}
	nobody := []string{"a step before it that cannot be read", "going on with what nobody knows"}
	lists := map[bool]map[string]steps{
		false: {
			"a report":                                    {report},
			"a report that no agent has yet":              {waits},
			"cut off":                                     {report, cut, got},
			"cut off, and not gone on yet":                {report, cut},
			"cut off, and a person lets it go on":         {report, is(open), cut, func(id string) { must(st().GoOn(id, "phone")) }, got},
			"by itself":                                   {report, is(done, said)},
			"by itself, more than once":                   {report, is(done, said, done, said)},
			"an update":                                   {report, parked},
			"an update of what it does by itself":         {report, is(done, said), parked},
			"what ended for an update":                    {report, is(done), func(id string) { must(st().AfterUpdate(id, "This was ended: serve")) }, got},
			"a limit":                                     {report, limit, after},
			"a limit of what it does by itself":           {report, is(done, said), limit, after},
			"a limit, before it goes on":                  {report, func(id string) { must(st().CutOff(id, "restarted", wire.AtLimit{Account: "a", At: 1})) }, after},
			"a limit, and a crash after it":               {report, limit, after, is(said), cut, got},
			"a person writes, and it waits":               {report, person},
			"a person joins it":                           {report, person, read},
			"a person joins, and it is cut off":           {report, person, read, is(said), cut, got},
			"a person joins what it does by itself":       {report, is(done, said), person, read},
			"a person joins it after an update":           {report, is(update), person, read, func(id string) { must(st().GoOnParked(id)) }, got},
			"a report joins what a person began":          {asks, waits, read},
			"a person waited behind a limit, and a crash": {report, person, limit, got, is(said), cut, got},
			"it ends, and then what the limit cut":        {report, person, limit, got, is(said, done), after},
			"by itself, with a person in between":         {report, is(done), asks, is(done, said)},
			"by itself, after a message for nobody": {report, is(done), person, func(id string) {
				add(id, wire.Event{Kind: wire.Got, ID: store.CommandID(st().Pending(id)[0])}, done, said)
			}},
			"a step before it that cannot be read": {asks, is(done, wire.Event{Kind: wire.Lost}, said)},
			"going on with what nobody knows":      {is(wire.Event{Kind: wire.Lost}, wire.Event{Kind: wire.User, ID: "x", Text: "Go on.", By: wire.Self, Cut: wire.CutOff, Account: "a", Model: "big"}), got},
		},
		true: {
			"a person":                                 {asks},
			"a person, not begun yet":                  {report, is(done), person},
			"a person after a report":                  {report, is(done), asks},
			"a person after a cut turn":                {report, is(open), cut, asks},
			"a person after what it did by itself":     {report, is(done, said, done), asks},
			"a person behind a limit":                  {report, person, limit, got, is(said)},
			"a person after a limit":                   {report, limit, asks},
			"a person after a limit, cut off":          {report, limit, asks, cut, got},
			"of a person, cut off":                     {asks, cut, got},
			"of a person, by itself":                   {asks, is(done, said)},
			"of a person, an update":                   {asks, parked},
			"of a person, a limit":                     {asks, limit, after},
			"of a person, and one joins":               {asks, person, read},
			"of a person, by itself, with a new agent": {report, is(done, wire.Event{Kind: wire.Stopped, Text: "ended"}), asks, is(done, said)},
		},
	}
	begin := func(tools bool, more string) {
		for name, steps := range lists[tools] {
			name += more
			id, _, err := st().Create(wire.Session{Title: "t", Computer: n.pc, Folder: "/home/me/Shop", Account: "a", Model: "big", Place: wire.Sandbox, Role: wire.Coordinator}, "hi", "me")
			if err != nil {
				t.Fatal(err)
			}
			got(id)
			add(id, said, done)
			for _, do := range steps {
				do(id)
			}
			ids[name], may[name] = id, tools
		}
	}
	begin(false, "")
	begin(true, "")
	from = below
	begin(false, ", of a sender that has it")
	for name := range lists[false] {
		if !slices.Contains(nobody, name) {
			name += ", of a sender that has it"
			may[name], needs[name] = true, []string{below}
		}
	}
	look := func(when string) {
		for name, id := range ids {
			before := len(n.made.Calls())
			if l := n.offers(id).Offers; len(l) > 0 != may[name] {
				t.Errorf("%s, %s: %d actions", name, when, len(l))
			}
			q := n.call(id, offer)
			if q.By = needs[name]; !may[name] {
				q.By = nil
			}
			switch code, text := n.sends(q); {
			case may[name] && code == 200:
				n.ends(q.ID)
				n.says("pc", "key", "DELETE", "/api/app/tools/calls/"+q.ID, nil, nil) // the app has it
			case may[name] || code != 403 || text != toolOff:
				t.Errorf("%s, %s: %d %s", name, when, code, text)
			}
			if is := len(n.made.Calls()) > before; is != may[name] {
				t.Errorf("%s, %s: at the service: %v", name, when, is)
			}
		}
	}
	look("at once")
	// All of it follows from the steps, so a server that starts knows it too, also of older sessions.
	n.srv.Close()
	n.net = newNetIn(t, n.dir)
	h := toolHello()
	for _, id := range ids {
		h.Live = append(h.Live, id)
	}
	n.connect("pc", "key", h)
	look("after a start")
	// The sender loses it, and so does every turn with its words, at the next call.
	v := n.list().Tools[0]
	if err := n.srv.tools.Switch(v.ID, toolbox.By{ID: n.pc, Name: "pc"}, toolbox.Session{ID: below}, false, nil); err != nil {
		t.Fatal(err)
	}
	for name := range needs {
		may[name] = false
	}
	look("after the sender lost it")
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

// signsAgain is a person who does that with the same account, in the window of a computer.
func (n *toolNet) signsAgain(v toolbox.View) toolbox.View {
	n.t.Helper()
	if code, text := n.says("pc", "key", "POST", "/api/tools/finish", n.signs(v.ID), &v); code != 200 {
		n.t.Fatal(code, text)
	}
	if code, text := n.says("pc", "key", "POST", "/api/tools/"+v.ID+"/same", map[string]any{"seen": v.Seq, "same": true}, &v); code != 200 {
		n.t.Fatal(code, text)
	}
	return v
}

// A call belongs to the sign-in of the list that the app goes by. An app of before this says no number, and
// then the list that this server gave it counts.
func TestACallOfAnEarlierSignIn(t *testing.T) {
	n := newToolNet(t)
	v := n.tool("Notes")
	id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	other := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	sent := 0
	call := func(name, id string, o toolbox.Offer, round, want int) {
		t.Helper()
		q := n.call(id, o)
		q.Round = round
		code, text := n.sends(q)
		if code != want || code == 403 && text != toolOff {
			t.Errorf("%s: %d %s", name, code, text)
		}
		if code == 200 {
			sent++
			if res := n.ends(q.ID); !res.OK {
				t.Errorf("%s: %+v", name, res)
			}
			n.says("pc", "key", "DELETE", "/api/app/tools/calls/"+q.ID, nil, nil)
		}
		if got := len(n.made.Calls()); got != sent {
			t.Errorf("%s: %d calls went out, not %d", name, got, sent)
		}
	}
	o := n.offers(id).Offers[0]
	n.offers(other)
	call("the sign-in of now", id, o, 1, 200)
	call("an older app", id, o, 0, 200)
	n.again(t, id, other)
	call("an older app after a start, while nobody signed in again", id, o, 0, 200)
	n.offers(id)
	n.offers(other)

	v = n.signsAgain(v)
	call("a list of before it", id, o, 1, 403)
	call("an older app with such a list", id, o, 0, 403)
	call("and once more", id, o, 0, 403)
	if o = n.offers(id).Offers[0]; o.Round != 2 {
		t.Fatalf("%+v", o)
	}
	call("the new list", id, o, o.Round, 200)
	call("an older app with the new list", id, o, 0, 200)
	call("an older app, in a session that has no new list", other, o, 0, 403)
	call("the number of before it", id, o, 1, 403)

	n.again(t, id, other)
	call("the number is enough after a start", id, o, o.Round, 200)
	call("an older app after a start: nobody knows which list it has", id, o, 0, 403)
	n.offers(id)
	call("and with a new one", id, o, 0, 200)
	if n.signsAgain(v); len(n.srv.toolRounds.all) != 1 {
		t.Errorf("%+v", n.srv.toolRounds.all)
	}
	call("signed in once more", id, o, 0, 403)
	n.finish(id, "done")
	if code, text := n.says("phone", "", "DELETE", "/api/sessions/"+id, nil, nil); code != 204 || len(n.srv.toolRounds.all) != 0 {
		t.Errorf("a session that is gone: %d %s, %+v", code, text, n.srv.toolRounds.all)
	}
}
