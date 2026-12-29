package agent

import (
	"bytes"
	"cmp"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"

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
