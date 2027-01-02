package agent

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// The lines are as version 2.1.357 writes them.
func began(task, use, parent string) string {
	return fmt.Sprintf(`{"type":"system","subtype":"task_started","task_id":%q,"tool_use_id":%q,"task_type":"local_agent","description":"look","is_backgrounded":false,"parent_task_id":%q}`, task, use, parent)
}

func over(task, use string) string {
	return fmt.Sprintf(`{"type":"system","subtype":"task_notification","task_id":%q,"tool_use_id":%q,"status":"completed"}`, task, use)
}

// by makes a line that of a helper: the hook and the question name the helper
// itself, and what it says names the step that began it.
func by(l, helper, use string) string {
	return strings.NewReplacer(`"input":{"tool_name"`, `"input":{"agent_id":"`+helper+`","tool_name"`, `"subtype":"can_use_tool"`, `"subtype":"can_use_tool","agent_id":"`+helper+`"`,
		`{"type":"assistant"`, `{"type":"assistant","parent_tool_use_id":"`+use+`"`, `{"type":"user"`, `{"type":"user","parent_tool_use_id":"`+use+`"`).Replace(l)
}

// parents gives the kind, the ID and the parent of each step and question.
func (x *held) parents() (out []string) {
	for _, ev := range x.events {
		switch ev.Kind {
		case wire.Tool, wire.Result, wire.Ask:
			out = append(out, strings.TrimSpace(ev.Kind+" "+ev.ID+" "+ev.Parent))
		}
	}
	x.events = nil
	return out
}

func (x *held) told(what string, want ...string) {
	x.t.Helper()
	if got := x.parents(); strings.Join(got, ", ") != strings.Join(want, ", ") {
		x.t.Errorf("%s: %q, want %q", what, got, want)
	}
}

const look = `{"prompt":"look"}`

func TestWhichHelperDoesWhat(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Asks)
	x.says(use("1", "Agent", look), use("2", "Agent", look), mayI("1", "Agent", look), mayI("2", "Agent", look), began("a", "1", ""), began("b", "2", ""))
	x.told("they begin", "tool 1", "tool 2")
	// What it says can come before the question, and the other way around.
	x.says(by(use("3", "Bash", makeIt), "a", "1"), by(hooked("4", "Bash", makeIt), "b", "2"), by(use("4", "Bash", makeIt), "b", "2"),
		by(mayI("4", "Bash", makeIt), "b", "2"), by(mayI("3", "Bash", makeIt), "a", "1"))
	x.told("each asks something", "tool 3 1", "tool 4 2", "ask q-4 2", "ask q-3 1")
	x.says(by(result("4"), "b", "2"), over("b", "2"), result("2"), by(result("3"), "a", "1"), use("5", "Bash", makeIt), mayI("5", "Bash", makeIt))
	x.told("one ended", "result 4 2", "result 2", "result 3 1", "tool 5", "ask q-5")
	x.says(by(mayI("6", "Bash", makeIt), "unknown", ""))
	x.told("a helper that nobody knows", "tool 6", "ask q-6")
}

// A helper inside a helper counts as the outermost one, however deep it is.
func TestAHelperInsideAHelperIsItsStep(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Asks)
	x.says(use("1", "Agent", look), mayI("1", "Agent", look), began("a", "1", ""),
		by(use("2", "Agent", look), "a", "1"), by(mayI("2", "Agent", look), "a", "1"), began("b", "2", "a"),
		by(hooked("3", "Agent", look), "b", "2"), by(mayI("3", "Agent", look), "b", "2"), began("c", "3", "b"),
		by(hooked("4", "Bash", makeIt), "c", "3"), by(mayI("4", "Bash", makeIt), "c", "3"))
	x.told("three deep", "tool 1", "tool 2 1", "tool 3 1", "tool 4 1", "ask q-4 1")
	x.says(over("c", "3"), over("b", "2"), by(result("2"), "a", "1"))
	x.told("the inner ones ended", "result 4 1", "result 3 1", "result 2 1")
	if n := len(x.r.pause.steps); n != 1 {
		t.Errorf("%d steps are open, not only the outer helper", n)
	}
}

// What Claude Code notes for itself about the end of a turn is not for a person.
func TestHowABrokenTurnIsTold(t *testing.T) {
	const (
		inner = `"[ede_diagnostic] result_type=user last_content_type=n/a stop_reason=tool_use"`
		broke = `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":[%s]}`
	)
	for name, c := range map[string]struct {
		kind, line, want string
		halted           bool
	}{
		"after Stop":               {line: fmt.Sprintf(broke, inner), halted: true},
		"after Stop, with more":    {line: fmt.Sprintf(broke, inner+`,"Error: Request was aborted."`), halted: true},
		"after Stop, of Codex":     {kind: wire.OpenAI, line: `{"method":"turn/completed","params":{"threadId":"t","turn":{"status":"interrupted"}}}`, halted: true},
		"by itself":                {line: fmt.Sprintf(broke, inner), want: brokeOff},
		"by itself, without a why": {line: fmt.Sprintf(broke, ""), want: brokeOff},
		"with a reason beside it":  {line: fmt.Sprintf(broke, inner+`,"No conversation found"`), want: "No conversation found"},
		"a limit":                  {line: `{"type":"result","subtype":"success","is_error":true,"result":"You have hit your usage limit"}`, want: "You have hit your usage limit"},
		"with it as the result":    {line: `{"type":"result","subtype":"error_during_execution","is_error":true,"result":` + inner + `}`, want: brokeOff},
		"a good end":               {line: turned},
	} {
		x := newHeld(t, cmp.Or(c.kind, wire.Claude), wire.Yes)
		x.r.halted = c.halted
		x.says(c.line)
		n := 0
		for _, ev := range x.events {
			switch ev.Kind {
			case wire.Done:
				if n++; ev.Text != c.want {
					t.Errorf("%s: %q, want %q", name, ev.Text, c.want)
				}
			case wire.Turned:
				if ev.Turn.Halted != c.halted {
					t.Errorf("%s: stopped by a person: %v", name, ev.Turn.Halted)
				}
			}
		}
		if n != 1 {
			t.Errorf("%s: told %d times", name, n)
		}
	}
}

// Of a private thread those notes are not in the log either. A reason still comes with it.
func TestABrokenTurnOfAPrivateThread(t *testing.T) {
	const line = `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["[ede_diagnostic] a-secret-note","No conversation found"]}`
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	for _, private := range []bool{false, true} {
		logged.Reset()
		x := newHeld(t, wire.Claude, wire.Yes)
		x.r.host.Private = private
		x.says(line)
		if strings.Contains(logged.String(), "a-secret-note") == private {
			t.Errorf("private %v: the log says %q", private, &logged)
		}
		if ev := x.events[len(x.events)-1]; ev.Kind != wire.Done || ev.Text != "No conversation found" {
			t.Errorf("private %v: %+v", private, ev)
		}
	}
}

// Whatever ends an agent, its notes for itself never come in a conversation: when Workmate
// is updated at once or closes, and when they are the last that it wrote.
func TestInnerWordsStayInside(t *testing.T) {
	const line = `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["[ede_diagnostic] result_type=user"]}`
	for _, now := range []bool{false, true} {
		x := newHeld(t, wire.Claude, wire.Yes)
		x.r.pause.atOnce = now
		x.r.ending.Store(true)
		x.says(line)
		for _, ev := range x.events {
			if ev.Kind == wire.Done || strings.Contains(ev.Text, "ede_") {
				t.Errorf("at once %v: %+v", now, ev)
			}
		}
	}
	for text, want := range map[string]string{
		"[ede_diagnostic] a\nended: error_during_execution":    wire.BrokeOff,
		"ended: error_max_turns":                               wire.BrokeOff,
		"No conversation found\nended: error_during_execution": "No conversation found",
		"The build ended: error_code 5 is in the log":          "The build ended: error_code 5 is in the log",
		"You have hit your usage limit":                        "You have hit your usage limit",
		"":                                                     "",
	} {
		if got := wire.Problem(text); got != want {
			t.Errorf("%q gives %q, not %q", text, got, want)
		}
	}
}

// Only one list of steps: that of Workmate.
func TestTheListsOfClaudeCodeAreOff(t *testing.T) {
	for name, j := range map[string]Job{
		"on the computer": {Account: Account{Kind: wire.Claude}},
		"in a sandbox":    {Account: Account{Kind: wire.Claude}, Boxed: true, Box: &noPlace{}},
		"an own model":    {Account: Account{Kind: wire.Own}},
	} {
		args := claudeArgs(j)
		i := slices.Index(args, "--disallowedTools")
		if i < 0 || i+1 == len(args) {
			t.Fatalf("%s: %q", name, args)
		}
		off := strings.Split(args[i+1], ",")
		for _, tool := range []string{"TodoWrite", "TaskCreate", "TaskGet", "TaskUpdate", "TaskList"} {
			if !slices.Contains(off, tool) {
				t.Errorf("%s: it has %s", name, tool)
			}
		}
	}
}

// What a tool says of when to use it comes beside the notes, wherever the agent works.
func TestTheBriefSaysWhenToUseATool(t *testing.T) {
	list := []Tool{{Name: "push"}, {Name: "keep_tasks", Brief: "Keep the list."}}
	for _, x := range []struct {
		name string
		r    *run
		want string
	}{
		{"with notes", &run{host: &Host{}, tools: list, notes: "be kind"}, "Keep the list.\n\nbe kind"},
		{"without notes", &run{host: &Host{}, tools: list}, "Keep the list."},
		{"without the tool", &run{host: &Host{}, tools: list[:1], notes: "be kind"}, "be kind"},
		{"in a sandbox", &run{host: &Host{}, tools: list, notes: "be kind", box: &noPlace{}}, boxNote + "\n\nKeep the list.\n\nbe kind"},
		{"a private thread", &run{host: &Host{Private: true}, tools: list[:1], box: &noPlace{}}, privateNote},
	} {
		if got := x.r.brief(); got != x.want {
			t.Errorf("%s: %q", x.name, got)
		}
	}
}

// A subagent would replace the list of its session.
func TestASubagentKeepsNoList(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Asks)
	called := make(chan string, 10)
	x.h.Call = func(_, use, tool string, _ json.RawMessage) Reply {
		called <- tool + " " + use
		return Reply{Text: "Kept.", OK: true}
	}
	gets := func() string {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			x.r.mu.Lock()
			got := x.answered()
			x.r.mu.Unlock()
			if strings.Contains(got, `"mcp_response"`) {
				return got
			}
		}
		t.Fatal("no answer")
		return ""
	}
	const keep = ownTools + "keep_tasks"
	x.says(use("1", "Agent", look), mayI("1", "Agent", look), began("a", "1", ""))
	for id, helper := range map[string]string{"2": "a", "3": "nobody knows it"} {
		x.says(by(hooked(id, keep, `{}`), helper, "1"))
		x.r.mu.Lock()
		x.answered()
		x.r.mu.Unlock()
		x.says(uses(id, "keep_tasks"))
		if got := gets(); !strings.Contains(got, "Only the main agent keeps the list.") || !strings.Contains(got, `"isError":true`) {
			t.Errorf("of %s: %s", helper, got)
		}
	}
	x.says(by(hooked("4", ownTools+"push", `{}`), "a", "1"), uses("4", "push"))
	gets()
	x.says(hooked("5", keep, `{}`), uses("5", "keep_tasks"))
	if got := gets(); !strings.Contains(got, "Kept.") {
		t.Errorf("of the session itself: %s", got)
	}
	close(called)
	if list := slices.Collect(func(yield func(string) bool) {
		for s := range called {
			if !yield(s) {
				return
			}
		}
	}); !slices.Equal(list, []string{"push 4", "keep_tasks 5"}) {
		t.Errorf("carried out: %q", list)
	}
}

// A session starts however much is closed: what does not fit on the command line goes in a file.
func TestALongListOfClosedPlaces(t *testing.T) {
	for _, n := range []int{1, 40, 80, 2000} {
		j := Job{Account: Account{Kind: wire.Claude}, Rules: filepath.Join(t.TempDir(), "closed", "s.json")}
		for i := range n {
			at := fmt.Sprintf("/home/somebody/projects/work/clients/client number %d", i)
			j.Hidden = append(j.Hidden, at, strings.Replace(at, "work", "work/.workmate/a session", 1))
			j.Copies = append(j.Copies, strings.Replace(at, "work", "work/.workmate/*", 1))
		}
		all := claudeArgs(j)
		at := slices.Index(all, "--settings") + 1
		starts := func(args []string) {
			t.Helper()
			if err := exec.Command(thisProgram(), append([]string{"-test.run=^$", "--"}, args...)...).Run(); err != nil {
				t.Errorf("%d closed places: it does not start: %v", n, err)
			}
		}
		got := fitting(j, all)
		starts(got)
		if short := lineOf(all) <= mostLine; short != slices.Equal(got, all) {
			t.Errorf("%d closed places, %d characters: in a file %v", n, lineOf(all), short)
		} else if b, err := os.ReadFile(j.Rules); !short && (got[at] != j.Rules || string(b) != all[at]) || short && !os.IsNotExist(err) {
			t.Errorf("%d closed places: the file says %q, %v", n, b, err)
		}
		if n > 40 {
			continue // without a file that is too long
		}
		j.Rules = ""
		got = fitting(j, all)
		starts(got)
		for _, h := range j.Hidden {
			if !strings.Contains(got[at], "Read(/"+h+"/**)") || !strings.Contains(got[at], "Edit(/"+h+"/**)") {
				t.Errorf("without a file it does not hear of %s", h)
			}
		}
	}
}
