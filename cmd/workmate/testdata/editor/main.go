//go:build windows

// The editor of TestRealDesk: one window with a text, that is no window of Workmate. Everybody
// who may send it a message can read what stands in it.
package main

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

func main() {
	runtime.LockOSThread()
	user32 := syscall.NewLazyDLL("user32.dll")
	class, _ := syscall.UTF16PtrFromString("EDIT")
	text, _ := syscall.UTF16PtrFromString("Text:") // a window without a text is none to Raise
	const popup, visible, lines = 0x80000000, 0x10000000, 0x4
	w, _, _ := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(text)), popup|visible|lines, 100, 100, 600, 300, 0, 0, 0, 0)
	if w == 0 {
		os.Exit(1)
	}
	user32.NewProc("SendMessageW").Call(w, 0xb1, 100, 100) // EM_SETSEL: at its end
	var m [8]uint64
	for {
		if ok, _, _ := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(ok) <= 0 {
			return
		}
		user32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&m)))
		user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
	}
}
