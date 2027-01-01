package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// waitsBehind is a session that began something in the background and ended its turn with that, and who
// leads it heard so.
func waitsBehind(t *testing.T, role string) (p *tide, boss, kid string) {
	t.Helper()
	p = newTide(t)
	boss = p.gives("", role, "d")
	kid = p.gives(boss, "", "d")
	p.takes(kid)
	p.ends(boss)
	p.happen(kid, wire.Event{Kind: wire.Tool, ID: "long", Tool: "Bash", Text: "run the tests", Behind: true}, wire.Event{Kind: wire.Result, ID: "long", OK: true, Behind: true})
	p.speaks(kid, "I wait for the tests.")
	p.learned(boss, kid, "the first turn", 1, "I wait for the tests.", "")
	p.ends(boss)
	return p, boss, kid
}

// learned holds a session to how many reports it got about another one, and what the last says and does not say.
func (p *tide) learned(boss, kid, what string, n int, says, not string) {
	p.t.Helper()
	list := p.reports(boss, kid)
	if len(list) != n {
		p.t.Fatalf("%s: it heard %d times, and not %d: %q", what, len(list), n, list)
	}
	if last := list[n-1]; !strings.Contains(last, says) || not != "" && strings.Contains(last, not) {
		p.t.Errorf("%s: the report says %s", what, last)
	}
}

// anew lets the server start again, so it only knows what is on disk.
func (p *tide) anew() {
	p.t.Helper()
	p.s.reports.Lock()
	p.s.late = nil
	p.s.reports.Unlock()
	p.pier.again()
}

// The agent goes on by itself once what it left in the background ends. Who leads it hears how that turn
// ended too, each once, and only what is new.
func TestWhoLeadsHearsOfATurnThatBeganByItself(t *testing.T) {
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		p, boss, kid := waitsBehind(t, role)
		p.speaks(kid, "All tests pass.")
		p.learned(boss, kid, role+", at once", 1, "", "")
		p.later(time.Minute)
		p.learned(boss, kid, role, 2, "All tests pass.", "I wait for the tests.")
		lacks(t, role, p.reports(boss, kid)[1], "turns since")
		p.pier.again()
		p.off()
		p.on()
		p.learned(boss, kid, role+", after a new start and a break", 2, "All tests pass.", "")
		p.ends(boss)
		p.learned(boss, kid, role+", after its own turn", 2, "All tests pass.", "")

		p.happen(kid, wire.Event{Kind: wire.Tool, ID: "x", Tool: "Bash", Text: "look"}, wire.Event{Kind: wire.Result, ID: "x", OK: true}, wire.Event{Kind: wire.Done})
		p.happen(kid, wire.Event{Kind: wire.Text, Text: "of a helper", Parent: "task"}, wire.Event{Kind: wire.Done})
		p.later(time.Hour)
		p.learned(boss, kid, role+", a turn that says nothing", 2, "", "")
		p.happen(kid, wire.Event{Kind: wire.Tool, ID: "y", Tool: "Bash", Text: "look"}, wire.Event{Kind: wire.Done, Text: "it broke off"})
		p.later(time.Minute)
		p.learned(boss, kid, role+", a turn that went wrong", 3, "It stopped: it broke off", "All tests pass.")
	}
}

// Several turns that could not be told come as one, and so does one with what a lead does next.
func TestTurnsThatBeganByItselfComeTogether(t *testing.T) {
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		p, boss, kid := waitsBehind(t, role)
		p.off()
		p.speaks(kid, "Half of them pass.")
		p.speaks(kid, "All tests pass.")
		p.anew()
		p.later(time.Minute)
		p.learned(boss, kid, role+", after the link was away", 2, "All tests pass.", "I wait for the tests.")
		if role == wire.Lead && !strings.Contains(p.reports(boss, kid)[1], "Half of them pass.") {
			t.Errorf("without the first turn: %q", p.reports(boss, kid)[1])
		}
	}

	// A report of its own session waits behind the turn that a lead began by itself.
	p := newTide(t)
	boss := p.gives("", wire.Coordinator, "d")
	lead := p.gives(boss, wire.Lead, "d")
	kid := p.gives(lead, "", "d")
	p.ends(boss)
	p.takes(lead)
	p.speaks(lead, "I wait for my session.")
	p.happen(lead, ownTurn)
	p.ends(kid)
	p.happen(lead, wire.Event{Kind: wire.Done})
	if n := len(p.reports(boss, lead)); n != 0 {
		t.Errorf("before the lead was finished its coordinator heard %d times", n)
	}
	p.takes(lead)
	p.speaks(lead, "All is done.")
	p.learned(boss, lead, "a lead", 1, "All is done.", "")
	p.ends(boss)
	p.speaks(lead, "And it is online.")
	p.later(time.Minute)
	p.learned(boss, lead, "a lead, by itself", 2, "And it is online.", "All is done.")
}

// A report that waits for room on the account of who leads has the newest turn too, and comes once.
func TestATurnThatBeganByItselfWaitsForRoom(t *testing.T) {
	p, boss, kid := waitsBehind(t, wire.Coordinator)
	p.used("c", "five_hour", 100, 2*time.Hour)
	p.used("d", "five_hour", 100, 2*time.Hour)
	p.speaks(kid, "Half of them pass.")
	p.later(time.Minute)
	p.speaks(kid, "All tests pass.")
	p.later(time.Minute)
	p.learned(boss, kid, "without room", 1, "", "")
	p.used("c", "five_hour", 1, 5*time.Hour)
	p.used("d", "five_hour", 1, 5*time.Hour)
	p.s.tellHeld(p.pc)
	p.learned(boss, kid, "with room", 2, "All tests pass.", "")
	p.ends(boss)
	p.s.tellHeld(p.pc)
	p.learned(boss, kid, "later", 2, "", "")
}

// Nobody hears of a turn that a person stopped, nor of what comes after that until somebody writes.
func TestNobodyHearsOfAStoppedTurnOfItsOwn(t *testing.T) {
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		for _, when := range []string{"at rest", "in that turn"} {
			p, boss, kid := waitsBehind(t, role)
			if when == "in that turn" {
				p.happen(kid, ownTurn)
			}
			p.stop(kid)
			if when == "at rest" {
				p.happen(kid, ownTurn)
			}
			p.halted(kid)
			p.anew()
			p.later(time.Hour)
			p.learned(boss, kid, role+", stopped "+when, 1, "", "")
			p.happen(kid, ownTurn)
			p.halted(kid)
			p.later(time.Hour)
			p.learned(boss, kid, role+", stopped "+when+", once more", 1, "", "")
		}
	}
}

// What the agent does for a person who wrote in the session is not told, also if it goes on by itself.
func TestATurnOfItsOwnForAPersonIsNotTold(t *testing.T) {
	p, boss, kid := waitsBehind(t, wire.Coordinator)
	p.write(kid, "a question of mine")
	p.ends(kid)
	p.speaks(kid, "SECRET")
	p.later(time.Hour)
	p.learned(boss, kid, "an ordinary session", 1, "", "")
	if _, err := p.s.supervised(p.session(boss), p.l, wire.SupervisorAsk{Session: boss, Do: "send", To: kid, Text: "and the docs"}); err != nil {
		t.Fatal(err)
	}
	p.takes(kid)
	p.speaks(kid, "The docs are done.")
	p.learned(boss, kid, "new work", 2, "The docs are done.", "SECRET")
	p.speaks(kid, "They are online.")
	p.later(time.Minute)
	p.learned(boss, kid, "by itself after new work", 3, "They are online.", "SECRET")

	p = newTide(t)
	boss = p.gives("", wire.Coordinator, "d")
	lead := p.gives(boss, wire.Lead, "d")
	p.ends(boss)
	p.ends(lead)
	p.ends(boss)
	n := len(p.reports(boss, lead))
	p.speaks(lead, "My command has ended.")
	p.later(time.Minute)
	p.learned(boss, lead, "a lead", n+1, "My command has ended.", "")
	p.ends(boss)
	p.write(lead, "a question of mine")
	p.ends(lead)
	p.speaks(lead, "SECRET")
	p.later(time.Hour)
	p.learned(boss, lead, "a lead in which a person wrote", n+1, "", "")
}

// After the update to this version nobody hears of turns from before it.
func TestNobodyHearsOfAnOldTurnOfItsOwn(t *testing.T) {
	p, boss, kid := waitsBehind(t, wire.Coordinator)
	p.off()
	p.speaks(kid, "long ago")
	path := filepath.Join(p.s.opt.Dir, "sessions", "reports.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil { // as the version before this one leaves it
		t.Fatal(err)
	}
	p.anew()
	p.later(time.Hour)
	p.learned(boss, kid, "after the update", 1, "", "")
	p.speaks(kid, "All tests pass.")
	p.later(time.Minute)
	p.learned(boss, kid, "a new one", 2, "All tests pass.", "")
	p.anew()
	p.later(time.Hour)
	p.learned(boss, kid, "after one more start", 2, "", "")
}

// An agent that says something each minute gives few reports. The last thing that it said always comes,
// also if nothing happens after that, and after a new start of the server.
func TestAnAgentThatSpeaksEachMinute(t *testing.T) {
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		for _, restart := range []bool{false, true} {
			what := fmt.Sprintf("%s, with new starts %v", role, restart)
			p, boss, kid := waitsBehind(t, role)
			before, last := len(p.reports(boss, kid)), ""
			for i := range 120 {
				last = fmt.Sprintf("part %d is done.", i)
				p.speaks(kid, last)
				if restart && i%25 == 24 {
					p.anew()
				}
				p.later(time.Minute)
				p.ends(boss)
			}
			if restart {
				p.anew()
			}
			for range 12 {
				p.later(time.Minute)
				p.ends(boss)
			}
			list := p.reports(boss, kid)[before:]
			if len(list) < 8 || len(list) > 14 {
				t.Errorf("%s: it heard %d times", what, len(list))
			}
			if got := list[len(list)-1]; !strings.Contains(got, last) || !strings.Contains(got, "turns since you last heard of it") {
				t.Errorf("%s: the last report says %s", what, got)
			}
			for i := range 120 {
				if n := strings.Count(strings.Join(list, "\n"), fmt.Sprintf("part %d is done.", i)); n > 1 || n == 0 && role == wire.Lead {
					t.Errorf("%s: part %d is told %d times", what, i, n)
				}
			}
			p.anew()
			p.later(24 * time.Hour)
			if n := len(p.reports(boss, kid)) - before; n != len(list) {
				t.Errorf("%s: %d more reports a day later", what, n-len(list))
			}
		}
	}
}

// Without a minute of rest it is told of too, and what it said last time already is not.
func TestAnAgentThatNeverRestsOrSaysNothingNew(t *testing.T) {
	p, boss, kid := waitsBehind(t, wire.Coordinator)
	for i := range 40 * 6 {
		p.speaks(kid, fmt.Sprintf("part %d is done.", i))
		p.later(10 * time.Second)
		p.ends(boss)
	}
	if n := len(p.reports(boss, kid)) - 1; n < 2 || n > 5 {
		t.Errorf("it heard %d times in 40 minutes", n)
	}

	p, boss, kid = waitsBehind(t, wire.Coordinator)
	for range 60 {
		p.speaks(kid, "It still runs.")
		p.later(time.Minute)
		p.ends(boss)
	}
	p.learned(boss, kid, "the same each time", 2, "It still runs.", "")
	p.speaks(kid, "It is done.")
	p.later(time.Minute)
	p.learned(boss, kid, "something else", 3, "It is done.", "")
}

// New work is told at once, and takes along what waited. So does the end of a session that is deleted.
func TestNewWorkTakesAWaitingReportAlong(t *testing.T) {
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		p, boss, kid := waitsBehind(t, role)
		p.speaks(kid, "All tests pass.")
		if _, err := p.s.supervised(p.session(boss), p.l, wire.SupervisorAsk{Session: boss, Do: "send", To: kid, Text: "and the docs"}); err != nil {
			t.Fatal(err)
		}
		p.takes(kid)
		p.speaks(kid, "The docs are done.")
		p.learned(boss, kid, role, 2, "The docs are done.", "")
		if got := p.reports(boss, kid)[1]; !strings.Contains(got, "2 turns since") || role == wire.Lead && !strings.Contains(got, "All tests pass.") {
			t.Errorf("%s: what waited is lost: %s", role, got)
		}
		p.later(time.Hour)
		p.learned(boss, kid, role+", later", 2, "", "")
		p.ends(boss)
		p.speaks(kid, "They are online.")
		p.must("phone", "DELETE", "/api/sessions/"+kid, nil)
		p.learned(boss, kid, role+", deleted", 3, "They are online.", "")
	}
}

// The newest text comes, also of more steps than the server reads at once.
func TestTheLastTextOfALongStretch(t *testing.T) {
	long := func(p *tide, id string) {
		evs := []wire.Event{}
		for i := range 1100 {
			name := fmt.Sprintf("s%d", i)
			evs = append(evs, wire.Event{Kind: wire.Tool, ID: name, Tool: "Bash", Text: "look"}, wire.Event{Kind: wire.Result, ID: name, OK: true})
			if i%100 == 0 {
				evs = append(evs, wire.Event{Kind: wire.Text, Text: fmt.Sprintf("halfway %d", i)})
			}
		}
		p.happen(id, evs...)
	}
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		p, boss, kid := waitsBehind(t, role)
		long(p, kid)
		p.speaks(kid, "All tests pass.")
		p.later(time.Minute)
		p.learned(boss, kid, "a long turn, for a "+role, 2, "All tests pass.", "")
	}

	p := newTide(t)
	boss := p.gives("", wire.Coordinator, "d")
	lead := p.gives(boss, wire.Lead, "d")
	kid := p.gives(lead, "", "d")
	p.ends(boss)
	p.takes(lead)
	p.speaks(lead, "I wait for my session.")
	p.speaks(lead, "My command has ended.")
	long(p, lead)
	p.happen(lead, wire.Event{Kind: wire.Done})
	p.ends(kid)
	p.takes(lead)
	p.speaks(lead, "All is done.")
	p.learned(boss, lead, "a lead with a session at work", 1, "All is done.", "halfway")
}

// News of failed checks does not wait for such a report. That still comes, and the news is told once.
func TestFailedChecksDoNotWaitForALateReport(t *testing.T) {
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		p, boss, kid := waitsBehind(t, role)
		p.looks(kid, ci(3, "c1", wire.ChecksRunning))
		news := func() (n int) {
			_, others := p.pier.told(boss)
			for _, ev := range others {
				if ev.About == 0 && len(ev.Faults)+len(ev.Checks) > 0 {
					n++
				}
			}
			return n
		}
		p.speaks(kid, "The pull request is open.")
		p.looks(kid, ci(3, "c1", wire.ChecksFailed))
		if n := news(); n != 1 {
			t.Errorf("%s: it heard %d times of the checks while a report waits", role, n)
		}
		p.learned(boss, kid, role+", while it waits", 1, "", "")
		p.ends(boss)
		p.later(time.Minute)
		p.learned(boss, kid, role+", after that", 2, "The pull request is open.", "")
		p.ends(boss)
		p.later(time.Hour)
		if n := news(); n != 1 {
			t.Errorf("%s: later it heard %d times of the checks", role, n)
		}
	}
}
