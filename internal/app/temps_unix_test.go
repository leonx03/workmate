//go:build !windows

package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tryLink(_ *testing.T, to, at string) error { return os.Symlink(to, at) }

func linkAt(t *testing.T, to, at string) { t.Helper(); ok(t, tryLink(t, to, at)) }

func isSomebodyElse(t *testing.T) {
	was := tempUser
	t.Cleanup(func() { tempUser = was })
	tempUser = func() int { return was() + 1 }
}

// A folder that was there already and that others can come in, is closed for them.
func TestAnOpenTemporaryFolder(t *testing.T) {
	x := newTemps(t)
	x.has(tempA)
	for _, at := range []string{x.at(tempA), filepath.Dir(x.at(tempA))} {
		ok(t, os.Chmod(at, 0o777))
	}
	_, err := x.make(tempA)
	ok(t, err)
	for _, at := range []string{x.at(tempA), filepath.Dir(x.at(tempA))} {
		if st, err := os.Stat(at); err != nil || st.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v, %v", at, st.Mode(), err)
		}
	}
}

// With another disk in it, the whole folder stays.
func TestAMountInATemporaryFolder(t *testing.T) {
	was := mounts
	t.Cleanup(func() { mounts = was })
	for what, place := range map[string]func(x *tempTest) string{
		"in it":     func(x *tempTest) string { return x.at(tempA, "deep", "er") },
		"on itself": func(x *tempTest) string { return x.at(tempA) },
	} {
		x := newTemps(t)
		check := sameAfter(t, "the folder", x.has(tempA))
		mounts = func() ([]string, error) { return []string{"/", x.at(tempB), place(x)}, nil }
		if err := x.clear(tempA, looked); !errors.Is(err, errTempMount) {
			t.Errorf("%s: %v", what, err)
		}
		mounts = func() ([]string, error) { return nil, errors.New("not allowed") }
		if err := x.clear(tempA, looked); err == nil {
			t.Errorf("%s: nobody knows what is mounted, and it is cleared", what)
		}
		check()
		if len(x.said) != 2 || !strings.Contains(x.said[0], errTempMount.Error()) || !x.listed(tempA) {
			t.Errorf("%s: the log has %q", what, x.said)
		}
		mounts = func() ([]string, error) { return []string{"/", x.at(tempB), filepath.Dir(x.at(tempA))}, nil }
		ok(t, x.clear(tempA, looked)) // these are not in it
	}
}
