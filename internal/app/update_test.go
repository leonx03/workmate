package app

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/filetest"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/release"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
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
//	give do: run a  gives that to a new session, with the tool of a coordinator
//
// A question beside its work gets what is in the file "look-own", or in "look-supervisor"
// if it is about work of another session. Without that file there is no answer. A line
// "a: stuck" in it is about what is called a, whatever its number is, and "1: stuck"
// about the first in the question. With a file "pair" the answers to "look-supervisor" wait
// for a second question, and if that file says "crossed", each goes to the other one.
// With a file "deaf" nothing can be ended.
//
// After an update it first does what did not run, also if a person refused that, and
// then the rest. With a file "instead" it does that in place of what did not run.
const worksAsAgent = "WORKMATE_TEST_WORKER"

type worker struct {
	dir, talk string
	mu        sync.Mutex
	n         int
	waits     map[string]chan json.RawMessage
	stops     map[string]chan struct{}
	turn      sync.Mutex
	behind    []string // what goes on in the background, as Claude Code lists it
	pair      []string // the request and the answer that wait for a second question
}

func workingAgent(dir string) {
	filetest.NoGC()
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
				Subtype  string
				Question string
				Task     string `json:"task_id"`
			}
			ID       string `json:"request_id"`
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
			if _, err := os.Stat(filepath.Join(w.dir, "deaf")); err != nil {
				close(w.stops[m.Request.Task])
				delete(w.stops, m.Request.Task)
			}
		case m.Request.Subtype == "interrupt":
			w.halts()
		case m.Request.Subtype == "side_question":
			go w.judges(m.ID, m.Request.Question)
		case m.Request.Subtype == "get_task_output":
			go w.says(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"output":%q,"total_bytes":9}}}`, m.ID, "output of "+m.Request.Task)
		case m.Type == "user":
			go w.answer(m.Message.Content)
		}
		w.mu.Unlock()
	}
}

// halts ends the turn after Stop, if the test wants that. What was asked in it gets no
// answer any more. The caller holds the lock.
func (w *worker) halts() {
	if _, err := os.Stat(filepath.Join(w.dir, "stops")); err == nil {
		w.note("stopped", w.talk)
		fmt.Println(`{"type":"result"}`)
	}
}

var asksOf = regexp.MustCompile(`(?m)^(\d+)\. A \w+: (.+)$`)

func (w *worker) judges(id, question string) {
	name := "own"
	if strings.Contains(question, "to which you gave work") {
		name = "supervisor"
	}
	w.note("asked-"+name, question)
	if b, err := os.ReadFile(filepath.Join(w.dir, "look-"+name)); err == nil {
		numbers := map[string]string{}
		for i, m := range asksOf.FindAllStringSubmatch(question, -1) {
			numbers[m[2]], numbers[fmt.Sprint(i+1)] = m[1], m[1]
		}
		text := regexp.MustCompile(`(?m)^[^:\n]+`).ReplaceAllStringFunc(string(b), func(x string) string { return cmp.Or(numbers[x], x) })
		answers := []string{id, text}
		if how, err := os.ReadFile(filepath.Join(w.dir, "pair")); err == nil && name == "supervisor" {
			w.mu.Lock()
			first := w.pair
			if w.pair = answers; first != nil {
				w.pair = nil
			}
			w.mu.Unlock()
			if first == nil {
				return
			}
			if answers = append(first, answers...); string(how) == "crossed" {
				answers[1], answers[3] = answers[3], answers[1]
			}
		}
		for x := range slices.Chunk(answers, 2) {
			w.says(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"response":%q,"synthetic":false}}}`, x[0], x[1])
		}
	}
}

// inBackground adds something to what goes on there, or takes it away.
func (w *worker) inBackground(task string, on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.behind = slices.DeleteFunc(w.behind, func(x string) bool { return x == task }); on {
		w.behind = append(w.behind, task)
	}
	fmt.Printf(`{"type":"system","subtype":"background_tasks_changed","tasks":[%s]}`+"\n", strings.Join(w.behind, ","))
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
	// As wide as each other, so that they also sort in this order: what begins in the
	// same millisecond is listed by its ID.
	return fmt.Sprintf("%s-%d-%04d", what, os.Getpid(), w.n)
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
			other, _ := os.ReadFile(filepath.Join(w.dir, "instead"))
			for _, m := range notRun.FindAllStringSubmatch(list, -1) {
				steps = append(steps, "run "+cmp.Or(string(other), m[1]))
			}
		}
		b, _ := os.ReadFile(rest)
		if more := string(b); more != "" {
			steps = append(steps, strings.Split(more, "; ")...)
		} else if _, first, ok := strings.Cut(text, "\n\ndo: "); ok {
			steps = append(steps, strings.Split(first, "; ")...)
		}
	default:
		if _, list, ok := strings.Cut(text, "\n\ndo: "); ok { // behind what a role brings along
			text = list
		}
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
	case "give":
		id, input := w.id("use"), fmt.Sprintf(`{"title":%q,"task":%q}`, what, what)
		w.says(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":%q,"name":"mcp__workmate__start_session","input":%s}]}}`, id, input)
		got := w.asks(fmt.Sprintf(`{"subtype":"mcp_message","server_name":"workmate","message":{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"start_session","arguments":%s}}}`, input))
		w.note("gave", got)
		w.says(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":%q,"content":%q}]}}`, id, got)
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
	got := w.asks(fmt.Sprintf(`{"subtype":"hook_callback","callback_id":"where","tool_use_id":%q,"input":{"cwd":%q,"tool_name":%q,"tool_input":%s}}`, id, w.dir, tool, toolInput(tool, what, more)))
	if strings.Contains(got, "additionalContext") {
		w.note("told", got)
	}
	if strings.Contains(got, `"deny"`) {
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
		listed := fmt.Sprintf(`{"task_id":%q,"task_type":%q,"description":%q}`, task, kind, what)
		w.inBackground(listed, true)
		ends(true, "it runs in the background")
		go func() {
			stopped := w.until(name, stop)
			w.inBackground(listed, false)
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
	// Of an app that is its own server. It has no srv then.
	socket string
	pid    int
	closes func() // it ends by itself, because the program that replaces it asks that
}

var quick = updateTimes{Look: 10 * time.Millisecond, Tell: 50 * time.Millisecond, Hold: 20 * time.Second, Alone: time.Minute,
	Long: time.Hour, Again: time.Hour, Answer: 100 * time.Millisecond, Tidy: 5 * time.Second, Offer: 20 * time.Millisecond, Start: time.Minute,
	Mend: usualTimes.Mend} // without it each app looks at that all the time

// looking is quick, with sessions that look at their long work.
func looking() updateTimes {
	x := quick
	x.Long, x.Again, x.Answer = 50*time.Millisecond, 300*time.Millisecond, 5*time.Second
	return x
}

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

func (u *updater) state() (x server.UpdateState) {
	if u.socket == "" {
		return u.srv.UpdateState(false)
	}
	server.AskAdmin(u.socket, http.MethodGet, "/update", &x)
	return x
}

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
	app := quick // no session answers
	app.Long = 200 * time.Millisecond
	u := newUpdater(t, app, server.UpdateTimes{Long: 300 * time.Millisecond, Again: 700 * time.Millisecond})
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

// answers is what sessions say of long work: their own, or that of a session under them.
func (u *updater) answers(who, text string) {
	u.t.Helper()
	at := filepath.Join(u.work, "look-"+who) // the agents never see half of it
	if err := os.WriteFile(at+".new", []byte(text), 0o600); err != nil {
		u.t.Fatal(err)
	}
	eventually(u.t, "the answer is there", func() bool { return os.Rename(at+".new", at) == nil })
}

// Work that runs well is waited for, without a person and however long it takes.
func TestLongWorkThatRunsWell(t *testing.T) {
	u := newUpdater(t, looking(), server.UpdateTimes{Long: time.Millisecond})
	u.answers("own", "1: works - it is halfway")
	id := u.starts("helper a; run quick b") // it waits for its helper, and answers meanwhile
	u.until("ran", "a")
	u.prepare()
	for end := time.Now().Add(20 * time.Second); len(u.lines("asked-own")) < 3; time.Sleep(5 * time.Millisecond) {
		if s := u.state(); s.Code != server.UpdateWaits || s.Phase != wire.UpdateGathering || time.Now().After(end) {
			t.Fatalf("after %d questions: %+v", len(u.lines("asked-own")), s)
		}
	}
	if s := u.step(wire.StepHelper); s.Asked != id || s.Said != wire.LookWorks || s.Why != "it is halfway" || s.Person {
		t.Errorf("%+v", s)
	}
	if q := u.lines("asked-own")[0]; !strings.Contains(q, "1. A helper: a") || strings.Contains(q, "2. ") {
		t.Errorf("the question is %s", q)
	}
	u.lets("a")
	u.replace()
	u.idle(id)
	u.once("a", "quick b")
	if len(u.lines("heard")) > 2 || u.did("heard", "halfway") != 0 || len(u.lines("told")) != 0 {
		t.Errorf("heard %q", u.lines("heard"))
	}
}

// What a session finds stuck or endless ends, and only that. It hears so in its turn,
// and afterwards that it can start it again, also if the update is called off.
func TestASessionEndsItsOwnLongWork(t *testing.T) {
	for _, off := range []bool{false, true} {
		u := newUpdater(t, looking(), server.UpdateTimes{Long: time.Millisecond})
		u.answers("own", "c: endless - it serves the page\nk: works - nearly there\na: stuck - the same step for an hour")
		id := u.starts("behind c; behind k; helper a; run quick b; run slow z; run quick d")
		u.until("ran", "a")
		time.Sleep(100 * time.Millisecond) // so that all of them are in the first question
		u.prepare()
		u.until("ran", "slow z")
		eventually(t, "only one is left", func() bool {
			s := slices.DeleteFunc(u.state().Steps, func(s server.UpdateStep) bool { return !wire.Long(s.Kind) })
			return len(s) == 1 && s[0].Said == wire.LookWorks
		})
		if told := u.lines("told"); len(told) == 0 || !strings.Contains(strings.Join(told, ""), "A helper: a (ended by you: it was stuck, the same step for an hour)") || !strings.Contains(told[0], "you will hear when") {
			t.Errorf("in its turn it heard %q", told)
		}
		if q := u.lines("asked-own")[0]; !strings.Contains(q, "1. A command: c") || !strings.Contains(q, "2. A command: k") || !strings.Contains(q, "3. A helper: a") || !strings.Contains(q, "output of task-") {
			t.Errorf("the questions are %s", q)
		}
		if off {
			u.srv.CallOff()
			u.lets("k")
			u.lets("z")
		} else {
			u.lets("k")
			u.phase(wire.UpdateHolding)
			u.lets("z")
			u.replace()
		}
		u.until("heard", wire.EndedText)
		u.idle(id)
		u.once("k", "quick b", "slow z", "quick d")
		heard := strings.Join(u.lines("heard"), "")
		for _, want := range []string{"- A command: c (ended by you: it never ends by itself, it serves the page)", "- A helper: a (ended by you: it was stuck, the same step for an hour)"} {
			if strings.Count(heard, want) != 1 {
				t.Errorf("called off %v: no single %q in %s", off, want, heard)
			}
		}
		if slices.Contains(u.lines("done"), "a") || slices.Contains(u.lines("done"), "c") || strings.Contains(heard, "nearly there") {
			t.Errorf("done %q, heard %s", u.lines("done"), heard)
		}
	}
}

// A command that made holding fail is looked at too, and ends by the same word.
func TestAStuckCommandThatOutlastsHolding(t *testing.T) {
	app := looking()
	app.Hold = 100 * time.Millisecond
	u := newUpdater(t, app, server.UpdateTimes{})
	u.answers("own", "1: stuck - it asks for a password")
	id := u.starts("run slow a; run quick b")
	u.until("ran", "slow a")
	u.prepare()
	u.replace()
	u.idle(id)
	u.once("quick b")
	if slices.Contains(u.lines("done"), "slow a") || u.did("heard", "- A command: slow a (ended by you: it was stuck, it asks for a password)") != 1 {
		t.Errorf("done %q, heard %q", u.lines("done"), u.lines("heard"))
	}
}

// If a session cannot tell, its supervisor is asked, also if that rests. If
// that cannot tell either, it is for a person, and nothing ends.
func TestTheSupervisorLooks(t *testing.T) {
	for _, x := range []struct{ own, supervisor string }{
		{"1: unsure - I cannot see it", "1: stuck - it only takes a minute"},
		{"1: keep - the state is lost", "1: works - that is right"},
		{"I will look at it. It may be stuck.", "1: keep - do not end it"},
		{"", ""}, // neither answers
	} {
		app := looking()
		if app.Again = time.Hour; x.own == "" {
			app.Answer = 200 * time.Millisecond
		}
		u := newUpdater(t, app, server.UpdateTimes{Long: time.Millisecond})
		boss := u.supervisor()
		if x.own != "" {
			u.answers("own", x.own)
			u.answers("supervisor", x.supervisor)
		}
		got, ok := u.app.supervise(boss, "start_session", json.RawMessage(`{"title":"The shop","task":"do: helper a; run quick b"}`))
		if !ok {
			t.Fatal(got)
		}
		u.until("ran", "a")
		u.lets("boss")
		u.idle(boss)
		if !u.app.opt.Agent.Leave(t.Context(), boss) {
			t.Fatal("the supervisor does not rest")
		}
		events := len(u.events(u.phone, boss))
		u.prepare()
		u.until("asked-supervisor", "The shop")
		switch x.supervisor {
		case "1: stuck - it only takes a minute":
			u.replace()
			u.until("heard", "- A helper: a (ended by the session that gave you this work: it was stuck, it only takes a minute)")
			u.once("quick b")
		case "1: works - that is right":
			eventually(t, "it is waited for", func() bool { s := u.step(wire.StepHelper); return s.Said == wire.LookWorks && s.Asked == boss })
			if s := u.state(); s.Code != server.UpdateWaits {
				t.Errorf("%+v", s)
			}
		default:
			eventually(t, "a person has to choose", func() bool { return u.state().Code == server.UpdateChoose })
			if s := u.step(wire.StepHelper); !s.Long || s.Asked != boss {
				t.Errorf("%+v", s)
			}
			time.Sleep(100 * time.Millisecond)
			if s := u.state(); len(s.Steps) != 1 || s.Phase != wire.UpdateGathering || u.did("ran", "quick b") != 0 {
				t.Errorf("something ended: %+v", s)
			}
		}
		if x.supervisor != "1: stuck - it only takes a minute" { // else it heard the end of the work
			if n := len(u.events(u.phone, boss)); n != events {
				t.Errorf("the session of the supervisor shows it: %d events, was %d", n, events)
			}
			u.lets("a")
			u.replace()
			u.once("a", "quick b")
		}
	}
}

// Work that is stuck and cannot be ended would hold up the update for ever, so it is
// for a person. That stays so while it is tried again, until it is said to run well.
func TestWorkThatCannotBeEnded(t *testing.T) {
	app := looking()
	app.Answer, app.Again = 2*time.Second, 3*time.Second
	u := newUpdater(t, app, server.UpdateTimes{Long: time.Millisecond})
	if err := os.WriteFile(filepath.Join(u.work, "deaf"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	u.answers("own", "1: stuck - it gets nowhere")
	id := u.starts("helper a; run quick b")
	u.until("ran", "a")
	u.prepare()
	eventually(t, "a person has to choose", func() bool { return u.state().Code == server.UpdateChoose })
	if s := u.step(wire.StepHelper); !s.Long || s.Asked != id || s.Said != wire.LookStuck || s.Why != "it gets nowhere" {
		t.Errorf("%+v", s)
	}
	for end := time.Now().Add(20 * time.Second); len(u.lines("asked-own")) < 3; time.Sleep(5 * time.Millisecond) {
		if s := u.state(); s.Code != server.UpdateChoose || time.Now().After(end) {
			t.Fatalf("after %d questions: %+v", len(u.lines("asked-own")), s)
		}
	}
	u.answers("own", "1: works - it goes on again")
	eventually(t, "it is waited for", func() bool { return u.state().Code == server.UpdateWaits })
	u.lets("a")
	u.replace()
	u.idle(id)
	u.once("a", "quick b")
}

// The supervisor can be asked about two sessions at once. An answer only counts for
// the work that it is about, also if it comes to the wrong question.
func TestTwoQuestionsToTheSupervisor(t *testing.T) {
	for _, how := range []string{"straight", "crossed"} {
		app := looking()
		app.Again = time.Hour
		u := newUpdater(t, app, server.UpdateTimes{Long: time.Millisecond})
		boss := u.supervisor()
		u.answers("own", "1: unsure")
		u.answers("supervisor", "a: stuck - it gets nowhere\nb: works - nearly there")
		if err := os.WriteFile(filepath.Join(u.work, "pair"), []byte(how), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, x := range []string{"a", "b"} {
			if got, ok := u.app.supervise(boss, "start_session", json.RawMessage(fmt.Sprintf(`{"title":"The %s","task":"do: helper %[1]s; run quick %[1]s"}`, x))); !ok {
				t.Fatal(got)
			}
			u.until("ran", x)
		}
		u.lets("boss")
		u.idle(boss)
		time.Sleep(100 * time.Millisecond) // so that both are long enough
		u.prepare()
		if how == "straight" {
			eventually(t, "only a ended", func() bool {
				s := slices.DeleteFunc(u.state().Steps, func(s server.UpdateStep) bool { return !wire.Long(s.Kind) })
				return len(s) == 1 && s[0].Text == "b" && s[0].Said == wire.LookWorks
			})
		} else {
			eventually(t, "a person has to choose for both", func() bool {
				s := u.state()
				return len(s.Steps) == 2 && s.Steps[0].Long && s.Steps[1].Long
			})
			u.lets("a")
		}
		u.lets("b")
		u.replace()
		u.once("b", "quick a", "quick b")
		if ended := u.did("done", "a") == 0; ended != (how == "straight") {
			t.Errorf("%s: a ended: %v", how, ended)
		}
	}
}

// An earlier message of the supervisor can wait for long, for memory for example.
// The question does not wait for that, so an update can still be called off.
func TestWakingDoesNotWaitForEver(t *testing.T) {
	u := newUpdater(t, looking(), server.UpdateTimes{})
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	u.app.works.inOrder("boss", func() { <-done })
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	woke := make(chan error, 1)
	go func() {
		woke <- u.app.wake(ctx, wire.Command{Session: "boss", Folder: filepath.Join(u.keeper.dir, "work"), Account: "c"})
	}()
	select {
	case err := <-woke:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("it still waits")
	}
}

// deaf loses all that names something that was ended, as long as shut is set.
type deaf struct {
	http.RoundTripper
	shut  *atomic.Bool
	tried *atomic.Int32
}

func (d deaf) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil && strings.HasSuffix(r.URL.Path, "/api/app/pause") {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if d.shut.Load() && bytes.Contains(b, []byte("ended by you")) {
			d.tried.Add(1)
			return nil, errors.New("the connection broke")
		}
		r.Body = io.NopCloser(bytes.NewReader(b))
	}
	return d.RoundTripper.RoundTrip(r)
}

// If the server does not know that something is ended, nobody would tell the session
// to start it again. So it does not end before that.
func TestTheServerHearsOfItBeforeAnythingEnds(t *testing.T) {
	u := newUpdater(t, looking(), server.UpdateTimes{})
	d := deaf{u.app.opt.Client.Transport, new(atomic.Bool), new(atomic.Int32)}
	d.shut.Store(true)
	u.stopApp()
	before := u.before
	u.before = func(a *App) { before(a); a.opt.Client = &http.Client{Transport: d} }
	u.boot()
	u.answers("own", "1: stuck - it gets nowhere")
	id := u.starts("helper a; run quick b")
	u.until("ran", "a")
	u.prepare()
	eventually(t, "the app tries to tell it", func() bool { return d.tried.Load() > 2 })
	if u.did("ran", "quick b") != 0 {
		t.Fatal("it ended, and the server does not know")
	}
	d.shut.Store(false)
	u.replace()
	u.idle(id)
	u.once("quick b")
	if u.did("heard", "- A helper: a (ended by you: it was stuck, it gets nowhere)") != 1 {
		t.Errorf("heard %q", u.lines("heard"))
	}
}

// supervisor starts a coordinator that is at work until "go-boss".
func (u *updater) supervisor() string {
	u.t.Helper()
	pc := ""
	for _, d := range u.srv.Devices() {
		if d.Computer {
			pc = d.ID
		}
	}
	var made struct{ ID string }
	eventually(u.t, "a session begins", func() bool {
		code, _ := u.do(u.phone, "POST", "/api/sessions", map[string]string{"computer": pc, "folder": filepath.Join(u.keeper.dir, "work"), "account": "c", "place": wire.Direct, "role": wire.Coordinator, "text": "do: run slow boss"}, &made)
		return code == 200
	})
	u.until("ran", "slow boss")
	return made.ID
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

// newAsker is an updater whose agents ask before each command.
func newAsker(t *testing.T) *updater {
	u := newUpdater(t, quick, server.UpdateTimes{})
	dir := filepath.Join(u.keeper.dir, "work")
	if err := u.app.Change("me", true, false, wire.Change{Folder: dir, Account: "c", What: wire.Always, Allow: kinds.Auto, To: wire.No}, wire.Change{Folder: dir, Account: "c", What: wire.Run, To: wire.Asks}); err != nil {
		t.Fatal(err)
	}
	return u
}

// asked waits until a session asked so many questions, and gives the last one.
func (u *updater) asked(id string, n int) wire.Event {
	u.t.Helper()
	var got []wire.Event
	eventually(u.t, fmt.Sprint("question ", n), func() bool { got = u.all(id, wire.Ask); return len(got) >= n })
	if len(got) > n {
		u.t.Fatalf("it asked %d times, and not %d", len(got), n)
	}
	return got[n-1]
}

// replies gives an answer on the phone or in the window of the computer.
func (u *updater) replies(where, id, ask string, ok bool) {
	u.t.Helper()
	path, body := "/api/sessions/"+id+"/answer", map[string]any{"id": ask, "ok": ok}
	code, why := 0, ""
	if where == "window" {
		code = atWindow(u.app, "POST", path, body)
	} else {
		code, why = u.do(u.phone, "POST", path, body, nil)
	}
	if code != http.StatusNoContent {
		u.t.Fatalf("answered in the %s: %d %s", where, code, why)
	}
}

func (u *updater) stands(id, want string, parked bool) {
	u.t.Helper()
	eventually(u.t, "it is "+want, func() bool { s := u.is(id); return s.State == want && s.Parked == parked })
}

func TestAQuestionStaysTheSameOverAnUpdate(t *testing.T) {
	for _, where := range []string{"phone", "window"} {
		for _, when := range []string{"while it is held", "when all is ready", "after the update"} {
			for _, ok := range []bool{true, false} {
				t.Run(fmt.Sprint(where, " ", when, " ", ok), func(t *testing.T) {
					u := newAsker(t)
					other := ""
					if when == "while it is held" { // because another session still runs something
						other = u.starts("run slow z")
						u.replies("phone", other, u.asked(other, 1).ID, true)
						u.until("ran", "slow z")
					}
					id := u.starts("run quick a; run quick a")
					first := u.asked(id, 1)
					u.prepare()
					if other != "" {
						u.phase(wire.UpdateHolding)
						u.replies(where, id, first.ID, ok)
						time.Sleep(100 * time.Millisecond)
						if u.did("ran", "quick a")+u.did("refused", "quick a") != 0 {
							t.Error("the agent went on while it was held")
						}
						u.lets("z")
					}
					u.phase(wire.UpdateReady)
					if other == "" {
						u.stands(id, wire.Asking, true)
					}
					if when == "when all is ready" {
						u.replies(where, id, first.ID, ok)
						u.stands(id, wire.Running, true)
					}
					u.replace()
					if when == "after the update" {
						u.stands(id, wire.Asking, true)
						if q := u.asked(id, 1); q.ID != first.ID || len(u.all(id, wire.Answer)) != 0 || len(u.lines("heard")) != 1 {
							t.Errorf("it did not wait for the answer: %+v, heard %q", q, u.lines("heard"))
						}
						u.replies(where, id, first.ID, ok)
					}
					// The second command is the same. The answer does not count for that.
					again := u.asked(id, 2)
					if again.ID == first.ID {
						t.Error("another question with the same name")
					}
					want, says := 0, "The user refused this. Do not do it, also if it is named above:\n- Bash: quick a"
					if ok {
						want, says = 1, "Do exactly the same step now. Anything else is asked again:\n- Bash: quick a"
					}
					if n, no := u.did("ran", "quick a"), u.did("refused", "quick a"); n != want || no != 1-want {
						t.Errorf("it ran %d times and was refused %d times", n, no)
					}
					if u.did("heard", says) != 1 {
						t.Errorf("heard %q", u.lines("heard"))
					}
					u.replies("phone", id, again.ID, false)
					u.idle(id)
					if n := u.did("ran", "quick a"); n != want {
						t.Errorf("it ran %d times in the end, and not %d", n, want)
					}
					if list := u.all(id, wire.Answer); len(list) != 2 || list[0].ID != first.ID || list[0].OK != ok || list[1].OK {
						t.Errorf("%+v", list)
					}
					if left := u.app.works.get(id).Kept; len(left) != 0 {
						t.Errorf("left %+v", left)
					}
				})
			}
		}
	}
}

func TestAnotherCommandThanTheApprovedOneAsks(t *testing.T) {
	u := newAsker(t)
	id := u.starts("run quick a")
	first := u.asked(id, 1)
	u.prepare()
	u.phase(wire.UpdateReady)
	u.replies("phone", id, first.ID, true)
	os.WriteFile(filepath.Join(u.work, "instead"), []byte("quick b"), 0o600)
	u.replace()
	if q := u.asked(id, 2); q.Text != "quick b" || len(u.lines("ran")) != 0 {
		t.Errorf("%+v, ran %q", q, u.lines("ran"))
	}
	u.replies("window", id, u.asked(id, 2).ID, false)
	u.idle(id)
	if len(u.lines("ran")) != 0 || len(u.app.works.get(id).Kept) != 0 {
		t.Errorf("ran %q, left %+v", u.lines("ran"), u.app.works.get(id).Kept)
	}
}

// Called off, the same agent gets the answer that was given meanwhile.
func TestAnAnswerBeforeAnUpdateIsCalledOff(t *testing.T) {
	u := newAsker(t)
	other := u.starts("run slow z")
	u.replies("phone", other, u.asked(other, 1).ID, true)
	u.until("ran", "slow z")
	id := u.starts("run quick a; run quick a")
	first := u.asked(id, 1)
	u.prepare()
	u.phase(wire.UpdateHolding)
	u.replies("window", id, first.ID, true)
	u.srv.CallOff()
	u.replies("phone", id, u.asked(id, 2).ID, false)
	u.idle(id)
	u.lets("z")
	u.idle(other)
	u.once("quick a", "slow z")
	if len(u.lines("heard")) != 2 || len(u.app.works.get(id).Kept) != 0 {
		t.Errorf("heard %q, left %+v", u.lines("heard"), u.app.works.get(id).Kept)
	}
}

// Workmate itself asks before the first turn. That is the same question too.
func TestAQuestionBeforeATurnStaysTheSame(t *testing.T) {
	for _, when := range []string{"when all is ready", "after the update", "after it is called off"} {
		t.Run(when, func(t *testing.T) {
			u := newUpdater(t, quick, server.UpdateTimes{})
			if err := u.app.Change("me", true, false, wire.Change{Folder: filepath.Join(u.keeper.dir, "work"), Account: "c", What: wire.Who, To: wire.Asks}); err != nil {
				t.Fatal(err)
			}
			id := u.starts("run quick a")
			first := u.asked(id, 1)
			u.prepare()
			u.phase(wire.UpdateReady)
			if when == "when all is ready" {
				u.replies("window", id, first.ID, true)
				// Both servers of this test have the same folder, so the first has to be done.
				eventually(t, "the server has it", func() bool { return len(u.all(id, wire.Answer)) == 1 })
			}
			if when == "after it is called off" {
				u.srv.CallOff()
				u.phase(wire.UpdateOff)
			} else {
				u.replace()
			}
			if when != "when all is ready" {
				time.Sleep(200 * time.Millisecond)
				if u.asked(id, 1).ID != first.ID || u.is(id).State != wire.Asking || len(u.all(id, wire.Answer))+len(u.all(id, wire.Stopped)) != 0 {
					t.Errorf("it is not the same question any more: %+v", u.is(id))
				}
				u.replies("phone", id, first.ID, true)
			}
			u.idle(id)
			u.once("quick a")
			if len(u.all(id, wire.Ask)) != 1 || len(u.all(id, wire.Answer)) != 1 || len(u.app.works.get(id).Kept) != 0 {
				t.Errorf("asked %+v, answered %+v", u.all(id, wire.Ask), u.all(id, wire.Answer))
			}
		})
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

// The window has the buttons of an update for its own computer. Its app passes them
// on, with what the server says to it, but not while a session has the mouse.
func TestTheWindowPassesOnAWordAboutAnUpdate(t *testing.T) {
	a, _ := newApp(t)
	got, code := "", http.StatusNoContent
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.Path + " " + string(b)
		if code != http.StatusNoContent {
			http.Error(w, "this update is over already", code)
			return
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(s.Close)
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(s.URL, "http://") })
	word := map[string]string{"do": "cancel", "id": "u"}
	if now := atWindow(a, "POST", "/app/update", word); now != 204 || got != `POST /api/app/update {"do":"cancel","id":"u"}` {
		t.Errorf("%d %s", now, got)
	}
	code = http.StatusConflict
	if now := atWindow(a, "POST", "/app/update", word); now != 409 {
		t.Errorf("what the server refuses: %d", now)
	}
	got = ""
	a.guard(1)
	defer a.guard(-1)
	for _, do := range []string{wire.UpdateStart, wire.UpdateNow} {
		if now := atWindow(a, "POST", "/app/update", map[string]string{"do": do, "offer": "o"}); now != 403 {
			t.Errorf("a session that has the mouse can %s: %d", do, now)
		}
	}
	if now := atWindow(a, "POST", "/app/update", word); now != 403 || got != "" {
		t.Errorf("a session that has the mouse: %d %s", now, got)
	}
}

// ---- The button ----

// puts makes a version ready, as the program that updates does it. That program itself
// is made up here: it only begins the update.
func (u *updater) puts() ready.Offer { u.t.Helper(); return u.putsWith(func(*ready.Offer) {}) }

// putsWith does so with something more in it. Each has an ID of its own from the start.
func (u *updater) putsWith(more func(*ready.Offer)) ready.Offer {
	u.t.Helper()
	self, err := os.Executable()
	if err != nil {
		u.t.Fatal(err)
	}
	fresh := filepath.Join(u.work, "a new version")
	if err := os.WriteFile(fresh, []byte("new"), 0o700); err != nil {
		u.t.Fatal(err)
	}
	f, err := ready.Of(fresh)
	if err != nil {
		u.t.Fatal(err)
	}
	x := ready.Offer{ID: store.NewID(), Version: "1234567", At: 5, App: ready.File{Path: self}, New: f, Program: f, Dir: u.work}
	more(&x)
	if err := x.Write(u.app.opt.Dir); err != nil {
		u.t.Fatal(err)
	}
	u.app.update.start = func(got ready.Offer, _ string) error {
		if got.ID != x.ID {
			return errors.New("it is another version")
		}
		return u.srv.Prepare("")
	}
	return x
}

// shows is what the window hears of a new version.
func (u *updater) shows() (x struct {
	Offer    *wire.Offer
	Starting bool
	Work     int
	Failed   string
}) {
	u.t.Helper()
	b, _ := json.Marshal(u.app.updateHere())
	if err := json.Unmarshal(b, &x); err != nil {
		u.t.Fatal(err)
	}
	return x
}

// forgets takes away how the last update went. On Windows that is refused while the app
// reads it, which it does every few moments here.
func (u *updater) forgets() {
	u.t.Helper()
	eventually(u.t, "how the last update went is taken away", func() bool {
		err := os.Remove(filepath.Join(u.app.opt.Dir, "replace.json"))
		return err == nil || errors.Is(err, os.ErrNotExist)
	})
}

// hears gives the first news of that kind that a phone gets.
func (u *updater) hears(kind string, out any) {
	u.t.Helper()
	r, _ := http.NewRequest("GET", "http://workmate/api/live", nil)
	r.Header.Set("X-Workmate", "1")
	resp, err := u.phone.Do(r)
	if err != nil {
		u.t.Fatal(err)
	}
	defer resp.Body.Close()
	in := bufio.NewReader(resp.Body)
	for now := ""; ; {
		l, err := in.ReadString('\n')
		if err != nil {
			u.t.Fatal(err)
		}
		if v, ok := strings.CutPrefix(l, "event: "); ok {
			now = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(l, "data: "); ok && now == kind {
			json.Unmarshal([]byte(v), out)
			return
		}
	}
}

func (u *updater) presses(want int, do, id, offer string) {
	u.t.Helper()
	if code := atWindow(u.app, "POST", "/app/update", map[string]string{"do": do, "id": id, "offer": offer}); code != want {
		u.t.Fatalf("%s: %d, want %d", do, code, want)
	}
}

// Without a version there is no button, and with one only as long as it can be put
// there.
func TestTheWindowKnowsWhatIsReady(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	told := func() *wire.Offer {
		var s wire.State
		u.hears("state", &s)
		return s.Computers[0].Offer
	}
	if u.shows().Offer != nil || told() != nil {
		t.Fatal("there is a version that nobody put ready")
	}
	u.presses(409, wire.UpdateStart, "", "something")
	x := u.puts()
	if got := u.shows().Offer; got == nil || got.ID != x.ID || got.Version != "1234567" {
		t.Fatalf("%+v", got)
	}
	// Each other device only hears that it is there.
	eventually(t, "the phone hears of it", func() bool { o := told(); return o != nil && o.ID == x.ID })
	u.presses(409, wire.UpdateStart, "", "another one")
	if code, _ := u.do(u.phone, "POST", "/api/update", map[string]string{"do": wire.UpdateStart, "offer": x.ID}, nil); code != 403 {
		t.Errorf("a phone can begin it: %d", code)
	}

	os.WriteFile(x.New.Path, []byte("changed"), 0o700)
	if got := u.shows().Offer; got != nil {
		t.Errorf("it changed after it was put ready: %+v", got)
	}
	u.presses(409, wire.UpdateNow, "", x.ID)
	eventually(t, "the phone hears that it is gone", func() bool { return told() == nil })

	x = u.puts()
	x.App.Path = x.New.Path
	x.Write(u.app.opt.Dir)
	if got := u.shows().Offer; got != nil {
		t.Errorf("it is for another app: %+v", got)
	}
	x = u.puts()
	x.New, _ = ready.Of(x.App.Path)
	x.Write(u.app.opt.Dir)
	if got := u.shows().Offer; got != nil {
		t.Errorf("it is the version that runs: %+v", got)
	}
	// Going back from it stopped halfway. The button is there again, to go on with that.
	b, _ := json.Marshal(ready.Went{Step: "goingBack", Offer: x.ID, Code: 5, Why: "it did not link", Left: "the old app", Ended: time.Now().UnixMilli()})
	os.WriteFile(filepath.Join(u.app.opt.Dir, "replace.json"), b, 0o600)
	if got := u.shows(); got.Offer == nil || got.Offer.ID != x.ID || !strings.Contains(got.Failed, "the old app") {
		t.Errorf("%+v", got)
	}
	u.forgets()
	if got := u.shows(); got.Offer != nil || got.Failed != "" {
		t.Errorf("%+v", got)
	}
	if s := u.state(); s.Phase != "" {
		t.Errorf("an update began: %+v", s)
	}
}

// The app proves a release itself, at each look. One that is not proved, or not newer,
// gives no button, and nothing of what it says is shown. An own build needs no key.
func TestTheWindowShowsOnlyAReleaseThatIsProved(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var noKey atomic.Bool
	keys, running := ready.Keys, server.Release
	t.Cleanup(func() { ready.Keys, server.Release = keys, running }) // once the app is closed
	ready.Keys = func() (release.Keys, error) {
		if noKey.Load() {
			return nil, release.ErrNoKey
		}
		return release.Keys{"test": pub}, nil
	}
	server.Release = "2026.12.27"
	u := newUpdater(t, quick, server.UpdateTimes{})
	told := func() *wire.Offer {
		var s wire.State
		u.hears("state", &s)
		return s.Computers[0].Offer
	}
	const text = "A line that the owner signed"
	signs := func(version string, key ed25519.PrivateKey) []byte {
		t.Helper()
		return u.signs(key, version, release.News{Version: version, New: []string{text}})
	}
	at := filepath.Join(u.work, release.Signed)
	puts := func(list []byte) ready.Offer { t.Helper(); return u.putsRelease(list, true) }
	shown := func(what string, x ready.Offer) {
		t.Helper()
		if got := u.shows().Offer; got == nil || got.ID != x.ID {
			t.Errorf("%s: there is no button: %+v", what, got)
		} else if (got.Name != "" && slices.Equal(got.News, []string{text}) && got.Docker) != (x.Release != nil) {
			t.Errorf("%s: it says %+v", what, got)
		}
	}
	hidden := func(what string, x ready.Offer) {
		t.Helper()
		b, err := json.Marshal(u.app.updateHere())
		if err != nil {
			t.Fatal(err)
		}
		s, err := json.Marshal(u.app.offerSays()) // what the server hears, and each phone from there
		if err != nil {
			t.Fatal(err)
		}
		for _, no := range []string{x.ID, x.Version, text, "2026.12", "docker"} {
			if strings.Contains(string(b)+string(s), no) {
				t.Errorf("%s: %q shows: %s %s", what, no, b, s)
			}
		}
		u.presses(409, wire.UpdateNow, "", x.ID)
	}

	u.puts() // the programs, of which each list has the hash
	good := signs("2026.12.28", key)
	x := puts(good)
	shown("a release that is newer", x)
	eventually(t, "the phone hears of it", func() bool { o := told(); return o != nil && o.ID == x.ID })

	changed := bytes.Clone(good)
	changed[len(changed)-3] ^= 1
	if err := os.WriteFile(at, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	hidden("its list changed", x)
	eventually(t, "the phone hears that it is gone", func() bool { return told() == nil })
	hidden("its list changed, and the hash with it", puts(changed))
	hidden("another key", puts(signs("2026.12.28", other)))
	hidden("the release that runs", puts(signs("2026.12.27", key)))
	hidden("older than the one that runs", puts(signs("2026.12.26", key)))

	if err := os.MkdirAll(ready.Releases(u.app.opt.Dir), 0o700); err != nil {
		t.Fatal(err)
	}
	x = puts(good)
	for _, seen := range []struct {
		number int64
		shown  bool
	}{{2026122801, true}, {2026122802, false}} { // the highest that was proved may come again
		if err := ready.Saw(u.app.opt.Dir, seen.number); err != nil {
			t.Fatal(err)
		}
		if what := fmt.Sprint(seen.number, " was proved"); seen.shown {
			shown(what, x)
		} else {
			hidden(what, x)
		}
	}

	noKey.Store(true)
	hidden("a build without a key", puts(signs("2026.12.29", key)))
	shown("an own build, in a build without a key", u.puts())
}

// signs makes the list of a release with the programs of puts, as the owner signs it.
func (u *updater) signs(key ed25519.PrivateKey, version string, news ...release.News) []byte {
	u.t.Helper()
	n, err := release.Number(version)
	if err != nil {
		u.t.Fatal(err)
	}
	sum, err := ready.Sum(filepath.Join(u.work, "a new version"))
	if err != nil {
		u.t.Fatal(err)
	}
	is := release.Content{Size: 3, Sum: sum}
	l := release.List{Repo: release.Repo, Version: version, Number: n, Commit: strings.Repeat("c", 40), Time: time.Now(), News: news}
	for _, use := range []string{ready.ForApp, ready.ForUpdate} {
		l.Files = append(l.Files, release.File{Name: use + ".zst", For: use, System: ready.System, Content: is, Unpacked: &is})
	}
	b, err := release.Sign(l, "test", key)
	if err != nil {
		u.t.Fatal(err)
	}
	return b
}

// putsRelease makes a release ready, with the hash that its list has now.
func (u *updater) putsRelease(list []byte, docker bool) ready.Offer {
	u.t.Helper()
	at := filepath.Join(u.work, release.Signed)
	if err := os.WriteFile(at, list, 0o600); err != nil {
		u.t.Fatal(err)
	}
	f, err := ready.Of(at)
	if err != nil {
		u.t.Fatal(err)
	}
	return u.putsWith(func(x *ready.Offer) { x.Release, x.Docker = &f, docker })
}

// Before a person presses, the window and each phone say what a release brings since the
// version that runs, and whether the server in Docker goes along.
func TestTheUpdateSaysWhatIsNew(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	keys, running := ready.Keys, server.Release
	t.Cleanup(func() { ready.Keys, server.Release = keys, running }) // once the app is closed
	ready.Keys = func() (release.Keys, error) { return release.Keys{"test": pub}, nil }
	server.Release = "2026.12.25"
	u := newUpdater(t, quick, server.UpdateTimes{})
	told := func(x ready.Offer) (o *wire.Offer) {
		t.Helper()
		eventually(t, "the phone hears of it", func() bool {
			var s wire.State
			u.hears("state", &s)
			o = s.Computers[0].Offer
			return o != nil && o.ID == x.ID
		})
		return o
	}
	long, html := strings.Repeat("long", 100), `<img src=x onerror=alert(1)> **bold** [a](https://example.com)`
	all := []release.News{{Version: "2026.12.28", New: []string{html}, Fixed: []string{"repaired"}}, {Version: "2026.12.26", New: []string{long, "third", "fourth"}},
		{Version: "2026.12.25", New: []string{"what runs has this"}}, {Version: "2026.12.24", New: []string{"and this"}}}
	u.puts()
	for _, docker := range []bool{true, false} {
		x := u.putsRelease(u.signs(key, "2026.12.28", all...), docker)
		want := wire.Offer{ID: x.ID, Version: strings.Repeat("c", 7), At: x.At, Name: "2026.12.28", News: []string{html, long[:wire.OfferLetters-1] + "…", "third"}, More: 2, Docker: docker}
		if got := u.shows().Offer; got == nil || !reflect.DeepEqual(*got, want) {
			t.Errorf("the window hears %+v, not %+v", got, want)
		}
		if got := told(x); !reflect.DeepEqual(*got, want) {
			t.Errorf("the phone hears %+v, not %+v", got, want)
		}
	}
	// What a person built says no more than it did.
	x := u.puts()
	if b, _ := json.Marshal(told(x)); string(b) != fmt.Sprintf(`{"id":%q,"version":"1234567","at":5}`, x.ID) {
		t.Errorf("of an own build the phone hears %s", b)
	}
}

func TestNewsSinceTheVersionThatRuns(t *testing.T) {
	l := &release.List{Version: "2026.12.28.2", Number: 2026122802}
	for _, v := range []string{"2026.12.28.2", "2026.12.28", "2026.12.27", "2026.12.26"} {
		l.News = append(l.News, release.News{Version: v, New: []string{"new " + v}, Fixed: []string{"fixed " + v}})
	}
	for _, c := range []struct {
		what string
		now  release.Build
		want string // of what is new; the same is repaired
	}{
		{"the release before it", release.Build{Number: 2026122801}, "2026.12.28.2"},
		{"two were skipped", release.Build{Number: 2026122701}, "2026.12.28.2 2026.12.28"},
		{"older than all in the list", release.Build{Number: 2026120101}, "2026.12.28.2 2026.12.28 2026.12.27 2026.12.26"},
		{"going back from it stopped halfway", release.Build{Number: 2026122802}, "2026.12.28.2"},
		{"an own build: the release of that day may hold more", release.Build{Time: time.Date(2026, 12, 27, 23, 0, 0, 0, time.UTC)}, "2026.12.28.2 2026.12.28 2026.12.27"},
		{"an own build, by the day of a release", release.Build{Time: time.Date(2026, 12, 28, 1, 0, 0, 0, time.FixedZone("", 2*3600))}, "2026.12.28.2 2026.12.28 2026.12.27"},
		{"an own build of a day after it", release.Build{Time: time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC)}, "2026.12.28.2"},
	} {
		var want []string
		for _, kind := range []string{"new ", "fixed "} {
			for _, v := range strings.Fields(c.want) {
				want = append(want, kind+v)
			}
		}
		if got := newsSince(l, c.now); !slices.Equal(got, want) {
			t.Errorf("%s: %q, not %q", c.what, got, want)
		}
	}
}

func TestAPersonBeginsAnUpdate(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	id := u.starts("run slow a; run quick b")
	u.until("ran", "slow a")
	x := u.puts()
	if got := u.shows(); got.Work != 1 || got.Starting {
		t.Errorf("%+v", got)
	}
	u.presses(204, wire.UpdateStart, "", x.ID)
	u.phase(wire.UpdateHolding)
	u.presses(409, wire.UpdateStart, "", x.ID) // twice
	time.Sleep(50 * time.Millisecond)
	if u.state().Phase != wire.UpdateHolding {
		t.Fatal("it did not wait for the step")
	}
	u.lets("a")
	u.replace()
	u.idle(id)
	u.once("slow a", "quick b")
}

// What runs is cut off, and never done once more by Workmate. Each session goes on by
// itself and hears it.
func TestAPersonUpdatesAtOnce(t *testing.T) {
	for _, when := range []string{"from the start", "while it waits"} {
		t.Run(when, func(t *testing.T) {
			u := newUpdater(t, quick, server.UpdateTimes{})
			one := u.starts("run slow a; run quick b")
			two := u.starts("helper h; run quick c")
			three := u.starts("behind g") // it has no turn then
			u.until("ran", "slow a")
			u.until("ran", "h")
			u.until("ran", "g")
			u.idle(three)
			x := u.puts()
			if when == "from the start" {
				if got := u.shows().Work; got != 3 {
					t.Errorf("%d sessions are at work", got)
				}
				u.presses(204, wire.UpdateNow, "", x.ID)
			} else {
				u.prepare() // as a script does
				u.phase(wire.UpdateGathering)
				eventually(t, "the app heard of it", func() bool { return u.app.update.id() != "" })
				u.presses(409, wire.UpdateNow, "another", "")
				u.presses(204, wire.UpdateNow, u.app.update.id(), "")
			}
			u.phase(wire.UpdateReady)
			var page struct{ Now bool }
			if u.hears("update", &page); !page.Now {
				t.Error("the pages do not hear that nothing is waited for")
			}
			u.replace()
			for _, id := range []string{one, two, three} {
				u.idle(id)
			}
			u.once("quick b", "quick c")
			for _, cut := range []string{"slow a", "h", "g"} {
				if a, b := u.did("ran", cut), slices.Contains(u.lines("done"), cut); a != 1 || b {
					t.Errorf("%q began %d times, done %v", cut, a, b)
				}
			}
			for what, n := range map[string]int{"Look first at what was done": 2, "- Bash: slow a": 1, "- A helper: h": 1, "g (cut off, because the user updated Workmate at once": 1} {
				if got := u.did("heard", what); got != n {
					t.Errorf("%d heard %q, want %d: %q", got, what, n, u.lines("heard"))
				}
			}
			for _, w := range u.state().Went {
				if w.State != "on" {
					t.Errorf("%+v", w)
				}
			}
			for _, id := range []string{one, two} {
				if s := u.all(id, wire.Stopped); len(s) != 1 || s[0].Cut != wire.CutUpdate {
					t.Errorf("it looks like a crash: %+v", s)
				}
			}
		})
	}
}

func TestAQuestionStaysOpenWhenAPersonUpdatesAtOnce(t *testing.T) {
	u := newAsker(t)
	id := u.starts("run quick a")
	first := u.asked(id, 1)
	x := u.puts()
	if got := u.shows().Work; got != 0 {
		t.Errorf("%d sessions lose something", got)
	}
	u.presses(204, wire.UpdateNow, "", x.ID)
	u.replace()
	u.stands(id, wire.Asking, true) // its agent only starts with the answer
	if n := len(u.all(id, wire.Answer)); n != 0 {
		t.Errorf("%d answers", n)
	}
	last := u.all(id, wire.Ask)
	u.replies("phone", id, last[len(last)-1].ID, true)
	u.idle(id)
	u.once("quick a")
	if last[len(last)-1].ID != first.ID {
		t.Errorf("it is another question: %+v", last)
	}
}

// What people write while an update waits, and after somebody chose not to wait any more,
// comes to the new version: each message once, and in the order in which it was written.
func TestMessagesArriveWhenAPersonUpdatesAtOnce(t *testing.T) {
	for _, when := range []string{wire.UpdateGathering, wire.UpdateHolding} {
		t.Run(when, func(t *testing.T) {
			u := newUpdater(t, quick, server.UpdateTimes{})
			rests := u.starts("run quick r")
			u.idle(rests)
			works := u.starts("run slow a; run quick b")
			u.until("ran", "slow a")
			if when == wire.UpdateGathering {
				u.starts("helper h") // so that it waits, and nothing is held
				u.until("ran", "h")
			}
			writes := func(id string, list ...string) {
				u.id = id
				for _, name := range list {
					u.say("run quick " + name)
				}
			}
			u.prepare()
			u.phase(when)
			writes(works, "work-1", "work-2") // the app has them already while it gathers
			if when == wire.UpdateHolding {
				writes(rests, "rest-1", "rest-2") // else it would begin with them
			}
			eventually(t, "the app heard of it", func() bool { return u.app.update.id() != "" })
			u.presses(204, wire.UpdateNow, u.app.update.id(), "")
			u.phase(wire.UpdateReady)
			writes(works, "work-3")
			writes(rests, "rest-3")
			time.Sleep(100 * time.Millisecond)
			if n := u.did("ran", "work-") + u.did("ran", "rest-"); n != 0 {
				t.Fatalf("%d of them began before the update", n)
			}
			u.replace()
			for id, want := range map[string][]string{works: {"quick work-1", "quick work-2", "quick work-3"}, rests: {"quick rest-1", "quick rest-2", "quick rest-3"}} {
				if id == rests && when == wire.UpdateGathering {
					want = want[2:]
				}
				u.once(want...)
				u.idle(id)
				kind := want[0][:len("quick work-")]
				only := func(list []string) (out []string) {
					for _, l := range list {
						if i := strings.Index(l, kind); i >= 0 {
							out = append(out, l[i:])
						}
					}
					return out
				}
				if ran, heard := only(u.lines("ran")), only(u.lines("heard")); !slices.Equal(ran, want) || !slices.Equal(heard, want) {
					t.Errorf("ran %q and heard %q, want %q", ran, heard, want)
				}
				var said []string
				for _, ev := range u.all(id, wire.User) {
					said = append(said, ev.Text)
				}
				if got := only(said); !slices.Equal(got, want) {
					t.Errorf("in the conversation is %q, want %q", got, want)
				}
			}
			u.once("quick b")
		})
	}
}

// A message that waits behind a turn is given back when its agent stops. The app stays
// linked then, or for a moment nobody could write to a session, nor ask the app to close.
// The message comes once, also if the update is called off and the same app goes on.
func TestTheAppStaysLinkedWhileAMessageWaits(t *testing.T) {
	for _, atOnce := range []bool{false, true} {
		for _, off := range []bool{false, true} {
			t.Run(fmt.Sprintf("at once %v, called off %v", atOnce, off), func(t *testing.T) {
				u := newUpdater(t, quick, server.UpdateTimes{})
				id := u.starts("run slow a; run quick b")
				u.until("ran", "slow a")
				u.say("run quick c")
				eventually(t, "the app has it", func() bool {
					u.app.held.mu.Lock()
					defer u.app.held.mu.Unlock()
					return len(u.app.held.all) == 1
				})
				var broke atomic.Int32
				u.app.mu.Lock()
				relink := u.app.relink
				u.app.relink = func() { broke.Add(1); relink() }
				u.app.mu.Unlock()
				u.prepare()
				u.phase(wire.UpdateHolding)
				if atOnce {
					u.presses(204, wire.UpdateNow, u.app.update.id(), "")
				} else {
					u.lets("a")
				}
				u.phase(wire.UpdateReady)
				if n := broke.Load(); n != 0 {
					t.Errorf("the app broke its link %d times", n)
				}
				u.say("run quick d")
				if off {
					if err := u.srv.CallOff(); err != nil {
						t.Fatal(err)
					}
				} else {
					u.replace()
				}
				u.once("quick b", "quick c", "quick d")
				u.idle(id)
				want := []string{"slow a", "quick b", "quick c", "quick d"}
				if ran := u.lines("ran"); !slices.Equal(ran, want) {
					t.Errorf("ran %q, want %q", ran, want)
				}
			})
		}
	}
}

// An update is called off during a turn that the agent began by itself, while a message
// waits. The end of that turn is not the end of the message: the session stays at work, and
// the supervisor hears of it once, after the message.
func TestTheUpdateIsCalledOffInATurnOfTheAgent(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	other := u.starts("run slow z") // keeps the update from being ready
	u.until("ran", "slow z")
	boss := u.supervisor()
	started := make(chan string, 1)
	go func() {
		got, ok := u.app.supervise(boss, "start_session", json.RawMessage(`{"title":"The shop","role":"lead","task":"do: behind a; run slow c"}`))
		if ok {
			got = ""
		}
		started <- got
	}()
	u.replies("phone", boss, u.asked(boss, 1).ID, true)
	if why := <-started; why != "" {
		t.Fatal(why)
	}
	u.until("ran", "slow c")
	i := slices.IndexFunc(u.list(), func(x wire.Session) bool { return x.Role == wire.Lead })
	if i < 0 {
		t.Fatal("there is no lead")
	}
	id := u.list()[i].ID
	u.lets("boss") // at rest it hears of an end at once
	u.idle(boss)
	u.lets("a") // the agent answers that by itself after this turn
	u.until("done", "a")
	u.id = id
	u.say("do: run slow m") // a lead still reports then
	eventually(t, "the app has it", func() bool {
		u.app.held.mu.Lock()
		defer u.app.held.mu.Unlock()
		return len(u.app.held.all) == 1
	})
	u.prepare()
	u.phase(wire.UpdateHolding)
	u.lets("c")
	shows := func(kind, text string) int {
		return slices.IndexFunc(u.events(u.phone, id), func(ev wire.Event) bool { return ev.Kind == kind && strings.Contains(ev.Text, text) })
	}
	eventually(t, "its own turn is at a command", func() bool { return shows(wire.Tool, "quick after-a") >= 0 })
	reports := func() int { return len(u.all(boss, wire.User)) }
	before := reports()
	works := func(when string) {
		t.Helper()
		if s := u.is(id).State; s != wire.Running {
			t.Errorf("%s the session is %s", when, s)
		}
		if n := reports(); n != before {
			t.Errorf("%s the supervisor got %d reports", when, n-before)
		}
	}
	works("while its own turn is held")
	if err := u.srv.CallOff(); err != nil {
		t.Fatal(err)
	}
	u.until("ran", "slow m")
	eventually(t, "two turns ended", func() bool { return len(u.all(id, wire.Done)) == 2 })
	time.Sleep(100 * time.Millisecond) // time enough for a report
	works("while the message is at work")
	u.lets("m")
	u.idle(id)
	u.once("slow c", "quick after-a", "slow m")
	eventually(t, "the supervisor hears of it", func() bool { return reports() == before+1 })
	u.lets("z")
	u.idle(other)
}

// The agent began a turn by itself while a message waits for an update. The server knows
// only of the message, and one Stop ends both.
func TestOneStopEndsATurnOfTheAgentAndWhatWaits(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	if err := os.WriteFile(filepath.Join(u.work, "stops"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	other := u.starts("run slow z") // keeps the update from being ready
	u.until("ran", "slow z")
	id := u.starts("behind a; run slow c")
	u.until("ran", "slow c")
	u.lets("a") // the agent answers that by itself after this turn
	u.until("done", "a")
	u.say("do: run slow m")
	eventually(t, "the app has it", func() bool {
		u.app.held.mu.Lock()
		defer u.app.held.mu.Unlock()
		return len(u.app.held.all) == 1
	})
	u.prepare()
	u.phase(wire.UpdateHolding)
	u.lets("c")
	eventually(t, "its own turn is at a command", func() bool {
		return slices.ContainsFunc(u.all(id, wire.Tool), func(ev wire.Event) bool { return strings.Contains(ev.Text, "quick after-a") })
	})
	if code, text := u.do(u.phone, "POST", "/api/sessions/"+id+"/stop", nil, nil); code != 204 {
		t.Fatal(code, text)
	}
	eventually(t, "Stop reaches the agent", func() bool { return len(u.lines("stopped")) == 1 })
	u.idle(id)
	if err := u.srv.CallOff(); err != nil {
		t.Fatal(err)
	}
	u.lets("z")
	u.idle(other)
	time.Sleep(100 * time.Millisecond)
	if a, m := u.did("ran", "quick after-a"), u.did("ran", "slow m"); a+m > 0 || u.is(id).State != wire.Idle {
		t.Errorf("after Stop its own turn ran %d, the message %d, and the session is %s", a, m, u.is(id).State)
	}
}

// Somebody answers while all is held, and then chooses not to wait any more. A yes is for
// that step alone and is used once, and a no stays a no.
func TestAnAnswerCountsOnceWhenAPersonUpdatesAtOnce(t *testing.T) {
	u := newAsker(t)
	other := u.starts("run slow z") // so that all is held
	u.replies("phone", other, u.asked(other, 1).ID, true)
	u.until("ran", "slow z")
	yes := u.starts("run quick yes; run quick yes")
	no := u.starts("run quick no; run quick no")
	first := map[string]wire.Event{yes: u.asked(yes, 1), no: u.asked(no, 1)}
	u.prepare()
	u.phase(wire.UpdateHolding)
	u.replies("phone", yes, first[yes].ID, true)
	u.replies("window", no, first[no].ID, false)
	eventually(t, "the server has both", func() bool { return len(u.all(yes, wire.Answer))+len(u.all(no, wire.Answer)) == 2 })
	if n := len(u.lines("ran")) + len(u.lines("refused")); n != 1 {
		t.Fatalf("an agent went on while it was held: %q", u.lines("ran"))
	}
	u.presses(204, wire.UpdateNow, u.app.update.id(), "")
	u.replace()
	for id, name := range map[string]string{yes: "quick yes", no: "quick no"} {
		// The second step is the same. The answer does not count for that.
		again := u.asked(id, 2)
		ran, refused := 0, 1
		if id == yes {
			ran, refused = 1, 0
		}
		if a, b := u.did("ran", name), u.did("refused", name); again.ID == first[id].ID || a != ran || b != refused {
			t.Errorf("%s: it ran %d times and was refused %d times before the second question %+v", name, a, b, again)
		}
		u.replies("phone", id, again.ID, false)
		u.idle(id)
		if a, b := u.did("ran", name), u.did("refused", name); a != ran || b != refused+1 {
			t.Errorf("%s: it ran %d times and was refused %d times in the end", name, a, b)
		}
		if list := u.all(id, wire.Answer); len(list) != 2 || list[0].ID != first[id].ID || list[0].OK != (id == yes) || list[1].OK {
			t.Errorf("%s: %+v", name, list)
		}
		if left := u.app.works.get(id).Kept; len(left) != 0 {
			t.Errorf("%s: left %+v", name, left)
		}
	}
	for _, says := range []string{"Do exactly the same step now. Anything else is asked again:\n- Bash: quick yes", "The user refused this. Do not do it, also if it is named above:\n- Bash: quick no"} {
		if u.did("heard", says) != 1 {
			t.Errorf("heard %q", u.lines("heard"))
		}
	}
	if u.idle(other); u.did("ran", "slow z") != 1 || u.did("done", "slow z") != 0 {
		t.Errorf("the step that was cut off ran again: %q", u.lines("ran"))
	}
}

// What the program says of how it went is there to read, until that version works.
func TestTheWindowSaysWhyItFailed(t *testing.T) {
	u := newUpdater(t, quick, server.UpdateTimes{})
	x := u.puts()
	says := func(code int, offer string) string {
		b, _ := json.Marshal(ready.Went{Step: ready.Over, Outcome: "back", Offer: offer, Code: code, Why: "the new version did not start", Ended: time.Now().UnixMilli()})
		os.WriteFile(filepath.Join(u.app.opt.Dir, "replace.json"), b, 0o600)
		return u.shows().Failed
	}
	if got := says(3, x.ID); got != "the new version did not start" {
		t.Errorf("%q", got)
	}
	if got := says(ready.Off, x.ID) + says(3, "another one") + says(0, x.ID); got != "" {
		t.Errorf("%q", got)
	}
	u.app.update.start = func(ready.Offer, string) error { return errors.New("not now") }
	u.presses(409, wire.UpdateStart, "", x.ID)
	if u.shows().Starting {
		t.Error("it still starts")
	}
	u.app.update.start = func(ready.Offer, string) error { return nil } // it goes on, and ends before the update began
	u.forgets()
	u.presses(204, wire.UpdateStart, "", x.ID)
	if !u.shows().Starting {
		t.Error("it does not start")
	}
	u.presses(409, wire.UpdateStart, "", x.ID)
	u.presses(204, wire.UpdateNow, "", x.ID)
	if got := says(2, x.ID); got == "" || u.shows().Starting {
		t.Errorf("%q, starting %v", got, u.shows().Starting)
	}
}

// The app links anew to tell the server of a version, and an update cannot begin at that
// moment. So a press waits for it.
func TestAPressRightAfterItWasPutReady(t *testing.T) {
	app := quick
	app.Offer = 300 * time.Millisecond
	u := newUpdater(t, app, server.UpdateTimes{})
	x := u.puts()
	told := ""
	u.app.update.start = func(ready.Offer, string) error {
		o := &u.app.update.offers
		o.mu.Lock()
		told = o.said + " " + u.app.LinkState()
		o.mu.Unlock()
		return u.srv.Prepare("")
	}
	u.presses(204, wire.UpdateNow, "", x.ID)
	if told != x.ID+" "+Linked {
		t.Errorf("it began while the server knew %q", told)
	}
	u.phase(wire.UpdateReady)
}
