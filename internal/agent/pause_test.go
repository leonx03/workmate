package agent

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// held is an agent without a program: the test says its lines.
type held struct {
	t      *testing.T
	h      *Host
	r      *run
	out    *sink
	events []wire.Event
}

func newHeld(t *testing.T, kind, may string) *held {
	x := &held{t: t, out: &sink{}, h: &Host{Thinks: time.Hour, Decide: func(string, Action) string { return may }}}
	x.h.Emit = func(_ string, ev wire.Event) { x.events = append(x.events, ev) }
	x.r = &run{host: x.h, session: "s", folder: t.TempDir(), account: Account{Kind: kind}, stdin: x.out, asks: map[string]question{}, turns: 1, begun: true, began: time.Now()}
	if kind == wire.OpenAI {
		x.r.p = &codex{r: x.r, thread: "t", calls: map[string]string{}, shown: map[string]bool{}, edits: map[string]string{}, paths: map[string][]string{}}
	} else {
		x.r.p = &claude{r: x.r, greeted: true}
	}
	x.h.all = map[string]*run{"s": x.r}
	t.Cleanup(func() {
		if x.r.idle != nil {
			x.r.idle.Stop()
		}
	})
	return x
}

func (x *held) says(lines ...string) {
	for _, l := range lines {
		x.r.work.Lock()
		x.r.p.handle([]byte(l), x.r.emit)
		x.r.work.Unlock()
	}
}

// answered returns what the agent got since the last time.
func (x *held) answered() string {
	defer x.out.Reset()
	return x.out.String()
}

func (x *held) steps() (out []string) {
	for _, s := range x.h.Steps() {
		out = append(out, s.Kind+" "+s.ID)
	}
	slices.Sort(out)
	return out
}

func (x *held) want(what string, want ...string) {
	x.t.Helper()
	if got := x.steps(); !slices.Equal(got, want) {
		x.t.Errorf("%s: %q, want %q", what, got, want)
	}
}

func use(id, tool, input string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":%q,"name":%q,"input":%s}]}}`, id, tool, input)
}

func hooked(id, tool, input string) string {
	return fmt.Sprintf(`{"type":"control_request","request_id":"h-%s","request":{"subtype":"hook_callback","callback_id":"where","tool_use_id":%q,"input":{"tool_name":%q,"tool_input":%s}}}`, id, id, tool, input)
}

func mayI(id, tool, input string) string {
	return fmt.Sprintf(`{"type":"control_request","request_id":"q-%s","request":{"subtype":"can_use_tool","tool_name":%q,"tool_use_id":%q,"input":%s}}`, id, tool, id, input)
}

func result(id string) string {
	return fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":%q,"content":"ok"}]},"tool_use_result":{"stdout":"ok"}}`, id)
}

const makeIt = `{"command":"make it"}`

func TestNoStepBeginsWhileItIsHeld(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.says(use("1", "Bash", makeIt), hooked("1", "Bash", makeIt))
	if got := x.answered(); !strings.Contains(got, `"h-1"`) || strings.Contains(got, "deny") {
		t.Fatalf("a step does not begin: %s", got)
	}
	x.h.Pause()
	x.says(mayI("1", "Bash", makeIt)) // it did not run yet, so it can still wait
	x.want("held at the question")
	if got := x.answered(); got != "" {
		t.Errorf("a held step got %s", got)
	}
	x.h.Lift()
	if got := x.answered(); !strings.Contains(got, `"q-1"`) || !strings.Contains(got, "allow") {
		t.Errorf("after the update was called off it got %s", got)
	}
	x.want("it runs", "step 1")
	x.h.Pause()
	x.says(use("2", "Bash", makeIt), hooked("2", "Bash", makeIt))
	x.want("one runs and one waits", "step 1")
	x.says(result("1"))
	x.want("the first one is done")
	x.says(`{"type":"control_cancel_request","request_id":"h-2"}`)
	x.h.Lift()
	if got := x.answered(); strings.Contains(got, `"h-2"`) {
		t.Errorf("what was taken back got an answer: %s", got)
	}
}

// What is never allowed gets its no at once: that is no step.
func TestANoDoesNotWait(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.No)
	x.h.Pause()
	x.says(mayI("1", "Bash", makeIt))
	if got := x.answered(); !strings.Contains(got, "deny") {
		t.Errorf("it got %s", got)
	}
}

func TestAQuestionWaitsToo(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Asks)
	x.says(use("1", "Bash", makeIt), hooked("1", "Bash", makeIt), mayI("1", "Bash", makeIt))
	x.h.Pause()
	x.want("an open question is a safe point")
	x.says(use("2", "Bash", makeIt), hooked("2", "Bash", makeIt))
	asked := func() (n int) {
		for _, ev := range x.events {
			if ev.Kind == wire.Ask {
				n++
			}
		}
		return n
	}
	if asked() != 1 {
		t.Errorf("%d questions", asked())
	}
	if !x.h.Answer("s", "q-1", true, true) {
		t.Fatal("the question is gone")
	}
	x.want("a yes lets it run", "step 1")
}

func TestThinkingIsAStepForAWhile(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.want("before")
	x.h.Pause()
	x.want("it writes", "writing writing-s")
	x.h.Thinks = -1 // also on a coarse clock
	x.want("it only thinks")
	x.h.Thinks = time.Hour
	x.r.now.compact = true
	x.want("a summary", "summary summary-s")
	x.r.halted = true
	x.want("a person stopped it", "tidying tidying-s")
}

func TestNoNewLongWork(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.h.Gather()
	for n, l := range []string{hooked("1", "Agent", `{"prompt":"look"}`), hooked("2", "Bash", `{"command":"make it","run_in_background":true}`), hooked("3", "Monitor", makeIt)} {
		x.says(l)
		if got := x.answered(); !strings.Contains(got, `"permissionDecision":"deny"`) || !strings.Contains(got, "Not now") {
			t.Errorf("%d got %s", n, got)
		}
	}
	x.says(hooked("4", "Bash", makeIt))
	if got := x.answered(); strings.Contains(got, "deny") {
		t.Errorf("an ordinary step got %s", got)
	}
	x.want("only that one runs", "step 4")
}

func TestLongWorkOfClaude(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.says(use("1", "Agent", `{"prompt":"look"}`), hooked("1", "Agent", `{"prompt":"look"}`), mayI("1", "Agent", `{"prompt":"look"}`))
	x.want("before Claude Code says so", "helper 1")
	x.says(`{"type":"system","subtype":"task_started","task_id":"a","tool_use_id":"1","task_type":"local_agent","description":"look","is_backgrounded":false}`,
		`{"type":"assistant","parent_tool_use_id":"1","message":{"content":[{"type":"tool_use","id":"2","name":"Bash","input":{"command":"ls"}}]}}`, hooked("2", "Bash", `{"command":"ls"}`))
	x.want("with its own step", "helper a")
	x.answered()
	got, ok := x.h.EndWork("a", "you")
	if sent := x.answered(); !ok || got.Session != "s" || !strings.Contains(got.Text, "A helper: look (ended by you)") || !strings.Contains(sent, `"stop_task"`) || !strings.Contains(sent, `"a"`) {
		t.Errorf("%v %+v, sent %s", ok, got, sent)
	}
	x.says(`{"type":"system","subtype":"task_notification","task_id":"a","status":"stopped"}`, result("1"))
	x.want("ended")
	x.says(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b","task_type":"local_bash","description":"serve"}]}`, `{"type":"result"}`)
	x.want("it goes on after the turn", "background b")
	if _, ok := x.h.EndWork("nothing", "you"); ok {
		t.Error("it ended what is not there")
	}
	x.says(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`)
	x.want("it ended by itself")
}

// Claude Code begins a turn by itself when something in the background ended.
func TestATurnOfItsOwn(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.says(`{"type":"result"}`)
	if len(x.h.Live()) != 0 {
		t.Fatal("still busy")
	}
	x.says(`{"type":"system","subtype":"init"}`)
	x.h.Pause()
	if len(x.h.Live()) != 1 {
		t.Error("nobody knows that it is at work")
	}
	x.want("it is no safe point", "writing writing-s")
	x.says(`{"type":"result"}`)
	x.want("and then it is")
}

func TestAMessageWaitsWhileItIsHeld(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.says(`{"type":"result"}`)
	x.answered()
	x.h.Pause()
	if err := x.r.say(turn{id: "m", text: "hello"}); err != nil || x.answered() != "" {
		t.Fatalf("it began: %v", err)
	}
	x.h.Lift()
	if got := x.answered(); !strings.Contains(got, "hello") || !x.r.begun {
		t.Errorf("it did not begin: %s", got)
	}
	x.says(`{"type":"result"}`)
	x.h.Pause()
	x.r.say(turn{id: "n", text: "more"})
	if back := x.h.Interrupt("s"); !slices.Equal(back, []string{"n"}) || x.r.turns != 0 {
		t.Errorf("given back: %q", back)
	}
}

func TestLongWorkOfCodex(t *testing.T) {
	x := newHeld(t, wire.OpenAI, wire.Yes)
	began := func(id string) string {
		return fmt.Sprintf(`{"method":"item/started","params":{"threadId":"t","item":{"type":"commandExecution","id":%q,"command":"make it"}}}`, id)
	}
	ask := func(id string) string {
		return fmt.Sprintf(`{"id":7,"method":"item/commandExecution/requestApproval","params":{"threadId":"t","itemId":%q,"command":"make it"}}`, id)
	}
	x.says(began("1"))
	x.want("one that asks nothing", "step 1")
	x.h.Pause()
	x.says(ask("1"))
	x.want("it is held")
	if got := x.answered(); got != "" {
		t.Errorf("it got %s", got)
	}
	x.h.Lift()
	if got := x.answered(); !strings.Contains(got, `"accept"`) {
		t.Errorf("it got %s", got)
	}
	x.says(`{"method":"turn/completed","params":{"threadId":"t","turn":{"status":"completed"}}}`)
	x.want("it goes on after the turn", "background 1")
	if _, ok := x.h.EndWork("1", "you"); !ok {
		t.Fatal("it cannot be ended")
	}
	c := x.r.p.(*codex)
	for id, method := range c.calls {
		if method == listCommands {
			x.says(fmt.Sprintf(`{"id":%s,"result":{"data":[{"itemId":"0","processId":"8"},{"itemId":"1","processId":"9"}]}}`, id))
		}
	}
	if got := x.answered(); !strings.Contains(got, `terminate`) || !strings.Contains(got, `"9"`) || strings.Contains(got, `"8"`) {
		t.Errorf("it sent %s", got)
	}
	x.says(`{"method":"item/completed","params":{"threadId":"t","item":{"type":"commandExecution","id":"1","command":"make it","status":"failed","exitCode":-1}}}`)
	x.want("ended")
}

// What was found of something that was left running is kept by its name, so another
// thing has another one.
func TestWhatIsLeftRunningHasItsOwnName(t *testing.T) {
	x := newHeld(t, wire.OpenAI, wire.Yes)
	x.r.cmd = &exec.Cmd{} // as if it has a program
	x.r.group = newGroup(x.r.cmd, "")
	left := func(id, command string) string {
		t.Helper()
		x.says(fmt.Sprintf(`{"method":"item/started","params":{"threadId":"t","item":{"type":"commandExecution","id":%q,"command":%q}}}`, id, command),
			fmt.Sprintf(`{"method":"item/completed","params":{"threadId":"t","item":{"type":"commandExecution","id":%q,"command":%[2]q,"status":"completed","exitCode":0}}}`, id, command))
		for _, s := range x.h.Steps() {
			if strings.Contains(s.Text, "left running") {
				if again := x.h.Steps(); again[0].ID != s.ID {
					t.Errorf("it is called %s and then %s", s.ID, again[0].ID)
				}
				if f := x.h.Facts("s", []string{s.ID})[0]; !strings.Contains(f, command) {
					t.Errorf("of %s is known: %s", s.ID, f)
				}
				return s.ID
			}
		}
		t.Fatalf("nothing is left of %s: %+v", command, x.h.Steps())
		return ""
	}
	one := left("1", "serve one &")
	x.r.pause.left = nil // it ended
	two := left("2", "serve two &")
	if one == two {
		t.Errorf("both are called %s", one)
	}
	if _, ok := x.h.EndIn("s", one, "you", true); ok {
		t.Error("the word about the first ended the second")
	}
	if got, ok := x.h.EndIn("s", two, "you", true); !ok || !strings.Contains(got.Text, "serve two") {
		t.Errorf("%v %+v", ok, got)
	}
}

func TestHowAParkedTurnEnds(t *testing.T) {
	park := func(x *held) []wire.Event {
		x.events = nil
		x.r.mu.Lock()
		defer x.r.mu.Unlock()
		x.r.pause.parking, x.r.pause.ended = true, []string{"A command: serve (ended by you)"}
		x.r.parked(&wire.Turn{})
		return x.events
	}
	x := newHeld(t, wire.Claude, wire.Yes)
	x.h.Pause()
	x.says(use("1", "Bash", makeIt), hooked("1", "Bash", makeIt))
	got := park(x)
	if len(got) != 3 || got[0].Kind != wire.Result || got[0].ID != "1" || got[0].OK || got[0].Text != NotRun || got[1].Kind != wire.Turned {
		t.Fatalf("%+v", got)
	}
	if end := got[2]; end.Kind != wire.Stopped || end.Cut != wire.CutUpdate || !strings.Contains(end.Detail, "did not run") || !strings.Contains(end.Detail, "- Bash: make it") || !strings.Contains(end.Detail, "- A command: serve (ended by you)") {
		t.Errorf("%+v", end)
	}

	// A step that began at the last moment is as open as after a crash.
	x = newHeld(t, wire.Claude, wire.Yes)
	x.says(use("1", "Bash", makeIt), hooked("1", "Bash", makeIt))
	if got = park(x); len(got) != 2 || got[1].Kind != wire.Stopped || got[1].Cut != wire.CutOpen {
		t.Errorf("%+v", got)
	}

	// Both can lose what they did not write down yet. Claude Code then says itself
	// that nobody knows how that step went.
	x = newHeld(t, wire.Claude, wire.Yes)
	x.says(use("1", "Bash", makeIt), hooked("1", "Bash", makeIt), result("1"))
	x.h.Pause()
	x.says(use("2", "Bash", makeIt), hooked("2", "Bash", makeIt))
	if got = park(x); len(got) != 3 || !strings.HasPrefix(got[2].Detail, "These steps have a result, also if the conversation does not show it:\n- Bash: make it\n\nThese steps did not run") {
		t.Errorf("%+v", got)
	}
	x = newHeld(t, wire.OpenAI, wire.Yes)
	x.says(`{"method":"item/started","params":{"threadId":"t","item":{"type":"commandExecution","id":"1","command":"make it"}}}`,
		`{"method":"item/completed","params":{"threadId":"t","item":{"type":"commandExecution","id":"1","command":"make it","status":"completed","exitCode":0}}}`)
	if got = park(x); len(got) != 2 || !strings.Contains(got[1].Detail, "have a result") || !strings.Contains(got[1].Detail, "- Command: make it") {
		t.Errorf("%+v", got)
	}
}

func TestAQuestionInTheMiddleOfAStep(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.says(use("1", "Bash", makeIt), hooked("1", "Bash", makeIt))
	no := make(chan bool)
	go func() { no <- x.h.AskWithin("s", wire.Event{Tool: "the internet", Text: "example.com"}).OK }()
	var id string
	for id == "" {
		x.r.mu.Lock()
		for k := range x.r.asks {
			id = k
		}
		x.r.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	x.h.Pause()
	x.want("the step and its question", "question "+id, "step 1")
	if _, ok := x.h.EndWork(id, "you"); !ok || <-no {
		t.Error("ending it is not a no")
	}
	x.want("only the step", "step 1")
}

// The tools of Workmate ask before they do anything.
func TestAToolThatAsksDidNothingYet(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.says(use("1", "mcp__workmate__push", `{}`), hooked("1", "mcp__workmate__push", `{}`))
	x.h.Pause()
	x.want("it runs", "step 1")
	x.r.asks["workmate-1"] = question{done: make(chan Said, 1)}
	x.want("it asks")
}

// Claude Code asks for the steps of a helper inside a helper, but never says how
// they went. The lines are as version 2.1.357 writes them.
func TestAHelperInsideAHelper(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	by := func(l, helper string) string { // the hook and the question name the helper
		return strings.NewReplacer(`"input":{"tool_name"`, `"input":{"agent_id":"`+helper+`","tool_name"`, `"subtype":"can_use_tool"`, `"subtype":"can_use_tool","agent_id":"`+helper+`"`).Replace(l)
	}
	const look = `{"prompt":"look"}`
	x.says(use("1", "Agent", look), hooked("1", "Agent", look), mayI("1", "Agent", look),
		`{"type":"system","subtype":"task_started","task_id":"a","tool_use_id":"1","task_type":"local_agent","description":"look","is_backgrounded":false,"spawn_depth":1}`,
		by(hooked("2", "Agent", look), "a"), by(mayI("2", "Agent", look), "a"),
		`{"type":"system","subtype":"task_started","task_id":"b","tool_use_id":"2","task_type":"local_agent","description":"look","is_backgrounded":false,"spawn_depth":2,"parent_task_id":"a"}`,
		by(hooked("3", "Bash", makeIt), "b"), by(mayI("3", "Bash", makeIt), "b"))
	x.want("all of it is one piece of long work", "helper a")
	x.h.Thinks = -1 // also on a coarse clock
	x.h.Pause()
	x.says(`{"type":"system","subtype":"task_updated","task_id":"b","patch":{"status":"completed"}}`, `{"type":"system","subtype":"task_notification","task_id":"b","tool_use_id":"2","status":"completed"}`)
	x.want("the outer one goes on", "helper a")
	x.says(result("2"))
	if len(x.r.pause.steps) != 1 {
		t.Errorf("steps of the inner helper are still open: %v", x.r.pause.steps)
	}
	ends := 0
	for _, ev := range x.events {
		if ev.Kind == wire.Result && ev.ID == "3" {
			ends++
		}
	}
	if ends != 1 {
		t.Errorf("the page hears %d times that the step ended", ends)
	}
	x.want("the outer one goes on", "helper a")
	x.says(`{"type":"system","subtype":"task_notification","task_id":"a","tool_use_id":"1","status":"completed"}`, result("1"))
	x.want("a safe point")
}

// notes is a Keeper in memory.
type notes struct {
	list   []Kept
	full   bool // nothing can be written
	behind bool // what was taken away is still on the disk
}

func (n *notes) Keep(_ string, q Kept) error {
	if n.full {
		return errors.New("full")
	}
	n.Drop("", q.ID)
	n.list = append(n.list, q)
	return nil
}

func (n *notes) Clean(string) error {
	if n.behind = n.behind && n.full; n.behind {
		return errors.New("full")
	}
	return nil
}

func (n *notes) Drop(_, id string) error {
	n.list = slices.DeleteFunc(n.list, func(x Kept) bool { return x.ID == id })
	n.behind = n.full
	return n.Clean("")
}

func (n *notes) Answer(_, hash string, open []string) (Said, bool) {
	for i, x := range n.list {
		if x.Hash == hash && x.Got != nil && !slices.Contains(open, x.ID) {
			n.list = slices.Delete(n.list, i, i+1)
			if n.behind = n.full; n.full {
				break
			}
			return *x.Got, true
		}
	}
	return Said{}, false
}

func (x *held) parks() wire.Event {
	x.t.Helper()
	x.r.mu.Lock()
	defer x.r.mu.Unlock()
	x.r.pause.parking = true
	x.r.parked(&wire.Turn{})
	return x.events[len(x.events)-1]
}

func (x *held) asked() (n int) {
	for _, ev := range x.events {
		if ev.Kind == wire.Ask {
			n++
		}
	}
	return n
}

func TestAnAnswerCountsOnceForExactlyThat(t *testing.T) {
	codexRun := func(command, dir, reason string) string {
		return fmt.Sprintf(`{"id":7,"method":"item/commandExecution/requestApproval","params":{"threadId":"t","itemId":"1","command":%q,"cwd":%q,"reason":%q}}`, command, dir, reason)
	}
	codexEdit := func(diff string) []string {
		return []string{fmt.Sprintf(`{"method":"item/started","params":{"threadId":"t","item":{"type":"fileChange","id":"1","changes":[{"path":"/w/a","kind":{"type":"update"},"diff":%q}]}}}`, diff),
			`{"id":7,"method":"item/fileChange/requestApproval","params":{"threadId":"t","itemId":"1"}}`}
	}
	run := func(input string) []string { return []string{mayI("1", "Bash", input)} }
	for _, c := range []struct {
		name, kind  string
		first, next []string
		same        bool
	}{
		{"the same", wire.Claude, run(`{"command":"make it"}`), run(`{"command":"make it"}`), true},
		{"another description", wire.Claude, run(`{"command":"make it","description":"Builds"}`), run(`{"description":"Makes all","command":"make it"}`), true},
		{"another command", wire.Claude, run(`{"command":"make it"}`), run(`{"command":"make it all"}`), false},
		{"more with it", wire.Claude, run(`{"command":"make it"}`), run(`{"command":"make it","run_in_background":true}`), false},
		{"text that looks like more", wire.Claude, run(`{"command":"make it","timeout":5}`), run(`{"command":"make it\ntimeout: 5"}`), false},
		{"another tool", wire.Claude, run(`{"command":"make it"}`), []string{mayI("1", "PowerShell", `{"command":"make it"}`)}, false},
		{"another folder", wire.Claude, run(`{"command":"make it"}`), []string{`{"type":"control_request","request_id":"h","request":{"subtype":"hook_callback","callback_id":"where","tool_use_id":"1","input":{"cwd":` + strconv.Quote(filepath.Join(os.TempDir(), "x")) + `,"tool_name":"Bash","tool_input":{"command":"make it"}}}}`, mayI("1", "Bash", `{"command":"make it"}`)}, false},
		{"a description that is no name", wire.Claude, []string{mayI("1", "Odd", `{"description":"a"}`)}, []string{mayI("1", "Odd", `{"description":"b"}`)}, false},
		{"Codex", wire.OpenAI, []string{codexRun("make it", "/w", "to build")}, []string{codexRun("make it", "/w", "to make it")}, true},
		{"Codex elsewhere", wire.OpenAI, []string{codexRun("make it", "/w", "")}, []string{codexRun("make it", "/x", "")}, false},
		{"Codex, an edit", wire.OpenAI, codexEdit("+a"), codexEdit("+a"), true},
		{"Codex, another edit", wire.OpenAI, codexEdit("+a"), codexEdit("+b"), false},
	} {
		for _, ok := range []bool{true, false} {
			t.Run(fmt.Sprint(c.name, " ", ok), func(t *testing.T) {
				kept := &notes{}
				x := newHeld(t, c.kind, wire.Asks)
				x.h.Keeper = kept
				x.says(c.first...)
				x.h.Pause()
				end := x.parks()
				if len(end.Asks) != 1 || end.Cut != wire.CutUpdate || len(kept.list) != 1 || kept.list[0].ID != end.Asks[0] || kept.list[0].Got != nil {
					t.Fatalf("%+v, kept %+v", end, kept.list)
				}
				kept.list[0].Got = &Said{OK: ok}

				// The agent of the new version.
				x = newHeld(t, c.kind, wire.Asks)
				x.h.Keeper = kept
				x.says(c.next...)
				got, yes := x.answered(), `"behavior":"allow"`
				if c.kind == wire.OpenAI {
					yes = `"decision":"accept"`
				}
				if !c.same {
					if x.asked() != 1 || strings.Contains(got, yes) || len(kept.list) != 1 {
						t.Errorf("asked %d times, and it got %s", x.asked(), got)
					}
					return
				}
				if x.asked() != 0 || strings.Contains(got, yes) != ok || len(kept.list) != 0 {
					t.Fatalf("asked %d times, and it got %s", x.asked(), got)
				}
				if x.says(c.next...); x.asked() != 1 || strings.Contains(x.answered(), yes) {
					t.Error("the answer counts twice")
				}
			})
		}
	}
}

// The rights at that moment go before an answer from earlier.
func TestAnAnswerIsNoRight(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Asks)
	kept := &notes{}
	x.h.Keeper = kept
	x.says(mayI("1", "Bash", makeIt))
	x.h.Pause()
	x.parks()
	kept.list[0].Got = &Said{OK: true}
	x = newHeld(t, wire.Claude, wire.No)
	x.h.Keeper = kept
	if x.says(mayI("1", "Bash", makeIt)); strings.Contains(x.answered(), `"allow"`) {
		t.Error("it may do what is not allowed any more")
	}
}

func TestAnAnswerWhileItIsHeld(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Asks)
	kept := &notes{}
	x.h.Keeper = kept
	x.says(mayI("1", "Bash", makeIt))
	x.h.Pause()
	x.answered()
	if !x.h.Answer("s", "q-1", true, false) || x.answered() != "" {
		t.Fatal("a step began while nothing may")
	}
	if x.h.Answer("s", "q-1", false, false) {
		t.Error("it is answered twice")
	}
	if len(kept.list) != 1 || kept.list[0].Got == nil || !kept.list[0].Got.OK {
		t.Fatalf("not written down: %+v", kept.list)
	}
	x.want("held")
	// Called off: the same agent goes on, and nothing is left that could count again.
	x.h.Lift()
	if got := x.answered(); strings.Count(got, `"allow"`) != 1 || len(kept.list) != 0 {
		t.Errorf("it got %s, left %+v", got, kept.list)
	}

	// Stopped with the answer: it goes along, and the server hears which question it is.
	x = newHeld(t, wire.Claude, wire.Asks)
	x.h.Keeper = kept
	x.says(mayI("1", "Bash", makeIt))
	x.h.Pause()
	x.h.Answer("s", "q-1", true, false)
	if end := x.parks(); !slices.Equal(end.Asks, []string{"q-1"}) || len(kept.list) != 1 || kept.list[0].Got == nil {
		t.Errorf("%+v, kept %+v", end, kept.list)
	}
}

// What cannot be written down closes, and is asked again. Neither the question nor
// an answer may be anywhere but on disk.
func TestAQuestionThatCannotBeKept(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Asks)
	kept := &notes{full: true}
	x.h.Keeper = kept
	x.says(mayI("1", "Bash", makeIt))
	x.h.Pause()
	if end := x.parks(); len(end.Asks) != 0 || end.Cut != wire.CutUpdate {
		t.Errorf("%+v", end)
	}
	x = newHeld(t, wire.Claude, wire.Asks)
	x.says(mayI("1", "Bash", makeIt))
	kept = &notes{list: []Kept{{ID: "q-0", Hash: x.r.asks["q-1"].hash, Got: &Said{OK: true}}}, full: true}
	x = newHeld(t, wire.Claude, wire.Asks)
	x.h.Keeper = kept
	if x.says(mayI("1", "Bash", makeIt)); x.asked() != 1 || strings.Contains(x.answered(), `"allow"`) {
		t.Error("a yes counts that could count again")
	}
}

func TestAToolOfWorkmateAsksOnce(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	kept := &notes{}
	x.h.Keeper = kept
	setup := wire.Event{Tool: "Setup", Text: "one change", Detail: "more rights", Here: true}
	desk := wire.Event{Tool: wire.DeskTool, Text: "Notes", Keep: wire.ThisSession}
	over := make(chan bool, 2)
	for _, ev := range []wire.Event{setup, desk} {
		go func() { _, answered := x.h.Answered("s", ev); over <- answered }()
	}
	for open := 0; open < 2; time.Sleep(time.Millisecond) {
		x.r.mu.Lock()
		open = len(x.r.asks)
		x.r.mu.Unlock()
	}
	x.h.Pause()
	ids := map[string]string{}
	for id, q := range x.r.asks {
		ids[strings.Split(q.text, ":")[0]] = id
	}
	if x.h.Answer("s", ids["Setup"], true, false) {
		t.Error("more rights approved from elsewhere, while it is held")
	}
	if !x.h.AnswerFor("s", ids[wire.DeskTool], true, false, 30, true) {
		t.Error("the answer is not taken")
	}
	x.parks()
	x.r.dropAsks()
	if <-over || <-over {
		t.Error("a question that waits counts as answered")
	}
	for i := range kept.list {
		if q := &kept.list[i]; q.ID == ids["Setup"] {
			if !q.Here || q.Got != nil {
				t.Errorf("%+v", q)
			}
			q.Got = &Said{OK: true}
		} else if !q.Rest {
			t.Errorf("%+v", q)
		}
	}
	x = newHeld(t, wire.Claude, wire.Yes)
	x.h.Keeper = kept
	if got, _ := x.h.Answered("s", desk); !got.OK || got.Minutes != 30 || !got.Rest {
		t.Errorf("%+v", got)
	}
	if !x.h.Ask("s", setup) || len(kept.list) != 0 || x.asked() != 0 {
		t.Errorf("left %+v", kept.list)
	}
}

// open waits until so many questions are open, and gives their names.
func (x *held) open(n int) []string {
	x.t.Helper()
	for range 1000 {
		x.r.mu.Lock()
		ids := slices.Collect(maps.Keys(x.r.asks))
		x.r.mu.Unlock()
		if len(ids) == n {
			return ids
		}
		time.Sleep(time.Millisecond)
	}
	x.t.Fatalf("there are never %d questions open", n)
	return nil
}

// Two equal steps at once, with one question open and the other step held. The yes
// is for the one that was asked; the other one asks.
func TestAYesIsForOneOfTwoEqualSteps(t *testing.T) {
	codexRun := func(id int) string {
		return fmt.Sprintf(`{"id":%d,"method":"item/commandExecution/requestApproval","params":{"threadId":"t","itemId":"%d","command":"make it","cwd":"/w"}}`, id, id)
	}
	for _, c := range []struct {
		kind, one, two, yes, its string
	}{
		{wire.Claude, mayI("1", "Bash", makeIt), mayI("2", "Bash", makeIt), `"behavior":"allow"`, `"request_id":"q-1"`},
		{wire.OpenAI, codexRun(1), codexRun(2), `"decision":"accept"`, `"id":1,`},
	} {
		for name, end := range map[string]func(*Host){"called off": (*Host).Lift, "in vain": (*Host).Gather} {
			t.Run(c.kind+" "+name, func(t *testing.T) {
				x := newHeld(t, c.kind, wire.Asks)
				kept := &notes{}
				x.h.Keeper = kept
				x.says(c.one)
				id := x.open(1)[0]
				x.h.Pause()
				x.says(c.two)
				x.answered()
				if !x.h.Answer("s", id, true, false) {
					t.Fatal("the answer is not taken")
				}
				end(x.h)
				if got := x.answered(); strings.Count(got, c.yes) != 1 || !strings.Contains(got, c.its) {
					t.Errorf("one yes, and it got %s", got)
				}
				if x.asked() != 2 || len(x.open(1)) != 1 || len(kept.list) != 0 {
					t.Errorf("asked %d times, left %+v", x.asked(), kept.list)
				}
			})
		}
	}
}

// The same for two equal questions of a tool of Workmate, that is not held itself.
func TestAYesIsForOneOfTwoEqualQuestions(t *testing.T) {
	for _, parks := range []bool{false, true} {
		t.Run(fmt.Sprint("parked ", parks), func(t *testing.T) {
			x := newHeld(t, wire.Claude, wire.Yes)
			kept := &notes{}
			x.h.Keeper = kept
			over := make(chan bool, 2)
			ask := func() { over <- x.h.Ask("s", wire.Event{Tool: "Push", Text: "main"}) }
			go ask()
			id := x.open(1)[0]
			x.h.Pause()
			if !x.h.Answer("s", id, true, false) {
				t.Fatal("the answer is not taken")
			}
			go ask()
			x.open(2)
			if !parks {
				x.h.Lift()
				if !<-over {
					t.Error("who asked did not get the yes")
				}
				x.r.mu.Lock()
				x.r.dropAsks()
				x.r.mu.Unlock()
				if <-over || len(kept.list) != 0 {
					t.Errorf("one yes counts twice, left %+v", kept.list)
				}
				return
			}
			x.parks()
			x.r.dropAsks()
			<-over
			<-over
			yes := 0
			for _, q := range kept.list {
				if q.Got != nil {
					yes++
				}
			}
			if len(kept.list) != 2 || yes != 1 {
				t.Errorf("one yes, and kept are %+v", kept.list)
			}
		})
	}
}

// A yes that cannot be taken off the disk could count once more, so it does not
// count at all: the person is asked anew, until it is gone there.
func TestAYesThatCannotBeUsedUp(t *testing.T) {
	codexRun := func(id int) string {
		return fmt.Sprintf(`{"id":%d,"method":"item/commandExecution/requestApproval","params":{"threadId":"t","itemId":"%d","command":"make it","cwd":"/w"}}`, id, id)
	}
	for _, c := range []struct {
		kind, one, two, yes, no, its string
	}{
		{wire.Claude, mayI("1", "Bash", makeIt), mayI("2", "Bash", makeIt), `"behavior":"allow"`, `"behavior":"deny"`, `"request_id":"q-1"`},
		{wire.OpenAI, codexRun(1), codexRun(2), `"decision":"accept"`, `"decision":"decline"`, `"id":1,`},
	} {
		// begin gives an agent that got an answer while it is held, and then a disk
		// that nothing can be written on.
		begin := func(t *testing.T, ok bool) (*held, *notes, string) {
			x, kept := newHeld(t, c.kind, wire.Asks), &notes{}
			x.h.Keeper = kept
			x.says(c.one)
			id := x.open(1)[0]
			x.h.Pause()
			x.answered()
			if !x.h.Answer("s", id, ok, false) || len(kept.list) != 1 {
				t.Fatal("the answer is not taken")
			}
			kept.full = true
			x.h.Lift()
			return x, kept, id
		}
		t.Run(c.kind+" yes", func(t *testing.T) {
			x, kept, old := begin(t, true)
			if got := x.answered(); got != "" || x.asked() != 2 {
				t.Fatalf("asked %d times, and it got %s", x.asked(), got)
			}
			id := x.open(1)[0]
			if last := x.events[len(x.events)-1]; id == old || last.ID != id || last.Text != "make it" || !strings.Contains(last.Detail, "make it") {
				t.Errorf("%s is asked again as %+v", old, last)
			}
			if x.h.Answer("s", old, true, true) {
				t.Error("the first question can still be answered")
			}
			if !x.h.Answer("s", id, true, false) || x.answered() != "" || x.asked() != 3 {
				t.Fatal("a yes counts while an earlier one for the same can come back")
			}
			kept.full = false
			if !x.h.Answer("s", x.open(1)[0], true, false) {
				t.Fatal("the answer is not taken")
			}
			if got := x.answered(); strings.Count(got, c.yes) != 1 || !strings.Contains(got, c.its) || kept.behind {
				t.Errorf("it got %s", got)
			}
			if x.says(c.two); x.asked() != 4 || x.answered() != "" {
				t.Error("the yes counts for the next step too")
			}
		})
		t.Run(c.kind+" no", func(t *testing.T) {
			x, _, _ := begin(t, false)
			if got := x.answered(); strings.Count(got, c.no) != 1 || x.asked() != 1 {
				t.Errorf("asked %d times, and it got %s", x.asked(), got)
			}
		})
	}

	// The agent does not know that it is asked anew, and takes back what it asked.
	x, kept := newHeld(t, wire.Claude, wire.Asks), &notes{}
	x.h.Keeper = kept
	x.says(mayI("1", "Bash", makeIt))
	x.h.Pause()
	x.h.Answer("s", "q-1", true, false)
	kept.full = true
	x.h.Lift()
	id := x.open(1)[0]
	x.says(`{"type":"control_cancel_request","request_id":"q-1"}`)
	if last := x.events[len(x.events)-1]; len(x.r.asks) != 0 || last.Kind != wire.Answer || last.ID != id {
		t.Errorf("still open: %v, told %+v", x.r.asks, last)
	}

	// A tool of Workmate waits until the answer counts.
	x, kept = newHeld(t, wire.Claude, wire.Yes), &notes{}
	x.h.Keeper = kept
	over := make(chan bool, 1)
	go func() { over <- x.h.Ask("s", wire.Event{Tool: "Push", Text: "main", Here: true}) }()
	id = x.open(1)[0]
	x.h.Pause()
	x.h.Answer("s", id, true, true)
	kept.full = true
	x.h.Lift()
	kept.full = false
	again := x.open(1)[0]
	if again == id || x.h.Answer("s", again, true, false) {
		t.Error("asked anew it can be approved from elsewhere")
	}
	if !x.h.Answer("s", again, true, true) || !<-over {
		t.Error("who asked did not get the yes")
	}
}

// The same after a stop: what cannot be taken away does not wait for a next step.
func TestAKeptYesThatCannotBeUsedUp(t *testing.T) {
	x, kept := newHeld(t, wire.Claude, wire.Asks), &notes{}
	x.h.Keeper = kept
	x.says(mayI("1", "Bash", makeIt))
	x.h.Pause()
	x.parks()
	kept.list[0].Got, kept.full = &Said{OK: true}, true

	x = newHeld(t, wire.Claude, wire.Asks)
	x.h.Keeper = kept
	if x.says(mayI("1", "Bash", makeIt)); x.asked() != 1 {
		t.Fatal("a yes counts that could count again")
	}
	if x.h.Answer("s", "q-1", true, false); x.asked() != 2 || x.answered() != "" {
		t.Error("a yes counts while an earlier one for the same can come back")
	}
	kept.full = false
	if x.h.Answer("s", x.open(1)[0], false, false); strings.Contains(x.answered(), `"allow"`) {
		t.Error("a no became a yes")
	}
	if x.says(mayI("2", "Bash", makeIt)); x.asked() != 3 || x.answered() != "" {
		t.Error("a step that was refused runs on the yes before that")
	}
}

// Asked anew, a question is still of the subagent that needs it.
func TestAskedAnewItIsOfTheSameSubagent(t *testing.T) {
	x, kept := newHeld(t, wire.Claude, wire.Asks), &notes{}
	x.h.Keeper = kept
	const look = `{"prompt":"look"}`
	x.says(use("1", "Agent", look), `{"type":"system","subtype":"task_started","task_id":"a","tool_use_id":"1","task_type":"local_agent","description":"look"}`,
		strings.Replace(mayI("2", "Bash", makeIt), `"subtype":"can_use_tool"`, `"subtype":"can_use_tool","agent_id":"a"`, 1))
	first := x.events[len(x.events)-1]
	x.h.Pause()
	x.h.Answer("s", "q-2", true, false)
	kept.full = true
	x.h.Lift()
	if last := x.events[len(x.events)-1]; first.Parent != "1" || last.Kind != wire.Ask || last.ID == first.ID || last.Parent != "1" {
		t.Errorf("first %+v, then %+v", first, last)
	}
}

// A person who does not want to wait cuts off what runs. The agent hears what that was,
// and none of it is among the steps that it has to do now.
func TestATurnThatIsCutOffAtOnce(t *testing.T) {
	cut := func(x *held) []wire.Event {
		x.events = nil
		x.r.mu.Lock()
		defer x.r.mu.Unlock()
		x.r.pause.parking, x.r.pause.atOnce = true, true
		x.r.parked(&wire.Turn{})
		return x.events
	}
	result := func(all []wire.Event, id string) string {
		for _, ev := range all {
			if ev.Kind == wire.Result && ev.ID == id {
				return ev.Text
			}
		}
		return ""
	}
	x := newHeld(t, wire.Claude, wire.Yes)
	x.says(use("1", "Bash", makeIt), hooked("1", "Bash", makeIt), mayI("1", "Bash", makeIt))
	if got := x.h.AtWork(); !slices.Equal(got, []string{"s"}) {
		t.Errorf("at work: %q", got)
	}
	x.h.Pause()
	other := `{"command":"later","description":"later"}`
	x.says(use("2", "Bash", other), hooked("2", "Bash", other))
	got := cut(x)
	end := got[len(got)-1]
	ran, held, _ := strings.Cut(end.Detail, "These steps did not run")
	if result(got, "1") != CutNow || result(got, "2") != NotRun || end.Kind != wire.Stopped || end.Cut != wire.CutUpdate || !strings.HasPrefix(ran, cutText) || !strings.Contains(ran, "- Bash: make it") || strings.Contains(ran, "later") || !strings.Contains(held, "- Bash: later") || strings.Contains(held, "make it") {
		t.Errorf("%+v", got)
	}

	// A helper counts as a whole, and what goes on in the background too.
	x = newHeld(t, wire.Claude, wire.Yes)
	x.says(use("1", "Agent", `{"prompt":"look"}`), hooked("1", "Agent", `{"prompt":"look"}`), mayI("1", "Agent", `{"prompt":"look"}`),
		`{"type":"system","subtype":"task_started","task_id":"a","tool_use_id":"1","task_type":"local_agent","description":"look","is_backgrounded":false}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b","task_type":"local_bash","description":"serve"}]}`)
	got = cut(x)
	if end := got[len(got)-1]; !strings.Contains(end.Detail, "- A helper: look") || !strings.Contains(end.Detail, "- In the background: serve") || strings.Contains(end.Detail, "did not run") {
		t.Errorf("%+v", end)
	}

	// A turn that only thinks loses nothing, and a question stays as it is.
	x = newHeld(t, wire.Claude, wire.Yes)
	got = cut(x)
	if end := got[len(got)-1]; end.Cut != wire.CutUpdate || strings.Contains(end.Detail, "cut off") {
		t.Errorf("%+v", end)
	}
	x = newHeld(t, wire.Claude, wire.Asks)
	x.r.pause = pausing{}
	x.says(use("1", "Bash", makeIt), hooked("1", "Bash", makeIt), mayI("1", "Bash", makeIt))
	if x.asked() != 1 || len(x.h.AtWork()) != 0 {
		t.Errorf("asked %d, at work %q", x.asked(), x.h.AtWork())
	}
	got = cut(x)
	if end := got[len(got)-1]; result(got, "1") == CutNow || strings.Contains(end.Detail, "cut off") {
		t.Errorf("%+v", got)
	}
}

// Whoever asked hears that nobody was there, in words that never say that the user
// refused. A yes that came first stands, and one that comes later does nothing.
func TestNobodyAnsweredIsTold(t *testing.T) {
	const codexRun = `{"id":7,"method":"item/commandExecution/requestApproval","params":{"threadId":"t","itemId":"1","command":"make it","cwd":"/w"}}`
	begin := func(kind string) (x *held, ask func(), id string) {
		x = newHeld(t, kind, wire.Asks)
		x.h.Keeper = &notes{}
		if ask, id = func() { x.says(mayI("1", "Bash", makeIt)) }, "q-1"; kind == wire.OpenAI {
			x.r.p.(*codex).turn = "main"
			ask, id = func() { x.says(codexRun) }, "7"
		}
		return x, ask, id
	}
	refused := map[string]string{wire.Claude: `"deny"`, wire.OpenAI: `"decline"`}
	yes := map[string]string{wire.Claude: `"allow"`, wire.OpenAI: `"accept"`}
	told := func(what, kind, got string) {
		t.Helper()
		if !strings.Contains(got, refused[kind]) || strings.Count(got, wire.NobodyText) != 1 || strings.Contains(got, "Refused by the user") || strings.Contains(got, yes[kind]) {
			t.Errorf("%s, %s: it got %s", kind, what, got)
		}
		if kind == wire.OpenAI && (strings.Index(got, refused[kind]) > strings.Index(got, "turn/steer") || !strings.Contains(got, `"expectedTurnId":"main"`) || !strings.Contains(got, "- Command: make it")) {
			t.Errorf("%s: %s", what, got)
		}
	}
	for _, kind := range []string{wire.Claude, wire.OpenAI} {
		x, ask, id := begin(kind)
		ask()
		x.answered()
		if !x.h.LeaveOut("s", id) {
			t.Fatalf("%s: it is not open", kind)
		}
		told("at once", kind, x.answered())
		if x.h.Answer("s", id, true, true) || x.h.LeaveOut("s", id) || x.h.KindsOf("s", id) != nil || x.answered() != "" {
			t.Errorf("%s: an answer after that counts", kind)
		}

		// While it is held for an update this waits, as an answer of a person does.
		x, ask, id = begin(kind)
		ask()
		x.h.Pause()
		x.answered()
		if !x.h.LeaveOut("s", id) || x.answered() != "" || x.h.Answer("s", id, true, true) {
			t.Errorf("%s: it does not wait", kind)
		}
		x.h.Lift()
		told("called off", kind, x.answered())

		// Its agent was stopped with it: the next one does the same step, and hears it.
		x, ask, id = begin(kind)
		kept := x.h.Keeper
		ask()
		x.h.Pause()
		x.h.LeaveOut("s", id)
		x.parks()
		x, ask, _ = begin(kind)
		x.h.Keeper = kept
		ask()
		if told("after the update", kind, x.answered()); x.asked() != 0 {
			t.Errorf("%s: it is asked anew", kind)
		}

		// A person was first.
		x, ask, id = begin(kind)
		ask()
		x.answered()
		x.h.Answer("s", id, true, true)
		if x.h.LeaveOut("s", id) || !strings.Contains(x.answered(), yes[kind]) {
			t.Errorf("%s: the yes does not stand", kind)
		}
		x, ask, id = begin(kind)
		ask()
		x.h.Pause()
		x.answered()
		x.h.Answer("s", id, true, true)
		if x.h.LeaveOut("s", id) {
			t.Errorf("%s: the yes that waits does not stand", kind)
		}
		x.h.Lift()
		if got := x.answered(); !strings.Contains(got, yes[kind]) || strings.Contains(got, wire.NobodyText) {
			t.Errorf("%s: %s", kind, got)
		}

		// In the middle of a step, and in a tool of Workmate.
		x, _, _ = begin(kind)
		over := make(chan Said, 1)
		go func() { over <- x.h.AskWithin("s", wire.Event{Tool: "the internet", Text: "example.com"}) }()
		x.h.LeaveOut("s", x.open(1)[0])
		if got := <-over; got.OK || !got.Nobody {
			t.Errorf("%s: it reaches it, or it hears that the user refused: %+v", kind, got)
		}
		if kind == wire.Claude {
			x.says(hooked("2", "Bash", makeIt))
		}
		if got := x.answered(); strings.Count(got, wire.NobodyText) != 1 || !strings.Contains(got, "- the internet: example.com") || strings.Contains(got, "deny") {
			t.Errorf("%s, in a step: %s", kind, got)
		}
		go func() { got, _ := x.h.Answered("s", wire.Event{Tool: "Push", Text: "b"}); over <- got }()
		x.h.LeaveOut("s", x.open(1)[0])
		if got := <-over; got.OK || !got.Nobody || x.answered() != "" {
			t.Errorf("%s, a tool of Workmate: %+v", kind, got)
		}
	}
}
