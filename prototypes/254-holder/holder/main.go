// The holder starts agents, keeps their pipes and their job object, and gives both to one app
// at a time. It does not read what they say: it only looks where a line ends.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/tailscale/go-winio"
	"golang.org/x/sys/windows"

	"trial254/wire"
)

var (
	proto = "1" // set by the build
	build = "holder-1"

	pipe  = flag.String("pipe", "", "name of the pipe")
	grace = flag.Duration("grace", 5*time.Second, "how long an app may be gone without saying so")
	room  = flag.Int("room", 8<<20, "bytes of output kept for each agent before it has to wait")
)

type agent struct {
	id     uint32
	cmd    *exec.Cmd
	job    windows.Handle
	mu     sync.Mutex
	on     *sync.Cond
	buf    []byte // from base
	base   uint64
	line   uint64 // where the last whole line ends
	eof    bool
	code   int
	exited bool
	last   uint64
	in     [][]byte // accepted, not yet written
	nums   []uint64
	stdin  io.WriteCloser
}

var (
	mu     sync.Mutex
	agents = map[uint32]*agent{}
	now    *wire.Conn // the app that is linked
	stat   wire.StatMsg
	away   *time.Timer
)

func main() {
	flag.Parse()
	l, err := listen(*pipe)
	if err != nil {
		log.Fatal(err)
	}
	away = time.AfterFunc(*grace, func() { endAll("no app came back") })
	for {
		c, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go serve(&wire.Conn{ReadWriteCloser: c}, c)
	}
}

// listen lets in only this user, on this computer. It fails if somebody has the name already.
func listen(name string) (net.Listener, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(name, &winio.PipeConfig{
		SecurityDescriptor: "D:P(D;;GA;;;NU)(A;;GA;;;" + u.User.Sid.String() + ")S:(ML;;NWNR;;;ME)",
		InputBufferSize:    64 << 10, OutputBufferSize: 64 << 10,
	})
}

func serve(c *wire.Conn, raw any) {
	defer c.Close()
	if why := stranger(raw); why != "" {
		c.JSON(wire.Refused, why)
		return
	}
	in := bufio.NewReaderSize(c, 64<<10)
	kind, p, err := wire.Read(in)
	var h wire.HelloMsg
	if err != nil || kind != wire.Hello || json.Unmarshal(p, &h) != nil {
		return
	}
	mine, _ := strconv.Atoi(proto)
	me := wire.HelloMsg{Proto: mine, Build: build, Pid: os.Getpid()}
	if h.Proto != mine { // say who I am, so that the app can choose; touch nothing
		c.JSON(wire.Hello, me)
		return
	}
	mu.Lock()
	if now != nil {
		mu.Unlock()
		c.JSON(wire.Refused, "another app is linked")
		return
	}
	now = c
	stat.Links++
	away.Stop()
	for _, a := range agents {
		a.mu.Lock()
		me.Agents = append(me.Agents, wire.AgentInfo{ID: a.id, Pid: a.cmd.Process.Pid, Base: a.base, End: a.base + uint64(len(a.buf)), Last: a.last, Exited: a.exited})
		a.mu.Unlock()
	}
	mu.Unlock()
	c.JSON(wire.Hello, me)

	gone := make(chan struct{})
	wait := *grace
	for {
		kind, p, err = wire.Read(in)
		if err != nil {
			break
		}
		if kind == wire.Detach {
			_, s, _, _ := wire.Split(p)
			wait = time.Duration(s) * time.Millisecond
			continue
		}
		if err = do(c, kind, p, gone); err != nil {
			log.Print(err)
			break
		}
	}
	close(gone)
	mu.Lock()
	if errors.Is(err, io.ErrUnexpectedEOF) {
		stat.Partial++ // the app died within a frame: nothing of it reaches the agent
	}
	now = nil
	away.Reset(wait)
	for _, a := range agents {
		a.on.Broadcast()
	}
	mu.Unlock()
}

func do(c *wire.Conn, kind byte, p []byte, gone chan struct{}) error {
	switch kind {
	case wire.Start:
		var s wire.StartMsg
		if err := json.Unmarshal(p, &s); err != nil {
			return err
		}
		return start(s)
	case wire.End:
		endAll("the app said so")
	case wire.Stat:
		return c.JSON(wire.Stat, stats())
	}
	id, n, rest, err := wire.Split(p)
	if err != nil {
		return err
	}
	mu.Lock()
	a := agents[id]
	mu.Unlock()
	if a == nil {
		return errors.New("no such agent")
	}
	switch kind {
	case wire.Attach:
		a.drop(n)
		go a.give(c, n, gone)
	case wire.Kept:
		a.drop(n)
	case wire.Kill:
		a.end()
	case wire.Input:
		a.mu.Lock()
		defer a.mu.Unlock()
		switch {
		case n <= a.last:
			mu.Lock()
			stat.Twice++
			mu.Unlock()
		case n == a.last+1:
			a.last = n
			a.in, a.nums = append(a.in, rest), append(a.nums, n)
			a.on.Broadcast()
		default:
			return errors.New("a number was left out")
		}
	}
	return nil
}

func start(s wire.StartMsg) error {
	a := &agent{id: s.ID}
	a.on = sync.NewCond(&a.mu)
	a.cmd = exec.Command(s.Path, s.Args...)
	a.cmd.Dir, a.cmd.Env = s.Dir, s.Env
	a.cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED}
	out, err := a.cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if a.stdin, err = a.cmd.StdinPipe(); err != nil {
		return err
	}
	if err = a.cmd.Start(); err != nil {
		return err
	}
	if err = a.intoJob(); err != nil { // before it runs, so that it cannot start anything outside
		a.cmd.Process.Kill()
		return err
	}
	mu.Lock()
	agents[a.id] = a
	mu.Unlock()
	go a.read(out)
	go a.write()
	return nil
}

func (a *agent) read(out io.Reader) {
	b := make([]byte, 64<<10)
	for {
		a.mu.Lock()
		// A line longer than the room must still get through, so only whole lines make it wait.
		for len(a.buf) > *room && a.line > a.base {
			a.on.Wait()
		}
		a.mu.Unlock()
		n, err := out.Read(b)
		a.mu.Lock()
		if i := bytes.LastIndexByte(b[:n], '\n'); i >= 0 {
			a.line = a.base + uint64(len(a.buf)+i+1)
		}
		a.buf = append(a.buf, b[:n]...)
		if err != nil {
			a.eof = true
		}
		a.on.Broadcast()
		a.mu.Unlock()
		if err != nil {
			break
		}
	}
	a.cmd.Wait()
	a.mu.Lock()
	a.exited, a.code = true, a.cmd.ProcessState.ExitCode()
	a.on.Broadcast()
	a.mu.Unlock()
}

// give sends output to one app, until that is gone.
func (a *agent) give(c *wire.Conn, at uint64, gone chan struct{}) {
	for {
		a.mu.Lock()
		for a.base+uint64(len(a.buf)) <= at && !a.exited && !closed(gone) {
			a.on.Wait()
		}
		if closed(gone) {
			a.mu.Unlock()
			return
		}
		if at < a.base { // it asked for what it said it had
			a.mu.Unlock()
			c.Close()
			return
		}
		part := a.buf[at-a.base:]
		part = bytes.Clone(part[:min(len(part), 256<<10)])
		code, over := a.code, a.exited && len(part) == 0
		a.mu.Unlock()
		if over {
			c.Send(wire.Exit, wire.Head(a.id, uint64(uint32(code))))
			return
		}
		if c.Send(wire.Output, wire.Head(a.id, at), part) != nil {
			return
		}
		at += uint64(len(part))
	}
}

func (a *agent) drop(to uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if to <= a.base || to > a.base+uint64(len(a.buf)) {
		return
	}
	a.buf = a.buf[to-a.base:]
	a.base = to
	if len(a.buf) == 0 {
		a.buf = nil
	}
	a.on.Broadcast()
}

func (a *agent) write() {
	for {
		a.mu.Lock()
		for len(a.in) == 0 && !a.exited {
			a.on.Wait()
		}
		if len(a.in) == 0 {
			a.mu.Unlock()
			return
		}
		b, n := a.in[0], a.nums[0]
		a.in, a.nums = a.in[1:], a.nums[1:]
		a.mu.Unlock()
		if _, err := a.stdin.Write(b); err != nil {
			return
		}
		mu.Lock()
		c := now
		mu.Unlock()
		if c != nil {
			c.Send(wire.Taken, wire.Head(a.id, n))
		}
	}
}

func closed(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func (a *agent) end() { windows.TerminateJobObject(a.job, 1) }

func endAll(why string) {
	log.Printf("end: %s", why)
	mu.Lock()
	for _, a := range agents {
		a.end()
	}
	os.Exit(0)
}

func (a *agent) intoJob() (err error) {
	if a.job, err = windows.CreateJobObject(nil, nil); err != nil {
		return err
	}
	var limit windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limit.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(a.job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limit)), uint32(unsafe.Sizeof(limit))); err != nil {
		return err
	}
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, uint32(a.cmd.Process.Pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	if err = windows.AssignProcessToJobObject(a.job, p); err != nil {
		return err
	}
	if r, _, _ := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess").Call(uintptr(p)); r != 0 {
		return errors.New("cannot resume")
	}
	return nil
}

func stats() wire.StatMsg {
	mu.Lock()
	defer mu.Unlock()
	s := stat
	s.Buffered, s.Programs, s.Memory = map[uint32]int{}, map[uint32]int{}, map[uint32]uint64{}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	s.Heap, s.Stacks, s.Sys = ms.HeapInuse, ms.StackSys, ms.Sys
	for id, a := range agents {
		a.mu.Lock()
		s.Buffered[id] = len(a.buf)
		a.mu.Unlock()
		var list struct {
			all, here uint32
			ids       [1024]uintptr
		}
		windows.QueryInformationJobObject(a.job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil)
		var m struct{ now, peak uint64 }
		windows.QueryInformationJobObject(a.job, 28, uintptr(unsafe.Pointer(&m)), uint32(unsafe.Sizeof(m)), nil)
		s.Programs[id], s.Memory[id] = int(list.here), m.now
	}
	return s
}

// stranger refuses what an agent started. It is no wall: another program of the same user passes.
func stranger(raw any) string {
	f, ok := raw.(interface{ Fd() uintptr })
	if !ok {
		return "cannot see who links"
	}
	var pid uint32
	if err := windows.GetNamedPipeClientProcessId(windows.Handle(f.Fd()), &pid); err != nil {
		return "cannot see who links: " + err.Error()
	}
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "cannot see who links: " + err.Error()
	}
	defer windows.CloseHandle(p)
	mu.Lock()
	defer mu.Unlock()
	for _, a := range agents {
		var in int32
		windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob").Call(uintptr(p), uintptr(a.job), uintptr(unsafe.Pointer(&in)))
		if in != 0 {
			return "started by an agent"
		}
	}
	return ""
}
