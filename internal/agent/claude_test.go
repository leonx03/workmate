package agent

import (
	"fmt"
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
