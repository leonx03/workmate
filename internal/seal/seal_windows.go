package seal

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Can says whether this system has a way to do it.
const Can = true

func lock(in []byte) ([]byte, error) {
	return through(in, func(from, to *windows.DataBlob) error {
		return windows.CryptProtectData(from, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, to)
	})
}

// open never gives nothing without an error.
func open(in []byte) ([]byte, error) {
	out, err := through(in, func(from, to *windows.DataBlob) error {
		return windows.CryptUnprotectData(from, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, to)
	})
	if err != nil || len(out) == 0 {
		return nil, ErrOther
	}
	return out, nil
}

func through(in []byte, do func(from, to *windows.DataBlob) error) ([]byte, error) {
	if len(in) == 0 {
		return nil, ErrOther
	}
	var pin runtime.Pinner // Go does not see that Windows gets this address
	pin.Pin(&in[0])
	defer pin.Unpin()
	var to windows.DataBlob
	if err := do(&windows.DataBlob{Size: uint32(len(in)), Data: &in[0]}, &to); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(to.Data)))
	got := unsafe.Slice(to.Data, to.Size)
	defer clear(got)
	return append([]byte{}, got...), nil
}
