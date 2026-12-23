//go:build check

package check

import (
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestAgentsMeasured holds the real agents to what the diagnosis needs from
// them, because their numbers may change with every version.
func TestAgentsMeasured(t *testing.T) {
	folder := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", folder).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	url := fakeModel(t, folder)
	for _, c := range []struct {
		account agent.Account
		model   string
	}{{ownModels(t, url), "own-model"}, {openAI(t, url), "gpt-6-sol"}} {
		t.Run(c.account.Kind, func(t *testing.T) {
			evs := make(chan wire.Event, 1000)
			var once sync.Once
			var h *agent.Host
			h = &agent.Host{Emit: func(_ string, ev wire.Event) {
				if ev.Kind == wire.Ask {
					go func() { // a person needs a moment
						once.Do(func() { time.Sleep(1500 * time.Millisecond) })
						h.Answer("s", ev.ID, true, true)
					}()
				}
				evs <- ev
			}}
			defer h.Close()
			job := agent.Job{Session: "s", Folder: folder, Account: c.account, Model: c.model}
			say := func(text string) (turn wire.Turn, tool wire.Event) {
				t.Helper()
				job.Since = time.Now()
				if err := h.Send(job, text); err != nil {
					t.Fatal(err)
				}
				for end := time.After(30 * time.Second); ; {
					select {
					case ev := <-evs:
						switch ev.Kind {
						case wire.Turned:
							turn = *ev.Turn
						case wire.Result:
							tool = ev
						case wire.Stopped:
							t.Fatal(ev.Text)
						case wire.Done:
							if ev.Text != "" {
								t.Fatal(ev.Text)
							}
							return turn, tool
						}
					case <-end:
						t.Fatal("no end")
					}
				}
			}
			x, tool := say("run: sleep 1; echo x > slept.txt")
			t.Logf("%+v", x)
			if x.Asks != 1 || x.Asked < 1400 || x.Asked > 4000 {
				t.Errorf("the wait for a person: %d questions, %d ms", x.Asks, x.Asked)
			}
			if x.Tools < 900 || x.Tools > 4000 || tool.MS < 900 || tool.MS > 4000 {
				t.Errorf("the command took a second: %d and %d ms", x.Tools, tool.MS)
			}
			if x.Start == 0 || x.First == 0 || x.Calls != 2 || x.In < 1000 || x.Out == 0 || x.Agent == "" || x.Name != c.model {
				t.Errorf("%+v", x)
			}
			y, _ := say("hello")
			t.Logf("%+v", y)
			if y.Start != 0 || y.Tools != 0 || y.Asked != 0 || y.Calls != 1 || y.In < x.In/4 || y.In >= x.In {
				t.Errorf("the turn after it: %+v", y)
			}
			z, _ := say("busy: 2")
			t.Logf("%+v", z)
			// Codex does not tell of every time that it tries again.
			if c.account.Kind != wire.OpenAI && (z.Retries != 2 || z.Retry != "503 overloaded" || z.RetryWait == 0) {
				t.Errorf("a provider that is too busy: %+v", z)
			}
		})
	}
}
