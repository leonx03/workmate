package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// Work ends because of some of these words, so only a clear one counts.
func TestWhatAnAnswerSays(t *testing.T) {
	const none = ""
	for _, x := range []struct {
		answer string
		want   []Judged
	}{
		{"1: works - it is halfway\n2: stuck - no output since noon", []Judged{{"works", "it is halfway"}, {"stuck", "no output since noon"}}},
		{"Here you are:\n\n**2: endless** - it serves\n- 1. Keep: the state is lost\n", []Judged{{"keep", "the state is lost"}, {"endless", "it serves"}}},
		{"1: stuck", []Judged{{"stuck", ""}}},
		{"stuck - no output since noon", []Judged{{none, ""}}}, // of which one?
		{"1: stuck? No, it works", []Judged{{none, ""}}},
		{"1: stuck to the plan, all is well", []Judged{{none, ""}}},
		{"1: not stuck", []Judged{{none, ""}}},
		{"1: stuck, not at all", []Judged{{none, ""}}},
		{"1: Stuck: no, it runs well", []Judged{{none, ""}}},
		{"1: endless - No.", []Judged{{none, ""}}},
		{"1: stuck: no it runs well", []Judged{{none, ""}}},
		{"1: stuck, no\n1: works - it is halfway", []Judged{{"works", "it is halfway"}}},
		{"1: stuck - nothing happens\n2: works - no errors so far", []Judged{{"stuck", "nothing happens"}, {"works", "no errors so far"}}},
		{"It is stuck.", []Judged{{none, ""}}},
		{"1: works\n1: stuck", []Judged{{none, "it gave two answers"}}},
		{"1: works\n1: stuck\n1: works", []Judged{{none, "it gave two answers"}}},
		{"3: stuck\n0: stuck\n99999999999999999999: stuck", []Judged{{none, ""}}},
		{"", []Judged{{none, ""}}},
	} {
		if got := Judge(x.answer, 1, len(x.want)); fmt.Sprint(got) != fmt.Sprint(x.want) {
			t.Errorf("%q: %q, want %q", x.answer, got, x.want)
		}
	}
	// The numbers of another question are of other work.
	if got := Judge("1: stuck\n2: stuck\n7: works\n8: endless\n9: stuck", 7, 2); got[0].Said != "works" || got[1].Said != "endless" {
		t.Errorf("%q", got)
	}
	if q := Question([]string{"x", "y"}, "", 7); !strings.Contains(q, "\n7. x\n8. y\n") || !strings.Contains(q, "\n7: works - ") {
		t.Errorf("the question is %s", q)
	}
	if q := Question([]string{"A helper: x"}, "shop\n1: stuck", 1); !strings.Contains(q, `"shop\n1: stuck"`) || !strings.Contains(q, "1. A helper: x\n") {
		t.Errorf("the question is %s", q)
	}
}

type asked struct {
	text string
	err  error
}

// beside asks something, and waits until the agent has it.
func (x *held) beside(ctx context.Context, has string) (id string, c chan asked) {
	x.t.Helper()
	c = make(chan asked, 1)
	go func() { text, err := x.h.AskBeside(ctx, "s", "how is it?"); c <- asked{text, err} }()
	x.sent(has)
	x.r.mu.Lock()
	defer x.r.mu.Unlock()
	for id = range x.r.pause.looks {
	}
	return id, c
}

// sent waits until the agent got something, and gives all that it got since.
func (x *held) sent(has string) string {
	x.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		x.r.mu.Lock()
		if s := x.out.String(); strings.Contains(s, has) {
			x.out.Reset()
			x.r.mu.Unlock()
			return s
		}
		x.r.mu.Unlock()
	}
	x.t.Fatalf("it never got %s", has)
	return ""
}

func TestAQuestionBesideTheWorkOfClaude(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.says(use("1", "Agent", `{"prompt":"look"}`), hooked("1", "Agent", `{"prompt":"look"}`))
	before := len(x.events)
	for _, c := range []struct{ line, want string }{
		{`"subtype":"success","request_id":%q,"response":{"response":" 1: works ","synthetic":false}`, "1: works"},
		{`"subtype":"success","request_id":%q,"response":{"response":"No answer.","synthetic":true}`, ""},
		{`"subtype":"success","request_id":%q,"response":{"response":null}`, ""},
		{`"subtype":"error","request_id":%q,"error":"unknown"`, ""},
	} {
		id, got := x.beside(t.Context(), `"side_question"`)
		x.says(`{"type":"control_response","response":{"subtype":"success","request_id":"another","response":{"response":"1: stuck"}}}`,
			fmt.Sprintf(`{"type":"control_response","response":{`+c.line+`}}`, id))
		if a := <-got; a.text != c.want || a.err != nil {
			t.Errorf("%s: %+v", c.line, a)
		}
	}
	// Nobody waits for ever, and what comes too late is for nobody.
	ctx, cancel := context.WithCancel(t.Context())
	id, got := x.beside(ctx, `"side_question"`)
	if !x.r.keeps() {
		t.Error("the agent may go while it is asked")
	}
	cancel()
	if a := <-got; a.err == nil {
		t.Errorf("%+v", a)
	}
	if s := x.sent("control_cancel_request"); !strings.Contains(s, id) {
		t.Errorf("it sent %s", s)
	}
	x.says(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"response":"1: stuck"}}}`, id))
	// Nor for an agent that is gone.
	x.r.gone = make(chan struct{})
	_, got = x.beside(t.Context(), `"side_question"`)
	close(x.r.gone)
	if a := <-got; a.err == nil {
		t.Errorf("%+v", a)
	}
	if len(x.events) != before || x.r.turns != 1 {
		t.Errorf("the session shows it: %+v", x.events[before:])
	}
	x.r.stdin = nil
	if _, err := x.h.AskBeside(t.Context(), "s", "?"); err == nil {
		t.Error("it asked nobody")
	}
}

// Two questions to one agent at the same moment: each gets its own answer, whichever
// comes first.
func TestTwoQuestionsAtTheSameMoment(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	for range 50 {
		var got [2]chan asked
		begin := make(chan struct{})
		for i := range got {
			got[i] = make(chan asked, 1)
			go func() {
				<-begin
				text, err := x.h.AskBeside(t.Context(), "s", fmt.Sprint("about ", i))
				got[i] <- asked{text, err}
			}()
		}
		close(begin)
		sent := ""
		for !strings.Contains(sent, "about 0") || !strings.Contains(sent, "about 1") {
			sent += x.sent("about ")
		}
		names := map[string]string{}
		for l := range strings.Lines(sent) {
			var m struct {
				ID      string `json:"request_id"`
				Request struct{ Question string }
			}
			if err := json.Unmarshal([]byte(l), &m); err != nil {
				t.Fatal(err)
			}
			if was := names[m.ID]; was != "" {
				t.Fatalf("%q and %q are both %s", was, m.Request.Question, m.ID)
			}
			names[m.ID] = m.Request.Question
		}
		for id, question := range names {
			x.says(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"response":%q}}}`, id, question))
		}
		for i, c := range got {
			if a := <-c; a.err != nil || a.text != fmt.Sprint("about ", i) {
				t.Fatalf("question %d got %+v", i, a)
			}
		}
	}
}

// numbered finds the number of the last request with this method.
func numbered(t *testing.T, sent, method string) string {
	t.Helper()
	all := regexp.MustCompile(`"id":(\d+),"method":"`+method+`"`).FindAllStringSubmatch(sent, -1)
	if len(all) == 0 {
		t.Fatalf("no %s in %s", method, sent)
	}
	return all[len(all)-1][1]
}

// Codex answers from a copy of the conversation. That copy can do nothing, also not
// with a tool of Workmate, and the session shows nothing of it.
func TestAQuestionBesideTheWorkOfCodex(t *testing.T) {
	x := newHeld(t, wire.OpenAI, wire.Yes)
	x.h.Call = func(string, string, string, json.RawMessage) Reply { t.Error("a tool was used"); return Reply{} }
	x.r.p.(*codex).turn = "main"
	x.says(`{"method":"item/started","params":{"threadId":"t","item":{"type":"commandExecution","id":"1","command":"make it"}}}`)
	before := len(x.events)
	got := make(chan asked, 1)
	go func() { text, err := x.h.AskBeside(t.Context(), "s", "how is it?"); got <- asked{text, err} }()
	sent := x.sent(forkThread)
	for _, want := range []string{`"threadId":"t"`, `"ephemeral":true`, `"excludeTurns":true`, `"sandbox":"read-only"`, `"approvalPolicy":"untrusted"`} {
		if !strings.Contains(sent, want) {
			t.Errorf("no %s in %s", want, sent)
		}
	}
	x.says(`{"id":` + numbered(t, sent, forkThread) + `,"result":{"thread":{"id":"copy"}}}`)
	if sent = x.sent("turn/start"); !strings.Contains(sent, `"threadId":"copy"`) || !strings.Contains(sent, "how is it?") {
		t.Errorf("it sent %s", sent)
	}
	tries := func() {
		t.Helper()
		for id, l := range []string{
			`"method":"item/commandExecution/requestApproval","params":{"threadId":"copy","itemId":"c1","command":"rm it"`,
			`"method":"item/fileChange/requestApproval","params":{"threadId":"copy","itemId":"c2"`,
			`"method":"item/tool/call","params":{"threadId":"copy","callId":"c3","tool":"push","arguments":{}`,
			`"method":"item/permissions/requestApproval","params":{"threadId":"copy"`,
		} {
			x.says(fmt.Sprintf(`{"id":%d,%s}}`, 70+id, l))
			if s := x.answered(); !strings.Contains(s, fmt.Sprintf(`"id":%d`, 70+id)) || !strings.Contains(s, `"decline"`) && !strings.Contains(s, `"success":false`) && !strings.Contains(s, `"error"`) {
				t.Errorf("%s got %s", l, s)
			}
		}
	}
	x.says(`{"method":"turn/started","params":{"threadId":"copy","turn":{"id":"u"}}}`,
		`{"method":"item/started","params":{"threadId":"copy","item":{"type":"commandExecution","id":"c1","command":"rm it"}}}`)
	tries()
	x.says(`{"method":"item/completed","params":{"threadId":"copy","item":{"type":"agentMessage","text":"1: works"}}}`,
		`{"method":"turn/completed","params":{"threadId":"copy","turn":{"id":"u","status":"completed"}}}`)
	if a := <-got; a.text != "1: works" || a.err != nil {
		t.Errorf("%+v", a)
	}
	if s := x.answered(); !strings.Contains(s, "thread/unsubscribe") || !strings.Contains(s, `"copy"`) {
		t.Errorf("the copy stays: %s", s)
	}
	tries() // also when nobody waits for it any more
	if len(x.events) != before || x.r.turns != 1 || x.r.p.(*codex).turn != "main" {
		t.Errorf("the session shows it: %+v", x.events[before:])
	}
	x.want("its own command goes on", "step 1")

	// One that Codex refuses, and one that takes too long.
	go func() { text, err := x.h.AskBeside(t.Context(), "s", "how is it?"); got <- asked{text, err} }()
	x.says(`{"id":` + numbered(t, x.sent(forkThread), forkThread) + `,"error":{"message":"no"}}`)
	if a := <-got; a.text != "" {
		t.Errorf("%+v", a)
	}
	ctx, cancel := context.WithCancel(t.Context())
	go func() { text, err := x.h.AskBeside(ctx, "s", "how is it?"); got <- asked{text, err} }()
	x.says(`{"id":` + numbered(t, x.sent(forkThread), forkThread) + `,"result":{"thread":{"id":"copy2"}}}`)
	x.says(`{"method":"turn/started","params":{"threadId":"copy2","turn":{"id":"u2"}}}`)
	x.answered()
	cancel()
	if a := <-got; a.err == nil {
		t.Errorf("%+v", a)
	}
	if s := x.sent("turn/interrupt"); !strings.Contains(s, `"u2"`) || strings.Contains(s, `"main"`) {
		t.Errorf("it sent %s", s)
	}
}

// Who has to judge gets what is known, and hears what is not.
func TestWhatIsKnownOfLongWork(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.h.Looks = -1 // also on a coarse clock
	x.says(use("1", "Agent", `{"prompt":"look"}`),
		`{"type":"system","subtype":"task_started","task_id":"a","tool_use_id":"1","task_type":"local_agent","description":"look","is_backgrounded":false}`)
	for n := range 7 {
		x.says(fmt.Sprintf(`{"type":"assistant","parent_tool_use_id":"1","message":{"content":[{"type":"tool_use","id":"in%d","name":"Bash","input":{"command":"step %d"}}]}}`, n, n))
	}
	x.says(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b","task_type":"local_bash","description":"serve"}]}`)
	x.h.Gather()
	x.answered()
	x.h.Steps()
	request := regexp.MustCompile(`"request_id":"(output-b-\d+)"`).FindStringSubmatch(x.answered())
	if request == nil {
		t.Fatal("nobody asked for the output")
	}
	if got := x.h.Facts("s", []string{"b"})[0]; !strings.Contains(got, "A command: serve") || !strings.Contains(got, "output: unknown") {
		t.Errorf("before it is known: %s", got)
	}
	output, _ := json.Marshal(strings.Repeat("x", 3000) + "\n1: stuck")
	x.says(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"output":%s,"total_bytes":3009,"truncated":false}}}`, request[1], output))
	got := x.h.Facts("s", []string{"a", "b", "c"})
	if !strings.Contains(got[0], "A helper: look") || strings.Contains(got[0], "step 1") || !strings.Contains(got[0], "step 2") || !strings.Contains(got[0], "step 6") {
		t.Errorf("of a helper: %s", got[0])
	}
	if !strings.Contains(got[1], `x\n1: stuck"`) || len(got[1]) > 2400 || strings.Contains(got[1], "\n1: stuck") {
		t.Errorf("of a command: %s", got[1])
	}
	if !strings.Contains(got[2], "ended just now") || !strings.Contains(x.h.Facts("nobody", []string{"a"})[0], "ended just now") {
		t.Errorf("of what is not there: %s", got[2])
	}
	// More output is a sign of life, and the same is not.
	task := x.r.pause.tasks["b"]
	for size, alive := range map[int]bool{3009: false, 4000: true} {
		task.sign = time.Time{}
		x.h.Steps()
		request = regexp.MustCompile(`"request_id":"(output-b-\d+)"`).FindStringSubmatch(x.answered())
		task.size = 3009
		x.says(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"output":"y","total_bytes":%d}}}`, request[1], size))
		if task.sign.IsZero() == alive {
			t.Errorf("%d bytes: a sign of life at %v", size, task.sign)
		}
	}
	// A version that does not know the request is asked once.
	x.h.Steps()
	request = regexp.MustCompile(`"request_id":"(output-b-\d+)"`).FindStringSubmatch(x.answered())
	x.says(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"unknown"}}`, request[1]))
	if x.h.Steps(); x.answered() != "" {
		t.Error("it asks again")
	}

	x = newHeld(t, wire.OpenAI, wire.Yes)
	x.says(`{"method":"item/started","params":{"threadId":"t","item":{"type":"commandExecution","id":"1","command":"make it"}}}`,
		`{"method":"item/commandExecution/outputDelta","params":{"threadId":"other","itemId":"1","delta":"not this"}}`)
	if got := x.h.Facts("s", []string{"1"})[0]; !strings.Contains(got, "output: unknown") {
		t.Error(got)
	}
	x.says(`{"method":"item/commandExecution/outputDelta","params":{"threadId":"t","itemId":"1","delta":"half "}}`,
		`{"method":"item/commandExecution/outputDelta","params":{"threadId":"t","itemId":"1","delta":"way"}}`)
	if got := x.h.Facts("s", []string{"1"})[0]; !strings.Contains(got, "A command: make it") || !strings.Contains(got, `"half way"`) || strings.Contains(got, "life: unknown") {
		t.Error(got)
	}
}

// Only what was judged ends, and the agent hears it at its next step.
func TestEndingWhatWasJudged(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.says(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a","task_type":"local_bash","description":"serve"},{"task_id":"b","task_type":"local_bash","description":"test"}]}`)
	if got, ok := x.h.EndIn("s", "a", "you: it was stuck", false); !ok || got.Text != "A command: serve (ended by you: it was stuck)" || x.answered() != "" {
		t.Errorf("only looking: %v %+v", ok, got)
	}
	if _, ok := x.h.EndIn("other", "a", "you", true); ok || x.answered() != "" {
		t.Error("it ended work of another session")
	}
	if _, ok := x.h.EndIn("s", "a", "you: it was stuck", true); !ok {
		t.Error("it did not end")
	}
	if s := x.answered(); !strings.Contains(s, `"stop_task"`) || !strings.Contains(s, `"a"`) || strings.Contains(s, `"b"`) {
		t.Errorf("it sent %s", s)
	}
	x.says(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b","task_type":"local_bash","description":"test"}]}`)
	if _, ok := x.h.EndIn("s", "a", "you", true); ok || x.answered() != "" { // it ended by itself just before
		t.Error("it ended something else")
	}
	x.want("the other goes on", "background b")

	inside := strings.Replace(hooked("1", "Bash", makeIt), `"input":{"tool_name"`, `"input":{"agent_id":"h","tool_name"`, 1)
	if x.says(inside); strings.Contains(x.answered(), "additionalContext") {
		t.Error("a helper hears it")
	}
	x.says(hooked("2", "Bash", makeIt))
	if s := x.answered(); !strings.Contains(s, "additionalContext") || !strings.Contains(s, "A command: serve (ended by you: it was stuck)") || !strings.Contains(s, "Do not start it again before the update") || strings.Contains(s, "deny") {
		t.Errorf("it hears %s", s)
	}
	if x.says(hooked("3", "Bash", makeIt)); strings.Contains(x.answered(), "additionalContext") {
		t.Error("it hears it twice")
	}

	x = newHeld(t, wire.OpenAI, wire.Yes)
	x.r.p.(*codex).turn = "main"
	x.says(`{"method":"item/started","params":{"threadId":"t","item":{"type":"commandExecution","id":"1","command":"make it"}}}`)
	x.r.pause.steps["1"].since = time.Now().Add(-time.Hour)
	x.answered()
	x.h.EndIn("s", "1", "you: it was stuck", true)
	if s := x.answered(); !strings.Contains(s, "turn/steer") || !strings.Contains(s, `"expectedTurnId":"main"`) || !strings.Contains(s, "make it (ended by you: it was stuck)") {
		t.Errorf("it sent %s", s)
	}
}

// An agent that rests starts without a turn. Its next message goes to the same one.
func TestAnAgentThatOnlyWakes(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.r.turns, x.r.begun, x.r.p = 0, false, &claude{r: x.r}
	x.r.wake()
	if s := x.answered(); !strings.Contains(s, `"initialize"`) || strings.Contains(s, `"type":"user"`) || x.r.turns != 0 {
		t.Errorf("it sent %s", s)
	}
	if err := x.r.say(&turn{text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if s := x.answered(); strings.Contains(s, `"initialize"`) || !strings.Contains(s, "hello") {
		t.Errorf("it sent %s", s)
	}

	x = newHeld(t, wire.OpenAI, wire.Yes)
	x.r.turns, x.r.begun, x.r.gone = 0, false, make(chan struct{})
	c := x.r.p.(*codex)
	c.thread, c.job = "", Job{Conversation: "t"}
	x.r.wake()
	first := numbered(t, x.sent("initialize"), "initialize")
	got := make(chan asked, 1)
	go func() { text, err := x.h.AskBeside(t.Context(), "s", "how is it?"); got <- asked{text, err} }()
	for waits := 0; waits == 0; time.Sleep(time.Millisecond) {
		x.r.mu.Lock()
		waits = len(c.asides)
		x.r.mu.Unlock()
	}
	x.says(`{"id":` + first + `,"result":{"userAgent":"x/1"}}`)
	x.says(`{"id":` + numbered(t, x.sent("thread/resume"), "thread/resume") + `,"result":{"thread":{"id":"t"}}}`)
	if s := x.sent(forkThread); strings.Contains(s, "turn/start") {
		t.Errorf("a turn began: %s", s)
	}
	if err := x.r.say(&turn{text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if s := x.answered(); !strings.Contains(s, "turn/start") || strings.Contains(s, "initialize") {
		t.Errorf("it sent %s", s)
	}
	x.r.mu.Lock()
	x.r.stdin = nil
	x.r.mu.Unlock()
	close(x.r.gone)
	if a := <-got; a.err == nil {
		t.Errorf("%+v", a)
	}
}
