//go:build windows

package holder

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// This test program plays all parts itself: the app, the made-up agent, and also the
// holder if that needs other limits than the real one. Which one, stands in here.
const roleName = "WORKMATE_TEST_HOLDER"

const signName = "WORKMATE_AGENT"

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && strings.HasPrefix(os.Args[2], jobs) {
		os.Exit(playHolder())
	}
	if role := os.Getenv(roleName); role != "" {
		words := strings.Split(role, "|")
		play := map[string]func([]string){"agent": playAgent, "app": playApp, "dial": playDial, "half": playHalf}
		play[words[0]](words[1:])
		os.Exit(0)
	}
	// All that this starts ends with it, also when it is cut off itself.
	job, err := windows.CreateJobObject(nil, nil)
	if err == nil {
		var limit windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		limit.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		var pin runtime.Pinner // as in looksLocked
		pin.Pin(&limit)
		defer pin.Unpin()
		if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limit)), uint32(unsafe.Sizeof(limit))); err == nil {
			err = windows.AssignProcessToJobObject(job, windows.CurrentProcess())
		}
	}
	if err != nil {
		fmt.Println("the tests cannot clean up after themselves:", err)
		os.Exit(1)
	}
	os.Setenv(signName, "test") // as if a session started this, so that a holder has to come without it
	code := m.Run()
	if dir := builtIn.Load(); dir != nil {
		for end := time.Now().Add(soon); os.RemoveAll(*dir) != nil && time.Now().Before(end); { // the last holder is just ending
			time.Sleep(20 * time.Millisecond)
		}
	}
	os.Exit(code)
}

// ---- The parts ----

const jobs = `Local\workmate-test-`

// sessions makes the name of a job object for one test. Behind it can be limits for a
// holder that this program plays.
func sessions(limits ...string) string {
	return jobs + strconv.FormatUint(rand.Uint64(), 36) + "," + strings.Join(limits, ",")
}

func playHolder() int {
	if os.Getenv(signName) != "" {
		fmt.Println("it has the sign of a session")
		return 1
	}
	lim := usual
	for _, x := range strings.Split(os.Args[2], ",")[1:] {
		name, value, _ := strings.Cut(x, "=")
		d, _ := time.ParseDuration(value)
		switch name {
		case "away":
			lim.away, lim.look = d, 10*time.Millisecond
		case "first":
			lim.first, lim.look = d, 10*time.Millisecond
		case "greet":
			lim.greet = d
		case "number":
			lim.number, _ = strconv.Atoi(value)
		case "line":
			lim.line, _ = strconv.Atoi(value)
		}
	}
	return run(os.Args[1:], os.Stdout, lim)
}

var (
	self, _ = os.Executable()
	builtIn atomic.Pointer[string]
	real    = sync.OnceValues(func() (string, error) {
		dir, err := os.MkdirTemp("", "workmate-holder-test")
		if err != nil {
			return "", err
		}
		builtIn.Store(&dir)
		file := filepath.Join(dir, "workmate-holder.exe")
		c := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w -H windowsgui", "-o", file, "../../cmd/workmate-holder")
		c.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := c.CombinedOutput(); err != nil {
			return "", fmt.Errorf("%w: %s", err, out)
		}
		return file, nil
	})
)

// at is a holder of one test.
type at struct{ name, file, sessions string }

// begins starts the real holder, or with limits one that this program plays.
func begins(t *testing.T, limits ...string) at {
	t.Helper()
	h := at{file: self, sessions: sessions(limits...)}
	var err error
	if len(limits) == 0 {
		if h.file, err = real(); err != nil {
			t.Fatal(err)
		}
	}
	if h.name, err = Start(h.file, h.sessions); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h at) links(t *testing.T) *Link {
	t.Helper()
	k, err := Dial(h.name, h.file, h.sessions)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(k.Close)
	return k
}

func role(words ...string) []string {
	return append(os.Environ(), roleName+"="+strings.Join(words, "|"))
}

func agentOf(words ...string) Command {
	return Command{Path: self, Env: role(append([]string{"agent"}, words...)...), Dir: os.TempDir()}
}

func (k *Link) starts(t *testing.T, words ...string) *Agent {
	t.Helper()
	a, err := k.Start(agentOf(words...))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// numbered is a line of the made-up agent: its number, a word, a number and filling.
func numbered(n int, word string, id int, fill int) []byte {
	b := fmt.Appendf(nil, "%d %s %d %s", n, word, id, strings.Repeat(string(rune('a'+n%26)), fill))
	return fmt.Appendf(b, " %08x\n", crc32.ChecksumIEEE(b))
}

func parse(b []byte) (n int, word string, id int, err error) {
	i := bytes.LastIndexByte(b, ' ')
	if i < 0 || fmt.Sprintf("%08x\n", crc32.ChecksumIEEE(b[:i])) != string(b[i+1:]) {
		return 0, "", 0, fmt.Errorf("a line of %d bytes is damaged: %.60q", len(b), b)
	}
	f := strings.SplitN(string(b[:min(i, 100)]), " ", 4)
	n, _ = strconv.Atoi(f[0])
	id, _ = strconv.Atoi(f[2])
	return n, f[1], id, nil
}

func playAgent(words []string) {
	number := func(i int) int { n, _ := strconv.Atoi(words[i]); return n }
	switch words[0] {
	case "work": // numbered lines, questions, and an answer to each message
		work()
	case "echo":
		for in := bufio.NewScanner(os.Stdin); in.Scan(); {
			fmt.Println("heard", in.Text())
		}
		fmt.Fprintln(os.Stderr, "the first of it", strings.Repeat("x", 5000), "the last of it")
		os.Exit(3)
	case "flood": // lines as fast as it can
		for i := 1; ; i++ {
			if _, err := os.Stdout.Write(numbered(i, "line", 0, 1000)); err != nil {
				return
			}
		}
	case "long": // some lines, one of so many bytes, and one more
		for i := 1; i <= 10; i++ {
			fill := 100
			if i == 5 {
				fill = number(1)
			}
			os.Stdout.Write(numbered(i, "line", 0, fill))
		}
	case "reads": // so many bytes and no more
		io.CopyN(io.Discard, os.Stdin, int64(number(1)))
		fmt.Println("read")
	case "leaves": // the same, and then it ends
		io.CopyN(io.Discard, os.Stdin, int64(number(1)))
		os.Exit(0)
	case "keeps": // writes all that it gets in a file
		f, err := os.Create(words[1])
		if err != nil {
			os.Exit(1)
		}
		fmt.Println("ready")
		io.Copy(f, os.Stdin)
	case "parent": // starts others below each other, and each tells its number
		if n := number(1); n > 0 {
			c := exec.Command(self)
			c.Env = role("agent", "parent", strconv.Itoa(n-1))
			c.Stdout = os.Stdout
			c.Start()
		}
		fmt.Println(os.Getpid())
	case "shares": // tells where it writes, so that somebody else can write there too
		fmt.Println(os.Getpid(), uintptr(windows.Stdout))
	case "sign":
		fmt.Printf("%q %q\n", os.Getenv("ONLY_THIS"), os.Getenv("PATH"))
	}
	time.Sleep(5 * time.Minute)
}

func work() {
	var mu sync.Mutex
	n, over := 0, false
	say := func(word string, id, fill int) {
		mu.Lock()
		defer mu.Unlock()
		if over {
			return
		}
		n++
		over = word == "end"
		os.Stdout.Write(numbered(n, word, id, fill))
	}
	say("pid", os.Getpid(), 0)
	open, last := map[int]bool{}, 0 // questions, and the number of the last message
	var asks sync.Mutex
	go func() {
		in := bufio.NewReaderSize(os.Stdin, piece)
		for {
			b, err := in.ReadBytes('\n')
			if err != nil {
				os.Exit(0)
			}
			seq, word, id, err := parse(b)
			if err != nil || seq != last+1 {
				say("wrong", seq, 0)
				continue
			}
			last = seq
			switch word {
			case "yes":
				asks.Lock()
				if !open[id] {
					say("wrong", id, 0)
				}
				delete(open, id)
				asks.Unlock()
				say("answered", id, 0)
			case "stop":
				say("end", last, 0)
			default:
				say("got", seq, 0)
			}
		}
	}()
	for i := 1; ; i++ {
		switch {
		case i%15 == 0:
			asks.Lock()
			open[i] = true
			asks.Unlock()
			say("ask", i, 0)
		case i%200 == 0:
			say("tick", 0, 300_000)
		default:
			say("tick", 0, 200)
		}
		time.Sleep(500 * time.Microsecond)
	}
}

// handler is the made-up app, as far as it goes along in the package.
type handler struct {
	Line, Message  int // the last of each
	Read, Sent     int64
	Asked, Answers int          // questions that were asked, and answers that the agent heard
	Open           map[int]bool // questions without an answer
	Unheard        map[int]bool // messages of which the agent did not say yet that it got them
	Swaps          int
	End            bool
	Fill           []byte
}

func fresh() *handler { return &handler{Open: map[int]bool{}, Unheard: map[int]bool{}} }

func (h *handler) tells(a *Agent, word string, id, fill int) error {
	h.Message++
	b := numbered(h.Message, word, id, fill)
	n, err := a.Write(b)
	h.Sent += int64(n)
	return err
}

// handles does one line. It fails if one is damaged, missing or there twice.
func (h *handler) handles(a *Agent, b []byte) (pid int, err error) {
	n, word, id, err := parse(b)
	if err != nil {
		return 0, err
	}
	if n != h.Line+1 {
		return 0, fmt.Errorf("line %d came after %d", n, h.Line)
	}
	switch word {
	case "pid":
		pid = id
	case "ask":
		h.Asked++
		h.Open[id] = true
	case "answered":
		h.Answers++
	case "got":
		if !h.Unheard[id] {
			return 0, fmt.Errorf("the agent got message %d twice", id)
		}
		delete(h.Unheard, id)
	case "wrong":
		return 0, fmt.Errorf("the agent got something wrong at %d", id)
	case "end":
		h.End = true
		if id != h.Message {
			return 0, fmt.Errorf("the agent got %d messages of %d", id, h.Message)
		}
	}
	h.Line, h.Read = n, h.Read+int64(len(b))
	a.Handled(h.Read)
	return pid, nil
}

func (h *handler) lets(a *Agent) (Held, error) {
	b, _ := json.Marshal(h)
	return a.LetGo(h.Read, h.Sent, b)
}

// takes claims what another app let go.
func takes(k *Link, held Held) (h *handler, a *Agent, err error) {
	p, err := k.Package(held)
	if err != nil {
		return nil, nil, err
	}
	h = fresh()
	if err := json.Unmarshal(p.Data, h); err != nil {
		return nil, nil, err
	}
	if h.Read != p.Read || h.Sent != p.Sent {
		return nil, nil, errors.New("the package is of another moment")
	}
	a, err = k.Claim(held)
	return h, a, err
}

// playApp works with one agent, lets it go and takes it back all the time, until it is
// ended hard.
func playApp(words []string) {
	fail := func(err error) {
		if err != nil {
			fmt.Println("wrong", err)
			time.Sleep(time.Minute)
		}
	}
	k, err := Dial(words[0], words[1], words[2])
	fail(err)
	fmt.Println("linked")
	var h *handler
	var a *Agent
	if len(k.Held) == 0 {
		h = fresh()
		a, err = k.Start(agentOf("work"))
	} else {
		h, a, err = takes(k, k.Held[0])
		h.Swaps++
	}
	fail(err)
	for {
		in, begin := bufio.NewReaderSize(a, piece), time.Now()
		for range 1 + rand.IntN(40) {
			b, err := in.ReadBytes('\n')
			fail(err)
			pid, err := h.handles(a, b)
			fail(err)
			if pid > 0 {
				fmt.Println("pid", pid)
			}
			if rand.IntN(4) == 0 {
				h.Unheard[h.Message+1] = true
				fail(h.tells(a, "say", 0, rand.IntN(3000)))
			}
			for id := range h.Open {
				if rand.IntN(3) == 0 { // else it is still open for the next one
					delete(h.Open, id)
					fail(h.tells(a, "yes", id, 0))
				}
			}
		}
		h.Fill = bytes.Repeat([]byte("x"), rand.IntN(200_000))
		held, err := h.lets(a)
		fail(err)
		// About as long as it worked, so that on a slow computer too half of the hard ends come now.
		time.Sleep(rand.N(2*time.Since(begin) + 10*time.Millisecond))
		h, a, err = takes(k, held)
		fail(err)
	}
}

// ---- The app is ended hard ----

// gone waits for programs that it saw alive, so that no other can have their number.
type gone []windows.Handle

func (g *gone) sees(t *testing.T, pids ...int) {
	t.Helper()
	for _, pid := range pids {
		p, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
		if err != nil {
			t.Fatalf("program %d: %v", pid, err)
		}
		t.Cleanup(func() { windows.CloseHandle(p) })
		*g = append(*g, p)
	}
}

const soon = 5 * time.Second // all has to be gone then

func (g gone) check(t *testing.T) time.Duration {
	t.Helper()
	from := time.Now()
	for _, p := range g {
		if got, err := windows.WaitForSingleObject(p, uint32(max(0, soon-time.Since(from)).Milliseconds())); got != windows.WAIT_OBJECT_0 {
			t.Fatalf("a program still runs after %v: %v", soon, err)
		}
	}
	return time.Since(from)
}

// An app is ended at any moment. Either it had let its agent go, and then the next app goes
// on without a line, message or question that is lost or there twice; or it had not, and
// then nothing is left.
func TestTheAppEndsHard(t *testing.T) {
	const parts, times = 4, 25 // so 100 times that the agent went on
	var on, off atomic.Int32
	t.Run("all", func(t *testing.T) {
		for i := range parts {
			t.Run(strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				// On a slow computer an app does not get far in the usual time, so that it is
				// always ended before it let its agent go. After some of those the next ones get longer.
				for left, none := times, 0; left > 0; {
					n, ended := hardEnds(t, left, usually<<min(none/3, 3))
					left -= n
					none = max(0, none+1-n)
					on.Add(int32(n))
					if ended {
						off.Add(1)
					}
				}
			})
		}
	})
	t.Logf("%d times the next app went on with the agent, and %d times the app had not let it go", on.Load(), off.Load())
	if on.Load() < parts*times {
		t.Error("that is not often enough")
	}
}

const usually = 60 * time.Millisecond

// hardEnds has one agent, and ends each app at some moment within that time. It tells how often that went on after a hard end, and if one of
// those ended it.
func hardEnds(t *testing.T, left int, within time.Duration) (n int, ended bool) {
	h := begins(t)
	var all gone
	for ; ; n++ {
		if n > 0 { // the holder is there only if it still has the agent
			k, err := Dial(h.name, h.file, h.sessions)
			if err != nil {
				all.check(t)
				return n - 1, true
			}
			if len(k.Held) != 1 || !k.Held[0].Package {
				t.Fatalf("it holds %+v", k.Held)
			}
			if n == left {
				finish(t, k, n)
				all.check(t)
				return n, false
			}
			k.Close() // it claimed nothing, so nothing changes
		}
		c := exec.Command(self)
		c.Env = role("app", h.name, h.file, h.sessions)
		out, err := c.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		in := bufio.NewScanner(out)
		if in.Scan(); in.Text() != "linked" {
			t.Fatalf("the app says %q", in.Text())
		}
		if n == 0 {
			if in.Scan(); !strings.HasPrefix(in.Text(), "pid ") {
				t.Fatalf("the app says %q", in.Text())
			}
			pid, _ := strconv.Atoi(in.Text()[4:])
			all.sees(t, pid)
		}
		time.Sleep(rand.N(within))
		c.Process.Kill()
		for in.Scan() {
			t.Errorf("the app says %q", in.Text())
		}
		c.Wait()
		if t.Failed() {
			t.FailNow()
		}
	}
}

// finish is the last app: it answers all that is open, and counts.
func finish(t *testing.T, k *Link, swaps int) {
	h, a, err := takes(k, k.Held[0])
	if err != nil {
		t.Fatal(err)
	}
	for id := range h.Open {
		h.tells(a, "yes", id, 0)
	}
	clear(h.Open)
	for in, stopped := bufio.NewReaderSize(a, piece), false; !h.End; {
		b, err := in.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.handles(a, b); err != nil {
			t.Fatal(err)
		}
		if stopped {
			continue // a question that comes now is one that nobody answers any more
		}
		for id := range h.Open {
			h.tells(a, "yes", id, 0)
			delete(h.Open, id)
		}
		if h.Asked == h.Answers {
			stopped = true
			h.tells(a, "stop", 0, 0)
		}
	}
	if left := h.Asked - h.Answers; left != len(h.Open) {
		t.Errorf("%d questions have no answer, and %d are open", left, len(h.Open))
	}
	if len(h.Unheard) > 0 {
		t.Errorf("the agent never said that it got %v", slices.Collect(maps.Keys(h.Unheard)))
	}
	t.Logf("%d lines, %d messages and %d questions, in %d apps of which %d claimed it", h.Line, h.Message, h.Asked, swaps, h.Swaps+1)
	a.Kill()
	if x := a.Wait(); x.Code == 0 {
		t.Errorf("it ended as %+v", x)
	}
	k.Close()
}

// ---- Much, and half ----

func readLines(t *testing.T, a *Agent, h *handler, n int) {
	t.Helper()
	in := bufio.NewReaderSize(a, piece)
	for range n {
		b, err := in.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.handles(a, b); err != nil {
			t.Fatal(err)
		}
	}
}

// A line that is far larger than what the holder keeps comes through, also if the app is
// replaced while it is being written.
func TestAVeryLongLine(t *testing.T) {
	t.Parallel()
	s := begins(t)
	k := s.links(t)
	a, h := k.starts(t, "long", strconv.Itoa(64<<20)), fresh()
	readLines(t, a, h, 4)
	if _, err := h.lets(a); err != nil {
		t.Fatal(err)
	}
	k.Close()
	k = s.links(t)
	h, a, err := takes(k, k.Held[0])
	if err != nil {
		t.Fatal(err)
	}
	readLines(t, a, h, 6)
	if h.Read < 64<<20 {
		t.Errorf("only %d bytes came", h.Read)
	}
}

// memoryOf gives what a program has for itself, and what of it is in the memory of the computer.
func memoryOf(t *testing.T, pid uint32) (private, working uint64) {
	t.Helper()
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(p)
	var m struct { // PROCESS_MEMORY_COUNTERS_EX
		size, faults                     uint32
		peak, working                    uintptr
		pagedPeak, paged, poolPeak, pool uintptr
		pagefile, pagefilePeak, private  uintptr
	}
	m.size = uint32(unsafe.Sizeof(m))
	if ok, _, err := kernel32.NewProc("K32GetProcessMemoryInfo").Call(uintptr(p), uintptr(unsafe.Pointer(&m)), uintptr(m.size)); ok == 0 {
		t.Fatal(err)
	}
	return uint64(m.private), uint64(m.working)
}

func (k *Link) holder(t *testing.T) (pid uint32) {
	t.Helper()
	raw, err := k.f.r.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	raw.Control(func(h uintptr) { err = windows.GetNamedPipeServerProcessId(windows.Handle(h), &pid) })
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// An agent that writes as fast as it can waits once enough is kept, and loses nothing.
func TestNobodyReads(t *testing.T) {
	t.Parallel()
	s := begins(t)
	k := s.links(t)
	pid := k.holder(t)
	a, h := k.starts(t, "flood"), fresh()
	readLines(t, a, h, 2000)
	if _, err := h.lets(a); err != nil {
		t.Fatal(err)
	}
	k.Close()
	// It fills up to its limit first, and on a slow computer that takes a while.
	last, _ := memoryOf(t, pid)
	for end := time.Now().Add(20 * time.Second); ; {
		time.Sleep(time.Second)
		now, _ := memoryOf(t, pid)
		t.Logf("while nobody reads, the holder has %d MB, and a second later %d MB", last>>20, now>>20)
		if now > 60<<20 {
			t.Fatal("it keeps too much")
		}
		if max(now, last)-min(now, last) < 4<<20 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("what it keeps does not come to rest")
		}
		last = now
	}
	k = s.links(t)
	h, a, err := takes(k, k.Held[0])
	if err != nil {
		t.Fatal(err)
	}
	readLines(t, a, h, 50_000)

	// The same with an app that is there and says of nothing that it was handled.
	time.Sleep(time.Second)
	a.link.mu.Lock()
	kept := a.came - uint64(h.Read)
	a.link.mu.Unlock()
	if kept > uint64(usual.room)+4*piece {
		t.Errorf("an app that does not handle anything gets %d MB", kept>>20)
	}
}

func TestALineWithoutAnEnd(t *testing.T) {
	t.Parallel()
	s := begins(t, fmt.Sprint("line=", 1<<20))
	a := s.links(t).starts(t, "long", strconv.Itoa(8<<20))
	n, err := io.Copy(io.Discard, a)
	x := a.Wait()
	if err != nil || n > 3<<20 || x.Code == 0 || !strings.Contains(x.Err, "one line of more than 1 MB") {
		t.Errorf("%d bytes, %v, %+v", n, err, x)
	}
}

// playHalf links, gives the agent two messages, and breaks off within what it sends next.
func playHalf(words []string) {
	k, err := Dial(words[0], words[1], words[2])
	if err != nil {
		fmt.Println(err)
		return
	}
	kind, cut := words[3][0], words[4]
	a, err := k.Start(agentOf("keeps", words[5]))
	if err != nil {
		fmt.Println(err)
		return
	}
	bufio.NewReader(a).ReadString('\n')
	a.Write([]byte("one\n"))
	a.Write([]byte("two\n"))
	// That the agent took them says that they are in its input, and not that it read them.
	// What comes next ends it, and then it has to have kept both.
	for end := time.Now().Add(soon); ; time.Sleep(5 * time.Millisecond) {
		if got, _ := os.ReadFile(words[5]); string(got) == "one\ntwo\n" {
			break
		} else if time.Now().After(end) {
			fmt.Printf("the agent only has %.40q\n", got)
			return
		}
	}
	body := append(a.at(3), bytes.Repeat([]byte("three"), 100_000)...)
	if kind == letGo {
		body = append(append(a.at(6), letting{8, 2}.bytes()...), body...)
	}
	frame := append(binary.LittleEndian.AppendUint32([]byte{kind}, uint32(len(body))), body...)
	n, _ := strconv.Atoi(cut)
	if n < 0 {
		n += len(frame)
	}
	k.f.Write(frame[:n])
	fmt.Println("sent")
	time.Sleep(time.Minute)
}

// Of a message that breaks off, the agent gets nothing. A package that breaks off lets nobody go.
func TestHalfAMessage(t *testing.T) {
	t.Parallel()
	for _, kind := range []byte{input, letGo} {
		for _, cut := range []int{1, 5, 10, 300_000, -1} {
			t.Run(fmt.Sprintf("%c%d", kind, cut), func(t *testing.T) {
				t.Parallel()
				s, file := begins(t), filepath.Join(t.TempDir(), "got")
				c := exec.Command(self)
				c.Env = role("half", s.name, s.file, s.sessions, string(kind), strconv.Itoa(cut), file)
				out, err := c.StdoutPipe()
				if err != nil {
					t.Fatal(err)
				}
				c.Start()
				if said, _ := bufio.NewReader(out).ReadString('\n'); strings.TrimSpace(said) != "sent" {
					t.Errorf("the app says %q", said)
				}
				c.Process.Kill()
				c.Wait()
				deadline := time.Now().Add(soon)
				for { // the holder is gone, because it has no agent any more
					k, err := dial(s.name, s.file, s.sessions, number, 0)
					if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
						break
					}
					if err == nil {
						if len(k.Held) > 0 {
							t.Errorf("it still has %+v", k.Held)
						}
						k.Close()
					}
					if time.Now().After(deadline) {
						t.Fatalf("the holder is still there: %v", err)
					}
					time.Sleep(20 * time.Millisecond)
				}
				if got, err := os.ReadFile(file); string(got) != "one\ntwo\n" {
					t.Errorf("the agent got %.40q, %v", got, err)
				}
			})
		}
	}
}

// ---- The end ----

func TestTheEnd(t *testing.T) {
	t.Parallel()
	const kids = 3
	for name, x := range map[string]struct {
		limits []string
		ends   func(t *testing.T, s at, k *Link, a *Agent)
		stays  bool // the holder, because the app is still linked
	}{
		"the app ends that agent": {stays: true, ends: func(t *testing.T, s at, k *Link, a *Agent) { a.Kill() }},
		"the app ends all":        {ends: func(t *testing.T, s at, k *Link, a *Agent) { k.End() }},
		"the app says nothing":    {ends: func(t *testing.T, s at, k *Link, a *Agent) { k.Close() }},
		"all, also what was let go": {ends: func(t *testing.T, s at, k *Link, a *Agent) {
			if _, err := a.LetGo(0, 0, nil); err != nil {
				t.Error(err)
			}
			k.End()
		}},
		"nobody comes back in time": {limits: []string{"away=4s"}, ends: func(t *testing.T, s at, k *Link, a *Agent) {
			from := awake()
			if _, err := a.LetGo(0, 0, nil); err != nil {
				t.Error(err)
			}
			k.Close()
			// One that links and does not claim it gets no more time for that.
			time.Sleep(time.Second)
			k, err := Dial(s.name, s.file, s.sessions)
			if err != nil || len(k.Held) == 0 {
				if awake()-from < 4*time.Second {
					t.Errorf("it was ended after %v: %v", awake()-from, err)
				}
				return // this computer is so slow that the time is over already
			}
			defer k.Close()
			for {
				if _, err := k.Package(k.Held[0]); err != nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if took := awake() - from; took < 4*time.Second || took > 4*time.Second+soon {
				t.Errorf("it was ended after %v", took)
			}
		}},
		"the holder ends hard": {ends: func(t *testing.T, s at, k *Link, a *Agent) {
			p, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, k.holder(t))
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(p)
			windows.TerminateProcess(p, 1)
			if x := a.Wait(); x.Code != -1 || x.Err != ErrGone.Error() {
				t.Errorf("the app hears %+v", x)
			}
			if _, err := a.Write([]byte("x\n")); err == nil {
				t.Error("a write went well")
			}
			a.Kill()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := begins(t, x.limits...)
			k := s.links(t)
			var all, own gone
			own.sees(t, int(k.holder(t)))
			a := k.starts(t, "parent", strconv.Itoa(kids))
			in := bufio.NewReader(a)
			for range kids + 1 {
				line, err := in.ReadString('\n')
				if err != nil {
					t.Fatal(err)
				}
				pid, _ := strconv.Atoi(strings.TrimSpace(line))
				all.sees(t, pid)
			}
			if got, ok := a.Programs(); !ok || len(got) < kids+1 { // Windows adds one for the console
				t.Errorf("it runs %v", got)
			}
			if n, ok := a.Memory(); !ok || n < 1<<20 {
				t.Errorf("it uses %d", n)
			}
			x.ends(t, s, k, a)
			t.Logf("all was gone after %v", all.check(t))
			if x.stays {
				if n, err := in.Read(make([]byte, 1)); n > 0 || err != io.EOF {
					t.Errorf("after the end: %d, %v", n, err)
				}
				if x := a.Wait(); x.Code != 1 {
					t.Errorf("it ended as %+v", x)
				}
				a.Kill()
				if got, ok := a.Programs(); ok || len(got) > 0 {
					t.Errorf("there is still %v", got)
				}
				k.Close()
			}
			own.check(t) // without agents and without an app it ends by itself
		})
	}
}

func TestAHolderThatNobodyLinksTo(t *testing.T) {
	t.Parallel()
	s := begins(t, "first=300ms")
	time.Sleep(soon / 2)
	if _, err := Dial(s.name, s.file, s.sessions); !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		t.Errorf("it is still there: %v", err)
	}
}

// ---- Who may link ----

// playDial tries to link, and says how that went.
func playDial(words []string) {
	k, err := dial(words[0], words[1], words[2], number, linkTime)
	if err == nil {
		fmt.Printf("linked, with %d agents\n", len(k.Held))
		return
	}
	fmt.Println(err)
}

func TestWhoMayLink(t *testing.T) {
	t.Parallel()
	s := begins(t)
	k := s.links(t)
	a := k.starts(t, "work")
	h := fresh()
	readLines(t, a, h, 1)

	// Only one app at a time.
	if _, err := dial(s.name, s.file, s.sessions, number, 300*time.Millisecond); !errors.Is(err, ErrTaken) {
		t.Errorf("a second app: %v", err)
	}
	// Nobody else can have a pipe with this name, also not beside it.
	path, _ := windows.UTF16PtrFromString(s.name)
	for _, flag := range []uint32{0, windows.FILE_FLAG_FIRST_PIPE_INSTANCE} {
		p, err := windows.CreateNamedPipe(path, windows.PIPE_ACCESS_DUPLEX|flag, windows.PIPE_TYPE_BYTE, windows.PIPE_UNLIMITED_INSTANCES, 0, 0, 0, nil)
		if err == nil {
			windows.CloseHandle(p)
			t.Error("there is a second pipe with the same name")
		}
	}
	if _, err := listen(s.name); err == nil {
		t.Error("a second holder has the same name")
	}

	// From now on no app is linked, and the agent waits for one.
	held, err := h.lets(a)
	if err != nil {
		t.Fatal(err)
	}
	k.Close()
	says := func(file string, env []string) string {
		t.Helper()
		c := exec.Command(file)
		c.Env = env
		out, err := c.CombinedOutput()
		if err != nil {
			t.Errorf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	try := role("dial", s.name, s.file, s.sessions)
	if got := says(self, try); got != "linked, with 1 agents" {
		t.Fatalf("Workmate itself: %s", got)
	}

	t.Run("another file", func(t *testing.T) {
		b, err := os.ReadFile(self)
		if err != nil {
			t.Fatal(err)
		}
		other := filepath.Join(t.TempDir(), filepath.Base(self))
		if err := os.WriteFile(other, b, 0o700); err != nil {
			t.Fatal(err)
		}
		if got := says(other, try); !strings.Contains(got, "this is not Workmate") {
			t.Errorf("it says %q", got)
		}
	})
	t.Run("a session", func(t *testing.T) {
		// It runs from the file of Workmate, so only its job object tells it apart. It is
		// an agent of another holder, and what such an agent starts.
		other := at{file: s.file, sessions: s.sessions}
		var err error
		if other.name, err = Start(other.file, s.sessions); err != nil {
			t.Fatal(err)
		}
		k := other.links(t)
		a, err := k.Start(Command{Path: self, Env: try, Dir: os.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := io.ReadAll(a); !strings.Contains(string(got), "a session started this program") {
			t.Errorf("an agent: %s", got)
		}
		a, err = k.Start(Command{Path: filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), Args: []string{"/c", self}, Env: try, Dir: os.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := io.ReadAll(a); !strings.Contains(string(got), "a session started this program") {
			t.Errorf("what it starts: %s", got)
		}
	})
	t.Run("another holder", func(t *testing.T) {
		if _, err := dial(s.name, self, s.sessions, number, linkTime); err == nil || !strings.Contains(err.Error(), "another program has the pipe") {
			t.Errorf("a pipe of another file: %v", err)
		}
	})
	t.Run("below a link to a folder", func(t *testing.T) { // which is another path to the same file
		below := func(file string) string {
			to := filepath.Join(t.TempDir(), "link")
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", to, filepath.Dir(file)).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			t.Cleanup(func() { os.Remove(to) }) // only the link
			return filepath.Join(to, filepath.Base(file))
		}
		other := at{file: below(s.file), sessions: s.sessions}
		var err error
		if other.name, err = Start(other.file, s.sessions); err != nil {
			t.Fatal(err)
		}
		if got := says(below(self), role("dial", other.name, other.file, s.sessions)); got != "linked, with 0 agents" {
			t.Errorf("it says %q", got)
		}
		// And a holder that knows Workmate by the other path.
		c := exec.Command(s.file, below(self), s.sessions)
		out, err := c.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		name, _ := bufio.NewReader(out).ReadString('\n')
		if got := says(self, role("dial", strings.TrimSpace(name), s.file, s.sessions)); got != "linked, with 0 agents" {
			t.Errorf("it says %q", got)
		}
	})
	t.Run("fewer rights", func(t *testing.T) { fewerRights(t, s) })
	t.Run("another user", func(t *testing.T) { anotherUser(t, s) })
	t.Run("broken", func(t *testing.T) { brokenGreetings(t, s) })

	// After all that, the agent is there as it was left, and nobody claimed it.
	k = s.links(t)
	if len(k.Held) != 1 || k.Held[0] != held {
		t.Fatalf("it holds %+v, and that was %+v", k.Held, held)
	}
	h, a, err = takes(k, held)
	if err != nil {
		t.Fatal(err)
	}
	readLines(t, a, h, 100)
}

var advapi32 = windows.NewLazySystemDLL("advapi32.dll")

// as does something with the rights of a token.
func as(t *testing.T, token windows.Token, do func()) {
	t.Helper()
	done := make(chan error)
	go func() {
		runtime.LockOSThread() // and it is never unlocked, so the thread ends with this
		var own windows.Token
		if err := windows.DuplicateTokenEx(token, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &own); err != nil {
			done <- err
			return
		}
		defer own.Close()
		if err := windows.SetThreadToken(nil, own); err != nil {
			done <- err
			return
		}
		do()
		done <- nil
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// reaches opens the pipe with nothing in between. While the holder is still turning away
// the one before, Windows says that it is busy, whoever asks.
func reaches(name string, with uint32) error {
	path, _ := windows.UTF16PtrFromString(name)
	for end := time.Now().Add(linkTime); ; time.Sleep(10 * time.Millisecond) {
		h, err := windows.CreateFile(path, with, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
		if err == nil {
			windows.CloseHandle(h)
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) || time.Now().After(end) {
			return err
		}
	}
}

func fewerRights(t *testing.T, s at) {
	var own windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &own); err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	as(t, own, func() {
		if err := reaches(s.name, rights); err != nil {
			t.Errorf("with all rights: %v", err)
		}
	})

	user, err := own.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	deny := windows.SIDAndAttributes{Sid: user.User.Sid}
	var without windows.Token
	if ok, _, err := advapi32.NewProc("CreateRestrictedToken").Call(uintptr(own), 0, 1, uintptr(unsafe.Pointer(&deny)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&without))); ok == 0 {
		t.Fatal(err)
	}
	defer without.Close()
	as(t, without, func() {
		if err := reaches(s.name, rights); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Errorf("without the right of the user: %v", err)
		}
	})

	// Where these tests have the rights of an administrator, ordinary ones are fewer too.
	levels := map[string]windows.WELL_KNOWN_SID_TYPE{"low": windows.WinLowLabelSid}
	if level, err := integrity(); err != nil {
		t.Fatal(err)
	} else if level == "S-1-16-12288" {
		levels["ordinary"] = windows.WinMediumLabelSid
	}
	for name, level := range levels {
		var fewer windows.Token
		if err := windows.DuplicateTokenEx(own, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &fewer); err != nil {
			t.Fatal(err)
		}
		defer fewer.Close()
		sid, err := windows.CreateWellKnownSid(level)
		if err != nil {
			t.Fatal(err)
		}
		label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: sid, Attributes: windows.SE_GROUP_INTEGRITY}}
		if err := windows.SetTokenInformation(fewer, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size()); err != nil {
			t.Fatal(err)
		}
		as(t, fewer, func() {
			for _, with := range []uint32{rights, windows.FILE_GENERIC_READ, windows.FILE_WRITE_DATA} {
				if err := reaches(s.name, with); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
					t.Errorf("with %s rights, for %x: %v", name, with, err)
				}
			}
		})
	}
}

// anotherUser makes a user, so it only runs on a build machine.
func anotherUser(t *testing.T, s at) {
	if os.Getenv("WORKMATE_TEST_USER") == "" {
		if os.Getenv("GITHUB_ACTIONS") != "" { // there it is a fault: else nobody hears that nothing was checked
			t.Fatal("the build machine has to try another user, and WORKMATE_TEST_USER is not set")
		}
		t.Skip("it makes a user on this computer, so it only runs with WORKMATE_TEST_USER")
	}
	name, password := "wm"+strconv.FormatUint(rand.Uint64()>>24, 36), "Aa1!"+strconv.FormatUint(rand.Uint64()>>16, 36) // of more than 14 characters, net asks something
	if out, err := exec.Command("net", "user", name, password, "/add").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	defer exec.Command("net", "user", name, "/delete").Run()
	u, _ := windows.UTF16PtrFromString(name)
	d, _ := windows.UTF16PtrFromString(".")
	p, _ := windows.UTF16PtrFromString(password)
	for how, kind := range map[string]uintptr{"at this computer": 2, "over the network": 3} { // LOGON32_LOGON_INTERACTIVE, LOGON32_LOGON_NETWORK
		var token windows.Token
		if ok, _, err := advapi32.NewProc("LogonUserW").Call(uintptr(unsafe.Pointer(u)), uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(p)), kind, 0, uintptr(unsafe.Pointer(&token))); ok == 0 {
			t.Fatal(err)
		}
		as(t, token, func() {
			if err := reaches(s.name, rights); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				t.Errorf("another user %s: %v", how, err)
			}
		})
		token.Close()
	}
}

func brokenGreetings(t *testing.T, s at) {
	frame := func(kind byte, n uint32, body string) []byte {
		return append(binary.LittleEndian.AppendUint32([]byte{kind}, n), body...)
	}
	for name, b := range map[string][]byte{
		"nothing":        {},
		"half a head":    {link, 1},
		"noise":          bytes.Repeat([]byte{0xff, 0x00, 0x7f}, 1000),
		"far too large":  frame(link, 1<<31, "{}"),
		"too large":      frame(link, mostFirst+1, strings.Repeat(" ", mostFirst+1)),
		"not a number":   frame(link, 3, "[1]"),
		"another number": frame(link, 12, `{"Number":2}`),
		"no greeting":    frame(endAll, 0, ""),
		"a claim":        frame(claim, placeSize, string(place{1, 1, 0}.bytes())),
	} {
		f, err := open(s.name, s.file, s.sessions, linkTime)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		l := newLine(f)
		if kind, _, err := l.read(most); kind != hello || err != nil {
			t.Errorf("%s: it begins with %q, %v", name, kind, err)
		}
		f.Write(b)
		f.waits(time.Now().Add(100 * time.Millisecond))
		if kind, body, err := l.read(most); err == nil && kind != refused {
			t.Errorf("%s: it says %q, %q", name, kind, body)
		}
		f.Close()
	}
}

// What cannot be from Workmate breaks the line, and so ends what that app had.
func TestABrokenLine(t *testing.T) {
	t.Parallel()
	for name, x := range map[string]func(a *Agent) (kind byte, body []byte){
		"unknown":            func(a *Agent) (byte, []byte) { return '?', a.at(0) },
		"no place":           func(a *Agent) (byte, []byte) { return input, []byte("short") },
		"not json":           func(a *Agent) (byte, []byte) { return start, []byte("{") },
		"handled too much":   func(a *Agent) (byte, []byte) { return handled, a.at(1 << 60) },
		"let go without all": func(a *Agent) (byte, []byte) { return letGo, a.at(0) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := begins(t)
			k := s.links(t)
			a := k.starts(t, "work")
			var all gone
			for pid := range must(a.Programs()) {
				all.sees(t, pid)
			}
			kind, body := x(a)
			k.l.send(kind, body)
			all.check(t)
			if x := a.Wait(); x.Err != ErrGone.Error() {
				t.Errorf("the app hears %+v", x)
			}
		})
	}
	t.Run("far too large", func(t *testing.T) {
		t.Parallel()
		k := begins(t).links(t)
		a := k.starts(t, "work")
		k.f.Write(binary.LittleEndian.AppendUint32([]byte{input}, MostInput+placeSize+1))
		if x := a.Wait(); x.Err != ErrGone.Error() {
			t.Errorf("the app hears %+v", x)
		}
	})
}

func must[T any](v T, ok bool) T {
	if !ok {
		panic("nothing came")
	}
	return v
}

// ---- Claims and packages ----

func TestClaims(t *testing.T) {
	t.Parallel()
	s := begins(t)
	k := s.links(t)
	a := k.starts(t, "echo")
	a.Write([]byte("hello\n"))
	in := bufio.NewReader(a)
	line, _ := in.ReadString('\n')
	read, sent := int64(len(line)), int64(6)

	// What does not fit changes nothing.
	big := make([]byte, MostPackage+1)
	for i := range big {
		big[i] = byte(rand.Uint32())
	}
	for name, x := range map[string]struct {
		read, sent int64
		data       []byte
	}{
		"too large": {read, sent, big}, "fewer sent": {read, sent - 1, nil}, "more sent": {read, sent + 1, nil}, "less than nothing": {-1, sent, nil},
	} {
		if _, err := a.LetGo(x.read, x.sent, x.data); err == nil {
			t.Errorf("%s: it was let go", name)
		}
	}
	if n, err := a.Write([]byte("again\n")); n != 6 || err != nil {
		t.Fatalf("after that: %d, %v", n, err)
	}
	in.ReadString('\n')
	read, sent = 2*read, sent+6

	want := big[:MostPackage]
	held, err := a.LetGo(read, sent, want)
	if err != nil {
		t.Fatal(err)
	}
	if held.Claims != 1 || !held.Package {
		t.Errorf("it is %+v", held)
	}
	// This app has it no more.
	if _, err := a.Read(make([]byte, 1)); !errors.Is(err, ErrLetGo) {
		t.Errorf("a read: %v", err)
	}
	if n, err := a.Write([]byte("late\n")); n != 0 || !errors.Is(err, ErrLetGo) {
		t.Errorf("a write: %d, %v", n, err)
	}
	if _, err := a.LetGo(read, sent, nil); !errors.Is(err, ErrLetGo) {
		t.Errorf("once more: %v", err)
	}
	a.Kill()

	// Every app that links gets the same, until one claims it.
	for range 2 {
		k.Close()
		k = s.links(t)
		if len(k.Held) != 1 || k.Held[0] != held {
			t.Fatalf("it holds %+v", k.Held)
		}
		p, err := k.Package(held)
		if err != nil || p.Read != read || p.Sent != sent || !bytes.Equal(p.Data, want) {
			t.Fatalf("the package is another one: %d, %d, %d bytes, %v", p.Read, p.Sent, len(p.Data), err)
		}
	}
	b, err := k.Claim(held)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Package(held); err == nil {
		t.Error("a package can be used after a claim")
	}
	if _, err := k.Claim(held); err == nil {
		t.Error("it can be claimed twice")
	}
	if b.sent != uint64(sent) || b.last != 2 {
		t.Errorf("it got %d bytes and %d messages", b.sent, b.last)
	}
	// The next package is of the next claim, and the one before stays gone.
	next, err := b.LetGo(read, sent, []byte("second"))
	if err != nil || next.Claims != 2 {
		t.Fatalf("%+v, %v", next, err)
	}
	if _, err := k.Package(held); err == nil {
		t.Error("the package of an older claim is given")
	}
	if _, err := k.Claim(held); err == nil {
		t.Error("it can be claimed with an older number")
	}
	if p, err := k.Package(next); err != nil || string(p.Data) != "second" {
		t.Errorf("%q, %v", p.Data, err)
	}
	b, err = k.Claim(next)
	if err != nil {
		t.Fatal(err)
	}
	// It ended while nobody had it: the next one still hears all.
	b.Close()
	time.Sleep(300 * time.Millisecond)
	if next, err = b.LetGo(read, sent, nil); err != nil {
		t.Fatal(err)
	}
	if b, err = k.Claim(next); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(b); len(got) > 0 || err != nil {
		t.Errorf("%q, %v", got, err)
	}
	if x := b.Wait(); x.Code != 3 || !strings.HasSuffix(x.Last, "the last of it") {
		t.Errorf("it ended as %+v", x)
	}
	b.Kill()
	k.Close()
	k2, err := Dial(s.name, s.file, s.sessions)
	if err == nil {
		t.Errorf("it is still there, with %+v", k2.Held)
	}
}

// A message is taken once, by its number.
func TestNumbersOfMessages(t *testing.T) {
	t.Parallel()
	k := begins(t).links(t)
	a := k.starts(t, "echo")
	send := func(number uint64, text string) error {
		k.mu.Lock()
		a.took = nil
		k.mu.Unlock()
		k.l.send(input, a.at(number), []byte(text))
		k.mu.Lock()
		defer k.mu.Unlock()
		for a.took == nil {
			a.on.Wait()
		}
		return a.took.err
	}
	for _, x := range []struct {
		number uint64
		ok     bool
	}{{1, true}, {1, false}, {3, false}, {0, false}, {2, true}} {
		if err := send(x.number, fmt.Sprintln(x.number)); (err == nil) != x.ok {
			t.Errorf("message %d: %v", x.number, err)
		}
	}
	a.Close()
	if got, _ := io.ReadAll(a); strings.ReplaceAll(string(got), "\r", "") != "heard 1\nheard 2\n" {
		t.Errorf("the agent got %q", got)
	}
}

func TestNumbersOfTheProtocol(t *testing.T) {
	t.Parallel()
	for _, x := range []struct {
		own, told int
		want      bool
	}{{1, 1, true}, {1, 0, false}, {2, 1, true}, {3, 1, false}, {1, 2, false}, {2, 2, true}, {1, -1, false}} {
		if reads(x.own, x.told) != x.want {
			t.Errorf("an app of %d with a holder of %d", x.own, x.told)
		}
	}
	s := begins(t, "number=5")
	k, err := dial(s.name, s.file, s.sessions, 5, linkTime)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.starts(t, "echo").LetGo(0, 0, []byte("kept")); err != nil {
		t.Fatal(err)
	}
	k.Close()
	for _, own := range []int{4, 7, 1} {
		if _, err := dial(s.name, s.file, s.sessions, own, linkTime); !errors.Is(err, ErrNumber) {
			t.Errorf("an app of %d: %v", own, err)
		}
	}
	k, err = dial(s.name, s.file, s.sessions, 6, linkTime) // the one before its own
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if p, err := k.Package(k.Held[0]); err != nil || string(p.Data) != "kept" {
		t.Errorf("%q, %v", p.Data, err)
	}
}

// ---- As the process of internal/agent ----

func TestAnAgent(t *testing.T) {
	t.Parallel()
	k := begins(t).links(t)
	if _, err := k.Start(Command{Path: filepath.Join(t.TempDir(), "nothing"), Dir: os.TempDir()}); err == nil || !strings.HasPrefix(err.Error(), "the agent did not start: ") {
		t.Errorf("one that is not there: %v", err)
	}
	if _, err := k.Start(Command{Path: "cmd.exe", Dir: os.TempDir()}); err == nil {
		t.Error("the holder looked for a program itself")
	}
	a := k.starts(t, "echo")
	if n, err := a.Write([]byte("hello\n")); n != 6 || err != nil {
		t.Errorf("it took %d, %v", n, err)
	}
	if n, err := a.Write(make([]byte, MostInput+1)); n != 0 || err == nil {
		t.Errorf("of far too much it took %d, %v", n, err)
	}
	a.Close()
	if got, err := io.ReadAll(a); strings.TrimSpace(string(got)) != "heard hello" || err != nil {
		t.Errorf("it said %q, %v", got, err)
	}
	x := a.Wait()
	if x.Code != 3 || x.Err != "exit status 3" || !strings.HasSuffix(x.Last, "the last of it") || len(x.Last) > tailSize {
		t.Errorf("it ended as %+v", x)
	}
	if _, err := a.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("a read after the wait: %v", err)
	}
	if _, err := a.Write([]byte("late\n")); err == nil {
		t.Error("a write after the end went well")
	}
	a.Kill()

	// It has the environment that the app gave, and nothing of the holder.
	c := agentOf("sign")
	c.Env = []string{roleName + "=agent|sign", "ONLY_THIS=here"}
	if a, _ = k.Start(c); a == nil {
		t.Fatal("it did not start")
	}
	if line, _ := bufio.NewReader(a).ReadString('\n'); strings.TrimSpace(line) != `"here" ""` {
		t.Errorf("it has %s", line)
	}
}

// holds makes a program that Windows does not start before it is let go: a lock on its
// file makes everybody wait who opens it, as a virus scanner does.
func holds(t *testing.T) (file string, letGo func()) {
	t.Helper()
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(t.TempDir(), "held.exe")
	if err := os.WriteFile(file, b, 0o700); err != nil {
		t.Fatal(err)
	}
	path, _ := windows.UTF16PtrFromString(file)
	const batchOplock = 0x00090008 // FSCTL_REQUEST_BATCH_OPLOCK
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		h, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
		if err == nil {
			o := new(windows.Overlapped)
			var n uint32
			if err = windows.DeviceIoControl(h, batchOplock, nil, 0, nil, 0, &n, o); errors.Is(err, windows.ERROR_IO_PENDING) {
				letGo = sync.OnceFunc(func() { windows.CloseHandle(h); runtime.KeepAlive(o) })
				t.Cleanup(letGo)
				return file, letGo
			}
			windows.CloseHandle(h) // somebody else has the file open now
		}
		if time.Now().After(end) {
			t.Fatal(err)
		}
	}
}

// While Windows holds up one start, all others go on, and it fails or ends alone.
func TestAStartThatIsHeldUp(t *testing.T) {
	t.Parallel()
	for name, then := range map[string]func(t *testing.T, k *Link, a *Agent, letGo func(), started chan error){
		"it comes": func(t *testing.T, k *Link, a *Agent, letGo func(), started chan error) {
			for how, err := range map[string]error{"a write": second(a.Write([]byte("early\n"))), "letting go": second(a.LetGo(0, 0, nil))} {
				if err == nil || !strings.Contains(err.Error(), errEarly.Error()) {
					t.Errorf("%s before it runs: %v", how, err)
				}
			}
			a.Close()
			letGo()
			if err := <-started; err != nil {
				t.Fatal(err)
			}
			if line, err := bufio.NewReader(a).ReadString('\n'); line != "ready\n" {
				t.Errorf("it says %q, %v", line, err)
			}
			if n, err := a.Write([]byte("now\n")); n != 4 || err != nil {
				t.Errorf("it took %d, %v", n, err)
			}
			a.Kill()
			a.Wait()
		},
		"it is ended": func(t *testing.T, k *Link, a *Agent, letGo func(), started chan error) {
			a.Kill()
			letGo()
			if err := <-started; err == nil {
				t.Error("it started")
			}
		},
		"it is late": func(t *testing.T, k *Link, a *Agent, letGo func(), started chan error) {
			if err := <-started; err == nil || !strings.Contains(err.Error(), "too long") {
				t.Errorf("the app hears %v", err)
			}
			letGo()
		},
		"the app leaves": func(t *testing.T, k *Link, a *Agent, letGo func(), started chan error) {
			k.Close()
			if err := <-started; !errors.Is(err, ErrGone) {
				t.Errorf("the app hears %v", err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k := begins(t).links(t)
			var holder, other gone
			holder.sees(t, int(k.holder(t)))
			b := k.starts(t, "echo")
			for pid := range must(b.Programs()) {
				other.sees(t, pid)
			}
			file, letGo := holds(t)
			defer time.AfterFunc(30*time.Second, letGo).Stop() // so that a fault here is no test that hangs
			if name == "it is late" {
				k.late = 2 * time.Second
			}
			got := filepath.Join(t.TempDir(), "got")
			c := agentOf("keeps", got)
			c.Path = file
			started := make(chan error, 1)
			go func() { _, err := k.Start(c); started <- err }()
			var a *Agent
			for a == nil {
				time.Sleep(10 * time.Millisecond)
				k.mu.Lock()
				a = k.agents[b.id+1]
				k.mu.Unlock()
			}
			time.Sleep(200 * time.Millisecond)
			select {
			case err := <-started:
				t.Fatalf("it was not held up: %v", err)
			default:
			}
			works := func(when string) {
				t.Helper()
				from := time.Now()
				if _, err := b.Write([]byte("hello\n")); err != nil {
					t.Errorf("%s: %v", when, err)
				}
				if line, err := bufio.NewReader(b).ReadString('\n'); strings.TrimSpace(line) != "heard hello" || time.Since(from) > soon {
					t.Errorf("%s: the other one says %q after %v, %v", when, line, time.Since(from), err)
				}
			}
			works("while it is held up")
			k.starts(t, "echo").Kill() // and so does another start
			then(t, k, a, letGo, started)
			if name == "the app leaves" {
				other.check(t) // it does not wait for that start
				if got, _ := windows.WaitForSingleObject(holder[0], 300); got == windows.WAIT_OBJECT_0 {
					t.Error("the holder is gone before it could end that start")
				}
				letGo()
				holder.check(t)
			} else {
				works("after that")
			}
			if _, err := os.Stat(got); (err == nil) != (name == "it comes") {
				t.Errorf("did it run? %v", err)
			}
			// Windows does not remove the file of a program that is still there.
			for end := time.Now().Add(soon); ; time.Sleep(20 * time.Millisecond) {
				err := os.Remove(file)
				if err == nil {
					break
				}
				if time.Now().After(end) {
					t.Fatalf("something of it stays: %v", err)
				}
			}
		})
	}
}

func second[T any](_ T, err error) error { return err }

func TestAMessageOf64MB(t *testing.T) {
	t.Parallel()
	a := begins(t).links(t).starts(t, "reads", strconv.Itoa(MostInput))
	if n, err := a.Write(make([]byte, MostInput)); n != MostInput || err != nil {
		t.Fatalf("it took %d, %v", n, err)
	}
	if line, _ := bufio.NewReader(a).ReadString('\n'); strings.TrimSpace(line) != "read" {
		t.Errorf("it says %q", line)
	}
}

// suspends stops all that a program does. It is ended with the test, also if that fails.
func suspends(t *testing.T, pid uint32) {
	t.Helper()
	p, err := windows.OpenProcess(windows.PROCESS_SUSPEND_RESUME|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.TerminateProcess(p, 1); windows.CloseHandle(p) })
	if got, _, _ := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtSuspendProcess").Call(uintptr(p)); got != 0 {
		t.Fatalf("it goes on: %x", got)
	}
}

// A message goes on for as long as something of it goes through now and then, however long
// that takes. Once nothing does, the line is broken, and all that waits for it goes on.
func TestAMessageThatIsHeldUp(t *testing.T) {
	t.Parallel()
	const still, pause = 500 * time.Millisecond, 50 * time.Millisecond
	name, err := newName()
	if err != nil {
		t.Fatal(err)
	}
	p, err := listen(name)
	if err != nil {
		t.Fatal(err)
	}
	defer p.f.Close()
	joined := make(chan error, 1)
	go func() { joined <- p.accept() }()
	f, err := open(name, self, sessions(), time.Second)
	if err := errors.Join(err, <-joined); err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.still = still
	const size = 40 * piece
	go func() { // it is slow, and then takes nothing more
		for range size/piece + 1 {
			time.Sleep(pause)
			io.CopyN(io.Discard, p.f, piece)
		}
	}()
	l, began := newLine(f), time.Now()
	if err := l.send(input, make([]byte, size)); err != nil {
		t.Errorf("a slow holder is cut off after %v: %v", time.Since(began), err)
	}
	if took := time.Since(began); took < 2*still {
		t.Errorf("it took only %v, so this says nothing", took)
	}
	began = time.Now()
	if err := l.send(input, make([]byte, size)); err == nil {
		t.Error("it went through")
	}
	if took := time.Since(began); took < still || took > soon {
		t.Errorf("it gave up after %v", took)
	}
	if err := l.send(input, nil); !errors.Is(err, errShut) {
		t.Errorf("something follows a message that was cut off: %v", err)
	}
}

// The holder hangs with a large message on its way. Nobody knows then whether that arrived,
// and all else that is said to the holder comes back too.
func TestAHolderThatHangsDuringAMessage(t *testing.T) {
	t.Parallel()
	k := begins(t).links(t)
	k.f.still = time.Second
	a, b := k.starts(t, "keeps", filepath.Join(t.TempDir(), "a")), k.starts(t, "echo")
	in := bufio.NewReader(a)
	in.ReadString('\n')
	suspends(t, k.holder(t))
	all := make(chan string, 4)
	go func() {
		if n, err := a.Write(make([]byte, 4<<20)); n != 0 || !errors.Is(err, ErrGone) || !errors.Is(err, ErrUnsure) {
			all <- fmt.Sprintf("the message: %d, %v", n, err)
		}
		all <- ""
	}()
	time.Sleep(100 * time.Millisecond)
	go func() { b.Close(); all <- "" }()
	go func() { b.Kill(); all <- "" }()
	go func() {
		b.Wait() // the line is broken by now
		if n, err := b.Write([]byte("x\n")); n != 0 || err == nil || errors.Is(err, ErrUnsure) {
			all <- fmt.Sprintf("a message after that: %d, %v", n, err)
		}
		all <- ""
	}()
	late := time.After(soon)
	for n := 0; n < 4; {
		select {
		case s := <-all:
			if s == "" {
				n++
				continue
			}
			t.Error(s)
		case <-late:
			t.Fatal("something still waits")
		}
	}
}

// A holder that is still there after its line broke is ended, and its agents with it.
func TestAHolderThatStaysIsEnded(t *testing.T) {
	t.Parallel()
	k := begins(t).links(t)
	a := k.starts(t, "echo")
	var g gone
	g.sees(t, int(k.holder(t)))
	for pid := range must(a.Programs()) {
		g.sees(t, pid)
	}
	suspends(t, k.holder(t))
	k.Close()
	k.Finish()
	g.check(t)
}

// An agent ends in the middle of a message. The app hears what it took of that, so it can
// send that again, and is not left without knowing.
func TestAnAgentThatEndsDuringAMessage(t *testing.T) {
	t.Parallel()
	k := begins(t).links(t)
	for i := range 10 {
		a := k.starts(t, "leaves", "100000")
		if n, err := a.Write(make([]byte, 4<<20)); err == nil || errors.Is(err, ErrUnsure) || n == 4<<20 {
			t.Fatalf("agent %d: %d, %v", i, n, err)
		}
		a.Wait()
		a.Kill()
	}
}

// heldIn is the input of an agent, of which a write comes back only when the test says so.
type heldIn chan error

func (h heldIn) Write([]byte) (int, error) { return 0, <-h }
func (heldIn) Close() error                { return nil }

// The holder tells that before it tells the end, also if the write comes back after it.
func TestTheEndComesAfterTheLastMessage(t *testing.T) {
	t.Parallel()
	in, out := io.Pipe()
	defer in.Close()
	l := newLine(struct {
		io.Reader
		io.Writer
	}{strings.NewReader(""), out})
	hears := newLine(struct {
		io.Reader
		io.Writer
	}{in, io.Discard})
	s, writes := &server{agents: map[uint32]*agent{}}, make(heldIn)
	a := &agent{id: 1, on: sync.NewCond(&s.mu), owner: l, claims: 1, in: writes}
	s.agents[1] = a
	go s.give(a, l, 1, 0)
	if err := s.input(l, place{1, 1, 1}, []byte("x\n")); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	a.exit = &Exit{Code: 3}
	a.on.Broadcast()
	s.mu.Unlock()
	go func() { time.Sleep(100 * time.Millisecond); writes <- io.ErrClosedPipe }()
	for _, want := range []byte{taken, ended} {
		if kind, _, err := hears.read(most); kind != want || err != nil {
			t.Fatalf("the app hears %d, %v, and not %d", kind, err, want)
		}
	}
}

// An agent that is ended ends a read and a write that wait, and no write hangs after its end.
func TestAnEndEndsAll(t *testing.T) {
	t.Parallel()
	const reads = 100_000
	k := begins(t).links(t)
	a := k.starts(t, "reads", strconv.Itoa(reads))
	wrote := make(chan string, 1)
	go func() {
		b := make([]byte, 4<<20) // more than fits in any pipe
		n, err := a.Write(b)
		if n > reads+piece || err == nil { // that much can be in the pipe itself
			wrote <- fmt.Sprintf("it took %d, %v", n, err)
		}
		close(wrote)
	}()
	read := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, a)
		read <- err
	}()
	time.Sleep(300 * time.Millisecond)
	select {
	case s := <-wrote:
		t.Fatalf("the write did not wait: %s", s)
	default:
	}
	if _, err := a.LetGo(0, 0, nil); err == nil {
		t.Error("it was let go with a message on its way")
	}
	a.Kill()
	a.Wait()
	for range 2 {
		select {
		case s := <-wrote:
			if s != "" {
				t.Error(s)
			}
			wrote = nil
		case err := <-read:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(soon):
			t.Fatal("something still waits")
		}
	}
}

// What an agent wrote to can still be open somewhere else after its end. Then nobody
// keeps what comes from there, and the app hears of the end all the same.
func TestOutputAfterTheEnd(t *testing.T) {
	t.Parallel()
	k := begins(t).links(t)
	holder := k.holder(t)
	a := k.starts(t, "shares")
	var pid uint32
	var from, out windows.Handle
	if _, err := fmt.Fscan(a, &pid, &from); err != nil {
		t.Fatal(err)
	}
	p, err := windows.OpenProcess(windows.PROCESS_DUP_HANDLE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(p)
	if err := windows.DuplicateHandle(p, from, windows.CurrentProcess(), &out, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		t.Fatal(err)
	}
	a.Kill()
	wrote := make(chan int, 1)
	go func() {
		n := 0
		defer func() { windows.CloseHandle(out); wrote <- n }()
		for line, end := numbered(1, "line", 0, 30_000), time.Now().Add(4*soon); time.Now().Before(end); n += len(line) {
			if n > 200<<20 { // a fault here may not fill the computer
				time.Sleep(10 * time.Millisecond)
			}
			var part uint32
			if windows.WriteFile(out, line, &part, nil) != nil {
				return
			}
		}
	}()
	begin := time.Now()
	got, err := io.Copy(io.Discard, a)
	x := a.Wait()
	private, _ := memoryOf(t, holder)
	t.Logf("%d MB came after the end, the app got %d KB of it and heard of the end after %v; the holder has %d MB", <-wrote>>20, got>>10, time.Since(begin), private>>20)
	if err != nil || got > 4*piece || x.Code != 1 || time.Since(begin) > 3*soon || private > 40<<20 {
		t.Errorf("%v, %+v", err, x)
	}
}

func TestTheLimitOfMemory(t *testing.T) {
	t.Parallel()
	k := begins(t).links(t)
	c := agentOf("echo")
	c.Memory = 1 << 20 // with that no program of Go begins
	a, err := k.Start(c)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, a)
	if x := a.Wait(); x.Code == 0 {
		t.Errorf("it ended as %+v", x)
	}
}

// ---- What it is made of, and what it costs ----

// What the holder has no code for, it cannot do.
func TestImports(t *testing.T) {
	t.Parallel()
	const own = "github.com/leonx03/workmate/"
	list := func(args ...string) []string {
		c := exec.Command("go", append([]string{"list"}, args...)...)
		c.Env = append(os.Environ(), "CGO_ENABLED=0")
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Fields(string(out))
	}
	all := list("-deps", "-f", "{{.ImportPath}} {{.Standard}}", "../../cmd/workmate-holder")
	if len(all) < 40 {
		t.Fatalf("only %v", all)
	}
	for i := 0; i < len(all); i += 2 {
		name, std := all[i], all[i+1] == "true"
		if !std && !strings.HasPrefix(name, "golang.org/x/sys/") && name != own+"cmd/workmate-holder" && name != own+"internal/holder" {
			t.Errorf("it takes in %s", name)
		}
		if strings.Contains(name, "crypto") {
			t.Errorf("it takes in %s, which costs 32 MB of memory", name)
		}
	}
	// The network comes along with golang.org/x/sys. Nothing here uses it, and there is no log.
	for _, name := range list("-f", `{{join .Imports "\n"}}`, "../../cmd/workmate-holder", ".") {
		if name == "net" || strings.HasPrefix(name, "net/") || strings.HasPrefix(name, "log") {
			t.Errorf("it uses %s itself", name)
		}
	}
	// os could open files. So these are all the parts of it that are used.
	uses := regexp.MustCompile(`\bos\.[A-Z]\w*`)
	for _, pattern := range []string{"*.go", "../../cmd/workmate-holder/*.go"} {
		files, _ := filepath.Glob(pattern)
		for _, file := range files {
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range uses.FindAllString(string(b), -1) {
				if !strings.HasSuffix(file, "_test.go") && !slices.Contains([]string{"os.Args", "os.Environ", "os.Exit", "os.File", "os.NewFile", "os.SameFile", "os.Stat", "os.Stdout"}, name) {
					t.Errorf("%s uses %s", file, name)
				}
			}
		}
	}
}

func TestCost(t *testing.T) { // alone, so that nothing else is measured
	s := begins(t)
	k := s.links(t)
	pid := k.holder(t)
	none, noneIn := memoryOf(t, pid)
	const agents = 10
	for range agents {
		a := k.starts(t, "echo")
		a.Write([]byte("hello\n"))
		bufio.NewReader(a).ReadString('\n')
	}
	time.Sleep(500 * time.Millisecond)
	some, someIn := memoryOf(t, pid)
	f, err := os.Stat(s.file)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("memory of its own: %.1f MB without an agent and %.1f MB with %d; in RAM %.1f and %.1f MB. The file: %.1f MB",
		float64(none)/(1<<20), float64(some)/(1<<20), agents, float64(noneIn)/(1<<20), float64(someIn)/(1<<20), float64(f.Size())/1e6)
	if some > 25<<20 || someIn > 25<<20 {
		t.Error("the holder takes more than 25 MB")
	}
	if f.Size() > 5e6 {
		t.Error("the file is larger than 5 MB")
	}
}

// The first look of a process looks up the function of Windows, and that can move the stack.
// Each depth needs a process of its own, which looks at itself.
func TestTheFirstLookHoldsWhenTheStackMoves(t *testing.T) {
	if depth, err := strconv.Atoi(os.Getenv("WORKMATE_TEST_DEPTH")); err == nil {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
			t.Fatal(err)
		}
		a := &agent{job: job}
		seen := make(chan looks)
		go func() { // a new one begins with a small stack
			atDepth(depth, func() { seen <- a.looksLocked() })
		}()
		if l := <-seen; l.Memory == 0 || !slices.Contains(l.Programs, os.Getpid()) {
			t.Errorf("it does not see itself: %+v", l)
		}
		return
	}
	for depth := 0; depth < 600; depth += 3 { // it went wrong at a few depths in a row
		c := exec.Command(thisProgram(), "-test.run", "^TestTheFirstLookHoldsWhenTheStackMoves$")
		c.Env = append(os.Environ(), "WORKMATE_TEST_DEPTH="+strconv.Itoa(depth))
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("at depth %d: %v\n%s", depth, err, out)
		}
	}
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

// thisProgram is its full path. os.Args[0] is only what somebody typed.
func thisProgram() string {
	path, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return path
}
