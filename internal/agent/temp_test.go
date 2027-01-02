package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// The names that a program looks at are all there once, and nothing else changes.
func TestTheTemporaryFolderInTheEnvironment(t *testing.T) {
	for name, x := range map[string]struct {
		kind    string
		windows bool
		dir     string
		env     []string
		want    []string
	}{
		"Claude Code on Windows":       {wire.Claude, true, "D", []string{"A=1", "TEMP=t", "TMP=t"}, []string{"A=1", "TEMP=D", "TMP=D", "CLAUDE_CODE_TMPDIR=D"}},
		"an own model on Windows":      {wire.Own, true, "D", []string{"TEMP=t"}, []string{"TEMP=D", "TMP=D", "CLAUDE_CODE_TMPDIR=D"}},
		"Codex on Windows":             {wire.OpenAI, true, "D", []string{"TEMP=t", "TMP=t"}, []string{"TEMP=D", "TMP=D"}},
		"other capitals on Windows":    {wire.Claude, true, "D", []string{"Temp=t", "tmp=t", "TEMP=u", "TmpDir=t", "claude_code_tmpdir=t"}, []string{"TEMP=D", "TMP=D", "TMPDIR=D", "CLAUDE_CODE_TMPDIR=D"}},
		"TMPDIR was set on Windows":    {wire.OpenAI, true, "D", []string{"TMPDIR=t"}, []string{"TEMP=D", "TMP=D", "TMPDIR=D"}},
		"it was empty on Windows":      {wire.OpenAI, true, "D", []string{"TMPDIR="}, []string{"TMPDIR=", "TEMP=D", "TMP=D"}},
		"Claude Code elsewhere":        {wire.Claude, false, "/d", []string{"TMPDIR=/t", "TEMP=/t", "tmpdir=/t"}, []string{"TEMP=/t", "tmpdir=/t", "TMPDIR=/d", "CLAUDE_CODE_TMPDIR=/d"}},
		"Codex elsewhere":              {wire.OpenAI, false, "/d", []string{"CLAUDE_CODE_TMPDIR=/t"}, []string{"CLAUDE_CODE_TMPDIR=/t", "TMPDIR=/d"}},
		"the ordinary one":             {wire.Claude, false, "", []string{"TMPDIR=/t", "CLAUDE_CODE_TMPDIR=/u"}, []string{"TMPDIR=/t", "CLAUDE_CODE_TMPDIR=/u"}},
		"the ordinary one, on Windows": {wire.Claude, true, "", []string{"Temp=t", "TEMP=u"}, []string{"Temp=t", "TEMP=u"}},
	} {
		was := slices.Clone(x.env)
		if got := withTemp(x.env, x.kind, x.dir, x.windows); !slices.Equal(got, x.want) {
			t.Errorf("%s: %q, want %q", name, got, x.want)
		}
		if !slices.Equal(x.env, was) {
			t.Errorf("%s: it changed what it got", name)
		}
	}
}

// temped is a stage with a session that has a temporary folder of its own.
type temped struct {
	*stage
	job  Job
	envs [][]string // of the agents that started
	asks atomic.Int32
	gets func(nth int32) string
}

func newTemped(t *testing.T, kind string, gets func(int32) string) *temped {
	x := &temped{stage: newStage(t), gets: gets}
	made := x.h.trial.made
	x.h.trial.made = func(p process) process {
		x.envs = append(x.envs, p.(*group).cmd.Env)
		return made(p)
	}
	x.job = Job{Session: "s", Message: "1", Folder: t.TempDir(), Account: Account{ID: "a", Kind: kind}, Model: "m", Notes: "be kind", Temp: func() string {
		x.until("it is made without the lock that all sessions need", x.h.mu.TryLock)
		x.h.mu.Unlock()
		return x.gets(x.asks.Add(1))
	}}
	return x
}

func (x *temped) give(id string) {
	x.t.Helper()
	x.job.Message = id
	if err := x.h.Send(x.job, "say "+id); err != nil {
		x.t.Fatal(err)
	}
}

// has gives the values of a variable in the environment of the last agent that started.
func (x *temped) has(name string) (all []string) {
	for _, e := range x.envs[len(x.envs)-1] {
		if have, v, _ := strings.Cut(e, "="); have == name || runtime.GOOS == "windows" && strings.EqualFold(have, name) {
			all = append(all, v)
		}
	}
	return all
}

func mainTemp() string {
	if runtime.GOOS == "windows" {
		return "TEMP"
	}
	return "TMPDIR"
}

var allKinds = []string{wire.Claude, wire.Own, wire.OpenAI}

// Each start asks for the folder, and only a start. What the agent has stays with it.
func TestEachStartAsksForItsTemporaryFolder(t *testing.T) {
	t.Setenv(mainTemp(), t.TempDir())
	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			x := newTemped(t, kind, func(n int32) string { return fmt.Sprint("/own/", n) })
			x.give("1")
			x.give("2") // goes to the same agent
			r := x.h.get("s")
			if x.asks.Load() != 1 || r.temp != "/own/1" || !slices.Equal(x.has(mainTemp()), []string{"/own/1"}) {
				t.Fatalf("asked %d times, it has %q and %q", x.asks.Load(), r.temp, x.has(mainTemp()))
			}
			if want := map[bool][]string{true: {"/own/1"}}[kind != wire.OpenAI]; !slices.Equal(x.has("CLAUDE_CODE_TMPDIR"), want) {
				t.Errorf("for Claude Code itself: %q", x.has("CLAUDE_CODE_TMPDIR"))
			}
			x.h.Stop("s")
			x.until("it is gone", func() bool { return x.h.get("s") == nil })
			x.give("3")
			if r := x.h.get("s"); x.asks.Load() != 2 || r.temp != "/own/2" || !slices.Equal(x.has(mainTemp()), []string{"/own/2"}) {
				t.Errorf("the next one: asked %d times, it has %q", x.asks.Load(), r.temp)
			}
		})
	}
}

// Without one the agent starts just as before.
func TestAnAgentWithTheOrdinaryTemporaryFolder(t *testing.T) {
	ordinary := t.TempDir()
	t.Setenv(mainTemp(), ordinary)
	for _, kind := range allKinds {
		x := newTemped(t, kind, func(int32) string { return "" })
		x.give("1")
		r := x.h.get("s")
		if x.asks.Load() != 1 || r.temp != "" || !slices.Equal(x.has(mainTemp()), []string{ordinary}) || len(x.has("CLAUDE_CODE_TMPDIR")) > 0 {
			t.Errorf("%s: %q, %q", kind, r.temp, x.has(mainTemp()))
		}
	}
}

// boxPlace is a sandbox that keeps what its agent would get.
type boxPlace struct {
	noPlace
	env []string
}

func (b *boxPlace) Agent(_ context.Context, _ string, env []string, _ ...string) (*exec.Cmd, error) {
	b.env = env
	return exec.Command("made-up"), nil
}

// A sandbox has a folder of its own already, so nobody asks for one, whatever its job says.
func TestASandboxGetsNoTemporaryFolder(t *testing.T) {
	for _, kind := range allKinds {
		x, b := newTemped(t, kind, func(int32) string { return "/own" }), &boxPlace{}
		x.job.Boxed, x.job.Box = true, b
		x.give("1")
		r := x.h.get("s")
		if x.asks.Load() != 0 || r.temp != "" || len(b.env) == 0 {
			t.Errorf("%s: asked %d times, %q, %q", kind, x.asks.Load(), r.temp, b.env)
		}
		for _, e := range b.env {
			if name, _, _ := strings.Cut(e, "="); slices.Contains([]string{"TEMP", "TMP", "TMPDIR", "CLAUDE_CODE_TMPDIR"}, strings.ToUpper(name)) {
				t.Errorf("%s: it gets %s", kind, e)
			}
		}
	}
}

// What starts for an account has no session: looking at it, its sign-in and its update.
func TestWhatHasNoSessionKeepsTheOrdinaryTemporaryFolder(t *testing.T) {
	ordinary := t.TempDir()
	t.Setenv(mainTemp(), ordinary)
	h := &Host{Claude: "made-up", Codex: "made-up"}
	for _, kind := range allKinds {
		c, err := h.command(t.Context(), Account{Kind: kind}, "update")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(c.Env, mainTemp()+"="+ordinary) || slices.ContainsFunc(c.Env, func(e string) bool { return strings.HasPrefix(e, "CLAUDE_CODE_TMPDIR=") }) {
			t.Errorf("%s: %q", kind, c.Env)
		}
	}
}

// A slow disk holds up this session, and no other one.
func TestASlowTemporaryFolderHoldsUpNobodyElse(t *testing.T) {
	goes := make(chan struct{})
	x := newTemped(t, wire.Claude, func(int32) string { <-goes; return "/own" })
	over := make(chan error)
	go func() { over <- x.h.Send(x.job, "go") }()
	x.until("it is asked", func() bool { return x.asks.Load() == 1 })
	other := Job{Session: "other", Message: "2", Folder: t.TempDir(), Account: x.job.Account, Model: "m"}
	began := time.Now()
	if err := x.h.Send(other, "go"); err != nil || x.h.get("other") == nil || time.Since(began) > 5*time.Second {
		t.Errorf("the other one: %v after %v", err, time.Since(began))
	}
	if x.h.get("s") != nil {
		t.Error("it started without its folder")
	}
	close(goes)
	if err := <-over; err != nil || x.h.get("s").temp != "/own" {
		t.Errorf("%v", err)
	}
	x.h.Stop("other")
}

// An agent that ends before it took its message gives that to a new one, and that start asks too.
func TestANewAgentForAMessageAsksForItsTemporaryFolder(t *testing.T) {
	h, end := ends(t, "leaves", filepath.Join(t.TempDir(), "heard"))
	var asks atomic.Int32
	job := Job{Session: "s", Folder: t.TempDir(), Account: Account{ID: "x", Kind: wire.Claude}, Temp: func() string {
		if !h.mu.TryLock() {
			t.Error("it is made under the lock that all sessions need")
		} else {
			h.mu.Unlock()
		}
		return fmt.Sprint("/own/", asks.Add(1))
	}}
	for i, text := range []string{"one", "two"} {
		job.Message = text
		if err := h.Send(job, text+strings.Repeat(" long", 200<<10)); err != nil {
			t.Fatal(err)
		}
		if got := end(); got != wire.Done {
			t.Fatalf("%s ended with %q", text, got)
		}
		if r, want := h.get("s"), fmt.Sprint("/own/", i+1); r == nil || r.temp != want || int(asks.Load()) != i+1 {
			t.Errorf("after %s: asked %d times, and not %s", text, asks.Load(), want)
		}
	}
}

// What an agent asks is judged with the folder that it has, also once another app goes on with it.
func TestAnActionNamesTheTemporaryFolderOfItsAgent(t *testing.T) {
	for _, temp := range []string{"", "/own"} {
		p := parted(t, isOver)
		p.run().temp = temp
		state, why := p.run().letGo(0)
		if why != "" {
			t.Fatal(why)
		}
		got := []string{}
		h := p.app()
		h.Decide = func(_ string, a Action) string { got = append(got, "decide "+a.Temp); return wire.Asks }
		h.Kinds = func(_ string, a Action) []string { got = append(got, "kinds "+a.Temp); return nil }
		h.Why = func(_ string, a Action) string { got = append(got, "why "+a.Temp); return "" }
		r, err := h.unpack(state, mine, nil, p.view)
		if err != nil {
			t.Fatal(err)
		}
		a := Action{What: wire.Run, Command: "x", Temp: "/of-another"} // nobody but the run says it
		r.decide(a)
		r.kinds(a)
		r.why(a)
		if want := []string{"decide " + temp, "kinds " + temp, "why " + temp}; !slices.Equal(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// The state of an older app has no word of it, and then the agent has the ordinary folder. One
// without a folder of its own is packed as an older app does it, so that one can read it too.
func TestAStateFromBeforeTemporaryFolders(t *testing.T) {
	both(t, func(t *testing.T, kind string) {
		r := full(&Host{}, kind)
		r.temp = ""
		old, _, err := r.pack()
		if err != nil || bytes.Contains(old.data, []byte(`"Temp"`)) {
			t.Fatalf("%v, or an older app would not know a field", err)
		}
		n, err := (&Host{}).unpack(old, ownAccount, nil, &view{})
		if err != nil || n.temp != "" {
			t.Fatalf("%v, %q", err, n.temp)
		}
		r.temp = "/own"
		with, _, err := r.pack()
		if err != nil {
			t.Fatal(err)
		}
		// That is the only thing that is new.
		_, body, _ := bytes.Cut(with.data, []byte("\n"))
		var m map[string]json.RawMessage
		json.Unmarshal(body, &m)
		if string(m["Temp"]) != `"/own"` {
			t.Fatalf("it has %s", m["Temp"])
		}
		delete(m, "Temp")
		body, _ = json.Marshal(m)
		sum := sha256.Sum256(body)
		with.data = append(fmt.Appendf(nil, "%s %d %s\n", stateMark, states.own, hex.EncodeToString(sum[:])), body...)
		if n, err = (&Host{}).unpack(with, ownAccount, nil, &view{}); err != nil {
			t.Fatal(err)
		}
		if again, _, err := n.pack(); err != nil || !bytes.Equal(again.data, old.data) {
			t.Errorf("more than that differs: %v", err)
		}
	})
}

// A real program finds its folder there, also on Windows when the computer wrote a name in its own way.
func TestAProgramFindsItsTemporaryFolder(t *testing.T) {
	if os.Getenv("CHECK_TEMP") != "" {
		f, err := os.CreateTemp("", "x")
		if err != nil {
			os.Exit(1)
		}
		f.Close()
		fmt.Print(f.Name())
		os.Exit(0)
	}
	own := filepath.Join(t.TempDir(), "own")
	if err := os.Mkdir(own, 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(self, "-test.run=^TestAProgramFindsItsTemporaryFolder$")
	c.Env = withTemp(append(os.Environ(), "Temp="+t.TempDir(), "tmp="+t.TempDir(), "CHECK_TEMP=1"), wire.Claude, own, runtime.GOOS == "windows")
	out, err := c.Output()
	if err != nil || filepath.Dir(string(out)) != own {
		t.Errorf("%v: %q is not in %s", err, out, own)
	}
}
