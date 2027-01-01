package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

// What a person does on a phone, through the server and then the app of the computer.

// line is what a phone sees above the conversation: the one tool there.
func (p *presses) line() (x struct {
	ID              string
	On, Just, Phone bool
	Stops           []toolbox.Reason
	Seq             int
}) {
	p.t.Helper()
	got := struct{ Tools []json.RawMessage }{}
	if code, text := p.do(p.phone, "GET", "/api/sessions/"+p.id+"/tools", nil, &got); code != 200 || len(got.Tools) != 1 {
		p.t.Fatal(code, text)
	}
	ok(p.t, json.Unmarshal(got.Tools[0], &x))
	return x
}

// phones is a phone that turns the tool on or off for the session, as its page shows it.
func (p *presses) phones(on bool) (int, string) {
	p.t.Helper()
	x := p.line()
	return p.do(p.phone, "POST", "/api/tools/"+x.ID+"/session", map[string]any{"session": p.id, "on": on, "seen": x.Seq, "stops": x.Stops}, nil)
}

// cardThere is the card as a phone gets it.
func (p *presses) cardThere(ev wire.Event) (c wire.ToolCard) {
	p.t.Helper()
	if code, text := p.do(p.phone, "GET", "/api/sessions/"+p.id+"/tools/card?id="+ev.ID, nil, &c); code != 200 {
		p.t.Fatal(code, text)
	}
	return c
}

func (p *presses) answersThere(ev wire.Event, sum, how string) (int, string) {
	p.t.Helper()
	return p.do(p.phone, "POST", "/api/sessions/"+p.id+"/tools/card", map[string]string{"id": ev.ID, "sum": sum, "how": how}, nil)
}

// orders is what the server tells the app, also if it is a server that somebody took over.
func (p *presses) orders(x wire.ToolWord) {
	p.t.Helper()
	p.app.toolForPhone(p.t.Context(), wire.Command{Type: wire.UseTool, ID: "anid", Session: p.id, By: "phone", Tool: &x})
}

// A phone turns a tool on for one session and off again, and the tool itself stays as it is.
func TestAPhoneAndOneSession(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", noFolder)
	f := p.app.yesHere.of(p.app.toolLink())
	p.starts("c", "think (waits)")
	eventually(t, "the server knows what this computer allows", func() bool { return p.line().Phone })
	if x := p.line(); x.On || !slices.Equal(x.Stops, []toolbox.Reason{toolbox.NotFolder}) {
		t.Fatalf("%+v", x)
	}
	p.app.guard(1) // a phone is no window that a session can press
	code, text := p.phones(true)
	p.app.guard(-1)
	if code != 200 || p.atHand(unchanged) != 1 || p.atHand(directly) != 0 {
		t.Fatal(code, text)
	}
	if x := p.line(); !x.On || !x.Just || x.Phone {
		t.Errorf("%+v", x)
	}
	now := p.page().Tools[0].View
	if !now.Same(shownAs(v)) || now.Last[0].Name != "phone" || fmt.Sprint(p.app.yesHere.of(p.app.toolLink()).Tools) != fmt.Sprint(f.Tools) {
		t.Errorf("the tool or the yes for it changed: %+v", now)
	}
	if code, text := p.phones(false); code != 200 || p.atHand(unchanged) != 0 {
		t.Error(code, text)
	}
	if x := p.line(); x.On || !x.Phone || !slices.Equal(x.Stops, []toolbox.Reason{toolbox.NotFolder, toolbox.NotNow}) {
		t.Errorf("%+v", x)
	}
	if code, text := p.phones(true); code != 200 || p.atHand(unchanged) != 1 {
		t.Error("and on once more:", code, text)
	}
	p.ends()
	p.rests()
	p.starts("c", "think")
	if p.atHand(unchanged) != 0 {
		t.Error("another session has it too")
	}
}

// What a phone saw has to stand still when its yes comes.
func TestAPhoneThatSawSomethingElse(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", noFolder)
	p.starts("c", "think (waits)")
	eventually(t, "the server knows what this computer allows", func() bool { return p.line().Phone })
	for name, q := range map[string]map[string]any{
		"an older tool":  {"seen": v.Seq - 1, "stops": []string{"folder"}},
		"another reason": {"seen": p.line().Seq, "stops": []string{"who"}},
		"no reason":      {"seen": p.line().Seq},
	} {
		q["session"], q["on"] = p.id, true
		if code, _ := p.do(p.phone, "POST", "/api/tools/"+v.ID+"/session", q, nil); code != 409 || p.atHand(unchanged) != 0 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if _, is := p.only(v.ID); is {
		t.Error("this computer wrote a yes")
	}
}

// The app looks at its own half, whatever the server says: here somebody took that over, and it has the tool
// on for everything.
func TestTheAppRefusesWhatIsWider(t *testing.T) {
	p := newCards(t)
	p.offers("Notes", func(r *toolbox.Rules) {})
	p.starts("c", "think (waits)")
	v := p.page().Tools[0].View
	link := p.app.toolLink()
	yes := p.app.yesHere.of(link)
	folder := func(w *work) {}
	for name, x := range map[string]struct {
		half func(*toolFile)
		work func(*work)
		made map[string]map[string]int
	}{
		"no yes": {func(f *toolFile) { f.Tools = map[string]toolbox.Yes{} }, folder, nil},
		"no yes, and off there": {func(f *toolFile) {
			f.Tools = map[string]toolbox.Yes{}
			f.Sessions = map[string]map[string]toolbox.Only{p.id: {v.ID: {Off: true}}}
		}, folder, nil},
		"outside the sandbox":          {func(*toolFile) {}, directly, nil},
		"outside the sandbox, and off": {func(f *toolFile) { f.Sessions = map[string]map[string]toolbox.Only{p.id: {v.ID: {Off: true}}} }, directly, nil},
		"a name that had the tool":     {func(*toolFile) {}, folder, map[string]map[string]int{p.work: {v.ID: -1, toolbox.ByName: 1}}},
		"a folder that a phone named":  {func(*toolFile) {}, folder, map[string]map[string]int{p.work: {}}},
		"one of another computer":      {func(*toolFile) {}, func(w *work) { w.list = []wire.Folder{} }, nil},
	} {
		was := p.app.works.get(p.id)
		ok(t, p.app.yesHere.change(link, func(f *toolFile) bool { *f = yes; f.Sessions = nil; x.half(f); return true }))
		p.app.keep(func(c *Config) { c.ByPhone = x.made })
		p.app.works.change(p.id, x.work)
		before := fmt.Sprint(p.app.yesHere.of(link))
		stops := []string{}
		if s, is := p.app.toolAsker(p.app.works.get(p.id)); is {
			for _, r := range p.app.toolHalf().Stops(v, s) {
				stops = append(stops, string(r))
			}
		}
		p.orders(wire.ToolWord{Do: wire.ToolOn, Tool: v.ID, Seen: v.Seq, Stops: stops})
		if now := fmt.Sprint(p.app.yesHere.of(link)); now != before {
			t.Errorf("%s: the yes of this computer changed from\n%s to\n%s", name, before, now)
		}
		p.app.works.change(p.id, func(w *work) { *w = was })
	}
	p.app.keep(func(c *Config) { c.ByPhone = nil })
}

// A card that may be answered on a phone, and one that may not.
func TestACardAnsweredOnAPhone(t *testing.T) {
	p := newCards(t)
	p.offers("Notes", noFolder)
	p.starts("c", "look in Notes (waits)")
	got := p.wants("Notes", "")
	ev := p.asked(1)
	if !ev.Here || ev.Card == nil || !ev.Card.Phone {
		t.Fatalf("%+v %+v", ev, ev.Card)
	}
	c := p.cardThere(ev)
	if c.Sum != p.card(ev).Sum || !c.Just || !c.Phone {
		t.Errorf("%+v", c)
	}
	for _, x := range []struct {
		sum, how string
		code     int
	}{{c.Sum, cardFolder, 403}, {c.Sum, cardTool, 403}, {c.Sum, "", 403}, {"other", cardJust, 409}, {c.Sum, cardAnew, 409}} {
		if code, text := p.answersThere(ev, x.sum, x.how); code != x.code || p.atHand(unchanged) != 0 || !p.app.isCard(p.id, ev.ID) {
			t.Errorf("%+v: %d %s", x, code, text)
		}
	}
	if code, text := p.answersThere(ev, c.Sum, cardJust); code != 200 {
		t.Fatal(code, text)
	}
	if r := p.hears(got); !r.OK || r.Text != toolTurnedOn || p.atHand(unchanged) != 1 {
		t.Errorf("%+v", r)
	}
	for _, x := range p.events(p.phone, p.id) {
		if x.Kind == wire.Answer && x.ID == ev.ID && (x.By != "phone" || !x.OK || x.Keep != wire.ThisSession) {
			t.Errorf("%+v", x)
		}
	}
	p.ends()
	eventually(t, "it goes on", func() bool { return p.times("Notes is on now") == 1 })
	if code, _ := p.answersThere(ev, c.Sum, cardJust); code != 409 {
		t.Error("once more:", code)
	}
}

// Somebody presses on the phone and somebody in the window, at the same moment: one of them was first, and
// the session goes on once.
func TestAnswersOfAPhoneAndTheWindowAtOnce(t *testing.T) {
	p := newCards(t)
	p.offers("Notes", noFolder)
	p.starts("c", "look in Notes (waits)")
	got := p.wants("Notes", "")
	ev := p.asked(1)
	sum := p.card(ev).Sum
	var all sync.WaitGroup
	codes := make([]int, 2)
	all.Go(func() { codes[0], _ = p.answersThere(ev, sum, cardJust) })
	all.Go(func() {
		codes[1], _ = p.does("POST", "/app/tools/card", cardAnswer{Session: p.id, ID: ev.ID, Sum: sum, How: cardJust}, nil)
	})
	all.Wait()
	if slices.Sort(codes); !slices.Equal(codes, []int{200, 409}) {
		t.Error(codes)
	}
	if r := p.hears(got); !r.OK || p.atHand(unchanged) != 1 {
		t.Errorf("%+v", r)
	}
	p.ends()
	eventually(t, "it goes on", func() bool { return p.times("Notes is on now") >= 1 })
	p.rests()
	answers := 0
	for _, x := range p.events(p.phone, p.id) {
		if x.Kind == wire.Answer && x.ID == ev.ID {
			answers++
		}
	}
	if answers != 1 || len(p.goneOn()) != 1 {
		t.Errorf("%d answers, and it went on %d times", answers, len(p.goneOn()))
	}
}

// The cards that stay one for the window of the computer.
func TestACardThatIsNotForAPhone(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", noFolder)
	// One card, and each time something else that a phone does not get past.
	p.starts("c", "think (waits)")
	got := p.wants("Notes", "")
	ev := p.asked(1)
	if c := p.card(ev); !c.Phone {
		t.Fatalf("there is nothing to take away: %+v", c)
	}
	not := func(name string, ev wire.Event) {
		t.Helper()
		c := p.card(ev)
		if c.Phone || !ev.Here {
			t.Errorf("%s: %+v", name, c)
		}
		for _, how := range []string{cardJust, cardAnew, cardFolder} {
			p.orders(wire.ToolWord{Do: wire.ToolYes, Ask: ev.ID, Sum: c.Sum, How: how})
			if code, _ := p.answersThere(ev, c.Sum, how); code < 400 {
				t.Errorf("%s: a phone said yes: %d", name, code)
			}
		}
		if code, _ := p.do(p.phone, "POST", "/api/sessions/"+p.id+"/answer", map[string]any{"id": ev.ID, "ok": true}, nil); code != 403 {
			t.Errorf("%s: a plain yes: %d", name, code)
		}
		if _, is := p.only(v.ID); is || !p.app.isCard(p.id, ev.ID) {
			t.Errorf("%s: it is on, or the card is gone", name)
		}
	}
	link := p.app.toolLink()
	here := p.app.yesHere.of(link).Tools[v.ID]
	sandboxed := p.app.works.get(p.id)
	for _, x := range []struct {
		name     string
		do, undo func()
	}{
		{"no yes of this one", func() { keepYes(t, p.app, v.ID, nil) }, func() { keepYes(t, p.app, v.ID, &here) }},
		{"outside the sandbox", func() { p.app.works.change(p.id, directly) }, func() { p.app.works.change(p.id, func(w *work) { *w = sandboxed }) }},
		{"it waits for Use here", func() {
			p.app.keep(func(c *Config) { c.ByPhone = map[string]map[string]int{p.work: {v.ID: -1, toolbox.ByName: 1}} })
		}, func() { p.app.keep(func(c *Config) { c.ByPhone = nil }) }},
		{"a server of part 3", func() { p.app.toolRules.Store(4) }, func() { p.app.toolRules.Store(wire.ToolRules) }},
	} {
		x.do()
		not(x.name, ev)
		x.undo()
		if c := p.card(ev); !c.Phone {
			t.Fatalf("after %s: %+v", x.name, c)
		}
	}
	no := func(got chan agent.Reply, ev wire.Event) {
		t.Helper()
		if code, _ := p.do(p.phone, "POST", "/api/sessions/"+p.id+"/answer", map[string]any{"id": ev.ID, "ok": false}, nil); code != 204 {
			t.Errorf("a no: %d", code)
		}
		if r := p.hears(got); r.OK || r.Text != toolNotOn {
			t.Errorf("%+v", r)
		}
	}
	no(got, ev)
	got = p.wants("Banana", "")
	ev = p.asked(2)
	not("no such tool", ev)
	no(got, ev)
}

// A session that a coordinator started gets the tool on a phone too, for itself alone.
func TestAPhoneUnderACoordinator(t *testing.T) {
	p := newCards(t)
	p.offers("Notes", func(r *toolbox.Rules) {
		r.Who = append(r.Who, toolbox.Who{Kind: wire.Claude, Name: "Second", Models: []string{"big-1"}})
	})
	boss, begins := p.leads()
	p.id = begins("look in Notes (waits)")
	p.goes()
	got := p.wants("Notes", "")
	ev := p.asked(1)
	if c := p.cardThere(ev); !c.Led || !c.Phone || !slices.Equal(c.Stops, []string{string(toolbox.NotGiven)}) {
		t.Fatalf("%+v", c)
	}
	if code, text := p.answersThere(ev, p.cardThere(ev).Sum, cardJust); code != 200 {
		t.Fatal(code, text)
	}
	if r := p.hears(got); !r.OK || p.atHand(unchanged) != 1 {
		t.Errorf("%+v", r)
	}
	p.ends()
	eventually(t, "it goes on", func() bool { return p.times("Notes is on now") == 1 })
	p.id = begins("look there too (waits)")
	p.goes()
	if p.atHand(unchanged) != 0 {
		t.Error("the next one of that coordinator has it too")
	}
	p.id = boss
	if x := p.line(); x.Just {
		t.Errorf("the coordinator got it: %+v", x)
	}
}

// Codex: the second question, for a new conversation, can be answered on a phone too.
func TestACardInCodexOnAPhone(t *testing.T) {
	p := newCards(t, codexed(t))
	ok(t, p.app.Change("me", true, false, wire.Change{Folder: p.work, Account: "g", What: wire.Who, To: wire.Yes}))
	v := p.offers("Notes", noFolder)
	p.starts("g", "the first thing (waits)")
	got := p.wants("Notes", "")
	ev := p.asked(1)
	if code, text := p.answersThere(ev, p.cardThere(ev).Sum, cardJust); code != 200 {
		t.Fatal(code, text)
	}
	next := p.asked(2)
	c := p.cardThere(next)
	if c.Is != wire.CardCodex || !c.Phone {
		t.Errorf("%+v", c)
	}
	if code, _ := p.answersThere(next, c.Sum, cardJust); code != 409 {
		t.Error("the first answer once more:", code)
	}
	if code, text := p.answersThere(next, c.Sum, cardAnew); code != 200 {
		t.Fatal(code, text)
	}
	if r := p.hears(got); !r.OK {
		t.Errorf("%+v", r)
	}
	if _, is := p.only(v.ID); !is {
		t.Error("it is not on")
	}
	p.ends()
	eventually(t, "it goes on", func() bool { return p.times("Notes is on now") == 1 })
}

// What is taken away on a phone while this computer is off counts when it is back, whatever its own half
// still has.
func TestAComputerThatWasOff(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", func(*toolbox.Rules) {})
	p.starts("c", "hello")
	p.rests()
	eventually(t, "it has something to take away", func() bool { return p.line().On })
	o := p.laptop()
	o.sets(func(r *toolbox.Rules) { r.Computers = append(r.Computers, o.id) })
	off := func(does func(r toolbox.Rules) (int, string)) {
		t.Helper()
		r, half := shownAs(p.page().Tools[0].View), p.app.yesHere.of(p.app.toolLink())
		p.stopApp()
		if code, text := does(r); code != 200 {
			t.Fatal(code, text)
		}
		p.boot()
		p.w = p.app.Window(Desktop{LoginURL: func() string { return "" }, Open: func(string) {}})
		if now := p.app.yesHere.of(p.app.toolLink()); fmt.Sprint(now.Tools) != fmt.Sprint(half.Tools) {
			t.Errorf("its own half is another one: %+v, and was %+v", now, half)
		}
	}
	off(func(toolbox.Rules) (int, string) { return p.phones(false) })
	eventually(t, "it says again what it allows", func() bool { return p.line().Phone })
	if x := p.line(); x.On || !slices.Equal(x.Stops, []toolbox.Reason{toolbox.NotNow}) {
		t.Errorf("the session has it again: %+v", x)
	}
	if code, text := p.phones(true); code != 200 || !p.line().On {
		t.Error("on, now that the computer is there:", code, text)
	}
	off(func(r toolbox.Rules) (int, string) {
		r.Computers = []string{o.id}
		return p.do(p.phone, "POST", "/api/tools/"+v.ID+"/less", r, nil)
	})
	p.starts("c", "think (waits)")
	if p.atHand(unchanged) != 0 {
		t.Error("the computer is back, and has the tool still")
	}
	if x := p.line(); x.Phone || !slices.Equal(x.Stops, []toolbox.Reason{toolbox.NotComputer}) {
		t.Errorf("%+v", x)
	}
	if code, text := p.phones(true); code != 403 || !strings.Contains(text, "window") {
		t.Errorf("a phone gets past a computer where it is off: %d %s", code, text)
	}
	p.ends()
	p.rests()
}

// What is for a private thread does not get past the door of ordinary sessions, and nobody hears of it.
func TestAPhoneAndAPrivateThread(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", noFolder)
	p.starts("c", "think (waits)")
	eventually(t, "the server knows what this computer allows", func() bool { return p.line().Phone })
	var said atomic.Int32
	p.loses.Store(func(path string) bool {
		if path == "/api/app/tools/said" {
			said.Add(1)
		}
		return false
	})
	word := wire.Command{Type: wire.UseTool, ID: "anid", Session: p.id, By: "phone", Tool: &wire.ToolWord{Do: wire.ToolOn, Tool: v.ID, Seen: v.Seq, Stops: []string{"folder"}}}
	id, is := store.ReadPrivateID(p.id)
	if ok(t, p.app.ends.book.Put(id, privateWorks)); !is || !p.app.isPrivate(p.id) {
		t.Fatal("it is no private thread")
	}
	p.app.do(t.Context(), word)
	word.ID, word.Session, word.Tool = "another", "other", &wire.ToolWord{Do: wire.ToolLook, Ask: "none"} // what comes later is answered
	p.app.do(t.Context(), word)
	eventually(t, "the later one is answered", func() bool { return said.Load() > 0 })
	if _, is := p.only(v.ID); is || said.Load() != 1 {
		t.Errorf("a yes for a private thread, and %d answers", said.Load())
	}
	ok(t, p.app.ends.book.Put(id, privateOver))
	p.ends()
}

// Another computer gives the tool to a folder or a model that this computer said no yes for. That waits for a
// person in the window here, and a phone does not get past it, also not for one session.
func TestAPhoneAndWhatWaitsForThisComputer(t *testing.T) {
	for name, x := range map[string]struct {
		before     func(*toolbox.Rules)
		off, waits toolbox.Reason
	}{
		"a folder": {noFolder, toolbox.NotFolder, toolbox.HereFolder},
		"a model":  {func(r *toolbox.Rules) { r.Who = []toolbox.Who{} }, toolbox.NotWho, toolbox.HereWho},
	} {
		t.Run(name, func(t *testing.T) {
			p := newCards(t)
			var all toolbox.Rules
			v := p.offers("Notes", func(r *toolbox.Rules) { all = *r; x.before(r) })
			p.starts("c", "think (waits)")
			eventually(t, "a phone can turn it on", func() bool { return p.line().Phone })
			if s := p.line().Stops; !slices.Equal(s, []toolbox.Reason{x.off}) {
				t.Fatal(s)
			}
			got := p.wants("Notes", "")
			ev := p.asked(1)
			p.laptop().sets(func(r *toolbox.Rules) { r.Folders, r.Who = all.Folders, all.Who })
			eventually(t, "it waits here", func() bool { return slices.Equal(p.line().Stops, []toolbox.Reason{x.waits}) })
			if p.line().Phone {
				t.Error("the line says that a phone can turn it on")
			}
			if code, text := p.phones(true); code != 403 || !strings.Contains(text, "window") {
				t.Errorf("a phone turned it on: %d %s", code, text)
			}
			p.orders(wire.ToolWord{Do: wire.ToolOn, Tool: v.ID, Seen: p.line().Seq, Stops: []string{string(x.waits)}})
			c := p.card(ev)
			if c.Phone {
				t.Errorf("the card: %+v", c)
			}
			if code, _ := p.answersThere(ev, c.Sum, cardJust); code < 400 {
				t.Error("a phone said yes to the card:", code)
			}
			p.orders(wire.ToolWord{Do: wire.ToolYes, Ask: ev.ID, Sum: c.Sum, How: cardJust})
			if now, is := p.only(v.ID); is || p.atHand(unchanged) != 0 {
				t.Errorf("it is on: %+v", now)
			}
			if code, text := p.answers(ev, cardJust); code != 200 || p.atHand(unchanged) != 1 {
				t.Error("a person in the window:", code, text)
			}
			if r := p.hears(got); !r.OK {
				t.Errorf("%+v", r)
			}
		})
	}
}

// Only this computer stops the tool, so the server has nothing to switch. The app asks it all the same, right
// before it turns something on: a phone that heard that it failed, or that may no more, gets nothing.
func TestAPhoneWhileOnlyThisComputerStopsIt(t *testing.T) {
	p := newCards(t)
	v := p.offers("Notes", func(*toolbox.Rules) {})
	p.starts("c", "think (waits)")
	s, is := p.app.toolAsker(p.app.works.get(p.id))
	if !is {
		t.Fatal("no session that can have tools")
	}
	off := func() {
		ok(t, p.app.saysYes(p.app.toolLink(), toolbox.Act{Tool: toolbox.View{ID: v.ID}, Asker: &s, Only: toolbox.OffHere}))
		p.app.toolLists.drop(p.id)
		p.app.tellTools(t.Context())
	}
	off()
	x := p.line()
	if !x.Phone || !slices.Equal(x.Stops, []toolbox.Reason{toolbox.NotNow}) || p.atHand(unchanged) != 0 {
		t.Fatalf("%+v", x)
	}
	got := p.wants("Notes", "")
	ev := p.asked(1)
	sum := p.card(ev).Sum
	on := map[string]any{"session": p.id, "on": true, "seen": x.Seq, "stops": x.Stops}
	stays := func(name string) {
		t.Helper()
		p.app.toolCards.answering.Lock() // the app is ready with it
		p.app.toolCards.answering.Unlock()
		if now, is := p.only(v.ID); !is || !now.Off || p.atHand(unchanged) != 0 || !p.app.isCard(p.id, ev.ID) {
			t.Errorf("%s: it is on, or the card is gone: %+v", name, now)
			off()
		}
	}
	p.orders(wire.ToolWord{Do: wire.ToolOn, Tool: v.ID, Seen: x.Seq, Stops: []string{string(toolbox.NotNow)}})
	stays("late, in the line")
	p.orders(wire.ToolWord{Do: wire.ToolYes, Ask: ev.ID, Sum: sum, How: cardJust})
	stays("late, on the card")

	// And now the server asked the app, and something happens before the app turns it on.
	phone := func() string {
		for _, d := range p.srv.Devices() {
			if d.Name == "phone" {
				return d.ID
			}
		}
		t.Fatal("no phone is linked")
		return ""
	}
	line := func() (int, string) { return p.do(p.phone, "POST", "/api/tools/"+v.ID+"/session", on, nil) }
	for _, way := range []struct {
		name, hears string // what the app asks first
		asks        func() (int, string)
	}{
		{"the line", "/api/sessions/" + p.id + "/tools", line},
		{"the card", "/api/app/tools/wanted", func() (int, string) { return p.answersThere(ev, sum, cardJust) }},
	} {
		during := func(name string, does func()) {
			t.Helper()
			var done atomic.Bool
			p.loses.Store(func(path string) bool {
				if path == way.hears && done.CompareAndSwap(false, true) {
					does()
				}
				return false
			})
			if code, text := way.asks(); code < 400 || !done.Load() {
				t.Errorf("%s, %s: %d %s", way.name, name, code, text)
			}
			stays(way.name + ", " + name)
		}
		o := p.laptop()
		during("it may not approve any more", func() { // it turns out to be a browser beside agents
			if code, text := o.does("POST", "/api/app/ping", wire.Ping{Addrs: []string{"addr-of-phone"}}, nil); code != 204 {
				t.Error(code, text)
			}
		})
		o.stop()
		ok(t, p.srv.Remove(o.id))
		during("unlinked meanwhile", func() { ok(t, p.srv.Remove(phone())) })
		p.do(p.phone, "GET", "/api/me", nil, nil)
		p.approveAll()
	}
	if code, text := line(); code != 200 || p.atHand(unchanged) != 1 {
		t.Error("a phone in time:", code, text)
	}
	p.refuses(ev)
	p.hears(got)
}
