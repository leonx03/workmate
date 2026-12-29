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
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/wire"
	"tailscale.com/client/local"
	"tailscale.com/envknob"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"
)

// Node is this program on the private network.
type Node struct {
	ts *tsnet.Server
	lc *local.Client

	dir  string
	tick time.Duration // how often keepCert looks whether there is something to do
	pair func(ctx context.Context, name string) (certPEM, keyPEM []byte, err error)

	mu        sync.Mutex
	state     string
	login     string
	names     []string
	addrs     []string
	certNames []string // that Tailscale gives certificates for
	cert      *tls.Certificate
	open      bool   // somebody listens on 443
	proven    string // the name by which a linked device got through on https
}

// Start joins the network as name. The identity is kept in dir. onLogin is
// called with a link whenever a person has to sign in.
func Start(ctx context.Context, dir, name string, onLogin func(url string)) (*Node, error) {
	envknob.SetNoLogsNoSupport() // no logs to Tailscale
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	n := &Node{dir: dir, tick: 5 * time.Second}
	n.ts = &tsnet.Server{Dir: dir, Hostname: name, ControlURL: os.Getenv("WORKMATE_CONTROL_URL"),
		Logf: n.fromLibrary, UserLogf: func(string, ...any) {}}
	if err := n.ts.Start(); err != nil {
		return nil, err
	}
	lc, err := n.ts.LocalClient()
	if err != nil {
		n.ts.Close()
		return nil, err
	}
	n.lc, n.pair = lc, lc.CertPair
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
func (n *Node) Listen() (net.Listener, error) { return n.ts.Listen("tcp", ":80") }

// Client reaches others on the private network by name.
func (n *Node) Client() *http.Client { return n.ts.HTTPClient() }

var errNoDevice = errors.New("this is no other device on the network")

// Device finds another device on the network by its name there or its address. It asks the
// network itself and no name server, so nobody else can say where that is.
func (n *Node) Device(ctx context.Context, host string) (netip.Addr, error) {
	st, err := n.lc.Status(ctx)
	if err != nil {
		return netip.Addr{}, err
	}
	return deviceIn(st, host)
}

func deviceIn(st *ipnstate.Status, host string) (netip.Addr, error) {
	if st.BackendState != "Running" {
		return netip.Addr{}, errNoDevice
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	at, _ := netip.ParseAddr(host)
	full := host
	if st.CurrentTailnet != nil && st.CurrentTailnet.MagicDNSSuffix != "" {
		full += "." + strings.ToLower(st.CurrentTailnet.MagicDNSSuffix)
	}
	for _, p := range st.Peer {
		if len(p.TailscaleIPs) == 0 {
			continue
		}
		if at.IsValid() {
			if slices.Contains(p.TailscaleIPs, at.Unmap()) {
				return at.Unmap(), nil
			}
			continue
		}
		if name := strings.ToLower(strings.TrimSuffix(p.DNSName, ".")); name != "" && (name == host || name == full) {
			return p.TailscaleIPs[0], nil
		}
	}
	return netip.Addr{}, errNoDevice
}

// Dial connects to a device on the network. What the library does not know there it would
// reach over the usual network, so this looks whether the connection begins at the address
// that only this program has.
func (n *Node) Dial(ctx context.Context, to netip.AddrPort) (net.Conn, error) {
	c, err := n.ts.Dial(ctx, "tcp", to.String())
	if err != nil {
		return nil, err
	}
	from, err := netip.ParseAddrPort(c.LocalAddr().String())
	v4, v6 := n.ts.TailscaleIPs()
	if a := from.Addr().Unmap(); err != nil || !a.IsValid() || a != v4 && a != v6 {
		c.Close()
		return nil, errNoDevice
	}
	return c, nil
}

// Close leaves the network. The identity stays.
func (n *Node) Close() error { return n.ts.Close() }

func bareHost(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.Trim(strings.ToLower(strings.TrimSuffix(host, ".")), "[]")
}

// HostOK reports whether host is a name or address of this program.
func (n *Node) HostOK(host string) bool {
	host = bareHost(host)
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
