package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// tempUser is who has to own the temporary folders. A test is somebody else.
var tempUser = func() (*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return u.User.Sid, nil
}

// tempsName is the folder that holds those of all sessions. Each user has a temporary folder of
// their own here.
func tempsName() string { return "workmate" }

// makeOwn makes a folder for this user only. It has those rights from the start, and not those of
// the folder around it. The owner is named, because for an administrator Windows takes the group.
func makeOwn(in *os.Root, name string) error {
	who, err := tempUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + who.String() + "D:P(A;OICI;FA;;;" + who.String() + ")")
	if err != nil {
		return err
	}
	text, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return err
	}
	outer, err := in.Open(".")
	if err != nil {
		return err
	}
	defer outer.Close()
	what := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(outer.Fd()), ObjectName: text, Attributes: windows.OBJ_CASE_INSENSITIVE, SecurityDescriptor: sd}
	what.Length = uint32(unsafe.Sizeof(what))
	var h windows.Handle
	err = windows.NtCreateFile(&h, windows.FILE_GENERIC_READ, &what, &windows.IO_STATUS_BLOCK{}, nil, windows.FILE_ATTRIBUTE_NORMAL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_CREATE,
		windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	runtime.KeepAlive(outer)
	if err != nil {
		if s, ok := err.(windows.NTStatus); ok {
			err = s.Errno()
		}
		return &os.PathError{Op: "mkdir", Path: filepath.Join(in.Name(), name), Err: err}
	}
	return windows.CloseHandle(h)
}

func isOwn(in *os.Root) error {
	who, err := tempUser()
	if err != nil {
		return err
	}
	f, err := in.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	if owner, _, err := sd.Owner(); err != nil {
		return err
	} else if owner == nil || !owner.Equals(who) { // a disk without rights has none
		return errTempOwner
	}
	return nil
}

// shutOwn has nothing to do here: what makeOwn makes has its rights, and what was there before is in
// a folder that Windows closes for others.
func shutOwn(*os.Root) error { return nil }

// placeOf gives the path of the folder that is open, with no link, short name or made-up drive in it.
func placeOf(in *os.Root) (string, error) {
	f, err := in.Open(".")
	if err != nil {
		return "", err
	}
	defer f.Close()
	name := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &name[0], uint32(len(name)), 0)
	if err != nil {
		return "", err
	} else if int(n) >= len(name) {
		return "", errTempAway
	}
	path, _ := strings.CutPrefix(windows.UTF16ToString(name[:n]), `\\?\`)
	if len(path) < 3 || path[1] != ':' { // on the network, or on a disk without a letter
		return "", errTempAway
	}
	return path, nil
}

// wholeDisk is how Windows names a disk that has its place in a folder.
var wholeDisk = regexp.MustCompile(`^\\\\\?\\Volume\{[^\\]*\}\\?$`)

// mountIn gives the place in a folder where another disk is mounted. Here that is a link, and
// dropTree never goes into one. So this is only for a folder to stay with its disk, and what cannot
// be read does not matter.
func mountIn(dir string) (at string, err error) {
	filepath.WalkDir(dir, func(path string, x fs.DirEntry, err error) error {
		if err != nil || x.Type()&os.ModeIrregular == 0 {
			return nil
		}
		if to, err := os.Readlink(path); err == nil && wholeDisk.MatchString(to) {
			at = path
			return fs.SkipAll
		}
		return nil
	})
	return at, nil
}

// dropOwn removes the folder by its name in the open one around it. Windows wants it closed for
// that. If a link took its place just now, only that link goes.
func dropOwn(all, in *os.Root, name string) error {
	in.Close()
	return dropTree(all, name)
}

// tempInUse reports whether trying again can help. Of a program that runs from there Windows says that
// access is denied.
func tempInUse(err error) bool {
	for _, x := range []error{windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, windows.ERROR_ACCESS_DENIED, windows.ERROR_DIR_NOT_EMPTY} {
		if errors.Is(err, x) {
			return true
		}
	}
	return false
}
