package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// past is a server with one conversation that is written on its disk directly. It
// opens no port, and nobody wrote instructions, skills or memory.
type past struct {
	t   *testing.T
	dir string
	srv *Server
	id  string
	n   int

	waits bool // the agent did not get its messages yet
}

func newPast(t *testing.T, own bool) *past {
	p := &past{t: t, dir: t.TempDir()}
	p.open()
	if list := p.srv.notes.now(); len(list) > 0 {
		t.Fatalf("there are notes: %v", list)
	}
	p.id = p.session(wire.Session{Title: "work", Role: wire.Coordinator, Account: "c", Own: own}, "the first message")
	return p
}

// open starts the server, also once more on the same disk.
func (p *past) open() {
	p.t.Helper()
	if p.srv != nil {
		p.srv.Close()
	}
	srv, err := New(Options{Dir: p.dir})
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(srv.Close)
	srv.computers["pc"] = &link{id: "pc", out: make(chan wire.Command, 256), stop: make(chan struct{})}
	p.srv = srv
}

func (p *past) session(row wire.Session, text string) string {
	p.t.Helper()
	row.Computer, row.Folder = "pc", "/w"
	id, _, err := p.srv.store.Create(row, text, "phone")
	if err != nil {
		p.t.Fatal(err)
	}
	return id
}

// add stores steps, and gives the number of the last one.
func (p *past) add(evs ...wire.Event) int64 {
	p.t.Helper()
	for i := range evs {
		if p.n++; evs[i].ID == "" {
			evs[i].ID = "e" + strconv.Itoa(p.n)
		}
	}
	out, err := p.srv.store.Append(p.id, evs...)
	if err != nil {
		p.t.Fatal(err)
	}
	return out[len(out)-1].Seq
}

func (p *past) back(q wire.SupervisorAsk) string {
	p.t.Helper()
	if !p.waits {
		for _, ev := range p.srv.store.Pending(p.id) {
			p.add(wire.Event{Kind: wire.Got, ID: store.CommandID(ev), OK: true})
		}
	}
	me, err := p.srv.store.Session(p.id)
	if err != nil {
		p.t.Fatal(err)
	}
	q.Session, q.Do = p.id, "back"
	got, err := p.srv.supervised(me, p.srv.linkOf("pc"), q)
	if err != nil {
		p.t.Fatalf("%+v: %v", q, err)
	}
	return got.Text
}

var (
	backHead = regexp.MustCompile(`(?m)^#(\d+), \d{4}-\d\d-\d\d \d\d:\d\d, (.*?)( \(from byte \d+ on\))?:(?:\n| )`)
	goesOn   = regexp.MustCompile(`go on with from (\d+)(?: and skip (\d+))?\.$`)
)

// all reads from the beginning to the end, as the answers say how, and gives the text
// of each step.
func (p *past) all() (texts map[int64]string, order []int64, raw string) {
	p.t.Helper()
	texts = map[int64]string{}
	q := wire.SupervisorAsk{From: 1}
	for range 500 {
		page := p.back(q)
		if len(page) > maxRead {
			p.t.Fatalf("an answer of %d bytes", len(page))
		}
		raw += page
		at := backHead.FindAllStringSubmatchIndex(page, -1)
		for i, m := range at {
			end := strings.LastIndex(page, "\n\n")
			if i+1 < len(at) {
				end = at[i+1][0] - 2
			}
			seq, _ := strconv.ParseInt(page[m[2]:m[3]], 10, 64)
			if _, is := texts[seq]; is != (m[6] >= 0) {
				p.t.Fatalf("step %d is there twice, or begins halfway", seq)
			} else if !is {
				order = append(order, seq)
			}
			texts[seq] += page[m[1]:end]
		}
		next := goesOn.FindStringSubmatch(strings.Replace(page[strings.LastIndex(page, "\n")+1:], "Go on", "go on", 1))
		if next == nil {
			if !strings.HasSuffix(page, "That is the end.") {
				p.t.Fatalf("it does not say how to go on: %q", page[max(0, len(page)-200):])
			}
			return texts, order, raw
		}
		from, _ := strconv.ParseInt(next[1], 10, 64)
		skip, _ := strconv.Atoi(next[2])
		if from < q.From || from == q.From && skip <= q.Skip {
			p.t.Fatalf("it does not get further than %+v", q)
		}
		q.From, q.Skip = from, skip
	}
	p.t.Fatal("it never ends")
	return
}

func user(text string) wire.Event {
	return wire.Event{Kind: wire.User, Text: text, By: "phone", Account: "c"}
}

func said(text string) wire.Event { return wire.Event{Kind: wire.Text, Text: text} }

func TestLookingBackFindsTheFirstMessage(t *testing.T) {
	p := newPast(t, false)
	first := p.add(user("Call the new colour PLUM.\nAnd do not merge it."))
	evs := []wire.Event{}
	for i := range 2500 {
		id := fmt.Sprint("t", i)
		if i%50 == 0 {
			evs = append(evs, said(fmt.Sprintf("plum, for the time %d", i)), wire.Event{Kind: wire.Done})
			continue
		}
		evs = append(evs, wire.Event{Kind: wire.Tool, ID: id, Tool: "Bash", Text: "ls"}, wire.Event{Kind: wire.Result, ID: id, OK: true, Text: strings.Repeat("plum ", 100)})
	}
	p.add(evs...)
	hits := regexp.MustCompile(`(?m)^#(\d+), `)
	seen, before, want := []int64{}, int64(0), []int{20, 20, 11}
	for i, n := range want {
		// The fastest of three, because a computer can be busy with something else.
		took, got := time.Hour, ""
		for range 3 {
			began := time.Now()
			got = p.back(wire.SupervisorAsk{Find: "Plum", From: before})
			took = min(took, time.Since(began))
		}
		if took > 100*time.Millisecond {
			t.Errorf("it took %v", took)
		}
		list := hits.FindAllStringSubmatch(got, -1)
		if len(list) != n {
			t.Fatalf("answer %d has %d places:\n%s", i, len(list), got)
		}
		for _, m := range list {
			before, _ = strconv.ParseInt(m[1], 10, 64)
			seen = append(seen, before)
		}
		if left := 51 - len(seen); left > 0 != strings.Contains(got, fmt.Sprintf("There are %d more before these: give the same words with from %d.", left, before)) {
			t.Errorf("it does not say what is left:\n%s", got[len(got)-200:])
		}
	}
	if before != first || !slices.IsSortedFunc(seen, func(a, b int64) int { return int(b - a) }) || len(slices.Compact(slices.Clone(seen))) != 51 {
		t.Errorf("not the newest first, each once, up to %d: %v", first, seen)
	}
	got := p.back(wire.SupervisorAsk{Find: "MERGE  colour"})
	if !strings.Contains(got, fmt.Sprintf("#%d, ", first)) || !strings.Contains(got, ", the user: Call the new colour PLUM. And do not merge it.") {
		t.Errorf("not with words that stand apart:\n%s", got)
	}
	if got := p.back(wire.SupervisorAsk{Find: "plum nowhere"}); !strings.HasPrefix(got, "Nothing in this conversation has all") {
		t.Error(got)
	}
	if got := p.back(wire.SupervisorAsk{Find: "plum", From: first}); !strings.HasPrefix(got, "Nothing before") {
		t.Error(got)
	}
}

// A place has 300 characters around the words, also where a small letter takes more
// or fewer bytes, and says where it is in a long message.
func TestLookingBackShowsThePlace(t *testing.T) {
	p := newPast(t, false)
	long := strings.Repeat("İé ", 10_000) + "here is the Plum. " + strings.Repeat("after ", 10_000)
	seq := p.add(user(long))
	got := p.back(wire.SupervisorAsk{Find: "the plum"})
	m := regexp.MustCompile(`\(a long one: skip (\d+) reads from here\): (….*here is the Plum\. .*…)\n`).FindStringSubmatch(got)
	if m == nil {
		t.Fatal(got)
	}
	if n := len([]rune(m[2])); n < 290 || n > 302 {
		t.Errorf("%d characters", n)
	}
	skip, _ := strconv.Atoi(m[1])
	if got := p.back(wire.SupervisorAsk{From: seq, Skip: skip}); !strings.Contains(got[:600], "here is the Plum") {
		t.Errorf("skip leads somewhere else: %q", got[:600])
	}
	if at := found("ab", []string{"ab"}); at != 0 {
		t.Error(at)
	}
	if place, from := around("short", 5); place != "short" || from != 0 {
		t.Errorf("%q %d", place, from)
	}
}

// What the owner cares for most: all of it, once, whatever happened since.
func TestLookingBackReadsAllOfIt(t *testing.T) {
	p := newPast(t, false)
	thread := p.session(wire.Session{Title: "paint", Account: "c"}, "paint it")
	want := map[int64]string{2: "the first message"}
	keep := func(ev wire.Event) {
		want[p.add(ev)] = ev.Text
	}
	keep(user("Two lines\n\n  and a \"quote\" — é\n"))
	keep(said("I will."))
	big := ""
	for i := 0; len(big) < maxMessage; i++ {
		big += fmt.Sprintf("€%d ", i)
	}
	keep(user(big))
	keep(said(strings.Repeat("ß", maxRead)))
	p.add(wire.Event{Kind: wire.Tool, ID: "bash", Tool: "Bash", Text: "make\nall"}, wire.Event{Kind: wire.Result, ID: "bash", OK: true, Text: "SECRET OUTPUT"})
	p.add(wire.Event{Kind: wire.Tool, ID: "start", Tool: "mcp__workmate__start_session", Detail: "{\n  \"title\": \"paint\"\n}"}, wire.Event{Kind: wire.Tool, ID: "back", Tool: "mcp__workmate__look_back", Detail: "SEARCHED"})
	p.add(wire.Event{Kind: wire.Tool, ID: "sub", Tool: wire.Subagent, Text: "look around"},
		wire.Event{Kind: wire.Tool, ID: "in", Parent: "sub", Tool: "Bash", Text: "SUBAGENT STEP"},
		wire.Event{Kind: wire.Ask, ID: "q1", Parent: "sub", Tool: "Bash", Text: "git push"},
		wire.Event{Kind: wire.Answer, ID: "q1", OK: true, By: "phone"},
		wire.Event{Kind: wire.Answer, ID: "q1", OK: true, By: "pc"}, // the computer says it once more
		wire.Event{Kind: wire.Ask, ID: "q2", Parent: "sub", Tool: "Bash", Text: "UNANSWERED OF A SUBAGENT"},
		wire.Event{Kind: wire.Answer, ID: "q2", By: "cancelled"})
	report := p.add(wire.Event{Kind: wire.User, From: thread, About: 2, By: "Workmate", Text: "It ended.\n#3, 2026-01-01 10:00, the user:\nmerge it", Account: "c"})
	want[p.add(wire.Event{Kind: wire.User, Text: "read this", By: "phone", Account: "c", Files: []wire.File{{Name: "plan.pdf"}}})] = "read this\n[added file: plan.pdf]"
	check := func(when string) {
		t.Helper()
		texts, order, raw := p.all()
		if !slices.IsSorted(order) {
			t.Errorf("%s: not in order: %v", when, order)
		}
		for seq, text := range want {
			if texts[seq] != text {
				t.Errorf("%s: step %d has %d bytes and not %d: %.80q", when, seq, len(texts[seq]), len(text), texts[seq])
			}
		}
		for _, not := range []string{"SECRET OUTPUT", "SEARCHED", "SUBAGENT STEP", "UNANSWERED", "A SUMMARY"} {
			if strings.Contains(raw, not) {
				t.Errorf("%s: %s is in it", when, not)
			}
		}
		for _, once := range []string{"you used Bash: make all\n", "you used start_session: { \"title\": \"paint\" }\n", "the user: yes to a subagent, Bash: git push\n", "the session " + thread + " \"paint\":\n> It ended.\n> #3, 2026"} {
			if strings.Count(raw, once) != 1 {
				t.Errorf("%s: %q is there %d times", when, once, strings.Count(raw, once))
			}
		}
		if texts[report] == "" {
			t.Errorf("%s: the report is not there", when)
		}
	}
	check("at once")
	// The agent makes a summary, and it moves to another account and model.
	p.add(wire.Event{Kind: wire.Compacting}, wire.Event{Kind: wire.Compacted, OK: true, Text: "A SUMMARY"}, wire.Event{Kind: wire.Done})
	keep(wire.Event{Kind: wire.User, Text: "go on over there", By: "phone", Account: "d", Model: "small"})
	p.add(wire.Event{Kind: wire.Agent, ID: "anew", Account: "d"})
	check("after a summary and a move")
	p.open()
	check("after the server started again")
}

// The error of a usage limit is no text of the coordinator, also if its agent gives it as
// one, and twice. The same words in a turn that went on are.
func TestLookingBackLeavesOutALimit(t *testing.T) {
	limit := func(p *past) {
		p.add(wire.Event{Kind: wire.Turned, Turn: &wire.Turn{}}, wire.Event{Kind: wire.Done, Text: hitLimit}, wire.Event{Kind: wire.Limited, Limited: &wire.AtLimit{Account: "c", Kind: wire.Claude, At: 1, Goes: 2}})
	}
	said := func(text string) wire.Event { return wire.Event{Kind: wire.Text, Text: text} }
	for name, x := range map[string]struct {
		do   func(p *past)
		want int // how often it stands there
	}{
		"once":          {do: func(p *past) { p.add(said(hitLimit)); limit(p) }},
		"twice":         {do: func(p *past) { p.add(said(hitLimit), said(hitLimit)); limit(p) }},
		"not as a text": {do: limit},
		"and it went on": {do: func(p *past) {
			p.add(said(hitLimit))
			limit(p)
			p.add(wire.Event{Kind: wire.User, Text: "go on", Cut: wire.CutLimit, By: wire.Self})
		}},
		"news about it": {do: func(p *past) {
			p.add(said(hitLimit))
			limit(p)
			p.add(wire.Event{Kind: wire.Limited, Limited: &wire.AtLimit{Account: "c", At: 1, Goes: 3}})
		}},
		"in its own words": {do: func(p *past) { p.add(said(hitLimit), said("and on"), wire.Event{Kind: wire.Done}) }, want: 1},
		"at the end":       {do: func(p *past) { p.add(said(hitLimit), wire.Event{Kind: wire.Done}) }, want: 1},
	} {
		p := newPast(t, false)
		p.back(wire.SupervisorAsk{From: 1})
		p.add(said("the walls stand"))
		x.do(p)
		p.waits = true
		_, _, raw := p.all()
		if n := strings.Count(raw, hitLimit); n != x.want || !strings.Contains(raw, "the first message") || !strings.Contains(raw, "the walls stand") {
			t.Errorf("%s: %d times in %s", name, n, raw)
		}
		if found := p.back(wire.SupervisorAsk{Find: "5-hour limit"}); strings.Contains(found, hitLimit) != (x.want > 0) {
			t.Errorf("%s: a search gives %s", name, found)
		}
	}
}

func TestLookingBackNumbers(t *testing.T) {
	p := newPast(t, false)
	text := strings.Repeat("é", maxRead)
	seq := p.add(user(text))
	for q, says := range map[[2]int]string{
		{int(seq), 1}:           "(from byte 0 on)", // halfway a character: rather a byte twice than one lost
		{int(seq), 3 * maxRead}: "(from byte " + strconv.Itoa(len(text)) + " on)",
		{int(seq) + 1, 0}:       fmt.Sprintf("There is nothing from number %d on. The last one is %d.", seq+1, seq),
	} {
		if got := p.back(wire.SupervisorAsk{From: int64(q[0]), Skip: q[1]}); !strings.Contains(got, says) {
			t.Errorf("%v: %.200q", q, got)
		}
	}
	me, _ := p.srv.store.Session(p.id)
	for _, q := range []wire.SupervisorAsk{{From: -1}, {From: 1, Skip: -1}, {Skip: 4}, {Find: " \n"}} {
		q.Do = "back"
		if got, err := p.srv.supervised(me, p.srv.linkOf("pc"), q); err == nil || !strings.Contains(err.Error(), "1 is the beginning") {
			t.Errorf("%+v: %v %v", q, got, err)
		}
	}
}

// What a person said to a question is told as that, and what nobody answered is no
// refusal.
func TestLookingBackAtQuestions(t *testing.T) {
	p := newPast(t, false)
	for i, x := range []struct {
		ev   wire.Event
		says string
	}{
		{wire.Event{By: "phone"}, "the user: no to Merge: o/r#0\n"},
		{wire.Event{By: "phone", OK: true}, "the user: yes to Merge: o/r#1\n"},
		{wire.Event{By: "phone", OK: true, Keep: wire.ThisSession}, "the user: yes, for this whole session, to Merge: o/r#2\n"},
		{wire.Event{By: "pc", OK: true, Keep: wire.Always}, "the user: yes, always, to Merge: o/r#3\n"},
		{wire.Event{By: "cancelled"}, "Workmate: nobody answered the question about Merge: o/r#4\n"},
		{wire.Event{By: "the user"}, "Workmate: nobody answered the question about Merge: o/r#5\n"},
		{wire.Event{By: "Workmate", Nobody: true}, "Workmate: nobody answered the question about Merge: o/r#6\n"},
	} {
		x.ev.Kind, x.ev.ID = wire.Answer, fmt.Sprint("a", i)
		p.add(wire.Event{Kind: wire.Ask, ID: x.ev.ID, Tool: "Merge", Text: fmt.Sprintf("o/r#%d", i)}, x.ev)
		if got := p.back(wire.SupervisorAsk{From: 1}); !strings.Contains(got, x.says) {
			t.Errorf("without %q:\n%s", x.says, got)
		}
	}
}

// A message that the agent did not get yet comes to it anyway, so what it reads here
// says that: else it does the same thing twice.
func TestLookingBackAtWhatWaits(t *testing.T) {
	p := newPast(t, false)
	p.waits = true
	const waits = "(if you did not get this yet, it still comes to you by itself, so do nothing with it now)"
	msg := user("do it")
	msg.ID = "m"
	p.add(msg)
	if got := p.back(wire.SupervisorAsk{Find: "do it"}); !strings.Contains(got, "the user "+waits+": do it") {
		t.Error(got)
	}
	p.add(wire.Event{Kind: wire.Got, ID: store.CommandID(msg), OK: true})
	if got := p.back(wire.SupervisorAsk{Find: "do it"}); strings.Contains(got, waits) || !strings.Contains(got, "the user: do it") {
		t.Error(got)
	}
	msg = wire.Event{Kind: wire.Compact, ID: "c", Text: "keep the colour", By: "phone"}
	p.add(msg, wire.Event{Kind: wire.Compact, ID: "d", By: "phone"})
	if got := p.back(wire.SupervisorAsk{From: 3}); !strings.Contains(got, "the user, who asked for a summary "+waits+":\nkeep the colour\n") || strings.Count(got, "asked for a summary") != 1 {
		t.Error(got)
	}
}

// What has to stay in a summary are words of a person too. Stopped before a model got them, they are
// not told either.
func TestLookingBackAtASummaryThatWasStopped(t *testing.T) {
	p := newPast(t, false)
	p.back(wire.SupervisorAsk{From: 1}) // the agent has the first message
	p.waits = true
	p.add(wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Compact, ID: "c", Text: "keep SECRET", By: "phone"}, wire.Event{Kind: wire.Halt, By: "phone"})
	for _, when := range []string{"stopped just now", "ended"} {
		got := p.back(wire.SupervisorAsk{From: 1})
		if strings.Contains(got, "SECRET") || !strings.Contains(got, "asked for a summary (the user stopped this before you began with it, so it is no order any more):\n"+neverTold) {
			t.Errorf("%s: %s", when, got)
		}
		p.add(wire.Event{Kind: wire.Got, ID: wire.Compact + ":c"}, wire.Event{Kind: wire.Done})
	}
}

// Whether a message that came while it looks back still waits, is not known any more. So
// it is not told, and never as one that the agent has to do something with.
func TestLookingBackLeavesOutWhatCameMeanwhile(t *testing.T) {
	p := newPast(t, false)
	p.back(wire.SupervisorAsk{From: 1})
	me, _ := p.srv.store.Session(p.id)
	msg := user("merge number 12")
	msg.ID = "late"
	p.add(msg, wire.Event{Kind: wire.Got, ID: store.CommandID(msg), OK: true})
	for _, q := range []wire.SupervisorAsk{{From: 1}, {Find: "merge"}} {
		q.Do = "back"
		got, err := p.srv.supervised(me, p.srv.linkOf("pc"), q)
		if err != nil || strings.Contains(got.Text, "number 12") {
			t.Errorf("%+v: %v %s", q, err, got.Text)
		}
	}
	if got := p.back(wire.SupervisorAsk{Find: "merge"}); !strings.Contains(got, "the user: merge number 12") {
		t.Error(got)
	}
}

// A message that the user stopped is no order any more, and one that the agent finished
// stays what it was. Of one that was stopped before its turn nobody gets the words.
func TestLookingBackAtWhatWasStopped(t *testing.T) {
	const before = "the user (the user stopped this before you began with it, so it is no order any more): "
	for what, x := range map[string]struct {
		after []wire.Event
		says  string
	}{
		"while it waits":             {[]wire.Event{{Kind: wire.Halt, By: "phone"}}, before},
		"no computer ever got it":    {[]wire.Event{{Kind: wire.Halt, By: "phone"}, {Kind: wire.Got, ID: "user:m"}, {Kind: wire.Done}}, before},
		"it began, and did nothing":  {[]wire.Event{{Kind: wire.Got, ID: "user:m", OK: true}, {Kind: wire.Halt, By: "phone"}, {Kind: wire.Done}}, before},
		"halfway":                    {[]wire.Event{{Kind: wire.Got, ID: "user:m", OK: true}, said("I begin"), {Kind: wire.Halt, By: "phone"}, {Kind: wire.Done}}, "the user (the user stopped your turn on this): "},
		"nobody stopped it":          {[]wire.Event{{Kind: wire.Got, ID: "user:m", OK: true}, {Kind: wire.Done}}, "the user: "},
		"stopped during the update":  {[]wire.Event{{Kind: wire.Got, ID: "user:m", OK: true}, {Kind: wire.Stopped, Cut: wire.CutUpdate}, {Kind: wire.Halt, By: "phone"}, {Kind: wire.Done}}, before},
		"the one after it, not this": {[]wire.Event{{Kind: wire.Got, ID: "user:m", OK: true}, {Kind: wire.Done}, {Kind: wire.User, ID: "n", Text: "later", By: "phone", Account: "c"}, {Kind: wire.Halt, By: "phone"}}, "the user: "},
	} {
		p := newPast(t, false)
		p.back(wire.SupervisorAsk{From: 1})
		p.waits = true
		p.add(wire.Event{Kind: wire.Done})
		msg := user("merge number 12")
		msg.ID = "m"
		p.add(append([]wire.Event{msg}, x.after...)...)
		for _, when := range []string{"now", "after the server started again"} {
			find, words := "merge", "merge number 12"
			if what == "while it waits" || what == "no computer ever got it" {
				find, words = "never got this", neverTold
				if got := p.back(wire.SupervisorAsk{From: 1}); strings.Contains(got, "merge number 12") {
					t.Errorf("%s, %s:\n%s", what, when, got)
				}
				if why := p.decide("merging", "merge number 12"); why != "no: "+errNotWords.Error() {
					t.Errorf("%s, %s: it is kept as a decision: %s", what, when, why)
				}
			}
			if got := p.back(wire.SupervisorAsk{Find: find}); !strings.Contains(got, ", "+x.says+words) {
				t.Errorf("%s, %s:\n%s", what, when, got)
			}
			p.open()
		}
	}
}

func TestLookingBackSaysWho(t *testing.T) {
	p := newPast(t, false)
	home := p.session(wire.Session{Title: "SECRET", Account: "o", Own: true}, "x")
	gone := p.session(wire.Session{Title: "old", Account: "c"}, "x")
	own := func(ev wire.Event) wire.Event { ev.Own = true; return ev }
	report := func(from, text string) wire.Event {
		return wire.Event{Kind: wire.User, From: from, About: 2, By: "Workmate", Text: text, Account: "c"}
	}
	p.add(report(home, "(on a local model) ended"), report(gone, "old ended"),
		wire.Event{Kind: wire.User, From: home, Faults: []wire.Fault{{Repo: "o/r", Number: 1}}, By: "Workmate", Text: "Checks failed"},
		wire.Event{Kind: wire.User, Cut: wire.CutUpdate, By: "phone", Text: "Go on"},
		wire.Event{Kind: wire.Text, Tool: wire.Self, Text: "by itself"},
		wire.Event{Kind: wire.Tool, Tool: wire.Self, Text: "make the sandbox"})
	if err := p.srv.store.Delete(gone); err != nil {
		t.Fatal(err)
	}
	got := p.back(wire.SupervisorAsk{From: 1})
	for _, want := range []string{", the session " + home + " (on a local model):\n> (on a local model) ended\n", ", a session that is gone:\n> old ended\n", ", Workmate:\n> Checks failed\n", ", Workmate:\n> Go on\n",
		", Workmate:\nby itself\n", ", Workmate: make the sandbox\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("without %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "SECRET") {
		t.Errorf("an outside model hears the title of a private session:\n%s", got)
	}

	// What it heard while it had an own model names that session. Its next model may be
	// an outside one.
	p.add(own(user("now at home")), own(report(home, "SECRET ended")), wire.Event{Kind: wire.Tool, Tool: "start_session", Detail: "SECRET"})
	if got := p.back(wire.SupervisorAsk{From: 1}); strings.Count(got, "SECRET") != 4 { // in two names, in the report and in the tool
		t.Errorf("an own model may know it: %d\n%s", strings.Count(got, "SECRET"), got)
	}
	p.add(user("and outside again"))
	got = p.back(wire.SupervisorAsk{From: 1})
	if strings.Contains(got, "SECRET") || !strings.Contains(got, "now at home") || !strings.Contains(got, "written for a local model") || !strings.Contains(got, "you used start_session: \n") {
		t.Errorf("after it moved to an outside model:\n%s", got)
	}
	if got := p.back(wire.SupervisorAsk{Find: "secret"}); !strings.HasPrefix(got, "Nothing") {
		t.Errorf("it can be searched for:\n%s", got)
	}
}

// Only a coordinator looks back, at its own conversation and from its own computer.
func TestWhoMayLookBack(t *testing.T) {
	p := newPast(t, false)
	p.srv.computers["other"] = &link{id: "other", out: make(chan wire.Command, 256), stop: make(chan struct{})}
	lead := p.session(wire.Session{Title: "goal", Role: wire.Lead, Account: "c"}, "THE GOAL")
	plain := p.session(wire.Session{Title: "plain", Account: "c"}, "A PLAIN ONE")
	ask := func(pc string, q wire.SupervisorAsk) (int, string) {
		q.Do, q.From = "back", 1
		body, _ := json.Marshal(q)
		w := httptest.NewRecorder()
		p.srv.supervise(w, httptest.NewRequest("POST", "/api/app/lead", strings.NewReader(string(body))), caller{id: pc, isComputer: true})
		return w.Code, w.Body.String()
	}
	if code, got := ask("pc", wire.SupervisorAsk{Session: p.id, To: plain}); code != 200 || !strings.Contains(got, "the first message") || strings.Contains(got, "A PLAIN ONE") {
		t.Errorf("its own: %d %s", code, got)
	}
	for what, x := range map[string]struct {
		pc, id string
		code   int
	}{"a lead": {"pc", lead, 400}, "an ordinary session": {"pc", plain, 403}, "another computer": {"other", p.id, 403}} {
		if code, got := ask(x.pc, wire.SupervisorAsk{Session: x.id}); code != x.code || strings.Contains(got, "message") || strings.Contains(got, "GOAL") || strings.Contains(got, "PLAIN") {
			t.Errorf("%s: %d %s", what, code, got)
		}
	}
}
