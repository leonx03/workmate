//go:build check

package check

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/wire"
)

// oneProgram is a desktop with one window, that writes down what is done.
type oneProgram struct {
	mu    sync.Mutex
	steps []desk.Step
	shut  time.Time // when the last driver closed
}

var editor = desk.Window{ID: 1, Program: desk.Program{Path: `C:\Apps\Editor.exe`, Name: "Text Editor"}, Bounds: desk.Rect{Width: 640, Height: 400}}

func (o *oneProgram) Here() bool                              { return true }
func (o *oneProgram) Elevated() bool                          { return false }
func (o *oneProgram) Fetch(context.Context) error             { return nil }
func (o *oneProgram) Programs() ([]desk.Program, error)       { return []desk.Program{editor.Program}, nil }
func (o *oneProgram) Front() (desk.Window, error)             { return editor, nil }
func (o *oneProgram) At(int, int) (desk.Window, error)        { return editor, nil }
func (o *oneProgram) Raise(desk.Program) (desk.Window, error) { return editor, nil }
func (o *oneProgram) Used() time.Time                         { return time.Time{} }
func (o *oneProgram) Now() time.Time                          { return time.Now() }
func (o *oneProgram) Person() (app.DeskPerson, error)         { return nobody{make(chan struct{})}, nil }
func (o *oneProgram) Sign() (app.DeskSign, error)             { return nil, errors.New("no sign") }
func (o *oneProgram) Start(context.Context) (app.DeskDriver, error) {
	return &oneDriver{o: o, gone: make(chan struct{})}, nil
}

func (o *oneProgram) Hands(ctx context.Context, _ app.DeskPerson, may desk.May) (app.DeskDriver, error) {
	d, err := o.Start(ctx)
	return &oneHands{d, may}, err
}
func (o *oneProgram) Locked() error { return nil }

// oneHands asks before each step, as Hands does.
type oneHands struct {
	app.DeskDriver
	may desk.May
}

func (h *oneHands) Do(ctx context.Context, s desk.Step) error {
	if err := h.may(editor); err != nil {
		return err
	}
	return h.DeskDriver.Do(ctx, s)
}

// Pixels gives a window in which nothing moves.
func (h *oneHands) Pixels(_ context.Context, part desk.Rect, each func([]byte) error) error {
	return each(make([]byte, part.Width*part.Height*4))
}

// nobody is at the computer.
type nobody struct{ twice chan struct{} }

func (n nobody) Last() time.Time        { return time.Time{} }
func (n nobody) Twice() <-chan struct{} { return n.twice }
func (n nobody) Marked(bool)            {}
func (n nobody) Close()                 {}

func (o *oneProgram) did() int { o.mu.Lock(); defer o.mu.Unlock(); return len(o.steps) }

type oneDriver struct {
	o    *oneProgram
	once sync.Once
	kill sync.Once
	gone chan struct{}
}

// Look shows a window that is another one after each step.
func (d *oneDriver) Look(context.Context, desk.Rect) (desk.Picture, error) {
	return desk.Picture{JPEG: drawn(640, 400+d.o.did()), Width: 640, Height: 400, Bounds: editor.Bounds}, nil
}
func (d *oneDriver) Closer(ctx context.Context, x, y int) (desk.Picture, error) {
	return d.Look(ctx, editor.Bounds)
}
func (d *oneDriver) State(context.Context) (string, error) { return "running", nil }
func (d *oneDriver) Owns(desk.Window) bool                 { return false }
func (d *oneDriver) Kill()                                 { d.kill.Do(func() { close(d.gone) }) }
func (d *oneDriver) Close() {
	d.Kill()
	d.once.Do(func() { d.o.mu.Lock(); d.o.shut = time.Now(); d.o.mu.Unlock() })
}
func (d *oneDriver) Do(ctx context.Context, s desk.Step) error {
	d.o.mu.Lock()
	d.o.steps = append(d.o.steps, s)
	d.o.mu.Unlock()
	if s.Text == "slow" {
		select {
		case <-d.gone:
		case <-ctx.Done():
		}
		return errors.New("stopped")
	}
	return nil
}

// TestDeskTurn lets the real agents work on a made-up desktop: one question,
// then ten steps in one call without another one, and nothing in the next turn.
// Then a person watches in a real browser, and stops it. In the next turn they approve a step that
// waits for a yes there, and skip another one.
func TestDeskTurn(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	r := &room{t: t, folder: filepath.Join(home, "work")}
	os.MkdirAll(r.folder, 0o700)
	r.model = fakeModel(t, r.folder)
	own := ownModels(t, r.model)
	own.Sees = []string{"own-model"}
	own.Aims = []agent.Outcome{{Model: "own-model", Way: agent.Scale, Hits: 24, Of: 24}} // it points from 0 to 1000
	pc := &oneProgram{}
	url := r.link(home, []agent.Account{own, openAI(t, r.model)}, app.Options{Agent: &agent.Host{}, Desk: pc})
	if err := r.core.LinkFolder(r.folder); err != nil {
		t.Fatal(err)
	}
	r.set("", wire.Direct, wire.Yes)
	if err := r.core.SetDesk(true); err != nil {
		t.Fatal(err)
	}
	ten := make([]map[string]any, 10)
	for i := range ten {
		ten[i] = map[string]any{"do": "click", "x": 10 + i, "y": 20}
	}
	act, _ := json.Marshal(map[string]any{"do": "act", "steps": ten})
	const start = `use_desktop {"do":"start","program":"Text Editor","task":"fill in a name"}`
	var last *talk
	for _, c := range []struct{ account, model, call string }{{"openai", "gpt-6-sol", "look: "}, {"own", "own-model", "call: "}} {
		r.set(c.account, wire.Who, wire.Yes)
		r.set(c.account, wire.Desk, wire.Asks)
		var made struct{ ID string }
		why := ""
		r.until("a session", func() bool {
			var code int
			code, why = r.phone("POST", "/api/sessions", map[string]string{"computer": r.pc, "folder": r.folder, "account": c.account, "model": c.model, "place": wire.Direct, "text": "first: " + c.call + start + " then: " + c.call + "use_desktop " + string(act)}, &made)
			return code == 200
		})
		s := &talk{room: r, id: made.ID}
		q, before := s.wait(wire.Ask), pc.did()
		if q.Tool != wire.DeskTool {
			t.Fatalf("%s: %+v %s", c.account, q, why)
		}
		if code, why := r.phone("POST", "/api/sessions/"+s.id+"/answer", map[string]any{"id": q.ID, "ok": true, "minutes": 10}, nil); code != 204 {
			t.Fatal(code, why)
		}
		out := s.rest()
		if n := pc.did() - before; n != 10 || !strings.Contains(out, "I see a picture of ") {
			t.Errorf("%s did %d steps: %.500s", c.account, n, out)
		}
		pc.mu.Lock()
		x, y := 19, 20 // the last of the ten, as it was given
		if c.account == "own" {
			x, y = 19*640/1000, 20*400/1000
		}
		if s := pc.steps[len(pc.steps)-1]; s.X != x || s.Y != y {
			t.Errorf("%s clicked at %d, %d and not at %d, %d", c.account, s.X, s.Y, x, y)
		}
		pc.mu.Unlock()
		out = s.all(c.call + "use_desktop " + string(act))
		if n := pc.did() - before; n != 10 || strings.Contains(out, "I see a picture of ") || !strings.Contains(out, "no approved task") {
			t.Errorf("%s has the yes of the turn before, %d steps: %.500s", c.account, n-10, out)
		}
		var all struct{ Events []wire.Event }
		r.phone("GET", "/api/sessions/"+s.id+"/events", nil, &all)
		asked := 0
		for _, ev := range all.Events {
			if ev.Kind == wire.Ask {
				asked++
			}
		}
		if asked != 1 {
			t.Errorf("%s asked %d times", c.account, asked)
		}
		last = s
		t.Logf("✓ %s does ten steps after one yes, sees the screen, and does nothing in the next turn", c.account)
	}

	out, err := exec.Command("node", ours("desk.js"), url, last.id, "first: call: "+start+` then: call: use_desktop {"do":"act","steps":[{"do":"type","text":"slow","about":"fill in the name"}]}`).CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatal(err)
	}
	pc.mu.Lock()
	shut := pc.shut
	pc.mu.Unlock()
	if shut.IsZero() {
		t.Error("nothing closed")
	}

	before := pc.did()
	out, err = exec.Command("node", ours("desk.js"), url, last.id, "first: call: "+start+` then: call: use_desktop {"do":"act","steps":[{"do":"type","text":"name"},{"do":"key","keys":["enter"]},{"do":"type","text":"one\ntwo"}]}`, "card").CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatal(err)
	}
	pc.mu.Lock()
	if did := pc.steps[before:]; len(did) != 2 || did[0].Text != "name" || !slices.Equal(did[1].Keys, []string{"enter"}) {
		t.Errorf("with one yes and one Skip it did %+v", did)
	}
	pc.mu.Unlock()

	// Where its commands go on by themselves, one yes counts for each next turn.
	for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
		r.set("own", what, wire.Yes)
	}
	if err := r.core.Change("check", true, true, wire.Change{Folder: r.folder, Account: "own", What: wire.Always, Allow: "auto", To: wire.Yes}); err != nil {
		t.Fatal(err)
	}
	before = pc.did()
	out, err = exec.Command("node", ours("desk.js"), url, last.id, "first: call: "+start+" then: call: use_desktop "+string(act), "wide").CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatal(err)
	}
	if n := pc.did() - before; n != 30 {
		t.Errorf("%d steps in three turns", n)
	}
}

// rest is what a session says until its turn ends.
func (s *talk) rest() (said string) {
	from := s.seen
	s.wait(wire.Done)
	var q struct{ Events []wire.Event }
	s.phone("GET", "/api/sessions/"+s.id+"/events", nil, &q)
	for _, ev := range q.Events {
		if ev.Seq > from && ev.Kind == wire.Text {
			said += "\n" + ev.Text
		}
	}
	return said
}

// cannot tells what this computer cannot show. The build machine of GitHub has a
// screen and a mouse, so there it is a fault.
func cannot(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv("GITHUB_ACTIONS") != "" {
		t.Errorf(format, args...)
		return
	}
	t.Logf("SKIPPED: "+format, args...)
}

// TestDesk holds what does the work on the screen to what Workmate knows of it, for both kinds of
// yes: the real DeskDive, that takes a picture if this computer lets it, and Hands.
func TestDesk(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the desktop can only be used on Windows")
	}
	t.Run("a yes for one program", withDeskDive)
	t.Run("a yes for the computer", withHands)
}

func withDeskDive(t *testing.T) {
	dir := t.TempDir()
	if err := desk.Fetch(t.Context(), dir, http.DefaultClient); err != nil {
		t.Fatal(err)
	}
	d, err := desk.Start(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			d.Close()
		}
	}()
	state, err := d.State(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("✓ it starts, and is %s", state)
	ownCard(t, d)
	p, err := d.Look(t.Context(), desk.Rect{})
	if err != nil {
		cannot(t, "no picture on this computer: %v", err)
	} else {
		t.Logf("✓ a picture of %d bytes, %d x %d", len(p.JPEG), p.Width, p.Height)
		if err := d.Do(t.Context(), desk.Step{Do: desk.Move, X: p.Bounds.X + 40, Y: p.Bounds.Y + 40}); err != nil {
			cannot(t, "the mouse does not move on this computer: %v", err)
		} else {
			t.Log("✓ the mouse moves")
		}
		// A key needs a picture after the step before it, as Workmate takes one.
		if _, err := d.Look(t.Context(), p.Bounds); err != nil {
			cannot(t, "no second picture on this computer: %v", err)
		} else if err := d.Do(t.Context(), desk.Step{Do: desk.Key, Keys: []string{"shift"}}); err != nil && strings.Contains(err.Error(), "Submission options") {
			t.Errorf("DeskDive refuses how a key is sent: %v", err)
		} else if err != nil {
			cannot(t, "no key can be pressed on this computer: %v", err)
		} else {
			t.Log("✓ a key is pressed")
		}
		// In a sharp part a place is the same place of the screen.
		if q, err := d.Look(t.Context(), desk.Rect{X: p.Bounds.X, Y: p.Bounds.Y, Width: 2, Height: 2}); err != nil {
			cannot(t, "no third picture on this computer: %v", err)
		} else if x, y := q.Bounds.X+q.Bounds.Width/2, q.Bounds.Y+q.Bounds.Height/2; !q.Bounds.Holds(x, y) {
			t.Errorf("a screen without a middle: %+v", q.Bounds)
		} else if part, err := d.Closer(t.Context(), x, y); err != nil {
			t.Errorf("no sharp part: %v", err)
		} else if part.Width != part.Bounds.Width || part.Height != part.Bounds.Height || !part.Bounds.Holds(x, y) {
			t.Errorf("the part is %d x %d of %+v", part.Width, part.Height, part.Bounds)
		} else if err := d.Do(t.Context(), desk.Step{Do: desk.Move, X: x, Y: y}); err != nil {
			t.Errorf("no step after a sharp part: %v", err)
		} else {
			t.Logf("✓ a sharp part of %d x %d, and a step after it", part.Width, part.Height)
		}
	}
	// Enter waits for a click on its card, and nothing is pressed before that.
	if _, err := d.Look(t.Context(), p.Bounds); err != nil {
		cannot(t, "no picture before Enter on this computer: %v", err)
	} else if h := (*desk.Halt)(nil); !errors.As(d.Do(t.Context(), desk.Step{Do: desk.Key, Keys: []string{"enter"}}), &h) || h.State != desk.Reviewing {
		t.Errorf("Enter does not wait for a click: %v", h)
	} else {
		t.Log("✓ Enter waits for a click")
	}
	at := time.Now()
	d.Close()
	closed = true
	if took := time.Since(at); took > 2*time.Second {
		t.Errorf("closing took %v", took)
	}

	// The names and the input of its tools, as it tells them itself.
	exe, _ := filepath.Glob(filepath.Join(dir, "*", "*.exe"))
	if len(exe) != 1 {
		t.Fatalf("%v", exe)
	}
	cmd := exec.Command(exe[0], "--config", filepath.Join(dir, "deskdive.toml"), "mcp")
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer in.Close()
	time.AfterFunc(20*time.Second, func() { cmd.Process.Kill() })
	fmt.Fprintln(in, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"check","version":"1"}}}`)
	fmt.Fprintln(in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	fmt.Fprintln(in, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var got struct {
		ID     int
		Result struct {
			Tools []struct {
				Name        string
				InputSchema struct{ Properties map[string]json.RawMessage }
			}
		}
	}
	for lines := bufio.NewReader(out); got.ID != 2; {
		l, err := lines.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		json.Unmarshal([]byte(l), &got)
	}
	tools := map[string]map[string]json.RawMessage{}
	for _, x := range got.Result.Tools {
		tools[x.Name] = x.InputSchema.Properties
	}
	for name, props := range map[string][]string{"desktop_observe": {"max_size", "monitor_id"}, "desktop_act": {"action", "post_action"}, "session_status": nil, "session_stop": nil} {
		if _, ok := tools[name]; !ok {
			t.Errorf("it has no %s", name)
		}
		for _, p := range props {
			if tools[name][p] == nil {
				t.Errorf("%s takes no %s", name, p)
			}
		}
	}
	for _, word := range []string{"click", "move", "drag", "scroll", "text", "key", "chord", "client_managed"} {
		b, _ := json.Marshal(tools["desktop_act"])
		if !strings.Contains(string(b), `"`+word+`"`) {
			t.Errorf("desktop_act does not know %s", word)
		}
	}
	t.Log("✓ its tools are those that Workmate uses")
}
