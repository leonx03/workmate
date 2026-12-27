package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// press does something in the window of this computer.
func press(a *App, method, path string, body any) (code int, text string) {
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	a.Window(Desktop{LoginURL: func() string { return "" }}).ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(string(b))))
	return w.Code, strings.TrimSpace(w.Body.String())
}

func choose(t *testing.T, a *App, accounts ...string) {
	t.Helper()
	if code, text := press(a, http.MethodPost, "/app/apart", map[string]any{"accounts": accounts}); code != http.StatusNoContent {
		t.Fatalf("choosing %q: %d %s", accounts, code, text)
	}
}

func mode(t *testing.T, a *App, to string) {
	t.Helper()
	if err := a.SetMode(to, seen(a, to)); err != nil {
		t.Fatal(err)
	}
}

// expectApart looks at who may, at all places that say it.
func expectApart(t *testing.T, a *App, when string, want ...string) {
	t.Helper()
	if got := a.Config().apart(); !slices.Equal(got, want) {
		t.Errorf("%s: %q may, want %q", when, got, want)
	}
	_, text := press(a, http.MethodGet, "/app/status", nil)
	var status struct{ Apart []string }
	if json.Unmarshal([]byte(text), &status) != nil || status.Apart == nil || !slices.Equal(status.Apart, want) {
		t.Errorf("%s: the window says %q, want %q", when, status.Apart, want)
	}
}

func TestSessionsWithoutAFolderAreOffUntilSomebodyChooses(t *testing.T) {
	a, home := newApp(t)
	expectApart(t, a, "a new computer")
	for _, to := range []string{wire.ModeAuto, wire.ModeAsk} {
		mode(t, a, to)
		expectApart(t, a, "after choosing "+to)
	}
	a.LinkFolder(home)
	expectApart(t, a, "with the home folder linked")

	choose(t, a, "o", "nobody", "c", "o")
	expectApart(t, a, "two were chosen", "c", "o")
	if got := a.Config().Apart; !slices.Equal(got, []string{"c", "o"}) {
		t.Errorf("an account that is not there was kept: %q", got)
	}
	if h := a.History(1); len(h) != 1 || !slices.Equal(h[0].Text, []string{"sessions without a folder: off → Claude, Home"}) || h[0].Apart != nil {
		t.Errorf("the history says %+v", h)
	}
	choose(t, a, "c")
	if h := a.History(1); !slices.Equal(h[0].Apart, []string{"c", "o"}) {
		t.Errorf("the history does not know who might before: %+v", h[0])
	}
	a.keep(func(c *Config) {
		c.Accounts = append(slices.Clone(c.Accounts), agent.Account{ID: "new", Name: "New", Kind: wire.OpenAI})
	})
	expectApart(t, a, "an account came later", "c")
	choose(t, a, "c", "new")
	if err := a.RemoveAccount("new"); err != nil {
		t.Fatal(err)
	}
	if got := a.Config().Apart; !slices.Equal(got, []string{"c"}) {
		t.Errorf("an account that is gone was kept: %q", got)
	}

	// What it is, is on disk, and a computer from before this has nothing there.
	again := func() *App {
		t.Helper()
		b, err := Open(Options{Dir: a.opt.Dir, Client: &http.Client{}, Agent: &agent.Host{}})
		if err != nil {
			t.Fatal(err)
		}
		b.outbox.file.Close()
		return b
	}
	expectApart(t, again(), "after a new start", "c")
	at, c := filepath.Join(home, ownDir, "config.json"), map[string]any{}
	b, _ := os.ReadFile(at)
	json.Unmarshal(b, &c)
	if _, is := c["apart"]; !is {
		t.Fatal("the test proves nothing")
	}
	delete(c, "apart")
	b, _ = json.Marshal(c)
	put1(t, at, string(b))
	expectApart(t, again(), "from a version before this")

	choose(t, a)
	expectApart(t, a, "nobody was chosen")
	if code, _ := press(a, http.MethodPost, "/app/apart", "x"); code != http.StatusBadRequest {
		t.Errorf("something unreadable: %d", code)
	}
}

func TestSessionsWithoutAFolderNeedDirectWork(t *testing.T) {
	a, _ := newApp(t)
	mode(t, a, wire.ModeAuto)
	choose(t, a, "c")
	refused := func(when string) {
		t.Helper()
		expectApart(t, a, when)
		if code, text := press(a, http.MethodPost, "/app/apart", map[string]any{"accounts": []string{"c", "o"}}); code != http.StatusBadRequest || !strings.Contains(text, "only work in the sandbox") {
			t.Errorf("%s: %d %s", when, code, text)
		}
		expectApart(t, a, when+", after trying")
	}
	mode(t, a, wire.ModeSandbox)
	refused("only the sandbox")
	mode(t, a, wire.ModeAuto) // both are right again
	expectApart(t, a, "directly again", "c")

	mode(t, a, wire.ModeSandbox)
	choose(t, a) // off always works
	mode(t, a, wire.ModeAuto)
	expectApart(t, a, "switched off in between")

	choose(t, a, "c")
	a.keep(func(c *Config) { c.Mode, c.Direct = wire.ModeAsk, false })
	refused("Ask first that gives only the sandbox")
	a.keep(func(c *Config) { c.Mode, c.Direct = "something new", true })
	refused("a setting that is not known")
}

// An older setup only takes away, whatever it says of this.
func TestPuttingASetupBackNeverLetsMoreWorkWithoutAFolder(t *testing.T) {
	a, home := newApp(t)
	mode(t, a, wire.ModeAuto)
	last := func() int64 { return a.History(1)[0].At }
	restore := func(at int64) {
		t.Helper()
		if code, text := press(a, http.MethodPost, "/app/setup/restore", map[string]any{"at": at}); code != http.StatusNoContent {
			t.Fatal(text)
		}
	}
	a.LinkFolder(folder(t, home, "work"))
	before := last()
	tick()
	choose(t, a, "c", "o")
	on := last()
	tick()
	choose(t, a, "c") // before this both might
	both := last()
	tick()

	restore(both)
	expectApart(t, a, "back to when both might", "c")
	tick()
	choose(t, a)
	tick()
	restore(both)
	expectApart(t, a, "back to when both might, after it was off")
	tick()

	choose(t, a, "c")
	tick()
	a.LinkFolder(folder(t, home, "other"))
	tick()
	mode(t, a, wire.ModeSandbox) // before this it was auto, with c
	auto := last()
	tick()
	restore(auto)
	if a.mode() != wire.ModeAuto {
		t.Fatal("the test proves nothing")
	}
	expectApart(t, a, "back from only the sandbox")
	tick()

	choose(t, a, "c", "o")
	tick()
	restore(on) // before it was switched on
	expectApart(t, a, "back to when it was off")
	if h := a.History(1); !slices.Contains(h[0].Text, "sessions without a folder: Claude, Home → off") {
		t.Errorf("the history says %q", h[0].Text)
	}
	tick()
	choose(t, a, "c")
	tick()
	restore(before) // a line that knows nothing of this
	expectApart(t, a, "back to before all of it")
}

// Nothing but the window of this computer switches it on.
func TestOnlyTheWindowLetsWorkGoWithoutAFolder(t *testing.T) {
	a, home := newApp(t)
	mode(t, a, wire.ModeAuto)
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	let(t, a, wire.Change{Folder: dir, Account: "o", What: wire.Who, To: wire.Yes})
	a.works.change("s", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Direct} })
	for _, folder := range []string{"", dir} {
		for _, what := range []string{"apart", "Apart", "", wire.Link, wire.Sandbox, wire.Direct, wire.Who, wire.Write, wire.Run, wire.Net, wire.Push, wire.Desk, wire.Always, wire.Auto, wire.Others, wire.Place, wire.Rules, wire.VPN, wire.Repo, wire.Local} {
			for _, to := range []string{wire.Yes, "c"} {
				c := map[string]any{"folder": folder, "account": "c", "accounts": []string{"c"}, "apart": []string{"c"}, "what": what, "to": to, "allow": "apart"}
				var x wire.Change
				b, _ := json.Marshal(c)
				json.Unmarshal(b, &x)
				a.Change("phone", false, false, x)
				a.Change("me", true, false, x)
				press(a, http.MethodPost, "/app/folder/change", c)
				n := a.Config().Cut
				next := int64(1)
				if n != nil {
					next = *n + 1
				}
				var cut wire.Cut
				json.Unmarshal(b, &cut)
				cut.N, cut.Kind, cut.Account = next, wire.Claude, "Claude"
				a.do(t.Context(), wire.Command{Type: wire.Narrow, Cut: &cut})
				if got := a.Config().Apart; len(got) > 0 {
					t.Fatalf("%v lets %q work without a folder", c, got)
				}
			}
		}
	}
	for _, input := range []string{
		`{"reason":"x","changes":[{"what":"apart","to":"yes","account":"Claude"}]}`,
		`{"reason":"x","apart":["c"],"accounts":["c"],"changes":[{"what":"apart","to":"yes","folder":""}]}`,
	} {
		if got := a.call("s", "propose_setup", json.RawMessage(input)); got.OK {
			t.Errorf("an agent could propose it: %s", got.Text)
		}
	}
	for _, kind := range []string{"apart", "app/apart", "setup"} {
		var c wire.Command
		json.Unmarshal([]byte(`{"type":"`+kind+`","apart":true,"accounts":["c"],"account":"c","ok":true}`), &c)
		a.do(t.Context(), c)
	}
	expectApart(t, a, "after all of that")
	if text := a.showSetup(a.works.get("s")); strings.Contains(strings.ToLower(text), "apart") {
		t.Errorf("an agent hears of it: %s", text)
	}

	a.guard(1) // the mouse can be that of an agent
	code, _ := press(a, http.MethodPost, "/app/apart", map[string]any{"accounts": []string{"c"}})
	a.guard(-1)
	if code != http.StatusForbidden {
		t.Errorf("while a session uses this computer: %d", code)
	}
	expectApart(t, a, "while a session uses this computer")
	choose(t, a, "c")
	expectApart(t, a, "in the window", "c")
}

// pretend is a server without a port.
type pretend struct {
	mu     sync.Mutex
	hellos []string
	folder []string // for which notes were asked
	link   chan struct{}
}

func (p *pretend) RoundTrip(r *http.Request) (*http.Response, error) {
	say := func(code int, text string) (*http.Response, error) {
		return &http.Response{StatusCode: code, Status: http.StatusText(code), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(text)), Request: r}, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch r.URL.Path {
	case "/api/me":
		return say(http.StatusOK, "{}")
	case "/api/app/link":
		p.hellos = append(p.hellos, r.URL.Query().Get("hello"))
		return say(http.StatusOK, "")
	case "/api/app/notes":
		p.folder = append(p.folder, r.URL.Query().Get("folder"))
		return say(http.StatusNotFound, "")
	}
	return say(http.StatusOK, "{}")
}

func (p *pretend) hello(t *testing.T, a *App) (text string, h wire.Hello) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	a.connect(ctx, ctx)
	cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.hellos) == 0 {
		t.Fatal("the app told nothing")
	}
	text = p.hellos[len(p.hellos)-1]
	if err := json.Unmarshal([]byte(text), &h); err != nil {
		t.Fatal(err)
	}
	return text, h
}

// The server hears who may, and the linked folders stay what they are: an older
// server knows nothing else, and would let sessions start in what is among them.
func TestTheServerHearsWhoMayWorkWithoutAFolder(t *testing.T) {
	a, home := newApp(t)
	p := &pretend{}
	a.opt.Client = &http.Client{Transport: p}
	mode(t, a, wire.ModeAuto)
	dir := folder(t, home, "work")
	a.LinkFolder(dir)
	a.works.change("abcdefgh12345678", func(w *work) {
		*w = work{Folder: filepath.Join(apartIn(), "abcdefgh"), Account: "c", Place: wire.Direct}
	})
	for _, x := range []struct {
		mode string
		want []string
	}{{wire.ModeAuto, []string{}}, {wire.ModeAuto, []string{"c"}}, {wire.ModeSandbox, []string{}}, {wire.ModeAsk, []string{"c"}}} {
		mode(t, a, x.mode)
		if len(x.want) > 0 {
			choose(t, a, x.want...)
		}
		text, h := p.hello(t, a)
		if h.Apart == nil || h.Apart.In != filepath.Join(home, "workmate-sessions") || h.Apart.Accounts == nil || !slices.Equal(h.Apart.Accounts, x.want) {
			t.Errorf("%s, %q: it says %+v", x.mode, x.want, h.Apart)
		}
		var older map[string]any
		json.Unmarshal([]byte(text), &older)
		delete(older, "apart")
		b, _ := json.Marshal(older)
		if !slices.Equal(h.Folders, []string{dir}) || len(h.Rights) != 1 || strings.Contains(string(b), apartDir) {
			t.Errorf("an older server hears %s", b)
		}
	}

	// A change of who may is news for it.
	news := func(what string, f func()) {
		t.Helper()
		told := false
		a.mu.Lock()
		a.relink = func() { told = true }
		a.mu.Unlock()
		f()
		a.mu.Lock()
		defer a.mu.Unlock()
		if !told {
			t.Errorf("the server does not hear of it: %s", what)
		}
	}
	news("another account", func() { choose(t, a, "o") })
	news("off", func() { choose(t, a) })
	news("on", func() { choose(t, a, "c") })
	news("only the sandbox", func() { mode(t, a, wire.ModeSandbox) })
}

// tick waits until the history gives another time.
func tick() {
	for at := now(); now() == at; {
	}
}

func now() int64 { return time.Now().UnixMilli() }
