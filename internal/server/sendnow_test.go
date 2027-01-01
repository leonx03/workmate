package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
	"github.com/leonx03/workmate/internal/wordtest"
)

// press is what a device asks about messages that wait, by their names.
func (p *pier) press(peer, id, do string, names ...string) (int, string) {
	p.t.Helper()
	return p.do(peer, "POST", "/api/sessions/"+id+"/"+do, map[string]any{"ids": names})
}

// second links one more device of a person.
func (p *pier) second() string {
	p.t.Helper()
	p.do("stranger", "GET", "/api/me", nil)
	for _, d := range p.s.Devices() {
		if d.Waiting {
			if err := p.s.Approve(d.ID); err != nil {
				p.t.Fatal(err)
			}
		}
	}
	return "stranger"
}

// waiting writes messages that the app has and that can join the turn, and gives their names.
func (p *pier) waitingAtTheApp(id string, texts ...string) (names []string) {
	p.t.Helper()
	for _, text := range texts {
		p.write(id, text)
		all := p.messages(id)
		name := all[len(all)-1].ID
		p.happen(id, wire.Event{Kind: wire.Got, ID: wire.Has + wire.User + ":" + name, Cuts: true})
		names = append(names, name)
	}
	drain(p.l)
	return names
}

// holds is a message that the server did not pass on yet.
func (p *pier) holds(id, text string) (name string) {
	p.t.Helper()
	evs, err := p.s.store.Say(id, wire.Event{Kind: wire.User, ID: store.NewID(), Text: text, By: "phone", Account: "c", Model: "m"})
	if err != nil {
		p.t.Fatal(err)
	}
	return evs[0].ID
}

func (p *pier) unread(id string) []wire.Unread {
	list := p.s.allWithNeeds()
	return list[slices.IndexFunc(list, func(x wire.Session) bool { return x.ID == id })].Unread
}

// orders gives what the app was asked about messages since the last time, and all else that it got.
func (p *pier) orders() (list, others []wire.Command) {
	for _, c := range drain(p.l) {
		if c.Type == wire.TakeBack || c.Type == wire.SendNow {
			list = append(list, c)
		} else {
			others = append(others, c)
		}
	}
	return list, others
}

func (p *pier) kinds(id string) (list []string) {
	p.s.store.Walk(id, func(ev wire.Event) { list = append(list, ev.Kind) })
	return list
}

// Two devices press at the same moment. One of them wins, the other one hears that it did not, and
// the app gets one order.
func TestTwoDevicesPressAtTheSameMoment(t *testing.T) {
	p := newPier(t)
	p.lets(true)
	id, other := p.begin("", "", "/w", "c"), p.second()
	won := map[string]int{}
	for i := range 12 {
		name := p.waitingAtTheApp(id, fmt.Sprint("text ", i))[0]
		does := [][2]string{{"phone", "back"}, {other, "now"}}
		if i%3 == 2 {
			does[1][1] = "back"
		}
		codes, wg := make([]int, 2), sync.WaitGroup{}
		for j, x := range does {
			wg.Go(func() { codes[j], _ = p.press(x[0], id, x[1], name) })
		}
		wg.Wait()
		orders, _ := p.orders()
		if len(orders) != 1 || !slices.Equal(orders[0].Only, []string{wire.User + ":" + name}) {
			t.Fatalf("the app gets %+v", orders)
		}
		if slices.Sort(codes); !slices.Equal(codes, []int{http.StatusAccepted, http.StatusConflict}) {
			t.Errorf("round %d: %v", i, codes)
		}
		won[orders[0].Type]++
		p.happen(id, wire.Event{Kind: wire.Got, ID: orders[0].Type + ":" + orders[0].ID, OK: true})
		if orders[0].Type == wire.SendNow {
			p.happen(id, wire.Event{Kind: wire.Read, ID: wire.User + ":" + name})
		}
		if left := p.unread(id); len(left) != 0 {
			t.Errorf("round %d: %+v still waits", i, left)
		}
		for _, do := range []string{"back", "now"} { // and now it is too late
			if code, why := p.press(other, id, do, name); code != http.StatusConflict || why == "" {
				t.Errorf("a late %s: %d %s", do, code, why)
			}
		}
	}
	if orders, others := p.orders(); len(orders)+len(others) != 0 {
		t.Errorf("a late press sends %+v %+v", orders, others)
	}
	t.Logf("who won: %v", won)
}

// The same Send now twice is one, and says so to who pressed.
func TestADoublePressIsOne(t *testing.T) {
	p := newPier(t)
	p.lets(true)
	id := p.begin("", "", "/w", "c")
	names := p.waitingAtTheApp(id, "one", "two")
	for range 3 {
		if code, why := p.press("phone", id, "now", names...); code != http.StatusAccepted {
			t.Errorf("%d %s", code, why)
		}
	}
	orders, _ := p.orders()
	if len(orders) != 1 || len(orders[0].Only) != 2 {
		t.Errorf("%+v", orders)
	}
	if n := len(slices.DeleteFunc(p.kinds(id), func(k string) bool { return k != wire.SendNow })); n != 1 {
		t.Errorf("%d times in the log", n)
	}
	for _, ids := range []any{nil, []string{}, slices.Repeat([]string{"x"}, mostNamed+1)} {
		if code, _ := p.do("phone", "POST", "/api/sessions/"+id+"/now", map[string]any{"ids": ids}); code != http.StatusBadRequest {
			t.Errorf("without a good list: %d", code)
		}
	}
}

// What never left the server is back at once and the app hears nothing of it, now and later. Nobody
// gets its words any more.
func TestTakenBackBeforeItLeft(t *testing.T) {
	p := newPier(t)
	p.lets(true)
	id := p.begin("", "", "/w", "c")
	drain(p.l)
	name := p.holds(id, "SECRET")
	p.holds(id, "the other one")
	if code, why := p.press("phone", id, "now", name); code != http.StatusConflict {
		t.Errorf("Send now of what did not leave: %d %s", code, why)
	}
	if code, why := p.press("phone", id, "back", name); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	p.s.deliverAgain(id)
	p.s.passOrders(id)
	if orders, others := p.orders(); len(orders) != 0 || len(others) != 1 || others[0].Text != "the other one" || strings.Contains(others[0].History, "SECRET") {
		t.Errorf("the app gets %+v %+v", orders, others)
	}
	_, raw := p.do("phone", "GET", "/api/sessions/"+id+"/events", nil)
	if strings.Contains(raw, "SECRET") || !strings.Contains(raw, `"kind":"back","id":"`+name+`"`) {
		t.Error(raw)
	}
}

// A person may press both, on a phone or in the window of a computer that no session uses. An agent,
// a session and an app may not, and an older app is not asked.
func TestWhoMayPress(t *testing.T) {
	p := newPier(t)
	p.lets(true)
	id := p.begin("", "", "/w", "c")
	names := p.waitingAtTheApp(id, "one", "two", "three", "four")
	last := p.session(id).Last
	name := wire.User + ":" + names[0]

	for _, do := range []string{"back", "now"} {
		// A browser on a computer that runs agents.
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"ids":["`+names[0]+`"]}`))
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		p.s.pressWaiting(w, r, caller{id: "x", name: "browser"}, do == "now")
		if w.Code != http.StatusForbidden {
			t.Errorf("%s in a browser there: %d", do, w.Code)
		}
		// The line of the app has no such thing, nor have the tools of a coordinator.
		if code, _ := p.do("pc", "POST", "/api/app/"+do, map[string]any{"session": id, "ids": names}); code < 400 {
			t.Errorf("%s from an app: %d", do, code)
		}
		if code, _ := p.do("pc", "POST", "/api/app/lead", map[string]any{"session": id, "do": do, "to": id, "ids": names}); code == http.StatusNoContent || p.session(id).Last != last {
			t.Errorf("%s from a session: %d", do, code)
		}
	}
	// What an app says of it by itself counts for nothing.
	p.happen(id, wire.Event{Kind: wire.SendNow, Order: "x", Names: []string{name}, By: "phone"}, wire.Event{Kind: wire.Past, ID: name})
	if p.session(id).Last != last {
		t.Error("an app wrote a Send now")
	}
	p.happen(id, wire.Event{Kind: wire.TakeBack, ID: name, OK: true, By: "phone"}, wire.Event{Kind: wire.TakeBack, ID: name, Order: "x"}, wire.Event{Kind: wire.Got, ID: "back:x", OK: true}, wire.Event{Kind: wire.Got, ID: "now:x", OK: true})
	if list := p.unread(id); len(list) != 4 || !list[0].Back || !list[0].Now {
		t.Errorf("an app took it back: %+v", list)
	}

	p.s.setDesk(p.pc, id, wire.Desktop{Program: "x", State: wire.DeskLive})
	if code, _ := p.press("pc", id, "now", names[0]); !p.s.desks.usedOn(p.pc) || code != http.StatusForbidden {
		t.Errorf("in the window while a session uses the desktop: %d", code)
	}
	p.s.setDesk(p.pc, id, wire.Desktop{})
	drain(p.l)
	for i, x := range [][2]string{{"phone", "now"}, {"phone", "back"}, {"pc", "now"}, {"pc", "back"}} {
		if code, why := p.press(x[0], id, x[1], names[i]); code != http.StatusAccepted {
			t.Errorf("%s from %s: %d %s", x[1], x[0], code, why)
		}
	}
	if orders, _ := p.orders(); len(orders) != 4 {
		t.Errorf("%+v", orders)
	}
}

// Without the word of the app that it lets messages join, both are refused with a reason, and it is
// asked nothing.
func TestAnOlderAppIsNotAsked(t *testing.T) {
	p := newPier(t)
	id := p.begin("", "", "/w", "c")
	p.write(id, "one")
	name, last := p.messages(id)[1].ID, p.session(id).Last
	drain(p.l)
	for _, do := range []string{"back", "now"} {
		if code, why := p.press("phone", id, do, name); code != http.StatusConflict || !strings.Contains(why, "older") {
			t.Errorf("%s: %d %s", do, code, why)
		}
	}
	p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
	if orders, others := p.orders(); len(orders) != 0 || len(others) != 1 || others[0].Type != "stop" {
		t.Errorf("it gets %+v %+v", orders, others)
	}
	// Its Stop is of the turn: the message after it still has a turn of its own, as before.
	p.happen(id, wire.Event{Kind: wire.Done})
	if x := p.session(id); x.State != wire.Running || len(p.s.store.Pending(id)) != 1 || slices.Contains(p.kinds(id)[last:], wire.TakeBack) {
		t.Errorf("%s, and %q", x.State, p.kinds(id))
	}
}

// Send now is about what waits, and about nothing else: a question stays open without an answer, and
// the turn is not stopped.
func TestSendNowAnswersNothingAndStopsNothing(t *testing.T) {
	p := newPier(t)
	p.lets(true)
	id := p.begin("", "", "/w", "c")
	p.happen(id, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "x"}, wire.Event{Kind: wire.Ask, ID: "sub", Tool: "Bash", Text: "y", Parent: "helper"})
	name := p.waitingAtTheApp(id, "one")[0]
	if code, why := p.press("phone", id, "now", name); code != http.StatusAccepted {
		t.Fatal(code, why)
	}
	orders, others := p.orders()
	if len(orders) != 1 || len(others) != 0 {
		t.Errorf("the app gets %+v %+v", orders, others)
	}
	p.happen(id, wire.Event{Kind: wire.Got, ID: "now:" + orders[0].ID, OK: true})
	if x := p.session(id); x.State != wire.Asking || p.s.store.Asked(id, "q").ID == "" || slices.Contains(p.kinds(id), wire.Halt) || slices.Contains(p.kinds(id), wire.Answer) {
		t.Errorf("%s %q", x.State, p.kinds(id))
	}
	// The app withdraws it, so nobody can say yes any more.
	p.happen(id, wire.Event{Kind: wire.Answer, ID: "q", By: "cancelled"}, wire.Event{Kind: wire.Read, ID: wire.User + ":" + name})
	if code, _ := p.do("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "q", "ok": true}); code != http.StatusConflict {
		t.Errorf("a yes to a question that is gone: %d", code)
	}
	// That of the subagent is still open, also over the end of the turn, and has an answer.
	p.happen(id, wire.Event{Kind: wire.Done, Asks: []string{"sub"}})
	if x := p.session(id); x.State != wire.Asking {
		t.Errorf("after the end: %s", x.State)
	}
	drain(p.l)
	p.must("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "sub", "ok": true})
	if _, others := p.orders(); len(others) != 1 || others[0].Type != wire.Answer || others[0].ID != "sub" || !others[0].OK {
		t.Errorf("the app hears %+v", others)
	}
	if x := p.session(id); x.State != wire.Idle {
		t.Errorf("answered, and it is %s", x.State)
	}
}

// Who leads a session hears that it ended once nothing is left there, and once: after the answer to
// a question that stayed, and after the last message was taken back.
func TestTheEndIsToldOnceNothingIsLeft(t *testing.T) {
	for _, how := range []string{"a question", "a message"} {
		p := newPier(t)
		p.lets(true)
		boss := p.begin("", wire.Coordinator, "/w", "c")
		kid := p.begin(boss, wire.Lead, "/w", "c") // a person who writes there does not take it over
		p.ends(boss)
		p.happen(kid, wire.Event{Kind: wire.Text, Text: "The work is done."})
		before := len(p.reports(boss, kid))
		if how == "a question" {
			p.happen(kid, wire.Event{Kind: wire.Ask, ID: "sub", Tool: "Bash", Text: "y", Parent: "helper"}, wire.Event{Kind: wire.Done, Asks: []string{"sub"}})
		} else {
			name := p.waitingAtTheApp(kid, "one")[0]
			p.press("phone", kid, "back", name)
			p.happen(kid, wire.Event{Kind: wire.Done})
		}
		if n := len(p.reports(boss, kid)); n != before {
			t.Errorf("%s: told too early", how)
		}
		if how == "a question" {
			p.must("phone", "POST", "/api/sessions/"+kid+"/answer", map[string]any{"id": "sub"})
		} else {
			orders, _ := p.orders()
			p.happen(kid, wire.Event{Kind: wire.Got, ID: "back:" + orders[len(orders)-1].ID, OK: true})
		}
		if x, n := p.session(kid), len(p.reports(boss, kid)); busy(x) || n != before+1 {
			t.Errorf("%s: %s, and %d reports", how, x.State, n-before)
		}
	}
}

// After a Stop the model gets nothing of what waited, whether Send now was pressed before it, at the
// same moment or after it.
func TestAStopWinsOverSendNow(t *testing.T) {
	for _, order := range []string{"now, stop", "stop, now", "together", "back, stop"} {
		p := newPier(t)
		p.lets(true)
		id := p.begin("", "", "/w", "c")
		names := p.waitingAtTheApp(id, "one", "two")
		p.holds(id, "three")
		stop := func() { p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil) }
		now := func() int { code, _ := p.press("phone", id, "now", names[0]); return code }
		switch order {
		case "now, stop":
			now()
			stop()
		case "stop, now":
			stop()
			if code := now(); code != http.StatusConflict {
				t.Errorf("Send now after a Stop: %d", code)
			}
		case "back, stop":
			p.press("phone", id, "back", names[0])
			stop()
		default:
			wg := sync.WaitGroup{}
			wg.Go(stop)
			wg.Go(func() { now() })
			wg.Wait()
		}
		_, others := p.orders()
		if len(others) == 0 || others[len(others)-1].Type != "stop" || !slices.Contains(others[len(others)-1].Only, wire.User+":"+names[0]) || !slices.Contains(others[len(others)-1].Only, wire.User+":"+names[1]) {
			t.Errorf("%s: the app gets %+v", order, others)
		}
		if list := p.unread(id); len(list) != 0 {
			t.Errorf("%s: %+v waits", order, list)
		}
		// A new link asks for no Send now, and gives none of them again.
		p.s.deliverAgain(id)
		p.s.passOrders(id)
		orders, others := p.orders()
		if len(others) != 0 || slices.ContainsFunc(orders, func(c wire.Command) bool { return c.Type == wire.SendNow }) {
			t.Errorf("%s, a new link: %+v %+v", order, orders, others)
		}
		for _, name := range names {
			p.happen(id, wire.Event{Kind: wire.TakeBack, ID: wire.User + ":" + name})
		}
		if x := p.session(id); x.State != wire.Running {
			t.Errorf("%s: the turn ended before its end: %s", order, x.State)
		}
		p.happen(id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, wire.Event{Kind: wire.Done})
		p.s.deliverAgain(id)
		if x := p.session(id); busy(x) || len(p.s.store.Pending(id)) != 0 || len(x.Undone) != 4 {
			t.Errorf("%s: %s, %+v can be sent again", order, x.State, x.Undone)
		}
		if _, others := p.orders(); len(others) != 0 {
			t.Errorf("%s: after the end the app gets %+v", order, others)
		}
	}
}

// A message that was written to a parked session with a question open is held back. A Stop there ends
// that too, for an older app as well.
func TestAStopOfAParkedSession(t *testing.T) {
	for _, joins := range []bool{false, true} {
		p := newTide(t)
		p.lets(joins)
		id := p.works("c", false)
		p.updating(nil)
		p.happen(id, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "x"}, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{"q"}})
		p.write(id, "and this")
		p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
		if x := p.session(id); busy(x) || len(p.s.store.Pending(id)) != 0 {
			t.Errorf("joins %v: %s, and %+v waits", joins, x.State, p.s.store.Pending(id))
		}
		p.updated()
		p.s.deliverAll(p.pc)
		if got := p.got(); len(got) != 0 {
			t.Errorf("joins %v: the app gets %+v", joins, got)
		}
	}
}

// During an update nothing is sent now. What the server holds can be taken back.
func TestAPressDuringAnUpdate(t *testing.T) {
	p := newTide(t)
	p.lets(true)
	id := p.works("c", false)
	p.updating(nil)
	p.write(id, "and this")
	name := p.messages(id)[1].ID
	if code, why := p.press("phone", id, "now", name); code != http.StatusConflict || !strings.Contains(why, "updated") {
		t.Errorf("%d %s", code, why)
	}
	if code, why := p.press("phone", id, "back", name); code != http.StatusNoContent {
		t.Errorf("%d %s", code, why)
	}
}

// A page that is open hears that an update begins to hold the computer, and that it lets go in vain:
// why a message waits, and whether Send now can do something, comes with the row.
func TestThePagesHearThatAnUpdateHoldsWhatWaits(t *testing.T) {
	q := newQuiet(t)
	q.lets(true)
	id := q.begin("", "", "/w", "c")
	q.waitingAtTheApp(id, "one")
	q.s.updates.mu.Lock()
	q.s.updates.now = update{ID: "u", Computer: q.pc, Run: "r1", Phase: wire.UpdateGathering}
	q.s.updates.mu.Unlock()
	for _, x := range []struct{ phase, why string }{{wire.UpdateHolding, wire.UnreadUpdate}, {wire.UpdateHolding, "none"}, {wire.UpdateGathering, ""}, {wire.UpdateGathering, "none"}, {wire.UpdateParked, wire.UnreadUpdate}} {
		drainPage(q)
		if code, text := q.do("pc", "POST", "/api/app/pause", wire.Paused{ID: "u", Run: "r1", Phase: x.phase}); code != http.StatusOK {
			t.Fatal(code, text)
		}
		var rows []wire.Session
		for _, part := range strings.Split(drainPage(q), "\n\n") {
			if data, is := strings.CutPrefix(part, "event: session\ndata: "); is {
				var row wire.Session
				if err := json.Unmarshal([]byte(data), &row); err != nil {
					t.Fatal(err)
				}
				rows = append(rows, row)
			}
		}
		if x.why == "none" {
			if len(rows) != 0 {
				t.Errorf("%s again: %d rows, though nothing changed", x.phase, len(rows))
			}
			continue
		}
		if len(rows) == 0 { // of the coordinator, where nothing waits, none has to come
			t.Errorf("%s: no row", x.phase)
			continue
		}
		last := rows[len(rows)-1]
		if last.ID != id || len(last.Unread) != 1 || last.Unread[0].Why != x.why || last.Unread[0].Now != (x.why == "") || !last.Unread[0].Back {
			t.Errorf("%s: %+v", x.phase, last)
		}
	}
}

// Until the app answered, the row says that somebody pressed, and after a moment that it did not
// arrive, also after a new start of the server. The page gets no order and no name of who pressed.
func TestAnOrderIsLateUntilTheAppAnswers(t *testing.T) {
	soonLate(t)
	p := newTide(t)
	p.lets(true)
	id := p.works("c", false)
	names := p.waitingAtTheApp(id, "one", "two")
	hearsIn *= 25 // the look comes before that
	p.press("phone", id, "back", names[0])
	p.press("phone", id, "now", names[1])
	is := func(late bool) bool {
		list := p.unread(id)
		return len(list) == 2 && list[0].Taking && !list[0].Back && list[1].Sending && !list[1].Now && list[0].Late == late && list[1].Late == late
	}
	if !is(false) {
		t.Errorf("%+v", p.unread(id))
	}
	p.until("it is late", func() bool { return is(true) })
	orders, _ := p.orders()
	p.restart()
	p.lets(true)
	p.s.mu.Lock()
	p.s.computers[p.pc] = p.l
	p.s.mu.Unlock()
	if !is(true) {
		t.Errorf("after a new start: %+v", p.unread(id))
	}
	for i, c := range orders {
		p.happen(id, wire.Event{Kind: wire.Got, ID: c.Type + ":" + c.ID, OK: i == 1}) // the first one was too late
	}
	if list := p.unread(id); len(list) != 2 || list[0].Taking || list[0].Late || !list[0].Back || !list[1].Sending || list[1].Late {
		t.Errorf("answered: %+v", list)
	}
	_, raw := p.do("phone", "GET", "/api/sessions/"+id+"/events", nil)
	if strings.Contains(raw, orders[0].ID) || strings.Contains(raw, orders[1].ID) || strings.Contains(raw, `"kind":"now"`) || strings.Count(raw, `"kind":"back"`) != 1 || !strings.Contains(raw, `"why":"late"`) {
		t.Error(raw)
	}
}

// ---- Over a real link ----

// order gives the next order that comes over the link, or nothing if this message comes first.
func (r *rider) order(before string) *wire.Command {
	r.t.Helper()
	for {
		c := command(r.t.(*testing.T), r.cmds)
		switch {
		case c.Type == wire.TakeBack || c.Type == wire.SendNow:
			return &c
		case c.Type == wire.User && !r.taken[c.ID]:
			r.taken[c.ID] = true
			r.got = append(r.got, c)
			if before != "" && c.Text == before {
				return nil
			}
		}
	}
}

// The server starts again, or the link breaks, at each point between the press and the answer of
// the app: the order comes until the server has that answer, with the same ID, and not after it.
func TestAnOrderComesUntilTheAppAnswers(t *testing.T) {
	for _, do := range []string{wire.TakeBack, wire.SendNow} {
		for _, stops := range []string{"server", "link"} {
			for _, point := range []string{"pressed", "with the app", "done, and the answer got lost", "answered"} {
				t.Run(do+", "+stops+", "+point, func(t *testing.T) {
					t.Parallel()
					r := newRider(t, true)
					r.writes("text of two")
					two := wire.User + ":" + r.next().ID
					r.tells(wire.Event{Kind: wire.Got, ID: wire.Has + two, Cuts: true})
					breaks := func() {
						if stops == "server" {
							r.serverStops()
						} else {
							r.cut()
						}
					}
					if point == "pressed" { // on a link that is gone
						r.cut()
						r.until("it is off", func() bool { return r.srv.linkOf(r.pc) == nil })
					}
					if code := r.do("phone", "", "POST", "/api/sessions/"+r.id+"/"+do, map[string]any{"ids": []string{strings.TrimPrefix(two, "user:")}}); code != http.StatusAccepted {
						t.Fatal(code)
					}
					done := map[string]int{} // what the app did, by the order
					answer := func(c *wire.Command, heard bool) {
						if done[c.ID] == 0 { // once for each ID
							done[c.ID]++
						}
						if heard {
							r.tells(wire.Event{Kind: wire.Got, ID: c.Type + ":" + c.ID, OK: true})
						}
					}
					first := ""
					if point != "pressed" {
						c := r.order("")
						if first = c.ID; !slices.Equal(c.Only, []string{two}) {
							t.Errorf("%+v", c)
						}
						if point != "with the app" {
							answer(c, point == "answered")
						}
					}
					breaks()
					r.links()
					if point != "answered" {
						c := r.order("")
						if c.Type != do || first != "" && c.ID != first {
							t.Errorf("it comes as %+v, and was %s", c, first)
						}
						answer(c, true)
					}
					breaks()
					r.links()
					r.writes("text of three")
					if c := r.order("text of three"); c != nil {
						t.Errorf("it comes again: %+v", c)
					}
					if len(done) != 1 || len(r.got) != 3 {
						t.Errorf("the app did %v and got %+v", done, r.got)
					}
					waits := []string{}
					for _, x := range r.row().Unread {
						waits = append(waits, x.ID)
					}
					if want := map[string]int{wire.TakeBack: 1, wire.SendNow: 2}[do]; len(waits) != want {
						t.Errorf("%q wait", waits)
					}
				})
			}
		}
	}
}

// If the app starts again, the server has the message: it takes it back itself, and a Send now goes
// after the message, that the new agent gets once.
func TestAnOrderAndANewStartOfTheApp(t *testing.T) {
	for _, do := range []string{wire.TakeBack, wire.SendNow} {
		r := newRider(t, true)
		r.writes("text of two")
		two := r.next().ID
		r.tells(wire.Event{Kind: wire.Got, ID: wire.Has + wire.User + ":" + two, Cuts: true})
		if code := r.do("phone", "", "POST", "/api/sessions/"+r.id+"/"+do, map[string]any{"ids": []string{two}}); code != http.StatusAccepted {
			t.Fatal(code)
		}
		r.cut()
		r.run, r.n, r.taken, r.got = "second", 0, map[string]bool{}, nil
		r.links()
		if do == wire.TakeBack {
			r.writes("text of three")
			if c := r.order("text of three"); c != nil {
				t.Errorf("it is asked %+v", c)
			}
			for _, c := range r.got {
				if strings.Contains(c.Text+c.History, "text of two") {
					t.Errorf("the model gets it: %+v", c)
				}
			}
			continue
		}
		c := r.order("")
		if c == nil || c.Type != do || len(r.got) != 2 || r.got[1].ID != two {
			t.Errorf("%+v after %+v", c, r.got)
		}
	}
}

// A server from before must not give an app a message again that was dealt with. Here the log says it
// with steps that such a server knows; see also the tests of the store.
func TestAPageGetsNoStepForAnOlderServer(t *testing.T) {
	p := newPier(t)
	p.lets(true)
	id := p.begin("", "", "/w", "c")
	names := p.waitingAtTheApp(id, "one", "two")
	p.happen(id, wire.Event{Kind: wire.Read, ID: wire.User + ":" + names[0]}, wire.Event{Kind: wire.Text, Text: "I see it."})
	if x := p.session(id); x.State != wire.Running {
		t.Errorf("%s", x.State)
	}
	if got := p.kinds(id); !slices.Contains(got, wire.Past) || slices.Contains(got, wire.Done) {
		t.Errorf("%q", got)
	}
	_, raw := p.do("phone", "GET", "/api/sessions/"+id+"/events", nil)
	if wordtest.In(raw, wire.Past) || strings.Contains(raw, `"kind":"done"`) {
		t.Error(raw)
	}
	if left := p.s.store.Pending(id); len(left) != 1 || store.CommandID(left[0]) != wire.User+":"+names[1] {
		t.Errorf("%+v", left)
	}
}

// Whoever takes back their answer to a choice can answer it again. The words of the first answer
// are nowhere for a page or a model.
func TestAChoiceWaitsAgain(t *testing.T) {
	for _, at := range []string{"the server", "the app"} {
		c := newChooser(t)
		c.lets(true)
		kid := c.kid("the shop")
		one := two("Paint it?")
		one.To = kid
		first, second := c.leaves(one), c.leaves(two("Ship it?"))
		if at == "the server" { // it did not pass it on yet
			a := wire.AnswerTo{ID: first, Words: "SECRET paint"}
			if _, err := c.s.store.Say(c.boss, wire.Event{Kind: wire.User, ID: "theanswer000001", Text: neutral(a), By: "phone", Account: "c", Model: "m", Answers: &a}); err != nil {
				t.Fatal(err)
			}
		} else {
			if code, why := c.answers(first, "SECRET paint", "id", "theanswer000001"); code != http.StatusNoContent {
				t.Fatal(code, why)
			}
			c.happen(c.boss, wire.Event{Kind: wire.Given, ID: wire.User + ":theanswer000001", OK: true, Cuts: true})
		}
		c.orders()
		drainPage(c.quiet)
		code, why := c.press("phone", c.boss, "back", "theanswer000001")
		if at == "the server" && code != http.StatusNoContent || at == "the app" && code != http.StatusAccepted {
			t.Fatal(at, code, why)
		}
		if at == "the app" {
			if _, open := c.ask(wire.SupervisorAsk{Do: "choice", Done: first, Why: "x"}); open {
				t.Error("it is open before the app said that the answer is back")
			}
			orders, _ := c.orders()
			c.happen(c.boss, wire.Event{Kind: wire.Got, ID: "back:" + orders[0].ID, OK: true})
		}
		live := drainPage(c.quiet)
		evs, raw := c.page()
		list, waiting := c.waiting("")
		_, thread := c.do("phone", "GET", "/api/sessions/"+c.boss+"/waiting?of="+kid, nil)
		me := c.session(c.boss)
		recall := c.s.recall(c.l, me, wire.Event{Seq: me.Last + 1, Account: me.Account, Model: me.Model}).text
		kept, _ := c.ask(wire.SupervisorAsk{Do: "back"})
		read, _ := c.ask(wire.SupervisorAsk{Do: "back", From: 1})
		if len(list) != 2 || list[0].ID != first || list[0].How != "" || !strings.Contains(thread, "Paint it?") || !strings.Contains(recall, "Paint it?") || !strings.Contains(kept, "Paint it?") || !slices.Equal(me.Choices, []string{kid, ""}) {
			t.Errorf("%s: it does not wait again: %+v\n%s\n%s\n%s", at, list, thread, recall, kept)
		}
		for what, text := range map[string]string{"a page": live, "a page that loads": raw, "what waits": waiting, "the thread": thread, "a new model": recall, "look_back": read + kept} {
			if strings.Contains(text, "SECRET") {
				t.Errorf("%s: %s still has the words:\n%s", at, what, text)
			}
		}
		// The step tells a page how the choice is now.
		i := slices.IndexFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.TakeBack })
		if i < 0 || evs[i].Choice == nil || evs[i].Choice.ID != first || evs[i].Choice.How != "" || !strings.Contains(live, `"kind":"back"`) || !strings.Contains(live, "Paint it?") {
			t.Errorf("%s: the page hears %+v\n%s", at, evs, live)
		}
		if code, why := c.answers(first, "No"); code != http.StatusNoContent {
			t.Errorf("%s: a new answer: %d %s", at, code, why)
		}
		if text, ok := c.ask(wire.SupervisorAsk{Do: "choice", Done: second, Why: "x"}); !ok {
			t.Error(text)
		}
	}
}

// An answer that is stopped before the coordinator gets it: the choice waits again, and a page hears
// that as with a take back, whether the message waited in a turn or for one of its own.
func TestAChoiceWaitsAgainAfterAStop(t *testing.T) {
	const name = "theanswer000001"
	for _, own := range []bool{false, true} {
		c := newChooser(t)
		c.lets(true)
		first := c.leaves(two("Paint it?"))
		if own {
			c.ends(c.boss)
		}
		if code, why := c.answers(first, "SECRET paint", "id", name); code != http.StatusNoContent {
			t.Fatal(code, why)
		}
		seq := c.session(c.boss).Last
		c.happen(c.boss, wire.Event{Kind: wire.Got, ID: wire.Has + wire.User + ":" + name, Cuts: true})
		c.must("phone", "POST", "/api/sessions/"+c.boss+"/stop", nil)
		drainPage(c.quiet)
		if own {
			c.happen(c.boss, wire.Event{Kind: wire.Got, ID: wire.User + ":" + name}, wire.Event{Kind: wire.Done})
		} else {
			c.happen(c.boss, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.TakeBack, ID: wire.User + ":" + name})
		}
		live := drainPage(c.quiet)
		evs, _ := c.page()
		i := slices.IndexFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.TakeBack })
		if i < 0 || evs[i].ID != name || !evs[i].OK || evs[i].Why != wire.OrderStopped || evs[i].Choice == nil || evs[i].Choice.ID != first || evs[i].Choice.How != "" ||
			strings.Count(live, `"kind":"back"`) != 1 || !strings.Contains(live, "Paint it?") || strings.Contains(live, "SECRET") {
			t.Errorf("its own turn %v: the page hears %+v\n%s", own, evs, live)
		}
		if list, _ := c.waiting(""); len(list) != 1 || list[0].ID != first {
			t.Errorf("its own turn %v: %+v waits", own, list)
		}
		if x := c.session(c.boss); busy(x) || !slices.ContainsFunc(x.Undone, func(u wire.Undone) bool { return u.Seq == seq && !u.Sent }) {
			t.Errorf("its own turn %v: %s, %+v can be sent again", own, x.State, x.Undone)
		}
		c.write(c.boss, "something else")
		if own {
			if text, ok := c.ask(wire.SupervisorAsk{Do: "choice", Done: first, Why: "x"}); !ok {
				t.Errorf("the coordinator cannot take it back: %s", text)
			}
		} else if code, why := c.answers(first, "No"); code != http.StatusNoContent {
			t.Errorf("a new answer: %d %s", code, why)
		}
	}
}

// drainPage gives what a page got since the last time.
func drainPage(q *quiet) (all string) {
	for len(q.page.out) > 0 {
		all += string(<-q.page.out)
	}
	return all
}

// A choice about a thread that is deleted while its answer waits does not come back open.
func TestAChoiceDoesNotWaitAgainForADeletedThread(t *testing.T) {
	for _, stop := range []bool{false, true} {
		c := newChooser(t)
		c.lets(true)
		kid := c.kid("the shop")
		one := two("Paint it?")
		one.To = kid
		first := c.leaves(one)
		c.ends(kid)
		if code, why := c.answers(first, "No", "id", "theanswer000001"); code != http.StatusNoContent {
			t.Fatal(code, why)
		}
		c.happen(c.boss, wire.Event{Kind: wire.Given, ID: wire.User + ":theanswer000001", OK: true})
		if evs, err := c.s.store.Append(kid, wire.Event{Kind: wire.User, ID: "home", Text: "x", By: "phone", Account: "o", Model: "qwen", Own: true}); err != nil || len(evs) != 1 {
			t.Fatal(evs, err)
		}
		c.ends(kid)
		c.must("phone", "DELETE", "/api/sessions/"+kid, nil) // it was on a local model, so nobody may see any more what this was
		c.orders()
		if stop {
			c.must("phone", "POST", "/api/sessions/"+c.boss+"/stop", nil)
			c.happen(c.boss, wire.Event{Kind: wire.TakeBack, ID: wire.User + ":theanswer000001"})
		} else {
			if code, why := c.press("phone", c.boss, "back", "theanswer000001"); code != http.StatusAccepted {
				t.Fatal(code, why)
			}
			orders, _ := c.orders()
			c.happen(c.boss, wire.Event{Kind: wire.Got, ID: "back:" + orders[0].ID, OK: true})
		}
		if x := c.s.store.Choice(c.boss, first); x.How != wire.ChoiceGone || c.session(c.boss).Choices != nil {
			t.Errorf("stopped %v: %+v", stop, x)
		}
	}
}

// A person who takes back what they wrote in a thread leaves it to who led it, and that one hears
// how the work ends.
func TestATakeBackLeavesTheThreadToItsCoordinator(t *testing.T) {
	for _, held := range []bool{false, true} {
		p := newPier(t)
		p.lets(true)
		boss := p.begin("", wire.Coordinator, "/w", "c")
		kid := p.begin(boss, "", "/w", "c")
		p.ends(boss)
		before, was := len(p.reports(boss, kid)), p.session(kid)
		name := ""
		if held {
			name = p.holds(kid, "wait")
		} else {
			name = p.waitingAtTheApp(kid, "wait")[0]
		}
		if x := p.session(kid); !x.Wrote || x.Asker == boss {
			t.Fatalf("%+v", x)
		}
		p.press("phone", kid, "back", name)
		if orders, _ := p.orders(); len(orders) > 0 {
			p.happen(kid, wire.Event{Kind: wire.Got, ID: "back:" + orders[0].ID, OK: true})
		}
		if x := p.session(kid); x.Wrote || x.Asker != boss || x.Model != was.Model {
			t.Errorf("held %v: %+v", held, x)
		}
		p.happen(kid, wire.Event{Kind: wire.Text, Text: "The work is done."}, wire.Event{Kind: wire.Done})
		if n := len(p.reports(boss, kid)); n != before+1 {
			t.Errorf("held %v: %d reports", held, n-before)
		}
	}
}

// The turn ended, and a question that was asked for the next message ends after that message is
// gone. Then nothing is left, and who leads the session hears of the end.
func TestTheEndIsToldAfterAQuestionOfNoTurn(t *testing.T) {
	for _, first := range []string{"back", "cancelled"} {
		p := newPier(t)
		p.lets(true)
		boss := p.begin("", wire.Coordinator, "/w", "c")
		kid := p.begin(boss, wire.Lead, "/w", "c")
		p.ends(boss)
		p.happen(kid, wire.Event{Kind: wire.Text, Text: "The work is done."})
		before, name := len(p.reports(boss, kid)), p.waitingAtTheApp(kid, "one")[0]
		p.happen(kid, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "x"}, wire.Event{Kind: wire.Given, ID: wire.User + ":" + name, OK: true})
		p.press("phone", kid, "back", name)
		orders, _ := p.orders()
		steps := []wire.Event{{Kind: wire.Got, ID: "back:" + orders[0].ID, OK: true}, {Kind: wire.Answer, ID: "q", By: "cancelled"}}
		if first == "cancelled" {
			slices.Reverse(steps)
		}
		for i, ev := range steps {
			if n := len(p.reports(boss, kid)); n != before {
				t.Errorf("%s first: told after %d steps", first, i)
			}
			p.happen(kid, ev)
		}
		if x, n := p.session(kid), len(p.reports(boss, kid)); busy(x) || n != before+1 {
			t.Errorf("%s first: %s, and %d reports", first, x.State, n-before)
		}
	}
}

// A yes that came just before the question was withdrawn does not read as approved: not at the
// coordinator, not for the agent itself, and not for the next one.
func TestAYesThatCameTooLate(t *testing.T) {
	for _, ok := range []bool{true, false} {
		q := newQuiet(t)
		one := q.thread(q.boss, "", "one")
		q.takes(one)
		ask, mine := q.asks(one, "ls"), q.asks(q.boss, "rm")
		for id, name := range map[string]string{one: ask, q.boss: mine} {
			if code := q.answer(id, name, ok); code != http.StatusNoContent {
				t.Fatal(code)
			}
		}
		how := map[bool]string{true: "approved", false: "refused"}[ok]
		q.marked("answered", "one|"+ask+"|||Bash: ls|", "one|"+ask+"|"+how+"|phone||")
		q.happen(one, wire.Event{Kind: wire.Answer, ID: ask, By: "cancelled"})
		q.happen(q.boss, wire.Event{Kind: wire.Answer, ID: mine, By: "cancelled"})
		want := []string{"one|" + ask + "|||Bash: ls|", "one|" + ask + "|" + how + "|phone||", "one|" + ask + "|gone|||"}
		q.marked("withdrawn", want...)
		q.again()
		q.s.markAsks(q.boss)
		q.marked("after a new start", want...)
		me := q.session(q.boss)
		got, err := q.s.supervised(me, q.l, wire.SupervisorAsk{Session: q.boss, Do: "back", From: 1})
		if err != nil || strings.Contains(got.Text, "yes to") || strings.Contains(got.Text, "no to") || !strings.Contains(got.Text, "nobody answered the question about Bash: rm") {
			t.Errorf("%v: look_back says %v\n%s", ok, err, got.Text)
		}
		if text := q.s.recall(q.l, me, wire.Event{Seq: me.Last + 1, Account: me.Account, Model: me.Model}).text; strings.Contains(text, "Bash rm") {
			t.Errorf("%v: a new model hears\n%s", ok, text)
		}
	}
}

// A coordinator stops the turn of a thread. What a person wrote there is not theirs to take back.
func TestAStopOfACoordinatorLeavesWhatAPersonWrote(t *testing.T) {
	for _, joins := range []bool{false, true} {
		q := newQuiet(t)
		q.lets(joins)
		one := q.thread(q.boss, "", "one")
		q.takes(one)
		name, held := q.waitingAtTheApp(one, "from a person")[0], q.holds(one, "and this")
		if text, err := q.s.supervised(q.session(q.boss), q.l, wire.SupervisorAsk{Session: q.boss, Do: "stop", To: one}); err != nil {
			t.Fatal(text, err)
		}
		_, others := q.orders()
		for _, c := range others {
			if c.Type == "stop" && slices.ContainsFunc(c.Only, func(x string) bool { return strings.HasSuffix(x, name) || strings.HasSuffix(x, held) }) {
				t.Errorf("joins %v: the app is told to stop %q", joins, c.Only)
			}
		}
		q.happen(one, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, wire.Event{Kind: wire.Done})
		if x := q.session(one); x.State != wire.Running || len(q.s.store.Pending(one)) != 2 || slices.ContainsFunc(x.Undone, func(u wire.Undone) bool { return !u.Sent }) {
			t.Errorf("joins %v: %s, %+v wait, %+v", joins, x.State, q.s.store.Pending(one), x.Undone)
		}
		// And a person does take it back.
		q.must("phone", "POST", "/api/sessions/"+one+"/stop", nil)
		q.happen(one, wire.Event{Kind: wire.Got, ID: wire.User + ":" + name}, wire.Event{Kind: wire.Done})
		if x := q.session(one); busy(x) || len(q.s.store.Pending(one)) != 0 {
			t.Errorf("joins %v: after the Stop of a person: %s %+v", joins, x.State, q.s.store.Pending(one))
		}
	}
}

// The same in a thread that is stopped for an update: what the server holds goes on its way.
func TestAStopOfACoordinatorDuringAnUpdate(t *testing.T) {
	q := newQuiet(t)
	q.lets(true)
	one := q.thread(q.boss, "", "one")
	q.takes(one)
	q.happen(one, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "x"}, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{"q"}})
	held := q.holds(one, "and this")
	q.orders()
	if text, err := q.s.supervised(q.session(q.boss), q.l, wire.SupervisorAsk{Session: q.boss, Do: "stop", To: one}); err != nil {
		t.Fatal(text, err)
	}
	if _, others := q.orders(); !slices.ContainsFunc(others, func(c wire.Command) bool { return c.Type == wire.User && c.ID == held }) {
		t.Errorf("the app gets %+v", others)
	}
}
