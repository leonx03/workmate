package store

import (
	"strings"

	"golang.org/x/sys/unix"
)

// DriveOf gives the drive that a file or folder is really on.
func DriveOf(path string) (Drive, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return Drive{}, err
	}
	at, source := unix.ByteSliceToString(s.Mntonname[:]), unix.ByteSliceToString(s.Mntfromname[:])
	if s.Flags&unix.MNT_LOCAL == 0 || s.Flags&unix.MNT_REMOVABLE != 0 || !strings.HasPrefix(source, "/dev/") {
		return Drive{}, errNoDrive
	}
	return Drive{Name: at, ID: source, at: at}, nil
}

func (d Drive) there() bool {
	now, err := DriveOf(d.at)
	return err == nil && now.at == d.at && now.ID == d.ID
}
