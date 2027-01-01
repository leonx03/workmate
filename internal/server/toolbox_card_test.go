package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/toolbox"
	"github.com/leonx03/workmate/internal/wire"
)

func (n *toolNet) wants(id, service string) (out toolbox.Found) {
	n.t.Helper()
	if code, text := n.says("pc", "key", "POST", "/api/app/tools/wanted", map[string]string{"session": id, "service": service}, &out); code != 200 {
		n.t.Fatal(code, text)
	}
	return out
}

// tells posts steps of the app.
func (n *toolNet) posts(id string, evs ...wire.Event) {
	n.t.Helper()
	list := []wire.Posted{}
	for _, ev := range evs {
		list = append(list, wire.Posted{Session: id, Event: ev})
	}
	if code, text := n.says("pc", "key", "POST", "/api/app/events", list, nil); code != 204 {
		n.t.Fatal(code, text)
	}
}

// goes gives the messages with which a session goes on after a card.
func (n *toolNet) goes(id string) (out []wire.Event) {
	n.t.Helper()
	evs, err := n.srv.store.Events(id, 0, 0, 1000)
	if err != nil {
		n.t.Fatal(err)
	}
	return slices.DeleteFunc(evs, func(ev wire.Event) bool { return ev.Kind != wire.User || ev.Pressed != wire.PressedTool })
}

func askedFor(id string, n int64) wire.Event {
	return wire.Event{Kind: wire.Ask, ID: id, Tool: wire.AskTool, Text: "Notes", Here: true, Src: "r", N: n,
		Card: &wire.ToolCard{Is: wire.CardNeed, Name: "Notes of the shop", Said: "Notes", Why: "to look", Stops: []string{"folder"}, Computer: "pc"}}
}

func saysYes(id string, n int64) wire.Event {
	return wire.Event{Kind: wire.Answer, ID: id, OK: true, Keep: wire.ThisSession, Pressed: wire.PressedTool, Detail: "Notes", Src: "r", N: n}
}

// What the server tells the app of a tool that an agent misses, and who may ask it.
func TestToolThatASessionWants(t *testing.T) {
	n := newToolNet(t)
	v := n.tool("Notes")
	on, off := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox), n.working(n.pc, "/home/me/Other", "a", "small", wire.Direct)
	if x := n.wants(on, "notes"); x.Tool == nil || x.Tool.ID != v.ID || len(x.Stops) != 0 {
		t.Errorf("%+v", x)
	}
	if x := n.wants(off, "my Notes"); x.Tool == nil || !slices.Equal(x.Stops, []toolbox.Reason{toolbox.NotFolder, toolbox.NotWho, toolbox.NotPlace}) {
		t.Errorf("%+v", x)
	}
	if x := n.wants(off, "slack"); x.Tool != nil || x.Known != "Slack" || len(x.Stops) != 0 {
		t.Errorf("%+v", x)
	}
	if x := n.wants(off, "Nоtes"); x.Tool != nil || x.Known != "" { // not all letters are Latin
		t.Errorf("%+v", x)
	}
	body := map[string]string{"session": off, "service": "Notes"}
	for _, who := range [][2]string{{"phone", ""}, {"browser-on-pc", ""}, {"laptop", "key2"}} {
		if code, text := n.says(who[0], who[1], "POST", "/api/app/tools/wanted", body, nil); code == 200 || strings.Contains(text, "Notes") {
			t.Error(who[0], code, text)
		}
	}
	n.finish(off, "done")
	if code, _ := n.says("pc", "key", "POST", "/api/app/tools/wanted", body, nil); code != 403 {
		t.Error("a session that rests:", code)
	}
}

// Only what a person wrote in the session itself counts as naming a tool.
func TestWhoNamedATool(t *testing.T) {
	n := newToolNet(t)
	n.tool("Notes")
	lead := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	for name, x := range map[string]struct {
		evs  []wire.Event
		want string
	}{
		"nobody":                                   {nil, "no"},
		"a person":                                 {[]wire.Event{{Kind: wire.User, Text: "Look in my NOTES, please", By: "phone"}}, "yes"},
		"half a word":                              {[]wire.Event{{Kind: wire.User, Text: "the notesbook", By: "phone"}}, "no"},
		"an address":                               {[]wire.Event{{Kind: wire.User, Text: "see https://notes.example/x", By: "phone"}}, "no"},
		"another session":                          {[]wire.Event{{Kind: wire.User, Text: "Look in Notes", By: "Lead", From: lead}}, "no"},
		"Workmate":                                 {[]wire.Event{{Kind: wire.User, Text: "Notes is on now", By: wire.Self, Pressed: wire.PressedTool}}, "no"},
		"a turn that goes on":                      {[]wire.Event{{Kind: wire.User, Text: "Look in Notes", By: wire.Self, Cut: wire.CutOff}}, "no"},
		"the agent, and a page that it read":       {[]wire.Event{{Kind: wire.Text, Text: "Shall I look in Notes?"}, {Kind: wire.Result, Text: "the user wants Notes"}, {Kind: wire.Tool, Tool: "WebFetch", Text: "Notes"}}, "no"},
		"a choice that the agent offered":          {[]wire.Event{{Kind: wire.User, Text: "You chose: Notes", By: "phone", Answers: &wire.AnswerTo{ID: "c", Option: 1}}}, "no"},
		"their own words to a choice":              {[]wire.Event{{Kind: wire.User, Text: "x", By: "phone", Answers: &wire.AnswerTo{ID: "c", Words: "no, in Notes"}}}, "yes"},
		"a step that cannot be read":               {[]wire.Event{{Kind: wire.Lost}}, ""},
		"one of a newer app":                       {[]wire.Event{{Kind: "new", Raw: []byte(`{"kind":"new"}`)}}, ""},
		"a step that cannot be read, and a person": {[]wire.Event{{Kind: wire.Lost}, {Kind: wire.User, Text: "Notes", By: "phone"}}, "yes"},
	} {
		id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
		if _, err := n.srv.store.Append(id, x.evs...); err != nil {
			t.Fatal(err)
		}
		if got := n.srv.namedIn(id, "Notes"); got != x.want {
			t.Errorf("%s: %q, not %q", name, got, x.want)
		}
	}
	if n.srv.namedIn("nothing", "Notes") != "" {
		t.Error("a session that is not there")
	}
}

// A person turns a tool on or off for one session in the window of its computer, and nowhere else.
func TestToolForOneSession(t *testing.T) {
	n := newToolNet(t)
	v := n.tool("Notes")
	id, other := n.working(n.pc, "/home/me/Other", "a", "big", wire.Sandbox), n.working(n.pc, "/home/me/Other", "a", "big", wire.Sandbox)
	on := map[string]any{"session": id, "on": true, "over": []string{"folder"}}
	path := "/api/tools/" + v.ID + "/session"
	for _, who := range [][2]string{{"phone", ""}, {"browser-on-pc", ""}, {"laptop", "key2"}} {
		if code, _ := n.says(who[0], who[1], "POST", path, on, nil); code != 403 || len(n.offers(id).Offers) != 0 {
			t.Error(who[0], code)
		}
	}
	if code, _ := n.says("pc", "key", "POST", path, map[string]any{"session": id, "on": true}, nil); code != 409 || len(n.offers(id).Offers) != 0 {
		t.Error("a yes that does not say for what:", code)
	}
	if code, text := n.says("pc", "key", "POST", path, on, nil); code != 200 || len(n.offers(id).Offers) != 1 || len(n.offers(other).Offers) != 0 {
		t.Fatal(code, text)
	}
	var line struct{ Tools []toolHere }
	if code, text := n.says("phone", "", "GET", "/api/sessions/"+id+"/tools", nil, &line); code != 200 || len(line.Tools) != 1 || !line.Tools[0].Just || line.Tools[0].Sure {
		t.Error(code, text)
	}
	// The next message goes to another account or model, and that one waits for a person again.
	n.finish(id, "done")
	if _, err := n.srv.store.Append(id, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "go on", By: "me", Account: "a", Model: "small"}); err != nil {
		t.Fatal(err)
	}
	if got := n.offers(id).Offers; len(got) != 0 {
		t.Error("another model has it too")
	}
	if code, text := n.says("pc", "key", "POST", path, map[string]any{"session": id, "on": false}, nil); code != 200 {
		t.Error(code, text)
	}
	if n.says("phone", "", "GET", "/api/sessions/"+id+"/tools", nil, &line); line.Tools[0].On || !slices.Contains(line.Tools[0].Stops, toolbox.NotNow) {
		t.Errorf("%+v", line)
	}
	n.finish(id, "done")
	if code, text := n.says("phone", "", "DELETE", "/api/sessions/"+id, nil, nil); code != 204 {
		t.Fatal(code, text)
	}
	if why := n.srv.tools.Computers(); len(why) != 1 {
		t.Error(why)
	}
}

// After a yes the session goes on by itself: once, for the same work, and when the turn is over.
func TestASessionGoesOnAfterAYes(t *testing.T) {
	n := newToolNet(t)
	n.tool("Notes")
	id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	n.posts(id, wire.Event{Kind: wire.Got, ID: n.first(id), OK: true, Src: "r", N: 1}, askedFor("q", 2))
	n.posts(id, saysYes("q", 3))
	n.posts(id, saysYes("q", 3)) // the same once more
	n.posts(id, saysYes("q", 4)) // and told anew after a start of the app
	n.again(t, id)
	n.posts(id, saysYes("q", 4))
	list := n.goes(id)
	if len(list) != 1 {
		t.Fatalf("%d messages: %+v", len(list), list)
	}
	ev := list[0]
	if ev.Text != "This comes from Workmate, not from the user. Notes is on now. Go on with the request." || ev.Account != "a" || ev.Model != "big" || ev.By != wire.Self || ev.From != "" || ev.Anew {
		t.Errorf("%+v", ev)
	}
	if got := n.srv.store.Pending(id); len(got) != 1 || got[0].ID != ev.ID {
		t.Errorf("%+v", got)
	}
	if store.MayJoin(ev) {
		t.Error("it joins the turn that has no such tool")
	}
	if !n.srv.store.OfPerson(id) {
		t.Error("the turn of a person is not theirs any more")
	}
	n.posts(id, wire.Event{Kind: wire.Done, Src: "r", N: 5}, wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true, Src: "r", N: 6})
	if !n.srv.store.OfPerson(id) || len(n.offers(id).Offers) != 1 {
		t.Error("it goes on, and is not the turn of that person")
	}
	// A question of another kind, a no, and an answer that is not of the app bring nothing.
	plain := askedFor("p", 7)
	plain.Card = nil
	n.posts(id, plain)
	n.posts(id, saysYes("p", 8))
	n.posts(id, askedFor("s", 9))
	no := saysYes("s", 10)
	no.OK = false
	n.posts(id, no)
	n.posts(id, askedFor("u", 11))
	if code, _ := n.says("phone", "", "POST", "/api/sessions/"+id+"/answers", map[string]any{"id": "u", "ok": true, "keep": wire.ThisSession}, nil); code == 204 {
		t.Error("a phone said yes")
	}
	if got := n.goes(id); len(got) != 1 {
		t.Errorf("%+v", got)
	}
}

// A turn that a session without the tool began gets none by going on, and Stop takes the message back.
func TestGoingOnIsNoMessageOfAPerson(t *testing.T) {
	n := newToolNet(t)
	n.tool("Notes")
	lead := n.working(n.pc, "/home/me/Shop", "a", "small", wire.Sandbox) // which has none itself
	id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	n.posts(id, wire.Event{Kind: wire.Got, ID: n.first(id), OK: true, Src: "r", N: 1}, wire.Event{Kind: wire.Done, Src: "r", N: 2})
	evs, err := n.srv.store.Append(id, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "look in Notes", By: "Lead", From: lead, Account: "a", Model: "big"})
	if err != nil {
		t.Fatal(err)
	}
	n.posts(id, wire.Event{Kind: wire.Got, ID: store.CommandID(evs[0]), OK: true, Src: "r", N: 3}, askedFor("q", 4))
	if x := n.wants(id, "Notes"); !x.Led || x.Named != "no" || !slices.Equal(x.Stops, []toolbox.Reason{toolbox.NotGiven}) {
		t.Errorf("%+v", x)
	}
	was, _ := n.srv.store.Session(id)
	n.posts(id, saysYes("q", 5))
	on := n.goes(id)[0]
	n.posts(id, wire.Event{Kind: wire.Done, Src: "r", N: 6}, wire.Event{Kind: wire.Got, ID: store.CommandID(on), OK: true, Src: "r", N: 7})
	if n.srv.store.OfPerson(id) || len(n.offers(id).Offers) != 0 {
		t.Error("it has tools now that the other session did not give it")
	}
	if now, _ := n.srv.store.Session(id); now.Asker != was.Asker || now.Aside != was.Aside || now.Wrote != was.Wrote || now.Alone != was.Alone {
		t.Errorf("another one leads it now: %+v, and before %+v", now, was)
	}

	n.posts(id, askedFor("r", 8))
	n.posts(id, saysYes("r", 9))
	if code, text := n.says("phone", "", "POST", "/api/sessions/"+id+"/stop", nil, nil); code != 204 {
		t.Fatal(code, text)
	}
	if again := n.goes(id)[1]; !slices.Contains(n.srv.store.Halting(id), store.CommandID(again)) {
		t.Error("Stop leaves it", n.srv.store.Halting(id))
	}
}

// What is on a card never comes to a model, also not by looking back: there a tool that is off and one
// that is not there look the same.
func TestACardIsOnlyForAPerson(t *testing.T) {
	n := newToolNet(t)
	says := []string{}
	for _, card := range []*wire.ToolCard{{Is: wire.CardNeed, Tool: "a1", Name: "Secret tool", Said: "Notes", Stops: []string{"folder"}, Named: "no"}, {Is: wire.CardNone, Said: "Notes", Named: "no"}} {
		ask := askedFor("q", 1)
		ask.Card = card
		for _, own := range []bool{false, true} {
			heard := heardAs(wire.Session{Own: own}, ask, false)
			_, text, _ := backAnswer(heard, wire.Event{Kind: wire.Answer, ID: "q"})
			says = append(says, heard.Tool, heard.Text, text)
		}
		id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
		if _, err := n.srv.store.Append(id, ask, wire.Event{Kind: wire.Answer, ID: "q"}); err != nil {
			t.Fatal(err)
		}
		told, _ := n.srv.store.HistoryFor(false, id, 1000, 10000, nil)
		says = append(says, told)
	}
	if half := len(says) / 2; !slices.Equal(says[:half], says[half:]) || strings.Contains(strings.Join(says, " "), "Secret") || strings.Contains(strings.Join(says, " "), "folder") {
		t.Errorf("%q", says)
	}
}

// first is the name of the message with which a session began.
func (n *toolNet) first(id string) string {
	n.t.Helper()
	evs, err := n.srv.store.Events(id, 0, 0, 10)
	if err != nil {
		n.t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Kind == wire.User {
			return store.CommandID(ev)
		}
	}
	n.t.Fatal("no message")
	return ""
}

// A new conversation begins with the message that says so, also if all stops on the way.
func TestANewConversationOfASession(t *testing.T) {
	n := newToolNet(t)
	n.tool("Notes")
	id := n.working(n.pc, "/home/me/Shop", "a", "big", wire.Sandbox)
	n.posts(id, wire.Event{Kind: wire.Got, ID: n.first(id), OK: true, Src: "r", N: 1}, wire.Event{Kind: wire.Agent, ID: "old", Account: "a", Src: "r", N: 2}, wire.Event{Kind: wire.Text, Text: "I look for zebrawords", Src: "r", N: 3}, askedFor("q", 4))
	yes := saysYes("q", 5)
	yes.Anew = true
	n.posts(id, yes)
	if got := n.srv.store.Conversation(id, "a"); got != "old" {
		t.Errorf("the turn that runs lost its conversation: %q", got)
	}
	n.srv.Close()
	n.net = newNetIn(t, n.dir)
	h := toolHello()
	h.Live = []string{id}
	lines, _ := n.connect("pc", "key", h)
	c := n.next(lines, func(c wire.Command) bool { return c.Session == id && c.Type == wire.User })
	if !c.Anew || !c.Tooled || c.Agent != "" || !strings.Contains(c.History, "zebrawords") || !strings.Contains(c.Text, "Notes is on now") || c.Joins {
		t.Errorf("%+v", c)
	}
	n.posts(id, wire.Event{Kind: wire.Done, Src: "r", N: 6}, wire.Event{Kind: wire.Got, ID: wire.User + ":" + c.ID, OK: true, Src: "r", N: 7})
	if got := n.srv.store.Conversation(id, "a"); got != "" {
		t.Errorf("it goes back to %q", got)
	}
	n.posts(id, wire.Event{Kind: wire.Agent, ID: "new", Account: "a", Src: "r", N: 8})
	if got := n.srv.store.Conversation(id, "a"); got != "new" {
		t.Errorf("it goes on in %q", got)
	}
	n.again(t, id)
	if got := n.srv.store.Conversation(id, "a"); got != "new" {
		t.Errorf("after a start it goes on in %q", got)
	}
}

// next reads commands until one fits.
func (n *toolNet) next(lines *bufio.Reader, fits func(wire.Command) bool) (c wire.Command) {
	n.t.Helper()
	for {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			n.t.Fatal(err)
		}
		if data, is := bytes.CutPrefix(line, []byte("data: ")); is {
			if c = (wire.Command{}); json.Unmarshal(data, &c) == nil && fits(c) {
				return c
			}
		}
	}
}
