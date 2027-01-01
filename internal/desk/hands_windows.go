package desk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math/bits"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	sendInput    = user32.NewProc("SendInput")
	keyIsDown    = user32.NewProc("GetAsyncKeyState")
	keyOf        = user32.NewProc("VkKeyScanExW")
	layoutOf     = user32.NewProc("GetKeyboardLayout")
	scanOf       = user32.NewProc("MapVirtualKeyW")
	screenAt     = user32.NewProc("MonitorFromPoint")
	screenInfo   = user32.NewProc("GetMonitorInfoW")
	openDesktop  = user32.NewProc("OpenInputDesktop")
	closeDesktop = user32.NewProc("CloseDesktop")
	desktopName  = user32.NewProc("GetUserObjectInformationW")
	getDC        = user32.NewProc("GetDC")
	releaseDC    = user32.NewProc("ReleaseDC")
	createDIB    = gdi32.NewProc("CreateDIBSection")
	stretchMode  = gdi32.NewProc("SetStretchBltMode")
	stretchBlt   = gdi32.NewProc("StretchBlt")
	bitBlt       = gdi32.NewProc("BitBlt")
	flushGDI     = gdi32.NewProc("GdiFlush")
)

const sharpness = 85 // of a JPEG

// StartHands begins to use the mouse and keyboard, until Close. who has to notice each person,
// so it has to know the mark of Hands, see Person.Marked.
func StartHands(_ context.Context, who Watcher, may May) (*Hands, error) {
	return newHands(thisWindows{}, who, may)
}

// Locked is why nobody can use the screen now: it is locked, or shows a question of Windows.
func Locked() error { return thisWindows{}.Locked() }

// thisWindows is Windows itself.
type thisWindows struct{}

func (thisWindows) Taken() bool                 { return resident() }
func (thisWindows) Front() (Window, error)      { return Front() }
func (thisWindows) At(x, y int) (Window, error) { return At(x, y) }

// Locked looks which desktop gets the input. A program of the user cannot open the one of the
// lock and of the questions for an administrator, and a screen saver has one of its own.
func (thisWindows) Locked() error {
	const readObjects = 1
	d, _, _ := openDesktop.Call(0, 0, readObjects)
	if d == 0 {
		return ErrLocked
	}
	defer closeDesktop.Call(d)
	var name [64]uint16
	const uoiName = 2
	if ok, _, _ := desktopName.Call(d, uoiName, uintptr(unsafe.Pointer(&name[0])), unsafe.Sizeof(name), 0); ok == 0 || !strings.EqualFold(windows.UTF16ToString(name[:]), "Default") {
		return ErrLocked
	}
	return nil
}

func (thisWindows) Screen(x, y int, known bool) (Rect, error) {
	back, err := real()
	if err != nil {
		return Rect{}, err
	}
	defer back()
	if !known {
		x, y = 0, 0 // the first screen begins there
	}
	const nearest = 2
	m, _, _ := screenAt.Call(uintptr(uint32(int32(x)))|uintptr(uint32(int32(y)))<<32, nearest)
	info := struct {
		size       uint32
		all, works windows.Rect
		flags      uint32
	}{size: 40}
	if ok, _, err := screenInfo.Call(m, uintptr(unsafe.Pointer(&info))); m == 0 || ok == 0 {
		return Rect{}, fmt.Errorf("Windows does not tell the size of the screen: %w", err)
	}
	r := info.all
	return Rect{int(r.Left), int(r.Top), int(r.Right - r.Left), int(r.Bottom - r.Top)}, nil
}

// Shot copies a part of the screen in the size of the picture, so what is large never gets into
// memory. Windows leaves out what is kept out of pictures, and shows what is behind it.
func (thisWindows) Shot(part Rect, width, height int) ([]byte, error) {
	var out bytes.Buffer
	err := copied(part, width, height, func(pixels []byte) error {
		return jpeg.Encode(&out, &image.RGBA{Pix: pixels, Stride: width * 4, Rect: image.Rect(0, 0, width, height)}, &jpeg.Options{Quality: sharpness})
	})
	return out.Bytes(), err
}

func (thisWindows) Raw(part Rect, each func([]byte) error) error {
	return copied(part, part.Width, part.Height, each)
}

// copied hands over the pixels of a part of the screen, in memory that is gone after that.
func copied(part Rect, width, height int, to func(pixels []byte) error) error {
	back, err := real()
	if err != nil {
		return err
	}
	defer back()
	screen, _, err := getDC.Call(0)
	if screen == 0 {
		return err
	}
	defer releaseDC.Call(0, screen)
	mem, _, err := createDC.Call(screen)
	if mem == 0 {
		return err
	}
	defer deleteDC.Call(mem)
	head := struct {
		size          uint32
		width, height int32
		planes, bits  uint16
		_             [6]uint32
	}{size: 40, width: int32(width), height: -int32(height), planes: 1, bits: 32} // below zero: the first line is on top
	var at unsafe.Pointer
	dib, _, err := createDIB.Call(screen, uintptr(unsafe.Pointer(&head)), 0, uintptr(unsafe.Pointer(&at)), 0, 0)
	if dib == 0 || at == nil {
		return err
	}
	defer deleteObject.Call(dib)
	was, _, _ := selectObject.Call(mem, dib)
	defer selectObject.Call(mem, was)
	const copies = 0x00cc0020 | 0x40000000 // SRCCOPY, with CAPTUREBLT for menus and the like
	var ok uintptr
	if width == part.Width && height == part.Height {
		ok, _, err = bitBlt.Call(mem, 0, 0, uintptr(width), uintptr(height), screen, whole(part.X), whole(part.Y), copies)
	} else {
		const halftone = 4 // small letters stay readable
		stretchMode.Call(mem, halftone)
		ok, _, err = stretchBlt.Call(mem, 0, 0, uintptr(width), uintptr(height), screen, whole(part.X), whole(part.Y), uintptr(part.Width), uintptr(part.Height), copies)
	}
	if ok == 0 {
		return err
	}
	flushGDI.Call()
	pixels := unsafe.Slice((*byte)(at), width*height*4)
	for i := 0; i < len(pixels); i += 4 { // blue comes first in Windows
		pixels[i], pixels[i+2], pixels[i+3] = pixels[i+2], pixels[i], 255
	}
	return to(pixels)
}

// whole passes a number that can be below zero.
func whole(n int) uintptr { return uintptr(uint32(int32(n))) }

// Down looks at Shift, Ctrl, Alt, the two keys of Windows and the buttons of the mouse.
func (thisWindows) Down() bool {
	for _, code := range []uintptr{0x10, 0x11, 0x12, 0x5b, 0x5c, 0x01, 0x02, 0x04} {
		if down, _, _ := keyIsDown.Call(code); down&0x8000 != 0 {
			return true
		}
	}
	return false
}

var keyCodes = map[string]uint16{"ctrl": 0x11, "control": 0x11, "alt": 0x12, "shift": 0x10, "esc": escapeKey, "escape": escapeKey, "enter": enterKey, "return": enterKey, "tab": tabKey,
	"backspace": 0x08, "space": 0x20, "home": 0x24, "end": 0x23, "insert": 0x2d, "delete": 0x2e, "del": 0x2e,
	"left": 0x25, "right": 0x27, "up": 0x26, "down": 0x28, "arrowleft": 0x25, "arrowright": 0x27, "arrowup": 0x26, "arrowdown": 0x28, "pageup": 0x21, "pagedown": 0x22,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75, "f7": 0x76, "f8": 0x77, "f9": 0x78, "f10": 0x79, "f11": 0x7a, "f12": 0x7b}

// Key goes by the keyboard of the program in front. A sign that needs AltGr is not there: with
// Ctrl and Alt it would be another key.
func (thisWindows) Key(name string) ([]uint16, bool) {
	if c, ok := keyCodes[strings.ToLower(name)]; ok {
		return []uint16{c}, true
	}
	if len(name) != 1 {
		return nil, false
	}
	thread, _ := windows.GetWindowThreadProcessId(windows.GetForegroundWindow(), nil)
	layout, _, _ := layoutOf.Call(uintptr(thread))
	got, _, _ := keyOf.Call(uintptr(name[0]), layout)
	code, with := uint16(got&0xff), uint16(got>>8&0xff)
	switch {
	case uint16(got) == 0xffff || with&^1 != 0:
		return nil, false
	case with&1 != 0:
		return []uint16{0x10, code}, true
	}
	return []uint16{code}, true
}

// presses is one input as Windows takes it. A mouse and a key are in the same place.
type presses struct {
	kind uint32
	in   [4]uint64 // begins at 8, as in Windows
}

type sentMouse struct {
	x, y              int32
	data, flags, time uint32
	extra             uintptr
}
type sentKey struct {
	code, scan  uint16
	flags, time uint32
	extra       uintptr
}

// further are the keys that a keyboard has twice, of which these are not on the part with numbers.
func further(code uint16) bool { return code >= 0x21 && code <= 0x28 || code == 0x2d || code == 0x2e }

func (thisWindows) Send(list []input) (int, error) {
	if len(list) == 0 {
		return 0, nil
	}
	back, err := real() // the places are pixels
	if err != nil {
		return 0, err
	}
	defer back()
	const left, top, wide, high, swaps = 76, 77, 78, 79, 23 // the first four of all screens together
	size := func(what uintptr) int { n, _, _ := sizeOf.Call(what); return int(int32(n)) }
	x0, y0, w, h := size(left), size(top), size(wide), size(high)
	if w < 1 || h < 1 {
		return 0, errors.New("there is no screen")
	}
	// Windows counts from 0 to 65536 over all screens, and rounds down.
	part := func(at, from, of int) int32 { return int32(((at-from)*65536 + of - 1) / of) }
	all := make([]presses, len(list))
	for i, x := range list {
		m, k := (*sentMouse)(unsafe.Pointer(&all[i].in)), (*sentKey)(unsafe.Pointer(&all[i].in))
		switch x.kind {
		case moves:
			*m = sentMouse{x: part(x.x, x0, w), y: part(x.y, y0, h), flags: 0x0001 | 0x8000 | 0x4000, extra: mark} // to a place on all screens
		case clicks:
			flags := map[string]uint32{"left": 0x0002, "right": 0x0008, "middle": 0x0020}[side(x.name, size(swaps) != 0)]
			if flags == 0 {
				return 0, errors.New("the mouse has no button " + x.name)
			}
			if x.up {
				flags = bits.RotateLeft32(flags, 1)
			}
			*m = sentMouse{flags: flags, extra: mark}
		case wheels:
			*m = sentMouse{data: uint32(int32(x.turns * notch)), flags: 0x0800, extra: mark}
		case strikes, writes:
			all[i].kind = 1
			*k = sentKey{extra: mark}
			if x.kind == writes {
				k.scan, k.flags = x.code, 0x0004 // a character, whatever the keyboard has
			} else {
				scan, _, _ := scanOf.Call(uintptr(x.code), 0)
				k.code, k.scan = x.code, uint16(scan)
				if further(x.code) {
					k.flags = 0x0001
				}
			}
			if x.up {
				k.flags |= sendUp
			}
		}
	}
	took, _, err := sendInput.Call(uintptr(len(all)), uintptr(unsafe.Pointer(&all[0])), unsafe.Sizeof(all[0]))
	return int(took), err
}

const sendUp = 0x0002 // of what is sent; what is heard has another
