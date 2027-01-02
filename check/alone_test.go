//go:build check && linux

package check

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/wire"
)

// withoutNetwork fails if there is any way to another computer. Without that TestAlone
// could pass while something quietly uses a network.
func withoutNetwork() error {
	all, err := net.Interfaces()
	if err != nil {
		return err
	}
	lo := false
	for _, x := range all {
		if x.Flags&net.FlagLoopback != 0 {
			lo = lo || x.Flags&net.FlagUp != 0
		} else if x.Flags&net.FlagUp != 0 {
			return fmt.Errorf("there is a network here: %s", x.Name)
		}
	}
	if !lo {
		return errors.New("loopback is off here, and the made-up model needs it")
	}
	for _, at := range []string{"192.0.2.1:9", "[2001:db8::1]:9"} { // sends nothing, and needs a route
		if c, err := net.Dial("udp", at); err == nil {
			c.Close()
			return fmt.Errorf("there is a way to another computer here: %s", at)
		}
	}
	return nil
}

// Where there is a network, that has to be seen. This one runs with the other tests.
func TestSeesANetwork(t *testing.T) {
	if err := withoutNetwork(); err == nil {
		t.Skip("there is no network here to see")
	}
}

// opened is the app with its server inside, on its folder, and its window for a browser.
func (w *world) opened() (window string) {
	w.t.Helper()
	home := filepath.Join(w.appDir, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		w.t.Fatal(err)
	}
	w.host = &agent.Host{Env: []string{"HOME=" + home, "USERPROFILE=" + home, "CLAUDE_CONFIG_DIR=" + home, "ANTHROPIC_BASE_URL=" + w.model,
		"ANTHROPIC_API_KEY=check", "ANTHROPIC_AUTH_TOKEN=", "CLAUDE_CODE_OAUTH_TOKEN=", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1"}}
	core, err := app.Open(app.Options{Dir: filepath.Join(w.appDir, "app"), Version: "check", Ask: true, Agent: w.host,
		Client: &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			w.t.Errorf("the app asks for a server: %s", r.URL.Path)
			return nil, errors.New("there is none")
		})},
		GitHub: &github.Client{Token: func(context.Context) (string, error) { return "", github.ErrNoSignIn }},
		Memory: func() (memory.Room, error) { return memory.Room{Total: 64 << 30, Free: 48 << 30}, nil }})
	if err != nil {
		w.t.Fatal(err)
	}
	w.core = core
	w.window = core.Window(app.Desktop{LoginURL: func() string { return "" }, PickFolder: func(string) (string, error) { return w.folder, nil }})
	hs := httptest.NewServer(w.window)
	w.phone = &http.Client{Timeout: 10 * time.Second, Transport: roundTripper(func(r *http.Request) (*http.Response, error) { // it is the window here
		r = r.Clone(r.Context())
		r.URL.Host, r.Host = strings.TrimPrefix(hs.URL, "http://"), ""
		return http.DefaultTransport.RoundTrip(r)
	})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { core.Run(ctx); close(done) }()
	ended := false
	w.stopApp = func() {
		if !ended {
			ended = true
			cancel()
			<-done
			hs.CloseClientConnections()
			hs.Close()
		}
	}
	w.t.Cleanup(w.stopApp)
	return hs.URL
}

// TestAlone is a computer that never had Workmate, without any network: the real Claude
// Code with a made-up model, and a person in a real browser. It only runs in a network of
// its own that has nothing but loopback, as build.yml makes one, and fails anywhere else.
func TestAlone(t *testing.T) {
	if err := withoutNetwork(); err != nil {
		t.Fatal(err)
	}
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, folder: folder, appDir: t.TempDir()}
	w.model = fakeModel(t, w.folder)
	page := func(args ...string) {
		t.Helper()
		c := exec.Command("node", append([]string{ours("alone.js")}, args...)...)
		c.Env = append(os.Environ(), "SHOTS="+os.Getenv("CHECK_SHOTS"))
		out, err := c.CombinedOutput()
		t.Logf("%s", bytes.TrimSpace(out))
		if err != nil {
			t.Fatal("the page: ", err)
		}
	}
	at := w.opened()
	page(at)
	if b, err := os.ReadFile(filepath.Join(w.folder, "alone.txt")); err != nil || strings.TrimSpace(string(b)) != "alone" {
		t.Errorf("the command wrote %q %v", b, err)
	}
	st := w.state()
	if len(st.Sessions) != 1 || len(st.Computers) != 1 || len(st.Computers[0].Accounts) == 0 {
		t.Fatalf("%d sessions on %d computers", len(st.Sessions), len(st.Computers))
	}
	one, computer := st.Sessions[0], st.Computers[0]

	note := wire.NoteChange{Note: wire.Note{Kind: wire.MemoryNote, Name: "a-note", About: "a note", Text: "plum"}}
	if code, why := do(w.phone, "POST", "/api/notes", note, nil); code/100 != 2 {
		t.Fatalf("a note: %d %s", code, why)
	}
	var shared wire.File
	if code, why := do(w.phone, "POST", "/api/files?name=prices.txt&computer="+computer.ID+"&folder="+w.folder, "pear", &shared); code != 200 {
		t.Fatalf("a shared file: %d %s", code, why)
	}
	var boss struct{ ID string }
	if code, why := do(w.phone, "POST", "/api/sessions", map[string]string{"computer": computer.ID, "folder": w.folder, "account": one.Account, "place": wire.Direct, "role": wire.Coordinator,
		"text": `call: start_session {"task":"sweep the hall","title":"The hall"}`}, &boss); code != 200 {
		t.Fatalf("a coordinator: %d %s", code, why)
	}
	said := map[string]bool{}
	w.until("the coordinator hears of its session", func() bool {
		for _, x := range w.state().Sessions { // a yes to each question, also of the session that it starts
			for _, ev := range w.events(x.ID) {
				if ev.Kind == wire.Ask && x.State == wire.Asking && !said[x.ID+ev.ID] {
					said[x.ID+ev.ID] = true
					do(w.phone, "POST", "/api/sessions/"+x.ID+"/answer", map[string]any{"id": ev.ID, "ok": true}, nil)
				}
			}
		}
		return slices.ContainsFunc(w.events(boss.ID), func(ev wire.Event) bool {
			return ev.Kind == wire.Text && strings.Contains(ev.Text, "You said: sweep the hall")
		})
	}, func() string { return w.about(boss.ID) })
	w.waitEvent(boss.ID, wire.Done, 2)
	for _, path := range []string{"/api/diagnostics", "/api/sessions/" + one.ID + "/diagnostics"} {
		if code, why := do(w.phone, "GET", path, nil, nil); code != 200 {
			t.Errorf("%s: %d %s", path, code, why)
		}
	}

	was := len(w.events(one.ID))
	w.stopApp()
	at = w.opened()
	w.until("the app links with itself again", func() bool { return w.core.LinkState() == app.Linked })
	if now := len(w.events(one.ID)); now < was || was == 0 {
		t.Errorf("the session has %d steps after a new start, and had %d", now, was)
	}
	var book struct{ Notes []wire.Note }
	if do(w.phone, "GET", "/api/notes", nil, &book); !slices.ContainsFunc(book.Notes, func(n wire.Note) bool { return n.Text == "plum" }) {
		t.Error("the note is gone after a new start")
	}
	if resp, err := w.phone.Get("http://workmate/api/files/" + shared.ID); err != nil {
		t.Error(err)
	} else if b, _ := io.ReadAll(resp.Body); !strings.Contains(string(b), "pear") {
		t.Errorf("the shared file is %q after a new start", b)
	}
	page(at, one.ID)
	if left, _ := filepath.Glob(filepath.Join(w.appDir, "app", "server", "sessions", one.ID+".jsonl")); len(left) > 0 {
		t.Error("the deleted session is still on the disk")
	}
	if _, err := os.Lstat(filepath.Join(w.appDir, "app", "network")); err == nil {
		t.Error("there is a folder for the network")
	}
}
