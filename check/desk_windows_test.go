//go:build check

package check

import (
	"testing"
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
