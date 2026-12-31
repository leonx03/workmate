package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// quiet is a pier where the test turns the clock, and a page that is open.
type quiet struct {
	*pier
	boss string // a coordinator
	at   time.Time
	page *watcher
	n    int
}

const tenMinutes = 10 * time.Minute

func newQuiet(t *testing.T) *quiet {
	t.Helper()
	q := &quiet{pier: newPier(t), at: time.Now(), page: &watcher{out: make(chan []byte, 4096), stop: make(chan struct{})}}
	q.s.nobody.now = func() time.Time { return q.at }
	q.l.hello.Nobody, q.l.hello.Keeps = true, true
	q.s.watchers[q.page] = true
	q.boss = q.begin("", wire.Coordinator, "/w", "c")
	return q
}

// asks lets a session ask something, and gives the name of the question.
func (q *quiet) asks(id, text string) string {
	q.t.Helper()
	q.n++
	ask := "q" + string(rune('a'+q.n%26)) + string(rune('a'+q.n/26))
	q.happen(id, wire.Event{Kind: wire.Ask, ID: ask, Tool: "Bash", Text: text})
	return ask
}

func (q *quiet) later(by time.Duration) {
	q.at = q.at.Add(by)
	q.s.lookNobody()
}

// answers gives the answers that a link got since the last time.
func answers(l *link) (list []wire.Command) {
	for len(l.out) > 0 {
		if c := <-l.out; c.Type == wire.Answer || c.Type == wire.FarAnswer {
			list = append(list, c)
		}
	}
	return list
}

// left holds a question to whether it was refused now, and by nobody.
func (q *quiet) left(what, id, ask string, want bool) {
	q.t.Helper()
	got := answers(q.l)
	is := !want
	if want {
		is = len(got) == 1 && got[0].Session == id && got[0].ID == ask && got[0].Nobody && !got[0].OK && got[0].Keep == ""
	} else {
		is = len(got) == 0
	}
	if open := q.s.store.Asked(id, ask).ID != ""; !is || open == want || q.s.store.WasLeft(id, ask) != want {
		q.t.Errorf("%s: open %v, the app got %+v", what, open, got)
	}
}

// row is what the page has of a session last.
func (q *quiet) rows(id string) (list []wire.Session) {
	for len(q.page.out) > 0 {
		text, ok := strings.CutPrefix(string(<-q.page.out), "event: session\ndata: ")
		var x wire.Session
		if ok && json.Unmarshal([]byte(text), &x) == nil && x.ID == id {
			list = append(list, x)
		}
	}
	return list
}

func TestNobodyAnswersALedSession(t *testing.T) {
	for _, x := range []struct {
		what       string
		begin      func(q *quiet) string
		supervised bool
	}{
		{"of a coordinator", func(q *quiet) string { return q.begin(q.boss, "", "/w", "c") }, true},
		{"a lead of a coordinator", func(q *quiet) string { return q.begin(q.boss, wire.Lead, "/w", "c") }, true},
		{"of a lead of the owner", func(q *quiet) string { return q.begin(q.begin("", wire.Lead, "/w", "c"), "", "/w", "c") }, true},
		{"of the owner", func(q *quiet) string { return q.begin("", "", "/w", "c") }, false},
		{"a coordinator", func(q *quiet) string { return q.boss }, false},
		{"a lead of the owner", func(q *quiet) string { return q.begin("", wire.Lead, "/w", "c") }, false},
		{"of the owner, with a message of a coordinator", func(q *quiet) string {
			id := q.begin("", "", "/w", "c")
			q.s.store.Append(id, wire.Event{Kind: wire.User, ID: "m", Text: "do", From: q.boss, By: wire.Coordinator})
			return id
		}, false},
		{"with an older app", func(q *quiet) string {
			q.l.hello.Nobody = false
			return q.begin(q.boss, "", "/w", "c")
		}, false},
	} {
		q := newQuiet(t)
		id := x.begin(q)
		q.rows(id)
		ask := q.asks(id, "make it")
		rows := q.rows(id)
		if last := rows[len(rows)-1]; last.Need == nil || last.Need.Kind != wire.NeedAsk || (last.Until[ask] == q.at.Add(tenMinutes).UnixMilli()) != x.supervised || (len(last.Until) > 0) != x.supervised {
			t.Errorf("%s: the page has %+v", x.what, last)
		}
		answers(q.l)
		q.later(tenMinutes - time.Second)
		q.left(x.what+", just before", id, ask, false)
		if !x.supervised {
			q.later(24 * time.Hour)
			q.left(x.what+", after a day", id, ask, false)
			continue
		}
		q.later(time.Second)
		q.left(x.what, id, ask, true)
		rows = q.rows(id)
		if last := rows[len(rows)-1]; last.State != wire.Running || last.Need != nil || last.LeftOut != 1 || last.Until != nil {
			t.Errorf("%s: the page has %+v", x.what, last)
		}
		q.later(tenMinutes)
		if got := answers(q.l); len(got) > 0 {
			t.Errorf("%s: told again: %+v", x.what, got)
		}
	}
}

// From the moment that a person writes there it waits, and it is led again with new work.
func TestNobodyLeadsWhatAPersonWroteIn(t *testing.T) {
	q := newQuiet(t)
	id := q.begin(q.boss, "", "/w", "c")
	ask := q.asks(id, "make it")
	q.later(tenMinutes - time.Second)
	q.write(id, "wait for me")
	answers(q.l)
	q.later(24 * time.Hour)
	q.left("after a message of a person", id, ask, false)
	evs, err := q.s.store.Append(id, wire.Event{Kind: wire.User, ID: "more", Text: "go on", From: q.boss, By: wire.Coordinator})
	if err != nil {
		t.Fatal(err)
	}
	q.s.pushEvents(id, evs)
	q.later(tenMinutes - time.Second)
	q.left("led again, just before", id, ask, false)
	q.later(time.Second)
	q.left("led again", id, ask, true)

	// An answer alone does not change who leads it.
	ask = q.asks(id, "make more")
	q.must("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask, "ok": true})
	ask = q.asks(id, "make most")
	answers(q.l)
	q.later(tenMinutes)
	q.left("after an answer", id, ask, true)
}

// What Workmate tells a lead by itself is no new work. So one in which a person wrote
// waits on through all of it, and one in which nobody wrote stays led.
func TestNobodySupervisesALeadByAReport(t *testing.T) {
	for what, message := range map[string]func(man, kid string) wire.Event{
		"a report of its session": func(_, kid string) wire.Event { return wire.Event{From: kid, About: 2} },
		"a report with failed checks": func(_, kid string) wire.Event {
			return wire.Event{From: kid, About: 2, Faults: []wire.Fault{{Repo: "me/shop", Number: 1, Commit: "c1"}}}
		},
		"failed checks": func(_, kid string) wire.Event {
			return wire.Event{From: kid, Faults: []wire.Fault{{Repo: "me/shop", Number: 1, Commit: "c1"}}}
		},
		"the end of a merge":            func(_, kid string) wire.Event { return wire.Event{From: kid, Lands: []string{"x"}} },
		"the end of a merge of its own": func(man, _ string) wire.Event { return wire.Event{From: man, Lands: []string{"x"}} },
		"another word of Workmate":      func(_, kid string) wire.Event { return wire.Event{From: kid} },
		"a word about what it asked":    func(man, _ string) wire.Event { return wire.Event{From: man} },
		"an update":                     func(_, _ string) wire.Event { return wire.Event{Cut: wire.CutUpdate} },
	} {
		for _, wrote := range []bool{true, false} {
			q := newQuiet(t)
			man := q.begin(q.boss, wire.Lead, "/w", "c")
			kid := q.begin(man, "", "/w", "c")
			say := func(ev wire.Event) {
				t.Helper()
				ev.Kind, ev.ID, ev.Text = wire.User, store.NewID(), "a message"
				evs, err := q.s.store.Append(man, ev)
				if err != nil {
					t.Fatal(err)
				}
				q.s.pushEvents(man, evs)
			}
			is := func(when, ask string, left bool) {
				t.Helper()
				if q.s.store.WasLeft(man, ask) != left || (q.s.store.Asked(man, ask).ID == "") != left {
					t.Errorf("%s, a person wrote: %v, %s: left out: %v", what, wrote, when, !left)
				}
			}
			ask := q.asks(man, "make it")
			if wrote {
				q.write(man, "wait for me")
			}
			ev := message(man, kid)
			ev.By = wire.Self
			say(ev)
			if !wrote {
				q.again() // the same from disk
				q.later(0)
				q.later(tenMinutes)
				is("after it", ask, true)
				continue
			}
			later := q.asks(man, "make more")
			for _, when := range []string{"after it", "read from disk again"} {
				q.later(0)
				q.later(24 * time.Hour)
				is(when, ask, false)
				is(when+", asked later", later, false)
				if until := q.s.until(q.session(man)); until != nil {
					t.Errorf("%s, %s: the page has a time: %v", what, when, until)
				}
				q.again()
			}
			say(wire.Event{From: q.boss, By: wire.Coordinator})
			q.later(0)
			q.later(tenMinutes - time.Second)
			is("just before the end with new work", ask, false)
			q.later(time.Second)
			is("with new work", ask, true)
			is("with new work, asked later", later, true)
		}
	}
}

// While a computer is off or an update goes on the time stands still, and then all of
// it begins anew. So it does after a start of the server.
func TestNobodyIsBlamedForAnUpdate(t *testing.T) {
	q := newQuiet(t)
	id := q.begin(q.boss, "", "/w", "c")
	sets := func(phase string) {
		q.s.updates.mu.Lock()
		q.s.updates.now = update{ID: "u-" + phase, Computer: q.pc, Phase: phase}
		q.s.updates.mu.Unlock()
	}
	for _, x := range []struct {
		what       string
		stop, goOn func()
	}{
		{"the computer is off", q.off, q.on},
		{"it linked anew", func() {}, func() { q.l = &link{id: q.l.id, hello: q.l.hello, out: q.l.out, stop: q.l.stop}; q.on() }},
		{"an update", func() { sets(wire.UpdateGathering) }, func() { sets(wire.UpdateOff) }},
		{"it is held", func() { sets(wire.UpdateHolding) }, func() { sets(wire.UpdateOff) }},
		{"a start of the server", func() {}, func() { q.s.nobody.all = map[string]map[string]wait{}; q.again() }},
	} {
		ask := q.asks(id, x.what)
		answers(q.l)
		q.later(tenMinutes - time.Second)
		x.stop()
		if x.what == "the computer is off" || strings.HasPrefix(x.what, "an update") || x.what == "it is held" {
			q.later(24 * time.Hour)
			q.left(x.what, id, ask, false)
			if until := q.s.until(q.session(id)); until != nil {
				t.Errorf("%s: the time goes on: %v", x.what, until)
			}
		}
		x.goOn()
		q.later(0)
		q.later(tenMinutes - time.Second)
		q.left(x.what+", after it", id, ask, false)
		q.later(time.Second)
		q.left(x.what+", all of the time after it", id, ask, true)
		q.s.store.Append(id, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "go on", From: q.boss}) // begins the three anew
	}

	// A turn that was parked with its question: the answer goes on with it, and says
	// that nobody gave it.
	q = newQuiet(t)
	id = q.begin(q.boss, "", "/w", "c")
	ask := q.asks(id, "make it")
	q.happen(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{ask}})
	if x := q.session(id); !x.Parked || x.State != wire.Asking {
		t.Fatalf("%+v", x)
	}
	answers(q.l)
	q.later(0)
	q.later(tenMinutes)
	for _, c := range answers(q.l) { // once more with the turn that goes on, as each answer
		if c.ID != ask || !c.Nobody || c.OK {
			t.Errorf("%+v", c)
		}
	}
	if !q.s.store.WasLeft(id, ask) {
		t.Error("it waits on")
	}
	if x := q.session(id); x.Parked {
		t.Error("it does not go on")
	}
	last := wire.Event{}
	for _, ev := range q.s.store.Pending(id) {
		last = ev
	}
	if last.Cut != wire.CutUpdate || !strings.Contains(last.Text, wire.NobodyText) || strings.Contains(last.Text, "The user refused") {
		t.Errorf("it hears %q", last.Text)
	}
}

// Something that a person does on the page moves the end. A page that is only open
// tells nothing, and this can do nothing else.
func TestNobodyLeavesAPersonBehind(t *testing.T) {
	q := newQuiet(t)
	id, other := q.begin(q.boss, "", "/w", "c"), q.begin("", "", "/w", "c")
	here := func(id string) { q.must("phone", "POST", "/api/sessions/"+id+"/here", nil) }
	here(id) // nothing is asked
	ask, free := q.asks(id, "make it"), q.asks(other, "make it")
	answers(q.l)
	for range 5 {
		q.later(tenMinutes - time.Second)
		q.rows(id)
		here(id)
		here(other)
		rows := q.rows(id)
		if len(rows) == 0 || rows[len(rows)-1].Until[ask] != q.at.Add(tenMinutes).UnixMilli() {
			t.Fatalf("the page has %+v", rows)
		}
	}
	q.later(tenMinutes - time.Second)
	q.left("somebody was there", id, ask, false)
	q.later(time.Second)
	q.left("and went away", id, ask, true)
	here(id)
	if q.s.store.Asked(other, free).ID == "" || q.s.store.Asked(id, ask).ID != "" || len(answers(q.l)) > 0 {
		t.Error("being there answers something")
	}
	if code, _ := q.do("phone", "POST", "/api/sessions/nothing/here", nil); code != http.StatusNotFound {
		t.Errorf("no such session: %d", code)
	}
	if code, _ := q.do("stranger", "POST", "/api/sessions/"+id+"/here", nil); code == http.StatusNoContent {
		t.Error("a stranger is there")
	}
}

// In the conversation of a coordinator a person sees what its threads ask. Being there
// moves the time of the thread whose question is in sight, and of no other. An answer
// after the time never counts, however deep the thread is.
func TestNobodyAnswersUnderACoordinator(t *testing.T) {
	q := newQuiet(t)
	man := q.begin(q.boss, wire.Lead, "/w", "c")
	near, deep := q.begin(q.boss, "", "/w", "c"), q.begin(man, "", "/w", "c")
	seen, unseen := q.asks(deep, "make it"), q.asks(near, "make it")
	from := q.at
	until := func() string {
		code, raw := q.do("phone", "GET", "/api/sessions/"+q.boss+"/waiting", nil)
		var got struct{ Asks []waitingAsk }
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &got) != nil {
			t.Fatal(code, raw)
		}
		out := []string{}
		for _, x := range got.Asks {
			out = append(out, x.Event.ID+" after "+time.UnixMilli(x.Until).Sub(time.UnixMilli(from.UnixMilli())).String())
		}
		slices.Sort(out)
		return strings.Join(out, ", ")
	}
	if got, want := until(), seen+" after 10m0s, "+unseen+" after 10m0s"; got != want {
		t.Fatalf("%s, not %s", got, want)
	}
	answers(q.l)
	q.later(9 * time.Minute)
	q.must("phone", "POST", "/api/sessions/"+deep+"/here", nil)
	if got, want := until(), seen+" after 19m0s, "+unseen+" after 10m0s"; got != want {
		t.Errorf("%s, not %s", got, want)
	}
	// Being at the coordinator itself is not being at a question of its threads.
	q.must("phone", "POST", "/api/sessions/"+q.boss+"/here", nil)
	q.later(time.Minute)
	q.left("the one that was not in sight", near, unseen, true)
	if got, want := until(), seen+" after 19m0s"; got != want {
		t.Errorf("%s, not %s", got, want)
	}
	q.later(9 * time.Minute)
	q.left("the one that was", deep, seen, true)
	for id, ask := range map[string]string{near: unseen, deep: seen} {
		for _, ok := range []bool{true, false} {
			if code, text := q.do("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask, "ok": ok}); code != http.StatusConflict || text != wire.LateText {
				t.Errorf("%v after the time: %d %s", ok, code, text)
			}
		}
	}
	if got := answers(q.l); len(got) > 0 || until() != "" {
		t.Errorf("a late answer counts: %+v, and %q waits", got, until())
	}
}

// Asking again gains nothing, and neither do ever new questions. What is refused at
// once never shows as open, so no page sounds.
func TestNobodyIsAskedInVain(t *testing.T) {
	q := newQuiet(t)
	id := q.begin(q.boss, "", "/w", "c")
	waits := func(text string) {
		t.Helper()
		ask := q.asks(id, text)
		answers(q.l)
		q.later(tenMinutes)
		q.left(text, id, ask, true)
	}
	atOnce := func(text string) {
		t.Helper()
		answers(q.l)
		q.rows(id)
		q.left(text+", at once", id, q.asks(id, text), true)
		rows := q.rows(id)
		for _, x := range rows {
			if x.Need != nil || x.State == wire.Asking {
				t.Errorf("%s: the page sounds: %+v", text, x)
			}
		}
		if len(rows) == 0 {
			t.Error("the page does not hear of it")
		}
	}
	waits("one")
	atOnce("one")
	waits("two")
	q.again()
	atOnce("two")
	waits("three")
	atOnce("four")
	if n := q.session(id).LeftOut; n != 6 {
		t.Errorf("%d left out", n)
	}

	// In an update, or with an older app, nothing is refused.
	q.s.updates.now = update{ID: "u", Computer: q.pc, Phase: wire.UpdateGathering}
	answers(q.l)
	q.left("in an update", id, q.asks(id, "four"), false)
	q.s.updates.now = update{}
	q.l.hello.Nobody = false
	q.left("an older app", id, q.asks(id, "four"), false)
	q.l.hello.Nobody = true

	// A person who answers something begins it anew, and so does new work.
	open := q.s.store.Asks(id)
	q.must("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": open[0].ID, "ok": false})
	q.must("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": open[1].ID, "ok": true})
	waits("one")
	q.s.store.Append(id, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "more", From: q.boss})
	waits("one")
}

// Whoever answers first counts. After the refusal a yes gives nothing, and says why.
func TestNobodyAnswersTwice(t *testing.T) {
	q := newQuiet(t)
	id := q.begin(q.boss, "", "/w", "c")
	press := func(ask string, more map[string]any) (int, string) {
		body := map[string]any{"id": ask, "ok": true}
		for k, v := range more {
			body[k] = v
		}
		return q.do("phone", "POST", "/api/sessions/"+id+"/answer", body)
	}
	ask := q.asks(id, "make it")
	q.later(tenMinutes)
	answers(q.l)
	last := q.session(id).Last
	for _, more := range []map[string]any{nil, {"keep": wire.ThisSession}, {"minutes": 10}, {"ok": false}} {
		if code, text := press(ask, more); code != http.StatusConflict || text != wire.LateText {
			t.Errorf("%v: %d %s", more, code, text)
		}
	}
	if got := answers(q.l); len(got) > 0 || q.session(id).Last != last {
		t.Errorf("a late yes does something: %+v", got)
	}
	if q.left("the same after a late yes", id, q.asks(id, "make it"), true); q.session(id).LeftOut != 2 {
		t.Errorf("%+v", q.session(id))
	}

	ask = q.asks(id, "make two")
	if code, text := press(ask, nil); code != http.StatusNoContent {
		t.Fatal(code, text)
	}
	if got := answers(q.l); len(got) != 1 || !got[0].OK || got[0].Nobody {
		t.Errorf("%+v", got)
	}
	q.later(tenMinutes)
	if q.s.leaveOut(id, ask); len(answers(q.l)) > 0 || q.s.store.WasLeft(id, ask) {
		t.Error("it is refused after a yes")
	}

	// In the window of its computer it was approved just before the refusal got there.
	ask = q.asks(id, "make three")
	q.later(tenMinutes)
	q.happen(id, wire.Event{Kind: wire.Answer, ID: ask, OK: true, By: "pc"})
	if q.s.store.WasLeft(id, ask) || q.session(id).LeftOut != 2 {
		t.Errorf("a step that ran is told as left out: %+v", q.session(id))
	}
}

// Nobody answered whether to merge. That is no refusal, so what waits for that pull
// request goes on waiting.
func TestNobodyRefusesAMerge(t *testing.T) {
	q := newQuiet(t)
	other := q.begin("", wire.Coordinator, "/w", "c")
	of := q.begin(other, "", "/w", "c", 7)
	q.ends(of)
	x := q.waits(other, 7)
	man := q.begin(q.boss, wire.Lead, "/w", "c")
	q.happen(man, wire.Event{Kind: wire.Ask, ID: "merge", Tool: "Merge", Text: "me/shop#7"})
	answers(q.l)
	q.later(tenMinutes)
	q.left("a merge", man, "merge", true)
	if land, is := q.s.store.Landing(other, x.ID); !is || land.State != wire.LandWaits {
		t.Errorf("%+v", land)
	}
}

// A question about another computer goes the same way, to that one.
func TestNobodyOnAnotherComputer(t *testing.T) {
	q := newQuiet(t)
	q.do("there", "GET", "/api/me", nil)
	to := &link{out: make(chan wire.Command, 256), stop: make(chan struct{}), heard: time.Now(), hello: wire.Hello{Nobody: true}}
	for _, d := range q.s.Devices() {
		if d.Name == "there" {
			if err := q.s.Approve(d.ID); err != nil {
				t.Fatal(err)
			}
			to.id = d.ID
		}
	}
	q.s.computers[to.id] = to
	id := q.begin(q.boss, "", "/w", "c")
	begin := func(name, text string) (ask string) {
		q.s.fars.mu.Lock()
		if q.s.fars.all == nil {
			q.s.fars.all = map[string]*far{}
		}
		q.s.fars.all[name] = &far{Far: wire.Far{ID: name, Session: id}, from: q.pc, to: to.id, began: time.Now(), done: make(chan struct{})}
		q.s.fars.mu.Unlock()
		q.must("there", "POST", "/api/app/far/"+name+"/step", wire.FarStep{Do: "ask", ID: "1", Tool: "Run", Text: text})
		return "far-" + name + "-1"
	}
	told := func(what, name string, want bool) {
		t.Helper()
		got := answers(to)
		if is := len(got) == 1 && got[0].Type == wire.FarAnswer && got[0].ID == name && got[0].Nobody && !got[0].OK; is != want || !want && len(got) > 0 {
			t.Errorf("%s: %+v", what, got)
		}
		if got := answers(q.l); len(got) > 0 {
			t.Errorf("%s: the other computer hears it too: %+v", what, got)
		}
	}
	begin("one", "ls")
	q.later(tenMinutes - time.Second)
	told("just before", "one", false)
	q.later(time.Second)
	told("in vain", "one", true)
	if code, _ := q.do("there", "POST", "/api/app/far/one/step", wire.FarStep{Do: "answer", ID: "1", OK: true}); code != http.StatusConflict {
		t.Errorf("a late yes in the window there: %d", code)
	}
	begin("two", "ls")
	told("the same, at once", "two", true)

	ask := begin("three", "pwd")
	q.must("there", "POST", "/api/app/far/three/step", wire.FarStep{Do: "answer", ID: "1", OK: true})
	if q.later(tenMinutes); q.s.store.WasLeft(id, ask) {
		t.Error("it is refused after a yes")
	}
	told("after a yes there", "three", false)

	to.hello.Nobody = false
	begin("four", "whoami")
	q.later(24 * time.Hour)
	told("an older app there", "four", false)
}

// Without a hand on the clock: the server looks by itself as long as something waits,
// also after a start, and rests after that.
func TestNobodyIsWaitedForWithoutEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newQuiet(t)
		q.s.nobody.now = time.Now
		for range 2 {
			id := q.begin(q.boss, "", "/w", "c")
			ask := q.asks(id, "make it")
			answers(q.l)
			time.Sleep(tenMinutes - time.Second)
			q.left("just before", id, ask, false)
			time.Sleep(usualWaits.Look + 2*time.Second)
			q.left("by itself", id, ask, true)
			time.Sleep(time.Minute)
			q.s.nobody.mu.Lock()
			if q.s.nobody.on {
				t.Error("it looks on, for nothing")
			}
			q.s.nobody.mu.Unlock()
		}
		id := q.begin(q.boss, "", "/w", "c")
		ask := q.asks(id, "make it")
		q.s.Close()
		s, err := New(q.s.opt)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.computers[q.pc] = q.l
		answers(q.l)
		time.Sleep(tenMinutes + 2*usualWaits.Look)
		if got := answers(q.l); len(got) != 1 || got[0].ID != ask || !got[0].Nobody {
			t.Errorf("after a start: %+v", got)
		}
		time.Sleep(time.Minute)
	})
}

// After a reply the time of a question goes on as it did, also of one that comes later.
func TestNobodyAnswersAfterAReply(t *testing.T) {
	q := newQuiet(t)
	id := q.begin(q.boss, "", "/w", "c")
	ask := q.asks(id, "one")
	q.later(4 * time.Minute)
	q.replies(q.boss, id, "make it red")
	answers(q.l)
	q.later(6*time.Minute - time.Second)
	q.left("just before", id, ask, false)
	q.later(time.Second)
	q.left("ten minutes after it was asked", id, ask, true)
	ask = q.asks(id, "two")
	q.later(tenMinutes)
	q.left("one after the reply", id, ask, true)

	// A person who typed there stopped the time. The reply gives the thread back, and it begins.
	id = q.begin(q.boss, "", "/w", "c")
	ask = q.asks(id, "one")
	q.write(id, "wait")
	answers(q.l)
	q.later(24 * time.Hour)
	q.left("typed there", id, ask, false)
	q.replies(q.boss, id, "go on")
	answers(q.l)
	q.later(tenMinutes - time.Second)
	q.left("just before", id, ask, false)
	q.later(time.Second)
	q.left("given back", id, ask, true)
}
