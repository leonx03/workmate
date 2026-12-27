package agent

import (
	"encoding/json"
	"testing"
	"time"
)

// yesOrNo is a protocol that only keeps the last answer.
type yesOrNo struct {
	protocol
	got chan bool
}

func (y yesOrNo) answer(_ string, _ json.RawMessage, ok bool) error {
	y.got <- ok
	return nil
}

// TestAYesWaitsForWhatIsLookedAtAfterIt: and it is a no if that says so. A no does
// not look at anything.
func TestAYesWaitsForWhatIsLookedAtAfterIt(t *testing.T) {
	looked := false
	for _, x := range []struct {
		ok, none, says, want bool
	}{{ok: true, none: true, want: true}, {ok: true, says: true, want: true}, {ok: true}, {says: true}} {
		p := yesOrNo{got: make(chan bool, 1)}
		r, after := &run{p: p}, func() bool { looked = true; return x.says }
		if x.none {
			after = nil
		}
		looked = false
		r.mu.Lock()
		r.settle("1", nil, x.ok, after)
		r.mu.Unlock()
		select {
		case got := <-p.got:
			if got != x.want || looked != (x.ok && !x.none) {
				t.Errorf("%+v: %v, looked: %v", x, got, looked)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%+v: no answer", x)
		}
	}
}
