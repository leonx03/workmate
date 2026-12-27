package box

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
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
	Hosts  []string // of the provider
	Own    *url.URL // the server with own models, if the agent uses one
	OwnKey string   // for that server; it does not go into the sandbox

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
	return &httputil.ReverseProxy{FlushInterval: -1, ErrorHandler: unreachable, Rewrite: func(p *httputil.ProxyRequest) {
		p.Out.URL.Scheme, p.Out.URL.Host, p.Out.Host = g.Own.Scheme, g.Own.Host, g.Own.Host
		p.Out.Header.Del("X-Api-Key")
		p.Out.Header.Del("Authorization")
		if g.OwnKey != "" {
			p.Out.Header.Set("Authorization", "Bearer "+g.OwnKey)
		}
	}}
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
