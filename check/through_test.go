//go:build check

package check

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// through is a session with a real agent, of which one app after another has the state.
// All that happens is written down, so that TestRecorded can play it without a swap.
type through struct {
	t     *testing.T
	relay *agent.Relay
	job   agent.Job
	texts map[string]string // of the messages, by ID

	hand sync.Mutex // held while an app takes over, or a person does something
	h    *agent.Host
	back []string // messages that were given back

	mu    sync.Mutex
	began time.Time
	seen  []agent.Seen
	evs   []wire.Event
	at    int // of those, what wait saw
	asks  []string
}

// These are the same in internal/agent/state_test.go: what may, what is looked at after
// a yes, and a tool of Workmate that asks before it does something.
func (x *through) app() *agent.Host {
	h := &agent.Host{Env: []string{"CLAUDE_CODE_MAX_RETRIES=1"},
		Emit:    func(_ string, ev wire.Event) { x.log(agent.Seen{Event: &ev}) },
		Dropped: func(_ string, ids []string) { x.back = append(x.back, ids...) },
		Decide: func(_ string, a agent.Action) string {
			if a.What == wire.Write || strings.Contains(a.Command, "ask") {
				return wire.Asks
			}
			return wire.Yes
		},
		After: func(_ string, a agent.Action) agent.Afterwards {
			if a.What != wire.Write {
				return nil
			}
			return func() ([]string, bool) { return nil, true }
		},
		Real:  func(string, string) string { return "" },
		Tools: []agent.Tool{{Name: "push", Description: "Pushes.", Always: true, Input: map[string]any{"type": "object", "properties": map[string]any{"branch": map[string]any{"type": "string"}}}}},
	}
	h.Call = func(session, _ string, input json.RawMessage) agent.Reply {
		if got, _ := h.AnsweredOr(session, wire.Event{Tool: "Push", Text: string(input)}, "refused"); !got.OK {
			return agent.Reply{Text: "refused"}
		}
		return agent.Reply{Text: "pushed", OK: true}
	}
	return h
}

func newThrough(t *testing.T) *through {
	folder := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", folder).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	os.WriteFile(filepath.Join(folder, "a.txt"), []byte("some text\n"), 0o600)
	x := &through{t: t, relay: &agent.Relay{}, texts: map[string]string{}, began: time.Now()}
	x.job = agent.Job{Session: "s", Folder: folder, Account: ownModels(t, fakeModel(t, folder)), Model: "own-model", Notes: "[[noted]]"}
	x.relay.Log = x.log
	x.h = x.app()
	x.relay.Stand(x.h)
	x.log(agent.Seen{Do: "begin", Text: folder})
	t.Cleanup(func() {
		x.h.Stop("s")
		time.Sleep(time.Second) // for the files to be let go
	})
	return x
}

func (x *through) log(s agent.Seen) {
	x.mu.Lock()
	defer x.mu.Unlock()
	s.MS = time.Since(x.began).Milliseconds()
	x.seen = append(x.seen, s)
	if s.Event != nil {
		x.evs = append(x.evs, *s.Event)
		if s.Event.Kind == wire.Ask {
			x.asks = append(x.asks, s.Event.ID)
		}
		if s.Event.Kind == wire.Agent {
			x.job.Conversation = s.Event.ID
		}
	}
}

func (x *through) do(s agent.Seen, f func(h *agent.Host) error) {
	x.t.Helper()
	x.hand.Lock()
	defer x.hand.Unlock()
	x.relay.Do(x.h, "s", s, func() {
		if err := f(x.h); err != nil {
			x.t.Fatal(err)
		}
	})
}

// message is the job of one, and gives it an ID.
func (x *through) message(text string) agent.Job {
	x.mu.Lock()
	defer x.mu.Unlock()
	j := x.job
	j.Message = fmt.Sprint("m", len(x.texts)+1)
	x.texts[j.Message] = text
	return j
}

func (x *through) say(text string) {
	x.t.Helper()
	j := x.message(text)
	x.do(agent.Seen{Do: "say", ID: j.Message, Text: text}, func(h *agent.Host) error { return h.Send(j, text) })
}

func (x *through) wait(kind string) wire.Event {
	x.t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		x.mu.Lock()
		for x.at < len(x.evs) {
			ev := x.evs[x.at]
			if x.at++; ev.Kind == kind {
				x.mu.Unlock()
				return ev
			}
			if ev.Kind == wire.Stopped {
				x.mu.Unlock()
				x.t.Fatalf("stopped: %s", ev.Text)
			}
		}
		x.mu.Unlock()
	}
	x.t.Fatalf("waited in vain for %s", kind)
	return wire.Event{}
}

// answer waits for a question, and for a while after that.
func (x *through) answer(ok bool, after time.Duration) {
	x.t.Helper()
	id := x.wait(wire.Ask).ID
	time.Sleep(after)
	x.mu.Lock()
	what := agent.Seen{Do: "no", Nth: slices.Index(x.asks, id) + 1}
	x.mu.Unlock()
	if ok {
		what.Do = "yes"
	}
	x.do(what, func(h *agent.Host) error {
		if !h.Answer("s", id, ok, true) {
			return fmt.Errorf("the question %s is not open", id)
		}
		return nil
	})
}

// swap lets another app take over, and nobody reads for so long in between.
func (x *through) swap(unread time.Duration) (s agent.Swapped, works bool) {
	x.t.Helper()
	x.hand.Lock()
	defer x.hand.Unlock()
	works = x.h.Working("s")
	h := x.app()
	x.relay.Next(h)
	s, err := x.relay.Swap(x.h, h, "s", []agent.Account{x.job.Account}, 15*time.Second, unread)
	if err != nil {
		x.t.Fatal(err)
	}
	if s.Why != "" {
		return s, works
	}
	x.h = h
	for _, id := range x.back { // as the server does
		x.mu.Lock()
		j, text := x.job, x.texts[id]
		x.mu.Unlock()
		if j.Message = id; h.Send(j, text) != nil {
			x.t.Fatal("a message is lost")
		}
	}
	x.back = nil
	return s, works
}

// whole looks whether all that the agent wrote was handled, once and in order. The played
// conversation cannot show that: it only gets the lines that were handled.
func (x *through) whole(c *count) {
	x.t.Helper()
	var handled []string
	var unlike string
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) { // the last ones can be under way
		handled = nil
		x.mu.Lock()
		for _, s := range x.seen {
			if s.Out != "" {
				handled = append(handled, s.Out)
			}
		}
		x.mu.Unlock()
		if unlike = x.relay.Unlike(handled); unlike == "" || time.Now().After(end) {
			break
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lines += len(handled); unlike != "" {
		c.lost++
		x.t.Errorf("not each line was handled once and in order: %s", unlike)
		return
	}
	// And it would have seen it.
	at := rand.IntN(len(handled) - 1)
	for handled[at] == handled[at+1] {
		at = rand.IntN(len(handled) - 1)
	}
	round := slices.Clone(handled)
	round[at], round[at+1] = round[at+1], round[at]
	for what, list := range map[string][]string{
		"a line that is gone": slices.Delete(slices.Clone(handled), at, at+1), "a line that came twice": slices.Insert(slices.Clone(handled), at, handled[at]),
		"two lines changed round": round, "the last line gone": handled[:len(handled)-1],
	} {
		if x.relay.Unlike(list) == "" {
			x.t.Errorf("the check does not see %s, at line %d", what, at+1)
		}
	}
}

// parts are what a conversation can be made of. The last one cannot be followed by
// another: the made-up model stays busy.
var parts = map[string]func(x *through, nap func() time.Duration){
	"text": func(x *through, _ func() time.Duration) {
		x.say("hello, these are some words that come one by one")
		x.wait(wire.Done)
	},
	"tools": func(x *through, _ func() time.Duration) {
		x.say("first: run: echo one then: read: a.txt")
		x.wait(wire.Done)
	},
	"yes": func(x *through, nap func() time.Duration) {
		x.say("first: run: echo ask >> yes.txt then: write: made.txt")
		x.answer(true, nap())
		x.answer(true, nap())
		x.wait(wire.Done)
	},
	"no": func(x *through, nap func() time.Duration) {
		x.say("run: echo ask >> no.txt")
		x.answer(false, nap())
		x.wait(wire.Done)
	},
	"own": func(x *through, nap func() time.Duration) {
		for _, ok := range []bool{true, false} {
			x.say(`call: push {"branch":"main"}`)
			x.answer(ok, nap())
			x.wait(wire.Done)
		}
	},
	"helper": func(x *through, nap func() time.Duration) {
		x.say("agent: general-purpose run: echo ask >> helped.txt; sleep 1")
		x.answer(true, nap())
		x.wait(wire.Done)
	},
	"behind": func(x *through, _ func() time.Duration) {
		x.say("behind: sleep 2; echo late")
		x.wait(wire.Done)
		x.wait(wire.Done) // of the turn that begins because it ended
	},
	"summary": func(x *through, _ func() time.Duration) {
		x.say("the word is plum")
		x.wait(wire.Done)
		j := x.message("the word")
		x.do(agent.Seen{Do: "compact", ID: j.Message, Text: "the word"}, func(h *agent.Host) error { return h.Compact(j, "the word") })
		x.wait(wire.Compacted)
		x.wait(wire.Done)
	},
	"stop": func(x *through, _ func() time.Duration) {
		x.say("run: sleep 30")
		x.wait(wire.Tool)
		time.Sleep(time.Second)
		x.do(agent.Seen{Do: "stop"}, func(h *agent.Host) error { h.Interrupt("s"); return nil })
		x.wait(wire.Done)
		x.say("hello") // the made-up model says something of the stopped step first
		x.wait(wire.Done)
	},
	"meanwhile": func(x *through, _ func() time.Duration) {
		x.say("run: sleep 1; echo first")
		x.wait(wire.Tool)
		x.say("and this comes after it")
		x.wait(wire.Done)
		x.wait(wire.Done)
	},
	"error": func(x *through, _ func() time.Duration) {
		x.say("busy: 9")
		if ev := x.wait(wire.Done); ev.Text == "" {
			x.t.Error("no error")
		}
	},
}

// save writes down what happened. A path or a name of this computer is not in it.
func (x *through) save(file string, clean bool) {
	time.Sleep(300 * time.Millisecond) // the size of the conversation comes after its last turn
	x.mu.Lock()
	defer x.mu.Unlock()
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	for _, s := range x.seen {
		if clean {
			s.Out = shorter(s.Out)
		}
		e.Encode(s)
	}
	all := b.String()
	if clean {
		all = cleaned(all, map[string]string{x.job.Folder: `C:\work`, x.job.Account.Dir: `C:\account`})
	}
	if err := os.WriteFile(file, []byte(all), 0o600); err != nil {
		x.t.Fatal(err)
	}
}

// shorter leaves the long lists out of an answer of Claude Code that Workmate never
// looks at: its commands and models, and what fills the conversation piece by piece.
func shorter(line string) string {
	var m map[string]any
	d := json.NewDecoder(strings.NewReader(line))
	d.UseNumber()
	if d.Decode(&m) != nil || m["type"] != "control_response" {
		return line
	}
	outer, _ := m["response"].(map[string]any)
	inner, _ := outer["response"].(map[string]any)
	maps.DeleteFunc(inner, func(k string, _ any) bool {
		return !slices.Contains([]string{"totalTokens", "rawMaxTokens", "autoCompactThreshold", "isAutoCompactEnabled", "categories", "apiUsage", "messageBreakdown"}, k)
	})
	b, _ := json.Marshal(m)
	return string(b)
}

// cleaned gives made-up names to folders, however often their text was quoted, and to
// what is left of this computer.
func cleaned(all string, folders map[string]string) string {
	home, _ := os.UserHomeDir()
	folders[os.TempDir()], folders[home] = `C:\temp`, `C:\home`
	for _, dir := range slices.SortedFunc(maps.Keys(folders), func(a, b string) int { return len(b) - len(a) }) {
		to := folders[dir]
		for _, sep := range []string{`\\\\\\\\`, `\\\\`, `\\`, `\`, "/"} {
			all = regexp.MustCompile(`(?i)`+regexp.QuoteMeta(strings.ReplaceAll(dir, `\`, sep))).ReplaceAllLiteralString(all, strings.ReplaceAll(to, `\`, sep))
		}
		flat := func(s string) string { return regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(s, "-") }
		all = regexp.MustCompile(`(?i)`+flat(dir)).ReplaceAllLiteralString(all, flat(to))
	}
	return all
}

// TestRecord makes the recordings of internal/agent/testdata again, if it gets a folder
// for those.
func TestRecord(t *testing.T) {
	dir := os.Getenv("WORKMATE_RECORD")
	if dir == "" {
		t.Skip("only to make the recordings again, with WORKMATE_RECORD")
	}
	for name, part := range parts {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newThrough(t)
			defer x.save(filepath.Join(dir, name+".jsonl"), true)
			part(x, func() time.Duration { return 0 })
		})
	}
}

// count is what the swaps of all sessions together gave.
type count struct {
	mu                   sync.Mutex
	swaps, works, unlike int
	tries, no            int // with a session at work
	ahead                int64
	lines, lost          int // that the agents wrote; conversations in which not each was handled once
	longest              time.Duration
	first                string // what that one waited for
	why                  map[string]int
}

func (c *count) add(s agent.Swapped, works bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if works {
		c.tries++
	}
	if s.Why != "" {
		if works {
			c.no++
			c.why[s.Why]++
		}
		return
	}
	if c.swaps++; works {
		c.works++
	}
	c.ahead += min(s.Ahead, 1)
	if s.Took > c.longest {
		c.longest, c.first = s.Took, s.First
	}
	if !s.Same {
		c.unlike++
	}
}

// TestThrough lets one app after another take over a session with the real Claude Code,
// at random moments, and compares all of it with the same session in one app. How often
// is in WORKMATE_SWAPS.
func TestThrough(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only on Windows sessions will go on in another app")
	}
	most, _ := strconv.Atoi(cmp.Or(os.Getenv("WORKMATE_SWAPS"), "20"))
	dir := t.TempDir()
	c := &count{why: map[string]int{}}
	var left atomic.Int64
	left.Store(int64(most))
	t.Run("sessions", func(t *testing.T) {
		for i := range 3 {
			t.Run(fmt.Sprint("random", i), func(t *testing.T) {
				t.Parallel()
				for n := 0; left.Load() > 0; n++ {
					wander(t, c, &left, filepath.Join(dir, fmt.Sprintf("random-%d-%d.jsonl", i, n)))
				}
			})
		}
		// Two minutes is more than an update takes. A question of the agent, one of a tool
		// of Workmate, and an agent that nobody hears while it has much to say.
		const long = 2 * time.Minute
		for name, say := range map[string]string{"question": "run: echo ask >> long.txt", "tool": `call: push {"branch":"main"}`, "unread": "first: run: seq 1 20000 then: fill: 60000"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				x := newThrough(t)
				x.say(say)
				if name == "unread" {
					x.wait(wire.Tool)
					c.add(x.swap(long))
				} else {
					id := x.wait(wire.Ask)
					x.mu.Lock()
					x.at-- // for answer
					x.mu.Unlock()
					c.add(x.swap(long))
					x.answer(true, 0)
					if id.ID == "" {
						t.Error("a question without a name")
					}
				}
				x.wait(wire.Done)
				x.whole(c)
				x.save(filepath.Join(dir, name+".jsonl"), false)
			})
		}
	})
	// The same once more, in one app that nobody took over.
	play := exec.Command("go", "test", "-count=1", "-run", "^TestRecorded$", "-v", "../internal/agent")
	play.Env = append(os.Environ(), "WORKMATE_RECORDED="+dir)
	out, err := play.CombinedOutput()
	unlike := strings.Count(string(out), "--- FAIL: TestRecorded/")
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	if c.unlike > 0 {
		t.Errorf("%d times the new app had another state than the old one", c.unlike)
	}
	list, _ := os.ReadDir(dir)
	t.Logf("swaps done: %d, of which %d with a session at work and %d with lines that were read and not handled; the longest wait for one was %v (%s)", c.swaps, c.works, c.ahead, c.longest.Round(time.Millisecond), c.first)
	t.Logf("differences: %d in the state right after a swap, %d of %d conversations", c.unlike, unlike, len(list))
	t.Logf("lines of the agents that were handled: %d; not all that they wrote, once and in order: %d of %d conversations", c.lines, c.lost, len(list))
	t.Logf("not quiet within 15 seconds: %d of %d tries with a session at work %v", c.no, c.tries, c.why)
	if c.works < most {
		t.Errorf("only %d of %d swaps with a session at work", c.works, most)
	}
}

// wander holds one conversation with all parts in it, while the apps change at random.
func wander(t *testing.T, c *count, left *atomic.Int64, file string) {
	x := newThrough(t)
	order := slices.DeleteFunc(slices.Sorted(maps.Keys(parts)), func(s string) bool { return s == "error" })
	rand.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
	order = append(order, "error")
	t.Logf("in this order: %v", order)
	over, done := make(chan struct{}), make(chan struct{})
	defer func() { // also when it failed
		close(over)
		<-done
		x.whole(c)
		x.save(file, false)
	}()
	go func() {
		defer close(done)
		for {
			select {
			case <-over:
				return
			case <-time.After(time.Duration(rand.IntN(600)) * time.Millisecond):
			}
			if x.h.Has("s", x.job.Account.ID) { // only this one changes x.h
				s, works := x.swap(0)
				if c.add(s, works); s.Why == "" && works {
					left.Add(-1) // one that rests is easy, so that does not count
				}
			}
		}
	}()
	for _, name := range order {
		parts[name](x, func() time.Duration { return time.Duration(rand.IntN(400)) * time.Millisecond })
	}
}
