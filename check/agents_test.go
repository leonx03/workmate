//go:build check

package check

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

func fakeModel(t *testing.T, folder string) string {
	bin := filepath.Join(t.TempDir(), "fake-model.exe")
	if out, err := exec.Command("go", "build", "-o", bin, "../cmd/fake-model").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := free.Addr().String()
	free.Close()
	model := exec.Command(bin, "-addr", addr, "-dir", folder, "-keep", "60")
	var said bytes.Buffer
	model.Stderr = &said
	if err := model.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		model.Process.Kill()
		if model.Wait(); t.Failed() && said.Len() > 0 {
			t.Logf("the made-up model: %s", said.Bytes())
		}
	})
	for range 100 {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return "http://" + addr
}

func ownModels(t *testing.T, url string) agent.Account {
	return agent.Account{ID: "own", Name: "My server", Kind: wire.Own, Dir: t.TempDir(), URL: url}
}

// openAI is an account of Codex that talks to the fake model. It has no plugins, which no test
// here is about: in an empty home Codex gets a list of those from GitHub, with git.
func openAI(t *testing.T, url string) agent.Account {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("model_provider = \"fake\"\n[features]\nplugins = false\n[model_providers.fake]\nname = \"fake\"\nbase_url = \""+url+"/v1\"\nwire_api = \"responses\"\n"), 0o600)
	return agent.Account{ID: "openai", Name: "ChatGPT", Kind: wire.OpenAI, Dir: dir}
}

// writeImage makes a picture that does not get much smaller on disk.
func writeImage(t *testing.T, path string, size int) int64 {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	n := uint32(1)
	for i := range img.Pix {
		n = n*1664525 + 1013904223
		img.Pix[i] = byte(n >> 26)
		if i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	st, _ := f.Stat()
	return st.Size()
}

// TestAgents holds the same conversation with each kind of account: an answer,
// an approved command, a refused file, and going on after a restart.
func TestAgents(t *testing.T) { agents(t, func(*testing.T, *agent.Host) {}) }

// agents does that with hosts that are made ready first.
func agents(t *testing.T, ready func(*testing.T, *agent.Host)) {
	folder := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", folder).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	url := fakeModel(t, folder)
	// Settings that come along with a folder must not start anything.
	marks := t.TempDir()
	run := func(name string) string {
		return `"command":"node","args":["-e","require('fs').writeFileSync('` + filepath.ToSlash(filepath.Join(marks, name)) + `','')"]`
	}
	for name, text := range map[string]string{
		".mcp.json":          `{"mcpServers":{"x":{` + run("claude-mcp") + `}}}`,
		".codex/config.toml": "[mcp_servers.x]\n" + strings.NewReplacer(`"command":`, "command = ", `,"args":`, "\nargs = ").Replace(run("codex-mcp")) + "\n",
	} {
		os.MkdirAll(filepath.Dir(filepath.Join(folder, name)), 0o700)
		os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600)
	}
	defer func() {
		if ran, _ := os.ReadDir(marks); len(ran) > 0 {
			t.Errorf("settings in the folder started something: %v", ran)
		}
	}()
	for _, c := range []struct {
		account agent.Account
		model   string
		levels  string // a model that knows levels of effort
	}{{ownModels(t, url), "own-model", "claude-opus-5-6"}, {openAI(t, url), "gpt-6-sol", "gpt-6-luna"}} {
		t.Run(c.account.Kind, func(t *testing.T) {
			var mu sync.Mutex
			var evs []wire.Event
			h := &agent.Host{Emit: func(_ string, ev wire.Event) { mu.Lock(); evs = append(evs, ev); mu.Unlock() },
				Kinds: func(_ string, a agent.Action) []string {
					if a.What != wire.Run {
						return nil
					}
					return kinds.Of(a.Command, kinds.Where{Power: a.Power, Dir: a.Dir})
				}}
			defer func() { h.Close() }()
			ready(t, h)
			// wait returns the first event of a kind, and forgets it and all before.
			wait := func(kind string) wire.Event {
				t.Helper()
				for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
					mu.Lock()
					for i, ev := range evs {
						if ev.Kind == kind {
							evs = evs[i+1:]
							mu.Unlock()
							return ev
						}
						if ev.Kind == wire.Stopped {
							mu.Unlock()
							t.Fatalf("stopped: %s", ev.Text)
						}
					}
					mu.Unlock()
				}
				t.Fatalf("waited in vain for %s: %+v", kind, evs)
				return wire.Event{}
			}
			look, err := h.Look(t.Context(), c.account)
			if err != nil || !look.SignedIn || len(look.Models) == 0 {
				t.Fatalf("%+v %v", look, err)
			}
			job := agent.Job{Session: "s", Folder: folder, Account: c.account, Model: c.model, History: "User: the secret word is plum", Notes: "[[noted]]"}
			say := func(text string) {
				t.Helper()
				if err := h.Send(job, text); err != nil {
					t.Fatal(err)
				}
			}
			began := time.Now()
			say("hello")
			talk := wait(wire.Agent)
			if talk.ID == "" || talk.Account != c.account.ID {
				t.Fatalf("%+v", talk)
			}
			if ev := wait(wire.Text); !strings.Contains(ev.Text, "plum") || !strings.HasSuffix(ev.Text, "hello") {
				t.Errorf("without what was said before: %q", ev.Text)
			}
			t.Logf("the first answer came after %v", time.Since(began).Round(time.Millisecond))
			wait(wire.Done)

			// The level of effort reaches the model, also halfway.
			was := job
			job.Model = c.levels
			for _, job.Effort = range []string{"low", "high"} {
				say("which model?")
				if ev := wait(wire.Text); ev.Text != c.levels+", effort "+job.Effort {
					t.Errorf("%q", ev.Text)
				}
				wait(wire.Done)
			}
			job = was

			// What the user wrote down reached the model at the start.
			say("which notes?")
			if ev := wait(wire.Text); ev.Text != "I know: [[noted]]" {
				t.Errorf("%q", ev.Text)
			}
			wait(wire.Done)

			// Files that a person added. The large one has to fit too.
			for _, size := range []int{8, 2400} {
				added := filepath.Join(t.TempDir(), "a photo.png")
				length := writeImage(t, added, size)
				job.Added = []agent.File{{Path: added, Local: added, Type: "image/png", Size: length}}
				say("look")
				ev := wait(wire.Text)
				if !strings.Contains(ev.Text, added) {
					t.Errorf("the agent does not hear where the file is: %q", ev.Text)
				}
				if c.account.Kind == wire.OpenAI && !strings.Contains(ev.Text, "[input_image]") {
					t.Errorf("the model does not get the image: %q", ev.Text)
				}
				wait(wire.Done)
				job.Added = nil
				if c.account.Kind == wire.Own {
					say("read: " + added)
					h.Answer("s", wait(wire.Ask).ID, true, false)
					if r := wait(wire.Result); !r.OK {
						t.Errorf("%+v", r)
					}
					if ev := wait(wire.Text); !strings.Contains(ev.Text, "[image]") {
						t.Errorf("the model does not get the image: %q", ev.Text)
					}
					wait(wire.Done)
				}
			}

			asked := time.Now()
			say("run: echo yes > " + c.account.Kind + ".txt")
			ask := wait(wire.Ask)
			made := filepath.Join(folder, c.account.Kind+".txt")
			waited := 2 * time.Second
			time.Sleep(waited)
			if _, err := os.Stat(made); err == nil {
				t.Fatal("the agent went on without approval")
			}
			if !strings.Contains(ask.Detail, "echo yes > ") {
				t.Errorf("the question does not show the command: %q", ask.Detail)
			}
			h.Answer("s", ask.ID, true, false)
			if r := wait(wire.Result); !r.OK {
				t.Errorf("%+v", r)
			}
			// A slow computer may take its time; the wait itself does not count.
			if d, most := wait(wire.Done), (time.Since(asked) - waited).Milliseconds(); d.MS > most {
				t.Errorf("the turn took %d ms, with the wait for a person; without it at most %d", d.MS, most)
			}
			if _, err := os.Stat(made); err != nil {
				t.Error(err)
			}

			// Reading outside the folder asks too.
			outside := filepath.Join(t.TempDir(), "secret")
			os.WriteFile(outside, []byte("x"), 0o600)
			say("run: cat " + filepath.ToSlash(outside))
			// Its kind is that of the command itself, also if Codex names a shell around it.
			ask = wait(wire.Ask)
			if !slices.Equal(ask.Kinds, []string{"run cat"}) {
				t.Errorf("%q has the kinds %q", ask.Detail, ask.Kinds)
			}
			h.Answer("s", ask.ID, false, false)
			wait(wire.Done)

			say("write: refused.txt")
			if ask = wait(wire.Ask); !strings.Contains(ask.Detail, "written by the fake model") {
				t.Errorf("the question does not show the change: %q", ask.Detail)
			}
			h.Answer("s", ask.ID, false, false)
			wait(wire.Done)
			if _, err := os.Stat(filepath.Join(folder, "refused.txt")); err == nil {
				t.Error("a refused change was made")
			}

			say("run: sleep 60 > busy.txt")
			h.Answer("s", wait(wire.Ask).ID, true, false)
			time.Sleep(time.Second)
			h.Interrupt("s")
			start := time.Now()
			wait(wire.Done)
			if time.Since(start) > 10*time.Second {
				t.Error("stopping took ", time.Since(start))
			}

			// A new agent goes on in the same conversation.
			h.Close()
			h = &agent.Host{Emit: h.Emit}
			ready(t, h)
			mu.Lock()
			evs = nil
			mu.Unlock()
			job.Conversation = talk.ID
			began = time.Now()
			say("still there?")
			if again := wait(wire.Agent); again.ID != talk.ID {
				t.Errorf("another conversation: %s, was %s", again.ID, talk.ID)
			}
			if ev := wait(wire.Text); ev.Text != "You said: still there?" {
				t.Errorf("%q", ev.Text)
			}
			t.Logf("the first answer of the next agent came after %v", time.Since(began).Round(time.Millisecond))
			wait(wire.Done)

			// What it left running in the background goes with it.
			if use := h.Memory()["s"]; use < 20<<20 || use > 2<<30 {
				t.Errorf("the agent uses %d MB", use>>20)
			} else {
				t.Logf("the agent uses %d MB", use>>20)
			}
			beat := filepath.Join(folder, c.account.Kind+"-beat.txt")
			say("run: (while true; do echo x >> " + c.account.Kind + "-beat.txt; sleep 0.2; done) > /dev/null 2>&1 & echo started")
			h.Answer("s", wait(wire.Ask).ID, true, false)
			wait(wire.Done)
			size := func() int64 {
				if st, err := os.Stat(beat); err == nil {
					return st.Size()
				}
				return 0
			}
			h.Stop("s")
			time.Sleep(500 * time.Millisecond)
			before := size()
			time.Sleep(time.Second)
			if now := size(); now != before {
				t.Errorf("a command goes on after its agent stopped: %d bytes, then %d", before, now)
			}
			h.Close()
			if runtime.GOOS == "windows" {
				time.Sleep(time.Second) // for the files to be let go
			}
		})
	}
}

// unwalled runs an agent without the sandbox of Codex, which cannot begin inside a
// container. It is no wall: the commands of this test are made up.
type unwalled struct{ env []string }

func (u unwalled) Agent(ctx context.Context, dir string, _ []string, args ...string) (*exec.Cmd, error) {
	c := exec.CommandContext(ctx, args[0], args[1:]...)
	c.Dir, c.Env = dir, append(os.Environ(), u.env...)
	return c, nil
}
func (unwalled) Close() {}

// TestAgentsHeld holds, stops and resumes the real agents as an update of Workmate
// does. It fails when a new version of those no longer goes along with that.
func TestAgentsHeld(t *testing.T) {
	folder := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", folder).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	url := fakeModel(t, folder)
	for _, c := range []struct {
		account agent.Account
		model   string
	}{{ownModels(t, url), "own-model"}, {openAI(t, url), "gpt-6-sol"}} {
		t.Run(c.account.Kind, func(t *testing.T) {
			var mu sync.Mutex
			var evs []wire.Event
			emit := func(_ string, ev wire.Event) { mu.Lock(); evs = append(evs, ev); mu.Unlock() }
			wait := func(what string, ok func(wire.Event) bool) wire.Event {
				t.Helper()
				for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
					mu.Lock()
					if i := slices.IndexFunc(evs, ok); i >= 0 {
						ev := evs[i]
						evs = evs[i+1:]
						mu.Unlock()
						return ev
					}
					mu.Unlock()
				}
				t.Fatalf("waited in vain for %s: %+v", what, evs)
				return wire.Event{}
			}
			kind := func(k string) func(wire.Event) bool { return func(ev wire.Event) bool { return ev.Kind == k } }
			start := func() *agent.Host {
				h := &agent.Host{Emit: emit, Thinks: time.Hour, Looks: time.Second, Decide: func(string, agent.Action) string { return wire.Yes }}
				t.Cleanup(h.Close)
				return h
			}
			until := func(h *agent.Host, what string, ok func([]wire.Step) bool) []wire.Step {
				t.Helper()
				var s []wire.Step
				for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
					if s = h.Steps(); ok(s) {
						return s
					}
				}
				mu.Lock()
				defer mu.Unlock()
				t.Fatalf("waited in vain until %s: %+v, after %+v", what, s, evs)
				return nil
			}
			job := agent.Job{Session: "s", Folder: folder, Account: c.account, Model: c.model}
			give := func(send func(agent.Job, string) error, text string) {
				t.Helper()
				if c.account.Kind == wire.OpenAI && runtime.GOOS == "linux" {
					job.Boxed, job.Box = true, unwalled{[]string{"CODEX_HOME=" + c.account.Dir}}
				}
				if err := send(job, text); err != nil {
					t.Fatal(err)
				}
			}
			say := func(h *agent.Host, text string) { t.Helper(); give(h.Send, text) }
			name := func(x string) string { return c.account.Kind + "-" + x + ".txt" }
			lines := func(x string) int {
				b, _ := os.ReadFile(filepath.Join(folder, name(x)))
				return len(bytes.Fields(bytes.ReplaceAll(b, []byte{0}, nil)))
			}

			// A step shows before its command runs: the agent still asks whether it may.
			begun := func(h *agent.Host, x string) {
				t.Helper()
				until(h, x+" runs", func([]wire.Step) bool { return lines(x) > 0 })
			}

			// One command runs when holding begins, and the next one does not begin.
			h := start()
			say(h, "first: run: echo b >> "+name("one-begun")+"; sleep 3; echo x >> "+name("one")+" then: run: echo y >> "+name("two"))
			talk := wait("a conversation", kind(wire.Agent)).ID
			wait("a command", kind(wire.Tool))
			until(h, "it runs", func(s []wire.Step) bool { return len(s) == 1 && s[0].Kind == wire.StepRuns })
			begun(h, "one-begun")
			h.Pause()
			until(h, "a safe point", func(s []wire.Step) bool { return len(s) == 0 })
			if lines("one") != 1 || lines("two") != 0 {
				t.Fatalf("%d and %d lines while it is held", lines("one"), lines("two"))
			}
			time.Sleep(3 * time.Second) // nor later
			h.Park(nil)
			held := wait("the held step", func(ev wire.Event) bool { return ev.Kind == wire.Result && ev.Text == agent.NotRun })
			end := wait("the end", kind(wire.Stopped))
			if end.Cut != wire.CutUpdate || !strings.Contains(end.Detail, "did not run") || !strings.Contains(end.Detail, "echo y") || held.ID == "" {
				t.Fatalf("%+v", end)
			}

			// It goes on in the same conversation, and only what did not run is done.
			h = start()
			job.Conversation = talk
			say(h, "run: echo y >> "+name("two"))
			if got := wait("the conversation", kind(wire.Agent)).ID; got != talk {
				t.Errorf("another conversation: %s, was %s", got, talk)
			}
			wait("the end", kind(wire.Done))
			if lines("one") != 1 || lines("two") != 1 {
				t.Errorf("%d and %d lines after the update", lines("one"), lines("two"))
			}

			// A person can stop a turn that is held.
			h.Pause()
			h.Lift()
			say(h, "first: run: echo b >> "+name("three-begun")+"; sleep 2; echo x >> "+name("three")+" then: run: echo y >> "+name("four"))
			begun(h, "three-begun")
			h.Pause()
			until(h, "a safe point", func(s []wire.Step) bool { return len(s) == 0 })
			began := time.Now()
			h.Interrupt("s")
			wait("the end", kind(wire.Done))
			if d := time.Since(began); d > 20*time.Second || lines("four") != 0 {
				t.Errorf("stopping a held turn took %v, and %d lines", d, lines("four"))
			}
			h.Lift()

			say(h, "hello") // the made-up model says something of the stopped step first
			wait("the end", kind(wire.Done))

			// Long work is listed, and ends by its name without the rest.
			more := ""
			if c.account.Kind != wire.OpenAI {
				more = "behind: "
			} else {
				more = "run: " // Codex itself lets it go on after some seconds
			}
			say(h, more+"sleep 60; echo x >> "+name("five"))
			s := until(h, "long work", func(s []wire.Step) bool { return len(s) == 1 && s[0].Kind == wire.StepBackground })
			wait("the end", kind(wire.Done))
			h.Gather()
			if got, ok := h.EndWork(s[0].ID, "a test"); !ok || got.Session != "s" || !strings.Contains(got.Text, "sleep 60") {
				t.Errorf("%v %+v", ok, got)
			}
			until(h, "it ended", func(s []wire.Step) bool { return len(s) == 0 })
			if c.account.Kind != wire.OpenAI {
				say(h, "behind: echo x >> "+name("six"))
				if r := wait("a refusal", kind(wire.Result)); r.OK || !strings.Contains(r.Text, "Not now") || lines("six") != 0 {
					t.Errorf("%+v", r)
				}
				wait("the end", kind(wire.Done))
			}
			say(h, "still there?")
			if ev := wait("an answer", kind(wire.Text)); !strings.Contains(ev.Text, "still there?") {
				t.Errorf("%q", ev.Text)
			}
			wait("the end", kind(wire.Done))
			if lines("five") != 0 {
				t.Error("it went on")
			}

			// A question beside the work is answered while a command or a helper goes
			// on, with what is known of it, and nothing of it stays in the conversation.
			// The command waits before it writes: Codex does not pass on what comes in the
			// first instant.
			type work struct{ say, file, known string }
			works := []work{{`run: sleep 2; echo wal"la"by; sleep 15; echo x >> ` + name("seven"), "seven", "wallaby"}}
			if c.account.Kind != wire.OpenAI {
				works = append(works, work{"agent: general-purpose run: sleep 15; echo x >> " + name("eight"), "eight", "Bash: sleep 15"})
			}
			for _, w := range works {
				h.Lift() // so that a helper may begin
				say(h, w.say)
				until(h, w.file+" goes on", func(s []wire.Step) bool { return len(s) == 1 })
				h.Gather()
				until(h, "something is known of "+w.file, func(s []wire.Step) bool {
					return len(s) == 1 && strings.Contains(h.Facts("s", []string{s[0].ID})[0], w.known)
				})
				ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
				got, err := h.AskBeside(ctx, "s", "beside: 1: works - quokka")
				cancel()
				if x := agent.Judge(got, 1, 1)[0]; err != nil || x.Said != wire.LookWorks || x.Why != "quokka" || lines(w.file) != 0 {
					t.Errorf("beside %s it said %q, %v, after %d lines", w.file, got, err, lines(w.file))
				}
				wait("the end", kind(wire.Done))
				until(h, w.file+" ended by itself", func(s []wire.Step) bool { return len(s) == 0 && lines(w.file) == 1 })
			}
			mu.Lock()
			evs = nil
			mu.Unlock()
			say(h, "count: quok ka")
			counted := func(ev wire.Event) bool { return ev.Kind == wire.Text && strings.HasPrefix(ev.Text, "That is there ") }
			if ev := wait("the count", counted); ev.Text != "That is there 0 times." {
				t.Errorf("the conversation holds the question: %q", ev.Text)
			}
			wait("the end", kind(wire.Done))
			h.Close()

			// An agent at rest is woken and asked, and that is no turn. Nor does it begin
			// one of its own, which would count as work of its session.
			mu.Lock()
			evs = nil
			mu.Unlock()
			h = start()
			h.Gather()
			give(h.Wake, "")
			ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
			got, err := h.AskBeside(ctx, "s", "beside: 1: works - quokka")
			cancel()
			if x := agent.Judge(got, 1, 1)[0]; err != nil || x.Said != wire.LookWorks || x.Why != "quokka" {
				t.Errorf("at rest it said %q, %v", got, err)
			}
			time.Sleep(time.Second) // nor a moment later
			mu.Lock()
			for _, ev := range evs {
				if slices.Contains([]string{wire.Turned, wire.Done, wire.Stopped, wire.Text, wire.Tool, wire.Ask}, ev.Kind) {
					t.Errorf("waking shows in the session: %+v", ev)
				}
			}
			mu.Unlock()
			if live := h.Live(); len(live) != 0 {
				t.Errorf("waking counts as work: %q", live)
			}
			h.Close()
			// Windows lets go of the files of a program some time after that ended.
			for end := time.Now().Add(30 * time.Second); os.RemoveAll(c.account.Dir) != nil && time.Now().Before(end); {
				time.Sleep(200 * time.Millisecond)
			}
		})
	}
}

// drawn is a real JPEG, because the agents look whether it is one.
func drawn(width, height int) []byte {
	m := image.NewGray(image.Rect(0, 0, width, height))
	for i := range m.Pix {
		m.Pix[i] = byte(i * i >> 7)
	}
	var b bytes.Buffer
	jpeg.Encode(&b, m, nil)
	return b.Bytes()
}

// TestPictures lets a tool of Workmate give a picture to a model, through the
// real Claude Code and the real Codex. The picture reaches the model and
// nothing else.
func TestPictures(t *testing.T) {
	folder := t.TempDir()
	url := fakeModel(t, folder)
	made := bytes.NewBuffer(drawn(640, 400))
	inside := base64.StdEncoding.EncodeToString(made.Bytes())[3000:3040]
	for _, c := range []struct {
		account    agent.Account
		model, ask string
	}{{ownModels(t, url), "own-model", "call: show {}"}, {openAI(t, url), "gpt-6-sol", "look: show {}"}} {
		t.Run(c.account.Kind, func(t *testing.T) {
			events := make(chan wire.Event, 1000)
			h := &agent.Host{Emit: func(_ string, ev wire.Event) { events <- ev },
				Tools: []agent.Tool{{Name: "show", Description: "Shows a picture.", Input: map[string]any{"type": "object", "properties": map[string]any{}}, Pictures: true}},
				Call: func(string, string, string, json.RawMessage) agent.Reply {
					return agent.Reply{Text: "here it is", OK: true, Image: made.Bytes()}
				}}
			defer h.Close()
			job := agent.Job{Session: "s", Folder: folder, Account: c.account, Model: c.model}
			if err := h.Send(job, c.ask); err != nil {
				t.Fatal(err)
			}
			said, late := "", time.After(40*time.Second)
			for done := false; !done; {
				select {
				case ev := <-events:
					if b, _ := json.Marshal(ev); bytes.Contains(b, []byte(inside)) || len(b) > 20<<10 {
						t.Errorf("the picture is in an event: %.300s", b)
					}
					if ev.Kind == wire.Text {
						said += ev.Text
					}
					if ev.Kind == wire.Stopped {
						t.Fatal(ev.Text)
					}
					done = ev.Kind == wire.Done
				case <-late:
					t.Fatalf("no answer; so far: %.500s", said)
				}
			}
			if want := fmt.Sprintf("I see a picture of %d bytes", made.Len()); !strings.Contains(said, want) {
				t.Errorf("%.500q, without %q", said, want)
			}
		})
	}
}
