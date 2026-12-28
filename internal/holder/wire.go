// Package holder is a small program that holds the agents of this computer, so that they
// can go on while Workmate itself is replaced, and the way in which the app talks with it.
//
// It starts an agent when the app says so, keeps its input, its output, the end of its
// errors and its job object, counts bytes and messages, and tells memory, programs and
// exit code. Nothing else. It reads nothing of what an agent says except where a line ends,
// so it cannot answer a question, and it has no code that opens data of Workmate, the network
// or a log. TestImports looks at that.
// Only Windows has it.
package holder

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// number is that of what is said here. A holder speaks one, and an app reads its own and
// the one before, because the holder is the older of the two after an update. hello, link
// and refused may never change: they come before both know the number of the other.
const number = 1

func reads(own, told int) bool { return told > 0 && (told == own || told == own-1) }

// What is said, as the first byte of a frame. Four bytes with the length follow, and then that.
const (
	// The holder says these.
	hello   = 'h' // first of all: greeting
	refused = 'r' // instead of hello, or of welcome: why
	welcome = 'w' // the app is linked: a list of Held
	answer  = 'a' // to what the app asked, which asks one thing at a time
	failed  = 'f' // the same: why not
	began   = 'b' // place, and why the agent did not start, or nothing. Nothing of it comes before this
	output  = 'o' // place with the byte at which it begins, and the output
	taken   = 't' // place with the number of a message, how many bytes went in, and what went wrong
	ended   = 'x' // place, and Exit; after all output, and after taken of the last message

	// The app says these. The first six get an answer.
	start  = 's' // Command. The answer is only its place: see began
	parcel = 'p' // place: give the package
	claim  = 'c' // place with nothing: this app goes on with it
	letGo  = 'g' // place with the byte up to which all was handled, letting, and the package
	kill   = 'k' // place
	look   = 'm' // place: memory and programs

	link    = 'l' // the answer to hello: greeting
	input   = 'i' // place with the number of the message, and the message
	noMore  = 'n' // place: close the input
	handled = 'd' // place with the byte up to which all was handled
	endAll  = 'e' // end all agents, and the holder
)

const (
	// MostInput is the largest message to an agent, and MostPackage the largest package.
	MostInput   = 64 << 20
	MostPackage = 16 << 20

	mostFirst = 1 << 10 // before somebody is linked
	mostPlain = 4 << 20 // of all that has no limit of its own
	piece     = 64 << 10
)

func most(kind byte) int {
	switch kind {
	case input:
		return MostInput + placeSize
	case letGo, answer:
		return MostPackage + placeSize + lettingSize
	}
	return mostPlain
}

type greeting struct{ Number int }

// Held is an agent that no app has now, as the holder tells it to one that links.
type Held struct {
	ID     uint32
	Claims uint32 // how often an app took it. The start counts too
	// Package says that the app that let it go left a package, and that nobody claimed
	// it since.
	Package bool
}

// Command is what the app wants to run. The holder chooses nothing of it.
type Command struct {
	Path   string // the full name
	Args   []string
	Env    []string // all of it
	Dir    string
	Memory uint64 // the most that it and all that it starts may use, or 0
}

// Exit is how an agent ended.
type Exit struct {
	Code int    // -1 if there is none
	Err  string // what went wrong, or nothing
	Last string // the end of what it wrote as errors
}

type looks struct {
	Programs []int
	Memory   uint64
}

// place says which agent it is about, by which claim, and where or which.
// What came by an older claim is of an app that let the agent go, so it does not count.
type place struct {
	agent, claim uint32
	at           uint64
}

const placeSize = 16

func (p place) bytes() []byte {
	b := binary.LittleEndian.AppendUint32(make([]byte, 0, placeSize), p.agent)
	b = binary.LittleEndian.AppendUint32(b, p.claim)
	return binary.LittleEndian.AppendUint64(b, p.at)
}

func parsePlace(b []byte) (p place, rest []byte, err error) {
	if len(b) < placeSize {
		return p, nil, errBroken
	}
	return place{binary.LittleEndian.Uint32(b), binary.LittleEndian.Uint32(b[4:]), binary.LittleEndian.Uint64(b[8:])}, b[placeSize:], nil
}

// letting is to which byte and number of the input a package belongs. With an answer that
// gives a package the place is that of the output, and with a claim there is no package.
type letting struct{ sent, last uint64 }

const lettingSize = 16

func (l letting) bytes() []byte {
	b := binary.LittleEndian.AppendUint64(make([]byte, 0, lettingSize), l.sent)
	return binary.LittleEndian.AppendUint64(b, l.last)
}

func parseLetting(b []byte) (l letting, rest []byte, err error) {
	if len(b) < lettingSize {
		return l, nil, errBroken
	}
	return letting{binary.LittleEndian.Uint64(b), binary.LittleEndian.Uint64(b[8:])}, b[lettingSize:], nil
}

var (
	errBroken = errors.New("what came over the line is broken")
	errShut   = errors.New("the line is closed")
)

// line is one end of the pipe between the app and the holder.
type line struct {
	in *bufio.Reader

	mu  sync.Mutex
	out io.Writer // nil once it is shut
	buf []byte
}

func newLine(f io.ReadWriter) *line { return &line{in: bufio.NewReaderSize(f, piece), out: f} }

// send writes one frame. After one that broke off nothing more can follow.
func (l *line) send(kind byte, parts ...[]byte) error {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.out == nil {
		return errShut
	}
	b := binary.LittleEndian.AppendUint32(append(l.buf[:0], kind), uint32(n))
	for _, p := range parts {
		if len(p) <= piece {
			b = append(b, p...)
			continue
		}
		if err := l.writeLocked(b); err != nil {
			return err
		}
		if err := l.writeLocked(p); err != nil {
			return err
		}
		b = b[:0]
	}
	l.buf = b[:0]
	if len(b) == 0 {
		return nil
	}
	return l.writeLocked(b)
}

func (l *line) writeLocked(b []byte) error {
	_, err := l.out.Write(b)
	if err != nil {
		l.out = nil
	}
	return err
}

func (l *line) json(kind byte, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return l.send(kind, b)
}

// shut lets nothing more go out, and returns once nothing is going out. The other end has
// to be gone, or the pipe broken off.
func (l *line) shut() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.out = nil
}

// read gives one whole frame, or an error and nothing of it.
func (l *line) read(most func(kind byte) int) (kind byte, body []byte, err error) {
	var head [5]byte
	if _, err := io.ReadFull(l.in, head[:]); err != nil {
		return 0, nil, err
	}
	n := binary.LittleEndian.Uint32(head[1:])
	if uint64(n) > uint64(most(head[0])) {
		return 0, nil, fmt.Errorf("%w: %d bytes at once", errBroken, n)
	}
	body = make([]byte, n)
	if _, err := io.ReadFull(l.in, body); err != nil {
		return 0, nil, fmt.Errorf("%w: %w", errBroken, err)
	}
	return head[0], body, nil
}
