//go:build check

package check

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestToolSearch lets an own model ask for the tool search of Claude Code. The
// template of such a model refuses what that gives, and Claude Code then keeps
// asking. A conversation that got stuck on it goes on once the search is off.
func TestToolSearch(t *testing.T) {
	folder := t.TempDir()
	account := ownModels(t, fakeModel(t, folder))
	say := func(account agent.Account, conversation, text string) (said, talk string) {
		t.Helper()
		evs := make(chan wire.Event, 1000)
		h := &agent.Host{Emit: func(_ string, ev wire.Event) { evs <- ev }}
		defer h.Close()
		if err := h.Send(agent.Job{Session: "s", Folder: folder, Account: account, Model: "own-model", Conversation: conversation}, text); err != nil {
			t.Fatal(err)
		}
		for end := time.After(20 * time.Second); ; {
			select {
			case ev := <-evs:
				switch ev.Kind {
				case wire.Agent:
					talk = ev.ID
				case wire.Text:
					said += ev.Text + "\n"
				case wire.Done, wire.Stopped:
					return said + ev.Text, talk
				}
			case <-end:
				return said, talk
			}
		}
	}
	said, _ := say(account, "", "load: WebFetch")
	if !strings.Contains(said, "No such tool available: ToolSearch") {
		t.Errorf("not a search that is off: %q", said)
	}

	// As it was before: the search is on, and the conversation gets stuck.
	old := exec.Command("claude", "-p", "--model=own-model", "--output-format", "json", "load: WebFetch")
	old.Dir = folder
	old.Env = append(os.Environ(), "CLAUDE_CONFIG_DIR="+account.Dir, "ANTHROPIC_BASE_URL="+account.URL, "ANTHROPIC_AUTH_TOKEN=none",
		"ANTHROPIC_API_KEY=", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "ENABLE_TOOL_SEARCH=true", "CLAUDE_CODE_MAX_RETRIES=1")
	out, _ := old.Output()
	var stuck struct {
		ID     string `json:"session_id"`
		Failed bool   `json:"is_error"`
		Result string `json:"result"`
	}
	json.Unmarshal(out, &stuck)
	if !stuck.Failed || !strings.Contains(stuck.Result, "tool_reference") {
		t.Fatalf("did not get stuck: %s", out)
	}
	// The fake model answers to the tool, that stands in the same message.
	if said, talk := say(account, stuck.ID, "hello"); talk != stuck.ID || !strings.Contains(said, "The tool said: ") {
		t.Errorf("does not go on: %q in %s, not %s", said, talk, stuck.ID)
	}
}

// TestOneListOfSteps looks at the tools that a model really gets. The one for the list of Workmate is
// there from the start, and those that the agents have themselves for that are not.
func TestOneListOfSteps(t *testing.T) {
	folder := t.TempDir()
	url := fakeModel(t, folder)
	for name, x := range map[string]struct {
		account agent.Account
		model   string // by its name Claude Code takes it for an older one, which has lists of its own
	}{"Claude Code": {ownModels(t, url), "claude-sonnet-4-5"}, "Codex": {openAI(t, url), "own-model"}} {
		ended := make(chan string, 1)
		h := &agent.Host{Emit: func(_ string, ev wire.Event) {
			if ev.Kind == wire.Done || ev.Kind == wire.Stopped {
				ended <- ev.Text
			}
		}, Tools: []agent.Tool{{Name: "keep_tasks", Description: "Keeps the list.", Always: true, Brief: "Use the list of " + name + ".",
			Input: map[string]any{"type": "object", "properties": map[string]any{}}}}}
		err := h.Send(agent.Job{Session: "s", Folder: folder, Account: x.account, Model: x.model}, "hello "+name)
		if err == nil {
			select {
			case text := <-ended:
				if text != "" {
					t.Errorf("%s: %s", name, text)
				}
			case <-time.After(40 * time.Second):
				t.Errorf("%s: no end", name)
			}
		}
		h.Close()
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.Get(url + "/requests")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		asked := string(b)
		for _, has := range []string{"hello " + name, "keep_tasks", "Use the list of " + name + "."} {
			if !strings.Contains(asked, has) {
				t.Errorf("%s: %q is not in what the model gets", name, has)
			}
		}
		for _, no := range []string{"TodoWrite", "TaskCreate", "TaskGet", "TaskUpdate", "TaskList", "update_plan"} {
			if strings.Contains(asked, `"`+no+`"`) || strings.Contains(asked, `\"`+no+`\"`) {
				t.Errorf("%s: the model has %s too", name, no)
			}
		}
	}
}
