package app

import "golang.org/x/sys/windows"

// shortName is the name of 8 and 3 characters, or nothing if the disk has none.
func shortName(path string) string {
	in, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	b := make([]uint16, 1024)
	n, err := windows.GetShortPathName(in, &b[0], uint32(len(b)))
	if err != nil || int(n) > len(b) {
		return ""
	}
	return windows.UTF16ToString(b[:n])
}
