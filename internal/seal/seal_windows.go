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

// Here locks the keys of private threads: on Windows with the sign-in of the user, and so
// without a file.
type Here struct{}

// OpenHere, NewHere and RenewHere do the same here. Elsewhere there is a file.
func OpenHere(string) (*Here, error)  { return &Here{}, nil }
func NewHere(string) (*Here, error)   { return &Here{}, nil }
func RenewHere(string) (*Here, error) { return &Here{}, nil }

// In finds no other key here: there is no file.
func (*Here) In(string) error { return nil }

// Forget has nothing to do here: Windows has the key.
func (*Here) Forget() {}

// Lock gives what may be on disk.
func (*Here) Lock(secret []byte) ([]byte, error) { return LockWithoutPassword(secret) }

// Open gives that back, or an error if this user did not lock it here.
func (*Here) Open(locked []byte) ([]byte, error) { return OpenWithoutPassword(locked) }
