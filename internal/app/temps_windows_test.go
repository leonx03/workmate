package app

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// tryLink makes a junction, which each user can.
func tryLink(t *testing.T, to, at string) error {
	if err := os.Mkdir(at, 0o700); err != nil {
		return err
	}
	return becomes(t, at, to)
}

func linkAt(t *testing.T, to, at string) { t.Helper(); ok(t, tryLink(t, to, at)) }

// Only this user, the system and the administrators are in the list of who may do what. So another
// ordinary user may do nothing, and the folder does not take in what is around it.
func TestTheRightsOfATemporaryFolder(t *testing.T) {
	x := newTemps(t)
	x.has(tempA)
	me, err := tempUser()
	ok(t, err)
	for what, at := range map[string]string{"the folder": x.at(tempA), "the one around it": filepath.Dir(x.at(tempA)), "a file in it": x.at(tempA, "a.txt")} {
		sd, err := windows.GetNamedSecurityInfo(at, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
		ok(t, err)
		text := sd.String()
		var who []string
		for _, x := range strings.Split(text, "(")[1:] {
			if x = strings.TrimSuffix(x, ")"); !strings.HasPrefix(x, "A;") || !strings.Contains(x, ";FA;;;") {
				t.Errorf("%s: %s", what, x)
			}
			who = append(who, strings.Replace(x[strings.LastIndex(x, ";")+1:], "LA", me, 1)) // that is how it writes the first user of a computer
		}
		if want := []string{me, "SY", "BA"}; !slices.Equal(who, want) {
			t.Errorf("%s is for %q, and has to be for %q", what, who, want)
		}
		if what != "a file in it" && !strings.Contains(text, "D:P") {
			t.Errorf("%s takes rights from around it: %s", what, text)
		}
	}
}

// An old kind of disk cannot remove a file that is read-only without taking that mark off. Then the
// file stays as it is, and the rest goes.
func TestAReadOnlyFileOnAnOldDisk(t *testing.T) {
	was := removeNow
	t.Cleanup(func() { removeNow = was })
	removeNow = func(windows.Handle) error { return windows.STATUS_NOT_SUPPORTED }
	x := newTemps(t)
	x.has(tempA)
	file := x.at(tempA, "deep", "er", "b.txt")
	ok(t, os.Chmod(file, 0o400))
	check := sameAfter(t, "the file", file)
	if err := x.clear(tempA, looked); err == nil || !strings.Contains(err.Error(), file) || !x.listed(tempA) {
		t.Errorf("it says %v", err)
	}
	check()
	if there(x.at(tempA, "a.txt")) {
		t.Error("the rest is still there")
	}
	ok(t, os.Chmod(file, 0o600))
	ok(t, x.clear(tempA, looked))
}

// A file that lets nobody in goes too: the folder around it gives that right.
func TestAFileThatLetsNobodyIn(t *testing.T) {
	x := newTemps(t)
	x.has(tempA)
	sd, err := windows.SecurityDescriptorFromString("D:P")
	ok(t, err)
	none, _, err := sd.DACL()
	ok(t, err)
	ok(t, windows.SetNamedSecurityInfo(x.at(tempA, "a.txt"), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, none, nil))
	ok(t, x.clear(tempA, looked))
}

// A folder that is open cannot move, but a program can still empty it and make a link of it.
func TestAFolderBecomesALinkWhileItClears(t *testing.T) {
	x := newTemps(t)
	x.has(tempA)
	other, outside := victim(t)
	at, became := x.at(tempA, "deep", "er"), false
	x.step = func(what, path string) {
		if what == "remove" && path == filepath.Join(at, "b.txt") {
			ok(t, os.Remove(path))
			ok(t, becomes(t, at, filepath.Join(other, "deep", "er"))) // there is a b.txt in that one too
			became = true
		}
	}
	err := x.clear(tempA, looked)
	outside()
	if !became {
		t.Error("the test proves nothing")
	}
	x.step = nil
	if err != nil {
		err = x.clear(tempA, looked)
	}
	if outside(); err != nil || there(x.at(tempA)) {
		t.Errorf("it says %v", err)
	}
}

// A program tries to move a thing out when it is open already to be removed, so after the last look. It
// cannot. If it could, the thing would go at its new place.
func TestWhatGoesCannotMoveOut(t *testing.T) {
	was := removeNow
	t.Cleanup(func() { removeNow = was })
	x := newTemps(t)
	dir := x.has(tempA)
	folder(t, dir, "empty")
	last, tried := "", map[string]bool{}
	x.step = func(what, path string) { last = path }
	removeNow = func(h windows.Handle) error {
		out := filepath.Join(newTemp(t), "out")
		st, err := os.Lstat(last)
		ok(t, err)
		if os.Rename(last, out) == nil {
			t.Errorf("%s moved out while it was removed", last)
		}
		tried[st.Mode().Type().String()] = true
		err = was(h)
		if there(last) {
			t.Errorf("%s is still there", last)
		}
		return err
	}
	ok(t, x.clear(tempA, looked))
	if len(tried) != 2 || there(dir) {
		t.Errorf("the test proves nothing: %v", tried)
	}
}

// What a program has open stays, and the rest goes. Once it is closed, all goes.
func TestATemporaryFolderInUse(t *testing.T) {
	opens := func(access, share uint32) func(t *testing.T, x *tempTest) func() {
		return func(t *testing.T, x *tempTest) func() {
			h, err := windows.CreateFile(windows.StringToUTF16Ptr(x.at(tempA, "deep", "er", "b.txt")), access, share, nil, windows.OPEN_EXISTING, 0, 0)
			ok(t, err)
			return func() { windows.CloseHandle(h) }
		}
	}
	for what, uses := range map[string]func(t *testing.T, x *tempTest) func(){
		"a file for it alone":      opens(windows.GENERIC_READ, 0),
		"a file that others read":  opens(windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE),
		"a file that can move out": opens(windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE),
		"a program works there": func(t *testing.T, x *tempTest) func() {
			c := exec.Command("cmd", "/c", "echo x& set /p x=")
			c.Dir = x.at(tempA, "deep", "er")
			in, err := c.StdinPipe()
			ok(t, err)
			out, err := c.StdoutPipe()
			ok(t, err)
			ok(t, c.Start())
			_, err = out.Read(make([]byte, 1))
			ok(t, err)
			return func() { in.Close(); c.Wait() }
		},
	} {
		t.Run(what, func(t *testing.T) {
			x := newTemps(t)
			x.has(tempA)
			done := uses(t, x)
			defer func() { done() }()
			for range 2 {
				if err := x.clear(tempA, looked); !errors.Is(err, errTempInUse) {
					t.Fatalf("it says %v", err)
				}
			}
			if !there(x.at(tempA, "deep", "er")) || there(x.at(tempA, "a.txt")) || !x.listed(tempA) {
				t.Errorf("there is %q, and in the list: %v", allIn(t, x.in), x.listed(tempA))
			}
			done()
			done = func() {}
			ok(t, x.clear(tempA, looked))
			if there(x.at(tempA)) || x.listed(tempA) {
				t.Error("it is still there")
			}
		})
	}
}

// Git Bash makes files with names that Windows keeps for itself, and paths get longer than 260.
func TestNamesThatWindowsDoesNotLike(t *testing.T) {
	x := newTemps(t)
	dir := x.has(tempA)
	long := dir
	for range 8 {
		long = filepath.Join(long, strings.Repeat("long", 12))
	}
	long = filepath.Join(folder(t, long), "read-only.txt")
	if len(long) < 400 {
		t.Fatal("the test proves nothing")
	}
	ok(t, os.WriteFile(long, []byte("x"), 0o400))
	for _, name := range []string{"nul", "con", "dot.", "space "} {
		for _, in := range []string{dir, filepath.Join(dir, "deep")} {
			ok(t, os.WriteFile(`\\?\`+filepath.Join(in, "x")[:len(in)+1]+name, []byte("x"), 0o400))
		}
	}
	ok(t, x.clear(tempA, looked))
	if there(dir) {
		t.Errorf("there is still %q", allIn(t, dir))
	}
}

// A disk that has its place in a folder shows as a link to the whole of it. This one is made up.
func TestADiskInATemporaryFolder(t *testing.T) {
	x := newTemps(t)
	at := x.at(tempA, "deep", "disk")
	x.has(tempA)
	ok(t, os.Mkdir(at, 0o700))
	ok(t, becomes(t, at, `Volume{00000000-1111-2222-3333-444444444444}\`))
	if err := x.clear(tempA, looked); !errors.Is(err, errTempMount) || !strings.Contains(err.Error(), at) {
		t.Errorf("it says %v", err)
	}
	if !there(at) || !there(x.at(tempA, "a.txt")) || !x.listed(tempA) || len(x.said) != 1 || !strings.Contains(x.said[0], errTempMount.Error()) {
		t.Errorf("there is %q, and the log has %q", allIn(t, x.in), x.said)
	}
	ok(t, os.Remove(at))
	ok(t, x.clear(tempA, looked))
}

// A path on the network is never opened, also if the list has it.
func TestNoTemporaryFolderOnTheNetwork(t *testing.T) {
	x := newTemps(t)
	share := `\\localhost\` + strings.Replace(x.in, ":", "$", 1)
	x.temp = func() string { return share }
	if dir, err := x.make(tempA); !errors.Is(err, errTempAway) || dir != "" {
		t.Errorf("made %q, %v", dir, err)
	}
	x.temp = func() string { return x.in }
	x.has(tempA)
	check := sameAfter(t, "the folder", x.at(tempA))
	x.lists(map[string]tempsOf{tempA: {In: []string{share}}})
	if err := x.clear(tempA, looked); !errors.Is(err, errTempList) {
		t.Errorf("clearing: %v", err)
	}
	check()
}
