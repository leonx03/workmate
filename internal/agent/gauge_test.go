package agent

import (
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// Every moment of a turn belongs to one part, so the parts add up.
func TestGaugeAddsUp(t *testing.T) {
	now := time.Unix(1000, 0)
	g := &gauge{now: func() time.Time { return now }}
	after := func(ms int) { now = now.Add(time.Duration(ms) * time.Millisecond) }
	g.begin(3*time.Second, 0, false)
	after(400)
	g.see(&wire.Event{Kind: wire.Agent})
	after(1000)
	g.sign()
	after(200)
	g.see(&wire.Event{Kind: wire.Tool, ID: "a", Tool: "Bash"})
	g.asking(1)
	after(60_000) // a person thinks
	g.asking(0)
	after(500)
	g.see(&wire.Event{Kind: wire.Tool, ID: "b", Tool: "Read"}) // two at once count once
	after(100)
	b := wire.Event{Kind: wire.Result, ID: "b"}
	g.see(&b)
	after(100)
	a := wire.Event{Kind: wire.Result, ID: "a"}
	g.see(&a)
	g.see(&wire.Event{Kind: wire.Compacting})
	after(50)
	g.see(&wire.Event{Kind: wire.Compacted})
	after(300)
	got, took := g.end()
	want := wire.Turn{Prep: 3000, Start: 400, Model: 1500, Tools: 700, Asked: 60_000, Compact: 50, First: 1400, Asks: 1}
	if got != want || took != 2650 {
		t.Errorf("%+v, %d", got, took)
	}
	if a.MS != 700 || b.MS != 100 {
		t.Errorf("the tools took %d and %d", a.MS, b.MS)
	}

	// The next turn starts from nothing, in an agent that runs already.
	after(5000)
	g.begin(0, time.Second, false)
	after(10)
	if got, _ := g.end(); got != (wire.Turn{Queue: 1000, Model: 10}) {
		t.Errorf("%+v", got)
	}
}

func TestFaultNames(t *testing.T) {
	for in, want := range map[string]string{
		`{"codexErrorInfo":"serverOverloaded","message":"a secret"}`:                                 "serverOverloaded",
		`{"codexErrorInfo":{"responseStreamDisconnected":{"httpStatusCode":502}},"message":"x"}`:     "502 responseStreamDisconnected",
		`{"codexErrorInfo":{"responseStreamDisconnected":{"httpStatusCode":null}},"message":"none"}`: "responseStreamDisconnected",
		`{"message":"a secret"}`: "unknown", `"text"`: "unknown",
	} {
		if got := faultName([]byte(in)); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}
