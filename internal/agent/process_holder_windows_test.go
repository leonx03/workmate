package agent

import (
	"bufio"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/leonx03/workmate/internal/holder"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/wire"
	"golang.org/x/sys/windows"
)

// ---- The holder of a test ----

var program = sync.OnceValues(func() ([]byte, error) { return packed.Build("../..") })

// switched is a host whose agents start in the real holder as long as it is on.
type switched struct {
	*Host
	t    *testing.T
	on   atomic.Bool
	file string
	gone atomic.Int32 // how many holders ended
	asks atomic.Int32 // how often the program was asked for

	mu     sync.Mutex
	why    string
	events []wire.Event
}

func withHolder(t *testing.T, h *Host) *switched {
	t.Helper()
	b, err := program()
	if err != nil {
		t.Fatal(err)
	}
	x := &switched{Host: h, t: t, file: filepath.Join(t.TempDir(), "workmate-holder.exe")}
	if err := os.WriteFile(x.file, b, 0o700); err != nil {
		t.Fatal(err)
	}
	x.on.Store(true)
	h.Holder = Holder{On: x.on.Load, Gone: func() { x.gone.Add(1) }, Says: func(why string) {
		x.mu.Lock()
		defer x.mu.Unlock()
		x.why = why
	}, File: func() (string, func(), error) { x.asks.Add(1); return x.file, func() {}, nil }}
	if InSession() { // then the holder lets nobody in who is in the real job object
		h.Holder.Sessions = fmt.Sprintf(`Local\workmate-test-%x`, rand.Uint64())
	}
	if h.Emit == nil {
		h.Emit = func(_ string, ev wire.Event) {
			x.mu.Lock()
			defer x.mu.Unlock()
			x.events = append(x.events, ev)
		}
	}
	t.Cleanup(func() {
		h.Close()
		x.until("the holder is gone", func() bool { // Windows keeps the file of a program that runs
			err := os.Remove(x.file)
			return err == nil || errors.Is(err, os.ErrNotExist)
		})
	})
	return x
}

func (x *switched) problem() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.why
}

func (x *switched) until(what string, ok func() bool) {
	x.t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			x.t.Fatalf("waited in vain: %s; the holder says %q", what, x.problem())
		}
	}
}

func (x *switched) stopped() (all []wire.Event) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, ev := range x.events {
		if ev.Kind == wire.Stopped {
			all = append(all, ev)
		}
	}
	return all
}

// inside says whether the agent of a session runs in the holder.
func (x *switched) inside(session string) bool {
	r := x.get(session)
	if r == nil {
		return false
	}
	p, ok := r.group.(*housed)
	if ok {
		_, ok = p.process.(*remote)
	}
	return ok
}

// pid is the number of the holder.
func (x *switched) pid() uint32 {
	x.t.Helper()
	x.holding.mu.Lock()
	defer x.holding.mu.Unlock()
	if x.holding.link == nil {
		x.t.Fatal("no holder is linked: ", x.why)
	}
	all, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		x.t.Fatal(err)
	}
	defer windows.CloseHandle(all)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for err = windows.Process32First(all, &p); err == nil; err = windows.Process32Next(all, &p) {
		if p.ParentProcessID == uint32(os.Getpid()) && windows.UTF16ToString(p.ExeFile[:]) == filepath.Base(x.file) && runsFromFile(p.ProcessID, x.file) {
			return p.ProcessID
		}
	}
	x.t.Fatal("the holder is not there")
	return 0
}

func runsFromFile(pid uint32, file string) bool {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(p)
	name := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(name))
	if windows.QueryFullProcessImageName(p, 0, &name[0], &n) != nil {
		return false
	}
	a, err1 := os.Stat(windows.UTF16ToString(name[:n]))
	b, err2 := os.Stat(file)
	return err1 == nil && err2 == nil && os.SameFile(a, b)
}

func terminate(t *testing.T, pid uint32) {
	t.Helper()
	p, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(p)
	if err := windows.TerminateProcess(p, 1); err != nil {
		t.Fatal(err)
	}
}

// watched holds programs open, so that their numbers stay theirs.
type watched []windows.Handle

func watches(t *testing.T, pids map[int]bool) (w watched) {
	t.Helper()
	for pid := range pids {
		if p, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid)); err == nil {
			w = append(w, p)
			t.Cleanup(func() { windows.CloseHandle(p) })
		}
	}
	if len(w) == 0 {
		t.Fatalf("no program to watch in %v", pids)
	}
	return w
}

func (w watched) ends(t *testing.T) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for _, p := range w {
		if got, _ := windows.WaitForSingleObject(p, uint32(max(0, time.Until(end).Milliseconds()))); got != windows.WAIT_OBJECT_0 {
			t.Error("something still runs after 5 seconds")
		}
	}
}

// ---- The tests ----

// What counts for an agent that this program started counts for one in the holder.
func TestEachProcessInTheHolder(t *testing.T) {
	x := withHolder(t, &Host{Mark: "test"})
	before := made
	t.Cleanup(func() { made = before })
	made = func(c *exec.Cmd) process {
		if c.Err != nil { // Go knows already that there is no such program
			return before(c)
		}
		x.getHolder()
		p, ok := x.inHolder(c)
		if !ok {
			t.Fatalf("it does not start in the holder: %s", x.problem())
		}
		return p
	}
	for name, test := range map[string]func(*testing.T){
		"it says and hears":         TestAProcess,
		"it ends with all of it":    TestAProcessEndsWithItsChildren,
		"a write that is cut off":   TestAWriteThatIsCutOff,
		"its memory":                TestMemoryOfEachKind,
		"one that does not start":   TestAProcessThatDoesNotStart,
		"the limit of its memory":   limitInTheHolder,
		"what it says is let go of": saysMuch,
	} {
		t.Run(name, test)
	}
	if x.asks.Load() != 1 {
		t.Errorf("%d holders were started for all of them", x.asks.Load())
	}
}

func limitInTheHolder(t *testing.T) {
	c := exec.Command(thisProgram(), "-test.run", "^TestWindowsHoldsTheLimit$")
	c.Env = append(os.Environ(), "WORKMATE_TEST_GREEDY=1")
	p := made(c)
	getsLittle(t, p.(*housed).own)
	if err := p.start(); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.(*housed).process.(*remote); !ok {
		t.Fatal("it does not run in the holder")
	}
	p.started()
	defer func() { p.kill(); p.wait() }()
	p.Write([]byte("\n"))
	n := uint64(0)
	fmt.Fscan(bufio.NewReader(p), &n)
	got := n * greedyChunk
	use, _ := p.memory()
	m, err := memory.Now()
	if err != nil {
		t.Fatal(err)
	}
	if got == 0 || got > greedyLimit || got < min(greedyLimit, m.Free)/2 || use < got {
		t.Errorf("it got %d MB, counts as %d MB, and the limit is %d MB", got>>20, use>>20, greedyLimit>>20)
	}
}

// The holder keeps only a few megabytes of what was not handled. So much more only comes
// through if it hears of each line that it was.
func saysMuch(t *testing.T) {
	c := exec.Command(thisProgram(), "-test.run", "^TestAProcess$")
	c.Env = append(os.Environ(), "WORKMATE_TEST_PROCESS=much")
	p := made(c)
	if err := p.start(); err != nil {
		t.Fatal(err)
	}
	h := &Host{Emit: func(string, wire.Event) {}}
	r := &run{host: h, session: "s", group: p, feed: &feed{to: p}, p: quick{}, asks: map[string]question{}, gone: make(chan struct{})}
	r.stdin = r.feed
	h.all = map[string]*run{"s": r}
	go r.read(p)
	select {
	case <-r.gone:
	case <-time.After(30 * time.Second):
		p.kill()
		t.Fatal("it waits for ever")
	}
	if r.heard != much*muchLine {
		t.Errorf("%d bytes were handled, and not %d", r.heard, much*muchLine)
	}
}

// Off, or without a holder at all, there is no program and nobody asks for its file.
func TestOffMeansNoHolder(t *testing.T) {
	x := working(t)
	x.on.Store(false)
	x.sends("one")
	x.until("it works", func() bool { return len(x.Live()) == 1 })
	if x.asks.Load() != 0 || x.holding.link != nil || x.inside("one") {
		t.Errorf("there is a holder: asked %d times", x.asks.Load())
	}
	x.on.Store(true)
	x.sends("two")
	if !x.inside("two") || x.inside("one") {
		t.Errorf("it does not count for the agent that starts after that: %q", x.problem())
	}
	// Both kinds beside each other count, and stop by themselves.
	if use := x.Memory(); use["one"] == 0 || use["two"] == 0 {
		t.Errorf("they use %v", use)
	}
	one, two := x.get("one"), x.get("two")
	all, _ := one.programs()
	first := watches(t, all)
	all, _ = two.programs()
	second := watches(t, all)
	x.Stop("one")
	first.ends(t)
	if !x.Working("two") {
		t.Error("the other one stopped too")
	}
	x.on.Store(false)
	x.LeaveHolder()
	if x.holding.link == nil || !x.Working("two") {
		t.Error("switched off, it ends what still works there")
	}
	x.Stop("two")
	second.ends(t)
	x.until("the holder goes with the last one", func() bool { return x.gone.Load() == 1 })
}

// working is a host with an agent that stays at work.
func working(t *testing.T) *switched {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return withHolder(t, &Host{Claude: self, Mark: "test", Env: []string{triesIn + "=" + t.TempDir()}})
}

func (x *switched) sends(session string) {
	x.t.Helper()
	dir := x.t.TempDir()
	if err := x.Send(Job{Session: session, Message: "m", Folder: dir, Account: Account{ID: "a", Kind: wire.Claude, Dir: dir}}, "hello"); err != nil {
		x.t.Fatal(err)
	}
}

// A program that an agent in the holder starts can tell that a session did.
func TestASessionInTheHolderCanBeTold(t *testing.T) {
	self, _ := os.Executable()
	dir := t.TempDir()
	x := withHolder(t, &Host{Claude: self, Mark: "test", Env: []string{triesIn + "=" + dir}})
	x.sends("s")
	if !x.inside("s") {
		t.Fatal(x.problem())
	}
	for name := range ways {
		if got := found(t, filepath.Join(dir, name)); got != "true" {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// Whatever is wrong with the holder, the agent starts all the same, and it says why.
func TestAHolderThatDoesNotStart(t *testing.T) {
	t.Parallel()
	for name, x := range map[string]struct {
		breaks func(t *testing.T, x *switched)
		says   string
	}{
		"there is no file": {func(t *testing.T, x *switched) {
			x.Holder.File = func() (string, func(), error) { return "", nil, errors.New("the disk is full") }
		}, "the disk is full"},
		"it is no program":  {func(t *testing.T, x *switched) { overwrite(t, x.file, []byte("not a program")) }, "the holder did not start"},
		"it is another one": {func(t *testing.T, x *switched) { overwrite(t, x.file, itself(t)) }, "the holder did not start"},
		"it says nothing":   {func(t *testing.T, x *switched) { overwrite(t, x.file, itself(t)); overwrite(t, x.file+silent, nil) }, "takes too long"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := working(t)
			x.breaks(t, h)
			began := time.Now()
			h.sends("s")
			if took := time.Since(began); took > holdTime+5*time.Second {
				t.Errorf("the message waited %v", took)
			}
			if h.inside("s") || !h.Working("s") || !strings.Contains(h.problem(), x.says) {
				t.Errorf("at work %v, and it says %q", h.Working("s"), h.problem())
			}
			began = time.Now()
			h.sends("another")
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("the next one waited %v too", took)
			}
		})
	}
}

func overwrite(t *testing.T, file string, b []byte) {
	t.Helper()
	if err := os.WriteFile(file, b, 0o700); err != nil {
		t.Fatal(err)
	}
}

func itself(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The holder is ended hard while agents work. All in it ends, and each session tells it as
// that of an agent that ended by itself. The next message gets an agent the usual way.
func TestTheHolderEndsHard(t *testing.T) {
	x := working(t)
	x.sends("one")
	x.sends("two")
	pids := map[int]bool{}
	for _, s := range []string{"one", "two"} {
		all, ok := x.get(s).programs()
		if !ok || !x.inside(s) {
			t.Fatalf("%s is not in the holder: %q", s, x.problem())
		}
		for id := range all {
			pids[id] = true
		}
	}
	w := watches(t, pids)
	terminate(t, x.pid())
	w.ends(t)
	x.until("both sessions say it", func() bool { return len(x.stopped()) == 2 })
	for _, ev := range x.stopped() {
		if ev.Cut != wire.CutOff || !strings.Contains(ev.Text, holder.ErrGone.Error()) {
			t.Errorf("%+v", ev)
		}
	}
	x.until("it says why", func() bool { return strings.Contains(x.problem(), "ended") })
	x.sends("one")
	if x.inside("one") || !x.Working("one") {
		t.Errorf("the next message: %q", x.problem())
	}
}

// A holder that something holds up: no session waits for it for long, and after the end of
// Workmate nothing in it is left.
func TestAHolderThatHangs(t *testing.T) {
	t.Parallel()
	x := working(t)
	x.sends("one")
	all, ok := x.get("one").programs()
	if !ok || !x.inside("one") {
		t.Fatalf("it is not in the holder: %q", x.problem())
	}
	w := watches(t, all)
	hangs(t, x.pid())
	began := time.Now()
	if _, ok := x.get("one").programs(); ok || time.Since(began) > 2*askTime {
		t.Errorf("it says what runs after %v", time.Since(began))
	}
	began = time.Now()
	x.sends("two")
	if took := time.Since(began); x.inside("two") || !x.Working("two") || took > holdTime+2*askTime || !strings.Contains(x.problem(), "does not answer") {
		t.Errorf("after %v: %q", took, x.problem())
	}
	began = time.Now()
	x.Close()
	t.Logf("it closed in %v", time.Since(began))
	w.ends(t)
}

// The holder hangs with a large message on its way. Letting an agent go, looking what works
// and closing come back all the same, and sessions elsewhere go on.
func TestAHolderThatHangsDuringAMessage(t *testing.T) {
	t.Parallel()
	x := working(t)
	x.on.Store(false)
	x.sends("elsewhere")
	x.on.Store(true)
	pids := map[int]bool{}
	for _, s := range []string{"writes", "goes"} {
		x.sends(s)
		all, ok := x.get(s).programs()
		if !ok || !x.inside(s) {
			t.Fatalf("%s is not in the holder: %q", s, x.problem())
		}
		for id := range all {
			pids[id] = true
		}
	}
	w := watches(t, pids)
	hangs(t, x.pid())
	x.get("writes").feed.Write(make([]byte, 4<<20))
	quick := func(what string, most time.Duration, do func()) {
		t.Helper()
		over, began := make(chan struct{}), time.Now()
		go func() { do(); close(over) }()
		select {
		case <-over:
			if took := time.Since(began); took > most {
				t.Errorf("%s took %v", what, took)
			}
		case <-time.After(4 * most):
			t.Fatalf("%s still waits after %v", what, time.Since(began))
		}
	}
	r := x.get("goes")
	quick("letting an agent go", time.Second, func() {
		x.Host.mu.Lock() // as in Trim, so all sessions wait for this
		defer x.Host.mu.Unlock()
		r.mu.Lock()
		defer r.mu.Unlock()
		r.turns, r.begun = 0, false
		if !r.restLocked("") {
			t.Error("it does not go")
		}
	})
	quick("looking what works", time.Second, func() {
		if all := x.Live(); len(all) != 2 {
			t.Errorf("at work are %q", all)
		}
	})
	quick("a message elsewhere", 2*time.Second, func() { x.sends("elsewhere") })
	quick("ending the one that writes", askTime+time.Second, func() { x.End("writes", "x") })
	quick("closing", closeTime+3*time.Second, x.Close)
	w.ends(t)
}

// Workmate closes while something holds up the sessions. The holder ends without them.
func TestClosingWaitsForNoSession(t *testing.T) {
	t.Parallel()
	x := working(t)
	x.sends("one")
	all, ok := x.get("one").programs()
	if !ok || !x.inside("one") {
		t.Fatalf("it is not in the holder: %q", x.problem())
	}
	w := watches(t, all)
	hangs(t, x.pid())
	x.Host.mu.Lock()
	over := make(chan struct{})
	go func() { x.Close(); close(over) }()
	w.ends(t)
	x.Host.mu.Unlock()
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		t.Error("it still closes")
	}
}

// hangs stops all that a program does. It is ended with the test, also if that fails.
func hangs(t *testing.T, pid uint32) {
	t.Helper()
	p, err := windows.OpenProcess(windows.PROCESS_SUSPEND_RESUME|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.TerminateProcess(p, 1); windows.CloseHandle(p) })
	if got, _, _ := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtSuspendProcess").Call(uintptr(p)); got != 0 {
		t.Fatalf("it does not hang: %x", got)
	}
}

// If the holder goes while a message is on its way, the agent can have it. So it counts as
// one that came, and no other agent gets it too.
func TestAMessageThatNobodyIsSureOf(t *testing.T) {
	x := withHolder(t, &Host{Mark: "test"})
	x.getHolder()
	c := exec.Command(thisProgram(), "-test.run", "^TestAProcess$")
	c.Env = append(os.Environ(), "WORKMATE_TEST_PROCESS=sips")
	p, ok := x.inHolder(c)
	if !ok {
		t.Fatal(x.problem())
	}
	if err := p.start(); err != nil {
		t.Fatal(err)
	}
	f := &feed{to: p}
	f.fresh.Store(true)
	const size = 4 << 20
	f.Write(make([]byte, size))                                                            // more than fits in any pipe
	if got, err := bufio.NewReader(p).ReadString('\n'); strings.TrimSpace(got) != "read" { // so the rest is on its way
		t.Fatalf("it says %q, %v", got, err)
	}
	terminate(t, x.pid())
	p.wait()
	if f.lacks(size) {
		t.Error("another agent gets it too")
	}
	if _, err := p.Write([]byte("late\n")); err == nil {
		t.Error("a write after that went well")
	}
}
