package box

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/inorder"
)

// Site is one site on the internet that a person opened for the commands of one private
// thread. The agent itself has no use of it. It is reached with https only, without a proxy or
// a VPN, and each connection goes to the very address that was looked at.
type Site struct {
	Name string          // as wire.SiteName takes it
	Open func() bool     // asked at each connection and at each piece that goes through
	Over <-chan struct{} // closed once it is over; that cuts off what is under way
	Not  []string        // hosts that it may not lead to: the servers of Workmate and of the model
	Net  Net
}

// Net stands in for the internet in tests. Without it the system looks and connects.
type Net struct {
	Look func(ctx context.Context, host string) ([]netip.Addr, error)
	Dial func(ctx context.Context, to netip.Addr) (net.Conn, error)
}

var (
	errOtherSite = errors.New("this thread reaches nothing but its own model and the site that a person opened")
	errSiteOver  = errors.New("that site is not open any more")
	errNoSite    = errors.New("that site cannot be reached now")
	// ErrNear is that a site leads to a computer nearby, or that nobody can tell.
	ErrNear = errors.New("this site leads to this computer, to your own network or to a server that Workmate uses, or Workmate could not make sure that it does not")
)

func (n Net) look(ctx context.Context, host string) ([]netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{a}, nil
	}
	if n.Look != nil {
		return n.Look(ctx, host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func (n Net) dial(ctx context.Context, to netip.Addr) (net.Conn, error) {
	if n.Dial != nil {
		return n.Dial(ctx, to)
	}
	return outside.DialContext(ctx, "tcp", netip.AddrPortFrom(to, 443).String())
}

// linked reports whether an address is on a network that this computer is part of, also one with
// addresses of the internet. Of an address with IPv6 that is all that shares its first half.
func linked(a netip.Addr, nets []net.Addr) bool {
	return slices.ContainsFunc(nets, func(x net.Addr) bool {
		n, ok := x.(*net.IPNet)
		if !ok {
			return true // nobody can tell
		}
		b, _ := netip.AddrFromSlice(n.IP)
		b = b.Unmap()
		bits, _ := n.Mask.Size()
		if b.Is6() {
			bits = min(bits, 64)
		} else if len(n.Mask) == net.IPv6len {
			bits -= 96
		}
		p, err := b.Prefix(bits)
		return err != nil || p.Contains(a)
	})
}

// Leads gives the addresses of the site, if each of them is one on the internet that is not
// nearby. What it cannot find out is no.
func (s *Site) Leads(ctx context.Context) ([]netip.Addr, error) {
	list, err := s.Net.look(ctx, s.Name)
	if err != nil || len(list) == 0 {
		return nil, errNoSite
	}
	nets, err := net.InterfaceAddrs()
	if err != nil {
		return nil, ErrNear
	}
	var not []netip.Addr
	for _, host := range s.Not {
		at, err := s.Net.look(ctx, host)
		var none *net.DNSError
		if err != nil && !(errors.As(err, &none) && none.IsNotFound) { // a name of a private network has no address here
			return nil, ErrNear
		}
		for _, a := range at {
			not = append(not, a.Unmap())
		}
	}
	for i, a := range list {
		a = a.Unmap()
		if list[i] = a; a.Zone() != "" || !public(a) || linked(a, nets) || slices.Contains(not, a) {
			return nil, ErrNear
		}
	}
	inorder.SortStable(list, func(a, b netip.Addr) int { return a.BitLen() - b.BitLen() }) // IPv4 works in more places
	return list, nil
}

// connect goes to an address that Leads just gave. The name is not looked up again: it could
// say something else by then.
func (s *Site) connect(ctx context.Context) (net.Conn, error) {
	list, err := s.Leads(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range list {
		if !s.Open() {
			return nil, errSiteOver
		}
		one, cancel := context.WithTimeout(ctx, 10*time.Second)
		c, err := s.Net.dial(one, a)
		cancel()
		if err == nil {
			return c, nil
		}
	}
	return nil, errNoSite
}

// greeting reads the begin of an encrypted connection and gives the name in it, with all that
// was read. Nothing is answered.
func greeting(c net.Conn, from io.Reader) (name string, read []byte) {
	var b bytes.Buffer
	enough := errors.New("enough")
	tls.Server(&heard{c, io.TeeReader(from, &b)}, &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		name = h.ServerName
		return nil, enough
	}}).Handshake()
	return name, b.Bytes()
}

// heard is a connection to which nothing is written.
type heard struct {
	net.Conn
	r io.Reader
}

func (h *heard) Read(p []byte) (int, error)  { return h.r.Read(p) }
func (h *heard) Write(p []byte) (int, error) { return len(p), nil }

// serve makes the connection of one command to the site.
func (s *Site) serve(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		select {
		case <-s.Over:
			cancel()
		case <-ctx.Done():
		}
	}()
	out, err := s.connect(ctx)
	if err != nil {
		if !s.Open() {
			err = errSiteOver
		}
		http.Error(w, "Workmate: "+err.Error(), http.StatusForbidden)
		return
	}
	defer out.Close()
	in, from, err := hijack(w)
	if err != nil {
		return
	}
	defer in.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-s.Over:
			if t, ok := out.(*net.TCPConn); ok {
				t.SetLinger(0) // what still waits here does not go out either
			}
			out.Close()
			in.Close()
		case <-done:
		}
	}()
	slow := time.AfterFunc(20*time.Second, func() { in.Close() })
	name, read := greeting(in, from)
	if !slow.Stop() || !strings.EqualFold(name, s.Name) || !s.Open() {
		return
	}
	if _, err := out.Write(read); err != nil {
		return
	}
	go func() {
		if !s.pass(out, from) {
			out.Close()
			in.Close()
		} else if c, ok := out.(interface{ CloseWrite() error }); ok {
			c.CloseWrite()
		}
	}()
	s.pass(in, out)
}

// pass copies as long as the site is open, and says whether it came to the end.
func (s *Site) pass(to io.Writer, from io.Reader) bool {
	b := make([]byte, 32<<10)
	for {
		n, err := from.Read(b)
		if n > 0 {
			if !s.Open() {
				return false
			}
			if _, err := to.Write(b[:n]); err != nil {
				return false
			}
		}
		if err != nil {
			return err == io.EOF
		}
	}
}
