package desk

import (
	"fmt"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	gdi32         = windows.NewLazySystemDLL("gdi32.dll")
	createWindow  = user32.NewProc("CreateWindowExW")
	destroyWindow = user32.NewProc("DestroyWindow")
	setWindowText = user32.NewProc("SetWindowTextW")
	setWindowPos  = user32.NewProc("SetWindowPos")
	setLayered    = user32.NewProc("SetLayeredWindowAttributes")
	setAffinity   = user32.NewProc("SetWindowDisplayAffinity")
	sendMessage   = user32.NewProc("SendMessageW")
	sizeOf        = user32.NewProc("GetSystemMetrics")
	dpiOf         = user32.NewProc("GetDpiForWindow")
	createFont    = gdi32.NewProc("CreateFontW")
	deleteObject  = gdi32.NewProc("DeleteObject")
	createDC      = gdi32.NewProc("CreateCompatibleDC")
	deleteDC      = gdi32.NewProc("DeleteDC")
	selectObject  = gdi32.NewProc("SelectObject")
	textSize      = gdi32.NewProc("GetTextExtentPoint32W")
)

const (
	signStyle = 0x80000000 | 0x00800000 | 0x01 | 0x0200                        // a popup with a thin line around it, and the text in the middle
	signKind  = 0x00000008 | 0x00000020 | 0x00080000 | 0x08000000 | 0x00000080 // above all, lets a click through, takes no focus, and is in no list of windows
	notInView = 0x11                                                           // WDA_EXCLUDEFROMCAPTURE
	signWide  = 560                                                            // at least, at 96 dots per inch, as the next three
	signEdge  = 12                                                             // beside the text
	signHigh  = 28
	signFont  = 15
	staysUp   = time.Second // another window that wants to be above all others can come over it
)

// Sign is a line of text at the top of the first screen. It takes no focus and no click, and is
// in no picture.
type Sign struct {
	on *thread

	mu   sync.Mutex
	text string

	// Only for its thread.
	window windows.HWND
	font   uintptr
	shows  string
	dpi    uintptr
}

// NewSign makes one, that shows once it has something to say.
func NewSign() (*Sign, error) {
	s := &Sign{}
	on, err := serve(s.begin, func(m *message) {
		if m.window == 0 && (m.what == onWord || m.what == onTimer) {
			s.show()
		}
	}, s.end)
	if err != nil {
		return nil, err
	}
	s.on = on
	return s, nil
}

// Say changes the text.
func (s *Sign) Say(text string) {
	s.mu.Lock()
	s.text = text
	s.mu.Unlock()
	s.on.says(onWord) // if there are too many messages, the clock does it
}

// Close waits until it is gone.
func (s *Sign) Close() { s.on.stop() }

func (s *Sign) begin() error {
	class, _ := windows.UTF16PtrFromString("STATIC") // Windows draws the text in these
	w, _, err := createWindow.Call(signKind, uintptr(unsafe.Pointer(class)), 0, signStyle, 0, 0, 1, 1, 0, 0, 0, 0)
	if w == 0 {
		return fmt.Errorf("Windows makes no window for the sign: %w", err)
	}
	s.window = windows.HWND(w)
	if ok, _, err := setLayered.Call(w, 0, 235, 2); ok == 0 {
		s.end()
		return fmt.Errorf("a click would not go through the sign: %w", err)
	}
	if ok, _, err := setAffinity.Call(w, notInView); ok == 0 {
		s.end()
		return fmt.Errorf("the sign would be in the pictures: %w", err)
	}
	if ok, _, err := setTimer.Call(0, 0, uintptr(staysUp/time.Millisecond), 0); ok == 0 {
		s.end()
		return fmt.Errorf("Windows gives no clock: %w", err)
	}
	return nil
}

// show puts it at its place, also when the screen changed meanwhile.
func (s *Sign) show() {
	s.mu.Lock()
	text := s.text
	s.mu.Unlock()
	if text == "" {
		return
	}
	w := uintptr(s.window)
	dpi, _, _ := dpiOf.Call(w)
	dpi = max(dpi, 96)
	if s.dpi != dpi {
		if font := signLetters(dpi); font != 0 {
			sendMessage.Call(w, 0x0030, font, 1) // WM_SETFONT
			deleteObject.Call(s.font)
			s.font, s.dpi = font, dpi
		}
	}
	if s.shows != text {
		if line, err := windows.UTF16PtrFromString(text); err == nil {
			setWindowText.Call(w, uintptr(unsafe.Pointer(line)))
			s.shows = text
		}
	}
	screen, _, _ := sizeOf.Call(0) // how wide the first screen is
	wide := signWidth(text, s.font, dpi, screen)
	const first, noFocus, visible = ^uintptr(0), 0x10, 0x40 // HWND_TOPMOST, SWP_NOACTIVATE and SWP_SHOWWINDOW
	setWindowPos.Call(w, first, (screen-wide)/2, 0, wide, signHigh*dpi/96, noFocus|visible)
}

func signLetters(dpi uintptr) (font uintptr) {
	name, _ := windows.UTF16PtrFromString("Segoe UI")
	size := -int32(signFont * dpi / 96)
	font, _, _ = createFont.Call(uintptr(size), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(name)))
	return font
}

// signWidth is how wide it is: room for the whole text, because that ends with how to stop.
func signWidth(text string, font, dpi, screen uintptr) uintptr {
	return min(max(signWide*dpi/96, textWidth(text, font)+2*signEdge*dpi/96), screen)
}

// textWidth is 0 if Windows does not tell.
func textWidth(text string, font uintptr) uintptr {
	line, err := windows.UTF16FromString(text)
	if err != nil {
		return 0
	}
	on, _, _ := createDC.Call(0)
	if on == 0 {
		return 0
	}
	defer deleteDC.Call(on)
	if font != 0 {
		was, _, _ := selectObject.Call(on, font)
		defer selectObject.Call(on, was)
	}
	var size struct{ wide, high int32 }
	if ok, _, _ := textSize.Call(on, uintptr(unsafe.Pointer(&line[0])), uintptr(len(line)-1), uintptr(unsafe.Pointer(&size))); ok == 0 {
		return 0
	}
	return uintptr(size.wide)
}

func (s *Sign) end() {
	destroyWindow.Call(uintptr(s.window))
	if s.font != 0 {
		deleteObject.Call(s.font)
	}
}
