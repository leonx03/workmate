package agent

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// args are the walls on Claude Code's side: every action that is not
// plain reading in the folder asks first, and no setting can take that away,
// because settings and MCP servers from files are not loaded.
func claudeArgs(conversation, model, effort string) []string {
	a := []string{"-p", "--verbose",
		"--input-format", "stream-json", "--output-format", "stream-json", "--include-partial-messages",
		"--permission-mode", "manual", "--permission-prompt-tool", "stdio",
		"--setting-sources", "", "--strict-mcp-config",
		"--disallowedTools", "AskUserQuestion,EnterPlanMode,EnterWorktree,CronCreate"}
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

// claude talks to Claude Code, for accounts of Claude and for own models.
type claude struct {
	r            *run
	model        string
	effort       string
	conversation string
}

func (c *claude) begin(t turn) error {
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
	return c.r.sendLocked(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": t.text}})
}

func (c *claude) control(request map[string]any) error {
	return c.r.sendLocked(map[string]any{"type": "control_request", "request_id": fmt.Sprint(request["subtype"], time.Now().UnixNano()), "request": request})
}

func (c *claude) interrupt() error { return c.control(map[string]any{"subtype": "interrupt"}) }

func (c *claude) answer(id string, input json.RawMessage, ok bool) error {
	return c.reply(id, input, ok, "Refused by the user.")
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
	Type      string  `json:"type"`
	Subtype   string  `json:"subtype"`
	SessionID string  `json:"session_id"`
	Parent    *string `json:"parent_tool_use_id"`
	RequestID string  `json:"request_id"`
	IsError   bool    `json:"is_error"`
	Result    string  `json:"result"`
	Errors    []string
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Request struct {
		Subtype string          `json:"subtype"`
		Tool    string          `json:"tool_name"`
		Input   json.RawMessage `json:"input"`
	} `json:"request"`
	Event struct {
		Type  string `json:"type"`
		Delta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
	} `json:"event"`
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
	if l.SessionID != "" && l.SessionID != c.conversation && l.Type != "result" {
		c.conversation = l.SessionID
		emit(wire.Event{Kind: wire.Agent, ID: l.SessionID, Account: r.account.ID})
	}
	sub := l.Parent != nil && *l.Parent != ""
	switch l.Type {
	case "stream_event":
		if !sub && l.Event.Type == "content_block_delta" && l.Event.Delta.Type == "text_delta" {
			emit(wire.Event{Kind: wire.Delta, Text: l.Event.Delta.Text})
		}
	case "assistant":
		for _, b := range blocks(l.Message.Content) {
			switch {
			case b.Type == "text" && !sub && strings.TrimSpace(b.Text) != "":
				emit(wire.Event{Kind: wire.Text, Text: b.Text})
			case b.Type == "tool_use":
				emit(wire.Event{Kind: wire.Tool, ID: b.ID, Tool: b.Name, Text: r.subject(b.Input), Detail: cut(pretty(b.Input), maxOutput)})
			}
		}
	case "user":
		for _, b := range blocks(l.Message.Content) {
			if b.Type == "tool_result" {
				emit(wire.Event{Kind: wire.Result, ID: b.ToolUseID, OK: !b.IsError, Text: cut(plain(b.Content), maxOutput)})
			}
		}
	case "control_request":
		c.ask(l, emit)
	case "control_cancel_request":
		r.withdraw(l.RequestID, emit)
	case "result":
		problem := ""
		if l.IsError {
			problem = l.Result
			if problem == "" {
				problem = strings.Join(append(l.Errors, "ended: "+l.Subtype), "\n")
			}
		}
		r.finish(problem, emit)
	}
}

func (c *claude) ask(l line, emit func(wire.Event)) {
	r := c.r
	if l.Request.Subtype != "can_use_tool" {
		r.send(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": l.RequestID, "error": "not supported"}})
		return
	}
	detail := pretty(l.Request.Input)
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(detail) > maxInput {
		// What is approved must be shown in full, so this cannot be asked.
		c.reply(l.RequestID, nil, false, "The input is too long to show for approval. Use smaller steps.")
		return
	}
	r.asks[l.RequestID] = l.Request.Input
	r.asksChanged()
	emit(wire.Event{Kind: wire.Ask, ID: l.RequestID, Tool: l.Request.Tool, Text: r.subject(l.Request.Input), Detail: detail})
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
