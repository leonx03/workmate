package box

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// far is an address on the internet as far as anybody can tell from its form; no packet goes there.
const far = "203.0.113.7"

// opened is a private gate with one made-up site open. The site is really at to.
func opened(t *testing.T, to string, at map[string][]netip.Addr) (g *Gate, went *sync.Map, open *atomic.Bool, over chan struct{}) {
	t.Helper()
	model, _, _ := model(t, false, nil)
	went, open, over = &sync.Map{}, &atomic.Bool{}, make(chan struct{})
	open.Store(true)
	g = closed(t, model, make(chan struct{}))
	s := &Site{Name: "shop.example", Open: open.Load, Over: over, Not: []string{"server.example", "192.0.2.9"}, Net: Net{
		Look: func(_ context.Context, host string) ([]netip.Addr, error) {
			if list, ok := at[host]; ok {
				if list == nil {
					return nil, errors.New("the name service does not answer")
				}
				return list, nil
			}
			return nil, &net.DNSError{IsNotFound: true}
		},
		Dial: func(ctx context.Context, a netip.Addr) (net.Conn, error) {
			went.Store(a.String(), true)
			return (&net.Dialer{}).DialContext(ctx, "tcp", to)
		},
	}}
	g.Site = func() *Site { return s }
	return g, went, open, over
}

// secure is a made-up site on 127.0.0.1.
func secure(t *testing.T, answer http.HandlerFunc) (to string, came *atomic.Int32) {
	t.Helper()
	at, came, _ := model(t, true, answer)
	return at.Host, came
}

// visits asks for a page as a command does. Greets is the name in the greeting, or empty for
// that of the address.
func visits(gate, target, greets string, agent string) (int, string) {
	p, _ := url.Parse(gate)
	if agent != "" {
		p.User = url.UserPassword("agent", agent)
	}
	via := &http.Transport{Proxy: http.ProxyURL(p), TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: greets}}
	defer via.CloseIdleConnections()
	resp, err := (&http.Client{Transport: via, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(target)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// A command reaches the one site that is open, by its whole name, and nothing beside it.
func TestOneSiteOfAPrivateThread(t *testing.T) {
	to, came := secure(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "https://other.example/", http.StatusFound)
			return
		}
		io.WriteString(w, "the page")
	})
	all := addrs(far)
	g, _, open, _ := opened(t, to, map[string][]netip.Addr{"shop.example": all, "other.example": all, "www.shop.example": all, "shop.example.com": all, "example": all})
	s := httptest.NewServer(g)
	defer s.Close()
	for _, target := range []string{"https://shop.example/", "https://SHOP.example/x?y=z"} {
		if code, said := visits(s.URL, target, "", ""); code != 200 || said != "the page" {
			t.Fatalf("%s: %d %s", target, code, said)
		}
	}
	if code, _ := visits(s.URL, "https://shop.example/moved", "", ""); code != http.StatusFound {
		t.Errorf("a page that points elsewhere: %d", code)
	}
	came.Store(0)
	for what, x := range map[string][3]string{
		"another site":                          {"https://other.example/"},
		"a part of the name":                    {"https://example/"},
		"the end of the name":                   {"https://hop.example/"},
		"a longer name":                         {"https://www.shop.example/"},
		"a longer name that greets as the site": {"https://www.shop.example/", "shop.example"},
		"one behind it that greets as the site": {"https://shop.example.com/", "shop.example"},
		"a name that begins so":                 {"https://shop.example.com/"},
		"its address":                           {"https://" + far + "/", "shop.example"},
		"another port":                          {"https://shop.example:8443/"},
		"without encryption":                    {"http://shop.example/"},
		"plain, on that port":                   {"http://shop.example:443/"},
		"another name inside":                   {"https://shop.example/", "other.example"},
		"no name inside":                        {"https://shop.example/", far}, // an address is not sent as a name
		"the agent itself":                      {"https://shop.example/", "", "s"},
		"this computer":                         {"https://" + to + "/", "shop.example"},
		"a site that GitHub has":                {"https://api.github.com/"},
		"the provider of the agent":             {"https://api.example.com/"},
	} {
		if code, said := visits(s.URL, x[0], x[1], x[2]); code != 0 && code != http.StatusForbidden || came.Load() != 0 {
			t.Errorf("%s: %d %s, %d came", what, code, said, came.Load())
		}
	}
	open.Store(false)
	if code, _ := visits(s.URL, "https://shop.example/", "", ""); code != 0 || came.Load() != 0 {
		t.Errorf("a site that is not open: %d, %d came", code, came.Load())
	}
	open.Store(true)
	g.Site = func() *Site { return nil }
	if code, _ := visits(s.URL, "https://shop.example/", "", ""); code != 0 || came.Load() != 0 {
		t.Errorf("no site: %d, %d came", code, came.Load())
	}
}

// Its yes is of no use to a gate of an ordinary session.
func TestASiteIsOnlyForAPrivateGate(t *testing.T) {
	to, came := secure(t, nil)
	g, _, _, _ := opened(t, to, map[string][]netip.Addr{"shop.example": addrs(far)})
	g.Private = nil
	g.Allow = func(context.Context, string) (bool, string) { return false, "" }
	if code, _ := through(t, g, nil, "https://shop.example/"); code != 0 || came.Load() != 0 {
		t.Errorf("%d, %d came", code, came.Load())
	}
}

// What is not an address on the internet, or belongs to a server of the person, stays closed,
// also if it is one of several.
func TestASiteLeadsNowhereNearby(t *testing.T) {
	to, came := secure(t, nil)
	near := []string{"127.0.0.1", "10.1.2.3", "192.168.1.9", "172.17.0.1", "169.254.169.254", "100.100.100.100", "0.0.0.0", "::1", "fd00::1", "fe80::1%1", "::ffff:192.168.1.9", "64:ff9b::a01:203",
		"203.0.113.99", "192.0.2.9"} // the server of Workmate and that of the model
	for _, a := range near {
		for _, list := range [][]netip.Addr{addrs(a), addrs(far, a), addrs(a, far)} {
			g, went, _, _ := opened(t, to, map[string][]netip.Addr{"shop.example": list, "server.example": addrs("203.0.113.99")})
			if code, _ := through(t, g, nil, "https://shop.example/"); code != 0 {
				t.Errorf("%v: %d", list, code)
			}
			went.Range(func(at, _ any) bool { t.Errorf("%v: it connects to %v", list, at); return true })
			if _, err := g.Site().Leads(t.Context()); !errors.Is(err, ErrNear) {
				t.Errorf("%v: %v", list, err)
			}
		}
	}
	for what, at := range map[string]map[string][]netip.Addr{
		"nobody knows where the server is": {"shop.example": addrs(far), "server.example": nil},
		"nobody knows where the site is":   {"shop.example": nil},
		"a site without an address":        {},
	} {
		g, went, _, _ := opened(t, to, at)
		if _, err := g.Site().Leads(t.Context()); err == nil {
			t.Errorf("%s: it is open", what)
		}
		through(t, g, nil, "https://shop.example/")
		went.Range(func(at, _ any) bool { t.Errorf("%s: it connects to %v", what, at); return true })
	}
	if came.Load() != 0 {
		t.Errorf("%d came", came.Load())
	}
	for what, own := range map[string]func() ([]net.Addr, error){
		"a network of this computer": func() ([]net.Addr, error) {
			return []net.Addr{&net.IPNet{IP: net.ParseIP("203.0.113.1"), Mask: net.CIDRMask(24, 32)}}, nil
		},
		"nobody knows its networks": func() ([]net.Addr, error) { return nil, errors.New("no list") },
	} {
		g, _, _, _ := opened(t, to, map[string][]netip.Addr{"shop.example": addrs(far)})
		g.Site().Net.Own = own
		if _, err := g.Site().Leads(t.Context()); !errors.Is(err, ErrNear) {
			t.Errorf("%s: %v", what, err)
		}
	}
	home := []net.Addr{&net.IPNet{IP: net.ParseIP("203.0.113.1"), Mask: net.CIDRMask(24, 32)}, &net.IPNet{IP: net.ParseIP("2001:db8:1:2::1"), Mask: net.CIDRMask(128, 128)}}
	for a, want := range map[string]bool{far: true, "203.0.114.7": false, "2001:db8:1:2:3::9": true, "2001:db8:1:3::9": false} {
		if linked(netip.MustParseAddr(a), home) != want {
			t.Errorf("%s on the network of this computer: %v", a, !want)
		}
	}
	if !linked(netip.MustParseAddr(far), []net.Addr{&net.TCPAddr{}}) {
		t.Error("a network that cannot be read counts as none")
	}
}

// The gate connects to the address that it looked at, whatever the name says a moment later.
func TestASiteWhoseAddressChanges(t *testing.T) {
	to, came := secure(t, nil)
	g, went, _, _ := opened(t, to, nil)
	looks := 0
	g.Site().Net.Look = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host != "shop.example" {
			return nil, &net.DNSError{IsNotFound: true}
		}
		if looks++; looks == 1 {
			return addrs(far), nil
		}
		return addrs("192.168.1.9"), nil
	}
	if code, said := through(t, g, nil, "https://shop.example/"); looks != 1 { // the certificate is not known, but it came there
		t.Fatalf("%d looks: %d %s", looks, code, said)
	}
	if _, ok := went.Load(far); !ok {
		t.Error("it does not connect to the address that it looked at")
	}
	came.Store(0)
	if code, _ := through(t, g, nil, "https://shop.example/"); code != 0 || looks != 2 || came.Load() != 0 {
		t.Errorf("the next time: %d, %d looks, %d came", code, looks, came.Load())
	}
	if _, ok := went.Load("192.168.1.9"); ok {
		t.Error("it connects inside")
	}
	// Without the hook of the test the connection itself looks once more.
	if _, err := (Net{}).dial(t.Context(), netip.MustParseAddr("127.0.0.1")); !errors.Is(err, errInside) {
		t.Errorf("a connection inside: %v", err)
	}
}

// What is under way ends with it, in both directions, also if only the clock says so.
func TestASiteThatIsOverIsCutOff(t *testing.T) {
	for _, x := range []struct {
		what         string
		sends, clock bool
	}{{"an answer that comes in", false, false}, {"a file that goes out", true, false}, {"an answer after the time", false, true}, {"a file after the time", true, true}} {
		begun, ended, more := make(chan struct{}, 1), make(chan int64, 1), make(chan struct{})
		to, _ := secure(t, func(w http.ResponseWriter, r *http.Request) {
			if x.sends {
				n, _ := io.CopyN(io.Discard, r.Body, 5)
				begun <- struct{}{}
				m, _ := io.Copy(io.Discard, r.Body)
				ended <- n + m
				return
			}
			io.WriteString(w, "begin")
			w.(http.Flusher).Flush()
			begun <- struct{}{}
			<-more
			io.WriteString(w, strings.Repeat("x", 1<<20))
			ended <- 5
		})
		g, _, open, over := opened(t, to, map[string][]netip.Addr{"shop.example": addrs(far)})
		s := httptest.NewServer(g)
		c, err := net.Dial("tcp", s.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(c, "CONNECT shop.example:443 HTTP/1.1\r\nHost: shop.example:443\r\n\r\n")
		in := bufio.NewReader(c)
		if resp, err := http.ReadResponse(in, nil); err != nil || resp.StatusCode != 200 {
			t.Fatal(x.what, resp, err)
		}
		inside := tls.Client(&buffered{c, in}, &tls.Config{InsecureSkipVerify: true, ServerName: "shop.example"})
		if x.sends {
			io.WriteString(inside, "POST / HTTP/1.1\r\nHost: shop.example\r\nContent-Length: 1000\r\n\r\nbegin")
		} else {
			io.WriteString(inside, "GET / HTTP/1.1\r\nHost: shop.example\r\n\r\n")
		}
		<-begun
		if x.clock {
			open.Store(false)
			io.WriteString(inside, "more") // the next piece is the one that does not go through
			close(more)
		} else {
			close(over) // that alone ends it, also while nothing comes
		}
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		got, err := io.ReadAll(inside)
		var slow net.Error
		if errors.As(err, &slow) && slow.Timeout() || strings.Contains(string(got), "xxx") {
			t.Errorf("%s: it goes on, with %d bytes, %v", x.what, len(got), err)
		}
		if !x.clock {
			close(more)
		}
		select {
		case n := <-ended:
			if n != 5 {
				t.Errorf("%s: %d bytes came", x.what, n)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: the site does not hear of the end", x.what)
		}
		c.Close()
		s.Close()
	}
}

// hello is what a client says first.
func hello(t *testing.T, name string) []byte {
	t.Helper()
	a, b := net.Pipe()
	defer b.Close()
	go func() {
		tls.Client(a, &tls.Config{ServerName: name, InsecureSkipVerify: true}).Handshake()
		a.Close()
	}()
	head := make([]byte, 5)
	if _, err := io.ReadFull(b, head); err != nil {
		t.Fatal(err)
	}
	rest := make([]byte, long(head[3:]))
	if _, err := io.ReadFull(b, rest); err != nil {
		t.Fatal(err)
	}
	return append(head, rest...)
}

// The name counts only if nobody can read the greeting in another way.
func TestTheNameInAGreeting(t *testing.T) {
	good := hello(t, "shop.example")
	reads := func(what string, b []byte, want string) {
		t.Helper()
		if name, read := greeting(bytes.NewReader(b)); name != want || want != "" && !bytes.Equal(read, b) {
			t.Errorf("%s: %q, and %d of %d bytes", what, name, len(read), len(b))
		}
	}
	record := func(b []byte) []byte { return append([]byte{22, 3, 1, byte(len(b) >> 8), byte(len(b))}, b...) }
	// with makes a greeting with other parts after the first one.
	with := func(change func(ext []byte) []byte) []byte {
		said := bytes.Clone(good[5:])
		at := 4 + 34
		at += 1 + int(said[at])
		at += 2 + long(said[at:at+2])
		at += 1 + int(said[at])
		ext := change(bytes.Clone(said[at+2:]))
		said = append(append(said[:at:at], byte(len(ext)>>8), byte(len(ext))), ext...)
		n := len(said) - 4
		said[1], said[2], said[3] = byte(n>>16), byte(n>>8), byte(n)
		return record(said)
	}
	named := func(names ...string) (b []byte) {
		for _, n := range names {
			b = append(append(b, 0, 0, byte(len(n))), n...)
		}
		b = append([]byte{0, byte(len(b))}, b...)
		return append([]byte{0, 0, 0, byte(len(b))}, b...)
	}
	reads("as it is", good, "shop.example")
	reads("in pieces", append(record(good[5:9]), record(good[9:])...), "shop.example")
	reads("made anew", with(func([]byte) []byte { return named("other.example") }), "other.example")
	reads("without a name", hello(t, "127.0.0.1"), "")
	reads("two names in one", with(func([]byte) []byte { return named("shop.example", "other.example") }), "")
	reads("one name twice", with(func(ext []byte) []byte { return append(ext, named("other.example")...) }), "")
	reads("an empty name", with(func([]byte) []byte { return named("") }), "")
	reads("another kind of name", with(func([]byte) []byte { b := named("shop.example"); b[6] = 1; return b }), "")
	reads("more behind it", record(append(bytes.Clone(good[5:]), 0)), "")
	for i := range good {
		reads("a part of it", good[:i], "")
		reads("a part of it that says that it is whole", record(good[5:max(5, i)]), "")
	}
}

// One that says something else than a greeting gets nothing through.
func TestASiteWantsAGreeting(t *testing.T) {
	var got lockedText
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(&got, c); c.Close() }()
		}
	}()
	g, _, _, _ := opened(t, l.Addr().String(), map[string][]netip.Addr{"shop.example": addrs(far)})
	s := httptest.NewServer(g)
	defer s.Close()
	for _, says := range []string{"GET / HTTP/1.1\r\nHost: shop.example\r\n\r\n", "a secret\n", "\x16\x03\x01\x00\x05a secret", strings.Repeat("\x16\x03\x01\x40\x00"+strings.Repeat("a", 1<<14), 9)} {
		c, err := net.Dial("tcp", s.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(c, "CONNECT shop.example:443 HTTP/1.1\r\nHost: shop.example:443\r\n\r\n"+says)
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if b, err := io.ReadAll(c); err != nil && strings.Contains(err.Error(), "timeout") {
			t.Errorf("%.20q: it stays open: %q", says, b)
		}
		c.Close()
	}
	if got.String() != "" {
		t.Errorf("the site hears %.90q", got.String())
	}
}
