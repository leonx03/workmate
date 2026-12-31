package desk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
)

const (
	mark = 0x574d4b31 // on each input of Hands, so that a Person knows whose it is

	piece     = 20                    // characters that go to Windows in one call
	pieceRest = 12 * time.Millisecond // after one, so that a program keeps up and a person is noticed
	settle    = 40 * time.Millisecond // for a program to see that the mouse is above it
	dragParts = 16                    // steps in which a drag goes
	dragRest  = 15 * time.Millisecond // after each
	notch     = 120                   // of the wheel, as Windows counts
	stuckAt   = 3                     // steps in a row that change nothing, before it says so
)

// Watcher tells of a person at the mouse or keyboard. A Person is one.
type Watcher interface{ Last() time.Time }

// May says why a step may not go to a window now, if it may not. Hands asks it before each
// input, for the window that would get it.
type May func(Window) error

// Hands uses the mouse and keyboard of this computer and looks at its screen by itself. It
// asks nobody before a step, so who starts it decides what it may do, see May. It gives way to
// a person at once: from the first touch on it does nothing more, and another one has to start.
type Hands struct {
	on   system
	who  Watcher
	may  May
	from time.Time     // a touch from here on is of a person who came
	free func()        // lets another one start
	stop chan struct{} // closed once it may do nothing more
	once sync.Once

	busy sync.Mutex // held during a step or a picture. Close waits for that
	held string     // the button of the mouse that is down
	drag *grab      // what it drags, until all is well at the end

	bounds Rect    // of the last picture of a whole screen
	last   Picture // that one
	base   Picture // what it was before the steps that changed nothing so far
	idle   int     // how many those are
}

// grab is where a drag began. A drag that goes wrong ends there, so that nothing is dropped in a
// window that came under the mouse.
type grab struct {
	x, y int
	in   Window
	went [][2]int // where it came after that
}

// system is what Hands needs of Windows. A test has one of its own.
type system interface {
	Taken() bool   // a DeskDive runs
	Locked() error // why nobody can use the screen now
	Front() (Window, error)
	At(x, y int) (Window, error)
	Screen(x, y int, known bool) (Rect, error)         // the one with a place, or the first one
	Shot(part Rect, width, height int) ([]byte, error) // what is there, without the windows that are kept out of pictures
	Raw(part Rect, each func([]byte) error) error      // the same with each pixel as it is, four bytes for each; only there until each is back
	Key(name string) (codes []uint16, ok bool)         // what goes down for a key, the last one of itself
	Down() bool                                        // somebody holds a button of the mouse down, or a key that changes others
	Send(list []input) (took int, err error)           // all in one go
}

// input is one thing for Windows.
type input struct {
	kind  inputKind
	x, y  int    // of a move
	name  string // of a button
	up    bool
	turns int    // of the wheel
	code  uint16 // of a key, or a part of a character
}

type inputKind int

const (
	moves inputKind = iota
	clicks
	wheels
	strikes
	writes
)

var (
	errHandsUsed = errors.New("another task uses the mouse and keyboard of this computer")
	errHandsGone = errors.New("this was stopped")
	errNotTaken  = errors.New("Windows did not take the input")
)

// ErrLocked is why nothing can be seen or done.
var ErrLocked = errors.New("the computer is locked, or Windows asks for an administrator, so nobody can see or use the screen from here. Tell the user, and go on without the desktop")

// before is an error from before anything of a step was sent, see Untouched.
type before struct{ error }

func (b before) Unwrap() error { return b.error }

var handsOn sync.Mutex // held as long as there is one

// newHands begins. There is one at a time, and none beside a DeskDive.
func newHands(on system, who Watcher, may May) (*Hands, error) {
	if !handsOn.TryLock() {
		return nil, errHandsUsed
	}
	err := on.Locked()
	if on.Taken() {
		err = errors.New("a DeskDive runs on this computer. Quit that one first")
	}
	if err != nil {
		handsOn.Unlock()
		return nil, err
	}
	return &Hands{on: on, who: who, may: may, from: time.Now(), free: handsOn.Unlock, stop: make(chan struct{})}, nil
}

// Owns is false for each window: it has none.
func (h *Hands) Owns(Window) bool { return false }

// State tells whether it still does something. It waits for nothing.
func (h *Hands) State(context.Context) (string, error) {
	if h.over() {
		return "", errHandsGone
	}
	if h.came() {
		return Paused, nil
	}
	return "running", nil
}

func (h *Hands) over() bool {
	select {
	case <-h.stop:
		return true
	default:
		return false
	}
}

// came reports whether a person used the mouse or keyboard since it started. The clock of Windows
// goes in steps, so a touch at the same moment counts too.
func (h *Hands) came() bool { return !h.who.Last().Before(h.from) }

// Kill is Close.
func (h *Hands) Kill() { h.Close() }

// Close lets go of all of it. Once it is back nothing more happens on the desktop. It may be
// called more than once, also while a step runs, but not by May.
func (h *Hands) Close() {
	h.once.Do(func() {
		close(h.stop)
		h.busy.Lock()
		h.free()
		h.busy.Unlock()
	})
	h.busy.Lock() // who comes second waits as well
	h.busy.Unlock()
}

// going says why it does nothing, if it may not.
func (h *Hands) going(ctx context.Context) error {
	switch {
	case h.over():
		return errHandsGone
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case h.came():
		return &Halt{Paused}
	}
	return h.on.Locked()
}

// clear is going for who is about to send something to a window.
func (h *Hands) clear(ctx context.Context, to func() (Window, error)) error {
	if h.held == "" && h.on.Down() { // that would make something else of it
		return &Halt{Paused}
	}
	w, err := to()
	if err == nil {
		err = h.may(w)
	}
	if err != nil {
		return err
	}
	return h.going(ctx) // last, because the rest took a moment
}

// rests waits, or less if it has to stop.
func (h *Hands) rests(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-h.stop:
	case <-ctx.Done():
	}
}

// ---- Pictures ----

// Look takes a picture of the screen that has the middle of a part of the desktop, or of the
// first screen if that is not known.
func (h *Hands) Look(ctx context.Context, part Rect) (Picture, error) {
	h.busy.Lock()
	defer h.busy.Unlock()
	if err := h.going(ctx); err != nil {
		return Picture{}, err
	}
	b, err := h.on.Screen(part.X+part.Width/2, part.Y+part.Height/2, part.Width > 0)
	if err != nil {
		return Picture{}, err
	}
	p, err := h.shot(b, b)
	if err != nil {
		return Picture{}, err
	}
	if h.idle > 0 && Changed(h.base, p, h.within(part)) {
		h.idle = 0
	}
	h.bounds, h.last = b, p
	return p, nil
}

// within is where a change counts: the clock of Windows is none.
func (h *Hands) within(part Rect) Rect {
	if part.Width < 1 || part.Height < 1 {
		return h.bounds
	}
	return part
}

// Closer takes a picture of the part around a place of the last one, with each pixel of the
// screen. Steps still count from that whole screen.
func (h *Hands) Closer(ctx context.Context, x, y int) (Picture, error) {
	h.busy.Lock()
	defer h.busy.Unlock()
	if err := h.going(ctx); err != nil {
		return Picture{}, err
	}
	if !h.bounds.Holds(x, y) {
		return Picture{}, errPlace
	}
	b, err := h.on.Screen(x, y, true)
	if err != nil {
		return Picture{}, err
	}
	if b != h.bounds {
		return Picture{}, errors.New("the screens changed. Look again")
	}
	part := around(b, x, y)
	return h.shot(part, part)
}

const stripSize = 1 << 20 // pixels; a window can be as large as a screen, so it never is in memory at once

// Pixels is for a Still, see Reader.
func (h *Hands) Pixels(ctx context.Context, part Rect, each func(strip []byte) error) error {
	h.busy.Lock()
	defer h.busy.Unlock()
	lines := max(stripSize/max(part.Width, 1), 1)
	for y := 0; y < part.Height; y += lines {
		if err := h.going(ctx); err != nil {
			return err
		}
		if err := h.on.Raw(Rect{part.X, part.Y + y, part.Width, min(lines, part.Height-y)}, each); err != nil {
			return err
		}
	}
	return nil
}

func (h *Hands) shot(part, shows Rect) (Picture, error) {
	w, high := fits(part.Width, part.Height)
	b, err := h.on.Shot(part, w, high)
	if err != nil {
		return Picture{}, fmt.Errorf("Windows gave no picture: %w", err)
	}
	return Picture{JPEG: b, Width: w, Height: high, Bounds: shows}, nil
}

// fits is the size of a picture of a part of the screen.
func fits(width, height int) (int, int) {
	if most := max(width, height); most > maxSide {
		width, height = max(width*maxSide/most, 1), max(height*maxSide/most, 1)
	}
	return width, height
}

// ---- Steps ----

var errPlace = errors.New("this place is not in the last picture")

// Do carries out one step. The places must be on the screen of the last picture. It never
// waits for a person: if one comes, it lets go and says so.
func (h *Hands) Do(ctx context.Context, s Step) (err error) {
	h.busy.Lock()
	defer h.busy.Unlock()
	sent := false
	defer func() {
		h.lets()
		if err != nil && !sent {
			err = before{err}
		}
	}()
	if err := h.going(ctx); err != nil {
		return err
	}
	if h.idle >= stuckAt {
		h.idle = 0
		return &Halt{Stuck}
	}
	send := func(to func() (Window, error), list ...input) error {
		if err := h.clear(ctx, to); err != nil {
			return err
		}
		sent = true
		return h.send(list)
	}
	at := func(x, y int) func() (Window, error) {
		return func() (Window, error) { return h.on.At(x, y) }
	}
	if s.Do != Type && s.Do != Key && (!h.bounds.Holds(s.X, s.Y) || s.Do == Drag && !h.bounds.Holds(s.ToX, s.ToY)) {
		return errPlace
	}
	switch s.Do {
	case Move:
		err = send(at(s.X, s.Y), input{kind: moves, x: s.X, y: s.Y})
	case Click:
		// It goes there first, because some things only show under the mouse. The click names
		// the place again, so it lands there also if the mouse was shaken.
		if err = send(at(s.X, s.Y), input{kind: moves, x: s.X, y: s.Y}); err != nil {
			break
		}
		h.rests(ctx, settle)
		list := []input{{kind: moves, x: s.X, y: s.Y}}
		for range max(s.Count, 1) {
			list = append(list, input{kind: clicks, name: s.Button}, input{kind: clicks, name: s.Button, up: true})
		}
		err = send(at(s.X, s.Y), list...)
	case Scroll:
		if err = send(at(s.X, s.Y), input{kind: moves, x: s.X, y: s.Y}); err != nil {
			break
		}
		h.rests(ctx, settle)
		// All notches in one input: of more in a row Windows sometimes loses one.
		err = send(at(s.X, s.Y), input{kind: wheels, turns: s.Delta})
	case Drag:
		err = h.drags(ctx, s, send, at)
	case Key:
		var list []input
		if list, err = h.chord(s.Keys); err == nil {
			err = send(h.on.Front, list...)
		}
	case Type:
		err = h.types(ctx, s.Text, send)
	default:
		err = errors.New("unknown step")
	}
	if err == nil && s.Do != Move {
		if h.idle == 0 {
			h.base = h.last
		}
		h.idle++
	}
	return err
}

// send has Windows take all of it, or lets go of what went down.
func (h *Hands) send(list []input) error {
	took, err := h.on.Send(list)
	if took == len(list) {
		return nil
	}
	var ups []input
	for i, x := range list[:max(took, 0)] { // what went down and did not come up
		if x.up || x.kind != clicks && x.kind != strikes && x.kind != writes {
			continue
		}
		up := x
		up.up = true
		came := false
		for _, y := range list[i+1 : took] {
			came = came || y == up
		}
		if !came {
			ups = append([]input{up}, ups...)
		}
	}
	if len(ups) > 0 {
		h.on.Send(ups)
	}
	if err == nil {
		return errNotTaken
	}
	return fmt.Errorf("%w: %w", errNotTaken, err)
}

// lets lets go of the button of the mouse. It runs at the end of each step, however that comes.
// A drag that went wrong is called off first, all in one go: back to where it began. If another
// window is there by now, Escape comes before that, as long as the window that is dragged in still
// gets the keys. Else it ends at the first place on the way that is still of that window. Only if
// there is none it ends at its start all the same.
func (h *Hands) lets() {
	if h.held == "" {
		return
	}
	name, from := h.held, h.drag
	h.held, h.drag = "", nil
	var list []input
	if from != nil {
		in := func(w Window, err error) bool { return err == nil && w.ID == from.in.ID }
		x, y := from.x, from.y
		if !in(h.on.At(x, y)) {
			if in(h.on.Front()) {
				list = append(list, input{kind: strikes, code: escapeCode}, input{kind: strikes, code: escapeCode, up: true})
			} else if i := slices.IndexFunc(from.went, func(p [2]int) bool { return in(h.on.At(p[0], p[1])) }); i >= 0 {
				x, y = from.went[i][0], from.went[i][1]
			}
		}
		list = append(list, input{kind: moves, x: x, y: y})
	}
	h.on.Send(append(list, input{kind: clicks, name: name, up: true}))
}

// side is the button that has to go down for a click. Windows counts what is sent as the button on
// that side of the mouse, and a person can have swapped what the two do.
func side(name string, swapped bool) string {
	switch {
	case swapped && name == "left":
		return "right"
	case swapped && name == "right":
		return "left"
	}
	return name
}

type sender func(to func() (Window, error), list ...input) error

func (h *Hands) drags(ctx context.Context, s Step, send sender, at func(x, y int) func() (Window, error)) error {
	if err := send(at(s.X, s.Y), input{kind: moves, x: s.X, y: s.Y}); err != nil {
		return err
	}
	h.rests(ctx, settle)
	in, err := h.on.At(s.X, s.Y)
	if err != nil {
		return err
	}
	if err := h.clear(ctx, at(s.X, s.Y)); err != nil {
		return err
	}
	h.held, h.drag = "left", &grab{x: s.X, y: s.Y, in: in} // before it goes down, so that it always comes up
	if err := h.send([]input{{kind: moves, x: s.X, y: s.Y}, {kind: clicks, name: "left"}}); err != nil {
		return err
	}
	h.rests(ctx, settle)
	for i := 1; i <= dragParts; i++ {
		x, y := s.X+(s.ToX-s.X)*i/dragParts, s.Y+(s.ToY-s.Y)*i/dragParts
		// The program that is dragged in keeps the mouse, so the one in front counts on the way.
		if err := send(h.on.Front, input{kind: moves, x: x, y: y}); err != nil {
			return err
		}
		h.drag.went = append(h.drag.went, [2]int{x, y})
		h.rests(ctx, dragRest)
	}
	h.rests(ctx, settle)
	if err := h.clear(ctx, at(s.ToX, s.ToY)); err != nil {
		return err
	}
	h.drag = nil // the button comes up here, in lets
	return nil
}

// chord is keys that go down together and up again, the last one first.
func (h *Hands) chord(keys []string) ([]input, error) {
	if err := Chord(keys); err != nil {
		return nil, err
	}
	var codes []uint16
	others := false // one that changes what a letter means
	for _, k := range keys {
		switch strings.ToLower(k) {
		case "ctrl", "control", "alt":
			others = true
		}
	}
	for _, k := range keys {
		if others { // Ctrl and S, however the S was written
			k = strings.ToLower(k)
		}
		list, ok := h.on.Key(k)
		if !ok {
			return nil, fmt.Errorf("the key %s is not on this keyboard", k)
		}
		for _, c := range list {
			had := false
			for _, was := range codes {
				had = had || was == c
			}
			if !had {
				codes = append(codes, c)
			}
		}
	}
	var list []input
	for _, c := range codes {
		list = append(list, input{kind: strikes, code: c})
	}
	for i := len(codes) - 1; i >= 0; i-- {
		list = append(list, input{kind: strikes, code: codes[i], up: true})
	}
	return list, nil
}

const (
	enterKey   = 0x0d
	tabKey     = 0x09
	escapeCode = 0x1b
)

// types sends a text in pieces. Before each it looks whether the text may still go on.
func (h *Hands) types(ctx context.Context, text string, send sender) error {
	all := []rune(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text))
	for _, r := range all {
		if r != '\n' && r != '\t' && unicode.IsControl(r) || r == unicode.ReplacementChar {
			return &Refused{fmt.Sprintf("the character %U cannot be typed", r)}
		}
	}
	for len(all) > 0 {
		n := min(piece, len(all))
		var list []input
		for _, r := range all[:n] {
			kind, codes := writes, utf16.AppendRune(nil, r)
			switch r {
			case '\n':
				kind, codes = strikes, []uint16{enterKey}
			case '\t':
				kind, codes = strikes, []uint16{tabKey}
			}
			for _, c := range codes {
				list = append(list, input{kind: kind, code: c}, input{kind: kind, code: c, up: true})
			}
		}
		if err := send(h.on.Front, list...); err != nil {
			return err
		}
		if all = all[n:]; len(all) > 0 {
			h.rests(ctx, pieceRest)
		}
	}
	return nil
}
