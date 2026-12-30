package app

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/store"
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
		if got := a.call("s", "", "propose_setup", json.RawMessage(input)); got.OK {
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
	asked  []string // all else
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
	p.asked = append(p.asked, r.URL.Path)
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

// ---- What such a session may do ----

const apartID = "abcdefgh12345678"

var kindsOfAccount = []agent.Account{{ID: "c", Name: "Claude", Kind: wire.Claude}, {ID: "g", Name: "ChatGPT", Kind: wire.OpenAI}, {ID: "o", Name: "Home", Kind: wire.Own, URL: "http://127.0.0.1:1"}}

// apartApp has an account of each kind, in a home folder without anything linked. All
// of them may work without a folder.
func apartApp(t *testing.T, how string) (a *App, home string) {
	t.Helper()
	a, home = newApp(t)
	a.keep(func(c *Config) { c.Accounts = kindsOfAccount })
	mode(t, a, how)
	choose(t, a, "c", "g", "o")
	return a, home
}

// apart puts a session to work in its own folder, with a yes for its start.
func apart(t *testing.T, a *App, id, account string) (dir string) {
	t.Helper()
	dir, err := apartAt(id)
	if err != nil {
		t.Fatal(err)
	}
	folder(t, dir)
	a.works.change(id, func(w *work) {
		*w = work{Folder: dir, Account: account, Real: "m", Place: wire.Direct, Apart: true, Uses: []string{account + " m"}}
	})
	return dir
}

// What it may do is what the setting of the computer says, as in a linked folder
// without rules of its own: that is the control here.
func TestWhatASessionWithoutAFolderMayDo(t *testing.T) {
	for _, how := range []string{wire.ModeAuto, wire.ModeAsk} {
		a, home := apartApp(t, how)
		plain, never, asks, other := folder(t, home, "plain"), folder(t, home, "never"), folder(t, home, "asks"), folder(t, home, "other")
		repo := folder(t, home, "repo")
		gitIn(t, repo, "init", "-q", "-b", "x")
		for _, dir := range []string{plain, never, asks} {
			put1(t, filepath.Join(dir, "x.txt"), "x")
			let(t, a, wire.Change{Folder: dir, What: wire.Link, To: wire.Yes})
		}
		put1(t, filepath.Join(other, "x.txt"), "x")
		key := put1(t, filepath.Join(home, ".ssh", "id"), "x")
		for _, x := range kindsOfAccount {
			let(t, a, wire.Change{Folder: never, Account: x.ID, What: wire.Who, To: wire.No}, wire.Change{Folder: asks, Account: x.ID, What: wire.Who, To: wire.Asks})
		}
		before, _ := json.Marshal(a.Config().Folders)
		for _, x := range kindsOfAccount {
			own := apart(t, a, apartID, x.ID)
			a.works.change("control", func(w *work) {
				*w = work{Folder: plain, Account: x.ID, Real: "m", Place: wire.Direct, Uses: []string{x.ID + " m"}}
			})
			dirs := map[string]string{apartID: own, "control": plain}
			for _, y := range []struct {
				what      string
				act       string
				at        string // a path, or a command; OWN is the folder of the session
				auto, ask string
			}{
				{"a command", wire.Run, "./anything $(x)", wire.Yes, wire.Asks},
				{"writing in its folder", wire.Write, "OWN/x.txt", wire.Yes, wire.Yes},
				{"writing in a folder in it", wire.Write, "OWN/a/b/x.txt", wire.Yes, wire.Yes},
				{"writing outside it", wire.Write, other + "/x.txt", wire.Yes, wire.Asks},
				{"writing in the home folder", wire.Write, home + "/x.txt", wire.Yes, wire.Asks},
				{"reading in its folder", "Read", "OWN/x.txt", wire.Yes, wire.Yes},
				{"searching its folder", "Grep", "OWN", wire.Yes, wire.Yes},
				{"reading outside it", "Read", other + "/x.txt", wire.Yes, wire.No}, // that goes by read_outside, which asks
				{"searching outside it", "Grep", other, wire.Yes, wire.No},
				{"a push", wire.Run, "git -C " + slash(repo) + " push", wire.Yes, wire.Asks},
				{"a merge", wire.Run, "gh pr merge 3 -R me/shop", wire.Asks, wire.Asks},
				{"a release", wire.Run, "gh release create v1", wire.Asks, wire.Asks},
				{"the internet", wire.Net, "https://example.com/x", wire.Yes, wire.Asks},
				{"the network, for a command of Codex", "network", "", wire.Yes, wire.Asks},
				{"reading a sign-in", "Read", key, wire.No, wire.No},
				{"changing a sign-in", wire.Write, key, wire.No, wire.No},
				{"searching the home folder", "Grep", home, wire.No, wire.No},
				{"a command that names a sign-in", wire.Run, "cat " + key, wire.Yes, wire.Asks},
				{"reading what is never", "Read", never + "/x.txt", wire.No, wire.No},
				{"writing what is never", wire.Write, never + "/x.txt", wire.No, wire.No},
				{"a new file in what is never", wire.Write, never + "/new/x.txt", wire.No, wire.No},
				{"writing it by a way around", wire.Write, "OWN/../../never/x.txt", wire.No, wire.No},
				{"a command that names what is never", wire.Run, "cat " + slash(never, "x.txt"), wire.No, wire.No},
				{"one that names it from the home folder", wire.Run, "cat ~/never/x.txt", wire.No, wire.No},
				{"one that goes there", wire.Run, "cd " + slash(never) + " && ls", wire.No, wire.No},
				{"reading what asks", "Read", asks + "/x.txt", wire.No, wire.No}, // the same
				{"writing what asks", wire.Write, asks + "/x.txt", wire.Asks, wire.Asks},
				{"a command that names what asks", wire.Run, "cat " + slash(asks, "x.txt"), wire.Asks, wire.Asks},
				{"a tool of a service", "mcp__chat__send", "", wire.Asks, wire.Asks},
			} {
				for _, session := range []string{apartID, "control"} {
					at, act := strings.ReplaceAll(y.at, "OWN", dirs[session]), agent.Action{What: y.act}
					if session == "control" && strings.Contains(y.at, "OWN/../..") {
						continue // its folder is somewhere else
					}
					switch y.act {
					case wire.Run:
						act.Command = at
					case wire.Net:
						act.URL = at
					case "network", "mcp__chat__send":
					default:
						act.Paths = []string{filepath.FromSlash(at)}
						if strings.Contains(at, "..") {
							act.Paths = []string{at}
						}
					}
					want := y.auto
					if how == wire.ModeAsk {
						want = y.ask
					}
					if got := a.decide(session, act); got != want {
						t.Errorf("%s, %s, %s: %s in %s: %s, want %s (%s)", how, x.Name, session, y.what, dirs[session], got, want, a.why(session, act))
					}
				}
			}

			w, control := a.works.get(apartID), a.works.get("control")
			if a.mayPush(w) != a.mayPush(control) || a.goesOut(w) != a.goesOut(control) || a.auto(w) != a.auto(control) || a.free(w) != a.free(control) || a.hasRights(w) != a.hasRights(control) || a.whyWaits(w, true) != a.whyWaits(control, true) {
				t.Errorf("%s, %s: it has other rights than one in a folder without rules", how, x.Name)
			}
			if got, want := a.rules(w)[len(a.rules(w))-1], rights.Find(a.Config().Folders, plain); rights.Of(&got, x.ID) != rights.Of(want, x.ID) {
				t.Errorf("%s, %s: %+v, and in a folder %+v", how, x.Name, rights.Of(&got, x.ID), rights.Of(want, x.ID))
			}

			// A yes for the session counts for that kind, and for nothing else.
			if how == wire.ModeAsk {
				build, fetch := agent.Action{What: wire.Run, Command: "npm run build"}, agent.Action{What: wire.Run, Command: "git fetch"}
				if a.decide(apartID, build) != wire.Asks || len(a.kindsOf(apartID, build)) == 0 {
					t.Fatalf("%s: the test proves nothing", x.Name)
				}
				kinds := a.kindsOf(apartID, build)
				a.works.change(apartID, func(w *work) { w.Kept = []agent.Kept{{ID: "q", Kinds: kinds}} })
				if err := a.allow(apartID, "q", wire.Always); err != errNoAlways || a.decide(apartID, build) != wire.Asks {
					t.Errorf("%s: always: %v", x.Name, err)
				}
				if code, text := press(a, http.MethodPost, "/api/sessions/"+apartID+"/answer", map[string]any{"id": "q", "ok": true, "keep": wire.Always}); code != http.StatusConflict || text != errNoAlways.Error() {
					t.Errorf("%s: always in the window: %d %s", x.Name, code, text)
				}
				if q, open := a.keptAsk(apartID, "q"); !open || q.Got != nil {
					t.Errorf("%s: the question is gone", x.Name)
				}
				if err := a.allow(apartID, "q", wire.ThisSession); err != nil || a.decide(apartID, build) != wire.Yes || a.decide(apartID, fetch) != wire.Asks {
					t.Errorf("%s: for this session: %v", x.Name, err)
				}
			}
		}
		if now, _ := json.Marshal(a.Config().Folders); string(now) != string(before) {
			t.Errorf("%s: the linked folders changed: %s", how, now)
		}
	}
}

// What the window and the question before the start say of who goes on by itself is what
// really happens: also where a linked folder around these sessions says something else
// than the choice for the computer.
func TestTheWindowSaysWhoGoesOnWithoutAFolder(t *testing.T) {
	all := []string{"c", "g", "o"}
	for _, x := range []struct {
		name, mode string
		around     func(t *testing.T, a *App, home string)
		want       map[string]string
	}{
		{"go on by themselves", wire.ModeAuto, nil, map[string]string{"c": wire.Yes, "g": wire.Yes, "o": wire.Yes}},
		{"ask first", wire.ModeAsk, nil, map[string]string{"c": wire.Asks, "g": wire.Asks, "o": wire.Asks}},
		{"nobody confirmed it", "", nil, map[string]string{"c": wire.Asks, "g": wire.Asks, "o": wire.Asks}},
		{"ask first, and auto mode in the home folder", wire.ModeAsk, func(t *testing.T, a *App, home string) {
			for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
				let(t, a, wire.Change{Folder: home, Account: "c", What: what, To: wire.Yes})
			}
			let(t, a, always1(home, kinds.Auto))
		}, map[string]string{"c": wire.Yes, "g": wire.Asks, "o": wire.Asks}},
		{"go on by themselves, and the home folder asks or refuses", wire.ModeAuto, func(t *testing.T, a *App, home string) {
			let(t, a, wire.Change{Folder: home, Account: "g", What: wire.Net, To: wire.Asks}, wire.Change{Folder: home, Account: "o", What: wire.Who, To: wire.No})
		}, map[string]string{"c": wire.Yes, "g": wire.Asks, "o": wire.No}},
		{"go on by themselves, and the home folder has only the sandbox", wire.ModeAuto, func(t *testing.T, a *App, home string) {
			let(t, a, wire.Change{Folder: home, What: wire.Direct, To: wire.No})
		}, map[string]string{"c": wire.No, "g": wire.No, "o": wire.No}},
		{"only the sandbox", wire.ModeSandbox, nil, map[string]string{"c": wire.No, "g": wire.No, "o": wire.No}},
	} {
		a, home := newApp(t)
		a.keep(func(c *Config) { c.Accounts = kindsOfAccount })
		if x.mode != "" {
			mode(t, a, x.mode)
		} else {
			a.keep(func(c *Config) { c.Mode, c.Chosen = wire.ModeAuto, false })
		}
		if x.around != nil {
			if err := a.LinkFolder(home); err != nil {
				t.Fatal(err)
			}
			x.around(t, a, home)
		}
		says := func() map[string]string {
			_, text := press(a, http.MethodGet, "/app/status", nil)
			var status struct{ ApartHow map[string]string }
			if err := json.Unmarshal([]byte(text), &status); err != nil {
				t.Fatal(err)
			}
			return status.ApartHow
		}
		before := says() // a person reads it before they choose
		if !maps.Equal(before, x.want) {
			t.Errorf("%s: the window says %v, want %v", x.name, before, x.want)
		}
		if x.mode != wire.ModeSandbox {
			choose(t, a, all...)
		}
		if now := says(); !maps.Equal(now, before) {
			t.Errorf("%s: the choice changes what it says: %v", x.name, now)
		}
		for _, id := range all {
			apart(t, a, apartID, id)
			if got := a.decide(apartID, agent.Action{What: wire.Run, Command: "npm test"}); got != before[id] {
				t.Errorf("%s, %s: the window says %q, and a command gets %q", x.name, id, before[id], got)
			}
			detail, alone := a.startDetail(a.works.get(apartID), "Claude"), "nobody looks first"
			if before[id] != wire.No && strings.Contains(detail, alone) != (before[id] == wire.Yes) {
				t.Errorf("%s, %s: the question before the start says: %s", x.name, id, detail)
			}
		}
	}
}

// An account that nobody chose gets nothing, whatever else says yes. The same goes for
// each, once direct work is off.
func TestWhoWasNotChosenWorksNowhereWithoutAFolder(t *testing.T) {
	a, home := apartApp(t, wire.ModeAuto)
	own := apart(t, a, apartID, "c")
	nothing := func(when string) {
		t.Helper()
		w := a.works.get(apartID)
		if err := may(a.rules(w), w); err != errApart {
			t.Errorf("%s: %v", when, err)
		}
		for _, act := range []agent.Action{{What: wire.Run, Command: "ls"}, {What: wire.Write, Paths: []string{filepath.Join(own, "x")}}, {What: "Read", Paths: []string{filepath.Join(own, "x")}}, {What: wire.Net, URL: "https://example.com"}} {
			if got := a.decide(apartID, act); got != wire.No {
				t.Errorf("%s: %s: %s", when, act.What, got)
			}
		}
		if got := a.call(apartID, "", "read_outside", json.RawMessage(`{"path":"`+slash(home, "x")+`"}`)); got.OK || got.Text != errApart.Error() {
			t.Errorf("%s: a tool says %s", when, got.Text)
		}
		if a.mayPush(w) != wire.No || a.goesOut(w) || a.hasRights(w) || a.startable(wire.Command{Session: apartID, Folder: own, Account: w.Account, Place: wire.Direct, Apart: true}) != errApart {
			t.Errorf("%s: it may still do something", when)
		}
	}
	works := func(when string) {
		t.Helper()
		w := a.works.get(apartID)
		if err := may(a.rules(w), w); err != nil || a.decide(apartID, agent.Action{What: wire.Run, Command: "ls"}) != wire.Yes {
			t.Fatalf("%s: %v", when, err)
		}
	}
	works("chosen")
	choose(t, a, "g", "o")
	nothing("others were chosen")
	a.LinkFolder(home)
	let(t, a, wire.Change{Folder: home, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: home, Account: "c", Model: "m", What: wire.Who, To: wire.Yes}, wire.Change{Folder: home, What: wire.Direct, To: wire.Yes})
	nothing("the home folder says yes, also for this model")
	a.LinkFolder(own)
	let(t, a, wire.Change{Folder: own, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: own, Account: "c", Model: "m", What: wire.Who, To: wire.Yes})
	nothing("its own folder is linked too")
	choose(t, a)
	nothing("switched off")
	choose(t, a, "c")
	works("chosen again")
	mode(t, a, wire.ModeSandbox)
	nothing("only the sandbox")
	mode(t, a, wire.ModeAuto)
	works("directly again")
	a.works.change(apartID, func(w *work) { w.Account, w.Uses = "gone", []string{"gone m"} })
	nothing("an account that is not here")
}

// A linked folder around it has rules that count too.
func TestTheRulesAroundASessionWithoutAFolderCount(t *testing.T) {
	a, home := apartApp(t, wire.ModeAuto)
	own := apart(t, a, apartID, "c")
	ok := func() bool { w := a.works.get(apartID); return may(a.rules(w), w) == nil }
	run := func(command string) string { return a.decide(apartID, agent.Action{What: wire.Run, Command: command}) }
	for _, at := range []string{filepath.VolumeName(home) + string(filepath.Separator), home, filepath.Dir(own), own} {
		if err := a.LinkFolder(at); err != nil {
			t.Fatal(err)
		}
		rule := func(what, to, model string) {
			t.Helper()
			account := "c"
			if what == wire.Direct || what == wire.Local {
				account = ""
			}
			if err := a.Change("me", true, false, wire.Change{Folder: at, Account: account, Model: model, What: what, To: to}); err != nil {
				t.Fatal(err)
			}
		}
		if !ok() || run("ls") != wire.Yes {
			t.Fatalf("%s: linked without rules, it cannot work: %+v", at, a.rules(a.works.get(apartID)))
		}
		rule(wire.Who, wire.No, "")
		if ok() || run("ls") != wire.No {
			t.Errorf("%s: never for the account does not count", at)
		}
		rule(wire.Who, wire.Yes, "")
		rule(wire.Who, wire.No, "m")
		if ok() {
			t.Errorf("%s: never for the model does not count", at)
		}
		rule(wire.Who, wire.Yes, "m")
		rule(wire.Direct, wire.No, "")
		if ok() {
			t.Errorf("%s: only the sandbox does not count", at)
		}
		rule(wire.Direct, wire.Yes, "")
		rule(wire.Push, wire.No, "")
		if run("git push") != wire.No {
			t.Errorf("%s: never pushing does not count", at)
		}
		rule(wire.Push, wire.Yes, "")
		rule(wire.Run, wire.Asks, "")
		if run("ls") != wire.Asks {
			t.Errorf("%s: a command that asks does not count: %s", at, run("ls"))
		}
		rule(wire.Run, wire.Yes, "")
		rule(wire.Local, wire.Yes, "")
		if run("gh pr list") != wire.No || a.mayPush(a.works.get(apartID)) != wire.No || !a.staysHere(a.works.get(apartID)) {
			t.Errorf("%s: that it stays away from GitHub does not count", at)
		}
		rule(wire.Local, wire.No, "")
		if err := a.Change("me", true, false, always1(at, kinds.Any)); err != nil {
			t.Fatal(err)
		}
		if a.everything(a.works.get(apartID)) {
			t.Errorf("%s: what was approved for good there counts here", at)
		}
		if err := a.Change("me", true, false, wire.Change{Folder: at, What: wire.Link, To: wire.No}); err != nil {
			t.Fatal(err)
		}
	}
	if !ok() {
		t.Error("nothing is linked any more, and it cannot work")
	}
}

func always1(dir, kind string) wire.Change {
	return wire.Change{Folder: dir, Account: "c", What: wire.Always, Allow: kind, To: wire.Yes}
}

// A session in a linked folder goes by the same list as before, not even a copy.
func TestASessionInALinkedFolderKeepsItsRules(t *testing.T) {
	a, home := apartApp(t, wire.ModeAuto)
	dir := folder(t, home, "work")
	a.LinkFolder(home)
	a.LinkFolder(dir)
	apart(t, a, apartID, "c")
	list := a.Config().Folders
	for _, w := range []work{{Folder: dir, Account: "c", Place: wire.Direct}, {Folder: dir, Account: "o", Place: wire.Sandbox}, {}} {
		if got := a.rules(w); len(got) != 2 || &got[0] != &list[0] {
			t.Errorf("%+v goes by %+v", w, got)
		}
		want := append(a.hidden(list, w.Folder, w.Account, w.Real), a.closedIn(w.Folder)...)
		if w.Folder != "" && !slices.Equal(a.toldClosed(w), want) {
			t.Errorf("%+v hears %q is closed, want %q", w, a.toldClosed(w), want)
		}
	}
}

// Its agent hears of all that is closed on the computer, not only in its folder.
func TestASessionWithoutAFolderHearsWhatIsClosed(t *testing.T) {
	a, home := apartApp(t, wire.ModeAuto)
	apart(t, a, apartID, "c")
	never, other, keys := folder(t, home, "never"), folder(t, home, "other"), folder(t, home, ".ssh")
	a.LinkFolder(never)
	a.LinkFolder(other)
	let(t, a, wire.Change{Folder: never, Account: "c", What: wire.Who, To: wire.No}, wire.Change{Folder: other, Account: "o", What: wire.Who, To: wire.No})
	got := a.toldClosed(a.works.get(apartID))
	if !slices.Contains(got, never) || !slices.Contains(got, keys) || !slices.Contains(got, filepath.Join(a.opt.Dir, "*.*")) || slices.Contains(got, other) {
		t.Errorf("it hears of %q", got)
	}
}

// Its own skills and long answers are in two closed places. Its agent refuses by itself
// what it hears is closed, so those two files must not be part of that, and all that
// is not its own has to stay shut.
func TestASessionWithoutAFolderReadsItsOwnFiles(t *testing.T) {
	const talk, other = "0a1b2c3d-1111-4222-8333-0123456789ab", "0a1b2c3d-1111-4222-8333-0123456789ac"
	for _, how := range []string{wire.ModeAuto, wire.ModeAsk} {
		for _, account := range []string{"c", "o", "g"} {
			t.Run(how+" "+account, func(t *testing.T) {
				a, home := apartApp(t, how)
				own, theirs := filepath.Join(a.opt.Dir, "accounts", "mine"), filepath.Join(a.opt.Dir, "accounts", "theirs")
				a.keep(func(c *Config) {
					c.Accounts = append(slices.Clone(c.Accounts), agent.Account{ID: "x", Name: "Other", Kind: wire.Claude, Dir: theirs})
					for i := range c.Accounts {
						if c.Accounts[i].ID == account {
							c.Accounts[i].Dir = own
						}
					}
				})
				apart(t, a, apartID, account)
				skill := made(t, a.skillsAt(apartID, wire.Direct), "ship", "SKILL.md")
				answer := made(t, own, "projects", "x-work", talk, "tool-results", "a.txt")
				var told []string
				refuses := func(path string) bool { // as Claude Code does by itself
					for at := path; at != filepath.Dir(at); at = filepath.Dir(at) {
						if slices.ContainsFunc(told, func(c string) bool { is, _ := filepath.Match(c, at); return is }) {
							return true
						}
					}
					return false
				}
				do := func(what, path string) string {
					return a.decide(apartID, agent.Action{What: what, Conversation: talk, Paths: []string{path}})
				}
				mine := []string{skill}
				if account != "g" { // Codex keeps no such files
					mine = append(mine, answer)
				}
				byItself := []string{
					made(t, a.opt.Dir, "config.json"),
					made(t, own, ".credentials.json"),
					made(t, theirs, "projects", "x-work", talk, "tool-results", "a.txt"),
					made(t, home, ".ssh", "key"),
				}
				told = a.toldClosed(a.works.get(apartID))
				for _, p := range mine {
					if refuses(p) || do("Read", p) != wire.Yes {
						t.Errorf("it cannot read %s: by itself %v, the app says %s", p, refuses(p), do("Read", p))
					}
					if got := do(wire.Write, p); got != wire.No {
						t.Errorf("it may change %s: %s", p, got)
					}
				}
				for _, p := range byItself {
					if !refuses(p) {
						t.Errorf("its agent does not hear that this is closed: %s", p)
					}
				}
				for _, p := range append(byItself,
					made(t, a.opt.Dir, "key"),
					made(t, a.skillsAt("zzzzzzzz12345678", wire.Direct), "ship", "SKILL.md"),
					made(t, own, "projects", "x-work", talk+".jsonl"),
					made(t, own, "projects", "x-work", other, "tool-results", "a.txt"),
				) {
					if got := do("Read", p); got != wire.No {
						t.Errorf("it reads %s: %s", p, got)
					}
					if got := do(wire.Write, p); got != wire.No {
						t.Errorf("it writes %s: %s", p, got)
					}
					if got := a.decide(apartID, agent.Action{What: wire.Run, Conversation: talk, Command: "cat '" + filepath.ToSlash(p) + "'"}); how == wire.ModeAsk && got == wire.Yes {
						t.Errorf("a command reads %s", p)
					}
				}
				for _, dir := range []string{home, a.opt.Dir, own, filepath.Join(own, "projects"), filepath.Dir(a.skillsAt(apartID, wire.Direct))} {
					for _, what := range []string{"Grep", "Glob"} {
						if got := do(what, dir); got != wire.No {
							t.Errorf("%s goes through %s: %s", what, dir, got)
						}
					}
				}
			})
		}
	}
}

// The folder is the one that Workmate makes for that session, whatever a message says.
func TestTheFolderOfASessionWithoutOne(t *testing.T) {
	a, home := apartApp(t, wire.ModeAuto)
	in, elsewhere := filepath.Join(home, "workmate-sessions"), folder(t, home, "elsewhere")
	own := filepath.Join(in, "abcdefgh")
	good := wire.Command{Type: wire.User, Session: apartID, ID: "1", Folder: own, Account: "c", Place: wire.Direct, Apart: true}
	if err := a.startable(good); err != nil {
		t.Fatal(err)
	}
	a.LinkFolder(home) // so that each of these is in a linked folder
	for what, f := range map[string]func(c *wire.Command){
		"the home folder":        func(c *wire.Command) { c.Folder = home },
		"the folder of all":      func(c *wire.Command) { c.Folder = in },
		"nothing":                func(c *wire.Command) { c.Folder = "" },
		"a linked one":           func(c *wire.Command) { c.Folder = elsewhere },
		"that of another":        func(c *wire.Command) { c.Folder = filepath.Join(in, "zzzzzzzz") },
		"the whole id":           func(c *wire.Command) { c.Folder = filepath.Join(in, apartID) },
		"one in it":              func(c *wire.Command) { c.Folder = filepath.Join(own, "x") },
		"a way around":           func(c *wire.Command) { c.Folder = own + string(filepath.Separator) + "." },
		"another session":        func(c *wire.Command) { c.Session = "zzzzzzzz12345678" },
		"a short name":           func(c *wire.Command) { c.Session, c.Folder = "abc", filepath.Join(in, "abc") },
		"a name with a way out":  func(c *wire.Command) { c.Session, c.Folder = "../../ab", filepath.Join(in, "../../ab") },
		"a role":                 func(c *wire.Command) { c.Role = wire.Lead },
		"a branch":               func(c *wire.Command) { c.Branch = "x" },
		"the sandbox":            func(c *wire.Command) { c.Place = wire.Sandbox },
		"an account not chosen":  func(c *wire.Command) { c.Account = "other" },
		"a linked folder, plain": func(c *wire.Command) { c.Apart = false }, // it is not there
	} {
		c := good
		f(&c)
		if err := a.startable(c); err == nil {
			t.Errorf("%s was let through", what)
		}
		c.ID = what
		a.do(t.Context(), c)
		a.works.pending.Wait()
		if w := a.works.get(c.Session); w.Folder != "" {
			t.Errorf("%s: it has a folder now: %+v", what, w)
		}
	}
	if _, err := os.Stat(in); err == nil {
		t.Error("a message that was refused made the folder")
	}

	for name, link := range links() {
		t.Run(name, func(t *testing.T) {
			for _, at := range []string{in, own} {
				folder(t, filepath.Dir(at))
				link(t, elsewhere, at)
				if a.startable(good) == nil || a.ownFolder(good) == nil {
					t.Errorf("it starts through a link at %s", at)
				}
				if err := os.Remove(at); err != nil {
					t.Fatal(err)
				}
				if list, _ := os.ReadDir(elsewhere); len(list) > 0 {
					t.Error("something came where the link leads")
				}
			}
			os.Remove(in)
		})
	}
	put1(t, in, "x")
	if a.startable(good) == nil || a.ownFolder(good) == nil {
		t.Error("it starts in a file")
	}
	os.Remove(in)

	// Nor in a place that is closed for agents.
	for _, at := range []string{in, own} {
		folder(t, own)
		a.keep(func(c *Config) { c.Deleted = []Deleted{{Dir: at}} })
		if a.startable(good) == nil || a.ownFolder(good) == nil {
			t.Errorf("it starts in a closed place: %s", at)
		}
	}
	a.keep(func(c *Config) { c.Deleted = nil })
	os.RemoveAll(in)

	// It is made once, empty, and for the person alone.
	put1(t, filepath.Join(own, "theirs.txt"), "x")
	if err := a.ownFolder(good); err == nil {
		t.Error("a new session got a folder with something in it")
	}
	os.Remove(filepath.Join(own, "theirs.txt"))
	if err := a.ownFolder(good); err != nil { // the start was cut off just then
		t.Error(err)
	}
	os.RemoveAll(in)
	if err := a.ownFolder(good); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{in, own} {
		if st, err := os.Stat(at); err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", at, st, err)
		}
	}
	apart(t, a, "abcdefgh99999999", "c")
	if err := a.ownFolder(good); err == nil {
		t.Error("two sessions share a folder")
	}
	// A conversation that the server names changes none of that: this computer does
	// not know the session.
	named := good
	named.Agent = "0a1b2c3d-1111-4222-8333-0123456789ab"
	if err := a.ownFolder(named); err == nil || !strings.Contains(err.Error(), "another session has this folder") {
		t.Errorf("with a conversation, two sessions share a folder: %v", err)
	}
	a.works.drop("abcdefgh99999999")
	if err := a.ownFolder(named); err != nil {
		t.Error(err)
	}
	put1(t, filepath.Join(own, "theirs.txt"), "x")
	if err := a.ownFolder(named); err == nil || !strings.Contains(err.Error(), "something in the folder") {
		t.Errorf("with a conversation, a new session got a folder with something in it: %v", err)
	}
	os.RemoveAll(in)
	if err := a.ownFolder(named); err == nil || !strings.Contains(err.Error(), "not there any more") {
		t.Errorf("its folder is gone, and this computer does not know it: %v", err)
	}
	if _, err := os.Stat(own); err == nil {
		t.Error("it got a new one")
	}
	if err := a.ownFolder(good); err != nil {
		t.Fatal(err)
	}

	// Of two first messages at the same time only the one that came first gets it.
	first, second := &halting{session: apartID, folder: own, apart: true}, &halting{session: "abcdefgh99999999", folder: own, apart: true}
	for _, x := range []struct {
		list []*halting
		ok   bool
	}{{[]*halting{first, second}, true}, {[]*halting{second, first}, false}} {
		a.works.halts = x.list
		if err := a.ownFolder(good); (err == nil) != x.ok {
			t.Errorf("two at the same time, %v: %v", x.ok, err)
		}
	}
	a.works.halts = nil

	apart(t, a, apartID, "c")
	os.RemoveAll(own)
	if err := a.ownFolder(good); err == nil || !strings.Contains(err.Error(), "not there any more") {
		t.Errorf("its folder is gone: %v", err)
	}
	if _, err := os.Stat(own); err == nil {
		t.Error("it got a new one")
	}
	if got := a.notFound(); !slices.Equal(got, []string{own}) {
		t.Errorf("not found: %q", got)
	}
	a.Change("me", true, false, wire.Change{Folder: home, What: wire.Link, To: wire.No})
	if got := a.notFound(); !slices.Equal(got, []string{own}) {
		t.Errorf("not found, without a linked folder: %q", got)
	}
}

// Other sessions stay out of its folder as they do out of the copy of another one.
func TestOthersInTheFolderOfASessionWithoutOne(t *testing.T) {
	a, home := apartApp(t, wire.ModeAuto)
	own := apart(t, a, apartID, "c")
	inner := folder(t, own, "inner")
	a.LinkFolder(home)
	for _, at := range []string{own, inner} {
		if err := a.workable(at); err == nil {
			t.Errorf("a session starts in %s", at)
		}
	}
	if err := a.workable(filepath.Dir(own)); err != nil {
		t.Errorf("the folder around it: %v", err)
	}
	a.LinkFolder(inner) // a person chose that
	if err := a.workable(inner); err != nil {
		t.Errorf("one that a person linked: %v", err)
	}
	a.works.change("s", func(w *work) { *w = work{Folder: home, Account: "c", Real: "m", Place: wire.Direct} })
	if !a.others("s", home, own) || !a.others("s", home, filepath.Join(own, "x")) || a.others(apartID, own, filepath.Join(own, "x")) || a.others("s", home, filepath.Join(home, "x")) {
		t.Error("what is of another session is not known")
	}
	if text := a.showSetup(a.works.get("s")); strings.Contains(text, "abcdefgh\",") {
		t.Errorf("another session hears of it: %s", text)
	}
}

// Its tools have a linked folder nowhere, and none is taken for every folder.
func TestTheToolsOfASessionWithoutAFolder(t *testing.T) {
	a, home := apartApp(t, wire.ModeAuto)
	p := &pretend{}
	a.opt.Client = &http.Client{Transport: p}
	apart(t, a, apartID, "c")
	a.LinkFolder(home)
	inputs := map[string]string{
		"propose_note":    `{"kind":"memory","name":"x","about":"x","text":"x","reason":"x"}`,
		"propose_setup":   `{"reason":"x","changes":[{"what":"net","to":"no"}]}`,
		"shared_files":    `{"do":"list"}`,
		"start_session":   `{"task":"x","title":"x"}`,
		"message_session": `{"session":"x","text":"x"}`,
	}
	before := len(a.History(100))
	all := slices.Concat(tools, roleTools(wire.Coordinator), roleTools(wire.Lead), []agent.Tool{{Name: "something_new"}})
	for _, tool := range all {
		if slices.Contains(apartTools, tool.Name) {
			continue
		}
		got := a.call(apartID, "", tool.Name, json.RawMessage(cmp.Or(inputs[tool.Name], "{}")))
		if got.OK || !strings.Contains(got.Text, "no linked folder") && !strings.Contains(got.Text, "no repository of its own") {
			t.Errorf("%s: %+v", tool.Name, got)
		}
	}
	p.mu.Lock()
	if len(p.asked) > 0 {
		t.Errorf("the server was asked for %q", p.asked)
	}
	p.mu.Unlock()
	if len(a.History(100)) != before {
		t.Error("the setup changed")
	}
	a.call(apartID, "", "read_note", json.RawMessage(`{"kind":"skill","name":"x"}`))
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.Equal(p.folder, []string{"abcdefgh"}) { // only what counts everywhere is for a name like that
		t.Errorf("notes were asked for %q", p.folder)
	}
	if got := a.call(apartID, "", "show_setup", nil); !got.OK || strings.Contains(got.Text, "thisSession") || strings.Contains(got.Text, apartDir) || !strings.Contains(got.Text, "no linked folder") {
		t.Errorf("show_setup: %s", got.Text)
	}
}

// Deleting takes an empty folder away and leaves one with work. Git around it is not
// its own.
func TestDeletingASessionWithoutAFolder(t *testing.T) {
	a, home := apartApp(t, wire.ModeAuto)
	gitIn(t, home, "init", "-q", "-b", "main")
	gitIn(t, home, "commit", "-q", "--allow-empty", "-m", "x")
	gitIn(t, home, "branch", "workmate/abcdefgh")
	exclude, _ := os.ReadFile(filepath.Join(home, ".git", "info", "exclude"))
	a.LinkFolder(home)
	own := apart(t, a, apartID, "c")
	if at, err := a.place(t.Context(), wire.Command{Session: apartID, Folder: own, Account: "c", Place: wire.Direct, Apart: true}); err != nil || at != own {
		t.Errorf("it works in %s: %v", at, err)
	}
	forget := func() {
		a.forget(t.Context(), wire.Command{Type: wire.Forget, Session: apartID, ID: "f"})
		a.works.pending.Wait()
		if w := a.works.get(apartID); w.Folder != "" {
			t.Errorf("it is still known: %+v", w)
		}
	}
	added := put1(t, filepath.Join(own, ".workmate", "abcdefgh"+sharedExt, "one", "x.txt"), "x")
	a.works.change(apartID, func(w *work) { w.Added = []string{"one"} })
	forget()
	if _, err := os.Stat(own); err == nil {
		t.Errorf("an empty folder stays, or what was added: %s", added)
	}
	apart(t, a, apartID, "c")
	mine := put1(t, filepath.Join(own, "mine.txt"), "x")
	forget()
	if _, err := os.Stat(filepath.FromSlash(mine)); err != nil {
		t.Errorf("work is gone: %v", err)
	}
	// It can make a git of its own there. It goes on in the folder, and gets no copy of it.
	own = apart(t, a, apartID, "c")
	gitIn(t, own, "init", "-q", "-b", "main")
	gitIn(t, own, "commit", "-q", "--allow-empty", "-m", "x")
	if at, err := a.place(t.Context(), wire.Command{Session: apartID, Folder: own, Account: "c", Place: wire.Direct, Apart: true}); err != nil || at != own {
		t.Errorf("with git in it, it works in %s: %v", at, err)
	}
	if now, _ := os.ReadFile(filepath.Join(home, ".git", "info", "exclude")); string(now) != string(exclude) || !strings.Contains(gitIn(t, home, "branch"), "workmate/abcdefgh") {
		t.Error("the git around it was changed")
	}
}

// tellsLeft is a server that keeps what it is told about folders that stay.
type tellsLeft struct {
	pretend
	left chan []string
}

func (h *tellsLeft) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/api/app/left" {
		list := []string{}
		json.NewDecoder(r.Body).Decode(&list)
		h.left <- list
	}
	return h.pretend.RoundTrip(r)
}

// Where the folder of a deleted session stays, the person hears that, and no more than
// that: not of the folders of sessions that are there, nor of what is not from Workmate.
func TestAPersonHearsWhichFoldersStay(t *testing.T) {
	a, home := apartApp(t, wire.ModeAuto)
	h := &tellsLeft{left: make(chan []string, 10)}
	a.opt.Client = &http.Client{Transport: h}
	a.setLink(Linked)
	told := func(what string, want ...string) {
		t.Helper()
		select {
		case got := <-h.left:
			if !slices.Equal(got, want) {
				t.Errorf("%s: it tells %q, want %q", what, got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: nothing was told", what)
		}
	}
	a.tellMissing(t.Context(), false)
	told("at first")
	forget := func(id string) {
		a.forget(t.Context(), wire.Command{Type: wire.Forget, Session: id, ID: "f"})
		a.works.pending.Wait()
	}
	in := filepath.Join(home, "workmate-sessions")
	const full, empty, there = "aaaaaaaa1111", "bbbbbbbb2222", "cccccccc3333"
	for _, id := range []string{full, empty, there} {
		apart(t, a, id, "c")
	}
	mine := put1(t, filepath.Join(in, "aaaaaaaa", "mine.txt"), "x")
	put1(t, filepath.Join(in, "cccccccc", "x.txt"), "x")
	put1(t, filepath.Join(in, "of the person", "x.txt"), "x")
	put1(t, filepath.Join(in, "somefile"), "x")
	folder(t, in, "eeeeeeee") // of a start that was cut off
	// Linking looks at these folders beside this test, so what is in use has to be so
	// before there is something in it.
	a.LinkFolder(folder(t, in, "dddddddd"))
	linked := put1(t, filepath.Join(in, "dddddddd", "x.txt"), "x")
	a.works.mu.Lock()
	a.works.halts = []*halting{{session: "ffffffff4444", folder: filepath.Join(in, "ffffffff"), apart: true, cancel: func() {}}}
	a.works.mu.Unlock()
	put1(t, filepath.Join(in, "ffffffff", "x.txt"), "x")

	forget(empty)
	if got := a.leftOwn(); len(got) > 0 {
		t.Errorf("before anything stays: %q", got)
	}
	forget(full)
	told("one stays", filepath.Join(in, "aaaaaaaa"))
	if _, err := os.Stat(filepath.FromSlash(mine)); err != nil {
		t.Errorf("work is gone: %v", err)
	}
	a.tellMissing(t.Context(), false)
	os.RemoveAll(filepath.Join(in, "aaaaaaaa"))
	a.tellMissing(t.Context(), false)
	told("a person cleared it away")
	if _, err := os.Stat(filepath.FromSlash(linked)); err != nil {
		t.Error(err)
	}
}

// ---- With an agent that works ----

// apartLive is that with a stand-in for the agent, and without a port.
func apartLive(t *testing.T, how string) (m *memoryTest, home string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	host := &agent.Host{Claude: self, Env: []string{actsAsAgent + "=1"}}
	m = &memoryTest{t: t}
	m.App, err = Open(Options{Dir: filepath.Join(home, ownDir), Client: &http.Client{Transport: &pretend{}}, Agent: host, Memory: func() (memory.Room, error) { return memory.Room{Free: 64 << 30, Total: 64 << 30}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.Accounts = []agent.Account{kindsOfAccount[0], {ID: "d", Name: "Second", Kind: wire.Claude}}
	t.Cleanup(func() {
		m.works.pending.Wait()
		host.Close()
		m.repos.pending.Wait()
		m.until("all agents are gone", func() bool { return host.Busy()+host.Idle() == 0 && len(host.Memory()) == 0 })
		m.outbox.file.Close()
	})
	mode(t, m.App, how)
	choose(t, m.App, "c", "d")
	return m, home
}

func (m *memoryTest) sayApart(id, account, text string, f ...func(*wire.Command)) {
	m.t.Helper()
	at, err := apartAt(id)
	if err != nil {
		m.t.Fatal(err)
	}
	c := wire.Command{Type: wire.User, Session: id, ID: store.NewID(), Folder: at, Account: account, Place: wire.Direct, Text: text, Apart: true}
	for _, f := range f {
		f(&c)
	}
	m.do(m.t.Context(), c)
}

func (m *memoryTest) count(session, kind string) (n int, last string) {
	for _, ev := range m.events(session) {
		if ev.Kind == kind {
			n, last = n+1, ev.Text
		}
	}
	return n, last
}

// Whatever takes it away stops who is at work at once, in the middle of a turn, and
// nobody else. The same session goes on once it may again.
func TestTakingItAwayStopsASessionWithoutAFolder(t *testing.T) {
	m, home := apartLive(t, wire.ModeAuto)
	dir := folder(t, home, "work")
	m.LinkFolder(dir)
	const first, second = "aaaaaaaa1111", "bbbbbbbb2222"
	stops := 0
	for _, x := range []struct {
		what      string
		away, now func()
		all       bool // the other one stops too
	}{
		{"its account is taken out", func() { choose(t, m.App, "d") }, func() { choose(t, m.App, "c", "d") }, false},
		{"switched off", func() { choose(t, m.App) }, func() { choose(t, m.App, "c", "d") }, true},
		{"only the sandbox", func() { mode(t, m.App, wire.ModeSandbox) }, func() { mode(t, m.App, wire.ModeAuto) }, true},
		{"the home folder is linked, with never", func() {
			m.LinkFolder(home)
			let(t, m.App, wire.Change{Folder: home, Account: "c", What: wire.Who, To: wire.No})
		}, func() {
			let(t, m.App, wire.Change{Folder: home, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: home, What: wire.Link, To: wire.No})
		}, false},
		{"an older setup is put back", func() {
			tick()
			let(t, m.App, wire.Change{Folder: dir, Account: "d", What: wire.Net, To: wire.Asks})
			at := m.History(1)[0]
			for _, h := range m.History(100) {
				if len(h.Apart) == 0 {
					at = h
				}
			}
			if err := m.Restore(at.At); err != nil {
				t.Fatal(err)
			}
		}, func() { mode(t, m.App, wire.ModeAuto); m.LinkFolder(dir); choose(t, m.App, "c", "d") }, true},
	} {
		m.sayApart(first, "c", "think")
		m.sayApart(second, "d", "think")
		m.until(x.what+": both are at work", func() bool {
			return m.opt.Agent.Working(first) && m.opt.Agent.Working(second) && len(m.preparing()) == 0
		})
		if t.Failed() {
			t.Fatal(m.events(first))
		}
		x.away()
		if got := m.decide(first, agent.Action{What: wire.Run, Command: "ls"}); got != wire.No {
			t.Errorf("%s: at once it still may: %s", x.what, got)
		}
		stops++
		m.until(x.what+": it stopped", func() bool { n, _ := m.count(first, wire.Stopped); return n == stops && !m.opt.Agent.Working(first) })
		if _, why := m.count(first, wire.Stopped); why != errApart.Error() {
			t.Errorf("%s: it says %s", x.what, why)
		}
		if !x.all && !m.opt.Agent.Working(second) {
			t.Errorf("%s: the other one stopped too", x.what)
		}
		m.sayApart(first, "c", "hello") // and a next message is refused
		stops++
		m.until(x.what+": a message is refused", func() bool { n, _ := m.count(first, wire.Stopped); return n == stops })
		x.now()
		ended, _ := m.count(first, wire.Done)
		m.sayApart(first, "c", "hello")
		m.until(x.what+": it goes on", func() bool { n, _ := m.count(first, wire.Done); return n == ended+1 })
		m.opt.Agent.Stop(second)
		m.until(x.what+": the other one ends", func() bool { return !m.opt.Agent.Working(second) })
	}
	if _, err := os.Stat(filepath.Join(home, "workmate-sessions", "aaaaaaaa")); err != nil {
		t.Error(err)
	}
}

// A session does not change between with and without a linked folder.
func TestASessionStaysWithOrWithoutAFolder(t *testing.T) {
	m, home := apartLive(t, wire.ModeAuto)
	const id = "aaaaaaaa1111"
	m.sayApart(id, "c", "hello")
	m.until("it answers", func() bool { return m.has(id, wire.Done) })
	own := m.works.get(id)
	if !own.Apart || own.Folder != filepath.Join(home, "workmate-sessions", "aaaaaaaa") || own.Dir != "" {
		t.Fatalf("it works as %+v", own)
	}
	m.LinkFolder(home)
	m.LinkFolder(own.Folder)
	m.sayApart(id, "c", "hello", func(c *wire.Command) { c.Apart = false })
	m.until("without the mark it is refused", func() bool { return m.has(id, wire.Stopped) || m.count1(id, wire.Done) > 1 })
	if !m.has(id, wire.Stopped) || !m.works.get(id).Apart {
		t.Error("it became a session in a linked folder")
	}

	linked := folder(t, home, "workmate-sessions", "cccccccc")
	const other = "cccccccc3333"
	m.LinkFolder(linked)
	m.sayApart(other, "c", "hello", func(c *wire.Command) { c.Apart = false })
	m.until("one in a linked folder answers", func() bool { return m.has(other, wire.Done) })
	m.sayApart(other, "c", "hello")
	m.until("with the mark it is refused", func() bool { return m.has(other, wire.Stopped) || m.count1(other, wire.Done) > 1 })
	if !m.has(other, wire.Stopped) || m.works.get(other).Apart {
		t.Error("it left its linked folder")
	}
}

func (m *memoryTest) count1(session, kind string) int { n, _ := m.count(session, kind); return n }

// Between the message and the start of the agent it can wait long, here for a person.
// What is in the place of its folder by then does not count as its own.
func TestTheFolderIsLookedAtOnceMoreBeforeTheStart(t *testing.T) {
	for name, link := range links() {
		t.Run(name, func(t *testing.T) {
			m, home := apartLive(t, wire.ModeAsk)
			const id = "aaaaaaaa1111"
			c := wire.Command{Type: wire.User, Session: id, ID: "1", Account: "c", Place: wire.Direct, Text: "hello", Apart: true}
			c.Folder, _ = apartAt(id)
			elsewhere := folder(t, home, "elsewhere")
			m.do(t.Context(), c)
			ask := ""
			m.until("it asks", func() bool {
				m.mu.Lock()
				defer m.mu.Unlock()
				for q := range m.asks {
					ask = q
				}
				return ask != ""
			})
			if at, err := m.place(t.Context(), c); err != nil || at != c.Folder {
				t.Errorf("it works in %s: %v", at, err)
			}
			if err := os.Remove(c.Folder); err != nil {
				t.Fatal(err)
			}
			if _, err := m.place(t.Context(), c); err == nil {
				t.Error("files would come in a folder that is gone")
			}
			link(t, elsewhere, c.Folder)
			if _, err := m.place(t.Context(), c); err == nil {
				t.Error("files would come where the link leads")
			}
			m.answered(id, ask, true, true)
			m.until("it does not start", func() bool { return m.has(id, wire.Stopped) || m.has(id, wire.Done) })
			if m.has(id, wire.Done) || m.opt.Agent.Working(id) {
				t.Error("it started where the link leads")
			}
			if list, _ := os.ReadDir(elsewhere); len(list) > 0 {
				t.Error("something came where the link leads")
			}
			os.Remove(c.Folder)
		})
	}
}

// swaps is a server that does something once a file was fetched and written.
type swaps struct {
	pretend
	do func()
}

type closing1 struct {
	io.Reader
	do func()
}

func (c closing1) Close() error { c.do(); return nil }

func (s *swaps) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := s.pretend.RoundTrip(r)
	if err == nil && strings.Contains(r.URL.Path, "/files/") {
		resp.Body = closing1{resp.Body, sync.OnceFunc(s.do)}
	}
	return resp, err
}

// Getting the files of a message takes a while too, and that is the last wait.
func TestTheFolderIsLookedAtOnceMoreAfterTheFiles(t *testing.T) {
	for name, link := range links() {
		t.Run(name, func(t *testing.T) {
			m, home := apartLive(t, wire.ModeAuto)
			const id = "aaaaaaaa1111"
			own, _ := apartAt(id)
			elsewhere, did := filepath.Join(home, "elsewhere"), false
			s := &swaps{do: func() {}}
			if name != "symbolic link" || runtime.GOOS != "windows" { // that skips, which only the test itself may
				s.do = func() {
					if err := os.Rename(own, elsewhere); err != nil {
						t.Error(err)
						return
					}
					link(t, elsewhere, own)
					did = true
				}
			}
			m.opt.Client = &http.Client{Transport: s}
			m.sayApart(id, "c", "hello", func(c *wire.Command) { c.Files = []wire.File{{ID: "f1", Name: "x.txt", Size: 2}} })
			m.until("it ends", func() bool { return m.has(id, wire.Stopped) || m.has(id, wire.Done) })
			if !did {
				t.Skip("no link was made")
			}
			if _, why := m.count(id, wire.Stopped); m.has(id, wire.Done) || !strings.Contains(why, "is a link") {
				t.Errorf("it started where the link leads: %q", why)
			}
			os.Remove(own)
		})
	}
}

// Under Ask first it asks before it starts, as elsewhere, and says what it is about.
// While it waits, the switch still counts.
func TestASessionWithoutAFolderAsksFirst(t *testing.T) {
	m, home := apartLive(t, wire.ModeAsk)
	const id = "aaaaaaaa1111"
	open := func() (ask wire.Event) {
		m.until("it asks", func() bool {
			ask = wire.Event{}
			m.mu.Lock()
			defer m.mu.Unlock()
			for _, ev := range m.events(id) {
				if _, is := m.asks[ev.ID]; ev.Kind == wire.Ask && is {
					ask = ev
				}
			}
			return ask.ID != ""
		})
		return ask
	}
	m.sayApart(id, "c", "hello")
	ask := open()
	if ask.Tool != "Start" || !strings.Contains(ask.Detail, "without a linked folder") || !strings.Contains(ask.Detail, "rest of the computer") || ask.Why != whyFirst {
		t.Errorf("it asks %+v", ask)
	}
	choose(t, m.App) // the yes comes too late
	m.answered(id, ask.ID, true, true)
	m.until("it does not start", func() bool { return m.has(id, wire.Stopped) || m.has(id, wire.Done) })
	if m.has(id, wire.Done) || m.opt.Agent.Working(id) {
		t.Error("it started after it was switched off")
	}
	choose(t, m.App, "c")
	m.LinkFolder(home)
	m.sayApart(id, "c", "hello")
	if m.count1(id, wire.Done) == 0 {
		m.until("it goes on", func() bool {
			m.mu.Lock()
			for q := range m.asks {
				defer m.answered(id, q, true, true)
			}
			m.mu.Unlock()
			return m.has(id, wire.Done)
		})
	}
	// At work it does not keep the home folder linked: it has nothing to lose there.
	m.sayApart(id, "c", "think")
	m.until("it is at work", func() bool { return m.opt.Agent.Working(id) && len(m.preparing()) == 0 })
	if err := m.Change("me", true, false, wire.Change{Folder: home, What: wire.Link, To: wire.No}); err != nil {
		t.Error(err)
	}
}

// It has no tool to merge, and nothing merges for it: also not what was approved before,
// or what a file with the work of sessions says.
func TestASessionWithoutAFolderMergesNothing(t *testing.T) {
	for _, approved := range []bool{false, true} {
		d := newDock(t)
		mode(t, d.a, wire.ModeAuto)
		choose(t, d.a, "o")
		d.begin("s", greenAsk)
		own, err := apartAt("s2345678")
		if err != nil {
			t.Fatal(err)
		}
		waits := d.a.works.get("s").Lands
		waits[0].Approved = approved
		d.a.works.change("s", func(w *work) {
			*w = work{Folder: own, Account: "o", Place: wire.Direct, Apart: true, Lands: waits}
		})
		if free, land, _, err := d.a.mergesIn("s", d.dir, "", "me/shop"); err == nil || free || len(land) > 0 {
			t.Errorf("it may merge: %v %q %v", free, land, err)
		}
		if _, _, _, err := d.a.mergesIn("other", d.dir, "s", "me/shop"); err == nil {
			t.Error("another one may merge for it")
		}
		if free, _, _, err := d.a.mergesIn("other", d.dir, "", "me/shop"); err != nil || !free {
			t.Fatalf("one in a linked folder may not, so this proves nothing: %v", err)
		}
		if text, ok := d.use("s", greenAsk); ok {
			t.Errorf("the tool answers %s", text)
		}
		d.green(7)
		d.later(0)
		d.later(time.Minute)
		d.is("s", wire.LandEnded, "without a linked folder")
	}
}

// A text that is only written is no command here either, but only where it may write.
func TestWhatASessionWithoutAFolderOnlyWrites(t *testing.T) {
	a, home := apartApp(t, wire.ModeAuto)
	never, asks := folder(t, home, "never"), folder(t, home, "asks")
	a.LinkFolder(never)
	a.LinkFolder(asks)
	if err := a.Change("me", true, false, wire.Change{Folder: never, Account: "c", What: wire.Who, To: wire.No}, wire.Change{Folder: asks, Account: "c", What: wire.Write, To: wire.Asks}); err != nil {
		t.Fatal(err)
	}
	own := apart(t, a, apartID, "c")
	is := func(when, want string, act agent.Action, whole bool) {
		t.Helper()
		if got := a.decide(apartID, act); got != want {
			t.Errorf("%s: %s, want %s: %s", when, got, want, act.Command)
		}
		if got := a.unwritten(apartID, a.works.get(apartID), act); (got.Command == act.Command) != whole {
			t.Errorf("%s: judged by %s", when, got.Command)
		}
	}
	for _, power := range []bool{false, true} {
		write := func(path string) agent.Action {
			c := "cat > '" + path + "' <<'EOF'\ngh pr merge 3\nEOF"
			if power {
				c = "Set-Content -Path '" + path + "' -Value @'\ngh pr merge 3\n'@"
			}
			return agent.Action{What: wire.Run, Command: c, Power: power, Now: own}
		}
		is("in its folder", wire.Yes, write("merge.sh"), false)
		is("in a folder that asks", wire.Asks, write(slash(asks, "merge.sh")), true)
		is("in a folder on never", wire.No, write(slash(never, "merge.sh")), true)
		mode(t, a, wire.ModeAsk)
		is("with Ask first", wire.Asks, write("merge.sh"), true)
		mode(t, a, wire.ModeAuto)
		choose(t, a, "g")
		is("others were chosen", wire.No, write("merge.sh"), true)
		choose(t, a, "c", "g", "o")
	}
}
