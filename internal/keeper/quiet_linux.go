package keeper

import (
	"os"

	"golang.org/x/sys/unix"
)

// noCrashReport sends what Go prints of a crash nowhere, and lets the system make no dump
// of the memory. Other programs of the same user cannot look in it either.
func noCrashReport() error {
	nowhere, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer nowhere.Close()
	if err := unix.Dup3(int(nowhere.Fd()), 2, 0); err != nil {
		return err
	}
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
		return err
	}
	return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0)
}
