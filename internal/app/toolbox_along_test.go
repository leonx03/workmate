package app

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// gives is a coordinator that starts a session with these tools, as its agent writes them. It gives the new
// session, at work, and what the agent heard.
func (p *presses) gives(boss string, tools ...any) (id, says string) {
	p.t.Helper()
	r := p.hears(p.useIn(boss, "start_session", startsAlong("", tools...)))
	id, _, _ = strings.Cut(strings.TrimPrefix(r.Text, "Started as "), ".")
	if !r.OK || id == "" {
		p.t.Fatalf("%+v", r)
	}
	p.id = id
	p.goes()
	return id, r.Text
}

func startsAlong(role string, tools ...any) string {
	b, _ := json.Marshal(map[string]any{"task": "look in Notes (waits)", "model": "big", "title": "One", "role": role, "tools": tools})
	return string(b)
}

// forBoth lets both accounts of these tests have the tool: the server chooses one for what another starts.
func (p *presses) forBoth(name string) toolbox.View {
	p.t.Helper()
	return p.offers(name, func(r *toolbox.Rules) {
		r.Who = append(r.Who, toolbox.Who{Kind: wire.Claude, Name: "Second", Models: []string{"big-1"}})
	})
}

func TestAToolGoesAlong(t *testing.T) {
	p := newCards(t)
	v := p.forBoth("Notes")
	boss, _ := p.leads()
	id, says := p.gives(boss, map[string]any{"name": "notes"})
	if !strings.Contains(says, "\nIt got along: Notes") || p.atHand(unchanged) != 1 {
		t.Fatalf("%q, and it has %d", says, p.atHand(unchanged))
	}
	got := p.uses(seeks, `{"words":"tea"}`)
	p.says(p.asked(1), true) // a yes of the coordinator does not go along, so it asks
	if r := p.hears(got); !r.OK {
		t.Errorf("%+v", r)
	}
	p.calls(1)
	// Off in the session that gave it, on this computer: it is over at the next call.
	set := func(session string, on bool, stops ...toolbox.Reason) {
		t.Helper()
		if code, text := p.does("POST", "/app/tools/session", toolInSession{Session: session, Tool: v.ID, On: on, Seen: p.page().Tools[0].Seq, Stops: stops}, nil); code != 200 {
			t.Fatal(code, text)
		}
	}
	set(boss, false)
	if r := p.hears(p.uses(seeks, `{"words":"tea"}`)); r.OK || r.Text != toolOff || p.atHand(unchanged) != 0 {
		t.Errorf("who gave it lost it: %+v", r)
	}
	if r := p.hears(p.useIn(boss, "start_session", startsAlong("", "notes"))); !r.OK || !strings.Contains(r.Text, "Not given along: notes. ") || strings.Contains(r.Text, "It got along") {
		t.Errorf("%+v", r)
	}
	set(boss, true, toolbox.NotNow)
	p.id = id
	if n := p.atHand(unchanged); n != 1 { // with its next message
		t.Errorf("it has %d again", n)
	}
	if r := p.hears(p.uses(seeks, `{"words":"milk"}`)); !r.OK {
		t.Errorf("and it has it again: %+v", r)
	}
	p.calls(2)
}

// The half of this computer counts for who gave it too, also if the server knows nothing of that.
func TestTheGiverOnThisComputer(t *testing.T) {
	p := newCards(t)
	v := p.forBoth("Notes")
	boss, _ := p.leads()
	p.gives(boss, "Notes")
	if p.atHand(unchanged) != 1 {
		t.Fatal("it did not go along")
	}
	o := p.app.toolList(t, p.id)[0]
	if !slices.Equal(o.By, []string{boss}) {
		t.Errorf("%+v", o)
	}
	w := p.app.works.get(p.id)
	for what, id := range map[string]string{"one that is not here": "gone", "one in another folder": "elsewhere"} {
		if id == "elsewhere" {
			was := p.app.works.get(boss)
			was.Folder = filepath.Join(p.dir, "elsewhere")
			p.app.works.change(id, func(w *work) { *w = was })
		}
		o.By = []string{boss, id}
		if p.app.mayHere(w, o) != toolbox.Off {
			t.Errorf("%s: this computer lets it", what)
		}
	}
	// One that is here, in the same folder, with a model that has no yes on this computer.
	was := p.app.works.get(boss)
	p.app.works.change("other", func(w *work) { *w = was })
	if o.By = []string{"other"}; p.app.mayHere(w, o) == toolbox.Off {
		t.Error("the same as who gave it, and this computer does not let it")
	}
	p.app.works.change("other", func(w *work) { w.Real = "small-1" })
	if p.app.mayHere(w, o) != toolbox.Off {
		t.Error("a model without a yes: this computer lets it")
	}
	keepYes(t, p.app, v.ID, nil)
	if r := p.hears(p.uses(seeks, `{}`)); r.OK || r.Text != toolOff {
		t.Errorf("without a yes here: %+v", r)
	}
	p.calls(0)
}

// Another one leads the session since its list came. The app looks at its half for that one, and goes on.
func TestAnotherGiverSinceTheList(t *testing.T) {
	p := newCards(t)
	p.forBoth("Notes")
	boss, _ := p.leads()
	id, _ := p.gives(boss, "Notes")
	other, _ := p.gives(boss, "Notes")
	p.id = id
	p.atHand(unchanged)
	l, _ := p.app.toolLists.get(id)
	l.offers = slices.Clone(l.offers)
	for i := range l.offers {
		l.offers[i].By = []string{other}
	}
	p.app.toolLists.put(id, l)
	got := p.uses(seeks, `{"words":"tea"}`)
	p.says(p.asked(1), true)
	p.says(p.asked(2), true) // that yes was for what another one gave
	if r := p.hears(got); !r.OK {
		t.Errorf("%+v", r)
	}
	if o := p.app.toolList(t, id)[0]; !slices.Equal(o.By, []string{boss}) {
		t.Errorf("%+v", o)
	}
	p.calls(1)
}

// toolList is what an app keeps for a session.
func (a *App) toolList(t *testing.T, session string) []toolbox.Offer {
	t.Helper()
	l, _ := a.toolLists.get(session)
	if len(l.offers) == 0 {
		t.Fatal("no list")
	}
	return l.offers
}

// How agents name a tool, and what is the same to all that is not there.
func TestToolsAlongByName(t *testing.T) {
	p := newCards(t)
	v := p.forBoth("Notes")
	p.starts("c", "think (waits)")
	p.goes()
	p.atHand(unchanged)
	for in, want := range map[string]wire.ToolGive{
		`"notes"`:                                {Name: "notes", Tool: v.ID},
		`{"name":"Notes","only_reading":true}`:   {Name: "Notes", Tool: v.ID, Reads: true},
		`"notes__search_notes"`:                  {Name: "notes__search_notes", Tool: v.ID},
		`" mcp__workmate__notes__search_notes "`: {Name: "mcp__workmate__notes__search_notes", Tool: v.ID},
		`"linear"`:                               {Name: "linear"},
		`""`:                                     {},
		`"mcp__workmate__"`:                      {Name: "mcp__workmate__"},
		`{"name":"note"}`:                        {Name: "note"},
	} {
		var x toolAlong
		if err := json.Unmarshal([]byte(in), &x); err != nil {
			t.Fatal(in, err)
		}
		if got := p.app.toolsAlong(p.id, []toolAlong{x}); len(got) != 1 || got[0] != want {
			t.Errorf("%s: %+v, and not %+v", in, got, want)
		}
	}
	p.app.toolLists.drop(p.id) // as after a start of the app
	if got := p.app.toolsAlong(p.id, []toolAlong{{Name: "notes"}, {Name: "notes"}}); len(got) != 1 || got[0].Tool != v.ID {
		t.Errorf("without a list: %+v", got)
	}
	if got := p.app.toolsAlong("nobody", []toolAlong{{Name: "notes"}}); len(got) != 1 || got[0].Tool != "" {
		t.Errorf("a session that is not here: %+v", got)
	}
	var fields struct{ Tools []toolAlong }
	if json.Unmarshal([]byte(`{"tools":[3]}`), &fields) == nil {
		t.Error("a number is a tool")
	}
}

// On for only this session does not go along, also if only this computer knows that.
func TestOnlyThisSessionAndAlong(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", noFolder)
	p.starts("c", "think (waits)")
	p.goes()
	got := p.wants("Notes", "")
	if code, text := p.answers(p.asked(1), cardJust); code != 200 {
		t.Fatal(code, text)
	}
	p.hears(got)
	if p.atHand(unchanged) != 1 {
		t.Fatal("the yes for this session does not count")
	}
	if got := p.app.toolsAlong(p.id, []toolAlong{{Name: "notes"}}); got[0].Tool != "" {
		t.Errorf("%+v of %s", got, v.ID)
	}
}

// The question about a lead names what it gets. What came on since is not in the yes.
func TestAYesForALeadWithTools(t *testing.T) {
	p := newCards(t)
	v := p.forBoth("Notes")
	boss, _ := p.leads()
	p.id = boss
	p.atHand(unchanged)
	lead := func(n int) (wire.Event, chan agent.Reply) {
		t.Helper()
		got := p.useIn(boss, "start_session", startsAlong("lead", "notes"))
		return p.asked(n), got
	}
	ev, got := lead(1)
	if !strings.Contains(ev.Text+ev.Detail, "It gets these tools along: Notes") {
		t.Errorf("%+v", ev)
	}
	p.says(ev, true)
	if r := p.hears(got); !r.OK || !strings.Contains(r.Text, "\nIt got along: Notes") {
		t.Errorf("%+v", r)
	}
	// The list of the app still has it, and the server does not when it asks.
	list := p.app.toolList(t, boss)
	session := "/api/tools/" + v.ID + "/session"
	p.window("POST", session, map[string]any{"session": boss, "on": false}, &struct{}{})
	p.app.toolLists.put(boss, toolList{offers: list})
	ev, got = lead(2)
	if strings.Contains(ev.Text+ev.Detail, "tools along") {
		t.Errorf("%+v", ev)
	}
	p.window("POST", session, map[string]any{"session": boss, "on": true, "over": []toolbox.Reason{toolbox.NotNow}}, &struct{}{})
	p.says(ev, true)
	if r := p.hears(got); !r.OK || strings.Contains(r.Text, "It got along") || !strings.Contains(r.Text, "Not given along: notes. ") {
		t.Errorf("%+v", r)
	}
}

// A server of before this gives nothing along, and the agent hears that.
func TestAlongWithAnOlderServer(t *testing.T) {
	p := newCards(t)
	p.forBoth("Notes")
	boss, _ := p.leads()
	p.app.toolRules.Store(toolbox.FromGiving - 1)
	r := p.hears(p.useIn(boss, "start_session", startsAlong("", "notes")))
	if !r.OK || !strings.Contains(r.Text, "the server is older than Workmate on this computer") {
		t.Errorf("%+v", r)
	}
}
