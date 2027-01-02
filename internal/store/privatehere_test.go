//go:build !windows

package store

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"

	"github.com/leonx03/workmate/internal/seal"
)

// damages are the ways in which the file that opens the keys is of no use to anybody.
var damages = map[string]func(file string) error{
	"empty":          func(file string) error { return os.Truncate(file, 0) },
	"cut":            func(file string) error { return os.Truncate(file, 31) },
	"open to others": func(file string) error { return os.Chmod(file, 0o644) },
}

func withoutLocks(t *testing.T) {
	was := lockFile
	t.Cleanup(func() { lockFile = was })
	lockFile = func(*os.File) error { return syscall.ENOTSUP }
}

// A damaged file is made anew once no thread needs it, and not before.
func TestADamagedFileIsMadeAnew(t *testing.T) {
	for what, damage := range damages {
		t.Run(what, func(t *testing.T) {
			dir, id := onePrivate(t)
			if err := damage(filepath.Join(dir, "keys", hereFile)); err != nil {
				t.Fatal(err)
			}
			was := onDisk(t, dir)
			p := openPrivate(t, dir)
			if _, _, err := p.Create(aboutOne); !errors.Is(err, seal.ErrOther) && !errors.Is(err, seal.ErrShown) {
				t.Errorf("with a thread that needs it: %v", err)
			}
			if !maps.Equal(onDisk(t, dir), was) {
				t.Error("something changed, and a thread needs it")
			}
			if err := p.Delete(id); err != nil {
				t.Fatal(err)
			}
			id = addPrivate(t, p)
			p.Close()
			if got := textsOf(t, openPrivate(t, dir), id); !slices.Equal(got, wantTexts(5)) {
				t.Errorf("after a start it has %q", got)
			}
		})
	}
}

// What is left of a deleted thread needs no key.
func TestARestNeedsNoFile(t *testing.T) {
	dir, id := onePrivate(t)
	os.Truncate(filepath.Join(dir, "keys", hereFile), 0)
	p := openPrivate(t, dir)
	failing(t, 2, true, syscall.EACCES, func() {
		if err := p.Delete(id); !errors.Is(err, ErrRest) {
			t.Errorf("there is no rest: %v", err)
		}
	})
	other := addPrivate(t, p)
	p.Close()
	p = openPrivate(t, dir)
	if got := textsOf(t, p, other); !slices.Equal(got, wantTexts(5)) || p.Sweep() != 0 {
		t.Errorf("it has %q", got)
	}
}

// A file that only cannot be read now can be a good one. It stays, and counts once it can be read.
func TestAFileThatCannotBeReadStays(t *testing.T) {
	dir, id := onePrivate(t)
	p := openPrivate(t, dir)
	if err := p.Delete(id); err != nil {
		t.Fatal(err)
	}
	p.Close()
	file := filepath.Join(dir, "keys", hereFile)
	was := onDisk(t, dir)
	os.Chmod(file, 0)
	if f, err := os.Open(file); err == nil {
		f.Close()
		t.Skip("this user reads everything")
	}
	p = openPrivate(t, dir)
	_, _, err := p.Create(aboutOne)
	if !errors.Is(err, syscall.EACCES) {
		t.Errorf("it gives %v", err)
	}
	quietError(t, err)
	os.Chmod(file, 0o600)
	if !maps.Equal(onDisk(t, dir), was) {
		t.Error("something changed")
	}
	addPrivate(t, p)
	if b, _ := os.ReadFile(file); string(b) != was["keys/"+hereFile] {
		t.Error("it is another file now")
	}
}

// Without locks another server can be at the same file, so a damaged one stays as it is.
func TestADamagedFileStaysWithoutLocks(t *testing.T) {
	withoutLocks(t)
	for what, damage := range damages {
		dir := t.TempDir()
		p := openPrivate(t, dir)
		if err := p.Delete(addPrivate(t, p)); err != nil {
			t.Fatal(err)
		}
		p.Close()
		if err := damage(filepath.Join(dir, "keys", hereFile)); err != nil {
			t.Fatal(err)
		}
		was := onDisk(t, dir)
		p = openPrivate(t, dir)
		if _, _, err := p.Create(aboutOne); !errors.Is(err, seal.ErrOther) && !errors.Is(err, seal.ErrShown) {
			t.Errorf("%s: %v", what, err)
		}
		if !maps.Equal(onDisk(t, dir), was) {
			t.Errorf("%s: something changed", what)
		}
		p.Close()
	}
}

// Without locks two servers can have the folder. What both make opens after that.
func TestTwoServersWithOneFile(t *testing.T) {
	withoutLocks(t)
	for range 20 {
		dir := t.TempDir()
		servers := []*Private{openPrivate(t, dir), openPrivate(t, dir)}
		ids := make([]PrivateID, len(servers))
		begin := make(chan struct{})
		var all sync.WaitGroup
		for i, p := range servers {
			all.Go(func() {
				<-begin
				x, _, err := p.Create(aboutOne, someSteps(1, 5)...)
				if err != nil {
					t.Error(err)
				}
				ids[i] = x.ID
			})
		}
		close(begin)
		all.Wait()
		for _, p := range servers {
			p.Close()
		}
		p := openPrivate(t, dir)
		for _, id := range ids {
			if x, err := p.Thread(id); err != nil || x.Last != 5 {
				t.Fatalf("it has %d steps, %v", x.Last, err)
			}
		}
	}
}

// A thread that this server does not know can need the file too, so none is made if that is gone.
func TestAThreadOfAnotherServerNeedsTheFile(t *testing.T) {
	withoutLocks(t)
	dir := t.TempDir()
	one, two := openPrivate(t, dir), openPrivate(t, dir)
	addPrivate(t, one)
	os.Remove(filepath.Join(dir, "keys", hereFile))
	was := onDisk(t, dir)
	if _, _, err := two.Create(aboutOne); !errors.Is(err, seal.ErrOther) {
		t.Errorf("it gives %v", err)
	}
	if !maps.Equal(onDisk(t, dir), was) {
		t.Error("something changed")
	}
}

// What a crash leaves while the file is made: the new one under another name only, under both
// names, or beside a damaged one, and on a disk without links a part of it.
func TestACrashWhileTheFileIsMade(t *testing.T) {
	dir, id := onePrivate(t)
	files := onDisk(t, dir)
	user, temp := "keys/"+hereFile, "keys/.new-1"
	for what, x := range map[string]map[string]string{
		"not named yet":    {temp: files[user]},
		"beside a damaged": {temp: files[user], user: ""},
		"a part":           {user: files[user][:9]},
	} {
		dir := putDown(t, x)
		p := openPrivate(t, dir)
		id := addPrivate(t, p)
		p.Close()
		if got := textsOf(t, openPrivate(t, dir), id); !slices.Equal(got, wantTexts(5)) {
			t.Errorf("%s: it has %q", what, got)
		}
		if _, ok := onDisk(t, dir)[temp]; ok {
			t.Errorf("%s: the other name stays", what)
		}
	}
	if err := os.Link(filepath.Join(dir, user), filepath.Join(dir, temp)); err != nil {
		t.Fatal(err)
	}
	if got := textsOf(t, openPrivate(t, dir), id); !slices.Equal(got, wantTexts(5)) {
		t.Errorf("under both names: it has %q", got)
	}
	if !maps.Equal(onDisk(t, dir), files) {
		t.Error("under both names: the other one stays")
	}
}

func TestClosingForgetsWhatOpensTheKeys(t *testing.T) {
	dir, _ := onePrivate(t)
	p := openPrivate(t, dir)
	here := p.here
	if _, err := here.Lock([]byte("zebra")); err != nil {
		t.Fatal(err)
	}
	p.Close()
	if _, err := here.Lock([]byte("zebra")); err == nil {
		t.Error("it still locks")
	}
	openPrivate(t, t.TempDir()).Close() // there is no file yet
}
