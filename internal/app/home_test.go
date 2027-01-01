package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// noNetwork is a network that nobody may use.
func noNetwork(t *testing.T) *http.Client {
	return &http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
		t.Errorf("it asks the network: %s %s", r.Method, r.URL)
		return nil, errors.New("no network")
	})}
}

// aloneIn opens an app in a folder, with a home folder and no programs of its own.
func aloneIn(t *testing.T, dir string, opt Options) *App {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", t.TempDir()) // so that no real agent is updated
	opt.Dir, opt.Version, opt.Agent = dir, "test", &agent.Host{}
	if opt.Client == nil {
		opt.Client = noNetwork(t)
	}
	a, err := Open(opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.repos.pending.Wait(); a.closeHome(); a.outbox.file.Close() })
	return a
}

// goes runs an app until stop, or until the end of the test.
func goes(t *testing.T, a *App) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	stop = func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

func settingsIn(t *testing.T, dir string) (x map[string]any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err == nil {
		err = json.Unmarshal(b, &x)
	}
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// inWindow does what the page in the window does.
func inWindow(a *App, method, path string, body any, out any) (int, string) {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, strings.NewReader(string(b)))
	r.Header.Set("X-Workmate", "1")
	w := httptest.NewRecorder()
	a.Window(Desktop{LoginURL: func() string { return "" }}).ServeHTTP(w, r)
	if out != nil {
		json.Unmarshal(w.Body.Bytes(), out)
	}
	return w.Code, w.Body.String()
}

// talksHere makes a session in the server inside the app, and gives its number.
func talksHere(t *testing.T, a *App) string {
	t.Helper()
	dir := folder(t, t.TempDir(), "work")
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	var me, made struct{ ID string }
	inWindow(a, "GET", "/api/me", nil, &me)
	eventually(t, "a session begins", func() bool {
		code, _ := inWindow(a, "POST", "/api/sessions", map[string]any{"computer": me.ID, "folder": a.Config().Folders[0].Path, "account": "default", "text": "hello"}, &made)
		return code == 200
	})
	return made.ID
}

// untilState is a page that leaves once it has a whole state. What it reads goes on without
// an end, and the state of now comes first.
type untilState struct {
	*httptest.ResponseRecorder
	leave func()
}

func (p *untilState) Write(b []byte) (int, error) {
	n, err := p.ResponseRecorder.Write(b)
	if _, state, ok := strings.Cut(p.Body.String(), "event: state\n"); ok && strings.Contains(state, "\n\n") {
		p.leave()
	}
	return n, err
}

// live gives the sessions and the desktops as a page in the window sees them.
func live(t *testing.T, a *App) ([]wire.Session, map[string]wire.Desktop) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second) // only for when no state comes
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, "GET", "/api/live", nil)
	r.Header.Set("X-Workmate", "1")
	page := &untilState{ResponseRecorder: httptest.NewRecorder(), leave: cancel}
	a.Window(Desktop{LoginURL: func() string { return "" }}).ServeHTTP(page, r)
	var got struct {
		Sessions []wire.Session
		Desktops map[string]wire.Desktop
	}
	_, list, _ := strings.Cut(page.Body.String(), "event: state\ndata: ")
	list, _, _ = strings.Cut(list, "\n")
	json.Unmarshal([]byte(list), &got)
	return got.Sessions, got.Desktops
}

const oldSettings = `{"server":"box","name":"pc","key":"a-made-up-key","accounts":[{"id":"default","name":"Claude","kind":"claude","dir":""}],"folders":null,"asking":true,"mode":"ask","chosen":true,"direct":true,"cut":7}`

func TestWhereTheWorkIsAtAStart(t *testing.T) {
	home := func(name string) string { return strings.Replace(oldSettings, "{", `{"home":"`+name+`",`, 1) }
	for _, x := range []struct {
		what, config string
		data, ask    bool
		want         string
	}{
		{"a new computer", "", false, true, HomeAsk},
		{"a new computer, and a program that cannot ask", "", false, false, HomeServer},
		{"the settings are lost, but the work is there", "", true, true, HomeHere},
		{"settings from before this", oldSettings, false, true, HomeServer},
		{"settings from before this, without a question", oldSettings, false, false, HomeServer},
		{"an older version dropped the choice", oldSettings, true, false, HomeHere},
		{"with a server, and a folder that stayed", home(HomeServer), true, true, HomeServer},
		{"here", home(HomeHere), false, false, HomeHere},
		{"nobody chose yet", home(HomeAsk), false, true, HomeAsk},
		{"nobody chose yet, and it cannot ask", home(HomeAsk), false, false, HomeServer},
		{"a choice of a newer version", home("elsewhere"), false, true, HomeServer},
	} {
		dir := t.TempDir()
		if x.data {
			folder(t, dir, "server", "sessions")
		}
		if x.config != "" {
			os.WriteFile(filepath.Join(dir, "config.json"), []byte(x.config), 0o600)
		}
		for _, when := range []string{"at first", "again"} {
			a := aloneIn(t, dir, Options{Ask: x.ask})
			if got := a.Config().Home; got != x.want {
				t.Errorf("%s, %s: %q, want %q", x.what, when, got, x.want)
			}
			if got := settingsIn(t, dir)["home"]; got != x.want {
				t.Errorf("%s, %s: on disk %q", x.what, when, got)
			}
		}
	}
}

// diskAway makes a link to a folder that is not there, as after a disk was taken out.
func diskAway(t *testing.T, link string) (back func()) {
	t.Helper()
	there := filepath.Join(t.TempDir(), "disk", "kept")
	if os.MkdirAll(there, 0o700) != nil || os.Symlink(there, link) != nil {
		if runtime.GOOS != "windows" || exec.Command("cmd", "/c", "mklink", "/J", link, there).Run() != nil {
			t.Skip("no links here")
		}
	}
	os.RemoveAll(filepath.Dir(there))
	return func() { os.MkdirAll(there, 0o700) }
}

// If nobody can tell whether there is work here, nothing else is chosen, and the window
// says what is wrong. Else the work is out of sight for good.
func TestTheDataIsOnADiskThatIsAway(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(oldSettings), 0o600) // an older version dropped the choice
	back := diskAway(t, filepath.Join(dir, "server"))
	a := aloneIn(t, dir, Options{Ask: true})
	if got := a.Config().Home; got != HomeHere {
		t.Fatalf("it is %q", got)
	}
	goes(t, a)
	want := "Workmate cannot read what it keeps on this computer (server). Nothing was changed. Settings says where it is."
	eventually(t, "it says what is wrong", func() bool { p := a.LinkProblem(); return p != nil && p.Text == want })
	if a.Config().Home != HomeHere {
		t.Error("it chose something else")
	}
	back()
	eventually(t, "it goes on once the disk is back", func() bool { return a.LinkState() == Linked })
}

func TestAnEmptyFolderIsNoWork(t *testing.T) {
	for what, make := range map[string]func(path string) error{
		"an empty folder": func(path string) error { return os.Mkdir(path, 0o700) },
		"a file":          func(path string) error { return os.WriteFile(path, []byte("x"), 0o600) },
	} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "config.json"), []byte(oldSettings), 0o600)
		if err := make(filepath.Join(dir, "server")); err != nil {
			t.Fatal(err)
		}
		if got := aloneIn(t, dir, Options{Ask: true}).Config().Home; got != HomeServer {
			t.Errorf("%s: %q", what, got)
		}
	}
}

// A computer with a server started before there was a choice to save, also with a full
// disk. So it still does.
func TestTheChoiceCannotBeSaved(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	os.WriteFile(config, []byte(oldSettings), 0o600)
	for _, name := range []string{"outbox.jsonl", "workmate.log"} {
		os.WriteFile(filepath.Join(dir, name), nil, 0o600)
	}
	shut, mode := dir, os.FileMode(0o500)
	if runtime.GOOS == "windows" {
		shut, mode = config, 0o400
	}
	os.Chmod(shut, mode)
	defer os.Chmod(shut, 0o700)
	if store.WriteFile(config, []byte(oldSettings)) == nil {
		t.Skip("this user can write everywhere")
	}
	a := aloneIn(t, dir, Options{Ask: true})
	if a.Config().Home != HomeServer || a.Config().Server != "box" {
		t.Errorf("it is %q with %q", a.Config().Home, a.Config().Server)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "workmate.log")); strings.Count(string(b), "the settings could not be saved") != 1 {
		t.Errorf("the log says %q", b)
	}
}

// Nothing changes for a computer that uses a server: the same requests to the same
// place, and one word more in its settings.
func TestAComputerWithAServerNoticesNothing(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(oldSettings), 0o600)
	was := settingsIn(t, dir)
	var mu sync.Mutex
	var asked []string
	client := &http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		if r.URL.Path == "/api/me" || r.URL.Path == "/api/app/link" {
			asked = append(asked, r.Method+" "+r.URL.Path)
		}
		mu.Unlock()
		if r.URL.Host != "box" || r.Header.Get("Authorization") != "Bearer a-made-up-key" || r.Header.Get("X-Workmate-Name") != "pc" {
			t.Errorf("%s %s with %v", r.Method, r.URL, r.Header)
		}
		w := httptest.NewRecorder()
		io.WriteString(w, `{}`)
		resp := w.Result()
		if r.URL.Path == "/api/app/link" {
			body, in := io.Pipe()
			context.AfterFunc(r.Context(), func() { in.CloseWithError(r.Context().Err()) })
			resp.Body = body
		}
		return resp, nil
	})}
	a := aloneIn(t, dir, Options{Client: client, Ask: true})
	if a.client() != client {
		t.Error("it has another client")
	}
	stop := goes(t, a)
	eventually(t, "it is linked", func() bool { return a.LinkState() == Linked })
	if got := pageHas(a); got["server"] != "box" || got["home"] != HomeServer || got["again"] != false || got["data"] != nil || got["lacks"] != nil {
		t.Errorf("the page has %v", got)
	}
	for _, to := range []string{HomeAsk, HomeHere} {
		if code, _ := inWindow(a, "POST", "/app/home", map[string]string{"home": to}, nil); code != 400 || a.Config().Home != HomeServer {
			t.Errorf("to %s gives %d, and it is %s", to, code, a.Config().Home)
		}
	}
	if code, _ := inWindow(a, "GET", "/api/me", nil, nil); code != 200 {
		t.Errorf("the page gets %d", code)
	}
	stop()
	mu.Lock()
	if want := []string{"GET /api/me", "GET /api/app/link", "GET /api/me"}; !slices.Equal(asked, want) {
		t.Errorf("it asked %q", asked)
	}
	mu.Unlock()
	now := settingsIn(t, dir)
	if now["home"] != HomeServer {
		t.Errorf("home is %v", now["home"])
	}
	if delete(now, "home"); !reflect.DeepEqual(was, now) {
		t.Errorf("the settings are %v, were %v", now, was)
	}
	if _, err := os.Lstat(a.dataDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("there is a folder for a server here: %v", err)
	}
}

// pageHas is what the page gets to know of the app.
func pageHas(a *App) (x map[string]any) { inWindow(a, "GET", "/app/status", nil, &x); return x }

// Nobody can choose something with a program that does not ask: a new computer is then as
// it was before there was a choice.
func TestAProgramThatDoesNotAsk(t *testing.T) {
	a := aloneIn(t, t.TempDir(), Options{})
	if got := pageHas(a); got["home"] != HomeServer || got["again"] != false || got["server"] != "workmate" || got["data"] != nil || got["lacks"] != nil {
		t.Errorf("the page has %v", got)
	}
	unknown, _ := inWindow(a, "POST", "/app/no-such-thing", map[string]string{}, nil)
	for path, body := range map[string]map[string]string{"/app/home": {"home": HomeHere}, "/app/install": {"program": "claude"}} {
		if code, _ := inWindow(a, "POST", path, body, nil); code != unknown || code < 400 {
			t.Errorf("%s gives %d, and what does not exist %d", path, code, unknown)
		}
	}
	if a.Config().Home != HomeServer {
		t.Errorf("it is %s", a.Config().Home)
	}
}

// The first start through the window, from the question to a server and back.
func TestTheFirstStart(t *testing.T) {
	a := aloneIn(t, t.TempDir(), Options{Ask: true})
	is := func(when, home string, again bool) map[string]any {
		t.Helper()
		got := pageHas(a)
		if got["home"] != home || got["again"] != again || got["login"] != false {
			t.Errorf("%s: the page has home %v, again %v, login %v", when, got["home"], got["again"], got["login"])
		}
		if here := home == HomeHere; (got["data"] != nil) != here || (got["lacks"] != nil) != here {
			t.Errorf("%s: the page has %v and %v", when, got["data"], got["lacks"])
		}
		return got
	}
	press := func(home, name string, want int) string {
		t.Helper()
		code, why := inWindow(a, "POST", "/app/home", map[string]string{"home": home, "name": name}, nil)
		if code != want {
			t.Fatalf("%s %q gives %d: %s", home, name, code, why)
		}
		return why
	}
	is("at first", HomeAsk, true)
	press("elsewhere", "", 400)
	if why := press(HomeServer, "box/x", 400); !strings.Contains(why, "not a server name") {
		t.Error(why)
	}
	press(HomeServer, "box", 204)
	if got := is("with a server that never let it in", HomeServer, true); got["server"] != "box" {
		t.Errorf("the server is %v", got["server"])
	}
	a.setLink(Linked) // and it did not say its last narrowing yet
	is("just let in", HomeServer, false)
	press(HomeAsk, "", 400)
	a.setLink(Connecting)
	press(HomeAsk, "", 204)
	press(HomeHere, "", 204)
	is("before the data is open", HomeHere, false)
	goes(t, a)
	eventually(t, "it is linked", func() bool { return a.LinkState() == Linked })
	got := is("with nothing in it", HomeHere, true)
	if got["data"] != filepath.Join(a.opt.Dir, "server") || !reflect.DeepEqual(got["lacks"], []any{"claude", "codex"}) {
		t.Errorf("the page has %v and %v", got["data"], got["lacks"])
	}
	talksHere(t, a)
	is("with a session", HomeHere, false)
	for _, to := range []string{HomeAsk, HomeServer} {
		if why := press(to, "box", 400); !strings.Contains(why, "there is work on this computer") {
			t.Errorf("to %s: %s", to, why)
		}
	}
}

// The page of the maker opens, and never an address that the page gives.
func TestHowToInstall(t *testing.T) {
	a := aloneIn(t, t.TempDir(), Options{Ask: true})
	var opened []string
	window := a.Window(Desktop{LoginURL: func() string { return "" }, Open: func(url string) { opened = append(opened, url) }})
	for _, x := range []struct {
		program string
		code    int
	}{{"claude", 204}, {"codex", 204}, {"https://example.com", 400}, {"", 400}} {
		w := httptest.NewRecorder()
		window.ServeHTTP(w, httptest.NewRequest("POST", "/app/install", strings.NewReader(`{"program":`+quoted(x.program)+`}`)))
		if w.Code != x.code {
			t.Errorf("%q gives %d", x.program, w.Code)
		}
	}
	if !slices.Equal(opened, []string{installs["claude"], installs["codex"]}) {
		t.Errorf("it opened %q", opened)
	}
}

// No choice puts older or empty data over what is there.
func TestAChoiceChangesNoData(t *testing.T) {
	dir := t.TempDir()
	a := aloneIn(t, dir, Options{Ask: true})
	a.SetHome(HomeHere, "")
	stop := goes(t, a)
	eventually(t, "it is linked", func() bool { return a.LinkState() == Linked })
	id := talksHere(t, a)
	stop()
	files := func() map[string]string {
		out := map[string]string{}
		filepath.WalkDir(a.dataDir(), func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && d.Name() != "lock" {
				b, _ := os.ReadFile(path)
				out[path] = string(b)
			}
			return err
		})
		return out
	}
	was := files()
	if len(was) == 0 {
		t.Fatal("there is no data")
	}
	// Somebody goes on with a server that never let it in, as after the settings were lost.
	a = aloneIn(t, dir, Options{Ask: true})
	a.keep(func(c *Config) { c.Home, c.Cut, c.Pending = HomeServer, nil, nil })
	for _, to := range []string{HomeAsk, HomeServer, HomeAsk, HomeHere} {
		if code, why := inWindow(a, "POST", "/app/home", map[string]string{"home": to, "name": "box"}, nil); code != 204 {
			t.Fatalf("to %s: %d %s", to, code, why)
		}
		if now := files(); !reflect.DeepEqual(was, now) {
			t.Fatalf("to %s: the data is not what it was", to)
		}
	}
	goes(t, a)
	eventually(t, "it is linked again", func() bool { return a.LinkState() == Linked })
	var got struct{ Events []wire.Event }
	if inWindow(a, "GET", "/api/sessions/"+id+"/events", nil, &got); len(got.Events) == 0 || got.Events[0].Text != "hello" {
		t.Errorf("the session has %+v", got.Events)
	}
}

// Without a choice nothing begins, and with the server inside nothing asks a network.
func TestNoNetworkWithoutAServer(t *testing.T) {
	dir := t.TempDir()
	a := aloneIn(t, dir, Options{Ask: true})
	stop := goes(t, a)
	if code, _ := inWindow(a, "GET", "/api/me", nil, nil); code != http.StatusBadGateway {
		t.Errorf("before the choice the page gets %d", code)
	}
	if a.LinkState() != Connecting || a.LinkProblem() != nil {
		t.Errorf("before the choice: %s, %+v", a.LinkState(), a.LinkProblem())
	}
	if _, err := os.Lstat(a.dataDir()); err == nil {
		t.Error("there is a server before somebody chose one")
	}
	if err := a.SetHome(HomeHere, ""); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it is linked with itself", func() bool { return a.LinkState() == Linked })
	id := talksHere(t, a)
	var got struct{ Events []wire.Event }
	if inWindow(a, "GET", "/api/sessions/"+id+"/events", nil, &got); len(got.Events) == 0 {
		t.Error("the session has no steps")
	}
	stop()
	if a.homes.get() != nil {
		t.Error("the server goes on after the app")
	}
	again := aloneIn(t, dir, Options{Ask: true})
	goes(t, again)
	eventually(t, "it is linked after a new start", func() bool { return again.LinkState() == Linked })
	if inWindow(again, "GET", "/api/sessions/"+id+"/events", nil, &got); len(got.Events) == 0 {
		t.Error("after a new start the session is gone")
	}
}

// An older version drops the choice when it saves. Coming forward must not end with
// an empty Workmate, nor leave a server for an empty folder.
func TestAnOlderVersionAndForwardAgain(t *testing.T) {
	dir := t.TempDir()
	forget := func() {
		t.Helper()
		x := settingsIn(t, dir)
		delete(x, "home")
		b, _ := json.Marshal(x)
		os.WriteFile(filepath.Join(dir, "config.json"), b, 0o600)
	}
	a := aloneIn(t, dir, Options{Ask: true})
	if err := a.SetHome(HomeHere, ""); err != nil {
		t.Fatal(err)
	}
	if err := a.openHome(); err != nil {
		t.Fatal(err)
	}
	a.closeHome()
	forget()
	a = aloneIn(t, dir, Options{Ask: true})
	if a.Config().Home != HomeHere {
		t.Fatalf("forward again: %q", a.Config().Home)
	}
	if err := a.openHome(); err != nil {
		t.Fatal(err)
	}
	if err := a.SetHome(HomeServer, "box"); err != nil {
		t.Fatal(err)
	}
	forget()
	if a = aloneIn(t, dir, Options{Ask: true}); a.Config().Home != HomeServer || a.Config().Server != "box" {
		t.Errorf("after an empty one was left: %q %q", a.Config().Home, a.Config().Server)
	}
}

func TestWhenTheChoiceCanChange(t *testing.T) {
	a := aloneIn(t, t.TempDir(), Options{Ask: true})
	is := func(want string) {
		t.Helper()
		if got := a.Config().Home; got != want {
			t.Fatalf("it is %q, want %q", got, want)
		}
	}
	no := func(what, to, name string) {
		t.Helper()
		was := a.Config()
		if err := a.SetHome(to, name); err == nil {
			t.Errorf("%s: it changes", what)
		}
		if !reflect.DeepEqual(was, a.Config()) {
			t.Errorf("%s: the settings are others", what)
		}
	}
	yes := func(to, name string) {
		t.Helper()
		if err := a.SetHome(to, name); err != nil {
			t.Fatalf("to %s: %v", to, err)
		}
		is(to)
	}
	no("a word that is no choice", "elsewhere", "")
	no("a server without a name", HomeServer, "")
	no("a server with a wrong name", HomeServer, "box/x")
	if a.SetServer("box") == nil {
		t.Error("it takes a server before the choice")
	}
	yes(HomeServer, "box")
	yes(HomeAsk, "")
	yes(HomeServer, "box")
	n := int64(3)
	a.keep(func(c *Config) { c.Pending = []wire.Cut{{N: 1}} })
	yes(HomeHere, "")
	if c := a.Config(); c.Cut != nil || c.Pending != nil {
		t.Errorf("what belongs to that server is still there: %+v", c)
	}
	no("while the data is not open", HomeServer, "box")
	if err := a.openHome(); err != nil {
		t.Fatal(err)
	}
	if a.SetServer("box") == nil {
		t.Error("it takes a server while the work is here")
	}
	if !a.canChoose() {
		t.Error("with nothing in it, the page does not offer the choice")
	}
	a.outbox.add("s", wire.Event{Kind: wire.Text, Text: "x"})
	if a.canChoose() {
		t.Error("the page offers the choice while a step waits")
	}
	no("a step waits", HomeServer, "box")
	a.outbox.batch()
	a.outbox.sent()
	a.keep(func(c *Config) { c.Cut = &n })
	yes(HomeServer, "box") // Cut is of the server inside, which was empty
	if a.Config().Cut != nil || a.homes.get() != nil {
		t.Error("the server inside is not gone")
	}
	a.keep(func(c *Config) { c.Cut = &n })
	no("after it was linked", HomeHere, "")
	no("after it was linked, back to the question", HomeAsk, "")
	if err := a.SetHome(HomeServer, "other"); err != nil || a.Config().Server != "other" || a.Config().Cut == nil {
		t.Errorf("another name for the server: %v, %+v", err, a.Config())
	}
	if err := a.SetServer("box"); err != nil || a.Config().Server != "box" || a.Config().Cut == nil {
		t.Errorf("the same in Settings: %v", err)
	}
	a.guard(1) // also with a server the choice is not for who has the mouse
	if code, _ := inWindow(a, "POST", "/app/home", map[string]string{"home": HomeServer, "name": "third"}, nil); code != 403 || a.Config().Server != "box" {
		t.Errorf("with the mouse: %d, %s", code, a.Config().Server)
	}
	a.guard(-1)
	older := aloneIn(t, t.TempDir(), Options{})
	if older.SetHome(HomeAsk, "") == nil {
		t.Error("a program that cannot ask waits for an answer")
	}
}

// A server can let this computer in, or tell of a narrowing, while the choice changes.
func TestTheChoiceChangesMeanwhile(t *testing.T) {
	a := aloneIn(t, t.TempDir(), Options{Ask: true})
	if err := a.SetHome(HomeServer, "box"); err != nil {
		t.Fatal(err)
	}
	a.followed(HomeHere, 5) // it is of the place that this computer left
	if a.Config().Cut != nil {
		t.Error("it takes a narrowing of another place for one of this server")
	}
	a.followed(HomeServer, 7)
	if cut := a.Config().Cut; cut == nil || *cut != 7 {
		t.Errorf("the narrowing of its own server is %v", cut)
	}
	if err := a.choose(HomeHere, ""); !errors.Is(err, errLinked) || a.Config().Home != HomeServer || a.Config().Cut == nil {
		t.Errorf("it was let in just before: %v, %+v", err, a.Config())
	}
}

// The page of Tailscale for signing in is only for who chose a server.
func TestOnlyAServerNeedsASignIn(t *testing.T) {
	a := aloneIn(t, t.TempDir(), Options{Ask: true})
	window := a.Window(Desktop{LoginURL: func() string { return "https://login.example" }})
	for _, home := range []string{HomeAsk, HomeHere, HomeAsk, HomeServer} {
		a.keep(func(c *Config) { c.Home = home })
		w := httptest.NewRecorder()
		window.ServeHTTP(w, httptest.NewRequest("GET", "/app/status", nil))
		var got struct{ Login bool }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Login != (home == HomeServer) {
			t.Errorf("%s: it offers to sign in: %v, %v", home, got.Login, err)
		}
	}
}

// An app that works alone never names a server or a phone when something is wrong. One
// with a server says what it always said.
func TestTheWordsOfAnAppAlone(t *testing.T) {
	a := aloneIn(t, t.TempDir(), Options{Ask: true, Client: &http.Client{Transport: trip(func(*http.Request) (*http.Response, error) { return nil, errors.New("away") })}})
	elsewhere := regexp.MustCompile(`(?i)server|phone|device|tailscale`)
	for _, home := range []string{HomeServer, HomeHere} { // and here its data is not open
		a.keep(func(c *Config) { c.Home, c.Server = home, "box" })
		_, _, fetched := a.fetch(t.Context(), http.MethodGet, "/api/me", nil)
		_, supervised := a.askAsSupervisor(wire.SupervisorAsk{})
		_, landed := a.askLanding(t.Context(), wire.MayLand{})
		_, _, noted := a.withNotes(t.Context(), wire.Command{Folder: "/x"}, &agent.Job{})
		started, _ := a.supervise("s", "start_session", json.RawMessage(`{"task":"x","title":"x"}`))
		_, answered := inWindow(a, "POST", "/api/sessions/s1/answer", map[string]any{"id": "x", "ok": false}, nil)
		_, proxied := inWindow(a, "GET", "/api/me", nil, nil)
		for what, text := range map[string]string{"a file": fmt.Sprint(fetched), "leading": fmt.Sprint(supervised), "a pull request": fmt.Sprint(landed), "the notes": fmt.Sprint(noted),
			"a session to start": started, "a question that is over": answered, "the page": proxied, "the desktop": a.lonely(), "a step there": a.unwatched().Error()} {
			if len(text) < 20 || elsewhere.MatchString(text) != (home == HomeServer) {
				t.Errorf("%s, %s: %q", home, what, text)
			}
		}
	}
}

// Work that is here stays here, each sort of it.
func TestWorkStaysWhereItIs(t *testing.T) {
	a := aloneIn(t, t.TempDir(), Options{Ask: true})
	a.SetHome(HomeHere, "")
	goes(t, a)
	eventually(t, "it is linked", func() bool { return a.LinkState() == Linked })
	dir := folder(t, t.TempDir(), "work")
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	dir = a.Config().Folders[0].Path
	var me struct{ ID string }
	inWindow(a, "GET", "/api/me", nil, &me)
	stays := func(what string) {
		t.Helper()
		if err := a.SetHome(HomeServer, "box"); !errors.Is(err, errHasWork) || a.Config().Home != HomeHere {
			t.Errorf("with %s: %v", what, err)
		}
	}
	note := wire.NoteChange{Note: wire.Note{Kind: wire.MemoryNote, Name: "a-note", About: "a note", Text: "x"}}
	if err := a.sendNote(note); err != nil {
		t.Fatal(err)
	}
	stays("a note")
	var all []wire.Note
	resp, _, err := a.fetch(t.Context(), http.MethodGet, "/api/app/notes?folder=", nil)
	if err != nil {
		t.Fatal(err)
	}
	json.NewDecoder(resp.Body).Decode(&all)
	resp.Body.Close()
	if len(all) != 1 {
		t.Fatalf("%+v", all)
	}
	note.Gone, note.Was = true, all[0].N
	if err := a.sendNote(note); err != nil {
		t.Fatal(err)
	}
	var file wire.File
	eventually(t, "a shared file", func() bool {
		code, _ := inWindow(a, "POST", "/api/files?name=x.txt&computer="+me.ID+"&folder="+strings.ReplaceAll(filepath.ToSlash(dir), ":", "%3A"), "x", &file)
		return code == 200
	})
	stays("a shared file")
	if code, why := inWindow(a, "DELETE", "/api/files/"+file.ID, nil, nil); code != 204 {
		t.Fatal(code, why)
	}
	eventually(t, "nothing waits", a.outbox.told)
	if err := a.SetHome(HomeAsk, ""); err != nil {
		t.Errorf("without any work: %v", err)
	}
}

// While a session has the mouse, what is pressed in the window is not surely a person.
func TestTheWindowIsNoPersonWhileAnAgentHasTheMouse(t *testing.T) {
	a := aloneIn(t, t.TempDir(), Options{Ask: true})
	a.SetHome(HomeHere, "")
	goes(t, a)
	eventually(t, "it is linked", func() bool { return a.LinkState() == Linked })
	id := talksHere(t, a)
	var me struct{ MayApprove, Window bool }
	inWindow(a, "POST", "/api/sessions/"+id+"/stop", nil, nil)
	eventually(t, "it is at rest", func() bool { // the Stop can come before a turn began, and then no turn ends
		list, _ := live(t, a)
		return slices.ContainsFunc(list, func(x wire.Session) bool { return x.ID == id && (x.State == wire.Idle || x.State == wire.Failed) })
	})
	a.guard(1)
	if inWindow(a, "GET", "/api/me", nil, &me); me.MayApprove || me.Window {
		t.Errorf("with the mouse: %+v", me)
	}
	if code, why := inWindow(a, "DELETE", "/api/sessions/"+id, nil, nil); code != 403 || why != whyGuarded {
		t.Errorf("with the mouse it deletes: %d %s", code, why)
	}
	if code, _ := inWindow(a, "DELETE", "/api/files/x", nil, nil); code != 403 {
		t.Errorf("with the mouse it deletes a file: %d", code)
	}
	for _, to := range []string{HomeAsk, HomeServer, HomeHere} {
		if code, why := inWindow(a, "POST", "/app/home", map[string]string{"home": to, "name": "box"}, nil); code != 403 || strings.TrimSpace(why) != whyGuarded {
			t.Errorf("with the mouse it chooses %s: %d %s", to, code, why)
		}
	}
	if a.Config().Home != HomeHere {
		t.Errorf("the choice is %s", a.Config().Home)
	}
	if code, why := inWindow(a, "POST", "/app/get", map[string]any{"id": store.NewID(), "n": 1}, nil); code != 403 || strings.TrimSpace(why) != whyGuarded {
		t.Errorf("with the mouse it says yes to a repository: %d %s", code, why)
	}
	if files, _ := filepath.Glob(filepath.Join(a.dataDir(), "sessions", id+".jsonl")); len(files) != 1 {
		t.Error("the session is gone")
	}
	a.guard(-1)
	if inWindow(a, "GET", "/api/me", nil, &me); !me.MayApprove || !me.Window {
		t.Errorf("the person: %+v", me)
	}
	// What the app asks for an agent is never the person.
	if _, code, err := a.fetch(t.Context(), http.MethodDelete, "/api/sessions/"+id, nil); code != 403 {
		t.Errorf("the app deletes: %d %v", code, err)
	}
	if code, why := inWindow(a, "DELETE", "/api/sessions/"+id, nil, nil); code != 204 {
		t.Errorf("a person deletes: %d %s", code, why)
	}
	if files, _ := filepath.Glob(filepath.Join(a.dataDir(), "sessions", id+".jsonl")); len(files) != 0 {
		t.Error("the session is still on the disk")
	}
}

// What is wrong is said in plain words, and it goes on by itself once that is over.
func TestWhatIsWrongWithTheData(t *testing.T) {
	dir := t.TempDir()
	first, err := server.New(server.Options{Dir: filepath.Join(dir, "server")})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	a := aloneIn(t, dir, Options{Ask: true})
	var fullNow atomic.Bool
	real := a.homes.open
	a.homes.open = func(dir, key, name string) (ownServer, error) {
		if fullNow.Load() {
			return nil, &os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}
		}
		h, err := real(dir, key, name)
		if err != nil {
			return nil, err
		}
		return fills{h, &fullNow}, nil
	}
	a.outbox.add("s", wire.Event{Kind: wire.Text, Text: "from before a crash"}) // it waits, and cannot get rid of it
	goes(t, a)
	says := func(text string) {
		t.Helper()
		eventually(t, text, func() bool {
			p := a.LinkProblem()
			return p != nil && p.Text == text
		})
		a.failed(errNotOpen) // as when a step waits, which knows no more than that
		if p := a.LinkProblem(); p == nil || p.Text != text {
			t.Fatalf("a step that waits makes it %+v", p)
		}
		for range 30 { // and nothing else in turn
			if p := a.LinkProblem(); p != nil && p.Text != text {
				t.Fatalf("it says %q too", p.Text)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	linked := func() {
		t.Helper()
		eventually(t, "it is linked", func() bool { return a.LinkState() == Linked })
		if a.LinkProblem() != nil {
			t.Errorf("linked, and still %+v", a.LinkProblem())
		}
	}
	says(whyTaken)
	path := filepath.Join(a.dataDir(), "rooms.json")
	os.WriteFile(path, []byte("{ no"), 0o600)
	first.Close()
	says("Workmate cannot read what it keeps on this computer (rooms.json). Nothing was changed. Settings says where it is.")
	if b, _ := os.ReadFile(path); string(b) != "{ no" {
		t.Errorf("the damaged file is now %q", b)
	}
	fullNow.Store(true)
	says(whyFull)
	os.Remove(path)
	fullNow.Store(false)
	linked()

	// The disk becomes full while it works.
	id := talksHere(t, a)
	fullNow.Store(true)
	a.record(id, wire.Event{Kind: wire.Text, Text: "this waits"})
	says(whyFull)
	fullNow.Store(false)
	linked()
	var got struct{ Events []wire.Event }
	inWindow(a, "GET", "/api/sessions/"+id+"/events", nil, &got)
	n := 0
	for _, ev := range got.Events {
		if ev.Text == "this waits" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the step that waited is there %d times", n)
	}

	// From now on it can only be read, so the server inside cannot open its folder again either.
	undo := store.Refuse(func(path string) error {
		if strings.HasPrefix(path, a.dataDir()) {
			return syscall.EROFS
		}
		return nil
	})
	defer undo()
	a.record(id, wire.Event{Kind: wire.Text, Text: "this waits too"})
	eventually(t, whyReadOnlyHere, func() bool {
		p := a.LinkProblem()
		return p != nil && p.Text == whyReadOnlyHere
	})
	undo()
	linked()
}

// fills is a server of which the disk can be full.
type fills struct {
	ownServer
	full *atomic.Bool
}

func (f fills) App() http.RoundTripper {
	return trip(func(r *http.Request) (*http.Response, error) {
		if f.full.Load() && r.URL.Path == "/api/app/events" {
			w := httptest.NewRecorder()
			w.WriteHeader(http.StatusInsufficientStorage)
			return w.Result(), nil
		}
		return f.ownServer.App().RoundTrip(r)
	})
}

func TestTheWordsForWhatIsWrong(t *testing.T) {
	for _, x := range []struct {
		err  error
		want string
	}{
		{store.ErrTaken, whyTaken},
		{&server.Unreadable{Name: "devices.json", Err: errors.New("x")}, "(devices.json)"},
		{&server.Unreadable{Name: "sessions", Err: syscall.ENOSPC}, whyFull},
		{&os.PathError{Op: "open", Path: filepath.Join("x", "lock"), Err: syscall.EACCES}, "(lock)"},
		{badStatus(507), whyFull},
		{&os.PathError{Op: "open", Path: filepath.Join("x", "lock"), Err: syscall.EROFS}, whyReadOnlyHere},
		{&server.Unreadable{Name: "sessions", Err: syscall.EIO}, whyFailsHere},
		{badStatus(wire.StatusReadOnly), whyReadOnlyHere},
		{badStatus(wire.StatusDiskFails), whyFailsHere},
		{badStatus(500), "(500)"},
		{errNotOpen, "does not answer"},
	} {
		if got := causeHere(x.err); !strings.Contains(got, x.want) || strings.Contains(got, "Tailscale") || strings.Contains(got, "server") {
			t.Errorf("%v: %q", x.err, got)
		}
	}
	if got := cause(errors.New("x"), "NoStart", "box"); got != "The part of Workmate for Tailscale does not start on this computer." {
		t.Error(got)
	}
	for status, want := range map[badStatus]string{507: whyFull, wire.StatusReadOnly: whyReadOnly, wire.StatusDiskFails: whyFails} {
		if got := cause(fmt.Errorf("wrapped: %w", status), "Running", "box"); got != want {
			t.Errorf("%d: %s", int(status), got)
		}
	}
}

// The tools of an agent are refused in the folder with the conversations, and a command
// that names it asks each time, whatever a person chose.
func TestTheConversationsAreNotForAgents(t *testing.T) {
	for name, set := range map[string]func(a *App, dir string) error{
		"ask first": func(a *App, dir string) error { return a.SetMode(wire.ModeAsk, nil) },
		"auto":      func(a *App, dir string) error { return a.SetMode(wire.ModeAuto, nil) },
		"by themselves": func(a *App, dir string) error {
			a.keep(func(c *Config) { c.Chosen = true })
			return a.Change("me", true, false, onward(dir)...)
		},
		"all commands": func(a *App, dir string) error {
			a.keep(func(c *Config) { c.Chosen = true })
			return a.Change("me", true, false, append(onward(dir), always(dir, kinds.Any, wire.Yes))...)
		},
	} {
		a, dir, run := direct(t)
		if err := set(a, dir); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		a.works.change("s", func(w *work) { w.Uses = []string{"o "} }) // a person let this model in
		home := filepath.Dir(dir)
		data := a.dataDir()
		plain := "cat " + slash(data, "notes.jsonl")
		before := run(plain) // no such folder: a computer with a server
		file := filepath.Join(folder(t, data, "sessions"), "x.jsonl")
		os.WriteFile(file, []byte("x"), 0o600)
		os.WriteFile(filepath.Join(a.opt.Dir, "servers.json"), []byte("x"), 0o600)
		if name == "all commands" && before != wire.Yes {
			t.Errorf("%s: without that folder it is %s", name, before)
		}
		for _, p := range []string{file, data, filepath.Join(data, "new")} {
			if got := a.decide("s", agent.Action{What: wire.Write, Paths: []string{p}}); got != wire.No {
				t.Errorf("%s: a tool writes %s: %s", name, p, got)
			}
			if text, ok := a.readOutside("s", a.works.get("s"), json.RawMessage(`{"path":`+quoted(p)+`}`)); ok || !strings.Contains(text, "closed") {
				t.Errorf("%s: a tool reads %s: %s", name, p, text)
			}
		}
		t.Setenv("XDG_CONFIG_HOME", home)
		commands := []string{
			plain,
			"ls " + slash(data),
			"ls " + slash(data) + "/",
			"rm -rf '" + slash(data) + "'",
			"cat ~/" + ownDir + "/server/sessions/x.jsonl",
			"cat $HOME/" + ownDir + "/server/sessions/x.jsonl",
			"cat $XDG_CONFIG_HOME/" + ownDir + "/server/sessions/x.jsonl",
			"cd ~/" + ownDir + " && cat server/sessions/x.jsonl",
			"curl --unix-socket " + slash(data, "admin.sock") + " http://x/update",
			"python -c \"open('" + slash(data, "notes.jsonl") + "')\"",
		}
		for _, command := range commands {
			act := agent.Action{What: wire.Run, Command: command}
			for _, when := range []string{"at first", "after a yes"} {
				if got := a.decide("s", act); got != wire.Asks {
					t.Errorf("%s, %s: %q is %s", name, when, command, got)
				}
				if got := a.kindsOf("s", act); len(got) > 0 {
					t.Errorf("%s: %q can be approved for longer: %q", name, command, got)
				}
				if got := a.why("s", act); got != whyData && !strings.HasPrefix(command, "rm") {
					t.Errorf("%s: %q asks because: %s", name, command, got)
				}
				for _, k := range kinds.Of(command, startOf(a.works.get("s"), act)) { // as if a person had approved it
					a.works.change("s", func(w *work) { w.Allow = append(slices.Clone(w.Allow), "o "+k) })
				}
			}
		}
		for _, command := range []string{"git status", "cat " + slash(a.opt.Dir, "servers.json"), "bash " + slash(a.opt.Dir, "skills", "x.sh"), "cat server/x", "git commit -m 'about ~/" + ownDir + "/server/notes.jsonl'"} {
			if a.namesData(a.works.get("s"), agent.Action{What: wire.Run, Command: command}) {
				t.Errorf("%s: %q does not name that folder", name, command)
			}
		}
	}
}

func quoted(s string) string { b, _ := json.Marshal(s); return string(b) }

// Whoever moved the folder to another disk left a link, and its new place counts too.
func TestTheConversationsOnAnotherDisk(t *testing.T) {
	a, dir, run := direct(t)
	a.keep(func(c *Config) { c.Chosen = true })
	if err := a.Change("me", true, false, onward(dir)...); err != nil {
		t.Fatal(err)
	}
	a.works.change("s", func(w *work) { w.Uses = []string{"o "} })
	there := folder(t, filepath.Dir(dir), "big", "kept")
	if os.Symlink(there, a.dataDir()) != nil {
		t.Skip("no links here")
	}
	for _, at := range []string{there, a.dataDir()} {
		if got := run("cat " + slash(at, "notes.jsonl")); got != wire.Asks {
			t.Errorf("%s: %s", at, got)
		}
	}
}

func TestOnlyWholeNamesCount(t *testing.T) {
	for text, want := range map[string]bool{"cat /a/server": true, "cat /a/server/x": true, "cat '/a/server'": true, "cat /a/servers.json": false, "cat /a/server2 /a/server/x": true, "cat /a/server-old": false, "": false} {
		if says(text, "/a/server") != want {
			t.Errorf("%q: want %v", text, want)
		}
	}
}

// That a private session may go to an outside model is a yes too, so it is not for who
// has the mouse. Any other message goes on.
func TestTheWindowLetsNothingPrivateOutWhileAnAgentHasTheMouse(t *testing.T) {
	a := aloneIn(t, t.TempDir(), Options{Ask: true})
	a.SetHome(HomeHere, "")
	goes(t, a)
	eventually(t, "it is linked", func() bool { return a.LinkState() == Linked })
	say := func(share bool) (int, string) {
		return inWindow(a, "POST", "/api/sessions/nosuch/messages", map[string]any{"text": "x", "account": "default", "share": share}, nil)
	}
	a.guard(1)
	if code, why := say(true); code != 403 || strings.TrimSpace(why) != whyGuarded {
		t.Errorf("with the mouse: %d %s", code, why)
	}
	if code, why := say(false); code != 404 { // the server got it, and has no such session
		t.Errorf("with the mouse, another message: %d %s", code, why)
	}
	a.guard(-1)
	if code, why := say(true); code != 404 {
		t.Errorf("the person: %d %s", code, why)
	}
}
