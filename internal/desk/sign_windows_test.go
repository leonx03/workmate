package desk

import (
	"os"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestWindowsSign looks at the real one: what is below it stays the window at that place, it
// takes no focus, and it is above other windows and in no picture.
func TestWindowsSign(t *testing.T) {
	onlyThere(t)
	back, err := real() // the places are real pixels
	if err != nil {
		t.Fatal(err)
	}
	defer back()
	in := func(what string, is func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !is(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("not in time: " + what)
			}
		}
	}
	screen, _, _ := sizeOf.Call(0)
	x, y := int(screen/2), 5
	// A window that also wants to be above all others lies below it.
	class, _ := windows.UTF16PtrFromString("STATIC")
	below, _, err := createWindow.Call(0x08000000|0x08, uintptr(unsafe.Pointer(class)), 0, 0x80000000|0x10000000|0x0100, 0, 0, screen, 200, 0, 0, 0, 0)
	if below == 0 {
		t.Fatal(err)
	}
	defer destroyWindow.Call(below)
	at := func() uintptr { w, _, _ := windowFromPoint.Call(uintptr(x) | uintptr(y)<<32); return w }
	in("the window below is there", func() bool { return at() == below })
	front := windows.GetForegroundWindow()

	s, err := NewSign()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	visible, above := user32.NewProc("IsWindowVisible"), user32.NewProc("GetWindow")
	shown := func() bool { ok, _, _ := visible.Call(uintptr(s.window)); return ok != 0 }
	if shown() {
		t.Error("it shows before it has something to say")
	}
	const says = "Goes on in 8 seconds"
	s.Say(says)
	in("it shows", shown)
	text := func() string {
		b := make([]uint16, 100)
		user32.NewProc("GetWindowTextW").Call(uintptr(s.window), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
		return windows.UTF16ToString(b)
	}
	in("it says that", func() bool { return text() == says })
	if b := look(s.window).Bounds; !b.Holds(x, y) || b.Y != 0 || b.Height < signHigh || b.Width < min(signWide, int(screen)) {
		t.Errorf("it is at %+v, on a screen %d wide", b, screen)
	}
	if at() != below {
		t.Error("a click there would be for the sign")
	}
	if w, err := At(x, y); err != nil || w.ID != below || w.Process != uint32(os.Getpid()) {
		t.Errorf("the window at that place is %+v: %v", w, err)
	}
	const long = "Workmate waits for your click on the card of DeskDive. Press Escape twice to stop."
	s.Say(long)
	in("it has room for a longer text", func() bool {
		b := look(s.window).Bounds
		return text() == long && b.Width >= min(int(textWidth(long, 0))+2, int(screen)) && b.Width > signWide
	})
	if windows.GetForegroundWindow() != front {
		t.Error("another window came to the front")
	}
	over := func() bool { // goes down from it, in the order of all windows
		for w := uintptr(s.window); w != 0; w, _, _ = above.Call(w, 2) {
			if w == below {
				return true
			}
		}
		return false
	}
	if !over() {
		t.Error("it is not above that window")
	}
	const noMove, noSize, noFocus = 2, 1, 0x10
	setWindowPos.Call(below, ^uintptr(0), 0, 0, 0, 0, noMove|noSize|noFocus)
	in("it comes above again", over)
	how := uint32(0)
	if ok, _, err := user32.NewProc("GetWindowDisplayAffinity").Call(uintptr(s.window), uintptr(unsafe.Pointer(&how))); ok == 0 || how != notInView {
		t.Errorf("in the pictures it is %#x: %v", how, err)
	}
	s.Close()
	if windows.IsWindow(s.window) {
		t.Error("it is still there after Close")
	}
}
