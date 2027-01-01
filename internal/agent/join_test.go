package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/wire"
)

// ---- An agent of which the test says the lines ----

// talker is an agent with a real run around it. The test says its lines.
type talker struct {
	x    *joining
	in   *io.PipeReader
	out  *io.PipeWriter
	read chan int64 // how far it was handled
	said int64
	left string // of a line that it did not get whole yet
}

func (a *talker) Read(b []byte) (int, error) { return a.in.Read(b) }
func (a *talker) Write(b []byte) (int, error) {
	a.x.gets(string(b))
	return len(b), nil
}
func (a *talker) Close() error                   { return nil }
func (a *talker) start() error                   { return nil }
func (a *talker) started()                       {}
func (a *talker) wait() exit                     { return exit{} }
func (a *talker) kill()                          { a.out.Close() }
func (a *talker) programs() (map[int]bool, bool) { return nil, false }
func (a *talker) memory() (uint64, bool)         { return 0, false }
func (a *talker) handled(upto int64)             { a.read <- upto }

// joining is a session in which messages can join a turn.
type joining struct {
	t      *testing.T
	h      *Host
	kind   string
	folder string
	agent  *talker
	agents int

	mu     sync.Mutex
	log    []string // what the app hears, in order
	in     []string // what the agent got
	names  map[string]string
	calls  map[string]string // the number of each request to Codex, by what it asks
	refuse map[string]bool   // the messages that the app does not want to be given
	never  bool              // it refuses those for good
	tries  int               // how often it did
	blind  bool              // a tool does not say which use of it asks
}

const conversation = "0bfe845a"

func newJoining(t *testing.T, kind, may string) *joining {
	x := &joining{t: t, kind: kind, folder: t.TempDir(), names: map[string]string{}, calls: map[string]string{}, refuse: map[string]bool{}}
	x.h = x.app(may)
	t.Cleanup(func() { x.h.Close() })
	return x
}

func (x *joining) app(may string) *Host {
	h := &Host{Claude: "made-up", Codex: "made-up", Thinks: time.Hour, Decide: func(string, Action) string { return may }}
	h.trial = &trial{heard: func([]byte) {}, made: func(process) process {
		a := &talker{x: x, read: make(chan int64, 100)}
		a.in, a.out = io.Pipe()
		x.agent = a
		x.agents++
		return a
	}}
	h.Begin = func(_, id string, _ *string) (string, error) { x.hears("begin " + id); return "", nil }
	h.Reach = func(_, id string, r Reach) error {
		x.mu.Lock()
		no, never := x.refuse[id] && r.Given, x.never
		if no {
			x.tries++
		}
		x.mu.Unlock()
		if no && never {
			return Refused{Why: errors.New("this folder was closed"), Tell: func() { x.hears("refused " + id) }}
		} else if no {
			return errors.New("this folder was closed")
		}
		s := "has "
		if r.Given {
			s = "given "
		}
		s += id
		if r.Back {
			s += " back"
		}
		if r.Cuts {
			s += " cuts"
		}
		if r.Why != "" {
			s += " " + r.Why
		}
		x.hears(s)
		return nil
	}
	h.Read = func(_, id string) { x.hears("read " + id) }
	h.Back = func(_, id string) { x.hears("stopped " + id) }
	h.Dropped = func(_ string, ids []string) { x.hears("dropped " + strings.Join(ids, " ")) }
	h.Emit = func(_ string, ev wire.Event) {
		s := ""
		switch ev.Kind {
		case wire.Tool:
			s = "step " + ev.ID
		case wire.Result:
			if s = "end " + ev.ID; ev.Behind {
				s += " behind"
			} else if !ev.OK {
				s += " bad"
			}
		case wire.Ask:
			s = "ask " + ev.Tool
		case wire.Answer:
			s = "answer " + ev.By
		case wire.Text:
			s = "says " + ev.Text
		case wire.Done:
			if s = strings.TrimSpace("done " + ev.Text); len(ev.Asks) > 0 {
				s += fmt.Sprint(" asks ", len(ev.Asks))
			}
		case wire.Stopped:
			s = "cut " + ev.Cut
		default:
			return
		}
		x.hears(s)
	}
	return h
}

func (x *joining) hears(s string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.log = append(x.log, s)
}

// gets writes down in few words what the agent got.
func (x *joining) gets(raw string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	var l struct {
		Type, UUID, Method string
		ID                 json.RawMessage
		RequestID          string `json:"request_id"`
		Origin             struct{ Kind string }
		Message            struct{ Content string }
		Request            struct {
			Subtype string
			SendNow bool   `json:"send_now"`
			Clear   bool   `json:"cancel_queued"`
			About   string `json:"message_uuid"`
		}
		Response struct {
			ID       string `json:"request_id"`
			Response struct{ Behavior string }
		}
		Params struct {
			Client   string `json:"clientUserMessageId"`
			Expected string `json:"expectedTurnId"`
			Process  string `json:"processId"`
			Input    []struct{ Text, URL string }
			Config   map[string]any
		}
		Result struct{ Decision string }
	}
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		x.t.Errorf("%v: %s", err, raw)
	}
	who := func(name string) string {
		for id, n := range x.names {
			if n == name {
				return id
			}
		}
		return "?"
	}
	s := ""
	switch {
	case l.Type == "user":
		x.names[l.Message.Content] = l.UUID
		if s = "user " + l.Message.Content; l.Origin.Kind != "human" {
			s += " of " + l.Origin.Kind
		}
	case l.Request.Subtype == "interrupt":
		switch s = "interrupt"; {
		case l.Request.SendNow:
			s = "now " + who(l.Request.About)
		case l.Request.Clear:
			s = "stop"
		}
	case l.Request.Subtype == unjoin:
		s = "back " + who(l.Request.About)
		x.calls[s] = l.RequestID
	case l.Type == "control_response" && l.Response.Response.Behavior != "":
		s = l.Response.Response.Behavior + " " + l.Response.ID
	case l.Method == "turn/start" || l.Method == "turn/steer":
		s = strings.TrimPrefix(l.Method, "turn/")
		for _, i := range l.Params.Input {
			if s += " " + i.Text + i.URL; i.URL == "" {
				x.names[i.Text] = l.Params.Client
			}
		}
	case l.Method == "turn/interrupt":
		s = "interrupt"
	case l.Method == listCommands:
		s = "list"
	case l.Method == "thread/backgroundTerminals/terminate":
		s = "terminate " + l.Params.Process
	case l.Method == "thread/start":
		s = fmt.Sprint("thread ", l.Params.Config["features.instant_interrupt"])
	case l.Result.Decision != "":
		s = l.Result.Decision
	default:
		return
	}
	if l.Method != "" {
		x.calls[s] = string(l.ID)
	}
	x.in = append(x.in, s)
}

// says lets the agent say these lines, and waits until they were handled. In a line ‹b› is
// the name that message b has for the agent, and «steer b» the number of that request.
func (x *joining) says(lines ...string) {
	x.t.Helper()
	for _, l := range lines {
		for end := time.Now().Add(2 * time.Second); strings.ContainsAny(l, "‹«") && time.Now().Before(end); time.Sleep(time.Millisecond) {
			x.mu.Lock()
			for id, name := range x.names {
				l = strings.ReplaceAll(l, "‹"+id+"›", name)
			}
			for what, id := range x.calls {
				l = strings.ReplaceAll(l, "«"+what+"»", id)
			}
			x.mu.Unlock()
		}
		if strings.ContainsAny(l, "‹«") {
			x.t.Fatalf("the agent does not know that: %s", l)
		}
		a := x.agent
		a.said += int64(len(l)) + 1
		go io.WriteString(a.out, l+"\n")
		for upto := int64(0); upto < a.said; {
			select {
			case upto = <-a.read:
			case <-time.After(10 * time.Second):
				x.t.Fatalf("this was not handled: %s", l)
			}
		}
	}
}

func (x *joining) sends(id string) error { return x.gives(Job{Message: id, Joins: true}) }

func (x *joining) gives(j Job) error {
	j.Session, j.Folder, j.Account = "s", x.folder, Account{ID: "a", Kind: x.kind}
	return x.h.Send(j, j.Message)
}

func (x *joining) must(ids ...string) {
	x.t.Helper()
	for _, id := range ids {
		if err := x.sends(id); err != nil {
			x.t.Fatal(err)
		}
	}
}

// heard checks what the app heard since the last time, and got what the agent did. A
// moment for what comes from beside.
func (x *joining) heard(when string, want ...string) { x.t.Helper(); x.is(when, &x.log, want) }
func (x *joining) got(when string, want ...string)   { x.t.Helper(); x.is(when, &x.in, want) }

func (x *joining) is(when string, list *[]string, want []string) {
	x.t.Helper()
	if got := x.collects(list, len(want)); !slices.Equal(got, want) {
		x.t.Errorf("%s:\n got %q\nwant %q", when, got, want)
	}
}

// collects empties a list and gives what was in it, as soon as that is n long.
func (x *joining) collects(list *[]string, n int) (got []string) {
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(time.Millisecond) {
		x.mu.Lock()
		got = slices.Clone(*list)
		x.mu.Unlock()
		if len(got) >= n || time.Now().After(end) {
			break
		}
	}
	x.mu.Lock()
	*list = nil
	x.mu.Unlock()
	return got
}

func (x *joining) run() *run { return x.h.get("s") }

// takes asks a message back while the agent goes on, and gives how it went.
func (x *joining) takes(id string) chan bool {
	x.t.Helper()
	got := make(chan bool, 1)
	go func() { got <- x.h.TakeBack(x.t.Context(), "s", id) }()
	x.got("it is asked back", "back "+id)
	return got
}

func (x *joining) taken(when string, got chan bool, want bool) {
	x.t.Helper()
	select {
	case ok := <-got:
		if ok != want {
			x.t.Errorf("%s: taken back %v, want %v", when, ok, want)
		}
	case <-time.After(5 * time.Second):
		x.t.Fatalf("%s: nobody says whether it was taken back", when)
	}
}

func (x *joining) rests(when string) {
	x.t.Helper()
	if n := len(x.h.Live()); n > 0 {
		x.t.Errorf("%s: it is still at work", when)
	}
}

// ---- Lines of Claude Code 2.1.358 ----

func is(id, state string) string {
	return fmt.Sprintf(`{"type":"command_lifecycle","command_uuid":"‹%s›","state":%q,"uuid":"1c5b807b","session_id":%q}`, id, state, conversation)
}

const (
	claudeBegins = `{"type":"system","subtype":"init","session_id":"` + conversation + `","tools":["Task","Bash"],"model":"own-model","capabilities":["interrupt_receipt_v1","interrupt_cancel_queued_v1","interrupt_send_now_v1","msg_lifecycle_v1"],"claude_code_version":"2.1.358"}`
	claudeEnds   = `{"type":"result","subtype":"success","is_error":false,"stop_reason":"end_turn","session_id":"` + conversation + `","origin":{"kind":"human"},"terminal_reason":"completed"}`
	claudeLetGo  = `{"type":"result","subtype":"success","is_error":false,"stop_reason":"tool_use","session_id":"` + conversation + `","terminal_reason":"aborted_tools"}`
	claudeBroke  = `{"type":"result","subtype":"error_during_execution","is_error":true,"stop_reason":null,"session_id":"` + conversation + `","errors":["[ede_diagnostic] result_type=user last_content_type=n/a stop_reason=null"],"terminal_reason":"aborted_streaming"}`
	claudeOwn    = `{"type":"result","subtype":"success","is_error":false,"stop_reason":"end_turn","session_id":"` + conversation + `","origin":{"kind":"task-notification","producer":"session-task"}}`
	noTasks      = `{"type":"system","subtype":"background_tasks_changed","tasks":[]}`
)

// ran is the result of a command that ended.
func ran(use string) string {
	return fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"tool_use_id":%q,"type":"tool_result","content":"ok","is_error":false}]},"parent_tool_use_id":null,"tool_use_result":{"stdout":"ok","stderr":"","interrupted":false}}`, use)
}

func text(s string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"model":"own-model","content":[{"type":"text","text":%q}]},"parent_tool_use_id":null}`, s)
}

// movedTo is what Claude Code says when it lets go of a command.
func movedTo(task, use, kind string) []string {
	return []string{
		fmt.Sprintf(`{"type":"system","subtype":"task_started","task_id":%q,"tool_use_id":%q,"description":"Run the requested command","is_backgrounded":false,"task_type":%q}`, task, use, kind),
		fmt.Sprintf(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":%q,"task_type":%q,"description":"Run the requested command"}]}`, task, kind),
		fmt.Sprintf(`{"type":"system","subtype":"task_updated","task_id":%q,"patch":{"is_backgrounded":true}}`, task),
		fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"tool_use_id":%q,"type":"tool_result","content":"Command was moved to the background (ID: %s) so that a message that arrived while it was running can reach you; it was not interrupted.","is_error":false}]},"parent_tool_use_id":null}`, use, task),
	}
}

func (x *joining) stoppedNow(first string) string {
	return fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":"interrupt1","response":{"still_queued":["‹%s›"],"send_now":"delivering"}}}`, first)
}

// claudeAtWork is a session of Claude Code in which a command runs for message a.
func claudeAtWork(t *testing.T, may string) *joining {
	x := newJoining(t, wire.Claude, may)
	x.must("a")
	x.says(is("a", "queued"), is("a", "started"), claudeBegins, use("1", "Bash", makeIt), hooked("1", "Bash", makeIt))
	x.heard("the turn began", "begin a", "step 1")
	x.got("the turn began", "user a")
	return x
}

func TestMessagesJoinATurnOfClaude(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	x.must("b", "c", "d")
	x.heard("they are given", "given b back cuts", "given c back cuts", "given d back cuts")
	x.got("in order", "user b", "user c", "user d")
	x.says(is("b", "queued"), is("c", "queued"), is("d", "queued"), text("so far"))
	x.heard("not read yet", "says so far")
	if !x.h.Knows("s", "c") {
		t.Error("it does not know a message that waits")
	}
	x.says(ran("1"), is("b", "started"), is("c", "started"), is("d", "started"), text("all three"))
	x.heard("read after the step", "end 1", "read b", "read c", "read d", "says all three")
	x.says(is("b", "completed"), is("c", "completed"), is("d", "completed"), claudeEnds, is("a", "completed"))
	x.heard("one end", "done")
	x.got("nothing more")
	x.rests("all is read")
}

// Claude Code can have ended the turn when a message comes. Then it begins with it by itself.
func TestAMessageJustAfterTheEndOfClaude(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	x.says(ran("1"))
	x.must("b", "c")
	x.says(claudeEnds, is("a", "completed"))
	x.heard("the end waits", "end 1", "given b back cuts", "given c back cuts")
	x.says(is("b", "queued"), is("c", "queued"), is("b", "started"), is("c", "started"), claudeBegins, text("both"), claudeEnds)
	x.heard("and is told once", "read b", "read c", "says both", "done")
	x.got("each went out once", "user b", "user c")
	x.rests("after it")

	// The one that it did not read is taken back, so the end that waited is the end.
	x.must("d")
	x.says(is("d", "queued"), is("d", "started"), claudeBegins)
	x.must("e")
	x.says(claudeEnds)
	x.heard("it waits for e", "begin d", "given e back cuts")
	x.got("both", "user d", "user e")
	back := x.takes("e")
	x.says(is("e", "cancelled"), `{"type":"control_response","response":{"subtype":"success","request_id":"«back e»","response":{"cancelled":true,"message_uuid":"‹e›"}}}`)
	x.taken("after the end", back, true)
	x.heard("the end", "done")
	x.rests("without e")
}

// When a message is given back, a person has it again and the model never does.
func TestTakenBackFromClaude(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	x.must("b", "c")
	x.heard("given", "given b back cuts", "given c back cuts")
	x.got("given", "user b", "user c")
	b := x.takes("b")
	x.says(is("b", "cancelled"), `{"type":"control_response","response":{"subtype":"success","request_id":"«back b»","response":{"cancelled":true,"message_uuid":"‹b›"}}}`)
	x.taken("in time", b, true)

	c := x.takes("c")
	x.says(ran("1"), is("c", "started"), `{"type":"control_response","response":{"subtype":"success","request_id":"«back c»","response":{"cancelled":false}}}`)
	x.taken("too late", c, false)
	if x.h.TakeBack(t.Context(), "s", "c") || x.h.TakeBack(t.Context(), "s", "b") || x.h.TakeBack(t.Context(), "s", "a") {
		t.Error("what was read, taken back or never waited is taken back")
	}
	x.says(claudeEnds)
	x.heard("only c was read", "end 1", "read c", "done")

	// The answer can come before the line that says that it was read.
	x.must("d")
	x.says(is("d", "queued"), is("d", "started"), claudeBegins)
	x.must("e")
	x.got("given", "user d", "user e")
	e := x.takes("e")
	x.says(`{"type":"control_response","response":{"subtype":"success","request_id":"«back e»","response":{"cancelled":false}}}`)
	x.taken("too late", e, false)
	x.says(is("e", "started"), claudeEnds)
	x.heard("e was read", "begin d", "given e back cuts", "read e", "done")
}

// Nobody waits forever. What is given back after that is not lost: it is given again.
func TestTakingBackTakesTooLong(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	x.must("b")
	x.got("given", "user b")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if x.h.TakeBack(ctx, "s", "b") {
		t.Error("nobody said that it was taken back")
	}
	x.got("asked", "back b")
	x.says(is("b", "cancelled"))
	x.got("given again", "user b")
	x.says(ran("1"), is("b", "started"), claudeEnds)
	x.heard("read once", "given b back cuts", "end 1", "read b", "done")
}

func TestSendNowDuringACommandOfClaude(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	x.must("b", "c")
	x.heard("given", "given b back cuts", "given c back cuts")
	if x.h.Cut("s", "a") || x.h.Cut("s", "nothing") || x.h.Cut("other", "b") {
		t.Error("it cuts for a message that does not wait")
	}
	x.got("given", "user b", "user c")
	if !x.h.Cut("s", "c") || !x.h.Cut("s", "b") || !x.h.Cut("s", "b", "c") {
		t.Error("Send now, and once more")
	}
	x.got("once", "now b")
	x.says(is("b", "queued"), is("c", "queued"), x.stoppedNow("b"))
	x.says(movedTo("bt3", "1", "local_bash")...)
	x.says(claudeLetGo, is("a", "cancelled"))
	x.heard("the command goes on, and so does the turn", "end 1 behind")
	x.says(is("b", "started"), is("c", "started"), claudeBegins, text("both"))
	x.heard("read at once", "read b", "read c", "says both")
	if x.h.Cut("s", "b") {
		t.Error("it cuts for what was read")
	}
	x.says(claudeEnds, is("b", "completed"), is("c", "completed"))
	x.heard("one end", "done")
	x.rests("the turn is over")
	if steps := x.h.Steps(); len(steps) != 1 || steps[0].Kind != wire.StepBackground || steps[0].ID != "bt3" {
		t.Errorf("what keeps the agent alive: %+v", steps)
	}
	if !x.run().keeps() {
		t.Error("its agent may go while the command runs")
	}
	// The end of that command comes in a turn of its own.
	x.says(`{"type":"system","subtype":"task_updated","task_id":"bt3","patch":{"status":"completed"}}`,
		`{"type":"system","subtype":"task_notification","task_id":"bt3","tool_use_id":"1","status":"completed"}`, noTasks, claudeBegins, text("it is made"), claudeOwn)
	x.heard("its end", "says it is made", "done")
	if len(x.h.Steps()) != 0 {
		t.Errorf("it ended: %+v", x.h.Steps())
	}
}

// Claude Code can let the model read it in the same turn, and then there is one result.
func TestSendNowWithOneResult(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	x.must("b")
	x.h.Cut("s", "b")
	x.says(movedTo("bt3", "1", "local_bash")...)
	x.says(is("b", "started"), text("read"), claudeEnds)
	x.heard("one end", "given b back cuts", "end 1 behind", "read b", "says read", "done")
	x.rests("after it")
}

func TestSendNowWhileClaudeWrites(t *testing.T) {
	x := newJoining(t, wire.Claude, wire.Yes)
	x.must("a")
	x.says(is("a", "queued"), is("a", "started"), claudeBegins)
	x.must("b")
	x.h.Cut("s", "b")
	x.says(text("The first ha"), `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]},"parent_tool_use_id":null}`,
		claudeBroke, is("a", "cancelled"), is("b", "started"), claudeBegins, text("read"), claudeEnds)
	x.heard("no word of what broke off", "begin a", "given b back cuts", "says The first ha", "read b", "says read", "done")
	x.got("once", "user a", "user b", "now b")
}

// A question that is open is withdrawn. Nothing answers it, so its step does not run.
func TestSendNowWithAQuestionOfClaude(t *testing.T) {
	x := claudeAtWork(t, wire.Asks)
	x.says(mayI("1", "Bash", makeIt))
	x.must("b")
	x.h.Cut("s", "b")
	x.got("no answer to the question", "user b", "now b")
	x.says(`{"type":"control_cancel_request","request_id":"q-1"}`,
		`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"1","type":"tool_result","content":"Tool permission request aborted","is_error":true}]},"parent_tool_use_id":null,"tool_result_meta":[{"non_execution_kind":"permission-rule"}]}`,
		claudeLetGo, is("a", "cancelled"), is("b", "started"), claudeBegins, claudeEnds)
	x.heard("it is withdrawn", "ask Bash", "given b back cuts", "answer cancelled", "end 1 bad", "read b", "done")
	if x.h.Answer("s", "q-1", true, true) {
		t.Error("the question can still get a yes")
	}
	x.got("nothing after it")
}

// uses is a use of a tool of Workmate as Claude Code hands it on.
func uses(id, tool string) string {
	return fmt.Sprintf(`{"type":"control_request","request_id":"m-%s","request":{"subtype":"mcp_message","server_name":"workmate","message":{"method":"tools/call","params":{"name":%q,"arguments":{},"_meta":{"claudecode/toolUseId":%q}},"jsonrpc":"2.0","id":2}}}`, id, tool, id)
}

// helps lets a tool of Workmate ask a person, and tells what came of it.
func (x *joining) helps() chan string {
	got := make(chan string, 10)
	x.h.Tools = []Tool{{Name: "push"}, {Name: "look"}}
	x.h.Call = func(session, use, tool string, _ json.RawMessage) Reply {
		if tool == "look" { // it asks nothing
			<-x.t.Context().Done()
			return Reply{}
		} else if x.blind {
			use = ""
		}
		said, _ := x.h.AnsweredOr(session, use, wire.Event{Tool: "Push", Text: "main"}, "")
		got <- fmt.Sprint(said.OK)
		return Reply{Text: "asked", OK: said.OK}
	}
	return got
}

func (x *joining) waits(when string, got chan string, want string) {
	x.t.Helper()
	select {
	case s := <-got:
		if s != want {
			x.t.Errorf("%s: %s, want %s", when, s, want)
		}
	case <-time.After(5 * time.Second):
		x.t.Fatalf("%s: it still waits", when)
	}
}

func (x *joining) open(n int) (ids []string) {
	x.t.Helper()
	r := x.run()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		r.mu.Lock()
		ids = nil
		for id := range r.asks {
			ids = append(ids, id)
		}
		r.mu.Unlock()
		if len(ids) == n {
			return ids
		}
	}
	x.t.Fatalf("%d questions, want %d", len(ids), n)
	return nil
}

// Claude Code does not withdraw the question of a tool of Workmate, so Workmate does.
func TestSendNowWithAQuestionOfWorkmate(t *testing.T) {
	x := newJoining(t, wire.Claude, wire.Yes)
	got := x.helps()
	x.must("a")
	x.says(is("a", "queued"), is("a", "started"), claudeBegins, use("1", ownTools+"push", `{}`), uses("1", "push"))
	id := x.open(1)[0]
	x.must("b")
	if !x.h.Cut("s", "b") {
		t.Error("it does not cut")
	}
	x.waits("the tool of the agent itself", got, "false")
	if x.h.Answer("s", id, true, true) {
		t.Error("the question can still get a yes")
	}
	x.says(movedTo("m1", "1", "mcp_task")...)
	x.says(is("b", "started"), claudeEnds)
	x.heard("withdrawn", "begin a", "step 1", "ask Push", "given b back cuts", "answer cancelled", "end 1 behind", "read b", "done")
}

const part = `{"prompt":"do a part"}`

// apart is a session in which a subagent works in the background once its turn is over.
func apart(t *testing.T, may string) (*joining, chan string) {
	x := newJoining(t, wire.Claude, may)
	got := x.helps()
	x.must("a")
	x.says(is("a", "queued"), is("a", "started"), claudeBegins, use("1", "Agent", part), hooked("1", "Agent", part),
		`{"type":"system","subtype":"task_started","task_id":"h","tool_use_id":"1","description":"do a part","is_backgrounded":false,"task_type":"local_agent"}`)
	return x, got
}

// letGo lets the model read b while the subagent goes on, and ends that turn.
func (x *joining) letGo() {
	x.must("b")
	if !x.h.Cut("s", "b") {
		x.t.Error("it does not cut")
	}
	x.says(movedTo("h", "1", "local_agent")...)
	x.says(claudeLetGo, is("a", "cancelled"), is("b", "started"), claudeBegins, claudeEnds)
	x.rests("the subagent goes on alone")
	if !x.run().keeps() {
		x.t.Error("its agent may go")
	}
}

// ofPart is a line of that subagent.
func ofPart(l string) string {
	return strings.Replace(by(l, "h", "1"), `"parent_tool_use_id":null`, `"parent_tool_use_id":"1"`, 1)
}

// The question of a subagent stays open over the end of the turn, and its answer counts.
func TestSendNowWithASubagentThatAsks(t *testing.T) {
	x, _ := apart(t, wire.Asks)
	x.says(ofPart(hooked("2", "Bash", makeIt)), ofPart(mayI("2", "Bash", makeIt)))
	x.letGo()
	x.heard("its question stays", "begin a", "step 1", "step 2", "ask Bash", "given b back cuts", "end 1 behind", "read b", "done asks 1")
	if x.open(1); x.run().gauge.asks != 1 || !slices.Equal(x.h.Asking(), []string{"s"}) {
		t.Errorf("waiting for a person counts as %d, asking: %q", x.run().gauge.asks, x.h.Asking())
	}
	x.mu.Lock()
	x.in = nil
	x.mu.Unlock()
	if !x.h.Answer("s", "q-2", true, true) {
		t.Fatal("nobody can answer it any more")
	}
	x.got("its answer", "allow q-2")
	x.says(ofPart(use("2", "Bash", makeIt))) // no second time
	x.says(strings.Replace(ofPart(ran("2")), `{"type":"user"`, `{"type":"user","agent_id":"h"`, 1),
		`{"type":"system","subtype":"task_notification","task_id":"h","tool_use_id":"1","status":"completed"}`, noTasks, claudeBegins, claudeOwn)
	x.heard("it ends", "end 2", "done")
	if x.run().keeps() {
		t.Errorf("something is left: %+v", x.h.Steps())
	}
}

// The same for a tool of Workmate that a subagent uses.
func TestSendNowWithASubagentThatUsesWorkmate(t *testing.T) {
	x, got := apart(t, wire.Yes)
	x.says(ofPart(use("2", ownTools+"push", `{}`)), uses("2", "push"))
	id := x.open(1)[0]
	x.letGo()
	x.heard("its question stays", "begin a", "step 1", "step 2", "ask Push", "given b back cuts", "end 1 behind", "read b", "done asks 1")
	select {
	case s := <-got:
		t.Fatalf("somebody answered: %s", s)
	default:
	}
	if !x.h.Answer("s", id, true, true) {
		t.Fatal("nobody can answer it any more")
	}
	x.waits("the subagent", got, "true")

	// It can also ask when the turn is over.
	x.says(ofPart(use("3", ownTools+"push", `{}`)), uses("3", "push"))
	if !x.h.Answer("s", x.open(1)[0], true, true) {
		t.Error("nobody can answer the second one")
	}
	x.waits("the second", got, "true")
}

// Its agent ends at rest, so nobody can answer any more.
func TestAnAgentEndsWithAQuestionOfASubagent(t *testing.T) {
	x, got := apart(t, wire.Yes)
	x.says(ofPart(use("2", ownTools+"push", `{}`)), uses("2", "push"))
	x.open(1)
	x.letGo()
	x.heard("its question stays", "begin a", "step 1", "step 2", "ask Push", "given b back cuts", "end 1 behind", "read b", "done asks 1")
	r := x.run()
	x.agent.kill()
	<-r.gone
	x.waits("the subagent", got, "false")
	x.mu.Lock()
	defer x.mu.Unlock()
	if !slices.Contains(x.log, "answer cancelled") {
		t.Errorf("the question is still open: %q", x.log)
	}
}

// What asks in the middle of a command ends with the turn, as the server closes it then.
func TestAQuestionWithinACommandEndsWithTheTurn(t *testing.T) {
	x, _ := apart(t, wire.Yes)
	got := make(chan string, 1)
	go func() {
		_, answered := x.h.askedIn("s", "", wire.Event{Tool: "Internet"}, true, "")
		got <- fmt.Sprint(answered)
	}()
	x.open(1)
	x.letGo()
	x.waits("the command", got, "false")
	x.heard("it does not stay", "begin a", "step 1", "ask Internet", "given b back cuts", "end 1 behind", "read b", "done")
}

// The agent itself has a tool under way that asks nothing.
func TestSendNowKnowsWhichToolAsks(t *testing.T) {
	x, got := apart(t, wire.Yes)
	x.says(use("9", ownTools+"look", `{}`), uses("9", "look"), ofPart(use("2", ownTools+"push", `{}`)), uses("2", "push"))
	id := x.open(1)[0]
	if ev := x.run().asks[id].ev; ev.Parent != "1" {
		t.Errorf("it asks as a part of %q", ev.Parent)
	}
	x.must("b")
	x.h.Cut("s", "b")
	if !x.h.Answer("s", id, true, true) {
		t.Fatal("nobody can answer it any more")
	}
	x.waits("the subagent", got, "true")
}

// A tool of the agent itself and one of its subagent ask at the same time.
func TestSendNowWithdrawsOnlyWhatIsItsOwn(t *testing.T) {
	for _, blind := range []bool{false, true} {
		withdrawsItsOwn(t, blind)
	}
}

func withdrawsItsOwn(t *testing.T, blind bool) {
	x, got := apart(t, wire.Yes)
	x.blind = blind
	x.says(use("9", ownTools+"push", `{}`), uses("9", "push"))
	own := x.open(1)[0]
	x.says(ofPart(use("2", ownTools+"push", `{}`)), uses("2", "push"))
	x.open(2)
	x.must("b")
	x.h.Cut("s", "b")
	x.waits("its own", got, "false")
	if left := x.open(1)[0]; left == own {
		t.Error("the wrong one was withdrawn")
	}
}

func TestStopAfterSendNowInClaude(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	x.must("b", "c")
	x.h.Cut("s", "b")
	x.got("Send now", "user b", "user c", "now b")
	if back := x.h.Interrupt("s", "a", "b"); len(back) != 0 {
		t.Errorf("nobody knows yet whether the model read these: %q", back)
	}
	x.got("Stop", "back b", "back c", "stop")
	if x.h.Cut("s", "b") {
		t.Error("Send now goes before a Stop")
	}
	x.says(is("b", "cancelled"), is("c", "cancelled"),
		`{"type":"control_response","response":{"subtype":"success","request_id":"interrupt4","response":{"still_queued":[],"cancelled":["‹b›","‹c›"]}}}`, claudeLetGo)
	x.heard("b was stopped, and c has its own turn", "given b back cuts", "given c back cuts", "given b back", "given c back", "stopped b", "has c back", "done", "begin c")
	x.got("c", "user c")
	x.says(is("c", "queued"), is("c", "started"), claudeBegins, claudeEnds)
	x.heard("the turn of c", "done")
	x.rests("after it")
}

// A Stop for only a message that waits leaves the turn alone, unless the model just read it.
func TestStopOfWhatWaits(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	x.must("b")
	x.h.Interrupt("s", "b")
	x.got("only b", "user b", "back b")
	x.says(is("b", "cancelled"))
	x.heard("only b", "given b back cuts", "stopped b")
	x.must("c")
	x.h.Interrupt("s", "c")
	x.says(ran("1"), is("c", "started"))
	x.got("too late, so the turn", "user c", "back c", "stop")
	x.says(claudeLetGo)
	x.heard("it is stopped", "given c back cuts", "end 1", "read c", "done")
}

// Claude Code gives no result for a message that it did not begin with.
func TestStopJustAfterAMessage(t *testing.T) {
	x := newJoining(t, wire.Claude, wire.Yes)
	x.must("a")
	x.says(is("a", "queued"), is("a", "started"), claudeBegins, claudeEnds)
	x.must("b", "c")
	x.h.Interrupt("s", "b", "c")
	x.got("Stop", "user a", "user b", "user c", "back c", "stop")
	x.says(is("b", "queued"), is("c", "queued"), is("c", "cancelled"), is("b", "cancelled"),
		`{"type":"control_response","response":{"subtype":"success","request_id":"interrupt2","response":{"still_queued":[],"cancelled":["‹b›","‹c›"]}}}`)
	x.heard("it is over", "begin a", "done", "begin b", "given c back cuts", "given c back", "stopped c", "done")
	x.rests("after it")

	x.must("d", "e")
	x.h.Interrupt("s", "d", "e")
	x.says(is("d", "cancelled"))
	if len(x.h.Live()) == 0 {
		t.Error("nobody knows yet whether e was read")
	}
	x.says(is("e", "cancelled"))
	x.heard("the other order", "begin d", "given e back cuts", "given e back", "stopped e", "done")
	x.rests("after it")
}

// What the agent did not read when it ended is not lost, and is told in order.
func TestAnAgentEndsWithWhatWaits(t *testing.T) {
	both(t, func(t *testing.T, kind string) {
		x := busyWith(t, kind)
		x.must("b", "c")
		x.mu.Lock()
		x.log = nil
		x.mu.Unlock()
		r := x.run()
		x.agent.kill()
		<-r.gone
		x.heard("it ended", "cut "+wire.CutOpen, "dropped b c")
	})
}

// busyWith is a session with a command that runs.
func busyWith(t *testing.T, kind string) *joining {
	if kind == wire.OpenAI {
		return codexAtWork(t, wire.Yes)
	}
	return claudeAtWork(t, wire.Yes)
}

func TestAnAgentEndsWhileATakeBackIsUnderWay(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	x.must("b", "c")
	x.got("given", "user b", "user c")
	back, r := x.takes("b"), x.run()
	x.agent.kill()
	<-r.gone
	x.taken("the agent is gone", back, true)
	x.heard("only c comes again", "given b back cuts", "given c back cuts", "cut "+wire.CutOpen, "dropped c")
}

// The turn had ended but for a message that was not read, so nothing of it was cut off.
func TestAnAgentEndsBetweenAnEndAndAMessage(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	x.says(ran("1"))
	x.must("b")
	x.says(claudeEnds)
	r := x.run()
	x.agent.kill()
	<-r.gone
	x.heard("it ended", "end 1", "given b back cuts", "done", "dropped b")

	// The same for an update that does not wait, and what ran in the background is named.
	x = claudeAtWork(t, wire.Yes)
	x.must("b")
	x.h.Cut("s", "b")
	x.says(movedTo("bt3", "1", "local_bash")...)
	x.says(claudeLetGo)
	x.h.Pause()
	if lost := x.h.CutOff(nil)["s"]; len(lost) != 1 || !strings.Contains(lost[0], "make it") {
		t.Errorf("what ended with the agent: %q", lost)
	}
	x.heard("no word that the turn was cut off", "given b back cuts", "end 1 behind", "given b back", "done", "dropped b")
}

// An update waits for no message, and loses none.
func TestAnUpdateWithAMessageOnItsWay(t *testing.T) {
	both(t, func(t *testing.T, kind string) {
		x := busyWith(t, kind)
		x.must("b")
		given := "given b back"
		if kind == wire.OpenAI {
			given = "has b back"
		}
		x.heard("before", given+" cuts")
		x.h.Pause()
		x.heard("Send now does not work now", given)
		if x.h.Cut("s", "b") {
			t.Error("it cuts during an update")
		}
		x.must("c")
		x.heard("a newer one waits for the new version", "has c back update")
		x.h.Lift()
		if kind == wire.OpenAI {
			x.heard("the update is called off", "has c back cuts", "has b back cuts")
		} else {
			x.heard("the update is called off", "given c back cuts", "given b back cuts")
		}
		x.h.Pause()
		x.h.Park(nil)
		x.mu.Lock()
		log := x.log
		x.mu.Unlock()
		if i := slices.Index(log, "dropped b c"); i < 0 || slices.Contains(log, "read b") {
			t.Errorf("after the update: %q", log)
		}
	})
}

// Another app takes the session over while a message is on its way.
func TestAMessageThatIsHandedOver(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	var read []string
	reach := func(h *Host) {
		h.Reach = func(string, string, Reach) error { return nil }
		h.Read = func(_, id string) { read = append(read, id) }
	}
	reach(x.h)
	x.r.feed, x.r.now.id = &feed{to: x.out}, "a"
	x.says(`{"type":"command_lifecycle","command_uuid":"a","state":"started"}`, claudeBegins)
	for _, id := range []string{"b", "c"} {
		if err := x.r.say(&turn{id: id, text: id, joins: true, images: []string{"data:" + id}}); err != nil {
			t.Fatal(err)
		}
	}
	name := x.r.joined[0].name
	x.says(claudeEnds) // the end waits
	x.r.mu.Lock()
	why := x.r.quiet()
	p, back, err := x.r.pack()
	x.r.mu.Unlock()
	if err != nil || why != "" || len(back) > 0 {
		t.Fatalf("it is not packed: %v, %q, %q", err, why, back)
	}
	h := &Host{}
	reach(h)
	done := 0
	h.Emit = func(_ string, ev wire.Event) {
		if ev.Kind == wire.Done {
			done++
		}
	}
	x.r.account.ID = ""
	r, err := h.unpack(p, []Account{{Kind: wire.Claude}}, nil, &view{tape: newTape(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.joined) != 2 || r.joined[1].images[0] != "data:c" {
		t.Fatalf("what waits: %+v", r.joined)
	}
	r.p.handle([]byte(fmt.Sprintf(`{"type":"command_lifecycle","command_uuid":%q,"state":"started"}`, name)), r.emit)
	r.p.handle([]byte(claudeEnds), r.emit)
	if !slices.Equal(read, []string{"b"}) || done != 0 {
		t.Errorf("read %q, %d ends while c waits", read, done)
	}
	r.p.handle([]byte(fmt.Sprintf(`{"type":"command_lifecycle","command_uuid":%q,"state":"started"}`, r.joined[0].name)), r.emit)
	r.p.handle([]byte(claudeEnds), r.emit)
	if !slices.Equal(read, []string{"b", "c"}) || done != 1 {
		t.Errorf("read %q, %d ends", read, done)
	}
	if r.idle != nil {
		r.idle.Stop()
	}
}

// Codex got nothing yet of what waits, so the server sends that again.
func TestWhatWaitsForCodexIsGivenBack(t *testing.T) {
	x := codexAtWork(t, wire.Yes)
	x.must("b", "c")
	r := x.run()
	r.mu.Lock()
	_, back, err := r.pack()
	r.mu.Unlock()
	if err != nil || !slices.Equal(back, []string{"b", "c"}) {
		t.Errorf("given back: %q, %v", back, err)
	}
}

// ---- Which messages join ----

func TestWhatDoesNotJoin(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	for _, j := range []Job{{Message: "other", Joins: true, Model: "m"}, {Message: "/clear", Joins: true}, {Message: "behind", Joins: true}, {Message: "of a session"}} {
		if err := x.gives(j); err != nil {
			t.Fatal(err)
		}
	}
	x.heard("each says why", "has other back model", "has /clear back command", "has behind back behind")
	if x.h.Cut("s", "behind") {
		t.Error("it cuts for a message that waits for the end")
	}
	if !x.h.TakeBack(t.Context(), "s", "other") || !x.h.TakeBack(t.Context(), "s", "/clear") {
		t.Error("what waits here can be taken back")
	}
	x.heard("so the next one joins", "given behind back cuts")
	x.got("only that", "user behind")

	x = claudeAtWork(t, wire.Yes)
	x.run().now.compact = true
	x.must("b")
	x.heard("a summary", "has b back compact")
}

// An agent that tells nothing of its messages gets them one by one, as before.
func TestAnOlderClaude(t *testing.T) {
	x := newJoining(t, wire.Claude, wire.Yes)
	x.must("a", "b")
	x.heard("not known yet", "begin a", "has b back")
	x.says(strings.Replace(claudeBegins, `"capabilities"`, `"nothing"`, 1))
	x.heard("older", "has b back older")
	x.got("only the first", "user a")
	x.says(claudeEnds, claudeBegins, claudeEnds)
	x.heard("each its own turn", "done", "begin b", "done")

	// This one tells it, but cannot let go of its step.
	x = newJoining(t, wire.Claude, wire.Yes)
	x.must("a", "b")
	x.says(is("a", "queued"), is("a", "started"), strings.Replace(claudeBegins, `"interrupt_send_now_v1",`, "", 1))
	x.heard("it joins", "begin a", "has b back", "given b back")
	if x.h.Cut("s", "b") {
		t.Error("it cuts with an agent that cannot")
	}
}

// The app can refuse a message just before the agent gets it, for example because the
// folder was closed. The turn goes on.
func TestTheAppRefusesAMessage(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	x.refuse["b"] = true
	if err := x.sends("b"); err == nil || err.Error() != "this folder was closed" {
		t.Errorf("who sent it hears %v", err)
	}
	x.got("the agent hears nothing")
	x.says(ran("1"), claudeEnds)
	x.heard("the turn goes on", "end 1", "done")

	x = codexAtWork(t, wire.Yes)
	x.refuse["b"], x.never = true, true
	x.must("b", "c")
	x.says(codexDone("1"))
	x.got("only c", "steer c")
	// The app hears of b from beside, so at any moment after it was refused.
	got, want := x.collects(&x.log, 5), []string{"has b back cuts", "has c back cuts", "end 1", "given c cuts", "refused b"}
	inOrder := slices.Clone(got)
	if i := slices.Index(inOrder, "refused b"); i >= 2 {
		inOrder = append(slices.Delete(inOrder, i, i+1), "refused b")
	}
	if !slices.Equal(inOrder, want) {
		t.Errorf("b does not come again:\n got %q\nwant %q, with the last one anywhere after the second", got, want)
	}
}

// It can also be that the app just cannot note it, such as with a full disk. Then the message waits
// for the end of the turn, and what came after it too. Nothing of it goes round meanwhile.
func TestTheAppCannotNoteAMessage(t *testing.T) {
	x := codexAtWork(t, wire.Yes)
	x.refuse["b"] = true
	r := x.run()
	r.mu.Lock()
	r.pause.steps["1"].ran = time.Now().Add(-time.Hour)
	r.mu.Unlock()
	x.must("b", "c")
	x.heard("each waits", "has b back cuts", "has b back", "has c back behind")
	for _, n := range []string{"1", "2", "3"} {
		x.says(codexDone(n), codexRuns(n+"0"))
	}
	x.must("d")
	x.h.TakeBack(t.Context(), "s", "d") // after this what waits is looked at anew
	time.Sleep(20 * time.Millisecond)
	x.got("Codex hears nothing")
	x.mu.Lock()
	if x.tries != 1 {
		t.Errorf("the app was asked %d times", x.tries)
	}
	x.log = nil
	x.mu.Unlock()
	x.says(codexEnds("u", "completed"))
	x.got("then it has its own turn", "start b")
	x.heard("in order", "done", "begin b", "has c back cuts")
}

// As long as the files of a message are put ready, the agent does not have it, and can still not get
// it. So nothing joins its turn before that.
func TestNothingJoinsWhileFilesArePutReady(t *testing.T) {
	both(t, func(t *testing.T, kind string) {
		for _, fails := range []bool{false, true} {
			x := newJoining(t, kind, wire.Yes)
			x.must("a")
			ends := claudeEnds
			if kind == wire.OpenAI {
				x.says(codexThread...)
				x.says(codexBegins("u"), codexReads("a"))
				ends = codexEnds("u", "completed")
			} else {
				x.says(is("a", "started"), claudeBegins)
			}
			x.says(ends)
			r, there := x.run(), make(chan error)
			r.mu.Lock()
			r.box = &box.Box{}
			r.mu.Unlock()
			x.heard("the first turn", "begin a", "done")
			x.mu.Lock()
			x.in = nil
			x.mu.Unlock()
			if err := x.gives(Job{Message: "b", Joins: true, Boxed: true, Files: func(context.Context, Place) error { return <-there }}); err != nil {
				t.Fatal(err)
			}
			if err := x.gives(Job{Message: "c", Joins: true, Boxed: true}); err != nil {
				t.Fatal(err)
			}
			x.got("the agent has nothing")
			x.heard("c waits", "begin b", "has c back")
			if x.h.Cut("s", "c") {
				t.Error("it cuts for a message that did not join")
			}
			said, given := map[bool]string{true: "user c", false: "start c"}[kind != wire.OpenAI], []string{"user b", "user c"}
			heard := "given c back cuts"
			if kind == wire.OpenAI {
				given, heard = []string{"start b"}, "has c back cuts"
			}
			if !fails {
				there <- nil
				x.got("the first one goes first", given...)
				x.heard("then c joins", heard)
			} else {
				there <- errors.New("no room")
				x.got("only c, and once", said)
				x.heard("c has its own turn", "done no room", "begin c")
				if r.mu.Lock(); r.turns != 1 || len(r.joined) > 0 {
					t.Errorf("%d turns, and %d wait", r.turns, len(r.joined))
				}
				r.mu.Unlock()
			}
			r.mu.Lock()
			r.box = nil
			r.mu.Unlock()
		}
	})
}

// A Codex that does not say which message it read would carry one that joined out twice.
func TestACodexThatDoesNotNameMessages(t *testing.T) {
	for what, first := range map[string]string{
		"without the name": `{"method":"item/started","params":{"item":{"type":"userMessage","id":"01a2","content":[]},"threadId":"t","turnId":"u"}}`,
		"without a word":   codexRuns("1"),
	} {
		x := newJoining(t, wire.OpenAI, wire.Yes)
		x.must("a")
		x.says(codexThread...)
		x.says(codexBegins("u"))
		x.must("b")
		x.heard(what+", not known yet", "begin a", "has b back")
		x.says(first, codexDone("9"))
		if x.h.Cut("s", "b") {
			t.Errorf("%s: it cuts", what)
		}
		x.got(what+", b waits", "thread false", "start a")
		if x.mu.Lock(); !slices.Contains(x.log, "has b back older") {
			t.Errorf("%s: nobody hears why: %q", what, x.log)
		}
		x.mu.Unlock()
		x.says(codexEnds("u", "completed"))
		x.got(what+", its own turn", "start b")
	}
}

// One that a person stopped does not go to Codex once more with a Send now.
func TestSendNowWithoutWhatWasStopped(t *testing.T) {
	x := codexAtWork(t, wire.Yes)
	x.must("b")
	x.says(codexDone("1"), codexRuns("2"))
	x.must("c")
	x.h.Interrupt("s", "b")
	x.h.Cut("s", "c")
	x.got("so far", "steer b", "interrupt")
	x.says(codexEnds("u", "interrupted"))
	x.got("only c", "start c")
	x.says(codexBegins("v"), codexReads("c"), codexEnds("v", "completed"))
	x.heard("b is told", "has b back cuts", "end 1", "given b cuts", "step 2", "has c back cuts", "stopped b", "end 2 behind", "given c cuts", "read c", "done")
}

// A copy of the conversation that does not stop says nothing about Send now.
func TestARefusalOfACopy(t *testing.T) {
	x := codexAtWork(t, wire.Yes)
	x.must("b")
	x.h.Cut("s", "b")
	r := x.run()
	c := r.p.(*codex)
	r.mu.Lock()
	c.asides = []*aside{{id: "q", thread: "copy", turn: "u2"}}
	c.unlook("q")
	n := c.n - 1 // the last one is its unsubscribe
	r.mu.Unlock()
	x.says(fmt.Sprintf(refused, fmt.Sprint(n)), codexEnds("u", "interrupted"))
	x.heard("Send now goes on", "has b back cuts", "end 1 behind", "given b cuts")
}

// A message that the model reads in a turn that the agent began by itself is what that
// turn is about from there on.
func TestAMessageInATurnOfTheAgent(t *testing.T) {
	x := claudeAtWork(t, wire.Yes)
	x.says(ran("1"), claudeEnds, claudeBegins)
	x.must("b")
	x.says(is("b", "queued"), is("b", "started"))
	if x.run().now.id != "b" || !x.h.Knows("s", "b") {
		t.Errorf("the turn is about %q", x.run().now.id)
	}
	x.got("no turn of its own", "user b")
	x.says(claudeOwn)
	x.heard("one end", "end 1", "done", "given b back cuts", "read b", "done")
	x.rests("after it")
}

// An agent at rest can begin a turn by itself, because something in the background ended. A Stop
// without a name ends that one, and a message that comes right after the Stop has a turn of its own.
func TestAStopReachesATurnOfTheAgentAtRest(t *testing.T) {
	both(t, func(t *testing.T, kind string) {
		var x *joining
		if kind == wire.OpenAI {
			x = codexAtWork(t, wire.Yes)
			x.says(codexDone("1"), codexEnds("u", "completed"))
		} else {
			x = claudeAtWork(t, wire.Yes)
			x.says(ran("1"), claudeEnds)
		}
		x.heard("its turn is over", "end 1", "done")
		x.rests("before it")
		x.collects(&x.in, 1)
		if kind == wire.OpenAI {
			x.says(codexBegins("v"))
		} else {
			x.says(claudeBegins)
		}
		if len(x.h.Live()) != 1 || !x.h.Working("s") {
			t.Error("its own turn does not count")
		}
		x.h.Interrupt("s")
		if got := x.collects(&x.in, 1); len(got) != 1 || got[0] != "stop" && got[0] != "interrupt" {
			t.Fatalf("the Stop: %q", got)
		}
		x.must("b")
		if kind == wire.OpenAI {
			x.says(codexEnds("v", "interrupted"))
		} else {
			x.says(claudeBroke)
		}
		x.heard("one end, and then the message", "has b back", "done", "begin b")
		if r := x.run(); r.now.id != "b" || r.halted {
			t.Errorf("the turn is about %q, stopped %v", r.now.id, r.halted)
		}
	})
}

// Until the app asks for it, all of this is off.
func TestNothingJoinsWithoutTheApp(t *testing.T) {
	both(t, func(t *testing.T, kind string) {
		x := newJoining(t, kind, wire.Yes)
		x.h.Reach = nil
		x.must("a")
		if kind == wire.OpenAI {
			x.says(codexThread...)
			x.got("as before", "thread <nil>", "start a")
			x.mu.Lock()
			if x.names["a"] != "" {
				t.Error("a message has a name")
			}
			x.mu.Unlock()
		} else {
			x.says(is("a", "started"), claudeBegins)
			x.got("as before", "user a of ")
		}
		x.must("b")
		x.got("b waits")
		if x.h.Cut("s", "b") {
			t.Error("it cuts")
		}
		x.h.Interrupt("s", "a")
		if kind == wire.OpenAI {
			x.says(codexBegins("u"))
			x.h.Interrupt("s", "a")
		}
		x.got("Stop as before", "interrupt")
	})
}

// ---- Codex 0.180.0 ----

var codexThread = []string{`{"id":1,"result":{"userAgent":"workmate/0.180.0"}}`, `{"id":2,"result":{"thread":{"id":"t"},"model":"m"}}`}

func codexBegins(turn string) string {
	return fmt.Sprintf(`{"method":"turn/started","params":{"threadId":"t","turn":{"id":%q,"items":[],"status":"inProgress","error":null}}}`, turn)
}

func codexEnds(turn, status string) string {
	return fmt.Sprintf(`{"method":"turn/completed","params":{"threadId":"t","turn":{"id":%q,"items":[],"status":%q,"error":null}}}`, turn, status)
}

func codexReads(id string) string {
	return fmt.Sprintf(`{"method":"item/started","params":{"item":{"type":"userMessage","id":"01a2","clientId":"‹%s›","content":[{"type":"text","text":%q}]},"threadId":"t","turnId":"u"}}`, id, id)
}

func codexRuns(id string) string {
	return fmt.Sprintf(`{"method":"item/started","params":{"item":{"type":"commandExecution","id":%q,"command":"make it","status":"inProgress","aggregatedOutput":null,"exitCode":null},"threadId":"t","turnId":"u"}}`, id)
}

func codexDone(id string) string {
	return fmt.Sprintf(`{"method":"item/completed","params":{"item":{"type":"commandExecution","id":%q,"command":"make it","status":"completed","aggregatedOutput":"one","exitCode":0},"threadId":"t","turnId":"u"}}`, id)
}

const refused = `{"error":{"code":-32600,"message":"no active turn to steer"},"id":%s}`

// codexAtWork is a session of Codex in which a command runs for message a.
func codexAtWork(t *testing.T, may string) *joining {
	x := newJoining(t, wire.OpenAI, may)
	x.must("a")
	x.says(codexThread...)
	x.says(`{"id":3,"result":{"turn":{"id":"u","status":"inProgress"}}}`, codexBegins("u"), codexReads("a"), codexRuns("1"))
	x.heard("the turn began", "begin a", "step 1")
	x.got("the turn began", "thread false", "start a")
	return x
}

func TestMessagesJoinATurnOfCodex(t *testing.T) {
	x := codexAtWork(t, wire.Yes)
	x.must("b", "c", "d")
	x.heard("they wait here", "has b back cuts", "has c back cuts", "has d back cuts")
	x.got("Codex does not have them yet")
	if !x.h.TakeBack(t.Context(), "s", "c") {
		t.Error("c is still here")
	}
	x.says(codexDone("1"))
	x.heard("given after the step", "end 1", "given b cuts", "given d cuts")
	x.got("in order", "steer b", "steer d")
	if x.h.TakeBack(t.Context(), "s", "b") {
		t.Error("Codex does not give a message back")
	}
	x.says(`{"id":«steer b»,"result":{"turnId":"u"}}`, `{"id":«steer d»,"result":{"turnId":"u"}}`, codexReads("b"), codexReads("d"), codexEnds("u", "completed"))
	x.heard("read, and one end", "read b", "read d", "done")
	x.rests("after it")
}

// Nothing is steered into a turn that asks a person something else, and an edit is a step too.
func TestWhichItemsAreSteps(t *testing.T) {
	x := codexAtWork(t, wire.Yes)
	x.must("b")
	for _, kind := range []string{"reasoning", "agentMessage", "userMessage"} {
		x.says(fmt.Sprintf(`{"method":"item/completed","params":{"item":{"type":%q,"id":"x"},"threadId":"t","turnId":"u"}}`, kind))
	}
	x.got("no step ended")
	x.says(`{"method":"item/completed","params":{"item":{"type":"fileChange","id":"2","status":"completed","changes":[]},"threadId":"t","turnId":"u"}}`)
	x.got("an edit did", "steer b")
}

// Codex refuses a message if its turn just ended. The message has a turn of its own then,
// whichever of the two is told first.
func TestCodexRefusesAMessage(t *testing.T) {
	for _, first := range []string{"the end", "the refusal"} {
		t.Run(first, func(t *testing.T) {
			x := codexAtWork(t, wire.Yes)
			x.must("b")
			x.says(codexDone("1"))
			x.got("given", "steer b")
			x.mu.Lock()
			no := fmt.Sprintf(refused, x.calls["steer b"])
			x.mu.Unlock()
			want := []string{"has b back cuts", "end 1", "given b cuts", "done", "begin b"}
			if first == "the end" {
				x.says(codexEnds("u", "completed"), no)
			} else {
				x.says(no, codexEnds("u", "completed"))
				want = slices.Insert(want, 3, "has b back cuts")
			}
			x.heard("its own turn", want...)
			x.got("once more", "start b")
			x.says(codexBegins("v"), codexReads("b"), codexEnds("v", "completed"))
			x.heard("the end of b", "done")
			x.rests("after it")
		})
	}
}

// Without a step any more the message has a turn of its own, and what comes after joins that.
func TestNoStepOfCodexAnyMore(t *testing.T) {
	x := codexAtWork(t, wire.Yes)
	x.says(codexDone("1"))
	x.must("b", "c")
	x.says(codexEnds("u", "completed"))
	x.heard("b first", "end 1", "has b back cuts", "has c back cuts", "done", "begin b")
	x.got("only b", "start b")
	x.says(codexBegins("v"), codexReads("b"), codexRuns("2"), codexDone("2"), codexReads("c"), codexEnds("v", "completed"))
	x.heard("c joins that", "step 2", "end 2", "given c cuts", "read c", "done")
}

// Codex lets the model go on beside a long command without a word, so it gets the message
// before that.
func TestAMessageDuringALongStepOfCodex(t *testing.T) {
	since := func(x *joining, ago time.Duration) {
		r := x.run()
		r.mu.Lock()
		r.pause.steps["1"].ran = time.Now().Add(-ago)
		r.mu.Unlock()
	}
	x := codexAtWork(t, wire.Yes)
	since(x, longStep+time.Second)
	x.must("b")
	x.heard("at once", "has b back cuts", "given b cuts")
	x.got("at once", "steer b")

	x = codexAtWork(t, wire.Yes)
	since(x, longStep-100*time.Millisecond)
	x.must("b")
	x.got("it can still end")
	x.got("a moment later", "steer b")

	// One that waits for a person does not run.
	x = newJoining(t, wire.OpenAI, wire.Asks)
	x.must("a")
	x.says(codexThread...)
	x.says(codexBegins("u"), codexReads("a"), codexRuns("1"), wants(wire.OpenAI, 7, "make it"))
	r := x.run()
	r.mu.Lock()
	r.pause.steps["i7"] = &step{id: "i7", state: stepAsked, since: time.Now(), ran: time.Now().Add(-time.Hour)}
	delete(r.pause.steps, "1")
	r.mu.Unlock()
	x.must("b")
	x.got("a question is no step", "thread false", "start a")
}

func TestSendNowInCodex(t *testing.T) {
	x := codexAtWork(t, wire.Yes)
	x.must("b")
	x.says(codexDone("1"), codexRuns("2")) // b is on its way, and not read
	x.must("c")
	x.got("b is given", "steer b")
	x.heard("so far", "has b back cuts", "end 1", "given b cuts", "step 2", "has c back cuts")
	if !x.h.Cut("s", "b", "c") || !x.h.Cut("s", "c") {
		t.Error("Send now, and once more")
	}
	x.got("once", "interrupt")
	x.says(`{"id":«interrupt»,"result":{}}`, codexEnds("u", "interrupted"))
	x.heard("the command goes on", "end 2 behind", "given c cuts")
	x.got("what it did not read, in order", "start b c")
	if steps := x.h.Steps(); len(steps) != 1 || steps[0].Kind != wire.StepBackground || steps[0].ID != "2" {
		t.Errorf("what keeps the agent alive: %+v", steps)
	}
	x.says(codexBegins("v"), codexReads("b"))
	x.heard("read", "read b", "read c")
	x.says(codexDone("2"), codexEnds("v", "completed"))
	x.heard("one end", "end 2", "done")
	x.rests("after it")
	if x.h.Cut("s", "b") {
		t.Error("it cuts for what was read")
	}
}

// Codex refuses to be broken off before its turn began, and could lose the first message.
func TestSendNowBeforeCodexBegan(t *testing.T) {
	x := codexAtWork(t, wire.Yes)
	x.says(codexDone("1"), codexEnds("u", "completed"))
	x.must("a", "b")
	if !x.h.Cut("s", "b") {
		t.Error("it does not cut")
	}
	x.says(codexBegins("u"))
	x.got("not yet", "start a")
	x.says(codexReads("a"))
	x.got("now", "interrupt")
	x.says(codexEnds("u", "interrupted"))
	x.got("then b", "start b")
}

// Just after the end, or just after the model read it, Send now loses nothing either.
func TestSendNowJustAsCodexIsDone(t *testing.T) {
	x := codexAtWork(t, wire.Yes)
	x.must("b")
	x.h.Cut("s", "b")
	x.got("asked", "interrupt")
	x.says(codexEnds("u", "completed"), `{"error":{"code":-32600,"message":"no active turn to interrupt"},"id":«interrupt»}`)
	x.got("b goes on", "start b")
	x.says(codexBegins("v"), codexReads("b"), codexEnds("v", "completed"))
	x.heard("one end", "has b back cuts", "end 1 behind", "given b cuts", "read b", "done")

	x = codexAtWork(t, wire.Yes)
	x.must("b")
	x.says(codexDone("1"))
	x.h.Cut("s", "b")
	x.got("asked", "steer b", "interrupt")
	x.says(codexReads("b"), codexEnds("u", "interrupted"))
	x.got("the model goes on with what it read", "start "+goOn)
	x.says(codexBegins("v"), codexEnds("v", "completed"))
	x.heard("read once", "has b back cuts", "end 1", "given b cuts", "read b", "done")
}

func TestSendNowWithAQuestionOfCodex(t *testing.T) {
	x := codexAtWork(t, wire.Asks)
	x.says(fmt.Sprintf(`{"id":7,"method":"item/commandExecution/requestApproval","params":{"threadId":"t","itemId":"1","command":%q}}`, "make it"))
	x.must("b")
	x.h.Cut("s", "b")
	x.got("no answer", "interrupt")
	x.says(`{"method":"item/completed","params":{"item":{"type":"commandExecution","id":"1","command":"make it","status":"declined","aggregatedOutput":null,"exitCode":null},"threadId":"t","turnId":"u"}}`,
		codexEnds("u", "interrupted"), `{"method":"serverRequest/resolved","params":{"threadId":"t","requestId":7}}`)
	x.heard("withdrawn, and it did not run", "ask Command", "has b back cuts", "end 1 bad", "given b cuts", "answer cancelled")
	x.got("only b", "start b")
	if len(x.h.Steps()) != 0 {
		t.Errorf("something runs: %+v", x.h.Steps())
	}
}

func TestSendNowWithAQuestionOfWorkmateInCodex(t *testing.T) {
	x := newJoining(t, wire.OpenAI, wire.Yes)
	got := x.helps()
	x.must("a")
	x.says(codexThread...)
	x.says(codexBegins("u"), codexReads("a"), `{"id":8,"method":"item/tool/call","params":{"threadId":"t","turnId":"u","callId":"p","tool":"push","arguments":{}}}`)
	id := x.open(1)[0]
	x.must("b")
	x.h.Cut("s", "b")
	x.waits("the tool", got, "false")
	if x.h.Answer("s", id, true, true) {
		t.Error("the question can still get a yes")
	}
}

// An edit cannot go on without the turn, and nobody knows how far it came.
func TestSendNowDuringAnEditOfCodex(t *testing.T) {
	x := newJoining(t, wire.OpenAI, wire.Yes)
	x.must("a")
	x.says(codexThread...)
	x.says(codexBegins("u"), codexReads("a"), `{"method":"item/started","params":{"item":{"type":"fileChange","id":"2","status":"inProgress","changes":[]},"threadId":"t","turnId":"u"}}`)
	x.must("b")
	x.h.Cut("s", "b")
	x.says(codexEnds("u", "interrupted"))
	x.heard("it broke off", "begin a", "step 2", "has b back cuts", "end 2 bad", "given b cuts")
}

func TestStopAfterSendNowInCodex(t *testing.T) {
	// Before Codex broke off.
	x := codexAtWork(t, wire.Yes)
	x.must("b", "c")
	x.h.Cut("s", "b")
	if back := x.h.Interrupt("s", "a", "b"); !slices.Equal(back, []string{"b"}) {
		t.Errorf("Codex does not have it, and given back is %q", back)
	}
	x.says(codexEnds("u", "interrupted"))
	x.got("no new turn for b", "interrupt", "interrupt", "start c")
	x.heard("the end", "has b back cuts", "has c back cuts", "has c back", "done", "begin c")

	// After that, and before the new turn began: Codex would refuse it then.
	x = codexAtWork(t, wire.Yes)
	x.must("b")
	x.h.Cut("s", "b")
	x.says(codexEnds("u", "interrupted"))
	x.got("Send now", "interrupt", "start b")
	if back := x.h.Interrupt("s", "a", "b"); len(back) > 0 {
		t.Errorf("given back %q, and Codex has it", back)
	}
	x.got("not yet")
	x.says(codexBegins("v"))
	x.got("now", "interrupt")
	x.says(codexEnds("v", "interrupted"))
	x.heard("b was not read", "has b back cuts", "end 1 behind", "given b cuts", "given b", "stopped b", "done")

	// The command that Send now put in the background ends too.
	x.got("which are there", "list")
	x.says(`{"id":«list»,"result":{"data":[{"itemId":"1","processId":"67323","command":"make it"}],"nextCursor":null}}`)
	x.got("it ends", "terminate 67323")
	x.says(codexDone("1"))
	x.heard("it ended", "end 1")
	x.rests("after it")
}

// An update that came just after Send now: the message waits for it, and nothing went wrong.
func TestAnUpdateJustAfterSendNowInCodex(t *testing.T) {
	x := codexAtWork(t, wire.Yes)
	x.must("b")
	x.h.Cut("s", "b")
	x.h.Pause()
	x.says(codexEnds("u", "interrupted"))
	x.heard("b waits", "has b back cuts", "has b back", "done", "has b back update")
	x.got("no new turn", "interrupt")
	x.h.Lift()
	x.heard("the update is called off", "begin b")
	x.got("b", "start b")
}
