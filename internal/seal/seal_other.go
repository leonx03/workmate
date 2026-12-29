//go:build !windows

package seal

import (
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
	key, err := io.ReadAll(io.LimitReader(f, chacha20poly1305.KeySize+1))
	if err != nil {
		return nil, unnamed(err)
	} else if len(key) != chacha20poly1305.KeySize {
		return nil, ErrOther
	}
	return &Here{key}, nil
}

// NewHere makes the file, whole or not at all, and never over one that is there. The caller
// syncs its folder before anything counts on it.
func NewHere(file string) (*Here, error) {
	if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
		return nil, ErrOther
	}
	f, err := os.CreateTemp(filepath.Dir(file), ".new-*") // for this user only
	if err != nil {
		return nil, unnamed(err)
	}
	defer os.Remove(f.Name())
	key := make([]byte, chacha20poly1305.KeySize)
	rand.Read(key)
	_, err = f.Write(key)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		return nil, unnamed(err)
	}
	h, err := OpenHere(file) // some disks show each file to everybody, whatever was asked
	if err != nil {
		os.Remove(file)
	}
	return h, err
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
