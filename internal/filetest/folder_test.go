package filetest

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

const holdsFolder = "WORKMATE_TEST_HOLDS_FOLDER"

func TestMain(m *testing.M) {
	if in := os.Getenv(holdsFolder); in != "" { // a run that is at work, until it is broken off
		dir, _, err := fresh(in)
		if err != nil {
			panic(err)
		}
		os.WriteFile(filepath.Join(dir, "work"), []byte("x"), 0o600)
		os.Stdout.WriteString(dir + "\n")
		time.Sleep(time.Minute)
		return
	}
	os.Exit(m.Run())
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func made(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// leaves makes a folder that a run left behind so long ago.
func leaves(t *testing.T, in, name string, ago time.Duration) string {
	t.Helper()
	dir := filepath.Join(in, name)
	made(t, filepath.Join(dir, "TestX1", "001", "file"), "x")
	mark := filepath.Join(dir, markName)
	made(t, mark, markText)
	at := time.Now().Add(-ago)
	if err := os.Chtimes(mark, at, at); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestOnlyOldFoldersOfTheseTestsGo(t *testing.T) {
	in, old := t.TempDir(), 25*time.Hour
	gone := leaves(t, in, "wmtest-1", old)
	stay := map[string]string{
		"a young one":      leaves(t, in, "wmtest-2", 23*time.Hour),
		"one from later":   leaves(t, in, "wmtest-3", -old),
		"another name":     leaves(t, in, "t4", old),
		"without a mark":   filepath.Join(in, "wmtest-5"),
		"another text":     filepath.Join(in, "wmtest-6"),
		"the same length":  filepath.Join(in, "wmtest-7"),
		"a folder as mark": filepath.Join(in, "wmtest-8"),
		"a file":           filepath.Join(in, "wmtest-9"),
	}
	long := time.Now().Add(-old)
	made(t, filepath.Join(stay["without a mark"], "file"), "x")
	made(t, filepath.Join(stay["another text"], markName), "mine")
	made(t, filepath.Join(stay["the same length"], markName), string(make([]byte, len(markText))))
	made(t, filepath.Join(stay["a folder as mark"], markName, "file"), "x")
	made(t, stay["a file"], markText)
	for _, dir := range stay {
		if dir != stay["a young one"] && dir != stay["one from later"] {
			os.Chtimes(filepath.Join(dir, markName), long, long)
			os.Chtimes(dir, long, long)
		}
	}
	sweep(in, time.Now())
	if exists(gone) {
		t.Error("an old one is still there")
	}
	for what, dir := range stay {
		if !exists(dir) {
			t.Errorf("%s is gone", what)
		}
	}
	if !exists(filepath.Join(stay["a young one"], "TestX1", "001", "file")) {
		t.Error("a young one is empty")
	}
}

// link makes one to a folder: on Windows a junction, for which nobody needs a right.
func link(t *testing.T, to, at string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", at, to).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	} else if err := os.Symlink(to, at); err != nil {
		t.Fatal(err)
	}
}

func TestNoLinkIsFollowed(t *testing.T) {
	in, out := t.TempDir(), t.TempDir()
	// A whole leftover elsewhere, to which a link has the right name.
	elsewhere := leaves(t, out, "wmtest-1", 25*time.Hour)
	link(t, elsewhere, filepath.Join(in, "wmtest-1"))
	// A link in a leftover, and one deeper in it.
	kept := filepath.Join(out, "work")
	made(t, filepath.Join(kept, "file"), "x")
	dir := leaves(t, in, "wmtest-2", 25*time.Hour)
	link(t, kept, filepath.Join(dir, "link"))
	link(t, kept, filepath.Join(dir, "TestX1", "001", "link"))
	sweep(in, time.Now())
	if exists(dir) {
		t.Error("the one with links in it is still there")
	}
	for _, path := range []string{filepath.Join(elsewhere, markName), filepath.Join(elsewhere, "TestX1", "001", "file"), filepath.Join(kept, "file"), filepath.Join(in, "wmtest-1")} {
		if !exists(path) {
			t.Errorf("%s is gone", path)
		}
	}
}

// swapped puts a link to another folder in the place of one. It is false where the system refuses
// to move that one.
func swapped(t *testing.T, dir, away, to string) bool {
	t.Helper()
	if err := os.Rename(dir, away); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		return false
	}
	link(t, to, dir)
	return true
}

// In a folder for all, somebody can put a link in the place of a leftover at any moment. The names
// behind it are those in the leftover, so going by its path once more would remove them.
func TestALinkThatComesInItsPlaceIsNotFollowed(t *testing.T) {
	setup := func(t *testing.T) (dir, away, kept string) {
		in, out := t.TempDir(), t.TempDir()
		kept = filepath.Join(out, "home")
		made(t, filepath.Join(kept, "TestX1", "001", "file"), "x")
		made(t, filepath.Join(kept, markName), markText)
		return leaves(t, in, "wmtest-1", 25*time.Hour), filepath.Join(in, "away"), kept
	}
	check := func(t *testing.T, dir, kept string) {
		for _, path := range []string{dir, filepath.Join(kept, "TestX1", "001", "file"), filepath.Join(kept, markName)} {
			if !exists(path) {
				t.Errorf("%s is gone", path)
			}
		}
	}
	t.Run("before it is opened", func(t *testing.T) {
		dir, away, kept := setup(t)
		d, err := os.Lstat(dir)
		if err != nil {
			t.Fatal(err)
		}
		os.SameFile(d, d) // Windows only now looks which folder it is
		if !swapped(t, dir, away, kept) {
			t.Fatal("nothing has it open, and still it cannot move")
		}
		if root, err := openSame(dir, d); err == nil {
			root.Close()
			t.Error("it opens what is behind the link")
		}
		check(t, dir, kept)
	})
	t.Run("while it is emptied", func(t *testing.T) {
		dir, away, kept := setup(t)
		x := take(dir, time.Now())
		if x == nil {
			t.Fatal("it does not take a leftover")
		}
		if !swapped(t, dir, away, kept) {
			x.clear()
			t.Skip("this system does not let it move while it is open")
		}
		x.clear()
		check(t, dir, kept)
		if exists(filepath.Join(away, "TestX1")) {
			t.Error("the leftover itself is not emptied")
		}
	})
}

func TestAFolderOfOthersStays(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("each person has a folder for temporary files there")
	}
	in := t.TempDir()
	for _, mode := range []os.FileMode{0o777, 0o720, 0o702} {
		dir := leaves(t, in, "wmtest-1", 25*time.Hour)
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if sweep(in, time.Now()); !exists(filepath.Join(dir, "TestX1", "001", "file")) {
			t.Errorf("one with mode %o is emptied", mode)
		}
		os.Chmod(dir, 0o700)
	}
	if sweep(in, time.Now()); exists(filepath.Join(in, "wmtest-1")) {
		t.Error("it stays when only this user may write in it")
	}
	if os.Geteuid() == 0 {
		t.Skip("all is of this user")
	}
	if d, err := os.Lstat("/"); err != nil || own(d) {
		t.Errorf("a folder of the system counts as of this user: %v", err)
	}
}

// Git makes its objects so that they can only be read.
func TestWhatCanOnlyBeReadGoesToo(t *testing.T) {
	in := t.TempDir()
	dir := leaves(t, in, "wmtest-1", 25*time.Hour)
	if err := os.Chmod(filepath.Join(dir, "TestX1", "001", "file"), 0o400); err != nil {
		t.Fatal(err)
	}
	if sweep(in, time.Now()); exists(dir) {
		t.Error("it is still there")
	}
}

func TestAFolderInUseStaysUntilItsRunIsBrokenOff(t *testing.T) {
	in := t.TempDir()
	c := exec.Command(thisProgram())
	c.Env = append(os.Environ(), holdsFolder+"="+in)
	said, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Process.Kill()
	s := bufio.NewScanner(said)
	if !s.Scan() {
		t.Fatal("it made no folder")
	}
	dir, later := s.Text(), time.Now().Add(48*time.Hour)
	sweep(in, later)
	if !exists(filepath.Join(dir, "work")) {
		t.Fatal("the folder of a run that is at work was emptied")
	}
	c.Process.Kill()
	c.Wait()
	sweep(in, time.Now())
	if !exists(filepath.Join(dir, "work")) {
		t.Error("it went on the same day")
	}
	sweep(in, later)
	if exists(dir) {
		t.Error("it stays after its run was broken off")
	}
}

// In the tests of the app a folder can hold another one, with a repository deep in it. With names
// that were 6 longer, git on Windows could no longer read its files: "Filename too long".
func TestItsNameIsShort(t *testing.T) {
	dir, release, err := fresh(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if name := filepath.Base(dir); len(name) > 11 {
		t.Errorf("%s has %d characters, and may have 11", name, len(name))
	}
}

func TestManyRunsSweepAtOnce(t *testing.T) {
	in := t.TempDir()
	var old []string
	for _, name := range []string{"1", "2", "3", "4", "5", "6", "7", "8"} {
		old = append(old, leaves(t, in, folderName+name, 25*time.Hour))
	}
	mine, release, err := fresh(in)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { sweep(in, time.Now()) })
	}
	wg.Wait()
	sweep(in, time.Now()) // what two held at the same moment goes the next time
	for _, dir := range old {
		if exists(dir) {
			t.Errorf("%s is still there", dir)
		}
	}
	if !exists(filepath.Join(mine, markName)) {
		t.Error("a new one is gone")
	}
	release()
	if err := remove(mine); err != nil || exists(mine) {
		t.Errorf("its own run cannot take it away: %v", err)
	}
}

// What cannot go is left with its mark, for the next run, and no test hears of it.
func TestWhatCannotGoFailsNothing(t *testing.T) {
	in := t.TempDir()
	dir := leaves(t, in, "wmtest-1", 25*time.Hour)
	sub := filepath.Join(dir, "TestX1", "001")
	f, err := os.Open(filepath.Join(sub, "file"))
	if err != nil {
		t.Fatal(err)
	}
	os.Chmod(sub, 0o500)
	defer os.Chmod(sub, 0o700)
	defer f.Close()
	for _, name := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(name, in)
	}
	if code := Own(func() int { return 0 }); code != 0 {
		t.Errorf("exit code %d", code)
	}
	if !exists(filepath.Join(sub, "file")) {
		t.Skip("this user may remove it anyway")
	}
	if !exists(filepath.Join(dir, markName)) {
		t.Error("the next run does not know it any more")
	}
	f.Close()
	os.Chmod(sub, 0o700)
	sweep(in, time.Now())
	if exists(dir) {
		t.Error("the next run does not take it away")
	}
	sweep(filepath.Join(in, "nothing"), time.Now())
}

// thisProgram is its full path. os.Args[0] is only what somebody typed.
func thisProgram() string {
	path, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return path
}
