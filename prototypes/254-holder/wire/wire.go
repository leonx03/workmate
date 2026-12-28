// Package wire is what app and holder say to each other. It knows nothing of what an agent says.
package wire

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

const (
	Hello   = 'h' // both ways, first
	Refused = 'r' // holder: why
	Start   = 's' // app: StartMsg
	Attach  = 'a' // app: agent, offset from which it wants output
	Output  = 'o' // holder: agent, offset, bytes
	Kept    = 'k' // app: agent, offset up to which it has stored what it read
	Input   = 'i' // app: agent, number, bytes
	Taken   = 't' // holder: agent, number that the pipe of the agent took whole
	Exit    = 'x' // holder: agent, exit code
	Kill    = 'K' // app: agent
	Detach  = 'd' // app: 0, seconds that it may stay away
	End     = 'e' // app: end all agents and yourself
	Stat    = 'S' // app asks, holder answers with json
)

const Most = 64 << 20

type HelloMsg struct {
	Proto  int
	Build  string
	Pid    int
	Agents []AgentInfo `json:",omitempty"`
}
type AgentInfo struct {
	ID        uint32
	Pid       int
	Base, End uint64 // output that is kept here
	Last      uint64 // last number of input that was accepted
	Exited    bool
}
type StartMsg struct {
	ID   uint32
	Path string
	Args []string
	Env  []string
	Dir  string
}
type StatMsg struct {
	Links, Partial, Twice int
	Buffered              map[uint32]int
	Programs              map[uint32]int
	Memory                map[uint32]uint64
	Heap, Stacks, Sys     uint64
}

type Conn struct {
	io.ReadWriteCloser
	mu sync.Mutex
}

// Send writes a frame in one call.
func (c *Conn) Send(kind byte, parts ...[]byte) error {
	b := Frame(kind, parts...)
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.Write(b)
	return err
}

func Frame(kind byte, parts ...[]byte) []byte {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	b := make([]byte, 5, 5+n)
	b[0] = kind
	binary.LittleEndian.PutUint32(b[1:], uint32(n))
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func (c *Conn) JSON(kind byte, v any) error {
	b, _ := json.Marshal(v)
	return c.Send(kind, b)
}

func Head(id uint32, n uint64) []byte {
	b := make([]byte, 12)
	binary.LittleEndian.PutUint32(b, id)
	binary.LittleEndian.PutUint64(b[4:], n)
	return b
}

func Split(p []byte) (id uint32, n uint64, rest []byte, err error) {
	if len(p) < 12 {
		return 0, 0, nil, fmt.Errorf("short frame")
	}
	return binary.LittleEndian.Uint32(p), binary.LittleEndian.Uint64(p[4:]), p[12:], nil
}

// Read gives one whole frame. A frame that breaks off gives io.ErrUnexpectedEOF, never a part.
func Read(r io.Reader) (kind byte, p []byte, err error) {
	var h [5]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	n := binary.LittleEndian.Uint32(h[1:])
	if n > Most {
		return 0, nil, fmt.Errorf("frame of %d bytes", n)
	}
	p = make([]byte, n)
	if _, err = io.ReadFull(r, p); err != nil {
		err = fmt.Errorf("%w: %v", io.ErrUnexpectedEOF, err) // Windows has several errors for a pipe that is gone
	}
	return h[0], p, err
}
