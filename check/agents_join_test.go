//go:build check

package check

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// request is what the made-up model got at one moment.
type request struct {
	At   int64
	Body json.RawMessage
}

// has reports whether these are all in it, in this order.
func (a request) has(words ...string) bool {
	at := 0
	for _, w := range words {
		i := strings.Index(string(a.Body)[at:], w)
		if i < 0 {
			return false
		}
		at += i + len(w)
	}
	return true
}

// joinsAgent is a real agent with a turn that messages can join.
type joinsAgent struct {
	t      *testing.T
	h      *agent.Host
	kind   string
	job    agent.Job
	folder string
	url    string

	mu    sync.Mutex
	evs   []wire.Event
	steps []string // what the app is told of messages
	asks  bool     // each step asks first
	slow  chan bool
}

func (j *joinsAgent) hears(step string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.steps = append(j.steps, step)
}

func (j *joinsAgent) until(what string, ok func() bool) {
	j.t.Helper()
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.t.Fatalf("waited in vain until %s: %q, after %+v", what, j.steps, j.evs)
}

func (j *joinsAgent) heard(step string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Contains(j.steps, step)
}

// find gives the first event since the last scene that is like this.
func (j *joinsAgent) find(ok func(wire.Event) bool) (ev wire.Event, is bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if i := slices.IndexFunc(j.evs, ok); i >= 0 {
		return j.evs[i], true
	}
	return ev, false
}

func (j *joinsAgent) waits(kind string) (ev wire.Event) {
	j.t.Helper()
	j.until("there is a step "+kind, func() (is bool) {
		ev, is = j.find(func(ev wire.Event) bool { return ev.Kind == kind })
		return is
	})
	return ev
}

func (j *joinsAgent) ends() (n int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, ev := range j.evs {
		if ev.Kind == wire.Done || ev.Kind == wire.Stopped {
			n++
		}
	}
	return n
}

// says gives a message. One that comes while there is a turn joins that.
func (j *joinsAgent) says(id, text string, files ...agent.File) {
	j.t.Helper()
	job := j.job
	job.Message, job.Joins, job.Since, job.Added = id, true, time.Now(), files
	if err := j.h.Send(job, text); err != nil {
		j.t.Fatal(err)
	}
}

// scene begins a turn with nothing left of the one before it.
func (j *joinsAgent) scene(id, text string) {
	j.t.Helper()
	j.until("the turn before it is over", func() bool { return len(j.h.Live()) == 0 })
	j.mu.Lock()
	j.evs, j.steps = nil, nil
	j.mu.Unlock()
	j.says(id, text)
}

func (j *joinsAgent) all() (list []request) {
	j.t.Helper()
	resp, err := http.Get(j.url + "/requests")
	if err != nil {
		j.t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		j.t.Fatal(err)
	}
	return list
}

// request gives the first one that came after a moment and holds this.
func (j *joinsAgent) gets(after time.Time, words ...string) (got request) {
	j.t.Helper()
	j.until(fmt.Sprintf("the model gets %q", words), func() bool {
		list := j.all()
		i := slices.IndexFunc(list, func(a request) bool { return a.At >= after.UnixMilli() && a.has(words...) })
		if i >= 0 {
			got = list[i]
		}
		return i >= 0
	})
	return got
}

// never checks that no request held a word.
func (j *joinsAgent) never(word string) {
	j.t.Helper()
	for _, a := range j.all() {
		if a.has(word) {
			j.t.Errorf("the model got %q", word)
			return
		}
	}
}

func (j *joinsAgent) back(id string) {
	j.t.Helper()
	ctx, cancel := context.WithTimeout(j.t.Context(), 10*time.Second)
	defer cancel()
	if !j.h.TakeBack(ctx, "s", id) {
		j.t.Errorf("%s was not taken back", id)
	}
}

func (j *joinsAgent) path(name string) string { return filepath.Join(j.folder, j.kind+"-"+name) }

func (j *joinsAgent) size(name string) int64 {
	st, err := os.Stat(j.path(name))
	if err != nil {
		return 0
	}
	return st.Size()
}

// beats is a command of a minute that shows that it goes on.
func (j *joinsAgent) beats(name string) string {
	if j.kind == wire.OpenAI && runtime.GOOS == "windows" {
		return "foreach ($i in 1..120) { echo x >> " + j.kind + "-" + name + "; sleep -m 500 }"
	}
	return "for i in $(seq 1 120); do echo x >> " + j.kind + "-" + name + "; sleep 0.5; done"
}

// soon checks how fast the model got what was sent with Send now.
func (j *joinsAgent) soon(what string, pressed time.Time, got request) {
	j.t.Helper()
	d := time.UnixMilli(got.At).Sub(pressed)
	j.t.Logf("%s: the model had the messages %v after Send now", what, d.Round(time.Millisecond))
	if d > 5*time.Second {
		j.t.Errorf("%s: that took %v", what, d)
	}
}

// goesOn is how each agent tells its model that a command did not end.
var goesOn = map[string]*regexp.Regexp{
	wire.Own:    regexp.MustCompile(`(?i)(moved to|running in) the background`),
	wire.OpenAI: regexp.MustCompile(`(?i)abort|still running|session ID`),
}

// TestAgentsJoin lets messages join a turn of the real agents. What the model got is read from the
// requests that came to it. It fails when a new version of an agent no longer goes along with that.
func TestAgentsJoin(t *testing.T) {
	for _, kind := range []string{wire.Own, wire.OpenAI} {
		t.Run(kind, func(t *testing.T) {
			folder := t.TempDir()
			if out, err := exec.Command("git", "init", "-q", folder).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			j := &joinsAgent{t: t, kind: kind, folder: folder, url: fakeModel(t, folder), slow: make(chan bool, 1)}
			account, model := ownModels(t, j.url), "own-model"
			if kind == wire.OpenAI {
				account, model = openAI(t, j.url), "gpt-6-sol"
			}
			j.job = agent.Job{Session: "s", Folder: folder, Account: account, Model: model}
			if kind == wire.OpenAI && runtime.GOOS == "linux" {
				j.job.Boxed, j.job.Box = true, unwalled{[]string{"CODEX_HOME=" + account.Dir}}
			}
			j.h = &agent.Host{
				Tools: []agent.Tool{{Name: "slow", Description: "Takes a while.", Input: map[string]any{"type": "object", "properties": map[string]any{}}, Always: true}},
				Call: func(string, string, string, json.RawMessage) agent.Reply {
					j.hears("the tool runs")
					<-j.slow
					return agent.Reply{Text: "the slow answer", OK: true}
				},
				Emit: func(_ string, ev wire.Event) { j.mu.Lock(); j.evs = append(j.evs, ev); j.mu.Unlock() },
				Decide: func(string, agent.Action) string {
					j.mu.Lock()
					defer j.mu.Unlock()
					if j.asks {
						return wire.Asks
					}
					return wire.Yes
				},
				Reach: func(_, id string, r agent.Reach) error {
					if r.Given {
						j.hears("given " + id)
					}
					if r.Cuts {
						j.hears("cuts " + id)
					}
					return nil
				},
				Read: func(_, id string) { j.hears("read " + id) },
				Back: func(_, id string) { j.hears("back " + id) },
			}
			defer func() {
				close(j.slow)
				j.h.Close()
				for end := time.Now().Add(30 * time.Second); os.RemoveAll(account.Dir) != nil && time.Now().Before(end); { // Windows lets go of them some time later
					time.Sleep(200 * time.Millisecond)
				}
			}()
			j.plays()
		})
	}
}

func (j *joinsAgent) plays() {
	t, claude := j.t, j.kind == wire.Own

	// Two messages during a command are in the next request, in order, and the turn has one end.
	began := time.Now()
	j.scene("a1", "run: echo x >> "+j.kind+"-one; sleep 4; echo done-\"one\"by")
	j.until("the command runs", func() bool { return j.size("one") > 0 })
	j.says("b1", "message-b1")
	j.says("c1", "message-c1")
	next := j.gets(began, "done-oneby") // the command itself has a quote in that
	if !next.has("done-oneby", "message-b1", "message-c1") {
		t.Errorf("the request after the command holds not both, in order: %s", next.Body)
	}
	j.until("both are read", func() bool { return j.heard("read b1") && j.heard("read c1") })
	j.until("it ends", func() bool { return j.ends() > 0 && len(j.h.Live()) == 0 })
	time.Sleep(time.Second)
	if n := j.ends(); n != 1 {
		t.Errorf("the turn has %d ends", n)
	}

	// Send now during a command of a minute. One of the messages has a picture.
	began = time.Now()
	photo := filepath.Join(t.TempDir(), "photo.png")
	size := writeImage(t, photo, 8)
	j.scene("a2", "run: "+j.beats("two"))
	j.until("the command runs", func() bool { return j.size("two") > 0 })
	j.says("b2", "message-b2")
	j.says("c2", "message-c2", agent.File{Path: photo, Local: photo, Type: "image/png", Size: size})
	j.until("Send now works", func() bool { return j.heard("cuts b2") && j.heard("cuts c2") })
	time.Sleep(3 * time.Second) // in its first seconds Claude Code 2.1.358 takes some more, up to 4
	pressed := time.Now()
	if !j.h.Cut("s", "b2") {
		t.Fatal("Send now does nothing")
	}
	next = j.gets(pressed, "message-b2")
	j.soon("a command of a minute", pressed, next)
	if !next.has("message-b2", "message-c2") || !goesOn[j.kind].Match(next.Body) {
		t.Errorf("the request holds not both, or not that the command goes on: %s", next.Body)
	}
	if !next.has("photo.png") || !claude && !next.has("input_image") {
		t.Errorf("the request does not hold the picture: %s", next.Body)
	}
	j.until("it ends", func() bool { return j.ends() > 0 && len(j.h.Live()) == 0 })
	was := j.size("two")
	j.until("the command goes on", func() bool { return j.size("two") > was+4 })
	if n := j.ends(); n != 1 {
		t.Errorf("the turn has %d ends", n)
	}
	for _, s := range j.h.Steps() {
		if s.Kind == wire.StepBackground {
			j.h.EndWork(s.ID, "a test")
		}
	}

	// One that is taken back never reaches the model: during a command, a tool of Workmate and
	// a change of a file.
	j.scene("a3", "run: echo x >> "+j.kind+"-three; sleep 3")
	j.until("the command runs", func() bool { return j.size("three") > 0 })
	j.says("b3", "message-b3")
	j.back("b3")
	j.until("it ends", func() bool { return j.ends() > 0 })

	began = time.Now()
	j.scene("a4", "call: slow {}")
	j.until("the tool runs", func() bool { return j.heard("the tool runs") })
	j.says("b4", "message-b4")
	j.says("c4", "message-c4")
	j.back("b4")
	j.slow <- true
	if next = j.gets(began, "message-c4"); !next.has("the slow answer", "message-c4") {
		t.Errorf("a message during a tool of Workmate: %s", next.Body)
	}
	j.until("it ends", func() bool { return j.ends() > 0 && len(j.h.Live()) == 0 })

	j.mu.Lock()
	j.asks = true
	j.mu.Unlock()
	began = time.Now()
	j.scene("a5", "write: "+j.kind+"-five.txt")
	ask := j.waits(wire.Ask)
	j.says("b5", "message-b5")
	j.says("c5", "message-c5")
	j.back("b5")
	j.h.Answer("s", ask.ID, true, false)
	if next = j.gets(began, "message-c5"); j.size("five.txt") == 0 {
		t.Errorf("the change was not made: %s", next.Body)
	}
	j.until("it ends", func() bool { return j.ends() > 0 && len(j.h.Live()) == 0 })

	// Send now answers no question: the step that request never runs.
	j.scene("a6", "write: "+j.kind+"-six.txt")
	ask = j.waits(wire.Ask)
	j.says("b6", "message-b6")
	j.until("Send now works", func() bool { return j.heard("cuts b6") })
	pressed = time.Now()
	j.h.Cut("s", "b6")
	j.soon("an open question", pressed, j.gets(pressed, "message-b6"))
	j.until("it ends", func() bool { return j.ends() > 0 && len(j.h.Live()) == 0 })
	if j.h.Answer("s", ask.ID, true, false); j.size("six.txt") > 0 {
		t.Error("a step that nobody approved was done")
	}
	j.mu.Lock()
	j.asks = false
	j.mu.Unlock()

	// Send now while a file is changed: each file is whole, as it was or as it had to be.
	j.changes(claude)

	// Stop with one that waits: the model never gets it, not in the next turn either.
	j.scene("a8", "run: echo x >> "+j.kind+"-eight; sleep 60")
	j.until("the command runs", func() bool { return j.size("eight") > 0 })
	j.says("b8", "message-b8")
	back := j.h.Interrupt("s", "a8", "b8")
	j.until("it is stopped", func() bool { return j.ends() > 0 && len(j.h.Live()) == 0 })
	if !slices.Contains(back, "b8") {
		j.until("it is back", func() bool { return j.heard("back b8") })
	}
	began = time.Now()
	j.scene("a9", "message-a9")
	j.gets(began, "message-a9")
	j.until("it ends", func() bool { return j.ends() > 0 && len(j.h.Live()) == 0 })

	if claude {
		j.helpers()
	}
	for _, word := range []string{"message-b3", "message-b4", "message-b5", "message-b8"} {
		j.never(word)
	}
}

// changes presses Send now while a change of a file is made.
func (j *joinsAgent) changes(claude bool) {
	t := j.t
	const many = 1500
	text := "patch: " + fmt.Sprint(many) + " " + j.kind + "-seven"
	old := bytes.Repeat([]byte("an old word on a line of its own\n"), 200_000)
	if claude {
		os.WriteFile(j.path("seven.txt"), old, 0o600)
		text = "change: " + j.kind + "-seven.txt"
		j.scene("r7", "read: "+j.kind+"-seven.txt") // else it may not change it
		j.until("it ends", func() bool { return j.ends() > 0 && len(j.h.Live()) == 0 })
	}
	j.scene("a7", text)
	j.waits(wire.Tool)
	j.says("b7", "message-b7")
	j.until("Send now works", func() bool { return j.heard("cuts b7") || j.heard("read b7") })
	pressed := time.Now()
	_, over := j.find(func(ev wire.Event) bool { return ev.Kind == wire.Result })
	cut := j.h.Cut("s", "b7") && !over
	next := j.gets(pressed.Add(-time.Second), "message-b7")
	j.soon("a change of a file", pressed, next)
	j.until("it ends", func() bool { return j.ends() > 0 && len(j.h.Live()) == 0 })
	time.Sleep(time.Second)
	if claude {
		now, err := os.ReadFile(j.path("seven.txt"))
		done := bytes.Equal(now, bytes.ReplaceAll(old, []byte("old"), []byte("new")))
		t.Logf("Send now during the edit tool: before its result %v, and the change was made: %v", cut, done)
		if err != nil || !done && !bytes.Equal(now, old) {
			t.Errorf("the file is neither the old nor the new one: %d bytes, %v", len(now), err)
		}
		return
	}
	made, broken := 0, 0
	for i := range many {
		b, err := os.ReadFile(j.path(fmt.Sprintf("seven-%d.txt", i)))
		if err == nil {
			if made++; string(b) != "written by the fake model\n" {
				broken++
			}
		}
	}
	t.Logf("Send now during a patch of %d files: before its result %v, and %d were made", many, cut, made)
	if broken > 0 {
		t.Errorf("%d of %d files are not whole", broken, made)
	}
}

// helpers presses Send now while a subagent and a command in the background are at work. Both go
// on, and the model hears how they ended.
func (j *joinsAgent) helpers() {
	began := time.Now()
	j.scene("a10", "first: behind: sleep 8; echo from-\"beh\"ind then: agent with: sonnet run: echo x >> "+j.kind+"-ten; sleep 8; echo x >> "+j.kind+"-ten-after; echo from-\"hel\"per")
	j.until("the subagent is at work", func() bool { return j.size("ten") > 0 })
	j.says("b10", "message-b10")
	j.until("Send now works", func() bool { return j.heard("cuts b10") })
	time.Sleep(time.Second)
	if _, is := j.find(func(ev wire.Event) bool { return ev.Kind == wire.Result && strings.Contains(ev.Text, "agent") }); is || j.heard("read b10") {
		j.t.Error("the model did not wait for the subagent")
	}
	pressed := time.Now()
	j.h.Cut("s", "b10")
	j.soon("a subagent at work", pressed, j.gets(pressed, "message-b10"))
	if j.size("ten-after") > 0 {
		j.t.Error("the subagent was done before the model had the message")
	}
	j.until("the subagent goes on to its end", func() bool { return j.size("ten-after") > 0 })
	j.gets(began, "message-b10", "from-helper")
	j.gets(began, "message-b10", "task-notification") // that of the command in the background is one too
	j.until("all is at rest", func() bool { return len(j.h.Live()) == 0 && len(j.h.Steps()) == 0 })
}
