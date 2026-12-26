//go:build check

package check

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestSubagents lets the real Claude Code give work to a subagent. The turn
// lasts until that is finished, and it asks as the session does.
func TestSubagents(t *testing.T) {
	folder := t.TempDir()
	url := fakeModel(t, folder)
	var mu sync.Mutex
	var evs []wire.Event
	h := &agent.Host{
		Emit: func(_ string, ev wire.Event) { mu.Lock(); evs = append(evs, ev); mu.Unlock() },
	}
	defer h.Close()
	// until returns all events up to and with the first of a kind.
	until := func(kind string) []wire.Event {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			mu.Lock()
			for i, ev := range evs {
				if ev.Kind == kind {
					out := evs[:i+1]
					evs = evs[i+1:]
					mu.Unlock()
					return out
				}
			}
			mu.Unlock()
		}
		mu.Lock()
		defer mu.Unlock()
		said := ""
		for _, ev := range evs {
			if ev.Kind != wire.Delta {
				said += "\n" + ev.Kind + ": " + ev.Text
			}
		}
		t.Fatalf("waited in vain for %s:%s", kind, said)
		return nil
	}
	job := agent.Job{Session: "s", Folder: folder, Account: ownModels(t, url), Model: "own-model"}
	say := func(text string) {
		t.Helper()
		if err := h.Send(job, text); err != nil {
			t.Fatal(err)
		}
	}
	say("agent: general-purpose the secret word is plum")
	answered := false
	for _, ev := range until(wire.Done) {
		answered = answered || ev.Kind == wire.Result && strings.Contains(ev.Text, "plum")
	}
	if !answered {
		t.Error("the turn ended before the subagent did")
	}

	// No way around the questions.
	made := filepath.Join(folder, "made.txt")
	say("agent: general-purpose run: echo yes > made.txt")
	list := until(wire.Ask)
	time.Sleep(time.Second)
	if _, err := os.Stat(made); err == nil {
		t.Fatal("a subagent went on without approval")
	}
	h.Answer("s", list[len(list)-1].ID, false, false)
	until(wire.Done)
	if _, err := os.Stat(made); err == nil {
		t.Error("a subagent did what was refused")
	}

	// Two at the same time, that each ask something.
	say("together: run: echo 1 > one.txt also: run: echo 2 > two.txt")
	list = until(wire.Ask)
	list = append(list, until(wire.Ask)...)
	begins := map[string]string{} // the step that began each of them
	for _, ev := range list {
		if ev.Kind == wire.Tool && ev.Tool == wire.Subagent {
			if begins[ev.Text] = ev.ID; ev.Parent != "" {
				t.Errorf("%s is under %s", ev.Text, ev.Parent)
			}
		}
	}
	if len(begins) != 2 {
		t.Fatalf("these subagents began: %v", begins)
	}
	of := func(ev wire.Event) string { // the one that has to do this
		if strings.Contains(ev.Detail, "one.txt") {
			return begins["part 1"]
		}
		return begins["part 2"]
	}
	asks, steps := map[string]bool{}, map[string]string{}
	for _, ev := range list {
		if ev.Kind == wire.Ask || ev.Kind == wire.Tool && ev.Tool != wire.Subagent {
			if ev.Parent != of(ev) {
				t.Errorf("%s of %s is under %q, not %q", ev.Kind, ev.Detail, ev.Parent, of(ev))
			}
			if steps[ev.ID] = ev.Parent; ev.Kind == wire.Ask {
				asks[ev.Parent] = true
				h.Answer("s", ev.ID, false, false)
			}
		}
	}
	if len(asks) != 2 {
		t.Errorf("only these asked something: %v", asks)
	}
	for _, ev := range until(wire.Done) {
		if want, is := steps[ev.ID]; is && ev.Kind == wire.Result && ev.Parent != want {
			t.Errorf("the result of %s is under %q, not %q", ev.ID, ev.Parent, want)
		}
	}

	// One inside another. All of it is of the outer one, and nothing stays open.
	say("agent: general-purpose agent: general-purpose read: " + made)
	outer, inner, open := "", 0, map[string]bool{}
	for _, ev := range until(wire.Done) {
		switch ev.Kind {
		case wire.Tool:
			if open[ev.ID] = true; outer == "" {
				outer = ev.ID
			} else if inner++; ev.Parent != outer {
				t.Errorf("%s inside a subagent is under %q, not %q", ev.Tool, ev.Parent, outer)
			}
		case wire.Result:
			delete(open, ev.ID)
		case wire.Ask:
			t.Errorf("it asks %s", ev.Text)
		}
	}
	if inner != 2 || len(open) != 0 {
		t.Errorf("%d steps inside the subagent, not 2, and these are open: %v", inner, open)
	}
}
