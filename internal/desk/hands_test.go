package desk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// madeUpWindows is a Windows with two screens, one of them left of the first, that keeps what is
// sent.
type madeUpWindows struct {
	mu     sync.Mutex
	sent   [][]input
	front  Window
	down   bool
	locked error
	taken  bool
	takes  int                   // of the next call, if it is not all; -1 for none
	each   func(calls int)       // after each call
	shows  func() []byte         // on the screen
	shots  [][2]int              // sizes that were asked for
	last   time.Time             // that a person was there
	at     func(x, y int) Window // if it is not the one in front
	strips []Rect                // that were read
	paints func(part Rect, strip []byte)
}

var paperOpen = Window{ID: 7, Program: Program{Path: `C:\Apps\Notes.exe`}, Bounds: Rect{X: 100, Y: 100, Width: 400, Height: 300}}

func (m *madeUpWindows) set(f func())         { m.mu.Lock(); defer m.mu.Unlock(); f() }
func (m *madeUpWindows) Last() (at time.Time) { m.set(func() { at = m.last }); return at }
func (m *madeUpWindows) Taken() (is bool)     { m.set(func() { is = m.taken }); return is }
func (m *madeUpWindows) Locked() (err error)  { m.set(func() { err = m.locked }); return err }
func (m *madeUpWindows) Down() (is bool)      { m.set(func() { is = m.down }); return is }
func (m *madeUpWindows) Front() (Window, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.front, nil
}
func (m *madeUpWindows) At(x, y int) (w Window, err error) {
	m.set(func() {
		if w = m.front; m.at != nil {
			w = m.at(x, y)
		}
	})
	return w, nil
}
func (m *madeUpWindows) Screen(x, _ int, known bool) (Rect, error) {
	if known && x < 0 {
		return Rect{X: -800, Width: 800, Height: 600}, nil
	}
	return Rect{Width: 2560, Height: 1440}, nil
}
func (m *madeUpWindows) Shot(_ Rect, w, h int) (b []byte, err error) {
	m.set(func() {
		m.shots = append(m.shots, [2]int{w, h})
		if b = []byte("a picture"); m.shows != nil {
			b = m.shows()
		}
	})
	return b, nil
}
func (m *madeUpWindows) Raw(part Rect, each func([]byte) error) error {
	strip := make([]byte, part.Width*part.Height*4)
	m.set(func() {
		if m.strips = append(m.strips, part); m.paints != nil {
			m.paints(part, strip)
		}
	})
	return each(strip)
}
func (m *madeUpWindows) Key(name string) ([]uint16, bool) {
	known := map[string][]uint16{"ctrl": {0x11}, "shift": {0x10}, "alt": {0x12}, "enter": {enterKey}, "s": {'S'}, "S": {0x10, 'S'}, "f4": {0x73}, "delete": {0x2e}}
	c, ok := known[name]
	return c, ok
}
func (m *madeUpWindows) Send(list []input) (int, error) {
	n, calls, each := len(list), 0, (func(int))(nil)
	m.set(func() {
		if m.takes != 0 {
			n, m.takes = max(m.takes, 0), 0
		}
		m.sent = append(m.sent, slices.Clone(list[:n]))
		calls, each = len(m.sent), m.each
	})
	if each != nil {
		each(calls)
	}
	return n, nil
}

// wrote is the text that was sent.
func (m *madeUpWindows) wrote() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []rune{}
	for _, list := range m.sent {
		for _, x := range list {
			if !x.up && (x.kind == writes || x.kind == strikes) {
				out = append(out, rune(x.code))
			}
		}
	}
	return string(out)
}

// left tells what went down and never came up.
func (m *madeUpWindows) left() (out []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	down := map[string]int{}
	for _, list := range m.sent {
		for _, x := range list {
			if x.kind == moves || x.kind == wheels {
				continue
			}
			name := fmt.Sprint(x.kind, x.name, x.code)
			if down[name]++; x.up {
				down[name] = 0
			}
		}
	}
	for name, n := range down {
		if n > 0 {
			out = append(out, name)
		}
	}
	return out
}

func (m *madeUpWindows) calls() (n int) { m.set(func() { n = len(m.sent) }); return n }

func madeUpHands(t *testing.T, may May) (*madeUpWindows, *Hands) {
	t.Helper()
	m := &madeUpWindows{front: paperOpen}
	if may == nil {
		may = func(w Window) error {
			if w.ID != paperOpen.ID {
				return errors.New("another window")
			}
			return nil
		}
	}
	h, err := newHands(m, m, may)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	if _, err := h.Look(t.Context(), paperOpen.Bounds); err != nil {
		t.Fatal(err)
	}
	return m, h
}

func pausedNow(err error) bool {
	h := (*Halt)(nil)
	return errors.As(err, &h) && h.State == Paused
}

// TestHands holds own pictures and input to what they promise, on a made-up Windows.
func TestHands(t *testing.T) {
	long := strings.Repeat("0123456789", 10)
	click := Step{Do: Click, X: 150, Y: 150, Button: "left", Count: 2}
	drag := Step{Do: Drag, X: 150, Y: 150, ToX: 300, ToY: 200}

	t.Run("one at a time", func(t *testing.T) {
		m, h := madeUpHands(t, nil)
		if _, err := newHands(m, m, nil); !errors.Is(err, errHandsUsed) {
			t.Errorf("a second one: %v", err)
		}
		if _, err := Start(t.Context(), t.TempDir()); !errors.Is(err, errHandsUsed) {
			t.Errorf("a DeskDive beside it: %v", err)
		}
		h.Close()
		m.set(func() { m.taken = true })
		if _, err := newHands(m, m, nil); err == nil {
			t.Error("it starts beside a DeskDive")
		}
		m.set(func() { m.taken, m.locked = false, ErrLocked })
		if _, err := newHands(m, m, nil); !errors.Is(err, ErrLocked) {
			t.Errorf("it starts on a locked screen: %v", err)
		}
		m.set(func() { m.locked = nil })
		x, err := newHands(m, m, nil)
		if err != nil {
			t.Fatalf("what did not start keeps the place: %v", err)
		}
		x.Close()
		if h.Owns(paperOpen) {
			t.Error("a window is its own")
		}
	})

	t.Run("pictures", func(t *testing.T) {
		m, h := madeUpHands(t, nil)
		p, err := h.Look(t.Context(), Rect{X: -400, Y: 10, Width: 100, Height: 100})
		if err != nil || p.Bounds != (Rect{X: -800, Width: 800, Height: 600}) || p.Width != 800 || p.Height != 600 {
			t.Errorf("the second screen: %+v %v", p, err)
		}
		if p, err = h.Look(t.Context(), Rect{}); err != nil || p.Width != 1280 || p.Height != 720 || p.Bounds.Width != 2560 {
			t.Errorf("a large screen: %d x %d of %+v, %v", p.Width, p.Height, p.Bounds, err)
		}
		if p, err = h.Closer(t.Context(), 2559, 0); err != nil || p.Width != 640 || p.Height != 360 || p.Bounds != (Rect{X: 1920, Width: 640, Height: 360}) {
			t.Errorf("a sharp part: %+v %v", p, err)
		}
		if _, err = h.Closer(t.Context(), -5, 5); err == nil {
			t.Error("a sharp part of a screen that was not in the picture")
		}
		if w, high := fits(1080, 1920); w != 720 || high != 1280 {
			t.Errorf("a screen on its side: %d x %d", w, high)
		}
		m.set(func() { m.locked = ErrLocked })
		if _, err = h.Look(t.Context(), Rect{}); !errors.Is(err, ErrLocked) {
			t.Errorf("a locked screen: %v", err)
		}
	})

	t.Run("what goes to Windows", func(t *testing.T) {
		key := func(c uint16, up bool) input { return input{kind: strikes, code: c, up: up} }
		to := func(x, y int) input { return input{kind: moves, x: x, y: y} }
		left := func(up bool) input { return input{kind: clicks, name: "left", up: up} }
		for name, x := range map[string]struct {
			step Step
			want [][]input
		}{
			"keys go down and up in one call": {Step{Do: Key, Keys: []string{"ctrl", "shift", "S"}}, [][]input{{key(0x11, false), key(0x10, false), key('S', false), key('S', true), key(0x10, true), key(0x11, true)}}},
			"a large letter with Ctrl":        {Step{Do: Key, Keys: []string{"ctrl", "S"}}, [][]input{{key(0x11, false), key('S', false), key('S', true), key(0x11, true)}}},
			"a large letter":                  {Step{Do: Key, Keys: []string{"S"}}, [][]input{{key(0x10, false), key('S', false), key('S', true), key(0x10, true)}}},
			"Enter":                           {Step{Do: Key, Keys: []string{"enter"}}, [][]input{{key(enterKey, false), key(enterKey, true)}}},
			"a double click":                  {click, [][]input{{to(150, 150)}, {to(150, 150), left(false), left(true), left(false), left(true)}}},
			"a move":                          {Step{Do: Move, X: 1, Y: 2}, [][]input{{to(1, 2)}}},
			"a scroll":                        {Step{Do: Scroll, X: 1, Y: 2, Delta: -2}, [][]input{{to(1, 2)}, {{kind: wheels, turns: -2}}}},
		} {
			m, h := madeUpHands(t, nil)
			if err := h.Do(t.Context(), x.step); err != nil || !slices.EqualFunc(m.sent, x.want, slices.Equal[[]input]) {
				t.Errorf("%s: %v\n%v\nand not\n%v", name, err, m.sent, x.want)
			}
			h.Close()
		}
		m, h := madeUpHands(t, nil)
		if err := h.Do(t.Context(), drag); err != nil || len(m.left()) > 0 {
			t.Errorf("a drag: %v, still down %v", err, m.left())
		}
		last := m.sent[len(m.sent)-2]
		if up := m.sent[len(m.sent)-1]; !slices.Equal(up, []input{left(true)}) || last[0] != to(300, 200) {
			t.Errorf("a drag ends with %v and %v", last, up)
		}
	})

	t.Run("a text goes in pieces", func(t *testing.T) {
		asked := 0
		m, h := madeUpHands(t, func(Window) error { asked++; return nil })
		if err := h.Do(t.Context(), Step{Do: Type, Text: "a\r\nb\tc" + long}); err != nil {
			t.Fatal(err)
		}
		if got := m.wrote(); got != "a\rb\tc"+long {
			t.Errorf("it wrote %q", got)
		}
		if asked != 6 || len(m.sent) != 6 {
			t.Errorf("%d calls, and asked %d times", len(m.sent), asked)
		}
		for _, list := range m.sent {
			if len(list) > 2*piece {
				t.Errorf("a piece of %d", len(list)/2)
			}
		}
		if len(m.left()) > 0 {
			t.Errorf("still down: %v", m.left())
		}
		m.set(func() { m.sent = nil })
		if err := h.Do(t.Context(), Step{Do: Type, Text: strings.Repeat("x", 19) + "\U0001F600"}); err != nil || len(m.sent) != 1 {
			t.Errorf("a sign of two parts is cut in two: %v %d", err, len(m.sent))
		}
		m.set(func() { m.sent = nil })
		if err := h.Do(t.Context(), Step{Do: Type, Text: "fine \x1b"}); !Untouched(err) || m.calls() > 0 {
			t.Errorf("a sign that is no letter: %v", err)
		}
	})

	// What ends a step, before it and halfway.
	other := paperOpen
	other.ID++
	for name, x := range map[string]struct {
		do   func(m *madeUpWindows, h *Hands)
		fits func(error) bool
	}{
		"a person":              {func(m *madeUpWindows, _ *Hands) { m.set(func() { m.last = time.Now() }) }, pausedNow},
		"a key that is held":    {func(m *madeUpWindows, _ *Hands) { m.set(func() { m.down = true }) }, pausedNow},
		"another window":        {func(m *madeUpWindows, _ *Hands) { m.set(func() { m.front = other }) }, func(err error) bool { return strings.Contains(err.Error(), "another window") }},
		"a locked screen":       {func(m *madeUpWindows, _ *Hands) { m.set(func() { m.locked = ErrLocked }) }, func(err error) bool { return errors.Is(err, ErrLocked) }},
		"a Stop":                {func(_ *madeUpWindows, h *Hands) { go h.Close(); <-h.stop }, func(err error) bool { return errors.Is(err, errHandsGone) }},
		"Windows takes nothing": {func(m *madeUpWindows, _ *Hands) { m.set(func() { m.takes = -1 }) }, func(err error) bool { return errors.Is(err, errNotTaken) }},
	} {
		for what, s := range map[string]Step{"a text": {Do: Type, Text: long}, "a click": click, "a drag": drag, "a scroll": {Do: Scroll, X: 150, Y: 150, Delta: 3}, "a key": {Do: Key, Keys: []string{"delete"}}} {
			t.Run(name+", "+what, func(t *testing.T) {
				m, h := madeUpHands(t, nil)
				halfway := map[string]int{"a text": 2, "a click": 1, "a drag": 5, "a scroll": 1}[what]
				if halfway == 0 || name == "a key that is held" && what == "a drag" {
					halfway = 99 // a key has no half, and during a drag it is the own button that is down
				}
				time.Sleep(time.Millisecond)
				m.each = func(n int) {
					if n == halfway {
						x.do(m, h)
					}
				}
				at := time.Now()
				err := h.Do(t.Context(), s)
				if halfway == 99 {
					if err != nil {
						t.Fatal(err)
					}
				} else if err == nil || !x.fits(err) || Untouched(err) {
					t.Errorf("halfway: %v", err)
				}
				n := m.calls()
				if took := time.Since(at); took > time.Second {
					t.Errorf("it ends after %v", took)
				}
				if halfway != 99 && (n < halfway || n > halfway+2) { // one that Windows did not take, and the button that comes up
					t.Errorf("%d calls, and it had to end after %d", n, halfway)
				}
				if left := m.left(); len(left) > 0 {
					t.Errorf("still down: %v", left)
				}
				m.each = nil
				h.Close()

				m, h = madeUpHands(t, nil)
				time.Sleep(time.Millisecond)
				x.do(m, h)
				err = h.Do(t.Context(), s)
				if err == nil || !x.fits(err) || name != "Windows takes nothing" && (!Untouched(err) || m.calls() > 0) {
					t.Errorf("before it: %v after %d calls", err, m.calls())
				}
			})
		}
	}

	t.Run("a drag that goes wrong is called off", func(t *testing.T) {
		escape := []input{{kind: strikes, code: 0x1b}, {kind: strikes, code: 0x1b, up: true}}
		back := []input{{kind: moves, x: 150, y: 150}, {kind: clicks, name: "left", up: true}}
		for name, x := range map[string]struct {
			do   func(m *madeUpWindows)
			want []input
		}{
			"a person":           {func(m *madeUpWindows) { m.last = time.Now() }, back},
			"a window over all":  {func(m *madeUpWindows) { m.front = other }, back}, // Escape would be for that one
			"a window elsewhere": {func(m *madeUpWindows) { m.front, m.at = other, func(int, int) Window { return paperOpen } }, back},
			// Escape goes to the window that is dragged in.
			"a window over the start that has no keys": {func(m *madeUpWindows) {
				m.last, m.at = time.Now(), func(int, int) Window { return other }
			}, append(slices.Clone(escape), back...)},
			// And else it ends at the place nearest to the start that is still of that window.
			"a window over the start": {func(m *madeUpWindows) {
				m.front, m.at = other, func(x, _ int) Window {
					if x < 155 {
						return other
					}
					return paperOpen
				}
			}, []input{{kind: moves, x: 159, y: 153}, {kind: clicks, name: "left", up: true}}},
		} {
			for _, halfway := range []int{3, 5, 2 + dragParts} { // the last one is at the end, before the button comes up
				if halfway > 5 && (name == "a window elsewhere" || name == "a window over the start") {
					continue // it ends in its own window then, so all is well
				}
				m, h := madeUpHands(t, nil)
				time.Sleep(time.Millisecond)
				m.each = func(n int) {
					if n == halfway {
						m.set(func() { x.do(m) })
					}
				}
				err := h.Do(t.Context(), drag)
				if last := m.sent[len(m.sent)-1]; err == nil || len(m.sent) != halfway+1 || !slices.Equal(last, x.want) {
					t.Errorf("%s at %d: %v, and it ends with %v", name, halfway, err, last)
				}
				h.Close()
			}
		}
	})

	t.Run("a touch at the moment that it begins", func(t *testing.T) {
		m, h := madeUpHands(t, nil)
		for at, want := range map[time.Duration]string{-1: "running", 0: Paused, 1: Paused} {
			m.set(func() { m.last = h.from.Add(at) })
			if state, err := h.State(t.Context()); state != want || err != nil {
				t.Errorf("%v later: %s %v", at, state, err)
			}
		}
	})

	t.Run("swapped buttons", func(t *testing.T) {
		for name, other := range map[string]string{"left": "right", "right": "left", "middle": "middle"} {
			if side(name, false) != name || side(name, true) != other {
				t.Errorf("%s: %s, and swapped %s", name, side(name, false), side(name, true))
			}
		}
	})

	t.Run("no input after Close", func(t *testing.T) {
		m, h := madeUpHands(t, nil)
		began := make(chan bool, 1)
		m.each = func(int) { offerTo(began) }
		done := make(chan error, 1)
		go func() { done <- h.Do(context.Background(), Step{Do: Type, Text: strings.Repeat(long, 20)}) }()
		<-began
		at := time.Now()
		h.Kill()
		n := m.calls()
		if took := time.Since(at); took > 100*time.Millisecond {
			t.Errorf("it ends after %v", took)
		}
		time.Sleep(5 * pieceRest)
		if m.calls() != n {
			t.Error("it wrote after that")
		}
		if err := <-done; !errors.Is(err, errHandsGone) {
			t.Error(err)
		}
		h.Close()
		if _, err := h.State(t.Context()); err == nil {
			t.Error("it says that it goes on")
		}
	})

	t.Run("the end of the turn", func(t *testing.T) {
		m, h := madeUpHands(t, nil)
		ctx, stop := context.WithCancelCause(t.Context())
		m.each = func(n int) {
			if n == 5 {
				stop(errors.New("the turn ended"))
			}
		}
		if err := h.Do(ctx, drag); err == nil || !strings.Contains(err.Error(), "the turn ended") || len(m.left()) > 0 || m.calls() > 6 {
			t.Errorf("%v after %d calls, still down %v", err, m.calls(), m.left())
		}
	})

	t.Run("a panic lets go", func(t *testing.T) {
		calls := 0
		m, h := madeUpHands(t, func(Window) error {
			if calls++; calls == 6 {
				panic("made up")
			}
			return nil
		})
		func() {
			defer func() { recover() }()
			h.Do(t.Context(), drag)
			t.Error("no panic")
		}()
		if m.calls() < 3 || len(m.left()) > 0 {
			t.Errorf("after %d calls still down: %v", m.calls(), m.left())
		}
	})

	t.Run("Windows takes a part", func(t *testing.T) {
		for step, takes := range map[*Step]int{{Do: Key, Keys: []string{"ctrl", "shift", "S"}}: 2, {Do: Type, Text: "abc"}: 3} {
			m, h := madeUpHands(t, nil)
			m.set(func() { m.takes = takes })
			if err := h.Do(t.Context(), *step); !errors.Is(err, errNotTaken) || Untouched(err) || len(m.left()) > 0 {
				t.Errorf("%+v: %v, still down %v", step, err, m.left())
			}
			h.Close()
		}
	})

	t.Run("refused at once", func(t *testing.T) {
		m, h := madeUpHands(t, nil)
		for _, s := range []Step{{Do: Key, Keys: []string{"alt", "tab"}}, {Do: Key, Keys: []string{"%"}}, {Do: Click, X: 9999, Y: 1, Button: "left"}, {Do: Drag, X: 1, Y: 1, ToX: -1, ToY: 1}, {Do: "dance"}} {
			if err := h.Do(t.Context(), s); err == nil || !Untouched(err) || m.calls() > 0 {
				t.Errorf("%+v: %v", s, err)
			}
		}
	})

	t.Run("steps that change nothing", func(t *testing.T) {
		m, h := madeUpHands(t, nil)
		shade := uint8(10)
		m.set(func() { m.shows = func() []byte { return drawn(shade) } })
		look := func() {
			t.Helper()
			if _, err := h.Look(t.Context(), Rect{}); err != nil {
				t.Fatal(err)
			}
		}
		does := func(want bool) {
			t.Helper()
			err := h.Do(t.Context(), click)
			if x := (*Halt)(nil); want != (err == nil) || !want && (!errors.As(err, &x) || x.State != Stuck) {
				t.Fatalf("it says %v", err)
			}
			look()
		}
		look()
		for range 2 {
			does(true)
			does(true)
			m.set(func() { shade += 100 }) // something changed, so the count begins anew
			look()
			does(true)
			does(true)
			does(true)
			does(false)
		}
		does(true) // and it goes on after that
	})
}

// drawn is a picture of one shade of grey.
func drawn(shade uint8) []byte {
	m := image.NewGray(image.Rect(0, 0, 40, 40))
	for i := range m.Pix {
		m.Pix[i] = shade
	}
	var b bytes.Buffer
	jpeg.Encode(&b, m, nil)
	return b.Bytes()
}

func offerTo(c chan bool) {
	select {
	case c <- true:
	default:
	}
}
