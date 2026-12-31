package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// giver is an agent without a program, with a server that the test plays.
type giver struct {
	*held
	mu   sync.Mutex
	evs  []wire.Event
	n    int
	text func(ctx context.Context, n int) (Again, error)
}

func newGiver(t *testing.T, kind string, text func(ctx context.Context, n int) (Again, error)) *giver {
	g := &giver{held: newHeld(t, kind, wire.Yes), text: text}
	g.h.Emit = func(_ string, ev wire.Event) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if ev.Kind == wire.Compacted || ev.Kind == wire.GaveBack || ev.Kind == wire.Done {
			g.evs = append(g.evs, ev)
		}
	}
	g.h.GiveBack = func(ctx context.Context, session string) (Again, error) {
		g.mu.Lock()
		g.n++
		n := g.n
		g.mu.Unlock()
		if session != "s" {
			t.Errorf("asked for %q", session)
		}
		return g.text(ctx, n)
	}
	g.h.GiveTime, g.h.GiveEvery = 50*time.Millisecond, 20*time.Millisecond
	g.r.gone = make(chan struct{})
	t.Cleanup(func() { close(g.r.gone) })
	g.r.gauge.begin(0, 0, false)
	return g
}

// lines gives what was told, once there is so much of it.
func (g *giver) lines(want ...string) []wire.Event {
	g.t.Helper()
	var got []string
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		g.mu.Lock()
		evs := slices.Clone(g.evs)
		g.mu.Unlock()
		got = nil
		for _, ev := range evs {
			what := ev.Kind
			if ev.Kind == wire.GaveBack {
				what = fmt.Sprintf("%s %v %s%s", ev.Kind, ev.OK, ev.Text, ev.Why)
			}
			got = append(got, what)
		}
		if slices.Equal(got, want) {
			return evs
		} else if len(got) > len(want) || time.Now().After(end) {
			g.t.Fatalf("told %q, want %q", got, want)
		}
	}
}

func always(ctx context.Context, n int) (Again, error) {
	return Again{Text: fmt.Sprintf("QUINCE-%d", n), More: n, From: "lead"}, nil
}

// away is a server that does not answer the first so many times.
func away(times int) func(context.Context, int) (Again, error) {
	return func(ctx context.Context, n int) (Again, error) {
		if n <= times {
			<-ctx.Done()
			return Again{}, ctx.Err()
		}
		return Again{Text: "QUINCE-late"}, nil
	}
}

const (
	summarised = `{"type":"user","isSynthetic":true,"message":{"role":"user","content":"This session is being continued from a previous conversation.\n\nSummary:\nA file."}}`
	noAnswer   = "gaveback false the server did not answer within 3 seconds"
)

func compactHook(id, helper string) string {
	return fmt.Sprintf(`{"type":"control_request","request_id":%q,"request":{"subtype":"hook_callback","callback_id":%q,"input":{"hook_event_name":"SessionStart","source":"compact","agent_id":%q}}}`, id, afterSummary, helper)
}

func codexSum(what string) string {
	return fmt.Sprintf(`{"method":"item/%s","params":{"threadId":"t","item":{"type":"contextCompaction","id":"1"}}}`, what)
}

// call gives the number of a request to Codex.
func (g *giver) call(sent, method string) string { return numbered(g.t, sent, method) }

func TestGivenIsAskedForOnlyIfThereIsSomebody(t *testing.T) {
	for _, on := range []bool{true, false} {
		g := newGiver(t, wire.Claude, always)
		if !on {
			g.h.GiveBack = nil
		}
		g.r.p.(*claude).greeted = false
		g.r.mu.Lock()
		g.r.p.wake()
		g.r.mu.Unlock()
		if sent := g.answered(); strings.Contains(sent, `"SessionStart":[{"hookCallbackIds":["after a summary"],"matcher":"compact"`) != on || !strings.Contains(sent, "PreToolUse") {
			t.Errorf("%v: %s", on, sent)
		}
	}
	g := newGiver(t, wire.OpenAI, always)
	g.h.GiveBack = nil
	g.says(codexSum("started"), codexSum("completed"))
	if g.lines(wire.Compacted); strings.Contains(g.answered(), injectItems) {
		t.Error("something went to Codex")
	}
}

// Two summaries in one turn: each time the text is in the answer to the hook, and the line stands
// behind that of the summary.
func TestGivenToClaudeAfterEachSummary(t *testing.T) {
	g := newGiver(t, wire.Claude, always)
	want := []string{}
	for n := 1; n <= 2; n++ {
		g.says(packing, compactHook(fmt.Sprint("c", n), ""))
		sent := g.sent(fmt.Sprint("QUINCE-", n))
		if strings.Count(sent, "QUINCE") != 1 || !strings.Contains(sent, `"hookEventName":"SessionStart"`) || !strings.Contains(sent, fmt.Sprintf(`"request_id":"c%d"`, n)) {
			t.Errorf("%s", sent)
		}
		g.lines(want...) // nothing before the summary itself
		g.says(boundary, summarised, sized)
		want = append(want, wire.Compacted, fmt.Sprintf("gaveback true QUINCE-%d", n))
		if evs := g.lines(want...); evs[len(evs)-1].More != n || evs[len(evs)-1].From != "lead" {
			t.Errorf("%+v", evs)
		}
	}
	g.says(hooked("1", "Bash", `{"command":"ls"}`))
	if strings.Contains(g.answered(), "QUINCE") {
		t.Error("the next step has it again")
	}
}

func TestGivenToCodexAfterEachSummary(t *testing.T) {
	g := newGiver(t, wire.OpenAI, always)
	want := []string{}
	for n := 1; n <= 2; n++ {
		g.says(codexSum("started"), codexSum("completed"))
		sent := g.sent(injectItems)
		if strings.Count(sent, "QUINCE") != 1 || !strings.Contains(sent, `"role":"developer"`) || !strings.Contains(sent, `"threadId":"t"`) || strings.Contains(sent, "turn/steer") {
			t.Errorf("%s", sent)
		}
		want = append(want, wire.Compacted)
		g.lines(want...) // Codex did not say yet that it took it
		g.r.mu.Lock()
		if !g.r.given.busy() {
			t.Error("another app could take it over now")
		}
		g.r.mu.Unlock()
		g.says(fmt.Sprintf(`{"id":%s,"result":{}}`, g.call(sent, injectItems)))
		want = append(want, fmt.Sprintf("gaveback true QUINCE-%d", n))
		g.lines(want...)
	}
}

// Nothing waits longer than the time for it, and reading the lines of the agent does not wait at all.
func TestGivenLateHoldsNothingUp(t *testing.T) {
	g := newGiver(t, wire.Claude, away(2))
	began := time.Now()
	g.says(packing, compactHook("c1", ""))
	if took := time.Since(began); took > 40*time.Millisecond {
		t.Errorf("reading waited %v", took)
	}
	if sent := g.sent(`"request_id":"c1"`); strings.Contains(sent, "additionalContext") {
		t.Errorf("%s", sent)
	}
	g.says(boundary, summarised, sized)
	g.lines(wire.Compacted, noAnswer) // told once, however often it is tried
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		g.r.mu.Lock()
		late := g.r.given.late != nil
		g.r.mu.Unlock()
		if late {
			break
		} else if time.Now().After(end) {
			t.Fatal("it never came")
		}
	}
	// A helper does not hear it, and the agent itself hears it once.
	g.says(strings.Replace(hooked("1", "Bash", `{}`), `"tool_name"`, `"agent_id":"h","tool_name"`, 1))
	if strings.Contains(g.answered(), "QUINCE") {
		t.Error("a helper got it")
	}
	g.lines(wire.Compacted, noAnswer)
	g.says(hooked("2", "Bash", `{}`), hooked("3", "Bash", `{}`))
	if sent := g.answered(); strings.Count(sent, "QUINCE-late") != 1 {
		t.Errorf("%s", sent)
	}
	g.lines(wire.Compacted, noAnswer, "gaveback true QUINCE-late")

	g = newGiver(t, wire.OpenAI, away(2))
	g.says(codexSum("started"), codexSum("completed"))
	sent := g.sent(injectItems)
	g.says(fmt.Sprintf(`{"id":%s,"result":{}}`, g.call(sent, injectItems)))
	g.lines(wire.Compacted, noAnswer, "gaveback true QUINCE-late")
}

// Once the turn is over nobody asks any more, and what came late goes before the next message.
func TestGivenStopsWithTheTurn(t *testing.T) {
	g := newGiver(t, wire.Claude, away(1000))
	g.says(packing, compactHook("c1", ""), boundary, summarised, sized)
	g.lines(wire.Compacted, noAnswer)
	g.says(`{"type":"result","subtype":"success"}`)
	g.lines(wire.Compacted, noAnswer, wire.Done)
	time.Sleep(100 * time.Millisecond)
	g.mu.Lock()
	n := g.n
	g.mu.Unlock()
	time.Sleep(200 * time.Millisecond)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.n != n {
		t.Errorf("it still asks: %d and then %d times", n, g.n)
	}
}

func TestGivenBeforeAMessage(t *testing.T) {
	for name, c := range map[string]struct {
		has, compact bool
		late, comes  *Again
		text, want   string
	}{
		"with the message":       {comes: &Again{Text: "Q"}, text: "go on", want: "Q\n\n---\n\nThe message:\n\ngo on"},
		"what came late":         {late: &Again{Text: "L"}, text: "go on", want: "L\n\n---\n\nThe message:\n\ngo on"},
		"the newer one":          {late: &Again{Text: "L"}, comes: &Again{Text: "Q"}, text: "go on", want: "Q\n\n---\n\nThe message:\n\ngo on"},
		"it got it meanwhile":    {has: true, comes: &Again{Text: "Q"}, text: "go on", want: "go on"},
		"a command":              {comes: &Again{Text: "Q"}, text: "/cost", want: "/cost"},
		"another summary":        {comes: &Again{Text: "Q"}, compact: true, text: "keep it", want: "keep it"},
		"nothing is to be given": {text: "go on", want: "go on"},
	} {
		g := newGiver(t, wire.Claude, always)
		g.r.given.has, g.r.given.late = c.has, c.late
		job := &Job{Again: c.comes}
		tell := func(want string) {
			t.Helper()
			one := turn{text: c.text, compact: c.compact, job: job, again: job.Again}
			g.r.mu.Lock()
			defer g.r.mu.Unlock()
			if err := g.r.begin(&one); err != nil || one.text != want || strings.TrimPrefix(one.text, one.before) != c.text {
				t.Errorf("%s: %q, %q, %v", name, one.text, one.before, err)
			}
		}
		tell(c.want)
		line := []string{}
		if c.want != c.text {
			line = append(line, "gaveback true "+c.want[:1])
		}
		g.lines(line...)
		g.r.given = giving{} // a new agent, because that one never got the message
		if !c.has {
			tell(c.want)
		}
		g.lines(line...)
	}
}

func TestGivenThatCodexRefuses(t *testing.T) {
	g := newGiver(t, wire.OpenAI, always)
	g.says(codexSum("started"), codexSum("completed"))
	g.says(fmt.Sprintf(`{"id":%s,"error":{"message":"unknown method"}}`, g.call(g.sent(injectItems), injectItems)))
	g.lines(wire.Compacted, "gaveback false "+refusedIt)
	g.r.mu.Lock()
	one := turn{text: "go on"}
	g.r.begin(&one)
	if g.r.turns != 1 || !strings.HasPrefix(one.text, "QUINCE-1\n\n") {
		t.Errorf("%d turns, %q", g.r.turns, one.text)
	}
	g.r.mu.Unlock()
	g.lines(wire.Compacted, "gaveback false "+refusedIt, "gaveback true QUINCE-1")
}

func TestGivenNothing(t *testing.T) {
	nothing := func(context.Context, int) (Again, error) { return Again{}, nil }
	g := newGiver(t, wire.Claude, nothing)
	g.says(packing, compactHook("c1", ""))
	if sent := g.sent(`"request_id":"c1"`); strings.Contains(sent, "additionalContext") {
		t.Errorf("%s", sent)
	}
	g.says(boundary, summarised, sized)
	g.lines(wire.Compacted)
	g = newGiver(t, wire.OpenAI, nothing)
	g.says(codexSum("started"), codexSum("completed"))
	g.lines(wire.Compacted)

	// A summary of a helper is not one of the conversation.
	g = newGiver(t, wire.Claude, always)
	g.says(compactHook("c1", "helper"))
	if sent := g.sent(`"request_id":"c1"`); strings.Contains(sent, "QUINCE") {
		t.Errorf("a helper got it: %s", sent)
	}
	g.lines()
	if g.n != 0 {
		t.Error("the server was asked for a helper")
	}
	g = newGiver(t, wire.OpenAI, always)
	g.says(strings.ReplaceAll(codexSum("started"), `"t"`, `"other"`), strings.ReplaceAll(codexSum("completed"), `"t"`, `"other"`))
	g.lines()
}

// What failed is told in the words of the app, and a summary that failed after all leaves no line.
func TestGivenFails(t *testing.T) {
	g := newGiver(t, wire.Claude, func(context.Context, int) (Again, error) { return Again{}, errors.New("there is no link.") })
	g.says(packing, compactHook("c1", ""), boundary, summarised, sized)
	g.lines(wire.Compacted, "gaveback false there is no link")

	g = newGiver(t, wire.Claude, always)
	g.says(packing, compactHook("c1", ""))
	g.sent("QUINCE")
	g.says(`{"type":"system","subtype":"status","status":null,"compact_result":"failed","compact_error":"API Error: 529"}`)
	g.lines(wire.Compacted)
	b, _ := json.Marshal(g.lines(wire.Compacted)[0].OK)
	if string(b) != "false" {
		t.Error("it says that there is a summary")
	}
}
