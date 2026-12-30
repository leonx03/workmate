package box

import (
	"context"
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
	Own  func() ([]net.Addr, error) // the addresses of this computer, with their networks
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
	own := s.Net.Own
	if own == nil {
		own = net.InterfaceAddrs
	}
	nets, err := own()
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

// greeting reads the first message of an encrypted connection, a ClientHello, and gives the one name in
// it with all that was read. Without a name it is not in the only form that counts here. That is read by
// hand, as the package for it brings along all of a server, which is much more than the app has room for.
func greeting(from io.Reader) (name string, read []byte) {
	var said []byte
	for len(said) < 4 || len(said) < 4+long(said[1:4]) {
		head := make([]byte, 5)
		if _, err := io.ReadFull(from, head); err != nil || head[0] != 22 || head[1] != 3 {
			return "", nil
		}
		n := long(head[3:])
		if n == 0 || n > 1<<14 || len(said)+n > 1<<16 {
			return "", nil
		}
		piece := make([]byte, n)
		if _, err := io.ReadFull(from, piece); err != nil {
			return "", nil
		}
		said, read = append(said, piece...), append(append(read, head...), piece...)
		if said[0] != 1 {
			return "", nil
		}
	}
	x := parts{b: said[4:]}
	if len(x.b) != long(said[1:4]) {
		return "", nil
	}
	x.take(2 + 32) // the version and what is random
	x.next(1)
	x.next(2)
	x.next(1)
	all := parts{b: x.next(2)}
	for !all.bad && len(all.b) > 0 {
		kind := long(all.take(2))
		if in := all.next(2); kind == 0 && !all.bad {
			list := parts{b: in}
			names := parts{b: list.next(2)}
			host := long(names.take(1)) == 0
			one := string(names.next(2))
			if name != "" || !host || one == "" || list.bad || names.bad || len(list.b)+len(names.b) > 0 {
				return "", nil // more than one, so nobody knows which one the site takes
			}
			name = one
		}
	}
	if x.bad || all.bad || len(x.b) > 0 {
		return "", nil
	}
	return name, read
}

func long(b []byte) (n int) {
	for _, c := range b {
		n = n<<8 | int(c)
	}
	return n
}

// parts takes one part after the other. Once one is not whole, it is bad and gives nothing more.
type parts struct {
	b   []byte
	bad bool
}

func (p *parts) take(n int) []byte {
	if p.bad = p.bad || n > len(p.b); p.bad {
		return nil
	}
	x := p.b[:n]
	p.b = p.b[n:]
	return x
}

// next takes a part with its length before it, in so many bytes.
func (p *parts) next(size int) []byte { return p.take(long(p.take(size))) }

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
	name, read := greeting(from)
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
