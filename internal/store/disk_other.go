//go:build !linux && !darwin && !windows

package store

import "errors"

// DiskOf looks at the disk with a folder on it.
func DiskOf(string) (Disk, error) { return Disk{}, errors.New("this system does not tell") }

// DriveOf gives the drive that a file or folder is really on.
func DriveOf(string) (Drive, error) { return Drive{}, errNoDrive }

func (d Drive) there() bool { return false }
