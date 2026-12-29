package keeper

import (
	"os"

	"golang.org/x/sys/windows"
)

// noCrashReport sends what Go prints of a crash nowhere. Go asks Windows for this handle
// at each write. A dump of the memory is only made with GOTRACEBACK, which Main refuses.
func noCrashReport() error {
	nowhere, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	os.Stderr = nowhere
	return windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(nowhere.Fd()))
}
