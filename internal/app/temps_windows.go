package app

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// tempUser is who has to own the temporary folders.
func tempUser() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}

// ownerOf gives the user that something is of. A test says that it is another one.
var ownerOf = func(f *os.File) (string, error) {
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return "", err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil { // a disk without rights has none
		return "", err
	}
	return owner.String(), nil
}

// tempsName is the folder that holds those of all sessions. Each user has a temporary folder of
// their own here.
func tempsName() string { return "workmate" }

// openIn opens or makes what has this name in an open folder, and never what a link leads to.
func openIn(outer *os.File, name string, access, share, how, options uint32, sd *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	path := filepath.Join(outer.Name(), name)
	text, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	what := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(outer.Fd()), ObjectName: text, Attributes: windows.OBJ_CASE_INSENSITIVE, SecurityDescriptor: sd}
	what.Length = uint32(unsafe.Sizeof(what))
	var h windows.Handle
	if access&windows.DELETE == 0 { // the folder around a file gives the right to remove it, but not to wait for it
		access, options = access|windows.SYNCHRONIZE, options|windows.FILE_SYNCHRONOUS_IO_NONALERT
	}
	err = windows.NtCreateFile(&h, access, &what, &windows.IO_STATUS_BLOCK{}, nil, windows.FILE_ATTRIBUTE_NORMAL, share, how,
		options|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT, 0, 0)
	runtime.KeepAlive(outer)
	if s, is := err.(windows.NTStatus); is && s == windows.STATUS_NOT_A_DIRECTORY {
		return nil, errTempAway
	} else if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: inWin32(err)}
	}
	return os.NewFile(uintptr(h), path), nil
}

func inWin32(err error) error {
	if s, is := err.(windows.NTStatus); is {
		return s.Errno()
	}
	return err
}

// makeOwn makes a folder that other users have no rights in. It has those rights from the start, and
// not those of the folder around it. The owner is named, because for an administrator Windows takes
// the group. SYSTEM and the administrators are in it, as in the ordinary temporary folder: they can
// take it anyway, and an installer that hands a file to a service fails without them.
func makeOwn(in *os.File, name string) error {
	me, err := tempUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + me + "D:P(A;OICI;FA;;;" + me + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	f, err := openIn(in, name, windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE, sd)
	if err != nil {
		return err
	}
	return f.Close()
}

// shutOwn has nothing to do here: what makeOwn makes has its rights, and what was there before is in
// a folder that Windows closes for others.
func shutOwn(...*os.File) error { return nil }

// isStill has nothing to look at: openBase and openFolder hold a folder in its place, and Windows moves
// none that has something open in it.
func isStill(...*os.File) error { return nil }

// openBase opens the temporary folder of a person. Also Go does not share the right to move it.
func openBase(path string) (*os.File, error) { return os.Open(path) }

// openFolder opens a folder in another one, and no link or file with its name. As long as it is open
// nobody can move it, remove it or give it another name: that is not shared. sure hears of it before
// it is used.
func openFolder(outer *os.File, name string, sure func(*os.File) error) (*os.File, error) {
	in, err := openIn(outer, name, windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE, nil)
	if err != nil {
		return nil, err
	}
	st, err := in.Stat()
	if err == nil && !st.IsDir() {
		err = errTempAway
	}
	if err == nil {
		err = sure(in)
	}
	if err != nil {
		in.Close()
		return nil, err
	}
	return in, nil
}

func nothingIn(in *os.File) (bool, error) {
	_, err := in.Readdirnames(1)
	if err == io.EOF {
		return true, nil
	}
	return false, err
}

func isGone(in *os.File, name string) bool {
	f, err := openIn(in, name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN, 0, nil)
	if err == nil {
		f.Close()
	}
	return errors.Is(err, fs.ErrNotExist)
}

// placeOf gives the path of the folder that is open, with no link, short name or made-up drive in it.
func placeOf(f *os.File) (string, error) {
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

// mountIn gives the place in a folder where another disk is mounted. Here that is a link, and dropOwn
// never goes into one. So this is only for a folder to stay with its disk, and what cannot be read
// does not matter.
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

// dropOwn removes what is in the open folder, and then that itself. Each folder on the way down is
// open until it is empty, so no program can move it out meanwhile. dropTree does not do that, and it
// takes the read-only mark off by name.
func dropOwn(all, in *os.File, name string, step tempStep) error {
	if err := empties(in, step); err != nil {
		return err
	}
	return dropEmptied(all, in, name, step)
}

// empties goes on after something that cannot go, and gives the first problem.
func empties(in *os.File, step tempStep) error {
	list, first := in.ReadDir(-1)
	for _, x := range list {
		err := error(nil)
		if x.IsDir() {
			err = emptiesOne(in, x.Name(), step)
		} else {
			step.at("remove", in, x.Name())
			err = removeAt(in, x.Name(), nil)
		}
		if first == nil && !errors.Is(err, fs.ErrNotExist) {
			first = err
		}
	}
	return first
}

func emptiesOne(outer *os.File, name string, step tempStep) error {
	step.at("open", outer, name)
	in, err := openFolder(outer, name, func(*os.File) error { return nil })
	if errors.Is(err, errTempAway) {
		return fmt.Errorf("%w: a program put something else at %s", errTempInUse, filepath.Join(outer.Name(), name))
	} else if err != nil {
		return err
	}
	defer in.Close()
	if err := empties(in, step); err != nil {
		return err
	}
	return dropEmptied(outer, in, name, step)
}

// dropEmptied removes a folder that is empty now. Windows wants it closed for that, so then another
// one can get its name. That one stays.
func dropEmptied(outer, in *os.File, name string, step tempStep) error {
	was, err := in.Stat()
	if err != nil {
		return err
	}
	in.Close()
	step.at("remove", outer, name)
	return removeAt(outer, name, was)
}

// removeAt removes a file, a link or an empty folder, and with was only if it is still that one. Of a
// file that is read-only the mark stays: the file can have another name outside, and the mark is of
// both. An old kind of disk cannot do that, and there such a file stays.
//
// As long as it is open here nobody can move it out: that is not shared. So it is still in that folder
// when it goes. What a program has open in a way that forbids this is in use, and stays.
func removeAt(outer *os.File, name string, was os.FileInfo) error {
	f, err := openIn(outer, name, windows.DELETE|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN, 0, nil)
	if err != nil {
		return err
	}
	defer f.Close()
	if was != nil {
		if is, err := f.Stat(); err != nil {
			return err
		} else if !os.SameFile(is, was) {
			return fmt.Errorf("%w: a program put something else at %s", errTempInUse, f.Name())
		}
	}
	err = removeNow(windows.Handle(f.Fd()))
	if err == windows.STATUS_INVALID_INFO_CLASS || err == windows.STATUS_INVALID_PARAMETER || err == windows.STATUS_NOT_SUPPORTED {
		yes := byte(1)
		err = windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo, &yes, 1)
	}
	if err != nil {
		return &os.PathError{Op: "remove", Path: f.Name(), Err: inWin32(err)}
	}
	return nil
}

// removeNow takes the name away at once, also if a program has it open that allows that. A test is a
// disk that cannot.
var removeNow = func(h windows.Handle) error {
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	return windows.NtSetInformationFile(h, &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)), windows.FileDispositionInformationEx)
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
