//go:build !windows

package app

import (
	"bytes"
	"encoding/json"
	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/wire"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
)

// pointer is the server of a made-up model that sees the drawn buttons.
type pointer struct {
	asked, most, now atomic.Int32
	down             atomic.Bool
	wait             time.Duration
	at               func(x, y float64, how string) (float64, float64) // from a place on the drawn screen, as parts of 1
}

func (p *pointer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/messages" {
		json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "m"}, map[string]any{"id": "n"}}})
		return
	}
	p.asked.Add(1)
	p.most.Store(max(p.most.Load(), p.now.Add(1)))
	defer p.now.Add(-1)
	time.Sleep(p.wait)
	if p.down.Load() {
		w.WriteHeader(503)
		return
	}
	var q struct {
		Tools []struct{ Description string }
	}
	json.NewDecoder(r.Body).Decode(&q)
	steps := []any{}
	for _, b := range aimButtons {
		x, y := p.at(b.x/aimWide, b.y/aimHigh, q.Tools[0].Description)
		steps = append(steps, map[string]any{"do": "click", "x": x, "y": y})
	}
	json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "tool_use", "input": map[string]any{"steps": steps}}}})
}

func onScale(x, y float64, _ string) (float64, float64)  { return x * 1000, y * 1000 }
func inPixels(x, y float64, _ string) (float64, float64) { return x * 1280, y * 720 }
func mixed(x, y float64, _ string) (float64, float64)    { return x * 1000, y * 720 }

// ownPointer gives the app of a case a server with that model.
func ownPointer(t *testing.T, a *App, p *pointer, sees ...string) {
	t.Helper()
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	if err := a.keep(func(c *Config) {
		c.Accounts = slices.Clone(c.Accounts)
		c.Accounts[1].URL, c.Accounts[1].Key, c.Accounts[1].Sees = srv.URL, "a-secret", sees
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAimFindsTheWay(t *testing.T) {
	for name, c := range map[string]struct {
		at    func(x, y float64, _ string) (float64, float64)
		way   string
		asked int32
	}{
		"on the scale":         {onScale, agent.Scale, 1},
		"in pixels":            {inPixels, agent.Pixels, 2},
		"one of each":          {mixed, "", 2},
		"the same place":       {func(float64, float64, string) (float64, float64) { return 500, 500 }, "", 2},
		"a little to the side": {func(x, y float64, _ string) (float64, float64) { return x*1000 + 3, y * 1000 }, agent.Scale, 1},
	} {
		c0 := newDesk(t)
		p := &pointer{at: c.at}
		ownPointer(t, c0.a, p, "m")
		if err := c0.a.aim("o", "m"); err != nil {
			t.Fatal(name, err)
		}
		x, _ := c0.a.accountOf("o")
		o, ok := outcome(x, "m")
		if !ok || o.Way != c.way || p.asked.Load() != c.asked || (o.Hits >= aimPass) != (c.way != "") || o.Of != 24 || o.At == 0 {
			t.Errorf("%s: %+v after %d questions", name, o, p.asked.Load())
		}
		if name == "a little to the side" && (o.Off < 7 || o.Off > 9) {
			t.Errorf("%s: %d off", name, o.Off)
		}
	}
}

func TestAimIsKeptAndStaysHere(t *testing.T) {
	c := newDesk(t)
	p := &pointer{at: onScale, wait: 50 * time.Millisecond}
	ownPointer(t, c.a, p, "m", "n")
	c.a.aimAll()
	c.a.aimAll() // the same ones again
	eventually(t, "both are tested", func() bool {
		x, _ := c.a.accountOf("o")
		busy := func(m map[string]any) bool { return m["busy"] == true } // for a moment more: who asks then gets that test
		return len(x.Aims) == 2 && !slices.ContainsFunc(c.a.aimState(), busy)
	})
	if p.asked.Load() != 2 || p.most.Load() != 1 {
		t.Errorf("%d questions, %d at once", p.asked.Load(), p.most.Load())
	}
	p.down.Store(true)
	if err := c.a.aim("o", "m"); err == nil {
		t.Error("no answer is no error")
	}
	s := c.a.aimState()
	if len(s) != 2 || s[0]["silent"] != true || s[0]["way"] != agent.Scale || s[0]["busy"] != false || s[1]["silent"] != false {
		t.Errorf("no answer took the outcome away: %+v", s)
	}
	if b, _ := json.Marshal(c.a.accounts()); strings.Contains(string(b), "scale") || strings.Contains(string(b), "aims") {
		t.Errorf("the server hears of it: %s", b)
	}
	again, err := Open(Options{Dir: filepath.Join(c.home, "app"), Client: http.DefaultClient, Agent: &agent.Host{}, Desk: c.m})
	if err != nil {
		t.Fatal(err)
	}
	if x, _ := again.accountOf("o"); len(x.Aims) != 2 {
		t.Errorf("after a restart: %+v", x.Aims)
	}
	c.a.SetSees("o", "m", false)
	if x, _ := c.a.accountOf("o"); len(x.Aims) != 1 || x.Aims[0].Model != "n" {
		t.Errorf("it does not read images any more: %+v", x.Aims)
	}
	for _, k := range []aimed{{"o", "m"}, {"c", "m"}, {"x", "m"}} {
		if err := c.a.aim(k.account, k.model); err == nil {
			t.Errorf("%+v was tested", k)
		}
	}
}

// drawScreen is a real picture of the made-up desktop, with some marks in it.
func drawScreen(marks ...image.Rectangle) []byte {
	m := image.NewRGBA(image.Rect(0, 0, 300, 100))
	draw.Draw(m, m.Bounds(), image.NewUniform(color.Gray{40}), image.Point{}, draw.Src)
	for _, r := range marks {
		draw.Draw(m, r, image.NewUniform(color.Gray{200}), image.Point{}, draw.Src)
	}
	var b bytes.Buffer
	jpeg.Encode(&b, m, nil)
	return b.Bytes()
}

// owned makes the session of a case work with the own model.
func (c *deskCase) owned(o ...agent.Outcome) {
	c.t.Helper()
	c.right("o", wire.Asks)
	c.a.keep(func(x *Config) {
		x.Accounts = slices.Clone(x.Accounts)
		x.Accounts[1].Sees, x.Accounts[1].Aims = []string{"m"}, o
	})
	c.a.works.change(c.id, func(w *work) { w.Account, w.Model, w.Real = "o", "m", "m" })
}

func (c *deskCase) look(in map[string]any) result {
	c.t.Helper()
	in["do"] = "look"
	return get(c.t, c.use(c.id, in))
}

func TestPlacesGoTheWayOfTheModel(t *testing.T) {
	left := desk.Picture{Width: 1280, Height: 720, Bounds: desk.Rect{X: -2560, Y: 0, Width: 2560, Height: 1440}}
	part := desk.Picture{Width: 640, Height: 360, Bounds: desk.Rect{X: -640, Y: 1080, Width: 640, Height: 360}}
	for _, c := range []struct {
		way    string
		p      desk.Picture
		x, y   float64
		px, py int
		ok     bool
	}{
		{asIs, left, 640, 360, -1280, 720, true},
		{agent.Pixels, left, 640, 360, -1280, 720, true},
		{agent.Scale, left, 500, 500, -1280, 720, true},
		{agent.Scale, left, 0, 0, -2560, 0, true},
		{agent.Scale, left, 1000, 1000, -1, 1439, true},
		{agent.Scale, left, 1000.1, 5, 0, 0, false},
		{agent.Scale, left, 5, -0.1, 0, 0, false},
		{agent.Scale, left, math.NaN(), 5, 0, 0, false},
		{agent.Scale, part, 500, 500, -320, 1260, true},
		{agent.Scale, part, 1000, 1000, -1, 1439, true},
		{agent.Pixels, part, 320, 180, -320, 1260, true},
		{agent.Pixels, left, 1280, 5, 0, 0, false},
		{"", left, 5, 5, 0, 0, false},
	} {
		s := &task{shown: c.p, way: c.way}
		x, y, err := s.pixel(c.x, c.y)
		if (err == nil) != c.ok || abs(x-c.px) > 1 || abs(y-c.py) > 1 {
			t.Errorf("%+v: %d %d %v", c, x, y, err)
		}
		if c.ok && c.way == agent.Scale && c.x < 1000 {
			if bx, by := s.asked(c.p, x, y); abs(bx-int(c.x)) > 1 || abs(by-int(c.y)) > 1 {
				t.Errorf("%+v: back it is %d %d", c, bx, by)
			}
		}
	}
}

func abs(n int) int { return max(n, -n) }

func TestAnOwnModelClicksWhatItMeans(t *testing.T) {
	c := newDesk(t)
	c.owned(agent.Outcome{Model: "m", Way: agent.Scale, Hits: 24, Of: 24})
	out := c.use(c.id, map[string]any{"do": "start", "program": "notes", "task": "fill in a field"})
	q := c.ask(c.phone, c.id, 1)
	c.answer(c.phone, c.id, q.ID, true)
	got := get(t, out)
	if !got.ok || !strings.Contains(got.text, "from 0 at the left edge of the picture to 1000") || strings.Contains(got.text, "300 x 100") {
		t.Fatalf("%+v", got)
	}
	got = c.act(click(200, 500))
	if s := c.m.done(); len(s) != 1 || s[0].X != 60 || s[0].Y != 50 || !strings.Contains(got.text, "Step 1 clicked at 200, 500 of this picture, and the window changed") {
		t.Fatalf("%+v %+v", s, got)
	}
	// In the part around 60, 50, which is 40 x 20 pixels of the screen.
	if got = c.look(map[string]any{"x": 200, "y": 500}); !got.ok || !strings.Contains(got.text, "only the part") || !strings.Contains(got.text, "to 1000") {
		t.Fatalf("%+v", got)
	}
	c.act(click(250, 500))
	if s := c.m.done(); len(s) != 2 || s[1].X != 50 || s[1].Y != 50 {
		t.Errorf("in the part: %+v", s)
	}
	c.act(click(250, 500)) // the whole screen again
	if s := c.m.done(); len(s) != 3 || s[2].X != 75 {
		t.Errorf("after the part: %+v", s)
	}
	if got = c.look(map[string]any{"x": 500, "y": 500}); !strings.Contains(got.text, "belongs to another program") {
		t.Errorf("a closer look at another program: %+v", got)
	}
	c.look(map[string]any{"x": 320, "y": 500}) // from 76 to 116, so Mail is in it
	if got = c.act(click(900, 500)); !strings.Contains(got.text, "belongs to another program") || len(c.m.done()) != 3 {
		t.Errorf("another program in the part: %+v", got)
	}
	if got = c.look(map[string]any{"x": 5}); got.ok {
		t.Errorf("half a place: %+v", got)
	}
}

// TestWithoutAPassedTestNoPlaces tries each kind of step with a place.
func TestWithoutAPassedTestNoPlaces(t *testing.T) {
	for name, o := range map[string][]agent.Outcome{"never tested": nil, "badly": {{Model: "m", Hits: 9, Of: 24}}, "another model": {{Model: "n", Way: agent.Scale}}} {
		c := newDesk(t)
		c.owned(o...)
		p := &pointer{}
		p.down.Store(true) // so the test at the start finds nothing
		ownPointer(t, c.a, p, "m")
		out := c.use(c.id, map[string]any{"do": "start", "program": "notes", "task": "fill in a field"})
		q := c.ask(c.phone, c.id, 1)
		c.answer(c.phone, c.id, q.ID, true)
		if got := get(t, out); !got.ok || !strings.Contains(got.text, "not click or give places") {
			t.Fatalf("%s: %+v", name, got)
		}
		for _, s := range []map[string]any{click(5, 5), {"do": "move", "x": 5, "y": 5}, {"do": "drag", "x": 5, "y": 5, "to_x": 9, "to_y": 9}, {"do": "scroll", "x": 5, "y": 5, "down": 1}} {
			if got := c.act(s); strings.Contains(got.text, "Did 1") || len(c.m.done()) != 0 {
				t.Errorf("%s: %v went through: %+v", name, s, got)
			}
		}
		if got := c.look(map[string]any{"x": 5, "y": 5}); !strings.Contains(got.text, "You cannot look closer there") {
			t.Errorf("%s: %+v", name, got)
		}
		if got := c.act(map[string]any{"do": "type", "text": "x"}); !strings.Contains(got.text, "Did 1 of 1") {
			t.Errorf("%s: it cannot type: %+v", name, got)
		}
	}
}

// TestStartTestsAModelFirst: at the start nobody knows how it points.
func TestStartTestsAModelFirst(t *testing.T) {
	c := newDesk(t)
	c.owned()
	ownPointer(t, c.a, &pointer{at: onScale}, "m")
	out := c.use(c.id, map[string]any{"do": "start", "program": "notes", "task": "fill in a field"})
	q := c.ask(c.phone, c.id, 1)
	c.answer(c.phone, c.id, q.ID, true)
	if got := get(t, out); !got.ok || !strings.Contains(got.text, "to 1000") {
		t.Errorf("%+v", got)
	}
}

func TestAClickThatChangesNothing(t *testing.T) {
	c := newDesk(t)
	button, field := image.Rect(10, 40, 30, 60), image.Rect(60, 40, 90, 60)
	var after atomic.Int64 // when the field shows
	c.m.set(func() {
		c.m.screen = func(m *madeUp) []byte {
			if at := after.Load(); at != 0 && time.Now().UnixNano() >= at {
				return drawScreen(button, field)
			}
			return drawScreen(button)
		}
	})
	c.begin(1, 10)
	got := c.act(click(20, 50))
	if !strings.Contains(got.text, "Did 1 of 1") || !strings.Contains(got.text, "Step 1 clicked at 20, 50 of this picture, and nothing changed") {
		t.Fatalf("%+v", got)
	}
	if got = c.act(click(25, 55)); !strings.Contains(got.text, "Look closer first") || len(c.m.done()) != 1 {
		t.Errorf("the same place again: %+v", got)
	}
	c.look(map[string]any{}) // the whole screen is no closer look
	if got = c.act(click(20, 50)); !strings.Contains(got.text, "Look closer first") || len(c.m.done()) != 1 {
		t.Errorf("after the whole screen: %+v", got)
	}
	if got = c.act(click(60, 50), click(61, 50)); !strings.Contains(got.text, "Did 1 of 2") || !strings.Contains(got.text, "Look closer first") || len(c.m.done()) != 2 {
		t.Errorf("another place, and that one twice in one call: %+v", got)
	}
	c.look(map[string]any{"x": 61, "y": 50})
	if c.act(click(40, 20)); len(c.m.done()) != 3 {
		t.Errorf("after a closer look: %+v", c.m.done())
	}
	after.Store(time.Now().Add(-time.Second).UnixNano())
	if got = c.act(click(61, 50)); len(c.m.done()) != 4 {
		t.Errorf("the window looks different by now: %+v", got)
	}
	after.Store(time.Now().Add(150 * time.Millisecond).UnixNano()) // gone now, and back in a moment
	c.look(map[string]any{"x": 61, "y": 50})
	if got = c.act(click(40, 20)); !strings.Contains(got.text, "and the window changed") {
		t.Errorf("a change that takes a moment: %+v", got)
	}
}

// TestNothingComesUnderAClick: what is allowed can change while the picture
// before a click is taken.
func TestNothingComesUnderAClick(t *testing.T) {
	for name, change := range map[string]func(c *deskCase){
		"another window":     func(c *deskCase) { c.m.front = 1 },
		"the window moved":   func(c *deskCase) { c.m.moved = 7 },
		"a console":          func(c *deskCase) { c.m.class = []string{"ConsoleWindowClass"} },
		"no server any more": func(c *deskCase) { c.a.desks.of(c.id).mute.Store(true) },
		"the right went":     func(c *deskCase) { c.a.keep(func(x *Config) { x.Desk = false }) },
	} {
		c := newDesk(t)
		c.begin(1, 10)
		c.m.set(func() { c.m.during = func() { change(c) } })
		if got := c.act(click(5, 5)); strings.Contains(got.text, "Did 1") || len(c.m.done()) != 0 {
			t.Errorf("%s: it was clicked: %+v", name, got)
		}
	}
}
