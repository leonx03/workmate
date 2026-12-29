package server

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// chooser is a coordinator that leaves choices, with a local model to go to.
type chooser struct{ *quiet }

func newChooser(t *testing.T) chooser {
	q := newQuiet(t)
	q.l.hello.Accounts = append(q.l.hello.Accounts, wire.Account{ID: "o", Kind: wire.Own, SignedIn: true, Models: []wire.Model{{ID: "qwen"}}})
	for _, f := range q.l.hello.Rights {
		f.Who["o"] = wire.Rule{Use: wire.Yes}
	}
	return chooser{q}
}

// kid is a thread of which the reports go to a lead in between, so that all that the
// coordinator has of it is in its choices.
func (c chooser) kid(title string) string {
	c.t.Helper()
	list := c.s.store.List()
	i := slices.IndexFunc(list, func(x wire.Session) bool { return x.Parent == c.boss && x.Role == wire.Lead })
	if i >= 0 {
		return c.thread(list[i].ID, "", title)
	}
	return c.thread(c.thread(c.boss, wire.Lead, "lead"), "", title)
}

func (c chooser) ask(q wire.SupervisorAsk) (string, bool) {
	c.t.Helper()
	if q.Session == "" {
		q.Session = c.boss
	}
	got, err := c.s.supervised(c.session(q.Session), c.l, q) // as the app asks it while there is a turn
	if err != nil {
		return err.Error(), false
	}
	return got.Text, true
}

// leaves leaves a choice, and gives its name.
func (c chooser) leaves(q wire.SupervisorAsk) string {
	c.t.Helper()
	q.Do = "choice"
	text, ok := c.ask(q)
	id := strings.TrimSuffix(strings.Fields(text + " x x x")[2], ".")
	if !ok || !strings.HasPrefix(text, "Left as c") {
		c.t.Fatal(text)
	}
	return id
}

func (c chooser) answers(id, text string, more ...any) (int, string) {
	c.t.Helper()
	body := map[string]any{"answers": id, "text": text}
	for i := 0; i < len(more); i += 2 {
		body[more[i].(string)] = more[i+1]
	}
	return c.do("phone", "POST", "/api/sessions/"+c.boss+"/messages", body)
}

// waiting gives the open choices as a page gets them.
func (c chooser) waiting(more string) (list []wire.Choice, raw string) {
	c.t.Helper()
	code, raw := c.do("phone", "GET", "/api/sessions/"+c.boss+"/waiting"+more, nil)
	var got struct{ Choices []wire.Choice }
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &got) != nil {
		c.t.Fatal(code, raw)
	}
	return got.Choices, raw
}

func (c chooser) page() (evs []wire.Event, raw string) {
	c.t.Helper()
	code, raw := c.do("phone", "GET", "/api/sessions/"+c.boss+"/events", nil)
	var got struct{ Events []wire.Event }
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &got) != nil {
		c.t.Fatal(code, raw)
	}
	return got.Events, raw
}

// toAgent gives the messages that went to the agent of the coordinator since the last time.
func (c chooser) toAgent() (out []wire.Command) {
	for len(c.l.out) > 0 {
		if x := <-c.l.out; x.Session == c.boss && store.ForAgent(x.Type) {
			out = append(out, x)
		}
	}
	return out
}

func (c chooser) ends(id string) {
	c.t.Helper()
	c.takes(id)
	c.happen(id, wire.Event{Kind: wire.Text, Text: "done"}, wire.Event{Kind: wire.Done})
}

func two(question string) wire.SupervisorAsk {
	return wire.SupervisorAsk{Question: question, Options: []string{"Yes, do it", "No"}}
}

func TestWhatFitsInAChoice(t *testing.T) {
	c := newChooser(t)
	long := func(n int) string { return strings.Repeat("é", n) }
	with := func(change func(*wire.SupervisorAsk)) wire.SupervisorAsk {
		q := two("Which one?")
		q.Do = "choice"
		change(&q)
		return q
	}
	for what, q := range map[string]wire.SupervisorAsk{
		"give the question":          with(func(q *wire.SupervisorAsk) { q.Question = " \n" }),
		"question can have at most":  with(func(q *wire.SupervisorAsk) { q.Question = long(301) }),
		"give 2 to 4 options":        with(func(q *wire.SupervisorAsk) { q.Options = q.Options[:1] }),
		"give 2 to 4 options. ":      with(func(q *wire.SupervisorAsk) { q.Options = []string{"a", "b", "c", "d", "e"} }),
		"an option is empty":         with(func(q *wire.SupervisorAsk) { q.Options[1] = "\u200b " }),
		"an option can have at most": with(func(q *wire.SupervisorAsk) { q.Options[1] = long(81) }),
		"two options are the same":   with(func(q *wire.SupervisorAsk) { q.Options = []string{"No", "no\u200b."} }),
		"in their own words":         with(func(q *wire.SupervisorAsk) { q.Options[1] = "Something else…" }),
		"advice is the number":       with(func(q *wire.SupervisorAsk) { q.Advice = 3 }),
		"advice is the number of":    with(func(q *wire.SupervisorAsk) { q.Advice = -1 }),
		"so it goes with advice":     with(func(q *wire.SupervisorAsk) { q.Why = "because" }),
		"why can have at most":       with(func(q *wire.SupervisorAsk) { q.Advice, q.Why = 1, long(301) }),
		"you lead no session":        with(func(q *wire.SupervisorAsk) { q.To = "nothing" }),
		"no shared file":             with(func(q *wire.SupervisorAsk) { q.File = "page.html" }),
		"one at a time":              with(func(q *wire.SupervisorAsk) { q.Done, q.Why = "c1", "old" }),
		"say in why":                 {Do: "choice", Done: "c1"},
		"there is no choice c1":      {Do: "choice", Done: "c1", Why: "old"},
	} {
		if text, ok := c.ask(q); ok || !strings.Contains(text, strings.TrimSuffix(what, ". ")) {
			t.Errorf("%s: %v %s", what, ok, text)
		}
	}
	if list := c.s.store.Choices(c.boss); len(list) != 0 {
		t.Fatalf("something was left: %+v", list)
	}

	// All that fits, at once.
	id := c.leaves(wire.SupervisorAsk{Question: long(300), Options: []string{long(80), long(79), long(78), "a"}, Advice: 2, Why: long(300)})
	x := c.s.store.Choice(c.boss, id)
	if id != "c1" || x.Advice != 2 || len(x.Options) != 4 || x.Question != long(300) || x.Why != long(300) {
		t.Errorf("%s %+v", id, x)
	}
	// What a person does not see is not in it, and it stays on one line.
	id = c.leaves(wire.SupervisorAsk{Question: "Is\u202e this\n\n**right**?\x00", Options: []string{"<b>Yes</b>\r\n", "No\u2066"}})
	if x := c.s.store.Choice(c.boss, id); x.Question != "Is this **right**?" || !slices.Equal(x.Options, []string{"<b>Yes</b>", "No"}) {
		t.Errorf("%+v", x)
	}
	if text, ok := c.ask(wire.SupervisorAsk{Do: "choice", Question: "Is this **right**?", Options: []string{"<b>Yes</b>", "No"}}); !ok || !strings.Contains(text, "already, as c2") {
		t.Errorf("the same one: %v %s", ok, text)
	}
	for i := range 6 {
		c.leaves(two("Number " + strconv.Itoa(i)))
	}
	if text, ok := c.ask(with(func(*wire.SupervisorAsk) {})); ok || !strings.Contains(text, "8 choices wait already, and no more fit: c1, c2, c3, c4, c5, c6, c7, c8.") {
		t.Errorf("a ninth: %v %s", ok, text)
	}
	if text, ok := c.ask(wire.SupervisorAsk{Do: "choice", Done: "c3", Why: "it is settled"}); !ok {
		t.Error(text)
	}
	if id := c.leaves(two("One more")); id != "c9" {
		t.Errorf("a name is used twice: %s", id)
	}
	if b, _ := json.Marshal(c.session(c.boss)); len(b) > 8<<10 {
		t.Errorf("the row has %d bytes", len(b))
	}

	// Together they have to fit in what a new conversation gets.
	c = newChooser(t)
	big := wire.SupervisorAsk{Do: "choice", Options: []string{long(80), long(79), long(78), long(77)}, Advice: 1, Why: long(300)}
	n := 0
	for ; n < 8; n++ {
		big.Question = strconv.Itoa(n) + long(290)
		if text, ok := c.ask(big); !ok {
			if !strings.Contains(text, "too long together: c1") {
				t.Error(text)
			}
			break
		}
	}
	if size := len(c.s.choicesText(c.session(c.boss), 1<<20)); n < 2 || n == 8 || size > maxChoicesSize+len(choicesHead) {
		t.Errorf("%d big ones, %d bytes", n, size)
	}
	if text := c.s.choicesText(c.session(c.boss), 2000); len(text) > 2000 || !strings.Contains(text, "c2: 1é") || strings.Contains(text, "your advice") {
		t.Errorf("for a small model: %s", text)
	}
}

func TestOnlyACoordinatorLeavesAChoice(t *testing.T) {
	c := newChooser(t)
	lead := c.thread(c.boss, wire.Lead, "lead")
	deep := c.thread(lead, "", "deep")
	other := c.begin("", wire.Coordinator, "/other", "c")
	theirs := c.thread(other, "", "of another one")
	loose := c.thread("", "", "of nobody")
	for _, id := range []string{lead, deep, loose} {
		q := two("Which?")
		q.Do, q.Session = "choice", id
		if text, ok := c.ask(q); ok {
			t.Errorf("%s: %s", c.name(id), text)
		}
	}
	for _, id := range []string{theirs, loose, c.boss} {
		q := two("Which?")
		q.Do, q.To = "choice", id
		// An app takes the words of an older server for something else.
		if text, ok := c.ask(q); ok || !strings.Contains(text, "you lead no session") || strings.Contains(text, errNoSuch.Error()) {
			t.Errorf("about %s: %s", c.name(id), text)
		}
	}
	for _, id := range []string{lead, deep} {
		q := two("Which?")
		q.To = id
		c.leaves(q)
	}
	if got := c.session(c.boss).Choices; !slices.Equal(got, []string{lead, deep}) {
		t.Errorf("the row: %q", got)
	}
}

// No model and no app can write one, or answer it, by any address.
func TestNoAgentAnswersAChoice(t *testing.T) {
	c := newChooser(t)
	id := c.leaves(two("Which?"))
	c.takes(c.boss)
	last := c.session(c.boss).Last
	c.happen(c.boss, wire.Event{Kind: wire.LeftChoice, ID: "x", Choice: &wire.Choice{ID: "c2", Question: "Made up?", Options: []string{"a", "b"}}},
		wire.Event{Kind: wire.LeftChoice, ID: "x", Choice: &wire.Choice{ID: id, How: wire.ChoiceTaken}},
		wire.Event{Kind: wire.User, ID: "m", Text: "No", By: "phone", Answers: &wire.AnswerTo{ID: id, Option: 2}},
		wire.Event{Kind: wire.Text, Text: "No", Answers: &wire.AnswerTo{ID: id, Option: 2}, Choice: &wire.Choice{ID: id, How: wire.ChoiceAnswered}})
	if now := c.session(c.boss); now.Last != last+1 || len(now.Choices) != 1 || len(c.s.store.Choices(c.boss)) != 1 {
		t.Errorf("%+v", now)
	}
	thread := c.thread(c.boss, "", "one")
	c.ends(thread)
	for _, do := range []string{"send", "start", "choice", "decide", "answer", "message"} {
		body := map[string]any{"session": c.boss, "do": do, "to": thread, "folder": "/w", "text": "No", "answers": id, "about": "x", "words": "No"}
		c.do("pc", "POST", "/api/app/lead", body)
	}
	for _, x := range c.s.store.List() {
		c.s.store.Walk(x.ID, func(ev wire.Event) {
			if ev.Kind == wire.User && ev.Answers != nil {
				t.Errorf("%s has an answer: %+v", x.Title, ev)
			}
		})
	}
	if c.s.store.Choice(c.boss, id).How != "" {
		t.Error("it was closed")
	}

	// A browser on a computer that runs agents, and its window while a session uses the desktop.
	answer := map[string]any{"answers": id, "text": "No"}
	_, _, err := c.s.answerTo(caller{id: "x"}, c.session(c.boss), id, "No")
	if r, is := err.(refusal); !is || r.code != http.StatusForbidden {
		t.Errorf("in a browser there: %v", err)
	}
	c.s.setDesk(c.pc, thread, wire.Desktop{Program: "x", State: wire.DeskLive})
	if c.s.desks.usedOn(c.pc) {
		if code, text := c.do("pc", "POST", "/api/sessions/"+c.boss+"/messages", answer); code != http.StatusForbidden {
			t.Errorf("while a session has the desktop: %d %s", code, text)
		}
	} else {
		t.Error("the test does not use the desktop")
	}
	c.s.setDesk(c.pc, thread, wire.Desktop{})
	if code, text := c.do("pc", "POST", "/api/sessions/"+c.boss+"/messages", answer); code != http.StatusNoContent {
		t.Errorf("in the window: %d %s", code, text)
	}
}

func TestAnAnswerToAChoice(t *testing.T) {
	c := newChooser(t)
	shop := c.thread(c.boss, "", "Shop fix")
	about := func(q wire.SupervisorAsk) wire.SupervisorAsk { q.To = shop; return q }
	one := c.leaves(about(two("Merge it now?")))
	c.ends(c.boss)
	c.toAgent()
	said := func(what, id, text, want string) {
		t.Helper()
		if code, why := c.answers(id, text); code != http.StatusNoContent {
			t.Fatal(what, code, why)
		}
		got := c.toAgent()
		if len(got) != 1 || got[0].Text != want {
			t.Errorf("%s: the agent got %+v", what, got)
		}
		evs, _ := c.page()
		i := slices.IndexFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.User && ev.Answers != nil && ev.Answers.ID == id })
		if i < 0 || evs[i].Text != want || evs[i].Choice == nil || evs[i].Choice.How != wire.ChoiceAnswered || evs[i].Choice.By == "" {
			t.Errorf("%s: the page got %+v", what, evs)
		}
		c.ends(c.boss)
	}
	said("one about a thread", one, "Yes, do it", "Shop fix: Yes, do it")
	// Two about the same thread have the question with them.
	first, second := c.leaves(about(two("Keep the old page?"))), c.leaves(about(two("Tell the customer?")))
	said("one of two", second, "No", "Shop fix: Tell the customer? No")
	said("the other one", first, "Not yet.\nAsk me on Monday", "Shop fix: Not yet.\nAsk me on Monday")
	said("about no thread", c.leaves(two("Go on tomorrow?")), "No", "Go on tomorrow? No")
	// What a model wrote never begins a message of the user as a command.
	said("a command", c.leaves(two("/clear all?")), "No", "Answer: /clear all? No")

	for what, body := range map[string][]any{"with via": {"via", c.boss}, "with again": {"again", 3}} {
		if code, _ := c.answers(c.leaves(two(what)), "No", body...); code != http.StatusBadRequest {
			t.Errorf("%s: %d", what, code)
		}
	}
	for _, id := range []string{"c99", "x"} {
		if code, _ := c.answers(id, "No"); code != http.StatusConflict {
			t.Errorf("%s: %d", id, code)
		}
	}
}

func TestAChoiceIsAnsweredOnce(t *testing.T) {
	c := newChooser(t)
	count := func() (n int) {
		c.s.store.Walk(c.boss, func(ev wire.Event) {
			if ev.Kind == wire.User && ev.Answers != nil {
				n++
			}
		})
		return n
	}
	id := c.leaves(two("Which?"))
	var wg sync.WaitGroup
	codes := make(chan string, 12)
	for i := range cap(codes) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, text := c.answers(id, []string{"Yes, do it", "No"}[i%2])
			codes <- fmt.Sprint(code, " ", text)
		}()
	}
	wg.Wait()
	close(codes)
	got := map[string]int{}
	for x := range codes {
		got[x]++
	}
	if got["204 "] != 1 || got["409 This was answered already."] != 11 || count() != 1 {
		t.Errorf("at the same moment: %v, %d stored", got, count())
	}

	// The reply to it gets lost, and the page sends the same message again.
	id = c.leaves(two("And now?"))
	for range 2 {
		if code, why := c.answers(id, "No", "id", "lostanswer"); code != http.StatusNoContent {
			t.Error(code, why)
		}
	}
	c.again()
	if code, _ := c.answers(id, "No", "id", "lostanswer"); code != http.StatusNoContent || count() != 2 {
		t.Errorf("after a new start: %d, %d stored", code, count())
	}
	if code, why := c.answers(id, "No"); code != http.StatusConflict || count() != 2 {
		t.Errorf("another one after a new start: %d %s", code, why)
	}

	id = c.leaves(two("Taken back?"))
	if text, ok := c.ask(wire.SupervisorAsk{Do: "choice", Done: id, Why: "it is settled"}); !ok {
		t.Fatal(text)
	}
	if code, why := c.answers(id, "No"); code != http.StatusConflict || !strings.Contains(why, "taken back") || count() != 2 {
		t.Errorf("after it was taken back: %d %s", code, why)
	}
	if text, ok := c.ask(wire.SupervisorAsk{Do: "choice", Done: "c1", Why: "late"}); ok || !strings.Contains(text, "answered c1 already") {
		t.Errorf("taking back an answered one: %s", text)
	}
}

// An open choice is there in each new conversation, whole, and after a new start.
func TestAChoiceStays(t *testing.T) {
	p := newPast(t, false)
	p.got()
	thread := p.session(wire.Session{Title: "Shop fix", Account: "c", Parent: p.id}, "do it")
	me := func() wire.Session { x, _ := p.srv.store.Session(p.id); return x }
	keep := func(q wire.SupervisorAsk) {
		t.Helper()
		q.Do = "choice"
		if text := p.ask(q); !strings.HasPrefix(text, "Left as") && !strings.HasPrefix(text, "Took back") {
			t.Fatal(text)
		}
	}
	p.srv.linkOf("pc").hello = wire.Hello{Accounts: []wire.Account{{ID: "c", Kind: wire.Claude, SignedIn: true}}, Rights: []wire.Folder{{Path: "/w", Direct: true, Who: map[string]wire.Rule{"c": {Use: wire.Yes}}}}}
	hello := p.srv.linkOf("pc").hello
	keep(wire.SupervisorAsk{Question: "Merge it now?", Options: []string{"Merge it", "Wait"}, Advice: 1, Why: "The checks are green.", To: thread})
	keep(wire.SupervisorAsk{Question: "Go on tomorrow?", Options: []string{"Yes", "No"}})
	keep(wire.SupervisorAsk{Done: "c2", Why: "it is late"})
	keep(wire.SupervisorAsk{Question: "Which colour?", Options: []string{"Red", "Blue"}})
	whole := []string{"c1, left on ", `about the session ` + thread + ` "Shop fix": Merge it now?`, "1. Merge it (your advice)", "2. Wait", "Why: The checks are green.", "c3, left on ", "Which colour?", "1. Red", "2. Blue"}
	for _, when := range []string{"at once", "after a new start"} {
		recall := p.srv.recall(p.srv.linkOf("pc"), me(), wire.Event{Seq: me().Last + 1, Account: "c"}).text
		back := p.back(wire.SupervisorAsk{})
		inOrder(t, when+", in a new conversation", recall, whole...)
		inOrder(t, when+", in look_back", back, whole...)
		lacks(t, when, recall+back, "Go on tomorrow?")
		lacks(t, when+", as a step", p.back(wire.SupervisorAsk{From: 1}), "Which colour?")
		p.open()
		p.srv.linkOf("pc").hello = hello
	}

	// The answer says to what, and a decision takes the words of the user from it.
	text, to, err := p.srv.answerTo(caller{mayApprove: true}, me(), "c1", "Wait")
	if err != nil {
		t.Fatal(err)
	}
	p.add(wire.Event{Kind: wire.User, Text: text, By: "phone", Account: "c", Answers: to})
	p.got()
	inOrder(t, "the answer", p.back(wire.SupervisorAsk{From: 1}), "(this answers your choice c1, about the session "+thread, "Merge it now?)", "Wait")
	inOrder(t, "a search", p.back(wire.SupervisorAsk{Find: "merge now"}), "Merge it now?")
	inOrder(t, "what is not kept", p.back(wire.SupervisorAsk{Open: true}), "Merge it now?)", "Wait")
	if got := p.decide("merging the shop", "Shop fix: Wait"); !strings.Contains(got, "in these words of the user:\nWait") {
		t.Error(got)
	}
	if got := p.back(wire.SupervisorAsk{Open: true}); strings.Contains(got, "Merge it now?") {
		t.Errorf("it is kept, and still open:\n%s", got)
	}
	inOrder(t, "the decision", p.back(wire.SupervisorAsk{}), "about merging the shop:\nWait\n")
}

func TestAChoiceNeedsAPerson(t *testing.T) {
	n, pc := supervisorNet(t)
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	kid := n.thread(pc, boss, "", "c", "big")
	page := n.open()
	leave := func(question string) int64 {
		t.Helper()
		if _, err := n.ask(wire.SupervisorAsk{Session: boss, Do: "choice", Question: question, Options: []string{"Yes", "No"}, To: kid}); err != "" {
			t.Fatal(err)
		}
		return n.last(boss).Seq
	}
	n.takes(boss)
	leave("First?")
	if x := n.now(boss); x != nil {
		t.Errorf("at work it needs %+v", x)
	}
	at := leave("Second?")
	page.got(boss)
	n.finish(boss, "I left two things")
	page.says(boss, wire.NeedReady, at) // also while its thread is at work
	n.write(boss, "and what about lunch?")
	page.got(boss)
	n.finish(boss, "Soup")
	page.says(boss, wire.NeedReady, at) // the same step, so it is no news
	n.write(boss, "go on")
	n.takes(boss)
	at = leave("Third?")
	n.happen(boss, question("a", "ls"))
	if x := n.now(boss); x == nil || x.Kind != wire.NeedAsk {
		t.Errorf("a question goes first: %+v", x)
	}
	n.happen(boss, wire.Event{Kind: wire.Answer, ID: "a", OK: true})
	page.got(boss)
	n.happen(boss, wire.Event{Kind: wire.Done})
	page.says(boss, wire.NeedReady, at)
	n.write(boss, "take them back")
	n.takes(boss)
	for _, id := range []string{"c1", "c2", "c3"} {
		if _, err := n.ask(wire.SupervisorAsk{Session: boss, Do: "choice", Done: id, Why: "old"}); err != "" {
			t.Fatal(err)
		}
	}
	n.happen(boss, wire.Event{Kind: wire.Done})
	if x := n.now(boss); x != nil {
		t.Errorf("nothing is open and work goes on, but it needs %+v", x)
	}
}

// A choice about a thread that is private for the coordinator, or became so, has no words
// where that one is, and the other way round.
func TestAChoiceStaysPrivate(t *testing.T) {
	c := newChooser(t)
	home := func(id string, own bool) {
		t.Helper()
		c.ends(id)
		body := map[string]any{"text": "go on", "account": "c", "model": "m", "share": true}
		if own {
			body["account"], body["model"] = "o", "qwen"
		}
		if code, why := c.do("phone", "POST", "/api/sessions/"+id+"/messages", body); code != http.StatusNoContent {
			t.Fatal(code, why)
		}
		c.ends(id)
	}
	kid := c.kid("SECRET TITLE")
	q := wire.SupervisorAsk{Question: "SECRET QUESTION", Options: []string{"SECRET ONE", "SECRET TWO", "SECRET THREE"}, Advice: 1, Why: "SECRET WHY", To: kid}
	first := c.leaves(q)
	q.Question += " again"
	second := c.leaves(q)
	c.leaves(two("Something open?"))
	c.toAgent()
	if code, why := c.answers(first, "SECRET ONE"); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	if got := c.toAgent(); len(got) != 1 || got[0].Text != "SECRET TITLE: SECRET QUESTION SECRET ONE" {
		t.Fatalf("%+v", got)
	}
	c.takes(c.boss)
	if text, ok := c.ask(wire.SupervisorAsk{Do: "decide", About: "SECRET ABOUT", Words: "SECRET ONE"}); !ok {
		t.Fatal(text)
	}
	c.ends(c.boss)
	// All that a page of the coordinator, its model or a new conversation gets of it.
	all := func() string {
		t.Helper()
		_, out := c.page()
		_, raw := c.waiting("")
		_, memory := c.do("phone", "GET", "/api/sessions/"+c.boss+"/memory", nil)
		me := c.session(c.boss)
		row, _ := json.Marshal(me)
		out += raw + memory + string(row) + c.s.recall(c.l, me, wire.Event{Seq: me.Last + 1, Account: me.Account, Model: me.Model, Own: me.Own}).text
		out += rowText(c.s.keptForRow(c.boss), recalled{})
		for _, q := range []wire.SupervisorAsk{{}, {Open: true}, {From: 1}, {Find: "SECRET"}} {
			q.Do = "back"
			text, _ := c.ask(q)
			out += text
		}
		for _, x := range c.toAgent() {
			out += x.Text + x.History
		}
		return out
	}
	if text := all(); !strings.Contains(text, "SECRET QUESTION again") || !strings.Contains(text, "SECRET ABOUT") {
		t.Errorf("it is not there while it may be:\n%s", text)
	}
	lacks(t, "the row of a conversation that begins anew", rowText(c.s.keptForRow(c.boss), recalled{}), "SECRET")

	home(kid, true)
	lacks(t, "the thread went to a local model", all(), "SECRET")
	list, _ := c.waiting("")
	if len(list) != 2 || !list[0].Private || list[0].ID != second || list[0].Session != kid || list[0].Options != nil || list[1].Private {
		t.Errorf("%+v", list)
	}
	if list, _ := c.waiting("?of=" + kid); len(list) != 1 || list[0].Private || list[0].Question != "SECRET QUESTION again" {
		t.Errorf("the page of the thread itself: %+v", list)
	}
	if text, ok := c.ask(wire.SupervisorAsk{Do: "choice", Question: "And?", Options: []string{"a", "b"}, To: kid}); ok || !strings.Contains(text, "local model") {
		t.Errorf("a new one about it: %s", text)
	}
	if code, why := c.answers(second, "SECRET words of my own"); code != http.StatusConflict || !strings.Contains(why, "local model") {
		t.Errorf("own words: %d %s", code, why)
	}
	if code, why := c.answers(second, "SECRET TWO"); code != http.StatusNoContent {
		t.Errorf("an option: %d %s", code, why)
	}
	if got := c.toAgent(); len(got) != 1 || !strings.HasPrefix(got[0].Text, "The choice "+second+": option 2 (") {
		t.Errorf("the agent got %+v", got)
	}
	c.ends(c.boss)
	lacks(t, "it was answered there", all(), "SECRET")

	// It is deleted as a local one, so nobody can say any more that it may be told.
	c.must("phone", "DELETE", "/api/sessions/"+kid, nil)
	lacks(t, "it is deleted", all(), "SECRET")
	c.again()
	lacks(t, "it is deleted, after a new start", all(), "SECRET")
}

// What a coordinator on a local model asked goes along to an outside one only if the user
// lets the conversation go there.
func TestAChoiceOfALocalCoordinator(t *testing.T) {
	c := newChooser(t)
	send := func(body map[string]any) (int, string) {
		t.Helper()
		return c.do("phone", "POST", "/api/sessions/"+c.boss+"/messages", body)
	}
	c.ends(c.boss)
	if code, why := send(map[string]any{"text": "come home", "account": "o", "model": "qwen"}); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	c.ends(c.boss)
	kid := c.kid("SECRET TITLE")
	c.ends(kid)
	if code, why := c.do("phone", "POST", "/api/sessions/"+kid+"/messages", map[string]any{"text": "home too", "account": "o", "model": "qwen"}); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	q := two("SECRET ABOUT A THREAD")
	q.To = kid
	of, own := c.leaves(q), c.leaves(two("MINE of the coordinator"))
	outside := func() wire.Session {
		me := c.session(c.boss)
		me.Account, me.Model, me.Own = "c", "m", false
		return me
	}
	lacks(t, "nobody agreed", c.s.choicesText(outside(), 1<<20), "SECRET", "MINE")
	if code, _ := send(map[string]any{"text": "MINE too", "answers": own, "account": "c", "model": "m"}); code == http.StatusNoContent {
		t.Error("it went outside without a yes")
	}
	lacks(t, "still nobody agreed", c.s.choicesText(outside(), 1<<20), "SECRET", "MINE")
	c.toAgent()
	if code, why := send(map[string]any{"text": "MINE too", "answers": own, "account": "c", "model": "m", "share": true}); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	got := c.toAgent()
	if len(got) != 1 || got[0].Text != "MINE of the coordinator MINE too" {
		t.Errorf("the agent got %+v", got)
	}
	_, page := c.page()
	_, raw := c.waiting("")
	lacks(t, "the thread stays at home", c.s.choicesText(c.session(c.boss), 1<<20)+got[0].History+page+raw, "SECRET")
	if c.s.store.Choice(c.boss, of).How != "" {
		t.Error("the other one was closed")
	}
}

// A message that was cut off before it did anything comes along with the next one. It has the
// words of the answer, and so does one that is sent again.
func TestAnAnswerThatWasCutOff(t *testing.T) {
	c := newChooser(t)
	kid := c.thread(c.boss, "", "Shop fix")
	c.ends(c.boss)
	q := two("Merge it now?")
	q.To = kid
	id := c.leaves(q)
	c.answers(id, "No")
	c.takes(c.boss)
	c.happen(c.boss, wire.Event{Kind: wire.Stopped, Text: "the computer stopped", Cut: wire.CutOff})
	c.toAgent()
	c.must("phone", "POST", "/api/sessions/"+c.boss+"/go-on", nil)
	got := c.toAgent()
	if len(got) != 1 || !strings.Contains(got[0].Text, store.AskedText+"Shop fix: No") {
		t.Fatalf("the agent got %+v", got)
	}

	// Stopped before the agent did anything, and then sent again.
	c.ends(c.boss)
	id = c.leaves(q)
	c.answers(id, "Not on a Friday")
	seq := c.session(c.boss).Last
	c.takes(c.boss)
	c.must("phone", "POST", "/api/sessions/"+c.boss+"/stop", nil)
	c.happen(c.boss, wire.Event{Kind: wire.Done})
	c.toAgent()
	if code, why := c.do("phone", "POST", "/api/sessions/"+c.boss+"/messages", map[string]any{"again": seq}); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	if got := c.toAgent(); len(got) != 1 || got[0].Text != "Shop fix: Not on a Friday" {
		t.Errorf("the agent got %+v", got)
	}
	c.takes(c.boss)
	if text, ok := c.ask(wire.SupervisorAsk{Do: "decide", About: "when", Words: "Not on a Friday"}); !ok {
		t.Error(text)
	}
	c.ends(kid)
	c.ends(c.boss)
	if code, why := c.do("phone", "POST", "/api/sessions/"+kid+"/messages", map[string]any{"text": "home", "account": "o", "model": "qwen"}); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	_, raw := c.page()
	text, _ := c.ask(wire.SupervisorAsk{Do: "back"})
	lacks(t, "that thread is on a local model now", raw+text, "Friday", "Merge it now")
}

// The step of the tool has nothing of what it was called with: it is stored as it is.
func TestTheToolOfAChoiceTellsNothing(t *testing.T) {
	c := newChooser(t)
	for _, name := range []string{"mcp__workmate__leave_choice", "leave_choice", "workmate.leave_choice"} {
		c.happen(c.boss, wire.Event{Kind: wire.Tool, ID: name, Tool: name, Text: "SECRET", Detail: "SECRET"})
	}
	all := ""
	c.s.store.Walk(c.boss, func(ev wire.Event) { all += fmt.Sprintf("%+v", ev) })
	lacks(t, "on disk", all, "SECRET")
}

// chosenOne is what this test itself knows of a choice.
type chosenOne struct {
	id, thread, how string
	n               int
	left            bool // the thread was outside when it was deleted
	home            bool // written at home, and nobody agreed since
}

func (x chosenOne) words() string { return fmt.Sprintf("W%dW", x.n) }

// TestChoicesInManyOrders plays made-up orders of all that can happen, and holds them to what
// always counts: an answer is stored once and only to an open choice, what waits is the same
// everywhere, and no word gets where it may not.
func TestChoicesInManyOrders(t *testing.T) {
	seeds := 25
	if n, err := strconv.Atoi(os.Getenv("CHOICE_ORDERS")); err == nil {
		seeds = n
	}
	from, _ := strconv.Atoi(os.Getenv("CHOICE_FROM"))
	did := map[string]int{}
	var mu sync.Mutex
	t.Run("all", func(t *testing.T) {
		for seed := from; seed < from+seeds; seed++ {
			t.Run(strconv.Itoa(seed), func(t *testing.T) {
				t.Parallel()
				for what, n := range playChoices(t, uint64(seed)) {
					mu.Lock()
					did[what] += n
					mu.Unlock()
				}
			})
		}
	})
	if seeds >= 25 {
		for _, what := range []string{"left", "answered", "own words", "late", "twice", "again", "taken", "new start", "thread home", "thread out", "coordinator home", "coordinator out", "deleted", "cut", "private", "told"} {
			if did[what] == 0 {
				t.Errorf("no order has %q: %v", what, did)
			}
		}
	}
	t.Log(did)
}

func playChoices(t *testing.T, seed uint64) map[string]int {
	rnd := rand.New(rand.NewPCG(seed, 340))
	c := newChooser(t)
	did := map[string]int{}
	var steps []string
	kids, own, gone, homeless := []string{}, map[string]bool{}, map[string]bool{}, false
	for i := range 3 {
		id := c.kid(fmt.Sprintf("T%dT", i))
		kids = append(kids, id)
		c.ends(id)
	}
	c.ends(c.boss)
	var all []*chosenOne
	var lastID, lastTo, lastText string
	stored := map[string]int{}
	fail := func(format string, x ...any) {
		t.Helper()
		t.Fatalf("seed %d, after %s:\n%s", seed, strings.Join(steps, ", "), fmt.Sprintf(format, x...))
	}
	rest := func(id string) {
		for range 40 {
			if !busy(c.session(id)) {
				return
			}
			c.ends(id)
		}
		fail("%s goes on and on", id)
	}
	move := func(id string, home bool) {
		rest(id)
		body := map[string]any{"text": "go on", "account": "c", "model": "m", "share": true}
		if home {
			body["account"], body["model"] = "o", "qwen"
		}
		if code, why := c.do("phone", "POST", "/api/sessions/"+id+"/messages", body); code != http.StatusNoContent {
			fail("%d %s", code, why)
		}
	}
	// hidden says whether the coordinator, as it is now, may not have the words of one.
	hidden := func(x *chosenOne) bool {
		return !homeless && (x.home || x.thread != "" && (gone[x.thread] && !x.left || !gone[x.thread] && own[x.thread]))
	}
	check := func() {
		t.Helper()
		var open []string
		var bad, whole []string
		for _, x := range all {
			if x.how == "" {
				open = append(open, x.thread)
			}
			if hidden(x) {
				bad = append(bad, x.words())
				did["private"]++
			} else if x.how == "" {
				whole = append(whole, x.words())
				did["told"]++
			}
		}
		for i, id := range kids {
			if !homeless && own[id] {
				bad = append(bad, fmt.Sprintf("T%dT", i))
			}
		}
		me := c.session(c.boss)
		if !slices.Equal(me.Choices, open) {
			fail("the row has %q and not %q", me.Choices, open)
		}
		count := map[string]int{}
		c.s.store.Walk(c.boss, func(ev wire.Event) {
			if ev.Kind == wire.User && ev.Answers != nil && ev.Again == 0 {
				count[ev.Answers.ID]++
			}
		})
		for _, x := range all {
			if want := stored[x.id]; count[x.id] != want || want > 1 || want == 1 != (x.how == "answered") {
				fail("%s (%s) has %d answers", x.id, x.how, count[x.id])
			}
		}
		list, raw := c.waiting("")
		if len(list) != len(open) {
			fail("the page has %d open ones and not %d", len(list), len(open))
		}
		kept, _ := c.ask(wire.SupervisorAsk{Do: "back"})
		text := raw + kept
		recall := c.s.recall(c.l, me, wire.Event{Seq: me.Last + 1, Account: me.Account, Model: me.Model, Own: me.Own}).text
		for _, w := range whole {
			if !strings.Contains(raw, w) || !strings.Contains(kept, w) || !strings.Contains(recall, w) {
				fail("%s is not everywhere:\n%s\n%s\n%s", w, raw, kept, recall)
			}
		}
		_, page := c.page()
		_, memory := c.do("phone", "GET", "/api/sessions/"+c.boss+"/memory", nil)
		row, _ := json.Marshal(me)
		text += recall + page + memory + string(row) + rowText(c.s.keptForRow(c.boss), recalled{})
		for _, q := range []wire.SupervisorAsk{{Open: true}, {From: 1}, {Find: "W"}} {
			q.Do = "back"
			got, _ := c.ask(q)
			text += got
		}
		for _, x := range c.toAgent() {
			text += x.Text + x.History
		}
		for _, w := range bad {
			if i := strings.Index(text, w); i >= 0 {
				fail("%s got out: …%s", w, text[max(0, i-300):min(len(text), i+100)])
			}
		}
	}
	pick := func() *chosenOne {
		if len(all) == 0 {
			return nil
		}
		if rnd.IntN(3) > 0 { // mostly one that is open
			for range 10 {
				if x := all[rnd.IntN(len(all))]; x.how == "" {
					return x
				}
			}
		}
		return all[rnd.IntN(len(all))]
	}
	do := func(what string) { steps = append(steps, what); did[what]++ }
	for range 45 {
		x := pick()
		switch n := rnd.IntN(20); {
		case n < 4 || x == nil:
			one := &chosenOne{n: len(all), home: homeless}
			q := wire.SupervisorAsk{Do: "choice"}
			w := one.words()
			q.Question, q.Options = "Q "+w, []string{"A " + w, "B " + w}
			if rnd.IntN(2) == 0 {
				q.Advice, q.Why = 1, "Y "+w
			}
			if i := rnd.IntN(4); i < 3 {
				q.To, one.thread = kids[i], kids[i]
			}
			waits := 0
			for _, y := range all {
				waits += count(y.how == "")
			}
			may := waits < maxChoices && !gone[one.thread] && (homeless || !own[one.thread])
			text, ok := c.ask(q)
			if ok != may {
				fail("leaving one: %v %s", ok, text)
			}
			if ok {
				one.id = fmt.Sprintf("c%d", len(all)+1)
				all = append(all, one)
				do("left")
			}
		case n < 8:
			words, what := []string{"A ", "B ", "A ", "own "}[rnd.IntN(4)]+x.words(), "answered"
			late := x.how != ""
			if refused := strings.HasPrefix(words, "own") && !homeless && x.thread != "" && hidden(x); refused {
				if code, _ := c.answers(x.id, words); code != http.StatusConflict {
					fail("own words to a private one: %d", code)
				}
				break
			}
			many := 1 + rnd.IntN(3)
			codes := make([]int, many)
			lastID, lastTo, lastText = fmt.Sprintf("theanswer%06d", len(steps)), x.id, words
			var wg sync.WaitGroup
			for i := range codes {
				wg.Add(1)
				go func() {
					defer wg.Done()
					id := lastID
					if i > 0 {
						id += strconv.Itoa(i)
					}
					codes[i], _ = c.answers(x.id, words, "id", id)
				}()
			}
			wg.Wait()
			good := 0
			for i, code := range codes {
				if code == http.StatusNoContent {
					if good++; i > 0 {
						lastID += strconv.Itoa(i)
					}
				} else if code != http.StatusConflict {
					fail("an answer: %d", code)
				}
			}
			if good != count(!late) {
				fail("%d of %d answers to %s were taken, and it was closed: %v", good, many, x.id, late)
			}
			if late {
				what, lastID = "late", ""
			} else {
				x.how, stored[x.id] = "answered", 1
				if strings.HasPrefix(words, "own") {
					did["own words"]++
				}
			}
			if do(what); many > 1 {
				did["twice"]++
			}
			if !late && rnd.IntN(2) == 0 {
				c.takes(c.boss)
				c.ask(wire.SupervisorAsk{Do: "decide", About: "about " + x.words(), Words: words})
			}
		case n < 9 && lastID != "":
			if code, why := c.answers(lastTo, lastText, "id", lastID); code != http.StatusNoContent {
				fail("the same message again: %d %s", code, why)
			}
			do("again")
		case n < 11:
			text, ok := c.ask(wire.SupervisorAsk{Do: "choice", Done: x.id, Why: "R " + x.words()})
			if ok == (x.how == "answered") {
				fail("taking back %s, that is %q: %v %s", x.id, x.how, ok, text)
			}
			if x.how == "" {
				x.how = "taken"
				do("taken")
			}
		case n < 12:
			c.again()
			c.s.choicesGone()
			do("new start")
		case n < 15:
			id := kids[rnd.IntN(3)]
			if gone[id] {
				break
			}
			own[id] = !own[id]
			move(id, own[id])
			do(map[bool]string{true: "thread home", false: "thread out"}[own[id]])
		case n < 17:
			homeless = !homeless
			move(c.boss, homeless)
			for _, y := range all {
				y.home = y.home && homeless
			}
			do(map[bool]string{true: "coordinator home", false: "coordinator out"}[homeless])
		case n < 18 && rnd.IntN(3) == 0:
			id := kids[rnd.IntN(3)]
			if gone[id] {
				break
			}
			rest(id)
			c.must("phone", "DELETE", "/api/sessions/"+id, nil)
			gone[id] = true
			for _, y := range all {
				if y.thread != id {
					continue
				}
				if y.left = !own[id]; own[id] && y.how == "" {
					y.how = "gone"
				}
			}
			do("deleted")
		case n < 19:
			if len(c.s.store.Pending(c.boss)) == 0 {
				break
			}
			c.takes(c.boss)
			c.happen(c.boss, wire.Event{Kind: wire.Stopped, Text: "the computer stopped", Cut: wire.CutOff})
			c.do("phone", "POST", "/api/sessions/"+c.boss+"/go-on", nil)
			do("cut")
		default:
			rest(c.boss)
			do("a turn")
		}
		check()
	}
	return did
}

// A coordinator makes the page of a choice better while that waits. Then the choice has the new one.
func TestAChoiceKeepsItsFile(t *testing.T) {
	c := newChooser(t)
	name := rights.Name(c.l.hello.Rights, c.session(c.boss).Folder)
	share := func(text, from string, own bool) wire.File {
		t.Helper()
		f, err := c.s.files.put(wire.File{Folder: name, Name: "colours.html", Session: from, Own: own}, false, strings.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	has := func(what string, f wire.File) {
		t.Helper()
		list, _ := c.waiting("")
		evs, _ := c.page()
		i := slices.IndexFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.LeftChoice })
		if len(list) != 1 || i < 0 || list[0].File != f.ID || evs[i].Choice.File != f.ID || list[0].Name != f.Name {
			t.Errorf("%s: %+v, and not %+v", what, list, f)
		}
		if told := c.s.choicesText(c.session(c.boss), 1<<20); strings.Contains(told, "File: colours.html") != (f.ID != "") {
			t.Errorf("%s: %s", what, told)
		}
	}
	first := share("one", c.boss, false)
	c.leaves(wire.SupervisorAsk{Question: "Which colour?", Options: []string{"Red", "Blue"}, File: "colours.html"})
	has("as it was left", first)
	second := share("two", c.boss, false)
	has("shared again", second)
	if _, err := c.s.files.remove(second.ID); err != nil {
		t.Fatal(err)
	}
	has("deleted", wire.File{})
	share("three", "another", true)
	has("another one, of a session on a local model", wire.File{})
}
