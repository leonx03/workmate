package agent

import (
	"cmp"
	"errors"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/holder"
)

// CanHold says that agents can start in the holder on this kind of computer.
const CanHold = true

const (
	holdTime  = 10 * time.Second // that an agent waits for the holder, before it starts without it
	againTime = 5 * time.Minute  // after it went wrong, until an agent tries the holder again
	askTime   = 2 * time.Second  // for what an agent uses, before nobody knows it
	closeTime = time.Second      // for the sessions, when Workmate closes, before the holder ends without them
)

// holding is the holder of this app: one for all agents that start in there.
type holding struct {
	mu     sync.Mutex
	link   *holder.Link
	agents int           // that are in there, or start there now
	starts chan struct{} // closed once the start of the holder that goes on now is over
	began  time.Time     // that start
	failed time.Time     // when it went wrong last
	closed bool
	over   sync.Once // its end when Workmate closes
}

// ---- The holder itself ----

func (h *Host) houses() bool { return h.Holder.On != nil && h.Holder.On() }

// getHolder has the holder there for the agents that start next. Who calls it has no lock,
// because it waits for that, but not for long: then the agent starts without it.
func (h *Host) getHolder() {
	if !h.houses() {
		return
	}
	x := &h.holding
	x.mu.Lock()
	if x.closed || x.link != nil || time.Since(x.failed) < againTime {
		x.mu.Unlock()
		return
	}
	if x.starts == nil {
		x.starts, x.began = make(chan struct{}), time.Now()
		go h.startHolder(x.starts)
	}
	over, late := x.starts, time.NewTimer(holdTime-time.Since(x.began))
	x.mu.Unlock()
	defer late.Stop()
	select {
	case <-over:
	case <-late.C:
		h.Holder.Says("the program that holds the agents takes too long to start")
	}
}

func (h *Host) startHolder(over chan struct{}) {
	k, err := h.linkHolder()
	x := &h.holding
	x.mu.Lock()
	closed := x.closed
	if x.starts = nil; err != nil {
		x.failed = time.Now()
	} else if !closed {
		x.link = k
	}
	x.mu.Unlock()
	if err != nil {
		h.Holder.Says(err.Error())
	} else {
		go h.watchHolder(k)
		if h.Holder.Says(""); closed {
			k.End()
		}
	}
	close(over)
	h.LeaveHolder() // it can be switched off meanwhile
}

func (h *Host) linkHolder() (*holder.Link, error) {
	if h.Holder.Sessions == "" && InSession() {
		return nil, errors.New("a session started this Workmate, and the program that holds the agents lets in nobody from a session")
	}
	file, letGo, err := h.Holder.File()
	if err != nil {
		return nil, err
	}
	defer letGo()
	all := cmp.Or(h.Holder.Sessions, sessionsJob)
	name, err := holder.Start(file, all)
	if err != nil {
		return nil, err
	}
	return holder.Dial(name, file, all)
}

// watchHolder waits for the end of a holder. If nobody here wanted that, its agents ended
// with it, and each session tells that itself.
func (h *Host) watchHolder(k *holder.Link) {
	<-k.Gone()
	x := &h.holding
	x.mu.Lock()
	itself := x.link == k
	if itself {
		x.link, x.failed = nil, time.Now()
	}
	x.mu.Unlock()
	if itself {
		h.Holder.Says("the program that holds the agents ended, and the agents in it too")
	}
	k.Finish()
	h.Holder.Gone()
}

// TryHolder starts the holder at once, so that a person who just switched it on sees
// whether it works.
func (h *Host) TryHolder() {
	h.holding.mu.Lock()
	h.holding.failed = time.Time{}
	h.holding.mu.Unlock()
	go h.getHolder()
}

// LeaveHolder ends the holder if no agent starts in there any more, and none is in there.
func (h *Host) LeaveHolder() {
	if h.houses() {
		return
	}
	x := &h.holding
	x.mu.Lock()
	k := x.link
	if x.agents > 0 {
		k = nil
	}
	if k != nil {
		x.link = nil
	}
	x.mu.Unlock()
	if k != nil {
		k.End()
	}
}

// closeHolder ends the holder with all that is in it, and none starts after that. It needs no
// lock of a session, and returns when that is done, whoever asked for it first.
func (h *Host) closeHolder() {
	x := &h.holding
	x.over.Do(func() {
		x.mu.Lock()
		k := x.link
		x.link, x.closed = nil, true
		x.mu.Unlock()
		if k != nil {
			k.End()
		}
	})
}

// closesHolder ends the holder soon, also if a session is still held up by it then.
func (h *Host) closesHolder() (stop func() bool) {
	return time.AfterFunc(closeTime, h.closeHolder).Stop
}

// ---- An agent in it ----

// inHolder gives an agent that starts in the holder, if that is there and agents go there.
// The command stays, for if it does not start there.
func (h *Host) inHolder(c *exec.Cmd) (process, bool) {
	if !h.houses() || c.Err != nil {
		return nil, false
	}
	x := &h.holding
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.link == nil || time.Since(x.failed) < againTime {
		return nil, false
	}
	x.agents++
	own := newGroup(c, h.Mark)
	return &housed{process: own, own: own, host: h, link: x.link, cmd: c}, true
}

func (h *Host) leftHolder() {
	h.holding.mu.Lock()
	h.holding.agents--
	h.holding.mu.Unlock()
	go h.LeaveHolder()
}

// housed is an agent in the holder. If it does not start there, it is one that this program
// started itself, as without a holder.
type housed struct {
	process
	own  *group // for if it does not start there; both ways it has the same limit
	host *Host
	link *holder.Link
	cmd  *exec.Cmd
}

func (p *housed) start() error {
	a, err := p.inside()
	if err == nil {
		p.process = &remote{Agent: a, host: p.host}
		p.host.Holder.Says("")
		return nil
	}
	p.host.leftHolder()
	if err := p.process.start(); err != nil {
		return err // so it was not the holder
	}
	p.host.holding.mu.Lock()
	p.host.holding.failed = time.Now()
	p.host.holding.mu.Unlock()
	p.host.Holder.Says(err.Error())
	return nil
}

// inside starts it there. All sessions wait for this start, so also a holder that says
// nothing at all may not hold it up for long. What comes after that is ended.
func (p *housed) inside() (*holder.Agent, error) {
	path, err := filepath.Abs(p.cmd.Path)
	if err != nil {
		return nil, err
	}
	c := holder.Command{Path: path, Args: p.cmd.Args[1:], Env: p.cmd.Env, Dir: p.cmd.Dir, Memory: p.own.most}
	var a *holder.Agent
	over := make(chan struct{})
	go func() {
		defer close(over)
		a, err = p.link.StartIn(c, holdTime)
	}()
	select {
	case <-over:
		return a, err
	case <-time.After(holdTime + askTime):
	}
	go func() {
		if <-over; a != nil {
			a.Kill()
		}
	}()
	return nil, errors.New("the program that holds the agents does not answer")
}

// handled tells the holder up to which byte all is handled, so that it can forget that.
func (p *housed) handled(upto int64) {
	if a, ok := p.process.(*remote); ok {
		a.Handled(upto)
	}
}

// remote is an agent that runs in the holder.
type remote struct {
	*holder.Agent
	host *Host
}

func (a *remote) start() error { return nil }
func (a *remote) started()     {} // the holder did all of it before the agent began

// Write counts a message that the agent can have got as one that it got. Else a new agent
// gets it too when this one is gone, and what it asks happens twice.
func (a *remote) Write(b []byte) (int, error) {
	n, err := a.Agent.Write(b)
	if errors.Is(err, holder.ErrUnsure) {
		n = len(b)
	}
	return n, err
}

// Close waits for nothing: a session lets its agent go with locks held that others need.
func (a *remote) Close() error {
	go a.Agent.Close()
	return nil
}

func (a *remote) wait() exit {
	x := a.Wait()
	a.host.leftHolder()
	return exit{x.Code, x.Err, x.Last}
}

// kill waits only a moment for a holder that does not answer: that goes on by itself. When
// Workmate closes it does not wait at all, because the holder ends after this.
func (a *remote) kill() {
	over := make(chan struct{})
	go func() { a.Kill(); close(over) }()
	if a.host.closing.Load() {
		return
	}
	select {
	case <-over:
	case <-time.After(askTime):
	}
}

func (a *remote) programs() (map[int]bool, bool) { return soon(a.Programs) }
func (a *remote) memory() (uint64, bool)         { return soon(a.Memory) }

// soon asks something of the holder. What does not come in time cannot be seen.
func soon[T any](ask func() (T, bool)) (T, bool) {
	type answer struct {
		it T
		ok bool
	}
	c := make(chan answer, 1)
	go func() { it, ok := ask(); c <- answer{it, ok} }()
	select {
	case x := <-c:
		return x.it, x.ok
	case <-time.After(askTime):
		return *new(T), false
	}
}
