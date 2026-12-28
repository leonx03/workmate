package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// packed gives the events of a summary, and of what looks like said by the agent.
func (x *held) packed() (out []wire.Event) {
	for _, ev := range x.events {
		if ev.Kind == wire.Compacting || ev.Kind == wire.Compacted || ev.Kind == wire.Text || ev.Kind == wire.Done {
			out = append(out, ev)
		}
	}
	return out
}

const (
	packing  = `{"type":"system","subtype":"status","status":"compacting"}`
	boundary = `{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"auto","pre_tokens":9000}}`
	sized    = `{"type":"control_response","response":{"subtype":"success","request_id":"get_context_usage1","response":{"totalTokens":2000,"rawMaxTokens":200000}}}`
)

func synthetic(text string) string {
	b, _ := json.Marshal(text)
	return fmt.Sprintf(`{"type":"user","isSynthetic":true,"message":{"role":"user","content":%s}}`, b)
}

func TestOnlyTheSummaryItself(t *testing.T) {
	const intro = "This session is being continued from a previous conversation that ran out of context. The summary below covers the earlier portion of the conversation.\n\n"
	const files = "\n\nIf you need specific details from before compaction (like exact code snippets), read the full transcript at: /made/up/talk.jsonl"
	for name, c := range map[string]struct{ in, want string }{
		"as it comes":         {intro + "Summary:\n1. A file.\n\n2. A test." + files, "1. A file.\n\n2. A test."},
		"without its name":    {intro + "1. A file." + files, "1. A file."},
		"with a marker":       {intro + "<system-reminder>\n<tools-used-before-summary>Bash</tools-used-before-summary>\n</system-reminder>\nSummary:\nA file.", "A file."},
		"with a bare marker":  {intro + "<tools-used-before-summary>Bash</tools-used-before-summary>\nSummary:\nA file.", "A file."},
		"told to go on":       {intro + "Summary:\nA file.\nContinue the conversation from where it left off without asking.", "A file."},
		"what stays":          {intro + "Summary:\nA file.\n\nRecent messages are preserved verbatim.", "A file."},
		"a reminder after it": {intro + "Summary:\nA file.\n<system-reminder>\nnot for a person\n</system-reminder>", "A file."},
		"about these words":   {intro + "Summary:\nThe page shows <system-reminder> in a line.", "The page shows <system-reminder> in a line."},
		"marks in the summary": {intro + "Summary:\n1. One.\n```\n<system-reminder>\n```\n2. Two.\n3. Three.\n```\n</system-reminder>\n```\n4. Four.\n<system-reminder>\nnot for a person\n</system-reminder>" + files + "\n<system-reminder>x</system-reminder>",
			"1. One.\n```\n<system-reminder>\n```\n2. Two.\n3. Three.\n```\n</system-reminder>\n```\n4. Four."},
		"its words in the summary": {intro + "Summary:\n1. The button says:\nContinue the conversation from where it left off\n2. Two." + files + "\n\nRecent messages are preserved verbatim.\nContinue the conversation from where it left off without asking.",
			"1. The button says:\nContinue the conversation from where it left off\n2. Two."},
		"the note in the summary":   {intro + "Summary:\n1. The text is:\nIf you need specific details from before compaction, ask.\n2. Two." + files, "1. The text is:\nIf you need specific details from before compaction, ask.\n2. Two."},
		"all of it at the end":      {intro + "<summary>\nA file.\n</summary>\n\nRecent messages are preserved verbatim.\n<system-reminder>\n<command-name>x</command-name>\n</system-reminder>\nContinue the conversation from where it left off without asking.", "A file."},
		"a mark after its name":     {intro + "Summary:\n<analysis>\nThinking.\n</analysis>\n<summary>\nA file.\n</summary>" + files, "A file."},
		"a mark after a later name": {intro + "A word.\nSummary:\n<analysis>Thinking.</analysis>\nA file.", "A file."},
		"only the program":          {"<local-command-stdout>Compacted</local-command-stdout>", ""},
		"only the first words":      {strings.TrimSpace(intro), ""},
	} {
		raw, _ := json.Marshal(c.in)
		if got, sure := summaryText(raw); got != c.want || sure == (name == "only the program") {
			t.Errorf("%s: %q, want %q (%v)", name, got, c.want, sure)
		}
	}
	raw, _ := json.Marshal(intro + "Summary:\n" + strings.Repeat("a", 3*maxOutput))
	if got, _ := summaryText(raw); len(got) > maxOutput+50 {
		t.Errorf("a long one keeps %d bytes", len(got))
	}
}

func TestASummaryInTheMiddleOfATurn(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.says(packing, boundary, synthetic("<local-command-stdout>Compacted</local-command-stdout>"), synthetic("This session is being continued from a previous conversation.\n\nSummary:\nA file."), sized)
	got := x.packed()
	if len(got) != 2 || got[1].Kind != wire.Compacted || !got[1].OK || !got[1].Auto || got[1].Text != "A file." || got[1].After != 2000 {
		t.Errorf("%+v", got)
	}
}

// Claude Code can write another message before the one with the summary.
func TestAnotherMessageBeforeTheSummary(t *testing.T) {
	const other, real = "What follows are the earlier messages of the user.", "This session is being continued from a previous conversation.\n\nSummary:\nA file."
	const goes = `{"type":"assistant","message":{"content":[{"type":"text","text":"I go on."}]}}`
	const end = `{"type":"result","subtype":"success"}`
	for name, c := range map[string]struct {
		lines []string
		want  string
	}{
		"before it":           {[]string{synthetic(other), synthetic(real), sized, goes}, "A file."},
		"and nothing else":    {[]string{synthetic(other), goes, sized}, other},
		"at the end":          {[]string{synthetic(other), end, sized}, other},
		"two that are not it": {[]string{synthetic(other), synthetic("And one more."), goes, sized}, other},
	} {
		x := newHeld(t, wire.Claude, wire.Yes)
		x.r.gauge.begin(0, 0, false)
		x.says(packing, boundary)
		x.answered()
		for i, line := range c.lines {
			x.says(line)
			if line == sized && !strings.Contains(x.answered(), usageRequest) {
				t.Errorf("%s: nobody asked for the size before line %d", name, i)
			}
		}
		n := 0
		for _, ev := range x.packed() {
			if ev.Kind == wire.Compacted {
				if n++; !ev.OK || ev.Text != c.want || ev.After != 2000 {
					t.Errorf("%s: %+v", name, ev)
				}
			}
		}
		if n != 1 {
			t.Errorf("%s: told %d times", name, n)
		}
	}
}

func TestWhyThereIsNoSummary(t *testing.T) {
	failed := func(why string) string {
		return fmt.Sprintf(`{"type":"system","subtype":"status","status":null,"compact_result":"failed","compact_error":%q}`, why)
	}
	const end = `{"type":"result","subtype":"success"}`
	for name, c := range map[string]struct {
		asked, halted bool
		lines         []string
		want          string
	}{
		"in a turn":           {lines: []string{packing, failed("API Error: 529")}, want: "API Error: 529"},
		"a name of the agent": {lines: []string{packing, failed("exhausted")}, want: "the agent could not make a summary"},
		"too little":          {asked: true, lines: []string{packing, failed("too_few_groups"), end}, want: "there is too little to summarise"},
		"in words of the program": {asked: true, lines: []string{
			`{"type":"assistant","message":{"content":[{"type":"text","text":"Not enough messages to compact."}]}}`, end}, want: "Not enough messages to compact."},
		"a name, and then words": {asked: true, lines: []string{packing, failed("error"),
			`{"type":"assistant","message":{"content":[{"type":"text","text":"API Error: 529 Overloaded"}]}}`, end}, want: "API Error: 529 Overloaded"},
		"words, and then a name": {asked: true, lines: []string{packing,
			`{"type":"assistant","message":{"content":[{"type":"text","text":"API Error: 529 Overloaded"}]}}`, failed("error"), end}, want: "API Error: 529 Overloaded"},
		"stopped": {asked: true, halted: true, lines: []string{packing, `{"type":"result","subtype":"error_during_execution","is_error":true}`}, want: "it was stopped"},
	} {
		x := newHeld(t, wire.Claude, wire.Yes)
		x.r.gauge.begin(0, 0, false)
		x.r.now.compact, x.r.halted = c.asked, c.halted
		x.says(c.lines...)
		n := 0
		for _, ev := range x.packed() {
			switch ev.Kind {
			case wire.Compacted:
				if n++; ev.OK || ev.Text != c.want || ev.Auto == c.asked {
					t.Errorf("%s: %+v", name, ev)
				}
			case wire.Text:
				t.Errorf("%s: the agent did not say %q", name, ev.Text)
			case wire.Done:
				if ev.Text != "" {
					t.Errorf("%s: told twice: %+v", name, ev)
				}
			}
		}
		if n != 1 {
			t.Errorf("%s: told %d times", name, n)
		}
	}
}

// Codex says that it makes a summary, and never what is in it.
func TestASummaryOfCodex(t *testing.T) {
	x := newHeld(t, wire.OpenAI, wire.Yes)
	x.r.now.compact = true
	x.says(`{"method":"item/started","params":{"threadId":"t","item":{"type":"contextCompaction","id":"1"}}}`,
		`{"method":"item/completed","params":{"threadId":"t","item":{"type":"contextCompaction","id":"1"}}}`)
	if got := x.packed(); len(got) != 2 || !got[1].OK || got[1].Text != "" {
		t.Errorf("%+v", got)
	}
	x = newHeld(t, wire.OpenAI, wire.Yes)
	x.r.now.compact, x.r.halted = true, true
	x.says(`{"method":"turn/completed","params":{"threadId":"t","turn":{"status":"interrupted"}}}`)
	if got := x.packed(); len(got) != 2 || got[0].OK || got[0].Text != "it was stopped" || got[1].Text != "" {
		t.Errorf("%+v", got)
	}
}

// Two requests in one tick of the clock had the same name.
func TestEveryRequestHasItsOwnName(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.answered()
	c, seen := x.r.p.(*claude), map[string]bool{}
	for range 200 {
		c.control(map[string]any{"subtype": usageRequest})
		sent := x.answered()
		if sent == "" || seen[sent] {
			t.Fatalf("after %d: %q", len(seen), sent)
		}
		seen[sent] = true
	}
}
