package admin

import (
	"crypto/ed25519"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// asked is what would have been started as administrator.
type asked struct {
	file, text string
	args       []string
	beside     int // files in its folder
}

// stands takes the place of Windows, so that nobody is asked and nothing starts.
func stands(t *testing.T, mark string, during func(file string)) *[]asked {
	var all []asked
	Mark = mark
	elevates = func(file string, args ...string) error {
		b, err := os.ReadFile(file)
		list, _ := os.ReadDir(filepath.Dir(file))
		all = append(all, asked{file, string(b), args, len(list)})
		if during != nil {
			during(file)
		}
		return err
	}
	t.Cleanup(func() { Mark, elevates = "", elevated })
	return &all
}

func puts(t *testing.T, file, text string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestSetupStartsOnlyTheHelperOfThisApp(t *testing.T) {
	key := make(ed25519.PublicKey, ed25519.PublicKeySize)
	for name, c := range map[string]struct {
		mark, lies string
		want       error
	}{
		"its own": {MarkOf([]byte("helper 1")), "helper 1", nil},
		"another": {MarkOf([]byte("helper 1")), "helper 2", ErrNoMatch},
		"no mark": {"", "helper 1", ErrNoMark},
	} {
		t.Run(name, func(t *testing.T) {
			dir, app := t.TempDir(), t.TempDir()
			helper := filepath.Join(app, program)
			puts(t, helper, c.lies)
			puts(t, filepath.Join(app, "other.dll"), "x")
			all := stands(t, c.mark, func(string) { puts(t, helper, "changed meanwhile") })
			if err := Setup(helper, dir, `C:\app.exe`, key); !errors.Is(err, c.want) {
				t.Errorf("it ended with %v", err)
			}
			if left, _ := os.ReadDir(dir); len(left) > 0 {
				t.Errorf("it left %v", left)
			}
			if c.want != nil {
				if b, _ := os.ReadFile(helper); len(*all) > 0 || string(b) != c.lies {
					t.Errorf("it started %+v, and the file is %q", *all, b)
				}
				return
			}
			if len(*all) != 1 || (*all)[0].text != c.lies || (*all)[0].beside != 1 || (*all)[0].args[0] != "setup" {
				t.Errorf("it started %+v", *all)
			}
		})
	}
}

// What is started stays what was proved until Windows is done, and its path has no link.
func TestTheHelperIsHeld(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", dir, real).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := os.Mkdir(filepath.Join(real, "admin-setup"), 0o700); err != nil { // of one that was cut off
		t.Fatal(err)
	}
	puts(t, filepath.Join(real, "admin-setup", "left.dll"), "x")
	err = starts(dir, []byte("helper 1"), func(file string) error {
		if want := filepath.Join(real, "admin-setup", program); file != want {
			t.Errorf("it starts %s, want %s", file, want)
		}
		if list, _ := os.ReadDir(filepath.Dir(file)); len(list) != 1 {
			t.Errorf("beside it lies %v", list)
		}
		for what, err := range map[string]error{
			"written":               os.WriteFile(file, []byte("x"), 0o700),
			"deleted":               os.Remove(file),
			"renamed":               os.Rename(file, file+"2"),
			"replaced":              func() error { puts(t, filepath.Join(real, "y"), "y"); return os.Rename(filepath.Join(real, "y"), file) }(),
			"moved with its folder": os.Rename(filepath.Dir(file), filepath.Join(real, "elsewhere")),
		} {
			if err == nil {
				t.Errorf("it could be %s", what)
			}
		}
		b, err := os.ReadFile(file)
		if string(b) != "helper 1" {
			t.Errorf("it is %q", b)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(real, "admin-setup")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("its folder is left: %v", err)
	}
}

// A program that is held can still be started.
func TestAHeldProgramStarts(t *testing.T) {
	where, err := system("whoami.exe")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(where)
	if err != nil {
		t.Fatal(err)
	}
	if err := starts(t.TempDir(), b, func(file string) error { return exec.Command(file).Run() }); err != nil {
		t.Error(err)
	}
}

// An app of another version can still take away what was set up, with that itself.
func TestRemoveWithoutItsOwnHelper(t *testing.T) {
	dir := t.TempDir()
	helper, placed := filepath.Join(dir, "beside.exe"), filepath.Join(dir, "placed.exe")
	Mark = MarkOf([]byte("helper 1"))
	defer func() { Mark = "" }()
	puts(t, helper, "something else")
	if _, err := removes(helper, placed); !errors.Is(err, ErrNoMatch) {
		t.Errorf("without one: %v", err)
	}
	puts(t, placed, "helper 0")
	got := []string{}
	for _, lies := range []string{"something else", "helper 1"} {
		puts(t, helper, lies)
		b, err := removes(helper, placed)
		if err != nil {
			t.Error(err)
		}
		got = append(got, string(b))
	}
	if !slices.Equal(got, []string{"helper 0", "helper 1"}) {
		t.Errorf("it uses %q", got)
	}
}

// Windows reads some names in another way than they are on the disk. Then a path does not
// lead to the file that is held, and nothing starts.
func TestAPathThatWindowsReadsInAnotherWay(t *testing.T) {
	for _, name := range []string{"set.", "set ", "set. .", "set", "aux", "set~1"} {
		t.Run(name, func(t *testing.T) {
			top, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			long := `\\?\` + top + `\` + name
			if err := os.Mkdir(long, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(long) })
			other := filepath.Join(top, "set", "admin-setup") // where the short form leads
			if err := os.MkdirAll(other, 0o700); err != nil {
				t.Fatal(err)
			}
			puts(t, filepath.Join(other, program), "something else")
			ran := false
			err = starts(long, []byte("helper 1"), func(file string) error {
				ran = true
				if b, err := os.ReadFile(file); err != nil || string(b) != "helper 1" {
					t.Errorf("%s is %q: %v", file, b, err)
				}
				return nil
			})
			if ran != (err == nil) {
				t.Errorf("it ran: %v, and ended with %v", ran, err)
			}
			if odd := name[len(name)-1] == '.' || name[len(name)-1] == ' '; odd && ran || !odd && name != "aux" && !ran {
				t.Errorf("it ran: %v, and ended with %v", ran, err)
			}
			if _, err := os.Stat(long + `\admin-setup`); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("its folder is left: %v", err)
			}
		})
	}
}

// Only the file itself counts, also where the way there is written well.
func TestAPathToAnotherFile(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	one, two := filepath.Join(dir, "one.exe"), filepath.Join(dir, "two.exe")
	puts(t, one, "x")
	puts(t, two, "x")
	f, path, err := hold(one)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := leads(path, f); err != nil {
		t.Error(err)
	}
	for _, other := range []string{two, one + ".", one + " ", one + "::$DATA", filepath.Join(dir, "NUL"), dir + `\x\..\one.exe`, filepath.Join(dir, "none.exe")} {
		if leads(other, f) == nil {
			t.Errorf("%q counts as %s", other, one)
		}
	}
}
