// Package seal locks a small secret on this computer with the sign-in of its user, and if a
// person wants that, with a password as well. The sign-in alone keeps it from other users, from
// another computer and from a copy of the disk. It does not keep it from other programs of
// the same user: for those there is the password.
package seal

import (
	"crypto/rand"
	"errors"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

var (
	// ErrPassword is a password that does not open it. It can also be damaged.
	ErrPassword = errors.New("that is not the password")
	// ErrOther is something that was not locked here, by this user.
	ErrOther = errors.New("this was not locked on this computer by this user")
	// ErrNone is a system on which Workmate has no way to do this yet.
	ErrNone = errors.New("Workmate cannot lock a secret on this system yet")
)

// The first byte says whether there is a password.
const (
	plain    = 1
	password = 2
)

const salt = 16

// Lock gives what may be on disk. An empty password means that there is none.
func Lock(secret []byte, word string) ([]byte, error) {
	in := append([]byte{plain}, secret...)
	if word != "" {
		in = append([]byte{password}, make([]byte, salt+chacha20poly1305.NonceSizeX)...)
		rand.Read(in[1:]) // it never fails: Go ends the program instead
		lock, err := chacha20poly1305.NewX(stretch(word, in[1:1+salt]))
		if err != nil {
			return nil, err
		}
		in = lock.Seal(in, in[1+salt:], secret, nil)
	}
	defer clear(in)
	return lock(in)
}

// Open gives the secret back.
func Open(locked []byte, word string) ([]byte, error) {
	in, err := open(locked)
	if err != nil {
		return nil, err
	}
	defer clear(in)
	const head = 1 + salt + chacha20poly1305.NonceSizeX
	switch {
	case len(in) > 0 && in[0] == plain:
		return append([]byte{}, in[1:]...), nil
	case len(in) < head || in[0] != password:
		return nil, ErrOther
	}
	lock, err := chacha20poly1305.NewX(stretch(word, in[1:1+salt]))
	if err != nil {
		return nil, err
	}
	secret, err := lock.Open(nil, in[1+salt:head], in[head:], nil)
	if err != nil {
		return nil, ErrPassword
	}
	return secret, nil
}

// stretch makes each guess of a password take 64 MB and part of a second.
func stretch(word string, salt []byte) []byte {
	return argon2.IDKey([]byte(word), salt, 3, 64<<10, 4, chacha20poly1305.KeySize)
}
