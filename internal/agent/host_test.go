package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

type quick struct{ ask func() }

func (q quick) begin(turn) error                            { go q.ask(); return nil }
func (q quick) answer(string, json.RawMessage, bool) error  { return nil }
func (q quick) interrupt() error                            { return nil }
func (q quick) wake() error                                 { return nil }
func (q quick) look(string, string) error                   { return nil }
func (q quick) unlook(string)                               {}
func (q quick) alone() bool                                 { return false }
func (q quick) note(string)                                 {}
func (q quick) leave(string, json.RawMessage, string) error { return nil }
func (q quick) missed(string)                               {}
func (q quick) handle([]byte, func(wire.Event))             {}

// The end of a turn closes the questions before it, so it is told before the
// next turn can ask anything.
func TestAnEndComesBeforeTheNextTurn(t *testing.T) {
	seen := make(chan string, 10)
	h := &Host{Emit: func(_ string, ev wire.Event) {
		if ev.Kind == wire.Turned {
			time.Sleep(100 * time.Millisecond) // time enough for the next turn
		}
		seen <- ev.Kind
	}}
	_, in := io.Pipe()
	r := &run{host: h, session: "s", stdin: in, turns: 2, queue: []turn{{text: "next"}}, asks: map[string]question{}}
	r.p = quick{func() { h.Ask("s", wire.Event{Tool: "Push"}) }}
	h.all = map[string]*run{"s": r}
	r.finish("", func(ev wire.Event) { h.Emit("s", ev) })
	for _, want := range []string{wire.Turned, wire.Done, wire.Ask} {
		if got := <-seen; got != want {
			t.Fatalf("%s came where %s should", got, want)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dropAsks()
}

type noPlace struct{ closed bool }

func (p *noPlace) Agent(context.Context, string, []string, ...string) (*exec.Cmd, error) {
	return nil, errors.New("reached the sandbox")
}
func (p *noPlace) Close() { p.closed = true }

// An agent can stop between the question whether it runs and the message to it.
// Its session must then not go on outside the sandbox.
func TestNeverOutsideTheSandbox(t *testing.T) {
	self, err := os.Executable() // starts everywhere, so only the check can stop it
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"claude", "openai", "own"} {
		x := Account{ID: "a", Kind: kind}
		h := &Host{Claude: self, Codex: self, all: map[string]*run{"s": {account: x, box: &noPlace{}}}}
		j := Job{Session: "s", Folder: t.TempDir(), Account: x, Boxed: true}
		if err := h.Send(j, "hello"); !errors.Is(err, ErrNoBox) {
			t.Errorf("%s: %v", kind, err)
		}
		if r := h.all["s"]; r.group != nil {
			t.Errorf("%s: something started", kind)
		}
		p := &noPlace{}
		j.Box = p
		if err := h.Send(j, "hello"); err == nil || err.Error() != "reached the sandbox" || !p.closed {
			t.Errorf("%s: with a sandbox: %v", kind, err)
		}
		h.all["s"] = &run{account: x} // on the computer itself
		j.Box = nil
		if err := h.Send(j, "hello"); err == nil || h.all["s"].group != nil {
			t.Errorf("%s: it moved into a place it is not in", kind)
		}
	}
}

// A command that is ended together with its agent did not fail by itself. It
// stays open, so that the turn does not go on by itself afterwards.
func TestWhatIsEndedStaysOpen(t *testing.T) {
	seen := []string{}
	h := &Host{Emit: func(_ string, ev wire.Event) { seen = append(seen, ev.Kind) }}
	r := &run{host: h, session: "s", turns: 1, begun: true, asks: map[string]question{}}
	r.gauge.begin(0, 0, false)
	r.emit(wire.Event{Kind: wire.Tool, ID: "t", Tool: "Bash"})
	r.ending.Store(true)
	r.emit(wire.Event{Kind: wire.Result, ID: "t", Text: "killed"})
	r.finish("the command was killed", r.emit)
	if len(seen) != 1 || !r.begun || !r.gauge.loose() {
		t.Errorf("%q, begun %v, open %v", seen, r.begun, r.gauge.loose())
	}
	r.emit(wire.Event{Kind: wire.Result, ID: "t", OK: true})
	if len(seen) != 2 || r.gauge.loose() {
		t.Errorf("one that did finish counts: %q", seen)
	}
}

// What Claude Code calls its conversation goes with each question, because a
// session may read what was kept for that one. The tool cannot say it.
func TestAQuestionNamesTheConversation(t *testing.T) {
	for _, may := range []string{wire.Yes, wire.Asks} {
		var decided, kinds []string
		h := &Host{
			Decide: func(_ string, a Action) string { decided = append(decided, a.Conversation); return may },
			Kinds:  func(_ string, a Action) []string { kinds = append(kinds, a.Conversation); return nil },
		}
		out, in := io.Pipe()
		go io.Copy(io.Discard, out)
		r := &run{host: h, session: "s", folder: t.TempDir(), stdin: in, asks: map[string]question{}}
		c := &claude{r: r}
		for _, l := range []string{
			`{"type":"system","subtype":"init","session_id":"one"}`,
			`{"type":"control_request","request_id":"1","request":{"subtype":"can_use_tool","tool_name":"Read","input":{"file_path":"/x","session_id":"other","Conversation":"other"}}}`,
			`{"type":"system","subtype":"init","session_id":"two"}`,
			`{"type":"control_request","request_id":"2","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`,
		} {
			c.handle([]byte(l), func(wire.Event) {})
		}
		in.Close()
		if !slices.Equal(decided, []string{"one", "two"}) || may == wire.Asks && !slices.Equal(kinds, decided) {
			t.Errorf("%s: decided about %q, kinds of %q", may, decided, kinds)
		}
	}
}

// A turn that ends takes back what Workmate asked in it. That is a no for who waits,
// but nobody answered.
func TestAQuestionThatNobodyAnswered(t *testing.T) {
	_, in := io.Pipe()
	h := &Host{}
	r := &run{host: h, session: "s", stdin: in, turns: 1, asks: map[string]question{}}
	h.all = map[string]*run{"s": r}
	for _, x := range []struct {
		end          func(id string)
		ok, answered bool
	}{
		{func(id string) { h.Answer("s", id, true, false) }, true, true},
		{func(id string) { h.Answer("s", id, false, false) }, false, true},
		{func(string) { r.mu.Lock(); r.dropAsks(); r.mu.Unlock() }, false, false},
		{func(id string) { h.Lose("s", id) }, false, false},
	} {
		h.Emit = func(_ string, ev wire.Event) { go x.end(ev.ID) }
		if got, answered := h.Answered("s", wire.Event{Tool: "Leave"}); got.OK != x.ok || answered != x.answered {
			t.Errorf("yes %v, answered %v, want %v, %v", got.OK, answered, x.ok, x.answered)
		}
	}
	if got, answered := h.Answered("another", wire.Event{Tool: "Leave"}); got.OK || answered {
		t.Error("a session without an agent answered")
	}
}

// The page says which programs still have to be installed.
func TestLacks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", t.TempDir())
	h := &Host{}
	if got := h.Lacks(); !slices.Equal(got, []string{"claude", "codex"}) {
		t.Errorf("without any: %q", got)
	}
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(home, ".local", "bin")
	os.MkdirAll(bin, 0o700)
	os.WriteFile(filepath.Join(bin, name), []byte("x"), 0o700)
	if got := h.Lacks(); !slices.Equal(got, []string{"codex"}) {
		t.Errorf("with Claude Code: %q", got)
	}
}

// An agent hears of its tools only at its start, so one at rest is not ready for a tool that is
// new, gone, or another one under the same name. One at work keeps those that it has.
func TestReadyGoesByTheToolsToo(t *testing.T) {
	x := newHeld(t, wire.Claude, wire.Yes)
	x.h.Tools = []Tool{{Name: "push"}}
	x.r.account.ID, x.r.notes = "a", "kind"
	x.r.tools = []Tool{{Name: "push"}, {Name: "notes__search", Sum: "1:a"}}
	for _, c := range []struct {
		what         string
		tools        []Tool
		rests, works bool
	}{
		{"the same", []Tool{{Name: "notes__search", Sum: "1:a", Description: "in other words"}}, true, true},
		{"none", nil, false, true},
		{"one more", []Tool{{Name: "notes__search", Sum: "1:a"}, {Name: "notes__read", Sum: "1:b"}}, false, true},
		{"a changed one", []Tool{{Name: "notes__search", Sum: "1:c"}}, false, true},
		{"the same of another sign-in", []Tool{{Name: "notes__search", Sum: "2:a"}}, false, true},
	} {
		x.r.turns = 0
		if got := x.h.Ready("s", "a", "kind", c.tools); got != c.rests {
			t.Errorf("%s, at rest: %v", c.what, got)
		}
		if x.r.turns = 1; x.h.Ready("s", "a", "kind", c.tools) != c.works {
			t.Errorf("%s, at work: %v", c.what, !c.works)
		}
	}
	x.r.turns = 0
	if x.h.Ready("s", "a", "other notes", x.r.tools[1:]) || x.h.Ready("s", "b", "kind", x.r.tools[1:]) {
		t.Error("the tools count for more than the notes or the account")
	}
	x.r.turns = 1
}

// Two questions that look the same are two if they are about another tool, or another action.
func TestAYesIsForOneToolOfOutside(t *testing.T) {
	asks := func(of string, list []Kept) (hash string, got Said) {
		x := newHeld(t, wire.Claude, wire.Yes)
		x.h.Keeper = &notes{list: list}
		over := make(chan Said, 1)
		go func() {
			got, _ := x.h.AnsweredOr("s", "", wire.Event{Tool: "notes__search", Text: "Notes: Search", Of: of}, "refused")
			over <- got
		}()
		for {
			select {
			case got := <-over:
				return "", got
			case <-time.After(time.Millisecond):
			}
			x.r.mu.Lock()
			for _, q := range x.r.asks {
				hash = q.hash
			}
			if hash != "" {
				x.r.dropAsks()
			}
			x.r.mu.Unlock()
			if hash != "" {
				return hash, <-over
			}
		}
	}
	one, _ := asks("1:a", nil)
	for _, of := range []string{"2:a", "1:b", ""} {
		if other, _ := asks(of, nil); other == one {
			t.Errorf("%q is the same question", of)
		}
		if _, got := asks(of, []Kept{{ID: "q-0", Hash: one, Got: &Said{OK: true}}}); got.OK {
			t.Errorf("a yes for one counts for %q", of)
		}
	}
	if _, got := asks("1:a", []Kept{{ID: "q-0", Hash: one, Got: &Said{OK: true}}}); !got.OK {
		t.Error("a yes for exactly this does not count")
	}
}
