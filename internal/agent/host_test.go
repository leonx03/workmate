package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
)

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
