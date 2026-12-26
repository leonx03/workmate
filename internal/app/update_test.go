package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// ---- An agent that works ----

// With this set, the test program is an agent that does what a message says, and
// asks for each step as Claude Code does. It names a folder, where the agent writes
// down what it ran and heard. The steps of a message stand between semicolons:
//
//	run quick a     a command
//	run slow a      one that goes on until there is a file "go-a"
//	pair slow a, quick b  two at once; the second begins once there is a file "go-late"
//	helper a        a helper that goes on until "go-a"
//	behind a        the same, as a command in the background
//	write a         thinks until "go-a" and then says it
//
// After an update it first does what did not run, and then the rest.
const worksAsAgent = "WORKMATE_TEST_WORKER"

type worker struct {
	dir, talk string
	mu        sync.Mutex
	n         int
	waits     map[string]chan json.RawMessage
	stops     map[string]chan struct{}
	turn      sync.Mutex
}

func workingAgent(dir string) {
	w := &worker{dir: dir, talk: fmt.Sprintf("talk-%d", os.Getpid()), waits: map[string]chan json.RawMessage{}, stops: map[string]chan struct{}{}}
	for _, a := range os.Args {
		if m := regexp.MustCompile(`talk-\d+`).FindString(a); m != "" {
			w.talk = m
		}
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 1<<20)
	for in.Scan() {
		var m struct {
			Type    string
			Message struct{ Content string }
			Request struct {
				Subtype string
				Task    string `json:"task_id"`
			}
			Response struct {
				ID       string `json:"request_id"`
				Response json.RawMessage
			}
		}
		if json.Unmarshal(in.Bytes(), &m) != nil {
			continue
		}
		w.mu.Lock()
		switch {
		case m.Type == "control_response" && w.waits[m.Response.ID] != nil:
			w.waits[m.Response.ID] <- m.Response.Response
		case m.Request.Subtype == "stop_task" && w.stops[m.Request.Task] != nil:
			close(w.stops[m.Request.Task])
			delete(w.stops, m.Request.Task)
		case m.Type == "user":
			go w.answer(m.Message.Content)
		}
		w.mu.Unlock()
	}
}

func (w *worker) says(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	fmt.Printf(format+"\n", args...)
}

func (w *worker) id(what string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.n++
	return fmt.Sprintf("%s-%d-%d", what, os.Getpid(), w.n)
}

func (w *worker) note(file, text string) { hears(filepath.Join(w.dir, file), text) }

// until waits for a file, and says whether something stopped that.
func (w *worker) until(name string, stop chan struct{}) (stopped bool) {
	for {
		if _, err := os.Stat(filepath.Join(w.dir, "go-"+name)); err == nil {
			return false
		}
		select {
		case <-stop:
			return true
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (w *worker) asks(request string) string {
	id := w.id("ask")
	c := make(chan json.RawMessage, 1)
	w.mu.Lock()
	w.waits[id] = c
	w.mu.Unlock()
	w.says(`{"type":"control_request","request_id":%q,"request":%s}`, id, request)
	return string(<-c)
}

var notRun = regexp.MustCompile(`(?m)^- Bash: (.+)$`)

func (w *worker) answer(text string) {
	w.turn.Lock()
	defer w.turn.Unlock()
	w.note("heard", text)
	w.says(`{"type":"system","subtype":"init","session_id":%q}`, w.talk)
	rest := filepath.Join(w.dir, "rest-"+w.talk)
	var steps []string
	switch {
	case strings.HasPrefix(text, "/compact"):
		w.until("compact", nil)
	case strings.Contains(text, "This comes from Workmate"):
		if _, list, ok := strings.Cut(text, "These steps did not run"); ok {
			list, _, _ = strings.Cut(list, "\n\n")
			for _, m := range notRun.FindAllStringSubmatch(list, -1) {
				steps = append(steps, "run "+m[1])
			}
		}
		b, _ := os.ReadFile(rest)
		if more := string(b); more != "" {
			steps = append(steps, strings.Split(more, "; ")...)
		} else if _, first, ok := strings.Cut(text, "\n\ndo: "); ok {
			steps = append(steps, strings.Split(first, "; ")...)
		}
	default:
		steps = strings.Split(strings.TrimPrefix(text, "do: "), "; ")
	}
	for i, s := range steps {
		os.WriteFile(rest, []byte(strings.Join(steps[i+1:], "; ")), 0o600)
		w.step(s)
	}
	w.says(`{"type":"result"}`)
}

func (w *worker) step(s string) {
	do, what, _ := strings.Cut(s, " ")
	switch do {
	case "run":
		w.tool("Bash", what, "")
	case "pair":
		one, two, _ := strings.Cut(what, ", ")
		var wg sync.WaitGroup
		second := w.shows("Bash", two, "")
		wg.Go(func() { w.tool("Bash", one, "") })
		w.until("late", nil)
		w.goes("Bash", two, "", second)
		wg.Wait()
	case "helper":
		w.tool("Agent", what, "")
	case "behind":
		w.tool("Bash", what, `,"run_in_background":true`)
	case "write":
		w.until(what, nil)
		w.says(`{"type":"assistant","message":{"content":[{"type":"text","text":%q}]}}`, what)
	default:
		w.says(`{"type":"assistant","message":{"content":[{"type":"text","text":%q}]}}`, s)
	}
}

func (w *worker) tool(tool, what, more string) { w.goes(tool, what, more, w.shows(tool, what, more)) }

func toolInput(tool, what, more string) string {
	name := "command"
	if tool == "Agent" {
		name = "prompt"
	}
	return fmt.Sprintf(`{%q:%q,"description":%q%s}`, name, what, what, more)
}

func (w *worker) shows(tool, what, more string) string {
	id := w.id("use")
	w.says(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":%q,"name":%q,"input":%s}]}}`, id, tool, toolInput(tool, what, more))
	return id
}

func (w *worker) goes(tool, what, more, id string) {
	ends := func(ok bool, text string) {
		w.says(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":%q,"is_error":%v,"content":%q}]},"tool_use_result":{"stdout":""}}`, id, !ok, text)
	}
	if got := w.asks(fmt.Sprintf(`{"subtype":"hook_callback","callback_id":"where","tool_use_id":%q,"input":{"cwd":%q,"tool_name":%q,"tool_input":%s}}`, id, w.dir, tool, toolInput(tool, what, more))); strings.Contains(got, `"deny"`) {
		w.note("refused", what)
		ends(false, got)
		return
	}
	if got := w.asks(fmt.Sprintf(`{"subtype":"can_use_tool","tool_use_id":%q,"tool_name":%q,"input":%s}`, id, tool, toolInput(tool, what, more))); !strings.Contains(got, `"allow"`) {
		w.note("refused", what)
		ends(false, "refused")
		return
	}
	w.note("ran", what)
	task, stop := w.id("task"), make(chan struct{})
	w.mu.Lock()
	w.stops[task] = stop
	w.mu.Unlock()
	kind, name := "local_bash", what[strings.LastIndex(what, " ")+1:]
	if tool == "Agent" {
		kind = "local_agent"
	}
	if more != "" {
		w.says(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":%q,"task_type":%q,"description":%q}]}`, task, kind, what)
		ends(true, "it runs in the background")
		go func() {
			stopped := w.until(name, stop)
			w.says(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`)
			if stopped {
				return
			}
			w.note("done", what)
			w.turn.Lock() // it begins to answer by itself
			defer w.turn.Unlock()
			w.says(`{"type":"system","subtype":"init","session_id":%q}`, w.talk)
			w.tool("Bash", "quick after-"+name, "")
			w.says(`{"type":"result"}`)
		}()
		return
	}
	w.says(`{"type":"system","subtype":"task_started","task_id":%q,"tool_use_id":%q,"task_type":%q,"description":%q,"is_backgrounded":false}`, task, id, kind, what)
	stopped := false
	if tool == "Agent" || strings.HasPrefix(what, "slow") {
		stopped = w.until(name, stop)
	}
	status := "completed"
	if stopped {
		status = "stopped"
	} else {
		w.note("done", what)
	}
	w.says(`{"type":"system","subtype":"task_notification","task_id":%q,"status":%q}`, task, status)
	ends(!stopped, status)
}

// ---- The tests ----

// updater is a computer whose sessions are at work while Workmate is replaced.
type updater struct {
	*keeper
	work string // where the agents write
}

var quick = updateTimes{Look: 10 * time.Millisecond, Tell: 50 * time.Millisecond, Hold: 20 * time.Second, Alone: time.Minute}

func newUpdater(t *testing.T, app updateTimes, srv server.UpdateTimes) *updater {
	hour := time.Hour
	for _, x := range []*time.Duration{&srv.Long, &srv.Again, &srv.Gone, &srv.Stale} {
		if *x == 0 {
			*x = hour
		}
	}
	srv.Look = 10 * time.Millisecond
	u := &updater{work: t.TempDir()}
	u.keeper = newKeeper(t, func(k *keeper) {
		k.network.times = srv
		k.open()
		k.before = func(a *App) {
			a.update.times = app
			h := a.opt.Agent
			h.Env, h.Thinks, h.Looks = []string{worksAsAgent + "=" + u.work}, 100*time.Millisecond, 10*time.Millisecond
		}
	})
	goes := onward(filepath.Join(u.keeper.dir, "work"))
	for i := range goes {
		goes[i].Account = "c"
	}
	if err := u.app.Change("me", true, false, goes...); err != nil {
		t.Fatal(err)
	}
	return u
}

func (u *updater) starts(script string) string {
	u.t.Helper()
	u.begin("do: " + script)
	return u.id
}

// lines are what the agents wrote in one of their files.
func (u *updater) lines(file string) (list []string) {
	b, _ := os.ReadFile(filepath.Join(u.work, file))
	for l := range strings.Lines(string(b)) {
		var s string
		if json.Unmarshal([]byte(l), &s) == nil {
			list = append(list, s)
		}
	}
	return list
}

func (u *updater) did(file, text string) (n int) {
	for _, l := range u.lines(file) {
		if l == text || len(text) > 1 && strings.Contains(l, text) { // one letter is a name
			n++
		}
	}
	return n
}

func (u *updater) until(file, text string) {
	u.t.Helper()
	eventually(u.t, file+" "+text, func() bool { return u.did(file, text) > 0 })
}

// once checks that a command ran once and came to its end.
func (u *updater) once(list ...string) {
	u.t.Helper()
	for _, x := range list {
		u.until("done", x)
		if a, b := u.did("ran", x), u.did("done", x); a != 1 || b != 1 {
			u.t.Errorf("%q began %d times and ended %d times", x, a, b)
		}
	}
}

func (u *updater) lets(name string) {
	u.t.Helper()
	if err := os.WriteFile(filepath.Join(u.work, "go-"+name), nil, 0o600); err != nil {
		u.t.Fatal(err)
	}
}

func (u *updater) state() server.UpdateState { return u.srv.UpdateState(false) }

func (u *updater) phase(want string) {
	u.t.Helper()
	defer func() {
		if u.t.Failed() {
			u.t.Logf("%+v", u.state())
		}
	}()
	eventually(u.t, "it is "+want, func() bool { return u.state().Phase == want })
}

func (u *updater) prepare() {
	u.t.Helper()
	if err := u.srv.Prepare(""); err != nil {
		u.t.Fatal(err)
	}
}

// replace puts a new server and then a new app in place.
func (u *updater) replace() {
	u.t.Helper()
	u.phase(wire.UpdateReady)
	u.open()
	u.stopApp()
	u.boot()
	u.phase(wire.UpdateDone)
}

func (u *updater) idle(id string) {
	u.t.Helper()
	eventually(u.t, "the turn ends", func() bool { return u.is(id).State == wire.Idle })
}

func (u *updater) is(id string) wire.Session {
	for _, x := range u.list() {
		if x.ID == id {
			return x
		}
	}
	u.t.Fatal("no such session")
	return wire.Session{}
}

func (u *updater) list() []wire.Session {
	u.t.Helper()
	r, _ := http.NewRequest("GET", "http://workmate/api/live", nil)
	r.Header.Set("X-Workmate", "1")
	resp, err := u.phone.Do(r)
	if err != nil {
		u.t.Fatal(err)
	}
	defer resp.Body.Close()
	in := bufio.NewReader(resp.Body)
	for kind := ""; ; {
		l, err := in.ReadString('\n')
		if err != nil {
			u.t.Fatal(err)
		}
		if v, ok := strings.CutPrefix(l, "event: "); ok {
			kind = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(l, "data: "); ok && kind == "state" {
			var s wire.State
			json.Unmarshal([]byte(v), &s)
			return s.Sessions
		}
	}
}

func (u *updater) step(kind string) (out server.UpdateStep) {
	u.t.Helper()
	eventually(u.t, "it waits for a "+kind, func() bool {
		i := slices.IndexFunc(u.state().Steps, func(s server.UpdateStep) bool { return s.Kind == kind })
		if i >= 0 {
			out = u.state().Steps[i]
		}
		return i >= 0
	})
	return out
}

func (u *updater) all(id, kind string) (list []wire.Event) {
	for _, ev := range u.events(u.phone, id) {
		if ev.Kind == kind {
			list = append(list, ev)
		}
	}
	return list
}

func TestAHeldCommandRunsOnceAfterTheUpdate(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	id := u.starts("run slow a; run quick b; run quick c")
	u.until("ran", "slow a")
	u.prepare()
	u.phase(wire.UpdateHolding)
	u.step(wire.StepRuns)
	u.lets("a")
	u.phase(wire.UpdateReady)
	if s := u.is(id); !s.Parked || s.State != wire.Running || u.did("ran", "quick b") != 0 {
		t.Fatalf("%+v, ran %q", s, u.lines("ran"))
	}
	u.replace()
	u.idle(id)
	u.once("slow a", "quick b", "quick c")
	heard := u.lines("heard")
	if len(heard) != 2 || !strings.Contains(heard[1], "Workmate was updated") || !strings.Contains(heard[1], "show it:\n- Bash: slow a\n\n") || !strings.Contains(heard[1], "still needed:\n- Bash: quick b") || strings.Contains(heard[1], "quick c") {
		t.Errorf("heard %q", heard)
	}
	went := u.state().Went
	if len(went) != 1 || went[0].State != "on" {
		t.Errorf("%+v", went)
	}
}

func TestOfTwoStepsOneRan(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	id := u.starts("pair slow a, quick b")
	u.until("ran", "slow a")
	u.prepare()
	u.phase(wire.UpdateHolding)
	u.lets("late")
	time.Sleep(50 * time.Millisecond)
	u.lets("a")
	u.replace()
	u.idle(id)
	u.once("slow a", "quick b")
}

func TestLongWorkIsForAPerson(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{Long: 300 * time.Millisecond, Again: 700 * time.Millisecond})
	other := u.starts("run slow x; helper no; run quick y; run slow z")
	one := u.starts("helper a; run quick b")
	two := u.starts("behind c")
	u.until("ran", "a")
	u.until("ran", "c")
	u.until("ran", "slow x")
	u.prepare()
	u.phase(wire.UpdateGathering)
	u.lets("x") // the others go on meanwhile
	u.once("quick y")
	if u.did("refused", "no") != 1 {
		t.Errorf("a new helper began: %q", u.lines("ran"))
	}
	eventually(t, "a person has to choose", func() bool { return u.state().Code == server.UpdateChoose })
	if got := u.srv.UpdateState(true); got.Code != server.UpdateWaits {
		t.Errorf("after waiting on: %+v", got)
	}
	eventually(t, "it asks again", func() bool { return u.state().Code == server.UpdateChoose })
	if slices.Contains(u.lines("done"), "a") || u.state().Phase != wire.UpdateGathering {
		t.Fatal("something was ended")
	}
	u.id = other
	u.say("run quick w") // a message is delivered as usual
	u.lets("a")
	u.until("done", "quick b")
	u.lets("c")
	u.phase(wire.UpdateHolding)
	u.lets("z")
	u.replace()
	for _, id := range []string{other, one, two} {
		u.idle(id)
	}
	u.once("slow x", "quick y", "slow z", "quick w", "a", "quick b", "c", "after-c")
}

func TestAPersonEndsOnePiece(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	one := u.starts("helper a; run quick b")
	two := u.starts("behind c") // it has no turn then
	u.until("ran", "a")
	u.until("ran", "c")
	u.idle(two)
	u.prepare()
	eventually(t, "both are listed", func() bool { return len(u.state().Steps) == 2 })
	if u.srv.StopStep("nothing") == nil {
		t.Error("it stops what is not there")
	}
	if err := u.srv.StopStep(u.step(wire.StepHelper).ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "only that one is gone", func() bool { s := u.state().Steps; return len(s) == 1 && s[0].Kind == wire.StepBackground })
	u.until("done", "quick b")
	u.idle(one)
	if err := u.srv.StopStep(u.step(wire.StepBackground).ID); err != nil {
		t.Fatal(err)
	}
	u.replace()
	eventually(t, "both hear it", func() bool { return u.did("heard", wire.EndedText) == 2 })
	u.idle(one)
	u.idle(two)
	if slices.Contains(u.lines("done"), "a") || slices.Contains(u.lines("done"), "c") || u.did("heard", "- A command: c (ended by the user)") != 1 || u.did("heard", "- A helper: a (ended by the user)") != 1 {
		t.Errorf("heard %q", u.lines("heard"))
	}
}

func TestACommandThatOutlastsHolding(t *testing.T) {
	short := quick
	short.Hold = 150 * time.Millisecond
	u := newUpdater(t, short, server.UpdateTimes{})
	id := u.starts("run slow a; run quick b")
	other := u.starts("run slow x; run quick y; run slow z")
	u.until("ran", "slow a")
	u.until("ran", "slow x")
	u.prepare()
	eventually(t, "all go on after the time", func() bool { s := u.state(); return s.Phase == wire.UpdateGathering && s.Tries == 1 })
	u.lets("x")
	u.once("quick y")
	time.Sleep(3 * short.Hold)
	if s := u.state(); s.Tries != 1 || s.Phase != wire.UpdateGathering {
		t.Errorf("it tries again while the same command runs: %+v", s)
	}
	u.lets("a") // slow z still runs, so the next one is in vain too
	eventually(t, "it is tried again", func() bool { return u.state().Tries >= 2 })
	u.lets("z")
	u.replace()
	u.idle(id)
	u.idle(other)
	u.once("slow a", "quick b", "slow x", "quick y", "slow z")
}

func TestThreeTimesInVain(t *testing.T) {
	short := quick
	short.Hold = 100 * time.Millisecond
	u := newUpdater(t, short, server.UpdateTimes{})
	// Of these two sessions, one always runs something.
	one := u.starts("run slow a; run slow c; run slow e; run quick q")
	two := u.starts("run slow b; run slow d")
	u.until("ran", "slow a")
	u.until("ran", "slow b")
	vain := func(n int) {
		t.Helper()
		eventually(t, "in vain", func() bool { s := u.state(); return s.Tries == n && s.Phase == wire.UpdateGathering })
	}
	u.prepare()
	vain(1)
	u.lets("a")
	u.until("ran", "slow c")
	u.lets("b")
	vain(2)
	u.until("ran", "slow d")
	u.lets("c")
	u.until("ran", "slow e")
	u.lets("d")
	vain(3)
	if got := u.state(); got.Code != server.UpdateChoose {
		t.Fatalf("%+v", got)
	}
	u.lets("e")
	u.until("done", "quick q")
	u.idle(one)
	u.idle(two)
	time.Sleep(3 * short.Hold)
	if got := u.state(); got.Tries != 3 || got.Code != server.UpdateChoose {
		t.Errorf("it goes on without a person: %+v", got)
	}
	u.srv.UpdateState(true)
	u.replace()
}

func TestWhatElseIsAtWork(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	writes := u.starts("write a; run quick b")
	u.until("heard", "write a")
	rests := u.starts("run quick r")
	u.idle(rests)
	u.prepare()
	u.phase(wire.UpdateReady) // it only thought, for longer than a moment
	u.id = writes
	u.say("run quick later") // somebody writes meanwhile
	u.id = rests
	u.say("run quick more")
	time.Sleep(50 * time.Millisecond)
	if u.did("ran", "later")+u.did("ran", "more") != 0 {
		t.Fatal("a turn began during the update")
	}
	u.lets("a")
	u.replace()
	u.once("quick later", "quick more", "quick r")
	u.idle(writes)
	u.idle(rests)
}

func TestAQuestionDuringAnUpdate(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	dir := filepath.Join(u.keeper.dir, "work")
	if err := u.app.Change("me", true, false, wire.Change{Folder: dir, Account: "c", What: wire.Always, Allow: kinds.Auto, To: wire.No}, wire.Change{Folder: dir, Account: "c", What: wire.Run, To: wire.Asks}); err != nil {
		t.Fatal(err)
	}
	id := u.starts("run quick a")
	asked := func(n int) wire.Event {
		var got []wire.Event
		eventually(t, "it asks", func() bool { got = u.all(id, wire.Ask); return len(got) == n })
		return got[n-1]
	}
	answer := func(q string) (int, string) {
		return u.do(u.phone, "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": q, "ok": true}, nil)
	}
	first := asked(1)
	u.prepare()
	u.phase(wire.UpdateReady)
	if code, why := answer(first.ID); code != http.StatusConflict {
		t.Errorf("answered during the update: %d %s", code, why)
	}
	u.replace()
	if code, why := answer(asked(2).ID); code != http.StatusNoContent {
		t.Fatal(code, why)
	}
	u.idle(id)
	u.once("quick a")
	if u.did("refused", "quick a") != 0 {
		t.Error("it was taken for a no")
	}
}

func TestASummaryIsNotCutOff(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	id := u.starts("run quick a")
	u.idle(id)
	u.app.do(t.Context(), wire.Command{Type: wire.Compact, Session: id, ID: "short", Folder: filepath.Join(u.keeper.dir, "work"), Place: wire.Direct, Account: "c", Agent: "talk-1"})
	u.until("heard", "/compact")
	u.prepare()
	u.step(wire.StepSummary)
	u.lets("compact")
	u.phase(wire.UpdateReady)
	u.replace()
}

func TestAnUpdateIsCalledOff(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	id := u.starts("run slow a; run quick b")
	u.until("ran", "slow a")
	u.prepare()
	u.phase(wire.UpdateHolding)
	if err := u.srv.CallOff(); err != nil {
		t.Fatal(err)
	}
	u.lets("a")
	u.idle(id)
	u.once("slow a", "quick b")
	if n := len(u.lines("heard")); n != 1 {
		t.Errorf("another agent went on: %q", u.lines("heard"))
	}
	if s := u.state(); s.Code != server.UpdateOffNow || u.srv.CallOff() == nil {
		t.Errorf("%+v", s)
	}

	// Also when all was ready: then it goes on in the same app.
	id = u.starts("run slow c; run quick d")
	u.until("ran", "slow c")
	u.prepare()
	u.phase(wire.UpdateHolding)
	u.lets("c")
	u.phase(wire.UpdateReady)
	u.srv.CallOff()
	u.idle(id)
	u.once("slow c", "quick d")
}

func TestTheScriptNeverComesBack(t *testing.T) {
	// The test itself does not ask how it is, because that counts.
	for _, ready := range []bool{false, true} {
		u := newUpdater(t, quick, server.UpdateTimes{Gone: 300 * time.Millisecond, Stale: 300 * time.Millisecond})
		id := u.starts("run slow a; helper b; run quick c")
		u.until("ran", "slow a")
		u.prepare()
		if ready {
			u.lets("a")
		}
		time.Sleep(600 * time.Millisecond)
		u.lets("a")
		u.lets("b")
		u.until("done", "quick c")
		u.idle(id)
		eventually(t, "all goes on", func() bool { return u.state().Phase == wire.UpdateOff && u.app.update.id() == "" })
		u.once("slow a", "quick c")
	}
}

// late keeps back what the app tells of parked sessions, until go is closed.
type late struct {
	http.RoundTripper
	came chan struct{}
	once *sync.Once
	go_  chan struct{}
}

func (l late) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil && strings.HasSuffix(r.URL.Path, "/api/app/events") {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		r.Body = io.NopCloser(bytes.NewReader(b))
		if bytes.Contains(b, []byte(`"cut":"update"`)) {
			l.once.Do(func() { close(l.came) })
			<-l.go_
		}
	}
	return l.RoundTripper.RoundTrip(r)
}

// The update can end in the moments in which the app parks. The server only hears
// after that that the sessions are parked, and they still go on, each once.
func TestTheUpdateEndsWhileTheAppParks(t *testing.T) {
	for _, c := range []struct {
		name            string
		alone, restarts bool
	}{{"called off", false, false}, {"called off, and the server restarts", false, true}, {"nobody waits", true, false}, {"nobody waits, and the server restarts", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			var times server.UpdateTimes
			if c.alone {
				times.Gone = 700 * time.Millisecond
			}
			u := newUpdater(t, quick, times)
			l := late{u.app.opt.Client.Transport, make(chan struct{}), new(sync.Once), make(chan struct{})}
			var goes sync.Once
			release := func() { goes.Do(func() { close(l.go_) }) }
			t.Cleanup(release)
			u.stopApp()
			before := u.before
			u.before = func(a *App) { before(a); a.opt.Client = &http.Client{Transport: l} }
			u.boot()

			one := u.starts("run slow a; run quick b")
			two := u.starts("run slow c; run quick d")
			u.until("ran", "slow a")
			u.until("ran", "slow c")
			u.prepare()
			u.phase(wire.UpdateHolding) // else one can be finished before anything is held
			u.lets("a")
			u.lets("c")
			eventually(t, "the app parks", func() bool {
				u.state() // somebody still waits for it
				select {
				case <-l.came:
					return true
				default:
					return false
				}
			})
			if !c.alone {
				if err := u.srv.CallOff(); err != nil {
					t.Fatal(err)
				}
			}
			eventually(t, "the app hears that it ended", func() bool { return u.app.update.id() == "" })
			if c.restarts {
				u.open()
				u.hs.CloseClientConnections()
			}
			if s := u.state(); s.Phase != wire.UpdateOff || u.is(one).Parked || u.is(two).Parked {
				t.Fatalf("%+v", s)
			}
			release()
			u.idle(one)
			u.idle(two)
			u.once("slow a", "quick b", "slow c", "quick d")
			if n := u.did("heard", "Workmate was updated"); n != 2 {
				t.Errorf("two sessions went on %d times: %q", n, u.lines("heard"))
			}
		})
	}
}

func TestOnlyTheServerIsReplaced(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	id := u.starts("run slow a; run quick b")
	u.until("ran", "slow a")
	u.prepare()
	u.phase(wire.UpdateHolding)
	u.open() // in the middle of it: the connection breaks, and the app links again
	u.hs.CloseClientConnections()
	eventually(t, "it is linked again", func() bool { return u.state().Linked })
	u.lets("a")
	u.phase(wire.UpdateReady)
	u.open()
	u.hs.CloseClientConnections()
	eventually(t, "it is linked again", func() bool { return u.state().Linked })
	if s := u.state(); s.Phase != wire.UpdateReady || u.did("ran", "quick b") != 0 {
		t.Fatalf("%+v", s)
	}
	u.srv.CallOff()
	u.idle(id)
	u.once("slow a", "quick b")
}

// The app can go at any moment, also while it stops the agents.
func TestTheAppGoesTooEarly(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	id := u.starts("run slow a; run quick b")
	rests := u.starts("run quick c")
	u.idle(rests)
	u.until("ran", "slow a")
	u.prepare()
	u.phase(wire.UpdateHolding)
	u.stopApp()
	u.boot()
	u.phase(wire.UpdateOff)
	eventually(t, "it is as after a crash", func() bool { s := u.is(id); return s.Cut && !s.Parked })
	if u.did("ran", "slow a") != 1 || u.did("ran", "quick b") != 0 {
		t.Errorf("ran %q", u.lines("ran"))
	}
	if w := u.state().Went; len(w) != 1 || w[0].Session != id || w[0].State != "not" {
		t.Errorf("%+v", w)
	}

	// Its agent was stopped, but the server did not hear that all is ready.
	id = u.starts("run quick d; write e; run quick f")
	u.until("done", "quick d")
	u.prepare()
	eventually(t, "it is parked", func() bool { return u.is(id).Parked })
	u.stopApp()
	u.boot()
	u.lets("e")
	u.until("done", "quick f")
	u.idle(id)
	u.once("quick d", "quick f")
}

// Workmate itself ends an agent when memory runs out. An update does not wait for
// what is gone then.
func TestMemoryRunsOutDuringAnUpdate(t *testing.T) {
	for _, while := range []string{wire.UpdateGathering, wire.UpdateHolding} {
		u := newUpdater(t, quick, server.UpdateTimes{})
		what, first := "run slow a; run quick never", "slow a"
		if while == wire.UpdateGathering {
			what, first = "helper a; run quick never", "a"
		}
		id := u.starts(what)
		other := u.starts("run slow b; run quick c")
		u.until("ran", first)
		u.until("ran", "slow b")
		u.prepare()
		u.phase(while)
		u.app.opt.Agent.End(id, "This computer was almost out of memory.")
		eventually(t, "it is cut off", func() bool { return u.is(id).Cut })
		u.lets("b")
		u.replace()
		u.idle(other)
		u.once("slow b", "quick c")
		if s := u.is(id); !s.Cut || s.Parked || u.did("ran", "never") != 0 {
			t.Errorf("%s: %+v", while, s)
		}
	}
}

// An older server does not know of updates, so the app lets all go on.
func TestAnOlderServer(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	id := u.starts("run slow a; run quick b")
	u.until("ran", "slow a")
	u.app.pausing(t.Context(), wire.Pause{ID: "of another server", Do: wire.PauseGather})
	eventually(t, "it goes on", func() bool { return u.app.update.id() == "" })
	u.lets("a")
	u.idle(id)
	u.once("slow a", "quick b")
}
