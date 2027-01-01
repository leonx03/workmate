package agent

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// codexArgs keep Codex from trusting a folder by itself. A trusted one can hold
// settings that start programs, and nobody would be asked about those.
func codexArgs(j Job) []string {
	list := []string{}
	for i, f := range []string{j.Folder, j.Linked} {
		if f != "" && (i == 0 || f != j.Folder) { // a name that is there twice makes it stop
			name, _ := json.Marshal(f)
			list = append(list, string(name)+`={trust_level="untrusted"}`)
		}
	}
	// Codex lets the model choose another model for a subagent. It can hide that
	// choice, but then still follows it. So there are no subagents, until it can
	// hold them to the model that a person chose.
	return []string{"-c", "agents.enabled=false", "-c", "features.multi_agent_v2=false",
		"-c", "projects={" + strings.Join(list, ",") + "}", "app-server"}
}

// codexPictures goes with a tool that answers with a picture. The newer models
// of Codex use tools from a script, where all of an answer is one text.
const codexPictures = " Inside a script the answer is one text, and a picture is the last line of it, beginning with data:image/. " +
	"Give that line to image() to see it, and only the text before it to text()."

// codex talks to Codex, through the server it has for other programs.
type codex struct {
	r       *run
	job     Job // until there is a thread; after that only the folder and the model of the run count
	n       int
	calls   map[string]string // what an answer of Codex belongs to
	thread  string
	turn    string
	waiting *turn               // the first message, until there is a thread
	edits   map[string]string   // what a change of files holds, until it is asked
	paths   map[string][]string // and which files
	totals  map[string]int      // tokens that were counted, by thread
	last    wire.Context        // how full the conversation is
	summary *wire.Event         // that is being made
	prefix  string              // makes the numbers of questions unique over restarts
	shown   map[string]bool     // the tools of this turn that the server heard of
	ends    map[string]bool     // the commands that have to end
	woken   bool                // it began without a message
	own     string              // the turn that it was in by itself when the last message came
	asides  []*aside            // what was asked beside the work

	// For messages that join a turn; see join.go. The lock of the run is for these.
	open    string // what the message of this turn is called, until it is in the conversation
	cutting int    // how far a Send now is
	names   bool   // it says which message it reads
	older   bool   // it does not
}

// alone reports whether it began this turn by itself, before the message came.
func (c *codex) alone() bool {
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	return c.own != "" && c.own == c.turn
}

// show tells of a tool, once and before it may do anything.
func (c *codex) show(id, tool, text, detail string, emit func(wire.Event)) {
	if id != "" && !c.shown[id] {
		c.shown[id] = true
		emit(wire.Event{Kind: wire.Tool, ID: id, Tool: tool, Text: cut(text, 300), Detail: cut(detail, maxOutput), Behind: tool == "Command" && lingers(detail, false), Alone: c.alone()})
	}
}

func newCodex(r *run, j Job) *codex {
	return &codex{r: r, job: j, calls: map[string]string{}, edits: map[string]string{}, paths: map[string][]string{}, totals: map[string]int{}, shown: map[string]bool{}, prefix: fmt.Sprintf("codex-%d-", stamp())}
}

type rpc struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params any             `json:"params,omitempty"`
}

func (c *codex) call(method string, params any) error {
	return c.r.sendLocked(c.asks(method, params))
}

func (c *codex) asks(method string, params any) rpc {
	c.n++
	c.calls[fmt.Sprint(c.n)] = method
	return rpc{ID: json.RawMessage(fmt.Sprint(c.n)), Method: method, Params: params}
}

var hello = map[string]any{"clientInfo": map[string]any{"name": "workmate", "title": "Workmate", "version": "0.1"},
	"capabilities": map[string]any{"experimentalApi": true}} // for the tools of Workmate

// where holds the walls on Codex's side: everything asks first, and what is
// approved still runs in the sandbox of Codex, where that needs no setup. The
// account has a folder of its own, so no rules or settings from elsewhere
// count.
func (c *codex) where() map[string]any {
	sandbox := "workspace-write"
	if runtime.GOOS == "windows" || c.job.Box != nil { // the container is the wall there
		sandbox = "danger-full-access"
	}
	m := map[string]any{"cwd": c.job.Folder, "approvalPolicy": "untrusted", "approvalsReviewer": "user", "sandbox": sandbox,
		"config": map[string]any{"web_search": "disabled"}}
	if c.r.host.joins() { // else a message would break off the step that runs
		m["config"] = map[string]any{"web_search": "disabled", "features.instant_interrupt": false}
	}
	if b := c.r.brief(); b != "" {
		m["developerInstructions"] = b
	}
	if c.job.Model != "" {
		m["model"] = c.job.Model
	}
	return m
}

func (c *codex) begin(t turn) error {
	if c.thread == "" {
		first := c.waiting == nil && !c.woken
		c.waiting = &t
		if !first {
			return nil
		}
		return c.call("initialize", hello)
	}
	c.own = c.turn
	if t.compact {
		return c.r.sendTurn(c.asks("thread/compact/start", map[string]any{"threadId": c.thread}))
	}
	return c.r.sendTurn(c.starts(newName(), input(t), t.model, t.effort))
}

func (c *codex) interrupt() error {
	if c.r.callsOff() || c.turn == "" {
		return nil
	}
	return c.call("turn/interrupt", map[string]any{"threadId": c.thread, "turnId": c.turn})
}

func (c *codex) answer(_ string, asked json.RawMessage, ok bool) error {
	decision := "decline"
	if ok {
		decision = "accept"
	}
	return c.r.sendLocked(map[string]any{"id": asked, "result": map[string]any{"decision": decision}})
}

// leave says why in a message of its own, because a refusal has no words here.
func (c *codex) leave(_ string, asked json.RawMessage, about string) error {
	err := c.answer("", asked, false)
	c.missed(about)
	return err
}

type codexLine struct {
	raw []byte // all of it, as it came

	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
	Result struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model  string         `json:"model"`
		Client string         `json:"userAgent"`
		Data   []codexCommand `json:"data"`
		Next   string         `json:"nextCursor"`
	} `json:"result"`
	Params struct {
		Thread    string          `json:"threadId"`
		TurnID    string          `json:"turnId"`
		Again     bool            `json:"willRetry"`
		Fault     json.RawMessage `json:"error"`
		ItemID    string          `json:"itemId"`
		CallID    string          `json:"callId"`
		Request   json.RawMessage `json:"requestId"`
		Delta     string          `json:"delta"`
		Command   string          `json:"command"`
		Cwd       string          `json:"cwd"`
		Reason    string          `json:"reason"`
		Goes      string          `json:"toModel"` // of model/rerouted: another model goes on
		Network   json.RawMessage `json:"networkApprovalContext"`
		Item      codexItem       `json:"item"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
		Usage     codexUsage      `json:"tokenUsage"`
		Turn      struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"turn"`
	} `json:"params"`
}

type codexItem struct {
	Client  string `json:"clientId"` // of a message: what Workmate called it
	Type    string `json:"type"`
	ID      string `json:"id"`
	Text    string `json:"text"`
	Command string `json:"command"`
	Output  string `json:"aggregatedOutput"`
	Exit    *int   `json:"exitCode"`
	Status  string `json:"status"`
	Server  string `json:"server"`
	Tool    string `json:"tool"`
	Changes []struct {
		Path string `json:"path"`
		Kind struct {
			Type string `json:"type"`
			Move string `json:"move_path"`
		} `json:"kind"`
		Diff string `json:"diff"`
	} `json:"changes"`
}

func (c *codex) handle(raw []byte, emit func(wire.Event)) {
	var l codexLine
	if json.Unmarshal(raw, &l) != nil {
		return
	}
	l.raw = raw
	if c.r.otherwise(cmp.Or(l.Result.Model, l.Params.Goes)) {
		return
	}
	if l.Method == "" {
		if err := c.result(l, emit); err != nil {
			c.r.stop(err.Error())
		}
		return
	}
	if c.beside(l) {
		return
	}
	c.r.gauge.life()
	p := l.Params
	main := p.Thread == c.thread // and not that of a helper it started
	switch l.Method {
	case "item/commandExecution/outputDelta":
		if main {
			c.r.wrote(p.ItemID, p.Delta)
		}
	case "item/agentMessage/delta":
		if main {
			emit(wire.Event{Kind: wire.Delta, Text: p.Delta})
		}
	case "error":
		if p.Again {
			c.r.gauge.retry(faultName(p.Fault), 0)
		}
	case "thread/tokenUsage/updated":
		c.count(p.Thread, p.TurnID, p.Usage)
		if main {
			c.usage(p.Usage, emit)
		}
	case "item/started", "item/completed":
		if main && p.Item.Type != "userMessage" {
			c.r.gauge.sign()
		}
		if p.Item.Type == "contextCompaction" {
			if main {
				c.compaction(l.Method == "item/completed", emit)
			}
			return
		}
		done := l.Method == "item/completed"
		c.item(p.Item, done, main, emit)
		if main && c.r.host.joins() {
			c.follows(p.Item, done)
		}
	case "item/commandExecution/requestApproval":
		detail := "command: " + p.Command
		if p.Cwd != "" && p.Cwd != c.r.folder {
			detail += "\nfolder: " + p.Cwd
		}
		if p.Reason != "" {
			detail += "\nreason: " + p.Reason
		}
		if len(p.Network) > 0 && string(p.Network) != "null" {
			detail += "\nnetwork: " + string(p.Network)
		}
		act := Action{What: wire.Run, Command: p.Command, Dir: p.Cwd, Now: p.Cwd}
		if len(p.Network) > 0 && string(p.Network) != "null" {
			act = Action{What: "network"}
		}
		c.show(p.ItemID, "Command", p.Command, p.Command, emit)
		// The reason is what the model calls it, and can differ each time.
		c.ask(l, act, "Command", p.Command, detail, []string{p.Command, p.Cwd, string(p.Network)}, emit)
	case "item/fileChange/requestApproval":
		detail := c.edits[p.ItemID]
		if p.Reason != "" && detail != "" {
			detail = "reason: " + p.Reason + "\n" + detail
		}
		c.ask(l, Action{What: wire.Write, Paths: c.paths[p.ItemID]}, "Edit", "", detail, append([]string{detail}, c.paths[p.ItemID]...), emit)
	case "item/tool/call":
		id := p.CallID
		if id == "" {
			id = c.prefix + string(l.ID)
		}
		c.show(id, ownTools+p.Tool, c.r.saidOf(p.Tool, p.Arguments), pretty(p.Arguments), emit)
		if c.r.hold(c.prefix+string(l.ID), id, l.raw) {
			return
		}
		c.r.carry(later{c.prefix + string(l.ID), l.raw}, p.Tool, p.Arguments, func(got Reply) any {
			emit(wire.Event{Kind: wire.Result, ID: id, OK: got.OK, Text: cut(got.Text, maxOutput)}) // never the picture
			content := []any{map[string]any{"type": "inputText", "text": got.Text}}
			if len(got.Image) > 0 {
				content = append(content, map[string]any{"type": "inputImage", "imageUrl": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(got.Image)})
			}
			return map[string]any{"id": l.ID, "result": map[string]any{"success": got.OK, "contentItems": content}}
		})
	case "serverRequest/resolved":
		c.r.withdraw(c.prefix+string(p.Request), emit)
	case "turn/started":
		if main {
			c.r.itself() // unless a message began it
			c.r.mu.Lock()
			c.turn = p.Turn.ID
			if c.r.halted && c.r.host.joins() { // it could not be told before
				c.interrupt()
			}
			c.r.mu.Unlock()
		}
	case "turn/completed":
		if !main {
			return
		}
		problem := ""
		if p.Turn.Error != nil {
			problem = p.Turn.Error.Message
		} else if p.Turn.Status != "completed" {
			problem = "ended: " + p.Turn.Status
		}
		c.r.mu.Lock()
		c.turn = ""
		c.r.mu.Unlock()
		clear(c.shown)
		clear(c.edits)
		clear(c.paths)
		c.summary = nil
		if goesOn, broke := c.goesOn(p.Turn.Status == "interrupted", emit); goesOn {
			return
		} else if broke {
			problem = ""
		}
		ends := c.endMoved()
		c.ended(problem, emit)
		if ends { // else that was asked with the end of the turn
			c.r.mu.Lock()
			if c.r.turns > 0 {
				c.call(listCommands, map[string]any{"threadId": c.thread})
			}
			c.r.mu.Unlock()
		}
	default:
		if len(l.ID) > 0 {
			c.r.send(map[string]any{"id": l.ID, "error": map[string]any{"code": -32601, "message": "not supported"}})
		}
	}
}

// result takes the answer to a call of ours.
func (c *codex) result(l codexLine, emit func(wire.Event)) error {
	c.r.mu.Lock()
	method := c.calls[string(l.ID)]
	delete(c.calls, string(l.ID))
	if l.Error != nil {
		if method == forkThread || method == askFork {
			c.forked(method, string(l.ID), "")
		}
		switch method {
		case "turn/steer":
			c.steered(string(l.ID))
		case "turn/interrupt":
			c.uncut()
		case "turn/start":
			c.cutting, c.open = cutNone, ""
		case injectItems:
			c.injected(string(l.ID), false)
		}
		c.r.mu.Unlock()
		switch method {
		case "initialize", "thread/start", "thread/resume":
			return errors.New(l.Error.Message)
		case "turn/start", "thread/compact/start":
			c.ended(l.Error.Message, emit)
		}
		return nil
	}
	defer c.r.mu.Unlock()
	switch method {
	case "initialize":
		c.r.sendLocked(rpc{Method: "initialized"})
		_, version, _ := strings.Cut(l.Result.Client, "/")
		version, _, _ = strings.Cut(version, " ")
		c.r.gauge.who("", version)
		if c.job.Conversation == "" {
			m, tools := c.where(), []any{}
			for _, t := range c.r.tools {
				told := t.Description
				if t.Pictures {
					told += codexPictures
				}
				tools = append(tools, map[string]any{"type": "function", "name": t.Name, "description": told, "inputSchema": t.Input})
			}
			if len(tools) > 0 {
				m["dynamicTools"] = tools
			}
			return c.call("thread/start", m)
		}
		m := c.where()
		m["threadId"], m["excludeTurns"] = c.job.Conversation, true
		return c.call("thread/resume", m)
	case listCommands:
		c.endThose(l.Result.Data)
		if l.Result.Next == "" { // else there are more
			c.onlyThose(l.Result.Data)
		}
	case injectItems:
		c.injected(string(l.ID), true)
	case forkThread:
		c.forked(method, string(l.ID), l.Result.Thread.ID)
	case "thread/start", "thread/resume":
		if l.Result.Thread.ID == "" || c.waiting == nil && !c.woken {
			return errors.New("Codex did not start a conversation")
		}
		c.thread, c.job = l.Result.Thread.ID, Job{} // with its key and its files
		c.r.gauge.who(l.Result.Model, "")
		emit(wire.Event{Kind: wire.Agent, ID: c.thread, Account: c.r.account.ID})
		for _, x := range c.asides {
			c.fork(x)
		}
		if c.waiting == nil {
			return nil
		}
		first := *c.waiting
		c.waiting = nil
		return c.begin(first)
	}
	return nil
}

// count adds the tokens of a request, also of the helpers that Codex started.
// What it repeats about an earlier turn does not count.
func (c *codex) count(thread, turn string, u codexUsage) {
	c.r.mu.Lock()
	old := thread == c.thread && turn != c.turn
	c.r.mu.Unlock()
	if !old && u.Total.Tokens != c.totals[thread] {
		c.r.gauge.spent(u.Last.In, u.Last.Cache, u.Last.Out, 1)
	}
	c.totals[thread] = u.Total.Tokens
}

// faultName takes the name of a fault: a word, or the only key of an object
// that may hold the status.
func faultName(fault json.RawMessage) string {
	var f struct {
		Info json.RawMessage `json:"codexErrorInfo"`
	}
	json.Unmarshal(fault, &f)
	raw, name := f.Info, ""
	if json.Unmarshal(raw, &name) == nil && name != "" {
		return name
	}
	var m map[string]struct {
		Code int `json:"httpStatusCode"`
	}
	json.Unmarshal(raw, &m)
	for name, x := range m {
		if x.Code > 0 {
			return fmt.Sprint(x.Code, " ", name)
		}
		return name
	}
	return "unknown"
}

func (c *codex) item(i codexItem, done, main bool, emit func(wire.Event)) {
	tool, text, detail, output := "", "", "", i.Output
	switch i.Type {
	case "agentMessage":
		if done && main && strings.TrimSpace(i.Text) != "" {
			emit(wire.Event{Kind: wire.Text, Text: i.Text, Alone: c.alone()})
		}
		return
	case "commandExecution":
		tool, text, detail = "Command", i.Command, i.Command
	case "fileChange":
		tool = "Edit"
		var b strings.Builder
		var files []string
		for n, ch := range i.Changes {
			if n > 0 {
				text += ", "
			}
			text += c.r.inFolder(ch.Path)
			files = append(files, ch.Path)
			if ch.Kind.Move != "" {
				files = append(files, ch.Kind.Move)
			}
			fmt.Fprintf(&b, "%s %s", ch.Kind.Type, ch.Path)
			if ch.Kind.Move != "" {
				b.WriteString(" to " + ch.Kind.Move)
			}
			b.WriteString("\n" + ch.Diff + "\n")
		}
		detail = strings.TrimSpace(b.String())
		c.edits[i.ID], c.paths[i.ID] = detail, files
	case "mcpToolCall":
		tool, text = i.Server, i.Tool
	default:
		return
	}
	if !done {
		c.show(i.ID, tool, text, detail, emit)
		return
	}
	if output == "" {
		output = i.Status
	}
	emit(wire.Event{Kind: wire.Result, ID: i.ID, OK: i.Status == "completed" && (i.Exit == nil || *i.Exit == 0), Text: cut(output, maxOutput),
		Behind: i.Type == "commandExecution" && i.Exit == nil && i.Status != "declined"}) // without an exit code it may still run
}

func (c *codex) ask(l codexLine, act Action, tool, text, detail string, shown []string, emit func(wire.Event)) {
	may, id, step := c.r.decide(act), l.ID, l.Params.ItemID
	name := c.prefix + string(id)
	if may != wire.No && c.r.hold(name, step, l.raw) {
		return
	}
	var kinds []string
	why := ""
	var after Afterwards
	var about *Action
	if may == wire.Asks {
		kinds, why = c.r.kinds(act), c.r.why(act)
		after, about = c.r.after(act)
	}
	hash, alone := c.r.same(append([]string{tool, why}, shown...)...), c.alone()
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	ev := wire.Event{Kind: wire.Ask, ID: name, Tool: tool, Text: cut(text, 300), Detail: detail, Kinds: kinds, Why: why, Alone: alone}
	q := question{raw: id, kinds: kinds, step: step, hash: hash, act: about, after: after, ev: ev}
	if may == wire.Asks {
		if got, ok := c.r.answered(hash); ok {
			if !got.OK {
				c.r.mark(step, stepShown)
			}
			c.r.settle(name, q, got)
			return
		}
	}
	if may != wire.Yes {
		c.r.mark(step, stepShown)
	}
	if may != wire.Asks {
		c.r.gauge.decided(may)
		c.answer("", id, may == wire.Yes)
		return
	}
	if detail == "" || len(detail) > maxInput {
		// What is approved must be shown in full, so this cannot be asked.
		c.answer("", id, false)
		return
	}
	c.r.mark(step, stepAsked)
	c.r.asks[name] = q
	c.r.asksChanged()
	emit(ev)
}
