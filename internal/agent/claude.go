package agent

import (
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// args are the walls on Claude Code's side: every action that is not
// plain reading in the folder asks first, and no setting can take that away,
// because settings and MCP servers from files are not loaded.
func claudeArgs(j Job) []string {
	conversation, model, effort := j.Conversation, j.Model, j.Effort
	// The last five are its own lists of steps. Workmate has one, and two would not say the same.
	off := "AskUserQuestion,EnterPlanMode,EnterWorktree,CronCreate,TodoWrite,TaskCreate,TaskGet,TaskUpdate,TaskList"
	tools := `{"mcpServers":{"workmate":{"type":"sdk","name":"workmate"}}}`
	if j.Box != nil {
		// These run as the agent itself, so a link to its sign-in must not work.
		// Pages it fetches itself would go around the wall.
		off += ",WebFetch,Read(/" + box.Login + "/**),Edit(/" + box.Login + "/**),Read(//proc/**),Edit(//proc/**)"
		tools = box.MCP
	}
	if j.Account.Kind == wire.Own {
		// It gets all tools from the start; see accountEnv. These have no use
		// here or need the server of Anthropic, and take thousands of tokens.
		off += ",WebSearch,CronDelete,CronList,ScheduleWakeup,ExitPlanMode,ExitWorktree,Workflow,ReportFindings"
	}
	deny, ask := []string{}, []string{subagentTool} // it is not a question for a person; see ask
	named := func(f string) string {
		f = strings.TrimPrefix(filepath.ToSlash(f), "/")
		if len(f) > 1 && f[1] == ':' {
			f = strings.ToLower(f[:1]) + f[2:]
		}
		return f
	}
	for _, f := range j.Hidden {
		f = named(f)
		deny = append(deny, "Read(//"+f+")", "Read(//"+f+"/**)", "Edit(//"+f+")", "Edit(//"+f+"/**)")
	}
	for _, f := range j.Copies { // a search goes by the rules for reading
		f = named(f)
		deny = append(deny, "Read(//"+f+")", "Read(//"+f+"/**)")
	}
	if len(deny) > 0 {
		// Claude Code runs a command that only reads without a question. Here
		// it would reach what is closed. The reading tools come by the app,
		// which also follows links.
		ask = append(ask, "Bash", "PowerShell", "Monitor", "Read", "Glob", "Grep")
	}
	settings, _ := json.Marshal(map[string]any{"permissions": map[string]any{"deny": deny, "ask": ask}})
	a := []string{"-p", "--verbose",
		"--input-format", "stream-json", "--output-format", "stream-json", "--include-partial-messages",
		"--permission-mode", "manual", "--permission-prompt-tool", "stdio",
		"--setting-sources", "", "--settings", string(settings), "--strict-mcp-config",
		"--mcp-config", tools, "--disallowedTools", off}
	if conversation != "" {
		a = append(a, "--resume", conversation)
	}
	if model != "" {
		a = append(a, "--model="+model)
	}
	if effort != "" {
		a = append(a, "--effort="+effort)
	}
	return a
}

// mostLine is how long the arguments may be together. Windows starts no program with a command
// line of more than 32,767 characters, and the name of the program is in there too.
const mostLine = 30_000

// lineOf is how long a command line is with these arguments, at most.
func lineOf(args []string) (n int) {
	for _, x := range args {
		n += len(x) + strings.Count(x, `"`) + strings.Count(x, `\`) + 3 // a space and two quotes
	}
	return n
}

// fitting gives arguments that a program can start with: if they are too long, what is closed
// goes in a file. Without that file the agent does not hear the patterns for copies.
func fitting(j Job, args []string) []string {
	i := slices.Index(args, "--settings") + 1
	if i == 0 || i == len(args) || lineOf(args) <= mostLine {
		return args
	}
	args = slices.Clone(args)
	err := errors.New("it has no place")
	if j.Rules != "" {
		if err = os.MkdirAll(filepath.Dir(j.Rules), 0o700); err == nil {
			err = store.WriteFile(j.Rules, []byte(args[i]))
		}
	}
	if err == nil {
		args[i] = j.Rules
		return args
	}
	log.Printf("the file with what is closed to an agent could not be made: %v", err)
	j.Copies = nil
	less := claudeArgs(j)
	args[i] = less[slices.Index(less, "--settings")+1]
	return args
}

// claude talks to Claude Code, for accounts of Claude and for own models.
type claude struct {
	r            *run
	model        string
	effort       string
	conversation string
	brief        string           // that it got
	used         *tally           // by this program, up to the last turn; nothing if it is not known
	each         map[string]tally // the same for each model
	greeted      bool
	manual       bool              // it does not summarise by itself
	unsized      bool              // nobody knows how much the model holds
	summary      *wire.Event       // that was just made, until its size is known
	guess        bool              // its text is of a message that does not begin as a summary
	failed       string            // why there is no summary
	end          func()            // what waits for the size
	asked        time.Time         // when it was last asked for the size in this turn
	at           map[string]string // the folder of each command that it is about to run

	shown  map[string]bool // the tools of this turn that the server heard of
	shells map[string]bool // of those, the commands without a result
	behind bool            // something went to the background since the last result

	// Claude Code can be in a turn of its own when it gets a message, before Workmate read
	// that. It takes the message along at the next step of that turn, or begins with it
	// after that turn. Newer ones tell which. The lock of the run is for these.
	sent  string // the name of the last message
	tells bool   // it says when it begins with a message
	began bool   // it did with the last one, or never will
	first bool   // a turn of its own goes before that one
	still bool   // the same, for the next message: the one before it did not go out

	// For messages that join a turn; see join.go. The lock of the run is for these too.
	older   bool   // it does not say when it begins with a message
	now     bool   // it can let go of a step for one
	over    bool   // its turn ended, but it has a message that it did not read, and begins with that
	problem string // of that end
}

// newName gives a message a name of its own, in the form that Claude Code asks for.
func newName() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// inOwn reports whether it is in a turn of its own, and the message still waits.
func (c *claude) inOwn() bool {
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	return c.first && !c.began
}

// alone reports whether it began this turn by itself while a message waited. It can take that along
// halfway, and then what it says is still about both.
func (c *claude) alone() bool {
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	return c.first
}

// ownEnd reports whether what ended is a turn of its own, and the message still waits. An
// answer to a message has no origin, or that of the message.
func (c *claude) ownEnd(l line) bool {
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	if !c.tells || c.began || c.sent == "" || len(l.Origin) == 0 || string(l.Origin) == "null" {
		return false
	}
	var by struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(l.Origin, &by); by.Kind == "human" {
		return false
	}
	c.first = false
	c.r.aside(c.r.forget)
	return true
}

// show tells of a tool, once. That comes before the tool may do anything, so
// that after a crash nobody takes it for a step that never began. Outer is the
// step that began the helper that uses it.
func (c *claude) show(id, name string, input json.RawMessage, outer string, emit func(wire.Event)) {
	if id == "" || c.shown[id] {
		return
	}
	if c.shown == nil {
		c.shown = map[string]bool{}
	}
	c.shown[id] = true
	if name == "Bash" || name == "PowerShell" {
		if c.shells == nil {
			c.shells = map[string]bool{}
		}
		c.shells[id] = true
	}
	var in struct {
		Behind  bool   `json:"run_in_background"`
		Command string `json:"command"`
	}
	json.Unmarshal(input, &in)
	// Workmate lets nobody run a subagent in the background; see waited.
	emit(wire.Event{Kind: wire.Tool, ID: id, Parent: outer, Tool: name, Text: c.r.saidOf(strings.TrimPrefix(name, "mcp__workmate__"), input), Detail: cut(pretty(input), maxOutput), Behind: in.Behind && name != subagentTool || name == "Monitor" || lingers(in.Command, name == "PowerShell"), Alone: c.alone()})
}

// where is the hook that comes before each tool. It tells in which folder a command
// will run: a cd stays for the next command, and the question about a command does
// not say it. For an update it is the place to wait, so it gets the time for that.
const (
	where     = "where"
	whereTime = 2 * 60 * 60 // seconds
)

// wake greets it, once.
func (c *claude) wake() error {
	if c.greeted {
		return nil
	}
	c.greeted, c.brief = true, c.r.brief()
	hooks := map[string]any{"PreToolUse": []any{map[string]any{"matcher": "", "hookCallbackIds": []string{where}, "timeout": whereTime}}}
	if c.r.host.GiveBack != nil {
		hooks["SessionStart"] = []any{map[string]any{"matcher": "compact", "hookCallbackIds": []string{afterSummary}, "timeout": hookTime}}
	}
	return c.control(map[string]any{"subtype": "initialize", "sdkMcpServers": []string{"workmate"}, "appendSystemPrompt": c.brief, "hooks": hooks})
}

func (c *claude) begin(t turn) error {
	if err := c.wake(); err != nil {
		return err
	}
	if t.model != "" && t.model != c.model {
		if err := c.control(map[string]any{"subtype": "set_model", "model": t.model}); err != nil {
			return err
		}
		c.model = t.model
	}
	if t.effort != c.effort {
		var level any // nothing gives the choice back to the model
		if t.effort != "" {
			level = t.effort
		}
		if err := c.control(map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{"effortLevel": level}}); err != nil {
			return err
		}
		c.effort = t.effort
	}
	if t.room.Manual != c.manual {
		if err := c.control(map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{"autoCompactEnabled": !t.room.Manual}}); err != nil {
			return err
		}
		c.manual = t.room.Manual
	}
	c.asked = time.Now()
	text := t.text
	if t.compact {
		text = strings.TrimSpace("/compact " + strings.Join(strings.Fields(t.text), " "))
	}
	c.sent, c.began, c.first, c.still = newName(), false, c.still, false
	return c.r.sendTurn(c.message(c.sent, text))
}

func (c *claude) control(request map[string]any) error {
	return c.r.sendLocked(map[string]any{"type": "control_request", "request_id": fmt.Sprint(request["subtype"], stamp()), "request": request})
}

var stamped atomic.Int64

// stamp is the time, but never the same one twice: some clocks stand still for
// longer than it takes to send two requests, and each needs a name of its own.
func stamp() int64 {
	for {
		last := stamped.Load()
		if now := max(time.Now().UnixNano(), last+1); stamped.CompareAndSwap(last, now) {
			return now
		}
	}
}

func (c *claude) interrupt() error {
	if c.r.callsOff() {
		return nil
	}
	if c.first && !c.began { // else it begins with the message once its own turn is stopped
		if err := c.control(map[string]any{"subtype": "cancel_async_message", "message_uuid": c.sent}); err != nil {
			return err
		}
	}
	if c.r.host.joins() {
		for _, x := range c.r.joined { // also in one that does not know the next word
			if x.call == "" {
				c.unjoin(x)
			}
		}
		return c.control(map[string]any{"subtype": "interrupt", "cancel_queued": true})
	}
	return c.control(map[string]any{"subtype": "interrupt"})
}

func (c *claude) answer(id string, input json.RawMessage, ok bool) error {
	return c.reply(id, input, ok, "Refused by the user.")
}

func (c *claude) leave(id string, _ json.RawMessage, _ string) error {
	return c.reply(id, nil, false, wire.NobodyText)
}

func (c *claude) reply(id string, input json.RawMessage, ok bool, why string) error {
	resp := map[string]any{"behavior": "deny", "message": why}
	if ok {
		resp = map[string]any{"behavior": "allow", "updatedInput": input}
	}
	return c.r.sendLocked(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": id, "response": resp}})
}

type line struct {
	raw []byte // all of it, as it came

	Type      string  `json:"type"`
	Subtype   string  `json:"subtype"`
	SessionID string  `json:"session_id"`
	Parent    *string `json:"parent_tool_use_id"`
	RequestID string  `json:"request_id"`
	IsError   bool    `json:"is_error"`
	Result    string  `json:"result"`
	Errors    []string
	Outcome   json.RawMessage `json:"tool_use_result"`
	Kept      json.RawMessage `json:"tool_result_meta"` // why a tool did not run
	Behind    json.RawMessage `json:"is_backgrounded"`
	Tasks     json.RawMessage `json:"tasks"`
	Synthetic bool            `json:"isSynthetic"` // a message that Claude Code wrote itself
	Status    string          `json:"status"`
	Origin    json.RawMessage `json:"origin"` // of a result: what began that turn, if no message did
	About     string          `json:"command_uuid"`
	State     string          `json:"state"` // of the message with that name
	Can       []string        `json:"capabilities"`

	CompactResult string `json:"compact_result"`
	CompactError  string `json:"compact_error"`
	Compact       struct {
		Trigger string `json:"trigger"`
		Before  int    `json:"pre_tokens"`
	} `json:"compact_metadata"`
	Response struct {
		Subtype  string          `json:"subtype"`
		ID       string          `json:"request_id"`
		Response json.RawMessage `json:"response"`
	} `json:"response"`
	Message struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Request struct {
		Subtype string          `json:"subtype"`
		Tool    string          `json:"tool_name"`
		ToolID  string          `json:"tool_use_id"`
		Helper  string          `json:"agent_id"` // that asks, if it is not the agent itself
		Hook    string          `json:"callback_id"`
		Input   json.RawMessage `json:"input"`
		Message json.RawMessage `json:"message"`
	} `json:"request"`
	Event struct {
		Type    string `json:"type"`
		Message struct {
			Model string `json:"model"`
		} `json:"message"`
		Delta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
	} `json:"event"`
}

// numbers is what a line holds for the measurements. It is read apart: if one
// of these ever changes, only the measurement is lost and not the line.
type numbers struct {
	Version string `json:"claude_code_version"`
	Model   string `json:"model"`
	Fault   string `json:"error"`
	Code    int    `json:"error_status"`
	Delay   int64  `json:"retry_delay_ms"`
	Usage   struct {
		In    int `json:"input_tokens"`
		New   int `json:"cache_creation_input_tokens"`
		Cache int `json:"cache_read_input_tokens"`
		Out   int `json:"output_tokens"`
	} `json:"usage"`
	Models map[string]tally `json:"modelUsage"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func (c *claude) handle(raw []byte, emit func(wire.Event)) {
	r := c.r
	var l line
	if json.Unmarshal(raw, &l) != nil {
		return
	}
	l.raw = raw
	if l.SessionID != "" && l.SessionID != c.conversation && l.Type != "result" {
		c.conversation = l.SessionID
		emit(wire.Event{Kind: wire.Agent, ID: l.SessionID, Account: r.account.ID})
	}
	if l.Type != "control_response" { // that is an answer to Workmate, also of an agent whose model says nothing
		r.gauge.life()
	}
	sub := l.Parent != nil && *l.Parent != ""
	if !sub && r.otherwise(cmp.Or(l.Event.Message.Model, l.Message.Model)) {
		return
	}
	if c.guess && !sub && (l.Type == "stream_event" || l.Type == "assistant") { // the turn goes on, so no other summary comes
		c.guess = false
		c.measure()
	}
	switch l.Type {
	case "stream_event":
		switch l.Event.Type {
		case "message_start":
			r.gauge.spent(0, 0, 0, 1)
		case "content_block_delta": // also of its thinking
			r.gauge.sign()
		}
		if !sub && l.Event.Type == "content_block_delta" && l.Event.Delta.Type == "text_delta" {
			emit(wire.Event{Kind: wire.Delta, Text: l.Event.Delta.Text})
		}
	case "assistant":
		if !sub {
			r.gauge.who(l.Message.Model, "")
		}
		for _, b := range blocks(l.Message.Content) {
			switch {
			case b.Type == "text" && !sub && strings.TrimSpace(b.Text) != "":
				if r.summarises() && !c.inOwn() { // these are words of Claude Code, about the summary
					if inner(c.failed) && !inner(b.Text) {
						c.failed = b.Text
					}
					continue
				}
				emit(wire.Event{Kind: wire.Text, Text: b.Text, Alone: c.alone()})
			case b.Type == "tool_use":
				outer := ""
				if sub {
					outer = r.outer("", *l.Parent)
				}
				c.show(b.ID, b.Name, b.Input, outer, emit)
				if sub {
					r.mu.Lock()
					if x := r.pause.steps[b.ID]; x != nil {
						x.parent = *l.Parent
					}
					r.mu.Unlock()
				}
			}
		}
	case "system":
		if l.Subtype == "init" && c.greeted {
			r.mu.Lock()
			c.first = c.tells && !c.began && c.sent != ""
			r.mu.Unlock()
			r.itself()
			c.greets(l)
		}
		c.tasks(l.Subtype, raw, emit)
		// Claude Code can put any tool in the background by itself.
		c.behind = c.behind || l.Subtype == "task_started" && string(l.Behind) == "true" || l.Subtype == "background_tasks_changed" && len(l.Tasks) > len("[]")
		c.system(l, raw, emit)
	case "command_lifecycle":
		c.lives(l, emit)
	case "control_response":
		c.late(l)
		c.usage(l, emit)
		c.heard(l)
	case "user":
		// Another message of Claude Code itself can come before that with the summary.
		// It only counts if none comes that begins as one.
		if l.Synthetic && !sub && c.summary != nil && (c.summary.Text == "" || c.guess) {
			if text, sure := summaryText(l.Message.Content); text != "" && (sure || !c.guess) {
				if c.summary.Text, c.guess = text, !sure; sure {
					c.measure()
				}
				return
			}
		}
		if !sub && (c.summary == nil || !l.Synthetic) {
			c.measureNowAndThen()
		}
		for _, b := range blocks(l.Message.Content) {
			if b.Type == "tool_result" {
				text := plain(b.Content)
				emit(wire.Event{Kind: wire.Result, ID: b.ToolUseID, OK: !b.IsError, Text: cut(text, maxOutput),
					Behind: c.behind || !finished(c.shells[b.ToolUseID], b.IsError, text, l.Outcome, l.Kept)})
				c.behind = false
				delete(c.shells, b.ToolUseID)
			}
		}
	case "control_request":
		c.ask(l, emit)
	case "control_cancel_request":
		r.withdraw(l.RequestID, emit)
	case "result":
		c.forgets()
		c.count(raw)
		if c.ownEnd(l) {
			c.failed = ""
			c.measure()
			return
		}
		problem := ""
		if l.IsError && !c.letsGo() {
			problem = wire.Problem(l.Result)
			if problem == "" {
				if r.host.Private { // broken would write those down
					l.Errors = slices.DeleteFunc(l.Errors, func(e string) bool { return strings.HasPrefix(e, forItself) })
				}
				problem = broken(l.Subtype, l.Errors)
			}
		}
		if c.goesOn(problem) {
			c.failed = ""
			c.measure()
			return
		}
		c.ended(problem, emit)
	}
}

const brokeOff = wire.BrokeOff

const forItself = "[ede_diagnostic]"

// broken says why a turn broke off, in words for a person. What Claude Code notes
// there for itself only goes to the log.
func broken(how string, errs []string) string {
	said := []string{}
	for _, e := range errs {
		if strings.HasPrefix(e, forItself) {
			log.Printf("a turn of Claude Code broke off: %s: %s", how, e)
		} else if strings.TrimSpace(e) != "" {
			said = append(said, e)
		}
	}
	return cmp.Or(strings.Join(said, "\n"), brokeOff)
}

// tally is what one model used, since the conversation began.
type tally struct {
	In    int `json:"inputTokens"`
	New   int `json:"cacheCreationInputTokens"`
	Cache int `json:"cacheReadInputTokens"`
	Out   int `json:"outputTokens"`

	Name string `json:"canonicalModel"` // only of a model that worked since the program started, and not of one that it remembers
}

// count adds the tokens of a turn. Claude Code counts those of its helpers
// only in the total of the whole conversation. After a restart the total before
// it is not known, so that one turn is without its helpers.
func (c *claude) count(raw []byte) {
	var l numbers
	json.Unmarshal(raw, &l)
	var all tally
	for _, m := range l.Models {
		all.In, all.New, all.Cache, all.Out = all.In+m.In, all.New+m.New, all.Cache+m.Cache, all.Out+m.Out
	}
	u := l.Usage
	turn := tally{In: u.In, New: u.New, Cache: u.Cache, Out: u.Out}
	if was := c.used; was != nil && all.In >= was.In && all.New >= was.New && all.Cache >= was.Cache && all.Out >= was.Out {
		turn = tally{In: all.In - was.In, New: all.New - was.New, Cache: all.Cache - was.Cache, Out: all.Out - was.Out}
	}
	c.used = &all
	if c.r.only {
		c.r.gauge.others(c.others(l.Models))
	}
	if l.Models != nil {
		c.each = l.Models
	}
	c.r.gauge.spent(turn.In+turn.New+turn.Cache, turn.Cache, turn.Out, 0)
}

func (c *claude) ask(l line, emit func(wire.Event)) {
	r := c.r
	if l.Request.Subtype == "mcp_message" {
		c.tool(l)
		return
	}
	if l.Request.Subtype == "hook_callback" {
		c.hook(l, emit)
		return
	}
	if l.Request.Subtype != "can_use_tool" {
		r.send(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": l.RequestID, "error": "not supported"}})
		return
	}
	outer := r.outer(l.Request.Helper, "")
	c.show(l.Request.ToolID, l.Request.Tool, l.Request.Input, outer, emit)
	r.of(l.Request.ToolID, l.Request.Helper)
	if l.Request.Tool == subagentTool {
		if r.hold(l.RequestID, l.Request.ToolID, l.raw) {
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		c.reply(l.RequestID, waited(l.Request.Input), true, "")
		return
	}
	detail := pretty(l.Request.Input)
	shown := []string{l.Request.Tool, exactly(l.Request.Tool, l.Request.Input)}
	may, why := wire.Yes, ""
	var kinds []string
	var after Afterwards
	var about *Action
	if !strings.HasPrefix(l.Request.Tool, ownTools) { // those ask by themselves
		act := action(l.Request.Tool, l.Request.Input, r.folder)
		act.Conversation = c.conversation
		act.Now = c.at[l.Request.ToolID]
		if act.Now != "" && act.Now != r.folder {
			detail += "\nfolder: " + act.Now
		}
		shown = append(shown, act.Now)
		if may = r.decide(act); may == wire.Asks {
			kinds, why = r.kinds(act), r.why(act)
			after, about = r.after(act)
		} else if may == wire.No && act.What == wire.Run {
			why = r.why(act)
		}
		if r.box == nil {
			for _, p := range act.Paths { // a link looks like something in the folder
				if real := r.real(p); real != "" && real != p {
					detail += "\nthis is really: " + real
					shown = append(shown, real)
				}
			}
		}
	}
	if may != wire.No && r.hold(l.RequestID, l.Request.ToolID, l.raw) {
		return // also a question: whether it may is looked at once more
	}
	delete(c.at, l.Request.ToolID)
	hash, alone := r.same(append(shown, why)...), c.alone()
	r.mu.Lock()
	defer r.mu.Unlock()
	ev := wire.Event{Kind: wire.Ask, ID: l.RequestID, Parent: outer, Tool: l.Request.Tool, Text: r.subject(l.Request.Input), Detail: detail, Kinds: kinds, Why: why, Alone: alone}
	q := question{raw: l.Request.Input, kinds: kinds, step: l.Request.ToolID, hash: hash, act: about, after: after, ev: ev}
	if may == wire.Asks {
		if got, ok := r.answered(hash); ok {
			if !got.OK {
				r.mark(l.Request.ToolID, stepShown)
			}
			r.settle(l.RequestID, q, got)
			return
		}
	}
	if may != wire.Yes {
		r.mark(l.Request.ToolID, stepShown)
	}
	if may != wire.Asks {
		r.gauge.decided(may)
		no := refusal(l.Request.Tool)
		if why != "" {
			no += " " + why + "."
		}
		c.reply(l.RequestID, l.Request.Input, may == wire.Yes, no)
		return
	}
	if len(detail) > maxInput {
		// What is approved must be shown in full, so this cannot be asked.
		c.reply(l.RequestID, nil, false, "The input is too long to show for approval. Use smaller steps.")
		return
	}
	r.mark(l.Request.ToolID, stepAsked)
	r.asks[l.RequestID] = q
	r.asksChanged()
	emit(ev)
}

const subagentTool = "Agent"

// waited lets Claude wait for a subagent. By itself it lets most of them go on
// after its turn. The session would look finished then, and Workmate stops an
// agent that has nothing to do. What the subagent does is asked apart.
func waited(input json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(input, &m) != nil || m == nil {
		return input
	}
	m["run_in_background"] = json.RawMessage("false")
	b, _ := json.Marshal(m)
	return b
}

// refusal is what an agent hears when the rights say no.
func refusal(tool string) string {
	switch tool {
	case "Read", "Glob", "Grep":
		return wire.NotReadable + ". If the task needs it, ask the user with read_outside."
	}
	return "This is " + wire.NotAllowed + "."
}

// action translates a tool of Claude Code.
func action(tool string, input json.RawMessage, folder string) Action {
	var in struct {
		File     string `json:"file_path"`
		Notebook string `json:"notebook_path"`
		Path     string `json:"path"`
		Pattern  string `json:"pattern"`
		Command  string `json:"command"`
		URL      string `json:"url"`
	}
	json.Unmarshal(input, &in)
	switch tool {
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		return Action{What: wire.Write, Paths: []string{in.File + in.Notebook}}
	case "Bash", "PowerShell", "Monitor":
		return Action{What: wire.Run, Command: in.Command, Power: tool == "PowerShell"}
	case "WebFetch", "WebSearch":
		return Action{What: wire.Net, URL: in.URL}
	case "Read":
		return Action{What: tool, Paths: []string{in.File}}
	case "Glob", "Grep":
		if !filepath.IsAbs(in.Path) {
			in.Path = filepath.Join(folder, in.Path)
		}
		if tool == "Glob" && (strings.Contains(in.Pattern, "..") || filepath.IsAbs(in.Pattern) || strings.HasPrefix(in.Pattern, "/") || strings.HasPrefix(in.Pattern, "~")) {
			return Action{What: tool, Far: reaches(in.Path, in.Pattern)} // it can point elsewhere
		}
		return Action{What: tool, Paths: []string{in.Path}}
	}
	return Action{What: tool}
}

// reaches gives the folder in which a pattern looks, or nothing if that cannot
// be told.
func reaches(dir, pattern string) string {
	i := strings.IndexAny(pattern, "*?[{")
	if i < 0 {
		i = len(pattern)
	}
	at := pattern[:strings.LastIndexAny(pattern[:i], `/\\`)+1]
	if strings.HasPrefix(pattern, "~") || strings.Contains(pattern[len(at):], "..") {
		return ""
	}
	if !filepath.IsAbs(at) {
		if strings.HasPrefix(at, "/") || strings.HasPrefix(at, `\`) { // on Windows: of some disk
			return ""
		}
		at = filepath.Join(dir, at)
	}
	return filepath.Clean(at)
}

// tool answers as the MCP server with the tools of Workmate. The messages go
// through Claude Code itself, so that needs no port and no other program.
func (c *claude) tool(l line) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Version string          `json:"protocolVersion"`
			Name    string          `json:"name"`
			Input   json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	json.Unmarshal(l.Request.Message, &m)
	if len(m.ID) == 0 {
		m.ID = json.RawMessage("0")
	}
	answer := func(result any) any {
		return map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": l.RequestID,
			"response": map[string]any{"mcp_response": map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result}}}}
	}
	reply := func(result any) { c.r.send(answer(result)) }
	switch m.Method {
	case "initialize":
		reply(map[string]any{"protocolVersion": m.Params.Version, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "workmate", "version": "1"}})
	case "tools/list":
		list := []any{}
		for _, t := range c.r.tools {
			tool := map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.Input}
			if t.Always {
				tool["_meta"] = map[string]any{"anthropic/alwaysLoad": true}
			}
			list = append(list, tool)
		}
		reply(map[string]any{"tools": list})
	case "tools/call":
		c.r.carry(later{l.RequestID, l.raw}, m.Params.Name, m.Params.Input, func(got Reply) any {
			content := []any{map[string]any{"type": "text", "text": got.Text}}
			if len(got.Image) > 0 {
				content = append(content, map[string]any{"type": "image", "mimeType": "image/jpeg", "data": got.Image})
			}
			return answer(map[string]any{"isError": !got.OK, "content": content})
		})
	default:
		reply(map[string]any{})
	}
}

// saidOf is subject, unless the tool has words of its own.
func (r *run) saidOf(tool string, input json.RawMessage) string {
	if i := slices.IndexFunc(r.tools, func(t Tool) bool { return t.Name == tool && t.Say != nil }); i >= 0 {
		return cut(r.tools[i].Say(input), 300)
	}
	return r.subject(input)
}

// subject says in a few words what a tool works on.
func (r *run) subject(input json.RawMessage) string {
	var m map[string]any
	json.Unmarshal(input, &m)
	for _, k := range []string{"command", "file_path", "notebook_path", "path", "pattern", "url", "query", "description"} {
		s, ok := m[k].(string)
		if !ok || s == "" {
			continue
		}
		if k != "command" {
			s = r.inFolder(s)
		}
		return cut(s, 300)
	}
	return ""
}

func blocks(raw json.RawMessage) []block {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []block{{Type: "text", Text: s}}
	}
	var b []block
	json.Unmarshal(raw, &b)
	return b
}

func plain(raw json.RawMessage) string {
	var parts []string
	for _, b := range blocks(raw) {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		} else {
			parts = append(parts, "["+b.Type+"]")
		}
	}
	return strings.Join(parts, "\n")
}

// pretty shows the input of a tool: a lone command as it is, else each field.
func pretty(input json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(input, &m) != nil {
		return string(input)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		s, ok := m[k].(string)
		if !ok {
			j, _ := json.Marshal(m[k])
			s = string(j)
		}
		if strings.Contains(s, "\n") {
			s = "\n" + s
		}
		fmt.Fprintf(&b, "%s: %s\n", k, s)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// inFolder shortens a path inside the folder of the session.
func (r *run) inFolder(path string) string {
	if filepath.IsAbs(path) {
		if rel, err := filepath.Rel(r.folder, path); err == nil && filepath.IsLocal(rel) {
			return rel
		}
	}
	return path
}
