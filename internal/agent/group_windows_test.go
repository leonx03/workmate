package agent

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/memory"
	"golang.org/x/sys/windows"
)

// The limit is small in a test: what is only reserved counts as in use for the whole
// computer too. A greedy program asks for this much at a time, and in the end for twice the limit.
const greedyChunk, greedyLimit = 16 << 20, 512 << 20

// getsLittle gives an agent that small limit, and looks which one it had.
func getsLittle(t *testing.T, g *group) {
	t.Helper()
	m, err := memory.Now()
	if err != nil {
		t.Fatal(err)
	}
	if want := max(m.Total/2, 4<<30); g.most != want {
		t.Errorf("an agent may use %d MB, and not %d", g.most>>20, want>>20)
	}
	g.most = greedyLimit
}

// Windows itself refuses an agent more memory than its limit.
func TestWindowsHoldsTheLimit(t *testing.T) {
	if os.Getenv("WORKMATE_TEST_GREEDY") != "" {
		bufio.NewReader(os.Stdin).ReadString('\n')
		n := 0
		for n < 2*greedyLimit/greedyChunk { // so it takes little, also if nothing holds it back
			if _, err := windows.VirtualAlloc(0, greedyChunk, windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE); err != nil {
				break
			}
			n++
		}
		fmt.Println(n)
		bufio.NewReader(os.Stdin).ReadString('\n')
		os.Exit(0)
	}
	m, err := memory.Now()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(thisProgram(), "-test.run", "^TestWindowsHoldsTheLimit$")
	c.Env = append(os.Environ(), "WORKMATE_TEST_GREEDY=1")
	in, _ := c.StdinPipe()
	out, _ := c.StdoutPipe()
	g := newGroup(c, "")
	getsLittle(t, g)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	g.started()
	defer func() { g.kill(); c.Wait() }()
	fmt.Fprintln(in)
	n := 0
	fmt.Fscan(bufio.NewReader(out), &n)
	got := uint64(n) * greedyChunk
	use := used(map[string]*group{"s": g})["s"]
	t.Logf("limit %d MB, got %d MB, use %d MB, free %d MB", greedyLimit>>20, got>>20, use>>20, m.Free>>20)
	if got == 0 || got > greedyLimit || got < min(greedyLimit, m.Free)/2 {
		t.Errorf("it got %d MB", got>>20)
	}
	if use < got {
		t.Errorf("it counts as %d MB", use>>20)
	}
}

// What an agent starts at once is in its job too, also if this program is late to make that.
// Codex and Claude Code from npm are scripts, that do nothing but start the real program.
func TestWhatStartsAtOnceEndsToo(t *testing.T) {
	c := exec.Command(thisProgram(), "-test.run", "^TestAProcess$")
	c.Env = append(os.Environ(), "WORKMATE_TEST_PROCESS=parent")
	g := newGroup(c, "")
	if err := g.start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // a busy computer
	g.started()
	defer g.kill()
	out := bufio.NewReader(g)
	if got, err := out.ReadString('\n'); strings.TrimSpace(got) != "here" {
		t.Fatalf("the child said %q, %v", got, err)
	}
	g.kill()
	end := make(chan struct{})
	go func() { // the child holds this open as long as it is there
		io.Copy(io.Discard, out)
		close(end)
	}()
	select {
	case <-end:
		g.wait()
	case <-time.After(10 * time.Second):
		t.Error("what it started goes on after its end")
	}
}

// The first measure of a process looks up the function of Windows, and that can
// move the stack. Each depth needs a process of its own, which measures itself.
func TestTheFirstMeasureHoldsWhenTheStackMoves(t *testing.T) {
	if depth, err := strconv.Atoi(os.Getenv("WORKMATE_TEST_DEPTH")); err == nil {
		self, err := os.FindProcess(os.Getpid())
		if err != nil {
			t.Fatal(err)
		}
		g := &group{cmd: &exec.Cmd{Process: self}}
		g.started()
		look := func() bool { return used(map[string]*group{"s": g})["s"] > 0 }
		if os.Getenv("WORKMATE_TEST_LOOK") == "programs" {
			look = func() bool { in, _ := g.programs(); return in[os.Getpid()] }
		}
		seen := make(chan bool)
		go func() { // a new one begins with a small stack
			atDepth(depth, func() { seen <- look() })
		}()
		if !<-seen {
			t.Error("it does not see itself")
		}
		return
	}
	try := func(look string, from, to int) {
		for depth := from; depth < to; depth += 3 { // it went wrong at a few depths in a row
			c := exec.Command(thisProgram(), "-test.run", "^TestTheFirstMeasureHoldsWhenTheStackMoves$")
			c.Env = append(os.Environ(), "WORKMATE_TEST_LOOK="+look, "WORKMATE_TEST_DEPTH="+strconv.Itoa(depth))
			if out, err := c.CombinedOutput(); err != nil {
				t.Errorf("%s at depth %d: %v\n%s", look, depth, err, out)
			}
		}
	}
	try("used", 0, 120)
	try("programs", 230, 330) // its list is large, so the stack moves only further on
}

//go:noinline
func atDepth(n int, f func()) byte {
	var pad [64]byte
	if n == 0 {
		f()
		return pad[0]
	}
	pad[n%64] = byte(n)
	return atDepth(n-1, f) + pad[(n+1)%64]
}
