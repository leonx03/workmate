package desk

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Only for the trial of this branch; it goes away before the pull request.
func TestTrialWheel(t *testing.T) {
	onlyThere(t)
	back, err := real()
	if err != nil {
		t.Fatal(err)
	}
	defer back()
	var d display
	d.find(t)
	d.size(t, 1920, 1080)
	d.scale(t, 0)
	var mu sync.Mutex
	var got []string
	total := 0
	var w windows.HWND
	knows := os.Getenv("KNOWS") == "1"
	on, err := serve(func() error {
		if !knows {
			setDPI.Call(^uintptr(0))
			defer setDPI.Call(^uintptr(3))
		}
		class, _ := windows.UTF16PtrFromString("EDIT")
		h, _, err := createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, 0x80000000|0x10000000|0x00200000|0x04|0x40|0x100, 120, 90, 500, 300, 0, 0, 0, 0)
		if h == 0 {
			return err
		}
		w = windows.HWND(h)
		return nil
	}, func(m *message) {
		if m.what == 0x20a || m.what == 0x20e || m.what == 0x24e {
			mu.Lock()
			total += int(int16(m.with >> 16))
			got = append(got, fmt.Sprintf("%x:%x/%x", m.window, m.what, uint32(m.with)))
			mu.Unlock()
		}
		translate.Call(uintptr(unsafe.Pointer(m)))
	}, func() { destroyWindow.Call(uintptr(w)) })
	if err != nil {
		t.Fatal(err)
	}
	defer on.stop()
	who, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer who.Close()
	who.Marked(true)
	h, err := StartHands(t.Context(), who, func(Window) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	asks := func(what, a, b uintptr) uintptr { n, _, _ := sendMessage.Call(uintptr(w), what, a, b); return n }
	text := func(s string) { p, _ := windows.UTF16PtrFromString(s); asks(0x0c, 0, uintptr(unsafe.Pointer(p))) }
	own := look(w).Program
	text("x")
	for end := time.Now().Add(5 * time.Second); windows.GetForegroundWindow() != w; time.Sleep(5 * time.Millisecond) {
		Raise(own)
		if time.Now().After(end) {
			t.Fatal("not in front")
		}
	}
	text(strings.Repeat("line\r\n", 200))
	b := look(w).Bounds
	x, y := b.X+b.Width/2, b.Y+b.Height/2
	line := func() uintptr { return asks(0xce, 0, 0) }
	t.Logf("window %x at %+v, %d lines, first %d", w, b, asks(0xba, 0, 0), line())
	asks(0x20a, uintptr(uint32(0xff88)<<16), uintptr(y<<16|x))
	t.Logf("after one notch by a message: first %d", line())
	asks(0xb6, 0, 5)
	t.Logf("after five lines by a message: first %d", line())
	bad := 0
	for i := range 150 {
		if i%2 == 1 { // as in the test: after a drag
			h.Look(t.Context(), b)
			if err := h.Do(t.Context(), Step{Do: Drag, X: b.X + 3, Y: b.Y + 8, ToX: b.X + b.Width/3, ToY: b.Y + 8}); err != nil {
				t.Errorf("drag: %v", err)
			}
		}
		h.Look(t.Context(), b)
		mu.Lock()
		got, total = nil, 0
		mu.Unlock()
		was := line()
		by := []int{-3, 2}[i/2%2]
		h.idle = 0
		if err := h.Do(t.Context(), Step{Do: Scroll, X: x, Y: y, Delta: by}); err != nil {
			t.Errorf("scroll: %v", err)
		}
		at, ok := time.Now(), false
		for !ok && time.Since(at) < 1500*time.Millisecond {
			mu.Lock()
			ok = total == by*notch
			mu.Unlock()
			time.Sleep(2 * time.Millisecond)
		}
		mu.Lock()
		s := fmt.Sprint(total, got)
		mu.Unlock()
		if !ok || i < 6 {
			var c struct{ x, y int32 }
			cursorAt.Call(uintptr(unsafe.Pointer(&c)))
			under, _ := thisWindows{}.At(x, y)
			t.Logf("%d: ok %v, wants %d, got %s, line %d to %d; mouse %v, under it %x, front %x, down %v", i, ok, by*notch, s, was, line(), c, under.ID, windows.GetForegroundWindow(), h.on.Down())
		}
		if !ok {
			bad++
		}
	}
	t.Logf("in total %d of 150 went wrong", bad)
}
