package desk

import (
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Here says whether this system has a desktop that can be used.
const Here = runtime.GOARCH == "amd64"

var (
	user32          = windows.NewLazySystemDLL("user32.dll")
	setDPI          = user32.NewProc("SetThreadDpiAwarenessContext")
	windowFromPoint = user32.NewProc("WindowFromPoint")
	getAncestor     = user32.NewProc("GetAncestor")
	getWindowRect   = user32.NewProc("GetWindowRect")
	getWindowText   = user32.NewProc("GetWindowTextLengthW")
	isIconic        = user32.NewProc("IsIconic")
	showWindow      = user32.NewProc("ShowWindow")
	setForeground   = user32.NewProc("SetForegroundWindow")
	bringToTop      = user32.NewProc("BringWindowToTop")
	attachInput     = user32.NewProc("AttachThreadInput")
)

// real lets Windows speak of real pixels, as DeskDive does, whatever the scale
// of a screen is.
func real() (back func()) {
	runtime.LockOSThread()
	was, _, _ := setDPI.Call(^uintptr(3)) // -4: per monitor, version 2
	return func() {
		if was != 0 {
			setDPI.Call(was)
		}
		runtime.UnlockOSThread()
	}
}

// gather lists what one of the functions of Windows that go over windows finds.
// Go can make only so many callbacks, so there is one.
type gather struct{ list []windows.HWND }

var collect = syscall.NewCallback(func(w windows.HWND, to *gather) uintptr {
	to.list = append(to.list, w)
	return 1
})

func exeOf(w windows.HWND) string {
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(w, &pid); err != nil || pid == 0 {
		return ""
	}
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(p)
	b := make([]uint16, 4096)
	n := uint32(len(b))
	if windows.QueryFullProcessImageName(p, 0, &b[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(b[:n])
}

func class(w windows.HWND) string {
	b := make([]uint16, 256)
	n, _ := windows.GetClassName(w, &b[0], int32(len(b)))
	return windows.UTF16ToString(b[:max(n, 0)])
}

// look tells about a top window. An app from the store has a frame around it
// that belongs to Windows; the app itself is in it.
func look(w windows.HWND) Window {
	out := Window{ID: uintptr(w)}
	var r windows.Rect
	if ok, _, _ := getWindowRect.Call(uintptr(w), uintptr(unsafe.Pointer(&r))); ok != 0 {
		out.Bounds = Rect{int(r.Left), int(r.Top), int(r.Right - r.Left), int(r.Bottom - r.Top)}
	}
	exe := exeOf(w)
	if strings.EqualFold(filepath.Base(exe), "ApplicationFrameHost.exe") {
		var in gather
		windows.EnumChildWindows(w, collect, unsafe.Pointer(&in))
		exe = "" // without the app nobody knows what it is
		for _, c := range in.list {
			if class(c) == "Windows.UI.Core.CoreWindow" {
				exe = exeOf(c)
			}
		}
	}
	out.Program = Program{Path: exe}
	return out
}

// named adds what a program calls itself.
func named(w Window) Window {
	w.Program.Name = strings.TrimSuffix(filepath.Base(w.Program.Path), filepath.Ext(w.Program.Path))
	if s := description(w.Program.Path); s != "" {
		w.Program.Name = s
	}
	return w
}

func description(path string) string {
	n, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || n == 0 {
		return ""
	}
	b := make([]byte, n)
	if windows.GetFileVersionInfo(path, 0, n, unsafe.Pointer(&b[0])) != nil {
		return ""
	}
	var lang *[2]uint16
	var size uint32
	if windows.VerQueryValue(unsafe.Pointer(&b[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&lang), &size) != nil || size < 4 {
		return ""
	}
	const digits = "0123456789abcdef"
	hex := func(n uint16) string {
		return string([]byte{digits[n>>12], digits[n>>8&15], digits[n>>4&15], digits[n&15]})
	}
	var text *uint16
	if windows.VerQueryValue(unsafe.Pointer(&b[0]), `\StringFileInfo\`+hex(lang[0])+hex(lang[1])+`\FileDescription`, unsafe.Pointer(&text), &size) != nil || size == 0 {
		return ""
	}
	s := strings.Join(strings.Fields(windows.UTF16ToString(unsafe.Slice(text, size))), " ")
	if len(s) > 60 {
		return ""
	}
	return s
}

func tops() []windows.HWND {
	var all gather
	windows.EnumWindows(collect, unsafe.Pointer(&all))
	out := []windows.HWND{}
	for _, w := range all.list { // in front first
		var hidden uint32 // of an app that sleeps, or on another desktop
		windows.DwmGetWindowAttribute(w, windows.DWMWA_CLOAKED, unsafe.Pointer(&hidden), 4)
		if n, _, _ := getWindowText.Call(uintptr(w)); n > 0 && windows.IsWindowVisible(w) && hidden == 0 {
			out = append(out, w)
		}
	}
	return out
}

// Programs lists the ones with a window.
func Programs() ([]Program, error) {
	defer real()()
	out, had := []Program{}, map[string]bool{}
	for _, w := range tops() {
		if x := look(w); x.Program.Path != "" && !had[strings.ToLower(x.Program.Path)] {
			had[strings.ToLower(x.Program.Path)] = true
			out = append(out, named(x).Program)
		}
	}
	return out, nil
}

// Front returns the window that the keyboard goes to.
func Front() (Window, error) {
	defer real()()
	w := windows.GetForegroundWindow()
	if w == 0 {
		return Window{}, errors.New("no window is in front")
	}
	return look(w), nil
}

// At returns the window that a click on a place of the desktop goes to.
func At(x, y int) (Window, error) {
	defer real()()
	w, _, _ := windowFromPoint.Call(uintptr(uint32(int32(x))) | uintptr(uint32(int32(y)))<<32)
	if w == 0 {
		return Window{}, errors.New("there is no window")
	}
	if top, _, _ := getAncestor.Call(w, 2); top != 0 { // GA_ROOT
		w = top
	}
	return look(windows.HWND(w)), nil
}

// Raise brings a program to the front.
func Raise(p Program) (Window, error) {
	defer real()()
	for _, w := range tops() {
		x := look(w)
		if !x.Program.Same(p) {
			continue
		}
		if small, _, _ := isIconic.Call(uintptr(w)); small != 0 {
			showWindow.Call(uintptr(w), 9) // SW_RESTORE
		}
		if windows.GetForegroundWindow() != w {
			setForeground.Call(uintptr(w))
		}
		if now := windows.GetForegroundWindow(); now != w && now != 0 {
			// Windows only takes this from the program in front.
			other, _ := windows.GetWindowThreadProcessId(now, nil)
			me := windows.GetCurrentThreadId()
			attachInput.Call(uintptr(me), uintptr(other), 1)
			bringToTop.Call(uintptr(w))
			setForeground.Call(uintptr(w))
			attachInput.Call(uintptr(me), uintptr(other), 0)
		}
		time.Sleep(200 * time.Millisecond) // it draws itself
		return look(w), nil
	}
	return Window{}, errors.New("this program is not open any more")
}

// resident reports whether a DeskDive runs already. Another one would only
// pass on what it is asked, to one with settings that Workmate does not know.
func resident() bool {
	var d windows.Win32finddata
	name, _ := windows.UTF16PtrFromString(`\\.\pipe\*`)
	h, err := windows.FindFirstFile(name, &d)
	if err != nil {
		return true // better not, if nobody can tell
	}
	defer windows.FindClose(h)
	for {
		if strings.HasPrefix(strings.ToLower(windows.UTF16ToString(d.FileName[:])), "deskdive-ipc-") {
			return true
		}
		if windows.FindNextFile(h, &d) != nil {
			return false
		}
	}
}

func quiet(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: false, CreationFlags: windows.CREATE_NO_WINDOW}
}
