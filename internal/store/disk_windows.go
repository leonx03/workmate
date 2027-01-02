package store

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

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

// DriveOf gives the drive that a file or folder is really on, also behind a junction and for a
// drive that has its place in a folder. What its name puts on the network is not opened.
func DriveOf(path string) (Drive, error) {
	if !stays(filepath.VolumeName(path) + `\`) {
		return Drive{}, errNoDrive
	}
	in, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return Drive{}, err
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(in, 0, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return Drive{}, err
	}
	defer windows.CloseHandle(h)
	b := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &b[0], uint32(len(b)), 0)
	if err != nil {
		return Drive{}, err
	}
	if int(n) >= len(b) {
		return Drive{}, errNoDrive
	}
	root := make([]uint16, len(b))
	if err := windows.GetVolumePathName(&b[0], &root[0], uint32(len(root))); err != nil {
		return Drive{}, err
	}
	at := strings.TrimPrefix(windows.UTF16ToString(root), `\\?\`)
	d := Drive{Name: strings.TrimSuffix(at, `\`), ID: volume(at), at: at}
	if d.ID == "" || !stays(at) {
		return Drive{}, errNoDrive
	}
	return d, nil
}

func (d Drive) there() bool { return stays(d.at) && volume(d.at) == d.ID }

// stays reports whether a drive is in this computer, and not made to be taken out.
func stays(root string) bool {
	in, err := windows.UTF16PtrFromString(root)
	return err == nil && windows.GetDriveType(in) == windows.DRIVE_FIXED
}

// volume is the name that Windows itself gives to the drive at a place, or nothing.
func volume(root string) string {
	in, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return ""
	}
	var b [64]uint16 // it has 49 characters
	if windows.GetVolumeNameForVolumeMountPoint(in, &b[0], uint32(len(b))) != nil {
		return ""
	}
	return windows.UTF16ToString(b[:])
}
