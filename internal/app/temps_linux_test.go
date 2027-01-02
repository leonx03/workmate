package app

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The list of mounts is looked at once, before anything goes. This is the other look, at each folder
// that opens: one that came after the list is not entered.
func TestAMountThatCameLater(t *testing.T) {
	was := mountOn
	t.Cleanup(func() { mountOn = was })
	for what, place := range map[string]func(x *tempTest) string{
		"in it":     func(x *tempTest) string { return x.at(tempA, "deep", "er") },
		"on itself": func(x *tempTest) string { return x.at(tempA) },
	} {
		for how, on := range map[string]func() (string, error){
			"another mount":  func() (string, error) { return "another", nil },
			"nobody can say": func() (string, error) { return "", errTempDark },
		} {
			t.Run(what+" "+how, func(t *testing.T) {
				x := newTemps(t)
				x.has(tempA)
				ok(t, os.Chmod(place(x), 0o500))
				of, err := os.Stat(place(x))
				ok(t, err)
				check := sameAfter(t, "what is mounted", place(x))
				mountOn = func(f *os.File) (string, error) {
					if st, err := f.Stat(); err != nil || os.SameFile(st, of) {
						return on()
					}
					return was(f)
				}
				if what == "on itself" { // its rights are changed before the look, so this is about the rest
					ok(t, os.Chmod(place(x), 0o700))
					check = sameAfter(t, "what is mounted", place(x))
				}
				err = x.clear(tempA, looked)
				mountOn = was
				_, want := on()
				if want == nil {
					want = errTempMount
				}
				if !errors.Is(err, want) || len(x.said) != 1 || !strings.Contains(x.said[0], want.Error()) || !x.listed(tempA) {
					t.Errorf("it says %v, and the log %q", err, x.said)
				}
				check()
				ok(t, x.clear(tempA, looked))
			})
		}
	}
}

// inMounts says to the program in which the next test does its work that it is that one.
const inMounts = "WORKMATE_TEST_IN_MOUNTS"

// The same with a real one. What is mounted is seen by that program alone, and goes with it. Most
// computers let each user do that for themselves. On one that is thrown away an administrator does it.
func TestARealMountInATemporaryFolder(t *testing.T) {
	if os.Getenv(inMounts) == "" {
		as := []string{"unshare", "-rm", "--propagation", "private"}
		if os.Getenv("WORKMATE_TEST_USER") != "" {
			as = []string{"sudo", "-n", "env", inMounts + "=1", "unshare", "-m", "--propagation", "private"}
		} else if exec.Command(as[0], append(as[1:], "mount", "-t", "tmpfs", "none", t.TempDir())...).Run() != nil {
			t.Skip("this user mounts nothing here")
		}
		c := exec.Command(as[0], append(as[1:], os.Args[0], "-test.run", "^"+t.Name()+"$", "-test.v")...)
		c.Env = append(os.Environ(), inMounts+"=1")
		out, err := c.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()) {
			t.Fatalf("%v: %s", err, out)
		}
		return
	}
	for what, mount := range map[string]func(from, at string) error{
		"another disk":             func(_, at string) error { return syscall.Mount("tmpfs", at, "tmpfs", 0, "") },
		"a folder of the same one": func(from, at string) error { return syscall.Mount(from, at, "", syscall.MS_BIND, "") },
	} {
		for _, when := range []string{"before", "during the look", "right before it opens"} {
			for _, place := range []string{"deep/er", ""} {
				t.Run(what+" "+when+" at "+place, func(t *testing.T) {
					x := newTemps(t)
					x.has(tempA)
					other, outside := victim(t)
					at, mounted := x.at(tempA, filepath.FromSlash(place)), func() {}
					if place == "" && when == "right before it opens" {
						t.Skip("that is before the list of mounts")
					}
					now := func() {
						ok(t, mount(other, at))
						t.Cleanup(func() { syscall.Unmount(at, syscall.MNT_DETACH) })
						if what == "another disk" {
							write(t, "keep", at, "keep.txt")
						}
						mounted = sameAfter(t, "what is mounted", at)
					}
					all := func() {}
					if when == "before" {
						now()
						all = sameAfter(t, "the folder", x.at(tempA))
					}
					x.step = func(what, path string) {
						if when == "right before it opens" && what == "open" && path == at {
							now()
						}
					}
					err := x.clear(tempA, func(string) error {
						if when == "during the look" {
							now()
						}
						return nil
					})
					want := errTempMount
					if place == "" && when != "before" {
						want = errTempInUse // another folder has its name now
					}
					if !errors.Is(err, want) || !x.listed(tempA) {
						t.Errorf("it says %v", err)
					}
					all()
					mounted()
					outside()
					x.step = nil
					ok(t, syscall.Unmount(at, 0))
					ok(t, x.clear(tempA, looked))
					outside()
				})
			}
		}
	}
}
