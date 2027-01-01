package desk

import (
	"errors"
	"image"
	"image/color"
	"image/draw"
	"testing"
	"time"
)

// board is a part of a made-up screen that a test draws on.
type board struct {
	*image.RGBA
	at    Rect
	reads int            // how often it was read from the top
	next  func(read int) // draws what the next one sees
}

func newBoard(m *madeUpWindows, at Rect) *board {
	b := &board{RGBA: image.NewRGBA(image.Rect(0, 0, at.Width, at.Height)), at: at}
	draw.Draw(b, b.Rect, image.White, image.Point{}, draw.Src)
	m.set(func() {
		m.paints = func(part Rect, strip []byte) {
			if part.Y == at.Y {
				if b.reads++; b.next != nil {
					b.next(b.reads)
				}
			}
			for y := range part.Height {
				from := b.PixOffset(part.X-at.X, part.Y-at.Y+y)
				copy(strip[y*part.Width*4:(y+1)*part.Width*4], b.Pix[from:])
			}
		}
	})
	return b
}

func (b *board) paint(m *madeUpWindows, x, y, w, h int, c color.Color) {
	m.set(func() { b.draws(x, y, w, h, c) })
}

func (b *board) draws(x, y, w, h int, c color.Color) {
	draw.Draw(b, image.Rect(x, y, x+w, y+h), image.NewUniform(c), image.Point{}, draw.Src)
}

// TestStill: each pixel of a window counts, apart from a caret that was seen to blink and from what
// is not of the window. It is read in strips, so a large one is never in memory at once.
func TestStill(t *testing.T) {
	const blink, most = 60 * time.Millisecond, time.Minute
	at := Rect{X: 10, Y: 20, Width: 2000, Height: 1200}
	shot := func() (Picture, error) { return Picture{}, nil }

	t.Run("each pixel", func(t *testing.T) {
		m, h := madeUpHands(t, nil)
		b := newBoard(m, at)
		s, _, err := Settle(t.Context(), h, at, blink, most, shot)
		if err != nil {
			t.Fatal(err)
		}
		lines, wide := 0, 0
		for _, r := range m.strips {
			if wide = max(wide, r.Width*r.Height); r.X != at.X || r.Width != at.Width {
				t.Errorf("it reads %+v", r)
			}
			lines += r.Height
		}
		if wide > stripSize || lines%at.Height != 0 {
			t.Errorf("strips of %d pixels, and %d lines", wide, lines)
		}
		for name, x := range map[string]struct {
			x, y int
			same bool
		}{
			"in the middle":              {1000, 600, false},
			"in the last strip":          {1990, 1190, false},
			"at the side":                {edge, 600, false},
			"beside a corner":            {corner, edge, false},
			"the line around the window": {1000, 0, true},
			"that line at the side":      {1999, 600, true},
			"behind a round corner":      {3, 3, true},
			"behind the last one":        {1996, 1196, true},
		} {
			b.paint(m, x.x, x.y, 1, 1, color.Gray{254}) // a shade that nobody can tell from white
			if same, err := s.Is(t.Context(), h); same != x.same || err != nil {
				t.Errorf("one pixel %s: %v %v", name, same, err)
			}
			b.paint(m, x.x, x.y, 1, 1, color.White)
			if same, err := s.Is(t.Context(), h); !same || err != nil {
				t.Errorf("as it was, %s: %v %v", name, same, err)
			}
		}
		m.set(func() { m.last = time.Now() })
		var halt *Halt
		if same, err := s.Is(t.Context(), h); same || !errors.As(err, &halt) || halt.State != Paused {
			t.Errorf("while a person is there: %v %v", same, err)
		}
	})

	for name, x := range map[string]struct {
		x, y, w, h int
		stays      bool // it does not go away again
		caret      bool
	}{
		"a caret":               {500, 300, 1, 15, false, true},
		"a thick one":           {500, 300, 3, 40, false, true},
		"one over two strips":   {500, stripSize/2000 - 8, 2, 20, false, true},
		"too wide":              {500, 300, 5, 40, false, false},
		"a dash":                {500, 300, 8, 1, false, false},
		"a point":               {500, 300, 2, 2, false, false},
		"a line that came once": {500, 300, 1, 15, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			m, h := madeUpHands(t, nil)
			b := newBoard(m, at)
			// It changes from one read to the next, and not by the clock, so a slow computer sees it too.
			m.set(func() {
				b.next = func(read int) {
					c := color.Color(color.White)
					if read%2 == 0 || x.stays && read > 1 {
						c = color.Black
					}
					b.draws(x.x, x.y, x.w, x.h, c)
				}
			})
			most := most
			if !x.stays && !x.caret { // it never rests
				most = 3 * blink
			}
			s, _, err := Settle(t.Context(), h, at, blink, most, shot)
			m.set(func() { b.next = nil })
			if x.stays { // it rests again, with that line in it, which is no caret then
				if err != nil || !s.caret.Empty() {
					t.Fatalf("%+v %v", s, err)
				}
			} else if !x.caret {
				if !errors.Is(err, ErrMoves) {
					t.Fatalf("it counts as a caret: %+v %v", s, err)
				}
				return
			} else if err != nil || s.caret != image.Rect(x.x, x.y, x.x+x.w, x.y+x.h) {
				t.Fatalf("no caret: %+v %v", s, err)
			}
			for _, c := range []color.Color{color.Black, color.White} {
				b.paint(m, x.x, x.y, x.w, x.h, c)
				if same, err := s.Is(t.Context(), h); same != (x.caret || c == color.Black) || err != nil {
					t.Errorf("%v: %v %v", c, same, err)
				}
			}
			b.paint(m, x.x+x.w, x.y, 1, 1, color.Black)
			if same, _ := s.Is(t.Context(), h); same {
				t.Error("a pixel beside it does not count")
			}
		})
	}
}

// TestCaretOf: only a plain thin line is one.
func TestCaretOf(t *testing.T) {
	paper, ink := [4]byte{250, 250, 250, 255}, [4]byte{0, 0, 0, 255}
	line := func(w, h int, f func(x, y int) (was, is [4]byte)) (all []differs) {
		for y := range h {
			for x := range w {
				if was, is := f(x, y); was != is {
					all = append(all, differs{image.Pt(70+x, 90+y), was, is})
				}
			}
		}
		return all
	}
	plain := func(int, int) (was, is [4]byte) { return paper, ink }
	for name, x := range map[string]struct {
		all  []differs
		want bool
	}{
		"a caret":            {line(1, 15, plain), true},
		"a thick one":        {line(4, 40, plain), true},
		"one that goes away": {line(1, 15, func(int, int) (was, is [4]byte) { return ink, paper }), true},
		"one with faint ends": {line(2, 20, func(x, y int) (was, is [4]byte) {
			if y == 0 && x == 0 {
				return paper, paper
			} else if y == 0 || y == 19 {
				return paper, [4]byte{200, 200, 200, 255}
			}
			return paper, [4]byte{byte(40 * x), 0, 0, 255}
		}), true},
		"one that turns the colours of what is under it": {line(1, 15, func(_, y int) (was, is [4]byte) {
			v := byte(y * 10)
			return [4]byte{v, v, v, 255}, [4]byte{^v, ^v, ^v, 255}
		}), true},
		"too low":   {line(1, 7, plain), false},
		"too wide":  {line(5, 40, plain), false},
		"too thick": {line(4, 15, plain), false},
		"with a gap": {line(1, 15, func(_, y int) (was, is [4]byte) {
			if y == 7 {
				return paper, paper
			}
			return paper, ink
		}), false},
		"a stroke of a letter for another one": {line(1, 15, func(_, y int) (was, is [4]byte) {
			return [4]byte{byte(200 - y), 0, 0, 255}, [4]byte{0, byte(200 - y*3), 0, 255}
		}), false},
	} {
		if _, ok := caretOf(x.all); ok != x.want {
			t.Errorf("%s: %v", name, ok)
		}
	}
}
