//go:build !linux && !windows

package app

import "syscall"

// born only tells whether a process is there.
func born(pid int) int64 {
	if syscall.Kill(pid, 0) != nil {
		return 0
	}
	return 1
}
