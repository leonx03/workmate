package app

import (
	"errors"
	"io/fs"
	"maps"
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
		"in it":             func(x *tempTest) string { return x.at(tempA, "deep", "er") },
		"on itself":         func(x *tempTest) string { return x.at(tempA) },
		"on the one around": func(x *tempTest) string { return filepath.Dir(x.at(tempA)) },
	} {
		for how, on := range map[string]func() (string, error){
			"another mount":  func() (string, error) { return "another", nil },
			"nobody can say": func() (string, error) { return "", errTempDark },
		} {
			t.Run(what+" "+how, func(t *testing.T) {
				x := newTemps(t)
				x.has(tempA)
				noWrites(t, place(x))
				of, err := os.Stat(place(x))
				ok(t, err)
				check := sameAfter(t, "what is mounted", place(x))
				mountOn = func(f *os.File) (string, error) {
					if st, err := f.Stat(); err != nil || os.SameFile(st, of) {
						return on()
					}
					return was(f)
				}
				_, want := on()
				if want == nil {
					want = errTempMount
				}
				if what != "in it" {
					if dir, err := x.make(tempA); !errors.Is(err, want) || dir != "" {
						t.Errorf("made %q, %v", dir, err)
					}
					check()
				}
				err = x.clear(tempA, looked)
				mountOn = was
				if !errors.Is(err, want) || len(x.said) != 1 || !strings.Contains(x.said[0], want.Error()) || !x.listed(tempA) {
					t.Errorf("it says %v, and the log %q", err, x.said)
				}
				check()
				ok(t, os.Chmod(place(x), 0o700))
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
			for _, place := range []string{"deep/er", "", ".."} {
				t.Run(what+" "+when+" at "+place, func(t *testing.T) {
					x := newTemps(t)
					x.has(tempA)
					other, _ := victim(t)
					from := map[string]string{"deep/er": other, "": filepath.Join(other, tempsName(), tempA), "..": filepath.Join(other, tempsName())}[place]
					noWrites(t, from)
					outside := sameAfter(t, "the folder outside", other)
					at, mounted := x.at(tempA, filepath.FromSlash(place)), func() {}
					now := func() {
						ok(t, mount(from, at))
						t.Cleanup(func() { syscall.Unmount(at, syscall.MNT_DETACH) })
						if what == "another disk" {
							write(t, "keep", at, "keep.txt")
							ok(t, os.Chmod(at, 0o555))
						}
						mounted = sameAfter(t, "what is mounted", at)
					}
					all := func() {}
					if when == "before" {
						now()
						all = sameAfter(t, "the temporary folder", x.in)
					}
					x.step = func(what, path string) {
						if when == "right before it opens" && what == "open" && path == at {
							now()
						}
					}
					if place != "deep/er" && when != "during the look" {
						if dir, err := x.make(tempA); !errors.Is(err, errTempMount) || dir != "" {
							t.Errorf("made %q, %v", dir, err)
						}
						mounted()
						outside()
						if when != "before" { // and now the same for clearing
							ok(t, syscall.Unmount(at, 0))
						}
					}
					err := x.clear(tempA, func(string) error {
						if when == "during the look" {
							now()
						}
						return nil
					})
					// What covers the folder of the session during the look does not change which one that
					// is. So that one goes, and nothing of what is mounted.
					want := errTempMount
					if when == "during the look" && place == "" {
						want = errTempInUse
					} else if when == "during the look" && place == ".." {
						want = nil
					}
					if !errors.Is(err, want) || x.listed(tempA) != (want != nil) {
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

// If nobody can say where an open folder is, nothing of it changes, from the start or from some moment on.
func TestASystemThatDoesNotSayWhereAFolderIs(t *testing.T) {
	was, none := procSelf, t.TempDir()
	t.Cleanup(func() { procSelf = was })
	n := newTemps(t).tree()
	for k := range n + 1 {
		x := newTemps(t)
		x.tree()
		i, check := 0, func() {}
		stops := func() {
			if i == k {
				procSelf = none
				check = sameAfter(t, "the temporary folder", x.in)
			}
			i++
		}
		stops()
		x.step = func(string, string) { stops() }
		err := x.clear(tempA, looked)
		procSelf = was
		check()
		if !errors.Is(err, errTempDark) || !x.listed(tempA) {
			t.Fatalf("moment %d: it says %v", k, err)
		}
		x.step = nil
		ok(t, x.clear(tempA, looked))
	}
}

// The system writes " (deleted)" behind the name of a folder that is gone. One can also be called so.
func TestAFolderThatIsCalledDeleted(t *testing.T) {
	x := newTemps(t)
	x.in = folder(t, x.in, "temp (deleted)")
	dir := x.has(tempA)
	write(t, "x", folder(t, dir, "deep (deleted)", "er (deleted)"), "b.txt")
	ok(t, x.clear(tempA, looked))
	if there(dir) {
		t.Error("it is still there")
	}

	// One that is gone is not the other one that has that name.
	at := folder(t, newTemp(t), "x")
	gone, err := openBase(at)
	ok(t, err)
	defer gone.Close()
	ok(t, os.Remove(at))
	folder(t, at+" (deleted)")
	if at, err := placeOf(gone); err == nil {
		t.Errorf("it is at %s", at)
	}
	if err := isStill(gone); !errors.Is(err, errTempInUse) {
		t.Errorf("it says %v", err)
	}
}

// inRoot gives all that is in a folder with its rights, also where a path is too long for the system.
func inRoot(t *testing.T, dir string) map[string]string {
	t.Helper()
	root, err := os.OpenRoot(dir)
	ok(t, err)
	defer root.Close()
	out := map[string]string{}
	ok(t, fs.WalkDir(root.FS(), ".", func(at string, x fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := x.Info()
		if err == nil {
			out[at] = st.Mode().String() + " " + st.ModTime().String()
		}
		return err
	}))
	return out
}

// The system does not say where a folder is if its path is over 4096 bytes. Also then nothing goes of
// what moves out, at each level and at each moment.
func TestALongPathThatMovesOutWhileItClears(t *testing.T) {
	part := strings.Repeat("long", 50)
	long := strings.Repeat(part+"/", 23) + part
	makes := func() *tempTest {
		x := newTemps(t)
		root, err := os.OpenRoot(x.has(tempA))
		ok(t, err)
		defer root.Close()
		ok(t, root.MkdirAll(long+"/shut", 0o700))
		ok(t, root.WriteFile(long+"/1.txt", nil, 0o600))
		ok(t, root.WriteFile(long+"/2.txt", nil, 0o600))
		ok(t, root.Chmod(long+"/shut", 0o500))
		return x
	}
	n, tooLong := 0, 0
	x := makes()
	x.step = func(what, path string) {
		if n++; len(path) > 4096 {
			tooLong++
		}
	}
	ok(t, x.clear(tempA, looked))
	if there(x.at(tempA)) || tooLong < 10 {
		t.Fatalf("it is still there, or the test proves nothing: %d", tooLong)
	}
	for _, level := range []string{"../..", "..", ".", part, long[:201*21-1], long} {
		moved := 0
		for k := range n {
			x := makes()
			at, out := x.at(tempA, level), newTemp(t)
			i, was := 0, map[string]string(nil)
			x.step = func(what, path string) {
				if i++; i != k+1 {
					return
				}
				err := error(nil)
				if len(at) < 4096 {
					err = os.Rename(at, filepath.Join(out, "out"))
				} else { // that has to be done in parts
					err = moveLong(filepath.Join(x.at(tempA), part), strings.TrimPrefix(level, part+"/"), filepath.Join(out, "out"))
				}
				if err == nil {
					moved++
					was = inRoot(t, out)
				}
			}
			err := x.clear(tempA, looked)
			if was != nil && !maps.Equal(was, inRoot(t, out)) {
				t.Fatalf("%d of the way, moment %d: what moved out changed, and it says %v", len(level), k, err)
			} else if was != nil && err != nil && !errors.Is(err, errTempInUse) {
				t.Errorf("%d of the way, moment %d: it says %v", len(level), k, err)
			}
		}
		if moved < 5 {
			t.Errorf("%d of the way: the test proves nothing", len(level))
		}
	}
}

// moveLong moves what is deep in a folder, by opening the one around it part by part.
func moveLong(in, deep, to string) error {
	fd, err := syscall.Open(in, syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	parts := strings.Split(deep, "/")
	for _, part := range parts[:len(parts)-1] {
		next, err := syscall.Openat(fd, part, syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
		syscall.Close(fd)
		if err != nil {
			return err
		}
		fd = next
	}
	defer syscall.Close(fd)
	return syscall.Renameat(fd, parts[len(parts)-1], -100, to) // from where the program is, but this path is whole
}
