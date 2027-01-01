package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// crew is a lead under a coordinator, with sessions below it that each stand in another way, and
// sessions beside it that are nothing of it.
type crew struct {
	*tide
	boss, lead                   string
	works, asks, limited, rested string
	beside                       []string // at work: one of a person, another lead and a session of that one
}

// newCrew has the lead wait for a merge too, at rest or at work.
func newCrew(t *testing.T, atWork bool) *crew {
	t.Helper()
	k := &crew{tide: newTide(t)}
	k.boss = k.gives("", wire.Coordinator, "d")
	k.lead = k.gives(k.boss, wire.Lead, "d")
	k.rested = k.begin(k.lead, "", "/w", "d", 3)
	k.ends(k.rested)
	k.ends(k.lead)
	if _, err := k.s.store.Append(k.lead, wire.Event{Kind: wire.User, ID: store.NewID(), Text: "go on", From: k.boss, By: wire.Coordinator, Account: "d", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	k.takes(k.lead)
	k.works, k.asks, k.limited = k.gives(k.lead, "", "d"), k.gives(k.lead, "", "d"), k.gives(k.lead, "", "c")
	k.happen(k.asks, wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "make plumcake"})
	k.limit(k.limited)
	k.pier.waits(k.lead, 3)
	other := k.gives(k.boss, wire.Lead, "d")
	k.beside = []string{k.gives("", "", "d"), other, k.gives(other, "", "d")}
	if !atWork {
		k.ends(k.lead)
	}
	k.ends(k.boss)
	return k
}

func (k *crew) below() []string { return []string{k.works, k.asks, k.limited, k.rested} }

// stopsBelow presses Stop for all of it, and gives what was not reached.
func (p *pier) stopsBelow(id string) []string {
	p.t.Helper()
	code, text := p.do("phone", "POST", "/api/sessions/"+id+"/stop", map[string]bool{"below": true})
	var got map[string][]string
	if code != http.StatusOK || json.Unmarshal([]byte(text), &got) != nil || len(got) != 1 || got["left"] == nil {
		p.t.Fatal(code, text)
	}
	slices.Sort(got["left"])
	return got["left"]
}

// lasts says how many steps each has, so that a test sees that nothing changed.
func (p *pier) lasts() (out string) {
	list := p.s.store.List()
	slices.SortFunc(list, func(a, b wire.Session) int { return strings.Compare(a.ID, b.ID) })
	for _, x := range list {
		out += fmt.Sprintf("%s %d %v\n", x.ID, x.Last, x.Archived)
	}
	return out
}

// halted is the end of a turn that was stopped.
func (p *pier) halted(id string) {
	p.t.Helper()
	p.happen(id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5, Halted: true}}, wire.Event{Kind: wire.Done})
}

func (p *pier) sorted(ids ...string) []string { slices.Sort(ids); return ids }

func TestAStopWithTheSessionsBelow(t *testing.T) {
	for _, atWork := range []bool{false, true} {
		for _, below := range []bool{false, true} {
			what := fmt.Sprintf("the lead at work %v, with those below %v", atWork, below)
			k := newCrew(t, atWork)
			reports := len(k.reports(k.boss, k.lead))
			press := func() {
				t.Helper()
				if !below {
					k.must("phone", "POST", "/api/sessions/"+k.lead+"/stop", nil)
				} else if left := k.stopsBelow(k.lead); len(left) != 0 {
					t.Errorf("%s: %q was not reached", what, left)
				}
			}
			press()
			stopped := func(id string) bool { return len(k.s.store.Halting(id)) > 0 }
			if stopped(k.works) != below || stopped(k.asks) != below || (k.session(k.limited).Limit == nil) != below || stopped(k.lead) != atWork || len(k.session(k.lead).Landings) != 0 {
				t.Errorf("%s: at work %v, asks %v, at a limit %+v, the lead %v, waits for a merge %+v", what, stopped(k.works), stopped(k.asks), k.session(k.limited).Limit, stopped(k.lead), k.session(k.lead).Landings)
			}
			if x := k.session(k.rested); x.Halter != "" {
				t.Errorf("%s: one at rest was stopped", what)
			}
			for _, id := range k.beside {
				if x := k.session(id); x.Halter != "" || !busy(x) {
					t.Errorf("%s: %s is nothing of it, and was stopped", what, x.Title)
				}
			}
			was := k.lasts()
			if press(); k.lasts() != was {
				t.Errorf("%s: a second press changed something:\n%s\n%s", what, was, k.lasts())
			}

			// They end, and that wakes nobody below the coordinator.
			for _, id := range []string{k.lead, k.works, k.asks} {
				if busy(k.session(id)) {
					k.halted(id)
				}
			}
			quiet := func(when string) {
				t.Helper()
				if n := len(k.reports(k.lead, k.works)) + len(k.reports(k.lead, k.asks)) + len(k.reports(k.lead, k.limited)); n != 0 || busy(k.session(k.lead)) {
					t.Errorf("%s, %s: it heard %d times, at work %v", what, when, n, busy(k.session(k.lead)))
				}
				k.pier.hears(k.lead, what+", "+when, 0)
			}
			quiet("at the end")
			k.s.newFaults(k.pc)
			k.pier.again()
			quiet("after a new start")
			// Its coordinator hears that nothing more comes of it, once, when that is so.
			want := reports
			if below {
				want++
			}
			if n := len(k.reports(k.boss, k.lead)); n != want {
				t.Errorf("%s: the coordinator heard %d times, not %d", what, n, want)
			}

			// After a message it gets what it missed, once each.
			k.write(k.lead, "how is it?")
			for range 2 {
				k.ends(k.lead)
				k.pier.again()
			}
			for id, n := range map[string]int{k.works: 1, k.asks: 1, k.limited: want - reports, k.rested: 1} {
				if got := len(k.reports(k.lead, id)); got != n {
					t.Errorf("%s: after a message it heard %d times of %s, not %d", what, got, id, n)
				}
			}
			k.pier.hears(k.lead, what+", after a message", 1, "me/shop#3 was not merged")
		}
	}
}

// What a computer that is off has at work cannot be stopped, and the answer names it. What needs no
// agent is stopped all the same.
func TestAStopBelowWithAComputerThatIsOff(t *testing.T) {
	for _, atWork := range []bool{false, true} {
		k := newCrew(t, atWork)
		k.off()
		want := []string{k.works, k.asks}
		if atWork {
			k.s.store.Append(k.lead, wire.Event{Kind: wire.Landing, Landing: &wire.Land{ID: k.session(k.lead).Landings[0].ID, State: wire.LandCancelled}})
			want = append(want, k.lead)
		}
		if left := k.stopsBelow(k.lead); !slices.Equal(left, k.sorted(want...)) {
			t.Errorf("at work %v: %q was not reached, and it has to be %q", atWork, left, want)
		}
		if x := k.session(k.lead); (x.Halter == "") != atWork || k.session(k.limited).Limit != nil {
			t.Errorf("at work %v: the lead was stopped by %q, the one at a limit %+v", atWork, x.Halter, k.session(k.limited).Limit)
		}
		if code, text := k.do("phone", "POST", "/api/sessions/"+k.works+"/stop", nil); code != http.StatusConflict || text != "this computer is not reachable" {
			t.Errorf("that one alone: %d %s", code, text)
		}
		k.on()
		if len(k.s.store.Halting(k.works)) != 0 {
			t.Error("it was stopped after all")
		}
		if left := k.stopsBelow(k.lead); len(left) != 0 || len(k.s.store.Halting(k.works)) == 0 || len(k.s.store.Halting(k.asks)) == 0 {
			t.Errorf("at work %v: once it is back %q was not reached", atWork, left)
		}
	}
}

// All that Workmate tells a lead by itself waits for a message once a person stopped it, also a lead at
// rest of which nothing is at work, and one without a coordinator.
func TestALeadThatAPersonStoppedHearsNothing(t *testing.T) {
	for what, does := range map[string]struct {
		begin, news func(k *tide, kid string)
	}{
		"a session ends":          {func(k *tide, kid string) {}, func(k *tide, kid string) { k.ends(kid) }},
		"its checks end":          {func(k *tide, kid string) { k.ends(kid) }, func(k *tide, kid string) { k.looks(kid, ci(3, "c1", ciPassed)) }},
		"a long wait for a limit": {func(k *tide, kid string) { k.used("c", "seven_day", 100, 50*time.Hour) }, func(k *tide, kid string) { k.limit(kid) }},
	} {
		for _, over := range []string{"", wire.Coordinator} {
			for _, own := range []bool{false, true} {
				k := newTide(t)
				boss := ""
				if over != "" {
					boss = k.gives("", over, "d")
				}
				lead := k.gives(boss, wire.Lead, "d")
				kid := k.begin(lead, "", "/w", "c", 3)
				does.begin(k, kid)
				k.ends(lead)
				if over != "" {
					k.ends(boss)
				}
				if own { // in a turn that its agent began by itself
					k.happen(lead, wire.Event{Kind: wire.Text, Text: "I go on."})
				}
				_, before := k.told(lead)
				k.must("phone", "POST", "/api/sessions/"+lead+"/stop", nil)
				if own {
					k.happen(lead, wire.Event{Kind: wire.Done})
				}
				does.news(k, kid)
				k.pier.again()
				k.news()
				if _, now := k.told(lead); len(now) != len(before) || busy(k.session(lead)) {
					t.Errorf("%s, under %q, in its own turn %v: it heard %d times, at work %v", what, over, own, len(now)-len(before), busy(k.session(lead)))
				}
				k.write(lead, "how is it?")
				for range 2 {
					k.ends(lead)
					k.pier.again()
				}
				if _, now := k.told(lead); len(now) != len(before)+1 {
					t.Errorf("%s, under %q, in its own turn %v: after a message it heard %d times", what, over, own, len(now)-len(before))
				}
			}
		}
	}
}

// A report that waits for the turn that is stopped does not begin the next one. The lead gets it anew
// after a message.
func TestAReportThatWaitedWhenALeadWasStopped(t *testing.T) {
	for what, x := range map[string]struct {
		joins bool
		ends  func(k *tide, lead, name string)
	}{
		"an older app": {false, func(k *tide, lead, name string) {
			k.halted(lead)
			k.happen(lead, wire.Event{Kind: wire.Got, ID: name}, wire.Event{Kind: wire.Done})
		}},
		"an app that lets it join": {true, func(k *tide, lead, name string) {
			k.happen(lead, wire.Event{Kind: wire.TakeBack, ID: name, OK: true, Why: wire.OrderStopped})
			k.halted(lead)
		}},
	} {
		k := newTide(t)
		k.lets(x.joins)
		lead := k.gives("", wire.Lead, "d")
		kid := k.gives(lead, "", "d")
		k.ends(kid)
		name := store.CommandID(k.s.store.Pending(lead)[0])
		k.happen(lead, wire.Event{Kind: wire.Got, ID: wire.Has + name, Cuts: true})
		drain(k.l)
		k.must("phone", "POST", "/api/sessions/"+lead+"/stop", nil)
		if !slices.ContainsFunc(drain(k.l), func(c wire.Command) bool { return c.Type == "stop" && slices.Contains(c.Only, name) }) {
			t.Errorf("%s: the app does not hear that the report was stopped", what)
		}
		x.ends(k, lead, name)
		k.pier.again()
		if busy(k.session(lead)) || len(k.reports(lead, kid)) != 1 {
			t.Errorf("%s: at work %v, %d reports", what, busy(k.session(lead)), len(k.reports(lead, kid)))
		}
		k.write(lead, "how is it?")
		for range 2 {
			k.ends(lead)
			k.pier.again()
		}
		if n := len(k.reports(lead, kid)) - len(k.s.store.Never(lead)); n != 1 {
			t.Errorf("%s: after a message it heard %d times", what, n)
		}
	}
}

func TestArchiveWithTheSessionsBelow(t *testing.T) {
	archive := func(k *crew, id string, body map[string]bool) (int, string) {
		return k.do("phone", "POST", "/api/sessions/"+id+"/archive", body)
	}
	all := map[string]bool{"ok": true, "below": true}
	refused := func(k *crew, what string) {
		t.Helper()
		was := k.lasts()
		if code, text := archive(k, k.lead, all); code != http.StatusConflict || !strings.Contains(text, "still at work") || strings.Contains(text, k.works) {
			t.Errorf("%s: %d %s", what, code, text)
		}
		if k.lasts() != was {
			t.Errorf("%s: something changed", what)
		}
	}
	k := newCrew(t, true)
	refused(k, "all at work")
	k.ends(k.lead)
	refused(k, "two at work")
	k.halted(k.works)
	k.ends(k.lead)
	refused(k, "one asks")
	k.must("phone", "POST", "/api/sessions/"+k.asks+"/stop", nil)
	k.halted(k.asks)
	k.ends(k.lead)

	// One at a limit and a merge that waits are no work, as for each alone.
	k.away(k.rested, true)
	k.ends(k.lead)
	k.ends(k.boss)
	if k.session(k.limited).Limit == nil || len(k.session(k.lead).Landings) != 1 {
		t.Fatal("nothing waits")
	}
	rested, reports := k.session(k.rested).Last, len(k.reports(k.boss, k.lead))
	if code, text := archive(k, k.lead, all); code != http.StatusNoContent {
		t.Fatal(code, text)
	}
	for _, id := range append(k.below(), k.lead) {
		if x := k.session(id); !x.Archived || x.Limit != nil || len(x.Landings) != 0 {
			t.Errorf("%s: archived %v, %+v %+v", x.Title, x.Archived, x.Limit, x.Landings)
		}
	}
	if k.session(k.rested).Last != rested {
		t.Error("one that was away already was put away again")
	}
	for _, id := range append(k.beside, k.boss) {
		if k.session(id).Archived {
			t.Errorf("%s is nothing of it, and was put away", k.session(id).Title)
		}
	}
	was := k.lasts()
	if code, text := archive(k, k.lead, all); code != http.StatusNoContent || k.lasts() != was {
		t.Errorf("again: %d %s", code, text)
	}
	k.ends(k.boss)
	k.pier.again()
	if n := len(k.reports(k.boss, k.lead)) - reports; n != 1 {
		t.Errorf("the coordinator heard it %d times", n)
	}

	// Only that one, as before, and what is asked in no other way.
	k = newCrew(t, false)
	if code, text := archive(k, k.lead, map[string]bool{"ok": true}); code != http.StatusNoContent || !k.session(k.lead).Archived || !busy(k.session(k.works)) || k.session(k.rested).Archived {
		t.Errorf("alone: %d %s", code, text)
	}
	was = k.lasts()
	if code, _ := archive(k, k.lead, map[string]bool{"below": true}); code != http.StatusBadRequest {
		t.Errorf("take it back with those below: %d", code)
	}
	if code, _ := archive(k, k.boss, all); code != http.StatusBadRequest {
		t.Errorf("a coordinator: %d", code)
	}
	if code, _ := k.do("phone", "POST", "/api/sessions/"+k.boss+"/stop", map[string]bool{"below": true}); code != http.StatusBadRequest {
		t.Errorf("a stop of a coordinator: %d", code)
	}
	if k.lasts() != was {
		t.Error("what was refused changed something")
	}
}

// A computer that is off does not hold an archive up, as for one session.
func TestArchiveBelowWithAComputerThatIsOff(t *testing.T) {
	k := newCrew(t, false)
	k.off()
	k.must("phone", "POST", "/api/sessions/"+k.lead+"/archive", map[string]bool{"ok": true, "below": true})
	for _, id := range append(k.below(), k.lead) {
		if !k.session(id).Archived {
			t.Errorf("%s is not put away", id)
		}
	}
}

// A browser on a computer that an agent uses can stop all of it, and put nothing away. A session on a
// local model is named only by its ID, and a private thread is no part of it.
func TestWhoStopsAndArchivesBelow(t *testing.T) {
	wire.OpenPrivates(t)
	n := newNet(t)
	pc := n.join("pc", "key")
	for _, x := range []string{"browser-on-pc", "phone"} {
		n.join(x, "")
	}
	hello := withPrivates
	hello.Addrs, hello.Folders = []string{"addr-of-browser-on-pc"}, []string{"/w"}
	_, cut := n.connect("pc", "key", hello)
	private := n.private(pc)
	before := len(n.privateSteps(private))
	begin := func(parent, role string, own bool) string {
		id, _, err := n.srv.store.Create(wire.Session{Title: "plumcake", Computer: pc, Folder: "/w", Account: "a", Role: role, Parent: parent, Own: own}, "hi", "me")
		if err != nil {
			t.Fatal(err)
		}
		n.happen(id, wire.Event{Kind: wire.Got, ID: store.CommandID(n.srv.store.Pending(id)[0]), OK: true})
		return id
	}
	lead := begin("", wire.Lead, false)
	kid := begin(lead, "", true)
	post := func(peer, path string, body any) (int, string) {
		t.Helper()
		resp := n.request(t.Context(), peer, "", "POST", "/api/sessions/"+lead+path, body)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, strings.TrimSpace(string(b))
	}
	n.do("pc", "key", "POST", "/api/app/sessions/"+kid+"/desk", wire.Desktop{State: wire.DeskLive, Program: "Notes"})
	all := map[string]bool{"ok": true, "below": true}
	if code, text := post("browser-on-pc", "/archive", all); code != http.StatusForbidden || text != errInUse {
		t.Errorf("archive beside the agent: %d %s", code, text)
	}
	if code, text := post("browser-on-pc", "/stop", all); code != http.StatusOK || text != `{"left":[]}` || len(n.srv.store.Halting(kid)) == 0 {
		t.Errorf("stop beside the agent: %d %s", code, text)
	}
	cut()
	n.until("the computer is off", func() bool { return n.srv.linkOf(pc) == nil })
	code, text := post("phone", "/stop", all)
	var got struct{ Left []string }
	if json.Unmarshal([]byte(text), &got); code != http.StatusOK || len(got.Left) != 2 || !slices.Contains(got.Left, kid) || strings.Contains(text, "plum") {
		t.Errorf("stop on a phone: %d %s", code, text)
	}
	if code, text := post("phone", "/archive", all); code != http.StatusNoContent || !n.session(kid).Archived {
		t.Errorf("archive on a phone: %d %s", code, text)
	}
	if now := len(n.privateSteps(private)); now != before {
		t.Errorf("the private thread has %d steps, and had %d", now, before)
	}
}

// The end of a key change waits in the same way, and the app tells it again.
func TestAStoppedLeadHearsOfAKeyChangeLater(t *testing.T) {
	k := newKeyNet(t, true)
	lead := k.begin(k.pc, "/w", "c", "big", wire.Lead)
	k.finish(lead, "I wait")
	if code := k.do("phone", "", "POST", "/api/sessions/"+lead+"/stop", nil); code != http.StatusNoContent {
		t.Fatal(code)
	}
	end, was := wire.KeyTell{ID: "one", Session: lead, End: laid.StillWorks}, k.session(lead).Last
	if code, text := k.said("pc", "key", "POST", "/api/app/keychanges/tell", end); code != http.StatusConflict || k.session(lead).Last != was {
		t.Errorf("%d %s", code, text)
	}
	k.write(lead, "go on")
	if code, text := k.said("pc", "key", "POST", "/api/app/keychanges/tell", end); code != http.StatusNoContent {
		t.Errorf("after a person wrote: %d %s", code, text)
	}
}

// So does what a private task of it came to.
func TestAStoppedLeadHearsOfAPrivateTaskLater(t *testing.T) {
	k := newAskNet(t)
	lead := k.begin(k.pc, "/w", "c", "big", wire.Lead)
	k.finish(lead, "I wait")
	if code := k.do("phone", "", "POST", "/api/sessions/"+lead+"/stop", nil); code != http.StatusNoContent {
		t.Fatal(code)
	}
	ask := privateAsk{ID: "one", Session: lead, Computer: k.pc}
	if k.srv.tellAsker(ask, "it is done") || !k.srv.asker(ask) {
		t.Error("it hears it while it is stopped, or never")
	}
	k.write(lead, "go on")
	if !k.srv.tellAsker(ask, "it is done") {
		t.Error("it does not hear it after a message")
	}
}

// stoppedAtRest is a lead that a person stopped while it only waited, and a session below it that ended
// since. So it has something to hear.
func stoppedAtRest(t *testing.T) (p *tide, boss, lead, kid string) {
	t.Helper()
	p = newTide(t)
	boss = p.gives("", wire.Coordinator, "d")
	lead = p.gives(boss, wire.Lead, "d")
	kid = p.gives(lead, "", "d")
	p.ends(lead)
	p.ends(boss)
	p.must("phone", "POST", "/api/sessions/"+lead+"/stop", nil)
	p.ends(kid)
	p.ends(boss)
	return p, boss, lead, kid
}

// stays holds a lead to being at rest, stopped, and without the report. After a message it gets that, once.
func (p *tide) stays(what, lead, kid string) {
	p.t.Helper()
	for _, when := range []string{"at once", "after a new start"} {
		if x := p.session(lead); busy(x) || x.Limit != nil || !stoppedLead(x) || len(p.reports(lead, kid)) != 0 {
			p.t.Errorf("%s, %s: %s, waits %+v, stopped by %q, %d reports", what, when, x.State, x.Limit, x.Halter, len(p.reports(lead, kid)))
		}
		p.pier.again()
	}
	p.write(lead, "how is it?")
	for range 2 {
		p.ends(lead)
		p.pier.again()
	}
	if n := len(p.reports(lead, kid)); n != 1 {
		p.t.Errorf("%s: after a message it heard %d times", what, n)
	}
}

// Workmate itself lets nothing go on in a lead that was stopped: not after an update, and not after a
// usage limit.
func TestWorkmateLetsNoStoppedLeadGoOn(t *testing.T) {
	full := func(p *tide) { p.s.hitLimit(seat{p.pc, "d"}, "m", hitLimit, p.at) }
	own := wire.Event{Kind: wire.Text, Text: "My command has ended."}
	for what, does := range map[string]func(p *tide, lead string){
		"an update ended its command": func(p *tide, lead string) {
			p.updating(map[string][]string{lead: {"npm run dev"}})
			p.updated()
		},
		"the same, and its account is used up": func(p *tide, lead string) {
			full(p)
			p.updating(map[string][]string{lead: {"npm run dev"}})
			p.updated()
			p.later(51 * time.Hour)
		},
		"an update in a turn of its own": func(p *tide, lead string) {
			p.happen(lead, own)
			p.updating(nil)
			p.happen(lead, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Detail: "These did not run: x"})
			p.updated()
		},
		"a limit in a turn of its own": func(p *tide, lead string) {
			p.happen(lead, own, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done, Text: hitLimit})
			p.later(51 * time.Hour)
		},
	} {
		p, _, lead, kid := stoppedAtRest(t)
		does(p, lead)
		p.stays(what, lead, kid)
	}
}

// A summary is no message: the lead stays stopped after it.
func TestASummaryDoesNotWakeAStoppedLead(t *testing.T) {
	p, _, lead, kid := stoppedAtRest(t)
	p.happen(lead, wire.Event{Kind: wire.Agent, ID: "talk", Account: "d"}, wire.Event{Kind: wire.Measured, Context: &wire.Context{Used: 5, Size: 10}})
	p.must("phone", "POST", "/api/sessions/"+lead+"/compact", map[string]string{})
	p.takes(lead)
	p.happen(lead, wire.Event{Kind: wire.Compacted}, wire.Event{Kind: wire.Done})
	p.stays("a summary", lead, kid)
}

// A message of its coordinator is one.
func TestAStoppedLeadGoesOnForItsCoordinator(t *testing.T) {
	p, boss, lead, kid := stoppedAtRest(t)
	p.write(boss, "let it go on")
	p.takes(boss)
	if code, text := p.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: boss, Do: "send", To: lead, Text: "go on"}); code != http.StatusOK {
		t.Fatal(code, text)
	}
	if x := p.session(lead); !busy(x) || x.Halter != "" {
		t.Errorf("%s, stopped by %q", x.State, x.Halter)
	}
	p.ends(lead)
	if n := len(p.reports(lead, kid)); n != 1 {
		t.Errorf("it heard %d times", n)
	}
}

// Its agent can still begin a turn by itself, when a command in the background ends. It sets nobody to
// work then.
func TestAStoppedLeadSetsNobodyToWork(t *testing.T) {
	asks := func(lead, kid string) map[string]wire.SupervisorAsk {
		return map[string]wire.SupervisorAsk{"start": {Session: lead, Do: "start", Text: "x"}, "send": {Session: lead, Do: "send", To: kid, Text: "x"}}
	}
	// It was stopped at rest.
	p, _, lead, kid := stoppedAtRest(t)
	p.looks(kid, ci(3, "c1", ciRuns))
	p.happen(lead, wire.Event{Kind: wire.Text, Text: "My command has ended."})
	was := p.lasts()
	for do, q := range asks(lead, kid) {
		if code, text := p.do("pc", "POST", "/api/app/lead", q); code != http.StatusBadRequest || !strings.Contains(text, "was stopped") {
			t.Errorf("%s: %d %s", do, code, text)
		}
	}
	if p.lasts() != was {
		t.Error("something began")
	}
	if got := p.asks(wire.MayLand{Session: lead, Repo: "me/shop", Number: 3, Commit: "c1", Base: "main"}); got.Do != wire.LandOver || !strings.Contains(got.Why, "stopped") {
		t.Errorf("a merge that waits: %+v", got)
	}
	p.happen(lead, wire.Event{Kind: wire.Done})
	p.write(lead, "go on")
	p.takes(lead)
	if code, text := p.do("pc", "POST", "/api/app/lead", asks(lead, kid)["start"]); code != http.StatusOK {
		t.Errorf("after a message: %d %s", code, text)
	}

	// It is stopped in such a turn, while a call of it waits for its place.
	for _, do := range []string{"start", "send"} {
		p = newTide(t)
		lead = p.gives("", wire.Lead, "d")
		kid = p.gives(lead, "", "d")
		p.ends(kid)
		p.ends(lead)
		p.happen(lead, wire.Event{Kind: wire.Text, Text: "My command has ended."})
		before := p.session(lead)
		if left := p.stopsBelow(lead); len(left) != 0 {
			t.Errorf("%q was not reached", left)
		}
		was := p.lasts()
		if got, err := p.s.supervised(before, p.l, asks(lead, kid)[do]); err == nil || !strings.Contains(err.Error(), "was stopped") || p.lasts() != was {
			t.Errorf("%s after Stop: %+v %v", do, got, err)
		}
	}
}

// A stopped lead merges nothing, in no turn. The server is asked just before the merge, so a Stop that
// comes while it is being asked counts too.
func TestAStoppedLeadMergesNothing(t *testing.T) {
	merges := func(p *tide, me wire.Session) string {
		_, err := p.s.supervised(me, p.l, wire.SupervisorAsk{Session: me.ID, Do: "merge", Repo: "me/shop", Number: 3, Commit: "c1"})
		if err != nil {
			return err.Error()
		}
		return ""
	}
	p, boss, lead, kid := stoppedAtRest(t)
	p.looks(kid, ci(3, "c1", wire.ChecksPassed))
	p.happen(lead, wire.Event{Kind: wire.Text, Text: "My command has ended."})
	if why := merges(p, p.session(lead)); !strings.Contains(why, "was stopped") {
		t.Errorf("in a turn of its own: %q", why)
	}
	p.happen(lead, wire.Event{Kind: wire.Done})
	p.write(lead, "go on")
	p.takes(lead)
	if why := merges(p, p.session(lead)); why != "" {
		t.Errorf("after a message: %q", why)
	}
	p.ends(lead) // and what it missed
	p.write(lead, "and merge it")
	p.takes(lead)

	before := p.session(lead) // as it was when the request came in
	p.must("phone", "POST", "/api/sessions/"+lead+"/stop", nil)
	if why := merges(p, before); !strings.Contains(why, "was stopped") {
		t.Errorf("stopped while it asked: %q", why)
	}
	p.halted(lead)
	p.write(boss, "let it go on")
	p.takes(boss)
	if _, err := p.s.supervised(p.session(boss), p.l, wire.SupervisorAsk{Session: boss, Do: "send", To: lead, Text: "merge it"}); err != nil {
		t.Fatal(err)
	}
	p.takes(lead)
	if why := merges(p, p.session(lead)); why != "" {
		t.Errorf("after a message of its coordinator: %q", why)
	}
}

// ownStops gives the Stops on the line that name no message.
func (p *tide) ownStops() []wire.Command {
	return slices.DeleteFunc(only(drain(p.l), "stop"), func(c wire.Command) bool { return len(c.Only) > 0 })
}

// What a stopped lead left in the background can end, and then its agent begins a turn by itself. That
// is stopped each time, until somebody writes in it.
func TestWhatAStoppedLeadBeginsItselfIsStopped(t *testing.T) {
	own := wire.Event{Kind: wire.Text, Text: "My command has ended."}
	p, boss, lead, _ := stoppedAtRest(t)
	p.l.hello.Presses = true
	drain(p.l)
	stopped := func(what string) {
		t.Helper()
		p.happen(lead, wire.Event{Kind: wire.Tool, ID: "sub", Parent: "task", Tool: "Read"})
		if list := p.ownStops(); len(list) != 0 {
			t.Errorf("%s: a subagent that still ran was stopped: %+v", what, list)
		}
		p.happen(lead, own)
		list := p.ownStops()
		if len(list) != 1 || list[0].Session != lead || list[0].ID == "" {
			t.Fatalf("%s: the app got %+v", what, list)
		}
		p.happen(lead, own)
		p.happen(lead, wire.Event{Kind: wire.Got, ID: "stop:" + list[0].ID})
		p.happen(lead, own) // it takes a moment to end
		if list := p.ownStops(); len(list) != 0 {
			t.Errorf("%s: it is stopped again: %+v", what, list)
		}
		p.halted(lead)
		if x := p.session(lead); x.State != wire.Idle || !stoppedLead(x) || x.Halter != "phone" {
			t.Errorf("%s: %s, stopped by %q", what, x.State, x.Halter)
		}
	}
	stopped("the first time")
	stopped("once more")
	p.pier.again()
	stopped("after a new start")
	p.write(lead, "go on")
	p.takes(lead)
	p.ends(lead)
	drain(p.l)
	p.happen(lead, own)
	if list := p.ownStops(); len(list) != 0 {
		t.Errorf("after a message: %+v", list)
	}
	p.happen(lead, wire.Event{Kind: wire.Done})

	// Its coordinator can stop it too, and lets it go on with a message.
	p.write(boss, "stop it")
	p.takes(boss)
	p.write(lead, "one more thing")
	p.takes(lead)
	ask := func(do string) {
		t.Helper()
		if _, err := p.s.supervised(p.session(boss), p.l, wire.SupervisorAsk{Session: boss, Do: do, To: lead, Text: "go on"}); err != nil {
			t.Fatal(err)
		}
	}
	ask("stop")
	p.halted(lead)
	drain(p.l)
	p.happen(lead, own)
	if list := p.ownStops(); len(list) != 1 {
		t.Errorf("stopped by its coordinator: %+v", list)
	}
	p.halted(lead)
	ask("send")
	p.takes(lead)
	p.ends(lead)
	drain(p.l)
	p.happen(lead, own)
	if list := p.ownStops(); len(list) != 0 {
		t.Errorf("after a message of its coordinator: %+v", list)
	}
}

// Who was not stopped goes on by itself as before, and so does an ordinary session.
func TestWhoMayBeginATurnByItself(t *testing.T) {
	own := wire.Event{Kind: wire.Text, Text: "My command has ended."}
	p := newTide(t)
	p.l.hello.Presses = true
	lead := p.gives("", wire.Lead, "d")
	kid := p.gives(lead, "", "d")
	p.ends(lead)
	drain(p.l)
	p.happen(lead, own)
	p.happen(lead, wire.Event{Kind: wire.Done})
	p.ends(kid)
	if n := len(p.reports(lead, kid)); n != 1 || !busy(p.session(lead)) {
		t.Errorf("a lead that was not stopped heard %d times, %s", n, p.session(lead).State)
	}
	alone := p.gives("", "", "d")
	p.must("phone", "POST", "/api/sessions/"+alone+"/stop", nil)
	p.halted(alone)
	if x := p.session(alone); x.Halter == "" {
		t.Error("it was not stopped")
	}
	drain(p.l)
	p.happen(alone, own)
	if list := p.ownStops(); len(list) != 0 {
		t.Errorf("an ordinary session: %+v", list)
	}
}

// A message can come just when the command of a stopped lead ends. It is never stopped along: either it
// was first and nothing is stopped, or the app hears of the Stop before the message.
func TestAMessageJustWhenAStoppedLeadBegins(t *testing.T) {
	own := []wire.Posted{{Event: wire.Event{Kind: wire.Text, Text: "My command has ended.", Src: "late", N: 1}}}
	for _, how := range []string{"the message is first", "the turn is first", "together"} {
		for range map[bool]int{false: 1, true: 30}[how == "together"] {
			p, _, lead, _ := stoppedAtRest(t)
			p.l.hello.Presses = true
			drain(p.l)
			own[0].Session = lead
			begins := func() { p.do("pc", "POST", "/api/app/events", own) }
			writes := func() { p.do("phone", "POST", "/api/sessions/"+lead+"/messages", map[string]string{"text": "go on"}) }
			switch how {
			case "the message is first":
				writes()
				begins()
			case "the turn is first":
				begins()
				writes()
			default:
				var both sync.WaitGroup
				both.Go(begins)
				both.Go(writes)
				both.Wait()
			}
			list := only(drain(p.l), "stop", wire.User)
			at := slices.IndexFunc(list, func(c wire.Command) bool { return c.Type == wire.User && strings.Contains(c.Text, "go on") })
			stop := slices.IndexFunc(list, func(c wire.Command) bool { return c.Type == "stop" })
			if at < 0 || stop > at || how == "the message is first" && stop >= 0 || how == "the turn is first" && stop < 0 {
				t.Errorf("%s: the app got %+v", how, list)
			}
			if x := p.session(lead); x.Halter != "" || !busy(x) {
				t.Errorf("%s: %s, stopped by %q", how, x.State, x.Halter)
			}
		}
	}
}
