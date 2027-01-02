//go:build check

// Package check is the quick check from the plan. It starts the real server in
// its container, a real app with the real Claude Code, and a phone, on a
// made-up network and with a fake model. It needs Docker and Claude Code, but
// no account and no tokens:
//
//	go test -tags check -v ./check
package check

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/madeup"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/wire"
	"tailscale.com/tsnet"
	"tailscale.com/types/logger"
)

type world struct {
	t       *testing.T
	control string
	model   string
	folder  string
	appDir  string
	phone   *http.Client
	core    *app.App
	host    *agent.Host
	window  http.Handler
	stopApp func()
	github  *github.Client
	checks  atomic.Value // how the made-up GitHub says that checks are doing
	unhappy atomic.Value // the branch on which its reviewer asks for changes
	merged  atomic.Value // what it was asked to merge
	merges  atomic.Int32 // how often
	deaf    atomic.Bool  // the server does not hear that a folder has its new name
	web     string       // its repositories, each in a folder
}

func (w *world) compose(stdin string, args ...string) string {
	w.t.Helper()
	c := exec.Command("docker", append([]string{"compose", "-f", "../compose.yaml", "-f", "compose.yaml"}, args...)...)
	c.Env = append(os.Environ(), "CHECK_CONTROL_URL="+w.control)
	c.Stdin = strings.NewReader(stdin)
	out, err := c.CombinedOutput()
	if err != nil {
		w.t.Fatalf("docker compose %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (w *world) node(name, dir string) *tsnet.Server {
	madeup.Listens(w.t)
	n := &tsnet.Server{Hostname: name, Dir: dir, ControlURL: w.control, AuthKey: "check", Logf: logger.Discard, UserLogf: logger.Discard}
	w.t.Cleanup(func() { n.Close() })
	ctx, cancel := context.WithTimeout(w.t.Context(), 30*time.Second)
	defer cancel()
	if _, err := n.Up(ctx); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func start(t *testing.T) *world {
	madeup.Listens(t)
	// The made-up network listens where containers can reach this computer.
	out, err := exec.Command("docker", "network", "inspect", "bridge", "-f", "{{(index .IPAM.Config 0).Gateway}}").Output()
	if err != nil {
		t.Fatal("Docker does not answer: ", err)
	}
	ip := strings.TrimSpace(string(out))
	control := madeup.Network(t, ip, false)

	w := &world{t: t, control: control.HTTPTestServer.URL, folder: t.TempDir(), appDir: t.TempDir()}
	w.compose("", "down", "-v")
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(w.compose("", "logs", "--tail", "50"))
		}
		w.compose("", "down", "-v")
	})
	w.compose("", "up", "--build", "-d")
	if p := strings.TrimSpace(w.compose("", "ps", "--format", "{{.Publishers}}")); p != "[]" && p != "" {
		t.Errorf("the container publishes ports: %s", p)
	}

	w.model = fakeModel(t, w.folder)
	w.github = w.fakeGitHub()
	return w
}

// startApp runs the app as it is, without its window. With unlinked it already
// tells its news, but the server only knows that it is on once that is closed.
func (w *world) startApp(unlinked ...<-chan struct{}) {
	n := w.node("workmate-laptop", filepath.Join(w.appDir, "network"))
	client := n.HTTPClient()
	network := client.Transport
	client.Transport = roundTripper(func(r *http.Request) (*http.Response, error) {
		for _, c := range unlinked {
			if r.URL.Path == "/api/app/link" {
				select {
				case <-c:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			}
		}
		if r.URL.Path == "/api/app/move" && w.deaf.Load() {
			b, _ := io.ReadAll(r.Body)
			if r.Body = io.NopCloser(bytes.NewReader(b)); bytes.Contains(b, []byte(`"do":"done"`)) {
				return nil, errors.New("the server does not hear this")
			}
		}
		return network.RoundTrip(r)
	})
	home := filepath.Join(w.appDir, "home")
	os.MkdirAll(home, 0o700)
	w.host = &agent.Host{Env: []string{"HOME=" + home, "USERPROFILE=" + home, "CLAUDE_CONFIG_DIR=" + home, "ANTHROPIC_BASE_URL=" + w.model,
		"ANTHROPIC_API_KEY=check", "ANTHROPIC_AUTH_TOKEN=", "CLAUDE_CODE_OAUTH_TOKEN=", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1"}}
	core, err := app.Open(app.Options{Dir: w.appDir, Version: "check", Client: client, Agent: w.host, GitHub: w.github,
		// This starts more agents in half a minute than a small computer has
		// room for. Waiting for memory has a test of its own.
		Memory: func() (memory.Room, error) { return memory.Room{Total: 64 << 30, Free: 48 << 30}, nil }})
	if err != nil {
		w.t.Fatal(err)
	}
	w.core = core
	w.window = core.Window(app.Desktop{LoginURL: func() string { return "" }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { core.Run(ctx); close(done) }()
	w.stopApp = func() { cancel(); <-done; n.Close() }
	w.t.Cleanup(func() { w.stopApp() })
}

// letIn lets an account work in the folder, directly on this computer. It asks
// before each change.
func (w *world) letIn(account string) {
	w.t.Helper()
	list := []wire.Change{{What: wire.Direct, To: wire.Yes}, {What: wire.Sandbox, To: wire.No}, {Account: account, What: wire.Who, To: wire.Yes}, {Account: account, What: wire.Write, To: wire.Asks}}
	for i := range list {
		list[i].Folder = w.folder
	}
	if err := w.core.Change("check", true, true, list...); err != nil {
		w.t.Fatal(err)
	}
	w.until("the phone sees who may work in the folder", func() bool {
		if w.core.LinkState() != app.Linked {
			return true // it will tell when it connects
		}
		for _, c := range w.state().Computers {
			for _, f := range c.Rights {
				if _, in := f.Who[account]; in && f.Direct {
					return true
				}
			}
		}
		return false
	})
}

func do(c *http.Client, method, path string, body, out any) (int, string) {
	b, _ := json.Marshal(body)
	r, _ := http.NewRequest(method, "http://workmate"+path, bytes.NewReader(b))
	r.Header.Set("X-Workmate", "1")
	resp, err := c.Do(r)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	text, _ := io.ReadAll(resp.Body)
	if out != nil {
		json.Unmarshal(text, out)
	}
	return resp.StatusCode, strings.TrimSpace(string(text))
}

// say sends a message to a session, which must take it.
func (w *world) say(id, text string) {
	w.t.Helper()
	if code, why := do(w.phone, "POST", "/api/sessions/"+id+"/messages", map[string]string{"text": text}, nil); code != 204 {
		w.t.Fatalf("the message %q is refused: %d %s%s", text, code, why, w.about(id))
	}
}

// until waits for something. If that does not come, about tells more.
func (w *world) until(what string, ok func() bool, about ...func() string) {
	w.t.Helper()
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	for _, f := range about {
		what += f()
	}
	w.t.Fatalf("waited in vain: %s", what)
}

// about tells how a session is and what happened last in it, for the log of a
// failure. That log is public, so it holds no messages, commands or results:
// only the kinds of steps, and why something stopped.
func (w *world) about(id string) string {
	st, b := w.state(), &strings.Builder{}
	for _, c := range st.Computers {
		fmt.Fprintf(b, "\n  computer: online=%v", c.Online)
	}
	for _, s := range st.Sessions {
		if s.ID == id {
			fmt.Fprintf(b, "\n  session: %s queued=%v cut=%v, last step %d", s.State, s.Queued, s.Cut, s.Last)
		}
	}
	evs := w.events(id)
	for _, ev := range evs[max(0, len(evs)-15):] {
		fmt.Fprintf(b, "\n  %d %s %s %s ok=%v", ev.Seq, time.UnixMilli(ev.At).UTC().Format("15:04:05.000"), ev.Kind, ev.Tool, ev.OK)
		if ev.Kind == wire.Stopped {
			fmt.Fprintf(b, " %.200q", ev.Text)
		}
	}
	return fmt.Sprintf("%s\n  now %s", b, time.Now().UTC().Format("15:04:05.000"))
}

func (w *world) events(id string) []wire.Event {
	var r struct{ Events []wire.Event }
	do(w.phone, "GET", "/api/sessions/"+id+"/events", nil, &r)
	return r.Events
}

// state reads the first message of the live connection.
func (w *world) state() (st wire.State) {
	ctx, cancel := context.WithTimeout(w.t.Context(), 5*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", "http://workmate/api/live", nil)
	resp, err := w.phone.Do(r)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			json.Unmarshal([]byte(v), &st)
			return
		}
	}
	return
}

func (w *world) waitEvent(id, kind string, n int) wire.Event {
	w.t.Helper()
	var found wire.Event
	w.until(fmt.Sprintf("%s number %d", kind, n), func() bool {
		i := 0
		for _, ev := range w.events(id) {
			if ev.Kind == kind {
				if i++; i == n {
					found = ev
					return true
				}
			}
		}
		return false
	}, func() string { return w.about(id) })
	return found
}

func TestQuickCheck(t *testing.T) {
	w := start(t)
	phone := w.node("phone", t.TempDir())
	w.phone = phone.HTTPClient()
	w.phone.Timeout = 10 * time.Second

	step := func(s string) { t.Logf("✓ %s", s) }

	w.until("the page", func() bool { code, _ := do(w.phone, "GET", "/", nil, nil); return code == 200 })
	step("the page opens on the phone, through a container without a published port")

	if code, _ := do(w.phone, "GET", "/api/live", nil, nil); code != 403 {
		t.Fatalf("a phone that nobody approved gets %d", code)
	}
	if out := w.compose("y\n", "exec", "-T", "server", "workmate-server", "approve"); !strings.Contains(out, "Linked.") {
		t.Fatal(out)
	}
	step("a phone sees nothing until it is approved on the server")

	w.startApp()
	if err := w.core.SetRoot(w.folder); err != nil {
		t.Fatal(err)
	}
	w.letIn("default")
	w.until("the app waits", func() bool { return w.core.LinkState() == app.Waiting })
	for _, d := range w.state().Devices {
		if d.Waiting {
			do(w.phone, "POST", "/api/devices/"+d.ID+"/approve", nil, nil)
		}
	}
	var computer wire.Computer
	w.until("the computer is on", func() bool {
		for _, c := range w.state().Computers {
			computer = c
		}
		return computer.Online && len(computer.Folders) == 1 && len(computer.Accounts) == 1 && computer.Accounts[0].SignedIn && len(computer.Accounts[0].Models) > 0
	})
	step("the app is linked from the phone, and shows its folder")

	var made struct{ ID string }
	if code, text := do(w.phone, "POST", "/api/sessions", map[string]string{"computer": computer.ID, "folder": w.folder, "account": computer.Accounts[0].ID, "model": computer.Accounts[0].Models[0].ID, "text": "hello from the phone"}, &made); code != 200 {
		t.Fatal(code, text)
	}
	id := made.ID
	if ev := w.waitEvent(id, wire.Text, 1); ev.Text != "You said: hello from the phone" {
		t.Fatalf("%+v", ev)
	}
	w.waitEvent(id, wire.Done, 1)
	step("a message from the phone gets an answer")

	proof := filepath.Join(w.folder, "proof.txt")
	w.say(id, "run: echo yes > proof.txt")
	ask := w.waitEvent(id, wire.Ask, 1)
	if !strings.Contains(ask.Detail, "echo yes > proof.txt") {
		t.Fatalf("the question does not show the command: %+v", ask)
	}
	agentCannotApprove(t, w, id, ask.ID)
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(proof); err == nil {
		t.Fatal("the agent went on without approval")
	}
	step("the agent waits, and cannot approve its own request")

	w.compose("", "restart", "server")
	w.until("the server is back", func() bool { return len(w.events(id)) > 0 })
	w.until("the computer is back", func() bool { c := w.state().Computers; return len(c) == 1 && c[0].Online })
	if s := w.state().Sessions; len(s) != 1 || s[0].State != wire.Asking {
		t.Fatalf("after a restart of the server: %+v", s)
	}
	step("the open question outlives a restart of the container")

	if code, text := do(w.phone, "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask.ID, "ok": true}, nil); code != 204 {
		t.Fatal(code, text)
	}
	w.waitEvent(id, wire.Done, 2)
	if b, _ := os.ReadFile(proof); strings.TrimSpace(string(b)) != "yes" {
		t.Fatalf("proof.txt holds %q", b)
	}
	step("after approval on the phone the agent goes on")

	w.say(id, "write: refused.txt")
	ask = w.waitEvent(id, wire.Ask, 2)
	do(w.phone, "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask.ID, "ok": false}, nil)
	w.waitEvent(id, wire.Done, 3)
	if _, err := os.Stat(filepath.Join(w.folder, "refused.txt")); err == nil {
		t.Fatal("a refused action was carried out")
	}
	step("a refused action does not happen")

	// Cut the app off in the middle of a turn.
	w.say(id, "run: echo no > late.txt")
	ask = w.waitEvent(id, wire.Ask, 3)
	w.stopApp()
	w.until("the computer is off", func() bool { return !w.state().Computers[0].Online })
	if code, text := do(w.phone, "POST", "/api/sessions/"+id+"/messages", map[string]string{"text": "anyone?"}, nil); code != 409 || text != "this computer is not reachable" {
		t.Fatal(code, text)
	}
	step("a message to a computer that is off is answered at once")

	w.startApp()
	w.waitEvent(id, wire.Stopped, 1)
	w.until("the computer is on again", func() bool { return w.state().Computers[0].Online })
	w.say(id, "still there?")
	w.until("an answer after the restart", func() bool {
		evs := w.events(id)
		return evs[len(evs)-1].Kind == wire.Done
	})
	if _, err := os.Stat(filepath.Join(w.folder, "late.txt")); err == nil {
		t.Fatal("an action without approval was carried out after a restart")
	}
	conversations := map[string]bool{}
	raw := w.compose("", "cp", "server:/data/sessions/.", w.appDir+"/copy")
	_ = raw
	data, _ := os.ReadFile(filepath.Join(w.appDir, "copy", id+".jsonl"))
	for _, l := range strings.Split(string(data), "\n") {
		var ev wire.Event
		if json.Unmarshal([]byte(l), &ev) == nil && ev.Kind == wire.Agent {
			conversations[ev.ID] = true
		}
	}
	if len(conversations) != 1 {
		t.Fatalf("the conversation did not go on: %v", conversations)
	}
	step("after a restart of the app the session goes on in the same conversation")

	w.secondAccount(computer.ID)
	step("a session keeps to its account, and goes to another model halfway")

	w.ownCopies(computer)
	step("two sessions in one folder do not touch each other's files, and show their pull requests; deleting one keeps work that is nowhere else")

	w.supervisesWithoutNotes(computer)
	step("in a folder without instructions, skills or memory a coordinator and a lead give out work, and each hears once what came out")

	w.notes(computer)
	step("a session proposes a memory; after approval on the phone a new session knows it, and an open one hears of it")

	w.supervises(computer)
	step("a coordinator starts a session and hears what came out; it merges a pull request only after approval, also by itself once its checks are green; an ordinary session can do neither")

	stats, _ := exec.Command("docker", "stats", "--no-stream", "--format", "{{.MemUsage}}", "workmate-check-server-1").Output()
	t.Logf("server memory: %s", strings.TrimSpace(string(stats)))
	w.page(id, phone)
}

// notes lets a session propose something to remember.
func (w *world) notes(computer wire.Computer) {
	w.t.Helper()
	begin := func(text string) string {
		var made struct{ ID string }
		q := map[string]string{"computer": computer.ID, "folder": w.folder, "account": computer.Accounts[0].ID, "model": computer.Accounts[0].Models[0].ID, "text": text}
		if code, text := do(w.phone, "POST", "/api/sessions", q, &made); code != 200 {
			w.t.Fatal(code, text)
		}
		return made.ID
	}
	list := func() []wire.Note {
		var r struct{ Notes []wire.Note }
		do(w.phone, "GET", "/api/notes", nil, &r)
		return r.Notes
	}
	id := begin(`call: propose_note {"kind":"memory","name":"colour","about":"[[the colour of the shop]]","text":"it is blue","reason":"You said so."}`)
	ask := w.waitEvent(id, wire.Ask, 1)
	if !strings.Contains(ask.Detail, "+ it is blue") || !strings.Contains(ask.Detail, "You said so.") {
		w.t.Errorf("the question does not show the text: %+v", ask)
	}
	if n := list(); len(n) != 0 {
		w.t.Fatalf("kept without approval: %+v", n)
	}
	do(w.phone, "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask.ID, "ok": true}, nil)
	w.waitEvent(id, wire.Done, 1)
	if n := list(); len(n) != 1 || n[0].Session != id || n[0].Text != "it is blue" {
		w.t.Fatalf("%+v", n)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if b, _ := os.ReadFile(filepath.Join(w.folder, ".workmate", "memory", "colour.md")); strings.Contains(string(b), "it is blue") {
			break
		} else if time.Now().After(end) {
			w.t.Fatal("what was approved is not in the folder")
		}
	}
	other := begin("which notes?")
	w.waitEvent(other, wire.Done, 1)
	if ev := w.waitEvent(other, wire.Text, 1); ev.Text != "I know: [[the colour of the shop]]" {
		w.t.Errorf("%q", ev.Text)
	}
	if code, text := do(w.phone, "POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.Skill, Name: "greet", About: "to greet", Text: "say hello first", Models: []string{"own-model"}}}, nil); code != 200 {
		w.t.Fatal(code, text)
	}
	if code, text := do(w.phone, "POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.Instructions, Text: "be [[brief]]"}}, nil); code != 200 {
		w.t.Fatal(code, text)
	}
	w.say(other, "and now?")
	w.waitEvent(other, wire.Done, 2)
	if ev := w.waitEvent(other, wire.Text, 2); !strings.Contains(ev.Text, "be [[brief]]") || strings.Contains(ev.Text, "greet") || !strings.HasSuffix(ev.Text, "and now?") {
		w.t.Errorf("halfway it hears %q", ev.Text)
	}
	w.say(other, "/greet me")
	if ev := w.waitEvent(other, wire.Stopped, 1); !strings.Contains(ev.Text, "only for own-model") {
		w.t.Errorf("%q", ev.Text)
	}
}

// secondAccount adds an account and works with it.
func (w *world) secondAccount(computer string) {
	dir := w.t.TempDir()
	account, err := w.core.AddAccount(w.t.Context(), agent.Account{Name: "Seat 2", Kind: wire.Claude, Dir: dir})
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.core.AddAccount(w.t.Context(), agent.Account{Name: "Seat 2", Kind: wire.Claude}); err == nil {
		w.t.Error("the same name was added twice")
	}
	w.until("the phone sees the second account", func() bool {
		c := w.state().Computers
		return len(c) == 1 && c[0].Online && len(c[0].Accounts) == 2 && c[0].Accounts[1].SignedIn && len(c[0].Accounts[1].Models) > 0
	})
	model := w.state().Computers[0].Accounts[1].Models[0].ID
	var early struct{ ID string }
	if code, text := do(w.phone, "POST", "/api/sessions", map[string]string{"computer": computer, "folder": w.folder, "account": account, "model": model, "text": "not yet"}, &early); code != 200 {
		w.t.Fatal(code, text)
	}
	asks := w.waitEvent(early.ID, wire.Ask, 1)
	if !strings.Contains(asks.Text, "Seat 2") || !strings.Contains(asks.Detail, w.folder) {
		w.t.Errorf("the question does not show who and where: %+v", asks)
	}
	do(w.phone, "POST", "/api/sessions/"+early.ID+"/answer", map[string]any{"id": asks.ID, "ok": false}, nil)
	w.waitEvent(early.ID, wire.Stopped, 1)
	w.until("the session is deleted", func() bool {
		code, _ := do(w.phone, "DELETE", "/api/sessions/"+early.ID, nil, nil)
		return code == 204
	})
	w.letIn(account)
	q := map[string]string{"computer": computer, "folder": w.folder, "account": "made-up", "model": model, "text": "hello from seat 2"}
	if code, _ := do(w.phone, "POST", "/api/sessions", q, nil); code != 400 {
		w.t.Errorf("an unknown account gets %d", code)
	}
	var made struct{ ID string }
	q["account"] = account
	if code, text := do(w.phone, "POST", "/api/sessions", q, &made); code != 200 {
		w.t.Fatal(code, text)
	}
	w.waitEvent(made.ID, wire.Done, 1)
	found := func(dir string) (n int) {
		all, _ := filepath.Glob(filepath.Join(dir, "projects", "*", "*.jsonl"))
		return len(all)
	}
	if a, b := found(dir), found(filepath.Join(w.appDir, "home")); a != 1 || b != 1 {
		w.t.Errorf("conversations: %d with the second account, %d with the first", a, b)
	}

	// Halfway the same session goes to an own model, and back.
	own, err := w.core.AddAccount(w.t.Context(), agent.Account{Name: "My server", Kind: wire.Own, URL: w.model})
	if err != nil {
		w.t.Fatal(err)
	}
	w.until("the phone sees the own models", func() bool {
		c := w.state().Computers
		return len(c) == 1 && c[0].Online && len(c[0].Accounts) == 3 && len(c[0].Accounts[2].Models) == 1
	})
	w.letIn(own)
	say := func(account, model string, share bool, want int) {
		w.t.Helper()
		q := map[string]any{"text": "now with " + model, "account": account, "model": model, "share": share}
		if code, text := do(w.phone, "POST", "/api/sessions/"+made.ID+"/messages", q, nil); code != want {
			w.t.Fatal(code, text)
		}
	}
	say(own, "own-model", false, 204)
	w.waitEvent(made.ID, wire.Done, 2)
	if ev := w.waitEvent(made.ID, wire.Text, 2); !strings.Contains(ev.Text, "hello from seat 2") || !strings.HasSuffix(ev.Text, "now with own-model") {
		w.t.Errorf("the own model did not get what was said before: %q", ev.Text)
	}
	say(account, "opus", false, 409) // an own model is private
	say(account, "opus", true, 204)
	w.waitEvent(made.ID, wire.Done, 3)
	if ev := w.waitEvent(made.ID, wire.Text, 3); !strings.Contains(ev.Text, "now with own-model") {
		w.t.Errorf("the other model did not get what was said before: %q", ev.Text)
	}
	say(account, "haiku", false, 204)
	w.waitEvent(made.ID, wire.Done, 4)
	if ev := w.waitEvent(made.ID, wire.Text, 4); ev.Text != "You said: now with haiku" {
		w.t.Errorf("another model of the same account: %q", ev.Text)
	}
}

// fakeGitHub knows one pull request for each branch that is asked for.
func (w *world) fakeGitHub() *github.Client {
	w.unhappy.Store("")
	w.checks.Store("PENDING")
	w.merged.Store("")
	s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/someone/thing/pulls/7" {
			io.WriteString(rw, `{"title":"Work","state":"open","head":{"ref":"work","sha":"abc"},"base":{"ref":"main","sha":"def"}}`)
			return
		}
		if r.URL.Path == "/repos/someone/thing/pulls/7/merge" && r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			w.merged.Store(string(b))
			w.merges.Add(1)
			io.WriteString(rw, `{"merged":true}`)
			return
		}
		if w.keeps(rw, r) {
			return
		}
		if r.Method != http.MethodPost { // only questions, so it does not pass for the window of the app
			http.NotFound(rw, r)
			return
		}
		var q struct{ Variables map[string]any }
		json.NewDecoder(r.Body).Decode(&q)
		data := map[string]any{}
		for i := 0; q.Variables[fmt.Sprint("o", i)] != nil; i++ {
			if number := q.Variables[fmt.Sprint("k", i)]; number != nil { // without a rule that asks for a review
				data[fmt.Sprint("r", i)] = map[string]any{"pullRequest": map[string]any{"number": number, "title": "Work", "state": "OPEN", "mergeable": "MERGEABLE",
					"commits":    map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"oid": "abc", "statusCheckRollup": map[string]any{"state": w.checks.Load()}}}}},
					"repository": map[string]any{"nameWithOwner": "someone/thing"}}}
				continue
			}
			review := "REVIEW_REQUIRED"
			if q.Variables[fmt.Sprint("b", i)] == w.unhappy.Load() {
				review = "CHANGES_REQUESTED"
			}
			data[fmt.Sprint("r", i)] = map[string]any{"pullRequests": map[string]any{"nodes": []any{map[string]any{
				"number": 7, "title": "Work of " + fmt.Sprint(q.Variables[fmt.Sprint("b", i)]), "state": "OPEN", "reviewDecision": review,
				"commits":    map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": map[string]any{"state": w.checks.Load()}}}}},
				"repository": map[string]any{"nameWithOwner": "someone/thing"}, "headRepositoryOwner": map[string]any{"login": "someone"}}}}}
		}
		json.NewEncoder(rw).Encode(map[string]any{"data": data})
	}))
	w.t.Cleanup(s.Close)
	w.web = w.t.TempDir()
	address := "file://" + filepath.ToSlash(w.web)
	if filepath.Separator == '\\' {
		address = "file:///" + filepath.ToSlash(w.web)
	}
	return &github.Client{URL: s.URL, Web: address, Token: func(context.Context) (string, error) { return "made-up", nil }}
}

// keeps answers for the repositories of the made-up GitHub, and makes a new one. What
// has the name of one with .wait beside it is told only once that file is gone, so that a
// test can do something while it is on its way.
func (w *world) keeps(rw http.ResponseWriter, r *http.Request) bool {
	is := func(name string) map[string]any {
		return map[string]any{"full_name": name, "private": true, "size": 3, "pushed_at": "2026-12-01T10:00:00Z", "permissions": map[string]bool{"push": true}}
	}
	say := func(code int, x any) bool {
		rw.WriteHeader(code)
		json.NewEncoder(rw).Encode(x)
		return true
	}
	switch what := r.Method + " " + r.URL.Path; {
	case what == "GET /user":
		return say(200, map[string]string{"login": "someone"})
	case what == "GET /user/orgs":
		return say(200, []string{})
	case what == "GET /user/repos":
		list := []map[string]any{}
		all, _ := filepath.Glob(filepath.Join(w.web, "someone", "*.git"))
		for _, x := range all {
			list = append(list, is("someone/"+strings.TrimSuffix(filepath.Base(x), ".git")))
		}
		return say(200, list)
	case what == "POST /user/repos":
		var q struct{ Name string }
		json.NewDecoder(r.Body).Decode(&q)
		if err := exec.Command("git", "init", "-q", "--bare", "-b", "main", filepath.Join(w.web, "someone", filepath.Base(q.Name)+".git")).Run(); err != nil {
			return say(500, map[string]string{"message": "no"})
		}
		return say(201, is("someone/"+q.Name))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/"):
		name := strings.TrimPrefix(r.URL.Path, "/repos/")
		at := filepath.Join(w.web, filepath.FromSlash(name))
		for r.Context().Err() == nil {
			if _, err := os.Stat(at + ".wait"); err != nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if _, err := os.Stat(at + ".git"); err != nil {
			return say(404, map[string]string{"message": "Not Found"})
		}
		return say(200, is(name))
	}
	return false
}

// holds puts a repository with one file there.
func (w *world) holds(name string) {
	w.t.Helper()
	bare, tmp := filepath.Join(w.web, filepath.FromSlash(name)+".git"), w.t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "is.txt"), []byte(name), 0o600); err != nil {
		w.t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "--bare", "-b", "main", bare}, {"-C", tmp, "init", "-q", "-b", "main"}, {"-C", tmp, "add", "."},
		{"-C", tmp, "-c", "user.name=me", "-c", "user.email=me@example.com", "commit", "-q", "-m", "first"}, {"-C", tmp, "push", "-q", bare, "main"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			w.t.Fatalf("%v: %s", err, out)
		}
	}
}

// ownCopies lets two sessions write the same file in a folder with git.
func (w *world) ownCopies(computer wire.Computer) {
	w.t.Helper()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "me"}, {"config", "user.email", "me@example.com"},
		{"remote", "add", "origin", "https://github.com/someone/thing.git"}, {"commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.Command("git", append([]string{"-C", w.folder}, args...)...).CombinedOutput(); err != nil {
			w.t.Fatalf("%v: %s", err, out)
		}
	}
	approve := func(id string, n int) {
		w.t.Helper()
		ask := w.waitEvent(id, wire.Ask, n)
		do(w.phone, "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask.ID, "ok": true}, nil)
		w.waitEvent(id, wire.Done, n)
	}
	row := func(id string) (found wire.Session) {
		for _, s := range w.state().Sessions {
			if s.ID == id {
				found = s
			}
		}
		return
	}
	ids := []string{}
	for _, word := range []string{"one", "two"} {
		var made struct{ ID string }
		q := map[string]string{"computer": computer.ID, "folder": w.folder, "account": computer.Accounts[0].ID, "model": computer.Accounts[0].Models[0].ID, "text": "run: echo " + word + " > same.txt; git add same.txt; git commit -q -m " + word}
		if code, text := do(w.phone, "POST", "/api/sessions", q, &made); code != 200 {
			w.t.Fatal(code, text)
		}
		ids = append(ids, made.ID)
	}
	for i, id := range ids {
		approve(id, 1)
		dir := filepath.Join(w.folder, ".workmate", id[:8])
		if b, _ := os.ReadFile(filepath.Join(dir, "same.txt")); strings.TrimSpace(string(b)) != []string{"one", "two"}[i] {
			w.t.Errorf("session %d finds %q", i, b)
		}
		w.until("the pull request of the session", func() bool {
			s := row(id)
			return s.Branch == "workmate/"+id[:8] && len(s.PRs) == 1 && s.PRs[0].State == wire.Review && s.PRs[0].Checks == wire.ChecksRunning && strings.HasSuffix(s.PRs[0].Title, s.Branch)
		})
	}
	if _, err := os.Stat(filepath.Join(w.folder, "same.txt")); err == nil {
		w.t.Error("a session wrote in the folder itself")
	}

	// After a restart the agent goes on in its own copy, and hears of a review.
	// That news is not the sign that the computer is on: the app tells it
	// before it has its link, and until then the server refuses a message.
	w.unhappy.Store("workmate/" + ids[0][:8])
	w.stopApp()
	w.until("the computer is off", func() bool { return !w.state().Computers[0].Online })
	link := make(chan struct{})
	w.startApp(link)
	w.until("the review shows", func() bool { s := row(ids[0]); return len(s.PRs) == 1 && s.PRs[0].State == wire.Changes })
	if code, text := do(w.phone, "POST", "/api/sessions/"+ids[0]+"/messages", map[string]string{"text": "too early"}, nil); code != 409 || text != "this computer is not reachable" {
		w.t.Fatal(code, text)
	}
	close(link)
	w.until("the computer is on again", func() bool { return w.state().Computers[0].Online })
	w.say(ids[0], "run: cat same.txt")
	w.waitEvent(ids[0], wire.Done, 2) // reading in its own copy needs no approval
	if ev := w.waitEvent(ids[0], wire.Result, 2); strings.TrimSpace(ev.Text) != "one" {
		w.t.Errorf("after a restart it finds %q", ev.Text)
	}

	// A third one, to delete: first with work in its copy, then without.
	for _, c := range []struct {
		text string
		goes bool
	}{{"run: echo three > same.txt", false}, {"run: echo nothing", true}} {
		var made struct{ ID string }
		q := map[string]string{"computer": computer.ID, "folder": w.folder, "account": computer.Accounts[0].ID, "model": computer.Accounts[0].Models[0].ID, "text": c.text}
		if code, text := do(w.phone, "POST", "/api/sessions", q, &made); code != 200 {
			w.t.Fatal(code, text)
		}
		if c.goes {
			w.waitEvent(made.ID, wire.Done, 1)
		} else {
			approve(made.ID, 1)
		}
		if code, text := do(w.phone, "DELETE", "/api/sessions/"+made.ID, nil, nil); code != 204 {
			w.t.Fatal(code, text)
		}
		if row(made.ID).ID != "" {
			w.t.Error("a deleted session is still in the list")
		}
		// Once the server forgot it too, the computer is done with it.
		w.until("the computer cleans up", func() bool {
			dir := w.t.TempDir()
			w.compose("", "cp", "server:/data/sessions/.", dir)
			all, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
			_, err := os.Stat(filepath.Join(dir, made.ID+".gone"))
			return len(all) > 0 && err != nil
		})
		if _, err := os.Stat(filepath.Join(w.folder, ".workmate", made.ID[:8])); (err != nil) != c.goes {
			w.t.Errorf("after deleting %q: %v", c.text, err)
		}
	}
}

// supervisesWithoutNotes goes the whole way of supervises while nobody gave the agents any
// instructions, skill or memory, and leaves nothing of it behind.
func (w *world) supervisesWithoutNotes(computer wire.Computer) {
	w.t.Helper()
	none := func() {
		w.t.Helper()
		var r struct{ Notes []wire.Note }
		if code, text := do(w.phone, "GET", "/api/notes", nil, &r); code != 200 || len(r.Notes) != 0 {
			w.t.Fatalf("the server has notes: %d %s %+v", code, text, r.Notes)
		}
		for _, name := range []string{"AGENTS.md", "CLAUDE.md", ".claude/skills/*", ".agents/skills/*", ".workmate/memory/*.md"} {
			if got, _ := filepath.Glob(filepath.Join(w.folder, name)); len(got) != 0 {
				w.t.Fatalf("the folder has %s", name)
			}
		}
	}
	none()
	was := map[string]bool{}
	for _, s := range w.state().Sessions {
		was[s.ID] = true
	}
	w.supervises(computer)
	none()
	made := slices.DeleteFunc(w.state().Sessions, func(s wire.Session) bool { return was[s.ID] })
	// Who was started goes first, so that nobody hears of it any more.
	slices.SortStableFunc(made, func(a, b wire.Session) int { return strings.Compare(b.Parent, a.Parent) })
	for _, s := range made {
		if code, text := do(w.phone, "DELETE", "/api/sessions/"+s.ID, nil, nil); code != 204 {
			w.t.Fatal(code, text)
		}
	}
	if err := os.Remove(filepath.Join(w.folder, "shed")); err != nil {
		w.t.Fatal(err)
	}
	w.merged.Store("")
}

// supervises lets a coordinator give out work and merge.
func (w *world) supervises(computer wire.Computer) {
	w.t.Helper()
	begin := func(role, text string) string {
		var made struct{ ID string }
		q := map[string]string{"computer": computer.ID, "folder": w.folder, "account": computer.Accounts[0].ID, "model": computer.Accounts[0].Models[0].ID, "role": role, "text": text}
		if code, text := do(w.phone, "POST", "/api/sessions", q, &made); code != 200 {
			w.t.Fatal(code, text)
		}
		return made.ID
	}
	const start = `call: start_session {"task":"sweep the hall","title":"The hall"}`
	const merge = `call: merge_pull_request {"repo":"someone/thing","number":7}`
	for _, text := range []string{start, merge} {
		id := begin("", text)
		w.waitEvent(id, wire.Done, 1)
		if ev := w.waitEvent(id, wire.Result, 1); ev.OK {
			w.t.Errorf("an ordinary session: %+v", ev)
		}
	}

	boss := begin(wire.Coordinator, start)
	if ev := w.waitEvent(boss, wire.Text, 3); !strings.Contains(ev.Text, "This comes from Workmate") || !strings.Contains(ev.Text, "You said: sweep the hall") {
		w.t.Errorf("it hears %q", ev.Text)
	}
	w.waitEvent(boss, wire.Done, 2)

	if err := os.Mkdir(filepath.Join(w.folder, "shed"), 0o755); err != nil {
		w.t.Fatal(err)
	}
	looker := begin(wire.Coordinator, `call: show_folders {}`)
	w.waitEvent(looker, wire.Done, 1)
	if ev := w.waitEvent(looker, wire.Result, 1); !ev.OK || !strings.Contains(ev.Text, filepath.Join(w.folder, "shed")) || strings.Contains(ev.Text, ".git") {
		w.t.Errorf("the folders: %+v", ev)
	}

	w.say(boss, merge)
	ask := w.waitEvent(boss, wire.Ask, 1)
	if ask.Tool != "Merge" || !strings.Contains(ask.Detail, "commit: abc") || w.merged.Load() != "" {
		w.t.Errorf("%+v, merged %v", ask, w.merged.Load())
	}
	answer := func(ask wire.Event, ok bool) {
		do(w.phone, "POST", "/api/sessions/"+boss+"/answer", map[string]any{"id": ask.ID, "ok": ok}, nil)
	}
	answer(ask, false)
	w.waitEvent(boss, wire.Done, 3)
	if w.merged.Load() != "" {
		w.t.Error("merged after a refusal")
	}
	w.say(boss, merge)
	answer(w.waitEvent(boss, wire.Ask, 2), true)
	w.waitEvent(boss, wire.Done, 4)
	if got := w.merged.Load().(string); !strings.Contains(got, `"sha":"abc"`) {
		w.t.Errorf("merged %q", got)
	}

	w.mergesWhenGreen(boss, answer)

	// A coordinator starts a lead, that one starts a session, and only when that has
	// ended the coordinator hears of it.
	chief := begin(wire.Coordinator, `call: start_session {"role":"lead","title":"The shed","task":"call: start_session {\"title\":\"The roof\",\"task\":\"mend the roof\"}"}`)
	may := w.waitEvent(chief, wire.Ask, 1)
	if may.Tool != "Sessions" || !strings.HasPrefix(may.Text, "Start a lead in ") || !strings.Contains(may.Detail, "mend the roof") {
		w.t.Errorf("the question about a lead: %+v", may)
	}
	do(w.phone, "POST", "/api/sessions/"+chief+"/answer", map[string]any{"id": may.ID, "ok": true}, nil)
	if ev := w.waitEvent(chief, wire.Text, 3); !strings.Contains(ev.Text, "You said: mend the roof") {
		w.t.Errorf("it hears %q", ev.Text)
	}
	w.waitEvent(chief, wire.Done, 2)
	var shed, roof wire.Session
	for _, s := range w.state().Sessions {
		switch s.Title {
		case "The shed":
			shed = s
		case "The roof":
			roof = s
		}
	}
	if shed.Role != wire.Lead || shed.Parent != chief || roof.Role != "" || roof.Parent != shed.ID {
		w.t.Errorf("the lead %+v and its session %+v", shed, roof)
	}
	if n := len(slices.DeleteFunc(w.events(chief), func(ev wire.Event) bool { return ev.Kind != wire.User || ev.From != shed.ID })); n != 1 {
		w.t.Errorf("the coordinator heard %d times of its lead", n)
	}
	// It says where that work stands, and the page gets that with the session.
	w.say(chief, `call: tell_step {"session":"`+shed.ID+`","step":"building"}`)
	w.waitEvent(chief, wire.Done, 3)
	for _, s := range w.state().Sessions {
		if s.ID == shed.ID && (s.Work == nil || s.Work.Step != wire.WorkBuilding) {
			w.t.Errorf("where the work stands: %+v", s.Work)
		}
	}
	// A folder opens its newest coordinator, and the page looks for the first one.
	for _, made := range []string{roof.ID, shed.ID, chief} {
		if code, text := do(w.phone, "DELETE", "/api/sessions/"+made, nil, nil); code != 204 {
			w.t.Fatal(code, text)
		}
	}

	keeper := begin(wire.Lead, `call: keep_tasks {"tasks":[{"text":"Sweep the hall","done":"no dust","state":"done","note":"It is clean."},{"text":"Paint the door of the hall in the colour of the shop","done":"it is blue","state":"busy"},{"text":"Hang the lamp","state":"todo"}],"lines":[{"part":"decided","text":"The door stays blue.","why":"It was asked."}]}`)
	w.waitEvent(keeper, wire.Done, 1)
	for _, s := range w.state().Sessions {
		if s.ID == keeper && len(s.Tasks) != 3 {
			w.t.Errorf("%+v", s)
		}
	}
}

// mergesWhenGreen lets a coordinator that had two questions and four turns ask to merge
// once the checks are green, while they run.
func (w *world) mergesWhenGreen(boss string, answer func(wire.Event, bool)) {
	w.t.Helper()
	was, before := w.checks.Load(), w.merges.Load()
	defer w.checks.Store(was)
	w.checks.Store("PENDING")
	w.merged.Store("")
	waits := func() (n int) {
		for _, s := range w.state().Sessions {
			if s.ID == boss {
				n = len(s.Landings)
			}
		}
		return n
	}
	w.say(boss, `call: merge_pull_request {"repo":"someone/thing","number":7,"when":"green"}`)
	ask := w.waitEvent(boss, wire.Ask, 3)
	if ask.Tool != "Merge" || !strings.Contains(ask.Detail, "by itself, once its checks are green") || waits() != 0 {
		w.t.Errorf("%+v", ask)
	}
	answer(ask, true)
	w.waitEvent(boss, wire.Done, 5) // it ended its turn
	w.until("the pull request waits", func() bool { return waits() == 1 })
	if w.merges.Load() != before {
		w.t.Errorf("merged while the checks run: %v", w.merged.Load())
	}
	w.checks.Store("SUCCESS")
	// Two looks, half a minute apart, after the one that saw them run.
	for end := time.Now().Add(2 * time.Minute); w.merges.Load() == before && time.Now().Before(end); {
		time.Sleep(200 * time.Millisecond)
	}
	if got := w.merged.Load().(string); !strings.Contains(got, `"sha":"abc"`) {
		w.t.Fatalf("merged %q%s", got, w.about(boss))
	}
	w.waitEvent(boss, wire.Done, 6) // of the turn in which it hears it
	heard := 0
	for _, ev := range w.events(boss) {
		if ev.Kind == wire.User && strings.Contains(ev.Text, "someone/thing#7 was merged, at commit abc") {
			heard++
		}
	}
	if heard != 1 || w.merges.Load() != before+1 || waits() != 0 {
		w.t.Errorf("it heard it %d times, merged %d times, and %d wait", heard, w.merges.Load()-before, waits())
	}
}

// agentCannotApprove tries every way in that a program on the computer of the
// agent has: the key of the app, the window's own path, and a browser there.
func agentCannotApprove(t *testing.T, w *world, id, ask string) {
	t.Helper()
	yes := map[string]any{"id": ask, "ok": true}
	try := func(how string, c *http.Client, key string, method, path string, body any, want int) {
		b, _ := json.Marshal(body)
		r, _ := http.NewRequest(method, "http://workmate"+path, bytes.NewReader(b))
		r.Header.Set("X-Workmate", "1")
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := c.Do(r)
		if err != nil {
			t.Fatal(how, err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s: got %d, want %d", how, resp.StatusCode, want)
		}
	}
	key := w.core.Config().Key
	stolen := w.node("stolen", t.TempDir()).HTTPClient()
	answer := "/api/sessions/" + id + "/answer"
	try("the app's key from another place", stolen, key, "POST", answer, yes, 403)
	try("a new device", stolen, "", "POST", answer, yes, 403)
	try("the key as if from a phone", w.phone, key, "POST", answer, yes, 403)

	// The app's own connection and key, as if the agent had taken both over.
	own := &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) { return w.appClient().Do(r) })}
	try("the app's connection and key", own, key, "POST", answer, yes, 403)
	for _, ev := range []wire.Event{{Kind: wire.Answer, ID: ask, OK: true}, {Kind: wire.User, ID: "x", Text: "run: echo", Src: "x", N: 1}} {
		try("a made-up step", own, key, "POST", "/api/app/events", []wire.Posted{{Session: id, Event: ev}}, 204)
	}
	if s := w.state().Sessions[0]; s.State != wire.Asking {
		t.Errorf("a made-up step changed the session to %s", s.State)
	}
	for _, d := range w.state().Devices {
		if d.Waiting {
			try("approving a device", own, key, "POST", "/api/devices/"+d.ID+"/approve", nil, 403)
		}
	}

	// The app opens no port, so there is nothing to talk to on the computer.
	if runtime.GOOS == "linux" {
		out, err := exec.Command("ss", "-Hltnp").Output()
		for _, l := range strings.Split(string(out), "\n") {
			if err == nil && strings.Contains(l, fmt.Sprintf("pid=%d,", os.Getpid())) && !strings.Contains(l, strings.Split(strings.TrimPrefix(w.control, "http://"), ":")[0]) && portServesPage(l) {
				t.Errorf("the app serves its window on a port: %s", l)
			}
		}
	}
}

func portServesPage(line string) bool {
	f := strings.Fields(line)
	if len(f) < 4 {
		return false
	}
	c := http.Client{Timeout: time.Second}
	resp, err := c.Get("http://" + strings.Replace(f[3], "*", "127.0.0.1", 1) + "/app/status")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (w *world) appClient() *http.Client { return w.core.Client() }

// page opens the real page in a browser the size of a phone, if Playwright is
// there.
func (w *world) page(id string, phone *tsnet.Server) {
	if exec.Command("node", "-e", "require('playwright')").Run() != nil {
		w.t.Log("- skipped: the page in a browser, because Playwright is not installed")
		return
	}
	serve := func(h http.Handler) string {
		s := httptest.NewServer(h)
		w.t.Cleanup(s.Close)
		return s.URL
	}
	through := func(n *tsnet.Server) http.Handler {
		return &httputil.ReverseProxy{FlushInterval: -1, Transport: n.HTTPClient().Transport, Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host, p.Out.Host = "http", "workmate", "workmate"
		}}
	}
	w.holds("someone/tides")
	// The page can close the app and open it again. That happens here, and it waits for it.
	asks, did := make(chan string), make(chan bool)
	turns := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { asks <- r.URL.Path; <-did })
	window := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { w.window.ServeHTTP(rw, r) })
	c := exec.Command("node", ours("page.js"), serve(through(phone)), serve(window), serve(through(w.node("tablet", w.t.TempDir()))), id, w.folder, w.web, serve(turns))
	c.Env = append(os.Environ(), "SHOTS="+os.Getenv("CHECK_SHOTS"))
	var out []byte
	var err error
	ends := make(chan bool)
	go func() { out, err = c.CombinedOutput(); close(ends) }()
	for on := true; on; {
		select {
		case what := <-asks:
			switch what {
			case "/deaf": // the server does not hear that a folder has its new name
				w.deaf.Store(true)
			case "/close":
				w.stopApp()
			case "/open":
				w.deaf.Store(false)
				w.startApp()
			}
			did <- true
		case <-ends:
			on = false
		}
	}
	w.t.Logf("%s", bytes.TrimSpace(out))
	if err != nil {
		w.t.Fatal("the page: ", err)
	}
}

// ours is the full path of a file in this folder. By its name alone another one with the same
// name could start; see TestWhatIsOursStartsByItsPath.
func ours(name string) string {
	path, err := filepath.Abs(name)
	if err != nil {
		panic(err)
	}
	return filepath.ToSlash(path) // sh on Windows needs it so
}
