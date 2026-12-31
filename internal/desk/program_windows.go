package desk

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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
	lastInput       = user32.NewProc("GetLastInputInfo")
)

// real lets Windows speak of real pixels, as DeskDive does, whatever the scale
// of a screen is. If it does not, a click could land somewhere else.
func real() (back func(), err error) {
	if err := setDPI.Find(); err != nil {
		return nil, fmt.Errorf("this Windows does not tell the real places on the screen: %w", err)
	}
	runtime.LockOSThread()
	was, _, err := setDPI.Call(^uintptr(3)) // -4: per monitor, version 2
	if was == 0 {
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("Windows does not tell the real places on the screen: %w", err)
	}
	return func() {
		setDPI.Call(was)
		runtime.UnlockOSThread()
	}, nil
}

// gather lists what one of the functions of Windows that go over windows finds.
// Go can make only so many callbacks, so there is one.
type gather struct{ list []windows.HWND }

var collect = syscall.NewCallback(func(w windows.HWND, to *gather) uintptr {
	to.list = append(to.list, w)
	return 1
})

// processOf is 0 if Windows does not tell.
func processOf(w windows.HWND) (pid uint32) {
	if _, err := windows.GetWindowThreadProcessId(w, &pid); err != nil {
		return 0
	}
	return pid
}

func exeOf(pid uint32) string {
	if pid == 0 {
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

// elevatedOf reports whether a process runs as administrator. What Windows does not tell
// counts as that.
func elevatedOf(pid uint32) bool {
	if pid == 0 {
		return true
	}
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return true
	}
	defer windows.CloseHandle(p)
	var token windows.Token
	if windows.OpenProcessToken(p, windows.TOKEN_QUERY, &token) != nil {
		return true
	}
	defer token.Close()
	var is, n uint32
	if windows.GetTokenInformation(token, windows.TokenElevation, (*byte)(unsafe.Pointer(&is)), uint32(unsafe.Sizeof(is)), &n) != nil {
		return true
	}
	return is != 0
}

// Elevated reports whether Workmate itself runs as administrator.
func Elevated() bool { return elevatedOf(windows.GetCurrentProcessId()) }

func class(w windows.HWND) string {
	b := make([]uint16, 256)
	n, _ := windows.GetClassName(w, &b[0], int32(len(b)))
	return windows.UTF16ToString(b[:max(n, 0)])
}

// look tells about a top window. An app from the store has a frame around it
// that belongs to Windows; the app itself is in it.
func look(w windows.HWND) Window {
	out := Window{ID: uintptr(w), Process: processOf(w)}
	var r windows.Rect
	if ok, _, _ := getWindowRect.Call(uintptr(w), uintptr(unsafe.Pointer(&r))); ok != 0 {
		out.Bounds = Rect{int(r.Left), int(r.Top), int(r.Right - r.Left), int(r.Bottom - r.Top)}
		out.Shows = out.Bounds
	}
	if windows.DwmGetWindowAttribute(w, windows.DWMWA_EXTENDED_FRAME_BOUNDS, unsafe.Pointer(&r), uint32(unsafe.Sizeof(r))) == nil && r.Right > r.Left && r.Bottom > r.Top {
		out.Shows = Rect{int(r.Left), int(r.Top), int(r.Right - r.Left), int(r.Bottom - r.Top)}
	}
	in := out.Process // of the program itself
	exe := exeOf(in)
	if strings.EqualFold(filepath.Base(exe), "ApplicationFrameHost.exe") {
		var all gather
		windows.EnumChildWindows(w, collect, unsafe.Pointer(&all))
		exe, in = "", 0 // without the app nobody knows what it is
		for _, c := range all.list {
			if class(c) == "Windows.UI.Core.CoreWindow" {
				in = processOf(c)
				exe = exeOf(in)
			}
		}
	}
	out.Program = Program{Path: exe, Elevated: elevatedOf(in)}
	out.Classes = []string{class(w)}
	return out
}

// within adds the classes of a window in w, and of all that is around it.
func within(w Window, in windows.HWND) Window {
	for n := 0; in != 0 && uintptr(in) != w.ID && n < 100; n++ {
		w.Classes = append(w.Classes, class(in))
		up, _, _ := getAncestor.Call(uintptr(in), 1) // GA_PARENT
		in = windows.HWND(up)
	}
	return w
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
	back, err := real()
	if err != nil {
		return nil, err
	}
	defer back()
	out, had := []Program{}, map[string]int{} // where it is in out
	for _, w := range tops() {
		x := look(w)
		if x.Program.Path == "" {
			continue
		}
		i, ok := had[strings.ToLower(x.Program.Path)]
		if !ok {
			i = len(out)
			had[strings.ToLower(x.Program.Path)] = i
			out = append(out, named(x).Program)
			out[i].Terminal = true
		}
		out[i].Terminal = out[i].Terminal && x.Terminal()
		out[i].Elevated = out[i].Elevated || x.Program.Elevated // one window of an administrator is enough
	}
	return out, nil
}

// Front returns the window that the keyboard goes to.
func Front() (Window, error) {
	back, err := real()
	if err != nil {
		return Window{}, err
	}
	defer back()
	w := windows.GetForegroundWindow()
	if w == 0 {
		return Window{}, errors.New("no window is in front")
	}
	out := look(w)
	// A terminal can also be a part of a window. The keys go to the part that
	// has the focus.
	info := windows.GUIThreadInfo{Size: uint32(unsafe.Sizeof(windows.GUIThreadInfo{}))}
	if thread, err := windows.GetWindowThreadProcessId(w, nil); err == nil && windows.GetGUIThreadInfo(thread, &info) == nil {
		out = within(out, info.Focus)
	}
	return out, nil
}

// At returns the window that a click on a place of the desktop goes to.
func At(x, y int) (Window, error) {
	back, err := real()
	if err != nil {
		return Window{}, err
	}
	defer back()
	w, _, _ := windowFromPoint.Call(uintptr(uint32(int32(x))) | uintptr(uint32(int32(y)))<<32)
	if w == 0 {
		return Window{}, errors.New("there is no window")
	}
	in := windows.HWND(w)
	if top, _, _ := getAncestor.Call(w, 2); top != 0 { // GA_ROOT
		w = top
	}
	return within(look(windows.HWND(w)), in), nil
}

// Used tells when the mouse or keyboard was last used, by a person or by a program
// such as DeskDive. It is zero if Windows does not tell.
func Used() time.Time {
	in := struct{ size, at uint32 }{size: 8}
	if ok, _, _ := lastInput.Call(uintptr(unsafe.Pointer(&in))); ok == 0 {
		return time.Time{}
	}
	return time.Now().Add(-since(uint32(windows.DurationSinceBoot()/time.Millisecond), in.at))
}

// Raise brings a program to the front.
func Raise(p Program) (Window, error) {
	back, err := real()
	if err != nil {
		return Window{}, err
	}
	defer back()
	for _, w := range tops() {
		x := look(w)
		if !x.Of(p) {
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

// tie puts a program that just started in a job object. Windows ends all that
// is in it when Workmate is gone, also after a crash. free ends it as well. Until
// then no other process gets the number of this one, because p stays open.
func tie(c *exec.Cmd) (free func(), err error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	var limit windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limit.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	var pin runtime.Pinner // Go does not see that Windows gets this address
	pin.Pin(&limit)
	defer pin.Unpin()
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limit)), uint32(unsafe.Sizeof(limit)))
	var p windows.Handle
	if err == nil {
		if p, err = windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(c.Process.Pid)); err == nil {
			if err = windows.AssignProcessToJobObject(job, p); err != nil {
				windows.CloseHandle(p)
			}
		}
	}
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	return sync.OnceFunc(func() {
		windows.CloseHandle(job)
		windows.CloseHandle(p)
	}), nil
}
