package holder

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// limits are fields, so that a test can make them small.
type limits struct {
	number int           // of what it says
	first  time.Duration // for the app to link, after the start
	greet  time.Duration // for who opened the pipe to say what it reads
	away   time.Duration // between letting go and a claim. More than all that an update can take
	look   time.Duration // between two looks at that
	room   int           // bytes of whole lines that are kept for an agent, before it has to wait
	line   int           // the longest line of an agent
}

var usual = limits{number: number, first: 30 * time.Second, greet: 5 * time.Second, away: 30 * time.Minute, look: time.Second, room: 8 << 20, line: 128 << 20}

// Main is the whole program. The app starts it with its own file, which is the only one
// that may link, and the name of the job object that all sessions are in. It says the name
// of its pipe, and after that nothing any more.
func Main(args []string, out io.WriteCloser) int { return run(args, out, usual) }

func run(args []string, out io.WriteCloser, lim limits) int {
	if len(args) != 2 {
		fmt.Fprintln(out, "Workmate starts this program by itself.")
		return 2
	}
	s := &server{app: args[0], limits: lim, agents: map[uint32]*agent{}, began: awake(), done: make(chan struct{})}
	name, err := s.open(args[1])
	if err != nil {
		fmt.Fprintln(out, err)
		return 1
	}
	fmt.Fprintln(out, name)
	out.Close()
	go s.serve()
	s.watch()
	s.starts.Wait() // what Windows still makes would else stay
	return 0        // and with that Windows ends all that is still in a job object
}

type server struct {
	limits
	app      string         // the file of Workmate
	sessions windows.Handle // the job object with all that sessions start. It stays open here, so that others can go on asking for it
	pipe     *pipe
	began    time.Duration
	done     chan struct{} // closed when this program can end

	mu     sync.Mutex
	link   *line // to the app, if one is linked
	linked bool  // one was, at some time
	over   bool
	agents map[uint32]*agent
	last   uint32 // number of an agent
	starts sync.WaitGroup
}

// agent is all under the lock of the server, except what never changes.
type agent struct {
	id  uint32
	cmd *exec.Cmd
	in  io.WriteCloser
	err tail
	on  *sync.Cond // something changed here

	job    windows.Handle
	owner  *line // the app that claimed it, or nil
	claims uint32
	loose  time.Duration // when it was let go
	kept   *kept         // from then on, until somebody claims it

	// What it says: parts together are the bytes from base to end. What is written in a
	// part never changes, so it can be read without the lock.
	parts     [][]byte
	base, end uint64
	line      uint64 // where its last whole line ends

	// What it got: only what went in as a whole.
	last, sent uint64
	starting   bool // nothing can go in yet
	busy       bool // a message is going in
	tells      bool // and the app did not hear yet how that went
	full       bool // nothing more can go in

	out    io.Closer // where it writes
	most   uint64    // once it was ended, the output is kept up to here
	broke  string    // why the holder ended it
	exit   *Exit     // after all that it said is here
	told   bool      // and the app that has it knows
	killed bool
}

// kept is a package, and to what it belongs.
type kept struct {
	read uint64
	data []byte
}

func (s *server) open(sessions string) (name string, err error) {
	path, err := windows.UTF16PtrFromString(sessions)
	if err != nil {
		return "", err
	}
	if s.sessions, err = windows.CreateJobObject(nil, path); err != nil { // it opens the one that is there
		return "", err
	}
	if name, err = newName(); err != nil {
		return "", err
	}
	s.pipe, err = listen(name)
	return name, err
}

// ---- Who is linked ----

// serve has one app after another.
func (s *server) serve() {
	for s.pipe.accept() == nil {
		l := newLine(s.pipe.f)
		if s.greet(l) {
			for s.next(l) == nil {
			}
		}
		s.pipe.drop() // first, because that ends each write that still waits
		l.shut()
		s.leaves(l)
	}
	s.close()
}

// greet links who opened the pipe, if it may.
func (s *server) greet(l *line) bool {
	s.pipe.f.waits(time.Now().Add(s.limits.greet))
	why := s.stranger()
	if why == "" {
		if l.json(hello, greeting{s.number}) != nil {
			return false
		}
		kind, body, err := l.read(func(byte) int { return mostFirst })
		if err != nil {
			return false // also an app that does not read this number: nothing here changed
		}
		var g greeting
		if kind == link && json.Unmarshal(body, &g) == nil && g.Number == s.number {
			s.pipe.f.waits(time.Time{})
			return s.joins(l)
		}
		why = "this is not how an app links"
	}
	l.send(refused, []byte(why))
	io.Copy(io.Discard, io.LimitReader(s.pipe.f, mostFirst)) // until it has read that and closes
	return false
}

// stranger tells why who opened the pipe may not link. Windows let only this user in.
func (s *server) stranger() string {
	file, inside, err := s.pipe.client(s.sessions)
	switch {
	case err != nil:
		return "it cannot be seen who this is"
	case inside:
		return "a session started this program"
	case !same(file, s.app):
		return "this is not Workmate"
	}
	return ""
}

func (s *server) joins(l *line) bool {
	all := []Held{}
	s.mu.Lock()
	if s.over {
		s.mu.Unlock()
		return false
	}
	s.link, s.linked = l, true
	for _, a := range s.agents {
		all = append(all, Held{a.id, a.claims, a.kept != nil})
	}
	s.mu.Unlock()
	return l.json(welcome, all) == nil
}

// leaves ends all agents that this app did not let go. Those that it never claimed are
// still let go, for as long as was left.
func (s *server) leaves(l *line) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.link != l {
		return
	}
	s.link = nil
	for _, a := range s.agents {
		if a.owner == l {
			s.endLocked(a)
		}
	}
	s.restLocked()
}

// restLocked ends this program if there is nothing left to do.
func (s *server) restLocked() {
	if s.link == nil && len(s.agents) == 0 && !s.over && (s.linked || awake()-s.began >= s.first) {
		s.over = true
		close(s.done)
	}
}

// watch returns when this program can end. It ends what was let go for too long.
func (s *server) watch() {
	for {
		select {
		case <-s.done:
			return
		case <-time.After(s.look):
		}
		s.mu.Lock()
		for _, a := range s.agents {
			if a.owner == nil && awake()-a.loose >= s.away {
				s.endLocked(a)
			}
		}
		s.restLocked()
		s.mu.Unlock()
	}
}

// close ends everything.
func (s *server) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.agents {
		s.endLocked(a)
	}
	if !s.over {
		s.over = true
		close(s.done)
	}
}

// ---- What the app asks ----

// next does one thing for the app. An error means that the line cannot be trusted any more.
func (s *server) next(l *line) error {
	kind, body, err := l.read(most)
	if err != nil {
		return err
	}
	switch kind {
	case start:
		var c Command
		if err := json.Unmarshal(body, &c); err != nil {
			return errBroken
		}
		a := s.expects(l)
		if a == nil {
			return errShut
		}
		// Windows can take long over a start, and nobody else may wait for that.
		go s.start(a, l, c, l.send(answer, place{a.id, 1, 0}.bytes(), letting{}.bytes()))
		return nil
	case endAll:
		s.close()
		return errShut
	}
	p, rest, err := parsePlace(body)
	if err != nil {
		return err
	}
	switch kind {
	case parcel, claim, letGo, kill, look:
		b, then, err := s.ask(l, kind, p, rest)
		if errors.Is(err, errBroken) {
			return err
		}
		if err != nil {
			return l.send(failed, []byte(err.Error()))
		}
		if err := l.send(answer, b...); err != nil {
			return err
		}
		if then != nil {
			go then()
		}
		return nil
	case input:
		return s.input(l, p, rest)
	case handled, noMore:
		s.mu.Lock()
		defer s.mu.Unlock()
		a := s.ofLocked(l, p)
		if a == nil {
			return nil // it ended
		}
		if kind == handled {
			return a.doneLocked(p.at)
		}
		if a.busy {
			return errBroken
		}
		if !a.full && !a.starting {
			a.full = true
			a.in.Close()
		}
		return nil
	}
	return errBroken
}

var (
	errEnded   = errors.New("this agent ended")
	errEarly   = errors.New("this agent did not start yet")
	errClaimed = errors.New("another app claimed this session")
)

// ofLocked gives an agent to the app that claimed it.
func (s *server) ofLocked(l *line, p place) *agent {
	if a := s.agents[p.agent]; a != nil && a.owner == l && a.claims == p.claim {
		return a
	}
	return nil
}

// ask gives the answer, and what comes after the app has that.
func (s *server) ask(l *line, kind byte, p place, rest []byte) (b [][]byte, then func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agents[p.agent]
	if a == nil {
		if kind == kill {
			return nil, nil, nil
		}
		return nil, nil, errEnded
	}
	if a.claims != p.claim {
		return nil, nil, errClaimed
	}
	switch kind {
	case parcel:
		if a.kept == nil {
			return nil, nil, errClaimed
		}
		p.at = a.kept.read
		return [][]byte{p.bytes(), letting{a.sent, a.last}.bytes(), a.kept.data}, nil, nil
	case claim:
		if a.owner != nil {
			return nil, nil, errClaimed
		}
		a.claims++
		a.owner, a.kept, a.told = l, nil, false
		p = place{a.id, a.claims, a.base}
		return [][]byte{p.bytes(), letting{a.sent, a.last}.bytes()}, func() { s.give(a, l, p.claim, p.at) }, nil
	}
	if a.owner != l {
		return nil, nil, errClaimed
	}
	switch kind {
	case letGo:
		to, data, err := parseLetting(rest)
		if err != nil || len(data) > MostPackage {
			return nil, nil, errBroken
		}
		switch {
		case a.killed:
			return nil, nil, errEnded
		case a.starting:
			return nil, nil, errEarly
		case a.busy || to.last != a.last || to.sent != a.sent:
			return nil, nil, errors.New("a message to this agent is still on its way")
		}
		if err := a.doneLocked(p.at); err != nil {
			return nil, nil, err
		}
		if a.base != p.at {
			return nil, nil, errors.New("more of what this agent said was handled")
		}
		a.kept, a.owner, a.loose = &kept{p.at, data}, nil, awake()
		a.on.Broadcast()
		return nil, nil, nil
	case kill:
		a.killLocked()
		s.goneLocked(a)
		return nil, nil, nil
	}
	b1, err := json.Marshal(a.looksLocked())
	return [][]byte{b1}, nil, err
}

// input gives one message to an agent, as a whole or not at all, and says when it went in.
func (s *server) input(l *line, p place, b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.ofLocked(l, p)
	why := ""
	switch {
	case a == nil || a.full:
		why = errEnded.Error()
	case a.starting:
		why = errEarly.Error()
	case a.busy:
		return errBroken // an app waits for the one before
	case p.at != a.last+1:
		why = fmt.Sprintf("message %d came after %d", p.at, a.last)
	}
	if why != "" {
		go l.send(taken, p.bytes(), letting{}.bytes(), []byte(why))
		return nil
	}
	a.busy, a.tells = true, true
	go func() {
		n, err := a.in.Write(b)
		s.mu.Lock()
		a.busy = false
		if err == nil {
			a.last, a.sent = p.at, a.sent+uint64(n)
		} else {
			a.full, why = true, err.Error()
		}
		s.mu.Unlock()
		l.send(taken, p.bytes(), letting{sent: uint64(n)}.bytes(), []byte(why))
		s.mu.Lock()
		a.tells = false
		a.on.Broadcast()
		s.mu.Unlock()
	}()
	return nil
}

// give sends what an agent says to the app that claimed it, from that byte on, and how it
// ended after that. Before that end the app hears what the agent got of its last message.
func (s *server) give(a *agent, l *line, claim uint32, at uint64) {
	for {
		s.mu.Lock()
		for a.owner == l && a.claims == claim && at == a.end && (a.exit == nil || a.tells) {
			a.on.Wait()
		}
		if a.owner != l || a.claims != claim {
			s.mu.Unlock()
			return
		}
		part, exit := a.fromLocked(at), a.exit
		s.mu.Unlock()
		if len(part) > 0 {
			if l.send(output, place{a.id, claim, at}.bytes(), part) != nil {
				return
			}
			at += uint64(len(part))
			continue
		}
		b, _ := json.Marshal(exit)
		if l.send(ended, place{a.id, claim, at}.bytes(), b) != nil {
			return
		}
		s.mu.Lock()
		if a.owner == l && a.claims == claim {
			a.told = true
			s.goneLocked(a)
		}
		s.mu.Unlock()
		return
	}
}

// ---- An agent ----

// expects gives a place to an agent that does not run yet, so that it can be ended.
func (s *server) expects(l *line) *agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.over {
		return nil
	}
	s.last++
	a := &agent{id: s.last, on: sync.NewCond(&s.mu), owner: l, claims: 1, starting: true}
	s.agents[a.id] = a
	s.starts.Add(1)
	return a
}

// start starts an agent, and tells how that went.
func (s *server) start(a *agent, l *line, c Command, err error) {
	defer s.starts.Done()
	var out io.Reader
	if err == nil {
		out, err = s.begin(a, c)
	}
	why := ""
	s.mu.Lock()
	a.starting = false
	if err != nil {
		s.endLocked(a)
		why = "the agent did not start: " + err.Error()
	}
	s.mu.Unlock()
	l.send(began, place{a.id, 1, 0}.bytes(), []byte(why))
	if err == nil {
		go s.hear(a, out)
		go s.give(a, l, 1, 0)
	}
}

// begin runs without the lock. An agent that was ended meanwhile never runs.
func (s *server) begin(a *agent, c Command) (out io.Reader, err error) {
	if !filepath.IsAbs(c.Path) {
		return nil, errors.New("its program has no full name")
	}
	a.cmd = exec.Command(c.Path, c.Args...)
	a.cmd.Dir = c.Dir
	a.cmd.Env = append([]string{}, c.Env...) // nothing of its own, also if there is none
	a.cmd.Stderr = &a.err
	a.cmd.WaitDelay = 5 * time.Second
	// It does not run before it is in its job objects, so it can start nothing outside those.
	a.cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED}
	if a.in, err = a.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	said, err := a.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := a.cmd.Start(); err != nil {
		return nil, err
	}
	pid := uint32(a.cmd.Process.Pid)
	job, err := confine(pid, s.sessions, c.Memory)
	if err == nil {
		s.mu.Lock()
		a.out = said
		if a.job = job; a.killed {
			err = errEnded
		}
		s.mu.Unlock()
	}
	if err == nil {
		err = resume(pid)
	}
	if err != nil {
		a.cmd.Process.Kill()
		a.cmd.Wait()
		return nil, err
	}
	return said, nil
}

// confine puts an agent that does not run yet in the job object of all sessions and in one
// of its own, inside that.
func confine(pid uint32, sessions windows.Handle, memory uint64) (job windows.Handle, err error) {
	if job, err = windows.CreateJobObject(nil, nil); err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			windows.CloseHandle(job)
		}
	}()
	var limit windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limit.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if memory > 0 {
		limit.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_JOB_MEMORY
		limit.JobMemoryLimit = uintptr(memory)
	}
	var pin runtime.Pinner // as in looksLocked
	pin.Pin(&limit)
	defer pin.Unpin()
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limit)), uint32(unsafe.Sizeof(limit))); err != nil {
		return 0, err
	}
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(p)
	in, err := isIn(p, sessions)
	if err != nil {
		return 0, err
	}
	if !in {
		if err := windows.AssignProcessToJobObject(sessions, p); err != nil {
			return 0, err
		}
	}
	return job, windows.AssignProcessToJobObject(job, p)
}

// resume lets a program run that was started without that. It has one thread.
func resume(pid uint32) error {
	all, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(all)
	var t windows.ThreadEntry32
	t.Size = uint32(unsafe.Sizeof(t))
	for err = windows.Thread32First(all, &t); err == nil; err = windows.Thread32Next(all, &t) {
		if t.OwnerProcessID != pid {
			continue
		}
		h, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, t.ThreadID)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(h)
		_, err = windows.ResumeThread(h)
		return err
	}
	return err
}

// hear keeps all that an agent says, until its end.
func (s *server) hear(a *agent, out io.Reader) {
	for err := error(nil); err == nil; {
		s.mu.Lock()
		// Only whole lines make it wait: of a line that is not whole the app can say nothing.
		for a.end-a.base > uint64(s.room) && a.line > a.base && !a.killed {
			a.on.Wait()
		}
		if a.end-max(a.line, a.base) > uint64(s.line) && !a.killed {
			a.broke = fmt.Sprintf("it wrote one line of more than %d MB", s.line>>20)
			a.killLocked()
		}
		part := a.spaceLocked()
		s.mu.Unlock()
		var n int
		n, err = out.Read(part)
		s.mu.Lock()
		if a.killed && a.end >= a.most {
			n = 0
		}
		if i := bytes.LastIndexByte(part[:n], '\n'); i >= 0 {
			a.line = a.end + uint64(i) + 1
		}
		a.parts[len(a.parts)-1] = a.parts[len(a.parts)-1][:piece-len(part)+n]
		a.end += uint64(n)
		a.on.Broadcast()
		s.mu.Unlock()
	}
	err := a.cmd.Wait()
	x := &Exit{Code: -1, Last: a.err.last()}
	if a.cmd.ProcessState != nil {
		x.Code = a.cmd.ProcessState.ExitCode()
	}
	if err != nil {
		x.Err = err.Error()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.broke != "" {
		x.Err = a.broke
	}
	a.exit = x
	a.on.Broadcast()
}

// spaceLocked gives the free room at the end of the last part. Only hear writes there.
func (a *agent) spaceLocked() []byte {
	n := len(a.parts)
	if n == 0 || len(a.parts[n-1]) == piece {
		a.parts = append(a.parts, make([]byte, 0, piece))
		n++
	}
	p := a.parts[n-1]
	return p[len(p):piece]
}

// fromLocked gives some of what the agent said from there on.
func (a *agent) fromLocked(at uint64) []byte {
	from := a.end
	for i := len(a.parts) - 1; i >= 0; i-- {
		p := a.parts[i]
		if from -= uint64(len(p)); from <= at {
			return p[at-from:]
		}
	}
	return nil
}

// doneLocked throws away what the app handled.
func (a *agent) doneLocked(to uint64) error {
	if to > a.end {
		return errBroken
	}
	if to <= a.base {
		return nil
	}
	a.base = to
	first := a.end // where the first part begins
	for _, p := range a.parts {
		first -= uint64(len(p))
	}
	for len(a.parts) > 1 && first+uint64(len(a.parts[0])) <= to { // in the last one, hear can be writing
		first += uint64(len(a.parts[0]))
		a.parts[0] = nil
		a.parts = a.parts[1:]
	}
	a.on.Broadcast()
	return nil
}

// lastTime is for reading what an agent wrote just before it was ended.
const lastTime = time.Second

// killLocked ends an agent and all that it started. What it said just before can still be
// read. Somebody else can have the other end of its output open too, so that is closed soon.
func (a *agent) killLocked() {
	a.killed = true
	if a.job != 0 { // else it does not run yet, and never will
		windows.TerminateJobObject(a.job, 1)
		windows.CloseHandle(a.job)
		a.job = 0
		a.most = a.end + piece
		time.AfterFunc(lastTime, func() { a.out.Close() })
	}
	a.on.Broadcast()
}

// goneLocked forgets an agent once it was ended and the app knows how.
func (s *server) goneLocked(a *agent) {
	if a.killed && a.told {
		delete(s.agents, a.id)
	}
}

// endLocked ends an agent that nobody can claim any more.
func (s *server) endLocked(a *agent) {
	a.killLocked()
	a.owner, a.kept = nil, nil
	delete(s.agents, a.id)
	a.on.Broadcast()
}

func (a *agent) looksLocked() (l looks) {
	if a.job == 0 {
		return l
	}
	var list struct { // JOBOBJECT_BASIC_PROCESS_ID_LIST
		all, here uint32
		ids       [4096]uintptr
	}
	var m struct{ now, peak uint64 }
	// Go does not see that Windows gets these addresses. On a stack that moves during the
	// call, Windows would write to the old place and all of it stay 0.
	var pin runtime.Pinner
	pin.Pin(&list)
	pin.Pin(&m)
	defer pin.Unpin()
	if windows.QueryInformationJobObject(a.job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil) == nil {
		l.Programs = []int{}
		for _, id := range list.ids[:min(int(list.here), len(list.ids))] {
			l.Programs = append(l.Programs, int(id))
		}
	}
	const usage = 28 // JobObjectMemoryUsageInformation
	if windows.QueryInformationJobObject(a.job, usage, uintptr(unsafe.Pointer(&m)), uint32(unsafe.Sizeof(m)), nil) == nil {
		l.Memory = m.now
	}
	return l
}

// tail is the end of what an agent writes as errors.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

const tailSize = 2000

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > tailSize {
		t.buf = bytes.Clone(t.buf[len(t.buf)-tailSize:])
	}
	return len(p), nil
}

func (t *tail) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(t.buf), ""))
}
