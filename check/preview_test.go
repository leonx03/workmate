//go:build check

package check

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// A page that an agent made, opened in Workmate by a real browser, tries to
// reach Workmate and the network.
func TestPreview(t *testing.T) {
	srv, err := server.New(server.Options{Dir: t.TempDir(), HostOK: func(string) bool { return true },
		Identify: func(r *http.Request) (wire.Peer, error) {
			id := r.Header.Get("X-Peer")
			if id == "" {
				id = "phone"
			}
			return wire.Peer{ID: id, Name: id, Owner: "me", Addr: "addr-of-" + id}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	var leaked, wrote atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The page itself writes only by hand of a person, which this check does not do.
		if r.Method != http.MethodGet && r.Header.Get("X-Test") == "" {
			t.Errorf("it wrote to Workmate: %s %s", r.Method, r.URL)
			wrote.Add(1)
		}
		srv.ServeHTTP(w, r)
	}))
	defer hs.Close()
	defer hs.CloseClientConnections()
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("it reached the network: %s %s", r.Method, r.URL)
		leaked.Add(1)
	}))
	defer away.Close()
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	var calls atomic.Int32
	go func() {
		b := make([]byte, 2000)
		for {
			if _, _, err := udp.ReadFrom(b); err != nil {
				return
			}
			calls.Add(1)
		}
	}()

	ask := func(peer, key, method, path, body string) *http.Response {
		r, _ := http.NewRequest(method, hs.URL+path, strings.NewReader(body))
		r.Header.Set("X-Peer", peer)
		r.Header.Set("X-Workmate", "1")
		r.Header.Set("X-Test", "1")
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	for _, d := range [][2]string{{"phone", ""}, {"pc", "key"}} {
		ask(d[0], d[1], "GET", "/api/me", "").Body.Close()
	}
	for _, d := range srv.Devices() {
		if err := srv.Approve(d.ID); err != nil {
			t.Fatal(err)
		}
	}
	pc := ""
	for _, d := range srv.Devices() {
		if d.Computer {
			pc = d.ID
		}
	}
	hello := `{"folders":["/shop"],"rights":[{"path":"/shop","direct":true}]}`
	link := ask("pc", "key", "GET", "/api/app/link?hello="+url.QueryEscape(hello), "")
	defer link.Body.Close()
	share := func(name, text string) {
		resp := ask("phone", "", "POST", "/api/files?"+url.Values{"computer": {pc}, "folder": {"/shop"}, "name": {name}}.Encode(), text)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			why, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s: %s", resp.Status, why)
		}
	}
	bad, err := os.ReadFile("preview.html")
	if err != nil {
		t.Fatal(err)
	}
	share("bad.html", strings.NewReplacer("AWAY", away.URL, "UDP", udp.LocalAddr().String()).Replace(string(bad)))
	share("leaves.html", `<!doctype html><h1>Leaves</h1><script>location='`+away.URL+`/?gone'</script>`)
	share("post.html", `<!doctype html><h1>Posts</h1><form method="post" action="/api/devices/x/approve"><input name="a"></form><script>document.forms[0].submit()</script>`)
	share("home.html", `<!doctype html><h1>Home</h1><script>location='`+hs.URL+`/'</script>`)

	c := exec.Command("node", ours("preview.js"), hs.URL)
	c.Stderr = os.Stderr
	out, err := c.Output()
	t.Logf("%s", out)
	if err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n > 0 {
		t.Errorf("it sent %d packets with WebRTC", n)
	}
	if leaked.Load()+wrote.Load() == 0 {
		t.Log("✓ a page of an agent reaches neither Workmate nor the network")
	}
}
