//go:build !windows

package seal

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/crypto/chacha20poly1305"
)

// Can says whether the sign-in of the user locks here. A vault needs that. Here is less, and
// does not make it true.
const Can = false

func lock([]byte) ([]byte, error) { return nil, ErrNone }
func open([]byte) ([]byte, error) { return nil, ErrNone }

// Here locks the keys of private threads. This system has no sign-in to do that with, so it is
// a random key in a file that only this user can read. That keeps out other users, and who has
// a copy of the rest without this file. It does not keep out an administrator, a program of the
// same user, or who has a copy with this file in it.
type Here struct{ key []byte }

// first is the first byte of what it locks.
const first = 1

// OpenHere reads the file. It gives ErrNoFile if there is none, and makes nothing.
func OpenHere(file string) (*Here, error) {
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoFile
	} else if err != nil {
		return nil, unnamed(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, unnamed(err)
	}
	if own, ok := st.Sys().(*syscall.Stat_t); !ok || !st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0 || int(own.Uid) != os.Geteuid() {
		return nil, ErrShown
	}
	key := make([]byte, chacha20poly1305.KeySize+1)
	n, err := io.ReadFull(f, key)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		clear(key)
		return nil, unnamed(err)
	} else if n != chacha20poly1305.KeySize {
		clear(key)
		return nil, ErrOther
	}
	return &Here{key[:n]}, nil
}

// link gives a file one more name, and refuses a name that is there. A test puts a disk without
// links in its place.
var link = os.Link

// NewHere makes the file, and never over one that is there: then it gives ErrOther, also if
// somebody else made that one at the same moment. It is whole from the moment that it is there. Only
// on a disk without links can a crash leave a part of it. The caller syncs its folder before
// anything counts on it.
func NewHere(file string) (*Here, error) {
	h, temp, err := fresh(filepath.Dir(file))
	if err != nil {
		return nil, err
	}
	defer os.Remove(temp)
	if err = link(temp, file); err != nil && !errors.Is(err, os.ErrExist) {
		err = put(file, h.key)
	}
	if err == nil {
		return h, nil
	}
	h.Forget()
	if errors.Is(err, os.ErrExist) {
		return nil, ErrOther
	}
	return nil, unnamed(err)
}

// RenewHere puts a new file in the place of a damaged one, in one step. What the old one locked
// never opens again. So the caller knows that nobody needs that, and that nobody else is at it.
func RenewHere(file string) (*Here, error) {
	h, temp, err := fresh(filepath.Dir(file))
	if err != nil {
		return nil, err
	}
	if err := os.Rename(temp, file); err != nil {
		os.Remove(temp)
		h.Forget()
		return nil, unnamed(err)
	}
	return h, nil
}

// fresh makes a file with a new key under a name that nobody looks for.
func fresh(dir string) (h *Here, temp string, err error) {
	f, err := os.CreateTemp(dir, ".new-*") // for this user only
	if err != nil {
		return nil, "", unnamed(err)
	}
	key := make([]byte, chacha20poly1305.KeySize)
	defer clear(key)
	rand.Read(key)
	if err = write(f, key); err == nil {
		h, err = OpenHere(f.Name()) // some disks show each file to everybody, whatever was asked
	}
	if err != nil {
		os.Remove(f.Name())
		return nil, "", unnamed(err)
	}
	return h, f.Name(), nil
}

// put makes the file under its own name, on a disk without links.
func put(file string, key []byte) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err = write(f, key); err != nil {
		os.Remove(file)
	}
	return err
}

// write syncs and closes too.
func write(f *os.File, key []byte) error {
	_, err := f.Write(key)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

// In gives no error if the file has this key now, and ErrOther if it has another one. Else it gives
// what OpenHere does.
func (h *Here) In(file string) error {
	now, err := OpenHere(file)
	if err != nil {
		return err
	}
	defer now.Forget()
	if !bytes.Equal(now.key, h.key) {
		return ErrOther
	}
	return nil
}

// Forget takes the key out of memory. After that this locks and opens nothing.
func (h *Here) Forget() {
	if h != nil {
		clear(h.key)
		h.key = nil
	}
}

// Lock gives what may be on disk.
func (h *Here) Lock(secret []byte) ([]byte, error) {
	seal, err := chacha20poly1305.NewX(h.key)
	if err != nil {
		return nil, err
	}
	out := append([]byte{first}, make([]byte, chacha20poly1305.NonceSizeX)...)
	rand.Read(out[1:])
	return seal.Seal(out, out[1:], secret, out[:1]), nil
}

// Open gives that back, or ErrOther.
func (h *Here) Open(locked []byte) ([]byte, error) {
	const head = 1 + chacha20poly1305.NonceSizeX
	if len(locked) < head || locked[0] != first {
		return nil, ErrOther
	}
	seal, err := chacha20poly1305.NewX(h.key)
	if err != nil {
		return nil, err
	}
	secret, err := seal.Open(nil, locked[1:head], locked[head:], locked[:1])
	if err != nil {
		return nil, ErrOther
	}
	return secret, nil
}

// unnamed leaves the names of folders out of an error.
func unnamed(err error) error {
	if p := (*os.PathError)(nil); errors.As(err, &p) {
		return p.Err
	}
	if l := (*os.LinkError)(nil); errors.As(err, &l) {
		return l.Err
	}
	return err
}
