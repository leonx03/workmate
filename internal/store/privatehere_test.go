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

// changes are what a person, a backup that is put back or another server can do with the file that
// opens the keys while this server runs.
var changes = map[string]func(file string) error{
	"removed": os.Remove,
	"emptied": func(file string) error { return os.Truncate(file, 0) },
	"replaced": func(file string) error {
		if err := os.Remove(file); err != nil {
			return err
		}
		_, err := seal.NewHere(file)
		return err
	},
}

// eachChange runs a test with each of these, in a folder of which the server already has the key
// in memory, and without any thread.
func eachChange(t *testing.T, test func(t *testing.T, dir string, p *Private, change func())) {
	for what, change := range changes {
		t.Run(what, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "private")
			p := openPrivate(t, dir)
			if err := p.Delete(addPrivate(t, p)); err != nil {
				t.Fatal(err)
			}
			test(t, dir, p, func() {
				if err := change(filepath.Join(dir, "keys", hereFile)); err != nil {
					t.Error(err)
				}
			})
		})
	}
}

// onlyThese starts the server again, and looks that it opens these threads and has no other one.
func onlyThese(t *testing.T, dir string, p *Private, ids ...PrivateID) {
	t.Helper()
	if !p.closed {
		p.Close()
	}
	p = openPrivate(t, dir)
	list, refused := p.List()
	if len(list) != len(ids) || len(refused) != 0 {
		t.Errorf("after a start there are %d threads and %d that do not open, and not %d", len(list), len(refused), len(ids))
	}
	for _, id := range ids {
		if _, err := p.Thread(id); err != nil {
			t.Errorf("after a start: %v", err)
		}
	}
}

// during does something once, right before a new thread writes its file number n.
func during(t *testing.T, n int, do func()) {
	was := privateDisk
	t.Cleanup(func() { privateDisk = was })
	var mu sync.Mutex
	i := 0
	next := func() {
		mu.Lock()
		i++
		now := i == n
		mu.Unlock()
		if now {
			do()
		}
	}
	privateDisk.replace = func(path string, b []byte) error { next(); return was.replace(path, b) }
	privateDisk.write = func(path string, at int64, b []byte) error { next(); return was.write(path, at, b) }
}

// The file can change while the server has its key in memory. A new thread is then locked with the
// one that is in the file, or it would be lost after the next start.
func TestANewThreadGoesByTheFileOfNow(t *testing.T) {
	eachChange(t, func(t *testing.T, dir string, p *Private, change func()) {
		change()
		now := onDisk(t, dir)["keys/"+hereFile]
		one, two := addPrivate(t, p), addPrivate(t, p)
		if got := onDisk(t, dir)["keys/"+hereFile]; len(now) == 32 && got != now {
			t.Error("a good file is another one now")
		}
		onlyThese(t, dir, p, one, two)
	})
}

// As long as a thread needs the key in memory, a changed file stays as it is and no thread is made.
func TestAThreadKeepsTheKeyInMemory(t *testing.T) {
	eachChange(t, func(t *testing.T, dir string, p *Private, change func()) {
		id := addPrivate(t, p)
		file := filepath.Join(dir, "keys", hereFile)
		good, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		change()
		was := onDisk(t, dir)
		_, _, err = p.Create(aboutOne)
		if !errors.Is(err, seal.ErrOther) {
			t.Errorf("it gives %v", err)
		}
		if !maps.Equal(onDisk(t, dir), was) {
			t.Error("something changed")
		}
		if _, err := p.Append(id, someSteps(6, 1)...); err != nil {
			t.Errorf("the thread that is there: %v", err)
		}
		if err := os.WriteFile(file, good, 0o600); err != nil {
			t.Fatal(err)
		}
		onlyThese(t, dir, p, id, addPrivate(t, p))
	})
}

// The file can also change after the look at it, at each step of writing the thread. Then that is
// taken back, and nobody hears that it was kept.
func TestTheFileChangesWhileAThreadIsWritten(t *testing.T) {
	for n := 1; n <= 5; n++ {
		eachChange(t, func(t *testing.T, dir string, p *Private, change func()) {
			during(t, n, change)
			_, _, err := p.Create(aboutOne, someSteps(1, 5)...)
			if !errors.Is(err, seal.ErrOther) {
				t.Errorf("before step %d: it gives %v", n, err)
			}
			if list, refused := p.List(); len(list)+len(refused) != 0 || !p.Empty() {
				t.Errorf("before step %d: something of it is there", n)
			}
			onlyThese(t, dir, p, addPrivate(t, p))
		})
	}
}

// While one thread is being written, another one does not put a new key in the place of its key.
func TestTwoNewThreadsWhileTheFileChanges(t *testing.T) {
	eachChange(t, func(t *testing.T, dir string, p *Private, change func()) {
		began, goOn, first := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		during(t, 1, func() { close(began); <-goOn })
		go func() { _, _, err := p.Create(aboutOne); first <- err }()
		<-began
		change()
		was := onDisk(t, dir)
		if _, _, err := p.Create(aboutOne); !errors.Is(err, seal.ErrOther) {
			t.Errorf("the second gives %v", err)
		}
		if !maps.Equal(onDisk(t, dir), was) {
			t.Error("the second changed something")
		}
		close(goOn)
		if err := <-first; !errors.Is(err, seal.ErrOther) {
			t.Errorf("the first gives %v", err)
		}
		onlyThese(t, dir, p, addPrivate(t, p))
	})
}

// Many that begin at once after a change all get the same key, and it is the one in the file.
func TestManyNewThreadsAfterAChange(t *testing.T) {
	eachChange(t, func(t *testing.T, dir string, p *Private, change func()) {
		change()
		ids := make([]PrivateID, 8)
		var all sync.WaitGroup
		for i := range ids {
			all.Go(func() {
				x, _, err := p.Create(aboutOne)
				if err != nil {
					t.Error(err)
				}
				ids[i] = x.ID
			})
		}
		all.Wait()
		onlyThese(t, dir, p, ids...)
	})
}

// Close waits for a thread that is being written, also if that has to be taken back.
func TestClosingWhileTheFileChanges(t *testing.T) {
	eachChange(t, func(t *testing.T, dir string, p *Private, change func()) {
		began, goOn, made, closed := make(chan struct{}), make(chan struct{}), make(chan error, 1), make(chan struct{})
		during(t, 4, func() { close(began); <-goOn })
		go func() { _, _, err := p.Create(aboutOne); made <- err }()
		<-began
		go func() { p.Close(); close(closed) }()
		change()
		select {
		case <-closed:
			t.Error("it closed while a thread was written")
		default:
		}
		close(goOn)
		if err := <-made; !errors.Is(err, seal.ErrOther) {
			t.Errorf("it gives %v", err)
		}
		<-closed
		onlyThese(t, dir, p)
	})
}

// Without locks another server can be at an emptied file, so it stays, also if this server still
// has the key that was in it.
func TestAnEmptiedFileStaysWithoutLocks(t *testing.T) {
	withoutLocks(t)
	dir := t.TempDir()
	p := openPrivate(t, dir)
	if err := p.Delete(addPrivate(t, p)); err != nil {
		t.Fatal(err)
	}
	if err := changes["emptied"](filepath.Join(dir, "keys", hereFile)); err != nil {
		t.Fatal(err)
	}
	was := onDisk(t, dir)
	if _, _, err := p.Create(aboutOne); !errors.Is(err, seal.ErrOther) {
		t.Errorf("it gives %v", err)
	}
	if !maps.Equal(onDisk(t, dir), was) {
		t.Error("something changed")
	}
}

// A file that cannot be read any more can still be the same one, or another.
func TestAFileThatCannotBeReadAnyMore(t *testing.T) {
	dir := t.TempDir()
	p := openPrivate(t, dir)
	if err := p.Delete(addPrivate(t, p)); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "keys", hereFile)
	os.Chmod(file, 0)
	if f, err := os.Open(file); err == nil {
		f.Close()
		t.Skip("this user reads everything")
	}
	_, _, err := p.Create(aboutOne)
	if !errors.Is(err, syscall.EACCES) {
		t.Errorf("it gives %v", err)
	}
	quietError(t, err)
	os.Chmod(file, 0o600)
	onlyThese(t, dir, p, addPrivate(t, p))
}
