package box

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// window is how much one connection may have on its way, in each direction.
// It is the same number in relay.js.
const window = 256 << 10

// mux carries the connections from the sandbox over the standard input and
// output of its relay, so that neither side needs a network or an open port.
// The frames are described in relay.js.
type mux struct {
	out    sync.Mutex
	w      io.Writer
	accept chan net.Conn
	hello  chan struct{} // closed when the relay is ready
	done   chan struct{}

	mu  sync.Mutex
	all map[uint32]*conn
}

func newMux(w io.Writer) *mux {
	return &mux{w: w, accept: make(chan net.Conn, 64), hello: make(chan struct{}), done: make(chan struct{}), all: map[uint32]*conn{}}
}

func (m *mux) send(kind byte, id uint32, data []byte) error {
	b := make([]byte, 9+len(data))
	b[0] = kind
	binary.BigEndian.PutUint32(b[1:], id)
	binary.BigEndian.PutUint32(b[5:], uint32(len(data)))
	copy(b[9:], data)
	m.out.Lock()
	defer m.out.Unlock()
	_, err := m.w.Write(b)
	return err
}

// read takes what comes out of the sandbox, until that ends.
func (m *mux) read(r io.Reader) {
	defer func() {
		m.mu.Lock()
		for _, c := range m.all {
			c.fail(net.ErrClosed)
		}
		m.mu.Unlock()
		close(m.done)
	}()
	head := make([]byte, 9)
	greeted := false
	for {
		if _, err := io.ReadFull(r, head); err != nil {
			return
		}
		id, n := binary.BigEndian.Uint32(head[1:]), binary.BigEndian.Uint32(head[5:])
		if n > 4<<20 {
			return // this is not the relay
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(r, data); err != nil {
			return
		}
		m.mu.Lock()
		c := m.all[id]
		m.mu.Unlock()
		switch kind := head[0]; {
		case kind == 'H' && !greeted:
			greeted = true
			close(m.hello)
		case kind == 'O' && c == nil:
			c = &conn{m: m, id: id, credit: window}
			c.changed = newCond(c)
			m.mu.Lock()
			m.all[id] = c
			m.mu.Unlock()
			select {
			case m.accept <- c:
			default: // more at once than anything sensible needs
				c.Close()
			}
		case c == nil:
		case kind == 'D':
			if !c.take(data) {
				c.Close()
			}
		case kind == 'E':
			c.fail(io.EOF)
		case kind == 'R':
			m.drop(id)
			c.fail(net.ErrClosed)
		case kind == 'C' && n == 4:
			c.mu.Lock()
			c.credit += int(binary.BigEndian.Uint32(data))
			c.changed.Broadcast()
			c.mu.Unlock()
		}
	}
}

func (m *mux) drop(id uint32) {
	m.mu.Lock()
	delete(m.all, id)
	m.mu.Unlock()
}

// Accept, Close and Addr make it a net.Listener.
func (m *mux) Accept() (net.Conn, error) {
	select {
	case c := <-m.accept:
		return c, nil
	case <-m.done:
		return nil, net.ErrClosed
	}
}
func (m *mux) Close() error   { return nil }
func (m *mux) Addr() net.Addr { return addr{} }

type addr struct{}

func (addr) Network() string { return "sandbox" }
func (addr) String() string  { return "sandbox" }

// conn is one connection from inside the sandbox.
type conn struct {
	m  *mux
	id uint32

	mu      sync.Mutex
	changed *sync.Cond
	buf     []byte
	credit  int   // how much may still be sent
	in      error // why nothing more comes in: io.EOF or a failure
	closed  bool
	until   time.Time // of reading
	timer   *time.Timer
}

func newCond(c *conn) *sync.Cond { return sync.NewCond(&c.mu) }

func (c *conn) take(data []byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.buf)+len(data) > 2*window+64<<10 {
		return false // the relay does not keep to the window
	}
	c.buf = append(c.buf, data...)
	c.changed.Broadcast()
	return true
}

func (c *conn) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.in == nil || err != io.EOF {
		c.in = err
	}
	c.changed.Broadcast()
}

func (c *conn) Read(p []byte) (int, error) {
	c.mu.Lock()
	for len(c.buf) == 0 {
		var err error
		switch {
		case c.closed:
			err = net.ErrClosed
		case c.in != nil:
			err = c.in
		case !c.until.IsZero() && !time.Now().Before(c.until):
			err = os.ErrDeadlineExceeded
		}
		if err != nil {
			c.mu.Unlock()
			return 0, err
		}
		c.changed.Wait()
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	c.mu.Unlock()
	return n, c.m.send('C', c.id, binary.BigEndian.AppendUint32(nil, uint32(n)))
}

func (c *conn) Write(p []byte) (done int, err error) {
	for len(p) > 0 {
		c.mu.Lock()
		for c.credit <= 0 && !c.closed && (c.in == nil || c.in == io.EOF) {
			c.changed.Wait()
		}
		if c.closed || c.in != nil && c.in != io.EOF {
			c.mu.Unlock()
			return done, net.ErrClosed
		}
		n := min(len(p), c.credit, 32<<10)
		c.credit -= n
		c.mu.Unlock()
		if err := c.m.send('D', c.id, p[:n]); err != nil {
			return done, err
		}
		done, p = done+n, p[n:]
	}
	return done, nil
}

// CloseWrite tells that nothing more follows, while reading goes on.
func (c *conn) CloseWrite() error { return c.m.send('E', c.id, nil) }

func (c *conn) Close() error {
	c.mu.Lock()
	was := c.closed
	c.closed = true
	c.changed.Broadcast()
	c.mu.Unlock()
	if was {
		return errors.New("closed already")
	}
	c.m.drop(c.id)
	return c.m.send('R', c.id, nil)
}

func (c *conn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.until = t
	if c.timer != nil {
		c.timer.Stop()
	}
	if !t.IsZero() {
		c.timer = time.AfterFunc(time.Until(t), func() { c.mu.Lock(); c.changed.Broadcast(); c.mu.Unlock() })
	}
	c.changed.Broadcast()
	return nil
}
func (c *conn) SetDeadline(t time.Time) error    { return c.SetReadDeadline(t) }
func (c *conn) SetWriteDeadline(time.Time) error { return nil }
func (c *conn) LocalAddr() net.Addr              { return addr{} }
func (c *conn) RemoteAddr() net.Addr             { return addr{} }
