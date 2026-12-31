package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// ci is a pull request of which the checks are like this, for this commit.
func ci(number int, commit, state string) wire.PR {
	p := wire.PR{Repo: "me/shop", Number: number, Title: "A title", State: wire.Review, Commit: commit, Checks: state}
	if state != "" {
		p.Runs = []wire.Check{{Name: "windows", State: state}}
	}
	return p
}

func (p *pier) looks(id string, list ...wire.PR) {
	p.t.Helper()
	p.happen(id, wire.Event{Kind: wire.PRs, PRs: list})
}

// news gives what a session was told of checks that ended, apart from reports and merges.
func (p *pier) news(id string) (list []wire.Event) {
	p.t.Helper()
	_, others := p.told(id)
	return slices.DeleteFunc(others, func(ev wire.Event) bool { return ev.About > 0 || len(ev.Checks) == 0 })
}

// newsIs holds a session to how often it heard of checks, and to the lines of the last time.
func (p *pier) newsIs(id, what string, times int, lines ...string) {
	p.t.Helper()
	list := p.news(id)
	if len(list) != times {
		p.t.Fatalf("%s: it heard %d times, not %d: %+v", what, len(list), times, list)
	}
	if len(lines) == 0 {
		return
	}
	want := "This comes from Workmate, not from the user. Checks have ended in work that you gave out:\n- " + strings.Join(lines, "\n- ") + "\n"
	if got := list[times-1].Text; got != want {
		p.t.Errorf("%s:\n%s\nnot\n%s", what, got, want)
	}
}

// ciLead is a lead under a coordinator, with a thread of which the checks run. All are at rest.
func ciLead(t *testing.T) (q *quiet, lead, kid string) {
	t.Helper()
	q = newQuiet(t)
	lead = q.begin(q.boss, wire.Lead, "/w", "c")
	kid = q.begin(lead, "", "/w", "c")
	q.looks(kid, ci(3, "c1", wire.ChecksRunning))
	q.ends(kid)
	q.ends(lead)
	q.ends(q.boss)
	q.newsIs(lead, "they run", 0)
	return q, lead, kid
}

const (
	ciRuns   = wire.ChecksRunning
	ciPassed = wire.ChecksPassed
	ciFailed = wire.ChecksFailed
)

// A lead hears each end once, also after a new start, and it counts as a message without a
// person.
func TestALeadHearsWhenChecksEnd(t *testing.T) {
	for _, state := range []string{ciPassed, ciFailed} {
		q, lead, kid := ciLead(t)
		alone := q.session(lead).Alone
		q.looks(kid, ci(3, "c1", state))
		q.newsIs(lead, state, 1, "me/shop#3 at commit c1: "+state)
		if ev := q.news(lead)[0]; ev.From != kid || !slices.Equal(ev.Threads, []string{kid}) || len(ev.Faults) != 0 {
			t.Errorf("%+v", ev)
		}
		if x := q.session(lead); !busy(x) || x.Alone != alone+1 || x.Asker != q.boss {
			t.Errorf("%+v", x)
		}
		for range 2 {
			q.ends(lead)
			q.s.newFaults(q.pc)
			q.looks(kid, ci(3, "c1", state), ci(4, "x", ""))
			q.again()
		}
		q.newsIs(lead, state+", later", 1)

		// Another commit is news.
		q.looks(kid, ci(3, "c2", ciRuns))
		q.newsIs(lead, "a new commit", 1)
		q.looks(kid, ci(3, "c2", state))
		q.newsIs(lead, "its checks", 2, "me/shop#3 at commit c2: "+state)
	}
}

// The checks of one commit can run again. The lead waits for just that end, but hears no way
// to end twice.
func TestChecksThatRanAgain(t *testing.T) {
	q, lead, kid := ciLead(t)
	q.looks(kid, ci(3, "c1", ciFailed))
	q.ends(lead)
	q.looks(kid, ci(3, "c1", ciRuns))
	q.newsIs(lead, "they run again", 1)
	q.looks(kid, ci(3, "c1", ciPassed))
	q.newsIs(lead, "they passed", 2, "me/shop#3 at commit c1: passed")
	q.ends(lead)
	for _, state := range []string{ciRuns, ciFailed, ciRuns, ciPassed} {
		q.looks(kid, ci(3, "c1", state))
		q.ends(lead)
	}
	q.newsIs(lead, "both were told", 2)
}

// What ends at the same time is one message, and two threads with one pull request are too.
func TestMoreChecksAreOneMessage(t *testing.T) {
	q, lead, kid := ciLead(t)
	other := q.begin(lead, "", "/w", "c", 3)
	q.looks(kid, ci(3, "c1", ciPassed))
	q.looks(other, ci(3, "c1", ciPassed), ci(4, "d1", ciFailed))
	q.newsIs(lead, "one is at work with it", 0)
	q.off()
	q.ends(other)
	q.on() // now comes the report, which says it
	q.ends(lead)
	q.newsIs(lead, "a report said it", 0)

	q.looks(other, ci(3, "c2", ciRuns), ci(4, "d2", ciRuns))
	q.write(lead, "go on")
	q.looks(kid, ci(3, "c2", ciPassed))
	q.looks(other, ci(3, "c2", ciPassed), ci(4, "d2", ciFailed))
	q.newsIs(lead, "it is at work", 0)
	q.ends(lead)
	q.newsIs(lead, "both", 1, "me/shop#3 at commit c2: passed", "me/shop#4 at commit d2: failed")
}

// What ends while the lead or the thread is at work is not lost, and a report on the thread
// that has it is enough.
func TestChecksThatEndDuringWork(t *testing.T) {
	q, lead, kid := ciLead(t)
	q.write(lead, "go on")
	q.looks(kid, ci(3, "c1", ciPassed))
	q.again()
	q.newsIs(lead, "the lead is at work", 0)
	q.ends(lead)
	q.newsIs(lead, "the lead is at rest", 1, "me/shop#3 at commit c1: passed")

	// The report of the thread says it.
	q, lead, kid = ciLead(t)
	q.work(kid)
	q.looks(kid, ci(3, "c1", ciPassed))
	q.newsIs(lead, "the thread is at work", 0)
	q.ends(kid)
	if ev := q.reports(lead, kid); len(ev) != 2 || !strings.Contains(ev[1], "checks passed") {
		t.Errorf("the report: %q", ev)
	}
	q.ends(lead)
	q.again()
	q.newsIs(lead, "the report said it", 0)

	// The report came before the end.
	q, lead, kid = ciLead(t)
	q.work(kid)
	q.ends(kid)
	q.looks(kid, ci(3, "c1", ciFailed))
	q.newsIs(lead, "the lead reads the report", 0)
	q.ends(lead)
	q.newsIs(lead, "after the report", 1, "me/shop#3 at commit c1: failed")
}

// Passed is only said if nothing runs any more and something ran.
func TestChecksThatDidNotPassYet(t *testing.T) {
	q, lead, kid := ciLead(t)
	with := func(states ...string) wire.PR {
		p := ci(3, "c1", ciPassed)
		p.Runs = nil
		for _, x := range states {
			p.Runs = append(p.Runs, wire.Check{Name: x, State: x})
		}
		return p
	}
	q.looks(kid, with(ciRuns, ciPassed))
	q.looks(kid, with(wire.ChecksWaiting, ciPassed))
	q.looks(kid, with(wire.ChecksSkipped))
	q.looks(kid, ci(3, "c1", ""))
	q.newsIs(lead, "not yet", 0)
	q.looks(kid, with(ciPassed, wire.ChecksSkipped))
	q.newsIs(lead, "passed", 1, "me/shop#3 at commit c1: passed")
}

// While something waits to merge it, the end of that says it, whoever asked for it.
func TestChecksOfAMergeThatWaits(t *testing.T) {
	for _, who := range []string{"the lead", "the coordinator"} {
		for _, how := range []string{wire.LandMerged, "failed", "stopped"} {
			q, lead, kid := ciLead(t)
			by := lead
			if who == "the coordinator" {
				by = q.boss
			}
			q.write(by, "merge it")
			land := q.waits(by, 3)
			q.ends(by)
			what, state := who+", "+how, ciPassed
			if how == "failed" {
				state = ciFailed
			}
			q.looks(kid, ci(3, "c1", state))
			q.again()
			q.newsIs(lead, what+", it waits", 0)
			switch land.State = wire.LandEnded; how {
			case "failed":
				land.Why, land.Fault, land.Failed = "its checks failed", true, []string{"windows"}
			case "stopped":
				land.Why = "the user stopped it"
			default:
				land.State = how
			}
			q.happen(by, wire.Event{Kind: wire.Landing, Landing: &land})
			q.ends(by)
			q.ends(lead)
			q.again()
			// Merged: the list of pull requests can still say that it is open. Failed: the lead heard
			// it with the end of its own wait. And else nobody told the lead how they ended.
			times := 1
			if how == wire.LandMerged || how == "failed" && by == lead {
				times = 0
			}
			q.newsIs(lead, what, times)
		}
	}
}

// A lead that a person stopped, or that is locked, hears it once it goes on, once.
func TestChecksForALeadThatHearsNothing(t *testing.T) {
	for what, x := range map[string]struct{ shut, open func(q *quiet, lead string) }{
		"stopped": {func(q *quiet, lead string) {
			q.write(lead, "go on")
			q.takes(lead)
			q.must("phone", "POST", "/api/sessions/"+lead+"/stop", nil)
			q.happen(lead, wire.Event{Kind: wire.Stopped, Text: ""})
		}, func(q *quiet, lead string) { q.write(lead, "go on") }},
		"locked": {func(q *quiet, lead string) { q.talks(lead, q.boss) }, func(q *quiet, lead string) {
			if code, why := q.goOn("phone", lead, q.card(lead).Mark); code != http.StatusNoContent {
				q.t.Fatal(code, why)
			}
		}},
		"put away": {func(q *quiet, lead string) { q.away(lead, true) }, func(q *quiet, lead string) { q.write(lead, "go on") }},
	} {
		q, lead, kid := ciLead(t)
		x.shut(q, lead)
		if busy(q.session(lead)) {
			t.Fatalf("%s: it is at work", what)
		}
		q.looks(kid, ci(3, "c1", ciPassed))
		q.again()
		q.newsIs(lead, what, 0)
		x.open(q, lead)
		for range 2 {
			q.ends(lead)
			q.again()
		}
		q.newsIs(lead, what+", and it goes on", 1, "me/shop#3 at commit c1: passed")
	}
}

func (p *pier) away(id string, on bool) {
	p.t.Helper()
	p.must("phone", "POST", "/api/sessions/"+id+"/archive", map[string]bool{"ok": on})
}

// Nobody hears of what is merged, closed or put away meanwhile, or of a thread that a person
// stopped or went on with.
func TestChecksThatNobodyWaitsFor(t *testing.T) {
	ended := func(state string) wire.PR {
		p := ci(3, "", "")
		p.State = state
		return p
	}
	for what, does := range map[string]func(q *quiet, lead, kid string){
		"merged":          func(q *quiet, _, kid string) { q.looks(kid, ended(wire.Merged)) },
		"closed":          func(q *quiet, _, kid string) { q.looks(kid, ended(wire.Closed)) },
		"not in the list": func(q *quiet, _, kid string) { q.looks(kid) },
		"put away":        func(q *quiet, _, kid string) { q.away(kid, true) },
		"deleted":         func(q *quiet, _, kid string) { q.must("phone", "DELETE", "/api/sessions/"+kid, nil) },
		"a person wrote":  func(q *quiet, _, kid string) { q.write(kid, "I do it"); q.ends(kid) },
		"a person stopped": func(q *quiet, _, kid string) {
			q.work(kid)
			q.must("phone", "POST", "/api/sessions/"+kid+"/stop", nil)
			q.happen(kid, wire.Event{Kind: wire.Stopped})
		},
	} {
		q, lead, kid := ciLead(t)
		q.write(lead, "go on") // so that nothing is told yet
		if what != "a person stopped" {
			q.looks(kid, ci(3, "c1", ciPassed))
			does(q, lead, kid)
		} else {
			does(q, lead, kid)
			q.looks(kid, ci(3, "c1", ciPassed))
		}
		q.ends(lead)
		q.ends(lead)
		q.again()
		q.newsIs(lead, what, 0)
	}
}

// A coordinator hears what it heard before: of failed checks in its own work, and nothing of
// checks that passed or of what the threads of its lead do. The lead alone hears that.
func TestACoordinatorHearsNoMoreOfChecks(t *testing.T) {
	q, lead, kid := ciLead(t)
	of := func() (list []wire.Event) {
		_, others := q.told(q.boss)
		return slices.DeleteFunc(others, func(ev wire.Event) bool { return ev.About > 0 })
	}
	for _, state := range []string{ciFailed, ciPassed} {
		q.looks(kid, ci(3, "c1", state))
		q.ends(lead)
		q.ends(q.boss)
	}
	if q.newsIs(lead, "the lead", 2); len(of()) != 0 {
		t.Errorf("of the thread of its lead: %+v", of())
	}
	q.write(q.boss, "go on")
	own := q.begin(q.boss, "", "/w", "c")
	q.looks(own, ci(5, "e1", ciRuns))
	q.ends(q.boss)
	q.ends(own)
	q.ends(q.boss)
	q.looks(own, ci(5, "e1", ciPassed))
	if len(of()) != 0 {
		t.Errorf("they passed: %+v", of())
	}
	q.looks(own, ci(5, "e1", ciFailed))
	if list := of(); len(list) != 1 || len(list[0].Faults) != 1 || len(list[0].Checks) != 0 || !strings.Contains(list[0].Text, "Start a repair") {
		t.Errorf("they failed: %+v", list)
	}
	q.newsIs(lead, "work of the coordinator", 2)
}

// What ended before the update brings no message, however many there are. What still ran
// then does.
func TestOldChecksBringNoMessage(t *testing.T) {
	q, lead, kid := ciLead(t)
	q.off()
	f, err := os.OpenFile(filepath.Join(q.s.opt.Dir, "sessions", kid+".jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	line, _ := json.Marshal(wire.Event{Kind: wire.PRs, At: 1, PRs: []wire.PR{ci(3, "c1", ciPassed), ci(4, "d1", ciFailed), ci(5, "e1", ciRuns)}})
	_, err = f.Write(append(line, '\n'))
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	q.again()
	q.newsIs(lead, "after the update", 0)
	ready := ci(3, "c1", ciPassed)
	ready.Merge = wire.MergeReady
	q.looks(kid, ready, ci(4, "d1", ciFailed), ci(5, "e1", ciRuns))
	q.newsIs(lead, "one more look", 0)
	q.looks(kid, ready, ci(4, "d1", ciFailed), ci(5, "e1", ciPassed))
	q.newsIs(lead, "what still ran", 1, "me/shop#5 at commit e1: passed")
}

// Of a thread on a local model an outside one hears no title and no names, as in its row.
func TestChecksOfAPrivateThread(t *testing.T) {
	q, lead, kid := ciLead(t)
	if _, err := q.s.store.Append(kid, wire.Event{Kind: wire.User, ID: store.NewID(), From: lead, By: "lead", Account: "c", Model: "m", Own: true}); err != nil {
		t.Fatal(err)
	}
	q.ends(kid)
	q.ends(lead)
	q.looks(kid, ci(3, "c1", ciFailed))
	q.newsIs(lead, "private", 1, "me/shop#3 at commit c1: failed") // and nothing else
}

// A lead that may not lead there any more hears nothing of it until it may again.
func TestChecksWhereALeadMayNotLead(t *testing.T) {
	q, lead, kid := ciLead(t)
	rights := q.l.hello.Rights
	q.l.hello.Rights = rights[1:]
	q.looks(kid, ci(3, "c1", ciPassed))
	q.newsIs(lead, "without rights", 0)
	q.l.hello.Rights = rights
	q.again()
	q.newsIs(lead, "with rights", 1, "me/shop#3 at commit c1: passed")
}

// A report can wait until the lead has room, and says how the checks were when the turn ended.
// What ended since then comes after it, once.
func TestChecksThatEndWhileAReportWaits(t *testing.T) {
	for _, x := range [][2]string{{ciRuns, ciPassed}, {ciRuns, ciFailed}, {ciFailed, ciPassed}} {
		q, lead, kid := ciLead(t)
		q.work(kid)
		q.looks(kid, ci(3, "c2", x[0]))
		q.s.hitLimit(seat{q.pc, "c"}, "m", "You've hit your usage limit", time.Now())
		was := len(q.reports(lead, kid))
		q.ends(kid)
		q.looks(kid, ci(3, "c2", x[1]))
		if len(q.reports(lead, kid)) != was || busy(q.session(lead)) {
			t.Fatalf("%v: the report does not wait", x)
		}
		q.newsIs(lead, "the report waits", 0)
		q.s.mu.Lock()
		clear(q.s.spent)
		q.s.mu.Unlock()
		q.s.tellHeld(q.pc)
		if list := q.reports(lead, kid); len(list) != was+1 || !strings.Contains(list[was], "checks "+x[0]) {
			t.Fatalf("%v: the report: %q", x, list)
		}
		q.newsIs(lead, "it reads the report", 0)
		for range 2 {
			q.ends(lead)
			q.again()
		}
		q.newsIs(lead, x[0]+", then "+x[1], 1, "me/shop#3 at commit c2: "+x[1])
	}
}
