package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

func decided(text string) wire.Line {
	return wire.Line{Part: wire.LineDecided, Text: text, Why: "so it was asked"}
}
func avoid(text string) wire.Line {
	return wire.Line{Part: wire.LineAvoid, Text: text, Why: "it did not work"}
}
func after(text string) wire.Line { return wire.Line{Part: wire.LineAfter, Text: text} }

// keeps gives a lead lines for its state, with a list.
func (n *net) keeps(id string, lines ...wire.Line) (says string, ok bool) {
	n.t.Helper()
	got, why := n.ask(wire.SupervisorAsk{Session: id, Do: "tasks", Tasks: []wire.Task{{Text: "one", State: "busy"}}, Lines: lines})
	return got.Text + why, why == ""
}

func (n *net) stateOf(id string) (x wire.LeadState) {
	n.t.Helper()
	resp := n.request(n.t.Context(), "phone", "", "GET", "/api/sessions/"+id+"/state", nil)
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&x); err != nil || resp.StatusCode != 200 {
		n.t.Fatal(resp.Status, err)
	}
	return x
}

func (n *net) strike(peer, key, id, what string, off bool) (int, string) {
	n.t.Helper()
	resp := n.request(n.t.Context(), peer, key, "POST", "/api/sessions/"+id+"/state/strike", wire.StrikeOut{ID: what, Off: off})
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b))
}

// The word to look for has a 1, because a random name never has one, and can have any word of letters in it.
func TestStateIsOnlyOfItsLead(t *testing.T) {
	m := newWithLead(t)
	kid, other, own := m.kid(), m.begin(m.pc, "/w/a", "c", "big", wire.Lead), m.begin(m.pc, "/w/a", "c", "big", "")
	if says, ok := m.keeps(m.man, decided("the p1um door stays"), avoid("sand the p1um wall"), after("ask about the p1um roof")); !ok || says != "Kept. The new lines are k1, k2, k3." {
		t.Fatal(says)
	}
	// Nobody else writes one, and a list that comes with it is not kept either.
	for _, id := range []string{kid, own, m.boss} {
		if says, ok := m.keeps(id, decided("x")); ok || len(m.session(id).Tasks) > 0 || m.session(id).Keeps != nil {
			t.Errorf("%s keeps it: %s", id, says)
		}
	}
	for _, ev := range []wire.Event{{Kind: wire.KeptLine, Src: "other", N: 1, Line: &wire.Line{ID: "k9", Part: wire.LineDecided, Text: "x"}}, {Kind: wire.Struck, Src: "other", N: 2, ID: "k1", OK: true}} {
		was := m.session(m.man).Last
		m.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: m.man, Event: ev}})
		if m.session(m.man).Last != was {
			t.Errorf("an app writes %s", ev.Kind)
		}
	}
	// No tool gives another session a word of it, at work and after the end.
	sees := func(when string) {
		t.Helper()
		for _, id := range []string{m.boss, other, kid, own} {
			for _, q := range []wire.SupervisorAsk{{Do: "look"}, {Do: "archived"}, {Do: "read", To: m.man}, {Do: "back", Find: "p1um"}, {Do: "back"}, {Do: "waiting"}} {
				q.Session = id
				if got, why := m.ask(q); strings.Contains(got.Text+why, "p1um") {
					t.Errorf("%s, %s: %s %s", when, q.Do, got.Text, why)
				}
			}
		}
		for _, id := range []string{m.boss, other, kid, own} {
			evs, _ := m.srv.store.Events(id, 0, 0, 1000)
			if b, _ := json.Marshal(evs); strings.Contains(string(b), "p1um") {
				t.Errorf("%s: it stands in the conversation of another one: %s", when, b)
			}
		}
	}
	m.happen(m.boss, wire.Event{Kind: wire.Text, Text: "at work"})
	if code, _ := m.strike("phone", "", m.man, "k2", true); code != 204 {
		t.Fatal(code)
	}
	m.happen(m.man, wire.Event{Kind: wire.GaveBack, OK: true, Text: "Your state, the p1um door"})
	sees("at work")
	m.finish(kid, "done")
	m.finish(m.man, "The hall is done.")
	sees("at rest")
	if got, why := m.ask(wire.SupervisorAsk{Session: m.boss, Do: "read", To: m.man}); why != "" || !strings.Contains(got.Text, "The hall is done.") {
		t.Errorf("%s %s", got.Text, why)
	}
	b, _ := json.Marshal(m.session(m.man))
	if strings.Contains(string(b), "p1um") {
		t.Errorf("the row has words of it: %s", b)
	}
	// The lead reads it, and so does a page.
	m.happen(m.man, wire.Event{Kind: wire.Text, Text: "at work"})
	if got, _ := m.ask(wire.SupervisorAsk{Session: m.man, Do: "look"}); !strings.Contains(got.Text, "the p1um door stays") || strings.Contains(got.Text, "p1um wall") {
		t.Error(got.Text)
	}
	if x := m.stateOf(m.man); len(x.Lines) != 3 || x.Lines[0].ID != "k3" || x.Lines[1].Off != "phone" || len(x.Asked) != 1 || !x.Asked[0].Led {
		t.Errorf("%+v", x)
	}
	if code := m.do("phone", "", "GET", "/api/sessions/"+own+"/state", nil); code != 404 {
		t.Errorf("of an ordinary session: %d", code)
	}
	if code := m.do("stranger", "", "GET", "/api/sessions/"+m.man+"/state", nil); code != 403 {
		t.Errorf("a device that is not linked: %d", code)
	}
}

func TestStateRefusesAndKeepsTheOld(t *testing.T) {
	n, pc := supervisorNet(t)
	lead := n.begin(pc, "/w", "c", "big", wire.Lead)
	n.keeps(lead, decided("the first"), after("later"))
	for _, x := range []struct {
		line wire.Line
		want string
	}{
		{wire.Line{Part: "x", Text: "x"}, "the part of a line"},
		{decided(" "), "needs a text"},
		{wire.Line{Part: wire.LineAvoid, Text: "x"}, "say in why"},
		{decided(strings.Repeat("é", 301)), "at most 300"},
		{wire.Line{Part: wire.LineDecided, Text: "x", Why: strings.Repeat("é", 301)}, "at most 300"},
		{wire.Line{Part: wire.LineAfter, Text: "x", Replaces: "k9"}, "there is no line k9"},
	} {
		was := n.session(lead).Last
		if says, ok := n.keeps(lead, decided("a good one"), x.line); ok || !strings.Contains(says, x.want) || n.session(lead).Last != was {
			t.Errorf("%+v: %s", x.line, says)
		}
	}
	for part, p := range partsOfState {
		for i := 0; ; i++ {
			says, ok := n.keeps(lead, wire.Line{Part: part, Text: fmt.Sprint(part, i), Why: "y"})
			if ok {
				continue
			}
			count := map[string]int{wire.LineDecided: n.session(lead).Keeps.Decided, wire.LineAvoid: n.session(lead).Keeps.Avoid, wire.LineAfter: n.session(lead).Keeps.After}[part]
			if count != p.most || !strings.Contains(says, "with replaces") || !strings.Contains(says, "k") {
				t.Errorf("%s: %d lines, %s", part, count, says)
			}
			break
		}
	}
	// One that takes the place of another fits, and the page does not show the old one any more.
	if says, ok := n.keeps(lead, wire.Line{Part: wire.LineDecided, Text: "instead", Why: "y", Replaces: "k1"}); !ok {
		t.Error(says)
	}
	if slices.ContainsFunc(n.stateOf(lead).Lines, func(l wire.StateLine) bool { return l.ID == "k1" }) {
		t.Error("the old one shows")
	}
	// The same once more is there once, and lines alone leave the list as it is.
	was := len(n.stateOf(lead).Lines)
	if says, ok := n.keeps(lead, wire.Line{Part: wire.LineDecided, Text: "Instead", Why: "y"}); !ok || len(n.stateOf(lead).Lines) != was {
		t.Error(says)
	}
	if _, why := n.ask(wire.SupervisorAsk{Session: lead, Do: "tasks", Lines: []wire.Line{{Part: wire.LineDecided, Text: "alone", Why: "y", Replaces: n.stateOf(lead).Lines[0].ID}}}); why != "" || len(n.session(lead).Tasks) != 1 {
		t.Errorf("%s %+v", why, n.session(lead).Tasks)
	}
	// What the user struck out does not come in again.
	id := n.stateOf(lead).Lines[0].ID
	n.strike("phone", "", lead, id, true)
	if says, ok := n.keeps(lead, wire.Line{Part: wire.LineDecided, Text: "alone", Why: "y"}); ok || !strings.Contains(says, "struck out") {
		t.Error(says)
	}
}

// breakDisk lets every write to the file of a session fail, until it is called again.
func (n *net) breakDisk(dir, id string) (repair func()) {
	n.t.Helper()
	path := filepath.Join(dir, "sessions", id+".jsonl")
	if err := errors.Join(os.Rename(path, path+".away"), os.Mkdir(path, 0o700)); err != nil {
		n.t.Fatal(err)
	}
	return func() {
		if err := errors.Join(os.Remove(path), os.Rename(path+".away", path)); err != nil {
			n.t.Fatal(err)
		}
	}
}

func TestStateIsHeldWhileTheDiskFails(t *testing.T) {
	n, pc := supervisorNet(t)
	lead := n.begin(pc, "/w", "c", "big", wire.Lead)
	n.keeps(lead, decided("kept"))
	repair := n.breakDisk(n.srv.opt.Dir, lead)
	row := func() *wire.Keeps {
		x := []wire.Session{n.session(lead)}
		n.srv.withNeeds(x, map[string]bool{})
		return x[0].Keeps
	}
	if says, ok := n.keeps(lead, decided("held one")); ok || says != notHeld {
		t.Fatal(says)
	}
	if says, ok := n.keeps(lead, decided("held one"), avoid("held two")); ok || says != notHeld { // it gave the first one again
		t.Fatal(says)
	}
	if k := row(); k.Held != 3 || k.Decided != 1 {
		t.Errorf("%+v", k)
	}
	if n.do("phone", "", "POST", "/api/sessions/"+lead+"/state/save", nil) < 500 {
		t.Error("the button says that it is saved")
	}
	repair()
	if x := n.stateOf(lead); len(x.Held) != 2 || x.Held[1].Text != "held two" || !x.List || len(x.Lines) != 1 {
		t.Errorf("%+v", x)
	}
	if code := n.do("phone", "", "POST", "/api/sessions/"+lead+"/state/save", nil); code != 204 {
		t.Error(code)
	}
	if x, k := n.stateOf(lead), row(); len(x.Held) != 0 || len(x.Lines) != 3 || x.Lines[0].ID != "k3" || k.Held != 0 || k.Avoid != 1 {
		t.Errorf("%+v %+v", x, k)
	}
	// By itself too, and the next call of the lead takes what is held along.
	repair = n.breakDisk(n.srv.opt.Dir, lead)
	n.keeps(lead, after("held three"))
	repair()
	if n.srv.retryState(lead); n.session(lead).Keeps.After != 1 {
		t.Error("it does not try again by itself")
	}
	repair = n.breakDisk(n.srv.opt.Dir, lead)
	n.keeps(lead, after("held four"))
	repair()
	if says, ok := n.keeps(lead, after("five")); !ok || says != "Kept. The new lines are k5, k6." {
		t.Error(says)
	}
	// What waits of a session that is deleted goes with it.
	repair = n.breakDisk(n.srv.opt.Dir, lead)
	n.keeps(lead, avoid("held six"))
	repair()
	n.finish(lead, "done")
	if code := n.do("phone", "", "POST", "/api/sessions/"+lead+"/archive", map[string]bool{"archived": true}); code >= 300 {
		t.Error(code)
	}
	if x := n.stateOf(lead); len(x.Lines) != 6 || len(x.Held) != 1 {
		t.Errorf("after archiving: %+v", x)
	}
	if code := n.do("phone", "", "DELETE", "/api/sessions/"+lead, nil); code != 204 {
		t.Fatal(code)
	}
	if _, is := n.srv.states.get(lead); is || n.srv.saveState(lead) != nil {
		t.Error("something is left of it")
	}
	if left, _ := filepath.Glob(filepath.Join(n.srv.opt.Dir, "sessions", lead+"*l")); len(left) != 0 {
		t.Error(left)
	}
}

func TestStateIsStruckOutByWhoMayWrite(t *testing.T) {
	n, pc := supervisorNet(t)
	n.join("laptop", "")
	lead := n.begin(pc, "/w", "c", "big", wire.Lead)
	n.keeps(lead, decided("the plum door stays"), avoid("sand it"))
	count := func(kind string) (c int) {
		n.srv.store.Walk(lead, func(ev wire.Event) {
			if ev.Kind == kind && (kind != wire.User || ev.Pressed != "") {
				c++
			}
		})
		return c
	}
	for range 2 { // twice is once
		if code, why := n.strike("phone", "", lead, "k1", true); code != 204 {
			t.Fatal(code, why)
		}
	}
	if a, b := count(wire.Struck), count(wire.User); a != 1 || b != 1 {
		t.Errorf("%d strikes and %d messages", a, b)
	}
	for _, x := range []struct {
		peer, key, what string
		want            int
	}{{"stranger", "", "k2", 403}, {"phone", "", "k9", 409}, {"phone", "", "m999", 409}, {"phone", "", "mx", 409}, {"laptop", "", "k2", 204}} {
		if code, why := n.strike(x.peer, x.key, lead, x.what, true); code != x.want {
			t.Errorf("%+v: %d %s", x, code, why)
		}
	}
	if x := n.stateOf(lead); x.Lines[0].Off != "laptop" || x.Lines[1].Off != "phone" {
		t.Errorf("%+v", x.Lines)
	}
	evs, _ := n.srv.store.Events(lead, 0, 0, 100)
	page := n.srv.forPage(lead, evs)
	if i := slices.IndexFunc(page, func(ev wire.Event) bool { return ev.Kind == wire.Struck }); i < 0 || page[i].By != "phone" || page[i].Text != "the plum door stays" {
		t.Errorf("the page does not see who did it: %+v", page)
	}
	if slices.ContainsFunc(page, func(ev wire.Event) bool { return ev.Kind == wire.KeptLine }) {
		t.Error("the lines go to the page as steps")
	}
	// At rest nothing begins, and asking for more is of no use.
	for _, x := range n.srv.store.Pending(lead) { // the presses join the turn that runs
		n.happen(lead, wire.Event{Kind: wire.Given, ID: x.Kind + ":" + x.ID, OK: true}, wire.Event{Kind: wire.Read, ID: x.Kind + ":" + x.ID})
	}
	n.finish(lead, "done")
	if code, _ := n.strike("phone", "", lead, "k1", false); code != 204 || n.session(lead).State != wire.Idle || len(n.srv.store.Pending(lead)) != 0 {
		t.Errorf("%d, and it is %s", code, n.session(lead).State)
	}
	if code := n.do("phone", "", "POST", "/api/sessions/"+lead+"/state/keep", nil); code != 409 {
		t.Error(code)
	}
}

// A device that may not send a message to a lead without a folder may not change its state either.
func TestStateOfALeadThatADeviceMayNotWriteIn(t *testing.T) {
	p := newMover(t)
	p.id = p.session(wire.Session{Title: "lead", Account: "c", Model: "big", Role: wire.Lead, Apart: true}, "THE GOAL")
	p.got()
	p.add(wire.Event{Kind: wire.KeptLine, Line: &wire.Line{ID: "k1", Part: wire.LineDecided, Text: "x"}})
	mux := http.NewServeMux()
	who := caller{id: "other", name: "other"} // a browser beside agents
	mux.HandleFunc("POST /{id}/message", func(w http.ResponseWriter, r *http.Request) { p.srv.message(w, r, who) })
	mux.HandleFunc("POST /{id}/strike", func(w http.ResponseWriter, r *http.Request) { p.srv.strikeOut(w, r, who) })
	mux.HandleFunc("POST /{id}/keep", func(w http.ResponseWriter, r *http.Request) { p.srv.askToKeep(w, r, who) })
	mux.HandleFunc("POST /{id}/save", func(w http.ResponseWriter, r *http.Request) { p.srv.saveAgain(w, r, who) })
	was, _ := p.srv.store.Session(p.id)
	for what, body := range map[string]string{"message": `{"text":"x"}`, "strike": `{"id":"k1","off":true}`, "keep": `{}`, "save": `{}`} {
		got := httptest.NewRecorder()
		mux.ServeHTTP(got, httptest.NewRequest("POST", "/"+p.id+"/"+what, strings.NewReader(body)))
		if got.Code != 403 {
			t.Errorf("%s: %d %s", what, got.Code, got.Body)
		}
	}
	if now, _ := p.srv.store.Session(p.id); now.Last != was.Last {
		t.Error("something is written")
	}
}
