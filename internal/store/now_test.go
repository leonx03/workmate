package store

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/leonx03/workmate/internal/wire"
)

// work is a session of which each step comes a second after the one before.
type work struct {
	*testing.T
	s   *Store
	dir string
	id  string
	at  int64
}

func atWork(t *testing.T) *work {
	w := &work{T: t, dir: t.TempDir(), at: 1000}
	w.s = open(t, w.dir)
	id, evs, err := w.s.Create(wire.Session{Title: "Title", Computer: "pc", Folder: "/x"}, "hello", "phone")
	if err != nil {
		t.Fatal(err)
	}
	w.id = id
	w.step(wire.Event{Kind: wire.Got, ID: CommandID(evs[1]), OK: true})
	return w
}

// step returns the time of the last of them.
func (w *work) step(evs ...wire.Event) int64 {
	w.Helper()
	for _, ev := range evs {
		w.at += 1000
		ev.At = w.at
		if _, err := w.s.Append(w.id, ev); err != nil {
			w.Fatal(err)
		}
	}
	return w.at
}

// next is a message that the computer begins with.
func (w *work) next(ev wire.Event) int64 {
	w.Helper()
	ev.Kind, ev.ID = wire.User, NewID()
	return w.step(ev, wire.Event{Kind: wire.Got, ID: CommandID(ev), OK: true})
}

// now is what the session does, and looks whether it is the same after a restart.
func (w *work) now() wire.Now {
	w.Helper()
	sum, err := w.s.Session(w.id)
	if err != nil {
		w.Fatal(err)
	}
	again, err := open(w, w.dir).Session(w.id)
	if err != nil {
		w.Fatal(err)
	}
	if !reflect.DeepEqual(sum, again) {
		w.Errorf("after a restart it is %+v %+v, not %+v %+v", again, again.Now, sum, sum.Now)
	}
	if sum.Now == nil {
		w.Fatal("nothing says what it does")
	}
	return *sum.Now
}

func tool(id, name, text string) wire.Event {
	return wire.Event{Kind: wire.Tool, ID: id, Tool: name, Text: text}
}

func result(id string, ok bool, text string) wire.Event {
	return wire.Event{Kind: wire.Result, ID: id, OK: ok, Text: text}
}

func is(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("it is\n%+v, not\n%+v", got, want)
	}
}

func TestThreeSubagentsAtTheSameTime(t *testing.T) {
	w := atWork(t)
	began := w.at
	w.step(wire.Event{Kind: wire.Text, Text: "I ask three."}, tool("a", "Agent", "Read the plan"), tool("b", "Agent", "Read the tests"), tool("c", "Agent", "Try it"))
	a, b, c := w.at-2000, w.at-1000, w.at
	is(t, w.now(), wire.Now{Since: began, Subs: []wire.Sub{
		{ID: "a", Name: "Read the plan", State: wire.SubRunning, Since: a},
		{ID: "b", Name: "Read the tests", State: wire.SubRunning, Since: b},
		{ID: "c", Name: "Try it", State: wire.SubRunning, Since: c},
	}})
	failed := w.step(result("b", false, "The model is\nnot there"))
	done := w.step(result("a", true, "## Report\n\nThe plan is **clear**."))
	is(t, w.now().Subs, []wire.Sub{
		{ID: "c", Name: "Try it", State: wire.SubRunning, Since: c},
		{ID: "b", Name: "Read the tests", State: wire.SubFailed, Since: b, Ended: failed, Said: "The model is not there"},
		{ID: "a", Name: "Read the plan", State: wire.SubDone, Since: a, Ended: done, Said: "Report The plan is **clear**."},
	})
	// What is done stays after the turn, until the next one begins.
	w.step(result("c", true, "It works."), wire.Event{Kind: wire.Text, Text: "All three looked."})
	end := w.step(wire.Event{Kind: wire.Done})
	now := w.now()
	if now.Ended != end || now.Tool != "" || now.Text != "All three looked." || len(now.Subs) != 3 {
		t.Errorf("after the turn it is %+v", now)
	}
	w.step(wire.Event{Kind: wire.User, ID: "waits"})
	if n := len(w.now().Subs); n != 3 {
		t.Errorf("a message that waits leaves %d of the 3", n)
	}
	next := w.step(wire.Event{Kind: wire.Got, ID: "user:waits", OK: true})
	is(t, w.now(), wire.Now{Since: next})
}

func TestTheStepOfNow(t *testing.T) {
	w := atWork(t)
	w.step(tool("1", "Read", "a.go"), wire.Event{Kind: wire.Tool, ID: "2", Tool: "Bash", Text: "go test ./...", Detail: "command: go test ./...\ndescription: Run the tests\ntimeout: 5"})
	began := w.at
	now := w.now()
	is(t, []any{now.Tool, now.Text, now.From}, []any{"Bash", "Run the tests", began})
	w.step(tool("own", wire.Self, "tidies up"))
	is(t, w.now(), now)
	asked := w.step(wire.Event{Kind: wire.Ask, ID: "q", Tool: "Push", Text: "the branch"})
	now = w.now()
	is(t, []any{now.Tool, now.Text, now.From}, []any{"Push", "the branch", asked})
	w.step(wire.Event{Kind: wire.Answer, ID: "q", OK: true})
	is(t, w.now().From, began)
	w.step(result("2", true, ""))
	is(t, w.now().Tool, "Read")
	w.step(result("1", true, ""))
	is(t, w.now().Tool, "")
	w.step(tool("3", "Read", "b.go"), wire.Event{Kind: wire.Done, Text: "The limit is reached"})
	now = w.now()
	is(t, []any{now.Tool, now.Text, now.From}, []any{"", "The limit is reached", int64(0)})
	// A message that no agent took is not a turn, but it says why.
	w.step(wire.Event{Kind: wire.User, ID: "m"}, wire.Event{Kind: wire.Stopped, Text: "That folder is gone"})
	after := w.now()
	is(t, []any{after.Text, after.Since, after.Ended}, []any{"That folder is gone", now.Since, now.Ended})
}

func TestACutTurnKeepsItsSubagents(t *testing.T) {
	w := atWork(t)
	began := w.at
	w.step(tool("a", "Agent", "First"), result("a", true, "ok"), tool("b", "Agent", "Second"))
	cut := w.step(wire.Event{Kind: wire.Stopped, Text: "The computer stopped", Cut: wire.CutOff})
	now := w.now()
	if x := now.Subs[0]; now.Ended != cut || x.ID != "b" || x.State != wire.SubStopped || x.Ended != cut {
		t.Errorf("cut off it is %+v", now)
	}
	w.next(wire.Event{Cut: wire.CutOff, By: wire.Self})
	now = w.now()
	if now.Since != began || now.Ended != 0 || now.Text != "" || len(now.Subs) != 2 {
		t.Errorf("going on it is %+v", now)
	}
	w.step(wire.Event{Kind: wire.Done})
	next := w.next(wire.Event{Text: "And now this"})
	is(t, w.now(), wire.Now{Since: next})
}

// The steps of a subagent inside a subagent come without a result.
func TestAStepWithoutAResult(t *testing.T) {
	w := atWork(t)
	w.step(tool("own", "Read", "a.go"), tool("a", "Agent", "First"), tool("b", "Agent", "Second"), tool("lost", "Bash", "ls"))
	w.step(result("a", true, "ok"))
	is(t, w.now().Tool, "Bash")
	w.step(result("b", true, "ok"))
	is(t, w.now().Tool, "Read")
	w.step(result("own", true, ""), result("lost", true, ""))
	is(t, w.now().Tool, "")
}

// of makes a step or a question that of a subagent.
func of(sub string, ev wire.Event) wire.Event {
	ev.Parent = sub
	return ev
}

func TestWhatEachSubagentDoes(t *testing.T) {
	w := atWork(t)
	began := w.at
	first := w.step(tool("a", "Agent", "First"))
	second := w.step(tool("b", "Agent", "Second"))
	reads := w.step(of("a", tool("a1", "Read", "a.go")))
	runs := w.step(of("b", wire.Event{Kind: wire.Tool, ID: "b1", Tool: "Bash", Text: "go test ./...", Detail: "command: go test ./...\ndescription: Run the tests"}))
	is(t, w.now(), wire.Now{Since: began, Subs: []wire.Sub{
		{ID: "a", Name: "First", State: wire.SubRunning, Since: first, Tool: "Read", Text: "a.go", From: reads},
		{ID: "b", Name: "Second", State: wire.SubRunning, Since: second, Tool: "Bash", Text: "Run the tests", From: runs},
	}})
	// Each asks something, and the answer to one leaves the other.
	asksA := w.step(of("a", wire.Event{Kind: wire.Ask, ID: "qa", Tool: "Write", Text: "a.txt"}))
	asksB := w.step(of("b", wire.Event{Kind: wire.Ask, ID: "qb", Tool: "Bash", Text: "go test ./..."}))
	now := w.now()
	is(t, now.Tool, "")
	is(t, now.Subs[0], wire.Sub{ID: "a", Name: "First", State: wire.SubAsking, Since: first, Tool: "Write", Text: "a.txt", From: asksA})
	is(t, now.Subs[1], wire.Sub{ID: "b", Name: "Second", State: wire.SubAsking, Since: second, Tool: "Bash", Text: "go test ./...", From: asksB})
	w.step(wire.Event{Kind: wire.Answer, ID: "qa", OK: true}, of("a", result("a1", true, "")))
	now = w.now()
	is(t, []any{now.Subs[0].State, now.Subs[0].Tool, now.Subs[1].State}, []any{wire.SubRunning, "", wire.SubAsking})
	// What the session does itself stands apart. One inside a subagent is a step of it.
	own := w.step(tool("own", "Grep", "width"))
	inner := w.step(of("a", tool("a2", "Agent", "Look deeper")))
	now = w.now()
	is(t, []any{now.Tool, now.From, len(now.Subs)}, []any{"Grep", own, 2})
	is(t, []any{now.Subs[0].Tool, now.Subs[0].Text, now.Subs[0].From}, []any{"Agent", "Look deeper", inner})
	// What was still open of one that ended is over, also when it is not the last one.
	ended := w.step(result("a", true, "Done"))
	now = w.now()
	is(t, now.Tool, "Grep")
	is(t, now.Subs[1], wire.Sub{ID: "a", Name: "First", State: wire.SubDone, Since: first, Ended: ended, Said: "Done"})
	w.step(result("own", true, ""))
	is(t, w.now().Tool, "")
	end := w.step(wire.Event{Kind: wire.Stopped, Text: "The computer stopped"})
	is(t, w.now().Subs[0], wire.Sub{ID: "b", Name: "Second", State: wire.SubStopped, Since: second, Ended: end})
}

// An app that says of whom a step is leaves no doubt about those of the session.
func TestAnOwnStepGoesOnAfterTheSubagent(t *testing.T) {
	w := atWork(t)
	w.step(tool("a", "Agent", "First"))
	own := w.step(tool("own", "Bash", "npm test"))
	w.step(of("a", tool("a1", "Read", "a.go")), result("a", true, "Done"))
	now := w.now()
	is(t, []any{now.Tool, now.Text, now.From}, []any{"Bash", "npm test", own})
	w.step(result("own", true, ""))
	is(t, w.now().Tool, "")
	// The next turn can be that of an older app.
	w.step(wire.Event{Kind: wire.Done})
	w.next(wire.Event{Text: "and this"})
	w.step(tool("b", "Agent", "Second"), tool("b1", "Read", "b.go"), result("b", true, "Done"))
	is(t, w.now().Tool, "")
}

// The names of checks come on top of the row, with a limit of their own.
func TestTheNamesOfChecksStaySmall(t *testing.T) {
	for _, name := range []string{"linux-check (rest)", strings.Repeat("<", 80), strings.Repeat("🙂", 80), strings.Repeat(`"`, 80)} {
		w, prs := atWork(t), []wire.PR{}
		for i := range 4 {
			p := wire.PR{Repo: "a/b", Number: i + 1, State: wire.Review, More: 5, Runs: []wire.Check{{Name: "bad " + fmt.Sprint(i), State: wire.ChecksFailed}}}
			for range 29 {
				p.Runs = append(p.Runs, wire.Check{Name: name, State: wire.ChecksPassed})
			}
			prs = append(prs, p)
		}
		w.step(wire.Event{Kind: wire.PRs, PRs: prs})
		w.now()
		sum, _ := w.s.Session(w.id)
		size := 0
		for i, p := range sum.PRs {
			b, _ := json.Marshal(p.Runs)
			size += len(b)
			if len(p.Runs) == 0 || p.Runs[0].Name != "bad "+fmt.Sprint(i) || len(p.Runs)+p.More != 35 {
				t.Errorf("%.8q: number %d has %d checks and %d more: %+v", name, p.Number, len(p.Runs), p.More, p.Runs)
			}
			if d := len(p.Runs) - len(sum.PRs[0].Runs); d < -1 || d > 1 {
				t.Errorf("%.8q: number %d has %d checks, and the first one %d", name, p.Number, len(p.Runs), len(sum.PRs[0].Runs))
			}
		}
		if len(sum.PRs) != 4 || size > maxNames+8 || size < maxNames/2 {
			t.Errorf("%.8q: the checks of %d take %d bytes", name, len(sum.PRs), size)
		}
		if len(prs[0].Runs) != 30 || prs[0].More != 5 {
			t.Error("it changed what came in")
		}
	}
	few := []wire.PR{{Repo: "a/b", Number: 1, Runs: []wire.Check{{Name: "x", State: wire.ChecksPassed}}}}
	if got := fitting(few); !slices.EqualFunc(got, few, wire.PR.Same) || fitting(nil) != nil {
		t.Errorf("%+v", got)
	}
}

// A question always shows, also one of a subagent that is not in the list.
func TestAQuestionOfAnUnknownSubagent(t *testing.T) {
	w := atWork(t)
	asked := w.step(of("gone", wire.Event{Kind: wire.Ask, ID: "q", Tool: "Bash", Text: "ls"}))
	now := w.now()
	is(t, []any{now.Tool, now.Text, now.From}, []any{"Bash", "ls", asked})
}

func TestManySubagents(t *testing.T) {
	w := atWork(t)
	name := func(i int) string { return fmt.Sprint("s", i) }
	for i := range 25 {
		w.step(tool(name(i), "Agent", name(i)))
	}
	if now := w.now(); len(now.Subs) != maxSubs || now.More != 5 {
		t.Errorf("of 25 at work %d show, and %d more", len(now.Subs), now.More)
	}
	for i := range 24 {
		w.step(result(name(i), true, "ok"))
	}
	now := w.now()
	if len(now.Subs) != maxSubs || now.More != 5 || now.Subs[0].ID != "s24" || now.Subs[1].ID != "s23" || now.Subs[19].ID != "s5" {
		t.Errorf("with one at work it is %+v", now)
	}
	// Hundreds, one after the other, take no more room.
	for i := 25; i < 400; i++ {
		w.step(tool(name(i), "Agent", name(i)), result(name(i), true, "ok"))
	}
	now = w.now()
	if len(now.Subs) != maxSubs || now.More != 380 || now.Subs[0].ID != "s24" || now.Subs[1].ID != "s399" {
		t.Errorf("after 400 it is %+v", now)
	}
	if ses, _ := w.s.get(w.id); len(ses.does.subs) > maxSubs+1 {
		t.Errorf("%d are kept", len(ses.does.subs))
	}
}

// small looks at the row, and at the texts in it.
func (w *work) small(text string) {
	w.Helper()
	w.now()
	sum, _ := w.s.Session(w.id)
	b, err := json.Marshal(sum)
	if err != nil || len(b) >= 8<<10 {
		w.Errorf("the row with %q takes %d bytes, %v", text, len(b), err)
	}
	for _, x := range sum.Now.Subs {
		if all := x.Name + x.Said + x.Text; utf8.RuneCountInString(x.Name) > maxName || utf8.RuneCountInString(x.Said) > maxLine || utf8.RuneCountInString(x.Text) > maxName || !utf8.ValidString(all) || strings.ContainsAny(all, "\n\x00\u202e") {
			w.Fatalf("%q, %q, %q", x.Name, x.Said, x.Text)
		}
	}
}

func TestTheRowStaysSmall(t *testing.T) {
	for _, text := range []string{"a long name of what it does ", "een héél lange naam ", "検索してから確認する", "🙂👍", "\x00\u202e\n", "<a> & <b> ", `<<<<`, `"\"`} {
		w := atWork(t)
		for i := range 20 {
			w.step(tool(fmt.Sprintf("toolu_01AbCdEfGhIjKlMnOpQrStU%d", i), "Agent", strings.Repeat(text, 40)))
		}
		for i := range 20 {
			w.step(of(fmt.Sprintf("toolu_01AbCdEfGhIjKlMnOpQrStU%d", i), wire.Event{Kind: wire.Ask, ID: fmt.Sprint("q", i), Tool: "mcp__workmate__" + strings.Repeat("propose_", 6), Text: strings.Repeat(text, 40)}))
		}
		w.small(text)
		for i := range 20 {
			w.step(result(fmt.Sprintf("toolu_01AbCdEfGhIjKlMnOpQrStU%d", i), true, strings.Repeat(text, 4000)))
		}
		w.small(text)
	}
	if got := short(strings.Repeat("a", 81), 80); got != strings.Repeat("a", 79)+"…" {
		t.Error(got)
	}
	if got := short(strings.Repeat("a", 80), 80); got != strings.Repeat("a", 80) {
		t.Error(got)
	}
}

// A row that was given out does not change any more.
func TestTheRowBeforeStays(t *testing.T) {
	w := atWork(t)
	w.step(tool("a", "Agent", "First"), tool("b", "Agent", "Second"))
	sum, _ := w.s.Session(w.id)
	was, _ := json.Marshal(sum)
	w.step(result("a", true, "ok"), tool("c", "Agent", "Third"), wire.Event{Kind: wire.Done})
	if now, _ := json.Marshal(sum); string(now) != string(was) {
		t.Errorf("it became %s, and was %s", now, was)
	}
}

func TestWhatIsPutAwaySaysNothing(t *testing.T) {
	w := atWork(t)
	w.step(tool("a", "Agent", "First"), result("a", true, "ok"), wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Archive, OK: true})
	if sum, _ := w.s.Session(w.id); sum.Now != nil {
		t.Errorf("it says %+v", sum.Now)
	}
	w.step(wire.Event{Kind: wire.Archive})
	if n := len(w.now().Subs); n != 1 {
		t.Errorf("taken back it has %d subagents", n)
	}
}

// An older app sends the next message to an agent that is still at work.
func TestTwoTurnsOfAnOlderApp(t *testing.T) {
	w := atWork(t)
	began := w.at
	w.step(tool("a", "Agent", "First"))
	w.next(wire.Event{Text: "and this"})
	if now := w.now(); now.Since != began || len(now.Subs) != 1 {
		t.Errorf("in the first turn it is %+v", now)
	}
	end := w.step(wire.Event{Kind: wire.Done})
	is(t, w.now(), wire.Now{Since: end})
}

// A command in the background can end after its turn. Then the agent goes on
// without a message.
func TestATurnThatTheAgentBegins(t *testing.T) {
	for _, first := range []wire.Event{{Kind: wire.Text, Text: "The build is ready."}, tool("2", "Read", "build.log")} {
		w := atWork(t)
		w.step(tool("1", "Bash", "make"), tool("a", "Agent", "First"), result("a", true, "ok"), wire.Event{Kind: wire.Text, Text: "It builds."}, wire.Event{Kind: wire.Done})
		over := w.now()
		// What comes late belongs to the turn that ended, and so does what Workmate does after it.
		w.step(result("1", true, "built"), result("a", false, "gone"), tool("own", wire.Self, "tidies up"), result("own", true, ""))
		is(t, w.now(), over)

		began := w.step(first)
		want := wire.Now{Since: began}
		if first.Kind == wire.Tool {
			want.Tool, want.Text, want.From = first.Tool, first.Text, began
		}
		is(t, w.now(), want)
		read := w.step(tool("3", "Read", "a.go"))
		is(t, w.now(), wire.Now{Since: began, Tool: "Read", Text: "a.go", From: read})
		w.step(result("3", true, ""), result("2", true, ""))
		is(t, w.now(), wire.Now{Since: began})
		end := w.step(wire.Event{Kind: wire.Text, Text: "All is well."}, wire.Event{Kind: wire.Done})
		is(t, w.now(), wire.Now{Since: began, Ended: end, Text: "All is well."})
		if sum, _ := w.s.Session(w.id); sum.State != wire.Idle {
			t.Errorf("after its end it is %s", sum.State)
		}
		next := w.next(wire.Event{Text: "And now this"})
		is(t, w.now(), wire.Now{Since: next})
	}
}

// With a stop everything ends, also what still sends its result.
func TestALateResultAfterAStop(t *testing.T) {
	w := atWork(t)
	w.step(tool("1", "Bash", "make"), tool("a", "Agent", "First"), wire.Event{Kind: wire.Stopped, Text: "Stopped by phone"})
	over := w.now()
	w.step(result("1", false, "killed"), result("a", true, "ok"))
	is(t, w.now(), over)
}

func TestTheTimesOfTasks(t *testing.T) {
	w := atWork(t)
	keep := func(list ...wire.Task) []wire.Task {
		t.Helper()
		w.step(wire.Event{Kind: wire.Tasks, Tasks: list})
		w.now()
		sum, _ := w.s.Session(w.id)
		return sum.Tasks
	}
	type task = wire.Task
	got := keep(task{Text: "one", State: "busy", Since: 5, MS: 5}, task{Text: "two", State: "todo", Since: 9e15})
	t1 := w.at
	is(t, got, []task{{Text: "one", State: "busy", Since: t1}, {Text: "two", State: "todo", Since: t1}})
	// What stays keeps its time, also in another place in the list.
	got = keep(task{Text: "two", State: "todo"}, task{Text: "one", State: "busy", Note: "halfway"})
	is(t, got, []task{{Text: "two", State: "todo", Since: t1}, {Text: "one", State: "busy", Note: "halfway", Since: t1}})
	got = keep(task{Text: "one", State: "stuck"}, task{Text: "two", State: "busy"})
	t3 := w.at
	is(t, got, []task{{Text: "one", State: "stuck", Since: t3, MS: t3 - t1}, {Text: "two", State: "busy", Since: t3}})
	keep(task{Text: "one", State: "busy"}, task{Text: "two", State: "busy"})
	t4 := w.at
	got = keep(task{Text: "one", State: "done", MS: 1}, task{Text: "another two", State: "busy"})
	is(t, got, []task{{Text: "one", State: "done", Since: w.at, MS: t3 - t1 + w.at - t4}, {Text: "another two", State: "busy", Since: w.at}})
	// Two with the same text are two.
	t5 := w.at
	got = keep(task{Text: "same", State: "done"}, task{Text: "same", State: "todo"})
	got = keep(got...)
	is(t, got, []task{{Text: "same", State: "done", Since: t5 + 1000}, {Text: "same", State: "todo", Since: t5 + 1000}})
}
