package store

import "golang.org/x/sys/windows"

// DiskOf looks at the disk with a folder on it.
func DiskOf(dir string) (Disk, error) {
	at, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return Disk{}, err
	}
	var free, total uint64
	if err := windows.GetDiskFreeSpaceEx(at, &free, &total, nil); err != nil {
		return Disk{}, err
	}
	return Disk{Free: int64(free), Total: int64(total)}, nil
}
