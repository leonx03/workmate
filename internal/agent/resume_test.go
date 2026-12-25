package agent

import (
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// These are lines of Claude Code 2.1.358. After a resume it first closes the
// background work that it had when it was stopped, with a result of its own.
func TestAnEmptyResultAfterAResumeEndsNoTurn(t *testing.T) {
	const (
		closing = `{"type":"result","subtype":"success","is_error":false,"num_turns":0,"result":"","stop_reason":null,"origin":{"kind":"task-notification"}}`
		itself  = `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"result":"built","stop_reason":"end_turn","origin":{"kind":"task-notification"}}`
		usual   = `{"type":"result","subtype":"success","is_error":false,"num_turns":2,"result":"ok","stop_reason":"end_turn"}`
	)
	for _, x := range []struct {
		name  string
		lines []string
		done  int
	}{
		{"closing old work", []string{closing}, 0},
		{"and then the real turn", []string{closing, usual}, 1},
		{"a turn that it began itself", []string{itself}, 1},
	} {
		r := &run{host: &Host{}, session: "s", turns: 1, asks: map[string]question{}}
		c := &claude{r: r, conversation: "c"}
		r.p = c
		done := 0
		for _, l := range x.lines {
			c.handle([]byte(l), func(ev wire.Event) {
				if ev.Kind == wire.Done {
					done++
				}
			})
		}
		if r.idle != nil {
			r.idle.Stop()
		}
		if done != x.done || r.turns != 1-x.done {
			t.Errorf("%s: %d ends and %d turns left, want %d ends", x.name, done, r.turns, x.done)
		}
	}
}
