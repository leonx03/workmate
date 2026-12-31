package app

import (
	"math/rand/v2"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// becomes makes a junction of an empty folder, or a plain folder of that again if to is empty.
// That is one step, so the folder is never gone in between, also if a program has it open.
func becomes(t *testing.T, at, to string) error {
	t.Helper()
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(at), windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var data struct {
		tag                          uint32
		size, _                      uint16
		nameAt, name, shownAt, shown uint16
		path                         [1024]uint16
	}
	data.tag = windows.IO_REPARSE_TAG_MOUNT_POINT
	code, length := uint32(windows.FSCTL_DELETE_REPARSE_POINT), uint32(8)
	if to != "" {
		name := syscall.StringToUTF16(`\??\` + to)
		copy(data.path[:], name)
		data.name = uint16(2 * (len(name) - 1))
		data.shownAt = data.name + 2 // it has none
		data.size = 8 + data.name + 4
		code, length = windows.FSCTL_SET_REPARSE_POINT, 8+uint32(data.size)
	}
	var n uint32
	return windows.DeviceIoControl(h, code, (*byte)(unsafe.Pointer(&data)), length, nil, 0, &n, nil)
}

// A file stays out of a folder that a link leads to, also if its own folder becomes that link
// right after the look.
func TestAFileComesInWhileItsFolderBecomesALink(t *testing.T) {
	in, other := realOf(t, t.TempDir()), realOf(t, t.TempDir())
	at := waysOf(in)["of the session"]
	folder(t, at)
	links := 0
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
		done, wait := make(chan error), time.Duration(rand.IntN(400))*time.Microsecond
		go func() { done <- keepAt(in, at, "x.txt", strings.NewReader("hello")) }()
		for began := time.Now(); time.Since(began) < wait; {
		}
		became := becomes(t, at, other) == nil // not if there is something in it by then
		<-done                                 // that it did not come in is fine: the folder can be a link before the look
		if list := allIn(t, other); len(list) > 0 {
			t.Fatalf("after %d links the other folder has %q", links, list)
		}
		if became {
			links++
			if err := becomes(t, at, ""); err != nil {
				t.Fatal(err)
			}
		}
		for _, x := range pathsLike(at, "*") {
			if err := os.Remove(x); err != nil {
				t.Fatal(err)
			}
		}
	}
	if links == 0 {
		t.Error("the test proves nothing")
	}
}
