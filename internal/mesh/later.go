package mesh

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"sync"
)

// NoStart is the State when Tailscale's part does not start on this computer.
const NoStart = "NoStart"

// Later is a Node that starts at the first request through its Client. So who never asks
// a server has nothing of a network. If it cannot start, that request fails, and the
// next one tries again.
type Later struct {
	start  func() (node, error)
	client *http.Client

	starting sync.Mutex // held while it starts or closes; taken before mu
	closed   bool       // needs starting

	mu   sync.Mutex
	node node
	via  http.RoundTripper
	bad  bool // the last try failed
}

// node is what others use of a Node; a test has another one.
type node interface {
	Login() string
	State() string
	Addrs() []string
	Client() *http.Client
	Device(ctx context.Context, host string) (network, id string, err error)
	Dial(ctx context.Context, host, network, id string, port uint16) (net.Conn, error)
	Close() error
}

// StartLater is Start, once somebody asks something.
func StartLater(ctx context.Context, dir, name string, onLogin func(url string)) *Later {
	return newLater(func() (node, error) {
		n, err := Start(ctx, dir, name, onLogin)
		if err != nil {
			return nil, err // and no Node that is nil
		}
		return n, nil
	})
}

func newLater(start func() (node, error)) *Later {
	l := &Later{start: start}
	l.client = &http.Client{Transport: through{l}}
	return l
}

type through struct{ l *Later }

func (t through) RoundTrip(r *http.Request) (*http.Response, error) {
	via, err := t.l.begin()
	if err != nil {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, err
	}
	return via.RoundTrip(r)
}

func (l *Later) now() (node, http.RoundTripper) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.node, l.via
}

func (l *Later) begin() (http.RoundTripper, error) {
	if _, via := l.now(); via != nil {
		return via, nil
	}
	l.starting.Lock()
	defer l.starting.Unlock()
	if _, via := l.now(); via != nil {
		return via, nil
	}
	if l.closed {
		return nil, errors.New("the connection to the network was closed")
	}
	n, err := l.start()
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil {
		if !l.bad {
			log.Print("the part for Tailscale does not start: ", err)
		}
		l.bad = true
		return nil, err
	}
	l.bad, l.node, l.via = false, n, n.Client().Transport
	if l.via == nil {
		l.via = http.DefaultTransport
	}
	return l.via, nil
}

// Login is that of Node, and nothing before it started.
func (l *Later) Login() string {
	if n, _ := l.now(); n != nil {
		return n.Login()
	}
	return ""
}

// State is that of Node, and empty before it started. NoStart says that it cannot.
func (l *Later) State() string {
	n, _ := l.now()
	if n != nil {
		return n.State()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.bad {
		return NoStart
	}
	return ""
}

// Addrs is that of Node, and nothing before it started.
func (l *Later) Addrs() []string {
	if n, _ := l.now(); n != nil {
		return n.Addrs()
	}
	return nil
}

// Client reaches others on the private network by name. Its first request starts that.
func (l *Later) Client() *http.Client { return l.client }

var errNotOn = errors.New("this computer is not on the network")

// Device is that of Node, and an error before it started: this does not start it.
func (l *Later) Device(ctx context.Context, host string) (network, id string, err error) {
	if n, _ := l.now(); n != nil {
		return n.Device(ctx, host)
	}
	return "", "", errNotOn
}

// Dial is that of Node, in the same way.
func (l *Later) Dial(ctx context.Context, host, network, id string, port uint16) (net.Conn, error) {
	if n, _ := l.now(); n != nil {
		return n.Dial(ctx, host, network, id, port)
	}
	return nil, errNotOn
}

// Close leaves the network, if it ever began. It does not begin after that.
func (l *Later) Close() error {
	l.starting.Lock()
	defer l.starting.Unlock()
	l.closed = true
	if n, _ := l.now(); n != nil {
		return n.Close()
	}
	return nil
}
