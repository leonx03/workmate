//go:build check

package check

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestContext fills a conversation with each kind of agent and has it
// summarised: when asked, at a limit, and not at all.
func TestContext(t *testing.T) {
	url := fakeModel(t, t.TempDir())
	for _, c := range []struct {
		account agent.Account
		model   string
		size    int // of the window, as the agent tells it
		stop    int // where it summarises by itself
	}{
		{ownModels(t, url), "own-model", 65536, 65536 - 8192 - 13000},
		{openAI(t, url), "gpt-6-sol", 258400, 244800},
	} {
		t.Run(c.account.Kind, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			var evs []wire.Event
			h := &agent.Host{Emit: func(_ string, ev wire.Event) { mu.Lock(); evs = append(evs, ev); mu.Unlock() }}
			defer h.Close()
			// until collects what happens up to and including a kind of event.
			until := func(kind string) (got []wire.Event) {
				t.Helper()
				for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
					mu.Lock()
					for i, ev := range evs {
						if ev.Kind == kind {
							got, evs = evs[:i+1:i+1], evs[i+1:]
							mu.Unlock()
							return got
						}
					}
					mu.Unlock()
				}
				t.Fatalf("waited in vain for %s", kind)
				return nil
			}
			count := func(list []wire.Event, kind string) (n int) {
				for _, ev := range list {
					if ev.Kind == kind {
						n++
					}
				}
				return
			}
			job := agent.Job{Session: "s", Folder: t.TempDir(), Account: c.account, Model: c.model}
			if h.Compact(job, "") == nil {
				t.Error("a summary of nothing")
			}
			say := func(text string) {
				t.Helper()
				if err := h.Send(job, text); err != nil {
					t.Fatal(err)
				}
			}
			// full waits for a size that ok agrees with.
			full := func(ok func(wire.Context) bool) wire.Context {
				t.Helper()
				for {
					got := until(wire.Measured)
					if now := *got[len(got)-1].Context; ok(now) {
						return now
					}
				}
			}

			say("hello")
			job.Conversation = until(wire.Agent)[0].ID
			first := full(func(c wire.Context) bool { return c.Used > 0 })
			if first.Size != c.size || first.Stop != c.stop {
				t.Errorf("window: %+v, want %d and %d", first, c.size, c.stop)
			}
			if c.account.Kind == wire.Own && (first.Fixed == 0 || first.Fixed > first.Used) {
				t.Errorf("no share of instructions and tools: %+v", first)
			}
			say("fill: 12000")
			// Not all 12000: before the first answer Claude Code guesses the size
			// of its tools, and that is more than the fake model counts.
			grown := full(func(c wire.Context) bool { return c.Used > first.Used+6000 })

			for range 3 { // what was said last stays as it is
				say("a short one")
				until(wire.Text)
			}

			// When a person asks for it.
			if err := h.Compact(job, "the secret word"); err != nil {
				t.Fatal(err)
			}
			got := until(wire.Compacted)
			ev := got[len(got)-1]
			if !ev.OK || ev.Auto || ev.Before < grown.Used || ev.After == 0 || ev.After >= ev.Before-5000 || count(got, wire.Compacting) != 1 {
				t.Errorf("%+v, from %+v", ev, grown)
			}
			if c.account.Kind == wire.Own && (!strings.HasPrefix(ev.Text, "A made-up summary") || strings.Contains(ev.Text, ".jsonl")) {
				t.Errorf("the summary: %q", ev.Text)
			}
			done := until(wire.Done)
			if done[len(done)-1].Text != "" {
				t.Errorf("%+v", done)
			}
			// What the program says about it is not from the agent.
			if all := append(got, done...); count(all, wire.Text)+count(all, wire.Delta) != 0 || strings.ContainsAny(ev.Text, "<>") {
				t.Errorf("words of the program: %+v", all)
			}

			// At the limit of a person, after the answer, and nobody waits for it.
			job.Room.Limit = ev.After + 5000
			say("fill: 12000")
			say("and this one waits")
			if got := until(wire.Done); count(got, wire.Compacted) != 0 {
				t.Error("summarised before the answer was finished")
			}
			got = until(wire.Compacted)
			if ev := got[len(got)-1]; !ev.OK || !ev.Auto || ev.Before < job.Room.Limit || ev.After >= ev.Before {
				t.Errorf("%+v, limit %d", ev, job.Room.Limit)
			}
			if count(got, wire.Done) == 0 {
				until(wire.Done)
			}

			// By hand: the agent goes past the limit, and no summary comes.
			job.Room.Manual = true
			say("fill: 12000")
			if now := full(func(c wire.Context) bool { return c.Used >= job.Room.Limit }); c.account.Kind == wire.Own && now.Stop != 0 {
				t.Errorf("it would still summarise by itself at %d", now.Stop)
			}
			time.Sleep(time.Second)
			mu.Lock()
			if count(evs, wire.Compacting) != 0 {
				t.Error("summarised although nobody asked")
			}
			mu.Unlock()
		})
	}
}
