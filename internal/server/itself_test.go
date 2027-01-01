package server

import (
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

// The agent goes on by itself once what it left in the background ends. Who leads it hears how that turn
// ended too, each once, and only what is new.
func TestWhoLeadsHearsOfATurnThatBeganByItself(t *testing.T) {
	for _, role := range []string{wire.Coordinator, wire.Lead} {
		p, boss, kid := waitsBehind(t, role)
		p.speaks(kid, "All tests pass.")
		p.learned(boss, kid, role, 2, "All tests pass.", "I wait for the tests.")
		p.pier.again()
		p.off()
		p.on()
		p.learned(boss, kid, role+", after a new start and a break", 2, "All tests pass.", "")
		p.ends(boss)
		p.learned(boss, kid, role+", after its own turn", 2, "All tests pass.", "")

		p.happen(kid, wire.Event{Kind: wire.Tool, ID: "x", Tool: "Bash", Text: "look"}, wire.Event{Kind: wire.Result, ID: "x", OK: true}, wire.Event{Kind: wire.Done})
		p.happen(kid, wire.Event{Kind: wire.Text, Text: "of a helper", Parent: "task"}, wire.Event{Kind: wire.Done})
		p.learned(boss, kid, role+", a turn that says nothing", 2, "", "")
		p.happen(kid, wire.Event{Kind: wire.Tool, ID: "y", Tool: "Bash", Text: "look"}, wire.Event{Kind: wire.Done, Text: "it broke off"})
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
		p.pier.again()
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
	p.learned(boss, lead, "a lead, by itself", 2, "And it is online.", "All is done.")
}

// A report that waits for room on the account of who leads has the newest turn too, and comes once.
func TestATurnThatBeganByItselfWaitsForRoom(t *testing.T) {
	p, boss, kid := waitsBehind(t, wire.Coordinator)
	p.used("c", "five_hour", 100, 2*time.Hour)
	p.used("d", "five_hour", 100, 2*time.Hour)
	p.speaks(kid, "Half of them pass.")
	p.speaks(kid, "All tests pass.")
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
			p.pier.again()
			p.learned(boss, kid, role+", stopped "+when, 1, "", "")
			p.happen(kid, ownTurn)
			p.halted(kid)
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
	p.learned(boss, kid, "an ordinary session", 1, "", "")
	if _, err := p.s.supervised(p.session(boss), p.l, wire.SupervisorAsk{Session: boss, Do: "send", To: kid, Text: "and the docs"}); err != nil {
		t.Fatal(err)
	}
	p.takes(kid)
	p.speaks(kid, "The docs are done.")
	p.learned(boss, kid, "new work", 2, "The docs are done.", "SECRET")
	p.speaks(kid, "They are online.")
	p.learned(boss, kid, "by itself after new work", 3, "They are online.", "SECRET")

	p = newTide(t)
	boss = p.gives("", wire.Coordinator, "d")
	lead := p.gives(boss, wire.Lead, "d")
	p.ends(boss)
	p.ends(lead)
	p.ends(boss)
	n := len(p.reports(boss, lead))
	p.speaks(lead, "My command has ended.")
	p.learned(boss, lead, "a lead", n+1, "My command has ended.", "")
	p.ends(boss)
	p.write(lead, "a question of mine")
	p.ends(lead)
	p.speaks(lead, "SECRET")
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
	p.pier.again()
	p.learned(boss, kid, "after the update", 1, "", "")
	p.speaks(kid, "All tests pass.")
	p.learned(boss, kid, "a new one", 2, "All tests pass.", "")
	p.pier.again()
	p.learned(boss, kid, "after one more start", 2, "", "")
}
