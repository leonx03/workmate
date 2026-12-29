package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// actor is an agent that says what a test wants.
type actor struct {
	*io.PipeReader
	out *io.PipeWriter

	mu    sync.Mutex
	got   string
	ended bool
}

func (a *actor) Write(b []byte) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.got += string(b)
	return len(b), nil
}
func (a *actor) heard() (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.got, a.ended
}
func (a *actor) kill() {
	a.mu.Lock()
	a.ended = true
	a.mu.Unlock()
	a.out.Close()
}
func (a *actor) Close() error                   { a.kill(); return nil } // it has no more to hear
func (a *actor) start() error                   { return nil }
func (a *actor) started()                       {}
func (a *actor) wait() exit                     { return exit{} }
func (a *actor) programs() (map[int]bool, bool) { return nil, false }
func (a *actor) memory() (uint64, bool)         { return 0, false }

// stage has a session of which the agents are actors.
type stage struct {
	t      *testing.T
	h      *Host
	mu     sync.Mutex
	actors []*actor
	events []wire.Event
	back   []string
}

func newStage(t *testing.T) *stage {
	s := &stage{t: t}
	s.h = &Host{Claude: "made-up", Codex: "made-up",
		Emit:    func(_ string, ev wire.Event) { s.mu.Lock(); defer s.mu.Unlock(); s.events = append(s.events, ev) },
		Dropped: func(_ string, ids []string) { s.mu.Lock(); defer s.mu.Unlock(); s.back = append(s.back, ids...) }}
	s.h.trial = &trial{heard: func([]byte) {}, made: func(process) process {
		s.mu.Lock()
		defer s.mu.Unlock()
		out, in := io.Pipe()
		s.actors = append(s.actors, &actor{PipeReader: out, out: in})
		return s.actors[len(s.actors)-1]
	}}
	t.Cleanup(func() { s.h.Stop("s") })
	return s
}

func (s *stage) send(kind, id, model string, only bool) {
	s.t.Helper()
	if err := s.h.Send(Job{Session: "s", Message: id, Folder: s.t.TempDir(), Account: Account{ID: kind, Kind: kind}, Model: model, Only: only}, "say "+id); err != nil {
		s.t.Fatal(err)
	}
}

func (s *stage) last() *actor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.actors[len(s.actors)-1]
}

func (s *stage) says(lines ...string) {
	io.WriteString(s.last().out, strings.Join(lines, "\n")+"\n") // all at once, as an agent that is quick
}

func (s *stage) seen(kind string) (texts []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ev := range s.events {
		if ev.Kind == kind {
			texts = append(texts, ev.Text)
		}
	}
	return texts
}

func (s *stage) until(what string, ok func() bool) {
	s.t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("waited in vain until %s; events %+v", what, s.events)
		}
	}
}

func (s *stage) over(n int) {
	s.t.Helper()
	s.until("the turn is over", func() bool { return len(s.seen(wire.Done))+len(s.seen(wire.Stopped)) == n })
}

func start(model string) string {
	return fmt.Sprintf(`{"type":"stream_event","event":{"type":"message_start","message":{"model":%q}}}`, model)
}

func answer(model string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"model":%q,"content":[{"type":"text","text":"words"}]}}`, model)
}

const delta = `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"wor"}}}`

const isOver = `{"type":"result"}`

// An agent that says that another model answers is stopped, before any of that counts.
func TestAnAgentThatAnswersWithAnotherModel(t *testing.T) {
	const opus = "claude-opus-4-6"
	threadStarts := func(model string) string {
		return fmt.Sprintf(`{"id":2,"result":{"thread":{"id":"t"},"model":%q}}`, model)
	}
	const hello, turnOver = `{"id":1,"result":{"userAgent":"codex/1"}}`, `{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"u","status":"completed"}}}`
	for name, x := range map[string]struct {
		kind, model string
		says        []string
		free        bool   // the folder is not kept for some models
		other       string // that the reason names; nothing if it goes on
	}{
		"its first words":                {kind: wire.Claude, model: opus, says: []string{start("claude-opus-5-6"), delta, answer("claude-opus-5-6"), isOver}, other: "claude-opus-5-6"},
		"its first answer":               {kind: wire.Claude, model: opus, says: []string{answer("claude-opus-5-6"), isOver}, other: "claude-opus-5-6"},
		"later in the turn":              {kind: wire.Claude, model: opus, says: []string{start(opus), answer(opus), answer("claude-haiku-4-5"), isOver}, other: "claude-haiku-4-5"},
		"a longer name":                  {kind: wire.Claude, model: opus, says: []string{answer("claude-opus-4-60"), isOver}, other: "claude-opus-4-60"},
		"the same":                       {kind: wire.Claude, model: opus, says: []string{start(opus), answer(opus), isOver}},
		"with a date":                    {kind: wire.Claude, model: opus, says: []string{start(opus + "-20260205"), answer(opus + "-20260205"), isOver}},
		"chosen with a date":             {kind: wire.Claude, model: opus + "-20260205", says: []string{answer(opus), isOver}},
		"chosen with a size":             {kind: wire.Claude, model: opus + "[1m]", says: []string{answer(opus), isOver}},
		"words of Claude Code itself":    {kind: wire.Claude, model: opus, says: []string{answer("<synthetic>"), isOver}},
		"without a name":                 {kind: wire.Claude, model: opus, says: []string{answer(""), isOver}},
		"a helper":                       {kind: wire.Claude, model: opus, says: []string{strings.Replace(answer("claude-haiku-4-5"), `{`, `{"parent_tool_use_id":"x",`, 1), isOver}}, // see Others
		"another folder":                 {kind: wire.Claude, model: opus, says: []string{start("claude-opus-5-6"), answer("claude-opus-5-6"), isOver}, free: true},
		"an own model":                   {kind: wire.Own, model: "mine", says: []string{answer("mine"), isOver}},
		"an own model with another date": {kind: wire.Own, model: "mine-20260101", says: []string{answer("mine-20260202"), isOver}, other: "mine-20260202"},
		"Codex":                          {kind: wire.OpenAI, model: "gpt-6", says: []string{hello, threadStarts("gpt-6"), turnOver}},
		"Codex begins with another":      {kind: wire.OpenAI, model: "gpt-6", says: []string{hello, threadStarts("gpt-5"), turnOver}, other: "gpt-5"},
		"Codex goes to another": {kind: wire.OpenAI, model: "gpt-6", says: []string{hello, threadStarts("gpt-6"),
			`{"method":"model/rerouted","params":{"threadId":"t","turnId":"u","fromModel":"gpt-6","toModel":"gpt-5","reason":"highRiskCyberActivity"}}`, turnOver}, other: "gpt-5"},
		"Codex in another folder": {kind: wire.OpenAI, model: "gpt-6", says: []string{hello, threadStarts("gpt-5"), turnOver}, free: true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStage(t)
			s.send(x.kind, "1", x.model, !x.free)
			s.says(x.says...)
			s.over(1)
			why := strings.Join(s.seen(wire.Stopped), "|")
			if x.other == "" {
				if _, ended := s.last().heard(); why != "" || ended {
					t.Errorf("it is stopped: %s", why)
				}
				return
			}
			if !strings.Contains(why, x.model) || !strings.Contains(why, x.other+",") {
				t.Errorf("the reason: %q", why)
			}
			got, ended := s.last().heard()
			if !ended || strings.Contains(got, "turn/start") && name == "Codex begins with another" {
				t.Errorf("it went on, ended %v: %s", ended, got)
			}
			if words := append(s.seen(wire.Text), s.seen(wire.Delta)...); len(words) > 0 && name != "later in the turn" {
				t.Errorf("what it said counts: %q", words)
			}
			s.until("it is gone", func() bool { return s.h.get("s") == nil })
			s.send(x.kind, "2", x.model, true) // and the next message begins with a new one
			if len(s.actors) != 2 {
				t.Errorf("%d agents", len(s.actors))
			}
		})
	}
}

// An agent that is held to one model never hears of another one: that needs a new agent.
func TestAnotherModelNeedsANewAgent(t *testing.T) {
	for name, x := range map[string]struct {
		only, next bool // for the first message, and for the second one
		model      string
		anew       bool // a second agent gets the second message
		back       bool // if the first one is still at work then, the message comes back
		set        bool // the first agent changes its model
	}{
		"the same":                     {only: true, next: true, model: "m-1"},
		"another model":                {only: true, next: true, model: "m-2", anew: true, back: true},
		"the folder is kept now":       {next: true, model: "m-1", anew: true, back: true},
		"kept now, and another model":  {next: true, model: "m-2", anew: true, back: true},
		"not kept any more":            {only: true, model: "m-1", anew: true}, // at work, the stricter one goes on
		"not kept any more, and other": {only: true, model: "m-2", anew: true, back: true},
		"never kept":                   {model: "m-1"},
		"never kept, and other":        {model: "m-2", set: true},
	} {
		for _, busy := range []bool{false, true} {
			t.Run(fmt.Sprint(name, ", busy ", busy), func(t *testing.T) {
				s := newStage(t)
				s.send(wire.Claude, "1", "m-1", x.only)
				first := s.last()
				if busy {
					s.send(wire.Claude, "2", x.model, x.next)
					s.says(isOver)
				} else {
					s.says(isOver)
					s.over(1)
					s.send(wire.Claude, "2", x.model, x.next)
				}
				gets := func(a *actor) bool { got, _ := a.heard(); return strings.Contains(got, "say 2") }
				switch {
				case busy && x.back:
					s.until("the message comes back", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return slices.Equal(s.back, []string{"2"}) })
					s.until("the agent is gone", func() bool { return s.h.get("s") == nil })
					if gets(first) || len(s.actors) != 1 || len(s.seen(wire.Stopped)) > 0 {
						t.Errorf("the first one got it: %v, %d agents, stopped %q", gets(first), len(s.actors), s.seen(wire.Stopped))
					}
				case !busy && x.anew:
					s.until("a new agent gets it", func() bool { return first != s.last() && gets(s.last()) })
					if gets(first) {
						t.Error("the first one got it too")
					}
				default:
					s.until("the first one gets it", func() bool { return gets(first) })
				}
				if got, _ := first.heard(); strings.Contains(got, "set_model") != x.set {
					t.Errorf("it hears of another model: %s", got)
				}
			})
		}
	}
}

// The environment holds the helpers of Claude Code to the model of the job. Of the
// computer nothing comes along that gives them another one.
func TestTheEnvironmentOfOneModel(t *testing.T) {
	foreign := []string{"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_FABLE_MODEL", "ANTHROPIC_DEFAULT_MODEL", "ANTHROPIC_SMALL_FAST_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL"}
	for _, name := range foreign {
		t.Setenv(name, "of-the-computer")
	}
	t.Setenv("ANTHROPIC_DEFAULT_THING", "stays")
	held := map[string]string{"ANTHROPIC_DEFAULT_HAIKU_MODEL": "m-1", "CLAUDE_CODE_SUBAGENT_MODEL": "m-1", "CLAUDE_CODE_WEB_SEARCH_MODEL": "inherit",
		"CLAUDE_CODE_DISABLE_MODEL_ACCESS_FALLBACK": "1", "CLAUDE_CODE_DISABLE_LEGACY_MODEL_REMAP": "1", "CLAUDE_CODE_DISABLE_ADVISOR_TOOL": "1"}
	for _, kind := range []string{wire.Claude, wire.Own, wire.OpenAI} {
		for _, boxed := range []bool{false, true} {
			for _, only := range []bool{false, true} {
				j := Job{Account: Account{ID: "a", Kind: kind, Dir: "d"}, Model: "m-1", Only: only}
				if boxed {
					j.Box = &noPlace{}
				}
				env := map[string]string{}
				for _, e := range (&Host{}).envOf(j) { // the last one counts
					name, v, _ := strings.Cut(e, "=")
					env[strings.ToUpper(name)] = v
				}
				say := fmt.Sprintf("%s, sandbox %v, only %v", kind, boxed, only)
				for name, want := range held {
					if v, there := env[name]; there != (only && kind == wire.Claude) || there && v != want {
						t.Errorf("%s: %s is %q, %v", say, name, v, there)
					}
				}
				if !boxed && env["ANTHROPIC_DEFAULT_THING"] != "stays" {
					t.Errorf("%s: too much is left out", say)
				}
				for _, name := range foreign {
					if env[name] == "of-the-computer" {
						t.Errorf("%s: %s comes from the computer", say, name)
					}
				}
				if kind != wire.OpenAI && env["CLAUDE_CODE_SUBAGENT_MODEL_FORCE"] != "1" {
					t.Errorf("%s: a helper can ask for another model", say)
				}
			}
		}
	}
}

// What starts gets that environment, and not only what a test asks for.
func TestAnAgentStartsWithThatEnvironment(t *testing.T) {
	for _, only := range []bool{false, true} {
		s, env := newStage(t), []string(nil)
		made := s.h.trial.made
		s.h.trial.made = func(p process) process { env = p.(*group).cmd.Env; return made(p) }
		s.send(wire.Claude, "1", "m-1", only)
		if slices.Contains(env, "CLAUDE_CODE_SUBAGENT_MODEL=m-1") != only || len(env) == 0 {
			t.Errorf("only %v: %q", only, env)
		}
	}
}

// A result tells which models worked. Another one than that of the job is told.
func TestWhoElseWorked(t *testing.T) {
	const opus, haiku = "claude-opus-4-6", "claude-haiku-4-5"
	model := func(name string, out int, now bool) string {
		canonical := ""
		if now {
			canonical = fmt.Sprintf(`,"canonicalModel":%q`, name)
		}
		return fmt.Sprintf(`%q:{"inputTokens":1,"outputTokens":%d%s}`, name, out, canonical)
	}
	result := func(models ...string) string {
		return `{"type":"result","modelUsage":{` + strings.Join(models, ",") + `}}`
	}
	for name, x := range map[string]struct {
		free, resumed bool
		first, second string
		want          [2]string
	}{
		"only its own":                       {first: result(model(opus, 1, true)), second: result(model(opus, 2, true))},
		"its own with a date":                {first: result(model(opus+"-20260205", 1, true)), second: result(model(opus+"-20260205", 2, true))},
		"a second one":                       {first: result(model(opus, 1, true), model(haiku, 1, true)), second: result(model(opus, 2, true), model(haiku, 1, true)), want: [2]string{haiku}},
		"a second one, twice":                {first: result(model(opus, 1, true), model(haiku, 1, true)), second: result(model(opus, 2, true), model(haiku, 2, true)), want: [2]string{haiku, haiku}},
		"without a name from Claude Code":    {first: result(model(opus, 1, false), model(haiku, 1, false)), second: result(model(opus, 2, false), model(haiku, 1, false)), want: [2]string{haiku}},
		"from before a restart":              {resumed: true, first: result(model(opus, 5, true), model(haiku, 5, false)), second: result(model(opus, 6, true), model(haiku, 5, false))},
		"a second one, after a restart":      {resumed: true, first: result(model(opus, 5, true), model(haiku, 6, true)), second: result(model(opus, 6, true), model(haiku, 6, true)), want: [2]string{haiku}},
		"from before, and then it does work": {resumed: true, first: result(model(opus, 5, true), model(haiku, 5, false)), second: result(model(opus, 6, true), model(haiku, 6, true)), want: [2]string{"", haiku}},
		"another folder":                     {free: true, first: result(model(opus, 1, true), model(haiku, 1, true)), second: result(model(opus, 2, true), model(haiku, 2, true))},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStage(t)
			for i, l := range []string{x.first, x.second} {
				j := Job{Session: "s", Message: fmt.Sprint(i), Folder: t.TempDir(), Account: Account{ID: "c", Kind: wire.Claude}, Model: opus, Only: !x.free}
				if x.resumed {
					j.Conversation = "before"
				}
				if err := s.h.Send(j, "hello"); err != nil {
					t.Fatal(err)
				}
				s.says(l)
				s.over(i + 1)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			n := 0
			for _, ev := range s.events {
				if ev.Kind == wire.Turned {
					if got := strings.Join(ev.Turn.Others, " "); got != x.want[n] {
						t.Errorf("turn %d tells of %q, want %q", n+1, got, x.want[n])
					}
					n++
				}
			}
			if n != 2 {
				t.Errorf("%d turns", n)
			}
		})
	}
}

// A state from before this was there is still read. It gives nothing: where a folder is
// kept for some models, the next message gets a new agent.
func TestAStateFromBeforeOnlyOneModel(t *testing.T) {
	p := parted(t, isOver)
	state, why := p.run().letGo(0)
	if why != "" {
		t.Fatal(why)
	}
	_, body, _ := bytes.Cut(state.data, []byte("\n"))
	var m map[string]any
	json.Unmarshal(body, &m)
	if _, there := m["Only"]; !there {
		t.Fatal("the state does not say it")
	}
	delete(m, "Only")
	delete(m["Claude"].(map[string]any), "Each")
	body, _ = json.Marshal(m)
	sum := sha256.Sum256(body)
	state.data = append(fmt.Appendf(nil, "%s %d %s\n", stateMark, states.own, hex.EncodeToString(sum[:])), body...)
	s := newStage(t)
	r, err := s.h.unpack(state, mine, nil, p.view)
	if err != nil {
		t.Fatal(err)
	}
	if r.only || r.p.(*claude).each != nil {
		t.Error("it claims what nobody wrote down")
	}
	s.h.all = map[string]*run{"s": r}
	s.send(wire.Own, "2", r.model, true)
	if s.h.get("s") == r || len(s.actors) != 1 {
		t.Error("the old agent goes on")
	}
}

const anew = "its folder is kept for some models now"

// An agent that is not held to one model goes once its folder is kept for some. One at rest
// goes at once: what it left in the background can end, and then it begins a turn by itself.
func TestAnAgentThatIsNotHeldGoesAtRest(t *testing.T) {
	for _, kind := range []string{wire.Claude, wire.Own} {
		s := newStage(t)
		s.send(kind, "1", "big-1", false)
		s.says(`{"type":"system","subtype":"init","session_id":"talk"}`, answer("big-1"), serves, turned)
		s.over(1)
		first := s.last()
		s.h.Bind("s", anew)
		if _, ended := first.heard(); !ended {
			t.Fatalf("%s: it is still there", kind)
		}
		s.until("it says what ended with it", func() bool {
			return slices.Contains(s.seen(wire.Result), anew) && strings.Contains(strings.Join(s.seen(wire.Tool), " "), "serve")
		})
		if got := s.seen(wire.Stopped); len(got) > 0 {
			t.Errorf("%s: no turn ended: %q", kind, got)
		}
		s.send(kind, "2", "big-1", true)
		if s.last() == first {
			t.Fatalf("%s: the old one got the message", kind)
		}
		if r := s.h.get("s"); r.anew || !r.only {
			t.Errorf("%s: another conversation: %v, held: %v", kind, r.anew, r.only)
		}
		s.says(answer("big-1"), turned)
		s.over(2)
		s.h.Bind("s", anew)
		if _, ended := s.last().heard(); ended {
			t.Errorf("%s: one that is held went", kind)
		}
	}
}

// One that is made ready for a message is at rest too.
func TestAnAgentThatIsNotHeldGoesWhileFilesComeIn(t *testing.T) {
	s := newStage(t)
	s.send(wire.Claude, "1", "big-1", false)
	s.says(answer("big-1"), turned)
	s.over(1)
	defer s.h.Hold("s")()
	s.h.Bind("s", anew)
	if _, ended := s.last().heard(); !ended {
		t.Error("it is still there")
	}
}

// One at work goes as soon as its turn has ended, also if it began that by itself, and also
// if another app went on with it meanwhile.
func TestAnAgentThatIsNotHeldGoesAfterItsTurn(t *testing.T) {
	for _, itself := range []bool{false, true} {
		s := newStage(t)
		s.send(wire.Claude, "1", "big-1", false)
		n := 1
		if itself {
			s.says(`{"type":"system","subtype":"init","session_id":"talk"}`, answer("big-1"), serves, turned)
			s.over(n)
			s.says(`{"type":"system","subtype":"init","session_id":"talk"}`)
			s.until("it began a turn", func() bool { return s.h.Working("s") })
			n++
		}
		s.h.Bind("s", anew)
		s.says(answer("big-1"))
		s.until("it goes on", func() bool { return len(s.seen(wire.Text)) == n })
		if _, ended := s.last().heard(); ended {
			t.Fatalf("by itself %v: the turn was cut off", itself)
		}
		s.says(turned)
		s.over(n)
		s.until("it is gone", func() bool { return s.h.get("s") == nil })
		if got := s.seen(wire.Stopped); len(got) > 0 {
			t.Errorf("by itself %v: %q", itself, got)
		}
	}
}
