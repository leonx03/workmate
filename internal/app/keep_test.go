package app

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/memory"
	"github.com/leonx03/workmate/internal/wire"
)

// keeper is a computer that stops and starts again, with an agent that writes
// down what it hears.
type keeper struct {
	*network
	phone   *http.Client
	app     *App
	dir     string
	work    string // the linked folder
	places  bool   // a folder can get another place too
	id      string // of the session
	stopApp func()
	before  func(*App) // to change the app before it runs
}

func newKeeper(t *testing.T, change ...func(*keeper)) *keeper {
	n, phone := newNetwork(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	k := &keeper{network: n, phone: phone, dir: dir}
	k.work = filepath.Join(dir, "work")
	for _, f := range change {
		f(k)
	}
	folder(t, k.work)
	k.boot()
	linkDirect(t, k.app, k.work)
	return k
}

// opened can change each app of a test before it runs. Tests of the holder use it to run
// those of memory and updates once more.
var opened = func(*App) {}

// boot starts the app on its folder, and returns when the server knows it.
func (k *keeper) boot() {
	k.t.Helper()
	self, err := os.Executable()
	if err != nil {
		k.t.Fatal(err)
	}
	a, err := Open(Options{Dir: filepath.Join(k.dir, "app"), Client: &http.Client{Transport: peer{"pc", k.url}},
		Agent:  &agent.Host{Claude: self, Env: []string{actsAsAgent + "=" + filepath.Join(k.dir, "heard")}},
		Memory: func() (memory.Room, error) { return memory.Room{Free: 15 << 30, Total: 16 << 30}, nil }})
	if err != nil {
		k.t.Fatal(err)
	}
	a.boxes.ready = true // no Docker
	a.moves.places = k.places
	opened(a)
	a.keep(func(c *Config) {
		c.Name, c.Accounts = "pc", []agent.Account{{ID: "c", Name: "Seat", Kind: wire.Claude, Dir: folder(k.t, k.dir, "seat")}}
	})
	if k.app = a; k.before != nil {
		k.before(a)
	}
	k.stopApp = k.run(a)
}

func (k *keeper) begin(text string) {
	k.t.Helper()
	pc := ""
	for _, d := range k.srv.Devices() {
		if d.Computer {
			pc = d.ID
		}
	}
	var made struct{ ID string }
	eventually(k.t, "a session begins", func() bool {
		code, _ := k.do(k.phone, "POST", "/api/sessions", map[string]string{"computer": pc, "folder": k.work, "account": "c", "place": wire.Direct, "text": text}, &made)
		return code == 200
	})
	k.id = made.ID
	k.t.Cleanup(func() {
		if k.t.Failed() {
			for _, ev := range k.events(k.phone, k.id) {
				k.t.Logf("%s %s %s %q ok=%v", time.UnixMilli(ev.At).Format("05.000"), ev.Kind, ev.ID, ev.Text, ev.OK)
			}
			k.t.Logf("heard %q, now %s", k.heard(), time.Now().Format("05.000"))
		}
	})
}

func (k *keeper) say(text string) {
	k.t.Helper()
	if code, why := k.do(k.phone, "POST", "/api/sessions/"+k.id+"/messages", map[string]string{"text": text}, nil); code != 204 {
		k.t.Fatal(code, why)
	}
}

// heard is what agents got so far.
func (k *keeper) heard() (list []string) {
	b, _ := os.ReadFile(filepath.Join(k.dir, "heard"))
	for _, l := range strings.Fields(strings.ReplaceAll(string(b), " ", "_")) {
		s, _ := strconv.Unquote(l)
		list = append(list, strings.ReplaceAll(s, "_", " "))
	}
	return list
}

func (k *keeper) times(text string) (n int) {
	for _, s := range k.heard() {
		if strings.Contains(s, text) {
			n++
		}
	}
	return n
}

func (k *keeper) count(kind string) (n int) {
	for _, ev := range k.events(k.phone, k.id) {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

// waits says whether the app holds a message for later.
func (k *keeper) waits(n int) func() bool {
	return func() bool {
		k.app.mu.Lock()
		defer k.app.mu.Unlock()
		return len(k.app.taken) == n
	}
}

// takesBack waits until a message is on its way to the agent, and tells from then on
// whether a Stop took it back.
func (k *keeper) takesBack(message string) (back *atomic.Bool) {
	k.t.Helper()
	back = &atomic.Bool{}
	eventually(k.t, "the message is on its way", func() bool {
		k.app.works.mu.Lock()
		defer k.app.works.mu.Unlock()
		for _, h := range k.app.works.halts {
			if h.session == k.id && h.message == wire.User+":"+message {
				cancel := h.cancel
				h.cancel = func() { cancel(); back.Store(true) }
				return true
			}
		}
		return false
	})
	return back
}

// What waits behind a turn goes on when only the agent of that turn dies.
func TestAWaitingMessageSurvivesItsAgent(t *testing.T) {
	k := newKeeper(t)
	k.begin("think about one")
	eventually(t, "the first is at work", func() bool { return k.times("one") == 1 })
	k.say("answer two")
	eventually(t, "the second waits", k.waits(2))
	k.app.works.pending.Wait()
	k.app.opt.Agent.End(k.id, "Something ended it.")
	eventually(t, "the second is answered", func() bool { return k.count(wire.Done) == 1 })
	if k.times("two") != 1 || k.count(wire.Stopped) != 1 {
		t.Errorf("heard %q", k.heard())
	}
}

// A message that no agent can get is not at work for ever, and one that a
// person takes back does not come again.
func TestAMessageWithoutATurnEnds(t *testing.T) {
	k := newKeeper(t)
	k.begin("answer one")
	eventually(t, "the first is answered", func() bool { return k.count(wire.Done) == 1 })
	free := make(chan struct{})
	k.app.works.inOrder(k.id, func() { <-free })
	k.say("answer two")
	back := k.takesBack(k.last(wire.User).ID)
	k.do(k.phone, "POST", "/api/sessions/"+k.id+"/stop", nil, nil)
	eventually(t, "the app takes the second back", back.Load)
	close(free)
	eventually(t, "that is told", func() bool { return k.count(wire.TakeBack) == 1 })
	k.app.keep(func(c *Config) { c.Folders = nil })
	k.say("answer three")
	eventually(t, "the third is refused", func() bool { return k.count(wire.Stopped) == 1 })
	k.stopApp()
	k.boot()
	k.app.works.pending.Wait()
	if k.times("two")+k.times("three") != 0 || k.count(wire.Stopped) != 1 {
		t.Errorf("heard %q", k.heard())
	}
}

func TestAWaitingMessageSurvivesARestart(t *testing.T) {
	k := newKeeper(t)
	k.begin("think about one")
	eventually(t, "the first is at work", func() bool { return k.times("one") == 1 })
	k.say("answer two")
	k.say("answer three")
	eventually(t, "the others wait", k.waits(3))
	k.app.works.pending.Wait()

	// The server stops and comes back: the same agent goes on, and nothing
	// comes twice.
	k.open()
	k.hs.CloseClientConnections()
	eventually(t, "it noticed", func() bool { return k.app.LinkState() != Linked })
	eventually(t, "linked again", func() bool { return k.app.LinkState() == Linked })
	if k.times("two") != 0 || k.count(wire.Stopped) != 0 {
		t.Errorf("after a restart of the server: %q", k.heard())
	}

	k.stopApp()
	k.boot()
	eventually(t, "what waited is answered", func() bool { return k.times("two") > 0 && k.times("three") > 0 && k.count(wire.Done) >= 2 })
	k.app.works.pending.Wait()
	if k.times("two") != 1 || k.times("three") != 1 {
		t.Errorf("heard %q", k.heard())
	}
	list := k.heard()
	if list[len(list)-1] != "answer three" {
		t.Errorf("in another order: %q", list)
	}
}

func (k *keeper) last(kind string) (last wire.Event) {
	for _, ev := range k.events(k.phone, k.id) {
		if ev.Kind == kind {
			last = ev
		}
	}
	return last
}

// goOn presses the button.
func (k *keeper) goOn() int {
	k.t.Helper()
	code, _ := k.do(k.phone, "POST", "/api/sessions/"+k.id+"/go-on", nil, nil)
	return code
}

const cutText = "Your turn was cut off"

// A turn with nothing open goes on by itself after a restart, but not again and
// again.
func TestACutTurnGoesOn(t *testing.T) {
	k := newKeeper(t)
	k.begin("do half of it")
	eventually(t, "it said something", func() bool { return k.count(wire.Text) == 1 })
	k.say("answer two")
	eventually(t, "the second waits", k.waits(2))
	os.WriteFile(filepath.Join(k.dir, "heard.hangs"), nil, 0o600)
	k.stopApp()
	k.boot()
	eventually(t, "it goes on", func() bool { return k.times(cutText) == 1 })
	if s := k.last(wire.Stopped); s.Cut != wire.CutOff {
		t.Errorf("%+v", s)
	}
	if list := k.heard(); len(list) != 2 || strings.Contains(list[1], "half") {
		t.Errorf("the agent knows the message already, and the second comes later: %q", list)
	}
	k.stopApp()
	os.Remove(filepath.Join(k.dir, "heard.hangs"))
	k.boot()
	eventually(t, "the second is answered", func() bool { return k.times("two") == 1 && k.count(wire.Done) == 1 })
	if k.times(cutText) != 1 || k.count(wire.Stopped) != 2 {
		t.Errorf("heard %q", k.heard())
	}
}

// With a command open nobody knows how far it got, so a person decides. That
// the command was there is known, though the agent asked before it told.
func TestACutCommandWaitsForAPerson(t *testing.T) {
	k := newKeeper(t)
	k.begin("run the command")
	eventually(t, "a command is asked", func() bool { return k.count(wire.Ask) == 1 })
	evs := k.events(k.phone, k.id)
	if k.count(wire.Tool) != 1 || evs[len(evs)-2].Kind != wire.Tool {
		t.Errorf("the tool does not come once and first: %+v", evs)
	}
	if k.goOn() != http.StatusConflict {
		t.Error("it goes on while it is at work")
	}
	k.stopApp()
	if k.goOn() != http.StatusConflict {
		t.Error("it goes on without its computer")
	}
	k.boot()
	eventually(t, "it is marked", func() bool { return k.last(wire.Stopped).Cut == wire.CutOpen })
	k.app.works.pending.Wait()
	if k.times(cutText) != 0 {
		t.Errorf("it went on by itself: %q", k.heard())
	}
	if k.goOn() != http.StatusNoContent || k.goOn() != http.StatusConflict {
		t.Error("it does not go on once")
	}
	eventually(t, "it goes on", func() bool { return k.count(wire.Done) == 1 })
	if k.times(cutText) != 1 || k.times("do not simply run it again") != 1 {
		t.Errorf("heard %q", k.heard())
	}
}

// When only the agent dies, its turn does not go on by itself: it may be the
// turn that kills it. What a person stopped is not cut off.
func TestACrashWaitsForAPerson(t *testing.T) {
	k := newKeeper(t)
	k.begin("think about one")
	eventually(t, "it is at work", func() bool { return k.times("one") == 1 })
	k.app.works.pending.Wait()
	k.app.opt.Agent.End(k.id, "Something ended it.")
	eventually(t, "it is marked", func() bool { return k.last(wire.Stopped).Cut == wire.CutOff })
	if n := k.times(cutText); n != 0 {
		t.Error("it went on by itself")
	}
	os.WriteFile(filepath.Join(k.dir, "heard.hangs"), nil, 0o600)
	k.goOn()
	eventually(t, "it goes on", func() bool { return k.times(cutText) == 1 })
	if k.times("think about one") != 2 {
		t.Errorf("it did nothing yet, so it has to get the message too: %q", k.heard())
	}
	k.app.works.pending.Wait()
	k.app.halt(k.id)
	k.app.opt.Agent.End(k.id, "Workmate ended it.")
	eventually(t, "a person stopped it", func() bool { return k.count(wire.Stopped) == 2 })
	if s := k.last(wire.Stopped); s.Cut != "" || k.goOn() != http.StatusConflict {
		t.Errorf("%+v", s)
	}
}

// What a newer server asks is not confirmed, and the session says so once.
func TestAnUnknownRequestIsNotConfirmed(t *testing.T) {
	m := newMemoryTest(t, 15<<30)
	for range 2 { // it comes again after each connection
		m.do(t.Context(), wire.Command{Type: "juggle", Session: "session000", ID: "x"})
	}
	evs := m.events("session000")
	if len(evs) != 2 || evs[0].Tool != wire.Self || evs[1].OK || !strings.Contains(evs[1].Text, "older than the server") {
		t.Errorf("%+v", evs)
	}
}

// Without the right to work there, a turn that was cut off does not go on, not
// by itself and not with the button. With it back the button works.
func TestACutTurnWaitsForTheRights(t *testing.T) {
	for _, crash := range []bool{false, true} {
		k := newKeeper(t)
		k.begin("do half of it")
		eventually(t, "it said something", func() bool { return k.count(wire.Text) == 1 })
		k.app.works.pending.Wait()
		direct := func(to string) {
			t.Helper()
			if err := k.app.Change("me", true, false, wire.Change{Folder: filepath.Join(k.dir, "work"), What: wire.Direct, To: to}); err != nil {
				t.Fatal(err)
			}
		}
		stops := 1
		if crash { // the rights are on disk, but the app is gone before it stops the agent
			k.app.keep(func(c *Config) { c.Folders[0].Direct = false })
			stops = 2
		} else {
			direct(wire.No)
		}
		eventually(t, "it stopped or goes on", func() bool { return crash || k.count(wire.Stopped) == 1 })
		k.stopApp()
		k.boot()
		eventually(t, "it is marked", func() bool { return k.count(wire.Stopped) == stops })
		if code := k.goOn(); code != http.StatusNoContent {
			t.Fatal(code)
		}
		eventually(t, "that is refused", func() bool { return k.count(wire.Stopped) == stops+1 })
		if k.times(cutText) != 0 {
			t.Fatalf("it went on without the right: %q", k.heard())
		}
		direct(wire.Yes)
		if k.goOn() != http.StatusNoContent {
			t.Fatal("it cannot go on")
		}
		eventually(t, "it goes on", func() bool { return k.count(wire.Done) == 1 })
		if k.times(cutText) != 1 {
			t.Errorf("heard %q", k.heard())
		}
	}
}

// What a person stopped does not go on by itself, also if the app stops before
// the agent did.
func TestAStoppedTurnStaysStopped(t *testing.T) {
	k := newKeeper(t)
	k.begin("do half of it")
	eventually(t, "it said something", func() bool { return k.count(wire.Text) == 1 })
	k.app.works.pending.Wait()
	k.app.halt(k.id)
	k.stopApp()
	k.boot()
	eventually(t, "it ended", func() bool { return k.count(wire.Stopped) == 1 })
	k.app.works.pending.Wait()
	if s := k.last(wire.Stopped); s.Cut != "" || k.times(cutText) != 0 {
		t.Errorf("%+v, heard %q", s, k.heard())
	}
}

// When the app stops just as the agent gets a message, nobody stopped that turn.
func TestAnAppThatStopsIsNoPerson(t *testing.T) {
	k := newKeeper(t)
	stopped := make(chan struct{})
	begin := k.app.opt.Agent.Begin
	k.app.opt.Agent.Begin = func(session, id string, first *string) (string, error) {
		before, err := begin(session, id, first)
		go func() { k.stopApp(); close(stopped) }()
		time.Sleep(200 * time.Millisecond) // the app stops now
		return before, err
	}
	k.begin("do half of it")
	<-stopped
	k.boot()
	eventually(t, "it goes on by itself", func() bool { return k.times(cutText) == 1 })
	if s := k.last(wire.Stopped); s.Cut != wire.CutOff {
		t.Errorf("%+v", s)
	}
}

// A message can leave the server before that knows the name of the conversation.
// If the agent is gone by then, the next one still goes on with it.
func TestAMessageFindsItsConversation(t *testing.T) {
	k := newKeeper(t)
	k.begin("think about one")
	eventually(t, "it is at work", func() bool { return k.times("one") == 1 })
	k.app.works.pending.Wait()
	k.app.opt.Agent.End(k.id, "Something ended it.")
	eventually(t, "it is gone", func() bool { return k.count(wire.Stopped) == 1 })
	k.app.do(t.Context(), wire.Command{Type: wire.User, Session: k.id, ID: "two", Folder: filepath.Join(k.dir, "work"), Place: wire.Direct,
		Account: "c", Text: "answer two", History: "User: think about one"})
	eventually(t, "it is answered", func() bool { return k.count(wire.Done) == 1 })
	if list := k.heard(); list[len(list)-1] != "answer two" {
		t.Errorf("heard %q", list)
	}
}

// A stop that the computer hears late is about the message that was stopped, and
// not about one that came after it.
func TestALateStopLeavesTheNextMessage(t *testing.T) {
	k := newKeeper(t)
	k.begin("think about one")
	eventually(t, "it is at work", func() bool { return k.times("one") == 1 })
	k.app.works.pending.Wait()
	first := k.last(wire.User).ID

	// The first stop gets lost with the connection. Then comes a new message.
	free := make(chan struct{})
	k.app.works.inOrder(k.id, func() { <-free })
	k.say("answer two")
	eventually(t, "the second is on its way", k.waits(2))
	k.app.do(t.Context(), wire.Command{Type: "stop", Session: k.id, Only: []string{wire.User + ":" + first}})
	close(free)
	k.app.works.pending.Wait()
	k.app.opt.Agent.End(k.id, "It does not listen.")
	eventually(t, "the second is answered", func() bool { return k.times("answer two") == 1 && k.count(wire.Done) == 1 })

	// It comes just as its turn ends, and the next one is at work.
	k.say("think about three")
	eventually(t, "the third is at work", func() bool { return k.times("three") == 1 })
	k.app.works.pending.Wait()
	k.app.do(t.Context(), wire.Command{Type: "stop", Session: k.id, Only: []string{wire.User + ":" + first}})
	k.app.opt.Agent.End(k.id, "Something ended it.")
	eventually(t, "it ended", func() bool { return k.count(wire.Stopped) == 2 })
	if s := k.last(wire.Stopped); s.Cut != wire.CutOff || k.count(wire.Done) != 1 {
		t.Errorf("the stop hit the next turn: %+v", s)
	}
}

// A message that was stopped while it waits behind a turn does not begin, and
// that turn goes on.
func TestAStopOfAWaitingMessage(t *testing.T) {
	k := newKeeper(t)
	k.begin("think about one")
	eventually(t, "it is at work", func() bool { return k.times("one") == 1 })
	k.app.works.pending.Wait()

	// The connection hands over a stop only after the message before it. This
	// test does that itself, so it first has to see that message come by.
	onItsWay := func(n int) func() bool {
		return func() bool {
			k.app.works.mu.Lock()
			defer k.app.works.mu.Unlock()
			return len(k.app.works.halts) == n
		}
	}
	free := make(chan struct{})
	k.app.works.inOrder(k.id, func() { <-free })
	k.say("answer two")
	eventually(t, "the second is on its way", onItsWay(1))
	close(free)
	eventually(t, "the agent has it for later", onItsWay(0))
	k.app.do(t.Context(), wire.Command{Type: "stop", Session: k.id, Only: []string{wire.User + ":" + k.last(wire.User).ID}})
	eventually(t, "it is taken back", func() bool { return k.count(wire.TakeBack) == 1 })
	k.app.opt.Agent.End(k.id, "Something ended it.")
	eventually(t, "the first ended", func() bool { return k.count(wire.Stopped) == 1 })
	k.app.works.pending.Wait()
	if s := k.last(wire.Stopped); s.Cut != wire.CutOff || k.times("answer two") != 0 {
		t.Errorf("%+v, heard %q", s, k.heard())
	}
}
