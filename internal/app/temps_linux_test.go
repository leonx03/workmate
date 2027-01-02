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

// inMounts says to the program in which the next test does its work that it is that one.
const inMounts = "WORKMATE_TEST_IN_MOUNTS"

// The same with a real one. To mount takes an administrator, so this only runs on a computer that is
// thrown away. What is mounted is seen by that program alone, and goes with it.
func TestARealMountInATemporaryFolder(t *testing.T) {
	if os.Getenv(inMounts) == "" {
		if os.Getenv("WORKMATE_TEST_USER") == "" {
			t.Skip("it mounts as administrator, so it only runs with WORKMATE_TEST_USER")
		}
		out, err := exec.Command("sudo", "-n", "env", inMounts+"=1", "unshare", "-m", "--propagation", "private", os.Args[0], "-test.run", "^"+t.Name()+"$", "-test.v").CombinedOutput()
		if err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()) {
			t.Fatalf("%v: %s", err, out)
		}
		return
	}
	was := mounts
	t.Cleanup(func() { mounts = was })
	for what, mount := range map[string]func(from, at string) error{
		"another disk":             func(_, at string) error { return syscall.Mount("tmpfs", at, "tmpfs", 0, "") },
		"a folder of the same one": func(from, at string) error { return syscall.Mount(from, at, "", syscall.MS_BIND, "") },
	} {
		x := newTemps(t)
		x.has(tempA)
		other, outside := victim(t)
		at := x.at(tempA, "deep", "er")
		ok(t, mount(other, at))
		t.Cleanup(func() { syscall.Unmount(at, syscall.MNT_DETACH) })
		if what == "another disk" {
			write(t, "keep", at, "keep.txt")
		}
		check := sameAfter(t, "the folder", x.at(tempA))
		if err := x.clear(tempA, looked); !errors.Is(err, errTempMount) {
			t.Errorf("%s: %v", what, err)
		}
		check()
		if what == "another disk" { // one that came after the look at the list of them
			mounts = func() ([]string, error) { return nil, nil }
			if err := x.clear(tempA, looked); !errors.Is(err, errTempMount) || !there(filepath.Join(at, "keep.txt")) {
				t.Errorf("%s, later: %v", what, err)
			}
			mounts = was
		}
		outside()
		ok(t, syscall.Unmount(at, 0))
		ok(t, x.clear(tempA, looked))
	}
}
