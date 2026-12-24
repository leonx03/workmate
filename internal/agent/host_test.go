package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

type quick struct{ ask func() }

func (q quick) begin(turn) error                           { go q.ask(); return nil }
func (q quick) answer(string, json.RawMessage, bool) error { return nil }
func (q quick) interrupt() error                           { return nil }
func (q quick) handle([]byte, func(wire.Event))            {}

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
		if r := h.all["s"]; r.cmd != nil {
			t.Errorf("%s: something started", kind)
		}
		p := &noPlace{}
		j.Box = p
		if err := h.Send(j, "hello"); err == nil || err.Error() != "reached the sandbox" || !p.closed {
			t.Errorf("%s: with a sandbox: %v", kind, err)
		}
		h.all["s"] = &run{account: x} // on the computer itself
		j.Box = nil
		if err := h.Send(j, "hello"); err == nil || h.all["s"].cmd != nil {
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
