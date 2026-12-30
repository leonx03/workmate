package admin

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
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
	if err := leads(path, f); err != nil {
		return err
	}
	return do(path)
}

// leads says whether a path, as Windows reads it from a program, leads to the file that is
// held and is written as Windows writes it. A folder can have a name that Windows only
// takes in its long form: it leaves out a dot at the end, for one. A space there it keeps in
// some places and not in others, so that is refused too.
func leads(path string, held *os.File) error {
	full, err := windows.FullPath(path)
	if err != nil {
		return err
	}
	is, err := held.Stat()
	if err != nil {
		return err
	}
	at, err := os.Stat(path)
	odd := strings.Contains(path[min(2, len(path)):], ":") || slices.ContainsFunc(strings.Split(path, `\`), func(part string) bool {
		return strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ")
	})
	if err != nil || odd || full != path || !os.SameFile(is, at) {
		return fmt.Errorf("the folder of the settings has a name that Windows reads in another way, so the helper was not started: %s", filepath.Dir(filepath.Dir(path)))
	}
	return nil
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
