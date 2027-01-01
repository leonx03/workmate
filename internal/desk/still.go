package desk

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"io"
	"time"
)

// Reader reads a part of the desktop with each pixel as it is, unlike a Picture. It gives strips of
// whole lines from the top, always cut in the same way, of which who gets them may change what is
// in them. Each pixel is four bytes.
type Reader interface {
	Pixels(ctx context.Context, part Rect, each func(strip []byte) error) error
}

// Still is what a part of the desktop showed while nothing moved in it. It keeps no picture, only a
// sum of all pixels, so it costs next to nothing for as long as somebody needs it.
type Still struct {
	part  Rect
	caret image.Rectangle // that blinked in it, if there was one; it counts for nothing
	sum   [sha256.Size]byte
}

// ErrMoves is why there is no Still.
var ErrMoves = errors.New("what this window shows keeps changing by itself")

const (
	caretWide = 4 // of a caret, at most, in pixels of the screen
	caretLow  = 8 // and how high it is
	caretHigh = 200
	edge      = 2  // the line that Windows draws around a window lets some of what is behind it through
	corner    = 20 // of the round corners that it cuts off a window, on a screen of 250%
)

// Settle waits until nothing moves in a part of the desktop, and gives what it shows, with the
// picture that shot takes of that. What goes on and off in the shape of a caret does not count, if
// it was seen to do so and to come back as it was. Of two states that differ in anything else only
// the last one is of use. It looks for as long as a caret can take to blink, and gives up once most
// is over.
func Settle(ctx context.Context, x Reader, part Rect, blink, most time.Duration, shot func() (Picture, error)) (*Still, Picture, error) {
	for end := time.Now().Add(most); ; {
		was, err := pressed(ctx, x, part)
		if err != nil {
			return nil, Picture{}, err
		}
		p, err := shot()
		if err != nil {
			return nil, Picture{}, err
		}
		s := &Still{part: part}
		for from, gone, back := time.Now(), time.Now(), true; ; {
			caret := s.caret
			same, there, err := s.against(ctx, x, was)
			if err != nil {
				return nil, Picture{}, err
			}
			if !same {
				break
			}
			if s.caret != caret {
				gone, back = time.Now(), false
			}
			back = back || there
			if back && s.caret == caret && time.Since(from) >= blink {
				return s, p, nil
			}
			if !back && time.Since(gone) >= 2*blink { // it does not blink, so that is how it looks now
				break
			}
			if err := waits(ctx, blink/8); err != nil {
				return nil, Picture{}, err
			}
		}
		if !time.Now().Before(end) {
			return nil, Picture{}, ErrMoves
		}
	}
}

// Is reports whether the part shows exactly that again.
func (s *Still) Is(ctx context.Context, x Reader) (bool, error) {
	sum := sha256.New()
	err := s.read(ctx, x, func(top int, strip []byte) error {
		s.blank(top, strip, s.caret)
		sum.Write(strip)
		return nil
	})
	return err == nil && [sha256.Size]byte(sum.Sum(nil)) == s.sum, err
}

// pressed is all of a part, made small. Of a window with text little is left.
func pressed(ctx context.Context, x Reader, part Rect) ([]byte, error) {
	var out bytes.Buffer
	w, _ := flate.NewWriter(&out, flate.BestSpeed)
	err := (&Still{part: part}).read(ctx, x, func(_ int, strip []byte) error {
		_, err := w.Write(strip)
		return err
	})
	err = errors.Join(err, w.Close()) // the last part comes with that
	return out.Bytes(), err
}

// differs is a pixel that is another one than it was.
type differs struct {
	at      image.Point
	was, is [4]byte
}

// against looks at the part again, next to what it was. If only a caret differs, it keeps the place
// of that. there tells whether the place of the caret is as it was.
func (s *Still) against(ctx context.Context, x Reader, was []byte) (same, there bool, err error) {
	old, sum := flate.NewReader(bytes.NewReader(was)), sha256.New()
	defer old.Close()
	var b []byte
	var all []differs
	there = true
	errMany := errors.New("more than a caret")
	err = s.read(ctx, x, func(top int, strip []byte) error {
		if len(b) < len(strip) {
			b = make([]byte, len(strip))
		}
		was := b[:len(strip)]
		if _, err := io.ReadFull(old, was); err != nil {
			return err
		}
		line := s.part.Width * 4
		for i := 0; i < len(strip); i += line {
			if bytes.Equal(strip[i:i+line], was[i:i+line]) {
				continue
			}
			for n := i; n < i+line; n += 4 {
				d := differs{image.Pt((n-i)/4, top+i/line), [4]byte(was[n : n+4]), [4]byte(strip[n : n+4])}
				switch {
				case d.was == d.is:
				case d.at.In(s.caret):
					there = false
				case len(all) == caretWide*caretHigh:
					return errMany
				default:
					all = append(all, d)
				}
			}
		}
		s.blank(top, strip, s.caret)
		sum.Write(strip)
		return nil
	})
	if errors.Is(err, errMany) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if len(all) > 0 {
		at, ok := caretOf(all)
		if !ok || !s.caret.Empty() { // there is one at a time
			return false, false, nil
		}
		s.caret = at
		return true, false, nil
	}
	s.sum = [sha256.Size]byte(sum.Sum(nil))
	return true, there, nil
}

// caretOf reports whether pixels that differ are together a caret, and where. That is a thin line
// from top to bottom without a gap. In one of the two pictures all of its rows are alike, or it is
// the other picture with all colours turned around. Of its first and last row only the place counts,
// because Windows makes those faint in a window that it draws larger. A digit or a letter is no
// caret, unless it is as plain as a line itself, and that does not blink.
func caretOf(all []differs) (image.Rectangle, bool) {
	r := image.Rectangle{}
	for _, d := range all {
		r = r.Union(image.Rectangle{Min: d.at, Max: d.at.Add(image.Pt(1, 1))})
	}
	w, h := r.Dx(), r.Dy()
	if w > caretWide || h < max(caretLow, 4*w) || h > caretHigh {
		return r, false
	}
	var in []differs // the rows between those two, one after the other
	for _, d := range all {
		if d.at.Y > r.Min.Y && d.at.Y < r.Max.Y-1 {
			in = append(in, d)
		}
	}
	if len(in) != w*(h-2) {
		return r, false
	}
	was, is, turned := true, true, true
	for i, d := range in {
		was = was && d.was == in[i%w].was
		is = is && d.is == in[i%w].is
		for c := range 3 {
			turned = turned && d.was[c]^d.is[c] == 0xff
		}
	}
	return r, was || is || turned
}

// read gives the strips without the edge and the corners: what is behind the window can show there.
func (s *Still) read(ctx context.Context, x Reader, each func(top int, strip []byte) error) error {
	top, line := 0, s.part.Width*4
	err := x.Pixels(ctx, s.part, func(strip []byte) error {
		if line < 4 || len(strip)%line != 0 {
			return errors.New("a strip is not of whole lines")
		}
		n := len(strip) / line
		for i := range n {
			row, from := strip[i*line:(i+1)*line], outside(min(top+i, s.part.Height-1-top-i))
			clear(row[:min(from*4, line)])
			clear(row[max(line-from*4, 0):])
		}
		top += n
		return each(top-n, strip)
	})
	if err == nil && (top != s.part.Height || top == 0) {
		return fmt.Errorf("%d lines of %d", top, s.part.Height)
	}
	return err
}

// outside is how many pixels at both ends of a line are not of the window, for a line this far from
// its top or bottom.
func outside(from int) int {
	if from < edge {
		return 1 << 20
	}
	if from >= corner {
		return edge
	}
	n, up := 0, corner-from
	for n < corner && (corner-n)*(corner-n)+up*up > corner*corner {
		n++
	}
	return max(n, edge)
}

// blank clears a part of the strip that begins at a line.
func (s *Still) blank(top int, strip []byte, r image.Rectangle) {
	line := s.part.Width * 4
	for y := max(r.Min.Y, top); y < min(r.Max.Y, top+len(strip)/line); y++ {
		clear(strip[(y-top)*line+r.Min.X*4 : (y-top)*line+r.Max.X*4])
	}
}

func waits(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
