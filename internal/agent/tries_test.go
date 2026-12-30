package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

var bothAgents = []string{wire.Claude, wire.OpenAI}

// atWork is a session in the middle of a turn, and quiet.
func atWork(t *testing.T, kind string) *run {
	r := newHeld(t, kind, wire.Asks).r
	r.feed = &feed{}
	return r
}

func (r *run) set(f func()) {
	r.work.Lock()
	defer r.work.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	f()
}

func anyone(string) bool { return true }

// A new reason in quiet needs a kind, or it would be among the others without a word.
func TestEveryReasonHasAKind(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "state.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	ast.Inspect(f, func(x ast.Node) bool {
		v, is := x.(*ast.ValueSpec)
		if !is || !strings.HasPrefix(v.Names[0].Name, "not") || len(v.Values) != 1 {
			return true
		}
		why, _ := strconv.Unquote(v.Values[0].(*ast.BasicLit).Value)
		if n++; tryKinds[why] == "" {
			t.Errorf("%s has no kind in tryKinds", v.Names[0].Name)
		}
		return true
	})
	if n != len(tryKinds) || n < 15 {
		t.Errorf("%d reasons and %d kinds", n, len(tryKinds))
	}
}

func TestATry(t *testing.T) {
	summary := func(r *run) { r.now.compact = true }
	tool := func(r *run) { r.under = []request{{}} }
	person := func(r *run) { r.asks["1"] = question{} }
	merge := func(r *run) { r.under, r.asks["1"] = []request{{}}, question{done: make(chan Said)} } // a no has more to do than say so
	question := func(r *run) { r.asks["1"] = question{done: make(chan Said), within: true} }
	stop := func(r *run) { r.halted = true }
	free := func(r *run) {
		r.now.compact, r.under, r.halted = false, nil, false
		clear(r.asks)
	}
	ends := func(r *run) { r.deaf, r.stdin, r.turns, r.begun = true, nil, 0, false; delete(r.host.all, r.session) }
	type then struct {
		after time.Duration
		do    func(r *run)
	}
	for _, kind := range bothAgents {
		for name, c := range map[string]struct {
			at     func(r *run)
			then   []then
			waited bool
			held   string
			took   time.Duration
		}{
			"it waits for a person": {at: person},
			"it waits, with a command": {at: func(r *run) {
				person(r)
				r.pause.steps = map[string]*step{"2": {id: "2", tool: "Bash", state: stepGoes}}
			}},
			"a question about a merge":      {merge, nil, true, TryQuestion, 15 * time.Second},
			"a merge that gets its answer":  {merge, []then{{time.Second, free}}, true, "", time.Second},
			"a yes, and then a tool":        {merge, []then{{time.Second, func(r *run) { free(r); tool(r) }}}, true, TryTool, 15 * time.Second},
			"a summary, and then a merge":   {summary, []then{{time.Second, func(r *run) { free(r); merge(r) }}}, true, TryQuestion, 15 * time.Second},
			"quiet":                         {took: 0},
			"a summary that ends in time":   {summary, []then{{14 * time.Second, free}}, true, "", 14 * time.Second},
			"a summary that ends too late":  {summary, []then{{16 * time.Second, free}}, true, TrySummary, 15 * time.Second},
			"a tool":                        {tool, nil, true, TryTool, 15 * time.Second},
			"a tool that ends":              {tool, []then{{time.Second, free}}, true, "", time.Second},
			"a question":                    {question, nil, true, TryQuestion, 15 * time.Second},
			"a stop":                        {stop, nil, true, TryOther, 15 * time.Second},
			"a start":                       {func(r *run) { r.feed.fresh.Store(true) }, nil, true, TryOther, 15 * time.Second},
			"a tool, and then a summary":    {tool, []then{{10 * time.Second, func(r *run) { free(r); summary(r) }}}, true, TrySummary, 15 * time.Second},
			"its turn ends during the try":  {summary, []then{{time.Second, func(r *run) { free(r); r.turns, r.begun = 0, false }}}, true, "", time.Second},
			"its agent ends during the try": {summary, []then{{time.Second, ends}}, true, TryOther, 15 * time.Second},
		} {
			t.Run(kind+" "+name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r, began := atWork(t, kind), time.Now()
					if c.at != nil {
						c.at(r)
					}
					for _, x := range c.then {
						time.AfterFunc(x.after, func() { r.set(func() { x.do(r) }) })
					}
					n, waiting := 0, slices.Contains([]string{"it waits for a person", "a question about a merge", "a merge that gets its answer", "a yes, and then a tool"}, name)
					r.try(t.Context(), anyone, func(got Tried) {
						if n++; got != (Tried{At: began, Agent: kind, Waiting: waiting, Waited: c.waited, Held: c.held}) {
							t.Errorf("%+v", got)
						}
					})
					if took := time.Since(began); n != 1 || took < c.took || took > c.took+2*tryAgain {
						t.Errorf("%d counted, after %v", n, took)
					}
					time.Sleep(time.Minute)
				})
			})
		}
	}
}

func TestWhatIsNoTry(t *testing.T) {
	for name, c := range map[string]struct {
		set func(r *run)
		may func(n int) bool // the how manieth time that it is asked
	}{
		"no work":                {set: func(r *run) { r.turns, r.begun = 0, false }},
		"an own model":           {set: func(r *run) { r.account.Kind = wire.Own }},
		"a sandbox":              {set: func(r *run) { r.box = &noPlace{} }},
		"it may not":             {may: func(int) bool { return false }},
		"it may not at the end":  {may: func(n int) bool { return n == 1 }},
		"a mistake in the count": {may: func(int) bool { panic("made-up") }},
		"the app ends":           {set: func(r *run) { r.host.closing.Store(true) }},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, n := atWork(t, wire.Claude), 0
				if c.set != nil {
					c.set(r)
				}
				r.try(t.Context(), func(string) bool { n++; return c.may == nil || c.may(n) }, func(got Tried) { t.Errorf("%+v", got) })
				if _, ok := r.glance(); !ok {
					t.Error("a lock is still held")
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) { // the same while it waits
		r := atWork(t, wire.Claude)
		r.now.compact = true
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		began := time.Now()
		r.try(ctx, anyone, func(got Tried) { t.Errorf("%+v", got) })
		if took := time.Since(began); took > 2*time.Second {
			t.Errorf("it held up the end of the app for %v", took)
		}
	})
}

// Each moment of work has the same chance, whatever the session does: this one makes a
// summary of a minute in each five, and waits for a person in another one. The other one hardly works, and the third one never.
func TestTheMomentsAreAnyMoment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := atWork(t, wire.Claude)
		h := r.host
		rare, idle := atWork(t, wire.OpenAI), atWork(t, wire.OpenAI)
		rare.host, rare.session, rare.turns = h, "rare", 0
		idle.host, idle.session, idle.turns = h, "idle", 0
		h.all["rare"], h.all["idle"] = rare, idle

		const hours = 300
		ctx, cancel := context.WithTimeout(t.Context(), hours*time.Hour)
		defer cancel()
		go func() {
			for i := 0; ctx.Err() == nil; i++ {
				time.Sleep(time.Minute)
				r.set(func() {
					r.now.compact = i%5 == 0
					if delete(r.asks, "1"); i%5 == 2 { // it waits for a person
						r.asks["1"] = question{}
					}
				})
				rare.set(func() { rare.turns = map[bool]int{true: 1}[i%10 == 0] })
			}
		}()
		var mu sync.Mutex
		var all, waited, held, waiting, few float64
		h.TryNowAndThen(ctx, anyone, func(x Tried) {
			mu.Lock()
			defer mu.Unlock()
			if x.Agent == wire.OpenAI {
				few++
				return
			}
			all++
			if x.Waiting {
				waiting++
			}
			if x.Waited {
				waited++
			}
			if x.Held != "" {
				held++
			}
		})
		time.Sleep(time.Minute)
		mu.Lock()
		defer mu.Unlock()
		for what, x := range map[string][3]float64{ // about six times what chance does
			"tries for each ten minutes":              {all / (6 * hours), 0.85, 1.15},
			"tries of the one that works a tenth":     {few / (6 * hours), 0.05, 0.15},
			"share that was not quiet at once":        {waited / all, 0.14, 0.26},
			"share that began while it waited":        {waiting / all, 0.14, 0.26},
			"share that was not quiet for 15 seconds": {held / all, 0.10, 0.20},
		} {
			if x[0] < x[1] || x[0] > x[2] {
				t.Errorf("%s: %.3f, not between %v and %v", what, x[0], x[1], x[2])
			}
		}
	})
}

// A session only waits if nothing runs beside the question, as the agents really tell it.
func TestWhenASessionOnlyWaits(t *testing.T) {
	item := func(id string) string {
		return fmt.Sprintf(`{"method":"item/started","params":{"threadId":"t","item":{"type":"commandExecution","id":%q,"command":"ask it"}}}`, id)
	}
	const ask, look = `{"command":"ask it"}`, `{"prompt":"look"}`
	by := func(l string) string {
		return strings.NewReplacer(`"input":{"tool_name"`, `"input":{"agent_id":"a","tool_name"`, `"subtype":"can_use_tool"`, `"subtype":"can_use_tool","agent_id":"a"`).Replace(l)
	}
	began := func(id string) string { return use(id, "Agent", look) }
	helper := func(id, use, behind string) []string {
		return []string{began(use), hooked(use, "Agent", look), mayI(use, "Agent", look),
			fmt.Sprintf(`{"type":"system","subtype":"task_started","task_id":%q,"tool_use_id":%q,"task_type":"local_agent","description":"look","is_backgrounded":%s}`, id, use, behind)}
	}
	asks := []string{by(hooked("3", "Bash", ask)), by(mayI("3", "Bash", ask))}
	for name, c := range map[string]struct {
		kind  string
		lines []string
		want  bool
	}{
		"nothing asked":                {wire.Claude, nil, false},
		"a question":                   {wire.Claude, []string{use("1", "Bash", ask), hooked("1", "Bash", ask), mayI("1", "Bash", ask)}, true},
		"with a command":               {wire.Claude, []string{use("2", "Bash", makeIt), hooked("2", "Bash", makeIt), mayI("2", "Bash", makeIt), use("1", "Bash", ask), hooked("1", "Bash", ask), mayI("1", "Bash", ask)}, false},
		"a helper asks":                {wire.Claude, slices.Concat(helper("a", "1", "false"), asks), true},
		"a helper asks, another works": {wire.Claude, slices.Concat(helper("a", "1", "false"), helper("b", "2", "false"), asks), false},
		"a helper in the background":   {wire.Claude, slices.Concat(helper("a", "1", "true"), asks), false},
		"a command in the background": {wire.Claude, []string{use("2", "Bash", makeIt), hooked("2", "Bash", makeIt), mayI("2", "Bash", makeIt),
			`{"type":"system","subtype":"task_started","task_id":"c","tool_use_id":"2","task_type":"local_bash","description":"make it","is_backgrounded":true}`, result("2"),
			use("1", "Bash", ask), hooked("1", "Bash", ask), mayI("1", "Bash", ask)}, false},
		"codex: a question":            {wire.OpenAI, []string{item("i1"), wants(wire.OpenAI, 1, "ask it")}, true},
		"codex: a question, two steps": {wire.OpenAI, []string{item("i2"), item("i1"), wants(wire.OpenAI, 1, "ask it")}, false},
	} {
		x := newHeld(t, c.kind, wire.Asks)
		x.r.feed = &feed{}
		x.h.Decide = func(_ string, a Action) string {
			return map[bool]string{true: wire.Asks, false: wire.Yes}[strings.Contains(a.Command, "ask")]
		}
		x.says(c.lines...)
		if got, ok := x.r.glance(); !ok || got.waiting != c.want || !got.works {
			t.Errorf("%s: %+v, %v; %d questions", name, got, ok, len(x.r.asks))
		}
	}
	both(t, func(t *testing.T, kind string) { // tools of Workmate
		for name, c := range map[string]struct {
			no    string
			tools int
			run   bool // the last one does something
			why   string
		}{"a push": {no: "refused", tools: 1}, "a merge": {tools: 1, why: notWords}, "with a tool that runs": {"refused", 2, true, notTool}} {
			p, more := partedOf(t, kind), make(chan struct{})
			var n atomic.Int32
			h := p.h
			h.Call = func(session, _, _ string, _ json.RawMessage) Reply {
				if int(n.Add(1)) == c.tools && c.run {
					<-more
				} else {
					h.AnsweredOr(session, "", wire.Event{Tool: "Merge"}, c.no)
				}
				return Reply{Text: "done"}
			}
			for i := range c.tools {
				if id := fmt.Sprint(i + 5); kind != wire.OpenAI { // Codex says it in one line
					p.tape.says(use(id, ownTools+"push", "{}") + "\n" + mayI(id, ownTools+"push", "{}") + "\n")
				}
				p.tape.says(pushes(kind, i+5) + "\n")
			}
			asked := c.tools
			if c.run {
				asked--
			}
			p.until("all began", func(r *run) bool { return int(n.Load()) == c.tools && len(r.asks) == asked })
			p.until(name, func(r *run) bool { return r.quiet() == c.why })
			p.run().set(func() {
				if got := p.run().onlyWaits(); got == c.run {
					t.Errorf("%s: %v", name, got)
				}
			})
			close(more)
			for _, id := range p.asks {
				h.Answer("s", id, false, true)
			}
			p.settle()
		}
	})
}

// A look never stands in line for a lock, and keeps none.
func TestALookWaitsForNobody(t *testing.T) {
	r := atWork(t, wire.Claude)
	for name, l := range map[string]sync.Locker{"work": &r.work, "the host": &r.host.mu, "the session": &r.mu} {
		l.Lock()
		if _, ok := r.glance(); ok { // it would never come back if it waited
			t.Errorf("%s: it looked without the lock", name)
		}
		l.Unlock()
		if x, ok := r.glance(); x != (sight{works: true}) || !ok {
			t.Errorf("%s: %+v, %v", name, x, ok)
		}
	}
	synctest.Test(t, func(t *testing.T) { // a line that takes long is no answer yet
		r := atWork(t, wire.Claude)
		r.work.Lock()
		time.AfterFunc(5*time.Second, r.work.Unlock)
		if got, works := r.tried(t.Context()); !works || got.Waited || got.Held != "" {
			t.Errorf("%+v, %v", got, works)
		}
		r.now.compact = true // also not if it would not be quiet
		for name, l := range map[string]sync.Locker{"work": &r.work, "the host": &r.host.mu, "the session": &r.mu} {
			l.Lock()
			began := time.Now()
			r.try(t.Context(), anyone, func(got Tried) { t.Errorf("%s: nobody saw whether it worked, and it counts: %+v", name, got) })
			if took := time.Since(began); took < trySoon {
				t.Errorf("%s: it gave up after %v", name, took)
			}
			l.Unlock()
		}
	})
}

// TestLookingChangesNothing plays each recording twice, and one of them is looked at all
// the time, and surely once after each line. After that both said the same, in the same order, gave the agent the same
// and have the same state.
func TestLookingChangesNothing(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("testdata", "*.jsonl"))
	if len(files) == 0 {
		t.Fatal("no recordings")
	}
	for _, file := range files {
		t.Run(strings.TrimSuffix(filepath.Base(file), ".jsonl"), func(t *testing.T) {
			t.Parallel()
			one, more := newPlayer(t), newPlayer(t)
			stop, over := make(chan struct{}), make(chan struct{})
			go func() { // while a line is handled
				defer close(over)
				for {
					select {
					case <-stop:
						return
					case <-time.After(20 * time.Microsecond):
					}
					if r := more.run(); r != nil {
						r.glance()
					}
				}
			}()
			defer func() { close(stop); <-over }()
			for _, x := range readRecording(t, file) {
				if x.Event != nil || x.In != "" {
					continue
				}
				one.step(x)
				more.step(x)
				for r, end := more.run(), time.Now().Add(time.Minute); r != nil; time.Sleep(20 * time.Microsecond) {
					if _, ok := r.glance(); ok { // the other looks can have the locks just now
						break
					} else if time.Now().After(end) {
						t.Fatalf("no look after line %d", x.recorded)
					}
				}
				same(t, x, 0, one, more)
			}
		})
	}
}
