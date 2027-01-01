package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// givenNet is a toolNet with a tool of which both kinds of actions are on, and a coordinator at work.
type givenNet struct {
	*toolNet
	v    toolbox.View
	boss string
}

func newGivenNet(t *testing.T) *givenNet {
	t.Helper()
	n := &givenNet{toolNet: newToolNet(t)}
	n.v = n.tool("Notes")
	n.all("shop")
	n.boss = n.leads("big", wire.Coordinator)
	t.Cleanup(func() { // nothing that a session keeps, or that a page gets, has a sign-in in it
		b, _ := json.Marshal(n.srv.state())
		n.leaks("the state", string(b))
		filepath.WalkDir(n.dir, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				b, _ := os.ReadFile(path)
				n.leaks(path, string(b))
			}
			return nil
		})
	})
	return n
}

// all turns every action on in a folder.
func (n *givenNet) all(folder string) {
	n.t.Helper()
	v, err := n.srv.tools.View(n.v.ID)
	if err != nil {
		n.t.Fatal(err)
	}
	r := n.rules(v, folder)
	for sum := range r.Actions {
		r.Actions[sum] = toolbox.Once
	}
	if code, text := n.says("pc", "key", "POST", "/api/tools/"+v.ID, r, &n.v); code != 200 {
		n.t.Fatal(code, text)
	}
}

// leads is a session of a person that leads others, at work.
func (n *givenNet) leads(model, role string) string {
	n.t.Helper()
	id, _, err := n.srv.store.Create(wire.Session{Title: "t", Computer: n.pc, Folder: "/home/me/Shop", Account: "a", Model: model, Place: wire.Sandbox, Role: role}, "hi", "me")
	if err != nil {
		n.t.Fatal(err)
	}
	n.begins(id)
	return id
}

// begins lets the app take what waits, so that the turn goes on.
func (n *givenNet) begins(id string) {
	n.t.Helper()
	for _, p := range n.srv.store.Pending(id) {
		n.happen(id, wire.Event{Kind: wire.Got, ID: store.CommandID(p), OK: true})
	}
}

func (n *givenNet) gives(reads bool) []wire.ToolGive {
	return []wire.ToolGive{{Name: "notes", Tool: n.v.ID, Reads: reads}}
}

// starts is what an agent does with start_session, with the yes of a person where that is asked.
func (n *givenNet) starts(q wire.SupervisorAsk) (id, text string) {
	n.t.Helper()
	if q.Text = "do it"; q.Do == "" {
		q.Do = "start"
	}
	q.OK = q.Do != "start"
	got, why := n.ask(q)
	if why != "" || !strings.HasPrefix(got.Text, "Started as ") {
		n.t.Fatalf("%+v %s", got, why)
	}
	n.leaks("the answer", got.Text)
	id = strings.Trim(strings.Fields(got.Text)[2], ".")
	n.begins(id)
	return id, got.Text
}

// under starts one and gives its ID.
func (n *givenNet) under(boss string, give ...wire.ToolGive) string {
	n.t.Helper()
	id, _ := n.starts(wire.SupervisorAsk{Session: boss, Give: give})
	return id
}

// has looks what a session at work gets, and sends each of it. What it does not get is refused too.
func (n *givenNet) has(what, id, want string) {
	n.t.Helper()
	offers := n.offers(id).Offers
	got := "nothing"
	for _, o := range offers {
		if o.Group == toolbox.Reads && got == "nothing" {
			got = "reading"
		} else if o.Group != toolbox.Reads {
			got = "all"
		}
	}
	if got != want {
		n.t.Errorf("%s: it has %s, and not %s", what, got, want)
	}
	v, err := n.srv.tools.View(n.v.ID)
	if err != nil {
		return
	}
	for _, a := range v.Actions {
		q := n.call(id, toolbox.Offer{Tool: v.ID, Action: a.Action, Use: a.Use, Round: v.Round})
		i := slices.IndexFunc(offers, func(o toolbox.Offer) bool { return o.Action.Name == a.Name })
		if i >= 0 {
			q.By = offers[i].By
		}
		switch code, text := n.sends(q); {
		case i >= 0 && code == 200:
			if res := n.ends(q.ID); !res.OK {
				n.t.Errorf("%s: %s: %+v", what, a.Name, res)
			}
			n.says("pc", "key", "DELETE", "/api/app/tools/calls/"+q.ID, nil, nil)
		case i >= 0 || code != 403 || text != toolOff:
			n.t.Errorf("%s: %s: %d %s", what, a.Name, code, text)
		}
	}
}

func (n *givenNet) turns(id string, off bool) {
	n.t.Helper()
	if off {
		n.must(n.srv.tools.Switch(n.v.ID, toolbox.By{ID: n.pc, Name: "pc"}, toolbox.Session{ID: id}, false, nil))
		return
	}
	n.must(n.srv.tools.Forget(id))
}

func (n *givenNet) must(err error) {
	n.t.Helper()
	if err != nil {
		n.t.Fatal(err)
	}
}

// adds writes steps as the server does.
func (n *givenNet) adds(id string, evs ...wire.Event) {
	n.t.Helper()
	_, err := n.srv.store.Append(id, evs...)
	n.must(err)
}

// writes is a message of another session, or of a person without one, that begins a turn.
func (n *givenNet) writes(id, from string) {
	n.t.Helper()
	n.rest(id, "done")
	ev := wire.Event{Kind: wire.User, ID: store.NewID(), Text: "look it up", By: "phone", From: from, Account: "a", Model: n.session(id).Model}
	if from != "" {
		ev.By = wire.Coordinator
	}
	n.adds(id, ev)
	n.begins(id)
}

func TestToolsAlong(t *testing.T) {
	n := newGivenNet(t)
	n.has("who gives", n.boss, "all")
	n.has("without any", n.under(n.boss), "nothing")
	all, says := n.starts(wire.SupervisorAsk{Session: n.boss, Give: n.gives(false)})
	n.has("given", all, "all")
	if !strings.Contains(says, "\nIt got along: Notes. ") || strings.Contains(says, "Not given") {
		t.Error(says)
	}
	reads, says := n.starts(wire.SupervisorAsk{Session: n.boss, Give: n.gives(true)})
	n.has("only reading", reads, "reading")
	if !strings.Contains(says, "\nIt got along: Notes (only reading). ") {
		t.Error(says)
	}
	small, _ := n.starts(wire.SupervisorAsk{Session: n.boss, Model: "small", Give: n.gives(false)})
	n.has("a model without the tool", small, "nothing")
	// It is kept with the session.
	n.again(t, n.boss, all, reads, small)
	n.has("after a start of the server", all, "all")
	n.has("only reading, after it", reads, "reading")
	// Off at who gave it, and on again: at the next call, each time.
	n.turns(n.boss, true)
	for what, id := range map[string]string{"all": all, "reading": reads} {
		n.has(what+", and the giver lost it", id, "nothing")
	}
	n.turns(n.boss, false)
	n.has("the giver has it again", all, "all")
	n.all("other")
	n.has("the tool went to another folder", all, "nothing")
	n.all("shop")
	n.has("and came back", reads, "reading")
	if _, err := n.srv.tools.Remove(t.Context(), n.v.ID, toolbox.By{ID: n.pc, Name: "pc"}); err != nil {
		t.Fatal(err)
	}
	n.has("the tool is removed", all, "nothing")
}

// Who gives along hears the same of a tool that is off and of one that is not there.
func TestWhatWasNotGivenAlong(t *testing.T) {
	n := newGivenNet(t)
	off := n.tool("Hidden")
	if code, text := n.says("pc", "key", "POST", "/api/tools/"+off.ID, n.rules(off, "other"), nil); code != 200 {
		t.Fatal(code, text)
	}
	says := func(boss string, give ...wire.ToolGive) string {
		t.Helper()
		id, text := n.starts(wire.SupervisorAsk{Session: boss, Give: give})
		n.has(text, id, "nothing")
		defer n.rest(id, "done") // the giver has room for a few
		x, err := n.srv.store.Session(id)
		if err != nil || len(x.Along) != 0 {
			t.Errorf("%+v %v", x.Along, err)
		}
		return strings.ReplaceAll(text, id, "ID")
	}
	want := says(n.boss, wire.ToolGive{Name: "linear"})
	if !strings.Contains(want, "\nNot given along: linear. ") || strings.Contains(want, "It got along") {
		t.Error(want)
	}
	for what, tool := range map[string]string{"a tool that is off": off.ID, "an ID that is none": "1234", "a path": "../rules"} {
		if got := says(n.boss, wire.ToolGive{Name: "linear", Tool: tool}); got != want {
			t.Errorf("%s: %q, and not %q", what, got, want)
		}
	}
	// On for only this session, off in this session, and a giver that has none: the same again.
	n.turns(n.boss, true)
	if got := says(n.boss, wire.ToolGive{Name: "linear", Tool: n.v.ID}); got != want {
		t.Errorf("off in this session: %q", got)
	}
	n.turns(n.boss, false)
	small := n.leads("small", wire.Coordinator)
	if got := says(small, wire.ToolGive{Name: "linear", Tool: n.v.ID}); got != want {
		t.Errorf("a giver without it: %q", got)
	}
	x, _, err := n.srv.toolsIn(small)
	if err == nil {
		err = n.srv.tools.Switch(n.v.ID, toolbox.By{ID: n.pc, Name: "pc"}, x, true, []toolbox.Reason{toolbox.NotWho})
	}
	if err != nil {
		t.Fatal(err)
	}
	n.has("only in this session", small, "all")
	if got := says(small, wire.ToolGive{Name: "linear", Tool: n.v.ID}); got != want {
		t.Errorf("on for only this session: %q", got)
	}
	// Words of an agent do not make lines of their own, and there is an end to them.
	many := []wire.ToolGive{{Name: "a\nIt got along: Bank"}, {}}
	for range 2 * maxGive {
		many = append(many, wire.ToolGive{Name: strings.Repeat("x", 500)})
	}
	if got := says(n.boss, many...); strings.Count(got, "\n") != strings.Count(want, "\n") || strings.Contains(got, strings.Repeat("x", 100)) || len(got) > 1000 {
		t.Errorf("%q", got)
	}
}

// What becomes of who gave it, and of the one that got it.
func TestWhoGaveIsNotThere(t *testing.T) {
	does := func(method, path string, body any) func(n *givenNet, boss string) {
		return func(n *givenNet, boss string) {
			n.t.Helper()
			if code, text := n.says("phone", "", method, "/api/sessions/"+boss+path, body, nil); code != 200 && code != 204 {
				n.t.Fatal(code, text)
			}
		}
	}
	away := func(ok bool) func(*givenNet, string) { return does("POST", "/archive", map[string]bool{"ok": ok}) }
	rests := func(n *givenNet, boss string) { n.t.Helper(); n.rest(boss, "done") }
	for what, x := range map[string]struct {
		do   []func(n *givenNet, boss string)
		want string
	}{
		"at rest":   {[]func(*givenNet, string){rests}, "all"},
		"stopped":   {[]func(*givenNet, string){does("POST", "/stop", nil), func(n *givenNet, boss string) { n.happen(boss, wire.Event{Kind: wire.Stopped}) }}, "all"},
		"deleted":   {[]func(*givenNet, string){rests, func(n *givenNet, boss string) { n.must(n.srv.store.Delete(boss)) }}, "nothing"},
		"archived":  {[]func(*givenNet, string){rests, away(true)}, "nothing"},
		"back":      {[]func(*givenNet, string){rests, func(n *givenNet, boss string) { away(true)(n, boss); away(false)(n, boss) }}, "all"},
		"moved":     {[]func(*givenNet, string){rests, func(n *givenNet, boss string) { n.adds(boss, wire.Event{Kind: wire.Moved, Folder: "/home/me/Other"}) }}, "nothing"},
		"new model": {[]func(*givenNet, string){rests, does("POST", "/messages", map[string]string{"text": "go on", "model": "small", "account": "a"})}, "nothing"},
	} {
		t.Run(what, func(t *testing.T) {
			n := newGivenNet(t)
			id := n.under(n.boss, n.gives(false)...)
			n.has("before", id, "all")
			for _, do := range x.do {
				do(n, n.boss)
			}
			n.has(what, id, x.want)
		})
	}
}

// A coordinator, a lead and a session of that lead: nobody has more than the one above.
func TestToolsAlongInAChain(t *testing.T) {
	n := newGivenNet(t)
	lead := func(reads bool) string {
		t.Helper()
		id, _ := n.starts(wire.SupervisorAsk{Session: n.boss, Do: "manage", Give: n.gives(reads)})
		return id
	}
	all := lead(false)
	n.has("the lead", all, "all")
	last := n.under(all, n.gives(false)...)
	n.has("under it", last, "all")
	if got := n.offers(last).Offers; len(got) == 0 || len(got[0].By) != 2 || !slices.Contains(got[0].By, n.boss) || !slices.Contains(got[0].By, all) {
		t.Errorf("%+v", got)
	}
	n.turns(n.boss, true)
	n.has("the first lost it", last, "nothing")
	n.turns(n.boss, false)
	n.turns(all, true)
	n.has("the lead lost it", last, "nothing")
	n.turns(all, false)
	n.rest(all, "done") // the coordinator has room for one that works

	reads := lead(true)
	n.has("a lead with only reading", reads, "reading")
	id, says := n.starts(wire.SupervisorAsk{Session: reads, Give: n.gives(false)})
	n.has("who got only reading gives that", id, "reading")
	if !strings.Contains(says, "Notes (only reading)") {
		t.Error(says)
	}
	none, _ := n.starts(wire.SupervisorAsk{Session: n.boss, Do: "manage"})
	id, says = n.starts(wire.SupervisorAsk{Session: none, Give: n.gives(false)})
	n.has("who got nothing gives nothing", id, "nothing")
	if !strings.Contains(says, "Not given along: notes. ") {
		t.Error(says)
	}
}

// The question about a lead says what it gets, and without the yes nothing starts.
func TestTheQuestionNamesTheTools(t *testing.T) {
	n := newGivenNet(t)
	before := len(n.srv.store.List())
	got, why := n.ask(wire.SupervisorAsk{Session: n.boss, Do: "manage", Text: "do it", Give: append(n.gives(true), wire.ToolGive{Name: "linear"})})
	if why != "" || !strings.Contains(got.Ask, "\nIt gets these tools along: Notes (only reading).\n\nThe message:\n") || strings.Contains(got.Ask, "linear") ||
		len(got.Along) != 1 || got.Along[0] != (wire.ToolAlong{Tool: n.v.ID, Reads: true}) || len(n.srv.store.List()) != before {
		t.Errorf("%+v %s", got, why)
	}
	if got, _ = n.ask(wire.SupervisorAsk{Session: n.boss, Do: "manage", Text: "do it"}); got.Ask == "" || strings.Contains(got.Ask, "tools along") || got.Along != nil {
		t.Errorf("%+v", got)
	}
}

// Whose words a turn has: a person's, or those of another session.
func TestMessagesAndToolsAlong(t *testing.T) {
	n := newGivenNet(t)
	given, none := n.under(n.boss, n.gives(true)...), n.under(n.boss)
	n.writes(given, "")
	n.has("a person writes to a session that was given reading", given, "reading")
	n.writes(none, "")
	n.has("a person writes to a session that was given none", none, "nothing")

	mine := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	n.writes(mine, n.boss)
	n.has("a coordinator writes to a session of a person", mine, "all")
	n.turns(n.boss, true)
	n.has("and it loses the tool in that turn", mine, "nothing")
	n.turns(n.boss, false)
	n.writes(mine, given)
	n.has("one with only reading writes", mine, "reading")
	n.writes(mine, none)
	n.has("one with none writes", mine, "nothing")
	n.writes(mine, "gone")
	n.has("one that is gone", mine, "nothing")
	n.writes(mine, "")
	n.has("a person again", mine, "all")
	elsewhere := n.working(n.pc, "/home/me/Other", "a", "big", wire.Sandbox)
	n.writes(elsewhere, n.boss)
	n.has("a session whose own folder has none", elsewhere, "nothing")
}

// A turn that goes on after a crash, a limit or an update has what it had, and no more.
func TestAlongGoesOn(t *testing.T) {
	n := newGivenNet(t)
	for what, goes := range map[string]func(id string){
		"a crash": func(id string) {
			_, err := n.srv.store.CutOff(id, "restarted")
			n.must(err)
		},
		"an update": func(id string) {
			n.adds(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
			_, err := n.srv.store.GoOnParked(id)
			n.must(err)
		},
		"a limit": func(id string) {
			n.adds(id, wire.Event{Kind: wire.Done, Text: "You reached your limit"}, wire.Event{Kind: wire.Limited, Limited: &wire.AtLimit{Account: "a", Name: "five hours", At: 1}})
			x, err := n.srv.store.Session(id)
			n.must(err)
			_, err = n.srv.store.GoOnLimited(id, x.Limit.Seq, "phone", "a", false)
			n.must(err)
		},
	} {
		for had, id := range map[string]string{"all": n.under(n.boss, n.gives(false)...), "reading": n.under(n.boss, n.gives(true)...), "nothing": n.under(n.boss)} {
			n.adds(id, wire.Event{Kind: wire.Text, Text: "I look."})
			goes(id)
			n.begins(id)
			n.has(what+", with "+had, id, had)
			n.rest(id, "done")
		}
	}
}

// An app of before this, and a session of before it, have no more than they had.
func TestAlongWithAnOlderApp(t *testing.T) {
	n := newGivenNet(t)
	given := n.under(n.boss, n.gives(false)...)
	turned := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	n.writes(turned, n.boss)
	n.has("a newer app", given, "all")
	n.has("a turn in it", turned, "all")
	old := toolHello()
	old.Tools, old.Live = toolbox.FromGiving-1, []string{n.boss, given, turned}
	n.connect("pc", "key", old)
	n.has("what a person began, in an older one", n.boss, "all")
	n.has("what was given, in an older one", given, "nothing")
	n.has("a turn of another, in an older one", turned, "nothing")
	before := n.under(n.boss) // it names no tools
	if x := n.session(before); x.Along != nil {
		t.Errorf("%+v", x.Along)
	}
	n.connect("pc", "key", func() wire.Hello { h := toolHello(); h.Live = []string{n.boss, given, turned, before}; return h }())
	n.has("a session of before", before, "nothing")
	// A call of an app that does not say for whom it looked.
	o := n.offers(given).Offers[0]
	if q := n.call(given, o); len(o.By) != 1 {
		t.Errorf("%+v", o)
	} else if code, text := n.sends(q); code != 403 || text != toolOff {
		t.Error(code, text)
	}
}

// The next lead has what the one before was given, or what its own model has, and the sessions below keep
// theirs within that.
func TestToolsAfterATakeover(t *testing.T) {
	for what, x := range map[string]struct{ model, next, below string }{
		"the same model":                   {"big", "all", "all"},
		"a model that the tool is not for": {"small", "nothing", "nothing"},
	} {
		n := newGivenNet(t)
		lead := n.leads("big", wire.Lead)
		id := n.under(lead, n.gives(false)...)
		n.has(what+", before", id, "all")
		by := n.offers(id).Offers[0]
		n.rest(lead, "done")
		next := n.mustNext(lead, wire.TakeOver{Account: "a", Model: x.model})
		n.begins(next)
		n.has(what+", the next lead", next, x.next)
		n.has(what+", below it", id, x.below)
		// The app looked at its half for the earlier one.
		q := n.call(id, by)
		q.By = by.By
		if code, text := n.sends(q); code != 403 || text != toolOff {
			t.Errorf("%s: %d %s", what, code, text)
		}
		n.writes(next, "")
		n.has(what+", when a person writes to it", next, x.next)
	}
	// A lead that was given only reading, and a yes for only that lead.
	n := newGivenNet(t)
	lead, _ := n.starts(wire.SupervisorAsk{Session: n.boss, Do: "manage", Give: n.gives(true)})
	id := n.under(lead, n.gives(false)...)
	n.rest(lead, "done")
	next := n.mustNext(lead, wire.TakeOver{Account: "a", Model: "big"})
	n.begins(next)
	n.has("the next one was given reading too", next, "reading")
	n.has("below it", id, "reading")

	lead = n.leads("small", wire.Lead)
	x, _, err := n.srv.toolsIn(lead)
	n.must(err)
	n.must(n.srv.tools.Switch(n.v.ID, toolbox.By{ID: n.pc, Name: "pc"}, x, true, []toolbox.Reason{toolbox.NotWho}))
	n.has("on for only this lead", lead, "all")
	n.rest(lead, "done")
	next = n.mustNext(lead, wire.TakeOver{Account: "a", Model: "small"})
	n.begins(next)
	n.has("no yes goes along", next, "nothing")
}

// tells lets one session send a message to another one, with the tool of its agent.
func (n *givenNet) tells(from, to string) {
	n.t.Helper()
	got, why := n.ask(wire.SupervisorAsk{Session: from, Do: "send", To: to, Text: "look it up", OK: true})
	if why != "" || !strings.HasPrefix(got.Text, "Sent.") {
		n.t.Fatalf("%+v %s", got, why)
	}
	n.begins(to)
}

// Words of a session without the tool do not reach it through another one: not with a message, and not with a
// report.
func TestToolsWithAStepInBetween(t *testing.T) {
	n := newGivenNet(t)
	given, none := n.under(n.boss, n.gives(false)...), n.under(n.boss)
	mine := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	n.begins(mine)
	n.rest(mine, "done")
	n.rest(given, "ready")
	n.tells(n.boss, given)
	n.has("a message of a turn of a person", given, "all")
	n.rest(n.boss, "done")
	n.rest(given, "done")
	n.begins(n.boss)
	n.has("a report of who has it", n.boss, "all")

	n.rest(n.boss, "done")
	n.rest(none, "look it up")
	n.begins(n.boss)
	n.has("a report of who has none", n.boss, "nothing")
	n.tells(n.boss, given)
	n.has("and then to one that was given it", given, "nothing")
	n.tells(n.boss, mine)
	n.has("and then to one of a person", mine, "nothing")
	late, _ := n.starts(wire.SupervisorAsk{Session: n.boss, Give: n.gives(false)})
	n.has("and then a new one", late, "nothing")
	look := func(when string) {
		t.Helper()
		n.has(when+", the one that was given it", given, "nothing")
		n.has(when+", the one of a person", mine, "nothing")
	}
	n.rest(n.boss, "done")
	look("the sender is at rest")
	n.srv.Close()
	n.net = newNetIn(t, n.dir)
	h := toolHello()
	h.Live = []string{n.boss, given, none, mine, late}
	n.connect("pc", "key", h)
	look("after a start of the server")

	n.writes(n.boss, "")
	n.has("a person writes to the first again", n.boss, "all")
	n.rest(given, "done")
	n.rest(n.boss, "done")
	n.writes(n.boss, "")
	n.tells(n.boss, given)
	n.has("and that one sends again", given, "all")
	n.rest(n.boss, "done")
	n.rest(given, "I looked")
	n.begins(n.boss)
	n.has("a report of an agent that still has those words", n.boss, "nothing")
}

// What a person turned off in a lead is off in the next one too, until they turn it on there.
func TestWhatIsOffStaysOffAtATakeover(t *testing.T) {
	person := func(n *givenNet, lead string) string {
		n.t.Helper()
		return n.mustNext(lead, wire.TakeOver{Account: "a", Model: "big"})
	}
	coordinator := func(n *givenNet, lead string) string {
		n.t.Helper()
		got, why := n.ask(wire.SupervisorAsk{Session: n.boss, Do: "takeover", To: lead, Text: "go on", OK: true})
		if why != "" {
			n.t.Fatal(why)
		}
		return strings.Trim(strings.Fields(got.Text)[2], ".")
	}
	here := func(n *givenNet, lead string) { // only its computer has it written down
		h := toolbox.Half{Sessions: map[string]map[string]toolbox.Only{lead: {n.v.ID: {Off: true}}}}
		n.srv.toolHalves.put(n.pc, &h)
	}
	for what, x := range map[string]struct {
		off  func(n *givenNet, lead string)
		next func(n *givenNet, lead string) string
	}{
		"by a person":                      {func(n *givenNet, lead string) { n.turns(lead, true) }, person},
		"by a coordinator":                 {func(n *givenNet, lead string) { n.turns(lead, true) }, coordinator},
		"off only there, by a person":      {here, person},
		"off only there, by a coordinator": {here, coordinator},
	} {
		t.Run(what, func(t *testing.T) {
			n := newGivenNet(t)
			lead, _ := n.starts(wire.SupervisorAsk{Session: n.boss, Do: "manage", Give: n.gives(false)})
			id := n.under(lead, n.gives(false)...)
			n.has("before", id, "all")
			x.off(n, lead)
			n.rest(lead, "done")
			next := x.next(n, lead)
			if _, off := n.srv.tools.Just(n.v.ID, toolbox.Session{ID: next}); !off {
				t.Error("it is not off before the first turn")
			}
			n.begins(next)
			n.has("the next lead", next, "nothing")
			n.has("below it", id, "nothing")
			again := person(n, func() string { n.rest(next, "done"); return next }())
			n.happen(again, wire.Event{Kind: wire.Agent, ID: "conversation"})
			n.writes(again, "")
			n.has("the one after that, when a person writes", again, "nothing")
			n.writes(id, "")
			n.has("below it, when a person writes", id, "nothing")
			s, _, err := n.srv.toolsIn(again)
			n.must(err)
			n.must(n.srv.tools.Switch(n.v.ID, toolbox.By{ID: n.pc, Name: "pc"}, s, true, []toolbox.Reason{toolbox.NotNow}))
			n.has("a person turned it on there", again, "all")
			n.has("and then below it", id, "all")
		})
	}
}

// If that cannot be written down, no lead takes over, and nothing is left of one that did not.
func TestNoTakeoverWithoutWhatIsOff(t *testing.T) {
	n := newGivenNet(t)
	lead := n.leads("big", wire.Lead)
	n.turns(lead, true)
	rules := filepath.Join(n.dir, "tools", "rules.json")
	n.rest(lead, "done")
	n.must(os.Rename(rules, rules+".was"))
	n.must(os.Mkdir(rules, 0o700))
	code, _, says := n.net.next(lead, wire.TakeOver{Account: "a", Model: "big"})
	n.must(os.Remove(rules))
	n.must(os.Rename(rules+".was", rules))
	if code != 409 || !strings.Contains(says, "which tools are off") || n.session(lead).Next != "" {
		t.Errorf("%d %s", code, says)
	}
	repair := n.breakDisk(n.srv.opt.Dir, lead)
	code, _, _ = n.net.next(lead, wire.TakeOver{ID: "thenextleadthatneverwas000", Account: "a", Model: "big"})
	repair()
	_, off := n.srv.tools.Just(n.v.ID, toolbox.Session{ID: "thenextleadthatneverwas000"})
	if is := n.session(lead).Next != ""; is != (code == 200) || off != is {
		t.Errorf("%d: took over: %v, off: %v", code, is, off)
	}
}

// The first turn of a next lead has at most what the one before it had, whoever let it take over.
func TestTheFirstTurnAfterATakeover(t *testing.T) {
	for _, by := range []string{"a person", "a coordinator"} {
		for model, want := range map[string]string{"small": "nothing", "big": "all"} {
			n := newGivenNet(t)
			lead, _ := n.starts(wire.SupervisorAsk{Session: n.boss, Do: "manage", Model: model, Give: n.gives(false)})
			n.has(by+", the lead on "+model, lead, want)
			n.rest(lead, "done")
			next := ""
			if by == "a person" {
				next = n.mustNext(lead, wire.TakeOver{Account: "a", Model: "big"})
			} else {
				got, why := n.ask(wire.SupervisorAsk{Session: n.boss, Do: "takeover", To: lead, Model: "big", Text: "go on", OK: true})
				if why != "" {
					t.Fatal(why)
				}
				next = strings.Trim(strings.Fields(got.Text)[2], ".")
			}
			n.begins(next)
			n.has(by+", the first turn after "+model, next, want)
			if got := n.srv.store.BegunBy(next); !slices.Contains(got, lead) || !slices.Contains(got, n.boss) {
				t.Errorf("%s: %q", by, got)
			}
			n.happen(next, wire.Event{Kind: wire.Agent, ID: "conversation"})
			n.writes(next, "")
			n.has(by+", when a person writes after "+model, next, "all")
		}
	}
}
