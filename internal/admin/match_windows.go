package admin

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// starts lays a program that was proved in a new folder in dir, where nothing else lies
// beside it, and holds it there while do runs: until then nobody can write it, move it
// or give its folder another name. The path that do gets has no link in it.
func starts(dir string, helper []byte, do func(file string) error) error {
	at := filepath.Join(dir, "admin-setup")
	if err := os.RemoveAll(at); err != nil { // of one that was cut off
		return fmt.Errorf("what an earlier setup left cannot be taken away: %w", err)
	}
	if err := os.Mkdir(at, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(at)
	file := filepath.Join(at, program)
	if err := os.WriteFile(file, helper, 0o700); err != nil {
		return err
	}
	f, path, err := hold(file)
	if err != nil {
		return err
	}
	defer f.Close()
	if b, err := io.ReadAll(io.LimitReader(f, int64(len(helper))+1)); err != nil {
		return err
	} else if !bytes.Equal(b, helper) {
		return ErrNoMatch
	}
	return do(path)
}

// hold opens a file so that others can only read and start it, and says where it really is.
func hold(file string) (*os.File, string, error) {
	name, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return nil, "", err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, "", fmt.Errorf("the helper cannot be held: %w", err)
	}
	f := os.NewFile(uintptr(h), file)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err == nil && int(n) >= len(buf) {
		err = errors.New("its path is too long")
	}
	if err != nil {
		f.Close()
		return nil, "", fmt.Errorf("Windows does not say where the helper is: %w", err)
	}
	path := windows.UTF16ToString(buf[:n])
	if far, ok := strings.CutPrefix(path, `\\?\UNC\`); ok {
		path = `\\` + far
	}
	return f, strings.TrimPrefix(path, `\\?\`), nil
}
