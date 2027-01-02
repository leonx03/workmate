package agent

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/leonx03/workmate/internal/wire"
)

// ---- Every field has a place ----

const (
	stored = "stored"
	again  = "made again"
	empty  = "empty when quiet"
)

// places says of each field what happens with it when another app goes on with a
// session. docs/plan.md says why.
var places = map[reflect.Type]map[string]string{
	reflect.TypeFor[run](): {
		"session": stored, "folder": stored, "account": stored, "notes": stored, "anew": stored, "tools": stored, "model": stored, "only": stored, "size": stored, "temp": stored, "asks": stored, "stale": stored, "leaves": stored,
		"turns": stored, "begun": stored, "now": stored, "context": stored, "told": stored, "low": stored, "over": stored, "began": stored, "halts": stored, "under": stored,
		"p": stored, "gauge": stored, "pause": stored, "heard": stored,
		"given":  again,  // what the agent did not get yet comes with the next message
		"joined": stored, // what the agent has of it; the server sends the others again
		"queue":  again,  // the server sends those messages again; only a summary that Workmate wants itself is stored
		"host":   again, "group": again, "feed": again, "stdin": again, "idle": again, "mu": again, "work": again, "gone": again,
		"upto": empty, "again": empty, // of no use any more, once the agent took all of the message
		"latest": empty, // once the agent has its notes
		"ending": empty, "ended": empty, "wrong": empty, "deaf": empty, "held": empty, "halted": empty, "box": empty, "laying": empty,
	},
	reflect.TypeFor[turn](): {
		"id": stored, "text": stored, "model": stored, "effort": stored, "room": stored, "compact": stored, "own": stored, "since": stored, "said": stored, "with": stored,
		"images": empty, "wakes": empty, // not of a turn that began; stored with a message that waits
		"joins": again, "told": again, // for a message that waits
		"shut":   empty, // while its end waits
		"before": empty, // of no use any more, once the agent took all of the message
		"job":    again, // with the message, if that comes again
		"again":  again, // the server sees that it is missing, and sends it with the next one
	},
	reflect.TypeFor[waiting](): {"turn": stored, "name": stored, "has": stored, "now": stored, "stop": stored, "call": stored, "back": empty},
	reflect.TypeFor[question](): {
		"helper": stored,
		"rest":   stored, "raw": stored, "kinds": stored, "here": stored, "act": stored, "hash": stored, "got": stored, "ev": stored, "name": stored, "step": stored, "text": stored, "at": stored,
		"no": stored, "alone": stored, "done": again, "after": again, "looks": empty, "within": empty,
	},
	reflect.TypeFor[request](): {"later": stored, "ask": stored, "again": again, "tool": again, "what": again, "begin": again, "used": again, "over": again, "yes": empty}, // or of a question that is not asked any more

	reflect.TypeFor[later](): {"id": stored, "line": stored},
	reflect.TypeFor[claude](): {
		"model": stored, "effort": stored, "conversation": stored, "brief": stored, "used": stored, "each": stored, "greeted": stored, "manual": stored, "unsized": stored, "asked": stored,
		"at": stored, "shown": stored, "shells": stored, "behind": stored, "sent": stored, "tells": stored, "began": stored, "first": stored,
		"older": stored, "now": stored, "over": stored, "problem": stored,
		"still": empty, // only while a message whose files failed ends, and in a sandbox
		"r":     again, "summary": empty, "guess": empty, "failed": empty, "end": empty,
	},
	reflect.TypeFor[codex](): {
		"n": stored, "calls": stored, "thread": stored, "turn": stored, "edits": stored, "paths": stored, "totals": stored, "last": stored, "prefix": stored,
		"shown": stored, "ends": stored, "woken": stored, "own": stored, "open": stored, "cutting": stored, "names": stored, "older": stored,
		"asides": stored, // that have their answer: their copy of the conversation still gets a no to all it asks
		"r":      again, "job": empty, "waiting": empty, "summary": empty,
	},
	reflect.TypeFor[aside](): {"id": stored, "question": stored, "call": stored, "thread": stored, "turn": stored, "text": stored, "over": stored},
	reflect.TypeFor[pausing](): {
		"steps": stored, "tasks": stored, "later": stored, "left": stored, "finished": stored, "notes": stored, "missed": stored,
		"idles": again, "parking": empty, "atOnce": empty, "lose": empty, "ended": empty, "lost": empty, "looks": empty,
	},
	reflect.TypeFor[step](): {
		"id": stored, "tool": stored, "text": stored, "since": stored, "state": stored, "parent": stored, "helper": stored, "outer": stored, "left": stored, "output": stored,
		"ran": stored, "moved": stored,
	},
	reflect.TypeFor[task](): {
		"id": stored, "use": stored, "kind": stored, "text": stored, "parent": stored, "behind": stored, "since": stored, "output": stored, "recent": stored,
	},
	reflect.TypeFor[output]():  {"sign": stored, "tail": stored, "known": stored, "size": stored, "asked": stored, "at": stored, "mute": stored},
	reflect.TypeFor[remains](): {"id": stored, "text": stored, "since": stored, "before": stored, "looked": stored, "let": stored},
	reflect.TypeFor[gauge](): {
		"t": stored, "on": stored, "awake": stored, "asks": stored, "since": stored, "began": stored, "tools": stored, "line": stored, "wrote": stored, "quiet": stored,
		"mu": again, "now": again, "packing": empty,
	},
	reflect.TypeFor[running](): {"at": stored, "asked": stored, "name": stored},
	reflect.TypeFor[Host](): {
		"beside": stored,
		"Claude": again, "Codex": again, "Env": again, "Emit": again, "Decide": again, "Kinds": again, "Why": again, "Real": again, "After": again, "Keeper": again, "Tools": again,
		"Call": again, "Begin": again, "Dropped": again, "Reach": again, "Read": again, "Back": again, "Mark": again, "Thinks": again, "Looks": again, "GiveBack": again, "GiveTime": again, "GiveEvery": again, "trial": again, "Holder": again, "Private": again, "Bare": again, "holding": again,
		"mu": again, "all": again, "talks": again, "stage": again, "since": again,
		"closing": empty,
	},
}

func TestEveryFieldHasAPlace(t *testing.T) {
	for typ, list := range places {
		for i := range typ.NumField() {
			f := typ.Field(i)
			if list[f.Name] == "" {
				t.Errorf("%s.%s: what happens with it when another app goes on with the session? Say so in places, in state.go and in the plan", typ, f.Name)
			}
			for in := f.Type; ; in = in.Elem() { // what is stored can hold more
				if in.Kind() == reflect.Struct && list[f.Name] == stored && places[in] == nil && in.PkgPath() == typ.PkgPath() {
					for j := range in.NumField() {
						if !in.Field(j).IsExported() {
							t.Errorf("%s has fields of its own, so it needs a place for those", in)
							break
						}
					}
				}
				if k := in.Kind(); k != reflect.Pointer && k != reflect.Slice && k != reflect.Map {
					break
				}
			}
		}
		for name := range list {
			if _, there := typ.FieldByName(name); !there {
				t.Errorf("%s has no field %s any more", typ, name)
			}
		}
	}
}

// field gives a field that can be read and set, also if it has a small letter.
func field(v reflect.Value, i int) reflect.Value {
	f := v.Field(i)
	return reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
}

// fill gives everything that is stored a value of its own.
func fill(v reflect.Value, n *int) {
	*n++
	switch v.Interface().(type) {
	case time.Time:
		v.Set(reflect.ValueOf(time.Unix(1_700_000_000+int64(*n), int64(*n)).UTC()))
		return
	case json.RawMessage:
		v.SetBytes(fmt.Appendf(nil, `{"n":%d}`, *n))
		return
	case Account:
		v.Set(reflect.ValueOf(Account{ID: "a", Kind: wire.Own}))
		return
	case Tool:
		v.Set(reflect.ValueOf(Tool{Name: "push"}))
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(fmt.Sprint("text", *n))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64, reflect.Int32:
		v.SetInt(int64(*n))
	case reflect.Uint64, reflect.Uint8:
		v.SetUint(uint64(*n % 200))
	case reflect.Pointer:
		if v.Type().Elem() != reflect.TypeFor[Job]() {
			v.Set(reflect.New(v.Type().Elem()))
			fill(v.Elem(), n)
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0), n)
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		key, one := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(key, n)
		fill(one, n)
		v.SetMapIndex(key, one)
	case reflect.Struct:
		for i := range v.NumField() {
			if list := places[v.Type()]; list == nil || list[v.Type().Field(i).Name] == stored {
				fill(field(v, i), n)
			}
		}
	}
}

// unlike are the fields that differ while nothing is lost.
var unlike = map[string]bool{"run.upto": true, "run.again": true, "question.alone": true, "request.ask": true}

// dump writes down all fields of a run, but not what is made again. Without exact it
// leaves out when things were.
func dump(v reflect.Value, name string, exact bool, out *[]string) {
	say := func(x any) { *out = append(*out, fmt.Sprintf("%s = %v", name, x)) }
	switch x := v.Addr().Interface().(type) { // without a copy, because of the locks
	case *time.Time:
		if exact {
			say(x.UnixNano())
		} else {
			say(!x.IsZero())
		}
		return
	case *Account:
		say(x.ID + x.Kind)
		return
	case *Tool:
		say(x.Name)
		return
	case *[]byte:
		say(string(*x))
		return
	case *json.RawMessage:
		say(string(*x))
		return
	case *wire.Turn:
		if turn := *x; exact {
			say(fmt.Sprintf("%+v", turn))
		} else {
			say(fmt.Sprintf("%+v", timeless(turn)))
		}
		return
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			say("nothing")
			return
		}
		if v = v.Elem(); v.Kind() == reflect.Pointer { // what was in an interface
			v = v.Elem()
		}
		dump(v, name, exact, out)
	case reflect.Slice:
		for i := range v.Len() {
			dump(v.Index(i), fmt.Sprintf("%s[%d]", name, i), exact, out)
		}
	case reflect.Map:
		say(v.IsNil())
		keys := v.MapKeys()
		slices.SortFunc(keys, func(a, b reflect.Value) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
		for _, k := range keys {
			one := reflect.New(v.Type().Elem()).Elem()
			one.Set(v.MapIndex(k))
			dump(one, fmt.Sprintf("%s[%v]", name, k), exact, out)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Type().Field(i)
			at := v.Type().Name() + "." + f.Name
			if places[v.Type()][f.Name] == again || unlike[at] {
				continue
			}
			if !exact && (at == "gauge.quiet" || at == "running.asked") {
				continue
			}
			dump(field(v, i), name+"."+f.Name, exact, out)
		}
	case reflect.Func, reflect.Chan:
		say(!v.IsNil())
	default:
		say(v.Interface())
	}
}

// of gives the fields of a run, one on each line.
func of(r *run, exact bool) []string {
	r.work.Lock()
	defer r.work.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []string{}
	dump(reflect.ValueOf(r).Elem(), "run", exact, &out)
	return out
}

// differs gives the first line in which two lists differ.
func differs(got, want []string) string {
	for i := range max(len(got), len(want)) {
		g, w := "nothing", "nothing"
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if g != w {
			return fmt.Sprintf("line %d is\n%s\nand not\n%s", i, g, w)
		}
	}
	return ""
}

// full is a session in which each stored field has a value of its own.
func full(h *Host, kind string) *run {
	r, n := &run{host: h, feed: &feed{}}, 0
	c, x := &claude{r: r}, &codex{r: r}
	fill(reflect.ValueOf(c).Elem(), &n)
	fill(reflect.ValueOf(x).Elem(), &n)
	v := reflect.ValueOf(r).Elem()
	for i := range v.NumField() {
		if name := v.Type().Field(i).Name; places[v.Type()][name] == stored && name != "p" {
			fill(field(v, i), &n)
		}
	}
	r.account.Kind = kind
	if r.p = c; kind == wire.OpenAI {
		r.p = x
	}
	r.queue = []turn{{text: "keep this", model: "m", compact: true, own: true, since: time.Unix(5, 0).UTC(), said: time.Unix(6, 0).UTC()}}
	r.turns = 2
	for id, x := range r.pause.steps {
		x.id = id
	}
	for id, x := range r.pause.tasks {
		x.id = id
	}
	for _, q := range r.asks {
		if q.got != nil {
			q.got.All = false // this one is only in memory, so it never comes back; see TestAYesForAllIsNotStored
		}
		if q.act != nil {
			q.act.Temp = "" // the run says it, each time that it asks something
		}
	}
	r.feed.in, r.feed.out = 7, 7
	return r
}

// bothKinds are accounts for Claude Code and for Codex.
var bothKinds = []string{wire.Own, wire.OpenAI}

var ownAccount = []Account{{ID: "a", Kind: wire.Own}, {ID: "a", Kind: wire.OpenAI}}

func both(t *testing.T, test func(t *testing.T, kind string)) {
	for _, kind := range bothKinds {
		t.Run(kind, func(t *testing.T) { test(t, kind) })
	}
}

// TestAYesForAllIsNotStored: an update gives the next app the question and its answer, without that.
func TestAYesForAllIsNotStored(t *testing.T) {
	both(t, func(t *testing.T, kind string) {
		r, some := full(&Host{}, kind), false
		for _, q := range r.asks {
			if q.got != nil {
				q.got.All, some = true, true
			}
		}
		p, _, err := r.pack()
		if err != nil || !some {
			t.Fatal(err, some)
		}
		n, err := new(Host).unpack(p, ownAccount, []Tool{{Name: "push"}}, &view{})
		if err != nil {
			t.Fatal(err)
		}
		for id, q := range n.asks {
			if q.got != nil && q.got.All {
				t.Errorf("%s has it", id)
			}
		}
	})
}

func TestWhatIsStoredComesBack(t *testing.T) { both(t, comesBack) }

func comesBack(t *testing.T, kind string) {
	r := full(&Host{}, kind)
	r.host.beside.Store(9)
	want := of(r, true)
	p, _, err := r.pack()
	if err != nil {
		t.Fatal(err)
	}
	h := &Host{After: func(string, Action) Afterwards { return func() ([]string, bool) { return nil, true } }}
	h.beside.Store(3)
	n, err := h.unpack(p, ownAccount, []Tool{{Name: "push"}}, &view{})
	if err != nil {
		t.Fatal(err)
	}
	if d := differs(of(n, true), want); d != "" {
		t.Error(d)
	}
	if !reflect.DeepEqual(n.queue, r.queue) {
		t.Errorf("the summary that waited: %+v", n.queue)
	}
	if h.beside.Load() != 9 {
		t.Errorf("a question beside the work could get a number twice: %d", h.beside.Load())
	}
	if again, _, err := n.pack(); err != nil || !bytes.Equal(again.data, p.data) {
		t.Errorf("packed again it is another one: %v", err)
	}
}

// Each field that is empty when a session is quiet keeps it from being packed.
func TestWhenASessionIsNotQuiet(t *testing.T) {
	withCodex := func(set func(c *codex)) func(r *run) {
		return func(r *run) {
			c := &codex{r: r, thread: "t"}
			set(c)
			r.p = c
		}
	}
	closed, other, asks := &feed{closed: true}, &feed{}, question{done: make(chan Said), no: "no"}
	other.fresh.Store(true)
	for name, c := range map[string]struct {
		why string
		set func(r *run)
	}{
		"nothing": {"", func(r *run) {}},
		"a step and a helper": {"", func(r *run) {
			r.pause.steps = map[string]*step{"1": {id: "1", tool: "Bash", state: stepGoes}}
			r.pause.tasks = map[string]*task{"2": {id: "2"}}
		}},
		"a question":        {"", func(r *run) { r.asks["1"] = question{} }},
		"a held step":       {"", func(r *run) { r.pause.later = []later{{"1", nil}} }},
		"another kind":      {notKind, func(r *run) { r.p = nil }},
		"codex":             {"", withCodex(func(c *codex) { c.turn, c.calls = "u", map[string]string{"1": "turn/start"} })},
		"codex that starts": {notReady, withCodex(func(c *codex) { c.thread = "" })},
		"codex.waiting":     {notReady, withCodex(func(c *codex) { c.waiting = &turn{} })},
		"codex.summary":     {notSummary, withCodex(func(c *codex) { c.summary = &wire.Event{} })},
		"codex.asides":      {notBeside, withCodex(func(c *codex) { c.asides = []*aside{{thread: "copy"}} })},
		"a copy that comes": {notBeside, withCodex(func(c *codex) { c.asides = []*aside{{over: true, call: "4"}} })},
		"a copy that is over": {"", withCodex(func(c *codex) {
			c.asides = []*aside{{over: true, call: "4", thread: "copy"}, {over: true}}
		})},
		"box":                {notBox, func(r *run) { r.box = &noPlace{} }},
		"ending":             {notThere, func(r *run) { r.ending.Store(true) }},
		"ended":              {notThere, func(r *run) { r.ended = "x" }},
		"deaf":               {notThere, func(r *run) { r.deaf = true }},
		"stdin":              {notThere, func(r *run) { r.stdin = nil }},
		"parking":            {notThere, func(r *run) { r.pause.parking = true }},
		"atOnce":             {notThere, func(r *run) { r.pause.atOnce = true }},
		"lose":               {notThere, func(r *run) { r.pause.lose = []string{"x"} }},
		"pause.ended":        {notThere, func(r *run) { r.pause.ended = []string{"x"} }},
		"lost":               {notThere, func(r *run) { r.pause.lost = true }},
		"closing":            {notThere, func(r *run) { r.host.closing.Store(true) }},
		"fresh":              {notReady, func(r *run) { r.feed = other }},
		"held":               {notHeld, func(r *run) { r.held = 1 }},
		"halted":             {notHalted, func(r *run) { r.halted = true }},
		"compact":            {notSummary, func(r *run) { r.now.compact = true }},
		"summary":            {notSummary, func(r *run) { r.p.(*claude).summary = &wire.Event{} }},
		"guess":              {notSummary, func(r *run) { r.p.(*claude).guess = true }},
		"failed":             {notSummary, func(r *run) { r.p.(*claude).failed = "x" }},
		"end":                {notSummary, func(r *run) { r.p.(*claude).end = func() {} }},
		"packing":            {notSummary, func(r *run) { r.gauge.on, r.gauge.packing = true, true }},
		"looks":              {notBeside, func(r *run) { r.pause.looks = map[string]chan string{"1": nil} }},
		"question.looks":     {notLook, func(r *run) { r.asks["1"] = question{looks: true} }},
		"within":             {notWithin, func(r *run) { r.asks["1"] = question{done: make(chan Said), within: true} }},
		"a nameless message": {notNamed, func(r *run) { r.queue = []turn{{text: "x"}} }},
		"a named message":    {"", func(r *run) { r.queue = []turn{{id: "1"}, {own: true}} }},
		"not taken":          {notSent, func(r *run) { r.feed = &feed{busy: make(chan struct{})} }},
		"closed":             {notSent, func(r *run) { r.feed = closed }},
		"a tool":             {notTool, func(r *run) { r.under = []request{{}} }},
		"a tool that asks":   {"", func(r *run) { r.under, r.asks["1"] = []request{{}}, asks }},
		"a tool of which a no is more than words": {notWords, func(r *run) {
			r.under, r.asks["1"] = []request{{}}, question{done: make(chan Said)}
		}},
		"a tool that did not begin again": {"", func(r *run) {
			r.under, r.asks["1"] = []request{{ask: "1"}}, question{alone: true}
		}},
		"a tool that goes on after a yes": {notTool, func(r *run) { r.under = []request{{again: true, yes: &yes{}}} }},
		"after a yes, while an earlier question is known": {notTool, func(r *run) {
			r.under, r.asks["1"] = []request{{again: true}}, question{alone: true}
		}},
		"after a yes, while another tool asks": {notTool, func(r *run) {
			r.under, r.asks["1"] = []request{{again: true, yes: &yes{}}, {}}, asks
		}},
		"after a yes, but it asks something else": {"", func(r *run) {
			r.under, r.asks["1"] = []request{{again: true, yes: &yes{}}}, asks
		}},
		"after a yes, while it waits": {notTool, func(r *run) {
			r.under, r.pause.idles = []request{{again: true, yes: &yes{}}}, 1
		}},
		"a tool that waits": {"", func(r *run) { r.under, r.pause.idles = []request{{}}, 1 }},
		"one of two asks":   {notTool, func(r *run) { r.under, r.asks["1"] = []request{{}, {}}, asks }},
		"one of two waits, and the other did not begin again": {"", func(r *run) {
			r.under, r.asks["1"], r.pause.idles = []request{{ask: "1"}, {}}, question{alone: true}, 1
		}},
		"one of two runs, and the other did not begin again": {notTool, func(r *run) {
			r.under, r.asks["1"] = []request{{ask: "1"}, {}}, question{alone: true}
		}},
		"two that are the same ask": {"", func(r *run) {
			r.under, r.asks["1"], r.asks["2"] = []request{{what: "a"}, {what: "a"}}, asks, asks
		}},
		"two that differ ask": {notAlike, func(r *run) {
			r.under, r.asks["1"], r.asks["2"] = []request{{what: "a"}, {what: "b"}}, asks, asks
		}},
		"one asks and another one waits": {notAlike, func(r *run) {
			r.under, r.asks["1"], r.pause.idles = []request{{what: "a"}, {what: "b"}}, asks, 1
		}},
		"a question of a tool that is not there": {notAlike, func(r *run) { r.asks["1"] = asks }},
		"only the agent asks":                    {notTool, func(r *run) { r.under, r.asks["1"] = []request{{}}, question{} }},
	} {
		x := newHeld(t, wire.Claude, wire.Asks)
		x.r.feed = &feed{}
		c.set(x.r)
		if got := x.r.quiet(); got != c.why {
			t.Errorf("%s: %q, want %q", name, got, c.why)
		}
	}
}

// ---- Recorded conversations ----

// seenLine is one thing that happened in a recorded conversation. TestRecord of the
// package check makes these, with the real agents and the made-up model.
type seenLine struct {
	MS       int64
	Out, In  string
	Event    *wire.Event
	Do, ID   string
	Nth      int
	Text     string
	recorded int
}

func readRecording(t *testing.T, file string) (list []seenLine) {
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	in := bufio.NewReaderSize(f, 1<<20)
	for {
		b, err := in.ReadBytes('\n')
		if len(b) > 0 {
			x := seenLine{recorded: len(list) + 1}
			if err := json.Unmarshal(b, &x); err != nil {
				t.Fatalf("%s:%d: %v", file, x.recorded, err)
			}
			list = append(list, x)
		}
		if err != nil {
			return list
		}
	}
}

// tape is what an agent said. Each app has a view of it from some byte on.
type tape struct {
	mu   sync.Mutex
	more *sync.Cond
	said []byte
	over bool
	got  func(line string)
}

func newTape(got func(string)) *tape {
	x := &tape{got: got}
	x.more = sync.NewCond(&x.mu)
	return x
}

func (x *tape) says(s string) int64 {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.said = append(x.said, s...)
	x.more.Broadcast()
	return int64(len(x.said))
}

func (x *tape) part(from, to int64) []byte {
	x.mu.Lock()
	defer x.mu.Unlock()
	return bytes.Clone(x.said[from:to])
}

func (x *tape) ends() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.over = true
	x.more.Broadcast()
}

type view struct {
	*tape
	at     int64
	closed bool
	lines  int // how many its app handles before it waits for the next app, or 0
}

// handled hears of each line that it was. The app has no lock then, so a swap can come.
func (v *view) handled(int64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.lines == 0 {
		return
	}
	for v.lines--; v.lines == 0 && !v.closed; {
		v.more.Wait()
	}
}

func (v *view) Read(b []byte) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for !v.closed && !v.over && v.at >= int64(len(v.said)) {
		v.more.Wait()
	}
	if v.closed || v.at >= int64(len(v.said)) {
		return 0, io.EOF
	}
	n := copy(b, v.said[v.at:])
	v.at += int64(n)
	return n, nil
}

// leave ends a view, and gives how far it was read.
func (v *view) leave() int64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.closed = true
	v.more.Broadcast()
	return v.at
}

func (v *view) Write(b []byte) (int, error) {
	if v.got != nil {
		v.got(strings.TrimSpace(string(b)))
	}
	return len(b), nil
}
func (v *view) start() error                   { return nil }
func (v *view) started()                       {}
func (v *view) Close() error                   { return nil }
func (v *view) wait() exit                     { return exit{} }
func (v *view) kill()                          {}
func (v *view) programs() (map[int]bool, bool) { return nil, false }
func (v *view) memory() (uint64, bool)         { return 0, false }

// player plays what was recorded, in one app or in one after another.
type player struct {
	t      *testing.T
	h      *Host
	tape   *tape
	view   *view
	kind   string // of the account
	folder string
	texts  map[string]string
	back   []string
	why    map[string]int // how often it could not be replaced, and because of what
	swaps  int
	ahead  int  // of those, how often whole lines were read and not handled
	moves  bool // the agent goes on meanwhile, so the state before a swap is not known
	lines  int  // of each app after a swap: see view

	mu     sync.Mutex
	names  map[string]string
	events []string
	in     []string
	ids    []string // the names of the messages that the agent got
	asks   []string
	talk   string

	timed bool          // a tool of Workmate ends where the recording says, and not at once
	tool  chan struct{} // closed when the one that runs has ended

	ms, askedMS int64 // when this step was, and when the size was last asked
	asked       time.Time
}

func newPlayer(t *testing.T) *player {
	p := &player{t: t, kind: wire.Own, texts: map[string]string{}, why: map[string]int{}, names: map[string]string{}}
	p.tape = newTape(func(line string) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.in, p.ids = append(p.in, p.normal(line)), append(p.ids, messageName.FindAllString(line, -1)...)
	})
	p.h = p.app()
	p.h.trial = &trial{heard: func([]byte) {}, made: func(process) process {
		p.view = &view{tape: p.tape}
		return p.view
	}}
	t.Cleanup(func() { p.tape.ends() })
	return p
}

// app is the same as in check/through_test.go.
func (p *player) app() *Host {
	h := &Host{Claude: "made-up", Codex: "made-up",
		Emit: func(_ string, ev wire.Event) {
			p.mu.Lock()
			defer p.mu.Unlock()
			switch ev.Kind {
			case wire.Ask:
				p.asks = append(p.asks, ev.ID)
			case wire.Agent:
				p.talk = ev.ID
			}
			p.events = append(p.events, p.event(ev))
		},
		Dropped: func(_ string, ids []string) { p.back = append(p.back, ids...) },
		Decide: func(_ string, a Action) string {
			if a.What == wire.Write || strings.Contains(a.Command, "ask") {
				return wire.Asks
			}
			return wire.Yes
		},
		After: func(_ string, a Action) Afterwards {
			if a.What != wire.Write {
				return nil
			}
			return func() ([]string, bool) { return nil, true }
		},
		Real:  func(string, string) string { return "" },
		Tools: []Tool{{Name: "push", Description: "Pushes.", Always: true, Input: map[string]any{"type": "object", "properties": map[string]any{"branch": map[string]any{"type": "string"}}}}},
	}
	h.Call = func(session, _, _ string, input json.RawMessage) Reply {
		if got, _ := h.AnsweredOr(session, "", wire.Event{Tool: "Push", Text: string(input)}, "refused"); !got.OK {
			return Reply{Text: "refused"}
		}
		if p.timed {
			tool := make(chan struct{})
			p.mu.Lock()
			p.tool = tool
			p.mu.Unlock()
			<-tool
		}
		return Reply{Text: "pushed", OK: true}
	}
	return h
}

// pushed ends the tool that runs, if this is where it did: Claude Code gets the answer
// before Workmate tells of it, and Codex after that.
func (p *player) pushed(x seenLine) (ends bool) {
	ends = strings.Contains(x.In, `"pushed"`)
	if p.kind == wire.OpenAI {
		ends = x.Event != nil && x.Event.Kind == wire.Result && x.Event.Text == "pushed"
	}
	p.mu.Lock()
	tool := p.tool
	if ends {
		p.tool = nil
	}
	p.mu.Unlock()
	if ends && tool != nil {
		close(tool)
		p.settle()
	}
	return ends
}

var random = regexp.MustCompile(`(workmate-|left-)[a-z0-9]{26}|(initialize|get_context_usage|interrupt|set_model|apply_flag_settings|stop_task|codex-)\d{10,}`)

// messageName is of a message for Claude Code. It is another one each time, and older
// recordings have none.
var messageName = regexp.MustCompile(`(,"uuid":"|run\.p\.sent = )[0-9a-f-]{36}"?`)

func justName(s string) string { return strings.TrimSuffix(strings.TrimPrefix(s, `,"uuid":"`), `"`) }

// normal gives a random name a number, in the order in which those of its kind come.
// Not of all kinds together: events and input are written at the same time, so which
// of those two is first says nothing. The caller holds the lock.
func (p *player) normal(s string) string {
	return random.ReplaceAllStringFunc(messageName.ReplaceAllString(s, ""), func(s string) string {
		if p.names[s] == "" {
			kind := strings.TrimRight(s, "0123456789")[:4] + "#"
			n := 1
			for _, x := range p.names {
				if strings.HasPrefix(x, kind) {
					n++
				}
			}
			p.names[s] = fmt.Sprint(kind, n)
		}
		return p.names[s]
	})
}

func timeless(t wire.Turn) wire.Turn {
	t.Prep, t.Queue, t.Start, t.Model, t.Tools, t.Asked, t.Compact, t.First, t.Silent = 0, 0, 0, 0, 0, 0, 0, 0, 0
	return t
}

func (p *player) event(ev wire.Event) string {
	ev.At, ev.MS = 0, 0
	if ev.Turn != nil {
		x := timeless(*ev.Turn)
		ev.Turn = &x
	}
	b, _ := json.Marshal(ev)
	return p.normal(string(b))
}

// mine are the accounts of a player.
var mine = []Account{{ID: wire.Own, Kind: wire.Own}, {ID: wire.OpenAI, Kind: wire.OpenAI}}

func (p *player) run() *run { return p.h.get("s") }

func (p *player) job(id string) Job {
	p.mu.Lock()
	defer p.mu.Unlock()
	model := map[string]string{wire.Own: "own-model", wire.OpenAI: "gpt-6-sol"}[p.kind]
	return Job{Session: "s", Message: id, Folder: p.folder, Account: Account{ID: p.kind, Kind: p.kind}, Model: model, Notes: "[[noted]]", Conversation: p.talk, Room: wire.Room{Size: 65536}}
}

func (p *player) step(x seenLine) {
	p.t.Helper()
	fail := func(what string, err any) { p.t.Fatalf("line %d of the recording: %s: %v", x.recorded, what, err) }
	p.shift(x.MS)
	switch x.Do {
	case "":
		upto := p.tape.says(x.Out + "\n")
		p.until(fmt.Sprintf("line %d is handled", x.recorded), func(r *run) bool { return r.heard == upto })
	case "begin":
		p.folder, p.kind = x.Text, cmp.Or(x.ID, wire.Own)
		return
	case "say", "compact":
		p.texts[x.ID] = x.Text
		give := p.h.Send
		if x.Do == "compact" {
			give = p.h.Compact
		}
		if err := give(p.job(x.ID), x.Text); err != nil {
			fail("a message", err)
		}
	case "stop":
		p.h.Interrupt("s")
	case "yes", "no":
		p.mu.Lock()
		if x.Nth < 1 || x.Nth > len(p.asks) {
			fail("there is no such question", x.Nth)
		}
		id := p.asks[x.Nth-1]
		p.mu.Unlock()
		if !p.h.Answer("s", id, x.Do == "yes", true) {
			fail("the question is not open", id)
		}
	default:
		fail("nobody knows", x.Do)
	}
	p.settle()
}

// shift lets as much time go by as in the recording, for who asks for the size now and
// then.
func (p *player) shift(ms int64) {
	if r := p.run(); r != nil {
		r.mu.Lock()
		if c, ok := r.p.(*claude); ok && !c.asked.IsZero() {
			if !c.asked.Equal(p.asked) { // it was asked in the step before this
				p.askedMS = p.ms
			}
			c.asked = time.Now().Add(-time.Duration(ms-p.askedMS) * time.Millisecond)
			p.asked = c.asked
		}
		r.mu.Unlock()
	}
	p.ms = ms
}

func (p *player) until(what string, ok func(r *run) bool) {
	p.t.Helper()
	for range 20000 {
		r := p.run()
		r.work.Lock()
		r.mu.Lock()
		done := ok(r)
		r.mu.Unlock()
		r.work.Unlock()
		if done {
			return
		}
		time.Sleep(200 * time.Microsecond)
	}
	p.t.Fatalf("waited in vain until %s", what)
}

// settle waits until all that Workmate does by itself is done.
func (p *player) settle() {
	p.t.Helper()
	p.until("all is done", func(r *run) bool {
		why := r.quiet()
		_, all := r.feed.rests()
		p.mu.Lock()
		runs := p.tool != nil
		p.mu.Unlock()
		return all && (why != notTool || runs) && why != notLook && why != notSent
	})
}

// swap lets another app take over, if that can be now.
func (p *player) swap() bool {
	p.t.Helper()
	r := p.run()
	if r == nil {
		return false
	}
	was := of(r, true)
	parcel, why := r.letGo(0)
	if why != "" {
		p.why[why]++
		return false
	}
	p.swaps++
	if at := p.view.leave(); at > parcel.read && bytes.Contains(p.tape.part(parcel.read, at), []byte("\n")) {
		p.ahead++
	}
	p.view = &view{tape: p.tape, at: parcel.read, lines: p.lines}
	h := p.app()
	n, err := h.unpack(parcel, mine, nil, p.view)
	if err != nil {
		p.t.Fatal(err)
	}
	if i := slices.Index(was, fmt.Sprint("run.turns = ", r.turns)); i >= 0 { // without the messages that were given back
		was[i] = fmt.Sprint("run.turns = ", r.turns-len(p.back))
	}
	if d := differs(of(n, true), was); d != "" && !p.moves {
		p.t.Fatalf("another state: %s", d)
	}
	talk := p.h.talk("s", p.kind) // a new agent goes on with that, once this one is gone
	p.h = h
	if err := h.goOn(n); err != nil {
		p.t.Fatal(err)
	}
	if now := h.talk("s", p.kind); now != talk {
		p.t.Fatalf("the conversation is %q, and was %q", now, talk)
	}
	for _, id := range p.back { // as the server does
		if err := h.Send(p.job(id), p.texts[id]); err != nil {
			p.t.Fatal(err)
		}
	}
	p.back = nil
	return true
}

func (p *player) took() (events, in []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.events), slices.Clone(p.in)
}

// TestRecorded plays each recording in one app, and that gives what was recorded. With
// WORKMATE_RECORDED it plays those of TestThrough, in which apps took over from each
// other: so it compares those with one app.
func TestRecorded(t *testing.T) {
	dir := cmp.Or(os.Getenv("WORKMATE_RECORDED"), "testdata")
	if dir == "testdata" && runtime.GOOS != "windows" {
		t.Skip("the paths in the recordings are of Windows")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if len(files) == 0 {
		t.Fatal("no recordings")
	}
	for _, file := range files {
		t.Run(strings.TrimSuffix(filepath.Base(file), ".jsonl"), func(t *testing.T) {
			t.Parallel()
			p, was, list := newPlayer(t), &player{names: map[string]string{}}, readRecording(t, file)
			p.timed = true // the agent can say something before the answer, also if that comes at once
			// Workmate tells of a line of Codex while its tool may end, so in the recording that
			// can stand between the line and what was told of it. Here the line is first.
			var ended []string
			for _, x := range list {
				ends := p.pushed(x)
				if x.Event == nil && x.In == "" {
					was.events, ended = append(was.events, ended...), nil
				}
				switch {
				case x.Event != nil && ends:
					ended = append(ended, was.event(*x.Event))
				case x.Event != nil:
					was.events = append(was.events, was.event(*x.Event))
				case x.In != "":
					was.in, was.ids = append(was.in, was.normal(x.In)), append(was.ids, messageName.FindAllString(x.In, -1)...)
				default:
					// Claude Code says when it begins with a message, by the name that it had then.
					p.mu.Lock()
					for i, name := range p.ids {
						if i < len(was.ids) {
							x.Out = strings.ReplaceAll(x.Out, justName(was.ids[i]), justName(name))
						}
					}
					p.mu.Unlock()
					p.step(x)
				}
			}
			was.events = append(was.events, ended...)
			events, in := p.took()
			if d := differs(events, was.events); d != "" {
				t.Errorf("events: %s", d)
			}
			if d := differs(in, was.in); d != "" {
				t.Errorf("input, %d lines and not %d: %s", len(in), len(was.in), d)
			}
			if t.Failed() { // what the agent really got, and when
				for _, x := range list {
					if x.In != "" || x.Do != "" {
						t.Logf("line %d at %d ms: %s %s", x.recorded, x.MS, x.Do, cut(x.In, 150))
					}
				}
			}
		})
	}
}

// TestReplacedAfterEachLine plays each recording twice: in one app, and with another app
// after each line in which the session is quiet. After each line both have the same state,
// said the same and gave the agent the same.
func TestReplacedAfterEachLine(t *testing.T) {
	// How many lines are not quiet, and why. All others are, so no line is skipped
	// without a word.
	never := map[string]map[string]int{"stop": {notHalted: 4}, "summary": {notSummary: 9}, "codex-stop": {notHalted: 5}, "codex-summary": {notSummary: 13}}
	files, _ := filepath.Glob(filepath.Join("testdata", "*.jsonl"))
	if len(files) != 21 {
		t.Fatalf("%d recordings", len(files))
	}
	for _, file := range files {
		for _, times := range []int{1, 2} {
			name := strings.TrimSuffix(filepath.Base(file), ".jsonl")
			t.Run(fmt.Sprint(name, " ", times), func(t *testing.T) {
				t.Parallel()
				one, more, steps := newPlayer(t), newPlayer(t), 0
				for _, x := range readRecording(t, file) {
					if x.Event != nil || x.In != "" {
						continue
					}
					one.step(x)
					more.step(x)
					for i := range 1 + times {
						if i > 0 {
							// The second time the tools of Workmate may not have asked again yet.
							if steps++; !more.swap() {
								continue
							}
						}
						if i == 0 || i == times {
							more.settle0()
						}
						same(t, x, i, one, more)
					}
				}
				t.Logf("%d swaps, not quiet: %v", more.swaps, more.why)
				want := map[string]int{notReady: 1} // only the message itself, before the first line
				if one.kind == wire.OpenAI {
					want[notReady] = 3 // and until it names the conversation
				}
				maps.Copy(want, never[name])
				if times == 1 && !maps.Equal(more.why, want) {
					t.Errorf("not quiet: %v, want %v", more.why, want)
				}
			})
		}
	}
}

func (p *player) settle0() {
	if p.run() != nil {
		p.settle()
	}
}

func same(t *testing.T, x seenLine, swaps int, one, more *player) {
	t.Helper()
	events1, in1 := one.took()
	events2, in2 := more.took()
	for what, d := range map[string]string{"events": differs(events2, events1), "input": differs(in2, in1)} {
		if d != "" {
			t.Fatalf("after line %d and %d swaps, %s: %s", x.recorded, swaps, what, d)
		}
	}
	a, b := one.run(), more.run()
	if (a == nil) != (b == nil) {
		t.Fatalf("after line %d only one has an agent", x.recorded)
	}
	if a == nil {
		return
	}
	names := func(p *player, list []string) (out []string) {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, l := range list {
			out = append(out, p.normal(l))
		}
		slices.Sort(out)
		return out
	}
	if d := differs(names(more, of(b, false)), names(one, of(a, false))); d != "" {
		t.Fatalf("after line %d and %d swaps, the state: %s", x.recorded, swaps, d)
	}
}

// ---- What an app reads ----

// An app reads far ahead of what it handled. The next one gets all of that again, and
// nothing twice.
func TestWhatWasReadAheadIsNotLost(t *testing.T) {
	p := newPlayer(t)
	p.folder = t.TempDir()
	p.step(seenLine{Do: "say", ID: "m1", Text: "go"})
	const all = 3000
	var b strings.Builder
	for i := range all {
		fmt.Fprintf(&b, `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"%d "}}}`+"\n", i)
	}
	b.WriteString(`{"type":"stream_event","event":{"type":"content_block_del`) // half a line
	// A fast app would be ready with all of it before the first swap. So each one waits after
	// some lines. It reads hundreds of them at once, so then it has read far ahead.
	p.lines = 100
	p.tape.mu.Lock()
	p.view.lines = p.lines
	p.tape.mu.Unlock()
	p.tape.says(b.String())
	p.moves = true
	for last := int64(-1); ; {
		r := p.run()
		r.work.Lock()
		heard := r.heard
		r.work.Unlock()
		if heard == last { // each app handles something, or on a slow computer there is no end to them
			time.Sleep(20 * time.Microsecond)
			continue
		}
		if last = heard; !p.swap() {
			last = -1
		}
		if heard >= int64(strings.LastIndex(b.String(), "\n")) {
			break
		}
	}
	p.tape.says(`ta","delta":{"type":"text_delta","text":"end"}}}` + "\n")
	p.until("the end", func(r *run) bool { return r.heard == int64(len(p.tape.said)) })
	events, _ := p.took()
	if len(events) != all+1 || !strings.Contains(events[all], `"end"`) {
		t.Fatalf("%d events, the last one %s", len(events), events[len(events)-1])
	}
	for i := range all {
		if !strings.Contains(events[i], fmt.Sprintf(`"text":"%d "`, i)) {
			t.Fatalf("event %d is %s", i, events[i])
		}
	}
	t.Logf("%d swaps, %d of those with lines read ahead", p.swaps, p.ahead)
	if p.swaps < 5 || p.ahead < 5 {
		t.Errorf("%d swaps, %d of those with lines read ahead: that shows nothing", p.swaps, p.ahead)
	}
}

// ---- What waits ----

// parted is a session that begins with these lines, and app after app has it.
func parted(t *testing.T, lines ...string) *player { return partedOf(t, wire.Own, lines...) }

func partedOf(t *testing.T, kind string, lines ...string) *player {
	p := newPlayer(t)
	p.folder, p.kind = t.TempDir(), kind
	p.step(seenLine{Do: "say", ID: "m1", Text: "go"})
	lines = append(begins(kind), lines...)
	for i, l := range lines {
		p.step(seenLine{Out: l, recorded: i})
	}
	return p
}

// begins is what an agent says before its first step, as far as it matters.
func begins(kind string) []string {
	if kind != wire.OpenAI {
		return nil
	}
	return []string{`{"id":1,"result":{"userAgent":"x/1"}}`, `{"id":2,"result":{"thread":{"id":"t"}}}`, `{"id":3,"result":{}}`,
		`{"method":"turn/started","params":{"threadId":"t","turn":{"id":"u"}}}`}
}

// wants is an agent that wants to run a command, and named how a question about that is
// called here.
func wants(kind string, id int, command string) string {
	if kind == wire.OpenAI {
		return fmt.Sprintf(`{"id":%d,"method":"item/commandExecution/requestApproval","params":{"threadId":"t","itemId":"i%d","command":%q}}`, id, id, command)
	}
	return mayI(fmt.Sprint(id), "Bash", fmt.Sprintf(`{"command":%q}`, command))
}

func (p *player) named(id int) string {
	if c, ok := p.run().p.(*codex); ok {
		return c.prefix + fmt.Sprint(id)
	}
	return fmt.Sprint("q-", id)
}

// handed is a tool of Workmate whose question is open while app after app has the session.
type handed struct {
	*player
	rule  string        // yes, asks or no; anything else is another question
	works chan struct{} // if there is one, what it does takes until this
	calls atomic.Int32  // how often the tool began
	acts  atomic.Int32  // and how often it did something
}

const notAny = "not allowed any more"

func (p *handed) call(h *Host) func(string, string, string, json.RawMessage) Reply {
	return func(session, _, _ string, input json.RawMessage) Reply {
		p.calls.Add(1)
		ev := wire.Event{Tool: "Push", Text: string(input)}
		switch p.rule {
		case wire.Yes:
		case wire.No:
			return Reply{Text: notAny}
		default:
			if p.rule != wire.Asks {
				ev.Detail = p.rule
			}
			if got, _ := h.AnsweredOr(session, "", ev, "refused"); got.Nobody {
				return Reply{Text: wire.NobodyText}
			} else if !got.OK {
				return Reply{Text: "refused"}
			}
		}
		p.acts.Add(1)
		if p.works != nil {
			<-p.works
		}
		return Reply{Text: "pushed", OK: true}
	}
}

// next lets another app take over, once the session is quiet.
func (p *handed) next() {
	p.t.Helper()
	if err := p.h.goOn(p.moved()); err != nil {
		p.t.Fatal(err)
	}
}

// moved is next up to where the new app does something.
func (p *handed) moved() *run {
	p.t.Helper()
	parcel, why := p.run().letGo(5 * time.Second)
	if why != "" {
		p.t.Fatal(why)
	}
	p.view.leave()
	p.view = &view{tape: p.tape, at: parcel.read}
	keeper := p.h.Keeper
	p.h = p.app()
	p.h.Call, p.h.Keeper = p.call(p.h), keeper
	n, err := p.h.unpack(parcel, mine, nil, p.view)
	if err != nil {
		p.t.Fatal(err)
	}
	return n
}

// still says that nothing happened: each question is open, and no tool began.
func (p *handed) still(asks int) {
	p.t.Helper()
	time.Sleep(5 * time.Millisecond)
	if _, in := p.took(); p.calls.Load() > 0 || len(in) > 0 || len(p.asked()) != asks || len(p.run().asks) != asks {
		p.t.Fatalf("without an answer it began %d times and gave %q, with %d questions open of %d", p.calls.Load(), in, len(p.run().asks), len(p.asked()))
	}
}

func (p *handed) asked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asks)
}

// ends says what the agent got and how often the tool did something, and that nothing is
// left: no question, no tool and no word that a question was taken back.
func (p *handed) ends(acts int32, want ...string) {
	p.t.Helper()
	p.settle()
	events, in := p.took()
	for _, w := range want {
		i := slices.IndexFunc(in, func(l string) bool { return strings.Contains(l, `"text":"`+w+`"`) })
		if i < 0 {
			p.t.Errorf("the agent never got %q", w)
			continue
		}
		in = slices.Delete(in, i, i+1)
	}
	r := p.run()
	if len(in) > 0 || p.acts.Load() != acts || len(r.asks) > 0 || len(r.under) > 0 {
		p.t.Errorf("it acted %d times and not %d, the agent also got %q, open: %v, under way: %v", p.acts.Load(), acts, in, r.asks, r.under)
	}
	if i := slices.IndexFunc(events, func(l string) bool { return strings.Contains(l, `"kind":"answer"`) }); i >= 0 {
		p.t.Errorf("a question was taken back: %s", events[i])
	}
}

func hands(t *testing.T, kind, rule string, tools int) *handed {
	lines := []string{}
	for i := range tools {
		lines = append(lines, pushes(kind, i+1))
	}
	p := &handed{player: partedOf(t, kind, lines...), rule: rule}
	p.mu.Lock()
	p.in = nil
	p.mu.Unlock()
	return p
}

// A question of a tool of Workmate that is open stays one, whatever the new app would do
// with that tool. Only a yes lets it begin, once and by the rights of then. A no or no
// answer goes to the agent as the tool would have said it, and nothing is carried out.
func TestAToolWaitsForItsAnswer(t *testing.T) { both(t, aToolWaitsForItsAnswer) }

func aToolWaitsForItsAnswer(t *testing.T, kind string) {
	for _, rule := range []string{wire.Yes, wire.Asks, wire.No, "something else"} {
		for name, said := range map[string]Said{"yes": {OK: true}, "no": {}, "nobody": {Nobody: true}} {
			for _, when := range []string{"in the first", "in the second", "while it is handed over"} {
				t.Run(rule+" "+name+" "+when, func(t *testing.T) {
					t.Parallel()
					p := hands(t, kind, rule, 1)
					if when != "while it is handed over" {
						p.next()
						p.still(1)
					}
					if when == "in the second" {
						p.next()
						p.still(1)
					}
					if when == "while it is handed over" { // the answer is in the package
						p.h.Keeper = &notes{}
						p.h.Pause()
					}
					id := p.asked()[0]
					if !p.h.answer("s", id, said, true, false) || p.h.Answer("s", id, true, true) {
						t.Fatal("it does not take one answer")
					}
					if when == "while it is handed over" {
						p.next()
					}
					if when == "in the first" {
						if said.OK && rule == "something else" {
							p.until("it asks anew", func(*run) bool { return len(p.asked()) == 2 })
						}
						p.next() // only once it did all, or asks again
					}
					switch {
					case said.Nobody:
						p.ends(0, wire.NobodyText)
					case !said.OK:
						p.ends(0, "refused")
					case rule == wire.No:
						p.ends(0, notAny)
					case rule == "something else":
						p.until("it asks anew", func(*run) bool { return len(p.asked()) == 2 })
						if p.acts.Load() > 0 || !p.h.Answer("s", p.asked()[1], true, true) {
							t.Fatal("the yes counted for another question")
						}
						p.ends(1, "pushed")
					default:
						p.ends(1, "pushed")
					}
					if !said.OK && p.calls.Load() > 0 {
						t.Errorf("it began %d times after a no", p.calls.Load())
					}
					if asks := len(p.asked()); asks != 1 && rule != "something else" {
						t.Errorf("asked %d times", asks)
					}
				})
			}
		}
	}
}

// A tool that is really carried out cannot be handed over, also if it asked nothing after
// the yes. So it is not carried out twice.
func TestAToolThatActsIsNotHandedOver(t *testing.T) { both(t, aToolThatActsIsNotHandedOver) }

func aToolThatActsIsNotHandedOver(t *testing.T, kind string) {
	for _, rule := range []string{wire.Yes, wire.Asks} {
		p := hands(t, kind, rule, 1)
		p.works = make(chan struct{})
		p.next()
		p.h.Answer("s", p.asks[0], true, true)
		for p.acts.Load() == 0 {
			if _, why := p.run().letGo(0); why != notTool {
				t.Fatalf("%s: before it acts: %q", rule, why)
			}
			time.Sleep(time.Millisecond)
		}
		if _, why := p.run().letGo(20 * time.Millisecond); why != notTool {
			t.Fatalf("%s: while it acts: %q", rule, why)
		}
		close(p.works)
		p.next()
		if p.ends(1, "pushed"); p.calls.Load() != 1 {
			t.Errorf("%s: it began %d times", rule, p.calls.Load())
		}
	}
}

// Of two equal tools each gets its own answer, and one that comes later is another one.
func TestTwoEqualToolsWaitForTheirAnswers(t *testing.T) { both(t, twoEqualToolsWaitForTheirAnswers) }

func twoEqualToolsWaitForTheirAnswers(t *testing.T, kind string) {
	for _, rule := range []string{wire.Yes, wire.Asks, wire.No} {
		for _, first := range []bool{true, false} {
			for times := range 2 {
				p := hands(t, kind, rule, 2)
				for range times + 1 {
					p.next()
					p.still(2)
				}
				p.h.Answer("s", p.asks[0], first, true)
				yes := map[string]string{wire.No: notAny}[rule]
				if yes == "" {
					yes = "pushed"
				}
				p.until("the first has its answer", func(r *run) bool { return len(r.under) == 1 })
				if _, in := p.took(); len(in) != 1 || len(p.run().asks) != 1 {
					t.Fatalf("%s: after one answer the agent got %q", rule, in)
				}
				p.h.Answer("s", p.asks[1], !first, true)
				acts := int32(1)
				if rule == wire.No {
					acts = 0
				}
				p.ends(acts, yes, "refused")
			}
		}
	}

	p := hands(t, kind, wire.Asks, 1)
	p.next()
	p.tape.says(pushes(kind, 2) + "\n")
	p.until("the new one asks itself", func(r *run) bool { return len(r.asks) == 2 })
	if p.h.Answer("s", p.asked()[1], false, true); len(p.asked()) != 2 {
		t.Errorf("asked %q", p.asks)
	}
	p.until("only that one has its answer", func(r *run) bool { return len(r.under) == 1 })
	if _, in := p.took(); len(in) != 1 || !strings.Contains(in[0], map[string]string{wire.Own: `"request_id":"2"`, wire.OpenAI: `"id":2`}[kind]) {
		t.Errorf("the agent got %q", in)
	}
	p.h.Answer("s", p.asks[0], true, true)
	p.ends(1, "refused", "pushed")
}

// Nobody has to answer a question whose turn ended, or whose answer is lost. The agent
// hears the same as without another app, and the tool never begins.
func TestAToolThatWaitsEndsWithItsTurn(t *testing.T) { both(t, aToolThatWaitsEndsWithItsTurn) }

func aToolThatWaitsEndsWithItsTurn(t *testing.T, kind string) {
	for name, end := range map[string]func(p *handed){
		"the turn": func(p *handed) { p.run().finish("", func(wire.Event) {}) },
		"the lost": func(p *handed) { p.h.Lose("s", p.asks[0]) },
	} {
		for _, rule := range []string{wire.Yes, wire.Asks} {
			p := hands(t, kind, rule, 1)
			p.next()
			end(p)
			if p.ends(0, "refused"); p.calls.Load() > 0 {
				t.Errorf("%s: it began", name)
			}
		}
	}
	// A yes that cannot be taken off the disk does not count, and the new question is that
	// of the tool too.
	kept := &notes{full: true, behind: true}
	k := hands(t, kind, wire.Yes, 1)
	k.next()
	k.h.Keeper = kept
	k.h.Answer("s", k.asks[0], true, true)
	if ids := k.asked(); len(ids) != 2 || k.calls.Load() > 0 {
		t.Fatalf("asked %q, and it began %d times", ids, k.calls.Load())
	}
	kept.full = false
	k.next()
	k.h.Answer("s", k.asked()[1], true, true)
	k.ends(1, "pushed")

	// A yes of a turn that is over does not count in the next one.
	p := hands(t, kind, wire.Asks, 1)
	p.next()
	r := p.run()
	r.mu.Lock()
	r.under[0].ask, r.under[0].yes = "", &yes{r.asks[p.asks[0]].hash, Said{OK: true}}
	hash := r.under[0].yes.hash
	r.dropAsks()
	if _, there := r.said(hash); there {
		t.Error("the yes is still there")
	}
	r.mu.Unlock()
}

// gated lets a tool of Workmate that began wait until the test lets it go on.
type gated struct {
	*handed
	mu    sync.Mutex
	gates []chan struct{} // in the order in which they began; what it waits for before it looks at the rule
	desk  bool            // it waits for the desktop there
	twice bool            // after a yes it asks the same once more
	works chan struct{}   // what it does takes until this, if there is one
}

func (g *gated) call(h *Host) func(string, string, string, json.RawMessage) Reply {
	return func(session, _, _ string, _ json.RawMessage) Reply {
		gate := make(chan struct{})
		over := func() {}
		if g.desk {
			over = h.Waits(session)
		}
		g.mu.Lock()
		g.gates = append(g.gates, gate)
		g.mu.Unlock()
		<-gate
		over()
		g.mu.Lock()
		rule, works, twice := g.rule, g.works, g.twice
		g.mu.Unlock()
		if rule == wire.Asks { // the same words, whatever its input is
			if got, _ := h.AnsweredOr(session, "", wire.Event{Tool: "Push", Text: `{"branch":"main"}`}, "refused"); !got.OK {
				return Reply{Text: "refused"}
			}
			if twice && !h.Ask(session, wire.Event{Tool: "Push", Text: `{"branch":"main"}`}) {
				return Reply{Text: "refused again"}
			}
		}
		g.acts.Add(1)
		if works != nil {
			<-works
		}
		return Reply{Text: "pushed", OK: true}
	}
}

func (g *gated) began(n int) {
	g.t.Helper()
	g.until(fmt.Sprint(n, " began"), func(*run) bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		return len(g.gates) >= n
	})
}

// stays says that after a while no more than so many tools began, asked and acted.
func (g *gated) stays(what string, began, asked int, acts int32) {
	g.t.Helper()
	time.Sleep(10 * time.Millisecond)
	g.mu.Lock()
	n := len(g.gates)
	g.mu.Unlock()
	if n != began || len(g.asked()) != asked || g.acts.Load() != acts {
		g.t.Fatalf("%s: %d began, %d asked and %d acted, and not %d, %d and %d", what, n, len(g.asked()), g.acts.Load(), began, asked, acts)
	}
}

func (g *gated) now(rule string, works chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.rule, g.works = rule, works
}

// comes lets the agent use a tool, and waits until that is under way.
func (g *gated) comes(line string, under int) {
	g.t.Helper()
	g.tape.says(line + "\n")
	g.until("it is under way", func(r *run) bool { return len(r.under) == under })
}

func (g *gated) says(answers ...string) {
	g.t.Helper()
	g.until("the agent has its answers", func(*run) bool { _, in := g.took(); return len(in) == len(answers) })
	_, in := g.took()
	for i, want := range answers {
		id, text, _ := strings.Cut(want, " ")
		if !strings.Contains(in[i], map[string]string{wire.Own: `"request_id":"` + id + `"`, wire.OpenAI: `"id":` + id + `,`}[g.kind]) || !strings.Contains(in[i], `"text":"`+text+`"`) {
			g.t.Errorf("answer %d is %s, and not %q", i, in[i], want)
		}
	}
}

// taken is a session that a new app has, in which so many equal tools wait for an answer.
func taken(t *testing.T, kind string, tools int) *gated {
	g := &gated{handed: hands(t, kind, wire.Asks, tools)}
	n := g.moved()
	g.h.Call = g.call(g.h)
	if err := g.h.goOn(n); err != nil {
		t.Fatal(err)
	}
	return g
}

// A yes is of the tool that asked for it. Another one that shows the same asks itself,
// whenever it comes, also if the rule changes in between.
func TestAYesIsOfTheToolThatAsked(t *testing.T) { both(t, aYesIsOfTheToolThatAsked) }

func aYesIsOfTheToolThatAsked(t *testing.T, kind string) {
	equal := pushes(kind, 2)
	for name, second := range map[string]string{"equal": equal, "other input": strings.Replace(equal, `{"branch":"main"}`, `{"branch":"main","more":1}`, 1)} {
		if name != "equal" && second == equal {
			t.Fatal("this shows nothing")
		}
		t.Run("always asks, "+name, func(t *testing.T) {
			t.Parallel()
			g := taken(t, kind, 1)
			g.h.Answer("s", g.asked()[0], true, true)
			g.began(1)
			g.comes(second, 2)
			g.stays("while the first did not use its yes", 1, 1, 0)
			close(g.gates[0])
			g.says("1 pushed")
			g.began(2)
			close(g.gates[1])
			g.until("the second asks", func(*run) bool { return len(g.asked()) == 2 })
			g.stays("before its answer", 2, 2, 1)
			g.h.Answer("s", g.asked()[1], false, true)
			g.says("1 pushed", "2 refused")
			g.ends(1, "pushed", "refused")
		})
		t.Run("changes, "+name, func(t *testing.T) {
			t.Parallel()
			g, works := taken(t, kind, 1), make(chan struct{})
			g.now(wire.Yes, works)
			g.h.Answer("s", g.asked()[0], true, true)
			g.began(1)
			close(g.gates[0])
			g.until("it acts", func(*run) bool { return g.acts.Load() == 1 })
			g.now(wire.Asks, nil)
			g.comes(second, 2)
			g.stays("while the first acts", 1, 1, 1)
			close(works)
			g.began(2)
			close(g.gates[1])
			g.until("the second asks", func(*run) bool { return len(g.asked()) == 2 })
			g.stays("before its answer", 2, 2, 1)
			g.h.Answer("s", g.asked()[1], false, true)
			g.says("1 pushed", "2 refused")
			g.ends(1, "pushed", "refused")
		})
		t.Run("began before the yes, "+name, func(t *testing.T) {
			t.Parallel()
			g, works := taken(t, kind, 1), make(chan struct{})
			g.comes(second, 2)
			g.began(1) // that is the second one: the first waits for its answer
			g.now(wire.Yes, works)
			g.h.Answer("s", g.asked()[0], true, true)
			g.began(2)
			close(g.gates[1])
			g.until("it acts", func(*run) bool { return g.acts.Load() == 1 })
			g.now(wire.Asks, nil)
			close(g.gates[0])
			g.until("the second asks", func(*run) bool { return len(g.asked()) == 2 })
			g.stays("before its answer", 2, 2, 1)
			close(works)
			g.says("1 pushed")
			g.h.Answer("s", g.asked()[1], false, true)
			g.ends(1, "pushed", "refused")
		})
		// Both ask, and nobody knows which one that is. So each has a question of its own.
		for _, first := range []string{"1", "2"} {
			t.Run("both ask, "+first+" first, "+name, func(t *testing.T) {
				t.Parallel()
				g := taken(t, kind, 1)
				g.comes(second, 2)
				g.began(1) // the second
				g.h.Answer("s", g.asked()[0], true, true)
				g.began(2)
				one, two, of1, of2 := g.gates[1], g.gates[0], 1, 2
				if first == "2" {
					one, two, of1, of2 = two, one, 2, 1
				}
				close(one)
				g.until("one asks", func(*run) bool { return len(g.asked()) == 2 })
				close(two)
				g.until("the other one asks too", func(*run) bool { return len(g.asked()) == 3 || g.acts.Load() > 0 })
				g.stays("before an answer", 2, 3, 0)
				g.h.Answer("s", g.asked()[of2], false, true)
				g.says("2 refused")
				g.h.Answer("s", g.asked()[of1], true, true)
				g.says("2 refused", "1 pushed")
				g.ends(1, "refused", "pushed")
			})
		}
		t.Run("the other one ended, "+name, func(t *testing.T) {
			t.Parallel()
			g := taken(t, kind, 1)
			g.comes(second, 2)
			g.began(1)
			g.h.Answer("s", g.asked()[0], true, true)
			g.began(2)
			close(g.gates[0])
			g.until("the second asks", func(*run) bool { return len(g.asked()) == 2 })
			g.h.Answer("s", g.asked()[1], false, true)
			g.says("2 refused")
			close(g.gates[1])
			g.says("2 refused", "1 pushed")
			g.stays("with its own yes", 2, 2, 1)
		})
	}

	// Two that both have a yes use one each, one after the other, and nobody is asked again.
	g, works := taken(t, kind, 2), make(chan struct{})
	g.now(wire.Asks, works)
	for _, id := range g.asked() {
		g.h.Answer("s", id, true, true)
	}
	g.began(1)
	g.stays("one after the other", 1, 2, 0)
	close(g.gates[0])
	g.until("the first acts", func(*run) bool { return g.acts.Load() == 1 })
	g.stays("while the first acts", 1, 2, 1)
	close(works)
	g.began(2)
	close(g.gates[1])
	g.ends(2, "pushed", "pushed")
	g.stays("at the end", 2, 2, 2)

	// The first asks the same once more. It does not get the yes of the second.
	g = taken(t, kind, 2)
	g.twice = true
	for _, id := range g.asked() {
		g.h.Answer("s", id, true, true)
	}
	g.began(1)
	close(g.gates[0])
	g.until("it asks once more", func(*run) bool { return len(g.asked()) == 3 || g.acts.Load() > 0 })
	g.stays("before that answer", 1, 3, 0)
	g.h.Answer("s", g.asked()[2], false, true)
	g.began(2)
	g.mu.Lock()
	g.twice = false
	g.mu.Unlock()
	close(g.gates[1])
	g.ends(1, "refused again", "pushed")
	g.stays("at the end", 2, 3, 1)

	// One that still waited when the turn ended is not carried out.
	g = taken(t, kind, 1)
	g.h.Answer("s", g.asked()[0], true, true)
	g.began(1)
	g.comes(equal, 2)
	g.run().finish("", func(wire.Event) {})
	g.says("2 " + tooLate)
	close(g.gates[0])
	g.ends(0, tooLate, "refused")
	g.stays("after the turn", 1, 1, 0)
}

// A yes is only given if surely its own tool asks.
func TestWhoCanHaveAYes(t *testing.T) {
	own, other := request{tool: "push"}, request{tool: "read"}
	used, never, waits := request{tool: "push", used: true}, request{tool: "push", over: true}, request{tool: "push", ask: "1"}
	for name, c := range map[string]struct {
		beside []request
		asks   int // so many questions of tools are open
		gets   bool
	}{
		"alone":                            {nil, 0, true},
		"one of another name":              {[]request{other}, 0, true},
		"an equal one":                     {[]request{own}, 0, false},
		"an equal one, and one asks":       {[]request{own}, 1, false},
		"two equal ones, and both ask":     {[]request{own, own}, 2, false},
		"an equal one that did not begin":  {[]request{waits}, 1, true},
		"an equal one that is not carried": {[]request{never}, 0, true},
		"one that used its yes":            {[]request{used}, 0, false},
		"one that used its yes, and asks":  {[]request{used}, 1, false},
	} {
		x := newHeld(t, wire.Claude, wire.Asks)
		x.r.under = append(c.beside, request{tool: "push", yes: &yes{"h", Said{OK: true}}})
		for i := range c.asks {
			x.r.asks[fmt.Sprint("q", i)] = question{done: make(chan Said)}
		}
		if _, other := x.r.said("another"); other {
			t.Errorf("%s: it counts for something else", name)
		}
		if _, gets := x.r.said("h"); gets != c.gets {
			t.Errorf("%s: %v", name, gets)
		}
		if _, twice := x.r.said("h"); twice {
			t.Errorf("%s: it counts twice", name)
		}
	}
}

// An answer can come, or be lost, just when a new app knows the session and did not carry
// anything out yet. The tool hears what it would hear without a new app, and the agent gets
// nothing else.
func TestAnAnswerWhileItIsTakenOver(t *testing.T) { both(t, anAnswerWhileItIsTakenOver) }

func anAnswerWhileItIsTakenOver(t *testing.T, kind string) {
	for name, c := range map[string]struct {
		answer func(h *Host, id string) bool
		text   string
		acts   int32
	}{
		"lost":   {func(h *Host, id string) bool { return h.Lose("s", id) }, "refused", 0},
		"yes":    {func(h *Host, id string) bool { return h.Answer("s", id, true, true) }, "pushed", 1},
		"no":     {func(h *Host, id string) bool { return h.Answer("s", id, false, true) }, "refused", 0},
		"nobody": {func(h *Host, id string) bool { return h.LeaveOut("s", id) }, wire.NobodyText, 0},
	} {
		for _, rule := range []string{wire.Yes, wire.Asks} {
			for _, held := range []bool{false, true} { // nothing may begin just then
				t.Run(fmt.Sprint(name, " ", rule, " ", held), func(t *testing.T) {
					t.Parallel()
					p := hands(t, kind, rule, 1)
					n, over := p.moved(), make(chan error, 1)
					p.h.Keeper = &notes{}
					n.work.Lock() // so it goes no further than that
					go func() { over <- p.h.goOn(n) }()
					for p.h.get("s") != n {
						time.Sleep(time.Millisecond)
					}
					if held {
						p.h.Pause()
					}
					if !c.answer(p.h, p.asks[0]) || p.h.Answer("s", p.asks[0], true, true) {
						t.Error("it does not take one answer")
					}
					if _, in := p.took(); len(in) > 0 {
						t.Errorf("the agent got %q", in)
					}
					n.work.Unlock()
					if err := <-over; err != nil {
						t.Fatal(err)
					}
					if held {
						p.h.Lift()
					}
					if p.ends(c.acts, c.text); len(p.asked()) != 1 || p.calls.Load() != c.acts {
						t.Errorf("asked %d times, and it began %d times", len(p.asked()), p.calls.Load())
					}
				})
			}
		}
	}
}

// A tool that waits for the desktop before it asks keeps its question and its answer.
func TestAToolThatWaitsForTheDesktop(t *testing.T) { both(t, aToolThatWaitsForTheDesktop) }

func aToolThatWaitsForTheDesktop(t *testing.T, kind string) {
	next := func(g *gated) {
		n := g.moved()
		g.mu.Lock()
		g.gates = nil
		g.mu.Unlock()
		g.h.Call = g.call(g.h)
		if err := g.h.goOn(n); err != nil {
			t.Fatal(err)
		}
	}
	begin := func() *gated {
		g := &gated{handed: hands(t, kind, wire.Asks, 0), desk: true}
		g.h.Call = g.call(g.h)
		g.comes(pushes(kind, 1), 1)
		g.began(1)
		return g
	}

	g := begin()
	next(g) // it did nothing yet, so it waits there again
	g.began(1)
	g.stays("without the desktop", 1, 0, 0)
	close(g.gates[0])
	g.until("it asks", func(r *run) bool { return len(r.asks) == 1 })
	for range 2 { // its question is open, so it does not even wait
		next(g)
		g.stays("without an answer", 0, 1, 0)
	}
	g.h.Answer("s", g.asked()[0], true, true)
	g.began(1)
	if _, why := g.run().letGo(20 * time.Millisecond); why != notTool {
		t.Fatalf("its yes would be lost: %q", why)
	}
	g.stays("with a yes, without the desktop", 1, 1, 0)
	close(g.gates[0])
	g.ends(1, "pushed")
	g.stays("at the end", 1, 1, 1)

	// One of two equal ones asked, and the other one still waits. After that both go on at the
	// same time, so nobody knows whose the yes is, and each has a question of its own.
	g = begin()
	g.comes(pushes(kind, 2), 2)
	g.began(2)
	close(g.gates[0])
	g.until("it asks", func(r *run) bool { return len(r.asks) == 1 })
	next(g)
	g.began(1)
	g.stays("one waits for an answer and one for the desktop", 1, 1, 0)
	g.h.Answer("s", g.asked()[0], true, true)
	g.began(2)
	close(g.gates[0])
	close(g.gates[1])
	g.until("both ask", func(*run) bool { return len(g.asked()) == 3 || g.acts.Load() > 0 })
	g.stays("before their answers", 2, 3, 0)
	g.h.Answer("s", g.asked()[1], true, true)
	g.h.Answer("s", g.asked()[2], true, true)
	g.ends(2, "pushed", "pushed")
	g.stays("at the end", 2, 3, 2)
}

// Steps are held just when a new app takes a session over, and then the turn ends. A tool of
// Codex that was held there never comes again, so nothing of it stays. That of Claude Code
// is not held.
func TestAHeldToolEndsWithItsTurn(t *testing.T) {
	for _, asks := range []bool{false, true} {
		g := &gated{handed: hands(t, wire.OpenAI, wire.Asks, 0), desk: true}
		g.h.Call = g.call(g.h)
		g.comes(pushes(wire.OpenAI, 1), 1)
		g.began(1)
		if asks {
			close(g.gates[0])
			g.until("it asks", func(r *run) bool { return len(r.asks) == 1 })
		}
		n, over := g.moved(), make(chan error, 1)
		g.gates, g.h.Call = nil, g.call(g.h)
		n.work.Lock()
		go func() { over <- g.h.goOn(n) }()
		for g.h.get("s") != n {
			time.Sleep(time.Millisecond)
		}
		g.h.Pause()
		n.work.Unlock()
		if err := <-over; err != nil {
			t.Fatal(err)
		}
		if len(n.under) != 1 || len(n.pause.later) != 1 {
			t.Fatalf("asks %v: this shows nothing: %d under way, %d held", asks, len(n.under), len(n.pause.later))
		}
		n.finish("", func(wire.Event) {})
		g.h.Lift()
		if len(n.under) > 0 {
			t.Errorf("asks %v: it stays under way", asks)
		}
		if _, why := n.letGo(0); why != "" || len(g.gates) > 0 {
			t.Errorf("asks %v: %d began, and the session is not quiet: %q", asks, len(g.gates), why)
		}
	}
}

// A message waits for an update while the agent takes a turn by itself. That is no reason
// for a package that nobody can read, and the message comes once.
func TestAMessageThatWaitsDuringATurnOfTheAgent(t *testing.T) {
	both(t, aMessageThatWaitsDuringATurnOfTheAgent)
}

func aMessageThatWaitsDuringATurnOfTheAgent(t *testing.T, kind string) {
	begins, ends := `{"type":"system","subtype":"init"}`, `{"type":"result"}`
	if kind == wire.OpenAI {
		begins, ends = `{"method":"turn/started","params":{"threadId":"t","turn":{"id":"v"}}}`, `{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"v","status":"completed"}}}`
	}
	for _, over := range []bool{false, true} {
		p := partedOf(t, kind, strings.Replace(ends, `"v"`, `"u"`, 1))
		p.h.Pause()
		p.step(seenLine{Do: "say", ID: "m2", Text: "wait for me"})
		p.step(seenLine{Out: begins})
		if over {
			p.step(seenLine{Out: ends})
		}
		p.in, p.moves = nil, true
		if !p.swap() {
			t.Fatalf("over %v: %v", over, p.why)
		}
		p.settle()
		if !over { // it begins after that turn
			if _, in := p.took(); strings.Contains(strings.Join(in, "\n"), "wait for me") {
				t.Errorf("it came in the turn of the agent: %q", in)
			}
			p.step(seenLine{Out: ends})
		}
		if _, in := p.took(); strings.Count(strings.Join(in, "\n"), "wait for me") != 1 {
			t.Errorf("over %v: the agent got %q", over, in)
		}
		if r := p.run(); r.turns != 1 || !r.begun || len(r.queue) > 0 {
			t.Errorf("over %v: %d turns, begun %v, %d wait", over, r.turns, r.begun, len(r.queue))
		}
	}
}

// What this version would refuse itself is not let go: all goes on as if nobody tried.
func TestAStateThatCannotBeReadStays(t *testing.T) { both(t, aStateThatCannotBeReadStays) }

func aStateThatCannotBeReadStays(t *testing.T, kind string) {
	p := partedOf(t, kind, wants(kind, 1, "ask me"))
	p.step(seenLine{Do: "say", ID: "m2", Text: "later"})
	r := p.run()
	r.mu.Lock()
	r.folder = ""
	r.mu.Unlock()
	was := of(r, true)
	if parcel, why := r.letGo(0); why != errParcel.Error() || parcel.data != nil {
		t.Fatalf("why: %q", why)
	}
	if d := differs(of(r, true), was); d != "" || p.run() != r || len(p.back) > 0 {
		t.Fatalf("given back %q, another state: %s", p.back, d)
	}
	p.in = nil
	p.step(seenLine{Do: "yes", Nth: 1})
	if _, in := p.took(); len(in) != 1 || len(r.asks) > 0 {
		t.Errorf("it does not go on: %q", in)
	}
}

// The rights are those of the new app. A step that was held goes by them, and a question
// that was open stays one, also if it would not be asked any more.
func TestTheRightsAreThoseOfNow(t *testing.T) { both(t, theRightsAreThoseOfNow) }

func theRightsAreThoseOfNow(t *testing.T, kind string) {
	for _, may := range []string{wire.Yes, wire.No, wire.Asks} {
		p := partedOf(t, kind, wants(kind, 1, "ask me"), pushes(kind, 3))
		p.h.Pause()
		p.step(seenLine{Out: wants(kind, 2, "make it")})
		p.in, p.events = nil, nil
		parcel, why := p.run().letGo(0)
		if why != "" {
			t.Fatal(why)
		}
		p.view.leave()
		p.h = p.app()
		p.h.Decide = func(string, Action) string { return may }
		tool := &handed{player: p, rule: may}
		p.h.Call = tool.call(p.h)
		p.view = &view{tape: p.tape, at: parcel.read}
		n, err := p.h.unpack(parcel, mine, nil, p.view)
		if err != nil {
			t.Fatal(err)
		}
		if _, in := p.took(); len(in) > 0 || p.h.get("s") != nil {
			t.Fatalf("it did something before its time: %q", in)
		}
		if err := p.h.goOn(n); err != nil {
			t.Fatal(err)
		}
		if p.h.goOn(n) == nil {
			t.Error("two times the same session")
		}
		p.settle()
		_, in := p.took()
		want, second := map[string]string{wire.Yes: `"behavior":"allow"`, wire.No: `"behavior":"deny"`}[may], `"request_id":"q-2"`
		if kind == wire.OpenAI {
			want, second = map[string]string{wire.Yes: `"accept"`, wire.No: `"decline"`}[may], `"id":2`
		}
		if want == "" && len(in) != 0 || want != "" && (len(in) != 1 || !strings.Contains(in[0], want) || !strings.Contains(in[0], second)) {
			t.Errorf("%s: the held step got %q", may, in)
		}
		if _, open := n.asks[p.named(1)]; !open {
			t.Errorf("%s: the question is not open any more", may)
		}
		if p.h.Answer("s", p.named(1), false, true); n.asks[p.named(1)].ev.ID != "" {
			t.Errorf("%s: it takes no answer", may)
		}
		// The same for a question of a tool of Workmate: the rule of now only counts after a yes.
		own := p.asks[1]
		if _, open := n.asks[own]; !open || tool.calls.Load() > 0 {
			t.Fatalf("%s: the tool did not wait for its answer", may)
		}
		p.in = nil
		p.h.Answer("s", own, true, true)
		p.settle()
		acts, says := int32(1), `"text":"pushed"`
		if may == wire.No {
			acts, says = 0, notAny
		}
		if _, in := p.took(); len(in) != 1 || !strings.Contains(in[0], says) || tool.acts.Load() != acts || len(n.under) > 0 {
			t.Errorf("%s: after a yes the tool acted %d times, and the agent got %q", may, tool.acts.Load(), in)
		}
	}
}

// What still has to be looked at after a yes cannot be skipped by a new app that has
// nothing to look with.
func TestAYesIsNotEnoughWithoutTheLook(t *testing.T) {
	p := parted(t, mayI("1", "Write", `{"file_path":"/w/a"}`))
	parcel, _ := p.run().letGo(0)
	p.view.leave()
	p.h, p.in = p.app(), nil
	p.h.After = nil
	p.view = &view{tape: p.tape, at: parcel.read}
	n, err := p.h.unpack(parcel, mine, nil, p.view)
	if err != nil || p.h.goOn(n) != nil {
		t.Fatal(err)
	}
	p.h.Answer("s", "q-1", true, true)
	p.settle()
	if _, in := p.took(); len(in) != 1 || !strings.Contains(in[0], `"behavior":"deny"`) {
		t.Errorf("it got %q", in)
	}
}

// Letting go waits for what is under way. While a tool of Workmate runs, the agent is not
// heard, but what only the agent can end goes on.
func TestLettingGoWaits(t *testing.T) {
	delta := `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"more"}}}`
	begin := func(lines ...string) (p *player, more chan struct{}) {
		p, more = parted(t, delta), make(chan struct{})
		h := p.h
		h.Call = func(string, string, string, json.RawMessage) Reply { <-more; return Reply{Text: "done"} }
		for _, l := range lines {
			p.tape.says(l + "\n")
		}
		upto := int64(len(p.tape.said))
		p.until("all is handled", func(r *run) bool { return r.heard == upto })
		return p, more
	}

	p, more := begin(pushes(wire.Claude, 1))
	r := p.run()
	if _, why := r.letGo(20 * time.Millisecond); why != notTool || p.run() != r {
		t.Fatalf("a tool that runs: %q", why)
	}
	p.in, p.events = nil, nil
	time.AfterFunc(50*time.Millisecond, func() { p.tape.says(delta + "\n"); close(more) })
	parcel, why := r.letGo(5 * time.Second)
	events, in := p.took()
	if why != "" || len(in) != 1 || len(events) != 0 || parcel.read != r.heard || parcel.read == int64(len(p.tape.said)) {
		t.Errorf("a tool that ends: %q, %q, %q", why, events, in)
	}

	p, _ = begin(`{"type":"system","subtype":"compact_boundary"}`)
	time.AfterFunc(50*time.Millisecond, func() {
		p.tape.says(`{"type":"control_response","response":{"request_id":"get_context_usage1","response":{"totalTokens":5}}}` + "\n")
	})
	if _, why := p.run().letGo(5 * time.Second); why != "" {
		t.Errorf("a summary that ends: %q", why)
	}
}

// A copy of the conversation that Codex answered a question from can still ask something,
// also another app than the one that made it. It gets a no, and the session shows nothing.
func TestACopyOfCodexStaysClosed(t *testing.T) {
	p := partedOf(t, wire.OpenAI)
	got := make(chan string, 1)
	go func() { text, _ := p.h.AskBeside(t.Context(), "s", "how is it?"); got <- text }()
	p.until("it is asked", func(r *run) bool { return len(r.p.(*codex).asides) == 1 })
	p.step(seenLine{Out: `{"id":4,"result":{"thread":{"id":"copy"}}}`})
	if _, why := p.run().letGo(0); why != notBeside {
		t.Fatalf("while it is asked: %q", why)
	}
	p.step(seenLine{Out: `{"method":"item/completed","params":{"threadId":"copy","item":{"type":"agentMessage","text":"1: works"}}}`})
	p.step(seenLine{Out: `{"method":"turn/completed","params":{"threadId":"copy","turn":{"id":"c","status":"completed"}}}`})
	if text := <-got; text != "1: works" {
		t.Fatalf("the answer is %q", text)
	}
	events, before := p.took()
	p.run().pause.looks = nil // an empty list is the same
	for range 2 {
		if !p.swap() {
			t.Fatal(p.why)
		}
	}
	p.step(seenLine{Out: `{"id":70,"method":"item/commandExecution/requestApproval","params":{"threadId":"copy","itemId":"c1","command":"make it"}}`})
	now, in := p.took()
	if len(in) != len(before)+1 || !strings.Contains(in[len(before)], `"decline"`) || len(now) != len(events) || len(p.run().asks) > 0 {
		t.Errorf("it got %q, and the session shows %q", in[len(before):], now[len(events):])
	}
}

// Two agents that start in one tick of the clock call their questions differently.
func TestQuestionsOfCodexHaveNamesOfTheirOwn(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		seen[newCodex(nil, Job{}).prefix] = true
	}
	if len(seen) != 1000 {
		t.Errorf("%d names for 1000 agents", len(seen))
	}
}

// An agent without a turn goes after the same time as in one app.
func TestTheTimeWithoutWorkGoesOn(t *testing.T) {
	p := parted(t, `{"type":"result"}`)
	r := p.run()
	r.mu.Lock()
	r.began = time.Now().Add(-keepIdle + 100*time.Millisecond)
	r.mu.Unlock()
	if !p.swap() {
		t.Fatal(p.why)
	}
	n := p.run()
	for range 400 {
		n.mu.Lock()
		gone := n.stdin == nil
		n.mu.Unlock()
		if gone {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Error("it stays")
}

// ---- What is refused ----

func TestABrokenParcelChangesNothing(t *testing.T) { both(t, aBrokenParcelChangesNothing) }

func aBrokenParcelChangesNothing(t *testing.T, kind string) {
	good, _, err := full(&Host{}, kind).pack()
	if err != nil {
		t.Fatal(err)
	}
	own, other, otherKind := "Claude", "Codex", wire.OpenAI
	if kind == wire.OpenAI {
		own, other, otherKind = other, own, wire.Own
	}
	of := func(kind, what string) (x any) { // what a parcel of that kind has of its agent
		p, _, _ := full(&Host{}, kind).pack()
		_, body, _ := bytes.Cut(p.data, []byte("\n"))
		var m map[string]any
		json.Unmarshal(body, &m)
		return m[what]
	}
	with := func(data []byte) parcel { return parcel{good.read, good.sent, data} }
	// sealed gives what is not of this version, so only that is wrong with it.
	sealed := func(number int, change func(m map[string]any)) parcel {
		_, body, _ := bytes.Cut(good.data, []byte("\n"))
		var m map[string]any
		json.Unmarshal(body, &m)
		change(m)
		body, _ = json.Marshal(m)
		sum := sha256.Sum256(body)
		return with(append(fmt.Appendf(nil, "%s %d %s\n", stateMark, number, hex.EncodeToString(sum[:])), body...))
	}
	bad := map[string]parcel{
		"nothing": with(nil), "one line": with([]byte("workmate-session 1 ab\n")), "of another moment": {good.read + 1, good.sent, good.data},
		"with other input": {good.read, good.sent + 1, good.data}, "longer": with(append(bytes.Clone(good.data), ' ')),
		"too large":           with(append(bytes.Clone(good.data), make([]byte, mostState)...)),
		"too new":             sealed(states.own+1, func(map[string]any) {}),
		"too old":             sealed(states.own-1, func(map[string]any) {}),
		"an unknown field":    sealed(states.own, func(m map[string]any) { m["More"] = 1 }),
		"without a session":   sealed(states.own, func(m map[string]any) { m["Session"] = "" }),
		"without a tool list": sealed(states.own, func(m map[string]any) { m["Gauge"].(map[string]any)["Tools"] = nil }),
		"a turn too many":     sealed(states.own, func(m map[string]any) { m["Turns"] = 9 }),
		"of another kind":     sealed(states.own, func(m map[string]any) { m["Kind"] = wire.Claude }),
		"of another account":  sealed(states.own, func(m map[string]any) { m["Account"] = "b" }),
		"without its agent":   sealed(states.own, func(m map[string]any) { delete(m, own) }),
		// The account of the other kind has the same ID, so only the rest can show it.
		"called the other kind":   sealed(states.own, func(m map[string]any) { m["Kind"] = otherKind }),
		"with the other agent":    sealed(states.own, func(m map[string]any) { m[own], m[other] = nil, of(otherKind, other) }),
		"with both agents":        sealed(states.own, func(m map[string]any) { m[other] = of(otherKind, other) }),
		"with a field of another": sealed(states.own, func(m map[string]any) { m[own].(map[string]any)["Other"] = 1 }),
		"no numbers":              sealed(states.own, func(m map[string]any) { m["Halts"] = "x" }),
	}
	if kind == wire.OpenAI {
		for _, x := range []string{"Thread", "Calls", "Edits", "Paths", "Totals", "Shown"} { // Codex cannot go on without these
			bad["without "+x] = sealed(states.own, func(m map[string]any) { delete(m[own].(map[string]any), x) })
		}
	}
	for i := 0; i < len(good.data); i += 97 {
		bad[fmt.Sprint("cut off at ", i)] = with(good.data[:i])
		other := bytes.Clone(good.data)
		other[i] ^= 1
		bad[fmt.Sprint("changed at ", i)] = with(other)
	}
	for name, p := range bad {
		asked := false
		h := &Host{After: func(string, Action) Afterwards { asked = true; return nil }, Emit: func(string, wire.Event) { asked = true }}
		v := &view{tape: newTape(func(string) { asked = true })}
		if r, err := h.unpack(p, ownAccount, nil, v); err == nil || r != nil {
			t.Errorf("%s: it is taken", name)
		}
		if asked || h.all != nil || v.at != 0 || h.beside.Load() != 0 {
			t.Errorf("%s: it changed something", name)
		}
	}
	if _, err := (&Host{}).unpack(sealed(states.own, func(map[string]any) {}), ownAccount, nil, &view{}); err != nil {
		t.Errorf("the others are refused for another reason: %v", err)
	}
	if _, err := (&Host{}).unpack(bad["too new"], ownAccount, nil, &view{}); err == nil || !strings.Contains(err.Error(), "number") {
		t.Errorf("too new: %v", err)
	}
}

// An app reads the number before its own, once it knows how those differ, and no other.
func TestTheNumberBeforeItsOwn(t *testing.T) {
	good, _, _ := full(&Host{}, wire.Own).pack()
	next := format{own: states.own + 1, before: func(m map[string]json.RawMessage) error {
		m["Notes"] = json.RawMessage(`"from before"`)
		return nil
	}}
	if s, err := next.open(good); err != nil || s.Notes != "from before" || s.Session == "" {
		t.Errorf("%v, notes %q", err, s.Notes)
	}
	next.before = func(map[string]json.RawMessage) error { return io.ErrUnexpectedEOF }
	if _, err := next.open(good); err == nil {
		t.Error("taken, although it could not be turned into its own")
	}
	next.own++
	if _, err := next.open(good); err == nil {
		t.Error("two numbers before its own is taken")
	}
}

func TestATooLargeStateStays(t *testing.T) {
	p := parted(t, mayI("1", "Bash", `{"command":"ask me"}`))
	r := p.run()
	r.mu.Lock()
	r.notes = strings.Repeat("x", mostState)
	r.mu.Unlock()
	if _, why := r.letGo(0); !strings.Contains(why, "too large") {
		t.Fatalf("why: %q", why)
	}
	if p.step(seenLine{Do: "no", Nth: 1}); p.run() != r || len(r.asks) > 0 {
		t.Error("the session does not go on")
	}
}

// ---- What is not in it ----

func TestNoKeyAndNoRightIsInIt(t *testing.T) { both(t, noKeyAndNoRightIsInIt) }

func noKeyAndNoRightIsInIt(t *testing.T, kind string) {
	secret := Account{ID: kind, Kind: kind, Name: "SECRETname", Dir: "SECRETdir", URL: "http://127.0.0.1:1/SECRETurl", Key: "SECRETkey", Start: "SECRETstart", Args: "SECRETargs", Sum: "SECRETsum"}
	p := newPlayer(t)
	p.folder, p.kind = t.TempDir(), kind
	p.h.Env = []string{"SECRETenv=SECRETvalue"}
	p.h.Keeper = &notes{list: []Kept{{ID: "SECRETkept", Hash: "SECREThash", Got: &Said{OK: true}}}}
	p.h.Tools[0].Description = "SECRETtool"
	job := p.job("m1")
	job.Account, job.Hidden, job.History = secret, []string{"/SECREThidden"}, "SECREThistory"
	job.Files, job.Linked, job.Earlier = func(context.Context, Place) error { return errors.New("SECRETfile") }, "/SECRETlinked", "/SECRETearlier"
	job.Conversation = "c"
	for _, m := range []string{"m1", "m2"} { // the second one keeps its job
		job.Message = m
		if err := p.h.Send(job, "go"); err != nil {
			t.Fatal(err)
		}
		if m == "m1" {
			for _, l := range append(begins(kind), map[string]string{wire.Own: `{"type":"result"}`,
				wire.OpenAI: `{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"u","status":"completed"}}}`}[kind]) {
				p.step(seenLine{Out: l})
			}
		}
	}
	p.step(seenLine{Out: wants(kind, 1, "ask me")})
	p.h.Pause()
	p.step(seenLine{Out: wants(kind, 2, "make it")})
	if p.run().now.job == nil {
		t.Fatal("this shows nothing about the job")
	}
	job.Message = "m3"
	p.h.Send(job, "SECRETlater") // it waits at the server
	parcel, why := p.run().letGo(0)
	if why != "" {
		t.Fatal(why)
	}
	if all := regexp.MustCompile(`SECRET\w*`).FindAllString(string(parcel.data), -1); len(all) > 0 {
		t.Errorf("in it: %q", all)
	}
	if !bytes.Contains(parcel.data, []byte("ask me")) {
		t.Error("the question is not in it, so this shows nothing")
	}
	if !slices.Equal(p.back, []string{"m3"}) {
		t.Errorf("given back: %q", p.back)
	}
}

// A private thread is never handed on to another app, so nothing of it is written down for that.
func TestAPrivateThreadIsNotPacked(t *testing.T) {
	r := &run{session: "s", host: &Host{Private: true}}
	if p, back, err := r.pack(); !errors.Is(err, errPrivatePack) || len(p.data)+len(back) != 0 {
		t.Errorf("it is packed: %v", err)
	}
}
