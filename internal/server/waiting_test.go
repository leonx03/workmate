package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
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

	one, man := n.thread(pc, boss, "", "c", "big"), n.thread(pc, boss, wire.Lead, "c", "big")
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

	// A lead at rest that is put away takes what is under it out of sight, as in the column. What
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
	man, plain := n.thread(pc, boss, wire.Lead, "c", "big"), n.thread(pc, boss, "", "c", "big")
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

// marks gives what the conversation of a coordinator says of the questions under it, as a
// page gets it: the thread, the question, how it ended, by whom, and the words.
func (q *quiet) marks(boss string) string {
	q.t.Helper()
	code, raw := q.do("phone", "GET", "/api/sessions/"+boss+"/events?own=1", nil)
	var got struct{ Events []wire.Event }
	if code != 200 || json.Unmarshal([]byte(raw), &got) != nil {
		q.t.Fatal(code, raw)
	}
	var out []string
	for _, ev := range got.Events {
		if m := ev.Asked; ev.Kind == wire.Asked && m != nil {
			private := ""
			if m.Private {
				private = "private"
			}
			out = append(out, strings.Join([]string{q.name(m.Session), m.ID, m.How, m.By, ev.Text, private}, "|"))
		}
	}
	return strings.Join(out, "\n")
}

// name is the title of a session, so that a test can name it.
func (q *quiet) name(id string) string {
	x, err := q.s.store.Session(id)
	if err != nil {
		return "deleted"
	}
	return x.Title
}

func (q *quiet) thread(parent, role, title string) string {
	q.t.Helper()
	id, evs, err := q.s.store.Create(wire.Session{Computer: q.pc, Folder: "/w", Account: "c", Model: "m", Role: role, Parent: parent, Title: title}, "do it", parent)
	if err != nil {
		q.t.Fatal(err)
	}
	q.s.pushEvents(id, evs)
	return id
}

func (q *quiet) marked(what string, want ...string) {
	q.t.Helper()
	if got := q.marks(q.boss); got != strings.Join(want, "\n") {
		q.t.Errorf("%s:\n%s\nnot\n%s", what, got, strings.Join(want, "\n"))
	}
}

func (q *quiet) answer(id, ask string, ok bool) int {
	q.t.Helper()
	code, _ := q.do("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask, "ok": ok})
	return code
}

// Each way that a question can end stays in the conversation of the coordinator, and
// an answer counts once, for the question that was shown.
func TestHowAQuestionEndedStays(t *testing.T) {
	q := newQuiet(t)
	id := q.thread(q.boss, "", "plums")
	var want []string
	open := func(text string) string {
		t.Helper()
		ask := q.asks(id, text)
		want = append(want, "plums|"+ask+"|||Bash: "+text+"|")
		q.marked("open: "+text, want...)
		return ask
	}
	ended := func(what, ask, how, by string) {
		t.Helper()
		want = append(want, "plums|"+ask+"|"+how+"|"+by+"||")
		q.marked(what, want...)
		if got := q.answer(id, ask, true); got != http.StatusConflict {
			t.Errorf("%s: another answer gives %d", what, got)
		}
		q.marked(what+", after another answer", want...)
	}

	ask := open("push")
	if got := q.answer(id, ask, true); got != http.StatusNoContent {
		t.Fatal(got)
	}
	ended("approved", ask, wire.AskApproved, "phone")

	ask = open("mail")
	if got := q.answer(id, ask, false); got != http.StatusNoContent {
		t.Fatal(got)
	}
	ended("refused", ask, wire.AskRefused, "phone")

	ask = open("read")
	q.happen(id, wire.Event{Kind: wire.Answer, ID: ask, OK: true, By: "desktop"})
	ended("by another device", ask, wire.AskApproved, "desktop")

	ask = open("wait")
	q.later(tenMinutes)
	ended("left out", ask, wire.AskLeft, "")

	// In the window it was approved just before the refusal got there, so it ran after all.
	q.happen(id, wire.Event{Kind: wire.Answer, ID: ask, OK: true, By: "desktop"})
	want = append(want, "plums|"+ask+"|approved|desktop||")
	q.marked("a yes that came just before", want...)

	ask = open("look")
	q.happen(id, wire.Event{Kind: wire.Answer, ID: ask, By: "cancelled"})
	ended("taken back", ask, wire.AskGone, "")

	ask = open("stay")
	q.happen(id, wire.Event{Kind: wire.Stopped, Text: "stopped"})
	ended("the thread stopped", ask, wire.AskGone, "")

	// What is refused at once was never open, so nobody saw it.
	q.s.markAsks(q.boss)
	q.marked("looked at once more", want...)
}

func TestTwoQuestionsAtOnce(t *testing.T) {
	q := newQuiet(t)
	lead := q.thread(q.boss, wire.Lead, "lead")
	one, deep, other := q.thread(q.boss, "", "one"), q.thread(lead, "", "deep"), q.thread(q.begin("", wire.Coordinator, "/w", "c"), "", "other")
	q.asks(other, "not here")
	a, b, c := q.asks(one, "a"), q.asks(deep, "b"), q.asks(one, "c")
	want := []string{"one|" + a + "|||Bash: a|", "deep|" + b + "|||Bash: b|", "one|" + c + "|||Bash: c|"}
	q.marked("three at once", want...)
	if got := q.answer(deep, a, true); got != http.StatusConflict {
		t.Errorf("an answer to the question of another thread: %d", got)
	}
	q.marked("an answer in the wrong place", want...)
	done := make(chan int, 2)
	for _, x := range [][2]string{{one, c}, {deep, b}} {
		go func() { done <- q.answer(x[0], x[1], x[1] == b) }()
	}
	if x, y := <-done, <-done; x != http.StatusNoContent || y != http.StatusNoContent {
		t.Fatal(x, y)
	}
	got := strings.Split(q.marks(q.boss), "\n")
	slices.Sort(got[3:])
	want = append(want, "deep|"+b+"|approved|phone||", "one|"+c+"|refused|phone||")
	if !slices.Equal(got, want) {
		t.Errorf("%q\nnot\n%q", got, want)
	}
}

// What is out of sight or gone does not stay open there.
func TestTheMarkOfAThreadThatGoes(t *testing.T) {
	q := newQuiet(t)
	lead := q.thread(q.boss, wire.Lead, "lead")
	one, deep := q.thread(q.boss, "", "SECRETONE"), q.thread(lead, "", "deep")
	q.takes(lead)
	q.ends(lead)
	a, b := q.asks(one, "SECRETSTEP"), q.asks(deep, "b")
	first := "SECRETONE|" + a + "|||Bash: SECRETSTEP|"
	below := "deep|" + b + "|||Bash: b|"
	q.marked("both are open", first, below)

	q.must("phone", "POST", "/api/sessions/"+lead+"/archive", map[string]bool{"ok": true})
	q.marked("the lead above it is archived", first, below, "deep|"+b+"|gone|||")
	q.must("phone", "POST", "/api/sessions/"+lead+"/archive", map[string]bool{"ok": false})
	q.marked("and back", first, below, "deep|"+b+"|gone|||", below)

	q.off() // else what asks cannot be deleted
	q.must("phone", "DELETE", "/api/sessions/"+one, nil)
	q.marked("one is deleted", "deleted|"+a+"||||", below, "deep|"+b+"|gone|||", below, "deleted|"+a+"|gone|||")
	kept, err := os.ReadFile(filepath.Join(q.s.opt.Dir, "sessions", q.boss+".jsonl"))
	if err != nil || strings.Contains(string(kept), "SECRET") {
		t.Errorf("a deleted thread leaves its words: %v %s", err, kept)
	}
	q.must("phone", "POST", "/api/sessions/"+deep+"/archive", map[string]bool{"ok": true})
	if got := q.marks(q.boss); !strings.HasSuffix(got, "deep|"+b+"|gone|||") || len(q.s.store.Marks(q.boss)) != 0 {
		t.Errorf("one is archived: %s", got)
	}
}

// A start finds what ended or began while the server could not write it down.
func TestMarksAfterANewStart(t *testing.T) {
	p := newPast(t, false)
	thread := p.session(wire.Session{Title: "one", Account: "c", Parent: p.id}, "do it")
	step := func(evs ...wire.Event) {
		t.Helper()
		if _, err := p.srv.store.Append(thread, evs...); err != nil {
			t.Fatal(err)
		}
	}
	marked := func(what string, want ...string) {
		t.Helper()
		var got []string
		p.srv.store.Walk(p.id, func(ev wire.Event) {
			if ev.Kind == wire.Asked {
				got = append(got, ev.Asked.ID+" "+ev.Asked.How+" "+ev.Asked.By)
			}
		})
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, not %q", what, got, want)
		}
	}
	step(question("a", "ls"), question("b", "ls"), question("c", "ls")) // and it stopped before it wrote more
	p.open()
	marked("open", "a  ", "b  ", "c  ")
	p.open()
	marked("still open", "a  ", "b  ", "c  ")
	step(wire.Event{Kind: wire.Answer, ID: "a", OK: true, By: "phone"}, store.Nobody("c"))
	p.open()
	marked("two ended", "a  ", "b  ", "c  ", "a approved phone", "c left ")
	step(wire.Event{Kind: wire.Stopped, Text: "gone"})
	p.open()
	marked("all ended", "a  ", "b  ", "c  ", "a approved phone", "c left ", "b gone ")
	p.open()
	marked("nothing new", "a  ", "b  ", "c  ", "a approved phone", "c left ", "b gone ")
}

// The mark is only for the page: the row of the coordinator stays as it was, but for the
// number of its last step, and no app can write one.
func TestAMarkChangesNothingElse(t *testing.T) {
	q := newQuiet(t)
	id := q.thread(q.boss, "", "plums")
	for _, state := range []string{"at work", "at rest"} {
		if state == "at rest" {
			q.takes(q.boss)
			q.ends(q.boss)
		}
		row := func() wire.Session {
			q.s.pushRow(q.boss)
			list := q.rows(q.boss)
			x := list[len(list)-1]
			x.Last = 0
			return x
		}
		begun, busy, pending := q.s.store.Begun(q.boss), q.s.store.Busy(q.boss), len(q.s.store.Pending(q.boss))
		was, last := row(), q.session(q.boss).Last
		time.Sleep(3 * time.Millisecond) // else Updated could not differ
		ask := q.asks(id, "push "+state)
		if x := row(); !reflect.DeepEqual(x, was) {
			t.Errorf("%s, a question opened:\n%+v\nnot\n%+v", state, x, was)
		}
		q.answer(id, ask, true)
		if x := row(); !reflect.DeepEqual(x, was) {
			t.Errorf("%s, it ended:\n%+v\nnot\n%+v", state, x, was)
		}
		if q.session(q.boss).Last != last+2 || !reflect.DeepEqual(q.s.store.Begun(q.boss), begun) || q.s.store.Busy(q.boss) != busy || len(q.s.store.Pending(q.boss)) != pending {
			t.Errorf("%s: the turn of the coordinator changed", state)
		}
	}

	is := q.marks(q.boss)
	for _, how := range []string{"", wire.AskApproved} {
		q.happen(q.boss, wire.Event{Kind: wire.Asked, Text: "false", Asked: &wire.AskMark{Session: id, ID: "x", Seq: 3, How: how}})
	}
	if got := q.marks(q.boss); got != is || len(q.s.store.Marks(q.boss)) != 0 {
		t.Errorf("an app wrote a mark: %s", got)
	}
}

// A page hears of a coordinator with which message a turn begins: only its ID, and nothing of what
// else the computer tells of messages. Of any other session it hears nothing of that.
func TestAPageHearsWithWhichMessageATurnBegins(t *testing.T) {
	n, pc := supervisorNet(t)
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	for _, id := range []string{boss, n.thread(pc, boss, wire.Lead, "c", "big"), n.thread(pc, boss, "", "c", "big")} {
		first := n.srv.store.Pending(id)[0].ID
		n.happen(id, wire.Event{Kind: wire.Got, ID: wire.Has + wire.User + ":" + first}, wire.Event{Kind: wire.Got, ID: wire.User + ":" + first, OK: true, Text: "SECRET", At: 5},
			wire.Event{Kind: wire.Text, Text: "hello"}, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Got, ID: wire.User + ":refused"},
			wire.Event{Kind: wire.Got, ID: "compact:sum", OK: true}, wire.Event{Kind: wire.Got, ID: "stop:one"})
		var got struct{ Events []map[string]any }
		code, raw := n.text("phone", "GET", "/api/sessions/"+id+"/events?own=1", nil)
		if json.Unmarshal([]byte(raw), &got); code != 200 {
			t.Fatal(code, raw)
		}
		var kinds, said []string
		for _, ev := range got.Events {
			kinds = append(kinds, ev["kind"].(string))
			if ev["kind"] == wire.Got {
				delete(ev, "seq")
				b, _ := json.Marshal(ev)
				said = append(said, string(b))
			}
		}
		want, wantKinds := "", "user text done"
		if id == boss {
			want, wantKinds = `{"id":"`+first+`","kind":"got","ok":true}`, "user got text done"
		}
		if strings.Join(said, " ") != want || strings.Join(kinds, " ") != wantKinds {
			t.Errorf("a page gets %s as %s, not %s as %s", kinds, said, wantKinds, want)
		}
	}
}

// Of a private session the mark says only that it waited, on the disk and on the page.
func TestTheMarkOfAPrivateSession(t *testing.T) {
	n, pc := supervisorNet(t)
	ask := wire.Event{Kind: wire.Ask, ID: "q", Tool: "SECRETTOOL", Text: "SECRET", Detail: "SECRET", Why: "It wants SECRET"}
	outside, home := n.begin(pc, "/w", "c", "big", wire.Coordinator), n.begin(pc, "/w", "o", "qwen", wire.Coordinator)
	hidden, open := n.thread(pc, outside, "", "o", "qwen"), n.thread(pc, home, "", "o", "qwen")
	for _, id := range []string{hidden, open} {
		n.happen(id, ask)
		if got := n.do("phone", "", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "q", "ok": true}); got != 204 {
			t.Fatal(got)
		}
	}
	events := func(id string) string {
		t.Helper()
		code, raw := n.text("phone", "GET", "/api/sessions/"+id+"/events", nil)
		if code != 200 {
			t.Fatal(code, raw)
		}
		return raw
	}
	raw := events(outside)
	for _, how := range []string{``, `,"how":"gone"`} {
		if want := `"kind":"asked","asked":{"session":"` + hidden + `","id":"q","seq":3` + how + `,"private":true}}`; !strings.Contains(raw, want) {
			t.Errorf("%s\nhas no\n%s", raw, want)
		}
	}
	kept, _ := os.ReadFile(filepath.Join(n.srv.opt.Dir, "sessions", outside+".jsonl"))
	lacks(t, "the page", raw, "SECRET", "Plum cart", wire.AskApproved)
	lacks(t, "the disk", string(kept), "SECRET", "Plum cart")
	if raw := events(home); !strings.Contains(raw, `"text":"SECRETTOOL: SECRET"`) || !strings.Contains(raw, `"how":"approved","by":"phone"`) {
		t.Errorf("a coordinator with an own model: %s", raw)
	}

	// It stays so once that session goes on with an outside model.
	if _, err := n.srv.store.Append(hidden, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.User, ID: "later", Text: "go on", Account: "c", Model: "big"}); err != nil {
		t.Fatal(err)
	}
	lacks(t, "after it went outside", events(outside), "SECRET", wire.AskApproved)
}

// The words come live too, one line of at most 120 characters, and a page that connects
// again gets them as well.
func TestTheWordsOfAMark(t *testing.T) {
	q := newQuiet(t)
	id := q.thread(q.boss, "", "plums")
	for len(q.page.out) > 0 {
		<-q.page.out
	}
	q.asks(id, "one\ntwo "+strings.Repeat("long ", 100))
	live := ""
	for len(q.page.out) > 0 {
		if b := string(<-q.page.out); strings.Contains(b, `"kind":"asked"`) {
			live += b
		}
	}
	var m stepMsg
	if json.Unmarshal([]byte(strings.TrimPrefix(live, "event: steps\ndata: ")), &m) != nil || m.Session != q.boss || len(m.Events) != 1 {
		t.Fatal(live)
	}
	if text := m.Events[0].Text; !strings.HasPrefix(text, "Bash: one two long") || len([]rune(text)) > 120 {
		t.Errorf("%q", text)
	}
	if got := q.marks(q.boss); !strings.Contains(got, m.Events[0].Text) {
		t.Errorf("%s has other words than %s", got, live)
	}
}

// Nothing that goes to a model tells of a mark. The same conversation with a step in each
// place that says nothing gives every word the same.
func TestTheModelNeverSeesAMark(t *testing.T) {
	when := regexp.MustCompile(`\d{4}-\d\d-\d\d \d\d:\d\d|\d+ (seconds?|minutes?) ago`)
	const boss, thread = "bossbossboss", "threadthread"
	tells := func(marks bool) map[string]string {
		p := &past{t: t, dir: t.TempDir()}
		p.open()
		p.join()
		p.id = p.session(wire.Session{ID: boss, Title: "work", Role: wire.Coordinator, Account: "c", Model: "big"}, "the first message")
		p.id = store.Named(boss)
		kid := p.session(wire.Session{ID: thread, Title: "one", Account: "c", Model: "big", Parent: p.id}, "do it")
		n := int64(0)
		add := func(evs ...wire.Event) {
			for _, ev := range evs {
				between := wire.Event{Kind: wire.Measured}
				if n++; marks {
					between = wire.Event{Kind: wire.Asked, Asked: &wire.AskMark{Session: kid, ID: "SECRETASK", Seq: 3, How: []string{"", wire.AskApproved, wire.AskLeft}[n%3], By: "SECRETPHONE"}}
				}
				p.add(ev, between)
			}
		}
		for _, x := range p.srv.store.Pending(p.id) {
			add(wire.Event{Kind: wire.Got, ID: store.CommandID(x), OK: true})
		}
		add(wire.Event{Kind: wire.Text, Text: "I look at the cart"}, wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash", Text: "ls"}, wire.Event{Kind: wire.Result, ID: "t", OK: true, Text: "cart.js"},
			question("own", "git push"), wire.Event{Kind: wire.Answer, ID: "own", OK: true, By: "phone"},
			wire.Event{Kind: wire.KeptState, Text: "halfway"}, wire.Event{Kind: wire.Decided, Decision: &wire.Decision{ID: "d1", About: "color", Words: "blue", Seq: 2}},
			wire.Event{Kind: wire.Text, Text: "It is done"}, wire.Event{Kind: wire.Done},
			wire.Event{Kind: wire.User, ID: "m2", Text: "make it red", By: "phone", Account: "c", Model: "big"}, wire.Event{Kind: wire.Got, ID: "user:m2", OK: true}, wire.Event{Kind: wire.Done})
		out := map[string]string{}
		for name, q := range map[string]wire.SupervisorAsk{"look_back": {}, "look_back open": {Open: true}, "look_back from": {From: 1}, "look_back find": {Find: "the"}, "look_back for a mark": {Find: "SECRETASK"}} {
			out[name] = p.back(q)
		}
		me, _ := p.srv.store.Session(p.id)
		for name, q := range map[string]wire.SupervisorAsk{"show_sessions": {Do: "look"}, "read_session": {Do: "read", To: kid}} {
			q.Session = p.id
			got, err := p.srv.supervised(me, p.srv.linkOf("pc"), q)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			out[name] = fmt.Sprintf("%+v", got)
		}
		out["History"] = p.srv.store.History(p.id, me.Last+1, store.MaxHistory)
		out["recall"] = p.srv.recall(p.srv.linkOf("pc"), me, wire.Event{Seq: me.Last + 1, Kind: wire.User, Account: "d", Model: "big"}).text
		out["what it said"] = p.srv.said(p.id, 4000)
		return out
	}
	with, without := tells(true), tells(false)
	for name, text := range with {
		if a, b := when.ReplaceAllString(text, "T"), when.ReplaceAllString(without[name], "T"); a != b || len(a) < 10 || strings.Contains(strings.Replace(a, "SECRETASK", "", 0), "SECRET") && !strings.HasPrefix(a, "Nothing in this conversation") {
			t.Errorf("%s: with marks\n%s\nand without\n%s", name, a, b)
		}
	}
}
