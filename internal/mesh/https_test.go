package mesh

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

const testName = "workmate.example.ts.net"

// certFor makes a certificate that signs itself.
func certFor(t *testing.T, name string, until time.Time) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name}, NotBefore: until.Add(-90 * 24 * time.Hour), NotAfter: until, IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	k, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k})
}

type logged struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logged) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(b)
}

func (l *logged) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func catchLog(t *testing.T) *logged {
	l := &logged{}
	log.SetOutput(l)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return l
}

// alone is a node without a network.
func alone(t *testing.T) *Node {
	return &Node{dir: t.TempDir(), tick: 5 * time.Second, state: "Running", names: []string{testName, "workmate"}, addrs: []string{"100.64.0.1"},
		listen: func(string) (net.Listener, error) { return nil, errors.New("not in this test") },
		pair:   func(context.Context, string) ([]byte, []byte, error) { return nil, nil, errors.New("not in this test") }}
}

// deaf is a listener that nobody visits.
type deaf struct{ net.Listener }

func (n *Node) change(f func()) {
	n.mu.Lock()
	defer n.mu.Unlock()
	f()
}

func TestCertificatesOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		out, n := catchLog(t), alone(t)
		asked, served := 0, 0
		n.pair = func(context.Context, string) ([]byte, []byte, error) {
			asked++
			c, k := certFor(t, testName, time.Now().Add(90*24*time.Hour))
			return c, k, nil
		}
		n.listen = func(string) (net.Listener, error) { return deaf{}, nil }
		ctx, stop := context.WithCancel(t.Context())
		go n.HTTPS(ctx, func(net.Listener) { served++ })
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		if asked != 0 || served != 0 || n.secureName() != "" {
			t.Errorf("asked %d times, served %d, sends to %q", asked, served, n.secureName())
		}
		if got := out.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "switch on MagicDNS and HTTPS Certificates") {
			t.Errorf("the log says:\n%s", got)
		}
		// Switched on, and later off again, without a restart.
		n.change(func() { n.certNames = []string{testName} })
		time.Sleep(time.Minute)
		synctest.Wait()
		n.reached(testName)
		if asked != 1 || served != 1 || n.secureName() != testName {
			t.Errorf("switched on: asked %d times, served %d, sends to %q", asked, served, n.secureName())
		}
		n.change(func() { n.certNames = nil })
		time.Sleep(time.Minute)
		synctest.Wait()
		if n.secureName() != "" {
			t.Error("switched off again, and browsers still go to https")
		}
		stop()
		synctest.Wait()
	})
}

func TestACertificateThatFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		out, n := catchLog(t), alone(t)
		n.certNames = []string{testName}
		asked, works, served := 0, false, 0
		n.pair = func(context.Context, string) ([]byte, []byte, error) {
			asked++
			if !works {
				return nil, nil, errors.New("the authority says no")
			}
			c, k := certFor(t, testName, time.Now().Add(90*24*time.Hour))
			return c, k, nil
		}
		n.listen = func(string) (net.Listener, error) { return deaf{}, nil }
		ctx, stop := context.WithCancel(t.Context())
		go n.HTTPS(ctx, func(net.Listener) { served++ })
		time.Sleep(time.Hour)
		synctest.Wait()
		if asked < 2 || asked > 4 {
			t.Errorf("asked %d times in the first hour", asked)
		}
		time.Sleep(6 * 24 * time.Hour)
		synctest.Wait()
		if asked < 8 || asked > 20 {
			t.Errorf("asked %d times in six days", asked)
		}
		if got := out.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "the authority says no") || !strings.Contains(got, "http works as before") {
			t.Errorf("the log says:\n%s", got)
		}
		if served != 0 || n.secureName() != "" {
			t.Error("https without a certificate")
		}
		works = true
		time.Sleep(lastPause + time.Minute)
		synctest.Wait()
		n.reached(testName)
		if served != 1 || n.secureName() != testName {
			t.Errorf("after it works: served %d, sends to %q", served, n.secureName())
		}
		// It cannot be renewed: the old one serves until its end, and then
		// browsers stay on http.
		works = false
		time.Sleep(24 * time.Hour)
		if n.secureName() != testName {
			t.Error("a failed renewal took away a certificate that is still good")
		}
		time.Sleep(90 * 24 * time.Hour)
		if n.secureName() != "" {
			t.Error("browsers go to https with a certificate that has ended")
		}
		stop()
		synctest.Wait()
	})
}

func TestWhoGoesToHTTPS(t *testing.T) {
	catchLog(t)
	n := alone(t)
	h := n.Front(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "page") }))
	const browser = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	get := func(method, host, path string, header ...string) *http.Response {
		r := httptest.NewRequest(method, "http://"+host+path, nil)
		for i := 0; i < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Result()
	}
	stays := func(what string, r *http.Response) {
		t.Helper()
		if r.StatusCode != http.StatusOK || r.Header.Get("Location") != "" {
			t.Errorf("%s: %s to %q", what, r.Status, r.Header.Get("Location"))
		}
	}
	stays("no certificate", get("GET", testName, "/", "Accept", browser))
	certPEM, keyPEM := certFor(t, testName, time.Now().Add(time.Hour))
	c, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	n.setCert(&c)
	stays("a certificate, but nobody got through yet", get("GET", testName, "/", "Accept", browser))

	r := httptest.NewRequest("GET", "https://100.64.0.1/", nil)
	h.ServeHTTP(httptest.NewRecorder(), r)
	stays("reached by a name that is not in the certificate", get("GET", testName, "/", "Accept", browser))
	r = httptest.NewRequest("GET", "https://"+testName+"/", nil)
	r.Header.Set("Accept", browser)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	stays("https itself", w.Result())
	if w.Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS cannot be undone")
	}

	for _, host := range []string{testName, "workmate", "100.64.0.1", "WORKMATE:80"} {
		r := get("GET", host, "/?a=b", "Accept", browser)
		if r.StatusCode != http.StatusTemporaryRedirect || r.Header.Get("Location") != "https://"+testName+"/?a=b" || r.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %s to %q", host, r.Status, r.Header.Get("Location"))
		}
	}
	stays("the API", get("GET", testName, "/api/me", "Accept", browser))
	stays("a live connection", get("GET", testName, "/api/live", "Accept", "text/event-stream"))
	stays("a shared page", get("GET", testName, "/api/files/x/page", "Accept", browser))
	stays("the manifest", get("GET", testName, "/manifest.webmanifest", "Accept", "*/*"))
	stays("a message", get("POST", testName, "/", "Accept", browser))
	stays("the page asks for itself", get("GET", testName, "/", "Accept", "*/*"))
	stays("the app", get("GET", testName, "/", "Accept", browser, "Authorization", "Bearer key"))
	stays("the app without its key", get("GET", testName, "/", "Accept", browser, "X-Workmate", "1"))
	stays("a name of somebody else", get("GET", "evil.example", "/", "Accept", browser)) // the server refuses it

	// It holds after a restart, and not for another name.
	again := alone(t)
	b, err := os.ReadFile(n.provenFile())
	if err != nil {
		t.Fatal(err)
	}
	again.proven = string(b)
	again.setCert(&c)
	if again.secureName() != testName {
		t.Error("forgotten after a restart")
	}
	again.names = []string{"other.example.ts.net", "other"}
	if again.secureName() != "" {
		t.Error("it counts for another name too")
	}
}

// On a made-up network with two devices, the server knows a visitor on 443 as
// the same one as on 80, and http does not wait for the certificate.
func TestWhoIsWhoOnBothPorts(t *testing.T) {
	catchLog(t)
	netns.SetEnabled(false)
	control := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
		DNSConfig: &tailcfg.DNSConfig{Proxied: true}, MagicDNSDomain: "example.ts.net", Logf: logger.Discard}
	control.HTTPTestServer = httptest.NewServer(control)
	t.Cleanup(control.HTTPTestServer.CloseClientConnections)
	t.Setenv("WORKMATE_CONTROL_URL", control.HTTPTestServer.URL)
	start := func(name string) *Node {
		n, err := Start(t.Context(), t.TempDir(), name, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { n.Close() })
		return n
	}
	server, phone := start("workmate"), start("phone")
	until := func(what string, ok func() bool) {
		t.Helper()
		for range 600 {
			if ok() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("it takes too long: ", what)
	}
	until("on the network", func() bool { return server.HostOK("workmate") && phone.HostOK("phone") && len(server.Addrs()) > 0 })

	certPEM, keyPEM := certFor(t, testName, time.Now().Add(time.Hour))
	asked, give := make(chan string, 1), make(chan bool)
	server.tick = 10 * time.Millisecond
	server.pair = func(_ context.Context, name string) ([]byte, []byte, error) {
		asked <- name
		<-give
		return certPEM, keyPEM, nil
	}
	ln, err := server.Listen()
	if err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: server.Front(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := server.Identify(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		io.WriteString(w, p.ID+" "+p.Name+" "+p.Owner+" "+p.Addr)
	}))}
	t.Cleanup(func() { hs.Close() })
	go hs.Serve(ln)
	go server.HTTPS(t.Context(), func(ln net.Listener) { hs.Serve(ln) })

	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certPEM)
	browser := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots}, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, _ := net.SplitHostPort(addr)
			return phone.ts.Dial(ctx, network, net.JoinHostPort(server.Addrs()[0], port))
		}}}
	open := func(url string) (int, string) {
		r, _ := http.NewRequestWithContext(t.Context(), "GET", url, nil)
		r.Header.Set("Accept", "text/html")
		resp, err := browser.Do(r)
		if err != nil {
			return 0, err.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if name := <-asked; name != testName {
		t.Fatalf("a certificate for %q", name)
	}
	var plain string
	until("http while the certificate is on its way", func() bool { code, body := open("http://" + testName + "/"); plain = body; return code == 200 })
	if !strings.Contains(plain, " phone ") {
		t.Errorf("on 80 the visitor is %q", plain)
	}
	close(give)
	var secure string
	until("https", func() bool { code, body := open("https://" + testName + "/"); secure = body; return code == 200 })
	if secure != plain {
		t.Errorf("on 443 the visitor is %q, on 80 %q", secure, plain)
	}
	if code, _ := open("http://" + testName + "/"); code != http.StatusTemporaryRedirect {
		t.Errorf("http after https worked: %d", code)
	}
	if code, body := open("http://" + testName + "/api/me"); code != 200 || body != plain {
		t.Errorf("the API on http: %d %q", code, body)
	}
}
