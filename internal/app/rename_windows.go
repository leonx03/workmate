package app

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// renameNew gives something another name, and takes the place of nothing: os.Rename asks
// Windows to write over a file with that name. It returns once the disk has it.
func renameNew(from, to string) error {
	long := func(path string) (*uint16, error) {
		if len(path) > 2 && path[1] == ':' && path[2] == '\\' {
			path = `\\?\` + path // else Windows stops at 260 characters
		}
		return windows.UTF16PtrFromString(path)
	}
	a, err := long(from)
	b, err2 := long(to)
	if err := errors.Join(err, err2); err != nil {
		return err
	}
	if err := windows.MoveFileEx(a, b, windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

// isLink reports whether what Windows shows as something special stands for another name. A
// file of a cloud, for example, is special too, and leads nowhere else.
func isLink(path string) (is, sure bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, false
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(p, 0, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return false, false
	}
	defer windows.CloseHandle(h)
	var x struct{ Attributes, Tag uint32 }
	if err := windows.GetFileInformationByHandleEx(h, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&x)), uint32(unsafe.Sizeof(x))); err != nil {
		return false, false
	}
	const surrogate = 0x20000000
	return x.Attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && x.Tag&surrogate != 0, true
}
