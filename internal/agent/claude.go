// Package agent runs Claude Code and turns what it says into events.
package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

const (
	keepIdle  = 10 * time.Minute // an agent without work stops after this
	maxOutput = 8 << 10          // of a tool result, what is kept
	maxInput  = 256 << 10        // of a tool input; a longer one is refused
)

// Host runs at most one agent per session.
type Host struct {
	Path string   // the claude program; empty means: look for it
	Env  []string // extra environment, for tests
	Emit func(session string, ev wire.Event)

	mu       sync.Mutex
	all      map[string]*run
	signedIn time.Time // when it was last seen to be signed in
}

const closed = "Workmate stopped the agent on this computer"

type run struct {
	host    *Host
	session string
	folder  string
	cmd     *exec.Cmd
	stderr  *tail

	mu    sync.Mutex // guards stdin and the fields below
	stdin io.WriteCloser
	asks  map[string]json.RawMessage // open questions with their exact input
	turns int                        // messages not answered yet
	queue []any                      // of those, the ones that wait for the current turn
	idle  *time.Timer
	began time.Time
	ended string // why Workmate stopped it, if it did
}

// Find returns the path of Claude Code.
func Find() (string, error) {
	if p, err := exec.LookPath("claude"); err == nil {
		return p, nil
	}
	// A program started from the desktop often lacks the shell's path.
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return exec.LookPath(filepath.Join(home, ".local", "bin", name))
}

// Live returns the sessions that are busy.
func (h *Host) Live() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []string{}
	for id, r := range h.all {
		r.mu.Lock()
		if r.turns > 0 {
			out = append(out, id)
		}
		r.mu.Unlock()
	}
	return out
}

func (h *Host) env() []string {
	return append(slices.DeleteFunc(os.Environ(), func(e string) bool {
		return strings.HasPrefix(e, "CLAUDECODE=") || strings.HasPrefix(e, "CLAUDE_CODE_ENTRYPOINT=")
	}), h.Env...)
}

func (h *Host) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	path := h.Path
	if path == "" {
		var err error
		if path, err = Find(); err != nil {
			return nil, err
		}
	}
	c := exec.CommandContext(ctx, path, args...)
	c.Env = h.env()
	ownGroup(c)
	return c, nil
}

// SignedIn asks Claude Code whether it has a sign-in. A yes counts for a
// minute, so that the window can ask often.
func (h *Host) SignedIn(ctx context.Context) bool {
	h.mu.Lock()
	recent := time.Since(h.signedIn) < time.Minute
	h.mu.Unlock()
	if recent {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, err := h.command(ctx, "auth", "status")
	if err != nil || c.Run() != nil {
		return false
	}
	h.mu.Lock()
	h.signedIn = time.Now()
	h.mu.Unlock()
	return true
}

// SignIn lets Claude Code open its own sign-in page in the browser, and waits
// until that is done. Workmate does not see the sign-in itself.
func (h *Host) SignIn(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	c, err := h.command(ctx, "auth", "login")
	if err != nil {
		return err
	}
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("Claude Code did not sign in: %s", cut(strings.TrimSpace(string(out)), 300))
	}
	return nil
}

// args are the walls of 0.1 on Claude Code's side: every action that is not
// plain reading in the folder asks first, and no setting can take that away,
// because settings and MCP servers from files are not loaded.
func args(conversation string) []string {
	a := []string{"-p", "--verbose",
		"--input-format", "stream-json", "--output-format", "stream-json", "--include-partial-messages",
		"--permission-mode", "manual", "--permission-prompt-tool", "stdio",
		"--setting-sources", "", "--strict-mcp-config",
		"--disallowedTools", "AskUserQuestion,EnterPlanMode,EnterWorktree,CronCreate"}
	if conversation != "" {
		a = append(a, "--resume", conversation)
	}
	return a
}

// Send gives a message to the agent of a session and starts it if needed.
func (h *Host) Send(session, folder, conversation, text string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	msg := map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}}
	if r := h.all[session]; r != nil && r.say(msg) == nil {
		return nil
	}
	r, err := h.start(session, folder, conversation)
	if err != nil {
		return err
	}
	if h.all == nil {
		h.all = map[string]*run{}
	}
	h.all[session] = r
	return r.say(msg)
}

func (h *Host) start(session, folder, conversation string) (*run, error) {
	path := h.Path
	if path == "" {
		var err error
		if path, err = Find(); err != nil {
			return nil, errors.New("Claude Code is not installed on this computer")
		}
	}
	r := &run{host: h, session: session, folder: folder, stderr: &tail{}, asks: map[string]json.RawMessage{}}
	r.cmd = exec.Command(path, args(conversation)...)
	r.cmd.Dir = folder
	r.cmd.Env = h.env()
	r.cmd.Stderr = r.stderr
	r.cmd.WaitDelay = 5 * time.Second
	ownGroup(r.cmd)
	stdin, err := r.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := r.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := r.cmd.Start(); err != nil {
		return nil, fmt.Errorf("Claude Code did not start: %w", err)
	}
	r.stdin = stdin
	go r.read(stdout)
	return r, nil
}

// say gives the agent a message, or keeps it until the current turn is over.
// One message at a time means one end per message.
func (r *run) say(msg any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stdin == nil {
		return errStopped
	}
	if r.turns > 0 {
		r.queue = append(r.queue, msg)
		r.turns++
		return nil
	}
	if err := r.sendLocked(msg); err != nil {
		return err
	}
	r.turns, r.began = 1, time.Now()
	if r.idle != nil {
		r.idle.Stop()
	}
	return nil
}

var errStopped = errors.New("the agent stopped")

func (r *run) send(v any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sendLocked(v)
}

func (r *run) sendLocked(v any) error {
	if r.stdin == nil {
		return errStopped
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = r.stdin.Write(append(b, '\n'))
	return err
}

func (h *Host) get(session string) *run {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.all[session]
}

// Answer approves or refuses an open question. It reports whether the
// question was still open.
func (h *Host) Answer(session, id string, ok bool) bool {
	r := h.get(session)
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	input, open := r.asks[id]
	if !open {
		return false
	}
	delete(r.asks, id)
	return r.reply(id, input, ok, "Refused by the user.") == nil
}

func (r *run) reply(id string, input json.RawMessage, ok bool, why string) error {
	resp := map[string]any{"behavior": "deny", "message": why}
	if ok {
		resp = map[string]any{"behavior": "allow", "updatedInput": input}
	}
	return r.sendLocked(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": id, "response": resp}})
}

// Interrupt ends the current turn. The conversation stays.
func (h *Host) Interrupt(session string) {
	if r := h.get(session); r != nil {
		r.send(map[string]any{"type": "control_request", "request_id": "stop-" + r.session + fmt.Sprint(time.Now().UnixNano()),
			"request": map[string]any{"subtype": "interrupt"}})
	}
}

// Close stops all agents and what they started.
func (h *Host) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.all {
		r.mu.Lock()
		r.ended = closed
		r.mu.Unlock()
		killGroup(r.cmd)
	}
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

func (r *run) read(out io.Reader) {
	emit := func(ev wire.Event) { r.host.Emit(r.session, ev) }
	conversation := ""
	in := bufio.NewReaderSize(out, 64<<10)
	for {
		raw, err := in.ReadBytes('\n')
		var l line
		if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &l) == nil {
			if l.SessionID != "" && l.SessionID != conversation && l.Type != "result" {
				conversation = l.SessionID
				emit(wire.Event{Kind: wire.Agent, ID: conversation})
			}
			r.handle(l, emit)
		}
		if err != nil {
			break
		}
	}
	err := r.cmd.Wait()
	r.mu.Lock()
	busy, why := r.turns > 0, r.ended
	r.stdin, r.turns = nil, 0
	r.mu.Unlock()
	r.host.mu.Lock()
	if r.host.all[r.session] == r {
		delete(r.host.all, r.session)
	}
	r.host.mu.Unlock()
	if busy {
		if why == "" {
			why = r.stderr.last()
		}
		if why == "" {
			why = "Claude Code stopped"
			if err != nil {
				why += ": " + err.Error()
			}
		}
		emit(wire.Event{Kind: wire.Stopped, Text: why})
	}
}

func (r *run) handle(l line, emit func(wire.Event)) {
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
		r.ask(l, emit)
	case "control_cancel_request":
		r.mu.Lock()
		_, open := r.asks[l.RequestID]
		delete(r.asks, l.RequestID)
		r.mu.Unlock()
		if open {
			emit(wire.Event{Kind: wire.Answer, ID: l.RequestID, By: "cancelled"})
		}
	case "result":
		r.mu.Lock()
		r.turns = max(r.turns-1, 0)
		took := time.Since(r.began)
		r.began = time.Now()
		clear(r.asks)
		if r.turns == 0 {
			if r.idle != nil {
				r.idle.Stop()
			}
			r.idle = time.AfterFunc(keepIdle, r.rest)
		} else if len(r.queue) > 0 {
			r.sendLocked(r.queue[0]) // if this fails, the agent is gone and read says so
			r.queue = r.queue[1:]
		}
		r.mu.Unlock()
		done := wire.Event{Kind: wire.Done, MS: took.Milliseconds()}
		if l.IsError {
			done.Text = l.Result
			if done.Text == "" {
				done.Text = strings.Join(append(l.Errors, "ended: "+l.Subtype), "\n")
			}
		}
		emit(done)
	}
}

func (r *run) ask(l line, emit func(wire.Event)) {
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
		r.reply(l.RequestID, nil, false, "The input is too long to show for approval. Use smaller steps.")
		return
	}
	r.asks[l.RequestID] = l.Request.Input
	emit(wire.Event{Kind: wire.Ask, ID: l.RequestID, Tool: l.Request.Tool, Text: r.subject(l.Request.Input), Detail: detail})
}

// rest lets an agent without work go. The next message resumes it.
func (r *run) rest() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.turns == 0 && r.stdin != nil {
		r.stdin.Close()
		r.stdin = nil
	}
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
		if filepath.IsAbs(s) && k != "command" {
			if rel, err := filepath.Rel(r.folder, s); err == nil && filepath.IsLocal(rel) {
				s = rel
			}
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

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + fmt.Sprintf("\n… %d more bytes", len(s)-n)
}

// tail remembers the end of what a program writes.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2000 {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-2000:]...)
	}
	return len(p), nil
}

func (t *tail) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(t.buf), ""))
}
