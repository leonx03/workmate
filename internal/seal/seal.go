// Package seal locks a small secret on this computer with the sign-in of its user, and if a
// person wants that, with a password as well. The sign-in alone keeps it from other users, from
// another computer and from a copy of the disk. It does not keep it from other programs of
// the same user: for those there is the password.
//
// Such a program can also lock a secret of its own without a password, and put it in the place
// of the real one. So there are two ways with a name of their own, and what was locked in one
// never opens in the other. Which of the two is right follows from how this computer works now,
// and never only from what is written beside the secret: who can change that one can change both.
package seal

import (
	"crypto/rand"
	"errors"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

var (
	// ErrPassword is a password that does not open it, or none where one is needed. It can
	// also be damaged.
	ErrPassword = errors.New("that is not the password")
	// ErrBare is a secret without a password where one is needed. Somebody else can have put
	// it there.
	ErrBare = errors.New("this is not locked with a password, so it is not used; remove it, and add it again")
	// ErrOther is something that was not locked here, by this user.
	ErrOther = errors.New("this was not locked on this computer by this user")
	// ErrNone is a system on which Workmate has no way to do this yet.
	ErrNone = errors.New("Workmate cannot lock a secret on this system yet")
	// ErrNoFile and ErrShown are about the file of Here, on a system where that needs one.
	ErrNoFile = errors.New("the file that opens the keys is not there")
	ErrShown  = errors.New("the file that opens the keys is not for this user alone, so it is not used")
)

// The first byte says whether there is a password.
const (
	plain    = 1
	password = 2
)

const salt = 16

// LockWithoutPassword gives what may be on disk where no other program of this user is a danger.
func LockWithoutPassword(secret []byte) ([]byte, error) {
	in := append([]byte{plain}, secret...)
	defer clear(in)
	return lock(in)
}

// OpenWithoutPassword gives that back, and nothing that has a password.
func OpenWithoutPassword(locked []byte) ([]byte, error) {
	in, err := open(locked)
	if err != nil {
		return nil, err
	}
	defer clear(in)
	switch in[0] {
	case plain:
		return append([]byte{}, in[1:]...), nil
	case password:
		return nil, ErrPassword
	}
	return nil, ErrOther
}

// LockWithPassword gives what may be on disk everywhere. An empty password is refused.
func LockWithPassword(secret []byte, word string) ([]byte, error) {
	if word == "" {
		return nil, ErrPassword
	}
	in := append([]byte{password}, make([]byte, salt+chacha20poly1305.NonceSizeX)...)
	rand.Read(in[1:]) // it never fails: Go ends the program instead
	seal, err := chacha20poly1305.NewX(stretch(word, in[1:1+salt]))
	if err != nil {
		return nil, err
	}
	return lock(seal.Seal(in, in[1+salt:], secret, nil))
}

// OpenWithPassword gives that back, and nothing that has no password.
func OpenWithPassword(locked []byte, word string) ([]byte, error) {
	in, err := open(locked)
	if err != nil {
		return nil, err
	}
	defer clear(in)
	const head = 1 + salt + chacha20poly1305.NonceSizeX
	switch {
	case in[0] == plain:
		return nil, ErrBare
	case len(in) < head || in[0] != password:
		return nil, ErrOther
	case word == "":
		return nil, ErrPassword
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
