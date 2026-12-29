package box

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOnlyTheInternetIsPublic(t *testing.T) {
	for a, want := range map[string]bool{
		"93.184.216.34": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.1.2.3": false, "192.168.1.1": false, "172.17.0.1": false, "169.254.169.254": false, "100.100.100.100": false,
		"0.0.0.0": false, "::1": false, "fe80::1": false, "fd7a:115c:a1e0::1": false, "::ffff:127.0.0.1": false, "::ffff:192.168.1.1": false,
		"64:ff9b::7f00:1": false, "2002:7f00:1::": false, "224.0.0.1": false, "255.255.255.255": false,
	} {
		if got := public(netip.MustParseAddr(a)); got != want {
			t.Errorf("%s: %v", a, got)
		}
	}
}

// through sends a request to the gate as a program in the sandbox would.
func through(t *testing.T, g *Gate, user *url.Userinfo, target string) (int, string) {
	t.Helper()
	s := httptest.NewServer(g)
	defer s.Close()
	p, _ := url.Parse(s.URL)
	p.User = user
	c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(p)}, Timeout: 5 * time.Second}
	r, err := c.Get(target)
	if err != nil {
		return 0, err.Error()
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(b)
}

func TestGate(t *testing.T) {
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Header.Get("Authorization")+" "+r.URL.Path)
	}))
	defer own.Close()
	u, _ := url.Parse(own.URL)
	asked := ""
	g := &Gate{Secret: "s", Hosts: []string{"api.example.com"}, Own: u, OwnKey: "key", Allow: func(_ context.Context, h string) (bool, string) { asked = h; return h != "no.example.com", "" }}
	agent := url.UserPassword("agent", "s")

	if code, body := through(t, g, agent, "http://"+OwnHost+"/v1/x"); code != 200 || body != "Bearer key /v1/x" {
		t.Error("the agent does not reach the own models: ", code, body)
	}
	for name, user := range map[string]*url.Userinfo{"nothing": nil, "a guess": url.UserPassword("agent", "x")} {
		if code, body := through(t, g, user, "http://"+OwnHost+"/v1/x"); code == 200 {
			t.Errorf("with %s a command reaches the own models: %s", name, body)
		}
	}
	if code, _ := through(t, g, agent, "http://elsewhere.example.com/"); code != 403 {
		t.Error("the agent itself reaches more than its provider: ", code)
	}
	if code, _ := through(t, g, nil, "http://no.example.com/"); code != 403 || asked != "no.example.com" {
		t.Error("a host that is not allowed: ", code, asked)
	}
	// Allowed by name, and still not a way to this computer.
	for _, target := range []string{own.URL, "http://localhost:" + u.Port(), "https://" + u.Host} {
		if code, body := through(t, g, nil, target); code == 200 || !strings.Contains(body, "not on the internet") && !strings.Contains(body, "Bad Gateway") {
			t.Errorf("%s: %d %s", target, code, body)
		}
	}
}

func TestMuxCarriesMoreThanItsWindow(t *testing.T) {
	// The test plays the relay: what it writes comes back as an answer.
	fromApp, toBox := io.Pipe()
	fromBox, toApp := io.Pipe()
	m := newMux(toBox)
	go m.read(fromBox)
	relay := newMux(toApp)
	c := &conn{m: relay, id: 7, credit: window}
	c.changed = newCond(c)
	relay.all[7] = c
	go relay.read(fromApp)
	go func() {
		relay.send('H', 0, nil)
		relay.send('O', 7, nil)
	}()
	<-m.hello
	in, err := m.Accept()
	if err != nil {
		t.Fatal(err)
	}
	go func() { io.Copy(in, in); in.(*conn).CloseWrite() }()
	big := strings.Repeat("0123456789abcdef", window/4)
	go func() { io.WriteString(c, big); c.CloseWrite() }()
	got, err := io.ReadAll(c)
	if err != nil || string(got) != big {
		t.Fatalf("%d of %d bytes, %v", len(got), len(big), err)
	}
	in.SetReadDeadline(time.Now().Add(10 * time.Millisecond))
	toApp.Close()
	if _, err := m.Accept(); err != net.ErrClosed {
		t.Error(err)
	}
}

// TestGateSaysWhy: a command hears that nobody answered, and else that the host is
// not allowed. It opens no port.
func TestGateSaysWhy(t *testing.T) {
	for _, why := range []string{"", "Nobody answered"} {
		g := &Gate{Allow: func(context.Context, string) (bool, string) { return false, why }}
		for _, method := range []string{http.MethodGet, http.MethodConnect} {
			target := "http://example.com/"
			if method == http.MethodConnect {
				target = "example.com:443"
			}
			w := httptest.NewRecorder()
			g.ServeHTTP(w, httptest.NewRequest(method, target, nil))
			want := "Workmate: " + why
			if why == "" {
				want = "Workmate: example.com is not allowed in this folder"
			}
			if w.Code != http.StatusForbidden || strings.TrimSpace(w.Body.String()) != want {
				t.Errorf("%s: %d %q, not %q", method, w.Code, w.Body, want)
			}
		}
	}
}

// The environment names a proxy that is not there, so what asks one fails. Go reads this once,
// at the first request, and never uses it for an address such as 127.0.0.1.
var _ = func() (err error) {
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY"} {
		err = errors.Join(err, os.Setenv(name, "http://127.0.0.1:1"))
	}
	return err
}()

// elsewhere is an address that is kept for examples, so it is on no computer.
const elsewhere = "192.0.2.7"

func addrs(list ...string) (out []netip.Addr) {
	for _, a := range list {
		out = append(out, netip.MustParseAddr(a))
	}
	return out
}

func TestWhatIsThisComputer(t *testing.T) {
	for a, want := range map[string]bool{
		"127.0.0.1": true, "127.8.8.8": true, "::1": true, "::ffff:127.0.0.1": true,
		elsewhere: false, "::ffff:192.0.2.7": false, "2001:db8::7": false, "93.184.216.34": false,
		"0.0.0.0": false, "::": false, "::127.0.0.1": false, "64:ff9b::7f00:1": false, "2002:7f00:1::": false,
		"fe80::1%1": false, "fe80::1": false, "169.254.1.1": false, "::1%1": false, "224.0.0.1": false, "255.255.255.255": false,
	} {
		if got := here(netip.MustParseAddr(a)); got != want {
			t.Errorf("%s: %v", a, got)
		}
	}
	list, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if a, ok := netip.AddrFromSlice(x.(*net.IPNet).IP); ok && a.Unmap().IsGlobalUnicast() && !here(a) {
			t.Error("an address of this computer is not here")
		}
	}
}

// model is a made-up server with a local model. It counts who gets through.
func model(t *testing.T, secure bool, answer http.HandlerFunc) (at *url.URL, came *atomic.Int32, s *httptest.Server) {
	t.Helper()
	came = &atomic.Int32{}
	s = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if came.Add(1); answer != nil {
			answer(w, r)
		}
	}))
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	if secure {
		s.StartTLS()
	} else {
		s.Start()
	}
	t.Cleanup(s.Close)
	at, _ = url.Parse(s.URL)
	return at, came, s
}

func named(at *url.URL, host string) *url.URL {
	to := *at
	to.Host = net.JoinHostPort(host, at.Port())
	return &to
}

func send(t *testing.T, w *Way, to string) error {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, to, strings.NewReader("a secret"))
	if err != nil {
		t.Fatal(err)
	}
	answer, err := w.RoundTrip(r)
	if err == nil {
		io.Copy(io.Discard, answer.Body)
		answer.Body.Close()
	}
	return err
}

func TestAWayToThisComputer(t *testing.T) {
	at, came, _ := model(t, false, nil)
	for _, x := range []struct {
		name   string
		host   string
		behind []netip.Addr
		err    error // of looking up
		ok     bool
	}{
		{name: "an address", host: "127.0.0.1", ok: true},
		{name: "a mapped address", host: "::ffff:127.0.0.1", ok: true},
		{name: "a name", host: "models.example", behind: addrs("127.0.0.1"), ok: true},
		{name: "two addresses, of which one does not answer", host: "models.example", behind: addrs("::1", "127.0.0.1"), ok: true},
		{name: "one of two is elsewhere", host: "models.example", behind: addrs("127.0.0.1", elsewhere)},
		{name: "the other of two", host: "models.example", behind: addrs(elsewhere, "127.0.0.1")},
		{name: "one of two is elsewhere, with IPv6", host: "models.example", behind: addrs("127.0.0.1", "2001:db8::7")},
		{name: "a mapped address elsewhere", host: "models.example", behind: addrs("::ffff:192.0.2.7")},
		{name: "no address at all", host: "models.example"},
		{name: "a name that cannot be looked up", host: "models.example", behind: addrs("127.0.0.1"), err: errors.New("no such name")},
		{name: "an address elsewhere", host: elsewhere},
		{name: "every address", host: "0.0.0.0"},
	} {
		before := came.Load()
		w := &Way{To: named(at, x.host), Look: func(context.Context, string) ([]netip.Addr, error) { return x.behind, x.err }}
		if err := w.Fits(t.Context()); (err == nil) != x.ok {
			t.Errorf("%s fits: %v", x.name, err)
		}
		if err := send(t, w, w.To.String()+"/v1/messages"); (err == nil) != x.ok || (came.Load() > before) != x.ok {
			t.Errorf("%s: %v, and %d came", x.name, err, came.Load()-before)
		}
	}
}

// A name points to this computer when it is looked at, and somewhere else a moment later.
func TestAWayToANameThatMoves(t *testing.T) {
	at, came, _ := model(t, false, nil)
	looks := 0
	w := &Way{To: named(at, "models.example"), Look: func(context.Context, string) ([]netip.Addr, error) {
		if looks++; looks == 1 {
			return addrs("127.0.0.1"), nil
		}
		return addrs(elsewhere), nil
	}}
	if err := w.Fits(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.dial(t.Context(), "tcp", w.To.Host); !errors.Is(err, ErrNotHere) {
		t.Errorf("the connection itself: %v", err)
	}
	// It was good once, and the next request does not go over that connection.
	good := true
	w.Look = func(context.Context, string) ([]netip.Addr, error) {
		if good {
			return addrs("127.0.0.1"), nil
		}
		return addrs(elsewhere), nil
	}
	if err := send(t, w, w.To.String()); err != nil || came.Load() != 1 {
		t.Fatal(err, came.Load())
	}
	good = false
	if err := send(t, w, w.To.String()); !errors.Is(err, ErrNotHere) || came.Load() != 1 {
		t.Errorf("after it moved: %v, %d came", err, came.Load())
	}
}

// network is a made-up network of Workmate, with one device on it.
type network struct {
	name, host, id string
	off            bool
	to             string // where that really is, for this test
	n              int
	moves          func() // just before it connects
	blind          bool   // it connects without a look at which device that is
}

func (n *network) Device(_ context.Context, host string) (string, string, error) {
	if n.off {
		return "", "", errors.New("the network is off")
	}
	if host != n.host {
		return n.name, "", errors.New("not there")
	}
	return n.name, n.id, nil
}

func (n *network) Dial(ctx context.Context, host, name, id string, _ uint16) (net.Conn, error) {
	if n.moves != nil {
		n.moves()
	}
	if on, is, err := n.Device(ctx, host); !n.blind && (err != nil || on != name || is != id) {
		return nil, errors.New("another device")
	}
	n.n++
	return (&net.Dialer{}).DialContext(ctx, "tcp", n.to)
}

func TestAWayToAnotherComputer(t *testing.T) {
	plain, came, _ := model(t, false, nil)
	secure, safely, s := model(t, true, nil)
	trusted := x509.NewCertPool()
	trusted.AddCert(s.Certificate())
	near := &network{name: "mine", host: "tower", id: "n1", to: plain.Host}

	for _, x := range []struct {
		name string
		way  Way
		ok   bool
		fits bool // a wrong certificate only shows at the connection
	}{
		{name: "http", way: Way{To: plain, Mine: true}},
		{name: "http, and not on the network of Workmate", way: Way{To: named(plain, "other"), Mine: true, Near: near, Network: "mine", Device: "n1"}},
		{name: "http over the network of Workmate", way: Way{To: named(plain, "tower"), Mine: true, Near: near, Network: "mine", Device: "n1"}, ok: true, fits: true},
		{name: "that, but nobody knows which device was meant", way: Way{To: named(plain, "tower"), Mine: true, Near: near}},
		{name: "that, but nobody called it their own", way: Way{To: named(plain, "tower"), Near: near, Look: func(context.Context, string) ([]netip.Addr, error) { return addrs("100.64.0.9"), nil }}},
		{name: "https with a certificate of nobody", way: Way{To: secure, Mine: true}, fits: true},
		{name: "https with a certificate for another name", way: Way{To: named(secure, "localhost"), Mine: true, roots: trusted}, fits: true},
		{name: "https", way: Way{To: secure, Mine: true, roots: trusted}, ok: true, fits: true},
		{name: "no address", way: Way{Mine: true}},
		{name: "another kind of address", way: Way{To: &url.URL{Scheme: "ftp", Host: plain.Host}, Mine: true}},
	} {
		before, to := came.Load()+safely.Load(), "http://nothing.example"
		if x.way.To != nil {
			to = x.way.To.String()
		}
		if err := x.way.Fits(t.Context()); (err == nil) != x.fits {
			t.Errorf("%s fits: %v", x.name, err)
		}
		if err := send(t, &x.way, to); (err == nil) != x.ok || (came.Load()+safely.Load() > before) != x.ok {
			t.Errorf("%s: %v", x.name, err)
		}
	}
	if near.n != 1 {
		t.Errorf("%d connections over that network", near.n)
	}
	// The connection itself says so too, if it was only looked at before.
	if c, err := (&Way{To: plain, Mine: true}).dial(t.Context(), "tcp", plain.Host); !errors.Is(err, ErrPlain) {
		t.Errorf("a connection for http: %v %v", c, err)
	}
	if near.n != 1 {
		t.Errorf("%d connections over the network of Workmate", near.n)
	}
}

func TestAWayLeadsNowhereElse(t *testing.T) {
	other, came, _ := model(t, false, nil)
	for _, code := range []int{301, 302, 303, 307, 308} {
		at, _, _ := model(t, false, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.String(), code) })
		if err := send(t, &Way{To: at}, at.String()); !errors.Is(err, errLeads) {
			t.Errorf("%d: %v", code, err)
		}
	}
	at, got, _ := model(t, false, nil)
	if err := send(t, &Way{To: at}, other.String()); !errors.Is(err, errAnother) {
		t.Errorf("a request for another server: %v", err)
	}
	r, _ := http.NewRequest(http.MethodGet, other.String(), nil)
	r.Host = at.Host
	if _, err := (&Way{To: at}).RoundTrip(r); !errors.Is(err, errAnother) {
		t.Errorf("that, under the name of this one: %v", err)
	}
	no := errors.New("not any more")
	if err := send(t, &Way{To: at, May: func() error { return no }}, at.String()); !errors.Is(err, no) {
		t.Errorf("without the yes: %v", err)
	}
	if came.Load()+got.Load() != 0 {
		t.Errorf("%d requests came", came.Load()+got.Load())
	}
}

// A name and an address on that network can go to another device, and with http nothing else
// says who answers. So the device that a person saw is asked for, until there is a connection.
func TestAWayToOneDevice(t *testing.T) {
	plain, came, _ := model(t, false, nil)
	at := named(plain, "tower")
	for _, x := range []struct {
		name string
		is   func(n *network)
		want error
	}{
		{"it is there", func(*network) {}, nil},
		{"another device has the name", func(n *network) { n.id = "n2" }, ErrOther},
		{"another network has such a device", func(n *network) { n.name = "other" }, ErrOther},
		{"another network, and there is no such device", func(n *network) { n.name, n.host = "other", "" }, ErrOther},
		{"the device is not there", func(n *network) { n.host = "" }, ErrAway},
		{"the network does not say which device it is", func(n *network) { n.id = "" }, ErrAway},
		{"nor which network", func(n *network) { n.name = "" }, ErrAway},
		{"the network is off", func(n *network) { n.off = true }, ErrAway},
	} {
		n := &network{name: "mine", host: "tower", id: "n1", to: plain.Host}
		w := &Way{To: at, Mine: true, Near: n, Network: "mine", Device: "n1"}
		x.is(n)
		before := came.Load()
		if err := w.Fits(t.Context()); !errors.Is(err, x.want) {
			t.Errorf("%s fits: %v", x.name, err)
		}
		if err := send(t, w, at.String()); !errors.Is(err, x.want) || (came.Load() > before) != (x.want == nil) || (n.n > 0) != (x.want == nil) {
			t.Errorf("%s: %v, %d connections", x.name, err, n.n)
		}
		if c, err := w.dial(t.Context(), "tcp", at.Host); !errors.Is(err, x.want) {
			t.Errorf("%s, at the connection: %v", x.name, err)
		} else if err == nil {
			c.Close()
		}
	}
	// It becomes another one after all looks and before the connection. Who keeps the yes
	// hears that at once, and also if the network itself did not notice.
	for _, blind := range []bool{false, true} {
		n := &network{name: "mine", host: "tower", id: "n1", to: plain.Host, blind: blind}
		n.moves = func() { n.id = "n2" }
		off := errors.New("it went off")
		w := &Way{To: at, Mine: true, Near: n, Network: "mine", Device: "n1"}
		w.May = func() error {
			if errors.Is(w.Fits(t.Context()), ErrOther) {
				return off
			}
			return nil
		}
		before := came.Load()
		if err := send(t, w, at.String()); !errors.Is(err, off) || came.Load() != before {
			t.Errorf("it moved just before the connection, blind %v: %v", blind, err)
		}
	}
}

// With https the certificate says who it is, and that stays so, whatever that network knows.
func TestACertificateIsEnough(t *testing.T) {
	secure, came, s := model(t, true, nil)
	trusted := x509.NewCertPool()
	trusted.AddCert(s.Certificate())
	for i, n := range []*network{
		{name: "mine", host: secure.Hostname(), id: "n2", to: secure.Host},
		{name: "mine", host: secure.Hostname(), to: secure.Host},
		{host: secure.Hostname(), to: secure.Host},
	} {
		w := &Way{To: secure, Mine: true, Near: n, roots: trusted}
		if err := send(t, w, secure.String()); err != nil || n.n != 1 {
			t.Errorf("%d: %v, %d connections over that network", i, err, n.n)
		}
		w.roots = nil
		if err := send(t, w, secure.String()); err == nil {
			t.Errorf("%d: without a valid certificate it goes too", i)
		}
	}
	if came.Load() != 3 {
		t.Errorf("%d requests came", came.Load())
	}
}

// The gate takes that way for the agent, also inside a tunnel.
func TestGateTakesTheWay(t *testing.T) {
	at, came, _ := model(t, false, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, r.Header.Get("Authorization")) })
	agent := url.UserPassword("agent", "s")
	g := &Gate{Secret: "s", Own: at, OwnKey: "key", OwnWay: &Way{To: at}}
	if code, body := through(t, g, agent, "http://"+OwnHost+"/v1/messages"); code != 200 || body != "Bearer key" {
		t.Errorf("%d %s", code, body)
	}
	g.OwnWay = &Way{To: at, May: func() error { return errors.New("it was switched off") }}
	if code, body := through(t, g, agent, "http://"+OwnHost+"/v1/messages"); code != http.StatusBadGateway || !strings.Contains(body, "it was switched off") {
		t.Errorf("%d %s", code, body)
	}
	if came.Load() != 1 {
		t.Errorf("%d requests came", came.Load())
	}
}
