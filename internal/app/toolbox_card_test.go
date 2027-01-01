package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
	"github.com/leonx03/workmate/internal/wordtest"
)

// newCards is a window with sessions in the sandbox that hear and say something.
func newCards(t *testing.T, change ...func(*App)) *presses {
	t.Helper()
	p := newPresses(t, change...)
	ok(t, os.WriteFile(filepath.Join(p.here, "agent"), []byte(filepath.Join(p.dir, "heard")), 0o600))
	t.Cleanup(func() { // the app takes old images away beside its work, and each call makes a file in a folder that goes now
		eventually(t, "the last call of the made-up Docker", func() bool {
			b, _ := os.ReadFile(filepath.Join(p.here, "calls"))
			return strings.Count(string(b), "docker builder prune") >= 2 && strings.Contains(string(b), "/opt/box/enter login")
		})
	})
	return p
}

// wants is an agent that asks for a tool.
func (p *presses) wants(service, why string) chan agent.Reply {
	b, _ := json.Marshal(map[string]string{"service": service, "why": why})
	return p.uses(askTool.Name, string(b))
}

// card is an open card as the window of this computer shows it.
func (p *presses) card(ev wire.Event) (c wire.ToolCard) {
	p.t.Helper()
	if code, text := p.does("GET", "/app/tools/card?session="+p.id+"&id="+ev.ID, nil, &c); code != 200 {
		p.t.Fatal(code, text)
	}
	return c
}

// presses answers a card with yes, just as it is now.
func (p *presses) answers(ev wire.Event, how string) (int, string) {
	p.t.Helper()
	return p.does("POST", "/app/tools/card", cardAnswer{Session: p.id, ID: ev.ID, Sum: p.card(ev).Sum, How: how}, nil)
}

// refuses is a person who says not now, in the window.
func (p *presses) refuses(ev wire.Event) {
	p.t.Helper()
	if code, text := p.does("POST", "/api/sessions/"+p.id+"/answer", map[string]any{"id": ev.ID, "ok": false}, nil); code != 204 {
		p.t.Fatal(code, text)
	}
}

// ends lets the turn of a message with (waits) end.
func (p *presses) ends() { putFile(p.t, filepath.Join(p.dir, "heard.goes")) }

// offer has a tool that is there, and that no folder of this computer has.
func (p *presses) offers(name string, change func(*toolbox.Rules)) (v toolbox.View) {
	p.t.Helper()
	v, r := p.adds(name)
	r.Seen = v.Seq
	change(&r)
	p.does("POST", "/app/tools/"+v.ID, r, &v)
	return p.page().Tools[0].View
}

func noFolder(r *toolbox.Rules) { r.Folders = []string{} }

// goneOn are the messages with which a session went on after a card.
func (p *presses) goneOn() (out []wire.Event) {
	for _, ev := range p.events(p.phone, p.id) {
		if ev.Kind == wire.User && ev.Pressed == wire.PressedTool {
			out = append(out, ev)
		}
	}
	return out
}

func (p *presses) only(id string) (x toolbox.Only, is bool) {
	x, is = p.app.yesHere.of(p.app.toolLink()).Sessions[p.id][id]
	return x, is
}

func TestACardForOneSession(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", noFolder)
	was, yes := shownAs(v), p.app.yesHere.of(p.app.toolLink()).Tools[v.ID]
	p.starts("c", "look in Notes (waits)")
	if p.atHand(unchanged) != 0 {
		t.Fatal("it has the tool already")
	}
	got := p.wants("notes", "to read\nwhat is there")
	ev := p.asked(1)
	if c := ev.Card; ev.Tool != wire.AskTool || ev.Text != "notes" || !ev.Here || c == nil || c.Is != wire.CardNeed || c.Name != "Notes" || c.Tool != v.ID || c.Why != "to read what is there" ||
		c.Named != "yes" || c.Led || c.Left || c.Direct || c.Computer != "pc" || c.Folder != "work" || c.Account != "Seat" || c.Model != "big-1" || !c.Just || !c.More || len(c.Does) == 0 ||
		!slices.Equal(c.Stops, []string{string(toolbox.NotFolder)}) {
		t.Fatalf("%+v %+v", ev, ev.Card)
	}
	if r := p.hears(p.wants("other", "")); r.OK || r.Text != toolWaiting {
		t.Errorf("a second one beside it: %+v", r)
	}
	if code, text := p.does("POST", "/api/sessions/"+p.id+"/answer", map[string]any{"id": ev.ID, "ok": true}, nil); code != 400 || text != errCardHow.Error() {
		t.Errorf("a yes that does not say for how long: %d %s", code, text)
	}
	if code, text := p.answers(ev, cardJust); code != 200 {
		t.Fatal(code, text)
	}
	if r := p.hears(got); !r.OK || r.Text != toolTurnedOn {
		t.Errorf("%+v", r)
	}
	if p.atHand(unchanged) != 1 || p.atHand(directly) != 0 || p.atHand(func(w *work) { w.Real = "small-1" }) != 0 || p.atHand(func(w *work) { w.Account = "d" }) != 0 {
		t.Error("it is on for more, or for nothing")
	}
	now := p.page().Tools[0].View
	if r := shownAs(now); fmt.Sprint(r.Folders, r.Who, r.Actions, r.Computers) != fmt.Sprint(was.Folders, was.Who, was.Actions, was.Computers) || fmt.Sprint(p.app.yesHere.of(p.app.toolLink()).Tools[v.ID]) != fmt.Sprint(yes) {
		t.Errorf("the tool itself changed: %+v", r)
	}
	// It goes on by itself when its turn is over, and its actions still ask.
	p.ends()
	eventually(t, "it goes on", func() bool { return p.times("Notes is on now") == 1 })
	if on := p.goneOn(); len(on) != 1 || on[0].By != wire.Self || on[0].Anew {
		t.Errorf("%+v", on)
	}
	p.rests()
	first := p.id
	p.starts("c", "think")
	if p.atHand(unchanged) != 0 {
		t.Error("another session has it too")
	}
	p.id = first
	if code, text := p.do(p.phone, "DELETE", "/api/sessions/"+first, nil, nil); code != 204 {
		t.Fatal(code, text)
	}
	eventually(t, "the choice goes with the session", func() bool { _, is := p.only(v.ID); return !is })
}

// The yes of a card that lasts is for the folder that it names, and a question of an action stays one.
func TestACardForTheFolder(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", noFolder)
	o := p.laptop()
	p.starts("c", "think (waits)")
	got := p.wants("Notes", "")
	ev := p.asked(1)
	if c := p.card(ev); c.Named != "no" || !c.More || c.Whole != nil {
		t.Errorf("%+v", c)
	}
	if code, text := p.answers(ev, cardFolder); code != 200 {
		t.Fatal(code, text)
	}
	if r := p.hears(got); !r.OK {
		t.Errorf("%+v", r)
	}
	if now := p.page().Tools[0].View; !slices.Equal(now.Folders, []string{"work"}) || !slices.EqualFunc(now.Who, v.Who, func(a, b toolbox.Who) bool { return a.Name == b.Name && slices.Equal(a.Models, b.Models) }) {
		t.Errorf("%+v", now)
	}
	if _, is := p.only(v.ID); is {
		t.Error("there is one of the session too")
	}
	p.page()
	if f := o.app.yesHere.of(o.app.toolLink()); len(f.Tools)+len(f.Sessions) != 0 {
		t.Errorf("another computer has a yes now: %+v", f)
	}
	p.ends()
	eventually(t, "it goes on", func() bool { return p.times("Notes is on now") == 1 })
	p.rests()
	p.starts("c", "think")
	if p.atHand(unchanged) != 1 || p.atHand(directly) != 0 {
		t.Error("another session of that folder does not have it, or one outside the sandbox does")
	}
	read := p.uses(seeks, `{}`)
	if ev := p.asked(1); ev.Tool != seeks {
		t.Errorf("%+v", ev)
	} else {
		p.says(ev, false)
	}
	p.hears(read)
	p.calls(0)
}

// A tool that is off on a computer: the yes for that one shows all that it gets with it.
func TestACardForThisComputer(t *testing.T) {
	p := newCards(t)
	o := p.laptop()
	v := o.adds("Notes")
	if r := rulesOf(v); true {
		r.Computers = []string{o.id}
		if code, text := o.does("POST", "/api/tools/"+v.ID, r, &v); code != 200 {
			t.Fatal(code, text)
		}
	}
	p.starts("c", "think (waits)")
	got := p.wants("Notes", "")
	ev := p.asked(1)
	c := p.card(ev)
	if !slices.Contains(c.Stops, string(toolbox.NotComputer)) || !c.Just || !c.More || c.Whole == nil || !slices.Equal(c.Whole.Folders, []string{"work"}) || len(c.Whole.Who) != 1 {
		t.Fatalf("%+v %+v", c, c.Whole)
	}
	// What the card says can change while a person looks at it, here from another computer.
	o.sets(func(r *toolbox.Rules) { r.Folders = []string{"other"} })
	if code, text := p.does("POST", "/app/tools/card", cardAnswer{Session: p.id, ID: ev.ID, Sum: c.Sum, How: cardFolder}, nil); code != 409 || text != toolbox.ErrOther.Error() {
		t.Errorf("%d %s", code, text)
	}
	o.sets(func(r *toolbox.Rules) { r.Folders = []string{"work"} })
	if p.atHand(unchanged) != 0 {
		t.Fatal("a refused yes did something")
	}
	if code, text := p.answers(ev, cardFolder); code != 200 {
		t.Fatal(code, text)
	}
	p.hears(got)
	if p.atHand(unchanged) != 1 || p.isHere().Is != toolbox.IsOn {
		t.Errorf("%+v", p.isHere())
	}
}

// Only the window of the computer itself says yes here: no other computer, no session that has the mouse, and
// no phone that does not say to what: see TestACardAnsweredOnAPhone.
func TestWhoSaysYesToACard(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", noFolder)
	p.starts("c", "think (waits)")
	got := p.wants("Notes", "")
	ev := p.asked(1)
	c := p.card(ev)
	yes := cardAnswer{Session: p.id, ID: ev.ID, Sum: c.Sum, How: cardJust}
	none := func(what string) {
		t.Helper()
		if _, is := p.only(v.ID); is || p.atHand(unchanged) != 0 || !p.app.isCard(p.id, ev.ID) {
			t.Errorf("%s: it is on, or the card is gone", what)
		}
	}
	for _, body := range []map[string]any{{"id": ev.ID, "ok": true}, {"id": ev.ID, "ok": true, "keep": wire.ThisSession}, {"id": ev.ID, "ok": true, "how": cardJust}} {
		if code, _ := p.do(p.phone, "POST", "/api/sessions/"+p.id+"/answer", body, nil); code < 400 {
			t.Errorf("a phone said yes: %d", code)
		}
		none("a phone")
	}
	on := map[string]any{"session": p.id, "on": true, "over": []string{string(toolbox.NotFolder)}}
	if code, _ := p.do(p.phone, "POST", "/api/tools/"+v.ID+"/session", on, nil); code != 409 {
		t.Errorf("a phone that does not say what it saw turned it on: %d", code)
	}
	o := p.laptop()
	if code, _ := o.does("POST", "/api/tools/"+v.ID+"/session", on, nil); code != 403 {
		t.Errorf("another computer turned it on: %d", code)
	}
	if code, _ := inWindow(o.app, "POST", "/app/tools/card", yes, nil); code != 409 {
		t.Errorf("the window of another computer: %d", code)
	}
	none("another computer")
	p.app.guard(1)
	if code, text := p.does("POST", "/app/tools/card", yes, nil); code != 403 {
		t.Errorf("while a session has the mouse: %d %s", code, text)
	}
	p.app.guard(-1)
	for _, bad := range []cardAnswer{{Session: "x", ID: ev.ID, Sum: c.Sum, How: cardJust}, {Session: p.id, ID: "x", Sum: c.Sum, How: cardJust}, {Session: p.id, ID: ev.ID, Sum: c.Sum}, {Session: p.id, ID: ev.ID, Sum: c.Sum, How: cardAnew}, {Session: p.id, ID: ev.ID, How: cardJust}, {Session: p.id, ID: ev.ID, Sum: c.Sum, How: "always"}} {
		if code, _ := p.does("POST", "/app/tools/card", bad, nil); code != 409 {
			t.Errorf("%+v: %d", bad, code)
		}
	}
	none("another answer")
	p.do(p.phone, "POST", "/api/sessions/"+p.id+"/answer", map[string]any{"id": ev.ID, "ok": false}, nil)
	if r := p.hears(got); r.OK || r.Text != toolNotOn {
		t.Errorf("a no on a phone: %+v", r)
	}
	if code, _ := p.does("POST", "/app/tools/card", yes, nil); code != 409 || len(p.goneOn()) != 0 {
		t.Errorf("a yes after the no: %d", code)
	}
}

// An agent hears the same whether a tool is off, is not there, or is there and hidden.
func TestAnAgentDoesNotHearWhatThereIs(t *testing.T) {
	p := newCards(t)
	p.offers("Notes", noFolder)
	p.starts("c", "think (waits)")
	said := map[string]bool{}
	hears := func(name string, n int, answer func(wire.Event)) {
		t.Helper()
		got := p.wants(name, "")
		answer(p.asked(n))
		said[fmt.Sprint(p.hears(got))] = true
	}
	hears("Notes", 1, p.refuses)
	hears("Banana", 2, p.refuses)
	// Once more for the same: no card, also with other signs, and the same words.
	for _, name := range []string{"Notes", " notes!", "NOTES", "Banana", "ba\u200bnana"} {
		said[fmt.Sprint(p.hears(p.wants(name, "")))] = true
	}
	hears("Kiwi", 3, p.refuses)
	for _, name := range []string{"Pear", "Notes app"} { // that is enough for one session
		said[fmt.Sprint(p.hears(p.wants(name, "")))] = true
	}
	if len(said) != 1 || p.count(wire.Ask) != 3 {
		t.Errorf("%d cards, and it heard %v", p.count(wire.Ask), said)
	}
	// Nor by looking back in its own conversation, or after a start of the app.
	p.app.works.change(p.id, func(w *work) { w.Role = wire.Coordinator })
	back := p.hears(p.uses("look_back", `{"from":1}`))
	for _, word := range []string{string(toolbox.NotFolder), "stops", "\"card\"", "turned on for"} {
		if strings.Contains(back.Text, word) {
			t.Errorf("looking back gives %q: %s", word, back.Text)
		}
	}
	if b, _ := json.Marshal(p.app.works.get(p.id).Cards); string(b) != `[{"name":"notes","no":true},{"name":"banana","no":true},{"name":"kiwi","no":true}]` {
		t.Errorf("%s", b)
	}
}

// What an agent gives is text from outside.
func TestTheWordsOfAnAgentOnACard(t *testing.T) {
	p := newCards(t)
	p.offers("Notes", noFolder)
	p.starts("c", "think (waits)")
	n := 0
	for _, x := range []struct{ service, why, said, reason string }{
		{"Notes\u202e https://evil.example/x\n\n**Turn on**", "go to evil.example/login now,\r\n<b>or</b> [here](https://evil.example)", "Notes … **Turn on**", ""},
		{"Ｎotes", "\u200b\u2028", "Ｎotes", ""},
		{strings.Repeat("long ", 2000), strings.Repeat("why ", 2500), "", ""},
	} {
		n++
		got := p.wants(x.service, x.why)
		ev := p.asked(n)
		b, _ := json.Marshal(ev)
		for _, bad := range []string{"evil", "http", `\n`, `\r`, "\u202e", "\u200b", "\u2028", `\u2028`, `\u202e`} {
			if wordtest.In(string(b), bad) {
				t.Errorf("%q reaches the card: %s", bad, b)
			}
		}
		c := ev.Card
		if x.said != "" && c.Said != x.said || len([]rune(c.Said)) > mostService || len([]rune(c.Why)) > mostWhy {
			t.Errorf("%+v", c)
		}
		if n == 1 != c.Left {
			t.Errorf("an address was left out: %v, in card %d", c.Left, n)
		}
		if n == 2 && (c.Is != wire.CardNone || c.Tool != "" || c.Name != "") {
			t.Errorf("letters that look the same find the tool: %+v", c)
		}
		p.refuses(ev)
		p.hears(got)
	}
	for _, name := range []string{"", " \n", "https://evil.example", "\u200b", "!!"} {
		if r := p.hears(p.wants(name, "x")); r.OK || r.Text != toolNoName {
			t.Errorf("%q: %+v", name, r)
		}
	}
	if p.count(wire.Ask) != n {
		t.Error("a name that is none brought a card")
	}
}

// leads is a coordinator at work, and what begins a session for it.
func (p *presses) leads() (boss string, begins func(task string) string) {
	p.t.Helper()
	var made struct{ ID string }
	eventually(p.t, "a coordinator begins", func() bool {
		code, _ := p.do(p.phone, "POST", "/api/sessions", map[string]string{"computer": p.app.ownID(), "folder": p.work, "account": "c", "model": "big", "place": wire.Sandbox, "role": wire.Coordinator, "text": "think"}, &made)
		return code == 200
	})
	boss = made.ID
	eventually(p.t, "it is at work", func() bool { return p.app.opt.Agent.Working(boss) })
	return boss, func(task string) string {
		p.t.Helper()
		b, _ := json.Marshal(map[string]string{"task": task, "model": "big", "title": "One"})
		r := p.hears(p.useIn(boss, "start_session", string(b)))
		id, _, _ := strings.Cut(strings.TrimPrefix(r.Text, "Started as "), ".")
		if !r.OK {
			p.t.Fatalf("%+v", r)
		}
		return id
	}
}

// A card of a turn that another session began gives the tool to that session alone. It works there in
// a turn that began with a person.
func TestACardUnderACoordinator(t *testing.T) {
	p := newCards(t)
	p.offers("Notes", func(r *toolbox.Rules) { // the server chooses the account of what a coordinator starts
		r.Who = append(r.Who, toolbox.Who{Kind: wire.Claude, Name: "Second", Models: []string{"big-1"}})
	})
	_, begins := p.leads()
	p.id = begins("look in Notes (waits)")
	p.goes()
	if p.atHand(unchanged) != 0 {
		t.Fatal("it has tools from the start")
	}
	got := p.wants("Notes", "")
	ev := p.asked(1)
	if c := p.card(ev); !c.Led || c.Named != "no" || !c.Just || c.More || !slices.Equal(c.Stops, []string{string(toolbox.NotGiven)}) {
		t.Fatalf("%+v", c)
	}
	if code, _ := p.answers(ev, cardFolder); code != 409 {
		t.Error("the folder has it already, so there is no such yes:", code)
	}
	if code, text := p.answers(ev, cardJust); code != 200 {
		t.Fatal(code, text)
	}
	p.hears(got)
	if p.atHand(unchanged) != 1 {
		t.Error("the yes of a person for this session does not count")
	}
	p.ends()
	eventually(t, "it goes on", func() bool { return p.times("Notes is on now") == 1 })
	p.id = begins("look there too (waits)")
	p.goes()
	if p.atHand(unchanged) != 0 {
		t.Error("the next one of that coordinator has it too")
	}
}

// The line above a conversation: off for one session, and on again.
func TestToolOnAndOffInOneSession(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", func(*toolbox.Rules) {})
	p.starts("c", "think (waits)")
	line := func() (out struct {
		Tools []struct {
			ID    string
			On    bool
			Just  bool
			Stops []toolbox.Reason
			Seq   int
		}
	}) {
		t.Helper()
		if code, text := p.do(p.phone, "GET", "/api/sessions/"+p.id+"/tools", nil, &out); code != 200 {
			t.Fatal(code, text)
		}
		return out
	}
	set := func(on bool, stops ...toolbox.Reason) (int, string) {
		return p.does("POST", "/app/tools/session", toolInSession{Session: p.id, Tool: v.ID, On: on, Seen: p.page().Tools[0].Seq, Stops: stops}, nil)
	}
	if got := line(); len(got.Tools) != 1 || !got.Tools[0].On || p.atHand(unchanged) != 1 {
		t.Fatalf("%+v", got)
	}
	if code, text := set(false); code != 200 {
		t.Fatal(code, text)
	}
	if got := line(); got.Tools[0].On || p.atHand(unchanged) != 0 || !slices.Equal(got.Tools[0].Stops, []toolbox.Reason{toolbox.NotNow}) {
		t.Errorf("%+v", got)
	}
	if r := p.hears(p.uses(seeks, `{}`)); r.OK {
		t.Errorf("%+v", r)
	}
	if code, _ := set(true, toolbox.NotFolder); code != 409 {
		t.Error("a yes to something else than the line said:", code)
	}
	p.app.guard(1)
	if code, _ := set(true, toolbox.NotNow); code != 403 {
		t.Error("on while a session has the mouse:", code)
	}
	p.app.guard(-1)
	if code, text := set(true, toolbox.NotNow); code != 200 {
		t.Fatal(code, text)
	}
	if got := line(); !got.Tools[0].On || p.atHand(unchanged) != 1 {
		t.Errorf("%+v", got)
	}
	p.calls(0)
	p.ends()
	p.rests()
}

// A name that has no tool yet: a person adds it from the card, and then the card is about that.
func TestACardForAToolThatIsAdded(t *testing.T) {
	p := newCards(t)
	p.starts("c", "think (waits)")
	got := p.wants("Gmail", "to read the mail")
	ev := p.asked(1)
	if c := p.card(ev); c.Is != wire.CardNone || c.Name != "Gmail" || c.Just || c.More {
		t.Fatalf("%+v", c)
	}
	if code, _ := p.answers(ev, cardJust); code != 409 {
		t.Error("a yes to a tool that is not there:", code)
	}
	v, _ := p.adds("Mail of mine")
	if c := p.card(ev); c.Is != wire.CardNone {
		t.Errorf("a tool with another name is taken for it: %+v", c)
	}
	if code, text := p.does("POST", "/app/tools/card", cardAnswer{Session: p.id, ID: ev.ID, How: cardTool, Tool: v.ID}, nil); code != 200 {
		t.Fatal(code, text)
	}
	if c := p.card(ev); c.Is != wire.CardNeed || c.Tool != v.ID || len(c.Stops) != 0 {
		t.Errorf("%+v", c)
	}
	if code, text := p.answers(ev, cardJust); code != 200 {
		t.Fatal(code, text)
	}
	if r := p.hears(got); !r.OK || r.Text != toolTurnedOn || p.atHand(unchanged) != 1 {
		t.Errorf("%+v", r)
	}
}

// Nobody answers: that is no no, so it may ask once more, and a yes that comes later is too late.
func TestACardThatNobodyAnswers(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", noFolder)
	p.starts("c", "think (waits)")
	got := p.wants("Notes", "")
	ev := p.asked(1)
	yes := cardAnswer{Session: p.id, ID: ev.ID, Sum: p.card(ev).Sum, How: cardJust}
	p.app.opt.Agent.LeaveOut(p.id, ev.ID)
	if r := p.hears(got); r.OK || r.Text != wire.NobodyText {
		t.Errorf("%+v", r)
	}
	if code, _ := p.does("POST", "/app/tools/card", yes, nil); code != 409 {
		t.Error("a yes that came too late:", code)
	}
	if _, is := p.only(v.ID); is || len(p.goneOn()) != 0 {
		t.Error("it is on")
	}
	got = p.wants("Notes", "")
	p.refuses(p.asked(2))
	p.hears(got)
}

// An older server makes no cards, so an agent does not get the tool that asks.
func TestNoCardWithAnOlderServer(t *testing.T) {
	p := newCards(t)
	p.offers("Notes", noFolder)
	p.starts("c", "think (waits)")
	has := func() bool { return p.app.mayAskTool(p.app.works.get(p.id)) }
	if !has() {
		t.Error("not even as it should be")
	}
	p.app.toolRules.Store(2)
	if r := p.hears(p.wants("Notes", "")); has() || r.OK || r.Text != toolNotOn || p.count(wire.Ask) != 0 {
		t.Errorf("%+v", r)
	}
}

// What changes between the card and the yes, or after it, ends that yes.
func TestACardWhenThingsChange(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", noFolder)
	p.starts("c", "think (waits)")
	got := p.wants("Notes", "")
	ev := p.asked(1)
	sum := p.card(ev).Sum
	says := func() int {
		code, _ := p.does("POST", "/app/tools/card", cardAnswer{Session: p.id, ID: ev.ID, Sum: sum, How: cardJust}, nil)
		return code
	}
	for name, x := range map[string][2]func(*work){
		"the model":   {func(w *work) { w.Real = "small-1" }, func(w *work) { w.Real = "big-1" }},
		"the account": {func(w *work) { w.Account = "d" }, func(w *work) { w.Account = "c" }},
		"the place":   {func(w *work) { w.Place = wire.Direct }, func(w *work) { w.Place = wire.Sandbox }},
	} {
		p.app.works.change(p.id, x[0])
		if code := says(); code != 409 {
			t.Errorf("%s: a yes to what the card did not show: %d", name, code)
		}
		p.app.works.change(p.id, x[1])
	}
	if code := says(); code != 200 {
		t.Fatal(code)
	}
	p.hears(got)
	if p.atHand(unchanged) != 1 {
		t.Fatal("it is not on")
	}
	// Another account at the service is something else than the person said yes to.
	o := p.laptop()
	o.signs(v)
	if p.atHand(unchanged) != 0 {
		t.Error("the yes counts for another sign-in")
	}
}

// Stop on the second question of Codex: the tool is on, and nothing goes on by itself.
func TestStopBetweenTheTwoCardsOfCodex(t *testing.T) {
	p := newCards(t, codexed(t))
	ok(t, p.app.Change("me", true, false, wire.Change{Folder: p.work, Account: "g", What: wire.Who, To: wire.Yes}))
	p.offers("Notes", noFolder)
	p.starts("g", "think (waits)")
	got := p.wants("Notes", "")
	if code, text := p.answers(p.asked(1), cardJust); code != 200 {
		t.Fatal(code, text)
	}
	next := p.asked(2)
	sum := p.card(next).Sum
	if code, text := p.do(p.phone, "POST", "/api/sessions/"+p.id+"/stop", nil, nil); code != 204 {
		t.Fatal(code, text)
	}
	p.ends() // this made-up Codex only listens between its turns
	if r := p.hears(got); r.OK {
		t.Errorf("%+v", r)
	}
	if code, _ := p.does("POST", "/app/tools/card", cardAnswer{Session: p.id, ID: next.ID, Sum: sum, How: cardAnew}, nil); code != 409 || len(p.goneOn()) != 0 {
		t.Error("it goes on after Stop:", code)
	}
}

// codexed gives an app an account of Codex before it starts.
func codexed(t *testing.T) func(*App) {
	self, err := os.Executable()
	ok(t, err)
	return func(a *App) {
		a.opt.Agent.Codex = self
		a.keep(func(c *Config) {
			c.Accounts = append(slices.Clone(c.Accounts), agent.Account{ID: "g", Name: "Other", Kind: wire.OpenAI, Sandbox: true, Dir: folder(t, a.opt.Dir, "other")})
		})
		(&memoryTest{App: a}).names("g", "big", "gpt-big")
	}
}

// A conversation of Codex learns its tools when it begins. So after the yes a person chooses: a new
// conversation in the same session, or stay without the tool.
func TestACardInCodex(t *testing.T) {
	for _, anew := range []bool{true, false} {
		t.Run(fmt.Sprint("a new conversation: ", anew), func(t *testing.T) {
			p := newCards(t, codexed(t))
			ok(t, p.app.Change("me", true, false, wire.Change{Folder: p.work, Account: "g", What: wire.Who, To: wire.Yes}))
			v := p.offers("Notes", noFolder)
			p.starts("g", "the first thing (waits)")
			was := p.app.works.get(p.id)
			got := p.wants("Notes", "")
			ev := p.asked(1)
			if code, text := p.answers(ev, cardJust); code != 200 {
				t.Fatal(code, text)
			}
			next := p.asked(2)
			if c := next.Card; next.Tool != wire.AskTool || !next.Here || c == nil || c.Is != wire.CardCodex || c.Name != "Notes" {
				t.Fatalf("%+v %+v", next, next.Card)
			}
			if len(p.goneOn()) != 0 {
				t.Error("it goes on before the second answer")
			}
			if code, _ := p.answers(next, cardJust); code != 409 {
				t.Error("the first answer once more:", code)
			}
			if !anew {
				p.refuses(next)
				if r := p.hears(got); r.OK || r.Text != toolNotOn {
					t.Errorf("%+v", r)
				}
				p.ends()
				p.rests()
				time.Sleep(50 * time.Millisecond)
				if len(p.goneOn()) != 0 || p.times("is on now") != 0 {
					t.Error("it goes on after a no")
				}
				return
			}
			if code, text := p.answers(next, cardAnew); code != 200 {
				t.Fatal(code, text)
			}
			if r := p.hears(got); !r.OK || r.Text != toolTurnedOn {
				t.Errorf("%+v", r)
			}
			p.ends()
			eventually(t, "it goes on", func() bool { return p.times("Notes is on now") == 1 })
			heard := p.heard()
			if text := heard[len(heard)-1]; !strings.Contains(text, "only learns its tools when it begins") || !strings.Contains(text, "the first thing") {
				t.Errorf("the new conversation does not know what was said: %s", text)
			}
			if now := p.app.works.get(p.id); now.Folder != was.Folder || now.Account != "g" || now.Place != was.Place {
				t.Errorf("%+v, and was %+v", now, was)
			}
			began := words(filepath.Join(p.dir, "heard.tools"))
			if _, is := p.only(v.ID); !is || len(began) != 2 || strings.Contains(began[0], seeks) || !strings.Contains(began[1], seeks) || !strings.Contains(began[0], askTool.Name) {
				t.Errorf("its conversations began with these tools: %q", began)
			}
		})
	}
}
