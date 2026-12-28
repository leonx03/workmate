package agent

import (
	"reflect"
	"strings"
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
	if !reflect.DeepEqual(got, want) || took != 2650 {
		t.Errorf("%+v, %d", got, took)
	}
	if a.MS != 700 || b.MS != 100 {
		t.Errorf("the tools took %d and %d", a.MS, b.MS)
	}

	// The next turn starts from nothing, in an agent that runs already.
	after(5000)
	g.begin(0, time.Second, false)
	after(10)
	if got, _ := g.end(); !reflect.DeepEqual(got, wire.Turn{Queue: 1000, Model: 10}) {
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

// quietly is an agent in a turn, with a clock of its own that goes on in the
// rounds of the app.
type quietly struct {
	*held
	now time.Time
}

func newQuietly(t *testing.T, kind string) *quietly {
	x := &quietly{newHeld(t, kind, wire.Asks), time.Unix(1000, 0)}
	x.r.gauge.now = func() time.Time { return x.now }
	x.r.measure(turn{})
	return x
}

const oneRound = 8 * time.Second

// goes lets time go by, and gives since when the agent is silent, or 0.
func (x *quietly) goes(d time.Duration) (since int64) {
	for ; d > 0; d -= oneRound {
		x.now = x.now.Add(oneRound)
		since = x.h.Silent(oneRound)["s"]
	}
	return since
}

const (
	thinking = `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"hm"}}}`
	ownReply = `{"type":"control_response","response":{"subtype":"success","request_id":"x","response":{}}}`
)

func TestAModelThatSaysNothing(t *testing.T) {
	for kind, x := range map[string]struct{ sign, none string }{
		wire.Claude: {thinking, ownReply},
		wire.OpenAI: {`{"method":"item/reasoning/summaryTextDelta","params":{"threadId":"t","delta":"hm"}}`, `{"id":"99","result":{}}`},
	} {
		t.Run(kind, func(t *testing.T) {
			q := newQuietly(t, kind)
			began := q.now.UnixMilli()
			if got := q.goes(silentAfter); got != 0 {
				t.Fatalf("too early: %d", got)
			}
			for range 5 { // what the agent answers Workmate is no sign of the model
				q.says(x.none)
				if got := q.goes(time.Minute); got != began {
					t.Fatalf("silent since %d, not %d", got, began)
				}
			}
			q.says(x.sign)
			said := q.now.UnixMilli()
			if got := q.goes(silentAfter); got != 0 {
				t.Errorf("still silent after a line: %d", got)
			}
			if got := q.goes(oneRound); got != said {
				t.Errorf("silent since %d, not %d", got, said)
			}
			turn, _ := q.r.gauge.end()
			if got := time.Duration(turn.Silent) * time.Millisecond; got < silentAfter+5*time.Minute || got > silentAfter+6*time.Minute {
				t.Errorf("the longest silence was %s", got)
			}
			if got := q.goes(time.Hour); got != 0 {
				t.Error("silent without a turn")
			}
		})
	}
}

// What takes long without a word is not silent. Once it is over, the time begins.
func TestWhatIsNotSilent(t *testing.T) {
	const helper = `{"type":"system","subtype":"task_started","task_id":"h","tool_use_id":"1","task_type":"local_agent","description":"look","is_backgrounded":%v}`
	for name, x := range map[string]struct {
		begin func(q *quietly)
		over  func(q *quietly)
	}{
		"a command": {func(q *quietly) { q.says(use("1", "Bash", makeIt)) }, func(q *quietly) { q.says(result("1")) }},
		"a helper": {func(q *quietly) { q.says(use("1", subagentTool, `{}`), strings.Replace(helper, "%v", "false", 1)) },
			func(q *quietly) {
				q.says(`{"type":"system","subtype":"task_notification","task_id":"h","status":"completed"}`, result("1"))
			}},
		"a helper beside it": {func(q *quietly) {
			q.says(use("1", subagentTool, `{}`), strings.Replace(helper, "%v", "true", 1), result("1"))
		}, func(q *quietly) {
			q.says(`{"type":"system","subtype":"task_notification","task_id":"h","status":"completed"}`)
		}},
		"a question": {func(q *quietly) { q.says(mayI("1", "Bash", makeIt)) }, func(q *quietly) {
			if !q.h.Answer("s", "q-1", false, true) {
				q.t.Fatal("no question")
			}
			q.says(result("1"))
		}},
		"a summary": {func(q *quietly) { q.says(`{"type":"system","subtype":"status","status":"compacting"}`) },
			func(q *quietly) { q.r.tell(wire.Event{Kind: wire.Compacted, OK: true}) }},
		"a summary that somebody asked": {func(q *quietly) { q.r.now.compact = true }, func(q *quietly) { q.r.now.compact = false }},
		"an update that holds":          {func(q *quietly) { q.h.Pause() }, func(q *quietly) { q.h.Lift() }},
		"an answer that waits for an update": {func(q *quietly) {
			q.says(mayI("1", "Bash", makeIt))
			q.h.Pause()
			q.h.Answer("s", "q-1", true, true)
		}, func(q *quietly) { q.h.Lift(); q.says(result("1")) }},
	} {
		t.Run(name, func(t *testing.T) {
			q := newQuietly(t, wire.Claude)
			x.begin(q)
			if got := q.goes(time.Hour); got != 0 {
				t.Fatalf("silent since %d", got)
			}
			x.over(q)
			if got := q.goes(silentAfter); got != 0 {
				t.Errorf("too early after it: %d", got)
			}
			if got := q.goes(time.Minute); got == 0 {
				t.Error("never silent after it")
			}
		})
	}
	t.Run("thinking that goes on", func(t *testing.T) {
		q := newQuietly(t, wire.Claude)
		for range 12 {
			q.says(thinking)
			if got := q.goes(silentAfter - time.Minute); got != 0 {
				t.Fatalf("silent since %d", got)
			}
		}
	})
	t.Run("a computer that slept", func(t *testing.T) {
		q := newQuietly(t, wire.Claude)
		q.goes(time.Minute)
		q.now = q.now.Add(9 * time.Hour)
		if got := q.goes(time.Minute); got != 0 {
			t.Errorf("silent since %d", got)
		}
	})
}
