//go:build check

package check

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// room is a server and an app, without a network between them.
type room struct {
	t      *testing.T
	core   *app.App
	client *http.Client // of the phone
	phone  func(method, path string, body, out any) (int, string)
	seen   func() wire.State // as the phone sees it now
	window http.Handler
	folder string
	pc     string
	model  string
}

// link makes a server and an app that is linked to it, and a phone. It returns
// the address of the server.
func (r *room) link(home string, accounts []agent.Account, opt app.Options) string {
	t := r.t
	// An update replaces the agents of this computer, and the end of a test would
	// stop it halfway. The next tests then find no agent.
	t.Setenv("DISABLE_AUTOUPDATER", "1")
	dir := filepath.Join(home, "app")
	os.MkdirAll(dir, 0o700)
	cfg, _ := json.Marshal(app.Config{Server: "workmate", Name: "pc", Key: "key", Accounts: accounts})
	os.WriteFile(filepath.Join(dir, "config.json"), cfg, 0o600)
	srv, err := server.New(server.Options{Dir: t.TempDir(), HostOK: func(string) bool { return true }, Identify: func(r *http.Request) (wire.Peer, error) {
		id := r.Header.Get("X-Peer")
		if id == "" {
			id = "phone" // a browser
		}
		return wire.Peer{ID: id, Name: id, Owner: "me", Addr: "addr-of-" + id}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	t.Cleanup(hs.CloseClientConnections)
	as := func(peer string) *http.Client {
		return &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			r = r.Clone(r.Context())
			r.Header.Set("X-Peer", peer)
			r.URL.Host = strings.TrimPrefix(hs.URL, "http://")
			return http.DefaultTransport.RoundTrip(r)
		})}
	}
	phone := as("phone")
	r.client = phone
	r.phone = func(method, path string, body, out any) (int, string) { return do(phone, method, path, body, out) }
	r.seen = func() (st wire.State) {
		resp, err := phone.Get("http://workmate/api/live")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		for lines := bufio.NewReader(resp.Body); ; {
			line, err := lines.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				if err := json.Unmarshal([]byte(data), &st); err != nil {
					t.Fatal(err)
				}
				return st
			}
		}
	}
	opt.Dir, opt.Version, opt.Client = dir, "check", as("pc")
	r.core, err = app.Open(opt)
	if err != nil {
		t.Fatal(err)
	}
	r.window = r.core.Window(app.Desktop{LoginURL: func() string { return "" }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.core.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	do(phone, "GET", "/api/me", nil, nil)
	r.until("both can be linked", func() bool {
		n := 0
		for _, d := range srv.Devices() {
			if d.Waiting {
				srv.Approve(d.ID)
			}
			if d.Computer {
				r.pc = d.ID
			}
			n++
		}
		return n == 2 && r.core.LinkState() == app.Linked
	})
	return hs.URL
}

func (r *room) git(args ...string) string {
	r.t.Helper()
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *room) until(what string, ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	r.t.Fatalf("waited in vain: %s", what)
}

func (r *room) set(account, what, to string) {
	r.t.Helper()
	if err := r.core.Change("check", true, true, wire.Change{Folder: r.folder, Account: account, What: what, To: to}); err != nil {
		r.t.Fatal(err)
	}
}

// talk is one session, read from the phone.
type talk struct {
	*room
	id   string
	seen int64
}

func (r *room) begin(account, model, text string) *talk {
	r.t.Helper()
	var made struct{ ID string }
	r.until("a session", func() bool { // the server hears of a change a moment later
		code, _ := r.phone("POST", "/api/sessions", map[string]string{"computer": r.pc, "folder": r.folder, "account": account, "model": model, "text": text}, &made)
		return code == 200
	})
	return &talk{room: r, id: made.ID}
}

func (s *talk) say(text string) {
	s.t.Helper()
	if code, why := s.phone("POST", "/api/sessions/"+s.id+"/messages", map[string]string{"text": text}, nil); code != 204 {
		s.t.Fatal(code, why)
	}
}

// wait returns the next event of a kind.
func (s *talk) wait(kind string) (found wire.Event) {
	s.t.Helper()
	var q struct{ Events []wire.Event }
	defer func() {
		if found.Seq == 0 {
			s.t.Logf("%+v", q.Events[max(len(q.Events)-4, 0):])
		}
	}()
	s.until(kind, func() bool {
		q.Events = nil // decoding into old events keeps what the new ones leave out
		s.phone("GET", "/api/sessions/"+s.id+"/events", nil, &q)
		for _, ev := range q.Events {
			if ev.Seq <= s.seen {
				continue
			}
			if ev.Kind == wire.Stopped && kind != wire.Stopped {
				s.t.Fatalf("stopped: %s", ev.Text)
			}
			if ev.Kind == kind {
				found, s.seen = ev, ev.Seq
				return true
			}
		}
		return false
	})
	return found
}

// result runs something that needs no approval, and returns what came out.
func (s *talk) result(text string) string {
	s.t.Helper()
	s.say(text)
	out := s.wait(wire.Result).Text
	s.wait(wire.Done)
	return out
}

// all is everything that came of a message, also if there is no result.
func (s *talk) all(text string) string {
	s.t.Helper()
	from := s.seen
	s.say(text)
	s.wait(wire.Done)
	var q struct{ Events []wire.Event }
	s.phone("GET", "/api/sessions/"+s.id+"/events", nil, &q)
	out := ""
	for _, ev := range q.Events {
		if ev.Seq > from && (ev.Kind == wire.Text || ev.Kind == wire.Result) {
			out += ev.Text + "\n"
		}
	}
	return out
}
