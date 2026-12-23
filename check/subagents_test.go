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
}
