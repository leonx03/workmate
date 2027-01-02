package agent

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// started starts this test program as an agent that does one of these:
//
//	echo    it says back each line, and at the end of those it complains and gives 3
//	deaf    it never reads anything
//	reads   it reads readsOnly bytes, says so, and stays without reading more
//	leaves  it reads as much, and ends
//	much    it says so many lines of that length, and ends
//	parent  it starts another one that says so and stays, and stays too
func started(t *testing.T, how string) (process, *bufio.Reader) {
	t.Helper()
	c := exec.Command(thisProgram(), "-test.run", "^TestAProcess$")
	c.Env = append(os.Environ(), "WORKMATE_TEST_PROCESS="+how)
	p := made(c)
	if err := p.start(); err != nil {
		t.Fatal(err)
	}
	p.started()
	t.Cleanup(p.kill)
	return p, bufio.NewReader(p)
}

const (
	readsOnly = 100_000
	much      = 3000 // lines, together far more than a holder keeps
	muchLine  = 10_000
)

// made makes the process of a command. Each test here also runs with one in the holder; see
// TestEachProcessInTheHolder.
var made = func(c *exec.Cmd) process { return newGroup(c, "test") }

func playProcess(how string) {
	switch how {
	case "reads", "leaves":
		io.CopyN(io.Discard, os.Stdin, readsOnly)
		fmt.Println("read")
		if how == "leaves" {
			os.Exit(0)
		}
	case "sips":
		os.Stdin.Read(make([]byte, 1))
		fmt.Println("read")
	case "echo":
		for in := bufio.NewScanner(os.Stdin); in.Scan(); {
			fmt.Println("heard", in.Text())
		}
		fmt.Fprintln(os.Stderr, "the first of it", strings.Repeat("x", 5000), "the last of it")
		os.Exit(3)
	case "much":
		line := []byte(strings.Repeat("x", muchLine-1) + "\n")
		for range much {
			os.Stdout.Write(line)
		}
		os.Exit(0)
	case "parent":
		c := exec.Command(thisProgram(), "-test.run", "^TestAProcess$")
		c.Env = append(os.Environ(), "WORKMATE_TEST_PROCESS=child")
		c.Stdout = os.Stdout
		c.Start()
	case "child":
		fmt.Println("here")
	}
	time.Sleep(time.Minute)
	os.Exit(0)
}

func TestAProcess(t *testing.T) {
	if how := os.Getenv("WORKMATE_TEST_PROCESS"); how != "" {
		playProcess(how)
	}
	p, out := started(t, "echo")
	if n, err := p.Write([]byte("hello\n")); n != 6 || err != nil {
		t.Errorf("it took %d, %v", n, err)
	}
	if got, err := out.ReadString('\n'); strings.TrimSpace(got) != "heard hello" {
		t.Errorf("it said %q, %v", got, err)
	}
	p.Close()
	ends := func(when string) {
		t.Helper()
		for range 2 {
			if n, err := p.Read(make([]byte, 10)); n != 0 || err != io.EOF {
				t.Errorf("%s: read %d, %v", when, n, err)
			}
		}
	}
	ends("after the end")
	x := p.wait()
	ends("after the wait")
	if x.code != 3 || x.err != "exit status 3" {
		t.Errorf("it ended with %d, %q", x.code, x.err)
	}
	if !strings.HasSuffix(x.last, "the last of it") || strings.Contains(x.last, "the first") || len(x.last) > 2000 {
		t.Errorf("of its errors is left: %q", x.last)
	}
	if _, err := p.Write([]byte("late\n")); err == nil {
		t.Error("a write after the end went well")
	}
}

func TestAProcessThatDoesNotStart(t *testing.T) {
	p := made(exec.Command(t.TempDir() + "/nothing"))
	if err := p.start(); err == nil || !strings.HasPrefix(err.Error(), "the agent did not start: ") {
		t.Errorf("it says %v", err)
	}
}

// What an agent started ends with it, also when only that is left to say anything.
func TestAProcessEndsWithItsChildren(t *testing.T) {
	p, out := started(t, "parent")
	if got, err := out.ReadString('\n'); strings.TrimSpace(got) != "here" {
		t.Fatalf("the child said %q, %v", got, err)
	}
	seen := runtime.GOOS == "windows" || runtime.GOOS == "linux"
	if all, ok := p.programs(); ok != seen || seen && len(all) < 2 {
		t.Errorf("it runs %v, %v", all, ok)
	}
	if n, ok := p.memory(); ok != seen || seen && n == 0 {
		t.Errorf("it uses %d, %v", n, ok)
	}
	p.kill()
	end := make(chan error, 1)
	go func() { // the child holds this open as long as it is there
		_, err := io.Copy(io.Discard, out)
		end <- err
	}()
	select {
	case err := <-end:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the child is still there")
	}
	if x := p.wait(); x.code == 0 || x.err == "" {
		t.Errorf("it ended with %d, %q", x.code, x.err)
	}
	p.kill()
	if all, ok := p.programs(); ok || len(all) > 0 {
		t.Errorf("there is still %v", all)
	}
}

func TestAWriteThatIsCutOff(t *testing.T) {
	for _, how := range []string{"reads", "leaves"} {
		p, out := started(t, how)
		wrote := make(chan struct{})
		go func() {
			defer close(wrote)
			const pipe = 64 << 10    // what the system itself can hold, which is in the input too
			b := make([]byte, 4<<20) // more than fits in any pipe
			if n, err := p.Write(b); n > readsOnly+pipe || err == nil {
				t.Errorf("%s: of %d it took %d, and the agent read %d, %v", how, len(b), n, readsOnly, err)
			}
		}()
		if got, err := out.ReadString('\n'); strings.TrimSpace(got) != "read" {
			t.Fatalf("%s: it said %q, %v", how, got, err)
		}
		if how == "reads" { // the write waits, and so does the next read
			time.AfterFunc(200*time.Millisecond, p.kill)
		}
		if got, err := out.ReadString('\n'); got != "" || err != io.EOF {
			t.Errorf("%s: after that it said %q, %v", how, got, err)
		}
		p.wait()
		select {
		case <-wrote:
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: the write still waits", how)
		}
	}
}

// elsewhere is a process of another kind. Only what the interface has can come from it.
type elsewhere struct {
	takes int // of all that is written, before it breaks
	ends  exit
	uses  uint64
}

func (e *elsewhere) start() error { return nil }
func (e *elsewhere) started()     {}
func (e *elsewhere) Read([]byte) (int, error) {
	return 0, io.EOF
}
func (e *elsewhere) Write(b []byte) (int, error) {
	n := min(e.takes, len(b))
	if e.takes -= n; n < len(b) {
		return n, errors.New("it broke")
	}
	return n, nil
}
func (e *elsewhere) Close() error                   { return nil }
func (e *elsewhere) wait() exit                     { return e.ends }
func (e *elsewhere) kill()                          {}
func (e *elsewhere) programs() (map[int]bool, bool) { return nil, false }
func (e *elsewhere) memory() (uint64, bool)         { return e.uses, e.uses > 0 }

// Of a message that was taken in part, what was taken counts, and the rest is lacking.
func TestAPartOfAMessage(t *testing.T) {
	f := &feed{to: &elsewhere{takes: 8}}
	if _, err := f.Write([]byte("first ")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("second")); err == nil {
		t.Error("a part went well")
	}
	for upto, want := range map[int64]bool{6: false, 8: false, 9: true, 12: true} {
		if got := f.lacks(upto); got != want {
			t.Errorf("of the first %d it lacks some: %v", upto, got)
		}
	}
}

func TestWhatAnEndSays(t *testing.T) {
	for _, x := range []struct {
		ends exit
		box  Place
		want string
	}{
		{exit{code: 1, err: "exit status 1", last: "no such model"}, nil, "no such model"},
		{exit{code: 1, err: "exit status 1"}, nil, "the agent stopped: exit status 1"},
		{exit{}, nil, "the agent stopped"},
		{exit{code: 137, err: "exit status 137", last: "Killed"}, nil, "Killed"},
		{exit{code: 137, err: "exit status 137", last: "Killed"}, &noPlace{}, "Something ended the agent at once. Most likely its sandbox ran out of memory."},
	} {
		p, got := &elsewhere{ends: x.ends}, ""
		h := &Host{Emit: func(_ string, ev wire.Event) {
			if ev.Kind == wire.Stopped {
				got = ev.Text
			}
		}}
		r := &run{host: h, session: "s", group: p, feed: &feed{to: p}, box: x.box, p: quick{}, turns: 1, begun: true, asks: map[string]question{}, gone: make(chan struct{})}
		r.stdin = r.feed
		h.all = map[string]*run{"s": r}
		r.read(p)
		if got != x.want {
			t.Errorf("%+v: it says %q", x.ends, got)
		}
	}
}

func TestMemoryOfEachKind(t *testing.T) {
	here, _ := started(t, "deaf")
	h := &Host{all: map[string]*run{
		"here":      {group: here},
		"elsewhere": {group: &elsewhere{uses: 5}},
		"unseen":    {group: &elsewhere{}},
		"boxed":     {group: &elsewhere{uses: 7}, box: &noPlace{}},
	}}
	got := h.Memory()
	seen := runtime.GOOS == "windows" || runtime.GOOS == "linux"
	if got["elsewhere"] != 5 || (got["here"] > 0) != seen {
		t.Errorf("%v", got)
	}
	delete(got, "here")
	if len(got) != 1 {
		t.Errorf("%v", got)
	}
}

// tellsHandled is an agent that another program holds: it wants to hear what was handled.
type tellsHandled struct {
	elsewhere
	io.Reader
	upto []int64
}

func (x *tellsHandled) Read(b []byte) (int, error) { return x.Reader.Read(b) }
func (x *tellsHandled) handled(upto int64)         { x.upto = append(x.upto, upto) }

// The one that holds an agent hears of each line right after that was handled, and nothing
// of what another app goes on with.
func TestWhatWasHandledIsTold(t *testing.T) {
	x := &tellsHandled{Reader: strings.NewReader("one\nthree\n\nrest")}
	h := &Host{Emit: func(string, wire.Event) {}}
	r := &run{host: h, session: "s", group: x, feed: &feed{to: x}, asks: map[string]question{}, gone: make(chan struct{})}
	r.p, r.stdin = seesHandled{quick{}, func(line string) {
		if want := map[string]int{"one": 0, "three": 1, "rest": 3}[line]; len(x.upto) != want {
			t.Errorf("before %q was handled it heard %v", line, x.upto)
		}
	}}, r.feed
	h.all = map[string]*run{"s": r}
	r.read(x)
	if fmt.Sprint(x.upto) != "[4 10 11 15]" {
		t.Errorf("it heard %v", x.upto)
	}

	x = &tellsHandled{Reader: strings.NewReader("one\n")}
	r.deaf = true
	r.read(x)
	if len(x.upto) > 0 {
		t.Errorf("of what another app handles it heard %v", x.upto)
	}
}

type seesHandled struct {
	quick
	sees func(line string)
}

func (s seesHandled) handle(line []byte, _ func(wire.Event)) { s.sees(string(line)) }
