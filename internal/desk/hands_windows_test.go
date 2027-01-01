package desk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// display changes the size and the scale of the first screen, as Settings of Windows does.
type display struct {
	adapter windows.LUID
	source  uint32
}

func (d *display) find(t *testing.T) {
	t.Helper()
	sizes, query := user32.NewProc("GetDisplayConfigBufferSizes"), user32.NewProc("QueryDisplayConfig")
	const active = 2
	var paths, modes uint32
	if code, _, _ := sizes.Call(active, uintptr(unsafe.Pointer(&paths)), uintptr(unsafe.Pointer(&modes))); code != 0 || paths == 0 {
		t.Fatalf("Windows tells of no screen: %d", code)
	}
	path, mode := make([][72]byte, paths), make([][64]byte, modes)
	if code, _, _ := query.Call(active, uintptr(unsafe.Pointer(&paths)), uintptr(unsafe.Pointer(&path[0])), uintptr(unsafe.Pointer(&modes)), uintptr(unsafe.Pointer(&mode[0])), 0); code != 0 {
		t.Fatalf("Windows does not tell of its screens: %d", code)
	}
	d.adapter, d.source = *(*windows.LUID)(unsafe.Pointer(&path[0])), *(*uint32)(unsafe.Pointer(&path[0][8]))
}

type scaleHead struct {
	what    int32
	size    uint32
	adapter windows.LUID
	source  uint32
}

// scale goes so many steps from what Windows recommends, and gives which there are.
func (d *display) scale(t *testing.T, to int32) (least, was, most int32) {
	t.Helper()
	get := struct {
		scaleHead
		least, now, most int32
	}{scaleHead: scaleHead{-3, 32, d.adapter, d.source}}
	if code, _, _ := user32.NewProc("DisplayConfigGetDeviceInfo").Call(uintptr(unsafe.Pointer(&get))); code != 0 {
		t.Fatalf("Windows does not tell the scale: %d", code)
	}
	set := struct {
		scaleHead
		to int32
	}{scaleHead{-4, 24, d.adapter, d.source}, to}
	if code, _, _ := user32.NewProc("DisplayConfigSetDeviceInfo").Call(uintptr(unsafe.Pointer(&set))); code != 0 {
		t.Logf("Windows does not change the scale to %d: %d", to, code)
	}
	time.Sleep(2 * time.Second) // all windows hear of it
	return get.least, get.now, get.most
}

// size changes how many pixels the first screen has.
func (d *display) size(t *testing.T, width, height uint32) bool {
	t.Helper()
	var mode [220]byte
	*(*uint16)(unsafe.Pointer(&mode[68])) = 220
	*(*uint32)(unsafe.Pointer(&mode[72])) = 0x80000 | 0x100000 // the width and the height count
	*(*uint32)(unsafe.Pointer(&mode[172])) = width
	*(*uint32)(unsafe.Pointer(&mode[176])) = height
	code, _, _ := user32.NewProc("ChangeDisplaySettingsW").Call(uintptr(unsafe.Pointer(&mode)), 0)
	t.Logf("a screen of %d x %d: %d", width, height, int32(code))
	time.Sleep(time.Second)
	return code == 0
}

var translate = user32.NewProc("TranslateMessage") // of keys into letters

// paper is a window to write in, on a thread of its own.
type paper struct {
	t  *testing.T
	w  windows.HWND
	on *thread
}

// newPaper makes one. A window that does not know of scales is drawn larger by Windows.
func newPaper(t *testing.T, at Rect, knows bool) *paper {
	t.Helper()
	return newWindow(t, "EDIT", 0, 0x04|0x40|0x100, at, knows) // of many lines, that keeps what is selected in sight
}

func newWindow(t *testing.T, kind string, above, with uintptr, at Rect, knows bool) *paper {
	t.Helper()
	p := &paper{t: t}
	on, err := serve(func() error {
		if !knows {
			setDPI.Call(^uintptr(0))
			defer setDPI.Call(^uintptr(3))
		}
		class, _ := windows.UTF16PtrFromString(kind)
		const style = 0x80000000 | 0x10000000 | 0x00200000 // a popup that shows, with a bar
		w, _, err := createWindow.Call(above, uintptr(unsafe.Pointer(class)), 0, style|with, whole(at.X), whole(at.Y), uintptr(at.Width), uintptr(at.Height), 0, 0, 0, 0)
		if w == 0 {
			return err
		}
		p.w = windows.HWND(w)
		if kind == "EDIT" {
			sendMessage.Call(w, 0x00c5, 1<<20, 0) // EM_SETLIMITTEXT
		}
		return nil
	}, func(m *message) {
		translate.Call(uintptr(unsafe.Pointer(m)))
	}, func() { destroyWindow.Call(uintptr(p.w)) })
	if err != nil {
		t.Fatal(err)
	}
	p.on = on
	t.Cleanup(on.stop)
	return p
}

func (p *paper) asks(what, a, b uintptr) uintptr {
	out, _, _ := sendMessage.Call(uintptr(p.w), what, a, b)
	return out
}

func (p *paper) says() string {
	b := make([]uint16, p.asks(0x0e, 0, 0)+1)
	p.asks(0x0d, uintptr(len(b)), uintptr(unsafe.Pointer(&b[0])))
	return strings.ReplaceAll(windows.UTF16ToString(b), "\r\n", "\n")
}

func (p *paper) write(text string) {
	s, _ := windows.UTF16PtrFromString(strings.ReplaceAll(text, "\n", "\r\n"))
	p.asks(0x0c, 0, uintptr(unsafe.Pointer(s)))
}

func (p *paper) selected() (from, to int) {
	got := p.asks(0x00b0, 0, 0) // EM_GETSEL
	return int(got & 0xffff), int(got >> 16 & 0xffff)
}

func (p *paper) soon(what string, is func() bool) {
	p.t.Helper()
	for end := time.Now().Add(5 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			from, to := p.selected()
			p.t.Fatalf("not in time: %s; selected %d to %d of %.80q", what, from, to, p.says())
		}
	}
}

// private is what this program has of the memory, in MB.
func private(t *testing.T) float64 {
	t.Helper()
	var m struct {
		size, _ uint32
		_       [8]uintptr
		private uintptr
	}
	m.size = uint32(unsafe.Sizeof(m))
	if ok, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo").Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&m)), unsafe.Sizeof(m)); ok == 0 {
		t.Fatal(err)
	}
	return float64(m.private) / (1 << 20)
}

func shade(t *testing.T, p Picture, x, y int) uint32 {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(p.JPEG))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, p.Width, p.Height) {
		t.Fatalf("the picture has %v, and says %d x %d", img.Bounds(), p.Width, p.Height)
	}
	_, g, _, _ := img.At((x-p.Bounds.X)*p.Width/p.Bounds.Width, (y-p.Bounds.Y)*p.Height/p.Bounds.Height).RGBA()
	return g >> 8
}

// TestWindowsHands works in a window of its own with the real mouse, keyboard and screen.
func TestWindowsHands(t *testing.T) {
	onlyThere(t)
	back, err := real()
	if err != nil {
		t.Fatal(err)
	}
	defer back()
	dpi := func() uintptr { n, _, _ := user32.NewProc("GetDpiForSystem").Call(); return n }
	of := func() (uintptr, uintptr) { w, _, _ := sizeOf.Call(0); h, _, _ := sizeOf.Call(1); return w, h }
	w, high := of()
	t.Logf("it begins with a screen of %d x %d at %d", w, high, dpi())
	var d display
	d.find(t)
	if d.size(t, 1920, 1080) {
		defer d.size(t, uint32(w), uint32(high))
	}
	least, was, most := d.scale(t, 0)
	t.Logf("the scale goes from %d to %d, and was %d", least, most, was)
	defer d.scale(t, was)
	scales := map[int]bool{}
	for _, to := range []int32{0, 2} {
		if to > most {
			break
		}
		d.scale(t, to)
		w, high := of()
		p := newPaper(t, Rect{100, 100, 100, 100}, true)
		here, _, _ := dpiOf.Call(uintptr(p.w))
		p.on.stop()
		t.Logf("step %d: %d x %d, dots %d", to, w, high, here)
		if scales[int(here)] {
			continue
		}
		scales[int(here)] = true
		for name, knows := range map[string]bool{"knows": true, "is made larger": false} {
			t.Run(fmt.Sprintf("%d %s", here, name), func(t *testing.T) { handsWork(t, knows) })
		}
	}
	if len(scales) < 2 {
		t.Errorf("only on %d scales", len(scales))
	}
}

func handsWork(t *testing.T, knows bool) {
	back, err := real() // each test has a thread of its own
	if err != nil {
		t.Fatal(err)
	}
	defer back()
	p := newPaper(t, Rect{120, 90, 500, 300}, knows)
	who, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer who.Close()
	who.Marked(true)
	own := look(p.w).Program
	other := errors.New("another window")
	list := uintptr(0)
	may := func(w Window) error {
		if w.ID != uintptr(p.w) && w.ID != list {
			return other
		}
		return nil
	}
	starts := func() *Hands {
		t.Helper()
		time.Sleep(20 * time.Millisecond)
		h, err := StartHands(t.Context(), who, may)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := starts()
	defer func() { h.Close() }()
	p.write("x") // a window without a text is none to Raise
	p.soon("it is in front", func() bool { Raise(own); return windows.GetForegroundWindow() == p.w })
	p.write("")
	b := look(p.w).Bounds
	t.Logf("%s at %+v", own.Path, b)
	sees := func() Picture {
		t.Helper()
		pic, err := h.Look(t.Context(), b)
		if err != nil {
			t.Fatalf("no picture: %v", err)
		}
		return pic
	}
	does := func(s Step) {
		t.Helper()
		sees()
		if err := h.Do(t.Context(), s); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}

	// Pictures.
	if _, err := StartHands(t.Context(), who, may); !errors.Is(err, errHandsUsed) {
		t.Errorf("a second one starts: %v", err)
	}
	mid := []int{b.X + b.Width/2, b.Y + b.Height/2}
	pic := sees()
	if pic.Width > maxSide || pic.Height > maxSide || !pic.Bounds.Holds(b.X, b.Y) {
		t.Errorf("a picture of %d x %d of %+v", pic.Width, pic.Height, pic.Bounds)
	}
	t.Logf("a picture of %d x %d, %d bytes", pic.Width, pic.Height, len(pic.JPEG))
	p.soon("the white window is in the picture", func() bool { return shade(t, sees(), mid[0], mid[1]) > 200 })
	part, err := h.Closer(t.Context(), mid[0], mid[1])
	if err != nil || part.Width != part.Bounds.Width || shade(t, part, mid[0], mid[1]) < 200 {
		t.Errorf("a sharp part %d x %d of %+v: %v", part.Width, part.Height, part.Bounds, err)
	}
	class, _ := windows.UTF16PtrFromString("STATIC")
	dark, err := serve(func() error {
		w, _, err := createWindow.Call(signKind, uintptr(unsafe.Pointer(class)), 0, 0x80000000|0x10000000|0x04, whole(b.X), whole(b.Y), uintptr(b.Width), uintptr(b.Height), 0, 0, 0, 0)
		if w == 0 {
			return err
		}
		setLayered.Call(w, 0, 255, 2)
		darkWindow = w
		return nil
	}, func(*message) {}, func() { destroyWindow.Call(darkWindow) })
	if err != nil {
		t.Fatal(err)
	}
	p.soon("a dark window over it is in the picture", func() bool { return shade(t, sees(), mid[0], mid[1]) < 150 })
	if ok, _, err := setAffinity.Call(darkWindow, notInView); ok == 0 {
		// Only the thread of a window can always do this.
		t.Logf("not kept out: %v", err)
	}
	p.soon("a window that is kept out of pictures is not in it, and what is behind it is", func() bool { return shade(t, sees(), mid[0], mid[1]) > 200 })
	dark.stop()

	// Each pixel, for a step that waits for a yes. The caret of the window blinks meanwhile.
	puts := func(text string) { // with the caret behind the number
		p.write(text)
		p.asks(0x00b1, 8, 8) // EM_SETSEL
	}
	still := func(text string) *Still {
		t.Helper()
		puts(text)
		w := look(p.w)
		all, pic, err := Settle(t.Context(), h, w.Shows.Both(sees().Bounds), 700*time.Millisecond, 3*time.Second, func() (Picture, error) { return h.Look(t.Context(), b) })
		if err != nil || len(pic.JPEG) == 0 {
			t.Fatalf("it never rests: %v", err)
		}
		return all
	}
	is := func(s *Still) (same bool) {
		t.Helper()
		for end := time.Now().Add(1400 * time.Millisecond); !same && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			var err error
			if same, err = s.Is(t.Context(), h); err != nil {
				t.Fatal(err)
			}
		}
		return same
	}
	for was, now := range map[string]string{"Pay 1031 now": "Pay 1081 now", "Pay 1081 now": "Pay 1001 now", "Pay 1001 now": "Pay 1101 now"} {
		began := time.Now()
		s := still(was)
		took := time.Since(began)
		if !is(s) || !is(s) || s.caret.Empty() {
			t.Errorf("%q is not as it was, with a caret at %v", was, s.caret)
		}
		if puts(now); is(s) {
			t.Errorf("%q counts as %q", now, was)
		}
		if puts(was); !is(s) {
			t.Errorf("%q is not as it was once it is back", was)
		}
		t.Logf("a window of %+v rests after %v, with a caret at %v, and one digit of it is seen", s.part, took, s.caret)
	}
	p.write("")

	// Text and keys.
	const text = "Dear reader,\nthis costs \u20ac 5, or \u00e9\u00e9n \u2014 \U0001F600.\tEnd of a line that is longer than one piece\nAnd THE last?"
	does(Step{Do: Type, Text: text})
	p.soon("it has the text", func() bool { return p.says() == text })
	does(Step{Do: Key, Keys: []string{"backspace"}})
	p.soon("Backspace", func() bool { return p.says() == strings.TrimSuffix(text, "?") })
	does(Step{Do: Key, Keys: []string{"ctrl", "Home"}})
	does(Step{Do: Key, Keys: []string{"shift", "right"}})
	p.soon("one letter is selected", func() bool { from, to := p.selected(); return from == 0 && to == 1 })
	does(Step{Do: Key, Keys: []string{"delete"}})
	p.soon("Delete", func() bool { return strings.HasPrefix(p.says(), "ear reader") })
	does(Step{Do: Key, Keys: []string{"D"}})
	does(Step{Do: Key, Keys: []string{"enter"}})
	p.soon("a large letter and Enter", func() bool { return strings.HasPrefix(p.says(), "D\near reader") })

	// The mouse.
	p.write("alpha beta gamma delta epsilon zeta eta theta\n" + strings.Repeat("line\n", 200))
	p.asks(0x00b1, 20, 20) // EM_SETSEL
	x, y := b.X+3, b.Y+8*b.Height/300
	does(Step{Do: Click, X: x, Y: y, Button: "left", Count: 1})
	p.soon("a click puts the caret there", func() bool { from, to := p.selected(); return from == 0 && to == 0 })
	time.Sleep(time.Second) // else it is one with the next
	does(Step{Do: Click, X: x, Y: y, Button: "left", Count: 2})
	p.soon("a double click selects a word", func() bool { from, to := p.selected(); return from == 0 && to >= 5 && to <= 6 })
	time.Sleep(time.Second)
	does(Step{Do: Drag, X: x, Y: y, ToX: x + b.Width/3, ToY: y})
	p.soon("a drag selects", func() bool { from, to := p.selected(); return from == 0 && to > 6 })
	from, to := p.selected()
	t.Logf("a drag selects %d to %d", from, to)
	if h.on.Down() {
		t.Error("something is still down after a drag")
	}

	// The wheel, in a list over it. Of notches in more than one input Windows sometimes loses one,
	// so this goes up and down more than once.
	l := newWindow(t, "LISTBOX", 0x08, 0x40, Rect{120, 90, 500, 300}, knows)
	list = uintptr(l.w)
	for i := range 200 { // each its own, so that the picture changes
		row, _ := windows.UTF16PtrFromString(fmt.Sprint("line ", i))
		l.asks(0x0180, 0, uintptr(unsafe.Pointer(row))) // LB_ADDSTRING
	}
	var lines uint32
	user32.NewProc("SystemParametersInfoW").Call(0x68, 0, uintptr(unsafe.Pointer(&lines)), 0) // SPI_GETWHEELSCROLLLINES
	top := 0
	for range 5 {
		for _, by := range []int{-5, 3} {
			does(Step{Do: Scroll, X: mid[0], Y: mid[1], Delta: by})
			top -= by * int(lines)
			p.soon(fmt.Sprintf("%d notches bring the list to line %d", by, top), func() bool { return int(l.asks(0x018e, 0, 0)) == top }) // LB_GETTOPINDEX
		}
	}
	t.Logf("the wheel brings a list to line %d", top)
	l.on.stop()
	list = 0
	p.soon("it is in front again", func() bool { Raise(own); return windows.GetForegroundWindow() == p.w })

	for _, spot := range [][2]int{{b.X, b.Y}, {b.X + b.Width - 1, b.Y + b.Height - 1}, {mid[0], mid[1]}} {
		does(Step{Do: Move, X: spot[0], Y: spot[1]})
		var now struct{ x, y int32 }
		cursorAt.Call(uintptr(unsafe.Pointer(&now)))
		if int(now.x) != spot[0] || int(now.y) != spot[1] {
			t.Errorf("the mouse is at %v, and not at %v", now, spot)
		}
	}
	if s, _ := h.State(t.Context()); s != "running" {
		t.Errorf("its own input counts as a person: %s", s)
	}

	// What a task costs that looks all the time.
	sees()
	was, began := private(t), time.Now()
	for range 60 {
		pic := sees()
		Changed(pic, pic, b) // as after each click
	}
	now := private(t)
	t.Logf("60 pictures in %v; memory of its own %.1f MB, and %.1f MB before", time.Since(began), now, was)
	if now-was > 40 {
		t.Errorf("60 pictures take %.1f MB", now-was)
	}

	// Halfway a text.
	long := strings.Repeat("0123456789", 300)
	for name, stops := range map[string]struct {
		stop func()
		fits func(error) bool
	}{
		"a person":               {func() { sends(t, keyPress(0x87, false), keyPress(0x87, true)) }, func(err error) bool { x := (*Halt)(nil); return errors.As(err, &x) && x.State == Paused }},
		"a mouse from elsewhere": {func() { sends(t, mouseTo(700, 600), mouseTo(300, 300)) }, func(err error) bool { x := (*Halt)(nil); return errors.As(err, &x) && x.State == Paused }},
		"a Stop":                 {func() { h.Close() }, func(err error) bool { return errors.Is(err, errHandsGone) }},
	} {
		h.Close()
		h = starts()
		p.write("")
		sees()
		done, began := make(chan error, 1), time.Now()
		go func(h *Hands) { done <- h.Do(context.Background(), Step{Do: Type, Text: long}) }(h)
		p.soon("it types", func() bool { return p.asks(0x0e, 0, 0) >= 200 })
		stop := time.Now()
		stops.stop()
		err := <-done
		took := time.Since(stop)
		n := len(p.says())
		time.Sleep(200 * time.Millisecond)
		now := p.says()
		if !stops.fits(err) || Untouched(err) || took > 100*time.Millisecond || len(now) >= len(long) || !strings.HasPrefix(long, now) {
			t.Errorf("%s stops it after %v with %v: %d and then %d letters", name, took, err, n, len(now))
		}
		t.Logf("%s stops it after %v and %d letters, %v after it began", name, took, len(now), stop.Sub(began))
		if h.on.Down() {
			t.Errorf("something is still down after %s", name)
		}
	}
}

var darkWindow uintptr
