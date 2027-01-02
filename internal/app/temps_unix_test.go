//go:build !windows

package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func tryLink(_ *testing.T, to, at string) error { return os.Symlink(to, at) }

func linkAt(t *testing.T, to, at string) { t.Helper(); ok(t, tryLink(t, to, at)) }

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
		noWrites(t, x.has(tempA)) // it keeps its rights too
		check := sameAfter(t, "the folder", x.at(tempA))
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

// A pipe in the place of a folder is no folder, and nobody waits for who writes in it.
func TestAPipeInsteadOfATemporaryFolder(t *testing.T) {
	for what, place := range map[string]func(x *tempTest) string{
		"of a person":       func(x *tempTest) string { return x.in },
		"the one around it": func(x *tempTest) string { return filepath.Dir(x.at(tempA)) },
		"the folder itself": func(x *tempTest) string { return x.at(tempA) },
	} {
		for how, try := range map[string]func(x *tempTest) error{
			"made":    func(x *tempTest) error { _, err := x.make(tempA); return err },
			"cleared": func(x *tempTest) error { return x.clear(tempA, looked) },
		} {
			for _, when := range []string{"from the start", "right before it opens"} {
				t.Run(what+" "+how+" "+when, func(t *testing.T) {
					x := newTemps(t)
					x.in = folder(t, x.in, "temp")
					x.has(tempA)
					at := place(x)
					swap := func() {
						ok(t, os.Rename(at, at+"-was"))
						ok(t, syscall.Mkfifo(at, 0o600))
					}
					if when == "from the start" {
						swap()
					} else if at == x.in {
						t.Skip("nothing looks at that one before it opens")
					}
					x.step = func(what, path string) {
						if what == "open" && path == at && when != "from the start" {
							swap()
						}
					}
					done := make(chan error, 1)
					go func() { done <- try(x) }()
					select {
					case err := <-done:
						if !errors.Is(err, errTempAway) {
							t.Errorf("it says %v", err)
						}
					case <-time.After(5 * time.Second):
						t.Error("it waits")
						if f, err := os.OpenFile(at, os.O_RDWR, 0); err == nil { // so that it ends
							<-done
							f.Close()
						}
					}
				})
			}
		}
	}
}
