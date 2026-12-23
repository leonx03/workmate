package memory

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var globalMemoryStatus = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// Now looks at this computer.
func Now() (Room, error) {
	var m struct {
		length, load                                       uint32
		total, free, totalPage, freePage, totalV, freeV, x uint64
	}
	m.length = uint32(unsafe.Sizeof(m))
	if ok, _, err := globalMemoryStatus.Call(uintptr(unsafe.Pointer(&m))); ok == 0 {
		return Room{}, err
	}
	// Windows refuses memory once the page file cannot back it either.
	return Room{Free: min(m.free, m.freePage), Total: m.total}, nil
}
