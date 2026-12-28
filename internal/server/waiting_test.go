package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// under gives what waits under a coordinator, as a page gets it, and the words of it.
func (n *net) under(id string) (list []waitingAsk, raw string) {
	n.t.Helper()
	code, raw := n.text("phone", "GET", "/api/sessions/"+id+"/waiting", nil)
	var got struct{ Asks []waitingAsk }
	if code != 200 || json.Unmarshal([]byte(raw), &got) != nil || !strings.HasPrefix(raw, `{"asks":[`) {
		n.t.Fatal(code, raw)
	}
	return got.Asks, raw
}

// thread is a session that another one started.
func (n *net) thread(pc, parent, role, account, model string) string {
	n.t.Helper()
	id, evs, err := n.srv.store.Create(wire.Session{Computer: pc, Folder: "/w/a", Place: wire.Sandbox, Account: account, Model: model, Own: account == "o", Role: role, Parent: parent}, "Plum cart", parent)
	if err != nil {
		n.t.Fatal(err)
	}
	n.srv.pushEvents(id, evs)
	return id
}

func question(id, text string) wire.Event {
	return wire.Event{Kind: wire.Ask, ID: id, Tool: "Bash", Text: text, Detail: "all of " + text, Why: "This command uses the internet."}
}

func names(list []waitingAsk) string {
	var out []string
	for _, x := range list {
		out = append(out, x.Session+" "+x.Event.ID+" "+strings.Join(x.Way, ">"))
	}
	return strings.Join(out, "\n")
}

func TestWhatWaitsUnderACoordinator(t *testing.T) {
	n, pc := supervisorNet(t)
	boss, other := n.begin(pc, "/w", "c", "big", wire.Coordinator), n.begin(pc, "/w", "c", "big", wire.Coordinator)
	is := func(what string, want ...string) {
		t.Helper()
		if list, _ := n.under(boss); names(list) != strings.Join(want, "\n") {
			t.Errorf("%s:\n%s\nnot\n%s", what, names(list), strings.Join(want, "\n"))
		}
	}
	is("nothing asks")

	one, man := n.thread(pc, boss, "", "c", "big"), n.thread(pc, boss, wire.Manager, "c", "big")
	deep, theirs := n.thread(pc, man, "", "c", "big"), n.thread(pc, other, "", "c", "big")
	alone := n.begin(pc, "/w/a", "c", "big", "")
	n.happen(boss, question("own", "ls"))
	n.happen(theirs, question("theirs", "ls"))
	n.happen(alone, question("alone", "ls"))
	is("its own question, and those of others")

	// The oldest first, at each depth, and two of one session.
	at := time.Now().UnixMilli()
	ask := func(session, id string, after int64) string {
		ev := question(id, "curl "+id)
		ev.At = at + after
		n.happen(session, ev)
		return id
	}
	ask(deep, "q2", 2)
	ask(one, "q1", 1)
	ask(one, "q3", 3)
	first, second, third := one+" q1 "+one, deep+" q2 "+man+">"+deep, one+" q3 "+one
	is("one and two levels down", first, second, third)
	list, raw := n.under(boss)
	if e := list[1].Event; list[1].Private || e.Tool != "Bash" || e.Text != "curl q2" || e.Detail != "all of curl q2" || e.Why == "" || e.At != at+2 {
		t.Errorf("%+v", e)
	}
	if strings.Contains(raw, `"src"`) || strings.Contains(raw, "choices") {
		t.Error(raw)
	}

	if got := n.do("phone", "", "POST", "/api/sessions/"+one+"/answer", map[string]any{"id": "q1", "ok": true}); got != 204 {
		t.Fatal(got)
	}
	is("one is answered", second, third)

	// A manager at rest that is put away takes what is under it out of sight, as in the column. What
	// asks is never put away while its computer is there.
	n.finish(man, "they are at it")
	for _, x := range []struct {
		id   string
		want []string
	}{{one, []string{second, third}}, {man, []string{third}}} {
		evs, err := n.srv.store.Append(x.id, wire.Event{Kind: wire.Archive, OK: true})
		if err != nil {
			t.Fatal(err)
		}
		n.srv.pushEvents(x.id, evs)
		is("an archived one", x.want...)
	}
	l := n.srv.linkOf(pc)
	n.srv.mu.Lock()
	delete(n.srv.computers, pc)
	n.srv.mu.Unlock()
	is("archived while its computer is away")
	n.srv.mu.Lock()
	n.srv.computers[pc] = l
	n.srv.mu.Unlock()

	n.happen(one, wire.Event{Kind: wire.Stopped, Text: "stopped"})
	is("after the turn")
}

// Two sessions that each say that the other one started them hold nothing up.
func TestAWayThatGoesRound(t *testing.T) {
	list := []wire.Session{{ID: "s", Role: wire.Coordinator, Parent: "b"}, {ID: "a", Parent: "s"}, {ID: "b", Parent: "a"}, {ID: "c", Parent: "c"}}
	got := threadsUnder(list, "s", func(wire.Session) bool { return true })
	if len(got) != 2 || strings.Join(got[1].way, ">") != "a>b" {
		t.Errorf("%+v", got)
	}
}

func TestWhoSeesWhatWaits(t *testing.T) {
	n, pc := supervisorNet(t)
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	man, plain := n.thread(pc, boss, wire.Manager, "c", "big"), n.thread(pc, boss, "", "c", "big")
	for _, id := range []string{man, plain, "nothing"} {
		if got := n.do("phone", "", "GET", "/api/sessions/"+id+"/waiting", nil); got != http.StatusNotFound {
			t.Errorf("%s: %d", id, got)
		}
	}
	n.happen(plain, question("q", "ls"))
	if code, text := n.text("stranger", "GET", "/api/sessions/"+boss+"/waiting", nil); code != http.StatusForbidden || strings.Contains(text, "ls") {
		t.Errorf("a device that is not linked: %d %s", code, text)
	}
}

// Of a private session a page hears only that it waits, but with a coordinator on an own
// model there is nothing to keep from it.
func TestWhatWaitsInAPrivateSession(t *testing.T) {
	n, pc := supervisorNet(t)
	ask := wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "open the plum cart", Detail: "SECRET", Why: "It wants SECRET", Kinds: []string{"run:SECRET"}, Computer: "", Here: true, Parent: "SECRET"}
	outside, home := n.begin(pc, "/w", "c", "big", wire.Coordinator), n.begin(pc, "/w", "o", "qwen", wire.Coordinator)
	n.srv.linkOf(pc).hello.Nobody = true

	hidden := n.thread(pc, outside, "", "o", "qwen")
	n.happen(hidden, ask)
	_, raw := n.under(outside)
	if want := `{"asks":[{"session":"` + hidden + `","way":["` + hidden + `"],"private":true,"event":{"kind":"ask","id":"q"}}]}`; strings.TrimSpace(raw) != want {
		t.Errorf("%s\nnot\n%s", raw, want)
	}

	open := n.thread(pc, home, "", "o", "qwen")
	n.happen(open, ask)
	if list, _ := n.under(home); len(list) != 1 || list[0].Private || list[0].Event.Detail != "SECRET" || list[0].Event.At == 0 {
		t.Errorf("%+v", list)
	}
}

// Until when it waits is what the row of the session says.
func TestUntilWhenAThreadWaits(t *testing.T) {
	q := newQuiet(t)
	id := q.begin(q.boss, "", "/w", "c")
	ask := q.asks(id, "ls")
	get := func() waitingAsk {
		t.Helper()
		code, raw := q.do("phone", "GET", "/api/sessions/"+q.boss+"/waiting", nil)
		var got struct{ Asks []waitingAsk }
		if json.Unmarshal([]byte(raw), &got); code != 200 || len(got.Asks) != 1 {
			t.Fatal(code, raw)
		}
		return got.Asks[0]
	}
	if got := get(); got.Event.ID != ask || got.Until != q.at.Add(tenMinutes).UnixMilli() {
		t.Errorf("%+v", got)
	}
	q.write(id, "wait with that") // a person wrote there, so it waits without end
	if got := get(); got.Until != 0 {
		t.Errorf("%+v", got)
	}
}

// A question about another computer says which one, so that the page can say where to answer.
func TestAQuestionAboutAnotherComputerWaits(t *testing.T) {
	n, pc := supervisorNet(t)
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	id := n.thread(pc, boss, "", "c", "big")
	ev := question("far-one-1", "ls")
	ev.Computer = "laptop"
	if _, err := n.srv.store.Append(id, ev); err != nil {
		t.Fatal(err)
	}
	if list, _ := n.under(boss); len(list) != 1 || list[0].Event.Computer != "laptop" {
		t.Errorf("%+v", list)
	}
}
