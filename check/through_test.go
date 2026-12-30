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
	parts map[string]part
	texts map[string]string // of the messages, by ID

	much   atomic.Bool // the agent says so much that swaps follow each other at once
	trying sync.Mutex  // held while an app tries to take over, or for a slow step
	hand   sync.Mutex  // held while an app takes over, or a person does something
	h      *agent.Host
	back   []string // messages that were given back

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
	h.Call = func(session, _, _ string, input json.RawMessage) agent.Reply {
		if got, _ := h.AnsweredOr(session, "", wire.Event{Tool: "Push", Text: string(input)}, "refused"); !got.OK {
			return agent.Reply{Text: "refused"}
		}
		var in struct{ Seconds float64 } // what a real one needs; TestRecorded waits for the answer in the recording
		json.Unmarshal(input, &in)
		time.Sleep(time.Duration(in.Seconds * float64(time.Second)))
		return agent.Reply{Text: "pushed", OK: true}
	}
	return h
}

func newThrough(t *testing.T, kind string) *through {
	folder := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", folder).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	os.WriteFile(filepath.Join(folder, "a.txt"), []byte("some text\n"), 0o600)
	x := &through{t: t, relay: &agent.Relay{}, parts: partsOf(kind), texts: map[string]string{}, began: time.Now()}
	x.job = agent.Job{Session: "s", Folder: folder, Notes: "[[noted]]"}
	if url := fakeModel(t, folder); kind == "codex" {
		x.job.Account, x.job.Model = openAI(t, url), "gpt-6-sol"
		f, err := os.OpenFile(filepath.Join(x.job.Account.Dir, "config.toml"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString("request_max_retries = 1\nstream_max_retries = 1\n") // of that provider
		f.Close()
	} else {
		x.job.Account, x.job.Model = ownModels(t, url), "own-model"
	}
	x.relay.Log = x.log
	x.h = x.app()
	x.relay.Stand(x.h)
	x.log(agent.Seen{Do: "begin", ID: x.job.Account.Kind, Text: folder})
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
	return x.waitFor(kind, 30*time.Second)
}

func (x *through) waitFor(kind string, long time.Duration) wire.Event {
	x.t.Helper()
	for end := time.Now().Add(long); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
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
	x.mu.Lock()
	var last strings.Builder
	for _, s := range x.seen[max(0, len(x.seen)-30):] {
		line, _ := json.Marshal(s)
		fmt.Fprintf(&last, "\n%.300s", line)
	}
	x.mu.Unlock()
	x.t.Fatalf("waited in vain for %s; the last lines:%s", kind, last.String())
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

// part is one thing that happens in a conversation. A person waits so long before an answer.
type part = func(x *through, nap func() time.Duration)

// partsOf gives what a conversation with this agent can be made of. After "error" nothing
// can follow: the made-up model stays busy.
func partsOf(kind string) map[string]part {
	all := maps.Clone(parts)
	if kind == "codex" {
		maps.Copy(all, codexParts)
		delete(all, "helper") // Workmate does not let it have any
	}
	return all
}

// codexParts are those that go in another way with Codex. Its commands are of PowerShell.
var codexParts = map[string]part{
	"tools": func(x *through, _ func() time.Duration) {
		x.say("first: run: echo one then: run: echo two > two.txt")
		x.wait(wire.Done)
	},
	"behind": func(x *through, _ func() time.Duration) {
		// Codex itself waits up to ten seconds for it, and then says that it is done. How long
		// that takes differs, so the command ends after that, and not after some time.
		x.say("behind: while (!(Test-Path go.txt)) { sleep 1 }; echo late")
		x.wait(wire.Done)
		time.Sleep(3 * time.Second) // it runs on while the agent is quiet, and apps change
		if err := os.WriteFile(filepath.Join(x.job.Folder, "go.txt"), nil, 0o600); err != nil {
			x.t.Error(err)
		}
		// No turn begins for it. A command that was stopped earlier can end just before it.
		for !strings.Contains(x.wait(wire.Result).Text, "late") {
		}
	},
}

var parts = map[string]part{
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
		x.say("the word is plum and the summary takes 0s")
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
	// So much at once, with swaps right after each other, that an app is behind with it
	// when the next one takes over.
	"much": func(x *through, _ func() time.Duration) {
		x.much.Store(true)
		defer x.much.Store(false)
		x.say("words: 3000")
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
	// Codex tells the name and the version of the computer, and a number for itself.
	for what, to := range map[string]string{`(serverName\\*":\\*")[^"\\]*`: "${1}computer", `(installationId\\*":\\*")[^"\\]*`: "${1}0", `\(Windows [^)]*\)[^("]*\(`: "(Windows) ("} {
		all = regexp.MustCompile(what).ReplaceAllString(all, to)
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
	for _, kind := range []string{"claude", "codex"} {
		for name, part := range partsOf(kind) {
			t.Run(kind+"/"+name, func(t *testing.T) {
				if name == "much" {
					t.Skip("it is long and shows nothing more")
				}
				t.Parallel()
				x := newThrough(t, kind)
				if kind == "codex" {
					name = "codex-" + name
				}
				defer x.save(filepath.Join(dir, name+".jsonl"), true)
				part(x, func() time.Duration { return 0 })
			})
		}
	}
}

// ---- Steps of Workmate that take long ----

// A session can only be let go once its summary or its tool of Workmate has ended, and
// with a real model or a real network those take time. So some are slow here, each with one
// try to take over at a random moment of it.
//
// A try stands for a random moment of a session at work, and one in 25 of those falls in a
// slow step. Nobody measured how often that is in real sessions. It is an estimate, and
// rather too much than too little: in an hour of work one summary of a minute, because a
// window takes longer than that to fill, and six pushes, merges or new sessions of ten
// seconds, together two minutes of the 60. A session that works with the desktop or another
// computer all the time is not in it. The outcome depends on this number, so throughAll
// also says up to which share of the time it would be enough.
//
// The times are those that a random moment falls in, so long ones come more often than in
// a list of all steps.
const oneSlowIn = 25

var slowSteps = []struct {
	name        string
	least, most int // seconds
	step        func(x *through, seconds int, try func())
}{
	{"summary", 20, 90, func(x *through, seconds int, try func()) {
		x.say(fmt.Sprintf("the summary takes %ds", seconds))
		x.wait(wire.Done)
		j := x.message("the word")
		x.do(agent.Seen{Do: "compact", ID: j.Message, Text: "the word"}, func(h *agent.Host) error { return h.Compact(j, "the word") })
		try()
		x.waitFor(wire.Compacted, 2*time.Minute)
		x.wait(wire.Done)
	}},
	{"tool", 5, 40, func(x *through, seconds int, try func()) {
		x.say(fmt.Sprintf(`call: push {"branch":"main","seconds":%d}`, seconds))
		x.answer(true, 0)
		try()
		x.waitFor(wire.Done, 2*time.Minute)
	}},
}

// slowly does such a step, if it is time for one. Nobody else tries to take over meanwhile.
func (x *through) slowly(c *count) {
	n, due := c.due()
	if !due {
		return
	}
	x.trying.Lock()
	defer x.trying.Unlock()
	s := slowSteps[n%len(slowSteps)]
	seconds := s.least + rand.IntN(s.most-s.least+1)
	s.step(x, seconds, func() {
		at := time.Duration(rand.Int64N(int64(seconds) * int64(time.Second)))
		time.Sleep(at)
		got, works := x.swap(0)
		c.add(got, works, &c.slow)
		x.t.Logf("a %s of %d seconds, tried after %v: waited %v %s", s.name, seconds, at.Round(time.Second), got.Took.Round(100*time.Millisecond), got.Why)
	})
}

// tried are tries to take over while the session was at work.
type tried struct {
	all  int
	took []time.Duration // of those that had to wait and could take over then
	no   map[string]int  // why the others could not within 15 seconds
}

func (d tried) fails() (n int) {
	for _, x := range d.no {
		n += x
	}
	return n
}

func (d tried) String() string {
	slices.Sort(d.took)
	middle, longest := time.Duration(0), time.Duration(0)
	if n := len(d.took); n > 0 {
		middle, longest = d.took[n/2], d.took[n-1]
	}
	return fmt.Sprintf("%d tries; %d had to wait and could then, half of those within %v and the longest %v; %d not quiet within 15 seconds %v",
		d.all, len(d.took), middle.Round(time.Millisecond), longest.Round(time.Millisecond), d.fails(), d.no)
}

// count is what the swaps of all sessions together gave.
type count struct {
	mu                   sync.Mutex
	swaps, works, unlike int
	ahead                int
	lines, lost          int // that the agents wrote; conversations in which not each was handled once
	longest              time.Duration
	first                string // what that one waited for
	slows                int    // slow steps that began
	slow, other          tried  // during a slow step, and at other moments
	much                 tried  // right after each other: these say nothing about how often it goes well
}

// due says whether it is time for a slow step, and gives its number.
func (c *count) due() (n int, due bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.slow.all+c.other.all+1 < c.slows*oneSlowIn {
		return 0, false
	}
	c.slows++
	return c.slows - 1, true
}

// add counts a try to take over with those of its sort.
func (c *count) add(s agent.Swapped, works bool, d *tried) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if works {
		if d.all++; s.Why != "" {
			if d.no == nil {
				d.no = map[string]int{}
			}
			d.no[s.Why]++
		} else if s.First != "" {
			d.took = append(d.took, s.Took)
		}
	}
	if s.Why != "" {
		return
	}
	if c.swaps++; works {
		c.works++
	}
	if s.Ahead > 0 {
		c.ahead++
	}
	if s.Took > c.longest {
		c.longest, c.first = s.Took, s.First
	}
	if !s.Same {
		c.unlike++
	}
}

// enough says whether there were so many swaps with a session at work, and one for each
// ten of those with lines that the old app had read and not handled. A slow step is there
// for each so many tries.
func (c *count) enough(most int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.works-c.much.all >= most && c.ahead >= (most+9)/10
}

// TestThrough lets one app after another take over a session with the real agent, at
// random moments, and compares all of it with the same session in one app. How often is
// in WORKMATE_SWAPS, for each agent.
func TestThrough(t *testing.T) {
	most, err := strconv.Atoi(cmp.Or(os.Getenv("WORKMATE_SWAPS"), "20"))
	if err != nil || most < 1 {
		t.Fatalf("WORKMATE_SWAPS is %q, and has to be a number above 0", os.Getenv("WORKMATE_SWAPS"))
	}
	if runtime.GOOS != "windows" {
		t.Skip("only on Windows sessions will go on in another app")
	}
	for _, kind := range []string{"claude", "codex"} {
		t.Run(kind, func(t *testing.T) { throughAll(t, kind, most) })
	}
}

func throughAll(t *testing.T, kind string, most int) {
	dir := t.TempDir()
	c := &count{}
	t.Run("sessions", func(t *testing.T) {
		var talks atomic.Int64
		for i := range 3 {
			t.Run(fmt.Sprint("random", i), func(t *testing.T) {
				t.Parallel()
				for !c.enough(most) && !t.Failed() {
					n := int(talks.Add(1))
					wander(t, kind, c, filepath.Join(dir, fmt.Sprintf("random-%d.jsonl", n)))
				}
			})
		}
		// Two minutes is more than an update takes. A question of the agent, one of a tool
		// of Workmate, and an agent that nobody hears while it has much to say.
		const long = 2 * time.Minute
		unread := map[string]string{"claude": "first: run: seq 1 20000 then: fill: 60000", "codex": "first: run: 1..20000 then: words: 10000"}[kind]
		for name, say := range map[string]string{"question": "run: echo ask >> long.txt", "tool": `call: push {"branch":"main"}`, "unread": unread} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				x := newThrough(t, kind)
				x.say(say)
				if name == "unread" {
					x.wait(wire.Tool)
					s, works := x.swap(long)
					c.add(s, works, &c.other)
				} else {
					id := x.wait(wire.Ask)
					x.mu.Lock()
					x.at-- // for answer
					x.mu.Unlock()
					s, works := x.swap(long)
					c.add(s, works, &c.other)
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
	t.Logf("%s, swaps: %d, of which %d with a session at work and %d with lines that were read ahead; the longest wait for one was %v (%s)", kind, c.swaps, c.works, c.ahead, c.longest.Round(time.Millisecond), c.first)
	t.Logf("%s, differences: %d in the state right after a swap, %d of %d conversations", kind, c.unlike, unlike, len(list))
	t.Logf("%s, lines of the agent: %d handled; lost, doubled or out of order in %d of %d conversations", kind, c.lines, c.lost, len(list))
	t.Logf("%s, during a slow step: %v", kind, c.slow)
	t.Logf("%s, at other moments: %v", kind, c.other)
	t.Logf("%s, right after each other while it says much, and not in the next line: %v", kind, c.much)
	// Not a failure: whether that is enough is for who reads it.
	all, no := c.slow.all+c.other.all, c.slow.fails()+c.other.fails()
	t.Logf("%s, all together: quiet within 15 seconds in %d of %d tries, that is %.1f of 100", kind, all-no, all, 100*float64(all-no)/float64(max(all, 1)))
	slow, other := float64(c.slow.fails())/float64(max(c.slow.all, 1)), float64(c.other.fails())/float64(max(c.other.all, 1))
	if slow > 0.05 && other < 0.05 {
		t.Logf("%s, 95 of 100 holds as long as slow steps take at most %.0f of 100 of the time that a session works; here %.1f of 100 tries fell in one", kind, 100*(0.05-other)/(slow-other), 100*float64(c.slow.all)/float64(all))
	}
	if !c.enough(most) {
		t.Errorf("only %d swaps with a session at work and %d with lines that were read ahead; %d and %d were asked", c.works-c.much.all, c.ahead, most, (most+9)/10)
	}
}

// next is how long it takes until another app tries to take over.
func (x *through) next() time.Duration {
	if x.much.Load() {
		return time.Duration(rand.IntN(30)) * time.Millisecond
	}
	return time.Duration(rand.IntN(600)) * time.Millisecond
}

// wander holds one conversation with all parts in it, while the apps change at random.
func wander(t *testing.T, kind string, c *count, file string) {
	x := newThrough(t, kind)
	order := slices.DeleteFunc(slices.Sorted(maps.Keys(x.parts)), func(s string) bool { return s == "error" })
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
			case <-time.After(x.next()):
			}
			x.trying.Lock()
			d := &c.other
			if x.much.Load() {
				d = &c.much
			}
			if x.h.Has("s", x.job.Account.ID) { // x.h only changes with this lock
				s, works := x.swap(0)
				c.add(s, works, d)
			}
			x.trying.Unlock()
		}
	}()
	for _, name := range order {
		x.slowly(c)
		x.parts[name](x, func() time.Duration { return time.Duration(rand.IntN(400)) * time.Millisecond })
	}
}
