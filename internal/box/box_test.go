package box

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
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
