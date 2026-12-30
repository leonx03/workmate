package server

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// What a thread answered to a reply, in the conversation of the coordinator from where that was sent.

// endMarks gives the marks there that end a reply, as a page gets them.
func (p *pier) endMarks(boss string) (list []wire.Event) {
	p.t.Helper()
	code, raw := p.do("phone", "GET", "/api/sessions/"+boss+"/events?own=1", nil)
	var got struct{ Events []wire.Event }
	if code != 200 || json.Unmarshal([]byte(raw), &got) != nil {
		p.t.Fatal(code, raw)
	}
	for _, ev := range got.Events {
		if ev.Kind == wire.Told && ev.Told != nil && ev.Told.How != "" {
			list = append(list, ev)
		}
	}
	return list
}

// shows holds the last of those to how it ended, what of the answer is there, the reason and the words.
func (q *quiet) shows(what, how, says, why, text string) {
	q.t.Helper()
	list := q.endMarks(q.boss)
	if len(list) == 0 {
		q.t.Errorf("%s: no mark", what)
		return
	}
	ev := list[len(list)-1]
	if m := ev.Told; m.How != how || m.Says != says || m.Why != why || ev.Text != text {
		q.t.Errorf("%s: %+v %q", what, *m, clip(ev.Text, 200))
	}
}

func (p *pier) lastReport(boss, id string) string {
	p.t.Helper()
	list := p.reports(boss, id)
	if len(list) == 0 {
		p.t.Fatal("no report")
	}
	return list[len(list)-1]
}

// answered is a thread that did its work, and then a reply that something came of.
func answered(t *testing.T, evs ...wire.Event) (q *quiet, id string) {
	q = newQuiet(t)
	id = q.begin(q.boss, "", "/w", "c")
	q.speaks(id, "THEWORK")
	q.replies(q.boss, id, "make it red")
	q.takes(id)
	if len(evs) > 0 {
		q.happen(id, evs...)
	}
	return q, id
}

func TestAnAnswerComesBack(t *testing.T) {
	text := func(s string) wire.Event { return wire.Event{Kind: wire.Text, Text: s} }
	done, broke := wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Done, Text: "it broke"}
	long := strings.Repeat("é", 25<<10) // 50 KB
	for name, x := range map[string]struct {
		evs                  []wire.Event
		how, says, why, text string
		seen                 bool // so the report says that the user has it
	}{
		"short":          {[]wire.Event{text("I look"), text("it is red"), done}, "done", wire.SaysAll, "", "it is red", true},
		"empty":          {[]wire.Event{done}, "done", wire.SaysNothing, "", "", true},
		"long":           {[]wire.Event{text(long), done}, "done", wire.SaysPart, "", long[:maxAnswer], true},
		"wrong":          {[]wire.Event{text("half"), broke}, "failed", wire.SaysAll, "it broke", "half", true},
		"wrong, no text": {[]wire.Event{broke}, "failed", wire.SaysNothing, "it broke", "", true},
		"the error as a text too": {[]wire.Event{text("half"), text("it broke"), broke},
			"failed", wire.SaysAll, "it broke", "half", true},
		"cut off":   {[]wire.Event{text("half"), {Kind: wire.Stopped, Cut: wire.CutOpen, Text: "the computer stopped"}}, "failed", wire.SaysAll, "the computer stopped", "half", true},
		"by itself": {[]wire.Event{{Kind: wire.Text, Text: "OTHER", Alone: true}, text("it is red"), done}, "done", wire.SaysUnsure, "", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q, id := answered(t, x.evs...)
			q.shows("it ended", x.how, x.says, x.why, x.text)
			if got := q.lastReport(q.boss, id); strings.HasSuffix(got, "\n\n"+userSees) != x.seen || strings.Contains(got, userSees) != x.seen {
				t.Errorf("the report: %s", clip(got, 3000))
			}
			if ev := q.endMarks(q.boss)[0]; !utf8.ValidString(ev.Text) || len(ev.Text) > maxAnswer {
				t.Errorf("%d bytes", len(ev.Text))
			}
			// None of it is kept there.
			b, err := os.ReadFile(filepath.Join(q.s.opt.Dir, "sessions", q.boss+".jsonl"))
			for line := range strings.Lines(string(b)) {
				if strings.Contains(line, `"kind":"told"`) && (strings.Contains(line, `"says"`) || strings.Contains(line, `"text"`) || strings.Contains(line, `"why"`)) {
					t.Errorf("it is kept: %s", clip(line, 300))
				}
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
}

// A page that is open gets the same as one that loads.
func TestAnOpenPageGetsTheAnswer(t *testing.T) {
	q, id := answered(t)
	for len(q.page.out) > 0 {
		<-q.page.out
	}
	q.speaks(id, "it is red")
	live := []wire.Event{}
	for len(q.page.out) > 0 {
		text, is := strings.CutPrefix(string(<-q.page.out), "event: steps\ndata: ")
		var m stepMsg
		if is && json.Unmarshal([]byte(text), &m) == nil && m.Session == q.boss {
			live = append(live, slices.DeleteFunc(m.Events, func(ev wire.Event) bool { return ev.Kind != wire.Told })...)
		}
	}
	if len(live) != 1 || live[0].Text != "it is red" || *live[0].Told != *q.endMarks(q.boss)[0].Told {
		t.Errorf("%+v", live)
	}
}

// Only the answer to that reply is given. What more there can be in its turn, or around it, is not.
func TestTheAnswerIsOfThatReply(t *testing.T) {
	typed := func(q *quiet, id string) {
		q.must("phone", "POST", "/api/sessions/"+id+"/messages", map[string]string{"text": "TYPED"})
	}
	joins := func(q *quiet, id string) {
		name := store.CommandID(q.s.store.Pending(id)[0])
		q.happen(id, wire.Event{Kind: wire.Given, ID: name}, wire.Event{Kind: wire.Read, ID: name})
	}
	for name, x := range map[string]struct {
		do         func(q *quiet, id string) // after its turn began
		says, text string
		seen       bool
	}{
		"typed after it, for the next turn": {func(q *quiet, id string) {
			typed(q, id)
			q.speaks(id, "it is red")
			q.takes(id)
			q.speaks(id, "SECRET")
		}, wire.SaysAll, "it is red", false},
		"typed words joined it": {func(q *quiet, id string) {
			q.happen(id, wire.Event{Kind: wire.Text, Text: "I look"})
			typed(q, id)
			joins(q, id)
			q.speaks(id, "SECRET")
		}, wire.SaysUnsure, "", false},
		"another reply joined it": {func(q *quiet, id string) {
			q.replies(q.boss, id, "and the door?")
			joins(q, id)
			q.speaks(id, "both")
		}, wire.SaysUnsure, "", false},
		"it goes on after a cut, and only that": {func(q *quiet, id string) {
			q.s.updates.now = update{ID: "u", Computer: q.pc, Phase: wire.UpdateHolding}
			q.happen(id, wire.Event{Kind: wire.Text, Text: "half"}, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
			q.s.updates.now = update{}
			if _, err := q.s.store.GoOnParked(id); err != nil {
				q.t.Fatal(err)
			}
			q.takes(id)
			q.speaks(id, "it is red")
		}, wire.SaysAll, "it is red", true},
		// The conversation says how far it was then. Only the coordinator hears the rest.
		"it was cut off for good, and somebody lets it go on": {func(q *quiet, id string) {
			q.happen(id, wire.Event{Kind: wire.Text, Text: "half"}, wire.Event{Kind: wire.Stopped, Cut: wire.CutOpen, Text: "x"})
			q.must("phone", "POST", "/api/sessions/"+id+"/go-on", nil)
			q.takes(id)
			q.speaks(id, "it is red")
		}, wire.SaysAll, "half", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q, id := answered(t)
			x.do(q, id)
			ev := q.endMarks(q.boss)[0]
			if ev.Told.Says != x.says || ev.Text != x.text {
				t.Errorf("%+v %q", ev.Told, ev.Text)
			}
			if q.session(id).Asker != "" { // else nobody hears of it
				if got := q.lastReport(q.boss, id); strings.HasSuffix(got, userSees) != x.seen {
					t.Errorf("the report: %s", got)
				}
			}
		})
	}
	// The reply itself joins a turn that goes on.
	q := newQuiet(t)
	id := q.begin(q.boss, "", "/w", "c")
	q.replies(q.boss, id, "make it red")
	joins(q, id)
	q.speaks(id, "THEWORK, and it is red")
	q.shows("a reply that joined a turn", "done", wire.SaysUnsure, "", "")
	if got := q.lastReport(q.boss, id); strings.Contains(got, userSees) {
		t.Errorf("it says that the user sees it: %s", got)
	}
}

// What the user does not see is told by the coordinator, and never more than is so.
func TestTheReportSaysWhatTheUserSees(t *testing.T) {
	q := newQuiet(t)
	lead := q.begin(q.boss, wire.Lead, "/w", "c")
	id := q.begin(lead, "", "/w", "c")
	q.ends(q.boss)
	q.happen(lead, well("I wait.")...)
	q.speaks(id, "THEWORK")
	q.ends(lead)
	q.replies(q.boss, id, "make it red")
	q.takes(id)
	q.speaks(id, "it is red")
	q.shows("two deep", "done", wire.SaysAll, "", "it is red")
	if got := q.lastReport(lead, id); !strings.Contains(got, "it is red") || strings.Contains(got, userSees) {
		t.Errorf("the conversation of a lead has no answers, and its report says: %s", got)
	}

	// Two replies, and one of them the user does not see.
	q = newQuiet(t)
	id = q.begin(q.boss, "", "/w", "c")
	q.replies(q.boss, id, "one")
	q.replies(q.boss, id, "two")
	q.speaks(id, "THEWORK")
	for i, ev := range q.s.store.Pending(id) {
		q.happen(id, wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true}, wire.Event{Kind: wire.Text, Text: "x", Alone: i == 0}, wire.Event{Kind: wire.Text, Text: "answer"}, wire.Event{Kind: wire.Done})
	}
	if got := q.lastReport(q.boss, id); strings.Contains(got, userSees) || !strings.HasSuffix(got, theRest) {
		t.Errorf("one of two: %s", got)
	}

	// Work came after the answer, and of that the user hears nothing yet.
	q, id = answered(t)
	if _, err := q.s.store.Append(id, wire.Event{Kind: wire.User, ID: store.NewID(), From: q.boss, By: wire.Coordinator, Text: "go on", Account: "c", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	q.speaks(id, "it is red")
	q.takes(id)
	q.speaks(id, "MOREWORK")
	if got := q.lastReport(q.boss, id); strings.Contains(got, userSees) || !strings.Contains(got, "MOREWORK") {
		t.Errorf("work after it: %s", got)
	}
}

// Who may not have the words by now gets none, also when they were there before.
func TestAnAnswerGoesAway(t *testing.T) {
	move := func(q *quiet, id string, ev wire.Event) {
		ev.Kind, ev.ID, ev.Model = wire.User, store.NewID(), "m"
		if _, err := q.s.store.Append(id, ev); err != nil {
			q.t.Fatal(err)
		}
	}
	for name, x := range map[string]struct {
		do   func(q *quiet, id string)
		how  string
		says string
		text string
		priv bool
	}{
		"nothing":           {func(q *quiet, id string) {}, "done", wire.SaysAll, "it is red", false},
		"it became private": {func(q *quiet, id string) { move(q, id, wire.Event{Text: "x", Account: "o", Own: true}) }, "done", "", "", true},
		"another coordinator leads it": {func(q *quiet, id string) {
			move(q, id, wire.Event{Text: "x", Account: "c", From: q.begin("", wire.Coordinator, "/w", "c"), By: wire.Coordinator})
		}, "done", "", "", false},
		"the user typed there": {func(q *quiet, id string) { q.write(id, "x") }, "done", wire.SaysAll, "it is red", false},
		"it is deleted": {func(q *quiet, id string) {
			q.must("phone", "DELETE", "/api/sessions/"+id, nil)
		}, "done", "", "", false},
		"a new start of the server": {func(q *quiet, id string) { q.again() }, "done", wire.SaysAll, "it is red", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q, id := answered(t, wire.Event{Kind: wire.Text, Text: "it is red"}, wire.Event{Kind: wire.Done})
			x.do(q, id)
			ev := q.endMarks(q.boss)[0]
			if m := ev.Told; m.How != x.how || m.Says != x.says || ev.Text != x.text || m.Private != x.priv || m.Why != "" {
				t.Errorf("%+v %q", m, ev.Text)
			}
		})
	}
	// The coordinator was at home when it was said there, and is not any more.
	n, pc := supervisorNet(t)
	boss := n.begin(pc, "/w", "o", "qwen", wire.Coordinator)
	kid := n.thread(pc, boss, "", "o", "qwen")
	n.finish(boss, "I wait")
	n.takes(kid) // finish would say that it was refused, and then a turn that began by itself can still go on
	n.happen(kid, wire.Event{Kind: wire.Text, Text: "THEWORK"}, wire.Event{Kind: wire.Done})
	say := func(id string, body map[string]any) {
		if code, why := n.text("phone", "POST", "/api/sessions/"+id+"/messages", body); code != 204 {
			t.Fatal(code, why)
		}
	}
	say(kid, map[string]any{"text": "red?", "via": boss})
	n.happen(kid, wire.Event{Kind: wire.Got, ID: store.CommandID(n.srv.store.Pending(kid)[0]), OK: true}, wire.Event{Kind: wire.Text, Text: "SECRETANSWER"}, wire.Event{Kind: wire.Done})
	// Only the marks: the report itself came when the coordinator was still at home.
	page := func() string {
		_, raw := n.text("phone", "GET", "/api/sessions/"+boss+"/events", nil)
		var got struct{ Events []wire.Event }
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		out, _ := json.Marshal(slices.DeleteFunc(got.Events, func(ev wire.Event) bool { return ev.Kind != wire.Told }))
		return string(out)
	}
	if !strings.Contains(page(), "SECRETANSWER") {
		t.Error("a coordinator at home does not show it")
	}
	for _, ev := range n.srv.store.Pending(boss) {
		n.happen(boss, wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true}, wire.Event{Kind: wire.Done})
	}
	say(boss, map[string]any{"text": "go on", "account": "c", "model": "big", "share": true})
	if raw := page(); strings.Contains(raw, "SECRET") || !strings.Contains(raw, `"private":true`) {
		t.Errorf("a coordinator outside: %s", raw)
	}
}

// How the answer to a refused or a stopped reply looks.
func TestAReplyThatGotNoAnswer(t *testing.T) {
	q := newQuiet(t)
	id := q.begin(q.boss, "", "/w", "c")
	q.speaks(id, "THEWORK")
	q.replies(q.boss, id, "one")
	name := store.CommandID(q.s.store.Pending(id)[0])
	q.happen(id, wire.Event{Kind: wire.Got, ID: name}, wire.Event{Kind: wire.Done, Text: "this may not be done here"})
	if ev := q.endMarks(q.boss)[0]; ev.Text != "" || strings.Contains(q.lastReport(q.boss, id), userSees) && ev.Told.Why != "this may not be done here" {
		t.Errorf("refused: %+v %q", ev.Told, ev.Text)
	}

	q, id = answered(t, wire.Event{Kind: wire.Text, Text: "half"})
	q.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
	q.happen(id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, wire.Event{Kind: wire.Done})
	q.shows("stopped", "stopped", wire.SaysAll, "", "half")

	q, id = answered(t)
	q.happen(id, wire.Event{Kind: wire.Text, Text: "it is red"}, wire.Event{Kind: wire.Done})
	q.replies(q.boss, id, "two")
	q.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
	for _, ev := range q.s.store.Pending(id) {
		q.happen(id, wire.Event{Kind: wire.Got, ID: store.CommandID(ev)}, wire.Event{Kind: wire.Done})
	}
	q.shows("it came back", "undone", "", "", "")
	if got := q.lastReport(q.boss, id); strings.Contains(got, userSees) {
		t.Errorf("it came back: %s", got)
	}
}

// The answer is there at once, while the coordinator itself can hear nothing.
func TestAnAnswerDoesNotWaitForTheReport(t *testing.T) {
	c := newCalm(t)
	c.must("phone", "POST", "/api/sessions/"+c.boss+"/messages", map[string]string{"text": "go on", "account": "d", "model": "m"})
	c.takes(c.boss)
	c.happen(c.boss, well("It is at work.")...)
	c.replies(c.boss, c.kid, "make it red")
	c.happen(c.kid, well("I painted it.")...)
	c.takes(c.kid)
	c.needs()
	c.s.hitLimit(seat{c.pc, "d"}, "m", "You've hit your usage limit for m", time.Now())
	c.happen(c.kid, well("It is red.")...)
	if len(c.reports(c.boss, c.kid)) != 0 {
		x := c.session(c.boss)
		t.Fatalf("the report does not wait: auto %v, %s, %+v", x.Auto, x.Account, c.s.spent)
	}
	c.shows("while the report waits", "done", wire.SaysAll, "", "It is red.")
	for _, x := range c.needs() {
		if strings.HasPrefix(x, "ready") {
			t.Errorf("it is ready before the report: %s", x)
		}
	}
	c.s.mu.Lock()
	clear(c.s.spent)
	c.s.mu.Unlock()
	c.s.tellHeld(c.pc)
	if got := c.lastReport(c.boss, c.kid); !strings.HasSuffix(got, userSees) {
		t.Errorf("%s", got)
	}
	at := c.endMarks(c.boss)[0].Seq
	c.finds()
	if got := c.needsNow(); !c.hidden() || got != fmt.Sprintf("ready %d", at) {
		t.Errorf("hidden %v, and it needs %q", c.hidden(), got)
	}
}

// ready gives the steps at which the coordinator got ready since the last time, each once: a page sounds
// for each that is later than the last one.
func (c *calm) ready() (list []int64) {
	for _, x := range c.rows(c.boss) {
		if n := x.Need; n != nil && n.Kind == wire.NeedReady && !slices.Contains(list, n.Seq) {
			list = append(list, n.Seq)
		}
	}
	return list
}

func TestAnAnswerSoundsOnce(t *testing.T) {
	for name, x := range map[string]struct {
		hides bool
		text  string
		waits bool // a choice does, since before the reply
	}{
		"a turn that shows":                   {false, "It is red.", false},
		"a turn that does not":                {true, "It is red.", false},
		"it asks something":                   {false, "Is it red?", false},
		"a choice waits, and it shows":        {false, "It is red.", true},
		"a choice waits, and it does not":     {true, "It is red.", true},
		"a choice waits, and it asks as well": {false, "Is it red?", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCalm(t)
			c.happen(c.kid, well("I painted it.")...)
			c.takes(c.boss)
			choice := ""
			if x.waits {
				if code, text := c.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: c.boss, Do: "choice", Question: "Which one?", Options: []string{"a", "b"}}); code != http.StatusOK {
					t.Fatal(code, text)
				}
				choice = c.s.store.Choices(c.boss)[0].ID
			}
			c.happen(c.boss, well("It is painted.")...)
			c.replies(c.boss, c.kid, "make it red")
			c.takes(c.kid)
			c.ready()
			was := c.session(c.boss).Ended
			c.happen(c.kid, well(x.text)...)
			mark := c.endMarks(c.boss)[0].Seq
			want := mark
			if x.hides || strings.Contains(x.text, "?") {
				c.finds()
			} else {
				c.takes(c.boss)
				c.happen(c.boss, well("The door can be next.")...)
			}
			if c.hidden() != x.hides {
				t.Errorf("hidden: %v", c.hidden())
			}
			if !x.hides && !x.waits { // behind a choice that waits only the answer is news
				want = c.session(c.boss).Ended
			}
			if got := slices.DeleteFunc(c.ready(), func(n int64) bool { return n <= was }); !slices.Equal(got, []int64{want}) {
				t.Errorf("ready at %v, not at %d", got, want)
			}
			c.starts()
			if got := c.needsNow(); got != fmt.Sprintf("ready %d", want) {
				t.Errorf("after a new start: %q", got)
			}
			if !x.waits {
				return
			}
			// Nothing old is news once the choice is answered, and what the coordinator says to it is.
			was = want
			c.ready()
			c.must("phone", "POST", "/api/sessions/"+c.boss+"/messages", map[string]any{"answers": choice, "text": "a"})
			c.takes(c.boss)
			c.happen(c.boss, well("Then I take a.")...)
			if got, want := slices.DeleteFunc(c.ready(), func(n int64) bool { return n <= was }), c.session(c.boss).Ended; !slices.Equal(got, []int64{want}) {
				t.Errorf("after the choice: ready at %v, not at %d", got, want)
			}
		})
	}
}

// A page from before this does not say with a reply that it shows the answer, and then the coordinator tells it,
// in a turn that shows. What a page says and the server does not know counts as that.
func TestAPageThatShowsNoAnswers(t *testing.T) {
	for name, says := range map[string]any{"it says nothing": nil, "something newer": "answers and more", "nothing in it": ""} {
		for _, waits := range []bool{false, true} {
			t.Run(fmt.Sprint(name, ", a choice waits: ", waits), func(t *testing.T) {
				t.Parallel()
				c := newCalm(t)
				c.happen(c.kid, well("I painted it.")...)
				c.takes(c.boss)
				if waits {
					if code, text := c.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: c.boss, Do: "choice", Question: "Which one?", Options: []string{"a", "b"}}); code != http.StatusOK {
						t.Fatal(code, text)
					}
				}
				c.happen(c.boss, well("It is painted.")...)
				body := map[string]any{"text": "make it red", "via": c.boss}
				if says != nil {
					body["shows"] = says
				}
				before := c.needsNow()
				c.must("phone", "POST", "/api/sessions/"+c.kid+"/messages", body)
				c.takes(c.kid)
				c.happen(c.kid, well("It is red.")...)
				if got := c.lastReport(c.boss, c.kid); strings.Contains(got, userSees) || !strings.Contains(got, "It is red.") {
					t.Errorf("the report: %s", got)
				}
				if c.finds(); c.hidden() {
					t.Error("nobody sees the answer, and the turn on it is hidden")
				}
				want := fmt.Sprintf("ready %d", c.session(c.boss).Ended)
				if waits {
					want = before
				}
				if got := c.needsNow(); got != want {
					t.Errorf("it needs %q, not %q", got, want)
				}
				// A page that does show them gets it all the same.
				if ev := c.endMarks(c.boss)[0]; ev.Told.Says != wire.SaysAll || ev.Text != "It is red." {
					t.Errorf("%+v %q", ev.Told, ev.Text)
				}
				// And a turn after that which does not show does not make the answer news.
				if waits {
					return
				}
				c.goesOn()
				want = fmt.Sprintf("ready %d", c.session(c.boss).Ended)
				c.happen(c.kid, well("I went on.")...)
				if c.finds(); !c.hidden() || c.needsNow() != want {
					t.Errorf("hidden %v, and it needs %q, not %q", c.hidden(), c.needsNow(), want)
				}
			})
		}
	}
}

// A turn goes on when the reply comes, and an older app says that it has the reply before that ends. Its last
// step before the reply has no words, so from the reply on nothing shows that this turn was there.
func TestATurnThatWentOnIsNoAnswer(t *testing.T) {
	step := []wire.Event{{Kind: wire.Tool, ID: "t", Tool: "Bash", Text: "ls"}, {Kind: wire.Result, ID: "t", OK: true}}
	for name, begins := range map[string]func(q *quiet, id string){
		"typed": func(q *quiet, id string) { q.write(id, "SECRET"); q.takes(id) },
		"work of another one": func(q *quiet, id string) {
			if _, err := q.s.store.Append(id, wire.Event{Kind: wire.User, ID: store.NewID(), From: q.begin("", wire.Coordinator, "/w", "c"), By: wire.Coordinator, Text: "SECRET", Account: "c", Model: "m"}); err != nil {
				q.t.Fatal(err)
			}
			q.takes(id)
		},
		"by itself": func(q *quiet, id string) { q.write(id, "SECRET"); q.takes(id); q.speaks(id, "SECRET") },
		"a refusal in it": func(q *quiet, id string) {
			q.write(id, "SECRET")
			q.takes(id)
			q.write(id, "SECRET")
			q.happen(id, wire.Event{Kind: wire.Got, ID: store.CommandID(q.s.store.Pending(id)[0])}, wire.Event{Kind: wire.Done, Text: "not here"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := newQuiet(t)
			id := q.begin(q.boss, "", "/w", "c")
			q.speaks(id, "THEWORK")
			begins(q, id)
			q.happen(id, append([]wire.Event{{Kind: wire.Text, Text: "SECRETBEGIN"}}, step...)...)
			q.replies(q.boss, id, "make it red")
			list := q.s.store.Pending(id)
			q.happen(id, wire.Event{Kind: wire.Got, ID: store.CommandID(list[len(list)-1]), OK: true}, wire.Event{Kind: wire.Text, Text: "SECRETANSWER"}, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Done})
			for _, ev := range q.endMarks(q.boss) {
				if ev.Told.Says != wire.SaysUnsure || ev.Text != "" {
					t.Errorf("a page gets %+v %q", ev.Told, ev.Text)
				}
			}
			lacks(t, name, strings.Join(q.reports(q.boss, id), "\n"), "SECRET")
		})
	}
}

// An older app can begin a message before the end of the turn before it. Then two ends come, and after the first one
// the other turn still goes on, also if a reply comes in between.
func TestAnOlderAppStillHasAnotherTurn(t *testing.T) {
	q := newQuiet(t)
	id := q.begin(q.boss, "", "/w", "c")
	q.speaks(id, "THEWORK")
	begins := func() {
		q.happen(id, wire.Event{Kind: wire.Got, ID: store.CommandID(q.s.store.Pending(id)[0]), OK: true})
	}
	done := wire.Event{Kind: wire.Done}
	q.write(id, "SECRETONE")
	begins()
	q.write(id, "SECRETTWO")
	begins()
	q.happen(id, done)
	q.replies(q.boss, id, "make it red")
	begins()
	q.happen(id, wire.Event{Kind: wire.Text, Text: "SECRETANSWER"}, done, done)
	marks := q.endMarks(q.boss)
	if len(marks) != 1 || marks[0].Told.Says != wire.SaysUnsure || marks[0].Text != "" {
		t.Errorf("a page gets %+v", marks)
	}
	lacks(t, "the report", strings.Join(q.reports(q.boss, id), "\n"), "SECRET")

	// Once both ended, the next answer is certain again.
	q.replies(q.boss, id, "and the door?")
	begins()
	q.happen(id, wire.Event{Kind: wire.Text, Text: "it is open"}, done)
	if marks = q.endMarks(q.boss); len(marks) != 2 || marks[1].Told.Says != wire.SaysAll || marks[1].Text != "it is open" {
		t.Errorf("a page gets %+v", marks)
	}
}

// leftOut gives each word that a page gets as an answer while the report on that reply does not have it. A turn that
// went on since is told with the last thing it said, so then the page can have an earlier one of those in went.
func (p *pier) leftOut(boss, id string, wrote func(seq int64) string, went func(seq int64) []string) (list []string) {
	p.t.Helper()
	reports := p.reports(boss, id)
	for _, ev := range p.endMarks(boss) {
		on, tells := wrote(ev.Told.Seq), false
		for _, w := range strings.Fields(ev.Text + " " + ev.Told.Why) {
			is := false
			for _, text := range reports {
				_, of, told := strings.Cut(text, on)
				of, _, _ = strings.Cut(of, "The user wrote there, from this conversation:")
				if tells = tells || told; strings.Contains(of, "It finished this together with a later message") {
					is = true // it went on after that end, so the report tells of the later one
				}
				is = is || strings.Contains(text, w) || slices.ContainsFunc(went(ev.Told.Seq), func(w string) bool { return strings.Contains(text, w) })
			}
			if tells && !is {
				list = append(list, fmt.Sprintf("%q, on %q", w, on))
			}
		}
	}
	return list
}

// The refusal of a message that waits can come between what a turn took and its end. Then nobody knows
// which of the two ends is of which, so neither gets the words of the other.
func TestTwoEndsAtOnce(t *testing.T) {
	const broke = "SECRETERROR of what was typed"
	turned := wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}
	for name, first := range map[string]string{"the end of the turn first": broke, "the refusal first": "not here"} {
		q := newQuiet(t)
		id := q.begin(q.boss, "", "/w", "c")
		q.speaks(id, "THEWORK")
		q.write(id, "SECRETWORDS")
		q.takes(id)
		q.replies(q.boss, id, "make it red")
		q.happen(id, turned, wire.Event{Kind: wire.Got, ID: store.CommandID(q.s.store.Pending(id)[0])}, wire.Event{Kind: wire.Done, Text: first}, wire.Event{Kind: wire.Done, Text: map[bool]string{true: "not here", false: broke}[first == broke]})
		q.replies(q.boss, id, "and the door?")
		q.takes(id)
		q.speaks(id, "it is open")
		all := strings.Join(q.reports(q.boss, id), "\n")
		lacks(t, name, all, "SECRET")
		if !strings.Contains(all, "it is open") {
			t.Errorf("%s: %s", name, all)
		}
		for _, ev := range q.endMarks(q.boss) {
			if strings.Contains(ev.Text+ev.Told.Why, "SECRET") {
				t.Errorf("%s: a page gets %+v %q", name, ev.Told, ev.Text)
			}
		}
	}
}

// Once there was a reply, a lead still hears all that was said in work without one.
func TestALeadHearsAllAfterAReply(t *testing.T) {
	q := newQuiet(t)
	lead := q.begin(q.boss, wire.Lead, "/w", "c")
	id := q.begin(lead, "", "/w", "c")
	work := func(text string) {
		t.Helper()
		if _, err := q.s.store.Append(id, wire.Event{Kind: wire.User, ID: store.NewID(), From: lead, By: wire.Lead, Text: text, Account: "c", Model: "m"}); err != nil {
			t.Fatal(err)
		}
		q.takes(id)
		q.happen(id, wire.Event{Kind: wire.Text, Text: "FIRSTPART"})
		q.speaks(id, strings.Repeat("w", 3000))
	}
	q.speaks(id, "THEWORK")
	q.ends(lead)
	q.replies(q.boss, id, "make it red")
	q.takes(id)
	q.speaks(id, "it is red")
	q.ends(lead)
	work("go on")
	if got := q.lastReport(lead, id); !strings.Contains(got, "FIRSTPART") || !strings.Contains(got, strings.Repeat("w", 3000)) || strings.Contains(got, "Messages of the user") {
		t.Errorf("%s", got)
	}
	q.ends(lead)
	// With typed work in it, that is still left out.
	q.write(id, "SECRETWORDS")
	q.takes(id)
	q.speaks(id, "SECRETANSWER")
	work("and this")
	if got := q.lastReport(lead, id); strings.Contains(got, "SECRET") || !strings.Contains(got, "The user wrote in this session") {
		t.Errorf("%s", got)
	}
}

// ---- Many orders ----

// wordPlay is one made-up order of what can happen in a thread. The test keeps itself of whom each word is.
type wordPlay struct {
	*tide
	rnd      *rand.Rand
	boss, id string
	other    string
	n        int
	owner    map[string][]string // of each word: the messages that it can be about, and what else
	ends     map[string][]string // by reply: the last word of its turn and what went wrong, each time that it ended
	plain    map[string]bool     // by reply: only that was ever in its turn, so it has to be told
	turn     *wordTurn
	texts    map[int64]string // of each reply
	seed     uint64
	cut      []string // whose turn was cut off last, and can go on
	limit    []string // whose turns ended on a limit since one ended otherwise
	steps    []string
}

type wordTurn struct {
	owners []string
	last   string
	odd    bool
	behind bool // an older app has the next message too, so another end comes
}

func newWordPlay(t *testing.T, seed uint64) *wordPlay {
	p := &wordPlay{tide: newTide(t), rnd: rand.New(rand.NewPCG(seed, 7)), owner: map[string][]string{}, ends: map[string][]string{}, plain: map[string]bool{}, texts: map[int64]string{}, seed: seed}
	p.boss, p.other = p.gives("", wire.Coordinator, "d"), p.gives("", wire.Coordinator, "d")
	p.id = p.gives(p.boss, "", "c")
	p.pier.ends(p.boss)
	p.turn = &wordTurn{owners: []string{"the first work"}}
	return p
}

// word is a new word that only stands in one place.
func (p *wordPlay) word(of ...string) string {
	p.n++
	w := fmt.Sprintf("WORD%d.", p.n)
	p.owner[w] = slices.Clone(of)
	return w
}

func (p *wordPlay) waiting() []wire.Event {
	return slices.DeleteFunc(p.s.store.Pending(p.id), func(ev wire.Event) bool { return ev.Kind != wire.User })
}

// who names a message: a reply by itself, and others by what they are.
func who(ev wire.Event) string {
	switch {
	case ev.Reply():
		return "reply " + strconv.FormatInt(ev.Seq, 10)
	case ev.From != "":
		return "work " + strconv.FormatInt(ev.Seq, 10)
	}
	return "typed " + strconv.FormatInt(ev.Seq, 10)
}

// anyWhy says that it does not matter what the page says of what went wrong.
const anyWhy = "any"

func (p *wordPlay) over(good bool, why string) {
	for _, o := range p.turn.owners {
		p.ends[o] = append(p.ends[o], p.turn.last+"|"+why)
		p.plain[o] = good && !p.turn.odd && len(p.turn.owners) == 1 && p.turn.last != "" && len(p.ends[o]) == 1
	}
	if was := p.turn; was.behind { // nobody knows what is of which of the two
		p.turn = &wordTurn{owners: was.owners, odd: true}
	} else {
		p.turn = nil
	}
}

func (p *wordPlay) step() bool {
	turned := wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}
	what := ""
	if x := p.session(p.id); p.turn == nil && x.Limit != nil && len(p.waiting()) == 0 && p.rnd.IntN(3) == 0 { // the account has room again
		p.s.mu.Lock()
		clear(p.s.spent)
		p.s.mu.Unlock()
		if code, _ := p.do("phone", "POST", "/api/sessions/"+p.id+"/go-on", nil); code != http.StatusNoContent {
			return false
		}
		p.steps = append(p.steps, "there is room again")
		return true
	}
	switch r := p.rnd.IntN(43); {
	case r < 6:
		w := p.word("the user")
		if code, _ := p.reply(p.boss, p.id, w); code != http.StatusNoContent {
			return false
		}
		for _, r := range p.s.store.Replies(p.id) {
			if p.texts[r.Seq] == "" {
				p.texts[r.Seq] = w
			}
		}
		what = "a reply"
	case r < 8:
		if code, _ := p.do("phone", "POST", "/api/sessions/"+p.id+"/messages", map[string]string{"text": p.word("the user")}); code != http.StatusNoContent {
			return false
		}
		what = "typed"
	case r < 10 && p.session(p.id).Limit == nil:
		from := []string{p.boss, p.other}[p.rnd.IntN(2)]
		if _, err := p.s.store.Append(p.id, wire.Event{Kind: wire.User, ID: store.NewID(), From: from, By: wire.Coordinator, Text: p.word("the user"), Account: "c", Model: "m"}); err != nil {
			p.t.Fatal(err)
		}
		what = "work"
	case r < 17 && len(p.waiting()) > 0 && (p.turn == nil || p.turn.owners[0] == "itself" && len(p.turn.owners) == 1):
		ev := p.waiting()[0]
		of := []string{who(ev)}
		if ev.Cut != "" {
			of = slices.Clone(p.cut)
			for _, o := range p.limit {
				if !slices.Contains(of, o) {
					of = append(of, o)
				}
			}
			what = "it goes on"
		} else {
			what = "it begins"
		}
		odd := p.turn != nil // the agent was at something of its own
		if odd {
			of = append(of, "itself")
		}
		p.turn = &wordTurn{owners: of, odd: odd || ev.Cut != ""}
		p.happen(p.id, wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true})
	case r < 21 && p.turn != nil:
		w := p.word(p.turn.owners...)
		what, p.turn.last = "it says", w
		// An app from before that does not say that a message waited behind what the agent began by itself.
		p.happen(p.id, wire.Event{Kind: wire.Text, Text: w, Alone: p.seed%2 == 0 && p.turn.owners[0] == "itself" && len(p.waiting()) > 0})
	case r < 22 && p.turn != nil:
		what, p.turn.odd = "of its own", true
		p.happen(p.id, wire.Event{Kind: wire.Text, Text: p.word("itself"), Alone: true})
	case r < 23 && p.turn != nil && len(p.waiting()) > 0 && p.waiting()[0].Cut == "":
		ev := p.waiting()[0]
		what, p.turn.odd = "one joins", true
		p.turn.owners = append(p.turn.owners, who(ev))
		p.happen(p.id, wire.Event{Kind: wire.Read, ID: store.CommandID(ev)})
	case r < 24 && len(p.waiting()) > 0 && p.waiting()[0].Cut == "":
		ev := p.waiting()[0]
		no, name := wire.Event{Kind: wire.Done, Text: p.word(who(ev))}, wire.Event{Kind: wire.Got, ID: store.CommandID(ev)}
		if p.turn != nil && p.rnd.IntN(2) == 0 { // between what a turn took and its end, in either order
			end := wire.Event{Kind: wire.Done}
			if p.rnd.IntN(2) == 0 {
				end.Text = p.word(p.turn.owners...)
			}
			p.turn.odd = true
			if what = "one is refused as the turn ends"; p.rnd.IntN(2) == 0 {
				p.happen(p.id, turned, name, end, no)
			} else {
				p.happen(p.id, turned, name, no, end)
			}
			p.over(false, end.Text)
			p.limit = nil
			break
		}
		what = "one is refused"
		if p.turn != nil {
			p.turn.odd = true
		} else { // an end that is no limit: what waited for room is not in what goes on later
			p.limit = nil
		}
		p.happen(p.id, name, no)
	case r < 25 && p.turn == nil && p.session(p.id).State == wire.Idle:
		w := p.word("itself")
		what, p.turn = "it begins by itself", &wordTurn{owners: []string{"itself"}, last: w}
		p.happen(p.id, wire.Event{Kind: wire.Text, Text: w})
	case r < 28 && p.turn != nil:
		if p.rnd.IntN(4) == 0 {
			p.again()
		}
		end := wire.Event{Kind: wire.Done}
		if what = "it ends"; p.rnd.IntN(4) == 0 {
			what, end.Text = "it goes wrong", p.word(p.turn.owners...)
		}
		p.happen(p.id, turned, end)
		p.over(end.Text == "", end.Text)
		p.limit = nil
	case r < 32 && p.turn != nil && p.turn.owners[0] != "itself":
		p.cut = slices.Clone(p.turn.owners)
		if what = "it is cut off"; r >= 29 {
			what = "it reaches a limit"
			p.happen(p.id, turned, wire.Event{Kind: wire.Done, Text: hitLimit})
			p.limit = append(p.limit, p.turn.owners...)
		} else {
			p.happen(p.id, wire.Event{Kind: wire.Text, Text: p.word(p.turn.owners...)})
			p.turn.last = fmt.Sprintf("WORD%d.", p.n)
			p.happen(p.id, wire.Event{Kind: wire.Stopped, Cut: wire.CutOpen, Text: "the computer stopped"})
		}
		if p.turn.behind = p.turn.behind && r >= 29; p.turn.behind { // that one still has to end
			p.limit = nil
		}
		p.over(false, anyWhy)
		if len(p.waiting()) == 0 {
			p.do("phone", "POST", "/api/sessions/"+p.id+"/go-on", nil)
		}
	case r >= 32 && r < 35 && p.turn != nil:
		id := p.word("nobody")
		what = "a step without words"
		p.happen(p.id, wire.Event{Kind: wire.Tool, ID: id, Tool: "Bash", Text: "ls"}, wire.Event{Kind: wire.Result, ID: id, OK: true})
	case r >= 35 && p.turn != nil && !p.turn.behind && p.turn.owners[0] != "itself" && p.seed%2 == 1 && len(p.waiting()) > 0 && p.waiting()[0].Cut == "":
		ev := p.waiting()[0]
		what, p.turn.odd, p.turn.behind = "an older app has one before the turn ends", true, true
		p.turn.owners = append(p.turn.owners, who(ev))
		p.happen(p.id, wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true})
	default:
		return false
	}
	p.steps = append(p.steps, fmt.Sprintf("%s %d", what, p.n))
	return true
}

// checks holds what a page gets to whose words these are. It gives how many answers have words.
func (p *wordPlay) checksPage() (told int) {
	p.t.Helper()
	for _, ev := range p.endMarks(p.boss) {
		m := ev.Told
		of := "reply " + strconv.FormatInt(m.Seq, 10)
		if words := strings.Fields(ev.Text + " " + m.Why); m.Says == wire.SaysAll || m.Says == wire.SaysNothing {
			for _, w := range words {
				if owner, is := p.owner[w]; is && !slices.Equal(owner, []string{of}) {
					p.t.Errorf("the answer to %s has a word of %q", of, owner)
				}
			}
			last := strings.TrimSpace(ev.Text)
			if is := func(e string) bool { return e == last+"|"+m.Why || e == last+"|"+anyWhy }; !slices.ContainsFunc(p.ends[of], is) && !(last == "" && len(p.ends[of]) == 0) {
				p.t.Errorf("the answer to %s is %q with %q, and its turn ended with %q", of, last, m.Why, p.ends[of])
			}
			if ev.Text != "" {
				told++
			}
		} else if ev.Text != "" || m.Why != "" {
			p.t.Errorf("%+v has words: %q", m, ev.Text)
		}
		if p.plain[of] && m.Says != wire.SaysAll && p.session(p.id).Asker != p.other {
			p.t.Errorf("the answer to %s is certain, and not there: %+v", of, m)
		}
	}
	for _, x := range p.leftOut(p.boss, p.id, func(seq int64) string { return p.texts[seq] }, func(seq int64) (list []string) {
		for _, e := range p.ends["reply "+strconv.FormatInt(seq, 10)] {
			if w, _, _ := strings.Cut(e, "|"); w != "" {
				list = append(list, w)
			}
		}
		return list
	}) {
		p.t.Errorf("a page gets what the report leaves out: %s", x)
	}
	return told
}

// wordSeeds are only a few orders, because each writes a lot to the disk.
var wordSeeds = []uint64{1000, 1001, 1003, 1004, 1005, 1007, 1014, 1015, 1021, 1022, 1023, 1027}

// Two replies that both reached a limit go on as one turn. What that says can be about either of them.
func TestOneTurnForTwoReplies(t *testing.T) {
	p := newWordPlay(t, 1)
	limit := []wire.Event{{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, {Kind: wire.Done, Text: hitLimit}}
	begins := func() {
		p.happen(p.id, wire.Event{Kind: wire.Got, ID: store.CommandID(p.waiting()[0]), OK: true})
	}
	p.happen(p.id, wire.Event{Kind: wire.Done})
	for _, text := range []string{"make it red", "and the door?"} {
		if code, why := p.reply(p.boss, p.id, text); code != http.StatusNoContent {
			t.Fatal(code, why)
		}
	}
	for range 2 {
		begins()
		p.happen(p.id, limit...)
	}
	p.s.mu.Lock()
	clear(p.s.spent)
	p.s.mu.Unlock()
	if code, why := p.do("phone", "POST", "/api/sessions/"+p.id+"/go-on", nil); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	begins()
	p.happen(p.id, wire.Event{Kind: wire.Text, Text: "it is open"}, limit[0], wire.Event{Kind: wire.Done})
	marks := p.endMarks(p.boss)
	if len(marks) != 2 {
		t.Fatalf("%d marks", len(marks))
	}
	for _, ev := range marks {
		if ev.Told.Says != wire.SaysUnsure || ev.Text != "" {
			t.Errorf("%+v %q", ev.Told, ev.Text)
		}
	}
}

// Whatever comes in whatever order: under a reply stands its own answer, or that it is not certain. Who
// changes what is certain plays many more, with WORD_SEEDS as in 1000-2000.
func TestWhoseWordsAnAnswerHas(t *testing.T) {
	seeds := wordSeeds
	if a, b, is := strings.Cut(os.Getenv("WORD_SEEDS"), "-"); is {
		from, _ := strconv.Atoi(a)
		to, _ := strconv.Atoi(b)
		for seeds = nil; from < to; from++ {
			seeds = append(seeds, uint64(from))
		}
	}
	const parts = 8
	sum := make([]int, parts)
	t.Run("all", func(t *testing.T) {
		for part := range parts {
			t.Run(fmt.Sprint(part), func(t *testing.T) {
				t.Parallel()
				for i := part; i < len(seeds) && !t.Failed(); i += parts {
					p := newWordPlay(t, seeds[i])
					for n, vain := 0, 0; n < 60 && !t.Failed(); {
						if vain++; vain > 400 {
							code, why := p.do("phone", "POST", "/api/sessions/"+p.id+"/go-on", nil)
							t.Fatalf("nothing more can happen: go on gives %d %s, turn %+v, waits %d, limit %+v", code, why, p.turn, len(p.waiting()), p.session(p.id).Limit)
						}
						if p.step() {
							vain = 0
							if n++; n%20 == 0 {
								sum[part] += p.checksPage()
							}
						}
					}
					if t.Failed() {
						t.Logf("seed %d: %s", seeds[i], strings.Join(p.steps, " | "))
					}
				}
			})
		}
	})
	all := 0
	for _, n := range sum {
		all += n
	}
	if t.Logf("%d answers", all); all < len(seeds) {
		t.Error("too few answers to say anything, so take other seeds")
	}
}
