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

// TestSubagents lets the real Claude Code give work to subagents. Each thinks
// at its own level, on the model of the session, and asks as the session does.
func TestSubagents(t *testing.T) {
	folder, home := t.TempDir(), t.TempDir()
	url := fakeModel(t, folder)
	var mu sync.Mutex
	var evs []wire.Event
	h := &agent.Host{
		Emit: func(_ string, ev wire.Event) { mu.Lock(); evs = append(evs, ev); mu.Unlock() },
		Env: []string{"CLAUDE_CONFIG_DIR=" + home, "ANTHROPIC_BASE_URL=" + url, "ANTHROPIC_API_KEY=check",
			"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1"},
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
	const model = "claude-opus-5-6"
	job := agent.Job{Session: "s", Folder: folder, Model: model, Effort: "medium", Notes: "[[house rules]]", Account: agent.Account{ID: "c", Kind: wire.Claude}}
	levels := []string{"low", "high", "xhigh", "max"}
	for _, l := range levels {
		job.Subagents = append(job.Subagents, agent.Subagent{Name: "does-" + l, About: "for " + l, Text: "You are [[" + l + "]].", Effort: l})
	}
	job.Subagents = append(job.Subagents, agent.Subagent{Name: "same", About: "for the rest", Text: "Work."})
	say := func(text string) {
		t.Helper()
		if err := h.Send(job, text); err != nil {
			t.Fatal(err)
		}
	}
	result := func(list []wire.Event) string {
		out := ""
		for _, ev := range list {
			if ev.Kind == wire.Result {
				out += ev.Text
			}
		}
		return out
	}
	for _, c := range [][2]string{{"does-low", "low"}, {"does-high", "high"}, {"does-xhigh", "xhigh"}, {"does-max", "max"}, {"same", "medium"}} {
		say("agent: " + c[0] + " which model?")
		list := until(wire.Done)
		if got := result(list); !strings.Contains(got, model+", effort "+c[1]) {
			t.Errorf("%s: %q", c[0], got)
		}
		for _, ev := range list {
			if ev.Kind == wire.Tool && ev.Text != c[0]+": do a part" {
				t.Errorf("the page shows %q", ev.Text)
			}
		}
	}
	said := ""
	say("which model?")
	for _, ev := range until(wire.Done) {
		if ev.Kind == wire.Text {
			said = ev.Text
		}
	}
	if said != model+", effort medium" {
		t.Errorf("the session itself: %q", said)
	}
	say("agent: does-low which notes?")
	if got := result(until(wire.Done)); !strings.Contains(got, "[[low]] [[house rules]]") {
		t.Errorf("a subagent knows %q", got)
	}

	// No way around the questions.
	made := filepath.Join(folder, "made.txt")
	say("agent: does-low run: echo yes > made.txt")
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

	// A change counts from the next message on.
	job.Subagents[0].Effort = "high"
	if h.Ready(job) {
		t.Error("the agent goes on with the old subagents")
	}
	say("agent: does-low which model?")
	if got := result(until(wire.Done)); !strings.Contains(got, "effort high") {
		t.Errorf("after a change: %q", got)
	}

	// The one of Claude Code for searching thinks as hard as the session, until
	// there is one here in its place.
	say("agent: Explore which model?")
	if got := result(until(wire.Done)); !strings.Contains(got, model+", effort medium") {
		t.Errorf("Explore: %q", got)
	}
	job.Subagents = append(job.Subagents, agent.Subagent{Name: "explorer", About: "to search", Text: "Search.", Effort: "low"})
	say("agent: Explore which model?")
	if got := result(until(wire.Done)); strings.Contains(got, "effort") {
		t.Errorf("Explore is still there: %q", got)
	}
	say("agent: explorer which model?")
	if got := result(until(wire.Done)); !strings.Contains(got, model+", effort low") {
		t.Errorf("explorer: %q", got)
	}
}
