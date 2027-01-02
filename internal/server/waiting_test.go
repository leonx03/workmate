package server

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	if want := `{"asks":[{"session":"` + hidden + `","way":["` + hidden + `"],"private":true,"event":{"kind":"ask","id":"q"}}],"held":[],"replies":true}`; strings.TrimSpace(raw) != want {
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

// A page hears with which message a turn begins: only its ID, and nothing of what else the computer
// tells of messages. So it knows of a message that waited that it has a turn of its own now.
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
		want, wantKinds := `{"id":"`+first+`","kind":"got","ok":true}`, "user got text done"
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
// asksList asks for the list of what waits, as the app does for the tool of a coordinator.
func (q *quiet) asksList(id string) (int, string) {
	q.t.Helper()
	return q.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: id, Do: "waiting"})
}

func (q *quiet) showed(id string) (list []wire.Event) {
	q.s.store.Walk(id, func(ev wire.Event) {
		if ev.Kind == wire.Showed {
			list = append(list, ev)
		}
	})
	return list
}

// The answer is the same, letter for letter, whatever waits, also if nothing does or it is private.
func TestTheAnswerWhenTheListShows(t *testing.T) {
	want := ""
	for what, waits := range map[string]func(q *quiet){
		"nothing": func(q *quiet) {},
		"much": func(q *quiet) {
			for _, name := range []string{"SECRETONE", "SECRETTWO"} {
				one := q.thread(q.boss, "", name)
				q.takes(one)
				q.misses(one, "SECRETPUSH")
				q.speaks(one, "SECRETWORDS?")
				q.work(one)
				q.asks(one, "SECRETMAIL")
			}
			q.talks(q.thread(q.boss, wire.Lead, "SECRETLEAD"), q.boss)
		},
		"something private": func(q *quiet) {
			q.l.hello.Accounts = append(q.l.hello.Accounts, wire.Account{ID: "o", Kind: wire.Own, SignedIn: true, Models: []wire.Model{{ID: "m"}}})
			one := q.thread(q.boss, "", "SECRETONE")
			q.takes(one)
			q.speaks(one, "x")
			if _, err := q.s.store.Append(one, wire.Event{Kind: wire.User, ID: "own", Text: "SECRET", From: q.boss, By: wire.Coordinator, Account: "o", Model: "m", Own: true}); err != nil {
				t.Fatal(err)
			}
			q.takes(one)
			q.misses(one, "SECRETPUSH")
			if list := q.held(); len(list) != 1 || !list[0].Private {
				t.Fatalf("%+v", list)
			}
		},
	} {
		q := newQuiet(t)
		waits(q)
		q.ends(q.boss)
		q.write(q.boss, "how are things?")
		for busy(q.session(q.boss)) && len(q.s.store.Pending(q.boss)) > 0 {
			q.takes(q.boss)
		}
		code, text := q.asksList(q.boss)
		if code != http.StatusOK || strings.Contains(text, "SECRET") || !strings.Contains(text, "Workmate shows the user here all that waits for them, with buttons. Do not repeat it, and do not guess what is in it. Say only how the rest is.") {
			t.Errorf("%s: %d %s", what, code, text)
		}
		if want == "" {
			want = text
		} else if text != want {
			t.Errorf("%s: %s\nand not\n%s", what, text, want)
		}
		if list := q.showed(q.boss); len(list) != 1 || !reflect.DeepEqual(list[0], wire.Event{Seq: list[0].Seq, At: list[0].At, Kind: wire.Showed}) {
			t.Errorf("%s: %+v", what, list)
		}
	}
}

// The list only shows in a turn in which a person wrote something, and once in each.
func TestWhenTheListShows(t *testing.T) {
	q := newQuiet(t)
	one := q.thread(q.boss, "", "one")
	lead := q.thread(q.boss, wire.Lead, "lead")
	q.write(lead, "how are things?")
	q.takes(lead)
	for what, id := range map[string]string{"a lead": lead, "an ordinary session": one, "none": "nothing"} {
		if code, text := q.asksList(id); code == http.StatusOK || strings.Contains(text, "shows the user") {
			t.Errorf("%s: %d %s", what, code, text)
		}
	}
	if code, _ := q.do("phone", "POST", "/api/app/lead", wire.SupervisorAsk{Session: q.boss, Do: "waiting"}); code == http.StatusOK {
		t.Error("a phone may ask it")
	}
	is := func(what string, want int, shows bool) {
		t.Helper()
		code, text := q.asksList(q.boss)
		if n := len(q.showed(q.boss)); code != http.StatusOK || n != want || strings.Contains(text, "shows the user here") != shows {
			t.Errorf("%s: %d steps, %d %s", what, n, code, text)
		}
	}
	is("in the turn of the first message", 1, true)
	is("twice in a turn", 1, true)
	q.again()
	is("and after a new start", 1, true)
	q.speaks(q.boss, "all is well")
	if code, text := q.asksList(q.boss); code == http.StatusOK || len(q.showed(q.boss)) != 1 {
		t.Errorf("at rest: %d %s", code, text)
	}

	q.takes(one)
	q.speaks(one, "it is done")
	q.takes(q.boss)
	is("in the turn of a report", 1, false)
	q.speaks(q.boss, "good")
	q.write(q.boss, "how are things?")
	q.takes(q.boss)
	is("asked again", 2, true)

	// With a press a person wrote nothing.
	q.talks(q.boss, lead)
	if code, why := q.goOn("phone", q.boss, q.card(q.boss).Mark); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	q.takes(q.boss)
	is("in the turn of a press", 2, false)
	if x := q.session(q.boss); !busy(x) {
		t.Errorf("%+v", x)
	}
}

// Only the server makes this step, and only with the tool.
func TestNobodyElseShowsTheList(t *testing.T) {
	q := newQuiet(t)
	was := q.session(q.boss).Last
	q.happen(q.boss, wire.Event{Kind: wire.Showed}, wire.Event{Kind: wire.Showed, Text: "x"})
	for _, peer := range []string{"phone", "pc"} {
		q.do(peer, "POST", "/api/sessions/"+q.boss+"/messages", map[string]any{"kind": wire.Showed})
	}
	if x := q.session(q.boss); len(q.showed(q.boss)) != 0 || x.Last != was {
		t.Errorf("%+v", x)
	}
}

func TestTheModelNeverSeesAMark(t *testing.T) {
	when := regexp.MustCompile(`\d{4}-\d\d-\d\d \d\d:\d\d|\d+ (seconds?|minutes?) ago`)
	const boss, thread, leads = "bossbossboss", "threadthread", "leadleadlead"
	tells := func(marks bool) map[string]string {
		p := &past{t: t, dir: t.TempDir()}
		p.open()
		p.join()
		p.id = p.session(wire.Session{ID: boss, Title: "work", Role: wire.Coordinator, Account: "c", Model: "big"}, "the first message")
		p.id = store.Named(boss)
		kid := p.session(wire.Session{ID: thread, Title: "one", Account: "c", Model: "big", Parent: p.id}, "do it")
		lead := p.session(wire.Session{ID: leads, Title: "two", Role: wire.Lead, Account: "c", Model: "big", Parent: p.id}, "keep the stock")
		// The steps of the count and of the lock stand in a lead, and there only the server writes them.
		in := func(ev, mark wire.Event) {
			if !marks {
				mark = wire.Event{Kind: wire.Measured}
			}
			if _, err := p.srv.store.Append(lead, ev, mark); err != nil {
				t.Fatal(err)
			}
		}
		more := func(id, text string) wire.Event {
			return wire.Event{Kind: wire.User, ID: id, Text: text, From: p.id, By: wire.Coordinator, Account: "c", Model: "big"}
		}
		for _, x := range p.srv.store.Pending(lead) {
			in(wire.Event{Kind: wire.Got, ID: store.CommandID(x), OK: true}, wire.Event{Kind: wire.Counted, ID: "SECRETASK", OK: true})
		}
		in(wire.Event{Kind: wire.Text, Text: "the stock is counted"}, wire.Event{Kind: wire.Counted, ID: "SECRETASK"})
		in(wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Counted, ID: "SECRETLIFT", OK: true, Lifted: true})
		in(more("l2", "now the stock of the shop"), wire.Event{Kind: wire.Counted, ID: "SECRETLATER", OK: true})
		in(wire.Event{Kind: wire.Got, ID: "user:l2", OK: true}, wire.Event{Kind: wire.Counted})
		in(wire.Event{Kind: wire.Text, Text: "the stock of the shop is counted"}, wire.Event{Kind: wire.Counted, ID: "SECRETLATER"})
		in(wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Counted, ID: "SECRETLAST", OK: true})
		n := int64(0)
		add := func(evs ...wire.Event) {
			for _, ev := range evs {
				between := wire.Event{Kind: wire.Measured}
				if n++; marks && n%5 == 4 {
					between = wire.Event{Kind: wire.Showed}
				} else if marks && n%7 == 0 {
					between = wire.Event{Kind: wire.Counted, ID: "SECRETASK", OK: n%2 == 0, Lifted: n%3 == 0}
				} else if marks {
					between = wire.Event{Kind: wire.Asked, Asked: &wire.AskMark{Session: kid, ID: "SECRETASK", Seq: 3, How: []string{"", wire.AskApproved, wire.AskLeft}[n%3], By: "SECRETPHONE"}}
					if n%2 == 0 {
						between = wire.Event{Kind: wire.Told, Text: "SECRETASK", Told: &wire.ReplyMark{Session: kid, Seq: 2, End: 4, How: []string{"", wire.ReplyDone, wire.ReplyUndone}[n%3]}}
					}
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
		// An answer has the mark of the lock that the card showed, and what became of that.
		answer := wire.Event{Kind: wire.User, ID: "m3", Text: "The choice c1: option 1", By: "phone", Account: "c", Model: "big", Answers: &wire.AnswerTo{ID: "c1", Option: 1}}
		if marks {
			answer.Counts, answer.Answers.Lets, answer.Answers.Lock = true, "SECRETMARK", wire.LockLifted
		}
		add(wire.Event{Kind: wire.LeftChoice, Choice: &wire.Choice{ID: "c1", Question: "Which stock?", Options: []string{"the blue one", "the other"}, Session: lead}}, answer)
		out := map[string]string{}
		drain(p.srv.linkOf("pc"))
		p.srv.deliver(p.id, []wire.Event{answer})
		for _, x := range drain(p.srv.linkOf("pc")) {
			x.Room = nil // else its place in memory
			out["the answer"] += fmt.Sprintf("%+v", x)
		}
		for name, q := range map[string]wire.SupervisorAsk{"look_back": {}, "look_back open": {Open: true}, "look_back from": {From: 1}, "look_back find": {Find: "the"}, "look_back for a mark": {Find: "SECRETASK"}} {
			out[name] = p.back(q)
		}
		me, _ := p.srv.store.Session(p.id)
		for name, q := range map[string]wire.SupervisorAsk{"show_sessions": {Do: "look"}, "read_session": {Do: "read", To: kid}, "read_session of the lead": {Do: "read", To: lead}} {
			q.Session = p.id
			got, err := p.srv.supervised(me, p.srv.linkOf("pc"), q)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			out[name] = fmt.Sprintf("%+v", got)
		}
		out["History"] = p.srv.store.History(p.id, me.Last+1, store.MaxHistory)
		out["recall"] = p.srv.recall(p.srv.linkOf("pc"), me, wire.Event{Seq: me.Last + 1, Kind: wire.User, Account: "d", Model: "big"}).text
		out["what it said"] = p.srv.said(p.id, 4000, 0)
		x, _ := p.srv.store.Session(lead)
		out["the report of the lead"] = reportOf(me, p.srv.endingOf(x, x.Last, "")).Text
		out["History of the lead"] = p.srv.store.History(lead, x.Last+1, store.MaxHistory)
		out["a new conversation of the lead"], _ = p.srv.historyOf(p.srv.linkOf("pc"), x, wire.Event{Seq: x.Last + 1, Kind: wire.User, Account: "d", Model: "big"})
		if got, err := p.srv.supervised(x, p.srv.linkOf("pc"), wire.SupervisorAsk{Session: lead, Do: "look"}); err != nil {
			t.Fatal(err)
		} else {
			out["show_sessions of the lead"] = got.Text
		}
		for _, name := range []string{"the answer", "read_session of the lead", "the report of the lead", "History of the lead", "a new conversation of the lead"} {
			if !strings.Contains(out[name], "stock") && !strings.Contains(out[name], "the blue one") {
				t.Errorf("%s has nothing of the lead, so it proves nothing: %s", name, out[name])
			}
		}
		return out
	}
	with, without := tells(true), tells(false)
	for name, text := range with {
		if a, b := when.ReplaceAllString(text, "T"), when.ReplaceAllString(without[name], "T"); a != b || len(a) < 10 || strings.Contains(strings.Replace(a, "SECRETASK", "", 0), "SECRET") && !strings.HasPrefix(a, "Nothing in this conversation") {
			t.Errorf("%s: with marks\n%s\nand without\n%s", name, a, b)
		}
	}
}

// toldOf gives what the conversation of a coordinator says of the replies from there, as a page gets
// it: the thread, how it ended, and the words.
func (p *pier) toldOf(boss string) (out []string) {
	p.t.Helper()
	code, raw := p.do("phone", "GET", "/api/sessions/"+boss+"/events?own=1", nil)
	var got struct{ Events []wire.Event }
	if code != 200 || json.Unmarshal([]byte(raw), &got) != nil {
		p.t.Fatal(code, raw)
	}
	for _, ev := range got.Events {
		if m := ev.Told; ev.Kind == wire.Told && m != nil {
			name := "deleted"
			if x, err := p.s.store.Session(m.Session); err == nil {
				name = x.Title
			}
			out = append(out, strings.TrimRight(strings.Join([]string{name, m.How, ev.Text}, "|"), "|"))
		}
	}
	return out
}

func (q *quiet) tells(what string, want ...string) {
	q.t.Helper()
	if got := q.toldOf(q.boss); !slices.Equal(got, want) {
		q.t.Errorf("%s: %q, not %q", what, got, want)
	}
}

// A reply stays in the conversation of the coordinator: a mark when it was sent, and one when its
// turn ended.
func TestTheMarkOfAReply(t *testing.T) {
	q := newQuiet(t)
	lead := q.thread(q.boss, wire.Lead, "lead")
	one, deep := q.thread(q.boss, "", "one"), q.thread(lead, "", "deep")
	q.takes(one)
	q.takes(deep)
	want := []string{}
	step := func(what string, more ...string) {
		t.Helper()
		want = append(want, more...)
		q.tells(what, want...)
	}
	q.replies(q.boss, one, "make  it\nred")
	step("sent", "one||make it red")
	q.replies(q.boss, deep, strings.Repeat("é", 201))
	step("another one, and a long one", "deep||"+strings.Repeat("é", 200)+"…")
	q.speaks(one, "the work is done")
	step("the turn before it ended")
	q.takes(one)
	step("it began")
	q.speaks(one, "it is red")
	step("it ended", "one|done|it is red")

	q.replies(q.boss, one, "two")
	q.takes(one)
	q.happen(one, wire.Event{Kind: wire.Text, Text: "x"}, wire.Event{Kind: wire.Done, Text: "it broke"})
	step("it went wrong", "one||two", "one|failed|x")
	q.replies(q.boss, one, "three")
	q.takes(one)
	q.happen(one, wire.Event{Kind: wire.Text, Text: "x"})
	q.must("phone", "POST", "/api/sessions/"+one+"/stop", nil)
	q.happen(one, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, wire.Event{Kind: wire.Done})
	step("it was stopped", "one||three", "one|stopped|x")
	q.replies(q.boss, one, "four")
	id := store.CommandID(q.s.store.Pending(one)[0])
	q.must("phone", "POST", "/api/sessions/"+one+"/stop", nil)
	if len(q.s.store.Pending(one)) > 0 { // else it never left the server, and ended there
		q.happen(one, wire.Event{Kind: wire.Got, ID: id}, wire.Event{Kind: wire.Done})
	}
	step("no agent got it", "one||four", "one|undone")

	// Send again is a reply too, and takes its text from the one before.
	at := q.s.store.Replies(one)[3].Seq
	q.must("phone", "POST", "/api/sessions/"+one+"/messages", map[string]any{"again": at, "via": q.boss})
	step("sent again", "one||four")
	q.takes(one)
	q.speaks(one, "it is there")
	step("and ended", "one|done|it is there")

	// The row of the coordinator stays as it was, but for the number of its last step.
	was := q.session(q.boss)
	time.Sleep(3 * time.Millisecond)
	q.replies(q.boss, lead, "how far?")
	step("a lead", "lead||how far?")
	now := q.session(q.boss)
	if now.Last != was.Last+1 {
		t.Errorf("%d steps more", now.Last-was.Last)
	}
	if now.Last = was.Last; !reflect.DeepEqual(now, was) {
		t.Errorf("%+v\nnot\n%+v", now, was)
	}

	// No words are kept there, and a deleted thread leaves none behind.
	kept, err := os.ReadFile(filepath.Join(q.s.opt.Dir, "sessions", q.boss+".jsonl"))
	if err != nil || strings.Contains(string(kept), "éé") {
		t.Errorf("%v %s", err, kept)
	}
	q.off()
	q.must("phone", "DELETE", "/api/sessions/"+deep, nil)
	if got := q.toldOf(q.boss); got[1] != "deleted" || got[len(got)-1] != "deleted|stopped" || len(got) != len(want)+1 {
		t.Errorf("deleted: %q", got)
	}

	// No app can write one.
	is := q.toldOf(q.boss)
	for _, how := range []string{"", wire.ReplyDone} {
		q.happen(q.boss, wire.Event{Kind: wire.Told, Text: "false", Told: &wire.ReplyMark{Session: one, Seq: 2, How: how}})
	}
	if got := q.toldOf(q.boss); !slices.Equal(got, is) {
		t.Errorf("an app wrote a mark: %q", got)
	}
}

// The server can stop after it kept a reply and before it wrote the mark. A start finds that.
func TestTheMarkOfAReplyAfterANewStart(t *testing.T) {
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
		for range 2 {
			p.open()
			var got []string
			p.srv.store.Walk(p.id, func(ev wire.Event) {
				if ev.Kind == wire.Told {
					got = append(got, strings.TrimSpace(fmt.Sprint(ev.Told.Seq, " ", ev.Told.How)))
				}
			})
			if !slices.Equal(got, want) {
				t.Errorf("%s: %q, not %q", what, got, want)
			}
		}
	}
	for _, ev := range p.srv.store.Pending(thread) {
		step(wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true}, wire.Event{Kind: wire.Done})
	}
	reply := func(id string) { step(wire.Event{Kind: wire.User, ID: id, Text: id, By: "phone", Via: p.id}) }
	got := func(id string) wire.Event { return wire.Event{Kind: wire.Got, ID: "user:" + id, OK: true} }
	reply("a")
	marked("sent", "5")
	step(got("a"), wire.Event{Kind: wire.Text, Text: "x"}, wire.Event{Kind: wire.Done})
	reply("b")
	marked("one ended and another one came", "5", "5 done", "9")
	step(got("b"), wire.Event{Kind: wire.Text, Text: "x"}, wire.Event{Kind: wire.Done, Text: "no"})
	reply("c")
	step(got("c"), wire.Event{Kind: wire.Text, Text: "x"}, wire.Event{Kind: wire.Done})
	marked("one came and went", "5", "5 done", "9", "9 failed", "13", "13 done")
}

// The name of the coordinator only ever refuses more, and what is refused leaves nothing.
func TestWhichReplyIsRefused(t *testing.T) {
	n, pc := supervisorNet(t)
	n.join("stranger", "")
	boss, other, away := n.begin(pc, "/w", "c", "big", wire.Coordinator), n.begin(pc, "/w", "c", "big", wire.Coordinator), n.begin(pc, "/w", "c", "big", wire.Coordinator)
	lead, gone := n.thread(pc, boss, wire.Lead, "c", "big"), n.thread(pc, boss, wire.Lead, "c", "big")
	one, deep, under, hidden, theirs := n.thread(pc, boss, "", "c", "big"), n.thread(pc, lead, "", "c", "big"), n.thread(pc, gone, "", "c", "big"), n.thread(pc, boss, "", "o", "qwen"), n.thread(pc, away, "", "c", "big")
	alone := n.begin(pc, "/w/a", "c", "big", "")
	for _, id := range []string{away, gone} {
		n.finish(id, "done")
		if got := n.do("phone", "", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": true}); got != 204 {
			t.Fatal(got)
		}
	}
	for what, x := range map[string]struct {
		via, to string
		want    int
	}{
		"no such session":               {"nothing", one, 409},
		"a lead":                        {lead, deep, 409},
		"a thread":                      {one, one, 409},
		"a coordinator put away":        {away, theirs, 409},
		"a thread of another one":       {other, one, 409},
		"a session of the user":         {boss, alone, 409},
		"the coordinator itself":        {boss, boss, 409},
		"under a lead that is put away": {boss, under, 409},
		"a private thread":              {boss, hidden, 409},
		"no such thread":                {boss, "nothing", 404},
		"its thread":                    {boss, one, 204},
		"its lead":                      {boss, lead, 204},
		"one two levels down":           {boss, deep, 204},
	} {
		last := func() (all []int64) {
			for _, id := range []string{x.to, boss, other} {
				y, _ := n.srv.store.Session(id)
				all = append(all, y.Last)
			}
			return all
		}
		was := last()
		code, why := n.text("phone", "POST", "/api/sessions/"+x.to+"/messages", map[string]string{"text": "SECRET", "via": x.via})
		if code != x.want {
			t.Errorf("%s: %d %s", what, code, why)
		}
		if now := last(); code != 204 && !slices.Equal(now, was) {
			t.Errorf("%s: it left something", what)
		}
		if code != 204 {
			lacks(t, what, why, "SECRET", "Plum cart")
		}
	}
	// The same message in the session itself is as it was.
	if got := n.do("phone", "", "POST", "/api/sessions/"+hidden+"/messages", map[string]string{"text": "x"}); got != 204 {
		t.Errorf("a private one itself: %d", got)
	}
	code, raw := n.text("phone", "GET", "/api/sessions/"+boss+"/waiting", nil)
	if code != 200 || !strings.Contains(raw, `"replies":true`) {
		t.Errorf("the page does not hear that it can: %d %s", code, raw)
	}
}

// What a model asks through its app has no such field, so nothing goes in the name of the user.
func TestNoAgentReplies(t *testing.T) {
	q := newQuiet(t)
	id := q.thread(q.boss, "", "one")
	q.takes(id)
	q.speaks(id, "done")
	send := map[string]any{"session": q.boss, "do": "send", "to": id, "text": "make it red", "via": q.boss}
	if code, why := q.do("pc", "POST", "/api/app/lead", send); code != http.StatusOK {
		t.Fatal(code, why)
	}
	var last wire.Event
	q.s.store.Walk(id, func(ev wire.Event) {
		if ev.Kind == wire.User {
			last = ev
		}
	})
	if last.Text != "make it red" || last.Via != "" || last.From != q.boss || last.By != wire.Coordinator {
		t.Errorf("%+v", last)
	}
	q.happen(id, wire.Event{Kind: wire.User, ID: "m", Text: "make it blue", By: "phone", Via: q.boss})
	if n := len(q.s.store.Replies(id)); n != 0 || len(q.toldOf(q.boss)) != 0 {
		t.Errorf("%d replies of an agent", n)
	}
}

// What a person replied to a thread that is private, or became so, reaches no outside model.
func TestAReplyStaysPrivate(t *testing.T) {
	n, pc := supervisorNet(t)
	// Both are at home, and then the coordinator goes outside while the thread is at work.
	boss := n.begin(pc, "/w", "o", "qwen", wire.Coordinator)
	kid := n.thread(pc, boss, "", "o", "qwen")
	n.finish(boss, "I wait")
	say := func(id string, body map[string]any) {
		t.Helper()
		if code, why := n.text("phone", "POST", "/api/sessions/"+id+"/messages", body); code != 204 {
			t.Fatal(code, why)
		}
	}
	turn := func(id, text string) {
		t.Helper()
		n.happen(id, wire.Event{Kind: wire.Got, ID: store.CommandID(n.srv.store.Pending(id)[0]), OK: true}, wire.Event{Kind: wire.Text, Text: text}, wire.Event{Kind: wire.Done})
	}
	say(kid, map[string]any{"text": "SECRETREPLY", "via": boss})
	page := func() string {
		t.Helper()
		code, raw := n.text("phone", "GET", "/api/sessions/"+boss+"/events", nil)
		if code != 200 {
			t.Fatal(code, raw)
		}
		return raw
	}
	if !strings.Contains(page(), "SECRETREPLY") {
		t.Error("a coordinator at home does not show it")
	}
	say(boss, map[string]any{"text": "go on", "account": "c", "model": "big", "share": true})
	reaches := func(what string) {
		t.Helper()
		me := n.session(boss)
		if me.Own {
			t.Fatal("it is at home")
		}
		all := ""
		for _, q := range []wire.SupervisorAsk{{Do: "look"}, {Do: "read", To: kid}, {Do: "back", From: 1}, {Do: "back", Find: "SECRET"}} {
			got, err := n.srv.supervised(me, n.srv.linkOf(pc), q)
			if text := fmt.Sprint(got.Text, err); !strings.HasPrefix(text, "Nothing in this conversation") {
				all += text
			}
		}
		n.srv.store.Walk(boss, func(ev wire.Event) { all += fmt.Sprintf("%+v %+v\n", ev, ev.Told) })
		all += n.srv.recall(n.srv.linkOf(pc), me, wire.Event{Seq: me.Last + 1, Kind: wire.User, Account: "c", Model: "big"}).text
		all += n.srv.store.History(boss, me.Last+1, store.MaxHistory)
		all += page()
		lacks(t, what, all, "SECRET")
	}
	reaches("at work")
	turn(kid, "SECRETWORK")
	turn(kid, "SECRETANSWER")
	reaches("ended")
	reports := func() (list []string) {
		n.srv.store.Walk(boss, func(ev wire.Event) {
			if ev.About > 0 && ev.From == kid {
				list = append(list, ev.Text)
			}
		})
		return list
	}
	if list := reports(); len(list) != 1 || !strings.Contains(list[0], "does not go to an outside model") {
		t.Errorf("%q", list)
	}
	if raw := page(); !strings.Contains(raw, `"private":true`) {
		t.Errorf("the mark says nothing of it: %s", raw)
	}

	// The thread goes outside too. What was said at home before that, and was not told, stays there.
	own := func(ev wire.Event) wire.Event { ev.Account, ev.Model, ev.Own = "o", "qwen", true; return ev }
	if _, err := n.srv.store.Append(kid, own(wire.Event{Kind: wire.User, ID: "home", Text: "SECRETHOME", By: "phone", Via: boss}), wire.Event{Kind: wire.Got, ID: "user:home", OK: true}, wire.Event{Kind: wire.Text, Text: "SECRETSAID"}, wire.Event{Kind: wire.Done},
		own(wire.Event{Kind: wire.User, ID: "work", Text: "SECRETORDER", From: boss, By: wire.Coordinator}), wire.Event{Kind: wire.Got, ID: "user:work", OK: true}, wire.Event{Kind: wire.Text, Text: "SECRETPART"}, wire.Event{Kind: wire.Done}); err != nil {
		t.Fatal(err)
	}
	say(kid, map[string]any{"text": "SECRETTYPED", "account": "c", "model": "big", "share": true})
	say(kid, map[string]any{"text": "now it is open", "via": boss})
	turn(kid, "SECRETANSWER to what was typed there")
	turn(kid, "it is open")
	me := n.session(boss)
	list := reports()
	if len(list) != 2 {
		t.Fatalf("%q", list)
	}
	inOrder(t, "the report", list[1], "(A turn on a local model is left out here.", "(A turn on a local model is left out here.", wroteThere+"now it is open", "it is open")
	lacks(t, "the report", list[1], "SECRET")
	lacks(t, "the page", page(), "SECRET")
	if me.Own {
		t.Error("it went home")
	}

	// A reply that itself takes the thread home.
	kid = n.thread(pc, boss, "", "c", "big")
	turn(kid, "done")
	say(kid, map[string]any{"text": "SECRETREPLY", "via": boss, "account": "o", "model": "qwen"})
	turn(kid, "SECRETANSWER")
	reaches("a thread that goes home")
}

// ---- What a person missed, and what is locked ----

func heldIn(t *testing.T, code int, raw string) []heldThread {
	t.Helper()
	var got struct{ Held []heldThread }
	if code != 200 || json.Unmarshal([]byte(raw), &got) != nil || !strings.Contains(raw, `"held":[`) {
		t.Fatal(code, raw)
	}
	return got.Held
}

func (q *quiet) held() []heldThread {
	q.t.Helper()
	code, raw := q.do("phone", "GET", "/api/sessions/"+q.boss+"/waiting", nil)
	return heldIn(q.t, code, raw)
}

// holdsUp compares it: the title, what holds, what was missed, and how many more.
func (q *quiet) holdsUp(what string, want ...string) {
	q.t.Helper()
	got := []string{}
	for _, x := range q.held() {
		line := q.name(x.Session)
		for _, is := range []struct {
			on   bool
			word string
		}{{x.Locked, "locked"}, {x.Alone, "alone"}, {x.Busy, "busy"}, {x.Private, "private"}} {
			if is.on {
				line += " " + is.word
			}
		}
		for _, ev := range x.Missed {
			line += "|" + ev.Text
		}
		if x.More > 0 {
			line += fmt.Sprintf("|and %d", x.More)
		}
		if got = append(got, line); x.Mark == "" || x.Since == 0 {
			q.t.Errorf("%s: %+v", what, x)
		}
	}
	if !slices.Equal(got, want) {
		q.t.Errorf("%s:\n%q\nnot\n%q", what, got, want)
	}
}

// misses lets a session ask something that nobody answers.
func (q *quiet) misses(id, text string) string {
	q.t.Helper()
	ask := q.asks(id, text)
	q.later(tenMinutes)
	if !q.s.store.WasLeft(id, ask) {
		q.t.Fatalf("%s waits on", text)
	}
	return ask
}

// talks gives a session so many messages in a row that none came from a person, and lets it rest.
func (q *quiet) talks(id, from string) {
	q.t.Helper()
	for q.session(id).Alone < maxAlone {
		if _, err := q.s.store.Append(id, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "more", From: from, By: "Workmate", Account: "c", Model: "m"}); err != nil {
			q.t.Fatal(err)
		}
	}
	q.takes(id)
	for busy(q.session(id)) {
		q.speaks(id, "it is so")
	}
}

func (q *quiet) work(id string) {
	q.t.Helper()
	evs, err := q.s.store.Append(id, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "more", From: q.session(id).Parent, By: wire.Coordinator, Account: "c", Model: "m"})
	if err != nil {
		q.t.Fatal(err)
	}
	q.s.pushEvents(id, evs)
	q.takes(id)
}

func TestWhatWasMissed(t *testing.T) {
	q := newQuiet(t)
	one := q.thread(q.boss, "", "one")
	q.takes(one)
	q.holdsUp("nothing")
	ask := q.misses(one, "push")
	q.holdsUp("at work", "one busy|push")
	if x := q.held()[0]; !slices.Equal(x.Way, []string{one}) || x.Missed[0].ID != ask || x.Missed[0].Detail != "" || x.Missed[0].Src != "" || x.Missed[0].At == 0 || x.Since < x.Missed[0].At {
		t.Errorf("%+v", x)
	}
	q.speaks(one, strings.Repeat("é", 700)+" the end")
	q.holdsUp("at rest", "one locked|push")
	if x := q.held()[0]; !strings.HasSuffix(x.Said, "é the end") || len([]rune(x.Said)) != maxLastSaid || x.Since != q.session(one).At {
		t.Errorf("%d since %d: %s", len([]rune(x.Said)), x.Since, x.Said)
	}
	q.again()
	q.holdsUp("after a new start", "one locked|push")

	// New work lifts the lock, and what was missed stays.
	q.work(one)
	q.holdsUp("new work", "one busy|push")
	q.speaks(one, "done")
	q.holdsUp("its end", "one|push")

	// The same step again: open, answered, or missed once more.
	q.work(one)
	ask = q.asks(one, "push")
	q.holdsUp("asked again")
	q.later(tenMinutes)
	q.holdsUp("missed once more", "one busy|push")
	for _, ok := range []bool{true, false} {
		q.work(one)
		if q.answer(one, q.asks(one, "push"), ok) != http.StatusNoContent {
			t.Fatal("no answer")
		}
		q.holdsUp("asked again and answered")
		q.work(one)
		q.misses(one, "push")
		q.holdsUp("and missed later", "one busy|push")
	}
	q.misses(one, "mail")
	q.answer(one, q.asks(one, "look"), true)
	q.ends(one)
	q.holdsUp("an answer to another question lifts the lock", "one|push|mail")
	for _, text := range []string{"a", "b", "c"} {
		q.work(one)
		q.misses(one, text)
	}
	q.ends(one)
	q.holdsUp("more than a card shows", "one locked|push|mail|a|and 2")

	q.replies(q.boss, one, "leave it")
	q.holdsUp("a reply")
	q.takes(one)
	q.misses(one, "push")
	q.speaks(one, "x")
	q.write(one, "leave it")
	q.holdsUp("a message there")
}

// What else holds a session, or ends it, is no lock. The questions stay until a person writes there or
// puts it away.
func TestWhatIsNotLocked(t *testing.T) {
	q := newQuiet(t)
	begin := func(role string) string {
		id := q.thread(q.boss, role, "one")
		q.takes(id)
		q.misses(id, "push")
		return id
	}
	away := func(id string) { q.must("phone", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": true}) }
	id := begin("")
	q.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
	q.happen(id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, wire.Event{Kind: wire.Done})
	q.holdsUp("stopped", "one|push")
	away(id)
	q.holdsUp("put away")
	q.must("phone", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": false})
	q.holdsUp("and back")

	id = begin("")
	q.speaks(id, "x")
	q.off()
	q.holdsUp("its computer is off", "one|push")
	q.on()
	q.holdsUp("and on", "one locked|push")
	away(id)

	id = begin("")
	q.happen(id, wire.Event{Kind: wire.Done, Text: "a limit"})
	if _, err := q.s.store.Append(id, wire.Event{Kind: wire.Limited, Limited: &wire.AtLimit{Account: "c", Kind: wire.Claude, At: 1, Goes: 2}}); err != nil {
		t.Fatal(err)
	}
	if q.session(id).Limit == nil {
		t.Fatalf("no limit: %+v", q.session(id))
	}
	q.holdsUp("at a limit", "one|push")
	away(id)

	id = begin(wire.Lead)
	q.speaks(id, "x")
	q.holdsUp("a lead", "one locked|push")
	for _, x := range []struct{ state, want string }{{"busy", "one locked|push"}, {"done", "one|push"}} {
		if _, err := q.s.store.Append(id, wire.Event{Kind: wire.Tasks, Tasks: []wire.Task{{Text: "a", State: "done"}, {Text: "b", State: x.state}}}); err != nil {
			t.Fatal(err)
		}
		q.holdsUp("a lead of which the last task is "+x.state, x.want)
	}
}

// After too many messages without a person who leads is locked, at each depth and the coordinator
// itself, and only a person lifts that.
func TestLockedWithoutAPerson(t *testing.T) {
	q := newQuiet(t)
	lead := q.thread(q.boss, wire.Lead, "lead")
	deep := q.thread(lead, wire.Lead, "deep")
	plain := q.thread(q.boss, "", "plain")
	q.talks(plain, q.boss)
	q.holdsUp("a session that leads nothing")
	q.talks(deep, lead)
	q.holdsUp("two levels down", "deep locked alone")
	if x := q.held()[0]; !slices.Equal(x.Way, []string{lead, deep}) || x.Said != "it is so" || x.Since != q.session(deep).At {
		t.Errorf("%+v", x)
	}
	q.again()
	q.holdsUp("after a new start", "deep locked alone")
	q.work(deep)
	q.holdsUp("at work")
	q.speaks(deep, "x")
	q.holdsUp("new work does not lift it", "deep locked alone")
	tasks := func(state string) {
		if _, err := q.s.store.Append(deep, wire.Event{Kind: wire.Tasks, Tasks: []wire.Task{{Text: "a", State: state}}}); err != nil {
			t.Fatal(err)
		}
	}
	tasks("done")
	q.holdsUp("all its tasks are done")
	tasks("todo")
	q.replies(q.boss, deep, "go on")
	q.ends(deep)

	q.takes(lead)
	q.misses(lead, "push")
	q.talks(lead, q.boss)
	q.takes(deep)
	q.misses(deep, "mail")
	q.speaks(deep, "x")
	q.holdsUp("both reasons, and one that missed something", "lead locked alone|push", "deep locked|mail")
	q.write(lead, "go on")
	q.write(deep, "go on")
	q.holdsUp("a message there")

	q.talks(q.boss, lead)
	q.holdsUp("the coordinator itself", "coordinator in /w locked alone")
	if x := q.held()[0]; x.Session != q.boss || x.Way == nil || len(x.Way) != 0 {
		t.Errorf("%+v", x)
	}
	q.write(q.boss, "go on")
	q.holdsUp("a message there")
}

// Of a private thread comes out that it waits, and nothing else. What an outside thread asked or
// said when it was at home does not come out either.
func TestWhatIsHeldInAPrivateSession(t *testing.T) {
	n, pc := supervisorNet(t)
	outside, home := n.begin(pc, "/w", "c", "big", wire.Coordinator), n.begin(pc, "/w", "o", "qwen", wire.Coordinator)
	turn := func(id string, evs ...wire.Event) {
		t.Helper()
		for _, p := range n.srv.store.Pending(id) {
			n.happen(id, wire.Event{Kind: wire.Got, ID: store.CommandID(p), OK: true})
		}
		n.happen(id, evs...)
	}
	miss := func(id, name, text string) {
		t.Helper()
		ev := question(name, text)
		ev.Why = "It wants SECRET"
		turn(id, ev)
		if _, err := n.srv.store.Append(id, store.Nobody(name)); err != nil {
			t.Fatal(err)
		}
	}
	get := func(boss string) (string, []heldThread) {
		t.Helper()
		code, raw := n.text("phone", "GET", "/api/sessions/"+boss+"/waiting", nil)
		return strings.TrimSpace(raw), heldIn(t, code, raw)
	}
	hidden := n.thread(pc, outside, "", "o", "qwen")
	miss(hidden, "q", "open SECRET")
	only := `{"asks":[],"held":[{"session":"` + hidden + `","way":["` + hidden + `"],"private":true}],"replies":true}`
	if raw, _ := get(outside); raw != only {
		t.Errorf("at work: %s", raw)
	}
	turn(hidden, wire.Event{Kind: wire.Text, Text: "SECRET"}, wire.Event{Kind: wire.Done})
	if raw, _ := get(outside); raw != only {
		t.Errorf("at rest: %s", raw)
	}

	open := n.thread(pc, home, "", "o", "qwen")
	miss(open, "q", "open SECRET")
	turn(open, wire.Event{Kind: wire.Text, Text: "SECRET"}, wire.Event{Kind: wire.Done})
	if _, list := get(home); len(list) != 1 || list[0].Private || len(list[0].Missed) != 1 || list[0].Missed[0].Detail != "all of open SECRET" || list[0].Said != "SECRET" || !list[0].Locked {
		t.Errorf("for a coordinator at home: %+v", list)
	}

	// New work took it outside, and that is no word of a person.
	if _, err := n.srv.store.Append(hidden, wire.Event{Kind: wire.User, ID: "out", Text: "go on", From: outside, By: wire.Coordinator, Account: "c", Model: "big"}); err != nil {
		t.Fatal(err)
	}
	raw, list := get(outside)
	if lacks(t, "outside now", raw, "SECRET"); len(list) != 1 || list[0].Private || len(list[0].Missed) != 0 || list[0].More != 1 || list[0].Said != "" || list[0].Mark == "" {
		t.Errorf("%+v", list)
	}
	miss(hidden, "q2", "ls")
	turn(hidden, wire.Event{Kind: wire.Text, Text: "It is open"}, wire.Event{Kind: wire.Done})
	raw, list = get(outside)
	if lacks(t, "with a question from outside", strings.ReplaceAll(raw, "It wants SECRET", ""), "SECRET"); len(list) != 1 || len(list[0].Missed) != 1 || list[0].Missed[0].Text != "ls" || list[0].More != 1 || list[0].Said != "It is open" {
		t.Errorf("%+v", list)
	}
}

// ---- Go on and Ask again ----

// card is what the page has of one session.
func (q *quiet) card(id string) heldThread {
	q.t.Helper()
	list := q.held()
	i := slices.IndexFunc(list, func(x heldThread) bool { return x.Session == id })
	if i < 0 {
		q.t.Fatalf("%s is not there: %+v", q.name(id), list)
	}
	return list[i]
}

// goOn presses the button of a card.
func (q *quiet) goOn(peer, id, mark string) (int, string) {
	q.t.Helper()
	body := map[string]any{"goOn": mark, "shows": wire.ShowsAnswers}
	if id != q.boss {
		body["via"] = q.boss
	}
	return q.do(peer, "POST", "/api/sessions/"+id+"/messages", body)
}

func (q *quiet) pressed(id string) (list []wire.Event) {
	q.s.store.Walk(id, func(ev wire.Event) {
		if ev.Pressed != "" {
			list = append(list, ev)
		}
	})
	return list
}

// Ask again lets the thread ask once more, and does nothing else: no step runs, and the yes to the
// new question counts for that one alone.
func TestGoOnAfterWhatWasMissed(t *testing.T) {
	q := newQuiet(t)
	one := q.thread(q.boss, "", "one")
	q.takes(one)
	old, second := q.misses(one, "push"), q.misses(one, "mail\nit")
	q.speaks(one, "I left it out")
	answers(q.l)
	mark := q.card(one).Mark
	if code, why := q.goOn("phone", one, mark); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	got := q.pressed(one)
	if len(got) != 1 || got[0].Pressed != wire.PressedAsk || got[0].Via != q.boss || got[0].By != "phone" || got[0].From != "" || !got[0].Reply() || !got[0].Shows {
		t.Fatalf("%+v", got)
	}
	inOrder(t, "the message", got[0].Text, "from a button in Workmate that the user pressed; they wrote nothing with it", "nobody answered:\n- Bash: push\n- Bash: mail it\n", "That was no approval, and this is none either.", "ask for it again now", "Leave out what is not needed any more.")
	lacks(t, "the message", got[0].Text, "What could not reach you")

	// Nothing is approved, and the old questions stay as they ended.
	nothing := func(what string) {
		t.Helper()
		q.s.store.Walk(one, func(ev wire.Event) {
			if ev.Kind == wire.Answer && ev.OK {
				t.Errorf("%s: a yes: %+v", what, ev)
			}
		})
		if list := answers(q.l); len(list) > 0 {
			t.Errorf("%s: the app got %+v", what, list)
		}
		for _, ask := range []string{old, second} {
			if code := q.answer(one, ask, true); code != http.StatusConflict {
				t.Errorf("%s: a late yes gives %d", what, code)
			}
		}
	}
	nothing("after the press")
	q.holdsUp("after the press")
	if code, why := q.goOn("phone", one, mark); code != http.StatusConflict || !strings.Contains(why, "changed here meanwhile") || len(q.pressed(one)) != 1 {
		t.Errorf("a second press: %d %s", code, why)
	}

	// The same step is a question again, and open. One yes counts once.
	q.takes(one)
	ask := q.asks(one, "push")
	q.left("asked again", one, ask, false)
	nothing("asked again")
	if code, raw := q.do("phone", "GET", "/api/sessions/"+q.boss+"/waiting", nil); code != 200 || !strings.Contains(raw, `"id":"`+ask+`"`) {
		t.Errorf("it is not in the same list: %d %s", code, raw)
	}
	if code := q.answer(one, ask, true); code != http.StatusNoContent {
		t.Fatal(code)
	}
	if list := answers(q.l); len(list) != 1 || list[0].ID != ask || !list[0].OK || list[0].Keep != "" {
		t.Errorf("%+v", list)
	}
	if code := q.answer(one, ask, true); code != http.StatusConflict {
		t.Errorf("a second yes: %d", code)
	}
	ask = q.asks(one, "push")
	q.left("the next equal step", one, ask, false)
	q.later(tenMinutes)
	q.left("it is still led by its coordinator", one, ask, true)
	if x := q.session(one); x.Asker != q.boss || x.Wrote {
		t.Errorf("it went away from its coordinator: %+v", x)
	}
	q.speaks(one, "pushed")
	list := q.reports(q.boss, one)
	if len(list) != 2 {
		t.Fatalf("%d reports: %q", len(list), list)
	}
	inOrder(t, "the report", list[1], "The user pressed Ask again there, from this conversation. They wrote nothing with it, and it approved nothing.", "pushed")
	lacks(t, "the report", list[1], "ask for it again now", wroteThere)
}

// A press counts for what the person saw. If that changed, nothing is sent.
func TestGoOnAfterSomethingChanged(t *testing.T) {
	for what, change := range map[string]func(q *quiet, id string){
		"a person replied":      func(q *quiet, id string) { q.replies(q.boss, id, "leave it") },
		"a person wrote there":  func(q *quiet, id string) { q.write(id, "leave it") },
		"another one is missed": func(q *quiet, id string) { q.work(id); q.misses(id, "mail") },
		"it asks again":         func(q *quiet, id string) { q.work(id); q.asks(id, "push") },
		"it was answered": func(q *quiet, id string) {
			q.work(id)
			q.answer(id, q.asks(id, "push"), false)
		},
	} {
		q := newQuiet(t)
		one := q.thread(q.boss, "", "one")
		q.takes(one)
		q.misses(one, "push")
		q.speaks(one, "x")
		mark := q.card(one).Mark
		change(q, one)
		last := q.session(one).Last
		if code, why := q.goOn("phone", one, mark); code != http.StatusConflict || why != "Something changed here meanwhile, so nothing was sent." || q.session(one).Last != last {
			t.Errorf("%s: %d %s", what, code, why)
		}
	}

	// What does not change the question changes nothing for the press: new work, its end, a new start.
	q := newQuiet(t)
	one := q.thread(q.boss, "", "one")
	q.takes(one)
	q.misses(one, "push")
	mark := q.card(one).Mark
	q.speaks(one, "x")
	q.work(one)
	q.again()
	if code, why := q.goOn("phone", one, mark); code != http.StatusNoContent {
		t.Errorf("at work: %d %s", code, why)
	}

	// The same press that comes twice is one message.
	q.ends(one)
	q.work(one)
	q.misses(one, "push")
	body := map[string]any{"id": "press1press1", "goOn": q.card(one).Mark, "via": q.boss}
	for range 2 {
		q.must("phone", "POST", "/api/sessions/"+one+"/messages", body)
	}
	if n := len(q.pressed(one)); n != 2 {
		t.Errorf("%d messages", n)
	}
	// At work it waits for the end of the turn, also with an app that lets a message of a person join.
	q.l.hello.Joins = true
	for _, ev := range q.s.store.Pending(one) {
		if ev.Pressed != "" && store.MayJoin(ev) {
			t.Error("it joins the turn that goes on")
		}
	}
}

// A press that no agent got did nothing, so the card is there again with the same button. Sent again it
// says what waits at that moment, and not what waited when it was pressed first.
func TestAPressThatNoAgentGot(t *testing.T) {
	for _, how := range []string{"taken back", "stopped"} {
		q := newQuiet(t)
		q.lets(true)
		one := q.thread(q.boss, "", "one")
		q.takes(one)
		q.misses(one, "push")
		q.misses(one, "mail")
		was := q.card(one)
		if code, why := q.goOn("phone", one, was.Mark); code != http.StatusNoContent {
			t.Fatal(how, code, why)
		}
		q.holdsUp(how + ": it waits for the end of the turn")
		waits := q.pressed(one)[0]
		q.happen(one, wire.Event{Kind: wire.Got, ID: "has:" + store.CommandID(waits), OK: true})
		if how == "stopped" {
			q.must("phone", "POST", "/api/sessions/"+one+"/stop", nil)
			q.happen(one, wire.Event{Kind: wire.TakeBack, ID: store.CommandID(waits)}, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, wire.Event{Kind: wire.Done})
		} else {
			if code, why := q.do("phone", "POST", "/api/sessions/"+one+"/back", map[string]any{"ids": []string{waits.ID}}); code != http.StatusAccepted {
				t.Fatal(code, why)
			}
			orders := q.s.store.Orders(one)
			if len(orders) != 1 {
				t.Fatalf("%+v", orders)
			}
			q.happen(one, wire.Event{Kind: wire.Got, ID: wire.TakeBack + ":" + orders[0].ID, OK: true})
			q.speaks(one, "x")
		}
		if now := q.card(one); now.Mark != was.Mark || len(now.Missed) != 2 {
			t.Errorf("%s: %+v, and before that %+v", how, now, was)
		}
		if how != "stopped" {
			if code, why := q.goOn("phone", one, was.Mark); code != http.StatusNoContent || len(q.pressed(one)) != 1 { // the first one is no message any more
				t.Errorf("pressed again: %d %s", code, why)
			}
			continue
		}
		again := func() (int, string) {
			return q.do("phone", "POST", "/api/sessions/"+one+"/messages", map[string]any{"again": waits.Seq, "via": q.boss, "shows": wire.ShowsAnswers})
		}
		// The coordinator gives new work meanwhile, and there one of the two is answered.
		q.work(one)
		q.answer(one, q.asks(one, "push"), false)
		q.speaks(one, "not pushed")
		if code, why := again(); code != http.StatusNoContent {
			t.Fatal(code, why)
		}
		list := q.pressed(one)
		if len(list) != 2 || list[1].Pressed != wire.PressedAsk || !strings.Contains(list[1].Text, "- Bash: mail\n") || strings.Contains(list[1].Text, "push") {
			t.Errorf("%+v", list)
		}
	}
	// If all of it was answered, there is nothing to send.
	q := newQuiet(t)
	q.lets(true)
	one := q.thread(q.boss, "", "one")
	q.takes(one)
	q.misses(one, "push")
	q.goOn("phone", one, q.card(one).Mark)
	waits := q.pressed(one)[0]
	q.happen(one, wire.Event{Kind: wire.Got, ID: "has:" + store.CommandID(waits), OK: true})
	q.must("phone", "POST", "/api/sessions/"+one+"/stop", nil)
	q.happen(one, wire.Event{Kind: wire.TakeBack, ID: store.CommandID(waits)}, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, wire.Event{Kind: wire.Done})
	q.work(one)
	q.answer(one, q.asks(one, "push"), false)
	q.speaks(one, "not pushed")
	if code, why := q.do("phone", "POST", "/api/sessions/"+one+"/messages", map[string]any{"again": waits.Seq, "via": q.boss}); code != http.StatusConflict || why != "Something changed here meanwhile, so nothing was sent." || len(q.pressed(one)) != 1 {
		t.Errorf("it was answered: %d %s", code, why)
	}
}

func TestWhatGoesWithGoOn(t *testing.T) {
	q := newQuiet(t)
	lead := q.thread(q.boss, wire.Lead, "lead")
	one := q.thread(lead, "", "one")
	other := q.begin("", wire.Coordinator, "/w", "c")
	q.takes(one)
	q.misses(one, "push")
	q.speaks(one, "x")
	mark := q.card(one).Mark
	for what, x := range map[string]struct {
		to   string
		body map[string]any
		want int
	}{
		"words":                   {one, map[string]any{"via": q.boss, "text": "yes, push"}, 400},
		"files":                   {one, map[string]any{"via": q.boss, "files": []string{"a"}}, 400},
		"again":                   {one, map[string]any{"via": q.boss, "again": 2}, 400},
		"an answer":               {one, map[string]any{"via": q.boss, "answers": "c1"}, 400},
		"not from a coordinator":  {one, map[string]any{}, 400},
		"a lead by itself":        {lead, map[string]any{}, 400},
		"from its lead":           {one, map[string]any{"via": lead}, 409},
		"from another one":        {one, map[string]any{"via": other}, 409},
		"nothing waits there":     {lead, map[string]any{"via": q.boss}, 409},
		"the coordinator as well": {q.boss, map[string]any{}, 409},
	} {
		x.body["goOn"] = mark
		last := q.session(x.to).Last
		if code, why := q.do("phone", "POST", "/api/sessions/"+x.to+"/messages", x.body); code != x.want || q.session(x.to).Last != last {
			t.Errorf("%s: %d %s", what, code, why)
		}
	}
	q.off()
	if code, why := q.goOn("phone", one, mark); code != http.StatusConflict || !strings.Contains(why, "not reachable") {
		t.Errorf("its computer is off: %d %s", code, why)
	}
	q.on()
	if code, why := q.goOn("phone", one, mark); code != http.StatusNoContent {
		t.Errorf("two levels down: %d %s", code, why)
	}
}

// Only a press of a person counts: on a linked device that may approve, and in the window of a
// computer that runs agents, unless a session has the desktop there.
func TestWhoMayPressGoOn(t *testing.T) {
	q := newQuiet(t)
	one := q.thread(q.boss, "", "one")
	press := func(what, peer string, want int, says string) {
		t.Helper()
		q.ends(one)
		q.work(one)
		q.misses(one, "push")
		q.speaks(one, "x")
		mark, n := q.card(one).Mark, len(q.pressed(one))
		code, why := q.goOn(peer, one, mark)
		if code != want || !strings.Contains(why, says) {
			t.Errorf("%s: %d %s", what, code, why)
		}
		if got := len(q.pressed(one)) - n; got != 1 && want == http.StatusNoContent || got != 0 && want != http.StatusNoContent {
			t.Errorf("%s: %d messages", what, got)
		}
	}
	press("a phone", "phone", http.StatusNoContent, "")
	press("the window", "pc", http.StatusNoContent, "")
	q.s.setDesk(q.pc, one, wire.Desktop{Program: "x", State: wire.DeskLive})
	if !q.s.desks.usedOn(q.pc) {
		t.Fatal("the test does not use the desktop")
	}
	press("the window while a session uses the desktop", "pc", http.StatusForbidden, "could press this itself")
	press("a phone meanwhile", "phone", http.StatusNoContent, "")
	q.s.setDesk(q.pc, one, wire.Desktop{})
	press("the window after that", "pc", http.StatusNoContent, "")
	press("a device that is not linked", "stranger", http.StatusForbidden, "")

	// A press that no agent got can be sent again, from the same places.
	q.ends(one)
	q.work(one)
	q.misses(one, "push")
	q.speaks(one, "x")
	if code, why := q.goOn("phone", one, q.card(one).Mark); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	list := q.pressed(one)
	last := list[len(list)-1]
	q.happen(one, wire.Event{Kind: wire.Got, ID: wire.Has + store.CommandID(last), OK: true}, wire.Event{Kind: wire.Got, ID: store.CommandID(last)}, wire.Event{Kind: wire.Done})
	again := map[string]any{"again": last.Seq, "via": q.boss}
	q.s.setDesk(q.pc, one, wire.Desktop{Program: "x", State: wire.DeskLive})
	for peer, want := range map[string]int{"pc": http.StatusForbidden, "stranger": http.StatusForbidden} {
		if code, why := q.do(peer, "POST", "/api/sessions/"+one+"/messages", again); code != want || len(q.pressed(one)) != len(list) {
			t.Errorf("sent again by %s: %d %s", peer, code, why)
		}
	}
	q.must("phone", "POST", "/api/sessions/"+one+"/messages", again)
	if got := q.pressed(one); len(got) != len(list)+1 || got[len(list)].Again != last.Seq {
		t.Errorf("sent again: %+v", got)
	}

	// A browser beside agents: it has the address of the computer, and no key.
	n, pc := supervisorNet(t)
	n.join("browser", "")
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	kid := n.thread(pc, boss, "", "c", "big")
	n.happen(kid, question("q", "push"))
	n.srv.store.Append(kid, store.Nobody("q"))
	code, raw := n.text("browser", "GET", "/api/sessions/"+boss+"/waiting", nil)
	mark := heldIn(t, code, raw)[0].Mark
	at := n.session(kid).Last
	for _, id := range []string{"", "press1press1"} {
		if code, why := n.text("browser", "POST", "/api/sessions/"+kid+"/messages", map[string]any{"id": id, "goOn": mark, "via": boss}); code != http.StatusForbidden || !strings.Contains(why, "Workmate window") || n.session(kid).Last != at {
			t.Errorf("a browser there: %d %s", code, why)
		}
	}
	if code, why := n.text("browser", "POST", "/api/sessions/"+kid+"/messages", map[string]any{"text": "x", "via": boss}); code != http.StatusNoContent {
		t.Errorf("a reply from there stays as it was: %d %s", code, why)
	}
}

func TestNoAgentLetsAnotherGoOn(t *testing.T) {
	q := newQuiet(t)
	one := q.thread(q.boss, "", "one")
	q.takes(one)
	q.misses(one, "push")
	q.speaks(one, "x")
	mark, was := q.card(one).Mark, q.session(one)
	for _, do := range []string{"", "message", "goOn", "waiting", "look", "read", "reply"} {
		q.do("pc", "POST", "/api/app/lead", map[string]any{"session": q.boss, "do": do, "to": one, "goOn": mark, "via": q.boss, "pressed": wire.PressedAsk})
		q.do("pc", "POST", "/api/app/lead", map[string]any{"session": one, "do": do, "to": q.boss, "goOn": mark, "via": q.boss})
	}
	q.happen(one, wire.Event{Kind: wire.User, ID: "m", Text: "go on", By: "phone", Via: q.boss, Pressed: wire.PressedAsk})
	q.happen(q.boss, wire.Event{Kind: wire.Told, Told: &wire.ReplyMark{Session: one, Seq: 2, Pressed: wire.PressedAsk}})
	if now := q.session(one); now.Last != was.Last || len(q.pressed(one)) != 0 || len(q.toldOf(q.boss)) != 0 {
		t.Errorf("%+v", now)
	}
	q.holdsUp("it waits on", "one locked|push")

	// With work it is a message of the coordinator like any other, and the lock on what was missed stays.
	if code, why := q.do("pc", "POST", "/api/app/lead", map[string]any{"session": q.boss, "do": "send", "to": one, "text": "try it", "goOn": mark, "via": q.boss, "pressed": wire.PressedAsk}); code != http.StatusOK {
		t.Fatal(code, why)
	}
	if len(q.pressed(one)) != 0 {
		t.Error("a model pressed it")
	}
	q.holdsUp("after work", "one busy|push")
}

// The conversation of the coordinator says that it was a press, with none of the words of Workmate.
// What a model finds there of the coordinator itself is no word of the user.
func TestTheMarkOfAPress(t *testing.T) {
	q := newQuiet(t)
	lead := q.thread(q.boss, wire.Lead, "lead")
	marks := func() (out []string) {
		_, raw := q.do("phone", "GET", "/api/sessions/"+q.boss+"/events?own=1", nil)
		var got struct{ Events []wire.Event }
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		for _, ev := range got.Events {
			if m := ev.Told; m != nil {
				out = append(out, strings.Join([]string{m.Pressed, m.How, ev.Text}, "|"))
			}
		}
		return out
	}
	q.talks(lead, q.boss)
	q.goOn("phone", lead, q.card(lead).Mark)
	q.takes(lead)
	q.speaks(lead, "I go on")
	q.work(lead)
	q.misses(lead, "push")
	q.goOn("phone", lead, q.card(lead).Mark)
	want := []string{"on||", "on|done|I go on", "ask||"}
	if got := marks(); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	q.again()
	if got := marks(); !slices.Equal(got, want) {
		t.Errorf("after a new start: %q", got)
	}

	q.talks(q.boss, lead)
	if code, why := q.goOn("phone", q.boss, q.card(q.boss).Mark); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	q.takes(q.boss)
	got := q.pressed(q.boss)
	if len(got) != 1 || got[0].Pressed != wire.PressedOn || got[0].Via != "" || got[0].Text != "The user lets you go on. What could not reach you comes after this message." {
		t.Fatalf("%+v", got)
	}
	if _, err := q.s.saidBy(q.session(q.boss), "The user lets you go on."); err == nil {
		t.Error("a press counts as words of the user")
	}
}

// A question from a local model is in no text for an outside one, and a private thread is not
// pressed from the conversation of an outside coordinator.
func TestGoOnStaysPrivate(t *testing.T) {
	n, pc := supervisorNet(t)
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	kid := n.thread(pc, boss, "", "o", "qwen")
	miss := func(name, text string) {
		t.Helper()
		n.happen(kid, question(name, text))
		if _, err := n.srv.store.Append(kid, store.Nobody(name)); err != nil {
			t.Fatal(err)
		}
	}
	press := func(mark string) (int, string) {
		return n.text("phone", "POST", "/api/sessions/"+kid+"/messages", map[string]any{"goOn": mark, "via": boss})
	}
	n.takes(kid)
	miss("q", "open SECRET")
	m, err := n.srv.store.Missed(kid)
	if err != nil {
		t.Fatal(err)
	}
	last := n.session(kid).Last
	for _, mark := range []string{holdsOf(m).mark, "x"} { // the first is what the page never got
		if code, why := press(mark); code != http.StatusConflict || !strings.Contains(why, "local model") || strings.Contains(why, "SECRET") || n.session(kid).Last != last {
			t.Errorf("a private thread: %d %s", code, why)
		}
	}

	// New work takes it outside.
	n.happen(kid, wire.Event{Kind: wire.Done})
	if _, err := n.srv.store.Append(kid, wire.Event{Kind: wire.User, ID: "out", Text: "go on", From: boss, By: wire.Coordinator, Account: "c", Model: "big"}); err != nil {
		t.Fatal(err)
	}
	n.takes(kid)
	miss("q2", "ls")
	card := func() string {
		code, raw := n.text("phone", "GET", "/api/sessions/"+boss+"/waiting", nil)
		return heldIn(t, code, raw)[0].Mark
	}
	if code, why := press(card()); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	text := ""
	n.srv.store.Walk(kid, func(ev wire.Event) {
		if ev.Pressed != "" {
			text = ev.Text
		}
	})
	inOrder(t, "the message", text, "- Bash: ls\n", "- 1 more, from when this session was on a local model")
	lacks(t, "the message", text, "SECRET")

	// One that a local model did not get does not go to an outside one by Send again.
	kid = n.thread(pc, boss, "", "o", "qwen")
	n.takes(kid)
	miss("q3", "open SECRET")
	m, _ = n.srv.store.Missed(kid)
	own := wire.Event{Kind: wire.User, ID: "pressed", By: "phone", Pressed: wire.PressedAsk, Account: "o", Model: "qwen", Own: true, Text: goOnText(m, true)}
	if !strings.Contains(own.Text, "open SECRET") {
		t.Fatalf("a local model does not hear what it asked: %s", own.Text)
	}
	n.happen(kid, wire.Event{Kind: wire.Done})
	evs, err := n.srv.store.Append(kid, own)
	if err != nil {
		t.Fatal(err)
	}
	n.happen(kid, wire.Event{Kind: wire.Got, ID: "has:user:pressed", OK: true}, wire.Event{Kind: wire.Got, ID: "user:pressed"}, wire.Event{Kind: wire.Done})
	body := map[string]any{"again": evs[0].Seq, "account": "c", "model": "big", "share": true}
	if code, why := n.text("phone", "POST", "/api/sessions/"+kid+"/messages", body); code != http.StatusConflict || !strings.Contains(why, "local model") {
		t.Errorf("sent again to an outside model: %d %s", code, why)
	}
	if code, why := n.text("phone", "POST", "/api/sessions/"+kid+"/messages", map[string]any{"again": evs[0].Seq}); code != http.StatusNoContent {
		t.Errorf("sent again where it was: %d %s", code, why)
	}
	if ev := n.last(kid); ev.Pressed != wire.PressedAsk || ev.Again != evs[0].Seq {
		t.Errorf("%+v", ev)
	}
}

// A yes or a no of a person counts as a message of theirs for the lock of too many messages in a row:
// what could not reach that session comes, each once, and nothing comes elsewhere.
func TestAnAnswerEndsTheLockOfALead(t *testing.T) {
	phone := func(ok bool) func(*quiet, string, string) {
		return func(q *quiet, id, ask string) {
			if code := q.answer(id, ask, ok); code != http.StatusNoContent {
				q.t.Fatal(code)
			}
		}
	}
	window := func(ok bool) func(*quiet, string, string) {
		return func(q *quiet, id, ask string) {
			q.happen(id, wire.Event{Kind: wire.Answer, ID: ask, OK: ok, By: "pc"})
		}
	}
	for what, x := range map[string]struct {
		does  func(q *quiet, id, ask string)
		lifts bool
	}{
		"a yes":               {phone(true), true},
		"a no":                {phone(false), true},
		"a yes in the window": {window(true), true},
		"a no in the window":  {window(false), true},
		"a yes in the window of another computer": {func(q *quiet, id, _ string) {
			q.s.fars.mu.Lock()
			q.s.fars.all = map[string]*far{"one": {Far: wire.Far{ID: "one", Session: id}, from: q.pc, to: q.pc, began: time.Now(), done: make(chan struct{})}}
			q.s.fars.mu.Unlock()
			for _, x := range []wire.FarStep{{Do: "ask", ID: "1", Tool: "Run", Text: "ls"}, {Do: "answer", ID: "1", OK: true}} {
				q.must("pc", "POST", "/api/app/far/one/step", x)
			}
		}, true},
		"nobody": {func(q *quiet, _, _ string) { q.later(tenMinutes) }, false},
		"taken back": {func(q *quiet, id, ask string) {
			q.happen(id, wire.Event{Kind: wire.Answer, ID: ask, By: "cancelled"})
		}, false},
	} {
		t.Run(what, func(t *testing.T) {
			q := newQuiet(t)
			lead, other := q.thread(q.boss, wire.Lead, "lead"), q.thread(q.boss, wire.Lead, "other")
			kid := q.thread(lead, "", "kid")
			q.takes(kid)
			q.talks(lead, q.boss)
			q.talks(other, q.boss)
			q.talks(q.boss, lead)
			q.speaks(kid, "the page is ready")
			if len(q.reports(lead, kid)) != 0 {
				t.Fatal("the lead hears it while it is locked")
			}
			q.holdsUp("before", "lead locked alone", "other locked alone", "coordinator in /w locked alone")
			q.work(lead)
			ask := q.asks(lead, "push")
			x.does(q, lead, ask)

			want := []string{"coordinator in /w locked alone", "other locked alone", "lead locked alone"}
			reports := 0
			if x.lifts {
				want, reports = want[:2], 1
			}
			if n := len(q.reports(lead, kid)); n != reports {
				t.Errorf("%d reports, not %d", n, reports)
			}
			if now := q.session(lead); (now.Alone == reports) != x.lifts || now.Asker != q.boss || now.Wrote || now.Aside {
				t.Errorf("%+v", now)
			}
			for _, id := range []string{q.boss, other} {
				if now := q.session(id); now.Alone != maxAlone || busy(now) {
					t.Errorf("%s is no longer as it was: %d in a row, at work %v", now.Title, now.Alone, busy(now))
				}
			}
			q.ends(lead)
			names := []string{}
			for _, x := range q.held() {
				if x.Alone {
					names = append(names, q.name(x.Session)+" locked alone")
				}
			}
			slices.Sort(names)
			slices.Sort(want)
			if !slices.Equal(names, want) {
				t.Errorf("%q waits, not %q", names, want)
			}
			q.again()
			if n := len(q.reports(lead, kid)); n != reports {
				t.Errorf("after a new start %d reports, not %d", n, reports)
			}
			if now := q.session(lead).Alone; now >= maxAlone == x.lifts {
				t.Errorf("after a new start %d in a row", now)
			}
		})
	}
}

// lead gives a lead at rest with so many messages in a row that none came from a person.
func (q *quiet) lead(boss, title string, inARow int) string {
	q.t.Helper()
	id := q.thread(boss, wire.Lead, title)
	q.inARow(id, inARow)
	return id
}

func (q *quiet) inARow(id string, n int) {
	q.t.Helper()
	x := q.session(id)
	var evs []wire.Event
	for range n - x.Alone {
		evs = append(evs, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "more", From: x.Parent, By: "Workmate", Account: x.Account, Model: x.Model, Own: x.Own})
	}
	if _, err := q.s.store.Append(id, evs...); err != nil {
		q.t.Fatal(err)
	}
	evs = nil
	for _, ev := range q.s.store.Pending(id) {
		evs = append(evs, wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true})
	}
	for range evs {
		evs = append(evs, wire.Event{Kind: wire.Text, Text: "it is so"}, wire.Event{Kind: wire.Done})
	}
	if len(evs) > 0 {
		q.happen(id, evs...)
	}
	q.ends(id)
	q.alone("before", id, n)
}

func (q *quiet) alone(what, id string, want int) {
	q.t.Helper()
	if x := q.session(id); x.Alone != want {
		q.t.Errorf("%s: %d in a row in %s, not %d", what, x.Alone, x.Title, want)
	}
}

// says sends a message to a session from a device, with more in the body.
func (q *quiet) says(peer, id string, more ...any) int {
	q.t.Helper()
	body := map[string]any{"text": "go on with it"}
	for i := 0; i < len(more); i += 2 {
		body[more[i].(string)] = more[i+1]
	}
	code, _ := q.do(peer, "POST", "/api/sessions/"+id+"/messages", body)
	return code
}

// counts gives what the steps of a lead say of it: the message, and whether it counts.
func (q *quiet) counts(id string) (list []string) {
	q.s.store.Walk(id, func(ev wire.Event) {
		if ev.Kind == wire.Counted {
			list = append(list, fmt.Sprint(ev.ID, " ", ev.OK))
		}
	})
	return list
}

// What a person writes to a coordinator or answers on a card counts for each lead right under it that is
// not locked. It does nothing else there, and shows nowhere.
func TestCountedForTheLeads(t *testing.T) {
	for what, says := range map[string]func(chooser, string) int{
		"a message":               func(c chooser, name string) int { return c.says("phone", c.boss, "id", name) },
		"a message in the window": func(c chooser, name string) int { return c.says("pc", c.boss, "id", name) },
		"an answer": func(c chooser, name string) int {
			code, _ := c.answers("c1", "No", "id", name)
			return code
		},
		"an answer in their own words": func(c chooser, name string) int {
			code, _ := c.answers("c1", "neither of them", "id", name)
			return code
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			c := newChooser(t)
			one, most, locked := c.lead(c.boss, "one", 1), c.lead(c.boss, "most", maxAlone-1), c.lead(c.boss, "locked", maxAlone)
			fresh, thread := c.lead(c.boss, "fresh", 1), c.thread(c.boss, "", "thread")
			c.write(fresh, "I am here")
			c.ends(fresh)
			deep := c.thread(one, "", "deep")
			c.ends(thread)
			c.ends(deep)
			c.ends(one) // it heard of that one
			had := c.session(one).Alone
			c.leaves(two("Which?"))
			c.ends(c.boss)
			all := []string{one, most, locked, fresh, thread, deep}
			type is struct {
				row     wire.Session
				pending int
				texts   int
			}
			look := func() (list []is) {
				for _, id := range all {
					x := is{c.session(id), len(c.s.store.Pending(id)), len(c.messages(id))}
					x.row.Last, x.row.Alone, x.row.Keeps = 0, 0, nil
					list = append(list, x)
				}
				return list
			}
			was := look()
			for len(c.l.out) > 0 {
				<-c.l.out
			}
			time.Sleep(3 * time.Millisecond) // else Updated could not differ
			if code := says(c, "themessagethatcounts"); code != http.StatusNoContent {
				t.Fatal(code)
			}
			for id, want := range map[string]int{one: 0, most: 0, locked: maxAlone, fresh: 0, thread: 1, deep: 1} {
				c.alone("after it", id, want)
			}
			if had == 0 || c.session(c.boss).Alone != 0 {
				t.Errorf("%d in a row in one before it", had)
			}
			if now := look(); !reflect.DeepEqual(now, was) {
				t.Errorf("more changed:\n%+v\nnot\n%+v", now, was)
			}
			for len(c.l.out) > 0 {
				if x := <-c.l.out; x.Session != c.boss {
					t.Errorf("the app hears of it: %+v", x)
				}
			}
			for id, want := range map[string][]string{one: {"themessagethatcounts true"}, most: {"themessagethatcounts true"}, locked: nil, fresh: nil, thread: nil, deep: nil} {
				if got := c.counts(id); !slices.Equal(got, want) {
					t.Errorf("%s has the steps %q, not %q", c.name(id), got, want)
				}
				if _, raw := c.do("phone", "GET", "/api/sessions/"+id+"/events", nil); strings.Contains(raw, wire.Counted) || strings.Contains(raw, "themessagethatcounts") {
					t.Errorf("the page of %s has it: %s", c.name(id), raw)
				}
			}
			if _, raw := c.page(); strings.Contains(raw, `"counts"`) || !strings.Contains(raw, "themessagethatcounts") {
				t.Errorf("the page says that it counts: %s", raw)
			}

			// The same message once more counts for nothing.
			c.inARow(one, 2)
			if code := says(c, "themessagethatcounts"); code != http.StatusNoContent {
				t.Fatal(code)
			}
			c.alone("the same message twice", one, 2)
			c.again()
			c.alone("after a new start", one, 2)
			c.alone("after a new start", most, 0)
			c.alone("after a new start", locked, maxAlone)

			c.inARow(most, maxAlone-1)
			c.holdsUp("one less than 40 more", "locked locked alone")
			c.inARow(most, maxAlone)
			c.holdsUp("40 more", "locked locked alone", "most locked alone")
		})
	}
}

// A lead that locks between typing and sending stays locked.
func TestCountedAfterItLocked(t *testing.T) {
	q := newQuiet(t)
	lead := q.lead(q.boss, "lead", maxAlone-1)
	q.s.choosing.Lock()
	code := make(chan int)
	go func() { code <- q.says("phone", q.boss) }()
	time.Sleep(50 * time.Millisecond)
	_, err := q.s.store.Append(lead, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "more", From: q.boss, By: "Workmate", Account: "c", Model: "m"})
	q.s.choosing.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := <-code; got != http.StatusNoContent {
		t.Fatal(got)
	}
	q.alone("it locked just before", lead, maxAlone)
	if got := q.counts(lead); len(got) > 0 {
		t.Errorf("%q", got)
	}
}

// What a person took back before the coordinator read it counts no more, also if the server stopped
// halfway. What a person wrote besides that still counts.
func TestCountedUntilItIsTakenBack(t *testing.T) {
	c := newChooser(t)
	c.lets(true)
	lead, other := c.lead(c.boss, "lead", 7), c.lead(c.boss, "other", maxAlone-2)
	c.leaves(two("Which?"))
	back := func(name string) {
		t.Helper()
		c.happen(c.boss, wire.Event{Kind: wire.Got, ID: wire.Has + wire.User + ":" + name, Cuts: true})
		drain(c.l)
		if code, why := c.press("phone", c.boss, "back", name); code != http.StatusAccepted {
			t.Fatal(code, why)
		}
		c.alone("only asked", lead, 0)
		orders, _ := c.orders()
		c.happen(c.boss, wire.Event{Kind: wire.Got, ID: "back:" + orders[0].ID, OK: true})
	}
	c.says("phone", c.boss, "id", "typedmessagetwenty")
	c.alone("a message", lead, 0)
	back("typedmessagetwenty")
	c.alone("the message is taken back", lead, 7)
	c.alone("the message is taken back", other, maxAlone-2)

	if code, why := c.answers("c1", "No", "id", "answeredmessagetwenty"); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	c.alone("an answer", lead, 0)
	c.inARow(other, 3)
	back("answeredmessagetwenty")
	c.alone("the answer is taken back", lead, 7)
	c.alone("and what came since counts too", other, maxAlone+1)
	if x := c.s.store.Choice(c.boss, "c1"); x.How != "" {
		t.Errorf("the card does not wait again: %+v", x)
	}
	if got, want := c.counts(lead), []string{"typedmessagetwenty true", "typedmessagetwenty false", "answeredmessagetwenty true", "answeredmessagetwenty false"}; !slices.Equal(got, want) {
		t.Errorf("%q, not %q", got, want)
	}

	lead = c.lead(c.boss, "lead two", 7)
	c.says("phone", c.boss, "id", "firstmessagetwenty")
	c.inARow(lead, 2)
	c.says("phone", c.boss, "id", "secondmessagetwenty")
	back("secondmessagetwenty")
	c.alone("the one before it still counts", lead, 2)
	c.again()
	c.alone("after a new start", lead, 2)
}

func TestCountedAfterAStopHalfway(t *testing.T) {
	p := newPast(t, false)
	lead := p.session(wire.Session{Title: "lead", Role: wire.Lead, Parent: p.id, Account: "c", Model: "big"}, "do it")
	alone := func(what string, want int) {
		t.Helper()
		if x, err := p.srv.store.Session(lead); err != nil || x.Alone != want {
			t.Errorf("%s: %d in a row, not %d (%v)", what, x.Alone, want, err)
		}
	}
	p.add(wire.Event{Kind: wire.User, ID: "typed", Text: "go", By: "phone", Counts: true})
	p.srv.countUnder(p.id, "typed")
	alone("it counts", 0)
	p.open()
	alone("after a new start", 0)
	p.add(wire.Event{Kind: wire.TakeBack, ID: "user:typed", OK: true, By: "phone"})
	p.open()
	alone("the server stopped before the lead had that", 1)
	p.srv.countUnder(p.id, "typed") // it was taken back before the leads had it
	alone("and the other way around", 1)
}

// Only what a person wrote or answered counts, and only from where they may also let a session go on.
func TestCountedForNothingElse(t *testing.T) {
	// browser is one on a computer that runs agents.
	browser := func(c chooser, body string) int {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.SetPathValue("id", c.boss)
		w := httptest.NewRecorder()
		c.s.message(w, r, caller{id: "x", name: "browser"})
		return w.Code
	}
	for what, does := range map[string]func(c chooser, other, locked string) (code, want int){
		"a report": func(c chooser, _, _ string) (int, int) {
			kid := c.thread(c.boss, "", "kid")
			c.takes(kid)
			c.speaks(kid, "the page is ready")
			return len(c.reports(c.boss, kid)), 1
		},
		"a send of the coordinator": func(c chooser, other, _ string) (int, int) {
			c.write(other, "I am here")
			c.ends(other)
			if text, ok := c.ask(wire.SupervisorAsk{Do: "send", To: other, Text: "go on"}); !ok {
				c.t.Fatal(text)
			}
			return c.session(other).Alone, 1
		},
		"a turn that goes on": func(c chooser, _, _ string) (int, int) {
			if _, err := c.s.store.Append(c.boss, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "more", From: c.byTitle("lead"), By: "Workmate", Account: "c", Model: "m"}); err != nil {
				c.t.Fatal(err)
			}
			c.takes(c.boss)
			c.happen(c.boss, wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash", Text: "ls"}, wire.Event{Kind: wire.Stopped, Text: "gone", Cut: wire.CutOpen})
			code, _ := c.do("phone", "POST", "/api/sessions/"+c.boss+"/go-on", nil)
			if list := c.messages(c.boss); list[len(list)-1].Cut == "" {
				c.t.Fatal("it does not go on")
			}
			return code, http.StatusNoContent
		},
		"a reply to another lead": func(c chooser, other, _ string) (int, int) {
			code, _ := c.reply(c.boss, other, "go on")
			c.alone("the one with the reply", other, 0)
			return code, http.StatusNoContent
		},
		"a message in another lead": func(c chooser, other, _ string) (int, int) {
			return c.says("phone", other), http.StatusNoContent
		},
		"Go on for another lead": func(c chooser, _, locked string) (int, int) {
			code, _ := c.goOn("phone", locked, c.card(locked).Mark)
			c.alone("the one that goes on", locked, 0)
			return code, http.StatusNoContent
		},
		"Go on for the coordinator": func(c chooser, _, _ string) (int, int) {
			c.talks(c.boss, c.byTitle("lead"))
			code, _ := c.goOn("phone", c.boss, c.card(c.boss).Mark)
			c.alone("the coordinator", c.boss, 0)
			return code, http.StatusNoContent
		},
		"the line of the app": func(c chooser, _, locked string) (int, int) {
			lead := c.byTitle("lead")
			for _, from := range []string{c.boss, lead, locked} {
				for _, do := range []string{"message", "answer", "counted", "count", "choice", "decide", "go-on"} {
					c.do("pc", "POST", "/api/app/lead", map[string]any{"session": from, "do": do, "to": c.boss, "text": "go", "id": "x", "answers": "c1", "counts": true, "goOn": "x", "via": c.boss})
				}
			}
			return 0, 0
		},
		"a step of an app": func(c chooser, _, locked string) (int, int) {
			lead := c.byTitle("lead")
			for _, id := range []string{lead, locked} {
				c.happen(id, wire.Event{Kind: wire.Counted, ID: "x", OK: true}, wire.Event{Kind: wire.User, ID: "y", Text: "go", By: "phone", Counts: true})
			}
			c.takes(c.boss)
			c.happen(c.boss, wire.Event{Kind: wire.User, ID: "z", Text: "go", By: "phone", Counts: true}, wire.Event{Kind: wire.Counted, ID: "x", OK: true}, wire.Event{Kind: wire.Text, ID: "w", Text: "go", Counts: true})
			n := 0
			for _, id := range []string{lead, locked, c.boss} {
				c.s.store.Walk(id, func(ev wire.Event) {
					if ev.Counts || ev.Kind == wire.Counted {
						n++
					}
				})
			}
			return n, 0
		},
		"a browser beside agents": func(c chooser, _, _ string) (int, int) {
			return browser(c, `{"text":"go","counts":true}`), http.StatusNoContent
		},
		"an answer in such a browser": func(c chooser, _, _ string) (int, int) {
			return browser(c, `{"text":"No","answers":"c1"}`), http.StatusForbidden
		},
		"a device that is not linked": func(c chooser, _, _ string) (int, int) {
			return c.says("stranger", c.boss), http.StatusForbidden
		},
		"the window while a session uses the desktop": func(c chooser, other, _ string) (int, int) {
			c.s.setDesk(c.pc, other, wire.Desktop{Program: "x", State: wire.DeskLive})
			if !c.s.desks.usedOn(c.pc) {
				c.t.Fatal("the test does not use the desktop")
			}
			if code := c.says("pc", c.boss, "answers", "c1", "text", "No"); code != http.StatusForbidden {
				c.t.Errorf("an answer there: %d", code)
			}
			return c.says("pc", c.boss), http.StatusNoContent
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			c := newChooser(t)
			lead, other, locked := c.lead(c.boss, "lead", 20), c.lead(c.boss, "other", 20), c.lead(c.boss, "locked", maxAlone)
			c.leaves(two("Which?"))
			c.ends(c.boss)
			if code, want := does(c, other, locked); code != want {
				t.Errorf("%d, not %d", code, want)
			}
			c.alone("it counted", lead, 20)
		})
	}
}

func (q *quiet) byTitle(title string) string {
	q.t.Helper()
	for _, x := range q.s.store.List() {
		if x.Title == title {
			return x.ID
		}
	}
	q.t.Fatalf("there is no %s", title)
	return ""
}

// A lead of another coordinator, one that was stopped, put away or taken over, and one on a local model
// stay as they are, whatever the coordinator is on.
func TestCountedNotForTheseLeads(t *testing.T) {
	c := newChooser(t)
	create := func(row wire.Session) string {
		t.Helper()
		row.Computer, row.Folder, row.Place, row.Account, row.Model, row.Own = c.pc, "/w", wire.Direct, "o", "qwen", true
		id, _, err := c.s.store.Create(row, "do it", cmp.Or(row.Parent, "phone"))
		if err != nil {
			t.Fatal(err)
		}
		c.ends(id)
		return id
	}
	second, home := c.begin("", wire.Coordinator, "/w", "c"), create(wire.Session{Title: "home", Role: wire.Coordinator})
	const n = 20
	for name, boss := range map[string]string{"outside": c.boss, "on a local model": home} {
		good := c.lead(boss, "good", n)
		stays := map[string]string{"of another coordinator": c.lead(second, "elsewhere", n)}
		for _, what := range []string{"stopped", "stopped by the coordinator", "put away", "taken over"} {
			stays[what] = c.lead(boss, what, n)
		}
		own := create(wire.Session{Title: "private", Role: wire.Lead, Parent: boss})
		c.inARow(own, n)
		stays["on a local model"] = own
		for what, by := range map[string]string{"stopped": "phone", "stopped by the coordinator": wire.Coordinator} {
			if _, err := c.s.store.Append(stays[what], wire.Event{Kind: wire.Halt, By: by}); err != nil {
				t.Fatal(err)
			}
		}
		c.must("phone", "POST", "/api/sessions/"+stays["put away"]+"/archive", map[string]bool{"ok": true})
		if x := c.session(stays["put away"]); !x.Archived {
			t.Fatal("it was not put away")
		}
		c.next(stays["taken over"])
		if x := c.session(stays["taken over"]); x.Next == "" {
			t.Fatal("no other lead took over")
		}
		if code := c.says("phone", boss); code != http.StatusNoContent {
			t.Fatal(name, code)
		}
		c.alone(name, good, 0)
		for what, id := range stays {
			c.alone(name+", "+what, id, n)
			if got := c.counts(id); len(got) > 0 {
				t.Errorf("%s, %s: %q", name, what, got)
			}
		}
	}
}

// At a usage limit or cut off only the count changes: what holds the lead up stays as it was.
func TestCountedWhileSomethingElseHoldsItUp(t *testing.T) {
	q := newQuiet(t)
	lead := q.lead(q.boss, "lead", 5)
	q.work(lead)
	q.happen(lead, wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash", Text: "ls"}, wire.Event{Kind: wire.Stopped, Text: "gone", Cut: wire.CutOpen})
	was := q.session(lead)
	if !was.Cut || was.Alone != 6 {
		t.Fatalf("%+v", was)
	}
	q.write(q.boss, "go on with it")
	now := q.session(lead)
	q.alone("cut off", lead, 0)
	if !now.Cut || now.State != was.State || now.At != was.At || now.LeftOut != was.LeftOut {
		t.Errorf("%+v\nnot\n%+v", now, was)
	}
}

// A message that was stopped before the coordinator read it can be sent again. That counts if a person
// wrote it, and not if its text is of Workmate, for a press.
func TestCountedWhenItIsSentAgain(t *testing.T) {
	for what, x := range map[string]struct {
		sends func(q *quiet) int
		want  int
	}{
		"what they wrote": {func(q *quiet) int { return q.says("phone", q.boss) }, 0},
		"a press": {func(q *quiet) int {
			code, _ := q.goOn("phone", q.boss, q.card(q.boss).Mark)
			return code
		}, 20},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			q := newQuiet(t)
			lead := q.lead(q.boss, "lead", 1)
			q.talks(q.boss, lead)
			if code := x.sends(q); code != http.StatusNoContent {
				t.Fatal(code)
			}
			name := store.CommandID(q.last(q.boss))
			q.must("phone", "POST", "/api/sessions/"+q.boss+"/stop", nil)
			q.happen(q.boss, wire.Event{Kind: wire.Got, ID: wire.Has + name}, wire.Event{Kind: wire.Got, ID: name}, wire.Event{Kind: wire.Done})
			list := q.session(q.boss).Undone
			if len(list) != 1 {
				t.Fatalf("it cannot be sent again: %+v", list)
			}
			q.inARow(lead, 20)
			if code := q.says("phone", q.boss, "text", "", "again", list[0].Seq); code != http.StatusNoContent {
				t.Fatal(code)
			}
			q.alone("sent again", lead, x.want)
		})
	}
}

// last gives the last message of a session.
func (q *quiet) last(id string) wire.Event {
	q.t.Helper()
	list := q.messages(id)
	return list[len(list)-1]
}
