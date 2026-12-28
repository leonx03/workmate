package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// ---- An app that is its own server, in a process of its own ----

// With this set, the test program is such an app, with its settings in that folder. The
// test is the person at its window, over a socket there. It opens no port.
const worksAlone = "WORKMATE_TEST_ALONE"

// fromNothing is a file in that folder if nobody used the app before: the person has to
// choose everything, and the app looks for Docker itself.
const fromNothing = "from-nothing"

func appAlone(dir string) {
	ctx, cancel := context.WithCancel(context.Background())
	fatal := func(err error) {
		if err != nil {
			log.Fatal(err)
		}
	}
	self, err := os.Executable()
	fatal(err)
	a, err := Open(Options{Dir: filepath.Join(dir, "app"), Version: "alone", Ask: true, Close: cancel,
		Client: &http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
			log.Fatal("it asks the network: ", r.URL)
			return nil, nil
		})},
		Agent:  &agent.Host{Claude: self, Env: []string{worksAsAgent + "=" + filepath.Join(dir, "notes")}, Thinks: 100 * time.Millisecond, Looks: 10 * time.Millisecond},
		Memory: func() (memory.Room, error) { return memory.Room{Free: 15 << 30, Total: 16 << 30}, nil }})
	fatal(err)
	a.update.times = quick
	work := filepath.Join(dir, "work")
	_, err = os.Stat(filepath.Join(dir, fromNothing))
	if a.boxes.ready = err != nil; a.boxes.ready && len(a.Config().Folders) == 0 {
		fatal(a.LinkFolder(work))
		fatal(a.Change("me", true, false, wire.Change{Folder: work, What: wire.Direct, To: wire.Yes}, wire.Change{Folder: work, Account: "c", What: wire.Who, To: wire.Yes}, wire.Change{Folder: work, Account: "c", What: wire.Run, To: wire.Asks}))
	}
	at := filepath.Join(dir, "window.sock")
	os.Remove(at)
	ln, err := net.Listen("unix", at)
	fatal(err)
	go http.Serve(ln, a.Window(Desktop{LoginURL: func() string { return "" }, PickFolder: func(string) (string, error) { return work, nil }}))
	a.Run(ctx)
}

// newAlone is an updater with such an app, and begins it. The app is one that somebody
// uses already, unless it is from nothing.
func newAlone(t *testing.T, nothing bool) *updater {
	t.Helper()
	dir, err := os.MkdirTemp("", "wm") // the path of a socket may not be long
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if err := os.RemoveAll(dir); err == nil {
				return
			} else if time.Now().After(end) {
				t.Errorf("something still runs: %v", err)
				return
			}
		}
	})
	for _, name := range []string{"app", "work", "notes", "seat", "home", "programs"} {
		folder(t, dir, name)
	}
	cfg, _ := json.Marshal(map[string]any{"home": HomeHere, "name": "pc", "key": "a-made-up-key", "accounts": []agent.Account{{ID: "c", Name: "Seat", Kind: wire.Claude, Dir: filepath.Join(dir, "seat")}}})
	if first := filepath.Join(dir, "app", "config.json"); nothing {
		first, cfg = filepath.Join(dir, fromNothing), nil
		putDocker(t, filepath.Join(dir, "programs"))
		putFile(t, first)
	} else if err := os.WriteFile(first, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	u := &updater{work: filepath.Join(dir, "notes"), socket: server.AdminSocket(filepath.Join(dir, "app", "server"))}
	u.keeper = &keeper{network: &network{t: t}, dir: dir, phone: &http.Client{Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "window.sock"))
		}}}}
	u.starting()
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		for _, x := range u.list() {
			for _, ev := range u.events(u.phone, x.ID) {
				t.Logf("%s %s %s %q ok=%v", x.ID, ev.Kind, ev.ID, ev.Text, ev.OK)
			}
		}
		t.Logf("%+v; heard %q, ran %q", u.state(), u.lines("heard"), u.lines("ran"))
	})
	return u
}

// starting starts the app and waits until it is linked with itself. stopApp then ends it
// hard, as a power cut does.
func (u *updater) starting() {
	u.t.Helper()
	self, err := os.Executable()
	if err != nil {
		u.t.Fatal(err)
	}
	was := u.run()
	home := filepath.Join(u.dir, "home")
	c := exec.Command(self)
	c.Env = append(os.Environ(), worksAlone+"="+u.dir, "HOME="+home, "USERPROFILE="+home, "PATH="+filepath.Join(u.dir, "programs"))
	c.Stderr = os.Stderr
	if err := c.Start(); err != nil {
		u.t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { c.Wait(); close(ended) }()
	u.stopApp = func() { c.Process.Kill(); <-ended }
	u.t.Cleanup(u.stopApp)
	u.pid = c.Process.Pid
	eventually(u.t, "the app is there, and links with itself if it is its own server already", func() bool {
		home, now := u.home(), u.run()
		return home == HomeAsk || home == HomeHere && now != "" && now != was
	})
	u.closes = func() {
		u.t.Helper()
		if err := server.AskAdmin(u.socket, http.MethodPost, "/update/quit", nil); err != nil {
			u.t.Fatal(err)
		}
		select {
		case <-ended:
		case <-time.After(20 * time.Second):
			u.t.Fatal("the app does not close")
		}
	}
}

// home is where the work of the app is, or nothing if its window does not answer.
func (u *updater) home() string {
	var x struct{ Home string }
	if resp, err := u.phone.Get("http://workmate/app/status"); err == nil {
		defer resp.Body.Close()
		json.NewDecoder(resp.Body).Decode(&x)
	}
	return x.Home
}

func (u *updater) run() string {
	for _, a := range u.state().Apps {
		return a.Run
	}
	return ""
}

func (u *updater) startsAs(role, script string) string {
	u.t.Helper()
	var me, made struct{ ID string }
	u.do(u.phone, "GET", "/api/me", nil, &me)
	eventually(u.t, "a session begins", func() bool {
		code, _ := u.do(u.phone, "POST", "/api/sessions", map[string]string{"computer": me.ID, "folder": filepath.Join(u.dir, "work"), "account": "c", "place": wire.Direct, "role": role, "text": "do: " + script}, &made)
		return code == 200
	})
	return made.ID
}

// The app and its server end together and start together. What was held, a question and a
// coordinator go on, each once, also when all of it was ended hard. Nothing of what was
// said is older or gone afterwards.
func TestAnAppAloneIsReplaced(t *testing.T) {
	for _, hard := range []bool{false, true} {
		t.Run(map[bool]string{false: "it closes", true: "it is ended hard"}[hard], func(t *testing.T) {
			u := newAlone(t, false)
			yes := func(id string, n int) {
				t.Helper()
				u.replies("phone", id, u.asked(id, n).ID, true)
			}
			held := u.startsAs("", "run slow a; run quick b; run quick c")
			yes(held, 1)
			u.until("ran", "slow a")
			asks := u.startsAs("", "run quick q")
			question := u.asked(asks, 1)
			boss := u.startsAs(wire.Coordinator, "give do: run slow k")
			kid := ""
			eventually(t, "the coordinator has a session", func() bool {
				i := slices.IndexFunc(u.list(), func(s wire.Session) bool { return s.Parent == boss })
				if i >= 0 {
					kid = u.list()[i].ID
				}
				return i >= 0
			})
			yes(kid, 1)
			u.until("ran", "slow k")

			if err := server.AskAdmin(u.socket, http.MethodPost, "/update?name=pc", nil); err != nil {
				t.Fatal(err)
			}
			u.phase(wire.UpdateHolding)
			u.lets("a")
			u.lets("k")
			u.phase(wire.UpdateReady)
			if n := u.did("ran", "quick b"); n != 0 {
				t.Errorf("a held command ran %d times", n)
			}
			before := map[string][]wire.Event{}
			for _, id := range []string{held, asks, boss, kid} {
				before[id] = u.events(u.phone, id)
			}

			if hard {
				u.stopApp()
			} else {
				u.closes()
				if _, err := os.Lstat(u.socket); err == nil {
					t.Error("the socket stays behind")
				}
			}
			if err := server.AskAdmin(u.socket, http.MethodGet, "/update", nil); err == nil {
				t.Error("it answers after its end")
			}
			u.starting()
			u.phase(wire.UpdateDone)

			yes(held, 2)
			yes(held, 3)
			u.stands(asks, wire.Asking, true)
			if q := u.asked(asks, 1); q.ID != question.ID {
				t.Errorf("it is another question: %+v", q)
			}
			yes(asks, 1)
			for _, id := range []string{held, asks, kid, boss} {
				u.idle(id)
			}
			u.once("slow a", "quick b", "quick c", "slow k", "quick q")
			const report = "A session that you gave work has ended its turn"
			eventually(t, "the coordinator hears of its session", func() bool { return u.did("heard", report) > 0 })
			u.idle(boss)
			time.Sleep(300 * time.Millisecond)
			if a, b := u.did("heard", report), len(u.lines("gave")); a != 1 || b != 1 || len(u.list()) != 4 {
				t.Errorf("the coordinator heard it %d times and gave work %d times, and there are %d sessions", a, b, len(u.list()))
			}
			for id, was := range before {
				if now := u.events(u.phone, id); len(now) < len(was) || !reflect.DeepEqual(was, now[:len(was)]) {
					t.Errorf("the history of %s is not what it was: %d steps, and %d before", id, len(now), len(was))
				}
			}
			if left, err := filepath.Glob(filepath.Join(u.dir, "app", "before", "*")); err != nil || len(left) > 0 {
				t.Errorf("%v %v", left, err)
			}
		})
	}
}

// Without the socket the app works, and says in its log why it cannot be replaced.
func TestAnAppWithoutASocket(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("a", 120)) // too long for a socket
	a := aloneIn(t, dir, Options{Ask: true})
	if err := a.SetHome(HomeHere, ""); err != nil {
		t.Fatal(err)
	}
	goes(t, a)
	eventually(t, "it is linked", func() bool { return a.LinkState() == Linked })
	talksHere(t, a)
	if _, err := os.Lstat(server.AdminSocket(a.dataDir())); !errors.Is(err, os.ErrNotExist) {
		t.Skip("this system has sockets with such a path")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "workmate.log")); strings.Count(string(b), "no update can begin") != 1 {
		t.Errorf("the log says %q", b)
	}
}
