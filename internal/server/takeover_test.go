package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// next presses the choice behind the three dots of a lead.
func (n *net) next(id string, q wire.TakeOver) (code int, next, says string) {
	n.t.Helper()
	if q.ID == "" {
		q.ID = store.NewID()
	}
	resp := n.request(n.t.Context(), "phone", "", "POST", "/api/sessions/"+id+"/takeover", q)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var r struct{ ID string }
	json.Unmarshal(b, &r)
	return resp.StatusCode, r.ID, strings.TrimSpace(string(b))
}

func (n *net) mustNext(id string, q wire.TakeOver) string {
	n.t.Helper()
	code, next, says := n.next(id, q)
	if code != 200 || next == "" {
		n.t.Fatal(code, says)
	}
	return next
}

// firstText is what the agent of a new lead gets before its first message.
func (s *Server) firstText(t *testing.T, id string) (string, *wire.Event) {
	t.Helper()
	me, err := s.store.Session(id)
	list := s.store.Pending(id)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	return s.historyOf(s.linkOf(me.Computer), me, list[0])
}

// leadWithWork is a lead of a person, at rest, with a state and a session that is done.
func leadWithWork(t *testing.T) (n *net, pc, lead, kid string) {
	t.Helper()
	n, pc = supervisorNet(t)
	lead = n.begin(pc, "/w", "c", "big", wire.Lead)
	if says, ok := n.keeps(lead, decided("the plum door stays"), avoid("sand the plum wall")); !ok {
		t.Fatal(says)
	}
	got, why := n.ask(wire.SupervisorAsk{Session: lead, Do: "start", Text: "a task"})
	if why != "" {
		t.Fatal(why)
	}
	kid = strings.Trim(strings.Fields(got.Text)[2], ".")
	n.finish(kid, "the task is done")
	n.rest(lead, "waiting")
	return n, pc, lead, kid
}

// rest ends the turns of a session until nothing waits for it.
func (n *net) rest(id, said string) {
	n.t.Helper()
	for range 10 {
		if !busy(n.session(id)) {
			return
		}
		n.finish(id, said)
	}
	n.t.Fatal("it does not come to rest")
}

var leadingActs = []wire.SupervisorAsk{{Do: "look"}, {Do: "archived"}, {Do: "folders"}, {Do: "start", Text: "x"}, {Do: "manage", Text: "x"}, {Do: "takeover", Text: "x"},
	{Do: "send", Text: "x"}, {Do: "stop"}, {Do: "read"}, {Do: "archive"}, {Do: "merge", Repo: "me/shop", Number: 3}, {Do: "pr", Repo: "me/shop", Number: 3}, {Do: "tasks", Tasks: []wire.Task{{Text: "x", State: "todo"}}},
	{Do: "back"}, {Do: "state", Text: "x"}, {Do: "waiting"}}

func TestTakeoverByAPerson(t *testing.T) {
	n, _, old, kid := leadWithWork(t)
	n.pulls(kid, wire.PR{Repo: "me/shop", Number: 3, State: wire.Review, Commit: "c1"})
	next := n.mustNext(old, wire.TakeOver{Account: "c", Model: "small"})
	x, was := n.session(next), n.session(old)
	if x.Title != was.Title+" (2)" || x.Role != wire.Lead || x.Folder != "/w" || x.Place != was.Place || x.Model != "small" || x.Took.From != old || was.Next != next || n.session(kid).Parent != next {
		t.Errorf("%+v, and the one before: %+v", x, was)
	}
	if st := n.stateOf(next); len(st.Lines) != 2 || len(st.Asked) != 1 || !st.Asked[0].Before || st.Asked[0].Text != "begin in /w" {
		t.Errorf("%+v", st)
	}
	text, back := n.srv.firstText(t, next)
	inOrder(t, "the first text", text, "You take over from an earlier lead, the session "+old, "the user; the lead before you got it]\nbegin in /w", "Your state, as that lead kept it", "the plum door stays", "The sessions that you lead now:", kid, "led by you", "me/shop#3")
	lacks(t, "the first text", text, "was shortened", "the task is done", "started by you")
	if back == nil || back.Text != text {
		t.Error("the page would show something else than the agent got")
	}
	// The one before says it, and leads nothing, also when somebody writes there.
	if ev := n.last(old); ev.Kind != wire.Passed || ev.From != next || ev.Text != x.Title || ev.By != "phone" {
		t.Errorf("%+v", ev)
	}
	if got := n.do("phone", "", "POST", "/api/sessions/"+old+"/messages", map[string]string{"text": "are you there?"}); got != 204 {
		t.Fatal(got)
	}
	n.happen(old, wire.Event{Kind: wire.Text, Text: "yes"})
	before := len(n.srv.store.List())
	for _, q := range leadingActs {
		q.Session, q.To, q.OK = old, kid, true
		if got, why := n.ask(q); !strings.Contains(why, "another lead took over from this session: "+next) {
			t.Errorf("%s: %+v %s", q.Do, got, why)
		}
	}
	if x := n.session(kid); len(n.srv.store.List()) != before || x.Archived || busy(x) {
		t.Errorf("it did something all the same: %+v", x)
	}
	// The new one may all of it.
	n.happen(next, wire.Event{Kind: wire.Text, Text: "I look"})
	for _, q := range []wire.SupervisorAsk{{Do: "read"}, {Do: "merge", Repo: "me/shop", Number: 3}, {Do: "send", Text: "go on"}} {
		q.Session, q.To = next, kid
		if _, why := n.ask(q); why != "" {
			t.Errorf("the new one, %s: %s", q.Do, why)
		}
	}
	n.finish(next, "I wait")
	n.finish(kid, "more is done")
	heard := func(id string) (out int) {
		n.srv.store.Walk(id, func(ev wire.Event) {
			if ev.Kind == wire.User && ev.About > 0 && ev.From == kid && strings.Contains(ev.Text, "more is done") {
				out++
			}
		})
		return out
	}
	if heard(next) != 1 || heard(old) != 0 {
		t.Errorf("the new one hears it %d times, and the old one %d", heard(next), heard(old))
	}
}

// A page gets the steps, but not what is only for the next lead.
func TestTakeoverOnAPage(t *testing.T) {
	n, _, old, _ := leadWithWork(t)
	next := n.mustNext(old, wire.TakeOver{Account: "c", Model: "big"})
	evs, err := n.srv.store.Events(next, 0, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, ev := range visible(evs) {
		switch ev.Kind {
		case wire.WasAsked:
			t.Error("the page draws what was asked of another lead as a step")
		case wire.Took:
			seen++
			if ev.Took.From != old || ev.Took.Title == "" || len(ev.Took.Heard) > 0 || ev.Took.Kept != 0 {
				t.Errorf("%+v", ev.Took)
			}
		}
	}
	if seen != 1 {
		t.Errorf("it says %d times where it comes from", seen)
	}
	// An app cannot say so itself.
	for _, ev := range []wire.Event{{Kind: wire.Took, Took: &wire.Takeover{From: old}}, {Kind: wire.Passed, From: old}, {Kind: wire.WasAsked, Text: "x"}} {
		was := n.session(next).Last
		ev.Src, ev.N = "other", 1
		n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: next, Event: ev}})
		if n.session(next).Last != was {
			t.Errorf("an app writes %s", ev.Kind)
		}
	}
}

func TestTakeoverIsRefusedToAPerson(t *testing.T) {
	n, pc, old, kid := leadWithWork(t)
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	good := wire.TakeOver{Account: "c", Model: "big"}
	refused := func(what, id string, q wire.TakeOver, code int, says string) {
		t.Helper()
		before := len(n.srv.store.List())
		if got, _, text := n.next(id, q); got != code || !strings.Contains(text, says) {
			t.Errorf("%s: %d %s", what, got, text)
		}
		if len(n.srv.store.List()) != before || n.session(old).Next != "" {
			t.Errorf("%s: it happened", what)
		}
	}
	refused("an ordinary session", kid, good, 404, "only a lead")
	refused("a coordinator", boss, good, 404, "only a lead")
	refused("no session", "nobody", good, 404, "")
	refused("no rights in that folder", old, wire.TakeOver{Account: "d", Model: "big"}, 400, "no account")
	refused("the name of another session", old, wire.TakeOver{ID: kid, Account: "c", Model: "big"}, 404, "")
	refused("no name", old, wire.TakeOver{ID: "x", Account: "c", Model: "big"}, 400, "unreadable")
	if got := n.do("stranger", "", "POST", "/api/sessions/"+old+"/takeover", good); got != 403 {
		t.Errorf("a device that is not linked: %d", got)
	}
	// A browser beside agents: one of them can press there.
	mux := http.NewServeMux()
	mux.HandleFunc("POST /{id}", func(w http.ResponseWriter, r *http.Request) {
		n.srv.letTakeOver(w, r, caller{id: "other", name: "other"})
	})
	got := httptest.NewRecorder()
	mux.ServeHTTP(got, httptest.NewRequest("POST", "/"+old, strings.NewReader(`{"id":"`+store.NewID()+`","account":"c","model":"big"}`)))
	if got.Code != 403 || n.session(old).Next != "" {
		t.Errorf("a browser beside agents: %d %s", got.Code, got.Body)
	}
	if got := n.do("phone", "", "POST", "/api/sessions/"+old+"/messages", map[string]string{"text": "one more"}); got != 204 {
		t.Fatal(got)
	}
	refused("a message waits", old, good, 409, "at work")
	n.happen(old, wire.Event{Kind: wire.Text, Text: "busy"})
	refused("at work", old, good, 409, "at work")
	n.rest(old, "rest")
	next := n.mustNext(old, good)
	if code, _, text := n.next(old, good); code != 409 || !strings.Contains(text, "already") {
		t.Errorf("from one that was taken over already: %d %s", code, text)
	}
	if code, _ := n.strike("phone", "", old, "k1", true); code != 409 || len(n.srv.store.LeadState(next).Struck) != 0 {
		t.Errorf("the state of the one before changes: %d", code)
	}
}

// Only a device that may approve lets a lead take over. The others hear the same whatever they name, also
// for what happened already, so they learn nothing of a lead.
func TestTakeoverNeedsADeviceThatMayApprove(t *testing.T) {
	n, _, old, kid := leadWithWork(t)
	local := n.begin(n.session(old).Computer, "/w", "o", "qwen", wire.Lead)
	n.finish(local, "rest")
	n.join("browser", "")
	refused := func(what, peer, key, id string, q wire.TakeOver) {
		t.Helper()
		before := len(n.srv.store.List())
		resp := n.request(t.Context(), peer, key, "POST", "/api/sessions/"+id+"/takeover", q)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 403 || !strings.Contains(string(b), "use a phone, or the Workmate window of a computer that is its own server") || len(n.srv.store.List()) != before {
			t.Errorf("%s by %s: %d %s", what, peer, resp.StatusCode, b)
		}
	}
	all := func(what, id string, q wire.TakeOver) {
		t.Helper()
		refused(what, "pc", "key", id, q)
		refused(what, "browser", "", id, q)
	}
	good := wire.TakeOver{ID: store.NewID(), Account: "c", Model: "big"}
	all("a lead at rest", old, good)
	all("an ordinary session", kid, good)
	all("no session", "nobody", good)
	all("from a local model, with the yes", local, wire.TakeOver{ID: store.NewID(), Account: "c", Model: "big", Share: true})
	if n.session(old).Next != "" || n.session(local).Next != "" {
		t.Error("it happened")
	}
	if made := n.mustNext(old, good); made != good.ID {
		t.Fatal(made)
	}
	all("the same press once more", old, good)
}

func TestTakeoverFromALocalModelNeedsAYes(t *testing.T) {
	n, pc := supervisorNet(t)
	old := n.begin(pc, "/w", "o", "qwen", wire.Lead)
	n.finish(old, "rest")
	if code, _, text := n.next(old, wire.TakeOver{Account: "c", Model: "big"}); code != 409 || !strings.Contains(text, "outside model") || n.session(old).Next != "" {
		t.Errorf("%d %s", code, text)
	}
	if n.session(n.mustNext(old, wire.TakeOver{Account: "c", Model: "big", Share: true})).Own {
		t.Error("it counts as on a local model")
	}
	same := n.begin(pc, "/w", "o", "qwen", wire.Lead)
	n.finish(same, "rest")
	if !n.session(n.mustNext(same, wire.TakeOver{Account: "o", Model: "qwen"})).Own {
		t.Error("it stays on a local model")
	}
}

func TestTakeoverTwiceAtOnce(t *testing.T) {
	n, _, old, kid := leadWithWork(t)
	same := store.NewID()
	type answer struct {
		code int
		id   string
	}
	got := make(chan answer, 8)
	for i := range 8 {
		go func() {
			q := wire.TakeOver{ID: store.NewID(), Account: "c", Model: "big"}
			if i%2 == 0 { // the same press, sent again
				q.ID = same
			}
			b, _ := json.Marshal(q)
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/", strings.NewReader(string(b)))
			r.SetPathValue("id", old)
			n.srv.letTakeOver(w, r, caller{id: "phone", name: "phone", mayApprove: true})
			var x struct{ ID string }
			json.Unmarshal(w.Body.Bytes(), &x)
			got <- answer{w.Code, x.ID}
		}()
	}
	next := ""
	for range 8 {
		x := <-got
		if x.code == 200 {
			if next != "" && x.id != next {
				t.Errorf("two took over: %s and %s", next, x.id)
			}
			next = x.id
		} else if x.code != 409 {
			t.Errorf("%+v", x)
		}
	}
	if n.session(old).Next != next || n.session(kid).Parent != next || len(n.srv.store.List()) != 3 {
		t.Errorf("%s leads, and there are %d sessions", n.session(kid).Parent, len(n.srv.store.List()))
	}
}

// A call of the earlier lead that was on its way while the other one took over does nothing.
func TestTakeoverStopsWhatWasOnItsWay(t *testing.T) {
	n, pc, old, kid := leadWithWork(t)
	stale := n.session(old)
	stale.State = wire.Running // as it was when the call came in
	next := n.mustNext(old, wire.TakeOver{Account: "c", Model: "big"})
	lasts := func() (out []int64) {
		for _, id := range []string{old, next, kid} {
			out = append(out, n.session(id).Last)
		}
		return append(out, int64(len(n.srv.store.List())))
	}
	before := lasts()
	for _, q := range leadingActs {
		q.Session, q.To, q.OK = old, kid, true
		if _, err := n.srv.supervised(stale, n.srv.linkOf(pc), q); err == nil || !strings.Contains(err.Error(), "took over") {
			t.Errorf("%s: %v", q.Do, err)
		}
	}
	if _, err := n.srv.keepLead(stale, nil, []wire.Line{decided("x")}); err == nil {
		t.Error("it still keeps something")
	}
	if got := lasts(); !slices.Equal(got, before) {
		t.Errorf("%v, and it was %v", got, before)
	}
}

// What could not be stored is stored first, or nobody takes over.
func TestTakeoverWithAStateThatIsNotStored(t *testing.T) {
	n, _, old, _ := leadWithWork(t)
	held := heldState{lines: []wire.Line{decided("the plum roof goes")}}
	n.srv.states.hold(old, held)
	repair := n.breakDisk(n.srv.opt.Dir, old)
	code, _, says := n.next(old, wire.TakeOver{Account: "c", Model: "big"})
	repair()
	if code != 409 || !strings.Contains(says, "could not store") || n.session(old).Next != "" || len(n.srv.store.List()) != 2 {
		t.Fatalf("%d %s", code, says)
	}
	next := n.mustNext(old, wire.TakeOver{Account: "c", Model: "big"})
	if st := n.stateOf(next); len(st.Lines) != 3 || len(st.Held) > 0 {
		t.Errorf("%+v", st)
	}
	if _, is := n.srv.states.get(old); is {
		t.Error("it is still held for the one before")
	}
}

func TestTakeoverByACoordinator(t *testing.T) {
	m := newWithLead(t)
	kid := m.kid()
	m.finish(kid, "done")
	m.rest(m.man, "the hall is done")
	m.heard(1)
	other := m.begin(m.pc, "/w", "c", "big", wire.Lead)
	m.finish(other, "rest")
	plain := m.begin(m.pc, "/w", "c", "big", "")
	for _, id := range []string{m.boss, other, plain, kid} {
		m.happen(id, wire.Event{Kind: wire.Text, Text: "at work"})
	}
	ask := func(who, to string, change func(*wire.SupervisorAsk)) (wire.SupervisorAnswer, string) {
		t.Helper()
		q := wire.SupervisorAsk{Session: who, Do: "takeover", To: to, Text: "go on with the hall", OK: true}
		if change != nil {
			change(&q)
		}
		before := len(m.srv.store.List())
		got, why := m.ask(q)
		if why != "" && len(m.srv.store.List()) != before {
			t.Errorf("%s: something started", why)
		}
		return got, why
	}
	m.happen(m.man, wire.Event{Kind: wire.Text, Text: "at work"})
	for _, x := range []struct {
		what, who, to string
		change        func(*wire.SupervisorAsk)
		says          string
	}{
		{"a lead for itself", m.man, m.man, nil, "only the user or a coordinator"},
		{"a lead for another one", other, m.man, nil, "only the user or a coordinator"},
		{"an ordinary session", plain, m.man, nil, "does not lead others"},
		{"a session of the lead", kid, m.man, nil, "does not lead others"},
		{"a lead that is at work", m.boss, m.man, nil, "still at work"},
		{"a lead of the user", m.boss, other, nil, "you did not start that lead"},
		{"an ordinary session to take over from", m.boss, plain, nil, "is no lead"},
		{"none", m.boss, "nobody", nil, "no lead with that name"},
	} {
		if got, why := ask(x.who, x.to, x.change); !strings.Contains(why, x.says) {
			t.Errorf("%s: %+v %s", x.what, got, why)
		}
	}
	m.rest(m.man, "at rest")
	m.finish(m.boss, "I heard")
	m.happen(m.boss, wire.Event{Kind: wire.Text, Text: "at work"})
	for what, x := range map[string]struct {
		change func(*wire.SupervisorAsk)
		says   string
	}{
		"another folder":         {func(q *wire.SupervisorAsk) { q.Folder = "/w" }, "in the folder of the one before"},
		"another place":          {func(q *wire.SupervisorAsk) { q.Place = wire.Direct }, "in the place"},
		"no task":                {func(q *wire.SupervisorAsk) { q.Text = " " }, "say what"},
		"a model that is no one": {func(q *wire.SupervisorAsk) { q.Model = "huge" }, "no account"},
	} {
		if _, why := ask(m.boss, m.man, x.change); !strings.Contains(why, x.says) {
			t.Errorf("%s: %s", what, why)
		}
	}
	// A person sees what it is before it happens.
	got, why := ask(m.boss, m.man, func(q *wire.SupervisorAsk) { q.OK = false })
	if why != "" || !got.StartsLead || !strings.Contains(got.Ask, "takes over from the lead "+m.man) || m.session(m.man).Next != "" {
		t.Fatalf("%+v %s", got, why)
	}
	if got, why = ask(m.boss, m.man, nil); why != "" {
		t.Fatal(why)
	}
	next := strings.Trim(strings.Fields(got.Text)[2], ".")
	if x := m.session(next); x.Parent != m.boss || x.Asker != m.boss || x.Folder != "/w/a" || m.session(kid).Parent != next || m.session(m.man).Next != next {
		t.Errorf("%+v", x)
	}
	if text, _ := m.srv.firstText(t, next); !strings.Contains(text, "the whole hall") {
		t.Error(text)
	}
	if _, why := ask(m.boss, m.man, nil); !strings.Contains(why, "already") {
		t.Error(why)
	}
	if _, why := m.ask(wire.SupervisorAsk{Session: m.boss, Do: "send", To: m.man, Text: "x", OK: true}); !strings.Contains(why, next) {
		t.Errorf("it gives work to the one before: %s", why)
	}
	// Its end goes to the coordinator, as of any lead.
	m.finish(m.boss, "I wait")
	m.finish(kid, "done")
	m.rest(next, "the hall is finished")
	m.man = next
	m.heard(1, "the hall is finished")
}

// From a local model to an outside one a coordinator needs a yes that says so.
func TestTakeoverByACoordinatorFromALocalModel(t *testing.T) {
	n, pc := supervisorNet(t)
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	got, why := n.ask(wire.SupervisorAsk{Session: boss, Do: "manage", Text: "SECRET", Model: "qwen", OK: true})
	if why != "" {
		t.Fatal(why)
	}
	old := strings.Trim(strings.Fields(got.Text)[2], ".")
	n.finish(old, "rest")
	q := wire.SupervisorAsk{Session: boss, Do: "takeover", To: old, Text: "go on", OK: false}
	if got, why = n.ask(q); why != "" || got.Tells { // it stays there
		t.Fatalf("%+v %s", got, why)
	}
	q.Model, q.OK = "big", true
	if _, why = n.ask(q); !strings.Contains(why, "outside model") || n.session(old).Next != "" {
		t.Errorf("a yes to something else counts: %s", why)
	}
	q.OK = false
	if got, why = n.ask(q); why != "" || !got.Tells || strings.Contains(got.Ask, "SECRET") {
		t.Errorf("%+v %s", got, why)
	}
	q.OK = true
	if got, why = n.ask(q); why != "" {
		t.Error(why)
	}
}

// If the rights of the coordinator are gone, no new lead leads there.
func TestTakeoverWithoutTheRightsOfTheCoordinator(t *testing.T) {
	m := newWithLead(t)
	m.finish(m.man, "rest")
	m.rule(m.pc, "/w/a", "c", wire.Rule{Use: wire.No})
	if code, _, says := m.next(m.man, wire.TakeOver{Account: "d", Model: "big"}); code != 409 || !strings.Contains(says, "may not work in that folder") || m.session(m.man).Next != "" {
		t.Errorf("%d %s", code, says)
	}
	if got := m.do("phone", "", "DELETE", "/api/sessions/"+m.boss, nil); got != 204 && got != 409 {
		t.Fatal(got)
	}
}

func (p *pier) next(id string) string {
	p.t.Helper()
	code, text := p.do("phone", "POST", "/api/sessions/"+id+"/takeover", wire.TakeOver{ID: store.NewID(), Account: "c", Model: "m"})
	var r struct{ ID string }
	if json.Unmarshal([]byte(text), &r); code != 200 || r.ID == "" {
		p.t.Fatal(code, text)
	}
	return r.ID
}

func TestTakeoverEndsAMergeThatWaits(t *testing.T) {
	p := newPier(t)
	old := p.begin("", wire.Lead, "/w", "c")
	kid := p.begin(old, "", "/w", "c", 3)
	p.ends(kid)
	x, coming := p.waits(old, 3), p.starts(old, 3)
	p.ends(old)
	p.sent(wire.Landing)
	next := p.next(old)
	if got := p.sent(wire.Landing); !slices.Contains(got, old+" "+x.ID) {
		t.Errorf("the app does not hear that it ended: %q", got)
	}
	p.says("the one before merges it", p.may(x, old, x.ID), wire.LandOver, "took over")
	p.says("the one before begins", p.may(x, old, ""), wire.LandOver, "took over")
	p.happen(old, wire.Event{Kind: wire.Landing, Landing: &coming}) // it was on its way
	p.says("what was on its way", p.may(coming, old, coming.ID), wire.LandOver, "took over")
	if len(p.session(old).Landings) > 0 || len(p.s.store.Lands(old)) > 0 {
		t.Errorf("it still waits: %+v", p.session(old).Landings)
	}
	text, _ := p.s.firstText(t, next)
	with(t, "the new one", text, "wanted merged", "me/shop#3 at commit c1", "ask again")
	// The new one can, while it works.
	p.takes(next)
	p.says("the new one", p.may(x, next, ""), wire.LandGo, "")
	p.again()
	p.says("after a new start", p.may(x, old, x.ID), wire.LandOver, "took over")
	if p.session(kid).Parent != next {
		t.Error("after a new start it leads nothing")
	}
}

// What the earlier lead built itself is the work of the new one: it is no work of somebody else.
func TestTakeoverOfAPullRequestOfBoth(t *testing.T) {
	p := newPier(t)
	old := p.begin("", wire.Lead, "/w", "c", 3)
	kid := p.begin(old, "", "/w", "c", 3)
	p.ends(kid)
	p.ends(old)
	next := p.next(old)
	p.takes(next)
	p.says("the new one", p.may(landing(3), next, ""), wire.LandGo, "")
	p.begin("", "", "/w", "c", 3)
	p.says("with somebody else on it", p.may(landing(3), next, ""), wire.LandOver, "a session that you did not start, and that did not come to you when you took over, works on that pull request too")
}

// Stop and Archive with those below go by who leads now, and a deleted lead takes nothing along.
func TestTakeoverAndWhatIsBelow(t *testing.T) {
	p := newPier(t)
	old := p.begin("", wire.Lead, "/w", "c")
	kid := p.begin(old, "", "/w", "c")
	p.ends(old)
	next := p.next(old)
	p.ends(next)
	if below := p.s.belowOf(old); len(below) != 0 {
		t.Errorf("still below the one before: %d", len(below))
	}
	if below := p.s.belowOf(next); len(below) != 1 || below[0].ID != kid {
		t.Errorf("below the new one: %d", len(below))
	}
	p.stopsBelow(old)
	if len(p.s.store.Halting(kid)) > 0 {
		t.Error("a stop of the one before stops it")
	}
	p.stopsBelow(next)
	if len(p.s.store.Halting(kid)) == 0 {
		t.Error("a stop of the new one does not stop it")
	}
	p.halted(kid)
	p.must("phone", "POST", "/api/sessions/"+next+"/archive", map[string]bool{"ok": true, "below": true})
	if !p.session(kid).Archived || p.session(old).Archived {
		t.Error("the wrong ones were put away")
	}
	state := p.s.store.LeadState(next)
	p.must("phone", "DELETE", "/api/sessions/"+old, nil)
	p.again()
	if now := p.s.store.LeadState(next); p.session(kid).Parent != next || len(now.Lines) != len(state.Lines) || p.session(next).Took.From != old {
		t.Errorf("without the one before: %+v", now)
	}
}

// A new lead under a coordinator gets its work too, and that one hears what became of the first.
func TestTakeoverByAPersonUnderACoordinator(t *testing.T) {
	p := newPier(t)
	boss := p.begin("", wire.Coordinator, "/w", "c")
	old := p.begin(boss, wire.Lead, "/w", "c")
	kid := p.begin(old, "", "/w", "c")
	p.ends(old) // its work is still out, so the coordinator hears nothing yet
	p.ends(boss)
	if got := p.reports(boss, old); len(got) != 0 {
		t.Fatal(got)
	}
	next := p.next(old)
	if got := p.reports(boss, old); len(got) != 1 || !strings.Contains(got[0], "take over from this one: "+next) {
		t.Errorf("the coordinator hears %q", got)
	}
	if x := p.session(next); x.Parent != boss {
		t.Errorf("under %q", x.Parent)
	}
	p.ends(next)
	p.ends(kid)
	if got := p.reports(next, kid); len(got) != 1 || len(p.reports(old, kid)) != 0 {
		t.Errorf("the new one hears %d", len(got))
	}
}

// A file of the new lead that never got its name is no lead.
func TestTakeoverThatNeverWas(t *testing.T) {
	p := newPier(t)
	old := p.begin("", wire.Lead, "/w", "c")
	p.ends(old)
	if err := store.WriteFile(filepath.Join(p.s.opt.Dir, "sessions", "halfway.taking"), []byte(`{"kind":"created","role":"manager"}`)); err != nil {
		t.Fatal(err)
	}
	p.again()
	if len(p.s.store.List()) != 1 || p.session(old).Next != "" {
		t.Error("it leads")
	}
}

// All that the new lead gets stays within the room, and each part is in it.
func TestTakeoverTextStaysWithinItsRoom(t *testing.T) {
	p := newPier(t)
	old := p.begin("", wire.Lead, "/w", "c")
	for range 6 {
		p.write(old, strings.Repeat("é ", 1500))
		p.ends(old)
	}
	evs := []wire.Event{}
	for i, part := range []string{wire.LineDecided, wire.LineAvoid} {
		for j := range 20 {
			l := wire.Line{ID: store.LeadState{Lines: make([]wire.StateLine, i*20)}.NextLine(j), Part: part, Text: strings.Repeat("é", maxLine), Why: strings.Repeat("é", maxLine)}
			evs = append(evs, wire.Event{Kind: wire.KeptLine, Line: &l})
		}
	}
	if _, err := p.s.store.Append(old, evs...); err != nil {
		t.Fatal(err)
	}
	for range 30 {
		p.begin(old, "", "/w", "c", 3, 4, 5)
	}
	next := p.next(old)
	text, _ := p.s.firstText(t, next)
	if n := utf8.RuneCountInString(text); n > maxAsked+200 { // the head names the lead before it
		t.Errorf("%d characters", n)
	}
	with(t, "it", text, "You take over", "Decided:", "Do not do again:", "The sessions that you lead now:", "did not fit here")
}

func TestTitleOfTheNextLead(t *testing.T) {
	for title, want := range map[string]string{"The hall": "The hall (2)", "The hall (2)": "The hall (3)", "The hall (9)": "The hall (10)", "": " (2)", "x (two)": "x (two) (2)"} {
		if got := nextTitle(title); got != want {
			t.Errorf("%q: %q", title, got)
		}
	}
	if n := utf8.RuneCountInString(nextTitle(strings.Repeat("é", 200))); n > 66 {
		t.Errorf("%d characters", n)
	}
}

// The state is read at any moment, so a takeover and a page do not wait for each other.
func TestTakeoverWhilePagesRead(t *testing.T) {
	n, _, old, _ := leadWithWork(t)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				n.srv.state()
				time.Sleep(time.Millisecond)
			}
		}
	}()
	id := old
	for range 5 {
		id = n.mustNext(id, wire.TakeOver{Account: "c", Model: "big"})
		n.finish(id, "rest")
	}
	close(stop)
	<-done
	if n.session(old).Next != id {
		t.Errorf("the last one is %s, not %s", id, n.session(old).Next)
	}
}
