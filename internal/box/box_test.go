package box

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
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

// closed is the gate of a private thread, with all else on it that an ordinary one can have,
// and a way that ends when over is closed.
func closed(t *testing.T, at *url.URL, over <-chan struct{}) *Gate {
	reached := func(what string) { t.Errorf("a private thread gets at %s", what) }
	return &Gate{Secret: "s", Private: &Answers{Path: "/base", Model: "ticked"}, Own: at, OwnKey: "key",
		OwnWay: &Way{To: at, May: func() error { return nil }, Over: over},
		Hosts:  []string{"api.example.com"},
		Allow:  func(context.Context, string) (bool, string) { reached("a site"); return true, "" },
		Route:  func(bool) (*Route, error) { reached("the network"); return Plain, nil },
		GitHub: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached("GitHub") })}
}

// asks sends a request to a gate, as the agent itself or as a command. With tunnel it makes a
// tunnel first, as some clients do.
func asks(t *testing.T, g *Gate, agent, tunnel bool, method, target, body string, head ...string) (int, string) {
	t.Helper()
	s := httptest.NewServer(g)
	defer s.Close()
	return askAt(t, s.URL, g.Secret, agent, tunnel, method, target, body, head...)
}

func askAt(t *testing.T, gate, secret string, agent, tunnel bool, method, target, body string, head ...string) (int, string) {
	t.Helper()
	p, _ := url.Parse(gate)
	if agent {
		p.User = url.UserPassword("agent", secret)
	}
	r, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(head); i += 2 {
		r.Header.Add(head[i], head[i+1])
	}
	via := &http.Transport{Proxy: http.ProxyURL(p)}
	defer via.CloseIdleConnections()
	if tunnel {
		via.Proxy = nil
		via.DialContext = func(ctx context.Context, _, to string) (net.Conn, error) {
			c, err := net.Dial("tcp", p.Host)
			if err != nil {
				return nil, err
			}
			io.WriteString(c, "CONNECT "+to+" HTTP/1.1\r\nHost: "+to+"\r\nProxy-Authorization: Basic "+
				base64.StdEncoding.EncodeToString([]byte("agent:"+secret))+"\r\n\r\n")
			in := bufio.NewReader(c)
			if resp, err := http.ReadResponse(in, nil); err != nil || resp.StatusCode != 200 {
				return nil, errors.New("no tunnel")
			}
			return &buffered{c, in}, nil
		}
	}
	resp, err := (&http.Client{Transport: via, Timeout: 10 * time.Second}).Do(r)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

const (
	answers  = "http://" + OwnHost + "/base/v1/messages"
	question = `{"model":"ticked","max_tokens":9,"stream":true,"messages":[{"role":"user","content":"hello"}]}`
)

// The sandbox of a private thread reaches nothing but the answers of its model.
func TestAPrivateGateIsClosed(t *testing.T) {
	var got *http.Request
	var body string
	at, came, _ := model(t, false, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, body = r, string(b)
		io.WriteString(w, "an answer")
	})
	g := closed(t, at, make(chan struct{}))
	for _, tunnel := range []bool{false, true} {
		for _, target := range []string{answers, answers + "?beta=true"} {
			before := came.Load()
			code, said := asks(t, g, true, tunnel, "POST", target, question, "Anthropic-Version", "2023-06-01", "X-Made-Up", "x", "User-Agent", "agent",
				"Content-Type", "application/json; charset=utf-7", "Content-Encoding", "identity", "X-Http-Method-Override", "DELETE", "Authorization", "Bearer mine")
			if code != 200 || said != "an answer" || came.Load() != before+1 {
				t.Fatalf("tunnel %v: its model does not answer: %d %s", tunnel, code, said)
			}
			h := got.Header.Clone()
			for name, want := range map[string]string{"Authorization": "Bearer key", "Content-Type": "application/json", "Anthropic-Version": "2023-06-01", "Accept-Encoding": "gzip"} {
				if h.Get(name) != want {
					t.Errorf("%s is %q", name, h.Get(name))
				}
				h.Del(name)
			}
			h.Del("Content-Length")
			h.Del("Connection") // of the way itself
			if len(h) != 0 || body != question || got.Host != at.Host || got.URL.Path != "/base/v1/messages" {
				t.Errorf("more goes along: %v, %s%s %s", h, got.Host, got.URL, body)
			}
		}
	}
	came.Store(0)
	no := func(what string, agent, tunnel bool, method, target, body string) {
		t.Helper()
		if code, said := asks(t, g, agent, tunnel, method, target, body); code != http.StatusForbidden && !(tunnel && code == 0) {
			t.Errorf("%s: %d %s", what, code, said)
		}
	}
	for _, target := range []string{answers, at.String(), "http://example.com/", "http://api.example.com/", "http://api.github.com/", "http://localhost/", "http://" + OwnHost + "./base/v1/messages"} {
		no("a command at "+target, false, false, "POST", target, question)
	}
	for _, target := range []string{"https://example.com/", "https://api.example.com/", "https://api.github.com/"} {
		for _, agent := range []bool{false, true} {
			if code, said := asks(t, g, agent, false, "GET", target, ""); code != 0 {
				t.Errorf("%s: %d %s", target, code, said)
			}
		}
	}
	for _, path := range []string{"/v1/messages", "/base/v1/messages/", "/base/v1/messages/count_tokens", "/base/v1/models", "/base/v1/completions", "/base/v1/chat/completions",
		"/base/../base/v1/messages", "/base/v1/%6dessages", "/base/v1/messages%2f", "/base//v1/messages", "/api/pull", "/api/generate", "/models/load", "/slots/0?action=save", "/lora-adapters", "/", "",
		"/base/v1/messages?model=other", "/base/v1/messages?beta=true&model=other", "/base/v1/messages?beta=false"} {
		for _, tunnel := range []bool{false, true} {
			no("the agent at "+path, true, tunnel, "POST", "http://"+OwnHost+path, question)
		}
	}
	for _, method := range []string{"GET", "HEAD", "PUT", "DELETE", "OPTIONS", "PATCH"} {
		no("the agent with "+method, true, false, method, answers, question)
	}
	for _, target := range []string{"http://example.com/base/v1/messages", at.String() + "/base/v1/messages", "http://api.example.com/base/v1/messages"} {
		no("the agent at "+target, true, false, "POST", target, question)
		no("the agent in a tunnel to "+target, true, true, "POST", target, question)
	}
	// What comes over the socket for GitHub names no host.
	w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/repos/me/shop", nil)
	if r.Host = gitHub; true {
		g.ServeHTTP(w, r)
	}
	if w.Code != http.StatusForbidden {
		t.Errorf("GitHub over its socket: %d", w.Code)
	}
	if came.Load() != 0 {
		t.Errorf("%d requests came", came.Load())
	}
}

func TestAPrivateGateAsksOneModel(t *testing.T) {
	at, came, _ := model(t, false, nil)
	g := closed(t, at, make(chan struct{}))
	var refused atomic.Int32
	g.Refused = func() { refused.Add(1) }
	with := func(more string) string { return `{"model":"ticked","messages":[],` + more + `}` }
	says := func(blocks string) string {
		return `{"model":"ticked","messages":[{"role":"user","content":[` + blocks + `]}]}`
	}
	for _, body := range []string{
		question, says(`{"type":"text","text":"\"model\":\"other\"","cache_control":{"type":"ephemeral"}}`),
		`{"\u006dodel":"tick\u0065d","messages":[]}`,
		says(`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}}`),
		says(`{"type":"tool_use","id":"a","name":"Read","input":{"model":"other","source":{"type":"url","url":"http://x"}}}`),
		says(`{"type":"tool_result","tool_use_id":"a","is_error":false,"content":[{"type":"text","text":"x"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}}]}`),
		with(`"system":[{"type":"text","text":"x"}],"tools":[{"name":"a","description":"b","input_schema":{"type":"object"}},{"type":"custom","name":"c"}],"thinking":{"type":"adaptive"},"output_config":{"effort":"high"},"context_management":{"edits":[]},"metadata":{"user_id":"x"},"max_tokens":1,"stream":false`),
		says(`{"type":"tool_result","tool_use_id":"a","content":[{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"AA=="}}],"cache_control":{"type":"ephemeral"}}`),
		says(`{"type":"document","title":"x","source":{"type":"content","content":[{"type":"text","text":"x"}]}},{"type":"thinking","thinking":"x","signature":""},{"type":"redacted_thinking","data":"x"}`),
		says(`{"type":"tool_use","id":"a","name":"x","input":` + strings.Repeat(`{"$ref":`, 40) + `"http://x"` + strings.Repeat("}", 40) + `}`),
		with(`"context_management":{"edits":[{"type":"clear_thinking_20251015","keep":"all"},{"type":"clear_tool_uses_20250919","keep":{"type":"tool_uses","value":3},"exclude_tools":["a"]}]},"thinking":{"type":"enabled","budget_tokens":9},"tool_choice":{"type":"tool","name":"a"},"stop_sequences":["x"]`),
		with(`"tools":[{"name":"a","input_schema":{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{"$ref":{"type":"string"},"b":{"$ref":"#/$defs/c"}},"$defs":{"c":{}}},"cache_control":{"type":"ephemeral","ttl":"1h"}}],"output_config":{"format":{"type":"json_schema","schema":{"type":"object"}}}`),
		// Only a name can point to an address, and not a value that is called like one.
		with(`"tools":[{"name":"a","input_schema":{"required":["$id","name"],"enum":["$ref","http://x"],"description":"$schema","title":"http://x","$dynamicRef":"#x","properties":{"$id":{"const":"$ref"},"name":{}}}}]`),
	} {
		before := came.Load()
		if code, said := asks(t, g, true, false, "POST", answers, body); code != 200 || came.Load() != before+1 {
			t.Errorf("%s: %d %s", body, code, said)
		}
	}
	if refused.Load() != 0 {
		t.Errorf("the app hears that %d were refused", refused.Load())
	}
	came.Store(0)
	for _, body := range []string{
		"", "null", "[]", `"ticked"`, "{", `{"model":"ticked"`, question + question, question + "x", "\ufeff" + question, "// x\n" + question,
		`{"messages":[]}`, `{"model":"other","messages":[]}`, `{"model":"Ticked","messages":[]}`, `{"model":"ticked ","messages":[]}`, `{"model":"","messages":[]}`,
		`{"model":null,"messages":[]}`, `{"model":["ticked"],"messages":[]}`, `{"model":{"id":"ticked"},"messages":[]}`,
		`{"model":"ticked","model":"ticked","messages":[]}`, says(`{"type":"text","text":"x","text":"x"}`), says(`{"type":"text","type":"text","text":"x"}`),
		`{"model":"other","model":"ticked","messages":[]}`, `{"model":"ticked","model":"other","messages":[]}`, `{"model":"ticked","\u006dodel":"other","messages":[]}`,
		`{"model":"ticked","Model":"other","messages":[]}`, `{"MODEL":"ticked","messages":[]}`, `{"model":"ticked","model\u0000":"other","messages":[]}`,
		with(`"model_id":"other"`), with(`"models":["other"]`), with(`"fallback_model":"other"`), with(`"lora":[{"id":0,"scale":1}]`), with(`"keep_alive":0`), with(`"options":{"num_ctx":9}`),
		with(`"mcp_servers":[{"type":"url","url":"http://x"}]`), with(`"container":"x"`), with(`"me\u017F\u017Fages":[]`),
		with(`"tools":[{"type":"web_fetch_20250910","name":"web_fetch"}]`), with(`"tools":[{"type":"advisor_20260301","name":"a","model":"other"}]`), with(`"tools":[{"Type":"web_search_20250305"}]`),
		with(`"tools":[{"type":"custom","type":"web_search_20250305"}]`), with(`"tools":[{"type":null}]`), with(`"tools":{"type":"custom"}`), with(`"system":[{"type":"image","source":{"type":"url","url":"http://x"}}]`),
		says(`{"type":"image","source":{"type":"url","data":"http://x"}}`), says(`{"type":"image","source":{"type":"url","url":"http://x"}}`), says(`{"type":"image","source":{"type":"file","file_id":"x"}}`), says(`{"type":"document","source":{"type":"base64","data":"","url":"http://x"}}`),
		says(`{"type":"image","source":{"type":"base64","data":"","type":"url"}}`), says(`{"type":"image","Source":{"type":"url","url":"http://x"}}`), says(`{"type":"image","source":"http://x"}`),
		says(`{"type":"document","source":{"type":"content","content":[{"type":"image","source":{"type":"url","url":"http://x"}}]}}`),
		says(`{"type":"tool_result","tool_use_id":"a","content":[{"type":"image","source":{"type":"url","url":"http://x"}}]}`),
		says(`{"type":"image_url","image_url":{"url":"http://x"}}`), says(`{"type":"container_upload","file_id":"x"}`), says(`{"text":"x"}`), says(`"x"`), says(`{"type":"text","type":"image_url"}`),
		`{"model":"ticked","messages":"hello"}`, `{"model":"ticked","messages":[{"role":"user","content":"a","content":[{"type":"image_url"}]}]}`, `{"model":"ticked","messages":[{"role":"user","content":7}]}`,
		// Names below the top that are not known, and addresses in what is free.
		`{"model":"ticked","messages":[{"role":"user","content":"a","images":["http://x"]}]}`, `{"model":"ticked","messages":[{"role":{"x":1},"content":"a"}]}`, `{"model":"ticked","messages":[{"role":"user","content":"a","tool_calls":[]}]}`,
		says(`{"type":"image","source":{"type":"base64","data":"AA=="},"image_url":{"url":"http://x"}}`), says(`{"type":"text","text":"x","image_url":"http://x"}`), says(`{"type":"text","text":{"url":"http://x"}}`),
		says(`{"type":"text","text":"x","citations":[{"url":"http://x"}]}`), says(`{"type":"text","text":"x","cache_control":{"type":"ephemeral","url":"http://x"}}`), says(`{"type":"tool_use","id":"a","name":"b","input":{},"caller":{"type":"code_execution_20250825","tool_id":"x"}}`),
		says(`{"type":"image","source":{"type":"base64","data":{"url":"http://x"}}}`), says(`{"type":"text","text":"x","source":{"type":"base64","data":""}}`),
		with(`"tools":[{"name":"a","url":"http://x"}]`), with(`"tools":[{"name":"a","function":{"name":"a"}}]`), with(`"tools":[{"name":"a","cache_control":{"url":"http://x"}}]`),
		with(`"tools":[{"name":"a","input_schema":{"properties":{"b":{"$ref":"http://x"}}}}]`), with(`"tools":[{"name":"a","input_schema":{"$REF":"file:///x"}}]`), with(`"tools":[{"name":"a","input_schema":{"\u0024ref":"http://x","$ref":"#"}}]`),
		with(`"tools":[{"name":"a","input_schema":{"required":["$id","name"],"allOf":[{},{"properties":{"$id":{"$id":"http://x"}}}]}}]`), with(`"tools":[{"name":"a","input_schema":{"default":{"$ref":"http://x"}}}]`), with(`"tools":[{"name":"a","input_schema":{"$dynamicRef":"http://x"}}]`),
		with(`"tools":[{"name":"a","input_schema":{"$id":"http://x"}}]`), with(`"tools":[{"name":"a","input_schema":{"$schema":"http://x/json-schema.org/"}}]`),
		with(`"output_config":{"format":{"type":"json_schema","schema":{"$ref":"http://x"}}}`), with(`"output_config":{"url":"http://x"}`), with(`"tool_choice":{"type":"auto","url":"http://x"}`), with(`"thinking":{"type":"adaptive","model":"other"}`),
		with(`"metadata":{"model":"other"}`), with(`"metadata":{"user_id":"x","api_base":"http://x"}`), with(`"metadata":{"user_id":{"api_base":"http://x"}}`), with(`"context_management":{"edits":[{"type":"x","model":"other"}]}`), with(`"max_tokens":{"model":"other"}`), with(`"stop_sequences":[{"model":"other"}]`),
		nested(maxBlocks + 1), with(`"tools":[{"name":"a","input_schema":` + strings.Repeat("[", maxLevels) + strings.Repeat("]", maxLevels) + `}]`),
	} {
		before := refused.Load()
		if code, said := asks(t, g, true, false, "POST", answers, body); code != http.StatusForbidden || came.Load() != 0 || refused.Load() != before+1 {
			t.Errorf("%.90s: %d %s, %d came, and the app hears of %d", body, code, said, came.Load(), refused.Load()-before)
		}
	}
	// If the way ends while a question is looked at, that is no fault of the question.
	over, before, w := make(chan struct{}), refused.Load(), httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/base/v1/messages", io.MultiReader(strings.NewReader(question), endsAt(func() { close(over) })))
	if g.answer(&Way{To: at, Over: over}, w, r); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), errOver.Error()) || refused.Load() != before {
		t.Errorf("after the end of the way: %d %s, and the app hears of %d", w.Code, w.Body, refused.Load()-before)
	}
	g.Private.Model = ""
	if code, _ := asks(t, g, true, false, "POST", answers, `{"model":"","messages":[]}`); code != http.StatusForbidden || came.Load() != 0 {
		t.Errorf("without the name of a model: %d", code)
	}
}

// endsAt does something once all before it was read.
type endsAt func()

func (f endsAt) Read([]byte) (int, error) { f(); return 0, io.EOF }

// nested is a question with blocks in blocks.
func nested(deep int) string {
	return `{"model":"ticked","messages":[{"role":"user","content":` + strings.Repeat(`[{"type":"tool_result","tool_use_id":"a","content":`, deep-1) + `[]` + strings.Repeat(`}]`, deep-1) + `}]}`
}

// A question costs no more time than its length, however it is made, and only a few of a thread
// are there at a time.
func TestAPrivateGateReadsAQuestionOnce(t *testing.T) {
	hangs, on := make(chan struct{}, 9), make(chan struct{})
	at, came, _ := model(t, false, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		hangs <- struct{}{}
		select {
		case <-on:
		case <-r.Context().Done():
		}
	})
	over := make(chan struct{})
	g := closed(t, at, over)
	begin := time.Now()
	for _, body := range []string{nested(4900) + strings.Repeat(" ", 1<<20), nested(maxBlocks + 1), strings.Repeat("[", 1<<20)} {
		if code, said := asks(t, g, true, false, "POST", answers, body); code != http.StatusForbidden {
			t.Errorf("many levels: %d %s", code, said)
		}
	}
	if took := time.Since(begin); took > 5*time.Second || came.Load() != 0 {
		t.Errorf("it took %v, and %d came", took, came.Load())
	}
	codes := make(chan int, maxAsks+2)
	for range maxAsks + 1 {
		go func() { code, _ := asks(t, g, true, false, "POST", answers, nested(maxBlocks)); codes <- code }()
	}
	for range maxAsks {
		<-hangs
	}
	time.Sleep(50 * time.Millisecond)
	if came.Load() != maxAsks {
		t.Errorf("%d questions at a time", came.Load())
	}
	on <- struct{}{}
	<-hangs // the next one gets its place
	if code := <-codes; code != 200 {
		t.Errorf("an answer: %d", code)
	}
	go func() { code, _ := asks(t, g, true, false, "POST", answers, question); codes <- code }()
	time.Sleep(50 * time.Millisecond)
	close(over) // ends those under way and the one that waits
	for range maxAsks + 1 {
		if code := <-codes; code != http.StatusForbidden {
			t.Errorf("once its way is over: %d", code)
		}
	}
	if came.Load() != maxAsks+1 {
		t.Errorf("%d came", came.Load())
	}
	if err := (&asked{model: "ticked", over: func() bool { return true }}).check([]byte(question)); err != errOver {
		t.Errorf("a question that nobody waits for is read: %v", err)
	}
}

// For a private thread a way that somebody forgot is no way, and not an open one.
func TestAPrivateGateWithoutAWay(t *testing.T) {
	at, came, _ := model(t, false, nil)
	over, may := make(chan struct{}), func() error { return nil }
	for name, way := range map[string]http.RoundTripper{
		"no way": nil, "none of its kind": (*Way)(nil), "the way of the system": http.DefaultTransport,
		"a way without a yes":             &Way{To: at, Over: over},
		"a way that never ends":           &Way{To: at, May: may},
		"a way to nowhere":                &Way{May: may, Over: over},
		"a way of which the yes is gone":  &Way{To: at, May: func() error { return errors.New("off") }, Over: over},
		"a way to a name that leads away": &Way{To: named(at, "models.example"), May: may, Over: over, Look: func(context.Context, string) ([]netip.Addr, error) { return addrs(elsewhere), nil }},
	} {
		g := closed(t, at, over)
		g.OwnWay = way
		code, said := asks(t, g, true, false, "POST", answers, question)
		if code != http.StatusForbidden && code != http.StatusBadGateway || strings.Contains(said, at.Host) || strings.Contains(said, "models.example") {
			t.Errorf("%s: %d %s", name, code, said)
		}
	}
	if came.Load() != 0 {
		t.Errorf("%d requests came", came.Load())
	}
}

// Once the yes is gone, the answer that is under way ends too, and that way stays closed.
func TestAWayThatIsOverIsCutOff(t *testing.T) {
	for _, begun := range []bool{true, false} { // before and after its first words
		over, hangs, ended := make(chan struct{}), make(chan struct{}, 1), make(chan struct{}, 1)
		at, came, _ := model(t, false, func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			if begun {
				io.WriteString(w, "the first words")
				w.(http.Flusher).Flush()
			}
			hangs <- struct{}{}
			<-r.Context().Done()
			ended <- struct{}{}
		})
		g := closed(t, at, over)
		type end struct {
			code int
			said string
		}
		got := make(chan end, 1)
		go func() { code, said := asks(t, g, true, false, "POST", answers, question); got <- end{code, said} }()
		<-hangs
		close(over)
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatalf("begun %v: the server goes on with the answer", begun)
		}
		select {
		case x := <-got:
			// The first words can also be on their way still.
			if x.code != http.StatusForbidden && !(begun && x.said == "the first words") {
				t.Errorf("begun %v: %d %q", begun, x.code, x.said)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("begun %v: the agent goes on waiting", begun)
		}
		if code, _ := asks(t, g, true, false, "POST", answers, question); code != http.StatusForbidden || came.Load() != 1 {
			t.Errorf("begun %v: afterwards: %d, %d came", begun, code, came.Load())
		}
		r, err := http.NewRequest(http.MethodPost, at.String()+strings.TrimPrefix(answers, "http://"+OwnHost), strings.NewReader(question))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := g.OwnWay.RoundTrip(r); !errors.Is(err, errOver) { // before it connects
			t.Errorf("begun %v: %v", begun, err)
		}
	}
}

// The sandbox itself does not start with a gate that is open.
func TestAPrivateSandboxWantsAClosedGate(t *testing.T) {
	for _, g := range []*Gate{nil, {}, {Own: &url.URL{Scheme: "http", Host: "127.0.0.1:1"}}} {
		if _, err := (&Engine{path: []string{"no-such-program"}}).StartPrivate(t.Context(), "aaaaaaaaaaaa", g); !errors.Is(err, ErrOpen) {
			t.Errorf("%+v: %v", g, err)
		}
	}
}

// Docker keeps the arguments of each call, so in those about a private thread there is
// nothing that is not of a fixed form. An ordinary call cannot be about one.
func TestDockerHearsOnlyFixedWordsOfAPrivateThread(t *testing.T) {
	const id = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	e := &Engine{path: []string{"no-such-program"}, image: "workmate-sandbox:1"}
	name, volumes := e.PrivateNames(id)
	other, _ := e.PrivateNames(strings.Repeat("b", 26))
	random := strings.Repeat("A", 26)
	for _, args := range [][]string{{"rm", "--force", name}, {"volume", "create", volumes[0]}, {"run", "--volume", volumes[1] + ":" + Login, "workmate-sandbox:1"}, {"exec", name, "/bin/bash", "-c", handOut, "hand", random}} {
		if c, err := e.private(t.Context(), id, args...); err != nil || !slices.Equal(c.Args[1:], args) {
			t.Errorf("%q: %v", args, err)
		}
	}
	for _, arg := range []string{"a-secret", "", "x", "1", "/work/files/1/a-secret.txt", "/work/thread/x", "--label=a-secret", "--env=X=a-secret", "HTTP_PROXY=a-secret", "--name=" + name, other, name + "-a-secret",
		volumes[0] + ":/other", "workmate-sandbox:2", random + "A", strings.ToLower(random), handOut + " ", name + "\n", "workmate-session-x"} {
		if c, err := e.private(t.Context(), id, "exec", arg); !errors.Is(err, errWord) || c != nil || arg != "" && arg != "x" && arg != "1" && strings.Contains(err.Error(), arg) {
			t.Errorf("Docker hears %q: %v", arg, err)
		}
	}
	for _, id := range []string{"a-secret", "../x", "aaaaaaaaaaaa ", "short", strings.Repeat("a", 41)} {
		if _, err := e.private(t.Context(), id, "ps"); !errors.Is(err, errWord) {
			t.Errorf("with the ID %q: %v", id, err)
		}
	}
	if _, err := e.private(t.Context(), "", "rm", name); !errors.Is(err, errWord) {
		t.Errorf("a call about all of them names one: %v", err)
	}
	for _, arg := range []string{name, volumes[0], volumes[1], volumes[0] + ":" + Work} {
		if _, err := e.command(t.Context(), "exec", arg); !errors.Is(err, errWord) {
			t.Errorf("an ordinary call is about %q: %v", arg, err)
		}
	}
	for _, arg := range []string{"workmate-private-x", "x " + name, name + "-notes.txt", "/work/" + name} { // words of an ordinary session
		if _, err := e.command(t.Context(), "exec", arg); err != nil {
			t.Errorf("an ordinary call with %q: %v", arg, err)
		}
	}

	// All that a sandbox can do goes that way, whoever calls it.
	b := &Box{engine: e, id: id, name: name, secret: rand.Text()}
	for what, do := range map[string]func() error{
		"a folder":  func() error { return b.Folder(t.Context(), "a-secret") },
		"a file":    func() error { return b.Put(t.Context(), Work+"/x", "a-secret", strings.NewReader("")) },
		"a command": func() error { _, err := b.Command(t.Context(), "/", "echo", "a-secret"); return err },
		"another place": func() error {
			_, err := b.Command(t.Context(), "/work/a-secret", "mkdir")
			return err
		},
		"a variable": func() error { _, err := b.exec(t.Context(), "login", "/", []string{"X=a-secret"}, "mkdir"); return err },
	} {
		if err := do(); !errors.Is(err, errWord) {
			t.Errorf("%s: %v", what, err)
		}
	}
	// These start no-such-program, so they fail later, and without what they were given.
	if _, err := b.Real(t.Context(), "/work/a-secret"); err == nil || errors.Is(err, errWord) || strings.Contains(err.Error(), "a-secret") {
		t.Errorf("where a path leads: %v", err)
	}
	if _, err := b.Agent(t.Context(), "/work/thread", []string{"X=a-secret"}, "claude", "--model=a-secret"); err == nil || errors.Is(err, errWord) || strings.Contains(err.Error(), "a-secret") {
		t.Errorf("an agent: %v", err)
	}
	if _, err := b.Agent(t.Context(), "/work/thread", nil, "claude", "a\x00b"); !errors.Is(err, errWord) {
		t.Errorf("an agent with two arguments in one: %v", err)
	}
}

// What goes wrong at the gate of a private thread is not in the log of the app.
func TestAPrivateGateLogsNothing(t *testing.T) {
	var logged lockedText
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	breaks := func(way *Way) { way.May = func() error { panic("a-secret") } }
	for what, x := range map[string]struct {
		change func(*Way)
		tunnel bool
	}{"a question": {breaks, false}, "a question in a tunnel": {breaks, true}, "an answer that breaks off": {func(*Way) {}, false}} {
		at, came, _ := model(t, false, func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Length", "99")
			io.WriteString(w, "the first words") // and no more, so the connection breaks
		})
		for _, private := range []bool{false, true} {
			logged.Reset()
			g := closed(t, at, make(chan struct{}))
			x.change(g.OwnWay.(*Way))
			if !private {
				g.Private, g.Allow, g.Hosts, g.Route, g.GitHub = nil, nil, nil, nil, nil
			}
			s := g.server()
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go s.Serve(l)
			askAt(t, "http://"+l.Addr().String(), g.Secret, true, x.tunnel, "POST", answers, question)
			for end := time.Now().Add(time.Second); time.Now().Before(end) && logged.String() == ""; {
				time.Sleep(10 * time.Millisecond)
			}
			s.Close()
			if said := logged.String(); (said == "") != private {
				t.Errorf("%s, private %v, %d came: the log says %q", what, private, came.Load(), said)
			}
		}
	}
}

type lockedText struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedText) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedText) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (l *lockedText) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b.Reset()
}
