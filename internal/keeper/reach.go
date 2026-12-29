package keeper

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"
)

var (
	errSite      = errors.New("a site is https:// and a name, and nothing more")
	errElsewhere = errors.New("this is not the site of the card or the vault")
	errRedirect  = errors.New("the site points to another address")
	errInside    = errors.New("this address is not on the internet")
	errLarge     = errors.New("the answer is too large")
)

const mostAnswer = 8 << 20

// Only the tests change these three: their service is on this computer, with a certificate
// of its own, also if it has the name of a real one.
var (
	mayReach = public
	roots    *x509.CertPool // nil is those of the system
	dial     = (*net.Dialer).DialContext
)

// reach gives a client that connects to one site and to nothing else. It ends the
// encryption itself, looks at the address that is really used, follows no redirect and asks
// no proxy. Each request has a connection of its own: then none is sent a second time by
// itself, and none stays open.
func reach(site string) (*http.Client, error) {
	u, err := url.Parse(site)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || site != "https://"+u.Host {
		return nil, errSite
	}
	dialer := &net.Dialer{Timeout: 20 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		if a, err := netip.ParseAddrPort(address); err != nil || !mayReach(a.Addr()) {
			return errInside
		}
		return nil
	}}
	return &http.Client{
		Transport: only{u.Host, &http.Transport{
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				return dial(dialer, ctx, network, address)
			},
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
			TLSHandshakeTimeout:    20 * time.Second,
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 1 << 20,
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirect },
		Timeout:       limit,
	}, nil
}

// lend makes this the client of a library that brings no way to give it one, but takes that
// of Go for all: at each request, which a test looks at. With nil, as the keeper starts,
// whoever takes that one reaches nothing. Nothing else here may use it.
func lend(client *http.Client) {
	if client == nil {
		client = &http.Client{Transport: only{}}
	}
	http.DefaultClient, http.DefaultTransport = client, only{}
}

type only struct {
	host string
	next http.RoundTripper
}

func (o only) RoundTrip(r *http.Request) (*http.Response, error) {
	if o.next == nil || r.URL.Scheme != "https" || r.URL.Host != o.host || r.Host != "" && r.Host != o.host {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, errElsewhere
	}
	answer, err := o.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	answer.Body = &short{answer.Body, mostAnswer}
	return answer, nil
}

// short is an answer that fails if it goes on for too long. Cut off it could look whole.
type short struct {
	io.ReadCloser
	left int
}

func (s *short) Read(b []byte) (int, error) {
	n, err := s.ReadCloser.Read(b)
	if s.left -= n; s.left < 0 {
		return 0, errLarge
	}
	return n, err
}

// public accepts addresses on the internet, as the gate of the sandbox in internal/box
// does. Not this computer, the network at home, or a private network such as Tailscale.
func public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.Is6() && !internet6.Contains(a) {
		return false
	}
	for _, p := range inside {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

var internet6 = netip.MustParsePrefix("2000::/3")

var inside = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	// These hide an IPv4 address, which could be one of the above.
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32"),
}
