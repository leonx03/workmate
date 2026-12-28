package holder

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

var (
	// ErrTaken says that another app is linked.
	ErrTaken = errors.New("another app is linked to the holder")
	// ErrNumber says that this app does not read what that holder says. It changed nothing there.
	ErrNumber = errors.New("this version of Workmate does not read what the holder says")
	// ErrLetGo is what reading and writing give once the agent was let go.
	ErrLetGo = errors.New("this agent was let go")
	// ErrGone says that the holder is gone, and all its agents with it.
	ErrGone = errors.New("the program that holds the agents is gone")
	// ErrUnsure comes with one of the others, for a message that was on its way then: the
	// agent can have it as a whole.
	ErrUnsure = errors.New("nobody knows whether the agent got this message")
)

const (
	startTime  = 30 * time.Second // for a holder to say its name
	linkTime   = 10 * time.Second // for one that is busy with somebody else
	answerTime = time.Minute      // for an answer, and for a start that a virus scanner holds up
	stillTime  = 10 * time.Second // that nothing of a message goes through, before the line is broken
	endTime    = 2 * time.Second  // for a holder to end its agents, before Windows does that
)

// Start starts a holder from this file, and gives the name of its pipe. Only programs that
// run from the same file as this one can link to it. In sessions is the name of the job
// object with all that sessions start: the holder puts its agents in there, and refuses who
// is in it. That is a check on what Windows shows of a program, and no wall between programs
// of one user.
//
// The holder makes the name itself, so nobody can have it before.
func Start(file, sessions string) (name string, err error) {
	own, _, err := who(windows.GetCurrentProcessId(), 0)
	if err != nil {
		return "", err
	}
	c := exec.Command(file, own, sessions)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if c.Dir, err = windows.GetSystemDirectory(); err != nil { // so that it keeps no folder of the app open
		return "", err
	}
	for _, v := range os.Environ() { // a session did not start it
		if !strings.HasPrefix(strings.ToUpper(v), "WORKMATE_AGENT=") {
			c.Env = append(c.Env, v)
		}
	}
	out, err := c.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := c.Start(); err != nil {
		return "", fmt.Errorf("the holder did not start: %w", err)
	}
	late := time.AfterFunc(startTime, func() { c.Process.Kill() })
	said, err := bufio.NewReader(io.LimitReader(out, 1<<10)).ReadString('\n')
	out.Close()
	name = strings.TrimSpace(said)
	if !late.Stop() || err != nil || !strings.HasPrefix(name, names) {
		c.Process.Kill()
		c.Wait()
		return "", fmt.Errorf("the holder did not start: %s", name)
	}
	c.Process.Release() // it can go on longer than this app
	return name, nil
}

// Link is the line of this app to a holder. If it breaks, or is closed, the holder ends
// all agents that were not let go.
type Link struct {
	// Held are the agents that an app let go, at the moment of linking.
	Held []Held

	f    *ends
	l    *line
	gone chan struct{} // closed when the line is

	late time.Duration // answerTime, except in tests

	call    sync.Mutex // one question at a time
	answers chan error

	mu     sync.Mutex
	ending bool                    // the app said that all has to end
	on     func(body []byte) error // what is done with the answer, before anything after it is read
	agents map[uint32]*Agent
}

// Dial links to the holder with this name. It has to run from this file.
func Dial(name, file, sessions string) (*Link, error) {
	return dial(name, file, sessions, number, linkTime)
}

func dial(name, file, sessions string, own int, wait time.Duration) (*Link, error) {
	f, err := open(name, file, sessions, wait)
	if err != nil {
		return nil, err
	}
	k := &Link{f: f, l: newLine(f), gone: make(chan struct{}), late: answerTime, answers: make(chan error, 1), agents: map[uint32]*Agent{}}
	f.still = stillTime
	f.waits(time.Now().Add(answerTime))
	if err := k.greet(own); err != nil {
		f.Close()
		return nil, err
	}
	f.waits(time.Time{})
	go k.read()
	return k, nil
}

func (k *Link) greet(own int) error {
	var g greeting
	if err := k.hears(hello, &g); err != nil {
		return err
	}
	if !reads(own, g.Number) {
		return fmt.Errorf("%w: it has number %d, and this is %d", ErrNumber, g.Number, own)
	}
	if err := k.l.json(link, g); err != nil {
		return err
	}
	return k.hears(welcome, &k.Held)
}

func (k *Link) hears(want byte, v any) error {
	kind, body, err := k.l.read(most)
	if err != nil {
		return err
	}
	if kind == refused {
		return fmt.Errorf("the holder refuses this: %s", body)
	}
	if kind != want || json.Unmarshal(body, v) != nil {
		return errBroken
	}
	return nil
}

// read never waits for anybody in this app: what an agent says is kept until somebody
// reads it. That is not much, because the holder sends no more than it keeps itself.
func (k *Link) read() {
	defer k.breaks()
	for {
		kind, body, err := k.l.read(most)
		if err != nil {
			return
		}
		switch kind {
		case answer, failed:
			k.mu.Lock()
			on := k.on
			k.on = nil
			if on == nil {
				k.mu.Unlock()
				return // nobody asked
			}
			if kind == failed {
				err = errors.New(string(body))
			} else {
				err = on(body)
			}
			k.mu.Unlock()
			k.answers <- err
			continue
		}
		p, rest, err := parsePlace(body)
		if err != nil {
			return
		}
		k.mu.Lock()
		if a := k.agents[p.agent]; a != nil && a.claim == p.claim {
			err = a.hearLocked(kind, p.at, rest)
		}
		k.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// breaks is the end of the line. All that waits for something hears it.
func (k *Link) breaks() {
	k.f.Close()
	k.l.shut()
	close(k.gone)
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, a := range k.agents {
		if a.exit == nil {
			a.exit = &Exit{Code: -1, Err: ErrGone.Error()}
		}
		a.on.Broadcast()
	}
}

// send says something to the holder. If that does not go through the line is broken, and with
// that all that waits for this holder goes on.
func (k *Link) send(kind byte, parts ...[]byte) error {
	err := k.l.send(kind, parts...)
	if err != nil {
		k.f.Close()
	}
	return err
}

// Close breaks the line, and returns when nothing more comes over it.
func (k *Link) Close() {
	k.f.Close()
	<-k.gone
}

// Gone is closed when the line is broken, whoever did that.
func (k *Link) Gone() <-chan struct{} { return k.gone }

// End ends all agents, also those that no app claimed, and the holder. If the holder does
// not do it soon, because something holds it up, Windows ends it, and with it its agents.
func (k *Link) End() {
	k.mu.Lock()
	k.ending = true
	k.mu.Unlock()
	go k.send(endAll) // it waits if nobody reads there
	select {
	case <-k.gone:
	case <-time.After(endTime):
		windows.TerminateProcess(k.f.other, 1)
		k.Close()
	}
}

// Finish is called once, after the end of the line. It returns when the holder is gone. One
// that was not told to end, and is still there after a moment, hangs: Windows ends it, or
// its agents would go on without anybody. So it is not for who let an agent go.
func (k *Link) Finish() {
	<-k.gone
	k.mu.Lock()
	told := k.ending
	k.mu.Unlock()
	if x, err := windows.WaitForSingleObject(k.f.other, uint32(endTime.Milliseconds())); (err != nil || x != windows.WAIT_OBJECT_0) && !told {
		windows.TerminateProcess(k.f.other, 1)
		windows.WaitForSingleObject(k.f.other, uint32(endTime.Milliseconds()))
	}
	windows.CloseHandle(k.f.other)
}

// ask asks one thing. What is done with the answer is done before anything else that comes.
func (k *Link) ask(kind byte, on func(body []byte) error, parts ...[]byte) error {
	k.call.Lock()
	defer k.call.Unlock()
	k.mu.Lock()
	k.on = on
	k.mu.Unlock()
	if k.send(kind, parts...) != nil {
		return ErrGone
	}
	late := time.NewTimer(k.late)
	defer late.Stop()
	select {
	case err := <-k.answers:
		return err
	case <-k.gone:
	case <-late.C:
		k.Close() // the answer could come later, and then it would be that to another question
	}
	select {
	case err := <-k.answers: // it came just before
		return err
	default:
		return ErrGone
	}
}

func nothing([]byte) error { return nil }

// Start starts an agent. This app has it then, without a claim. If that takes too long, only
// this start fails: all else goes on meanwhile, and what still comes of it is ended.
func (k *Link) Start(c Command) (*Agent, error) { return k.StartIn(c, k.late) }

// StartIn is Start with a time of its own for what is too long.
func (k *Link) StartIn(c Command, most time.Duration) (*Agent, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	var a *Agent
	if err := k.ask(start, func(b []byte) (err error) { a, err = k.hasLocked(b); return err }, b); err != nil {
		return nil, err
	}
	late := time.AfterFunc(most, func() {
		a.Kill()
		k.mu.Lock()
		defer k.mu.Unlock()
		if !a.begun && a.wrong == nil {
			a.wrong = errors.New("the agent did not start: it took too long")
			a.on.Broadcast()
		}
	})
	k.mu.Lock()
	defer k.mu.Unlock()
	for !a.begun && a.wrong == nil && a.exit == nil {
		a.on.Wait()
	}
	if !late.Stop() && a.wrong == nil {
		a.wrong = errors.New("the agent did not start: it took too long")
	}
	switch {
	case a.wrong != nil:
		delete(k.agents, a.id)
		return nil, a.wrong
	case !a.begun:
		return nil, ErrGone
	}
	return a, nil
}

// Claim takes over an agent that was let go. Reading goes on from the first byte that was
// not handled. After this nobody can use the package any more, so ask for that first.
func (k *Link) Claim(h Held) (*Agent, error) {
	var a *Agent
	err := k.ask(claim, func(b []byte) (err error) { a, err = k.hasLocked(b); return err }, place{h.ID, h.Claims, 0}.bytes())
	return a, err
}

func (k *Link) hasLocked(b []byte) (*Agent, error) {
	p, rest, err := parsePlace(b)
	if err != nil {
		return nil, err
	}
	to, _, err := parseLetting(rest)
	if err != nil {
		return nil, err
	}
	a := &Agent{link: k, id: p.agent, claim: p.claim, on: sync.NewCond(&k.mu), came: p.at, last: to.last, sent: to.sent}
	k.agents[a.id] = a
	return a, nil
}

// Package is what an app left with an agent that it let go.
type Package struct {
	Read int64 // up to this byte of what the agent said was all handled
	Sent int64 // so many bytes the agent got, all of them taken
	Data []byte
}

// Package gives what was left with an agent, exactly as it was given. It fails if somebody
// claimed that agent since.
func (k *Link) Package(h Held) (p Package, err error) {
	err = k.ask(parcel, func(b []byte) error {
		at, rest, err := parsePlace(b)
		if err != nil {
			return err
		}
		to, data, err := parseLetting(rest)
		p = Package{int64(at.at), int64(to.sent), data}
		return err
	}, place{h.ID, h.Claims, 0}.bytes())
	return p, err
}

// Agent is an agent in the holder that this app has. It does what the process of
// internal/agent does, in the same words. Besides, the app has to say with Handled how far
// it is, and can let the agent go.
type Agent struct {
	link      *Link
	id, claim uint32
	writing   sync.Mutex // one message at a time

	// All under the lock of the link.
	on         *sync.Cond
	said       [][]byte // not read yet
	came       uint64   // all that came, also what was read already
	last, sent uint64   // the number of the last message that was taken, and all bytes
	took       *took    // of the message that is on its way
	begun      bool     // it runs, or ran
	wrong      error    // or why it did not start
	exit       *Exit
	loose      bool
	killed     bool
}

type took struct {
	n   int
	err error
}

func (a *Agent) hearLocked(kind byte, at uint64, rest []byte) error {
	defer a.on.Broadcast()
	switch kind {
	case began:
		if a.begun = len(rest) == 0; !a.begun && a.wrong == nil {
			a.wrong = errors.New(string(rest))
		}
	case output:
		if at != a.came || a.exit != nil {
			return errBroken
		}
		a.said, a.came = append(a.said, rest), a.came+uint64(len(rest))
	case taken:
		to, why, err := parseLetting(rest)
		if err != nil {
			return err
		}
		t := &took{n: int(to.sent)}
		if len(why) > 0 {
			t.err = errors.New(string(why))
		} else {
			a.last, a.sent = at, a.sent+to.sent
		}
		a.took = t
	case ended:
		var x Exit
		if err := json.Unmarshal(rest, &x); err != nil {
			return errBroken
		}
		a.exit = &x
	default:
		return errBroken
	}
	return nil
}

// Read gives what the agent says, and io.EOF after its end. It says nothing about what was
// handled: the holder keeps all until it hears that.
func (a *Agent) Read(b []byte) (int, error) {
	a.link.mu.Lock()
	defer a.link.mu.Unlock()
	for len(a.said) == 0 && a.exit == nil && !a.loose {
		a.on.Wait()
	}
	if a.loose {
		return 0, ErrLetGo
	}
	if len(a.said) == 0 {
		return 0, io.EOF
	}
	n := copy(b, a.said[0])
	if a.said[0] = a.said[0][n:]; len(a.said[0]) == 0 {
		a.said[0] = nil
		a.said = a.said[1:]
	}
	return n, nil
}

// Handled says that the app is done with all that the agent said up to this byte, counted
// from its start. Only then the holder throws that away. While much is not handled, the
// agent waits with writing.
func (a *Agent) Handled(upto int64) {
	a.link.mu.Lock()
	ok := !a.loose && upto >= 0 && uint64(upto) <= a.came
	a.link.mu.Unlock()
	if ok {
		a.link.send(handled, a.at(uint64(upto)))
	}
}

func (a *Agent) at(n uint64) []byte { return place{a.id, a.claim, n}.bytes() }

// Write gives the agent one message, and returns once that went into its input as a whole.
// If it went wrong, the count is what surely went in: it can be more. With ErrUnsure it can
// be all of it.
func (a *Agent) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if len(b) > MostInput {
		return 0, fmt.Errorf("a message of %d MB is too large for an agent", len(b)>>20)
	}
	a.writing.Lock()
	defer a.writing.Unlock()
	k := a.link
	k.mu.Lock()
	if err := a.closedLocked(); err != nil {
		k.mu.Unlock()
		return 0, err
	}
	a.took = nil
	p := a.at(a.last + 1)
	k.mu.Unlock()
	if err := k.send(input, p, b); errors.Is(err, errShut) {
		return 0, ErrGone // nothing of it went out
	} else if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrGone, ErrUnsure)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for a.took == nil {
		if err := a.closedLocked(); err != nil {
			return 0, fmt.Errorf("%w: %w", err, ErrUnsure)
		}
		a.on.Wait()
	}
	return a.took.n, a.took.err
}

// closedLocked tells why nothing more goes in.
func (a *Agent) closedLocked() error {
	switch {
	case a.loose:
		return ErrLetGo
	case a.exit != nil:
		return errEnded
	}
	return nil
}

// Close tells the agent that nothing more comes.
func (a *Agent) Close() error {
	a.writing.Lock()
	defer a.writing.Unlock()
	a.link.mu.Lock()
	err := a.closedLocked()
	a.link.mu.Unlock()
	if err != nil {
		return err
	}
	return a.link.send(noMore, a.at(0))
}

// Wait gives how the agent ended. No write hangs after that.
func (a *Agent) Wait() Exit {
	a.link.mu.Lock()
	defer a.link.mu.Unlock()
	for a.exit == nil && !a.loose {
		a.on.Wait()
	}
	if a.exit == nil {
		return Exit{Code: -1, Err: ErrLetGo.Error()}
	}
	return *a.exit
}

// Kill ends the agent and all that it started, and with that a read and a write that are
// under way. More than once does no harm.
func (a *Agent) Kill() {
	a.link.mu.Lock()
	done := a.killed || a.loose
	a.killed = a.killed || !a.loose
	a.link.mu.Unlock()
	if !done {
		a.link.ask(kill, nothing, a.at(0))
	}
}

func (a *Agent) looks() (l looks) {
	a.link.mu.Lock()
	done := a.killed || a.loose
	a.link.mu.Unlock()
	if !done {
		a.link.ask(look, func(b []byte) error { return json.Unmarshal(b, &l) }, a.at(0))
	}
	return l
}

// Programs lists by number all that runs in it.
func (a *Agent) Programs() (map[int]bool, bool) {
	l := a.looks()
	if l.Programs == nil {
		return nil, false
	}
	all := map[int]bool{}
	for _, id := range l.Programs {
		all[id] = true
	}
	return all, true
}

// Memory tells how much it uses, with all that it started.
func (a *Agent) Memory() (uint64, bool) {
	l := a.looks()
	return l.Memory, l.Programs != nil
}

// LetGo leaves the agent with the holder, for the next app or for this one again. All that
// it said up to the byte read was handled, and it got as many bytes as sent. The holder
// takes it only if that fits with what it knows, and else nothing changes. Then nobody
// here can read or write any more.
func (a *Agent) LetGo(read, sent int64, data []byte) (Held, error) {
	if len(data) > MostPackage {
		return Held{}, fmt.Errorf("a package of %d MB is too large", len(data)>>20)
	}
	if read < 0 || sent < 0 {
		return Held{}, errBroken
	}
	if !a.writing.TryLock() {
		return Held{}, errors.New("a message to this agent is still on its way")
	}
	defer a.writing.Unlock()
	k := a.link
	k.mu.Lock()
	last := a.last
	if err := a.closedLocked(); errors.Is(err, ErrLetGo) {
		k.mu.Unlock()
		return Held{}, err
	}
	k.mu.Unlock()
	err := k.ask(letGo, func([]byte) error {
		a.loose, a.said = true, nil
		delete(k.agents, a.id)
		a.on.Broadcast()
		return nil
	}, a.at(uint64(read)), letting{uint64(sent), last}.bytes(), data)
	return Held{a.id, a.claim, true}, err
}
