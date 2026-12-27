package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// How full a conversation is, and summarising ("compacting") it. The agent
// counts and summarises; Workmate only asks for it.

// Compact lets the agent of a session replace the conversation by a summary. A
// person can say what must stay in it. Codex cannot be told that.
func (h *Host) Compact(j Job, keep string) error {
	if j.Conversation == "" {
		if j.Box != nil {
			j.Box.Close()
		}
		return errors.New("there is no conversation to summarise yet")
	}
	return h.give(j, turn{id: j.Message, text: keep, model: j.Model, effort: j.Effort, room: j.Room, compact: true, since: j.Since})
}

// measured takes the news of how full the conversation is. Small steps in the
// middle of a turn are not worth a line in the session.
func (r *run) measured(now wire.Context, emit func(wire.Event)) {
	r.mu.Lock()
	was := r.context
	step := now.Used - r.told
	r.context = now
	news := r.turns == 0 && now != was || now.Size != was.Size || max(step, -step) >= max(now.Size/100, 500)
	if news {
		r.told = now.Used
	}
	r.mu.Unlock()
	if news {
		emit(wire.Event{Kind: wire.Measured, Context: &now})
	}
}

// weigh starts a summary after a turn, if the conversation passed the limit
// that a person set. Without such a limit the agent chooses its own moment.
func (r *run) weigh() {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, used := r.now, r.context.Used
	// What a summary cannot make smaller must not be summarised again and again.
	if !r.over || t.room.Manual || t.room.Limit <= 0 || used < t.room.Limit || used <= r.low+t.room.Limit/20 || r.stdin == nil {
		return
	}
	r.over, r.low = false, used
	t = turn{model: t.model, effort: t.effort, room: t.room, compact: true, own: true}
	if r.turns > 0 {
		r.queue = slices.Insert(r.queue, 0, t)
		r.turns++
	} else {
		r.startLocked(t)
	}
}

// compacted tells that the summary is there, or why it is not.
func (r *run) compacted(ev wire.Event, emit func(wire.Event)) {
	r.mu.Lock()
	if ev.OK {
		r.low = ev.After
	}
	r.mu.Unlock()
	ev.Kind = wire.Compacted
	emit(ev)
}

// notCompacted tells why there is no summary, in words for a person.
func (r *run) notCompacted(why string, emit func(wire.Event)) {
	r.mu.Lock()
	auto := r.now.own || !r.now.compact
	if r.halted {
		why = "it was stopped"
	}
	r.mu.Unlock()
	why = strings.TrimSpace(withoutMarks(why))
	switch why {
	case "", "too_few_groups":
		why = "there is too little to summarise"
	case "exhausted", "aborted", "media_unstrippable", "error": // names inside Claude Code
		why = "the agent could not make a summary"
	}
	r.compacted(wire.Event{Auto: auto, Text: cut(why, maxOutput)}, emit)
}

// summarises says that this turn only makes a summary.
func (r *run) summarises() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.now.compact
}

// ---- Claude Code ----

// usageAnswer is what Claude Code says about the conversation.
type usageAnswer struct {
	Used int  `json:"totalTokens"`
	Size int  `json:"rawMaxTokens"`
	Stop int  `json:"autoCompactThreshold"`
	Auto bool `json:"isAutoCompactEnabled"`
	Part []struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Tokens int    `json:"tokens"`
	} `json:"categories"`
	Last struct { // of the last answer, as the model counted
		In    int `json:"input_tokens"`
		New   int `json:"cache_creation_input_tokens"`
		Cache int `json:"cache_read_input_tokens"`
		Out   int `json:"output_tokens"`
	} `json:"apiUsage"`
	Messages struct {
		Calls   int `json:"toolCallTokens"`
		Results int `json:"toolResultTokens"`
		Margin  int `json:"unattributedTokens"`
	} `json:"messageBreakdown"`
}

func (u usageAnswer) context() wire.Context {
	// Claude Code leaves the last answer out of its total, while the next
	// message takes it along.
	c := wire.Context{Used: max(u.Used, u.Last.In+u.Last.New+u.Last.Cache+u.Last.Out), Size: u.Size}
	if u.Last.In+u.Last.New+u.Last.Cache == 0 {
		c.Used -= u.Messages.Margin // right after a summary it guesses, and far too high
	}
	if u.Auto {
		c.Stop = u.Stop
	}
	for _, p := range u.Part {
		if p.Kind == "used" && p.ID != "messages" {
			c.Fixed += p.Tokens
		}
	}
	c.Tools = max(0, min(u.Messages.Calls+u.Messages.Results, c.Used-c.Fixed))
	return c
}

const usageRequest = "get_context_usage"

// measure asks how full the conversation is. It costs no tokens.
func (c *claude) measure() {
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	c.control(map[string]any{"subtype": usageRequest})
}

// measureNowAndThen does that in a long turn.
func (c *claude) measureNowAndThen() {
	c.r.mu.Lock()
	due := time.Since(c.asked) > measureEvery
	if due {
		c.asked = time.Now()
	}
	c.r.mu.Unlock()
	if due {
		c.measure()
	}
}

// usage takes the answer to that. What waited for it goes on.
func (c *claude) usage(l line, emit func(wire.Event)) {
	if !strings.HasPrefix(l.Response.ID, usageRequest) {
		return
	}
	var u usageAnswer
	known := json.Unmarshal(l.Response.Response, &u) == nil && u.Used > 0
	now := u.context()
	if c.unsized { // Claude Code then takes it for a very large one
		now.Size, now.Stop = 0, 0
	}
	if ev := c.summary; ev != nil {
		c.summary = nil
		if known {
			ev.After = now.Used
		}
		c.r.compacted(*ev, emit)
	}
	if known {
		c.r.measured(now, emit)
	}
	if end := c.end; end != nil {
		c.end = nil
		end()
	}
	c.r.weigh()
}

// system takes what Claude Code says about a summary while it makes one.
func (c *claude) system(l line, raw []byte, emit func(wire.Event)) {
	switch {
	case l.Subtype == "init":
		var n numbers
		json.Unmarshal(raw, &n)
		c.r.gauge.who(n.Model, n.Version)
	case l.Subtype == "api_retry":
		var n numbers
		json.Unmarshal(raw, &n)
		if n.Code > 0 {
			n.Fault = fmt.Sprint(n.Code, " ", n.Fault)
		}
		c.r.gauge.retry(n.Fault, n.Delay)
	case l.Subtype == "status" && l.Status == "compacting":
		c.failed = ""
		emit(wire.Event{Kind: wire.Compacting})
	case l.Subtype == "status" && l.CompactResult == "failed":
		c.failed = l.CompactError
		if !c.r.summarises() && c.r.gauge.packs() { // else the end of the turn tells it
			c.r.notCompacted(c.failed, emit)
			c.failed = ""
		}
	case l.Subtype == "compact_boundary":
		c.r.mu.Lock()
		before := c.r.context.Used
		own := c.r.now.own
		c.r.mu.Unlock()
		if before == 0 {
			before = l.Compact.Before
		}
		c.summary = &wire.Event{OK: true, Auto: own || l.Compact.Trigger == "auto", Before: before}
	}
}

// What Claude Code itself puts around a summary, for the model. Only at the
// begin of a line: a summary can be about these words too.
var (
	marks = func() (all []*regexp.Regexp) {
		for _, name := range []string{"system-reminder", "tools-used-before-summary", "local-command-stdout", "local-command-caveat", "command-name", "command-message", "command-args", "analysis"} {
			all = append(all, regexp.MustCompile(`(?ms)^[ \t]*<`+name+`>.*?</`+name+`>[ \t]*\n?`))
		}
		return append(all, regexp.MustCompile(`(?m)^<artifact-content-authored-by-others/>\n.*\n?`), regexp.MustCompile(`(?m)^[ \t]*</?summary>[ \t]*$`))
	}()
	afterSummary = regexp.MustCompile(`(?m)^(If you need specific details from before compaction|Recent messages are preserved verbatim|The messages after this summary are the most recent messages|Continue the conversation from where it left off)`)
)

const beforeSummary = "This session is being continued from a previous conversation"

// withoutMarks leaves out the parts of a text that are only for the model.
func withoutMarks(s string) string {
	for _, m := range marks {
		s = m.ReplaceAllString(s, "")
	}
	return s
}

// summaryText takes the summary itself out of the message with which the
// conversation goes on. Notes about files on this computer stay out of it. It
// is empty if the message holds no summary.
func summaryText(raw json.RawMessage) string {
	s := strings.TrimSpace(withoutMarks(plain(raw)))
	if strings.HasPrefix(s, beforeSummary) {
		_, s, _ = strings.Cut(s, "\n")
	}
	s = strings.TrimSpace(s)
	if after, ok := strings.CutPrefix(s, "Summary:\n"); ok {
		s = after
	} else if _, after, ok := strings.Cut(s, "\nSummary:\n"); ok {
		s = after
	}
	if at := afterSummary.FindStringIndex(s); at != nil {
		s = s[:at[0]]
	}
	return cut(strings.TrimSpace(s), maxOutput)
}

// ended takes the end of a turn. One that made a summary waits for the new
// size, so that both are told together.
func (c *claude) ended(problem string, emit func(wire.Event)) {
	r := c.r
	if r.summarises() && c.summary == nil {
		why := c.failed
		if problem != "" {
			why = problem
		}
		r.notCompacted(why, emit)
		problem = ""
	}
	c.failed = ""
	if c.summary != nil {
		c.end = func() { r.finish(problem, emit) }
	} else {
		r.finish(problem, emit)
	}
	c.measure()
}

// ---- Codex ----

// codexUsage is what Codex says about the conversation. The window it names is
// 95 percent of the real one, and it summarises at 90 percent.
type codexUsage struct {
	Last struct {
		Tokens int `json:"totalTokens"`
		In     int `json:"inputTokens"`
		Cache  int `json:"cachedInputTokens"`
		Out    int `json:"outputTokens"`
	} `json:"last"`
	Total struct {
		Tokens int `json:"totalTokens"`
	} `json:"total"`
	Size int `json:"modelContextWindow"`
}

func (u codexUsage) context() wire.Context {
	return wire.Context{Used: u.Last.Tokens, Size: u.Size, Stop: u.Size * 90 / 95}
}

func (c *codex) usage(u codexUsage, emit func(wire.Event)) {
	c.last = u.context()
	if c.summary == nil && c.last.Used > 0 {
		c.r.measured(c.last, emit)
	}
}

// compaction follows Codex while it makes a summary. It does not show the
// summary itself.
func (c *codex) compaction(done bool, emit func(wire.Event)) {
	c.r.mu.Lock()
	person := c.r.now.compact && !c.r.now.own
	before := c.r.context.Used
	c.r.mu.Unlock()
	if !done {
		c.summary = &wire.Event{OK: true, Auto: !person, Before: before}
		emit(wire.Event{Kind: wire.Compacting})
	} else if ev := c.summary; ev != nil {
		c.summary = nil
		ev.After = c.last.Used
		c.r.compacted(*ev, emit)
		c.r.measured(c.last, emit)
	}
}

// ended takes the end of a turn of Codex.
func (c *codex) ended(problem string, emit func(wire.Event)) {
	if problem != "" && c.r.summarises() {
		c.r.notCompacted(problem, emit)
		problem = ""
	}
	c.r.finish(problem, emit)
	c.r.weigh()
}
