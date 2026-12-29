package seal

import (
	"bytes"
	"errors"
	"testing"
)

const (
	secret = "made-up-secret-51be02"
	word   = "a made-up password"
)

func TestASystemWithoutALock(t *testing.T) {
	if Can {
		t.Skip("this system has one")
	}
	if b, err := Lock([]byte(secret), word); !errors.Is(err, ErrNone) || b != nil {
		t.Errorf("%q, %v", b, err)
	}
	if b, err := Open([]byte(secret), word); !errors.Is(err, ErrNone) || b != nil {
		t.Errorf("%q, %v", b, err)
	}
}

func TestLock(t *testing.T) {
	if !Can {
		t.Skip("this system has no lock")
	}
	for _, x := range []string{"", word} {
		one, err := Lock([]byte(secret), x)
		if err != nil {
			t.Fatal(err)
		}
		two, _ := Lock([]byte(secret), x)
		if bytes.Contains(one, []byte(secret)) || bytes.Contains(one, []byte(word)) || bytes.Equal(one, two) {
			t.Errorf("with password %q it shows something: %q", x, one)
		}
		if got, err := Open(one, x); err != nil || string(got) != secret {
			t.Errorf("with password %q: %q, %v", x, got, err)
		}
		for _, at := range []int{0, len(one) / 2, len(one) - 1} {
			bad := bytes.Clone(one)
			bad[at] ^= 1
			if got, err := Open(bad, x); err == nil && string(got) != secret { // Windows leaves a few bytes of its own unwatched
				t.Errorf("changed at %d it gives %q", at, got)
			}
		}
	}

	locked, err := Lock([]byte(secret), word)
	if err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{"", "another password", word + " "} {
		if got, err := Open(locked, wrong); !errors.Is(err, ErrPassword) || got != nil {
			t.Errorf("%q opens it: %q, %v", wrong, got, err)
		}
	}
	// What Windows opens for any program of this user is still closed.
	inside, err := open(locked)
	if err != nil || bytes.Contains(inside, []byte(secret)) {
		t.Errorf("the sign-in alone shows it: %q, %v", inside, err)
	}
	for _, other := range [][]byte{nil, {}, []byte(secret), inside} {
		if got, err := Open(other, word); !errors.Is(err, ErrOther) || got != nil {
			t.Errorf("%q gives %q, %v", other, got, err)
		}
	}
	for _, half := range [][]byte{{}, {password}, {password, 1, 2}, {9, 9}} {
		if b, err := lock(half); err == nil {
			if got, err := Open(b, word); err == nil {
				t.Errorf("%v gives %q", half, got)
			}
		}
	}
}
