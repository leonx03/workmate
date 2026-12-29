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

// ways are the two of this package. What was locked in one never opens in the other.
var ways = map[string]struct {
	lock, open func([]byte) ([]byte, error)
}{
	"without a password": {LockWithoutPassword, OpenWithoutPassword},
	"with a password":    {with(LockWithPassword, word), with(OpenWithPassword, word)},
}

func with(do func([]byte, string) ([]byte, error), word string) func([]byte) ([]byte, error) {
	return func(b []byte) ([]byte, error) { return do(b, word) }
}

func TestASystemWithoutALock(t *testing.T) {
	if Can {
		t.Skip("this system has one")
	}
	for name, way := range ways {
		for _, do := range []func([]byte) ([]byte, error){way.lock, way.open} {
			if b, err := do([]byte(secret)); !errors.Is(err, ErrNone) || b != nil {
				t.Errorf("%s: %q, %v", name, b, err)
			}
		}
	}
}

func TestLock(t *testing.T) {
	if !Can {
		t.Skip("this system has no lock")
	}
	for name, way := range ways {
		one, err := way.lock([]byte(secret))
		if err != nil {
			t.Fatal(err)
		}
		two, _ := way.lock([]byte(secret))
		if bytes.Contains(one, []byte(secret)) || bytes.Contains(one, []byte(word)) || bytes.Equal(one, two) {
			t.Errorf("%s it shows something: %q", name, one)
		}
		if got, err := way.open(one); err != nil || string(got) != secret {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		for _, at := range []int{0, len(one) / 2, len(one) - 1} {
			bad := bytes.Clone(one)
			bad[at] ^= 1
			if got, err := way.open(bad); err == nil && string(got) != secret { // Windows leaves a few bytes of its own unwatched
				t.Errorf("%s, changed at %d it gives %q", name, at, got)
			}
		}
		for _, other := range [][]byte{nil, {}, []byte(secret)} {
			if got, err := way.open(other); !errors.Is(err, ErrOther) || got != nil {
				t.Errorf("%s, %q gives %q, %v", name, other, got, err)
			}
		}
		for _, half := range [][]byte{{password}, {password, 1, 2}, {9, 9}} {
			b, err := lock(half)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := way.open(b); err == nil || got != nil {
				t.Errorf("%s, %v gives %q", name, half, got)
			}
		}
	}
}

func TestAPassword(t *testing.T) {
	if !Can {
		t.Skip("this system has no lock")
	}
	if b, err := LockWithPassword([]byte(secret), ""); !errors.Is(err, ErrPassword) || b != nil {
		t.Errorf("an empty one locks: %q, %v", b, err)
	}
	locked, err := LockWithPassword([]byte(secret), word)
	if err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{"", "another password", word + " "} {
		if got, err := OpenWithPassword(locked, wrong); !errors.Is(err, ErrPassword) || got != nil {
			t.Errorf("%q opens it: %q, %v", wrong, got, err)
		}
	}
	if got, err := OpenWithoutPassword(locked); !errors.Is(err, ErrPassword) || got != nil {
		t.Errorf("without its password: %q, %v", got, err)
	}
	// What Windows opens for any program of this user is still closed.
	inside, err := open(locked)
	if err != nil || bytes.Contains(inside, []byte(secret)) {
		t.Errorf("the sign-in alone shows it: %q, %v", inside, err)
	}
	if got, err := OpenWithPassword(inside, word); !errors.Is(err, ErrOther) || got != nil {
		t.Errorf("without the lock of Windows: %q, %v", got, err)
	}

	// One without a password, that any program of this user can make, is not taken for it.
	bare, err := LockWithoutPassword([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	for _, typed := range []string{word, "another password", ""} {
		if got, err := OpenWithPassword(bare, typed); !errors.Is(err, ErrBare) || got != nil {
			t.Errorf("one without a password opens with %q: %q, %v", typed, got, err)
		}
	}
}
