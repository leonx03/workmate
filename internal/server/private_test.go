package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// The question about a message to a private session names it as the list of sessions
// does: the one that asks can read it.
func TestAQuestionDoesNotNameAPrivateSession(t *testing.T) {
	n, pc := supervisorNet(t)
	for _, x := range []struct {
		what, account, model string
		named                bool
	}{{"an outside model", "c", "big", false}, {"an own model", "o", "qwen", true}} {
		boss := n.begin(pc, "/w", x.account, x.model, wire.Coordinator)
		code, text := n.text("phone", "POST", "/api/sessions", map[string]string{"computer": pc, "folder": "/w/a", "account": "o", "model": "qwen", "place": wire.Direct, "text": "Plum cart"})
		id := strings.Split(text+`"""`, `"`)[3]
		if code != 200 || n.session(id).Title != "Plum cart" || !n.session(id).Own {
			t.Fatal(code, text)
		}
		n.finish(id, "done")
		got, why := n.ask(wire.SupervisorAsk{Session: boss, Do: "send", To: id, Text: "go on with it"})
		if why != "" || !got.Leaves || !strings.Contains(got.Ask, "go on with it") {
			t.Fatalf("%s: %+v %s", x.what, got, why)
		}
		if strings.Contains(got.Ask, "Plum cart") != x.named {
			t.Errorf("%s: %s", x.what, got.Ask)
		}
		if first, _, _ := strings.Cut(got.Ask, "\n"); !x.named && first != "Send a message to the session "+id+" (on a local model), in /w/a" {
			t.Errorf("a person cannot tell which one it is: %s", first)
		}
	}
}

// A question from the time of an own model can name what is private.
func TestLookingBackKeepsQuestionsPrivate(t *testing.T) {
	p := newPast(t, false)
	ask := func(id, tool, text string, ok bool) {
		p.add(wire.Event{Kind: wire.Ask, ID: id, Tool: tool, Text: text}, wire.Event{Kind: wire.Answer, ID: id, By: "phone", OK: ok})
	}
	own := user("now at home")
	own.Own = true
	p.add(own)
	ask("a", "Sessions", "Message SECRET", true)
	ask("b", "Sessions", "Message SECRET too", false)
	ask("c", "Merge", "shop#12", true)
	with(t, "for an own model", p.back(wire.SupervisorAsk{From: 1}), "yes to Sessions: Message SECRET", "no to Sessions: Message SECRET too", "yes to Merge: shop#12")
	p.add(user("and outside again"))
	ask("d", "Sessions", "Message the shop", true)
	got := p.back(wire.SupervisorAsk{From: 1})
	lacks(t, "for an outside model", got, "SECRET")
	with(t, "for an outside model", got, "yes to Sessions (not told for what", "no to Sessions (not told for what", "yes to Merge: shop#12", "yes to Sessions: Message the shop")
	if got := p.back(wire.SupervisorAsk{Find: "secret"}); !strings.HasPrefix(got, "Nothing") {
		t.Errorf("it can be searched for:\n%s", got)
	}
}

// That a private session may go to an outside model is a yes like any other: it is for a
// device that may approve, or the window of the computer where the session works.
func TestWhoLetsAPrivateSessionGoOutside(t *testing.T) {
	n, pc := supervisorNet(t)
	n.join("browser", "")
	n.join("pc2", "key2")
	n.connect("pc2", "key2", wire.Hello{})
	for _, x := range []struct {
		peer, key string
		may       bool
	}{{"browser", "", false}, {"pc2", "key2", false}, {"pc", "key", true}, {"phone", "", true}} {
		id := n.begin(pc, "/w/a", "o", "qwen", "")
		n.finish(id, "done")
		say := func(account, model string, share bool) (int, string) {
			resp := n.request(t.Context(), x.peer, x.key, "POST", "/api/sessions/"+id+"/messages", map[string]any{"text": "go on", "account": account, "model": model, "share": share})
			defer resp.Body.Close()
			b := make([]byte, 500)
			k, _ := resp.Body.Read(b)
			return resp.StatusCode, string(b[:k])
		}
		if code, why := say("c", "big", false); code != http.StatusConflict {
			t.Errorf("%s, without a yes: %d %s", x.peer, code, why)
		}
		code, why := say("c", "big", true)
		if now := n.session(id); x.may && (code != http.StatusNoContent || now.Own || now.Account != "c") {
			t.Errorf("%s may: %d %s %+v", x.peer, code, why, now)
		} else if !x.may && (code != http.StatusForbidden || !strings.Contains(why, "Workmate window") || !now.Own || now.Account != "o") {
			t.Errorf("%s may not: %d %s %+v", x.peer, code, why, now)
		}
		if x.may {
			continue
		}
		// What is no yes goes as before, also if the page says that it is one.
		if code, why := say("o", "qwen", true); code != http.StatusNoContent || !n.session(id).Own {
			t.Errorf("%s, with its own model: %d %s", x.peer, code, why)
		}
	}
}

// The window is on the desktop that a session uses, so the server takes no such yes from it
// then, whatever its app says. Another device still gives it.
func TestTheServerTakesNoYesFromADesktopInUse(t *testing.T) {
	n, pc := supervisorNet(t)
	other := n.begin(pc, "/w/a", "c", "big", "")
	id := n.begin(pc, "/w/a", "o", "qwen", "")
	n.finish(id, "done")
	desk := func(state string) {
		if code := n.do("pc", "key", "POST", "/api/app/sessions/"+other+"/desk", wire.Desktop{State: state}); code != http.StatusOK {
			t.Fatal(state, code)
		}
	}
	say := func(peer, key, account, model string) int {
		return n.do(peer, key, "POST", "/api/sessions/"+id+"/messages", map[string]any{"text": "go on", "account": account, "model": model, "share": true})
	}
	for _, state := range using {
		desk(state)
		if code := say("pc", "key", "c", "big"); code != http.StatusForbidden || !n.session(id).Own {
			t.Errorf("%s: %d %+v", state, code, n.session(id))
		}
	}
	if code := say("pc", "key", "o", "qwen"); code != http.StatusNoContent {
		t.Errorf("with its own model: %d", code)
	}
	n.finish(id, "done")
	if code := say("phone", "", "c", "big"); code != http.StatusNoContent || n.session(id).Own {
		t.Errorf("a phone: %d", code)
	}
	id = n.begin(pc, "/w/a", "o", "qwen", "")
	n.finish(id, "done")
	desk(wire.DeskOver)
	if code := say("pc", "key", "c", "big"); code != http.StatusNoContent || n.session(id).Own {
		t.Errorf("once it is over: %d", code)
	}
}

// The name of a file that a private session shared goes to no outside model, but to a person
// and to who may read that session.
func TestNamesOfPrivateFiles(t *testing.T) {
	n, pc := supervisorNet(t)
	own := n.begin(pc, "/w/a", "o", "qwen", "")
	if code := n.do("pc", "key", "POST", "/api/app/files?name=SECRET.txt&session="+own, "x"); code != http.StatusOK {
		t.Fatal(code)
	}
	id := n.srv.files.all()[0].ID
	outside, boss, home := n.begin(pc, "/w/a", "c", "big", ""), n.begin(pc, "/w", "c", "big", wire.Coordinator), n.begin(pc, "/w/a", "o", "qwen", "")
	list := func(session string) string {
		resp := n.request(t.Context(), "pc", "key", "GET", "/api/app/files?session="+session, nil)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	for what, session := range map[string]string{"a session": outside, "a coordinator": boss} {
		if got := list(session); strings.Contains(got, "SECRET") || !strings.Contains(got, wire.PrivateName(id)) {
			t.Errorf("%s with an outside model: %s", what, got)
		}
	}
	for what, session := range map[string]string{"itself": own, "another one with an own model": home} {
		if got := list(session); !strings.Contains(got, "SECRET.txt") {
			t.Errorf("%s: %s", what, got)
		}
	}
	if got := n.srv.state().Files; len(got) != 1 || got[0].Name != "SECRET.txt" {
		t.Errorf("a person: %+v", got)
	}
	// The app gets it to ask the person, and only without that yes.
	if code := n.do("pc", "key", "GET", "/api/app/files/"+id+"?session="+outside, nil); code != http.StatusPreconditionRequired {
		t.Errorf("without a yes: %d", code)
	}
	// A person lets that session go on with an outside model.
	n.finish(own, "done")
	if code := n.do("phone", "", "POST", "/api/sessions/"+own+"/messages", map[string]any{"text": "go on", "account": "c", "model": "big", "share": true}); code != http.StatusNoContent {
		t.Fatal(code)
	}
	for what, session := range map[string]string{"itself": own, "its coordinator": boss} {
		if got := list(session); !strings.Contains(got, "SECRET.txt") {
			t.Errorf("%s, once it is not private any more: %s", what, got)
		}
	}
	if got := list(outside); strings.Contains(got, "SECRET") {
		t.Errorf("one that may not read it: %s", got)
	}
}

// An outside model hears no name of a private session or file in a question, however that is
// worded. A person sees the name of the file.
func TestLookingBackKeepsOlderQuestionsPrivate(t *testing.T) {
	p := newMover(t)
	ask := func(id, tool, text string, ok bool) {
		p.add(wire.Event{Kind: wire.Ask, ID: id, Tool: tool, Text: text, Detail: text}, wire.Event{Kind: wire.Answer, ID: id, By: "phone", OK: ok})
	}
	p.turn(p.send(at("c", "big", "go on")), "t0")
	ask("a", "Sessions", `Send a message to the session "SECRET"`, true)
	ask("b", "Sessions", `Send a message to the session "SECRET too"`, false)
	ask("c", "Sessions", `Send a message to the session named "the shop"`, false)
	ask("d", wire.PrivateFile, "SECRET.txt", false)
	p.add(wire.Event{Kind: wire.Ask, ID: "e", Tool: wire.PrivateFile, Text: wire.PrivateText("f1"), Detail: "file: PLUM.txt\nsession: x"}, wire.Event{Kind: wire.Answer, ID: "e", By: "phone"})
	p.add(wire.Event{Kind: wire.Done})
	p.got()
	got := p.back(wire.SupervisorAsk{From: 1})
	lacks(t, "looking back", got, "SECRET")
	with(t, "looking back", got, "yes to Sessions: a message to another session", "no to Sessions: a message to another session", `session named "the shop"`, "no to Private file: a file from a session on a local model", "private-f1")
	if got := p.back(wire.SupervisorAsk{Find: "secret"}); !strings.HasPrefix(got, "Nothing") {
		t.Errorf("it can be searched for:\n%s", got)
	}
	p.add(wire.Event{Kind: wire.Agent, ID: "t1", Account: "x"}, wire.Event{Kind: wire.Done})
	c := p.send(at("d", "big", "go on"))
	lacks(t, "a new conversation", c.History, "SECRET")
	with(t, "a new conversation", c.History, "refused by the user: Sessions a message to another session", "the shop", "refused by the user: Private file")
	lacks(t, "a new conversation", c.History, "PLUM")
	r := httptest.NewRequest("GET", "/api/sessions/"+p.id+"/memory", nil)
	r.SetPathValue("id", p.id)
	w := httptest.NewRecorder()
	p.srv.remembers(w, r, caller{})
	with(t, "for a person", w.Body.String(), "SECRET too", "PLUM.txt")
}

// keptSteps are steps as the text of a message can have them, and toldSteps as an outside model
// hears those.
const (
	keptSteps = "\n- Sessions: Send a message to the session \"SECRET\", in /w\n- Private file: SECRET.txt (in its session s9)\n- Private file: a file from a session on a local model, private-f1\n- Bash: make a"
	toldSteps = "\n- Sessions: a message to another session, and which one is not told\n- Private file: a file from a session on a local model (in its session s9)\n- Private file: a file from a session on a local model, private-f1\n- Bash: make a"
	itsWords  = "- Private file: the size is checked now"
)

func reportWith(steps string) string {
	return store.FromWorkmate + " A session that you gave work has ended its turn:\n\nLeft out, because nobody answered in 10 minutes:" + steps + "\n\n" + store.ItSaid + ":\n\n" + itsWords
}

func goesOnWith(steps string) string {
	return store.FromWorkmate + " Go on where you were.\n\nThe user refused this:" + steps
}

// keepsSteps gives a session a turn that goes on and a report, with steps in both.
func (p *past) keepsSteps(kid, account string) {
	own := account == "o"
	p.add(wire.Event{Kind: wire.User, Cut: wire.CutUpdate, By: wire.Self, Text: goesOnWith(keptSteps), Account: account, Model: "big", Own: own}, wire.Event{Kind: wire.Done},
		wire.Event{Kind: wire.User, From: kid, About: 2, By: "Workmate", Text: reportWith(keptSteps), Account: account, Model: "big", Own: own})
	p.got()
	p.add(wire.Event{Kind: wire.Agent, ID: "t" + account, Account: account}, wire.Event{Kind: wire.Done})
}

func home(text string) wire.Event {
	ev := at("o", "big", text)
	ev.Own = true
	return ev
}

// An outside model hears the steps in a message as it hears a question, whatever words they were
// kept in. A local model hears them whole, and so does everybody what a session or a person said.
func TestLookingBackKeepsStepsInAMessagePrivate(t *testing.T) {
	p := newMover(t)
	kid := p.session(wire.Session{Title: "the shop", Account: "c", Parent: p.id}, "x")
	p.turn(p.send(at("c", "big", "- Private file: my own words")), "t0")
	p.add(wire.Event{Kind: wire.Done})
	p.keepsSteps(kid, "c")
	quoted := strings.ReplaceAll(toldSteps, "\n", "\n> ")
	got := p.back(wire.SupervisorAsk{From: 1})
	lacks(t, "looking back", got, "SECRET")
	with(t, "looking back", got, "refused this:"+quoted, "10 minutes:"+quoted, "> "+itsWords, "- Private file: my own words")
	if got := p.back(wire.SupervisorAsk{Find: "secret"}); !strings.HasPrefix(got, "Nothing") {
		t.Errorf("it can be searched for:\n%s", got)
	}
	c := p.send(at("d", "big", "go on"))
	lacks(t, "a new conversation", c.History, "SECRET")
	with(t, "a new conversation", c.History, quoted, itsWords)
	with(t, "a local model", p.send(home("now at home")).History, `session "SECRET"`, "SECRET.txt")
}

// So it is for a lead and an ordinary session that begin a new conversation.
func TestANewConversationKeepsStepsInAMessagePrivate(t *testing.T) {
	for _, role := range []string{wire.Lead, ""} {
		p := newMover(t)
		p.id = p.session(wire.Session{Title: "goal", Role: role, Account: "c", Model: "big"}, "- Private file: my own words")
		p.got()
		p.add(wire.Event{Kind: wire.Agent, ID: "t0", Account: "c"}, said("Fine."), wire.Event{Kind: wire.Done})
		p.keepsSteps("kid", "c")
		c := p.send(at("d", "big", "go on"))
		lacks(t, "outside "+role, c.History, "SECRET")
		with(t, "outside "+role, c.History, "refused this:"+toldSteps, "10 minutes:"+toldSteps, itsWords, "User: - Private file: my own words")
		with(t, "a local model "+role, p.send(home("now at home")).History, "refused this:"+keptSteps, "10 minutes:"+keptSteps)
	}
}

// And for a message on its way to the computer, also with one before it that comes along once
// more. What is kept stays as it is.
func TestAMessageOnItsWayKeepsStepsPrivate(t *testing.T) {
	const mine = "\n- Private file: my own words"
	again := goesOnWith(keptSteps) + store.AskedText + "look at this:" + mine + store.AskedText + reportWith(keptSteps)
	for what, x := range map[string]struct {
		ev   wire.Event
		want string
	}{
		"a report":            {wire.Event{From: "kid", About: 2, By: "Workmate", Text: reportWith(keptSteps)}, reportWith(toldSteps)},
		"a turn that goes on": {wire.Event{Cut: wire.CutUpdate, By: wire.Self, Text: goesOnWith(keptSteps)}, goesOnWith(toldSteps)},
		"one that comes along": {wire.Event{Cut: wire.CutOff, By: wire.Self, Text: again},
			goesOnWith(toldSteps) + store.AskedText + "look at this:" + mine + store.AskedText + reportWith(toldSteps)},
		"a message of a person":      {wire.Event{By: "phone", Text: "look:" + mine}, "look:" + mine},
		"a message of a coordinator": {wire.Event{From: "boss", By: "boss", Text: "look:" + mine}, "look:" + mine},
	} {
		for _, own := range []bool{false, true} {
			p := newMover(t)
			ev, want := x.ev, x.want
			if ev.Kind, ev.Account, ev.Model = wire.User, "c", "big"; own {
				ev.Account, ev.Own, want = "o", true, ev.Text
			}
			if got := p.send(ev).Text; got != want {
				t.Errorf("%s, local model %t:\n%s\nand not\n%s", what, own, got, want)
			}
			kept := ""
			p.srv.store.Walk(p.id, func(y wire.Event) {
				if y.Kind == wire.User {
					kept = y.Text
				}
			})
			if kept != ev.Text {
				t.Errorf("%s, local model %t: what is kept changed:\n%s", what, own, kept)
			}
		}
	}
}

// A session on a local model was called private once. A yes in the words of now takes back a
// refusal in those of then, as it did.
func TestAYesCountsForAQuestionInOlderWords(t *testing.T) {
	for what, x := range map[string][2]wire.Event{
		"a file": {{Tool: wire.PrivateFile, Text: "a file from a private session, private-f1", Why: "This file comes from a private session",
			Detail: "file: a.txt\nsession: Seat in /w\n\nThis file comes from a private session with an own model. After a yes, an outside model can read it."},
			{Tool: wire.PrivateFile, Text: wire.PrivateText("f1"), Why: "This file comes from a session on a local model",
				Detail: "file: a.txt\nsession: Seat in /w\n\nThis file comes from a session on a local model. After a yes, an outside model can read it."}},
		"a message": {{Tool: "Sessions", Text: "Send a message to the session s1 (private), in /w", Why: "This session is private, and an outside model would hear of it",
			Detail: "This session is private, and the message goes to an outside model.\n\nThe message:\ngo on"},
			{Tool: "Sessions", Text: "Send a message to the session s1 (on a local model), in /w", Why: "This session is on a local model, and an outside model would hear of it",
				Detail: "This session is on a local model, and the message goes to an outside model.\n\nThe message:\ngo on"}},
		"a note": {{Tool: "Notes", Text: "Remember", Detail: "x\n\nThis comes from a private session. Outside models that work there will read it too."},
			{Tool: "Notes", Text: "Remember", Detail: "x\n\nThis comes from a session on a local model. Outside models that work there will read it too."}},
	} {
		if allAsked(x[0]) != allAsked(x[1]) {
			t.Errorf("%s: the yes is about something else", what)
		}
		if x[1].Text += "2"; allAsked(x[0]) == allAsked(x[1]) {
			t.Errorf("%s: another question is the same", what)
		}
	}
}
