package box

import (
	"cmp"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// OwnHost is the name by which the agent in a sandbox reaches the server with
// your own models. The gate knows where that really is.
const OwnHost = "own-models.workmate"

// Gate decides about every connection out of one sandbox. What comes in is a
// request to a web proxy.
type Gate struct {
	// Secret is only known to the agent itself, not to the commands it runs.
	// With it the agent reaches its provider and nothing else.
	Secret string
	Hosts  []string          // of the provider
	Own    *url.URL          // the server with own models, if the agent uses one
	OwnKey string            // for that server; it does not go into the sandbox
	OwnWay http.RoundTripper // how to get there, such as a Way; without it as the system does

	// Allow says whether a command may reach a host on the internet. It may
	// take as long as a person needs to answer. If it may not, why is what the
	// command hears, or empty.
	Allow func(ctx context.Context, host string) (ok bool, why string)

	// Route says which way out a connection takes: that of the agent itself,
	// or that of a command. An error means none. Without it all go plain.
	Route func(agent bool) (*Route, error)

	// GitHub answers what a command asks of GitHub through the app, which has
	// the sign-in.
	GitHub http.Handler
}

func (g *Gate) route(agent bool) (*Route, error) {
	if g.Route == nil {
		return Plain, nil
	}
	return g.Route(agent)
}

// gitHub is the name that GitHub's own program asks for. It comes over a
// socket in the sandbox and not as a request to a proxy.
const gitHub = "api.github.com"

// public accepts addresses on the internet. The computer itself, the network
// at home and a private network such as Tailscale are not for a sandbox.
func public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range inside {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

var inside = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	// These hide an IPv4 address, which could be one of the above.
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32"),
}

var errInside = errors.New("this address is not on the internet")

// outside connects to the internet only. It looks at the address that is
// really used, so a name that points inward does not help.
var outside = &net.Dialer{Timeout: 20 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
	if a, err := netip.ParseAddrPort(address); err != nil || !public(a.Addr()) {
		return errInside
	}
	return nil
}}

func (g *Gate) agent(r *http.Request) bool {
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("agent:"+g.Secret))
	return g.Secret != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Proxy-Authorization")), []byte(want)) == 1
}

func (g *Gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	agent := g.agent(r)
	r.Header.Del("Proxy-Authorization")
	r.Header.Del("Proxy-Connection")
	target := r.URL.Host
	if r.Method == http.MethodConnect {
		target = r.Host
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		host, port = target, "80"
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	allowed := func() bool {
		ok, why := false, ""
		if g.Allow != nil {
			ok, why = g.Allow(r.Context(), host)
		}
		if !ok {
			http.Error(w, "Workmate: "+cmp.Or(why, host+" is not allowed in this folder"), http.StatusForbidden)
		}
		return ok
	}
	switch {
	case host == "" && !agent && r.Host == gitHub && g.GitHub != nil:
		g.GitHub.ServeHTTP(w, r)
	case host == "":
		http.Error(w, "this is a proxy", http.StatusBadRequest)
	case agent && host == OwnHost && g.Own != nil:
		if r.Method == http.MethodConnect {
			g.within(w)
			return
		}
		g.own().ServeHTTP(w, r)
	case agent:
		for _, h := range g.Hosts {
			if h == host && port == "443" && r.Method == http.MethodConnect {
				g.tunnel(w, r, true, net.JoinHostPort(host, port))
				return
			}
		}
		http.Error(w, "the agent itself only reaches its provider", http.StatusForbidden)
	case !allowed():
	case r.Method == http.MethodConnect:
		g.tunnel(w, r, false, net.JoinHostPort(host, port))
	case r.URL.Scheme != "http":
		http.Error(w, "this is a proxy for http and https", http.StatusBadRequest)
	default:
		way, err := g.route(false)
		if err != nil {
			unreachable(w, r, err)
			return
		}
		(&httputil.ReverseProxy{Transport: way.http, FlushInterval: -1, Rewrite: func(p *httputil.ProxyRequest) {}, ErrorHandler: unreachable}).ServeHTTP(w, r)
	}
}

func unreachable(w http.ResponseWriter, _ *http.Request, err error) {
	http.Error(w, "Workmate: "+err.Error(), http.StatusBadGateway)
}

// own passes a request on to the server with own models.
func (g *Gate) own() http.Handler {
	return &httputil.ReverseProxy{Transport: g.OwnWay, FlushInterval: -1, ErrorHandler: unreachable, Rewrite: func(p *httputil.ProxyRequest) {
		p.Out.URL.Scheme, p.Out.URL.Host, p.Out.Host = g.Own.Scheme, g.Own.Host, g.Own.Host
		p.Out.Header.Del("X-Api-Key")
		p.Out.Header.Del("Authorization")
		if g.OwnKey != "" {
			p.Out.Header.Set("Authorization", "Bearer "+g.OwnKey)
		}
	}}
}

// Way carries requests to one server with local models, for work that may reach no other
// computer than the one that a person chose. That is this computer, or another one that they
// called their own. It looks at each connection anew and at the address that is really used,
// asks no proxy, and follows the server to no other address. What it cannot find out is no.
type Way struct {
	To   *url.URL
	Mine bool         // a person called the other computer that To names their own; else it is this one
	Near Near         // the network of Workmate itself, if there is one
	May  func() error // asked again at each request, and at a connection over Near, if there is one

	// Network and Device are the device on Near that the person saw, as Near.Device gave it. A
	// name and an address can go to another one, and with http nothing else tells them apart.
	Network, Device string

	Look func(ctx context.Context, host string) ([]netip.Addr, error) // for tests: instead of the system

	roots *x509.CertPool // for tests; nil is those of the system
}

// Near is a network of its own, on which another computer can have such a server.
type Near interface {
	// Device finds another device there by its name or address, and gives the ID that it
	// keeps there. It also says which network that is, even if the device is not there. What
	// is not known is empty.
	Device(ctx context.Context, host string) (network, id string, err error)
	// Dial connects to host over that network, never in another way and only if it still is
	// that device of that network.
	Dial(ctx context.Context, host, network, id string, port uint16) (net.Conn, error)
}

var (
	ErrNotHere  = errors.New("this address is not on this computer, or not only")
	ErrPlain    = errors.New("another computer is only reached with https, or over the network of Workmate itself")
	ErrOther    = errors.New("this address leads to another computer now, or Workmate uses another network")
	ErrAway     = errors.New("Workmate does not see that computer on its own network now")
	errAnother  = errors.New("this is not the server that was chosen")
	errLeads    = errors.New("the server points to another address")
	errNoServer = errors.New("this is not the address of a server")
)

// here reports whether an address belongs to this computer. One that only counts on a part
// of the network can be there twice, so it does not.
func here(a netip.Addr) bool {
	a = a.Unmap()
	if a.Zone() != "" || !a.IsLoopback() && !a.IsGlobalUnicast() {
		return false
	}
	if a.IsLoopback() {
		return true
	}
	list, err := net.InterfaceAddrs()
	return err == nil && slices.ContainsFunc(list, func(x net.Addr) bool {
		n, ok := x.(*net.IPNet)
		if !ok {
			return false
		}
		b, ok := netip.AddrFromSlice(n.IP)
		return ok && b.Unmap() == a
	})
}

// home gives the addresses behind a name, if every one of them belongs to this computer.
func (w *Way) home(ctx context.Context, host string) ([]netip.Addr, error) {
	look := w.Look
	if look == nil {
		look = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	var list []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		list = []netip.Addr{a}
	} else if list, err = look(ctx, host); err != nil {
		return nil, err
	}
	if len(list) == 0 || slices.ContainsFunc(list, func(a netip.Addr) bool { return !here(a) }) {
		return nil, ErrNotHere
	}
	return list, nil
}

// Fits says whether a connection may be made as things are now, without making one. The
// certificate of another computer only shows at the connection.
func (w *Way) Fits(ctx context.Context) error {
	if w.To == nil || w.To.Hostname() == "" || w.To.Scheme != "http" && w.To.Scheme != "https" {
		return errNoServer
	}
	if !w.Mine {
		_, err := w.home(ctx, w.To.Hostname())
		return err
	}
	if w.To.Scheme == "https" {
		return nil // the certificate says who it is
	}
	return w.same(ctx, w.To.Hostname())
}

// same says whether host is still the device that the person saw. Only ErrOther means that it
// is another one.
func (w *Way) same(ctx context.Context, host string) error {
	if w.Near == nil || w.Network == "" || w.Device == "" {
		return ErrPlain
	}
	network, id, err := w.Near.Device(ctx, host)
	switch {
	case network != "" && network != w.Network, err == nil && id != "" && id != w.Device:
		return ErrOther
	case err != nil || network == "" || id == "":
		return ErrAway
	}
	return nil
}

// far connects to a computer that a person called their own.
func (w *Way) far(ctx context.Context, network, address, host, port string) (net.Conn, error) {
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return nil, err
	}
	on, id := w.Network, w.Device
	if w.To.Scheme == "https" {
		err = ErrPlain
		if w.Near != nil {
			on, id, err = w.Near.Device(ctx, host)
		}
		if err != nil {
			return (&net.Dialer{Timeout: 20 * time.Second}).DialContext(ctx, network, address)
		}
	} else if err := w.same(ctx, host); err != nil {
		return nil, err
	}
	c, err := w.Near.Dial(ctx, host, on, id, uint16(n))
	if w.May != nil { // if it became another one just now, who keeps the yes hears it here
		if no := w.May(); no != nil {
			if err == nil {
				c.Close()
			}
			return nil, no
		}
	}
	return c, err
}

func (w *Way) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if w.Mine {
		return w.far(ctx, network, address, host, port)
	}
	list, err := w.home(ctx, host)
	if err != nil {
		return nil, err
	}
	// The name is not looked up again: it could say something else by then.
	only := &net.Dialer{Timeout: 20 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		if a, err := netip.ParseAddrPort(address); err != nil || !here(a.Addr()) {
			return ErrNotHere
		}
		return nil
	}}
	slices.SortStableFunc(list, func(a, b netip.Addr) int { return a.Unmap().BitLen() - b.Unmap().BitLen() }) // most servers listen on IPv4
	for _, a := range list {
		var c net.Conn
		if c, err = only.DialContext(ctx, "tcp", net.JoinHostPort(a.Unmap().String(), port)); err == nil {
			return c, nil
		}
	}
	return nil, err
}

// RoundTrip gives each request a connection of its own, so that none goes over one that was
// good before.
func (w *Way) RoundTrip(r *http.Request) (*http.Response, error) {
	var err error
	if w.May != nil {
		err = w.May()
	}
	if err == nil {
		err = w.Fits(r.Context())
	}
	if err == nil && (r.URL.Scheme != w.To.Scheme || r.URL.Host != w.To.Host || r.Host != "" && r.Host != w.To.Host) {
		err = errAnother
	}
	if err != nil {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, err
	}
	answer, err := (&http.Transport{
		DialContext:         w.dial, // and no Proxy, whatever the environment says
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: w.roots},
		TLSHandshakeTimeout: 20 * time.Second,
		DisableKeepAlives:   true,
	}).RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if answer.StatusCode/100 == 3 || answer.StatusCode == http.StatusSwitchingProtocols {
		answer.Body.Close()
		return nil, errLeads
	}
	return answer, nil
}

func hijack(w http.ResponseWriter) (net.Conn, io.Reader, error) {
	c, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, nil, err
	}
	c.SetDeadline(time.Time{})
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		c.Close()
		return nil, nil, err
	}
	return c, rw.Reader, nil
}

// within answers requests inside a tunnel to the server with own models. Some
// clients make a tunnel also without encryption.
func (g *Gate) within(w http.ResponseWriter) {
	c, r, err := hijack(w)
	if err != nil {
		return
	}
	l := &one{c: &buffered{c, r}, done: make(chan struct{})}
	(&http.Server{Handler: g.own(), ReadHeaderTimeout: time.Minute}).Serve(l)
}

func (g *Gate) tunnel(w http.ResponseWriter, r *http.Request, agent bool, target string) {
	way, err := g.route(agent)
	if err != nil {
		unreachable(w, r, err)
		return
	}
	out, err := way.dial(r.Context(), "tcp", target)
	if err != nil {
		unreachable(w, r, err)
		return
	}
	defer out.Close()
	in, from, err := hijack(w)
	if err != nil {
		return
	}
	defer in.Close()
	go func() {
		io.Copy(out, from)
		out.(*net.TCPConn).CloseWrite()
	}()
	io.Copy(in, out)
}

// buffered is a connection of which a part was read already.
type buffered struct {
	net.Conn
	r io.Reader
}

func (b *buffered) Read(p []byte) (int, error) { return b.r.Read(p) }

// one is a listener with a single connection.
type one struct {
	c    net.Conn
	done chan struct{}
}

func (o *one) Accept() (net.Conn, error) {
	if c := o.c; c != nil {
		o.c = nil
		return &last{c, o.done}, nil
	}
	<-o.done
	return nil, net.ErrClosed
}
func (o *one) Close() error   { return nil }
func (o *one) Addr() net.Addr { return addr{} }

type last struct {
	net.Conn
	done chan struct{}
}

func (l *last) Close() error {
	err := l.Conn.Close()
	if err == nil {
		close(l.done)
	}
	return err
}
