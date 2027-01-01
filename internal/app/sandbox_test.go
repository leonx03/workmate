package app

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/wire"
)

// actsAsDocker is a Docker, or the WSL of Windows without any machine, that
// notes each call. Files beside it say how it behaves: "off" that Docker does
// not run, "slow" that the image is not ready as long as that is there, and
// "broken" that it cannot be made. "image" is there once it was.
func actsAsDocker(name, here string, args []string) int {
	there := func(file string) bool { _, err := os.Stat(filepath.Join(here, file)); return err == nil }
	if f, err := os.OpenFile(filepath.Join(here, "calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintf(f, "%s %s\n", name, strings.ReplaceAll(strings.Join(args, " "), "\n", " "))
		f.Close()
	}
	if name == "docker" && !there("off") {
		if code, did := actsForPrivate(here, args); did {
			return code
		}
	}
	all := strings.Join(args, " ")
	starts := func(s string) bool { return strings.HasPrefix(all, s) }
	switch {
	case name == "wsl" || there("off"):
		return 1
	case starts("version"):
		fmt.Println("linux")
	case starts("image inspect"):
		if !there("image") {
			return 1
		}
	case starts("image ls"):
		fmt.Println("workmate-sandbox:before")
	case starts("build "):
		io.Copy(io.Discard, os.Stdin)
		for there("slow") {
			time.Sleep(10 * time.Millisecond)
		}
		if there("broken") {
			fmt.Fprintln(os.Stderr, "no space left")
			return 1
		}
		os.WriteFile(filepath.Join(here, "image"), nil, 0o600)
	case starts("run "):
		if !there("image") {
			fmt.Fprintln(os.Stderr, "docker: Error response from daemon: No such image: "+args[len(args)-1])
			return 125
		}
		fmt.Print("H\x00\x00\x00\x00\x00\x00\x00\x00")
		io.Copy(io.Discard, os.Stdin)
	case starts("create "):
		fmt.Fprintln(os.Stderr, "no tunnel here")
		return 1
	case strings.Contains(all, "/opt/box/give-back ") && there("commits"):
		b, _ := os.ReadFile(filepath.Join(here, "commits"))
		os.Stdout.Write(b)
	case strings.Contains(all, "/opt/box/take-in "):
		io.Copy(io.Discard, os.Stdin) // the commits
	case strings.Contains(all, "/opt/box/enter login claude ") && there("agent"):
		if b, _ := os.ReadFile(filepath.Join(here, "agent")); len(b) > 1 { // where it writes what it hears
			os.Setenv(actsAsAgent, string(b))
		} else {
			os.Setenv(actsAsAgent, "1")
		}
		answersAsAgent()
	case strings.Contains(all, "/opt/box/enter login codex ") && there("agent"):
		b, _ := os.ReadFile(filepath.Join(here, "agent"))
		answersAsCodex(string(b))
	case strings.Contains(all, " /opt/box/skills"):
		for there("holds") {
			time.Sleep(10 * time.Millisecond)
		}
		if there("fails") {
			fmt.Fprintln(os.Stderr, "no answer from "+here)
			return 1
		}
		insist := patient() // a test that looks at these files holds them open, on Windows
		for _, name := range args[slices.Index(args, "/opt/box/skills")+1:] {
			if err := insist(func() error { return os.RemoveAll(filepath.Join(here, "skills", name)) }); err != nil {
				fmt.Fprintln(os.Stderr, err) // as the real one, which stops at an error
				return 1
			}
		}
		for t := tar.NewReader(os.Stdin); ; {
			h, err := t.Next()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(t)
			at := filepath.Join(here, "skills", filepath.FromSlash(h.Name))
			os.MkdirAll(filepath.Dir(at), 0o700)
			os.WriteFile(at, b, 0o600)
		}
		if there("unsure") { // it did it, and says that it did not
			return 1
		}
	case strings.HasSuffix(all, "claude auth login"):
		fmt.Println("Open https://claude.ai/made-up to sign in")
	}
	return 0
}

type dockerTest struct {
	*memoryTest
	here string
}

// putDocker puts that Docker and that WSL in a folder. It gives the test program itself.
func putDocker(t *testing.T, dir string) (self string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"docker", "wsl"} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(dir, name), program, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return self
}

// newDockerTest makes an app with a folder where sessions may work in both
// places, and a Docker that notes each call. It opens no port.
func newDockerTest(t *testing.T) *dockerTest {
	a, home := newApp(t)
	d := &dockerTest{&memoryTest{App: a, t: t}, t.TempDir()}
	self := putDocker(t, d.here)
	t.Setenv("PATH", d.here+string(os.PathListSeparator)+os.Getenv("PATH"))
	a.opt.Sandbox = &box.Engine{}
	a.opt.Agent.Claude, a.opt.Agent.Env = self, []string{actsAsAgent + "=1"}
	a.opt.Memory = func() (memory.Room, error) { return memory.Room{Free: 64 << 30, Total: 64 << 30}, nil }
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) { // a server without notes
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Request: r}, nil
	})
	who := map[string]wire.Rule{"c": {}, "o": {}}
	a.keep(func(c *Config) {
		c.Mode, c.Chosen = wire.ModeAuto, true
		c.Folders = []wire.Folder{{Path: folder(t, home, "work"), Sandbox: true, Direct: true, Who: who}}
	})
	t.Cleanup(func() {
		a.works.pending.Wait()
		a.opt.Agent.Close()
		d.until("all has ended", func() bool {
			s := a.sandboxState()
			return len(a.opt.Agent.Memory()) == 0 && len(a.boxNames()) == 0 && s["busy"] == false && (s["ready"] == false || d.called("docker builder prune") >= 2)
		})
	})
	return d
}

func (d *dockerTest) put(file string) { putFile(d.t, filepath.Join(d.here, file)) }
func (d *dockerTest) take(file string) {
	if err := os.Remove(filepath.Join(d.here, file)); err != nil {
		d.t.Fatal(err)
	}
}

func (d *dockerTest) calls() string {
	b, _ := os.ReadFile(filepath.Join(d.here, "calls"))
	return string(b)
}

func (d *dockerTest) called(what string) (n int) {
	for line := range strings.Lines(d.calls()) {
		if strings.HasPrefix(line, what) {
			n++
		}
	}
	return n
}

func (d *dockerTest) say(session, place string) {
	in := d.cfg.Folders[0].Path
	d.prepare(d.t.Context(), wire.Command{Session: session, Folder: in, Account: "o", Place: place, Text: "think"},
		agent.Job{Session: session, Folder: in, Account: d.cfg.Accounts[1]})
}

// step gives the step that shows how the sandbox is made, and how it ended.
func (d *dockerTest) step(session string) (began, ended *wire.Event) {
	for _, ev := range d.events(session) {
		if ev.Kind == wire.Tool && ev.Text == "make the sandbox" {
			began = &ev
		} else if ev.Kind == wire.Result && began != nil && ev.ID == began.ID {
			ended = &ev
		}
	}
	return began, ended
}

func (d *dockerTest) stopped(session string) (why string) {
	d.t.Helper()
	d.until(session+" stops", func() bool { return d.has(session, wire.Stopped) })
	for _, ev := range d.events(session) {
		if ev.Kind == wire.Stopped {
			why = ev.Text
		}
	}
	return why
}

// starts runs the app for a moment, without agents that it could look after.
func (d *dockerTest) starts(f func()) {
	d.keep(func(c *Config) { c.Accounts = nil })
	ctx, stop := context.WithCancel(d.t.Context())
	done := make(chan struct{})
	go func() { d.Run(ctx); close(done) }()
	f()
	stop()
	<-done
}

const aVPN = "[Interface]\nPrivateKey = AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\nAddress = 10.0.0.2/32\n[Peer]\nPublicKey = AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\nEndpoint = 203.0.113.1:51820\n"

func (d *dockerTest) withVPN() {
	if err := os.WriteFile(d.vpnFile(), []byte(aVPN), 0o600); err != nil {
		d.t.Fatal(err)
	}
	d.keep(func(c *Config) { c.VPN = &VPN{Name: "vpn.conf"} })
}

// Who never uses the sandbox needs no Docker, and nothing starts it or a machine
// of WSL. That also goes for a computer with a VPN.
func TestNobodyLooksForDockerWithoutTheSandbox(t *testing.T) {
	d := newDockerTest(t)
	d.withVPN()
	d.say("direct", wire.Direct)
	d.until("the direct session has its agent", func() bool { return d.opt.Agent.Busy() == 1 })
	work := d.cfg.Folders[0].Path
	d.starts(func() {
		if err := d.LinkFolder(folder(t, filepath.Dir(work), "other")); err != nil {
			t.Error(err)
		}
		if err := d.Change("me", true, false, wire.Change{Folder: work, Account: "c", What: wire.Push, To: wire.Asks}); err != nil {
			t.Error(err)
		}
		if err := d.SetMode(wire.ModeAsk, seen(d.App, wire.ModeAsk)); err != nil {
			t.Error(err)
		}
		time.Sleep(700 * time.Millisecond) // what it would do beside this has begun by then
	})
	if d.calls() != "" {
		t.Errorf("it called:\n%s", d.calls())
	}
	if s := d.sandboxState(); s["made"] != false || s["busy"] != false || s["problem"] != "" {
		t.Errorf("the window hears %v", s)
	}
}

// Where every session needs the sandbox, it is made before that.
func TestOnlyInTheSandboxMakesItAhead(t *testing.T) {
	t.Run("at the start", func(t *testing.T) {
		d := newDockerTest(t)
		d.withVPN()
		d.keep(func(c *Config) { c.Mode = wire.ModeSandbox })
		d.starts(func() {
			d.until("the sandbox and the VPN", func() bool { return d.called("docker build ") == 1 && d.called("docker create ") == 1 })
		})
	})
	t.Run("once it is chosen", func(t *testing.T) {
		d := newDockerTest(t)
		if err := d.SetMode(wire.ModeSandbox, nil); err != nil {
			t.Fatal(err)
		}
		d.until("the sandbox", func() bool { return d.called("docker build ") == 1 })
	})
}

// The first session in the sandbox makes it, and its conversation says so. Who
// comes meanwhile waits for the same, and a stop ends only the own waiting.
func TestTheFirstSessionsMakeOneSandbox(t *testing.T) {
	d := newDockerTest(t)
	d.put("slow")
	d.say("one", wire.Sandbox)
	d.say("two", wire.Sandbox)
	for _, session := range []string{"one", "two"} {
		d.until(session+" shows that it waits", func() bool { began, _ := d.step(session); return began != nil && began.Tool == wire.Self })
	}
	if s := d.sandboxState(); s["busy"] != true || s["made"] != false {
		t.Errorf("the window hears %v", s)
	}
	looked := make(chan struct{})
	go func() { d.rooms(t.Context(), true); close(looked) }() // a session that waits for memory holds up all others
	select {
	case <-looked:
	case <-time.After(5 * time.Second):
		t.Error("who looks for memory waits for the sandbox")
	}
	d.takeBack("one")
	d.until("one stops", func() bool { return d.has("one", wire.Done) })
	if _, ended := d.step("one"); ended == nil || ended.OK || !strings.Contains(ended.Text, "Stopped") {
		t.Errorf("after a stop the step says %+v", ended)
	}
	if _, ended := d.step("two"); ended != nil {
		t.Errorf("a stop of one ends the other: %+v", ended)
	}
	d.take("slow")
	d.until("two goes on", func() bool { _, ended := d.step("two"); return ended != nil && ended.OK })
	d.until("two is in the sandbox", func() bool { return d.works.get("two").Box != "" })
	d.until("earlier ones are removed", func() bool { return d.called("docker builder prune") == 2 })
	if n := d.called("docker build "); n != 1 {
		t.Errorf("it was made %d times", n)
	}
	if calls := d.calls(); strings.Index(calls, "docker image rm workmate-sandbox:before") < strings.Index(calls, "docker build ") {
		t.Errorf("an earlier one goes before there is another:\n%s", calls)
	}
	d.say("three", wire.Sandbox)
	d.until("three is in the sandbox", func() bool { return d.works.get("three").Box != "" })
	if began, _ := d.step("three"); began != nil {
		t.Error("a session that waits for nothing says that the sandbox is made")
	}
	if d.works.get("one").Box != "" {
		t.Error("the session that was stopped went on")
	}

	// After another start the window knows it, and Docker is not asked.
	before := d.called("docker version") // which is how another app begins to look
	again, err := Open(Options{Dir: d.opt.Dir, Client: d.opt.Client, Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	defer again.outbox.file.Close()
	if s := again.sandboxState(); s["made"] != true || s["ready"] != false {
		t.Errorf("after a start the window hears %v", s)
	}
	if d.called("docker version") != before {
		t.Error("the window asks Docker")
	}
}

func TestSigningInMakesTheSandbox(t *testing.T) {
	d := newDockerTest(t)
	page, err := d.SignInSandbox("c")
	if err != nil || page != "https://claude.ai/made-up" {
		t.Fatalf("%q, %v", page, err)
	}
	d.until("the account is signed in", func() bool { return d.Config().Accounts[0].Sandbox })
	if d.called("docker build ") != 1 {
		t.Errorf("it called:\n%s", d.calls())
	}
	if s := d.sandboxState(); s["ready"] != true || s["made"] != true {
		t.Errorf("the window hears %v", s)
	}
}

// A session never goes on elsewhere by itself, and a next message tries again.
func TestWithoutDockerASessionStops(t *testing.T) {
	d := newDockerTest(t)
	d.put("off")
	d.say("s", wire.Sandbox)
	if why := d.stopped("s"); !strings.Contains(why, box.ErrNone.Error()) {
		t.Errorf("it says: %s", why)
	}
	if began, _ := d.step("s"); began != nil {
		t.Error("it says that it makes the sandbox, without Docker")
	}
	if s := d.sandboxState(); s["noDocker"] != true || s["problem"] != box.ErrNone.Error() || s["busy"] != false {
		t.Errorf("the window hears %v", s)
	}

	d.take("off")
	d.put("broken")
	d.say("other", wire.Sandbox)
	if why := d.stopped("other"); !strings.Contains(why, "no space left") {
		t.Errorf("it says: %s", why)
	}
	if _, ended := d.step("other"); ended == nil || ended.OK || !strings.Contains(ended.Text, "no space left") {
		t.Errorf("the step ends with %+v", ended)
	}
	if s := d.sandboxState(); s["noDocker"] != false || s["made"] != false {
		t.Errorf("the window hears %v", s)
	}
	for _, session := range []string{"s", "other"} {
		if w := d.works.get(session); w.Place != wire.Sandbox || w.Box != "" || w.Dir != "" {
			t.Errorf("%s works in %+v", session, w)
		}
	}
	if d.opt.Agent.Busy()+d.opt.Agent.Idle() != 0 {
		t.Error("an agent runs, without a sandbox")
	}

	d.take("broken")
	d.say("s", wire.Sandbox)
	d.until("the next message goes on", func() bool { return d.works.get("s").Box != "" })
}

// The VPN connects for the first session that goes through it.
func TestTheVPNConnectsForTheSandbox(t *testing.T) {
	d := newDockerTest(t)
	d.withVPN()
	d.keep(func(c *Config) { c.Folders = slices.Clone(c.Folders); c.Folders[0].NoVPN = true })
	d.say("around", wire.Sandbox)
	d.until("it is in the sandbox", func() bool { return d.works.get("around").Box != "" })
	time.Sleep(300 * time.Millisecond)
	if d.called("docker create ") != 0 {
		t.Error("the VPN connects for a folder that does not use it")
	}
	d.keep(func(c *Config) { c.Folders = slices.Clone(c.Folders); c.Folders[0].NoVPN = false })
	d.say("through", wire.Sandbox)
	d.until("the VPN is tried", func() bool { return d.called("docker create ") == 1 && d.vpnState()["busy"] == false })
	if p, _ := d.vpnState()["problem"].(string); !strings.Contains(p, "no tunnel here") {
		t.Errorf("the window hears %q", p)
	}
}

// The room that a session gets is kept for only a moment, so it asks for that
// after the minutes in which the sandbox is made.
func TestTheSandboxIsMadeBeforeThereIsRoom(t *testing.T) {
	d := newDockerTest(t)
	d.free.Store(7 << 29) // for one, and not for two
	d.opt.Memory = func() (memory.Room, error) { return memory.Room{Free: d.free.Load(), Total: 16 << 30}, nil }
	d.put("slow")
	both := []string{"one", "two"}
	for _, session := range both {
		d.say(session, wire.Sandbox)
	}
	for _, session := range both {
		d.until(session+" waits for the sandbox", func() bool { began, _ := d.step(session); return began != nil })
	}
	if n := d.memory.starting(); n != 0 {
		t.Errorf("%d have room, and wait for the sandbox", n)
	}
	d.take("slow")
	count := func(ok func(session string) bool) (n int) {
		for _, session := range both {
			if ok(session) {
				n++
			}
		}
		return n
	}
	in := func(session string) bool { return d.works.get(session).Box != "" }
	d.until("one is in the sandbox", func() bool { return count(in) == 1 })
	d.until("the other waits for memory", func() bool {
		return count(func(session string) bool {
			return slices.ContainsFunc(d.events(session), func(ev wire.Event) bool { return ev.Text == "wait for free memory" })
		}) == 1
	})
	if count(in) != 1 {
		t.Error("both started, with room for one")
	}
	d.free.Store(16 << 30)
	d.until("the other goes on", func() bool { return count(in) == 2 })
}

// However many agents have work in the background, a sandbox stays after a turn until
// the commits are out.
func TestTheCommitsAreOutBeforeTheSandboxCloses(t *testing.T) {
	d := newDockerTest(t)
	d.put("agent")
	d.keep(func(c *Config) { c.Folders[0].Who["o"] = wire.Rule{Write: wire.Yes} })
	work := d.cfg.Folders[0].Path
	gitIn(t, work, "init", "-q", "-b", "main")
	gitIn(t, work, "commit", "-q", "--allow-empty", "-m", "first")
	copied := filepath.Join(t.TempDir(), "copy")
	gitIn(t, work, "clone", "-q", work, copied)
	gitIn(t, copied, "commit", "-q", "--allow-empty", "-m", "second")
	gitIn(t, copied, "bundle", "create", "-q", filepath.Join(d.here, "commits"), "HEAD")

	tell := func(session, place, text string) {
		d.prepare(t.Context(), wire.Command{Session: session, Folder: work, Account: "o", Place: place, Text: text},
			agent.Job{Session: session, Folder: work, Account: d.cfg.Accounts[1]})
		d.until(session+" rests", func() bool { return d.has(session, wire.Done) })
	}
	for i := range 4 {
		tell(fmt.Sprintf("serving%03d", i), wire.Direct, "serve")
	}
	tell("commits001", wire.Sandbox, "hello")
	time.Sleep(time.Second) // an agent that was let go is gone by then, with its sandbox
	d.bringAndTell(t.Context(), "commits001")
	_, branch := ownBranch("commits001")
	if out := gitIn(t, work, "for-each-ref", "--format=%(subject)", "refs/heads/"+branch); out != "second" {
		t.Errorf("the commits are not out: %q; idle %d, sandboxes %v", out, d.opt.Agent.Idle(), d.boxNames())
	}
}

// An agent of before its folder was kept for some models goes at once, and its sandbox
// with it. If the commits of its turn were not out by then, the conversation says so.
func TestCommitsThatStayInTheSandboxAreTold(t *testing.T) {
	d := newDockerTest(t)
	d.put("agent")
	id := d.cfg.Accounts[1].ID
	d.keep(func(c *Config) { c.Folders[0].Who[id] = wire.Rule{Write: wire.Yes} })
	d.mu.Lock()
	d.usage[id] = wire.Account{ID: id, SignedIn: true, Models: []wire.Model{{ID: "big", Real: "big-1"}}}
	d.mu.Unlock()
	work, session := d.cfg.Folders[0].Path, "commits001"
	gitIn(t, work, "init", "-q", "-b", "main")
	gitIn(t, work, "commit", "-q", "--allow-empty", "-m", "first")
	copied := filepath.Join(t.TempDir(), "copy")
	gitIn(t, work, "clone", "-q", work, copied)
	gitIn(t, copied, "commit", "-q", "--allow-empty", "-m", "second")
	gitIn(t, copied, "bundle", "create", "-q", filepath.Join(d.here, "commits"), "HEAD")
	_, branch := ownBranch(session)
	told := func() (n int) {
		for _, ev := range d.events(session) {
			if ev.Kind == wire.Result && !ev.OK && strings.Contains(ev.Text, "closed before Workmate could look for new commits") {
				n++
			}
		}
		return n
	}
	out := func() string {
		return gitIn(t, work, "for-each-ref", "--format=%(subject)", "refs/heads/"+branch)
	}
	turn := func(n int) {
		t.Helper()
		d.prepare(t.Context(), wire.Command{Session: session, Folder: work, Account: id, Model: "big", Place: wire.Sandbox, Text: "hello"},
			agent.Job{Session: session, Folder: work, Account: d.cfg.Accounts[1], Model: "big"})
		d.until("the turn ends", func() bool {
			done := 0
			for _, ev := range d.events(session) {
				if ev.Kind == wire.Done {
					done++
				}
			}
			return done == n
		})
	}

	turn(1)
	onlyModels(t, d.App, map[string]any{"folder": work, "picks": map[string][]string{id: {"big-1"}}})
	d.until("its sandbox closes", func() bool { return d.boxOf(session) == nil })
	d.lookAtPRs(t.Context())
	if out() == "second" {
		t.Fatal("the commits were out before the sandbox closed, so this proves nothing")
	}
	if told() != 1 {
		t.Errorf("told %d times that commits can still be in the sandbox, want once: %+v", told(), d.events(session))
	}
	d.lookAtBranches(t.Context(), session) // for GitHub, without a turn in between
	turn(2)
	d.lookAtPRs(t.Context())
	if out() != "second" || told() != 1 {
		t.Errorf("after the next turn: %q is out, told %d times", out(), told())
	}
}

// An account that did not sign in there hears that, and nothing is made for it.
func TestNoSandboxForAnAccountThatCannotUseIt(t *testing.T) {
	d := newDockerTest(t)
	in := d.cfg.Folders[0].Path
	d.prepare(t.Context(), wire.Command{Session: "s", Folder: in, Account: "c", Place: wire.Sandbox, Text: "think"},
		agent.Job{Session: "s", Folder: in, Account: d.cfg.Accounts[0]})
	if why := d.stopped("s"); !strings.Contains(why, "did not sign in for the sandbox") {
		t.Errorf("it says: %s", why)
	}
	if d.calls() != "" {
		t.Errorf("it called:\n%s", d.calls())
	}
}

// An update of Workmate does not wait for the minutes in which the sandbox is made.
func TestAnUpdateDoesNotWaitForTheSandbox(t *testing.T) {
	d := newDockerTest(t)
	d.put("slow")
	d.say("s", wire.Sandbox)
	steps := func() (began, ended int) {
		for _, ev := range d.events("s") {
			if ev.Kind == wire.Tool && ev.Text == "make the sandbox" {
				began++
			} else if ev.Kind == wire.Result && ev.OK {
				ended++
			}
		}
		return began, ended
	}
	d.until("it waits", func() bool { began, _ := steps(); return began == 1 })
	d.update.close()
	if list := d.waitsFor(); len(list) != 0 {
		t.Errorf("the update waits for %+v", list)
	}
	d.until("its step says so", func() bool { _, ended := steps(); return ended == 1 })
	d.update.reopen()
	d.until("it waits again", func() bool { began, _ := steps(); return began == 2 })
	d.update.close()
	d.until("its step says so again", func() bool { _, ended := steps(); return ended == 2 })
	d.take("slow")
	d.until("the sandbox is made", func() bool { return d.sandboxState()["ready"] == true })
	time.Sleep(300 * time.Millisecond)
	if d.works.get("s").Box != "" {
		t.Error("a session begins during the update")
	}
	d.update.reopen()
	d.until("it goes on", func() bool { return d.works.get("s").Box != "" })
}

// Cleaning up can need the sandbox when its image is gone. The window sees that
// it is made, and a session that comes meanwhile waits for the same.
func TestCleaningUpMakesTheSandboxForAll(t *testing.T) {
	d := newDockerTest(t)
	d.say("gone", wire.Sandbox)
	d.until("it is in the sandbox", func() bool { return d.works.get("gone").Box != "" })
	d.until("earlier ones are removed", func() bool { return d.called("docker builder prune") == 2 })
	d.opt.Agent.Stop("gone")
	d.until("its sandbox has ended", func() bool { return len(d.boxNames()) == 0 && len(d.opt.Agent.Memory()) == 0 })

	// As after a start of a version with another image.
	d.take("image")
	d.take("calls")
	d.opt.Sandbox = &box.Engine{}
	d.boxes.mu.Lock()
	d.boxes.ready = false
	d.boxes.mu.Unlock()
	d.put("slow")
	d.do(t.Context(), wire.Command{Type: wire.Forget, Session: "gone", ID: "gone"})
	d.until("the window hears that it is made", func() bool { return d.sandboxState()["busy"] == true && d.called("docker build ") == 1 })
	d.say("new", wire.Sandbox)
	d.until("a new session shows that it waits", func() bool { began, _ := d.step("new"); return began != nil })
	d.take("slow")
	d.until("the deleted one is cleaned up", func() bool { return d.has("gone", wire.Got) })
	d.until("the new one is in the sandbox", func() bool { return d.works.get("new").Box != "" })
	if n := d.called("docker build "); n != 1 {
		t.Errorf("it was made %d times", n)
	}
}

// Somebody can take the image away while Workmate runs, or between two starts.
func TestAnImageThatIsGoneIsMadeAgain(t *testing.T) {
	d := newDockerTest(t)
	enters := func(session string, built int) {
		t.Helper()
		d.say(session, wire.Sandbox)
		d.until(session+" is in the sandbox", func() bool { return d.works.get(session).Box != "" })
		if _, ended := d.step(session); ended == nil || !ended.OK {
			t.Errorf("%s does not show that the sandbox is made: %+v", session, ended)
		}
		if n := d.called("docker build "); n != built {
			t.Errorf("%s: it was made %d times", session, n)
		}
		d.until("earlier ones are removed", func() bool { return d.called("docker builder prune") == 2*built })
	}
	enters("first", 1)
	d.take("image")
	enters("while Workmate runs", 2)

	d.take("image")
	d.opt.Sandbox = &box.Engine{} // as after another start
	d.boxes.mu.Lock()
	d.boxes.ready = false
	d.boxes.mu.Unlock()
	if s := d.sandboxState(); s["made"] != true {
		t.Errorf("the test proves nothing: %v", s)
	}
	d.say("after a start", wire.Sandbox)
	d.until("it is in the sandbox", func() bool { return d.works.get("after a start").Box != "" })
	d.until("earlier ones are removed", func() bool { return d.called("docker builder prune") == 6 })
	if n := d.called("docker build "); n != 3 {
		t.Errorf("it was made %d times", n)
	}
}

// The making goes on without the only session that waited, and the next message
// finds it.
func TestAStopWhileTheSandboxIsMade(t *testing.T) {
	d := newDockerTest(t)
	d.put("slow")
	d.say("s", wire.Sandbox)
	d.until("it waits", func() bool { began, _ := d.step("s"); return began != nil })
	d.takeBack("s")
	d.until("it stops", func() bool { return d.has("s", wire.Done) })
	if d.sandboxState()["busy"] != true {
		t.Error("the making stopped with it")
	}
	first, _ := d.step("s")
	d.say("s", wire.Sandbox)
	d.until("it waits again", func() bool { began, _ := d.step("s"); return began.ID != first.ID })
	d.take("slow")
	d.until("it is in the sandbox", func() bool { return d.works.get("s").Box != "" })
	if _, ended := d.step("s"); ended == nil || !ended.OK {
		t.Errorf("its second step says %+v", ended)
	}
	if n := d.called("docker build "); n != 1 {
		t.Errorf("it was made %d times", n)
	}
}

// Making it takes minutes, and only the app knows that a sign-in is what waits.
func TestTheWindowHearsThatASignInWaits(t *testing.T) {
	d := newDockerTest(t)
	waits := func() string { return fmt.Sprint(d.sandboxState()["waits"]) }
	d.put("slow")
	done := make(chan error)
	go func() { _, err := d.SignInSandbox("c"); done <- err }()
	d.until("the window hears it", func() bool { return waits() == "[c]" })
	d.take("slow")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := waits(); got != "[]" {
		t.Errorf("after that %s still waits", got)
	}
	d.until("the account is signed in", func() bool { return d.Config().Accounts[0].Sandbox })
}

// A session that is stopped while an update holds all back shows no new step.
func TestAStopWhileAnUpdateHoldsItBack(t *testing.T) {
	d := newDockerTest(t)
	d.put("slow")
	steps := func(session string) (n int) {
		for _, ev := range d.events(session) {
			if ev.Kind == wire.Tool && ev.Text == "make the sandbox" {
				n++
			}
		}
		return n
	}
	var all []string
	for i := range 8 { // what goes wrong is a matter of moments
		all = append(all, fmt.Sprint("s", i))
		d.say(all[i], wire.Sandbox)
		d.until(all[i]+" waits", func() bool { return steps(all[i]) == 1 })
	}
	d.update.close()
	for _, s := range all {
		d.until(s+" is held back", func() bool { _, ended := d.step(s); return ended != nil })
	}
	for _, s := range all {
		d.takeBack(s)
	}
	for _, s := range all {
		d.until(s+" stops", func() bool { return d.has(s, wire.Done) })
		if n := steps(s); n != 1 {
			t.Errorf("%s shows %d steps", s, n)
		}
	}
	d.update.reopen()
	d.take("slow")
	d.until("the sandbox is made", func() bool { return d.sandboxState()["ready"] == true })
}

// There is nothing to stop in a session that a person deleted.
func TestAFolderWaitsUntilAllIsCleanedUp(t *testing.T) {
	d := newDockerTest(t)
	d.say("gone", wire.Sandbox)
	d.until("it is in the sandbox", func() bool { return d.works.get("gone").Box != "" })
	d.until("earlier ones are removed", func() bool { return d.called("docker builder prune") == 2 })
	d.opt.Agent.Stop("gone")
	d.until("its sandbox has ended", func() bool { return len(d.boxNames()) == 0 && len(d.opt.Agent.Memory()) == 0 })
	d.take("image")
	d.take("calls")
	d.opt.Sandbox = &box.Engine{}
	d.boxes.mu.Lock()
	d.boxes.ready = false
	d.boxes.mu.Unlock()
	d.put("slow")
	d.do(t.Context(), wire.Command{Type: wire.Forget, Session: "gone", ID: "gone"})
	d.until("it is made again to clean up", func() bool { return d.called("docker build ") == 1 })
	if err := d.DeleteFolder(t.Context(), d.cfg.Folders[0].Path, []string{"gone"}); err == nil || !strings.Contains(err.Error(), "still cleans up after a session") {
		t.Errorf("it says %v", err)
	}
	d.take("slow")
	d.until("it is cleaned up", func() bool { return d.has("gone", wire.Got) })
}

// An app that did not end well leaves the VPN connected, and its provider counts
// that.
func TestAVPNThatWasLeftGoes(t *testing.T) {
	d := newDockerTest(t)
	d.withVPN()
	const drops = "docker rm --force --volumes workmate-vpn"
	d.say("s", wire.Sandbox)
	d.until("the VPN is tried", func() bool { return d.called("docker create ") == 1 && d.vpnState()["busy"] == false })
	d.until("earlier ones are removed", func() bool { return d.called("docker builder prune") == 2 })
	d.opt.Agent.Stop("s")
	d.until("its sandbox has ended", func() bool { return len(d.boxNames()) == 0 && len(d.opt.Agent.Memory()) == 0 })
	calls := d.called(drops)
	d.starts(func() { d.until("it is removed", func() bool { return d.called(drops) == calls+1 }) })
	d.starts(func() { time.Sleep(300 * time.Millisecond) })
	if n := d.called(drops); n != calls+1 {
		t.Errorf("each start asks Docker again: %d times", n-calls)
	}
}

// From a new file on nothing leaves through the old one.
func TestAnotherVPNAfterTheFirstUse(t *testing.T) {
	d := newDockerTest(t)
	d.withVPN()
	d.say("s", wire.Sandbox)
	tried := func(n int) func() bool {
		return func() bool { return d.called("docker create ") == n && d.vpnState()["busy"] == false }
	}
	d.until("the VPN is tried", tried(1))
	old, err := d.tunnel()
	if err != nil {
		t.Fatal(err)
	}
	next := write(t, strings.ReplaceAll(aVPN, "203.0.113.1", "203.0.113.2"), t.TempDir(), "next.conf")
	if err := d.SetVPN(next); err != nil {
		t.Fatal(err)
	}
	d.until("the new one is tried", tried(2))
	if now, err := d.tunnel(); err != nil || now == old {
		t.Errorf("it still has the old one: %v", err)
	}
	if b, _ := os.ReadFile(d.vpnFile()); !strings.Contains(string(b), "203.0.113.2") || d.vpnState()["name"] != "next.conf" {
		t.Errorf("the window hears %v", d.vpnState())
	}
}
