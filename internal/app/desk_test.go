//go:build !windows

package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// madeUp is a desktop with three windows next to each other, each 100 wide:
// Notes, Mail and Workmate itself. It writes down each step that gets through.
type madeUp struct {
	mu     sync.Mutex
	later  time.Duration // that the clock is ahead
	front  int
	moved  int
	steps  []desk.Step
	runs   int // drivers now
	hands  int // how many of all that began are Hands
	dives  int // and how many a DeskDive
	most   int
	state  string // that a driver is in
	slow   bool   // a step takes until the driver closes
	fails  error  // what comes of a step that began
	shield bool
	shots  int
	fixed  bool                   // no program comes to the front
	admin  bool                   // Workmate runs as administrator
	above  int                    // the number of the window of an administrator, from 1
	class  []string               // of all windows
	screen func(m *madeUp) []byte // what a picture shows, if it can be looked at
	during func()                 // happens while the next picture is taken
	glass  func() *image.RGBA     // the whole screen, for who looks at each pixel; then the picture comes from it

	starts   func() // happens while a driver starts
	deaf     bool   // nothing can notice a person
	bare     bool   // no sign can be shown
	sign     *madeUpSign
	somebody *somebody
	locked   error // why nobody can use the screen
	cards    bool  // DeskDive wants a click for each step
}

const screenText = "\xff\xd8\xff what was on the screen"

var madeUpNames = []string{`C:\Apps\Notes.exe`, `C:\Apps\Mail.exe`, `C:\Apps\Workmate.exe`}

func (m *madeUp) window(i int) desk.Window {
	return desk.Window{ID: uintptr(i + 1), Program: desk.Program{Path: madeUpNames[i], Name: strings.TrimSuffix(filepath.Base(strings.ReplaceAll(madeUpNames[i], `\`, "/")), ".exe"), Elevated: m.above == i+1}, Bounds: desk.Rect{X: i*100 + m.moved, Width: 100, Height: 100}, Classes: m.class}
}
func (m *madeUp) Here() bool                  { return true }
func (m *madeUp) Elevated() bool              { return m.admin }
func (m *madeUp) Fetch(context.Context) error { return nil }
func (m *madeUp) Programs() ([]desk.Program, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return []desk.Program{m.window(0).Program, m.window(1).Program, m.window(2).Program, {Path: `C:\Windows\System32\cmd.exe`, Name: "Prompt"}}, nil
}
func (m *madeUp) Front() (desk.Window, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.window(m.front), nil
}
func (m *madeUp) At(x, y int) (desk.Window, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.window(min(max(x/100, 0), 2)), nil
}
func (m *madeUp) Raise(p desk.Program) (desk.Window, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, path := range madeUpNames {
		if path == p.Path {
			if !m.fixed {
				m.front = i
			}
			return m.window(i), nil
		}
	}
	return desk.Window{}, errors.New("not open")
}
func (m *madeUp) Now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return time.Now().Add(m.later)
}
func (m *madeUp) Used() time.Time { return time.Time{} }
func (m *madeUp) Person() (p DeskPerson, err error) {
	m.set(func() {
		if m.deaf {
			err = errors.New("no hook")
			return
		}
		m.somebody = newSomebody()
		p = m.somebody
	})
	return p, err
}

// madeUpSign keeps what it says, and nothing once it is gone.
type madeUpSign struct {
	m    *madeUp
	text string
	gone bool
}

func (s *madeUpSign) Say(text string) { s.m.set(func() { s.text = text }) }
func (s *madeUpSign) Close()          { s.m.set(func() { s.text, s.gone = "", true }) }

func (m *madeUp) Sign() (s DeskSign, err error) {
	m.set(func() {
		if m.bare {
			err = errors.New("no sign")
			return
		}
		m.sign = &madeUpSign{m: m}
		s = m.sign
	})
	return s, err
}
func (m *madeUp) set(f func()) { m.mu.Lock(); defer m.mu.Unlock(); f() }
func (m *madeUp) done() []desk.Step {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.steps)
}
func (m *madeUp) running() int { m.mu.Lock(); defer m.mu.Unlock(); return m.runs }

type madeUpDriver struct {
	m    *madeUp
	once sync.Once
	kill sync.Once
	gone chan struct{}
}

func (m *madeUp) Start(context.Context) (DeskDriver, error) {
	m.set(func() { m.dives++ })
	return m.begins(), nil
}

func (m *madeUp) begins() *madeUpDriver {
	var starts func()
	m.set(func() { m.runs++; m.most = max(m.most, m.runs); m.state = "running"; starts = m.starts })
	if starts != nil {
		starts()
	}
	return &madeUpDriver{m: m, gone: make(chan struct{})}
}
func (m *madeUp) Locked() (err error) { m.set(func() { err = m.locked }); return err }

// madeUpHands is a madeUpDriver that asks before each step, and before each letter of a text, as
// Hands does. It gives way to a person by itself.
type madeUpHands struct {
	*madeUpDriver
	who  DeskPerson
	may  desk.May
	from time.Time
}

func (m *madeUp) Hands(_ context.Context, who DeskPerson, may desk.May) (DeskDriver, error) {
	m.set(func() { m.hands++ })
	from := time.Now() // so a touch while it starts is one
	return &madeUpHands{m.begins(), who, may, from}, nil
}
func (d *madeUpHands) State(ctx context.Context) (string, error) {
	if !d.who.Last().Before(d.from) {
		return desk.Paused, nil
	}
	return d.madeUpDriver.State(ctx)
}
func (d *madeUpHands) asks(ctx context.Context, s desk.Step) error {
	select {
	case <-d.gone:
		return errors.New("this was stopped")
	default:
	}
	if state, _ := d.State(ctx); state != "running" {
		return &desk.Halt{State: state}
	}
	w, _ := d.m.Front()
	if s.Do != desk.Type && s.Do != desk.Key {
		w, _ = d.m.At(s.X, s.Y)
	}
	if err := d.may(w); err != nil {
		return err
	}
	return ctx.Err()
}
func (d *madeUpHands) Do(ctx context.Context, s desk.Step) error {
	if err := d.asks(ctx, s); err != nil {
		return err
	}
	slow := false
	d.m.set(func() { d.m.steps = append(d.m.steps, s); slow = d.m.slow })
	for ; slow; time.Sleep(time.Millisecond) {
		if err := d.asks(ctx, s); err != nil {
			return err
		}
	}
	var fails error
	d.m.set(func() { fails = d.m.fails })
	return fails
}
func (d *madeUpDriver) halt() error {
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	if d.m.state != "running" {
		return &desk.Halt{State: d.m.state}
	}
	return nil
}
func (d *madeUpDriver) Look(context.Context, desk.Rect) (desk.Picture, error) {
	if err := d.halt(); err != nil {
		return desk.Picture{}, err
	}
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	d.m.shots++
	if d.m.during != nil {
		d.m.during()
		d.m.during = nil
	}
	if d.m.glass != nil {
		return shrunk(d.m.glass()), nil
	}
	p := desk.Picture{JPEG: fmt.Append([]byte(screenText), d.m.shots), Width: 300, Height: 100, Bounds: desk.Rect{Width: 300, Height: 100}}
	if d.m.screen != nil {
		p.JPEG = d.m.screen(d.m)
	}
	return p, nil
}

// Pixels gives what is on the glass, in two strips. Without one each picture is a colour of its own.
func (d *madeUpDriver) Pixels(_ context.Context, part desk.Rect, each func([]byte) error) error {
	if err := d.halt(); err != nil {
		return err
	}
	all := image.NewRGBA(image.Rect(0, 0, part.Width, part.Height))
	d.m.set(func() {
		if d.m.glass != nil {
			draw.Draw(all, all.Rect, d.m.glass(), image.Pt(part.X, part.Y), draw.Src)
			return
		}
		b := []byte(screenText)
		if d.m.screen != nil {
			b = d.m.screen(d.m)
		}
		sum := sha256.Sum256(b)
		draw.Draw(all, all.Rect, image.NewUniform(color.RGBA{sum[0], sum[1], sum[2], 255}), image.Point{}, draw.Src)
	})
	half := part.Height / 2 * all.Stride
	return errors.Join(each(all.Pix[:half]), each(all.Pix[half:]))
}

// Closer gives the part of 40 x 20 around a place, twice as large.
func (d *madeUpDriver) Closer(_ context.Context, x, y int) (desk.Picture, error) {
	if err := d.halt(); err != nil {
		return desk.Picture{}, err
	}
	return desk.Picture{JPEG: []byte("closer"), Width: 80, Height: 40, Bounds: desk.Rect{X: max(x-20, 0), Y: max(y-10, 0), Width: 40, Height: 20}}, nil
}
func (d *madeUpDriver) Do(ctx context.Context, s desk.Step) error {
	if err := d.halt(); err != nil {
		return err
	}
	d.m.mu.Lock()
	slow, fails, card := d.m.slow, d.m.fails, d.m.cards
	if card {
		d.m.state = desk.Reviewing
	} else {
		d.m.steps = append(d.m.steps, s)
	}
	d.m.mu.Unlock()
	if card {
		return &desk.Halt{State: desk.Reviewing}
	}
	if slow {
		select {
		case <-d.gone:
		case <-ctx.Done():
		}
		return errors.New("DeskDive stopped")
	}
	return fails
}
func (d *madeUpDriver) State(context.Context) (string, error) {
	d.m.mu.Lock()
	defer d.m.mu.Unlock()
	return d.m.state, nil
}
func (d *madeUpDriver) Owns(desk.Window) bool { return false } // it shows no card
func (d *madeUpDriver) Kill()                 { d.kill.Do(func() { close(d.gone) }) }
func (d *madeUpDriver) Close() {
	d.Kill()
	d.once.Do(func() { d.m.set(func() { d.m.runs-- }) })
}

func init() {
	deskPace, deskBeat, deskEye = 40*time.Millisecond, 40*time.Millisecond, 5*time.Millisecond
	deskWait, deskPeek, deskBlink = 300*time.Millisecond, 20*time.Millisecond, 100*time.Millisecond
	addrsEvery, deskAgain = 40*time.Millisecond, 40*time.Millisecond
}

type deskCase struct {
	*network
	t     *testing.T
	phone *http.Client
	a     *App
	m     *madeUp
	dir   string
	id    string
	win   http.Handler
	home  string // of the app
	stop  func() // ends the app
}

func newDesk(t *testing.T) *deskCase {
	n, phone := newNetwork(t)
	m := &madeUp{}
	home, _ := filepath.EvalSymlinks(t.TempDir())
	a, stop := n.boot("pc", home, m)
	c := &deskCase{network: n, t: t, phone: phone, a: a, m: m, home: home, stop: stop, dir: folder(t, t.TempDir(), "shop")}
	c.dir, _ = filepath.EvalSymlinks(c.dir)
	c.win = a.Window(Desktop{LoginURL: func() string { return "" }, Shield: func(on bool) { m.set(func() { m.shield = on }) }})
	linkDirect(t, a, c.dir)
	if err := a.SetDesk(true); err != nil {
		t.Fatal(err)
	}
	c.id = n.session(phone, a, c.dir, "c")
	return c
}

func (c *deskCase) right(account, to string) {
	c.t.Helper()
	if err := c.a.Change("me", true, false, wire.Change{Folder: c.dir, Account: account, What: wire.Desk, To: to}); err != nil {
		c.t.Fatal(err)
	}
}

func (c *deskCase) use(session string, in map[string]any) chan result {
	return use(c.a, session, deskTool.Name, in)
}

func (c *deskCase) act(steps ...map[string]any) result {
	c.t.Helper()
	return get(c.t, c.use(c.id, map[string]any{"do": "act", "steps": steps}))
}

func click(x, y int) map[string]any { return map[string]any{"do": "click", "x": x, "y": y} }

// begin asks for Notes and approves it on the phone.
func (c *deskCase) begin(number, minutes int) {
	c.t.Helper()
	out := c.use(c.id, map[string]any{"do": "start", "program": "notes", "task": "fill in a field"})
	q := c.ask(c.phone, c.id, number)
	if q.Tool != wire.DeskTool || !strings.Contains(q.Detail, "fill in a field") || !strings.Contains(q.Detail, "Anthropic") {
		c.t.Errorf("%+v", q)
	}
	if code, text := c.do(c.phone, "POST", "/api/sessions/"+c.id+"/answer", map[string]any{"id": q.ID, "ok": true, "minutes": minutes}, nil); code != 204 {
		c.t.Fatal(code, text)
	}
	if got := get(c.t, out); !got.ok || !strings.Contains(got.text, fmt.Sprint("for ", minutes, " minutes")) {
		c.t.Fatalf("%+v", got)
	}
}

func (c *deskCase) state(session string) (d wire.Desktop) {
	b, _ := json.Marshal(c.srv.Desktops()[session])
	json.Unmarshal(b, &d)
	return d
}

func (c *deskCase) press(session, do string) {
	c.t.Helper()
	if code, text := c.do(c.phone, "POST", "/api/sessions/"+session+"/desk", map[string]any{"do": do, "wait": c.state(session).Wait}, nil); code != 204 {
		c.t.Fatal(do, code, text)
	}
}

// TestDeskStaysInside tries each way out of what was approved.
func TestDeskStaysInside(t *testing.T) {
	c := newDesk(t)
	if got := c.act(click(5, 5)); got.ok || !strings.Contains(got.text, "start") {
		t.Errorf("without a question: %+v", got)
	}
	for _, name := range []string{"Workmate", "cmd", "Prompt", "Calculator"} {
		if got := get(t, c.use(c.id, map[string]any{"do": "start", "program": name, "task": "x"})); got.ok {
			t.Errorf("%s was started", name)
		}
	}
	c.begin(1, 10)
	if got := c.act(click(5, 5), map[string]any{"do": "type", "text": "hello", "about": "the name"}, map[string]any{"do": "scroll", "x": 5, "y": 5, "down": 3}); !got.ok || !strings.Contains(got.text, "Did 3 of 3 steps") || !strings.Contains(got.text, "the name") {
		t.Errorf("%+v", got)
	}
	if s := c.m.done(); len(s) != 3 || s[0].X != 5 || s[2].Delta != -3 {
		t.Fatalf("%+v", s)
	}
	got := c.a.call(c.id, "", deskTool.Name, json.RawMessage(`{"do":"look"}`))
	if !got.OK || !strings.HasPrefix(string(got.Image), screenText) {
		t.Errorf("no picture: %+v", got)
	}

	none := func(name string, steps ...map[string]any) {
		t.Helper()
		before := len(c.m.done())
		if got := c.act(steps...); strings.Contains(got.text, "Did 1") || len(c.m.done()) != before {
			t.Errorf("%s: %+v, %d steps", name, got, len(c.m.done())-before)
		}
	}
	none("a click on Workmate", click(250, 5))
	none("a click on another program", click(150, 5))
	none("a drag to another program", map[string]any{"do": "drag", "x": 5, "y": 5, "to_x": 150, "to_y": 5})
	none("a scroll in another program", map[string]any{"do": "scroll", "x": 150, "y": 5, "down": 1})
	none("beside the screen", click(301, 5))
	none("a chord to another program", map[string]any{"do": "key", "keys": []string{"alt", "tab"}})
	none("a chord after a good step", click(5, 5), map[string]any{"do": "key", "keys": []string{"win", "r"}})
	eleven := make([]map[string]any, 11)
	for i := range eleven {
		eleven[i] = click(5, 5)
	}
	none("11 steps", eleven...)
	none("no steps")
	c.m.set(func() { c.m.front = 1 })
	none("typing in another program", map[string]any{"do": "type", "text": "x"})
	c.m.set(func() { c.m.front = 1 })
	none("a key in another program", map[string]any{"do": "key", "keys": []string{"a"}})
	c.m.set(func() { c.m.moved = 7 })
	none("a window that moved", click(20, 5))
	if got := c.act(click(20, 5)); !got.ok || !strings.Contains(got.text, "Did 1 of 1") {
		t.Errorf("after a new picture: %+v", got)
	}

	c.right("c", wire.No)
	none("without the right", click(20, 5))
	c.right("c", wire.Asks)
	none("with the right back, but no new question", click(20, 5))
	c.begin(2, 30)
	c.a.SetDesk(false)
	none("with the switch off", click(20, 5))
	c.a.SetDesk(true)
	c.begin(3, 10)
	c.a.works.change(c.id, func(w *work) { w.Place = wire.Sandbox })
	none("from the sandbox", click(20, 5))
	c.a.works.change(c.id, func(w *work) { w.Place = wire.Direct })
	c.m.set(func() { c.m.later = 11 * time.Minute })
	none("after the time", click(20, 5))
	eventually(t, "the page says that the time is over", func() bool { return c.state(c.id).State == wire.DeskOver })
	c.m.set(func() { c.m.later = 0 })
	none("after the time, with the clock back", click(20, 5))
	c.begin(4, 10)
	c.press(c.id, wire.DeskStop)
	eventually(t, "it stopped", func() bool { return c.m.running() == 0 })
	none("after Stop", click(20, 5))
	if c.m.most != 1 {
		t.Errorf("%d drivers at once", c.m.most)
	}

	// No picture is left anywhere, and none is in what was said.
	for _, dir := range []string{c.a.opt.Dir, c.network.dir} {
		filepath.WalkDir(dir, func(path string, _ fs.DirEntry, _ error) error {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "what was on the screen") {
				t.Errorf("a picture is in %s", path)
			}
			return nil
		})
	}
	eventually(t, "the picture is gone", func() bool {
		code, _ := c.do(c.phone, "GET", "/api/sessions/"+c.id+"/screen", nil, nil)
		return code == 404
	})
}

// TestDeskIsNotGivenByItself holds for old settings, agents and models.
func TestDeskIsNotGivenByItself(t *testing.T) {
	c := newDesk(t)
	tool := func(account, real string) error {
		return c.a.mayDesk(work{Folder: c.dir, Account: account, Real: real, Place: wire.Direct})
	}
	if err := tool("c", "m"); err != nil {
		t.Error(err)
	}
	if tool("o", "m") == nil {
		t.Error("an own model that nobody ticked")
	}
	c.a.keep(func(x *Config) { x.Accounts = slices.Clone(x.Accounts); x.Accounts[1].Sees = []string{"m"} })
	if err := tool("o", "m"); err != nil {
		t.Error(err)
	}
	c.a.mu.Lock()
	c.a.usage["o"] = wire.Account{Models: []wire.Model{{ID: "m", Images: wire.No}, {ID: "n"}}}
	c.a.mu.Unlock()
	if tool("o", "m") == nil {
		t.Error("a model that says itself that it sees no images")
	}
	if tool("o", "") == nil {
		t.Error("a model without a name")
	}
	if text, ok := c.a.propose(c.id, c.a.works.get(c.id), json.RawMessage(`{"reason":"x","changes":[{"what":"desk","to":"ask"}]}`)); ok || !strings.Contains(text, "only the user") {
		t.Error(text)
	}
	if err := c.a.Change("phone", false, false, wire.Change{Folder: c.dir, Account: "c", What: wire.Desk, To: wire.No}); err != nil {
		t.Errorf("taking it away on a phone: %v", err)
	}
	if err := c.a.Change("phone", false, false, wire.Change{Folder: c.dir, Account: "c", What: wire.Desk, To: wire.Asks}); !errors.Is(err, errWider) {
		t.Errorf("giving it on a phone: %v", err)
	}
	if err := c.a.Change("me", true, false, wire.Change{Folder: c.dir, Account: "c", What: wire.Desk, To: wire.Yes}); err == nil {
		t.Error("the desktop without a question")
	}
}

// TestTheSwitchIsEnough: it gives each account the question, takes it from who is
// at work, and never goes over a no of a person.
func TestTheSwitchIsEnough(t *testing.T) {
	c := newDesk(t)
	may := func() error { return c.a.mayDesk(c.a.works.get(c.id)) }
	c.begin(1, 30)
	if err := c.a.SetDesk(false); err != nil {
		t.Fatal(err)
	}
	if c.a.desks.of(c.id) != nil || may() == nil {
		t.Error("it goes on with the switch off")
	}
	c.a.SetDesk(true)
	if err := may(); err != nil {
		t.Error(err)
	}
	c.right("c", wire.No)
	for _, on := range []bool{false, true} {
		c.a.SetDesk(on)
		if may() == nil {
			t.Errorf("on %v: it gets past a never", on)
		}
	}
	c.right("c", wire.Asks)

	// As a version wrote it in which the switch alone gave nothing.
	c.a.keep(func(x *Config) {
		x.Folders = rights.Clone(x.Folders)
		for i := range x.Folders {
			r := x.Folders[i].Who["c"]
			r.Desk = ""
			x.Folders[i].Who["c"] = r
		}
	})
	if may() == nil {
		t.Fatal("this tests nothing")
	}
	c.again()
	if err := may(); err != nil {
		t.Errorf("after an update: %v", err)
	}
}

// TestTheWindowApprovesNothingDuringATask: an agent with the mouse could press
// there itself.
func TestTheWindowApprovesNothingDuringATask(t *testing.T) {
	c := newDesk(t)
	at := func(method, path string, body any) int { return atHandler(c.win, method, path, body) }
	other := c.session(c.phone, c.a, c.dir, "c")
	given := map[string]bool{} // the window has an answer before the server does, so one from before can still look open
	question := func(session string) (id string, out chan bool) {
		out = make(chan bool, 1)
		go func() { out <- c.a.opt.Agent.Ask(session, wire.Event{Tool: "Bash", Text: "x", Detail: "x"}) }()
		eventually(t, "a question", func() bool {
			for _, e := range c.events(c.phone, session) {
				if e.Kind == wire.Ask && !given[e.ID] {
					id = e.ID
				}
				if e.Kind == wire.Answer && e.ID == id {
					id = ""
				}
			}
			return id != ""
		})
		given[id] = true
		return id, out
	}
	c.begin(1, 10)
	if !c.m.shield {
		t.Error("the window is in the pictures")
	}
	for _, session := range []string{c.id, other} {
		id, out := question(session)
		if code := at("POST", "/api/sessions/"+session+"/answer", map[string]any{"id": id, "ok": true}); code != 403 {
			t.Errorf("approved in the window: %d", code)
		}
		if code := at("POST", "/api/sessions/"+session+"/answer", map[string]any{"id": id, "ok": false}); code != 204 || <-out {
			t.Errorf("a refusal in the window: %d", code)
		}
	}
	right := wire.Change{Folder: c.dir, Account: "c", What: wire.Run, To: wire.Yes}
	for path, body := range map[string]any{"/app/folder/change": right, "/app/desk": map[string]bool{"on": true}, "/app/far": map[string]bool{"on": true}, "/app/accounts/o/sees": map[string]any{"model": "m", "on": true},
		"/app/vaults": map[string]string{"name": "keys", "token": "ops_x"}, "/app/vaults/x/try": map[string]string{},
		"/app/setup/restore": map[string]int{"at": 1}, "/app/notes/x": map[string]bool{"keep": true}, "/app/server": map[string]string{"name": "evil"}} {
		if code := at("POST", path, body); code != 403 {
			t.Errorf("%s during a task: %d", path, code)
		}
	}
	if code := at("DELETE", "/app/vaults/x", nil); code != 403 {
		t.Errorf("a vault removed: %d", code)
	}
	if code := at("DELETE", "/app/accounts/o", nil); code != 403 {
		t.Errorf("an account removed: %d", code)
	}
	if code := at("GET", "/app/status", nil); code != 200 {
		t.Errorf("the status: %d", code)
	}

	// After the turn the window is an ordinary one, and the task is over.
	c.a.notice(c.id, wire.Event{Kind: wire.Done})
	eventually(t, "the desktop is free", func() bool { return !c.a.guarded() && c.m.running() == 0 && !c.m.shield })
	id, out := question(other)
	if code := at("POST", "/api/sessions/"+other+"/answer", map[string]any{"id": id, "ok": true}); code != 204 || !<-out {
		t.Errorf("after the turn: %d", code)
	}
	if got := c.act(click(5, 5)); got.ok || len(c.m.done()) != 0 || !strings.Contains(got.text, "start") {
		t.Errorf("the yes outlives the turn: %+v", got)
	}
	c.begin(3, 10)
	if code := at("POST", "/api/sessions/"+c.id+"/desk", map[string]string{"do": wire.DeskStop}); code != 204 {
		t.Errorf("stop in the window: %d", code)
	}
	if got := c.act(click(5, 5)); got.ok || !strings.Contains(got.text, "start") {
		t.Errorf("%+v", got)
	}
	c.begin(4, 10)
	if code := at("POST", "/app/desk", map[string]bool{"on": false}); code != 204 || c.a.desks.of(c.id) != nil {
		t.Errorf("the switch in the window: %d", code)
	}
}

// TestWindowApprovesInAPause: when a person takes the mouse, Hands lets go of everything. So the
// window at that computer approves again, until the task goes on by itself.
func TestWindowApprovesInAPause(t *testing.T) {
	quietFor(t, inTime)
	deskBusy = time.Millisecond
	r := newWide(t)
	c := r.deskCase
	other := c.session(c.phone, c.a, c.dir, "c")
	number := 0
	answers := func(when string, want int) {
		t.Helper()
		out, id := make(chan bool, 1), ""
		go func() { out <- c.a.opt.Agent.Ask(other, wire.Event{Tool: "Bash", Text: "x", Detail: "x"}) }()
		number++
		eventually(t, when+": a question", func() bool {
			n := 0
			for _, e := range c.events(c.phone, other) {
				if e.Kind == wire.Ask {
					n, id = n+1, e.ID
				}
			}
			return n == number
		})
		if code := atHandler(c.win, "POST", "/api/sessions/"+other+"/answer", map[string]any{"id": id, "ok": true}); code != want {
			t.Errorf("%s: a yes in the window gives %d, and not %d", when, code, want)
		}
		if want != 204 {
			atHandler(c.win, "POST", "/api/sessions/"+other+"/answer", map[string]any{"id": id, "ok": false})
		}
		if yes := <-out; yes != (want == 204) {
			t.Errorf("%s: the agent hears %v", when, yes)
		}
	}
	c.press(c.id, wire.DeskAll)
	r.may("given", true)
	r.goesOn("at work", "notes")
	answers("while it works", 403)
	c.m.somebody.touches()
	out := c.use(c.id, map[string]any{"do": "act", "steps": []any{click(5, 5)}})
	eventually(t, "a pause", func() bool { d := c.state(c.id); return d.State == wire.DeskPaused && d.Itself })
	eventually(t, "Hands let go", func() bool { return !c.a.guarded() && c.m.running() == 0 })
	if len(c.m.done()) != 0 {
		t.Error("it did the step over a person")
	}
	answers("in the pause", 204)
	c.press(c.id, wire.DeskResume)
	if got := get(t, out); !got.ok || !strings.Contains(got.text, "at the computer in between") {
		t.Errorf("%+v", got)
	}
	answers("after it", 403)
	if got := c.act(click(5, 5)); !got.ok || len(c.m.done()) != 1 {
		t.Errorf("the step after it: %+v", got)
	}
}

// cardSteps are those that a person has to approve with a yes for one program.
func cardSteps() []map[string]any {
	key := func(keys ...string) map[string]any { return map[string]any{"do": "key", "keys": keys} }
	return []map[string]any{key("enter"), key("delete"), key("backspace"), key("ctrl", "w"), key("alt", "f4"), {"do": "type", "text": "one\ntwo\nshutdown now\n"}}
}

// TestWideNeedsNoCard: with a yes for the computer Workmate does these steps itself, and nobody
// has to click.
func TestWideNeedsNoCard(t *testing.T) {
	r := newWide(t)
	r.m.set(func() { r.m.cards = true }) // of a DeskDive, if one starts
	r.press(r.id, wire.DeskAll)
	r.may("given", true)
	if got := get(t, r.start("notes")); !got.ok || !strings.Contains(got.text, "No key and no text waits for a yes") {
		t.Fatalf("%+v", got)
	}
	steps := cardSteps()
	if got := r.act(steps...); !got.ok || !strings.Contains(got.text, fmt.Sprintf("Did %d of %d steps", len(steps), len(steps))) {
		t.Errorf("%+v", got)
	}
	r.m.set(func() {
		if len(r.m.steps) != len(steps) || r.m.steps[5].Text != "one\ntwo\nshutdown now\n" || r.m.hands != 1 || r.m.dives != 0 {
			t.Errorf("%d steps, with %d Hands and %d DeskDives", len(r.m.steps), r.m.hands, r.m.dives)
		}
	})
	if !r.m.somebody.marks() {
		t.Error("what another program does counts as input of Workmate")
	}
	if n := r.count(wire.Ask); n != 0 {
		t.Errorf("%d questions", n)
	}
}

// TestOrdinaryKeepsItsCard: with a yes for one program nothing of these steps happens before a yes
// of its own. It is a card of Workmate that asks. Where Workmate cannot notice a person it is still
// that of DeskDive.
func TestOrdinaryKeepsItsCard(t *testing.T) {
	for name, deaf := range map[string]bool{"a card of Workmate": false, "a card of DeskDive": true} {
		t.Run(name, func(t *testing.T) {
			c := newDesk(t)
			c.m.set(func() { c.m.deaf = deaf })
			c.begin(1, 10)
			c.m.set(func() { c.m.cards = true })
			wait := int64(0)
			for i, s := range cardSteps() {
				out := c.use(c.id, map[string]any{"do": "act", "steps": []any{s}})
				eventually(t, "it waits for a yes", func() bool { d := c.state(c.id); return d.State == wire.DeskReview && d.Wait > wait })
				now := c.state(c.id)
				if wait = now.Wait; (now.Press+now.Type == "") != deaf {
					t.Errorf("%v: the page has %+v", s, now)
				}
				c.press(c.id, wire.DeskSkip)
				if got := get(t, out); !strings.Contains(got.text, strings.TrimSuffix(skipped, ".")) {
					t.Errorf("%v: %+v", s, got)
				}
				c.m.set(func() {
					hands, dives := i+2, 0
					if deaf {
						hands, dives = 0, i+2
					}
					if len(c.m.steps) != 0 || c.m.hands != hands || c.m.dives != dives {
						t.Errorf("%v: done %v, with %d Hands and %d DeskDives", s, c.m.steps, c.m.hands, c.m.dives)
					}
				})
			}
			if !deaf && !c.m.somebody.marks() {
				t.Error("what another program does counts as input of Workmate")
			}
		})
	}
	if !strings.Contains(deskTool.Description, "With a yes for one program, the keys Enter") || !strings.Contains(deskTool.Description, "no key and no text waits for a yes") || strings.Contains(deskTool.Description, "at the computer itself") {
		t.Error("the tool does not say when a yes is needed")
	}
}

// TestHandsLookBeforeEachPiece: what may change while a text is typed ends it there. Nothing tells
// the task of it, so this is what Hands asks itself.
func TestHandsLookBeforeEachPiece(t *testing.T) {
	for name, x := range map[string]struct {
		do    func(r *deskRuns)
		hears string
		ends  bool
	}{
		"its commands do not go on by themselves": {func(r *deskRuns) {
			r.a.keep(func(c *Config) {
				c.Folders = slices.Clone(c.Folders)
				for i := range c.Folders {
					c.Folders[i].Always = nil
				}
			})
		}, notWide, true},
		"the switch is off":             {func(r *deskRuns) { r.a.keep(func(c *Config) { c.Desk = false }) }, "switched off", true},
		"Workmate itself is in front":   {func(r *deskRuns) { r.front(2) }, partThere, false},
		"a program of an administrator": {func(r *deskRuns) { r.m.set(func() { r.m.above = 1 }) }, partThere, false},
		"a terminal":                    {func(r *deskRuns) { r.m.set(func() { r.m.class = []string{"ConsoleWindowClass"} }) }, partThere, false},
	} {
		t.Run(name, func(t *testing.T) {
			was := deskEye
			deskEye = 2 * time.Second // so it is not the look beside the typing that sees it first
			defer func() { deskEye = was }()
			r := newWide(t)
			r.press(r.id, wire.DeskAll)
			r.may("given", true)
			r.goesOn("at first", "notes")
			r.m.set(func() { r.m.slow = true })
			out := r.use(r.id, map[string]any{"do": "act", "steps": []any{map[string]any{"do": "type", "text": "a long text"}}})
			eventually(t, "it types", func() bool { return len(r.m.done()) == 1 })
			at := time.Now()
			x.do(r)
			got := get(t, out)
			if took := time.Since(at); took > deskEye/2 {
				t.Errorf("it ends after %v", took)
			}
			if !strings.Contains(got.text, x.hears) {
				t.Errorf("the model hears %+v", got)
			}
			if over := r.a.desks.of(r.id) == nil; over != x.ends {
				t.Errorf("the task is over: %v", over)
			}
			if n := len(r.m.done()); n != 1 {
				t.Errorf("%d steps", n)
			}
		})
	}
}

// TestALockedScreenIsNoWait: the model hears it at once, and the yes stays.
func TestALockedScreenIsNoWait(t *testing.T) {
	r := newWide(t)
	r.press(r.id, wire.DeskAll)
	r.may("given", true)
	r.m.set(func() { r.m.locked = desk.ErrLocked })
	if got := get(t, r.start("notes")); got.ok || !strings.Contains(got.text, "is locked") {
		t.Errorf("at the start: %+v", got)
	}
	r.m.set(func() { r.m.locked = nil })
	if got := get(t, r.start("notes")); !got.ok {
		t.Errorf("after it: %+v", got)
	}
	r.m.somebody.touches() // as who locks it does
	r.m.set(func() { r.m.locked = desk.ErrLocked })
	if got := r.act(click(5, 5)); got.ok || !strings.Contains(got.text, "is locked") || len(r.m.done()) != 0 {
		t.Errorf("during a task: %+v", got)
	}
	r.may("after all of that", true)
}

// The same for a question of a thread, which a person answers in the conversation of
// its coordinator.
func TestTheWindowApprovesNoThreadDuringATask(t *testing.T) {
	c := newDesk(t)
	boss := c.supervisor(c.phone, c.a, c.dir, "c")
	know := func() { // the agent of the test does not say which models there are
		c.a.mu.Lock()
		c.a.usage["c"] = wire.Account{ID: "c", SignedIn: true, Models: []wire.Model{{ID: "m"}}}
		c.a.mu.Unlock()
		c.a.tellAccounts(t.Context())
	}
	eventually(t, "the server knows the model", func() bool {
		know()
		return strings.Contains(get(t, use(c.a, boss, "show_sessions", map[string]any{})).text, "  - m")
	})
	got, _ := c.told(c.phone, boss, true, use(c.a, boss, "start_session", map[string]any{"task": "the hall", "title": "The hall", "place": wire.Direct}))
	thread, _, _ := strings.Cut(strings.TrimPrefix(got.text, "Started as "), ".")
	if !got.ok || !strings.HasPrefix(got.text, "Started as ") {
		t.Fatalf("no thread: %+v", got)
	}
	eventually(t, "the thread is at work", func() bool { return c.a.works.get(thread).Folder != "" && c.a.opt.Agent.Ready(thread, "c", "", nil) })
	type waits struct {
		Asks []struct {
			Session string
			Event   wire.Event
		}
	}
	question := func() (id string, out chan bool) {
		out = make(chan bool, 1)
		go func() { out <- c.a.opt.Agent.Ask(thread, wire.Event{Tool: "Bash", Text: "x", Detail: "x"}) }()
		eventually(t, "the question is with the coordinator", func() bool {
			var list waits
			c.do(c.phone, "GET", "/api/sessions/"+boss+"/waiting", nil, &list)
			if len(list.Asks) == 1 && list.Asks[0].Session == thread {
				id = list.Asks[0].Event.ID
			}
			return id != ""
		})
		return id, out
	}
	press := func(id string, ok bool) int {
		return atHandler(c.win, "POST", "/api/sessions/"+thread+"/answer", map[string]any{"id": id, "ok": ok})
	}
	over := func() {
		eventually(t, "nothing waits", func() bool {
			var list waits
			code, _ := c.do(c.phone, "GET", "/api/sessions/"+boss+"/waiting", nil, &list)
			return code == 200 && len(list.Asks) == 0
		})
	}
	c.begin(1, 10)
	id, out := question()
	if code := press(id, true); code != 403 {
		t.Errorf("approved in the window: %d", code)
	}
	select {
	case ok := <-out:
		t.Fatalf("it is answered: %v", ok)
	default:
	}
	// A message approves nothing, so the window sends one as it does in the thread itself.
	for _, via := range []string{"", boss} {
		if code := atHandler(c.win, "POST", "/api/sessions/"+thread+"/messages", map[string]any{"text": "yes, do that", "via": via}); code != 204 {
			t.Errorf("a message by way of %q: %d", via, code)
		}
	}
	// But what the coordinator left for a person is not for the agent with the mouse.
	leave := func(question string) string {
		t.Helper()
		got := get(t, use(c.a, boss, "leave_choice", map[string]any{"question": question, "options": []string{"Yes", "No"}, "session": thread}))
		if !got.ok || !strings.HasPrefix(got.text, "Left as c") {
			t.Fatalf("no choice: %+v", got)
		}
		id, _, _ := strings.Cut(strings.TrimPrefix(got.text, "Left as "), ".")
		return id
	}
	choice := leave("Red or blue?")
	choose := func() int {
		return atHandler(c.win, "POST", "/api/sessions/"+boss+"/messages", map[string]any{"text": "Yes", "answers": choice})
	}
	if code := choose(); code != 403 {
		t.Errorf("a choice in the window: %d", code)
	}
	if code := atHandler(c.win, "POST", "/api/sessions/"+boss+"/messages", map[string]any{"text": "Yes"}); code != 204 {
		t.Errorf("an ordinary message there: %d", code)
	}
	// Nor is Go on, whatever the page that it presses in says.
	goOn := func() int {
		return atHandler(c.win, "POST", "/api/sessions/"+thread+"/messages", map[string]any{"goOn": "x", "via": boss})
	}
	reached := atomic.Int32{}
	c.loses.Store(func(path string) bool {
		if path == "/api/sessions/"+thread+"/messages" {
			reached.Add(1)
		}
		return false
	})
	if code := goOn(); code != 403 || reached.Load() != 0 {
		t.Errorf("Go on in the window: %d, and the server got %d", code, reached.Load())
	}
	select {
	case ok := <-out:
		t.Fatalf("a message answered it: %v", ok)
	default:
	}
	if code := press(id, false); code != 204 || <-out {
		t.Errorf("a refusal in the window: %d", code)
	}
	over()

	c.a.notice(c.id, wire.Event{Kind: wire.Done})
	eventually(t, "the desktop is free", func() bool { return !c.a.guarded() })
	id, out = question()
	if code := press(id, true); code != 204 || !<-out {
		t.Errorf("after the task: %d", code)
	}
	if code := choose(); code != 204 {
		t.Errorf("a choice after the task: %d", code)
	}
	if code := choose(); code != 409 {
		t.Errorf("the same choice twice: %d", code)
	}
	if code := goOn(); code != 409 || reached.Load() != 1 { // the server refuses it, because nothing waits like that
		t.Errorf("Go on after the task: %d, and the server got %d", code, reached.Load())
	}
	over()
}

func TestStopEndsAStepAtOnce(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 10)
	c.m.set(func() { c.m.slow = true })
	out := c.use(c.id, map[string]any{"do": "act", "steps": []any{click(5, 5), click(6, 6)}})
	eventually(t, "a step", func() bool { return len(c.m.done()) == 1 })
	at := time.Now()
	c.press(c.id, wire.DeskStop)
	if got := get(t, out); got.ok || !strings.Contains(got.text, "The user stopped") || !strings.Contains(got.text, "Did 0 of 2") {
		t.Errorf("%+v", got)
	}
	eventually(t, "it closed", func() bool { return c.m.running() == 0 })
	if d := time.Since(at); d > 2*time.Second {
		t.Errorf("that took %v", d)
	}
	eventually(t, "the page knows", func() bool { return c.state(c.id).State == wire.DeskEnded })
}

func TestAPersonAtTheComputer(t *testing.T) {
	quietFor(t, 2*inTime)
	c := newDesk(t)
	c.begin(1, 10)
	for _, state := range []string{desk.Paused, desk.Stuck} {
		c.m.set(func() { c.m.state = state })
		out := c.use(c.id, map[string]any{"do": "act", "steps": []any{click(5, 5)}})
		eventually(t, "a pause", func() bool { d := c.state(c.id); return d.State == wire.DeskPaused && d.Itself })
		c.press(c.id, wire.DeskResume)
		if got := get(t, out); !got.ok || strings.Contains(got.text, "Did 1") {
			t.Errorf("%s: %+v", state, got)
		}
		eventually(t, "it goes on", func() bool { return c.state(c.id).State == wire.DeskLive })
	}
	c.m.somebody.escapes()
	eventually(t, "Escape twice ends it", func() bool { return c.a.desks.of(c.id) == nil })
	if n := len(c.m.done()); n != 0 {
		t.Errorf("%d steps while a person was at it", n)
	}
}

// TestAPersonWhomOnlyDeskDiveNotices: it says so itself, and has a bar of its own.
func TestAPersonWhomOnlyDeskDiveNotices(t *testing.T) {
	c := newDesk(t)
	c.m.set(func() { c.m.deaf = true })
	c.begin(1, 10)
	step := func(state string) chan result {
		c.m.set(func() { c.m.state = state })
		return c.use(c.id, map[string]any{"do": "act", "steps": []any{click(5, 5)}})
	}
	for _, x := range []struct{ state, shows string }{{desk.Paused, wire.DeskPaused}, {desk.Stuck, wire.DeskStuck}, {desk.Reviewing, wire.DeskReview}} {
		out := step(x.state)
		eventually(t, x.shows, func() bool { return c.state(c.id).State == x.shows })
		c.m.set(func() { c.m.state = "running" }) // with its own bar
		if got := get(t, out); !got.ok || !strings.Contains(got.text, "Did 0 of 1") {
			t.Errorf("%s: %+v", x.state, got)
		}
		// Else the page can still show the last halt, and a word about that one does not count.
		eventually(t, "it goes on", func() bool { return c.state(c.id).State == wire.DeskLive })
		out = step(x.state)
		eventually(t, x.shows, func() bool { return c.state(c.id).State == x.shows })
		word := wire.DeskResume
		if x.state == desk.Reviewing {
			word = wire.DeskSkip
		}
		c.press(c.id, word)
		if got := get(t, out); !got.ok || (word == wire.DeskSkip) != strings.Contains(got.text, "skipped") {
			t.Errorf("%s, then %s: %+v", x.state, word, got)
		}
		eventually(t, "it goes on", func() bool { return c.state(c.id).State == wire.DeskLive })
	}
	if got := get(t, step(desk.Stopped)); got.ok || c.a.desks.of(c.id) != nil {
		t.Errorf("Escape twice: %+v", got)
	}
	if n := len(c.m.done()); n != 0 {
		t.Errorf("%d steps while a person was at it", n)
	}
}

// TestSignFollowsTheTask: who sits at the computer sees that a session uses it, as long as it does,
// and in a pause when it goes on.
func TestSignFollowsTheTask(t *testing.T) {
	quietFor(t, 2*inTime)
	deskBusy = time.Millisecond
	c := newDesk(t)
	says := func(what string, is func(text string) bool) {
		t.Helper()
		eventually(t, "the sign has "+what, func() (ok bool) {
			c.m.set(func() { ok = c.m.sign != nil && !c.m.sign.gone && is(c.m.sign.text) })
			return ok
		})
	}
	same := func(text string) { t.Helper(); says(text, func(is string) bool { return is == text }) }
	gone := func() {
		t.Helper()
		eventually(t, "the sign is gone", func() (ok bool) { c.m.set(func() { ok = c.m.sign.gone }); return ok })
	}
	act := func() chan result {
		return c.use(c.id, map[string]any{"do": "act", "steps": []any{click(5, 5)}})
	}
	c.m.set(func() {
		if c.m.sign != nil {
			t.Error("there is a sign before the yes")
		}
	})
	c.begin(1, 10)
	same(signUses)
	who := c.m.somebody
	who.mu.Lock()
	who.last = time.Now().Add(time.Hour) // is at it all the time
	who.mu.Unlock()
	c.m.set(func() { c.m.state = desk.Paused })
	out := act()
	same(signBusy)
	who.touches()
	says("the seconds", func(is string) bool {
		n := 0
		fmt.Sscanf(is, "Workmate goes on in %d seconds."+signTwice, &n)
		return n > 1 && n <= int(deskQuiet.Seconds())
	})
	c.press(c.id, wire.DeskResume)
	if got := get(t, out); !got.ok {
		t.Errorf("after Go on: %+v", got)
	}
	same(signUses)
	out = c.use(c.id, map[string]any{"do": "act", "steps": cardSteps()[:1]})
	same(signStep)
	c.press(c.id, wire.DeskStop)
	get(t, out)
	gone()

	// Without the hook nobody knows when it goes on, and without a sign the task does.
	c.m.set(func() { c.m.deaf = true })
	c.begin(2, 10)
	same(signUses)
	c.m.set(func() { c.m.state = desk.Stuck })
	out = act()
	same(signWaits)
	c.press(c.id, wire.DeskResume)
	get(t, out)
	c.m.set(func() { c.m.state = desk.Reviewing })
	out = act()
	same(signCard)
	c.press(c.id, wire.DeskSkip)
	get(t, out)
	c.a.notice(c.id, wire.Event{Kind: wire.Done})
	gone()
	c.m.set(func() { c.m.deaf, c.m.bare = false, true })
	c.begin(3, 10)
	if got := c.act(click(5, 5)); !got.ok || !strings.Contains(got.text, "Did 1 of 1") {
		t.Errorf("without a sign: %+v", got)
	}
}

func TestOneSessionAtATime(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 10)
	other := c.session(c.phone, c.a, c.dir, "c")
	start := map[string]any{"do": "start", "program": "mail", "task": "look something up"}
	taken := func() {
		t.Helper()
		eventually(t, "it says who has it", func() bool {
			d := c.state(other)
			return d.State == wire.DeskTaken && d.By == c.id
		})
	}
	out := c.use(other, start)
	taken()
	c.press(other, wire.DeskStop)
	if got := get(t, out); got.ok || c.a.desks.of(c.id) == nil {
		t.Errorf("go on without it: %+v", got)
	}
	eventually(t, "the page shows no more that it waits", func() bool { return c.state(other).State == "" })
	out = c.use(other, start)
	taken()
	c.press(other, wire.DeskTake)
	q := c.ask(c.phone, other, 1)
	if c.a.desks.of(c.id) != nil {
		t.Error("two sessions have the desktop")
	}
	c.answer(c.phone, other, q.ID, true)
	if got := get(t, out); !got.ok {
		t.Errorf("%+v", got)
	}
	if got := c.act(click(5, 5)); got.ok || len(c.m.done()) != 0 {
		t.Errorf("the first one goes on: %+v", got)
	}
	// Without a person who decides, it waits until the desktop is free.
	first := c.use(c.id, map[string]any{"do": "start", "program": "notes", "task": "go on"})
	eventually(t, "the first one waits", func() bool { return c.state(c.id).State == wire.DeskTaken })
	if got := get(t, c.use(other, map[string]any{"do": "stop"})); !got.ok {
		t.Errorf("%+v", got)
	}
	c.answer(c.phone, c.id, c.ask(c.phone, c.id, 2).ID, false)
	if got := get(t, first); got.ok || !strings.Contains(got.text, "did not approve") {
		t.Errorf("%+v", got)
	}
	if c.m.most != 1 {
		t.Errorf("%d drivers at once", c.m.most)
	}
}

func TestWhatTheModelGets(t *testing.T) {
	if wire.DeskUse != "mcp__workmate__"+deskTool.Name {
		t.Error("the server knows the tool by another name")
	}
	x := agent.Account{Kind: wire.Own, Sees: []string{"a-1"}}
	if !sees(x, "a-1") || sees(x, "b") || sees(x, "") || !sees(agent.Account{Kind: wire.Claude}, "") {
		t.Error("which models read pictures")
	}
	if got := sayDesk(json.RawMessage(`{"do":"act","steps":[{"do":"click","about":"open the list"},{"do":"type","text":"Bakery"},{"do":"key","keys":["ctrl","s"]}]}`)); got != "open the list, type Bakery, press ctrl+s" {
		t.Error(got)
	}
}

// goOn lets agents go on by themselves. Far is on already then, because the app
// connects again when that changes, and an answer can come in between.
func (c *deskCase) goOn() {
	c.t.Helper()
	c.a.keep(func(x *Config) { x.Far = true })
	if err := c.a.SetMode(wire.ModeAuto, nil); err != nil {
		c.t.Fatal(err)
	}
}

// deskRuns asks for programs one after the other, and counts the questions.
type deskRuns struct {
	*deskCase
	asked int
}

func (r *deskRuns) start(program string) chan result {
	return r.use(r.id, map[string]any{"do": "start", "program": program, "task": "fill in a field"})
}

func (r *deskRuns) asks(when, program string, answer map[string]any) {
	r.t.Helper()
	r.asked++
	out := r.start(program)
	q := r.ask(r.phone, r.id, r.asked)
	if q.Tool != wire.DeskTool || q.Keep != wire.ThisSession || !strings.EqualFold(q.Text, program) {
		r.t.Errorf("%s: %+v", when, q)
	}
	answer["id"] = q.ID
	if code, text := r.do(r.phone, "POST", "/api/sessions/"+r.id+"/answer", answer, nil); code != 204 {
		r.t.Fatal(when, code, text)
	}
	if got := get(r.t, out); got.ok != answer["ok"] {
		r.t.Fatalf("%s: %+v", when, got)
	}
}

func (r *deskRuns) goesOn(when, program string) {
	r.t.Helper()
	if got := get(r.t, r.start(program)); !got.ok || r.count(wire.Ask) != r.asked {
		r.t.Fatalf("%s: %+v, %d questions", when, got, r.count(wire.Ask))
	}
}

func (r *deskRuns) over() {
	r.t.Helper()
	eventually(r.t, "it closed", func() bool { return r.m.running() == 0 })
}

func (r *deskRuns) ends() {
	r.t.Helper()
	r.a.notice(r.id, wire.Event{Kind: wire.Done})
	r.over()
}

func (r *deskRuns) let(session, account string, p desk.Program) bool {
	_, ok := r.a.desks.let(session, account, p, r.m.Now())
	return ok
}

func answerRefuse() map[string]any { return map[string]any{"ok": false} }
func answerRun() map[string]any    { return map[string]any{"ok": true, "minutes": 10} }
func answerRest() map[string]any   { return map[string]any{"ok": true, "keep": wire.ThisSession} }

// TestHoursForAProgram: they count over the runs, for that program, and not a
// minute longer.
func TestHoursForAProgram(t *testing.T) {
	c := newDesk(t)
	notes := c.m.window(0).Program
	r := &deskRuns{deskCase: c}
	start, asks, goesOn, over, ends, let := r.start, r.asks, r.goesOn, r.over, r.ends, r.let
	later := func(d time.Duration) { c.m.set(func() { c.m.later = d }) }

	asks("for two hours", "notes", map[string]any{"ok": true, "keep": wire.ThisSession, "minutes": 120})
	ends()
	goesOn("within the hours", "notes")
	later(31 * time.Minute)
	if got := c.act(click(5, 5)); got.ok {
		t.Errorf("one task goes on for more than 30 minutes: %+v", got)
	}
	over()
	later(110 * time.Minute)
	goesOn("near the end", "notes")
	if x := c.a.desks.of(c.id); x == nil || x.until.Sub(c.m.Now()) > 10*time.Minute {
		t.Error("the last task goes on after the hours")
	}
	ends()
	asks("another program within the hours", "mail", answerRefuse())
	later(121 * time.Minute)
	if let(c.id, "c", notes) {
		t.Error("it counts after the hours")
	}
	asks("after the hours", "notes", answerRefuse())
	later(0)
	c.a.forgetYes(c.id)
	r.asked++
	odd := start("notes")
	id := c.ask(c.phone, c.id, r.asked).ID
	for _, answer := range []map[string]any{{"keep": wire.ThisSession, "minutes": 90}, {"keep": wire.ThisSession, "minutes": 25 * 60}, {"keep": wire.ThisSession, "minutes": -60}, {"keep": wire.ThisSession, "minutes": 10}, {"minutes": 120}} {
		answer["id"], answer["ok"] = id, true
		if code, _ := c.do(c.phone, "POST", "/api/sessions/"+c.id+"/answer", answer, nil); code != 400 {
			t.Errorf("%v: %d", answer, code)
		}
	}
	// The window goes past the server, so the app looks at it too.
	if code := atHandler(c.win, "POST", "/api/sessions/"+c.id+"/answer", map[string]any{"id": id, "ok": true, "keep": wire.ThisSession, "minutes": 25 * 60}); code != 204 {
		t.Fatalf("in the window: %d", code)
	}
	if got := get(t, odd); !got.ok || let(c.id, "c", notes) {
		t.Errorf("a time that is no choice counts for more than one run: %+v", got)
	}
	ends()
}

// TestAYesForTheRestOfTheSession: only a person who chooses that gives it, for
// one program. This tries to use it where it should not count.
func TestAYesForTheRestOfTheSession(t *testing.T) {
	c := newDesk(t)
	notes, mail := c.m.window(0).Program, c.m.window(1).Program
	r := &deskRuns{deskCase: c}
	start, asks, goesOn, over, ends, let := r.start, r.asks, r.goesOn, r.over, r.ends, r.let
	asks("at first", "notes", answerRefuse())
	asks("after a no", "notes", answerRun())
	ends()
	asks("after a yes for one run", "notes", map[string]any{"ok": true}) // without a word about how long
	ends()
	if let(c.id, "c", notes) {
		t.Fatal("a yes for one run counts for the session")
	}
	asks("in the next run", "notes", answerRest())
	asks("another program", "mail", answerRun())
	ends()
	asks("another program in the next run", "mail", answerRefuse())
	if got := c.act(click(5, 5)); got.ok {
		t.Errorf("a step without start: %+v", got)
	}
	goesOn("in a later turn", "notes")
	c.m.set(func() { c.m.later = 31 * time.Minute })
	if got := c.act(click(5, 5)); got.ok {
		t.Errorf("after the time: %+v", got)
	}
	c.m.set(func() { c.m.later = 0 })
	over()
	goesOn("after the time", "notes")
	for _, name := range []string{"Workmate", "cmd", "Prompt"} {
		if got := get(t, start(name)); got.ok {
			t.Errorf("%s was started", name)
		}
	}

	// It is of this session and this account.
	get(t, c.use(c.id, map[string]any{"do": "stop"}))
	over()
	other := c.session(c.phone, c.a, c.dir, "c")
	out := c.use(other, map[string]any{"do": "start", "program": "notes", "task": "x"})
	q := c.ask(c.phone, other, 1)
	c.answer(c.phone, other, q.ID, false)
	if got := get(t, out); got.ok || let(c.id, "o", notes) || let(other, "c", notes) || let(c.id, "c", mail) {
		t.Errorf("another one has it too: %+v", got)
	}

	for _, x := range []struct {
		name string
		do   func()
	}{
		{"Stop on the page", func() { c.press(c.id, wire.DeskStop) }},
		{"Stop of the session", func() { c.a.deskTurn(c.id, true) }},
		{"the switch", func() { c.a.SetDesk(false); c.a.SetDesk(true) }},
		{"never", func() { c.right("c", wire.No); c.right("c", wire.Asks) }},
		{"Escape twice between two steps", func() {
			c.m.somebody.escapes()
			eventually(t, "it ended", func() bool { return c.a.desks.of(c.id) == nil })
		}},
		{"Escape twice and the end of the turn", func() {
			c.m.somebody.escapes()
			c.a.notice(c.id, wire.Event{Kind: wire.Done})
		}},
		{"Escape twice and stop", func() {
			c.m.somebody.escapes()
			get(t, c.use(c.id, map[string]any{"do": "stop"}))
		}},
	} {
		goesOn("before "+x.name, "notes")
		x.do()
		over()
		asks("after "+x.name, "notes", answerRest())
	}
	c.a.deskTurn(c.id, true)
	over()

	// In the window of the computer it can be chosen too, but never for good.
	r.asked++
	out = start("notes")
	q = c.ask(c.phone, c.id, r.asked)
	if code := atHandler(c.win, "POST", "/api/sessions/"+c.id+"/answer", map[string]any{"id": q.ID, "ok": true, "keep": wire.Always}); code != 409 {
		t.Errorf("for good: %d", code)
	}
	if code := atHandler(c.win, "POST", "/api/sessions/"+c.id+"/answer", map[string]any{"id": q.ID, "ok": true, "keep": wire.ThisSession}); code != 204 {
		t.Fatalf("in the window: %d", code)
	}
	if got := get(t, out); !got.ok || !let(c.id, "c", notes) || len(c.a.works.get(c.id).Allow) != 0 {
		t.Errorf("in the window: %+v", got)
	}
	c.a.deskTurn(c.id, true)
	over()

	// A yes that comes when the turn is over is none for the session either.
	r.asked++
	late := start("notes")
	q = c.ask(c.phone, c.id, r.asked)
	c.a.notice(c.id, wire.Event{Kind: wire.Done})
	c.a.answeredFor(c.id, q.ID, true, false, 0, wire.ThisSession)
	if got := get(t, late); got.ok || let(c.id, "c", notes) {
		t.Errorf("a late yes: %+v", got)
	}

	asks("before a restart", "notes", answerRest())
	c.again()
	if code, text := c.do(c.phone, "POST", "/api/sessions/"+c.id+"/messages", map[string]string{"text": "and the next field"}, nil); code != 204 {
		t.Fatal(code, text)
	}
	c.needsYes(r.asked + 1)
}

func TestAutoModeStillAsksForTheDesktop(t *testing.T) {
	c := newDesk(t)
	if err := c.a.Change("me", true, true, wire.Change{Folder: c.dir, Account: "c", What: wire.Always, Allow: "auto", To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	for _, what := range []string{wire.Net, wire.Push} { // it does not count with one on ask
		if err := c.a.Change("me", true, true, wire.Change{Folder: c.dir, Account: "c", What: what, To: wire.Yes}); err != nil {
			t.Fatal(err)
		}
	}
	if !c.a.auto(c.a.works.get(c.id)) {
		t.Fatal("it is not in auto mode")
	}
	c.begin(1, 10) // waits for the question
	c.a.notice(c.id, wire.Event{Kind: wire.Done})
	c.begin(2, 10) // and again for the next run
}

// again stops the app and starts it on the same folder.
func (c *deskCase) again() {
	c.t.Helper()
	c.stop()
	if n := c.m.running(); n != 0 {
		c.t.Errorf("%d drivers outlive the app", n)
	}
	c.a, c.stop = c.boot("pc", c.home, c.m)
}

func (c *deskCase) count(kind string) (n int) {
	for _, ev := range c.events(c.phone, c.id) {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

// needsYes looks whether the agent, at work again, can do nothing before a new
// question, and also not after a no.
func (c *deskCase) needsYes(number int) {
	c.t.Helper()
	eventually(c.t, "it is at work", func() bool { return c.a.atWork(c.id) })
	before := len(c.m.done())
	c.m.set(func() { c.m.most = 0 })
	if got := c.act(click(5, 5)); got.ok || !strings.Contains(got.text, "no approved task") {
		c.t.Errorf("act: %+v", got)
	}
	if got := get(c.t, c.use(c.id, map[string]any{"do": "look"})); got.ok {
		c.t.Errorf("look: %+v", got)
	}
	out := c.use(c.id, map[string]any{"do": "start", "program": "notes", "task": "go on"})
	q := c.ask(c.phone, c.id, number)
	if q.Tool != wire.DeskTool {
		c.t.Errorf("%+v", q)
	}
	c.m.set(func() {
		if c.m.most != 0 {
			c.t.Error("DeskDive started before the yes")
		}
	})
	if code, text := c.answer(c.phone, c.id, q.ID, false); code != 204 {
		c.t.Fatal(code, text)
	}
	if got := get(c.t, out); got.ok {
		c.t.Errorf("after a no: %+v", got)
	}
	if n := len(c.m.done()); n != before {
		c.t.Errorf("%d steps without a yes", n-before)
	}
}

// TestARestartEndsATask: the server did not hear here that the turn used the
// desktop, so that goes on by itself. The app that approved it is gone.
func TestARestartEndsATask(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 30)
	old := c.ask(c.phone, c.id, 1)
	if got := c.act(click(5, 5)); !got.ok {
		t.Fatalf("%+v", got)
	}
	c.again()
	eventually(t, "the turn goes on", func() bool { return c.count(wire.User) == 2 })
	if code, _ := c.do(c.phone, "POST", "/api/sessions/"+c.id+"/answer", map[string]any{"id": old.ID, "ok": true, "minutes": 30}, nil); code == 204 {
		t.Errorf("the old question again: %d", code)
	}
	if c.a.answeredFor(c.id, old.ID, true, false, 30, "") {
		t.Error("the old yes counts in the new app")
	}
	c.needsYes(2)
}

// TestARestartInAStep: nobody knows how far the step got, so not even the turn
// goes on by itself. A message that was kept meanwhile gets no desktop either.
func TestARestartInAStep(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 30)
	c.a.opt.Agent.Emit(c.id, wire.Event{Kind: wire.Tool, ID: "t1", Tool: wire.DeskUse, Text: "click", At: time.Now().UnixMilli()})
	eventually(t, "the step shows", func() bool { return c.count(wire.Tool) == 1 })
	c.m.set(func() { c.m.slow = true })
	out := c.use(c.id, map[string]any{"do": "act", "steps": []any{click(5, 5), click(6, 6)}})
	eventually(t, "a step", func() bool { return len(c.m.done()) == 1 })
	if code, text := c.do(c.phone, "POST", "/api/sessions/"+c.id+"/messages", map[string]string{"text": "and the next field"}, nil); code != 204 {
		t.Fatal(code, text)
	}
	eventually(t, "the message is kept", func() bool { c.a.held.mu.Lock(); defer c.a.held.mu.Unlock(); return len(c.a.held.all) == 1 })
	emit, told := c.a.opt.Agent.Emit, make(chan struct{})
	id := c.id
	go func() { // as for Codex: Workmate itself tells what came of a step, also of one that it cuts off
		got := <-out
		emit(id, wire.Event{Kind: wire.Result, ID: "t1", OK: got.ok, Text: got.text, At: time.Now().UnixMilli()})
		out <- got
		close(told)
	}()
	c.again()
	<-told
	c.m.set(func() { c.m.slow = false })
	if got := get(t, out); got.ok || len(c.m.done()) != 1 {
		t.Errorf("%+v, %d steps", got, len(c.m.done()))
	}
	eventually(t, "it is marked", func() bool {
		return slices.ContainsFunc(c.events(c.phone, c.id), func(ev wire.Event) bool { return ev.Kind == wire.Stopped && ev.Cut == wire.CutOpen })
	})
	c.needsYes(2)
	if n := c.count(wire.User); n != 2 {
		t.Errorf("the turn went on by itself: %d messages", n)
	}
}

// TestTheStopOfTheSessionEndsTheTask: that one names the message it is about.
func TestTheStopOfTheSessionEndsTheTask(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 30)
	c.m.set(func() { c.m.slow = true })
	out := c.use(c.id, map[string]any{"do": "act", "steps": []any{click(5, 5), click(6, 6)}})
	eventually(t, "a step", func() bool { return len(c.m.done()) == 1 })
	at := time.Now()
	if code, text := c.do(c.phone, "POST", "/api/sessions/"+c.id+"/stop", nil, nil); code != 204 {
		t.Fatal(code, text)
	}
	if got := get(t, out); got.ok || !strings.Contains(got.text, "The user stopped") {
		t.Errorf("%+v", got)
	}
	eventually(t, "it closed", func() bool { return c.m.running() == 0 })
	if d := time.Since(at); d > 2*time.Second {
		t.Errorf("that took %v", d)
	}
	if got := c.act(click(5, 5)); got.ok || len(c.m.done()) != 1 {
		t.Errorf("after the stop: %+v", got)
	}
}

// TestNoStepThatCannotBeWrittenDown: that holds for commands, and for the desktop too.
func TestNoStepThatCannotBeWrittenDown(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 30)
	room := c.full(c.a, c.id)
	if got := c.act(click(5, 5)); got.ok || !strings.Contains(got.text, "write down") || len(c.m.done()) != 0 {
		t.Errorf("%+v, %d steps", got, len(c.m.done()))
	}
	room()
	if got := c.act(click(5, 5)); !got.ok || len(c.m.done()) != 1 {
		t.Errorf("once all is written down: %+v, %d steps", got, len(c.m.done()))
	}
}

// TestNoRuleForFewerQuestionsLetsATaskStart: all that a person can switch on,
// and a yes for a kind of thing, are no yes for the desktop.
func TestNoRuleForFewerQuestionsLetsATaskStart(t *testing.T) {
	c := newDesk(t)
	for _, k := range []string{kinds.Auto, kinds.Any, "tool mcp__workmate__" + deskTool.Name, "tool " + deskTool.Name} {
		if err := c.a.Change("me", true, true, wire.Change{Folder: c.dir, Account: "c", What: wire.Always, Allow: k, To: wire.Yes}); err != nil {
			t.Logf("%s cannot be switched on: %v", k, err)
		}
		c.a.works.change(c.id, func(w *work) { w.Allow = append(slices.Clone(w.Allow), "c "+k) })
	}
	for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
		if err := c.a.Change("me", true, true, wire.Change{Folder: c.dir, Account: "c", What: what, To: wire.Yes}); err != nil {
			t.Fatal(err)
		}
	}
	// All commands can only go on once those rights are there.
	if err := c.a.Change("me", true, true, wire.Change{Folder: c.dir, Account: "c", What: wire.Always, Allow: kinds.Any, To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	if w := c.a.works.get(c.id); !c.a.free(w) || !c.a.auto(w) || !c.a.hasAll(w) {
		t.Fatal("not all commands go on by themselves")
	}
	refuses := folder(t, c.home, "refuses")
	linkDirect(t, c.a, refuses)
	if err := c.a.Change("me", true, false, wire.Change{Folder: refuses, Account: "c", What: wire.Desk, To: wire.Asks}); err != nil {
		t.Fatal(err)
	}
	there := c.session(c.phone, c.a, refuses, "c")
	if err := c.a.mayDesk(c.a.works.get(there)); err != nil {
		t.Fatal(err)
	}
	if err := c.a.Change("me", true, false, wire.Change{Folder: refuses, Account: "c", What: wire.Who, To: wire.No}); err != nil {
		t.Fatal(err)
	}
	for number := 1; number <= 4; number++ { // no yes is kept for the next one
		if number == 3 { // the setting of the computer gives no more than those
			c.goOn()
			if w := c.a.works.get(c.id); c.a.mode() != wire.ModeAuto || !c.a.Config().Chosen || !c.a.free(w) {
				t.Fatal("agents do not go on by themselves")
			}
		}
		if got := get(t, c.use(there, map[string]any{"do": "start", "program": "notes", "task": "fill in a field"})); got.ok || !strings.Contains(got.text, "this account may not work") {
			t.Errorf("%d: where the account may not work: %+v", number, got)
		}
		out := c.use(c.id, map[string]any{"do": "start", "program": "notes", "task": "fill in a field"})
		q := c.ask(c.phone, c.id, number)
		if len(q.Kinds) != 0 || c.m.running() != 0 {
			t.Errorf("%+v", q)
		}
		if code := atHandler(c.win, "POST", "/api/sessions/"+c.id+"/answer", map[string]any{"id": q.ID, "ok": true, "keep": wire.Always}); code != 409 {
			t.Errorf("a yes for always: %d", code)
		}
		if code, text := c.do(c.phone, "POST", "/api/sessions/"+c.id+"/answer", map[string]any{"id": q.ID, "ok": true}, nil); code != 204 {
			t.Fatal(code, text)
		}
		if got := get(t, out); !got.ok {
			t.Fatalf("%+v", got)
		}
		if got := get(t, c.use(c.id, map[string]any{"do": "stop"})); !got.ok {
			t.Errorf("%+v", got)
		}
	}
	if n := len(c.m.done()); n != 0 {
		t.Errorf("%d steps", n)
	}
	// The switch counts for each folder and account that may work there.
	fresh := folder(t, c.home, "fresh")
	linkDirect(t, c.a, fresh)
	if err := c.a.mayDesk(work{Folder: fresh, Account: "c", Place: wire.Direct}); err != nil {
		t.Errorf("in a new folder: %v", err)
	}
	if err := c.a.mayDesk(c.a.works.get(there)); err == nil || !strings.Contains(err.Error(), "did not let this account") {
		t.Errorf("where the account may not work: %v", err)
	}
	if err := c.a.mayDesk(work{Folder: c.dir, Account: "o", Place: wire.Direct}); err == nil || !strings.Contains(err.Error(), "read pictures") {
		t.Errorf("an own model that nobody ticked: %v", err)
	}
	// Who may leave the sandbox gets commands on this computer, not its desktop.
	w := c.a.works.get(c.id)
	w.Place, w.Out = wire.Sandbox, w.Account+" "+w.Real
	if err := c.a.mayDesk(w); err == nil || !strings.Contains(err.Error(), "sandbox") {
		t.Errorf("let out of the sandbox: %v", err)
	}
}

// TestTheEndOfATurnWaitsForNothing: whoever tells of it has the lock of the
// agent, and a start of DeskDive that completes holds that of the task and wants
// the one of the agent. If each waits for the other, every session hangs.
func TestTheEndOfATurnWaitsForNothing(t *testing.T) {
	c := newDesk(t)
	for i, end := range []func(){func() { c.a.notice(c.id, wire.Event{Kind: wire.Done}) }, func() { c.a.notice(c.id, wire.Event{Kind: wire.Stopped}) }, func() { c.a.deskTurn(c.id, true) }} {
		c.begin(i+1, 10)
		x := c.a.desks.of(c.id)
		x.mu.Lock() // as at the end of drive
		told := make(chan struct{})
		go func() { end(); close(told) }()
		select {
		case <-told:
		case <-time.After(5 * time.Second):
			t.Errorf("%d: the agent waits for the desktop", i)
		}
		if c.a.desks.of(c.id) != nil {
			t.Errorf("%d: the next turn still has it", i)
		}
		x.mu.Unlock()
		<-told
		eventually(t, "it closed", func() bool { return c.m.running() == 0 && !c.a.guarded() })
	}
}

// TestAYesIsForOneTurn: a message that was kept, or one of a coordinator, would
// go on with it while nobody looks.
func TestAYesIsForOneTurn(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 30)
	c.m.set(func() { c.m.slow = true })
	out := c.use(c.id, map[string]any{"do": "act", "steps": []any{click(5, 5), click(6, 6)}})
	eventually(t, "a step", func() bool { return len(c.m.done()) == 1 })
	c.a.notice(c.id, wire.Event{Kind: wire.Done})
	if got := c.act(click(5, 5)); got.ok || !strings.Contains(got.text, "no approved task") {
		t.Errorf("in the next turn: %+v", got)
	}
	if got := get(t, out); got.ok || !strings.Contains(got.text, "Did 0 of 2") || !strings.Contains(got.text, "The turn ended") {
		t.Errorf("the step that ran: %+v", got)
	}
	eventually(t, "it closed, and the page shows nothing", func() bool { return c.m.running() == 0 && c.state(c.id).State == "" })

	// Nor does a yes count that comes when the turn that asked is over.
	late := c.use(c.id, map[string]any{"do": "start", "program": "notes", "task": "go on"})
	q := c.ask(c.phone, c.id, 2)
	c.a.notice(c.id, wire.Event{Kind: wire.Done})
	c.a.answeredFor(c.id, q.ID, true, false, 30, "")
	if got := get(t, late); got.ok || !strings.Contains(got.text, "The turn ended") {
		t.Errorf("a late yes: %+v", got)
	}
	if c.a.desks.of(c.id) != nil || len(c.m.done()) != 1 {
		t.Errorf("%d steps", len(c.m.done()))
	}
}

// silent makes that the server answers nothing. With cut the connection breaks
// as well; without it only the silence tells.
func (c *deskCase) silent(cut bool) (back func()) {
	c.network.mu.Lock()
	if cut {
		c.hs.CloseClientConnections()
	}
	return c.network.mu.Unlock
}

// watch opens the page on the phone.
func (c *deskCase) watch() {
	c.t.Helper()
	page, err := c.phone.Get("http://workmate/api/live")
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { page.Body.Close() })
}

func TestNoStepWhileNobodyCanWatch(t *testing.T) {
	for name, cut := range map[string]bool{"the connection broke": true, "the server is silent": false} {
		t.Run(name, func(t *testing.T) {
			c := newDesk(t)
			c.begin(1, 10)
			task := c.a.desks.of(c.id)
			shows := func() bool {
				code, _ := c.do(c.phone, "GET", "/api/sessions/"+c.id+"/screen", nil, nil)
				return c.state(c.id).State == wire.DeskLive && (code == 200 || !cut)
			}
			c.watch()
			eventually(t, "the live picture", func() bool {
				code, _ := c.do(c.phone, "GET", "/api/sessions/"+c.id+"/screen", nil, nil)
				return code == 200
			})
			back := c.silent(cut)
			eventually(t, "the app knows", func() bool { return c.a.alone(task) })
			out := c.use(c.id, map[string]any{"do": "act", "steps": []any{click(5, 5), click(6, 6)}})
			select {
			case got := <-out:
				t.Errorf("it goes on: %+v", got)
			case <-time.After(300 * time.Millisecond):
			}
			if n := len(c.m.done()); n != 0 {
				t.Errorf("%d steps while nobody could watch", n)
			}
			back()
			if cut {
				c.watch()
			}
			if got := get(t, out); !got.ok || c.a.desks.of(c.id) != task {
				t.Errorf("after it is back: %+v", got)
			}
			eventually(t, "the page shows the bar and the picture again", shows)
			if got := c.act(click(5, 5)); !got.ok || !strings.Contains(got.text, "Did 1 of 1") {
				t.Errorf("after it is back: %+v", got)
			}
		})
	}
}

// TestThePageShowsThePauseAgain: a person who comes back to the page finds the task
// where it was. Go on does not wait for the time after which it goes on by itself.
func TestThePageShowsThePauseAgain(t *testing.T) {
	// Each of them waits until the app notices a break, and then until it is connected again.
	for name, cut := range map[string]bool{"the connection broke": true, "the server is silent": false} {
		for _, x := range []struct {
			state, shows, after string
			deaf                bool // so it is DeskDive that works
		}{{desk.Paused, wire.DeskPaused, wire.DeskPaused, false}, {desk.Stuck, wire.DeskPaused, wire.DeskPaused, false},
			{desk.Paused, wire.DeskPaused, wire.DeskPaused, true}, {desk.Stuck, wire.DeskStuck, wire.DeskStuck, true}, {desk.Reviewing, wire.DeskReview, wire.DeskPaused, true}} {
			sideBySide(t, strings.ReplaceAll(fmt.Sprintf("%s, %s, without a hook %v", name, x.state, x.deaf), " ", "-"), func(t *testing.T) {
				quietFor(t, 2*inTime)
				c := newDesk(t)
				c.m.set(func() { c.m.deaf = x.deaf })
				c.begin(1, 10)
				task := c.a.desks.of(c.id)
				c.m.set(func() { c.m.state = x.state })
				out := c.use(c.id, map[string]any{"do": "act", "steps": []any{click(5, 5)}})
				eventually(t, "it waits for a person", func() bool { return c.state(c.id).State == x.shows })
				for range 2 {
					back := c.silent(cut)
					eventually(t, "the app knows", func() bool { return c.a.alone(task) })
					back()
					eventually(t, "the connection is back", func() bool { return !c.a.alone(task) })
					eventually(t, "the page shows the pause again", func() bool { return c.state(c.id).State == x.after })
				}
				if len(out) != 0 || len(c.m.done()) != 0 || c.a.desks.of(c.id) != task {
					t.Errorf("before Go on: %d replies, %d steps", len(out), len(c.m.done()))
				}
				c.press(c.id, wire.DeskResume)
				if got := get(t, out); !got.ok || strings.Contains(got.text, "Did 1") || len(c.m.done()) != 0 {
					t.Errorf("after Go on: %+v", got)
				}
			})
		}
	}
}

// TestATextWaitsForGoOnAfterABreak goes the whole way through the server. A person can let it go
// on before it does so by itself.
func TestATextWaitsForGoOnAfterABreak(t *testing.T) {
	quietFor(t, 2*inTime)
	for name, cut := range map[string]bool{"the connection broke": true, "the server is silent": false} {
		t.Run(name, func(t *testing.T) {
			c := newDesk(t)
			c.begin(1, 10)
			task := c.a.desks.of(c.id)
			c.m.set(func() { c.m.slow = true })
			out := c.use(c.id, map[string]any{"do": "act", "steps": []any{map[string]any{"do": "type", "text": "a long text"}, click(5, 5)}})
			eventually(t, "it types", func() bool { return len(c.m.done()) == 1 })
			back := c.silent(cut)
			eventually(t, "DeskDive is gone", func() bool { return c.m.running() == 0 })
			back()
			eventually(t, "the page shows the pause", func() bool {
				now := c.state(c.id)
				return now.State == wire.DeskPaused && now.Now == serverBroke
			})
			if len(out) != 0 || c.m.running() != 0 || c.a.desks.of(c.id) != task {
				t.Errorf("before Go on: %d replies, %d drivers", len(out), c.m.running())
			}
			eventually(t, "the connection is back", func() bool { return !c.a.alone(task) })
			c.press(c.id, wire.DeskResume)
			if got := get(t, out); !got.ok || !strings.Contains(got.text, "Step 1 was done in part") || len(c.m.done()) != 1 {
				t.Errorf("after Go on: %+v, %d steps", got, len(c.m.done()))
			}
		})
	}
}

func TestATaskEndsWhenNobodyCanWatch(t *testing.T) {
	was := deskLone
	deskLone = time.Second
	t.Cleanup(func() { deskLone = was })
	c := newDesk(t)
	c.begin(1, 10)
	out := c.use(c.id, map[string]any{"do": "act", "steps": cardSteps()[:1]})
	eventually(t, "it waits for a yes", func() bool { return c.state(c.id).State == wire.DeskReview })
	back := c.silent(true)
	at := time.Now()
	eventually(t, "DeskDive is gone", func() bool { return c.m.running() == 0 })
	if got := get(t, out); got.ok || !strings.Contains(got.text, "gone for too long") {
		t.Errorf("%+v", got)
	}
	if took := time.Since(at); took > 4*time.Second || c.a.desks.of(c.id) != nil || c.a.guarded() {
		t.Errorf("it lasted %v", took)
	}
	back()
	eventually(t, "the page says that it stopped", func() bool { return c.state(c.id).State == wire.DeskEnded })
	if got := c.act(click(5, 5)); got.ok || len(c.m.done()) != 0 {
		t.Errorf("after it is back: %+v", got)
	}
}

// letsGoOn is a person who may have taken over, and lets the task go on.
func (c *deskCase) letsGoOn(out chan result) {
	c.t.Helper()
	eventually(c.t, "it waits for Go on", func() bool { return c.state(c.id).State == wire.DeskPaused && c.m.running() == 0 })
	front := 0
	c.m.set(func() { front = c.m.front })
	if len(out) != 0 || front != 1 || c.a.desks.of(c.id) == nil {
		c.t.Errorf("before Go on: %d replies, window %d in front", len(out), front)
	}
	c.press(c.id, wire.DeskResume)
}

func TestTypingWatchesTheWindow(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 10)
	c.m.set(func() { c.m.slow = true })
	out := c.use(c.id, map[string]any{"do": "act", "steps": []any{map[string]any{"do": "type", "text": "a long text"}, click(5, 5)}})
	eventually(t, "it types", func() bool { return len(c.m.done()) == 1 })
	c.m.set(func() { c.m.front = 1 }) // Mail comes to the front
	c.letsGoOn(out)
	if got := get(t, out); !got.ok || !strings.Contains(got.text, "Step 1 was done in part") || len(c.m.done()) != 1 {
		t.Errorf("%+v, %d steps", got, len(c.m.done()))
	}
	c.m.set(func() { c.m.slow = false; c.m.front, c.m.fixed = 1, true })
	if got := get(t, c.use(c.id, map[string]any{"do": "look"})); got.ok || !strings.Contains(got.text, "does not come to the front") {
		t.Errorf("a program that stays behind: %+v", got)
	}
	c.m.set(func() { c.m.fixed = false })
	if got := get(t, c.use(c.id, map[string]any{"do": "look"})); !got.ok || c.m.most != 1 {
		t.Errorf("%d drivers: %+v", c.m.most, got)
	}
}

// TestATaskGoesOnAfterAStepThatWaited for a click on the card of DeskDive: only that step ends when another window
// comes to the front, and the model looks again first.
func TestATaskGoesOnAfterAStepThatWaited(t *testing.T) {
	c := newDesk(t)
	c.m.set(func() { c.m.deaf = true })
	c.begin(1, 10)
	for _, s := range []map[string]any{{"do": "type", "text": "a long text"}, {"do": "key", "keys": []string{"enter"}}} {
		c.m.set(func() { c.m.state = desk.Reviewing })
		out := c.use(c.id, map[string]any{"do": "act", "steps": []any{s, click(5, 5)}})
		eventually(t, "it waits for a click", func() bool { return c.state(c.id).State == wire.DeskReview })
		c.m.set(func() { c.m.front = 1 }) // Mail comes to the front
		c.letsGoOn(out)
		if got := get(t, out); !got.ok || !strings.Contains(got.text, "Did 0 of 2") || !strings.Contains(got.text, "another window came to the front") {
			t.Errorf("%v: %+v", s["do"], got)
		}
		if got := c.act(click(5, 5)); !got.ok || !strings.Contains(got.text, "Did 1 of 1") || c.m.most != 1 {
			t.Errorf("after %v, %d drivers: %+v", s["do"], c.m.most, got)
		}
		eventually(t, "the page shows the picture again", func() bool { return c.state(c.id).State == wire.DeskLive })
	}
}

// TestATextThatFailsHalfway: a model that hears that nothing was done types it
// all again.
func TestATextThatFailsHalfway(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 10)
	text := map[string]any{"do": "type", "text": "a long text"}
	const part = "something of the text can be there"
	c.m.set(func() { c.m.fails = errors.New("DeskDive did not finish this: failed Model deadline exceeded") })
	if got := c.act(text, click(5, 5)); !got.ok || !strings.Contains(got.text, "Did 0 of 2") || !strings.Contains(got.text, part) || strings.Contains(got.text, "not done") {
		t.Errorf("the time was over: %+v", got)
	}
	if got := c.act(click(5, 5)); !strings.Contains(got.text, "Step 1 was not done") || strings.Contains(got.text, part) {
		t.Errorf("a click is no text: %+v", got)
	}
	c.m.set(func() { c.m.fails = &desk.Halt{State: desk.Paused} })
	if got := c.act(text); !got.ok || !strings.Contains(got.text, part) || !strings.Contains(got.text, "was at the computer") {
		t.Errorf("a person came in between: %+v", got)
	}
	c.m.set(func() { c.m.fails = &desk.Refused{Why: "DeskDive did not do this: nack"} })
	if got := c.act(text); !got.ok || !strings.Contains(got.text, "Step 1 was not done") || strings.Contains(got.text, part) {
		t.Errorf("a refusal: %+v", got)
	}
	c.m.set(func() { c.m.fails = nil })
	before := len(c.m.done())
	if got := c.act(click(5, 5), map[string]any{"do": "type", "text": strings.Repeat("x", mostText+1)}); got.ok || !strings.Contains(got.text, "Nothing was done") || len(c.m.done()) != before {
		t.Errorf("too long: %+v", got)
	}
	if c.m.most != 1 {
		t.Errorf("%d drivers at once", c.m.most)
	}
}

// TestNoTerminalOfTheProgramItself: a console belongs to the program that runs
// in it, which can be the approved one.
func TestNoTerminalOfTheProgramItself(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 10)
	c.m.set(func() { c.m.class = []string{"ConsoleWindowClass"} })
	for _, s := range []map[string]any{click(5, 5), {"do": "type", "text": "x"}, {"do": "key", "keys": []string{"a"}}, {"do": "drag", "x": 5, "y": 5, "to_x": 6, "to_y": 6}} {
		if got := c.act(s); got.ok && strings.Contains(got.text, "Did 1") || len(c.m.done()) != 0 {
			t.Errorf("%v in a console: %+v", s, got)
		}
	}
}

// TestAnOldWordDoesNotCount: what was pressed before a pause is not about it.
func TestAnOldWordDoesNotCount(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 10)
	c.press(c.id, wire.DeskResume)
	eventually(t, "the word is there", func() bool { return len(c.a.desks.of(c.id).poke) == 1 })
	c.m.set(func() { c.m.state = desk.Paused })
	out := c.use(c.id, map[string]any{"do": "act", "steps": []any{click(5, 5)}})
	eventually(t, "it waits", func() bool { return c.state(c.id).State == wire.DeskPaused })
	select {
	case got := <-out:
		t.Errorf("it goes on while somebody uses the mouse: %+v", got)
	case <-time.After(300 * time.Millisecond):
	}
	c.press(c.id, wire.DeskResume)
	if got := get(t, out); !got.ok {
		t.Errorf("%+v", got)
	}
}

// quits ends the app while its window gives no answer any more, as it does once
// it is gone. It returns how often the window was still asked something.
func (c *deskCase) quits(first func()) int {
	c.t.Helper()
	gone, asked := make(chan struct{}), atomic.Int32{}
	c.t.Cleanup(func() { close(gone) })
	c.a.Window(Desktop{LoginURL: func() string { return "" }, Shield: func(bool) { asked.Add(1); <-gone }})
	first()
	ended := make(chan struct{})
	go func() { c.stop(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		c.t.Fatalf("it does not quit; agents at work: %v", c.a.opt.Agent.Live())
	}
	// The app reads the last words of an agent after it is gone, so that can take
	// a moment.
	eventually(c.t, "after the end no agent counts as at work", func() bool { return len(c.a.opt.Agent.Live()) == 0 })
	if n := c.m.running(); n != 0 {
		c.t.Errorf("after the end: %d drivers", n)
	}
	return int(asked.Load())
}

// TestQuitDuringATask: after the end of the window nobody reads what it is asked.
func TestQuitDuringATask(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 10)
	if n := c.quits(func() {}); n != 0 {
		t.Errorf("the window was asked %d times", n)
	}
}

// TestQuitWhileTheConnectionWaitsForTheWindow: a right that is taken away on a
// phone ends the task, and that asked the window something just before.
func TestQuitWhileTheConnectionWaitsForTheWindow(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 10)
	pc := c.srv.Devices()[slices.IndexFunc(c.srv.Devices(), func(d wire.Device) bool { return d.Name == "pc" })].ID
	c.quits(func() {
		if code, text := c.do(c.phone, "POST", "/api/folders", map[string]string{"computer": pc, "folder": c.dir, "account": "c", "what": wire.Desk, "to": wire.No}, nil); code != 204 {
			t.Fatal(code, text)
		}
		eventually(t, "DeskDive closed", func() bool { return c.m.running() == 0 })
	})
}

// TestNothingAsksTheWindowAfterQuit: the time that ends just then, and a task
// that a person approved a moment too late.
func TestNothingAsksTheWindowAfterQuit(t *testing.T) {
	c := newDesk(t)
	c.begin(1, 10)
	if n := c.quits(func() {
		c.a.Quit()
		c.a.endTask(c.a.desks.of(c.id), wire.DeskOver, timeUp)
		out := c.use(c.id, map[string]any{"do": "start", "program": "notes", "task": "go on"})
		q := c.ask(c.phone, c.id, 2)
		if code, text := c.answer(c.phone, c.id, q.ID, true); code != 204 {
			t.Fatal(code, text)
		}
		if got := get(t, out); got.ok || c.m.running() != 0 {
			t.Errorf("it starts while Workmate quits: %+v", got)
		}
	}); n != 0 {
		t.Errorf("the window was asked %d times", n)
	}
}

// TestAnotherModelGetsTheTool: which tools an agent has goes by the model of the
// message that comes, and not by the one before it.
func TestAnotherModelGetsTheTool(t *testing.T) {
	starts := ""
	started := func() []string {
		b, _ := os.ReadFile(starts)
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
	k := models(t, func(k *keeper) {
		k.before = func(a *App) { // it runs
			self := a.opt.Agent.Claude
			starts, a.opt.Agent.Claude = filepath.Join(k.dir, "starts"), filepath.Join(k.dir, "claude")
			put1(t, a.opt.Agent.Claude, "#!/bin/sh\ncase \"$*\" in *mcp-config*--model=other*) echo other;; *mcp-config*) echo first;; esac >>'"+starts+"'\nexec '"+self+"' \"$@\"\n")
			os.Chmod(a.opt.Agent.Claude, 0o700)
		}
	})
	// The app also starts one to ask how the account is doing, which is no agent of the
	// session. Without this wait it can come at any time, or before the count begins.
	eventually(t, "the app asks for the account", func() bool { return slices.Equal(started(), []string{"first"}) })
	k.app.mu.Lock()
	k.app.opt.Desk = &madeUp{}
	k.app.usage["c"].Models[0].Images = wire.No
	k.app.mu.Unlock()
	k.app.keep(func(c *Config) { c.Desk = true })
	if err := k.app.Change("me", true, false, wire.Change{Folder: filepath.Join(k.dir, "work"), Account: "c", What: wire.Desk, To: wire.Asks}); err != nil {
		t.Fatal(err)
	}
	k.begin("answer one")
	eventually(t, "the first is answered", func() bool { return k.count(wire.Done) == 1 && len(k.app.preparing()) == 0 })
	k.sends("two", "c", "other", "answer two")
	eventually(t, "the second is answered", func() bool { return k.count(wire.Done) == 2 })
	if err := k.app.mayDesk(k.app.works.get(k.id)); err != nil {
		t.Fatal(err)
	}
	if got := started(); !slices.Equal(got, []string{"first", "first", "other"}) {
		t.Errorf("no new agent, that has the tool: %q", got)
	}
}

// TestAYesToLeaveIsNoneForTheDesktop: the one question to leave the sandbox is
// about commands and files. It gives no desktop, and a yes for the desktop lets
// nobody out of the sandbox.
func TestAYesToLeaveIsNoneForTheDesktop(t *testing.T) {
	c := newDesk(t)
	let(t, c.a, all(c.dir, "c")...)
	if err := c.a.SetMode(wire.ModeAuto, nil); err != nil {
		t.Fatal(err)
	}
	place := func(to string) { c.a.works.change(c.id, func(w *work) { w.Place = to }) }
	start := map[string]any{"do": "start", "program": "notes", "task": "fill in a field"}
	run := map[string]any{"do": "run", "computer": "pc", "command": "echo out", "path": c.dir}
	asked := func() (n int) {
		for _, e := range c.events(c.phone, c.id) {
			if e.Kind == wire.Ask {
				n++
			}
		}
		return n
	}

	place(wire.Sandbox)
	out := use(c.a, c.id, "use_computer", run)
	q := c.ask(c.phone, c.id, 1)
	if code, text := c.answer(c.phone, c.id, q.ID, true); code != 204 {
		t.Fatal(code, text)
	}
	if got := get(t, out); q.Tool != "Leave" || !got.ok || c.a.works.get(c.id).Wide == "" {
		t.Fatalf("it did not leave the sandbox: %+v %+v", q, got)
	}
	if got := get(t, c.use(c.id, start)); got.ok || !strings.Contains(got.text, "sandbox") || asked() != 1 {
		t.Errorf("let out, it gets the desktop: %+v, %d questions", got, asked())
	}

	// Also directly on the computer that yes is still with the session.
	place(wire.Direct)
	for number := 2; number <= 3; number++ {
		out = c.use(c.id, start)
		q = c.ask(c.phone, c.id, number)
		if q.Tool != wire.DeskTool || q.Why != whyDesk || len(q.Kinds) != 0 || c.a.desks.of(c.id) != nil || c.m.running() != 0 {
			t.Errorf("%+v", q)
		}
		c.answer(c.phone, c.id, q.ID, number == 3)
		if got := get(t, out); got.ok != (number == 3) {
			t.Errorf("%d: %+v", number, got)
		}
	}
	if c.a.desks.of(c.id) == nil {
		t.Fatal("no task")
	}

	// The other way round.
	c.a.works.change(c.id, func(w *work) { w.Out, w.Wide = "", "" })
	place(wire.Sandbox)
	out = use(c.a, c.id, "use_computer", run)
	if q = c.ask(c.phone, c.id, 4); q.Tool != "Leave" {
		t.Errorf("%+v", q)
	}
	c.answer(c.phone, c.id, q.ID, false)
	if got := get(t, out); got.ok || c.a.works.get(c.id).Wide != "" {
		t.Errorf("a yes for the desktop lets it out: %+v", got)
	}
}

// untouched is a desktop that writes down whatever is asked of it.
type untouched struct {
	*madeUp
	list []string
}

func (u *untouched) called(what string) { u.set(func() { u.list = append(u.list, what) }) }
func (u *untouched) calls() (list []string) {
	u.set(func() { list = slices.Clone(u.list) })
	return list
}
func (u *untouched) Fetch(ctx context.Context) error {
	u.called("fetch")
	return u.madeUp.Fetch(ctx)
}
func (u *untouched) Start(ctx context.Context) (DeskDriver, error) {
	u.called("start")
	return u.madeUp.Start(ctx)
}
func (u *untouched) Hands(ctx context.Context, who DeskPerson, may desk.May) (DeskDriver, error) {
	u.called("hands")
	return u.madeUp.Hands(ctx, who, may)
}
func (u *untouched) Programs() ([]desk.Program, error) {
	u.called("programs")
	return u.madeUp.Programs()
}
func (u *untouched) Front() (desk.Window, error) { u.called("front"); return u.madeUp.Front() }
func (u *untouched) At(x, y int) (desk.Window, error) {
	u.called("at")
	return u.madeUp.At(x, y)
}
func (u *untouched) Raise(p desk.Program) (desk.Window, error) {
	u.called("raise")
	return u.madeUp.Raise(p)
}

// TestWithTheSwitchOffNothingHappens: who never switches the desktop on gets
// nothing of it, on a new computer and on one that comes from an older version.
// Also not where agents go on by themselves and an account has the right.
func TestWithTheSwitchOffNothingHappens(t *testing.T) {
	for _, from := range []string{"new", "older"} {
		t.Run(from, func(t *testing.T) {
			n, phone := newNetwork(t)
			dir, _ := filepath.EvalSymlinks(t.TempDir())
			shop := folder(t, dir, "shop")
			if from == "older" { // as a version from before the desktop and the setting wrote it
				at, _ := json.Marshal(shop)
				put1(t, filepath.Join(dir, "app", "config.json"), `{"name":"pc","server":"workmate","key":"k","asking":true,"far":true,"accounts":[{"id":"c","name":"Seat","kind":"claude"},{"id":"o","name":"Mine","kind":"own","url":"http://127.0.0.1:1"}],`+
					`"folders":[{"path":`+string(at)+`,"root":true,"sandbox":true,"direct":true,"who":{"c":{"write":"yes","run":"yes","net":"yes","push":"yes"}},"always":{"c":["*","auto"]}}]}`)
			}
			u := &untouched{madeUp: &madeUp{}}
			heard := filepath.Join(dir, "heard")
			boot := func() (*App, func()) {
				a, stop := n.boot("pc", dir, u)
				a.opt.Agent.Claude = filepath.Join(dir, "asks")
				put1(t, a.opt.Agent.Claude, "#!/bin/sh\necho '"+`{"type":"control_request","request_id":"1","request":{"subtype":"mcp_message","server_name":"workmate","message":{"jsonrpc":"2.0","id":1,"method":"tools/list"}}}`+"'\nexec cat >>'"+heard+"'\n")
				os.Chmod(a.opt.Agent.Claude, 0o700)
				return a, stop
			}
			tools := func(a *App) (s, got string) { // that a new agent gets
				os.Remove(heard)
				s = n.session(phone, a, shop, "c")
				eventually(t, "the agent has its tools", func() bool {
					b, _ := os.ReadFile(heard)
					got = string(b)
					return strings.Contains(got, `"name":"use_computer"`)
				})
				return s, got
			}
			nothing := func(a *App) {
				t.Helper()
				s, got := tools(a)
				if strings.Contains(got, deskTool.Name) {
					t.Error("the agent gets the tool")
				}
				if r := get(t, use(a, s, deskTool.Name, map[string]any{"do": "start", "program": "notes", "task": "fill in a field"})); r.ok || !strings.Contains(r.text, "switched off") {
					t.Errorf("%+v", r)
				}
				if slices.ContainsFunc(n.events(phone, s), func(e wire.Event) bool { return e.Kind == wire.Ask }) {
					t.Error("a question")
				}
				a.opt.Agent.Interrupt(s)
			}
			a, stop := boot()
			if from == "new" {
				linkDirect(t, a, shop)
				let(t, a, all(shop, "c")...)
			}
			if a.Config().Desk || slices.ContainsFunc(a.Config().Folders, func(f wire.Folder) bool {
				return rights.Of(&f, "c").Desk == wire.Asks || rights.Marked(&f, "c", wire.Desk)
			}) {
				t.Errorf("it begins with %+v", a.Config())
			}
			nothing(a)
			if err := a.SetMode(wire.ModeAuto, nil); err != nil {
				t.Fatal(err)
			}
			if err := a.Change("me", true, false, wire.Change{Folder: shop, Account: "c", What: wire.Desk, To: wire.Asks}); err != nil {
				t.Fatal(err)
			}
			stop()
			a, _ = boot()
			nothing(a)
			if got := u.calls(); len(got) > 0 || a.guarded() {
				t.Errorf("with the switch off: %v", got)
			}

			// With the switch on this test does see it.
			if err := a.SetDesk(true); err != nil {
				t.Fatal(err)
			}
			eventually(t, "it is fetched", func() bool { return slices.Contains(u.calls(), "fetch") })
			if _, got := tools(a); !strings.Contains(got, deskTool.Name) {
				t.Errorf("with the switch on, the agent does not get the tool: %s", got)
			}
		})
	}
}

// No step begins before the server knows that the desktop is in use: from then on a browser on
// this computer can only read and stop. The same goes for an address that is new since then.
func TestNoStepBeforeTheServerKnows(t *testing.T) {
	was := deskKnows
	defer func() { deskKnows = was }()
	deskKnows = 200 * time.Millisecond
	c := newDesk(t)
	side := &http.Client{Transport: peer{"side", c.url}}
	c.do(side, "GET", "/api/me", nil, nil)
	c.approveAll()
	c.addrs.Store([]string{"addr-of-side"})
	shut := func() bool {
		code, _ := c.do(side, "POST", "/api/rooms", nil, nil)
		return code == http.StatusForbidden
	}
	desk := "/api/app/sessions/" + c.id + "/desk"
	c.loses.Store(func(path string) bool { return path == desk })
	c.begin(1, 10)
	if got := c.act(click(10, 10)); !strings.Contains(got.text, "did not confirm") || len(c.m.done()) > 0 || shut() {
		t.Errorf("%+v, with %d steps", got, len(c.m.done()))
	}
	c.loses.Store(func(string) bool { return false })
	if got := c.act(click(10, 10)); !got.ok || len(c.m.done()) != 1 || !shut() {
		t.Errorf("once it knows: %+v, with %d steps", got, len(c.m.done()))
	}

	// A new address is told before the next step, and else the step is not done.
	c.addrs.Store([]string{"addr-of-other"})
	c.loses.Store(func(path string) bool { return path == "/api/app/ping" })
	if got := c.act(map[string]any{"do": "key", "keys": []string{"tab"}}); got.ok && strings.Contains(got.text, "Did 1 of 1") || len(c.m.done()) != 1 {
		t.Errorf("without the new address: %+v, with %d steps", got, len(c.m.done()))
	}
	c.loses.Store(func(string) bool { return false })
	other := &http.Client{Transport: peer{"other", c.url}}
	c.do(other, "GET", "/api/me", nil, nil)
	c.approveAll()
	eventually(t, "it goes on", func() bool {
		return strings.Contains(c.act(map[string]any{"do": "key", "keys": []string{"tab"}}).text, "Did 1 of 1")
	})
	if code, _ := c.do(other, "POST", "/api/rooms", nil, nil); code != http.StatusForbidden || !shut() {
		t.Errorf("a browser with the new address: %d", code)
	}
	c.press(c.id, wire.DeskStop)
	eventually(t, "the computer is free", func() bool { return !shut() })
}

// A new address is told soon, also while nothing uses the desktop, and once.
func TestANewAddressIsTold(t *testing.T) {
	n, _ := newNetwork(t)
	home, _ := filepath.EvalSymlinks(t.TempDir())
	n.boot("pc", home, &madeUp{})
	side := &http.Client{Transport: peer{"side", n.url}}
	n.do(side, "GET", "/api/me", nil, nil)
	n.approveAll()
	may := func() bool {
		var me struct{ MayApprove bool }
		n.do(side, "GET", "/api/me", nil, &me)
		return me.MayApprove
	}
	if !may() {
		t.Fatal("it is on that computer already")
	}
	n.addrs.Store([]string{"addr-of-side"})
	eventually(t, "the server knows the address", func() bool { return !may() })
	told := atomic.Int32{}
	n.loses.Store(func(path string) bool {
		if path == "/api/app/ping" {
			told.Add(1)
		}
		return false
	})
	time.Sleep(5 * addrsEvery)
	if got := told.Load(); got > 0 {
		t.Errorf("the same addresses were told %d times more", got)
	}
}

// What the server confirmed on one line does not count on the next: the hello of that one can be
// older than the use.
func TestANewLineIsToldAgain(t *testing.T) {
	was := deskKnows
	defer func() { deskKnows = was }()
	deskKnows = 50 * time.Millisecond
	c := &carded{front: notesOpen}
	task, ctx, stop := c.begins(t, c, newCard(c))
	defer stop()
	if err := c.app.serverKnows(ctx, task); err != nil {
		t.Errorf("on the line where it was confirmed: %v", err)
	}
	c.app.mu.Lock()
	c.app.line = &downlink{}
	c.app.mu.Unlock()
	if err := c.app.serverKnows(ctx, task); err != errUnknown {
		t.Errorf("on the next line: %v", err)
	}
}

// A use that ended while the hello that names it was on its way does not keep the computer in use.
func TestAUseThatEndedDuringAHello(t *testing.T) {
	c := newDesk(t)
	side := &http.Client{Transport: peer{"side", c.url}}
	c.do(side, "GET", "/api/me", nil, nil)
	c.approveAll()
	c.addrs.Store([]string{"addr-of-side"})
	shut := func() bool {
		code, _ := c.do(side, "POST", "/api/rooms", nil, nil)
		return code == http.StatusForbidden
	}
	c.begin(1, 10)
	if got := c.act(click(10, 10)); !got.ok || !shut() {
		t.Fatalf("%+v", got)
	}
	c.a.mu.Lock()
	first, relink := c.a.line, c.a.relink
	c.a.mu.Unlock()
	once := sync.Once{}
	c.loses.Store(func(path string) bool {
		if path == "/api/app/link" { // this hello names the use, and the server did not read it yet
			once.Do(func() {
				c.a.endDesk(c.id, "", "the test ends it")
				eventually(t, "the end was sent", func() bool {
					c.a.desks.mu.Lock()
					defer c.a.desks.mu.Unlock()
					return c.a.desks.views[c.id] == nil
				})
			})
		}
		return false
	})
	relink()
	eventually(t, "it is on a new line", func() bool { return c.a.onLine() != first })
	eventually(t, "the computer is free", func() bool { return !shut() })
}

// The computer is in use until the driver is closed, and an end that did not arrive is told again.
func TestInUseUntilTheDriverIsClosed(t *testing.T) {
	c := newDesk(t)
	side := &http.Client{Transport: peer{"side", c.url}}
	c.do(side, "GET", "/api/me", nil, nil)
	c.approveAll()
	c.addrs.Store([]string{"addr-of-side"})
	shut := func() bool {
		code, _ := c.do(side, "POST", "/api/rooms", nil, nil)
		return code == http.StatusForbidden
	}
	c.begin(1, 10)
	if got := c.act(click(10, 10)); !got.ok || !shut() {
		t.Fatalf("%+v", got)
	}
	task := c.a.desks.of(c.id)
	if !c.a.desks.detach(task, "the test ends it") {
		t.Fatal("it ended already")
	}
	c.a.showDesk(c.id, wire.Desktop{}, nil) // as a next message does
	time.Sleep(100 * time.Millisecond)
	if !shut() {
		t.Error("the driver is still there, and the computer is free")
	}
	desk, lost := "/api/app/sessions/"+c.id+"/desk", atomic.Int32{}
	c.loses.Store(func(path string) bool { return path == desk && lost.Add(1) < 3 })
	c.a.finishTask(task, wire.DeskEnded, "")
	eventually(t, "the computer is free", func() bool { return !shut() })
	if lost.Load() < 3 {
		t.Errorf("the end was told %d times", lost.Load())
	}
}
