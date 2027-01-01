//go:build !windows

package app

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/wire"
)

// deskCards is a session with a yes for one program, in which some steps wait for a yes of their own.
type deskCards struct {
	*deskCase
	last int64 // number of the last wait
}

func newDeskCards(t *testing.T, minutes int) *deskCards {
	t.Helper()
	quietFor(t, 400*time.Millisecond)
	c := &deskCards{deskCase: newDesk(t)}
	c.shade(100)
	c.begin(1, minutes)
	return c
}

// shade is what the screen shows from now on.
func (c *deskCards) shade(to uint8) {
	c.m.set(func() { c.m.screen = func(*madeUp) []byte { return drawnAs(to) } })
}

var (
	pressEnter = map[string]any{"do": "key", "keys": []string{"enter"}}
	pressA     = map[string]any{"do": "key", "keys": []string{"a"}}
)

func (c *deskCards) does(steps ...map[string]any) chan result {
	return c.use(c.id, map[string]any{"do": "act", "steps": steps})
}

// waits gives how the page shows the step that waits, once there is a new one.
func (c *deskCards) waits(out chan result) (now wire.Desktop) {
	c.t.Helper()
	eventually(c.t, "a step waits for a yes", func() bool {
		select {
		case got := <-out:
			c.t.Fatalf("it did not wait: %+v", got)
		default:
		}
		now = c.state(c.id)
		return now.State == wire.DeskReview && now.Wait > c.last
	})
	c.last = now.Wait
	return now
}

// A Stop can come just as the last picture of a call is made. That one no longer goes to the model.
func TestNoPictureAfterAStop(t *testing.T) {
	c := newDeskCards(t, 30)
	x := c.a.desks.of(c.id)
	c.m.set(func() {
		c.m.screen = func(m *madeUp) []byte {
			if c.a.desks.detach(x, stoppedBy) { // and its driver closes a moment later
				go c.a.finishTask(x, wire.DeskEnded, "")
			}
			return drawnAs(100)
		}
	})
	if got := get(t, c.use(c.id, map[string]any{"do": "look"})); got.ok || strings.Count(got.text, "The user stopped") != 1 {
		t.Errorf("the model hears %+v", got)
	}
}

// yes is a person who approves on a phone what they saw.
func (c *deskCards) yes(wait int64) int {
	code, _ := c.do(c.phone, "POST", "/api/sessions/"+c.id+"/desk", map[string]any{"do": wire.DeskApprove, "wait": wait}, nil)
	return code
}

// inWindow is one at the computer, who clicks for it.
func (c *deskCards) inWindow(do string, wait int64) int {
	c.m.somebody.touches()
	return atHandler(c.win, "POST", "/api/sessions/"+c.id+"/desk", map[string]any{"do": do, "wait": wait})
}

// stays sees that a step goes on waiting, and that nothing is done.
func (c *deskCards) stays(when string, out chan result, done int) {
	c.t.Helper()
	time.Sleep(4 * deskPace)
	now := c.state(c.id)
	if len(out) != 0 || len(c.m.done()) != done || now.State != wire.DeskReview || now.Wait != c.last {
		c.t.Errorf("%s: %d answers, %d steps, and the page has %+v", when, len(out), len(c.m.done()), now)
	}
}

func (c *deskCards) did(out chan result, text string, steps int) {
	c.t.Helper()
	if got := get(c.t, out); !got.ok || !strings.Contains(got.text, text) || len(c.m.done()) != steps {
		c.t.Errorf("%d steps in all, and the model hears %+v", len(c.m.done()), got)
	}
}

// TestCardOnThePhone: a phone gets the picture and the whole step, and its yes lets that happen.
// Until then the hands are off everything.
func TestCardOnThePhone(t *testing.T) {
	c := newDeskCards(t, 10)
	long := map[string]any{"do": "type", "text": strings.Repeat("<one> & \U0001F600\n", mostText/10)}
	for i, x := range []struct {
		step        map[string]any
		press, text string
	}{
		{pressEnter, "Enter", ""},
		{map[string]any{"do": "key", "keys": []string{"ctrl", "w"}, "about": "close the list"}, "Ctrl+W", ""},
		{map[string]any{"do": "key", "keys": []string{"alt", "f4"}}, "Alt+F4", ""},
		{map[string]any{"do": "type", "text": "one\n\n  two\tthree"}, "", "one\n\n  two\tthree"},
		{long, "", long["text"].(string)},
	} {
		out := c.does(x.step, map[string]any{"do": "move", "x": 5, "y": 6})
		now := c.waits(out)
		if now.Press != x.press || now.Type != x.text || now.Program != "Notes" || now.Until == 0 || now.Itself {
			t.Errorf("the page has %+v", now)
		}
		if code, _ := c.do(c.phone, "GET", "/api/sessions/"+c.id+"/screen", nil, nil); code != 200 {
			t.Errorf("no picture: %d", code)
		}
		if c.m.running() != 0 || c.a.guarded() || !slices.Contains(deskUsed, now.State) {
			t.Error("something still has the mouse and keyboard")
		}
		c.press(c.id, wire.DeskResume)
		c.stays("Go on is no yes", out, 2*i)
		c.m.set(func() { c.m.front = 1 }) // a person did something else meanwhile
		if code := c.yes(now.Wait); code != 204 {
			t.Fatalf("a yes: %d", code)
		}
		c.did(out, "Did 2 of 2 steps", 2*i+2)
		done := c.m.done()
		if s := done[2*i]; s.Text != x.text || x.press != "" && keysOf(s.Keys) != x.press || done[2*i+1].X != 5 || done[2*i+1].Y != 6 {
			t.Errorf("done: %+v", done[2*i:])
		}
		eventually(t, "the page goes on", func() bool {
			now := c.state(c.id)
			return now.State == wire.DeskLive && now.Press+now.Type == "" && !now.Missed
		})
	}
	if c.m.dives != 0 || !c.m.somebody.marks() {
		t.Errorf("%d DeskDives", c.m.dives)
	}
	if c.m.most != 1 {
		t.Errorf("%d drivers at once", c.m.most)
	}
	c.did(c.does(pressA, click(5, 5)), "Did 2 of 2 steps", 12) // nothing of these waits

	// Who uses the computer is not disturbed by a yes from elsewhere.
	out := c.does(pressEnter)
	now := c.waits(out)
	c.m.somebody.touches()
	c.yes(now.Wait)
	eventually(t, "it waits for them", func() bool { d := c.state(c.id); return d.State == wire.DeskPaused && d.Itself && d.Back > 0 })
	c.did(out, "Did 1 of 1", 13)
	if d := time.Since(c.m.somebody.Last()); d < deskQuiet {
		t.Errorf("it was done %v after they touched something", d)
	}
}

// TestCardIsForOneStep: a yes names the wait that the person saw, and does nothing to another one,
// also not when it comes twice, late or after a restart.
func TestCardIsForOneStep(t *testing.T) {
	c := newDeskCards(t, 10)
	out := c.does(pressEnter, pressEnter)
	first := c.waits(out)
	for name, wait := range map[string]int64{"no number": 0, "another number": first.Wait - 1, "a later number": first.Wait + 1} {
		if code := c.yes(wait); code != 409 {
			t.Errorf("%s: %d", name, code)
		}
		c.a.deskWord(c.id, wire.DeskApprove, wait) // whatever the server lets through
	}
	c.stays("another yes", out, 0)
	if code := c.yes(first.Wait); code != 204 {
		t.Fatalf("a yes: %d", code)
	}
	c.a.deskWord(c.id, wire.DeskApprove, first.Wait) // twice
	second := c.waits(out)
	if n := len(c.m.done()); n != 1 {
		t.Fatalf("%d steps after one yes", n)
	}
	if code := c.yes(first.Wait); code != 409 {
		t.Errorf("the yes of before: %d", code)
	}
	if code, _ := c.do(c.phone, "POST", "/api/sessions/"+c.id+"/desk", map[string]any{"do": wire.DeskSkip, "wait": first.Wait}, nil); code != 409 {
		t.Errorf("a Skip of before: %d", code)
	}
	c.a.deskWord(c.id, wire.DeskSkip, first.Wait)
	c.a.deskWord(c.id, wire.DeskApprove, first.Wait)
	c.stays("the yes of before", out, 1)
	c.yes(second.Wait)
	c.did(out, "Did 2 of 2", 2)
	c.a.deskWord(c.id, wire.DeskApprove, second.Wait) // late
	eventually(t, "the server hears that the step is over", func() bool { return c.state(c.id).State != wire.DeskReview })
	if code := c.yes(second.Wait); code != 409 {
		t.Errorf("a late yes: %d", code)
	}
	out = c.does(pressEnter)
	third := c.waits(out)
	c.stays("after a late yes", out, 2)

	// A Skip is about one step too, and then the call ends.
	c.press(c.id, wire.DeskSkip)
	c.did(out, "Step 1 was not done: The user skipped the last step", 2)
	c.a.deskWord(c.id, wire.DeskApprove, third.Wait)

	out = c.does(pressEnter)
	fourth := c.waits(out)
	c.again()
	c.a.deskWord(c.id, wire.DeskApprove, fourth.Wait)
	if code := c.yes(fourth.Wait); code != 409 {
		t.Errorf("after a restart: %d", code)
	}
	if n := len(c.m.done()); n != 2 || c.a.desks.of(c.id) != nil {
		t.Errorf("after a restart: %d steps", n)
	}
}

// TestCardOnAChangedWindow: the yes is for the window, its place and the picture that the person
// saw. If one of these is another one by then nothing is done, and the model and the page hear it.
func TestCardOnAChangedWindow(t *testing.T) {
	for name, x := range map[string]struct {
		do   func(c *deskCards)
		done bool
	}{
		"another picture":     {func(c *deskCards) { c.shade(200) }, false},
		"another place":       {func(c *deskCards) { c.m.set(func() { c.m.moved = 7 }) }, false},
		"another window":      {func(c *deskCards) { c.m.set(func() { c.m.front, c.m.fixed = 1, true }) }, false},
		"a terminal by now":   {func(c *deskCards) { c.m.set(func() { c.m.class = []string{"ConsoleWindowClass"} }) }, false},
		"another one, behind": {func(c *deskCards) { c.m.set(func() { c.m.front = 1 }) }, true},
		"nothing":             {func(*deskCards) {}, true},
	} {
		for _, late := range []bool{false, true} { // while Hands starts again
			t.Run(fmt.Sprintf("%s, after the yes %v", name, late), func(t *testing.T) {
				c := newDeskCards(t, 10)
				out := c.does(pressEnter, pressA)
				now := c.waits(out)
				if late {
					c.m.set(func() { c.m.starts = func() { x.do(c) } })
				} else {
					x.do(c)
				}
				c.yes(now.Wait)
				if x.done {
					c.did(out, "Did 2 of 2", 2)
					return
				}
				if got := get(t, out); !strings.Contains(got.text, "Step 1 was not done: the window, or what it shows") || len(c.m.done()) != 0 {
					t.Errorf("%d steps, and the model hears %+v", len(c.m.done()), got)
				}
				eventually(t, "the page says it", func() bool { d := c.state(c.id); return d.State == wire.DeskLive && d.Missed })
				c.m.set(func() { c.m.starts, c.m.front, c.m.fixed, c.m.class = nil, 0, false, nil })
				get(t, c.use(c.id, map[string]any{"do": "look"}))
				c.did(c.does(pressA), "Did 1 of 1", 1)
				eventually(t, "the page goes on", func() bool { return !c.state(c.id).Missed })
			})
		}
	}
}

// digits are small ones, as a program draws them.
var digits = map[rune][]string{
	'0': {".###.", "#...#", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."},
	'1': {"..#..", ".##..", "..#..", "..#..", "..#..", "..#..", "..#..", "..#.."},
	'3': {".###.", "#...#", "....#", "..##.", "....#", "....#", "#...#", ".###."},
	'8': {".###.", "#...#", "#...#", ".###.", "#...#", "#...#", "#...#", ".###."},
}

// glass is a white screen with a number in the first window.
func glass(wide int, number string) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, wide, wide*9/16))
	draw.Draw(m, m.Rect, image.White, image.Point{}, draw.Src)
	for i, r := range number {
		for y, row := range digits[r] {
			for x, c := range row {
				if c == '#' {
					m.Set(20+i*7+x, 40+y, color.Black)
				}
			}
		}
	}
	return m
}

func bar(m *image.RGBA, r image.Rectangle) { draw.Draw(m, r, image.Black, image.Point{}, draw.Src) }

var shrinks sync.Map // the pictures that were made, by their screen, because each takes long

// shrunk is the picture of such a screen, as Hands makes it. Nobody draws on that screen after it.
func shrunk(m *image.RGBA) desk.Picture {
	if p, ok := shrinks.Load(m); ok {
		return p.(desk.Picture)
	}
	w, h := 1280, 720
	out, by := image.NewRGBA(image.Rect(0, 0, w, h)), float64(m.Rect.Dx())/float64(w)
	at := func(v float64) (int, float64) { return int(v), v - float64(int(v)) }
	for y := range h {
		for x := range w { // each pixel is of the four around its middle
			x0, dx := at(max((float64(x)+0.5)*by-0.5, 0))
			y0, dy := at(max((float64(y)+0.5)*by-0.5, 0))
			x1, y1 := min(x0+1, m.Rect.Dx()-1), min(y0+1, m.Rect.Dy()-1)
			v := func(x, y int) float64 { return float64(m.Pix[m.PixOffset(x, y)]) }
			g := uint8((v(x0, y0)*(1-dx)+v(x1, y0)*dx)*(1-dy) + (v(x0, y1)*(1-dx)+v(x1, y1)*dx)*dy)
			out.SetRGBA(x, y, color.RGBA{g, g, g, 255})
		}
	}
	var b bytes.Buffer
	jpeg.Encode(&b, out, &jpeg.Options{Quality: 85})
	p := desk.Picture{JPEG: b.Bytes(), Width: w, Height: h, Bounds: desk.Rect{Width: m.Rect.Dx(), Height: m.Rect.Dy()}}
	shrinks.Store(m, p)
	return p
}

// TestCardSeesEachPixel: one small digit that changes while the card is open is enough, on a large
// screen too. A caret that blinks is no change. What never rests gets no card, because no yes could
// count for it.
func TestCardSeesEachPixel(t *testing.T) {
	const blink = 50 * time.Millisecond
	c := newDeskCards(t, 30) // for all of them, because each takes long to begin
	for _, wide := range []int{1920, 2560} {
		plain := func(number string) func() *image.RGBA {
			m := glass(wide, number)
			return func() *image.RGBA { return m }
		}
		blinks := func(number string, height int) func() *image.RGBA {
			off, on := glass(wide, number), glass(wide, number)
			bar(on, image.Rect(50, 38, 51, 38+height))
			began := time.Now()
			return func() *image.RGBA {
				if time.Since(began)/blink%2 == 0 {
					return on
				}
				return off
			}
		}
		drawn := func(number string, r image.Rectangle) func() *image.RGBA {
			m := glass(wide, number)
			bar(m, r)
			return func() *image.RGBA { return m }
		}
		for name, x := range map[string]struct {
			was, is func() *image.RGBA
			done    bool
		}{
			"3 to 8":                         {plain("1031"), plain("1081"), false},
			"8 to 3":                         {plain("1081"), plain("1031"), false},
			"8 to 0":                         {plain("1081"), plain("1001"), false},
			"0 to 1":                         {plain("1001"), plain("1101"), false},
			"3 to 8 beside a caret":          {blinks("1031", 12), blinks("1081", 12), false},
			"a caret that blinks":            {blinks("1031", 12), blinks("1031", 12), true},
			"a caret that stops, and shows":  {blinks("1031", 12), drawn("1031", image.Rect(50, 38, 51, 50)), true},
			"a caret that stops, and is off": {blinks("1031", 12), plain("1031"), true},
			"a caret at another place":       {blinks("1031", 12), drawn("1031", image.Rect(57, 38, 58, 50)), false},
			"a line that nobody saw blink":   {plain("1031"), drawn("1031", image.Rect(50, 38, 51, 50)), false},
			"nothing":                        {plain("1031"), plain("1031"), true},
		} {
			c.m.set(func() { c.m.glass = x.was })
			get(t, c.use(c.id, map[string]any{"do": "look"}))
			out, had := c.does(pressEnter), len(c.m.done())
			now := c.waits(out)
			c.m.set(func() { c.m.glass = x.is })
			c.yes(now.Wait)
			got, want := get(t, out), []string{"Step 1 was not done: the window, or what it shows", "such as a clock or a video"}
			if x.done {
				want = []string{"Did 1 of 1"}
			}
			for _, w := range want {
				if !strings.Contains(got.text, w) {
					t.Errorf("%d wide, %s: the model hears %+v", wide, name, got)
				}
			}
			if n := len(c.m.done()) - had; (n == 1) != x.done || n > 1 {
				t.Errorf("%d wide, %s: %d steps", wide, name, n)
			}
		}
	}
	t.Run("what never rests", func(t *testing.T) {
		n, had := 0, len(c.m.done())
		c.m.set(func() {
			c.m.glass = func() *image.RGBA {
				n++
				m := glass(1920, "1031")
				bar(m, image.Rect(20+n%50, 60, 24+n%50, 64))
				return m
			}
		})
		get(t, c.use(c.id, map[string]any{"do": "look"}))
		out := c.does(pressEnter)
		eventually(t, "an answer", func() bool { return len(out) > 0 || c.state(c.id).Wait > c.last })
		if len(out) == 0 {
			t.Fatal("it asks for a yes that cannot count")
		}
		if got := get(t, out); !strings.Contains(got.text, "Step 1 was not done: what this window shows keeps changing by itself") || len(c.m.done()) != had {
			t.Errorf("%d steps, and the model hears %+v", len(c.m.done()), got)
		}
	})
}

// TestCardStays: nobody has to hurry. Only the end of the time of the task takes it away.
func TestCardStays(t *testing.T) {
	c := newDeskCards(t, 30)
	out := c.does(pressEnter)
	now := c.waits(out)
	c.m.set(func() { c.m.later = 10 * time.Minute })
	c.stays("after ten minutes", out, 0)
	if after := c.state(c.id); after.Press != "Enter" || after.Until != now.Until {
		t.Errorf("after ten minutes the page has %+v", after)
	}
	if code := c.yes(now.Wait); code != 204 {
		t.Errorf("after ten minutes: %d", code)
	}
	c.did(out, "Did 1 of 1", 1)

	out = c.does(pressEnter)
	now = c.waits(out)
	c.m.set(func() { c.m.later = 31 * time.Minute })
	if got := get(t, out); got.ok || !strings.Contains(got.text, "The approved time is over") {
		t.Errorf("after the time: %+v", got)
	}
	eventually(t, "the page says it", func() bool { return c.state(c.id).State == wire.DeskOver })
	if code := c.yes(now.Wait); code != 409 || len(c.m.done()) != 1 {
		t.Errorf("a yes after the time: %d, and %d steps", code, len(c.m.done()))
	}
}

// TestCardInTheWindow: while a step waits nothing holds the mouse and keyboard, so a person at the
// computer can approve in the window there, also what another session asks. Just before the step
// that ends.
func TestCardInTheWindow(t *testing.T) {
	c := newDeskCards(t, 10)
	other := c.session(c.phone, c.a, c.dir, "c")
	question := func(want int) {
		t.Helper()
		out, id := make(chan bool, 1), ""
		before := 0
		for _, e := range c.events(c.phone, other) {
			if e.Kind == wire.Ask {
				before++
			}
		}
		go func() { out <- c.a.opt.Agent.Ask(other, wire.Event{Tool: "Bash", Text: "x", Detail: "x"}) }()
		id = c.ask(c.phone, other, before+1).ID
		if code := atHandler(c.win, "POST", "/api/sessions/"+other+"/answer", map[string]any{"id": id, "ok": true}); code != want {
			t.Errorf("a yes in the window for another session: %d, want %d", code, want)
		}
		if want != 204 {
			atHandler(c.win, "POST", "/api/sessions/"+other+"/answer", map[string]any{"id": id, "ok": false})
		}
		<-out
	}
	if code := c.inWindow(wire.DeskApprove, 1); code != 403 {
		t.Errorf("while the session has the mouse: %d", code)
	}
	c.m.somebody.mu.Lock()
	c.m.somebody.last = time.Time{}
	c.m.somebody.mu.Unlock()
	out := c.does(pressEnter)
	now := c.waits(out)
	question(204)
	if code := c.inWindow(wire.DeskApprove, now.Wait-1); code != 409 {
		t.Errorf("another number: %d", code)
	}
	c.stays("another number", out, 0)
	hold := make(chan bool)
	c.m.set(func() { c.m.starts = func() { <-hold } })
	if code := c.inWindow(wire.DeskApprove, now.Wait); code != 204 {
		t.Fatalf("a yes: %d", code)
	}
	eventually(t, "it is about to begin", c.a.guarded)
	question(403)
	if code := c.inWindow(wire.DeskApprove, now.Wait); code != 403 {
		t.Errorf("twice: %d", code)
	}
	c.m.set(func() { c.m.starts = nil })
	time.Sleep(deskQuiet) // those were touches of a person again
	close(hold)
	get(t, out) // that person came first

	n := len(c.m.done())
	out = c.does(pressEnter)
	eventually(t, "it waits or pauses", func() bool { return c.state(c.id).State != wire.DeskLive })
	for c.state(c.id).State != wire.DeskReview {
		select {
		case <-out:
			out = c.does(pressEnter)
		case <-time.After(deskPace):
		}
	}
	now = c.waits(out)
	if code := c.inWindow(wire.DeskApprove, now.Wait); code != 204 {
		t.Fatalf("a yes: %d", code)
	}
	at := c.m.somebody.Last()
	c.did(out, "Did 1 of 1", n+1)
	if d := time.Since(at); d < deskBusy {
		t.Errorf("it was done %v after the click for it", d)
	}

	out = c.does(pressEnter)
	now = c.waits(out)
	if code := c.inWindow(wire.DeskSkip, now.Wait); code != 204 {
		t.Errorf("a Skip: %d", code)
	}
	c.did(out, "The user skipped the last step", n+1)
}

// TestCardWithoutTheServer: the card stays when the connection breaks, and takes no yes until it is
// back: nobody could stop what comes then. A break after the yes takes that away.
func TestCardWithoutTheServer(t *testing.T) {
	c := newDeskCards(t, 10)
	task := c.a.desks.of(c.id)
	out := c.does(pressEnter)
	now := c.waits(out)
	gone := func() {
		t.Helper()
		c.loses.Store(func(path string) bool { return strings.HasPrefix(path, "/api/app/") })
		c.hs.CloseClientConnections()
		http.DefaultClient.CloseIdleConnections()
		eventually(t, "the app knows", func() bool { return c.a.alone(task) })
	}
	back := func() {
		t.Helper()
		c.loses.Store(func(string) bool { return false })
		eventually(t, "it is back", func() bool { return !c.a.alone(task) })
	}
	for range 2 {
		gone()
		if err := c.a.answersStep(c.id, wire.DeskApprove, now.Wait, false); err != errCutOff {
			t.Errorf("a yes without the server: %v", err)
		}
		if code := c.inWindow(wire.DeskApprove, now.Wait); code != 409 {
			t.Errorf("a yes in the window without the server: %d", code)
		}
		time.Sleep(4 * deskPace)
		if len(out) != 0 || len(c.m.done()) != 0 || c.a.desks.of(c.id) != task {
			t.Fatalf("without the server: %d answers, %d steps", len(out), len(c.m.done()))
		}
		back()
		eventually(t, "the page has it again, with the picture", func() bool {
			code, _ := c.do(c.phone, "GET", "/api/sessions/"+c.id+"/screen", nil, nil)
			d := c.state(c.id)
			return code == 200 && d.State == wire.DeskReview && d.Wait == now.Wait && d.Press == "Enter"
		})
	}
	if code := c.yes(now.Wait); code != 204 {
		t.Errorf("a yes once it is back: %d", code)
	}
	c.did(out, "Did 1 of 1", 1)

	for name, starts := range map[string]bool{"while it still waits for a person": false, "while Hands starts": true} {
		c.m.somebody.mu.Lock()
		c.m.somebody.last = time.Time{}
		c.m.somebody.mu.Unlock()
		out = c.does(pressEnter)
		now = c.waits(out)
		if starts {
			c.m.set(func() { c.m.starts = func() { c.m.set(func() { c.m.starts = nil }); gone() } })
			c.yes(now.Wait)
			eventually(t, name+": it breaks", func() bool { return c.a.alone(task) })
		} else {
			c.m.somebody.touches()
			c.yes(now.Wait)
			eventually(t, name, func() bool { return c.state(c.id).State == wire.DeskPaused })
			gone()
		}
		time.Sleep(4 * deskPace)
		if len(out) != 0 {
			t.Errorf("%s: it goes on without the server", name)
		}
		back()
		if got := get(t, out); !strings.Contains(got.text, "was not done") || !strings.Contains(got.text, "connection with the server") || len(c.m.done()) != 1 {
			t.Errorf("%s: %d steps, and the model hears %+v", name, len(c.m.done()), got)
		}
	}

	// A Skip needs no server, so in the window it counts at once. The model has to hear it, also
	// when the break is what it hears of first.
	for name, first := range map[string]bool{"a Skip during a break": true, "a break just after a Skip": false} {
		c.m.somebody.mu.Lock()
		c.m.somebody.last = time.Time{}
		c.m.somebody.mu.Unlock()
		out = c.does(pressEnter)
		now = c.waits(out)
		if first {
			gone()
		}
		if code := c.inWindow(wire.DeskSkip, now.Wait); code != 204 {
			t.Errorf("%s: %d", name, code)
		}
		if !first {
			gone()
		}
		time.Sleep(4 * deskPace)
		back()
		if got := get(t, out); !strings.Contains(got.text, "The user skipped the last step. Do not try it again") || len(c.m.done()) != 1 {
			t.Errorf("%s: %d steps, and the model hears %+v", name, len(c.m.done()), got)
		}
	}
}

// TestAYesForAllWhileACardWaits: a person lets the session use the computer. The step that waits is
// not done by that, and can be done again without a yes.
func TestAYesForAllWhileACardWaits(t *testing.T) {
	quietFor(t, 400*time.Millisecond)
	r := newWide(t)
	c := &deskCards{deskCase: r.deskCase}
	c.shade(100)
	r.asks("for one program", "notes", answerRun())
	out := c.does(pressEnter)
	c.waits(out)
	c.press(c.id, wire.DeskAll)
	if got := get(t, out); !got.ok || !strings.Contains(got.text, "so no step waits for a yes any more") || len(c.m.done()) != 0 {
		t.Errorf("%d steps, and the model hears %+v", len(c.m.done()), got)
	}
	c.did(c.does(pressEnter), "Did 1 of 1", 1)
	if n := len(c.m.done()); n != 1 || c.m.done()[0].Do != desk.Key {
		t.Errorf("%d steps", n)
	}
}
