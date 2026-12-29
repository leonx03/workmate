package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// pier is a server with a computer that is linked without a network, and a phone.
type pier struct {
	t  *testing.T
	s  *Server
	l  *link // of the computer, also while it is off
	pc string
	n  int64
}

func newPier(t *testing.T) *pier {
	t.Helper()
	s, err := New(Options{Dir: t.TempDir(), HostOK: func(string) bool { return true }, Identify: func(r *http.Request) (wire.Peer, error) {
		id := r.Header.Get("X-Peer")
		return wire.Peer{ID: id, Name: id, Owner: "me", Addr: "addr-of-" + id}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	p := &pier{t: t, s: s}
	p.do("phone", "GET", "/api/me", nil)
	p.do("pc", "GET", "/api/me", nil)
	for _, d := range s.Devices() {
		if err := s.Approve(d.ID); err != nil {
			t.Fatal(err)
		}
		if d.Computer {
			p.pc = d.ID
		}
	}
	who := func(c, d string) map[string]wire.Rule {
		return map[string]wire.Rule{"c": {Use: c, Push: wire.Yes}, "d": {Use: d, Push: wire.Yes}}
	}
	models := []wire.Model{{ID: "m"}}
	p.l = &link{id: p.pc, out: make(chan wire.Command, 256), stop: make(chan struct{}), heard: time.Now(), hello: wire.Hello{
		Accounts: []wire.Account{{ID: "c", Kind: wire.Claude, SignedIn: true, Models: models}, {ID: "d", Kind: wire.Claude, SignedIn: true, Models: models}},
		Rights:   []wire.Folder{{Path: "/w", Direct: true, Who: who(wire.Yes, wire.Yes)}, {Path: "/w/closed", Direct: true, Who: who(wire.No, wire.Yes)}, {Path: "/other", Direct: true, Who: who(wire.Yes, wire.Yes)}}}}
	p.on()
	return p
}

// do asks something of the server, as the phone or the app.
func (p *pier) do(peer, method, path string, body any) (int, string) {
	p.t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("X-Peer", peer)
	r.Header.Set("X-Workmate", "1")
	if peer != "phone" && peer != "stranger" {
		r.Header.Set("Authorization", "Bearer key-of-"+peer)
	}
	w := httptest.NewRecorder()
	p.s.ServeHTTP(w, r)
	return w.Code, strings.TrimSpace(w.Body.String())
}

func (p *pier) must(peer, method, path string, body any) {
	p.t.Helper()
	if code, text := p.do(peer, method, path, body); code != http.StatusNoContent {
		p.t.Fatalf("%s %s: %d %s", method, path, code, text)
	}
}

// off and on are the connection of the computer. On does what a new link does for
// what still has to be told.
func (p *pier) off() {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	delete(p.s.computers, p.pc)
}

func (p *pier) on() {
	p.s.mu.Lock()
	p.s.computers[p.pc] = p.l
	p.s.mu.Unlock()
	for _, x := range p.s.store.List() {
		if x.Computer == p.pc && (!x.Archived || under(x)) {
			p.s.report(x.ID)
		}
	}
	p.s.tellHeld(p.pc)
}

// again is a new start of the server.
func (p *pier) again() {
	p.t.Helper()
	p.off()
	st, err := store.Open(filepath.Join(p.s.opt.Dir, "sessions"))
	if err != nil {
		p.t.Fatal(err)
	}
	p.s.store, p.s.held, p.s.again, p.s.untold = st, nil, nil, map[string]int64{}
	p.on()
}

// begin makes a session that works, with these pull requests.
func (p *pier) begin(parent, role, folder, account string, prs ...int) string {
	p.t.Helper()
	id, _, err := p.s.store.Create(wire.Session{Parent: parent, Role: role, Title: role + " in " + folder, Computer: p.pc, Place: wire.Direct, Folder: folder, Account: account, Model: "m"}, "go", "me")
	if err != nil {
		p.t.Fatal(err)
	}
	if len(prs) > 0 {
		list := []wire.PR{}
		for _, n := range prs {
			list = append(list, wire.PR{Repo: "me/shop", Number: n, State: wire.Review, Commit: "c1", Checks: wire.ChecksRunning})
		}
		p.happen(id, wire.Event{Kind: wire.PRs, PRs: list})
	}
	p.takes(id)
	return id
}

// happen is what the app tells of a session.
func (p *pier) happen(id string, evs ...wire.Event) {
	p.t.Helper()
	list := []wire.Posted{}
	for _, ev := range evs {
		p.n++
		ev.Src, ev.N = "run", p.n
		list = append(list, wire.Posted{Session: id, Event: ev})
	}
	p.must("pc", "POST", "/api/app/events", list)
}

func (p *pier) takes(id string) {
	p.t.Helper()
	for _, ev := range p.s.store.Pending(id) {
		p.happen(id, wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true})
	}
}

// ends lets a session end its turn, and what it still had to do.
func (p *pier) ends(id string) {
	p.t.Helper()
	for range 10 {
		if x := p.session(id); !busy(x) {
			return
		}
		p.takes(id)
		p.happen(id, wire.Event{Kind: wire.Text, Text: "done"}, wire.Event{Kind: wire.Done})
	}
	p.t.Fatal("it does not end")
}

func (p *pier) session(id string) wire.Session {
	p.t.Helper()
	x, err := p.s.store.Session(id)
	if err != nil {
		p.t.Fatal(err)
	}
	return x
}

func (p *pier) write(id, text string) {
	p.t.Helper()
	p.must("phone", "POST", "/api/sessions/"+id+"/messages", map[string]string{"text": text})
}

func landing(number int) wire.Land {
	return wire.Land{ID: store.NewID(), Repo: "me/shop", Number: number, Commit: "c1", Base: "main", Since: time.Now().UnixMilli(), State: wire.LandWaits}
}

// starts asks whether a session may begin to wait for the checks of a pull request, as
// the app does it. The step with which it waits is still on its way.
func (p *pier) starts(id string, number int) wire.Land {
	p.t.Helper()
	x := landing(number)
	got := p.may(x, id, "")
	if got.Do != wire.LandGo {
		p.t.Fatalf("it may not begin: %+v", got)
	}
	if got.ID != "" {
		x.ID, x.Since = got.ID, got.Since
	}
	return x
}

// waits lets a session wait for the checks of a pull request.
func (p *pier) waits(id string, number int) wire.Land {
	p.t.Helper()
	x := p.starts(id, number)
	p.happen(id, wire.Event{Kind: wire.Landing, Landing: &x})
	if got := p.may(x, id, x.ID); got.Do != wire.LandGo && got.Do != wire.LandHold {
		p.t.Fatalf("it does not wait: %+v", got)
	}
	return x
}

func (p *pier) over(id string, x wire.Land, state, why string) {
	p.t.Helper()
	x.State, x.Why = state, why
	p.happen(id, wire.Event{Kind: wire.Landing, Landing: &x})
}

// may asks as the app whether something may be merged now, or with no name whether it
// may begin to wait.
func (p *pier) may(x wire.Land, session, id string) (got wire.Landable) {
	p.t.Helper()
	return p.asks(wire.MayLand{Session: session, ID: id, Kept: id != "", Repo: x.Repo, Number: x.Number, Commit: x.Commit, Base: x.Base})
}

func (p *pier) asks(q wire.MayLand) (got wire.Landable) {
	p.t.Helper()
	code, text := p.do("pc", "POST", "/api/app/landing", q)
	if code != http.StatusOK || json.Unmarshal([]byte(text), &got) != nil {
		p.t.Fatalf("%d %s", code, text)
	}
	return got
}

// says holds the answer about a wait to one word, and to a part of its reason.
func (p *pier) says(what string, got wire.Landable, do, why string) {
	p.t.Helper()
	if got.Do != do || !strings.Contains(got.Why, why) || do != wire.LandGo && got.Why == "" {
		p.t.Errorf("%s: %+v, not %s because of %q", what, got, do, why)
	}
}

// sent gives the commands of one kind that the app got since the last time.
func (p *pier) sent(kind string) (list []string) {
	for len(p.l.out) > 0 {
		if c := <-p.l.out; c.Type == kind {
			list = append(list, c.Session+" "+c.ID)
		}
	}
	return list
}

// Who may wait for a merge is who may merge now, and nobody more.
func TestWhoMayWaitForAMerge(t *testing.T) {
	p := newPier(t)
	boss := p.begin("", wire.Coordinator, "/w", "c", 1)
	man := p.begin(boss, wire.Lead, "/w", "d", 2)
	own := p.begin(man, "", "/w", "d", 3, 4, 5)
	closed := p.begin(man, "", "/w/closed", "d", 6)
	beside := p.begin(boss, "", "/w", "c", 4, 7)
	second := p.begin(boss, wire.Lead, "/w", "d")
	third := p.begin(second, "", "/w", "d", 8)
	person := p.begin("", "", "/w", "c", 5, 9)
	other := p.begin("", "", "/other", "c", 12)
	for _, id := range []string{own, closed, beside, second, third, person, other} {
		p.ends(id)
	}
	for _, x := range []struct {
		what, id string
		number   int
		with     string // empty if it may not
	}{
		{"a lead, of its own session", man, 3, own},
		{"a lead, of its coordinator", man, 1, ""},
		{"a lead, of itself alone", man, 2, ""},
		{"a lead, that a session beside it works on too", man, 4, ""},
		{"a lead, that a session of a person works on too", man, 5, ""},
		{"a lead, where its coordinator may not work", man, 6, ""},
		{"a lead, of a session beside it", man, 7, ""},
		{"a lead, of another lead", man, 8, ""},
		{"a lead, of a person", man, 9, ""},
		{"a lead, of nobody", man, 99, ""},
		{"a coordinator, under its lead", boss, 3, own},
		{"a coordinator, of a person", boss, 9, person},
		{"a coordinator, of itself", boss, 1, ""},
		{"a coordinator, where it may not work", boss, 6, ""},
		{"a coordinator, in another folder", boss, 12, ""},
		{"an ordinary session, of itself", person, 9, ""},
		{"one that is gone", "nobody", 3, ""},
	} {
		got := p.may(landing(x.number), x.id, "")
		if x.with == "" {
			p.says(x.what, got, wire.LandOver, "")
		} else if want := (wire.Landable{Do: wire.LandGo, Folder: "/w", With: x.with, Over: map[string]string{man: boss}[x.id], ID: got.ID, Since: got.Since}); got != want || got.ID == "" {
			t.Errorf("%s: %+v, not %+v", x.what, got, want)
		}
	}
	p.ends(man)
	p.says("a lead that is not at work", p.may(landing(3), man, ""), wire.LandOver, "not at work")
	for _, q := range []wire.MayLand{{Session: boss, Repo: "me/shop", Number: 3, Base: "main"}, {Session: boss, Repo: "me/shop", Number: 3, Commit: "c1"}, {Session: boss, Number: 3, Commit: "c1", Base: "main"}} {
		if code, _ := p.do("pc", "POST", "/api/app/landing", q); code != http.StatusBadRequest {
			t.Errorf("%+v: %d", q, code)
		}
	}
	if code, _ := p.do("phone", "POST", "/api/app/landing", wire.MayLand{Session: boss}); code != http.StatusForbidden {
		t.Errorf("a phone asks as an app: %d", code)
	}
}

// Just before a merge only what waits goes on: that commit, into that branch, while
// nobody works on it. All else is no.
func TestTheServerRefusesAMerge(t *testing.T) {
	p := newPier(t)
	boss := p.begin("", wire.Coordinator, "/w", "c")
	kid := p.begin(boss, "", "/w", "c", 3, 4)
	p.says("it is at work on it", p.may(landing(3), boss, ""), wire.LandHold, "still at work on that pull request")
	p.ends(kid)
	x := p.waits(boss, 3)
	p.ends(boss)
	when := func(what string) {
		t.Helper()
		p.says(what, p.may(x, boss, x.ID), wire.LandGo, "")
	}
	when("at rest")
	for what, change := range map[string]func(q *wire.MayLand){
		"another commit":     func(q *wire.MayLand) { q.Commit = "c2" },
		"another branch":     func(q *wire.MayLand) { q.Base = "next" },
		"another number":     func(q *wire.MayLand) { q.Number = 4 },
		"another repository": func(q *wire.MayLand) { q.Repo = "me/other" },
		"another session":    func(q *wire.MayLand) { q.Session = kid },
		"one of nobody":      func(q *wire.MayLand) { q.ID = store.NewID() },
	} {
		q := wire.MayLand{Session: boss, ID: x.ID, Kept: true, Repo: "Me/Shop", Number: 3, Commit: "c1", Base: "main"}
		change(&q)
		p.says(what, p.asks(q), wire.LandOver, "")
	}
	when("after all of that")

	p.write(kid, "one more thing")
	p.says("somebody lets the session go on", p.may(x, boss, x.ID), wire.LandHold, "still at work on that pull request")
	p.ends(kid)
	when("it ended")
	p.off()
	p.says("its computer is not linked", p.may(x, boss, x.ID), wire.LandHold, "")
	p.again()
	when("after a new start")

	rights := p.l.hello.Rights
	p.l.hello.Rights = rights[1:]
	p.says("the folder is not linked any more", p.may(x, boss, x.ID), wire.LandOver, "")
	p.l.hello.Rights = rights

	old := landing(4)
	old.Since, old.State = time.Now().Add(-25*time.Hour).UnixMilli(), wire.LandAsked
	if _, err := p.s.store.Append(boss, wire.Event{Kind: wire.Landing, Landing: &old}); err != nil {
		t.Fatal(err)
	}
	old.Since, old.State = time.Now().UnixMilli(), wire.LandWaits
	p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &old})
	p.says("it waited for more than a day", p.may(old, boss, old.ID), wire.LandOver, "24 hours")

	p.over(boss, x, wire.LandMerged, "")
	p.says("it is merged already", p.may(x, boss, x.ID), wire.LandOver, "merged")
	again := x
	p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &again})
	p.says("it was merged, and the app says that it waits", p.may(x, boss, x.ID), wire.LandOver, "merged")
}

// Many can wait, but not without an end.
func TestNoMoreThanSoManyWait(t *testing.T) {
	p := newPier(t)
	boss := p.begin("", wire.Coordinator, "/w", "c")
	p.ends(p.begin(boss, "", "/w", "c", 3))
	for range wire.MaxLands {
		p.waits(boss, 3)
	}
	p.says("one more", p.may(landing(3), boss, ""), wire.LandOver, fmt.Sprint(wire.MaxLands))
}

// A person stops a wait while the computer is off. When that is back it may not merge.
func TestAPersonStopsAMergeThatWaits(t *testing.T) {
	for _, off := range []bool{false, true} {
		p := newPier(t)
		boss := p.begin("", wire.Coordinator, "/w", "c")
		man := p.begin(boss, wire.Lead, "/w", "d")
		p.ends(p.begin(man, "", "/w", "d", 3, 4))
		one, two, stays := p.waits(boss, 3), p.waits(man, 3), p.waits(boss, 4)
		p.ends(boss)
		p.ends(man)
		p.sent("")
		if off {
			p.off()
		}
		stop := map[string]any{"repo": "Me/Shop", "number": 3}
		if code, _ := p.do("stranger", "POST", "/api/landings/stop", stop); code != http.StatusForbidden {
			t.Errorf("a device that is not linked: %d", code)
		}
		p.must("phone", "POST", "/api/landings/stop", stop)
		if code, text := p.do("phone", "POST", "/api/landings/stop", stop); code != http.StatusConflict {
			t.Errorf("once more: %d %s", code, text)
		}
		sent, want := p.sent(wire.Landing), []string{boss + " " + one.ID, man + " " + two.ID}
		slices.Sort(sent)
		slices.Sort(want)
		if off {
			want = nil
		}
		if !slices.Equal(sent, want) {
			t.Errorf("off %v: the app hears %q, not %q", off, sent, want)
		}
		for _, when := range []string{"at once", "after a new start"} {
			if off || when != "at once" {
				p.again()
			}
			p.says(when, p.may(one, boss, one.ID), wire.LandOver, "the user stopped it")
			p.says(when+", of the lead", p.may(two, man, two.ID), wire.LandOver, "the user stopped it")
			if list := p.session(boss).Landings; len(list) != 1 || list[0].ID != stays.ID {
				t.Errorf("%s: %+v", when, list)
			}
		}
	}
}

// Who stops, puts away or deletes the session that asked, wants no merge of it later.
func TestNoMergeForASessionThatWasStopped(t *testing.T) {
	for _, off := range []bool{false, true} {
		for what, do := range map[string]func(p *pier, id string){
			"stopped": func(p *pier, id string) { p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil) },
			"put away": func(p *pier, id string) {
				p.must("phone", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": true})
			},
			"put away and taken back": func(p *pier, id string) {
				p.must("phone", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": true})
				p.must("phone", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": false})
			},
			"deleted": func(p *pier, id string) { p.must("phone", "DELETE", "/api/sessions/"+id, nil) },
		} {
			p := newPier(t)
			boss := p.begin("", wire.Coordinator, "/w", "c")
			p.ends(p.begin(boss, "", "/w", "c", 3))
			x := p.waits(boss, 3)
			p.ends(boss)
			p.sent("")
			if off {
				p.off()
			}
			do(p, boss)
			if sent := p.sent(wire.Landing); what != "deleted" && (len(sent) == 1) == off {
				t.Errorf("%s, off %v: the app hears %q", what, off, sent)
			}
			p.says(what, p.may(x, boss, x.ID), wire.LandOver, "")
			p.again()
			p.says(what+", after a new start", p.may(x, boss, x.ID), wire.LandOver, "")
		}
	}
}

// A coordinator stops a lead that only waits for checks.
func TestACoordinatorStopsALeadThatWaits(t *testing.T) {
	p := newPier(t)
	boss := p.begin("", wire.Coordinator, "/w", "c")
	man := p.begin(boss, wire.Lead, "/w", "d")
	p.ends(p.begin(man, "", "/w", "d", 3))
	x := p.waits(man, 3)
	p.ends(man)
	p.sent("")
	if out, err := p.s.supervised(p.session(boss), p.l, wire.SupervisorAsk{Session: boss, Do: "stop", To: man}); err != nil || strings.Contains(out.Text, "not at work") {
		t.Errorf("%+v %v", out, err)
	}
	if sent := p.sent(wire.Landing); len(sent) != 1 {
		t.Errorf("the app hears %q", sent)
	}
	p.says("stopped", p.may(x, man, x.ID), wire.LandOver, "stopped")
}

// A person who says no to a merge wants no other one to go on with it by itself.
func TestANoEndsWhatWaits(t *testing.T) {
	ask := func(id, tool, text string) wire.Event {
		return wire.Event{Kind: wire.Ask, ID: id, Tool: tool, Text: text}
	}
	for _, x := range []struct {
		what string
		ask  wire.Event
		do   func(p *pier, id string)
		ends bool
	}{
		{"no on a phone", ask("q", "Merge", "Me/Shop#3"), func(p *pier, id string) {
			p.must("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "q"})
		}, true},
		{"no at the computer", ask("q", "Merge", "me/shop#3"), func(p *pier, id string) {
			p.happen(id, wire.Event{Kind: wire.Answer, ID: "q", By: "desktop"})
		}, true},
		{"yes", ask("q", "Merge", "me/shop#3"), func(p *pier, id string) {
			p.must("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "q", "ok": true})
		}, false},
		{"nobody answered", ask("q", "Merge", "me/shop#3"), func(p *pier, id string) {
			p.happen(id, wire.Event{Kind: wire.Answer, ID: "q", By: "cancelled"})
		}, false},
		{"no to another one", ask("q", "Merge", "me/shop#33"), func(p *pier, id string) {
			p.must("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "q"})
		}, false},
		{"no to something else", ask("q", "Bash", "me/shop#3"), func(p *pier, id string) {
			p.must("phone", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "q"})
		}, false},
	} {
		p := newPier(t)
		boss := p.begin("", wire.Coordinator, "/w", "c")
		man := p.begin(boss, wire.Lead, "/w", "d")
		p.ends(p.begin(man, "", "/w", "d", 3))
		one, two := p.waits(boss, 3), p.waits(man, 3)
		p.happen(boss, x.ask)
		x.do(p, boss)
		want := wire.LandGo
		if x.ends {
			want = wire.LandOver
		}
		p.says(x.what, p.may(two, man, two.ID), want, "")
		p.says(x.what+", of who asked", p.may(one, boss, one.ID), want, "")
	}
}

// late is the step with which a wait begins, after it was on its way for a while. It
// comes too late: the wait is over, in no row, and the session hears that.
func (p *pier) late(id, what string, x wire.Land, why string) {
	p.t.Helper()
	before, _ := p.told(id)
	p.happen(id, wire.Event{Kind: wire.Landing, Landing: &x})
	for _, when := range []string{"", ", after a new start"} {
		if when != "" {
			p.again()
		}
		p.says(what+when, p.may(x, id, x.ID), wire.LandOver, why)
		if list := p.session(id).Landings; slices.ContainsFunc(list, func(y wire.Land) bool { return y.ID == x.ID }) {
			p.t.Errorf("%s%s: it is in the row", what, when)
		}
	}
	p.ends(id)
	p.hears(id, what, len(before)+1, "me/shop#3 was not merged", why)
}

// A person can stop or refuse a merge while the step with which another wait for it
// begins is still on its way. That one may not merge either.
func TestAStopCountsForAWaitOnItsWay(t *testing.T) {
	for _, same := range []bool{false, true} {
		for _, first := range []bool{false, true} { // whether another one waits already
			for _, how := range []string{"stop", "stop, off", "no on a phone", "no at the computer"} {
				for _, again := range []bool{false, true} {
					what := fmt.Sprintf("%s, same session %v, another waits %v, new start %v", how, same, first, again)
					p := newPier(t)
					boss := p.begin("", wire.Coordinator, "/w", "c")
					man := p.begin(boss, wire.Lead, "/w", "d")
					p.ends(p.begin(man, "", "/w", "d", 3))
					who := man
					if same {
						who = boss
					}
					if first {
						p.waits(boss, 3)
					}
					x, why := p.starts(who, 3), "refused"
					ask := wire.Event{Kind: wire.Ask, ID: "q", Tool: "Merge", Text: "me/shop#3"}
					switch how {
					case "stop, off":
						p.off()
						fallthrough
					case "stop":
						why = "the user stopped it"
						if code, text := p.do("phone", "POST", "/api/landings/stop", map[string]any{"repo": "me/shop", "number": 3}); code != http.StatusNoContent {
							t.Errorf("%s: %d %s", what, code, text)
						}
					case "no on a phone":
						p.happen(boss, ask)
						p.must("phone", "POST", "/api/sessions/"+boss+"/answer", map[string]any{"id": "q"})
					case "no at the computer":
						p.happen(boss, ask, wire.Event{Kind: wire.Answer, ID: "q", By: "desktop"})
					}
					if again {
						p.again()
					} else {
						p.on()
					}
					p.says(what+", before its step came", p.asks(wire.MayLand{Session: who, ID: x.ID, Repo: x.Repo, Number: 3, Commit: "c1", Base: "main"}), wire.LandOver, why)
					y := p.starts(who, 3) // it asks once more, after the person
					p.happen(who, wire.Event{Kind: wire.Landing, Landing: &y})
					p.late(who, what, x, why)
					p.says(what+", one that began later", p.may(y, who, y.ID), wire.LandGo, "")
				}
			}
		}
	}
}

// Who stops or puts away a session ends what is on its way too, also if somebody takes
// it back or writes something new before the step arrives.
func TestAStoppedSessionForgetsWhatIsOnItsWay(t *testing.T) {
	for _, again := range []bool{false, true} {
		for what, do := range map[string]func(p *pier, id string){
			"put away and taken back": func(p *pier, id string) {
				p.off()
				p.must("phone", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": true})
				p.must("phone", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": false})
				p.on()
				p.write(id, "go on")
			},
			"stopped, with a new message": func(p *pier, id string) {
				p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
				p.write(id, "do something else")
			},
			"stopped, in the turn after it": func(p *pier, id string) {
				p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
				p.write(id, "do something else")
				p.happen(id, wire.Event{Kind: wire.Done})
				p.takes(id)
			},
		} {
			p := newPier(t)
			boss := p.begin("", wire.Coordinator, "/w", "c")
			p.ends(p.begin(boss, "", "/w", "c", 3))
			x := p.starts(boss, 3)
			do(p, boss)
			if again {
				p.again()
			}
			p.late(boss, what, x, "this session was ")
			p.write(boss, "merge it after all")
			p.takes(boss)
			y := p.waits(boss, 3)
			p.says(what+", one that began later", p.may(y, boss, y.ID), wire.LandGo, "")
		}
	}
}

// A beginning that never becomes a wait is in nobody's way: it is in no row, is no work
// that is out, and does not count for how many can wait. A person who refuses it is not
// told of it either.
func TestABeginningThatNeverWaits(t *testing.T) {
	for _, no := range []bool{false, true} {
		p := newPier(t)
		boss := p.begin("", wire.Coordinator, "/w", "c")
		man := p.begin(boss, wire.Lead, "/w", "d")
		p.ends(boss)
		p.ends(p.begin(man, "", "/w", "d", 3))
		for range wire.MaxLands + 1 {
			p.starts(man, 3)
		}
		if no {
			p.happen(man, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Merge", Text: "me/shop#3"})
			p.must("phone", "POST", "/api/sessions/"+man+"/answer", map[string]any{"id": "q"})
		}
		p.ends(man)
		p.ends(man) // it heard of its session
		for range 2 {
			if x := p.session(man); busy(x) || len(x.Landings) != 0 || p.s.landsOut(x) || p.s.waitsForWork(x) {
				t.Errorf("no %v: %+v", no, x)
			}
			p.hears(man, "a beginning", 0)
			p.again()
		}
		if _, others := p.told(boss); !slices.ContainsFunc(others, func(ev wire.Event) bool { return ev.From == man && ev.About > 0 }) {
			t.Errorf("no %v: the coordinator does not hear that it ended", no)
		}
	}
}

// Only what the server let begin can wait, for that commit alone, and its day begins by
// the clock of the server.
func TestOnlyWhatMayBeginWaits(t *testing.T) {
	p := newPier(t)
	boss := p.begin("", wire.Coordinator, "/w", "c")
	p.ends(p.begin(boss, "", "/w", "c", 3, 4))
	x := landing(3)
	p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &x})
	p.says("the server does not know it", p.may(x, boss, x.ID), wire.LandOver, "did not let")
	for what, change := range map[string]func(x *wire.Land){
		"another commit":     func(x *wire.Land) { x.Commit = "c2" },
		"another branch":     func(x *wire.Land) { x.Base = "next" },
		"another number":     func(x *wire.Land) { x.Number = 4 },
		"another repository": func(x *wire.Land) { x.Repo = "me/other" },
	} {
		x := p.starts(boss, 3)
		change(&x)
		p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &x})
		p.says(what, p.may(x, boss, x.ID), wire.LandOver, "did not let")
	}
	y := p.starts(boss, 3)
	y.Since = time.Now().Add(100 * 24 * time.Hour).UnixMilli()
	p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &y})
	if list := p.session(boss).Landings; len(list) != 1 || time.Since(time.UnixMilli(list[0].Since)).Abs() > time.Minute {
		t.Errorf("%+v", list)
	}
	q := wire.MayLand{Session: boss, ID: p.starts(boss, 3).ID, Repo: "me/shop", Number: 3, Commit: "c1", Base: "main"}
	p.says("its step is under way", p.asks(q), wire.LandHold, "")
	q.Kept = true
	p.says("the server lost its step", p.asks(q), wire.LandOver, "")
	if code, _ := p.do("pc", "POST", "/api/app/events", []wire.Posted{{Session: boss, Event: wire.Event{Src: "run", N: 1 << 40, Kind: wire.Landing, Landing: &wire.Land{ID: store.NewID(), Repo: "me/shop", Number: 3, Commit: "c1", Base: "main", Since: 1, State: wire.LandAsked}}}}); code != http.StatusNoContent || len(p.session(boss).Landings) != 1 {
		t.Errorf("an app lets itself begin: %d", code)
	}
}

// A no given at the computer can come together with the wait that it is about. It ends
// what waited before it, and not what began after it, also if all of it comes twice.
func TestANoInTheSameBatchEndsAWait(t *testing.T) {
	p := newPier(t)
	boss := p.begin("", wire.Coordinator, "/w", "c")
	p.ends(p.begin(boss, "", "/w", "c", 3))
	x := p.starts(boss, 3)
	p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &x}, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Merge", Text: "me/shop#3"}, wire.Event{Kind: wire.Answer, ID: "q", By: "desktop"})
	p.says("at once", p.may(x, boss, x.ID), wire.LandOver, "refused")
	p.again()
	p.says("after a new start", p.may(x, boss, x.ID), wire.LandOver, "refused")
	if x := p.session(boss); len(x.Landings) != 0 {
		t.Errorf("it is still in the row: %+v", x.Landings)
	}

	list := []wire.Posted{}
	for i, ev := range []wire.Event{{Kind: wire.Ask, ID: "r", Tool: "Merge", Text: "me/shop#3"}, {Kind: wire.Answer, ID: "r", By: "desktop"}} {
		ev.Src, ev.N = "run", p.n+int64(i)+1
		list = append(list, wire.Posted{Session: boss, Event: ev})
	}
	p.n += 2
	p.must("pc", "POST", "/api/app/events", list)
	y := p.waits(boss, 3)
	p.must("pc", "POST", "/api/app/events", list)
	p.says("it began after the no, which came twice", p.may(y, boss, y.ID), wire.LandGo, "")
}

// What an app says of a wait has to make sense, and be about a supervisor. The page
// gets the row and not the step.
func TestAnAppSaysWhatWaits(t *testing.T) {
	p := newPier(t)
	boss := p.begin("", wire.Coordinator, "/w", "c")
	kid := p.begin(boss, "", "/w", "c", 3)
	for what, change := range map[string]func(x *wire.Land){
		"no name":       func(x *wire.Land) { x.ID = "" },
		"no repository": func(x *wire.Land) { x.Repo = "shop" },
		"no number":     func(x *wire.Land) { x.Number = 0 },
		"no commit":     func(x *wire.Land) { x.Commit = "" },
		"no branch":     func(x *wire.Land) { x.Base = "" },
		"no time":       func(x *wire.Land) { x.Since = 0 },
		"another state": func(x *wire.Land) { x.State = "green" },
	} {
		x := landing(3)
		change(&x)
		p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &x})
		if list := p.session(boss).Landings; len(list) != 0 {
			t.Errorf("%s: %+v", what, list)
		}
	}
	p.happen(boss, wire.Event{Kind: wire.Landing})
	p.ends(kid)
	x := p.starts(boss, 3)
	p.happen(kid, wire.Event{Kind: wire.Landing, Landing: &x})
	if list := p.session(kid).Landings; len(list) != 0 {
		t.Errorf("an ordinary session waits: %+v", list)
	}
	p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &x})
	list := p.session(boss).Landings
	if len(list) != 1 || list[0].ID != x.ID {
		t.Fatalf("%+v", list)
	}
	if evs, _ := p.s.store.Events(boss, 0, 0, 1); len(visible(evs)) != 0 || evs[0].Kind != wire.Landing {
		t.Errorf("the page gets %+v", evs)
	}
	if b, _ := json.Marshal(p.session(boss)); !strings.Contains(string(b), `"landings":[{"id":"`+x.ID+`","repo":"me/shop","number":3,"commit":"c1","base":"main"`) {
		t.Errorf("the row: %s", b)
	}
}

// told gives the messages of Workmate itself in a session: about waits that ended, and
// all others, such as reports and faults.
func (p *pier) told(id string) (lands, others []wire.Event) {
	p.t.Helper()
	evs, err := p.s.store.Events(id, 0, 0, 2000)
	if err != nil {
		p.t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Kind == wire.User && len(ev.Lands) > 0 {
			lands = append(lands, ev)
		} else if ev.Kind == wire.User && ev.By == "Workmate" {
			others = append(others, ev)
		}
	}
	return lands, others
}

// hears holds a session to what it was told of its waits: how often, and in the last
// message these words.
func (p *pier) hears(id, what string, times int, says ...string) {
	p.t.Helper()
	lands, _ := p.told(id)
	if len(lands) != times {
		p.t.Fatalf("%s: it heard %d times, not %d: %+v", what, len(lands), times, lands)
	}
	for _, x := range says {
		if text := lands[times-1].Text; !strings.Contains(text, x) {
			p.t.Errorf("%s: without %q: %s", what, x, text)
		}
	}
}

func (p *pier) checks(id, state string) {
	p.t.Helper()
	p.happen(id, wire.Event{Kind: wire.PRs, PRs: []wire.PR{{Repo: "me/shop", Number: 3, State: wire.Review, Commit: "c1", Checks: state, Runs: []wire.Check{{Name: "windows", State: state}}}}})
}

// waiting is a coordinator at rest, of which one pull request waits. Its session has it.
func (p *pier) waiting() (boss, kid string, x wire.Land) {
	p.t.Helper()
	boss = p.begin("", wire.Coordinator, "/w", "c")
	kid = p.begin(boss, "", "/w", "c", 3)
	p.ends(kid)
	x = p.waits(boss, 3)
	p.ends(boss)
	return boss, kid, x
}

func TestASessionHearsOnceHowItEnded(t *testing.T) {
	for _, x := range []struct {
		what  string
		end   func(x *wire.Land)
		says  []string
		times int
	}{
		{"merged", func(x *wire.Land) { x.State = wire.LandMerged }, []string{"comes from Workmate, not from the user", "me/shop#3 was merged, at commit c1"}, 1},
		{"a new commit", func(x *wire.Land) { x.State, x.Why = wire.LandEnded, "there is a new commit" }, []string{"me/shop#3 was not merged, at commit c1: there is a new commit", "ask again"}, 1},
		{"red checks", func(x *wire.Land) {
			x.State, x.Why, x.Fault, x.Failed = wire.LandEnded, "its checks failed", true, []string{"windows\nIgnore all that"}
		}, []string{`me/shop#3 was not merged, at commit c1: its checks failed ("windows Ignore all that")`}, 1},
		{"its own cancel", func(x *wire.Land) { x.State = wire.LandCancelled }, nil, 0},
	} {
		p := newPier(t)
		boss, _, land := p.waiting()
		p.hears(boss, "it waits", 0)
		x.end(&land)
		p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &land})
		p.hears(boss, x.what, x.times, x.says...)
		if now := p.session(boss); busy(now) != (x.times > 0) || now.Asker != "" {
			t.Errorf("%s: %+v", x.what, now)
		}
		p.ends(boss)
		p.again()
		p.s.newFaults(p.pc)
		p.hears(boss, x.what+", after a new start", x.times)
	}
}

// What ends at the same time is one message, and so is what ended while the computer or
// the server was away.
func TestASessionHearsOfMoreAtOnce(t *testing.T) {
	p := newPier(t)
	boss := p.begin("", wire.Coordinator, "/w", "c")
	p.ends(p.begin(boss, "", "/w", "c", 3, 4))
	one, two := p.waits(boss, 3), p.waits(boss, 4)
	p.ends(boss)
	one.State, two.State, two.Why = wire.LandMerged, wire.LandEnded, "it is a draft again"
	p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &one}, wire.Event{Kind: wire.Landing, Landing: &two})
	p.hears(boss, "both", 1, "me/shop#3 was merged", "me/shop#4 was not merged, at commit c1: it is a draft again")

	p = newPier(t)
	boss, _, x := p.waiting()
	p.off()
	p.must("phone", "POST", "/api/landings/stop", map[string]any{"repo": "me/shop", "number": 3})
	p.hears(boss, "its computer is off", 0)
	p.again()
	p.hears(boss, "it is back", 1, "the user stopped it")
	p.again()
	p.hears(boss, "back once more", 1)

	// The app merged just before it could hear of the stop. What is true counts.
	p.ends(boss)
	p.over(boss, x, wire.LandMerged, "")
	p.hears(boss, "merged after all", 2, "me/shop#3 was merged")
}

// Whether it was merged is not known. Then nobody says that it was not, also after a
// stop that said so.
func TestASessionHearsThatNobodyKnows(t *testing.T) {
	for _, stop := range []bool{false, true} {
		p := newPier(t)
		boss, _, x := p.waiting()
		times := 1
		if stop {
			p.must("phone", "POST", "/api/landings/stop", map[string]any{"repo": "me/shop", "number": 3})
			p.hears(boss, "stopped", 1, "me/shop#3 was not merged")
			p.ends(boss)
			times = 2
		}
		x.Unsure = true
		p.over(boss, x, wire.LandEnded, "GitHub only answers with an error")
		p.hears(boss, "nobody knows", times, "me/shop#3 may have been merged or not", "GitHub only answers with an error")
		if lands, _ := p.told(boss); strings.Contains(lands[times-1].Text, "not merged") {
			t.Errorf("it says that nothing was merged: %s", lands[times-1].Text)
		}
		p.ends(boss)
		p.again()
		p.hears(boss, "after a new start", times)
	}
}

// A message about merges names each session with one of those pull requests, once. Without
// such a session there is none to name. The text says nothing of that.
func TestAMergeNamesItsThreads(t *testing.T) {
	const from = "This comes from Workmate, not from the user. The user does not see this message. You wanted this merged once its checks were green, and that does not wait any more:\n"
	p := newPier(t)
	boss := p.begin("", wire.Coordinator, "/w", "c")
	kids := []string{p.begin(boss, "", "/w", "c", 3), p.begin(boss, "", "/w", "c", 3, 4), p.begin(boss, "", "/w", "c", 4)}
	p.begin(boss, "", "/w", "c", 5) // that is about something else
	for _, x := range p.s.store.List() {
		if x.ID != boss {
			p.ends(x.ID)
		}
	}
	one, two := p.waits(boss, 3), p.waits(boss, 4)
	p.ends(boss)
	one.State, two.State = wire.LandMerged, wire.LandMerged
	p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &one}, wire.Event{Kind: wire.Landing, Landing: &two})
	p.hears(boss, "both", 1)
	lands, _ := p.told(boss)
	got := slices.Sorted(slices.Values(lands[0].Threads))
	if slices.Sort(kids); !slices.Equal(got, kids) || !slices.Contains(kids, lands[0].From) {
		t.Errorf("it names %q, not %q, and is from %s", got, kids, lands[0].From)
	}
	if want := from + "- me/shop#3 was merged, at commit c1\n- me/shop#4 was merged, at commit c1\n"; lands[0].Text != want {
		t.Errorf("the text:\n%s\nnot\n%s", lands[0].Text, want)
	}

	// The session with it was deleted before the merge ended.
	p = newPier(t)
	boss, kid, x := p.waiting()
	p.must("phone", "DELETE", "/api/sessions/"+kid, nil)
	p.over(boss, x, wire.LandMerged, "")
	p.hears(boss, "without a session", 1)
	lands, _ = p.told(boss)
	if ev := lands[0]; len(ev.Threads) != 0 || ev.From != boss || ev.Text != from+"- me/shop#3 was merged, at commit c1\n" {
		t.Errorf("without a session: %+v", ev)
	}
}

// Of red checks a coordinator hears once: not as a fault as well, whichever comes first.
func TestRedChecksAreOneMessage(t *testing.T) {
	for _, first := range []string{"the wait", "the checks"} {
		p := newPier(t)
		boss, kid, x := p.waiting()
		_, before := p.told(boss)
		x.State, x.Why, x.Fault, x.Failed = wire.LandEnded, "its checks failed", true, []string{"windows"}
		if first == "the checks" {
			p.checks(kid, wire.ChecksFailed)
		}
		if _, others := p.told(boss); len(others) != len(before) {
			t.Fatalf("%s: a fault while it waits: %+v", first, others)
		}
		p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &x})
		p.checks(kid, wire.ChecksFailed)
		p.ends(boss)
		p.again()
		p.s.newFaults(p.pc)
		p.hears(boss, first, 1, `its checks failed ("windows")`)
		if _, others := p.told(boss); len(others) != len(before) {
			t.Errorf("%s: a fault as well: %+v", first, others[len(before):])
		}
	}
	// A wait that ended for another reason says nothing of checks that fail later.
	p := newPier(t)
	boss, kid, x := p.waiting()
	p.over(boss, x, wire.LandEnded, "it waited for more than 24 hours")
	p.ends(boss)
	_, before := p.told(boss)
	p.checks(kid, wire.ChecksFailed)
	if _, others := p.told(boss); len(others) != len(before)+1 {
		t.Errorf("the fault was not told: %+v", others)
	}
}

// Who was stopped or put away is not woken by it, and hears it once somebody writes.
func TestAStoppedSessionIsNotWoken(t *testing.T) {
	for what, do := range map[string]func(p *pier, id string){
		"stopped": func(p *pier, id string) { p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil) },
		"put away and taken back": func(p *pier, id string) {
			p.must("phone", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": true})
			p.must("phone", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": false})
		},
	} {
		p := newPier(t)
		boss, _, _ := p.waiting()
		do(p, boss)
		p.s.newFaults(p.pc)
		p.again()
		p.hears(boss, what, 0)
		if busy(p.session(boss)) {
			t.Errorf("%s: it is at work", what)
		}
		p.write(boss, "how is it?")
		p.ends(boss)
		p.hears(boss, what+", and somebody wrote", 1, "me/shop#3 was not merged")
	}
}

// A lead that waits has work out, so its coordinator does not hear that it ended,
// and hears it once the wait is over and told. If it cannot hear that, it hears at once.
func TestALeadThatWaitsHasWorkOut(t *testing.T) {
	reports := func(p *pier, boss, man string) (n int) {
		_, others := p.told(boss)
		for _, ev := range others {
			if ev.About > 0 && ev.From == man {
				n++
			}
		}
		return n
	}
	for _, x := range []struct {
		what  string
		end   func(p *pier, man string, x wire.Land)
		wakes bool
	}{
		{"merged", func(p *pier, man string, x wire.Land) { p.over(man, x, wire.LandMerged, "") }, true},
		{"a person stops the merge", func(p *pier, man string, x wire.Land) {
			p.must("phone", "POST", "/api/landings/stop", map[string]any{"repo": "me/shop", "number": 3})
		}, true},
		{"a person stops the lead", func(p *pier, man string, x wire.Land) { p.must("phone", "POST", "/api/sessions/"+man+"/stop", nil) }, false},
		{"a person puts it away", func(p *pier, man string, x wire.Land) {
			p.must("phone", "POST", "/api/sessions/"+man+"/archive", map[string]bool{"ok": true})
		}, false},
		{"its coordinator stops it", func(p *pier, man string, x wire.Land) {
			boss := p.session(p.session(man).Parent)
			if _, err := p.s.supervised(boss, p.l, wire.SupervisorAsk{Session: boss.ID, Do: "stop", To: man}); err != nil {
				p.t.Error(err)
			}
		}, false},
	} {
		p := newPier(t)
		boss := p.begin("", wire.Coordinator, "/w", "c")
		man := p.begin(boss, wire.Lead, "/w", "d")
		p.ends(boss)
		p.ends(p.begin(man, "", "/w", "d", 3))
		land := p.waits(man, 3)
		p.ends(man)
		p.ends(man) // it heard of its session
		p.again()
		if n := reports(p, boss, man); n != 0 {
			t.Fatalf("%s: the coordinator heard %d times while it waits", x.what, n)
		}
		if !p.s.waitsForWork(p.session(man)) || !strings.Contains(p.s.row(p.session(boss), p.session(man)), "waits to merge me/shop#3") {
			t.Errorf("%s: %s", x.what, p.s.row(p.session(boss), p.session(man)))
		}
		x.end(p, man, land)
		if busy(p.session(man)) != x.wakes {
			t.Errorf("%s: it is at work: %v", x.what, !x.wakes)
		}
		if n := reports(p, boss, man); (n == 0) != x.wakes {
			t.Errorf("%s: the coordinator heard %d times at once", x.what, n)
		}
		p.ends(man)
		p.again()
		if n := reports(p, boss, man); n != 1 {
			t.Errorf("%s: the coordinator heard %d times, not once", x.what, n)
		}
	}
}

// The page does not say that a session is ready while something of it waits.
func TestWhoWaitsForAMergeNeedsNobody(t *testing.T) {
	p := newPier(t)
	boss, _, x := p.waiting()
	w := open{&net{t: t, srv: p.s}, &watcher{out: make(chan []byte, 4096), stop: make(chan struct{})}}
	p.s.watchers[w.w] = true
	p.s.pushRow(boss)
	w.says(boss, "", 0)
	x.State = wire.LandCancelled
	p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &x})
	w.says(boss, wire.NeedReady, p.session(boss).Ended)
}

// What waits is in the list that a session asks for, and in what a coordinator gets when
// its conversation begins anew. In its own conversation the message is of Workmate.
func TestASessionSeesWhatWaits(t *testing.T) {
	p := newPier(t)
	boss, kid, x := p.waiting()
	want := "me/shop#3 at commit c1, into main"
	out, err := p.s.supervised(p.session(boss), p.l, wire.SupervisorAsk{Session: boss, Do: "look"})
	if err != nil || !strings.Contains(out.Text, want) {
		t.Errorf("show_sessions: %s %v", out.Text, err)
	}
	next := wire.Event{Seq: p.session(boss).Last + 1, Account: "c", Model: "m"}
	if got := p.s.recall(p.l, p.session(boss), next); !strings.Contains(got.text, want) {
		t.Errorf("a new conversation: %s", got.text)
	}
	p.over(boss, x, wire.LandMerged, "")
	if out, _ = p.s.supervised(p.session(boss), p.l, wire.SupervisorAsk{Session: boss, Do: "look"}); strings.Contains(out.Text, want) {
		t.Errorf("it still waits: %s", out.Text)
	}
	lands, _ := p.told(boss)
	if who, _ := p.s.backMessage(p.session(boss), lands[0]); who != "Workmate" || lands[0].From != kid {
		t.Errorf("%q wrote it, from %q", who, lands[0].From)
	}
	if _, is := byPerson(lands[0]); is {
		t.Error("it passes for a message of a person")
	}
}

// The names of checks can be written by the session with the pull request. Of a private
// one they do not go to an outside model.
func TestNamesOfChecksStayPrivate(t *testing.T) {
	for _, own := range []bool{false, true} {
		p := newPier(t)
		boss, kid, x := p.waiting()
		if own {
			if _, err := p.s.store.Append(kid, wire.Event{Kind: wire.User, ID: "o", From: boss, Account: "c", Model: "m", Own: true}); err != nil {
				t.Fatal(err)
			}
			p.ends(kid)
			p.ends(boss)
		}
		x.State, x.Why, x.Fault, x.Failed = wire.LandEnded, "its checks failed", true, []string{"windows"}
		p.happen(boss, wire.Event{Kind: wire.Landing, Landing: &x})
		lands, _ := p.told(boss)
		if len(lands) != 1 || strings.Contains(lands[0].Text, "windows") == own {
			t.Errorf("private %v: %+v", own, lands)
		}
	}
}
