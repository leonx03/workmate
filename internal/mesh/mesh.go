// Package mesh is Workmate's own connection, through Tailscale's library. It
// needs no open port and no Tailscale on the computer.
package mesh

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/wire"
	"tailscale.com/client/local"
	"tailscale.com/envknob"
	"tailscale.com/tsnet"
)

// Node is this program on the private network.
type Node struct {
	ts *tsnet.Server
	lc *local.Client

	dir    string
	tick   time.Duration // how often HTTPS looks whether there is something to do
	pair   func(ctx context.Context, name string) (certPEM, keyPEM []byte, err error)
	listen func(addr string) (net.Listener, error)

	mu        sync.Mutex
	state     string
	login     string
	names     []string
	addrs     []string
	certNames []string // that Tailscale gives certificates for
	cert      *tls.Certificate
	proven    string // the name by which a device got through on https
}

// Start joins the network as name. The identity is kept in dir. onLogin is
// called with a link whenever a person has to sign in.
func Start(ctx context.Context, dir, name string, onLogin func(url string)) (*Node, error) {
	envknob.SetNoLogsNoSupport() // no logs to Tailscale
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	n := &Node{dir: dir, tick: 5 * time.Second, ts: &tsnet.Server{Dir: dir, Hostname: name, ControlURL: os.Getenv("WORKMATE_CONTROL_URL"),
		Logf: func(string, ...any) {}, UserLogf: func(string, ...any) {}}}
	if err := n.ts.Start(); err != nil {
		return nil, err
	}
	lc, err := n.ts.LocalClient()
	if err != nil {
		n.ts.Close()
		return nil, err
	}
	n.lc, n.pair = lc, lc.CertPair
	n.listen = func(addr string) (net.Listener, error) { return n.ts.Listen("tcp", addr) }
	if b, err := os.ReadFile(n.provenFile()); err == nil {
		n.proven = string(b)
	}
	go n.watch(ctx, onLogin)
	return n, nil
}

func (n *Node) watch(ctx context.Context, onLogin func(string)) {
	last, state := "", ""
	for ctx.Err() == nil {
		st, err := n.lc.StatusWithoutPeers(ctx)
		wait := time.Second
		if err == nil {
			if st.BackendState != state && st.BackendState == "NeedsMachineAuth" {
				log.Print("signed in; now approve this device in Tailscale's list of machines")
			}
			state = st.BackendState
			url := st.AuthURL
			if st.BackendState == "Running" {
				url, wait = "", 10*time.Second
			}
			names := []string{}
			if st.Self != nil {
				full := strings.TrimSuffix(st.Self.DNSName, ".")
				short, _, _ := strings.Cut(full, ".")
				if full != "" {
					names = append(names, full, short)
				}
			}
			addrs := []string{}
			for _, ip := range st.TailscaleIPs {
				addrs = append(addrs, ip.String())
			}
			n.mu.Lock()
			if url == "" && len(n.names) == 0 && len(names) > 0 {
				log.Printf("on the network as http://%s/", names[0])
			}
			n.state, n.login, n.names, n.addrs = state, url, names, addrs
			n.certNames = st.CertDomains
			n.mu.Unlock()
			if url != "" && url != last {
				onLogin(url)
			}
			last = url
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
	}
}

// Login returns the link to sign in, or nothing if that is not needed.
func (n *Node) Login() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.login
}

// State is how Tailscale calls the state of the connection, such as Running or
// NeedsLogin. It is empty until that is known.
func (n *Node) State() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.state
}

// Addrs returns this program's own addresses.
func (n *Node) Addrs() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.addrs
}

// Listen waits for visitors on the private network only.
func (n *Node) Listen() (net.Listener, error) { return n.listen(":80") }

// Client reaches others on the private network by name.
func (n *Node) Client() *http.Client { return n.ts.HTTPClient() }

// Close leaves the network. The identity stays.
func (n *Node) Close() error { return n.ts.Close() }

// HostOK reports whether host is a name or address of this program.
func (n *Node) HostOK(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(strings.TrimSuffix(host, ".")), "[]")
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, list := range [][]string{n.names, n.addrs} {
		for _, x := range list {
			if host == strings.ToLower(x) {
				return true
			}
		}
	}
	return false
}

// Identify asks the network who sent a request.
func (n *Node) Identify(r *http.Request) (wire.Peer, error) {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return wire.Peer{}, err
	}
	who, err := n.lc.WhoIs(r.Context(), r.RemoteAddr)
	if err != nil || who.Node == nil {
		return wire.Peer{}, errors.New("the network does not know this device")
	}
	name := who.Node.ComputedName
	if name == "" {
		name, _, _ = strings.Cut(who.Node.Name, ".")
	}
	owner := ""
	if who.Node.IsTagged() {
		owner = strings.Join(who.Node.Tags, ", ")
	} else if who.UserProfile != nil {
		owner = who.UserProfile.LoginName
	}
	return wire.Peer{ID: string(who.Node.StableID), Name: name, Owner: owner, Addr: ap.Addr().String()}, nil
}
