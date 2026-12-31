//go:build check

package check

import (
	"errors"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/leonx03/workmate/internal/desk"
)

// ownCard sees that the windows of the real DeskDive belong to the process that
// Workmate started. It makes them when it starts, also the one of its card, and
// shows them later.
func ownCard(t *testing.T, d *desk.Driver) {
	t.Helper()
	find := windows.NewLazySystemDLL("user32.dll").NewProc("FindWindowExW")
	class, _ := windows.UTF16PtrFromString("DeskDive.Layer")
	n := 0
	for w := uintptr(0); ; n++ {
		if w, _, _ = find.Call(0, w, uintptr(unsafe.Pointer(class)), 0); w == 0 {
			break
		}
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(windows.HWND(w), &pid); err != nil {
			t.Fatal(err)
		}
		if !d.Owns(desk.Window{ID: w, Process: pid}) {
			t.Error("a window of DeskDive does not count as its own")
		}
	}
	if n == 0 {
		cannot(t, "DeskDive has no window on this computer")
		return
	}
	t.Logf("✓ its %d windows, with the card, are of the process that was started", n)
}

// withHands does the same steps as with DeskDive, in a window of its own. Nobody clicks.
func withHands(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") == "" || os.Getenv("WORKMATE_TEST_DESKTOP") != "1" {
		t.Skip("this uses the real mouse and keyboard, so it runs on the build machine only, in a step of its own")
	}
	user32 := windows.NewLazySystemDLL("user32.dll")
	made := make(chan uintptr)
	go func() {
		runtime.LockOSThread() // it ends with this one, and so does the window
		class, _ := windows.UTF16PtrFromString("EDIT")
		text, _ := windows.UTF16PtrFromString("x") // a window without a text is none to Raise
		w, _, _ := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(text)), 0x90000004, 100, 100, 400, 200, 0, 0, 0, 0)
		made <- w
		var m [8]uint64
		for w != 0 {
			if ok, _, _ := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(ok) <= 0 {
				return
			}
			user32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&m)))
			user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
	w := <-made
	if w == 0 {
		t.Fatal("Windows makes no window")
	}
	defer user32.NewProc("PostMessageW").Call(w, 0x10, 0, 0) // WM_CLOSE
	own, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	who, err := desk.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer who.Close()
	who.Marked(true)
	h, err := desk.StartHands(t.Context(), who, func(x desk.Window) error {
		if x.ID != w {
			return errors.New("another window")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		desk.Raise(desk.Program{Path: own})
		if x, err := desk.Front(); err == nil && x.ID == w {
			break
		} else if time.Now().After(end) {
			t.Fatalf("its window does not come to the front: %+v %v", x, err)
		}
	}
	x, err := desk.At(200, 200)
	if err != nil || x.ID != w {
		t.Fatalf("%+v %v", x, err)
	}
	for _, s := range []desk.Step{{Do: desk.Move, X: 200, Y: 200}, {Do: desk.Click, X: 200, Y: 200, Button: "left", Count: 1}, {Do: desk.Key, Keys: []string{"enter"}},
		{Do: desk.Type, Text: "one\ntwo\n"}, {Do: desk.Key, Keys: []string{"backspace"}}, {Do: desk.Key, Keys: []string{"delete"}}} {
		p, err := h.Look(t.Context(), x.Bounds)
		if err != nil || len(p.JPEG) == 0 || p.Width > 1280 {
			t.Fatalf("no picture before %+v: %v", s, err)
		}
		if err := h.Do(t.Context(), s); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) { // the x, two ends of a line that stay, of two signs each, and six letters
		n, _, _ := user32.NewProc("SendMessageW").Call(w, 0x0e, 0, 0)
		if n == 11 {
			break
		} else if time.Now().After(end) {
			t.Fatalf("its window has %d signs, and not 11", n)
		}
	}
	if part, err := h.Closer(t.Context(), 200, 200); err != nil || part.Width != part.Bounds.Width || !part.Bounds.Holds(200, 200) {
		t.Errorf("a sharp part: %+v %v", part.Bounds, err)
	}
	at := time.Now()
	h.Close()
	if took := time.Since(at); took > time.Second {
		t.Errorf("closing took %v", took)
	}
	t.Log("✓ Enter, a text with line breaks, Backspace and Delete need no click")
}
