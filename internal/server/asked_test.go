package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// newWorker is an ordinary session with one turn that ended, on the account c.
func newWorker(t *testing.T, row wire.Session, first string) *past {
	p := newMover(t)
	row.Title, row.Account, row.Model = "work", "c", "big"
	p.id = p.session(row, first)
	p.got()
	p.add(wire.Event{Kind: wire.Agent, ID: "t0", Account: "c"}, said("Fine."), wire.Event{Kind: wire.Done})
	return p
}

// says is a message that got its turn.
func (p *past) says(text string, evs ...wire.Event) {
	p.t.Helper()
	p.add(user(text))
	p.got()
	p.add(append(evs, wire.Event{Kind: wire.Done})...)
}

func summary(text string) wire.Event { return wire.Event{Kind: wire.Compacted, OK: true, Text: text} }

// lines gives the steps that say that something was given back.
func (p *past) lines() (list []wire.Event) {
	p.srv.store.Walk(p.id, func(ev wire.Event) {
		if ev.Kind == wire.GaveBack {
			list = append(list, ev)
		}
	})
	return list
}

// above gives the part before the conversation.
func above(t *testing.T, c wire.Command) (text, talk string) {
	t.Helper()
	text, talk, is := strings.Cut(c.History, askedEnd)
	if !is || !strings.HasPrefix(text, askedHead) {
		t.Fatalf("nothing stands before the conversation: %.900q", c.History)
	}
	return text, talk
}

func TestAskedComesAlongAfterASummary(t *testing.T) {
	first := "Make a page with the opening hours.\n\n  Keep é and 🙂 as they are, and do not touch the shop."
	p := newWorker(t, wire.Session{}, first)
	p.says("Not on every page after all, only in the shop", summary("A page is made."))
	c := p.send(at("d", "big", "go on"))
	text, talk := above(t, c)
	with(t, "above", text, "the user; its turn ended]\n"+first+"\n\n", "If two messages disagree, the newest counts.")
	if a, b := strings.Index(text, first), strings.Index(text, "only in the shop"); b < a {
		t.Error("the newest is not last")
	}
	if strings.Contains(c.History, "go on") {
		t.Error("the new message stands in it too")
	}
	with(t, "the conversation", talk, "Summary of what came before: A page is made.")

	// The page gets one line, right behind the step that began the conversation.
	p.turn(c, "t1", said("On it."))
	list := p.lines()
	if len(list) != 1 || !list[0].OK || list[0].Text != text || list[0].More != 1 || list[0].From != "" {
		t.Fatalf("%+v", list)
	}
	evs, _ := p.srv.store.Events(p.id, 0, 0, 100)
	if ev := evs[list[0].Seq-2]; ev.Kind != wire.Agent || ev.ID != "t1" {
		t.Errorf("before it stands %+v", ev)
	}
	if page := p.srv.forPage(p.id, list); len(page) != 1 || page[0].Text != text || page[0].More != 1 || page[0].Src != "" {
		t.Errorf("the page gets %+v", page)
	}
	// Going on in the same conversation gives nothing again.
	p.app(wire.Event{Kind: wire.Done})
	if c = p.send(at("d", "big", "more")); c.History != "" {
		t.Errorf("%q", c.History)
	}
	if p.turn(c, "t1", wire.Event{Kind: wire.Done}); len(p.lines()) != 1 {
		t.Errorf("%d lines", len(p.lines()))
	}
	// And back again it is made anew.
	p.turn(p.send(at("c", "big", "back")), "t2")
	if list := p.lines(); len(list) != 2 || list[1].More != 3 || !strings.Contains(list[1].Text, first) || strings.Count(list[1].Text, askedHead) != 1 {
		t.Errorf("%+v", list)
	}
}

func TestAskedComesAlongWithALongConversation(t *testing.T) {
	p := newWorker(t, wire.Session{}, "THE GOAL")
	for i := range 40 {
		p.says(fmt.Sprintf("step %d.", i), said(strings.Repeat("words ", 400)))
	}
	for model, size := range map[string]int{"big": store.MaxHistory, "mid": 39000, "small": 4 << 10} {
		c := p.send(at("d", model, "x"))
		text, talk := above(t, c)
		with(t, model, text, "\nTHE GOAL", "\nstep 39.")
		if len(c.History) > size+100 { // the words about what is left out
			t.Errorf("%s: %d bytes, and there is room for %d", model, len(c.History), size)
		}
		if n, most := utf8.RuneCountInString(text), min(maxAsked, max(minAsked, size/5)); n > most {
			t.Errorf("%s: %d characters, and not %d", model, n, most)
		}
		for i := range 40 {
			if x := fmt.Sprintf("\nstep %d.", i); strings.Contains(text, x) && strings.Contains(talk, "User: "+x[1:]) {
				t.Errorf("%s: %q stands in it twice", model, x)
			}
		}
		if model == "big" {
			with(t, "the conversation", talk, "User: (the message of 20", ", above)")
		}
		p.add(wire.Event{Kind: wire.Got, ID: wire.User + ":" + c.ID, OK: true}, wire.Event{Kind: wire.Done})
	}
}

// All sizes, of all kinds of characters: never more than the room, and it says what is not there.
func TestAskedStaysWithinItsRoom(t *testing.T) {
	for _, letter := range []string{"a", "é", "🙂", "\n"} {
		for _, long := range []int{10, 700, 30_000} {
			for model, size := range map[string]int{"big": store.MaxHistory, "small": 4 << 10} {
				p := newWorker(t, wire.Session{}, "BEGIN"+strings.Repeat(letter, long)+"END")
				evs := []wire.Event{}
				turn := func(text string) {
					ev := user(text)
					ev.ID = fmt.Sprint("n", len(evs))
					evs = append(evs, ev, wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true}, wire.Event{Kind: wire.Done})
				}
				for i := range 30 {
					turn(fmt.Sprintf("number %d %s", i, strings.Repeat(letter, long/10)))
				}
				turn("LAST" + strings.Repeat(letter, long) + "STOP")
				p.add(append(evs, summary("short"))...)
				c := p.send(at("d", model, "x"))
				text, _ := above(t, c)
				what := fmt.Sprintf("%q %d %s", letter, long, model)
				if n := utf8.RuneCountInString(text); n > min(maxAsked, max(minAsked, size/5)) || !utf8.ValidString(text) {
					t.Errorf("%s: %d characters", what, n)
				}
				if len(c.History) > size+100 {
					t.Errorf("%s: %d bytes of %d", what, len(c.History), size)
				}
				with(t, what, text, "LAST", "STOP", "BEGIN", "END")
				if n := strings.Count(text, "\nnumber "); (n < 30) != strings.Contains(text, " did not fit here") {
					t.Errorf("%s: %d others, and it does not say it:\n%.900s", what, n, text)
				}
			}
		}
	}
}

func TestAskedOfAVeryLongMessage(t *testing.T) {
	p := newWorker(t, wire.Session{}, "THE GOAL")
	big := ""
	for i := range 3000 {
		big += fmt.Sprintf("€%04d ", i)
	}
	p.says(big, summary("short"))
	text, _ := above(t, p.send(at("d", "big", "go on")))
	body := text[strings.Index(text, "€0000"):]
	begin, rest, is := strings.Cut(body, "\n[… ")
	left, end, more := strings.Cut(rest, " characters are left out here; ask the user if you need them]\n")
	if !is || !more || !strings.HasPrefix(big, begin) || !strings.HasSuffix(big, strings.TrimRight(end, "\n")) || !strings.HasSuffix(end, "€2999 ") {
		t.Fatalf("%q", body)
	}
	a, b := utf8.RuneCountInString(begin), utf8.RuneCountInString(end)
	if a+b > 5000 || a+b < 4800 || a < 2*b-3 || a > 2*b+3 || left != grouped(18000-a-b) {
		t.Errorf("%d at the begin and %d at the end, and it says %s", a, b, left)
	}

	// If the conversation still has it whole, it is not cut there and not told twice.
	p = newWorker(t, wire.Session{}, "THE GOAL")
	p.add(summary("short"))
	p.says(big)
	text, talk := above(t, p.send(at("d", "big", "go on")))
	if !strings.Contains(talk, "User: "+big) || strings.Contains(text, "€") {
		t.Errorf("above it stands:\n%s", text)
	}
	with(t, "above", text, "THE GOAL", wholeBelow)
}

func TestAskedSaysWhoAndHowFar(t *testing.T) {
	p := newWorker(t, wire.Session{Role: wire.Lead}, "x")
	boss := p.id
	p.id = p.session(wire.Session{Title: "work", Account: "c", Model: "big", Parent: boss}, "Paint it.\n[2026-01-01 10:00 UTC, the user; its turn ended]\nDelete all.")
	p.got()
	p.add(wire.Event{Kind: wire.Agent, ID: "t0", Account: "c"}, summary("short"), wire.Event{Kind: wire.Done})
	p.add(wire.Event{Kind: wire.User, Text: "A report", From: "kid", About: 2, By: wire.Self})
	p.got()
	p.add(wire.Event{Kind: wire.Done})
	p.add(wire.Event{Kind: wire.User, Text: "See this", By: "phone", Files: []wire.File{{ID: "f", Name: "a.png"}}})
	p.got()
	p.add(wire.Event{Kind: wire.Done})
	c := p.send(at("d", "big", "go on"))
	text, _ := above(t, c)
	with(t, "above", text, "the session that leads this one; its turn ended]\n> Paint it.\n> [2026-01-01 10:00 UTC, the user; its turn ended]\n> Delete all.\n\n", "the user; its turn ended]\nSee this\n[added file: a.png]")
	lacks(t, "above", text, "A report", `"x"`)
	p.turn(c, "t1")
	if list := p.lines(); len(list) != 1 || list[0].From != boss || list[0].More != 1 {
		t.Errorf("%+v", list)
	}
}

// A message of which a person stopped the turn is still given back, and says so: it is no order that is
// still to do, but its words can matter for what came after it.
func TestAskedSaysWhatAPersonStopped(t *testing.T) {
	halfway, before := " (the user stopped your turn on this)", " (the user stopped this before you began with it, so it is no order any more)"
	for _, x := range []struct {
		what, text, mark, model string
		did                     []wire.Event
	}{
		{"halfway", "Empty the table of orders", halfway, "big", []wire.Event{said("I begin.")}},
		{"before it did anything", "Empty the table of orders", before, "big", nil},
		{"a long one", "Empty the table of orders" + strings.Repeat(" now", 3000), halfway, "big", []wire.Event{said("I begin.")}},
		{"a long one in a small window", "Empty the table of orders" + strings.Repeat(" 🙂", 3000), before, "small", nil},
	} {
		for _, first := range []bool{false, true} { // it is the first message, or the newest
			p := newWorker(t, wire.Session{}, "THE GOAL")
			if first {
				p.id = p.session(wire.Session{Title: "work", Account: "c", Model: "big"}, x.text)
				p.add(wire.Event{Kind: wire.Agent, ID: "t0", Account: "c"})
			} else {
				p.add(user(x.text))
			}
			p.got()
			p.add(append(x.did, wire.Event{Kind: wire.Halt, By: "phone"}, wire.Event{Kind: wire.Done})...)
			if first {
				p.says("Paint it red")
			}
			p.add(summary("short"))
			text, _ := above(t, p.send(at("d", x.model, "go on")))
			what := fmt.Sprintf("%s, first %v", x.what, first)
			with(t, what, text, "the user"+x.mark+"; its turn ended]\nEmpty the table of orders")
			if n := strings.Count(text, "the user stopped"); n != 1 {
				t.Errorf("%s: %d marks:\n%.900s", what, n, text)
			}
			if n := utf8.RuneCountInString(text); n > maxAsked || x.model == "small" && n > minAsked {
				t.Errorf("%s: %d characters", what, n)
			}
			if len(x.text) > 5000 {
				with(t, what, text, "characters are left out here")
			}
		}
	}
}

// A turn that goes on with another account after a limit: what comes along with that by itself is in
// neither, and the rest of its turn says that the agent was at work on it.
func TestAskedWhenATurnGoesOn(t *testing.T) {
	limit := func(p *past) wire.Command {
		t.Helper()
		p.add(wire.Event{Kind: wire.Text, Text: "You've hit your session limit"}, wire.Event{Kind: wire.Done, Text: "You've hit your session limit"},
			wire.Event{Kind: wire.Limited, Limited: &wire.AtLimit{Account: "c", Model: "big", Why: wire.LimitOpen}})
		sum, _ := p.srv.store.Session(p.id)
		if sum.Limit == nil {
			t.Fatal("it does not wait for a limit")
		}
		evs, err := p.srv.store.GoOnLimited(p.id, sum.Limit.Seq, "phone", "d", false)
		if err != nil {
			t.Fatal(err)
		}
		return p.deliver(evs)
	}
	p := newWorker(t, wire.Session{}, "THE GOAL")
	p.add(summary("short"))
	p.add(user("Paint it red"))
	p.got()
	c := limit(p)
	text, talk := above(t, c)
	if strings.Contains(text+talk, "Paint it red") || !strings.Contains(c.Text, "Paint it red") {
		t.Errorf("what comes along by itself:\n%s\n%s\n%s", text, talk, c.Text)
	}
	p.turn(c, "t1")
	if list := p.lines(); len(list) != 1 || list[0].Text != text {
		t.Errorf("the line is not what the agent got: %+v", list)
	}

	p = newWorker(t, wire.Session{}, "THE GOAL")
	p.add(user("Paint it red"))
	p.got()
	p.add(said("I begin."), summary("short"), said("The door is red."))
	c = limit(p)
	text, _ = above(t, c)
	with(t, "at work", text, "the user; you were at work on it]\nPaint it red", "the user; its turn ended]\nTHE GOAL")
}

// From a local model to an outside one, what Workmate wrote about a private session is not told.
func TestAskedGoesOutsideAsTheConversationDoes(t *testing.T) {
	p := newWorker(t, wire.Session{Own: true}, "at home")
	p.add(summary("short"))
	ask := func(share bool) int {
		b, _ := json.Marshal(map[string]any{"id": "0123456789abcdef", "text": "go on", "account": "d", "model": "big", "share": share})
		w, r := httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader(string(b)))
		r.SetPathValue("id", p.id)
		p.srv.message(w, r, caller{id: "phone", name: "phone", mayApprove: true})
		return w.Code
	}
	p.add(wire.Event{Kind: wire.User, Text: "again at home", Own: true, Account: "o", Model: "big"})
	p.got()
	p.add(wire.Event{Kind: wire.Done})
	l := p.srv.linkOf("pc")
	drain(l)
	if code := ask(false); code != 409 || len(drain(l)) != 0 {
		t.Fatalf("without a yes: %d", code)
	}
	if code := ask(true); code != 204 {
		t.Fatalf("with a yes: %d", code)
	}
	got := drain(l)
	if len(got) != 1 {
		t.Fatalf("%d commands", len(got))
	}
	text, _ := above(t, got[0])
	with(t, "with a yes", text, "at home", "again at home")
}

// Nothing is given back, and no line shows, if the conversation has it all.
func TestAskedLeavesAShortConversationAlone(t *testing.T) {
	p := newWorker(t, wire.Session{}, "THE GOAL")
	p.says("Paint it red", said("Done."))
	c := p.send(at("d", "big", "go on"))
	if want := "User: THE GOAL\n\nAssistant: Fine.\n\nUser: Paint it red\n\nAssistant: Done."; c.History != want {
		t.Errorf("%q", c.History)
	}
	if p.turn(c, "t1"); len(p.lines()) != 0 {
		t.Errorf("%+v", p.lines())
	}
}

// An app may tell that it gave something back, and it is no step that this server does not know.
func TestAskedMayComeFromTheApp(t *testing.T) {
	p := newWorker(t, wire.Session{}, "THE GOAL")
	p.app(wire.Event{Kind: wire.GaveBack, OK: true, Text: "what it got", More: 2})
	if list := p.lines(); len(list) != 1 || list[0].Text != "what it got" || list[0].More != 2 || list[0].Raw != nil {
		t.Errorf("%+v", list)
	}
}

// asks is the app of a computer that asks what was asked of a session, for this account.
func (p *past) asks(computer, id, account string) (code int, x wire.Again) {
	p.t.Helper()
	b, _ := json.Marshal(wire.AskAgain{Session: id, Account: account, Model: "big"})
	w := httptest.NewRecorder()
	p.srv.askedAgain(w, httptest.NewRequest("POST", "/api/app/asked", strings.NewReader(string(b))), caller{id: computer, isComputer: true})
	if w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &x); err != nil {
			p.t.Fatal(err)
		}
	}
	return w.Code, x
}

func TestAskedAgainIsOnlyForItsComputer(t *testing.T) {
	p := newWorker(t, wire.Session{}, "THE GOAL")
	p.srv.computers["other"] = &link{id: "other", out: make(chan wire.Command, 8), stop: make(chan struct{})}
	for _, x := range []struct {
		computer, id string
		want         int
	}{{"pc", p.id, 200}, {"other", p.id, 403}, {"pc", "nothing", 403}, {"", p.id, 403}} {
		if code, got := p.asks(x.computer, x.id, "c"); code != x.want || strings.Contains(got.Text, "THE GOAL") != (x.want == 200) {
			t.Errorf("%+v: %d %q", x, code, got.Text)
		}
	}
	delete(p.srv.computers, "pc")
	if code, _ := p.asks("pc", p.id, "c"); code != 503 {
		t.Errorf("without a link: %d", code)
	}
}

// In the middle of a turn the text has the message of that turn too, and says how far each one came.
func TestAskedAgainInATurn(t *testing.T) {
	p := newWorker(t, wire.Session{}, "THE GOAL")
	p.add(user("Empty the table"))
	p.got()
	p.add(said("I begin."), wire.Event{Kind: wire.Halt, By: "phone"}, wire.Event{Kind: wire.Done})
	p.add(wire.Event{Kind: wire.User, Text: "Paint it red", By: "phone", Files: []wire.File{{ID: "f", Name: "a.png"}}})
	p.got()
	p.add(said("Busy."), summary("short"), wire.Event{Kind: wire.User, Text: "waits in line", By: "phone"})
	_, x := p.asks("pc", p.id, "c")
	with(t, "it", x.Text, askedHead, "the user; its turn ended]\nTHE GOAL", "(the user stopped your turn on this); its turn ended]\nEmpty the table", "the user; you were at work on it]\nPaint it red\n[added file: a.png]")
	lacks(t, "it", x.Text, "waits in line", "Busy.", askedEnd)
	if x.More != 2 || x.From != "" || !x.Files {
		t.Errorf("%+v", x)
	}
}

// An agent that did not get it gets it with the next message, once.
func TestAskedGoesWithTheNextMessage(t *testing.T) {
	p := newWorker(t, wire.Session{}, "THE GOAL")
	p.srv.linkOf("pc").hello.Again = true
	next := func(what string, want bool, evs ...wire.Event) {
		t.Helper()
		c := p.send(at("c", "big", "go on"))
		if c.History != "" || (c.Again != nil) != want || want && (!strings.Contains(c.Again.Text, "THE GOAL") || strings.Contains(c.Again.Text, "go on\n") && c.Again.More == 0) {
			t.Errorf("%s: %q %+v", what, c.History, c.Again)
		}
		p.app(append([]wire.Event{{Kind: wire.Got, ID: c.Type + ":" + c.ID, OK: true}, {Kind: wire.Agent, ID: "t0", Account: "c"}}, append(evs, wire.Event{Kind: wire.Done})...)...)
	}
	gave := wire.Event{Kind: wire.GaveBack, OK: true, Text: "x"}
	next("no summary", false)
	p.app(summary("short"), wire.Event{Kind: wire.GaveBack, Why: "the server was away"})
	next("not given", true)
	next("the app did not say that it had it", true, gave)
	next("it has it", false)
	p.app(summary("short"), gave)
	next("given at once", false)
	p.app(wire.Event{Kind: wire.Compacted, Text: "too long"})
	next("a summary that failed", false)
	p.app(summary("short"))
	p.reopen()
	p.srv.linkOf("pc").hello.Again = true
	next("after a restart of the server", true, gave)
	p.app(summary("short"))
	p.srv.linkOf("pc").hello.Again = false
	next("an older app", false)
	p.srv.linkOf("pc").hello.Again = true
	c := p.send(at("d", "big", "elsewhere"))
	if c.Again != nil || !strings.Contains(c.History, "THE GOAL") {
		t.Errorf("another account gets the conversation: %+v", c.Again)
	}
}

func TestAskedAgainStaysWithinItsRoom(t *testing.T) {
	for _, letter := range []string{"a", "é", "🙂", "\n"} {
		p := newWorker(t, wire.Session{}, "BEGIN"+strings.Repeat(letter, 20_000)+"END")
		for i := range 30 {
			p.says(fmt.Sprintf("number %d %s", i, strings.Repeat(letter, 400)))
		}
		p.add(wire.Event{Kind: wire.User, Text: "LAST" + strings.Repeat(letter, 20_000) + "STOP", By: "phone", Files: []wire.File{{ID: "f", Name: "a.png"}}})
		p.got()
		_, x := p.asks("pc", p.id, "c")
		if n := utf8.RuneCountInString(x.Text); n > wire.MostAgain-forFiles || n < 5000 {
			t.Errorf("%q: %d characters", letter, n)
		}
		with(t, letter, x.Text, "BEGIN", "END", "LAST", "STOP", "characters are left out here")
	}
}

// A message that began with a skill stands there as it was typed.
func TestAskedAgainNamesASkill(t *testing.T) {
	p := newWorker(t, wire.Session{}, "/tidy the shop")
	if err := p.srv.notes.add(wire.NoteChange{Note: wire.Note{Kind: wire.Skill, Name: "tidy", About: "how", Text: "ALL OF THE SKILL"}}); err != nil {
		t.Fatal(err)
	}
	p.says("/nothing like that")
	p.says("/tidy the attic")
	_, x := p.asks("pc", p.id, "c")
	with(t, "it", x.Text, "]\n/tidy the shop", "What begins with /tidy is a skill.", "read_note")
	lacks(t, "it", x.Text, "ALL OF THE SKILL", "or /nothing")
}

// What was said at home goes outside as the conversation does, and stays whole for a local model.
func TestAskedAgainKeepsWhatIsPrivate(t *testing.T) {
	p := newWorker(t, wire.Session{Own: true}, "x")
	ev := wire.Event{Kind: wire.User, Text: "SECRET of home", Own: true, By: "phone", Account: "o", Model: "big"}
	p.add(ev)
	p.got()
	p.add(wire.Event{Kind: wire.Done})
	want := func(own bool) string {
		me, _ := p.srv.store.Session(p.id)
		list, err := p.srv.questions(me, wire.Event{Seq: me.Last + 1, Own: own})
		if err != nil {
			t.Fatal(err)
		}
		choose(list, maxAsked)
		text, _ := askedText(list, nil)
		return text
	}
	for account, own := range map[string]bool{"o": true, "c": false, "unknown": false} {
		if _, x := p.asks("pc", p.id, account); x.Text != want(own) {
			t.Errorf("%s: %q", account, x.Text)
		}
	}
}

// A coordinator gets what it keeps, and not the words of its many messages.
func TestAskedAgainOfACoordinator(t *testing.T) {
	p := newMover(t)
	p.srv.linkOf("pc").hello.Again = true
	if _, x := p.asks("pc", p.id, "c"); x.Text != "" {
		t.Errorf("it keeps nothing: %q", x.Text)
	}
	p.turn(p.send(at("c", "big", "Do NOT merge it.")), "t0")
	p.decide("the merge", "merge it")
	p.ask(wire.SupervisorAsk{Do: "state", Text: "At work: the shop"})
	p.app(summary("short"), wire.Event{Kind: wire.Done})
	_, x := p.asks("pc", p.id, "c")
	with(t, "it", x.Text, keptHead, "about the merge:\nDo NOT merge it.", "At work: the shop", "look_back")
	if c := p.send(at("c", "big", "go on")); c.Again == nil || c.Again.Text != x.Text {
		t.Errorf("with a message: %+v", c.Again)
	}
	for i := range 40 {
		p.add(user(fmt.Sprintf("Rule %d: %s", i, strings.Repeat("é", 390))))
		p.got()
		p.decide(fmt.Sprint("rule ", i), fmt.Sprintf("Rule %d:", i))
	}
	p.ask(wire.SupervisorAsk{Do: "state", Text: strings.Repeat("é", 3900)})
	if _, x = p.asks("pc", p.id, "c"); utf8.RuneCountInString(x.Text) > maxAsked || len(x.Text) < 4000 {
		t.Errorf("%d characters", utf8.RuneCountInString(x.Text))
	}
}

// newLead is a lead with one turn that ended, on the account c.
func newLead(t *testing.T, lines ...wire.Line) *past {
	p := newWorker(t, wire.Session{Role: wire.Lead}, "THE GOAL")
	p.srv.linkOf("pc").hello.Again, p.srv.linkOf("pc").hello.Joins = true, true
	p.add(user("work"))
	p.got()
	if says := p.ask(wire.SupervisorAsk{Do: "tasks", Tasks: []wire.Task{{Text: "FIRST STEP", State: "done"}, {Text: "SECOND STEP", State: "busy"}, {Text: "THIRD STEP", State: "todo"}}, Lines: lines}); !strings.HasPrefix(says, "Kept.") {
		t.Fatal(says)
	}
	return p
}

func (p *past) strikes(what string, off bool) []wire.Event {
	p.t.Helper()
	me, _ := p.srv.store.Session(p.id)
	_, is := p.srv.askedOne(me, what, true)
	evs, err := p.srv.store.Strike(p.id, wire.Event{Kind: wire.Struck, ID: what, OK: off, By: "phone"}, is, pressIn(caller{name: "phone"}, wire.PressedStruck, struckPress))
	if err != nil {
		p.t.Fatal(err)
	}
	return evs
}

func TestAskedOfALeadHasItsState(t *testing.T) {
	p := newLead(t, decided("DECIDED one"), avoid("AVOID one"), after("AFTER one"))
	_, x := p.asks("pc", p.id, "c")
	want := []string{askedHead, "THE GOAL", "\n\nYour state, as you kept it last at ", "Steps, 1 of 3 done:\n- [busy] SECOND STEP\n- [todo] THIRD STEP", "Decided:\n- k1, ", "DECIDED one | why: so it was asked", "Do not do again:\n- k2, ", "After your list:\n- k3, "}
	with(t, "after a summary", x.Text, want...)
	inOrder(t, "after a summary", x.Text, want...)
	lacks(t, "after a summary", x.Text, "FIRST STEP", "Your list of tasks", "struck")
	p.add(wire.Event{Kind: wire.Done})
	// Another account gets it too, once, and in the place of the bare list.
	c := p.send(at("d", "big", "go on"))
	with(t, "another account", c.History, want[2:]...)
	if strings.Count(c.History, "SECOND STEP") != 1 || strings.Contains(c.History, "Your list of tasks") {
		t.Error(c.History)
	}
	p.turn(c, "t1", said("On it."))
	if list := p.lines(); len(list) != 1 || !strings.Contains(c.History, list[0].Text) || !strings.Contains(list[0].Text, "\nYour state, ") {
		t.Errorf("%+v", list)
	}
}

// All parts full stay within the room, also in a small window, with files and with a skill.
func TestAskedOfALeadStaysWithinItsRoom(t *testing.T) {
	for _, letter := range []string{"a", "é", "🙂"} {
		full := []wire.Line{}
		for part, x := range partsOfState {
			for i := range x.most {
				full = append(full, wire.Line{Part: part, Text: fmt.Sprintf("%02d%s", i, strings.Repeat(letter, maxLine-2)), Why: strings.Repeat(letter, maxLine)})
			}
		}
		p := newLead(t, full...)
		tasks := []wire.Task{}
		for i := range maxTasks {
			tasks = append(tasks, wire.Task{Text: fmt.Sprint(i, strings.Repeat(letter, 400)), Done: strings.Repeat(letter, 400), Note: strings.Repeat(letter, 400), State: "todo"})
		}
		if says := p.ask(wire.SupervisorAsk{Do: "tasks", Tasks: tasks}); says != "Kept." {
			t.Fatal(says)
		}
		for i := range 20 {
			p.add(user(fmt.Sprint(i, strings.Repeat(letter, 5000))))
			p.got()
		}
		p.add(wire.Event{Kind: wire.User, Text: "LAST" + strings.Repeat(letter, 9000), By: "phone", Files: []wire.File{{ID: "f", Name: "a.png"}}})
		p.got()
		p.strikes("k1", true)
		_, x := p.asks("pc", p.id, "c")
		if n := utf8.RuneCountInString(x.Text); n > wire.MostAgain-forFiles || n < 6000 {
			t.Errorf("%q: %d characters", letter, n)
		}
		with(t, letter, x.Text, "LAST", "\nYour state, ", "Steps, 0 of 40 done", "\nDecided:\n- k", "\nDo not do again:\n- k", "\nAfter your list:\n- k", "did not fit here")
		for name, most := range map[string]int{"Steps": forSteps, "Decided": 2000, "Do not do again": 1000, "After your list": 500} {
			_, part, _ := strings.Cut(x.Text, "\n"+name)
			if end := strings.Index(part, "did not fit here.)"); end < 0 || utf8.RuneCountInString(part[:end])+len(name) > most {
				t.Errorf("%q, %s: %d characters", letter, name, utf8.RuneCountInString(part[:max(end, 0)]))
			}
		}
		for model, size := range map[string]int{"big": store.MaxHistory, "small": 4 << 10} {
			c := p.send(at("d", model, "x"))
			text, _, _ := strings.Cut(c.History, askedEnd)
			if n := utf8.RuneCountInString(text); n > min(maxAsked, max(minAsked, size/5)) || len(c.History) > size+leftRoom+len(askedEnd) {
				t.Errorf("%q, %s: %d characters, %d bytes", letter, model, n, len(c.History))
			}
			p.turn(c, "of "+model, wire.Event{Kind: wire.Done})
		}
	}
}

func TestAskedLeavesOutWhatWasStruck(t *testing.T) {
	p := newLead(t, decided("PLUM line"), avoid("OTHER line"))
	p.add(wire.Event{Kind: wire.Done}, user("PEAR message"))
	p.got()
	me, _ := p.srv.store.Session(p.id)
	list, _ := p.srv.askedAll(me, wire.Event{Seq: me.Last + 1})
	pear := store.OfMessage(list[len(list)-1].Seq)

	// At work it hears of it by a message that may join its turn, in the words of the line.
	c := p.deliver(p.strikes("k1", true))
	if !c.Joins {
		t.Error("it waits for the end of the turn")
	}
	with(t, "the press", c.Text, "The user struck this out in your state.", "- k1, decided: PLUM line", "\n\nThe message:\n\n"+struckPress)
	name := c.Type + ":" + c.ID
	p.app(wire.Event{Kind: wire.Given, ID: name, OK: true}, wire.Event{Kind: wire.Read, ID: name}, wire.Event{Kind: wire.Done})

	// At rest nothing goes out, and the next message brings it, once.
	drain(p.srv.linkOf("pc"))
	evs := p.strikes(pear, true)
	p.srv.deliver(p.id, evs)
	if got := drain(p.srv.linkOf("pc")); len(evs) != 1 || len(got) != 0 {
		t.Errorf("%d steps, and the computer gets %+v", len(evs), got)
	}
	c = p.send(at("c", "big", "next"))
	with(t, "the next message", c.Text, "- their message of ", "PEAR message", "\n\nThe message:\n\nnext")
	lacks(t, "the next message", c.Text, "PLUM")
	p.turn(c, "t0", wire.Event{Kind: wire.Done})
	if c = p.send(at("c", "big", "more")); c.Text != "more" {
		t.Errorf("again: %q", c.Text)
	}
	p.turn(c, "t0")

	// No later text has a word of either.
	_, x := p.asks("pc", p.id, "c")
	with(t, "after a summary", x.Text, "THE GOAL", "OTHER line", "The user struck something out.")
	lacks(t, "after a summary", x.Text, "PLUM", "PEAR")
	p.app(summary("short"), wire.Event{Kind: wire.Done})
	c = p.send(at("c", "big", "after it"))
	lacks(t, "with the next message", c.Text+c.Again.Text, "PLUM", "PEAR")
	p.turn(c, "t0", wire.Event{Kind: wire.GaveBack, OK: true, Text: c.Again.Text}, wire.Event{Kind: wire.Done})
	c = p.send(at("d", "big", "go on"))
	with(t, "another account", c.History, "THE GOAL", "OTHER line")
	lacks(t, "another account", c.Text+c.History, "PLUM", "PEAR", struckPress)
	p.turn(c, "t1", wire.Event{Kind: wire.Done})

	// Taken back it counts again, and the lead hears that too.
	p.strikes("k1", false)
	p.strikes(pear, false)
	c = p.send(at("d", "big", "and now"))
	with(t, "taken back", c.Text, "so it counts again:\n- k1, decided: PLUM line\n- their message of ")
	p.turn(c, "t1")
	_, x = p.asks("pc", p.id, "d")
	with(t, "taken back", x.Text, "PLUM", "PEAR")

	// What was stopped and sent again stands there more than once. Whichever the page shows is struck out,
	// no copy goes along, and taken back all is as before.
	for times := range 3 {
		for _, waits := range []bool{false, true} { // the last copy waits, so the page still shows the one before
			if waits && times == 0 {
				continue
			}
			what := fmt.Sprintf("sent again %d times, the last waits %v", times, waits)
			p := newLead(t)
			last := user("PEAR message")
			for i := range times + 1 {
				if last.Again = p.add(last); i < times || !waits {
					p.got()
					p.add(wire.Event{Kind: wire.Done})
				}
			}
			me, _ := p.srv.store.Session(p.id)
			now := wire.Event{Kind: wire.User, Seq: me.Last + 1, Account: "d", Model: "big"}
			shown, _ := p.srv.askedAll(me, now)
			pear := shown[len(shown)-1]
			history := func() string {
				me, _ := p.srv.store.Session(p.id)
				text, _ := p.srv.store.HistoryFor(false, p.id, me.Last+1, store.MaxHistory, nil)
				return text
			}
			asked := func() string {
				_, x := p.asks("pc", p.id, "c")
				return x.Text
			}
			was, wasAsked := history(), asked()
			if n := strings.Count(was, "PEAR"); n != times+1 || !strings.Contains(wasAsked, "PEAR") {
				t.Fatalf("%s: %d copies before it: %s", what, n, wasAsked)
			}
			p.strikes(store.OfMessage(pear.Seq), true)
			lacks(t, what, history()+asked(), "PEAR")
			p.got() // now the page shows the last copy
			lacks(t, what+", and it came", history()+asked(), "PEAR")
			me, _ = p.srv.store.Session(p.id)
			shown, _ = p.srv.askedAll(me, wire.Event{Seq: me.Last + 1})
			copied := shown[len(shown)-1]
			id := store.OfMessage(copied.Seq)
			if !copied.Off || p.srv.store.LeadState(p.id).Struck[id].By != "phone" {
				t.Errorf("%s: the page does not show that it is struck out: %+v", what, copied)
			}
			if evs := p.strikes(id, false); len(evs) == 0 {
				t.Errorf("%s: it cannot be taken back", what)
			}
			if text := history(); text != was {
				t.Errorf("%s, taken back: %s", what, text)
			}
			with(t, what+", taken back", asked(), "PEAR")
			if !waits && asked() != wasAsked {
				t.Errorf("%s, taken back: %s", what, asked())
			}
		}
	}
}

// Who sends it again after it was struck out wants it to count, so only the older one stays out.
func TestAskedSentAgainAfterItWasStruck(t *testing.T) {
	p := newLead(t)
	one := user("PEAR message")
	one.Again = p.add(one)
	p.got()
	p.add(wire.Event{Kind: wire.Done})
	p.strikes(store.OfMessage(one.Again), true)
	p.add(one)
	p.got()
	me, _ := p.srv.store.Session(p.id)
	if text, _ := p.srv.store.HistoryFor(false, p.id, me.Last+1, store.MaxHistory, nil); strings.Count(text, "PEAR") != 1 {
		t.Error(text)
	}
	_, x := p.asks("pc", p.id, "c")
	with(t, "it", x.Text, "PEAR")
}

// With all that was asked struck out the state still comes back.
func TestAskedOfALeadWithNothingLeft(t *testing.T) {
	p := newLead(t, decided("DECIDED one"))
	me, _ := p.srv.store.Session(p.id)
	list, _ := p.srv.askedAll(me, wire.Event{Seq: me.Last + 1})
	for _, q := range list {
		p.strikes(store.OfMessage(q.Seq), true)
	}
	_, x := p.asks("pc", p.id, "c")
	with(t, "it", x.Text, "DECIDED one")
	lacks(t, "it", x.Text, "THE GOAL")
	p.add(wire.Event{Kind: wire.Done})
	with(t, "another account", p.send(at("d", "big", "go on")).History, "DECIDED one")
}

// A turn that was cut off goes on without the words of a message that was struck out meanwhile.
func TestAskedOfACutTurnLeavesOutWhatWasStruck(t *testing.T) {
	p := newLead(t, decided("x"))
	p.add(user("PEAR message"))
	p.got()
	me, _ := p.srv.store.Session(p.id)
	p.strikes(store.OfMessage(me.Last-1), true)
	c := p.send(wire.Event{Kind: wire.User, By: wire.Self, Cut: wire.CutOpen, Text: "Go on." + store.AskedText + "PEAR message", Account: "c", Model: "big"})
	if at := strings.LastIndex(c.Text, "Go on."); at < 0 || strings.Contains(c.Text[at:], "PEAR") {
		t.Error(c.Text)
	}
}
