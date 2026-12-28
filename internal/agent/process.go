package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// process is an agent with all that it started. A run knows no more of it than this, so
// that one can also be held by another program, see Holder. So nothing that only counts in this
// program comes through: no command, file or handle, and no error that has to be looked into.
type process interface {
	// start starts the agent, and started comes right after that: it sets the limits
	// for the agent and for all that it starts.
	start() error
	started()

	// Read gives what the agent says, and io.EOF after the end, however often it is
	// asked. It confirms nothing: who reads can be far ahead of what was handled. A process
	// that another program holds is told that separately; see Handled in internal/holder.
	//
	// Write says how much of it was taken, also if that is not all. Taken is what went into
	// the input of the agent, and not what only another program has. After an error it is a
	// lower bound: the agent can have read more. So nothing may count on it that would do
	// harm if the agent did get the rest.
	//
	// Close tells the agent that nothing more comes.
	io.ReadWriteCloser

	// wait is called once, after all was read. No write still waits after it.
	wait() exit
	// kill ends the agent and all that it started, and with that a read and a write that
	// are under way. More than once does no harm.
	kill()

	// programs lists by number all that runs in it, and memory tells how much that uses.
	// Not everywhere can that be seen.
	programs() (map[int]bool, bool)
	memory() (uint64, bool)
}

// exit is how an agent ended.
type exit struct {
	code int    // -1 if there is none
	err  string // what went wrong, or nothing
	last string // the end of what it wrote as errors
}

// process makes the agent of a job, in its sandbox if it has one. It does not start yet.
func (h *Host) process(j Job, env, args []string) (process, error) {
	if j.Box != nil {
		name := "claude"
		if j.Account.Kind == wire.OpenAI {
			name = "codex"
		}
		c, err := j.Box.Agent(context.Background(), j.Folder, env, append([]string{name}, args...)...)
		if err != nil {
			return nil, err
		}
		return newGroup(c, h.Mark), nil
	}
	path, err := h.program(j.Account.Kind)
	if err != nil {
		return nil, err
	}
	c := exec.Command(path, args...)
	c.Dir = j.Folder
	c.Env = env
	if p, ok := h.inHolder(c); ok {
		return p, nil
	}
	return newGroup(c, h.Mark), nil
}

// Holder is how the app has its agents start in a program of their own, the holder, that
// can go on while Workmate itself is replaced. Without On they never do. Only Windows has it.
// Nothing here is called with a lock held that a session needs, except On and Says.
type Holder struct {
	// On says that an agent that starts now, directly on this computer, goes in there.
	On func() bool
	// File gives the program, which was looked at just before. Nobody can change it until
	// letGo is called.
	File func() (path string, letGo func(), err error)
	// Says hears why agents start without it, or nothing once they do start in there.
	Says func(problem string)
	// Gone hears that a holder ended, so that its file can go.
	Gone func()

	Sessions string // for tests, which can run in a session: another name for the job object of all sessions
}

// direct is the part of a group that is the same everywhere: a program that this one
// started itself, and its pipes.
type direct struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    io.Reader
	stderr tail
}

func (d *direct) start() (err error) {
	d.cmd.Stderr = &d.stderr
	d.cmd.WaitDelay = 5 * time.Second
	if d.in, err = d.cmd.StdinPipe(); err != nil {
		return err
	}
	if d.out, err = d.cmd.StdoutPipe(); err != nil {
		return err
	}
	if err := d.cmd.Start(); err != nil {
		return fmt.Errorf("the agent did not start: %w", err)
	}
	return nil
}

func (d *direct) Read(b []byte) (int, error) {
	n, err := d.out.Read(b)
	if errors.Is(err, os.ErrClosed) { // wait closes it
		err = io.EOF
	}
	return n, err
}

func (d *direct) Write(b []byte) (int, error) { return d.in.Write(b) }
func (d *direct) Close() error                { return d.in.Close() }

func (d *direct) wait() exit {
	err := d.cmd.Wait()
	x := exit{code: -1, last: d.stderr.last()}
	if d.cmd.ProcessState != nil {
		x.code = d.cmd.ProcessState.ExitCode()
	}
	if err != nil {
		x.err = err.Error()
	}
	return x
}

func (g *group) memory() (uint64, bool) {
	n, ok := used(map[string]*group{"": g})[""]
	return n, ok
}

// memories asks all for their memory. Those of this program go together, because on Linux
// each question goes over all that runs on the computer.
func memories(all map[string]process) map[string]uint64 {
	out, own := map[string]uint64{}, map[string]*group{}
	for id, p := range all {
		if g, ok := p.(*group); ok {
			own[id] = g
		} else if n, ok := p.memory(); ok {
			out[id] = n
		}
	}
	for id, n := range used(own) {
		out[id] = n
	}
	return out
}
