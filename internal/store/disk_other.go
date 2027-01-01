//go:build !linux && !darwin && !windows

package store

import "errors"

// DiskOf looks at the disk with a folder on it.
func DiskOf(string) (Disk, error) { return Disk{}, errors.New("this system does not tell") }
