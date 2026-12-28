//go:build check

package agent

import (
	"bytes"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// Relay stands between a session and its real agent, for the checks. It keeps what the
// agent said, so that one app after another can read on from any byte of it. It reads
// from the agent only while an app does.
type Relay struct {
	Log func(Seen) // of all that happens, in order

	mu      sync.Mutex
	more    *sync.Cond
	agent   process
	said    []byte
	over    bool // the agent said all
	reading bool
	seat    *seat
	once    sync.Once
	end     exit
}

// Seen is one thing that happened in a session. TestRecorded reads a list of these.
type Seen struct {
	MS    int64       `json:"ms"`
	Out   string      `json:"out,omitempty"` // a line of the agent, just before it is handled
	In    string      `json:"in,omitempty"`  // a line that the agent got
	Event *wire.Event `json:"event,omitempty"`
	Do    string      `json:"do,omitempty"`  // what a person does: begin (in the folder Text), say, compact, stop, yes or no
	ID    string      `json:"id,omitempty"`  // of that message
	Nth   int         `json:"nth,omitempty"` // of the questions so far, from 1: which one is answered
	Text  string      `json:"text,omitempty"`
}

// Stand lets the agents of an app start behind this relay. It is for one agent.
func (x *Relay) Stand(h *Host) {
	x.more = sync.NewCond(&x.mu)
	x.Next(h)
	h.trial.made = func(p process) process {
		x.agent = p
		x.seat = &seat{Relay: x}
		return x.seat
	}
}

// Next lets another app take over from the one before.
func (x *Relay) Next(h *Host) {
	h.trial = &trial{heard: func(line []byte) { x.Log(Seen{Out: string(line)}) }}
}

// Unlike says where the lines that the apps handled are not all that the agent wrote, once
// each and in that order. It is empty if they are.
func (x *Relay) Unlike(handled []string) string {
	x.mu.Lock()
	wrote := []string{}
	for l := range bytes.Lines(x.said) {
		if l = bytes.TrimSpace(l); len(l) > 0 {
			wrote = append(wrote, string(l))
		}
	}
	x.mu.Unlock()
	at := 0
	for at < min(len(wrote), len(handled)) && wrote[at] == handled[at] {
		at++
	}
	if at == len(wrote) && at == len(handled) {
		return ""
	}
	line := func(list []string) string {
		if at < len(list) {
			return cut(list[at], 300)
		}
		return "nothing"
	}
	return fmt.Sprintf("the agent wrote %d lines and %d were handled; line %d is\n%s\nand handled was\n%s", len(wrote), len(handled), at+1, line(wrote), line(handled))
}

// Do does something as a person, between two lines of the agent.
func (x *Relay) Do(h *Host, session string, what Seen, do func()) {
	if r := h.get(session); r != nil {
		r.work.Lock()
		defer r.work.Unlock()
	}
	x.Log(what)
	do()
}

// Swapped is how it went when one app took over from another.
type Swapped struct {
	Why   string // it could not, because of this
	Same  bool   // the new one has exactly the state of the old one
	Ahead int64  // bytes that the old one had read and not handled
	Took  time.Duration
	First string // what was in the way when it began to wait, if anything was
}

// Swap gives a session from one app to another, and lets nobody read for a while in
// between.
func (x *Relay) Swap(from, to *Host, session string, accounts []Account, wait, unread time.Duration) (s Swapped, err error) {
	r := from.get(session)
	if r == nil {
		return Swapped{Why: notThere}, nil
	}
	r.work.Lock()
	r.mu.Lock()
	s.First = r.quiet()
	r.mu.Unlock()
	r.work.Unlock()
	began := time.Now()
	p, why := r.letGo(wait)
	if s.Took = time.Since(began); why != "" {
		s.Why = why
		return s, nil
	}
	x.mu.Lock()
	s.Ahead = x.seat.at - p.read
	x.seat.closed = true
	x.seat = &seat{Relay: x, at: p.read}
	x.more.Broadcast()
	x.mu.Unlock()
	time.Sleep(unread)
	n, err := to.unpack(p, accounts, nil, x.seat)
	if err != nil {
		return s, err
	}
	n.mu.Lock()
	again, _, err := n.pack()
	n.mu.Unlock()
	if err != nil {
		return s, err
	}
	s.Same = bytes.Equal(again.data, p.data)
	return s, to.goOn(n)
}

// seat is the agent as one app has it.
type seat struct {
	*Relay
	at     int64
	closed bool
}

func (v *seat) Read(b []byte) (int, error) {
	x := v.Relay
	x.mu.Lock()
	defer x.mu.Unlock()
	for {
		switch {
		case v.closed:
			return 0, io.EOF
		case v.at < int64(len(x.said)):
			n := copy(b, x.said[v.at:])
			v.at += int64(n)
			return n, nil
		case x.over:
			return 0, io.EOF
		case x.reading:
			x.more.Wait()
			continue
		}
		x.reading = true
		x.mu.Unlock()
		some := make([]byte, 64<<10)
		n, err := x.agent.Read(some)
		x.mu.Lock()
		x.said, x.over, x.reading = append(x.said, some[:n]...), err != nil, false
		x.more.Broadcast()
	}
}

func (v *seat) Write(b []byte) (int, error) {
	v.Log(Seen{In: string(bytes.TrimSpace(b))})
	return v.agent.Write(b)
}

func (v *seat) wait() exit {
	v.once.Do(func() { v.end = v.agent.wait() })
	return v.end
}

func (v *seat) start() error                   { return v.agent.start() }
func (v *seat) started()                       { v.agent.started() }
func (v *seat) Close() error                   { return v.agent.Close() }
func (v *seat) kill()                          { v.agent.kill() }
func (v *seat) programs() (map[int]bool, bool) { return v.agent.programs() }
func (v *seat) memory() (uint64, bool)         { return v.agent.memory() }
