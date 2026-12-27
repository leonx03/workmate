package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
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
		r, q := &run{p: p, asks: map[string]question{}}, question{after: func() ([]string, bool) { looked = true; return nil, x.says }}
		if x.none {
			q.after = nil
		}
		looked = false
		r.mu.Lock()
		r.settle("1", q, x.ok)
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

// TestAnotherPlaceIsAskedOnceMore: a person says yes to what they saw, so a yes for
// another place is a new one. Nobody is asked for what the agent does not need any more.
func TestAnotherPlaceIsAskedOnceMore(t *testing.T) {
	p, events, looks := yesOrNo{got: make(chan bool, 1)}, make(chan wire.Event, 9), make(chan []string)
	r := &run{p: p, session: "s", asks: map[string]question{}}
	h := &Host{all: map[string]*run{"s": r}, Emit: func(_ string, ev wire.Event) { events <- ev }}
	r.host = h
	ask := func(id string) {
		r.asks[id] = question{kinds: []string{"write"}, ev: wire.Event{Kind: wire.Ask, ID: id, Detail: "x", Kinds: []string{"write"}}, after: func() ([]string, bool) { return <-looks, true }}
	}
	ask("1")
	if !h.Answer("s", "1", true, true) || h.Answer("s", "1", true, true) {
		t.Fatal("the first question does not take one yes")
	}
	looks <- []string{"there"}
	ev := <-events
	if ev.Kind != wire.Ask || ev.ID == "1" || !strings.HasSuffix(ev.Detail, "\nthis is really: there") || len(ev.Kinds)+len(h.KindsOf("s", ev.ID))+len(p.got) > 0 {
		t.Fatalf("%+v, and %d answers", ev, len(p.got))
	}
	if !h.Answer("s", ev.ID, true, true) {
		t.Fatal("the second question is not open")
	}
	looks <- nil
	if !<-p.got {
		t.Error("it does not go on after a yes for the real place")
	}

	ask("2")
	h.Answer("s", "2", true, true)
	r.withdraw("2", func(ev wire.Event) { t.Errorf("told once more: %+v", ev) })
	looks <- []string{"there"}
	time.Sleep(50 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.asks)+len(events)+len(p.got) > 0 {
		t.Error("a question that was withdrawn is asked or answered")
	}
}
