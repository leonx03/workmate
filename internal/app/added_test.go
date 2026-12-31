package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const addedTo, addedID = "abcdefghijklmnop", "filefilefilefile"

// serving is an app whose server gives the same for every file.
func serving(t *testing.T, body string) *App {
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/sessions/"+addedTo+"/files/"+addedID {
			io.WriteString(w, body)
			return
		}
		io.WriteString(w, "{}")
	}))
	t.Cleanup(hs.Close)
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}, Client: hs.Client()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.outbox.file.Close() })
	a.cfg.Server = strings.TrimPrefix(hs.URL, "http://")
	return a
}

func withAdded(folder string, files ...wire.File) wire.Command {
	return wire.Command{Session: addedTo, Folder: folder, Place: wire.Direct, Files: files}
}

// The server cannot make the app write elsewhere, or start with half a file.
func TestAddedFilesBelieveNothing(t *testing.T) {
	a, folder := serving(t, "hello"), t.TempDir()
	good := wire.File{ID: addedID, Name: "note.txt", Size: 5, Type: "image/png"}
	got, done, err := a.bringAdded(t.Context(), withAdded(folder, good), nil)
	done()
	if err != nil {
		t.Fatal(err)
	}
	at, _ := takenAt(folder, addedTo)
	if b, _ := os.ReadFile(got[0].Path); string(b) != "hello" || got[0].Path != filepath.Join(at, addedID, "note.txt") || got[0].Type != "" {
		t.Errorf("%+v holds %q", got[0], b)
	}
	bad := map[string]wire.Command{
		"a file that is a path": withAdded(folder, wire.File{ID: "../../abcdefghij", Name: "x", Size: 5}),
		"half a file":           withAdded(folder, wire.File{ID: addedID, Name: "x", Size: 6}),
	}
	for _, name := range []string{"../../../config.json", `..\..\config.json`, "/etc/x", `C:\x`, "", "..", ".git", "a/b"} {
		if name == `..\..\config.json` && filepath.Separator == '/' || name == `C:\x` && filepath.Separator == '/' {
			continue // an ordinary name there
		}
		bad["the name "+name] = withAdded(folder, wire.File{ID: addedID, Name: name, Size: 5})
	}
	path := withAdded(folder, good)
	path.Session = "../../abcdefghij"
	bad["a session that is a path"] = path
	for what, c := range bad {
		if got, _, err := a.bringAdded(t.Context(), c, nil); err == nil {
			t.Errorf("%s: %+v", what, got)
		}
	}
	big := serving(t, strings.Repeat("x", wire.MaxAdded+1)) // no size is too large
	if got, _, err := big.bringAdded(t.Context(), withAdded(folder, wire.File{ID: addedID, Name: "x", Size: wire.MaxAdded + 1}), nil); err != nil || got[0].Size != wire.MaxAdded+1 {
		t.Errorf("%+v, %v", got, err)
	}
	// A link in the place of the folder is not followed.
	elsewhere, other := t.TempDir(), t.TempDir()
	real, _ := takenAt(other, addedTo)
	os.MkdirAll(filepath.Dir(real), 0o700)
	if os.Symlink(elsewhere, real) == nil {
		if _, _, err := a.bringAdded(t.Context(), withAdded(other, good), nil); err == nil {
			t.Error("it wrote through a link")
		}
		if list, _ := filepath.Glob(filepath.Join(elsewhere, "*", "*")); len(list) > 0 {
			t.Errorf("through a link: %v", list)
		}
	}
}

// An agent reads what was added without a question, in no other place than what
// it may read already, and cannot change it without one.
func TestAddedFilesAreReadWithoutAsking(t *testing.T) {
	a, folder := serving(t, "hello"), t.TempDir()
	a.cfg.Folders = []wire.Folder{{Path: folder, Direct: true, Sandbox: true, Who: map[string]wire.Rule{"a": {Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}}}}
	a.works.change(addedTo, func(w *work) { w.Folder, w.Account, w.Place = folder, "a", wire.Direct })
	got, _, err := a.bringAdded(t.Context(), withAdded(folder, wire.File{ID: addedID, Name: "x.txt", Size: 5}), nil)
	if err != nil {
		t.Fatal(err)
	}
	level := func(what string) string {
		return a.decide(addedTo, agent.Action{What: what, Paths: []string{got[0].Path}})
	}
	if now := level("Read"); now != wire.Yes {
		t.Errorf("read: %s", now)
	}
	if now := level(wire.Write); now != wire.Asks {
		t.Errorf("write: %s", now)
	}
	a.works.change(addedTo, func(w *work) { w.Place = wire.Sandbox })
	if now := level("Read"); now != wire.No {
		t.Errorf("from the sandbox: %s", now)
	}
	a.works.change(addedTo, func(w *work) { w.Place, w.Account = wire.Direct, "gone" })
	if now := level("Read"); now != wire.No {
		t.Errorf("without the folder: %s", now)
	}
}

// Files of a message are not in git, and go with their session.
func TestAddedFilesStayOutOfGitAndGo(t *testing.T) {
	a, repo := serving(t, "hello"), repository(t)
	a.cfg.Folders = []wire.Folder{{Path: repo, Direct: true}}
	c := withAdded(repo, wire.File{ID: addedID, Name: "x.txt", Size: 5})
	a.works.change(addedTo, func(w *work) { w.Folder, w.Place = repo, wire.Direct })
	got, _, err := a.bringAdded(t.Context(), c, nil) // before there is a copy: it hides itself
	if err != nil {
		t.Fatal(err)
	}
	dir, err := a.place(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{repo, dir} {
		if out, err := exec.Command("git", "-C", d, "status", "--porcelain", "--untracked-files=all").CombinedOutput(); err != nil || len(out) > 0 || within(dir, got[0].Path) {
			t.Errorf("%s: %v %s", d, err, out)
		}
	}
	closed := filepath.Dir(putFile(t, filepath.Join(filepath.Dir(got[0].Path), "closed", "y"))) // a read-only folder goes too
	if err := os.Chmod(closed, 0o500); err != nil {
		t.Fatal(err)
	}
	a.forgetNow(t)
	for _, x := range []string{got[0].Path, dir} {
		if _, err := os.Stat(x); err == nil {
			t.Errorf("%s stays with a deleted session", x)
		}
	}
}

// A crash can leave files on their way to a sandbox. Those of a message that is
// on its way now stay.
func TestAddedFilesAfterACrash(t *testing.T) {
	a := serving(t, "hello")
	old, now := filepath.Join(a.opt.Dir, "added-1"), filepath.Join(a.opt.Dir, "added-2")
	for _, dir := range []string{old, now} {
		if err := os.MkdirAll(filepath.Join(dir, addedID), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	then := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	slow := filepath.Join(a.opt.Dir, "added-3") // a large file can take hours
	if err := os.MkdirAll(slow, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(slow, then, then); err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(slow)
	a.adding.Store(real, true)
	a.sweepAdded()
	if _, err := os.Stat(slow); err != nil {
		t.Error("what comes in for long went")
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("what a crash left stays")
	}
	if _, err := os.Stat(now); err != nil {
		t.Error("what is on its way went too")
	}
}

// pattern is a file of any size that costs no memory. Each byte depends on its place.
type pattern struct{ at int64 }

func (p *pattern) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = byte((p.at + int64(i)) * 7 >> 3)
	}
	p.at += int64(len(b))
	return len(b), nil
}

// breaksOff is an app whose server breaks off each answer after so many bytes. An older server does not
// know how to give the rest of a file.
func breaksOff(t *testing.T, size, after int64, older bool) (*App, *atomic.Int64) {
	asked := new(atomic.Int64)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/files/") {
			io.WriteString(w, "{}")
			return
		}
		asked.Add(1)
		from := int64(0)
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &from); err == nil && !older {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, size-1, size))
			w.Header().Set("Content-Length", fmt.Sprint(size-from))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			from = 0
			w.Header().Set("Content-Length", fmt.Sprint(size))
		}
		give := size - from
		if give > after && (!older || asked.Load() < 3) {
			give = after
		}
		io.CopyN(w, &pattern{from}, give)
		if give < size-from {
			panic(http.ErrAbortHandler)
		}
	}))
	t.Cleanup(hs.Close)
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}, Client: hs.Client()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.outbox.file.Close() })
	a.cfg.Server = strings.TrimPrefix(hs.URL, "http://")
	was := addedWaits
	addedWaits = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { addedWaits = was })
	return a, asked
}

func isPattern(t *testing.T, path string, size int64) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want, got, buf, at := &pattern{}, make([]byte, 64<<10), make([]byte, 64<<10), int64(0)
	for {
		n, err := io.ReadFull(f, got)
		want.Read(buf[:n])
		if at += int64(n); !bytes.Equal(got[:n], buf[:n]) {
			t.Fatalf("it is not the same before byte %d", at)
		}
		if err != nil {
			break
		}
	}
	if at != size {
		t.Errorf("%d bytes, want %d", at, size)
	}
}

// A large file comes through a connection that breaks more often than there are tries, and
// takes no memory.
func TestALargeAddedFileGoesOnAfterABreak(t *testing.T) {
	const size = 300 << 20
	a, asked := breaksOff(t, size, 40<<20, false)
	folder := t.TempDir()
	at, _ := takenAt(folder, addedTo)
	putFile(t, filepath.Join(at, addedID, ".new-1")) // of a start that broke off
	var most atomic.Uint64
	stop, over := make(chan struct{}), make(chan struct{})
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapInuse
	}
	runtime.GC()
	before := heap()
	go func() {
		defer close(over)
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
				most.Store(max(most.Load(), heap()))
			}
		}
	}()
	got, _, err := a.bringAdded(t.Context(), withAdded(folder, wire.File{ID: addedID, Name: "large.bin", Size: size}), nil)
	close(stop)
	<-over
	if err != nil {
		t.Fatal(err)
	}
	more := int64(most.Load()) - int64(before)
	t.Logf("%d MB came in %d times; memory rose by at most %.1f MB", got[0].Size>>20, asked.Load(), float64(more)/(1<<20))
	if more > 20<<20 || asked.Load() != 8 {
		t.Errorf("it took %d MB and %d times", more>>20, asked.Load())
	}
	isPattern(t, got[0].Path, size)
	if left, _ := os.ReadDir(filepath.Dir(got[0].Path)); len(left) != 1 {
		t.Errorf("half files stay: %v", left)
	}
}

func TestAddedFilesFromAnOlderServer(t *testing.T) {
	a, _ := breaksOff(t, 5<<20, 2<<20, true)
	got, _, err := a.bringAdded(t.Context(), withAdded(t.TempDir(), wire.File{ID: addedID, Name: "x", Size: 5 << 20}), nil)
	if err != nil {
		t.Fatal(err)
	}
	isPattern(t, got[0].Path, 5<<20)
}

func TestAddedFilesThatDoNotFitOnTheDisk(t *testing.T) {
	a, folder := serving(t, "hello"), t.TempDir()
	a.diskOf = func(string) (store.Disk, error) { return store.Disk{Free: 3 << 30, Total: 100 << 30}, nil }
	for place, size := range map[string]int64{wire.Direct: 3e9, wire.Sandbox: 15e8} { // in a sandbox it is there twice
		c := withAdded(folder, wire.File{ID: addedID, Name: "x", Size: size})
		c.Place = place
		_, _, err := a.bringAdded(t.Context(), c, nil)
		if err == nil || !strings.Contains(err.Error(), "has room for 2.1 GB, and this needs 3.0 GB; make room, and send this again") {
			t.Errorf("%s: %v", place, err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(folder, ".workmate", "*")); len(left) != 0 {
		t.Errorf("something was made: %v", left)
	}
}

// Something else can fill the disk while a file comes in, such as the files of another message.
func TestTheDiskFillsUpWhileAFileComesIn(t *testing.T) {
	a, asked := breaksOff(t, 80<<20, 80<<20, false)
	folder := t.TempDir()
	at, _ := takenAt(folder, addedTo)
	at = filepath.Join(at, addedID)
	came := int64(0)
	a.diskOf = func(string) (store.Disk, error) {
		for _, half := range pathsLike(at, newFile) {
			if st, err := os.Stat(half); err == nil {
				came = max(came, st.Size())
			}
		}
		if came >= 32<<20 {
			return store.Disk{Free: 1<<30 + 5e6, Total: 100 << 30}, nil
		}
		return store.Disk{Free: 50 << 30, Total: 100 << 30}, nil
	}
	_, _, err := a.bringAdded(t.Context(), withAdded(folder, wire.File{ID: addedID, Name: "x", Size: 80 << 20}), nil)
	if err == nil || !strings.Contains(err.Error(), "has room for 5.0 MB, and this needs 16.8 MB; make room, and send this again") {
		t.Error(err)
	}
	if came != 32<<20 || asked.Load() != 1 {
		t.Errorf("it stopped after %d MB and %d tries", came>>20, asked.Load())
	}
	if left, _ := os.ReadDir(at); len(left) != 0 {
		t.Errorf("half files stay: %v", left)
	}
}

// The same on the way into a sandbox, where the file is a second time.
func TestAStretchThatDoesNotFit(t *testing.T) {
	looks := []int64{}
	r := &roomy{Reader: io.LimitReader(&pattern{}, 40<<20), rest: 40 << 20, fits: func(need int64) error {
		if looks = append(looks, need); len(looks) == 3 {
			return &store.Short{Need: need}
		}
		return nil
	}}
	n, err := io.Copy(io.Discard, r)
	if n != 32<<20 || err == nil || r.full != err || fmt.Sprint(looks) != fmt.Sprint([]int64{16 << 20, 16 << 20, 8 << 20}) {
		t.Errorf("%d bytes, %v, looks %v", n, err, looks)
	}
}

// A crash can leave a file of many GB half. It goes at the next start, and nothing else does. A
// folder can have a [ in its name.
func TestHalfFilesOfACrashGoAtTheStart(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "work [old] [")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	a := serving(t, "hello")
	at, err := takenAt(folder, addedTo)
	if err != nil {
		t.Fatal(err)
	}
	own, _ := filepath.EvalSymlinks(a.opt.Dir)
	a.works.change(addedTo, func(w *work) { w.Folder, w.Place, w.Added = folder, wire.Direct, []string{addedID, "comesin"} })
	gone := []string{
		putFile(t, filepath.Join(at, addedID, ".new-1")),
		putFile(t, filepath.Join(own, "added-1", addedID, ".new-1")),
	}
	stays := []string{
		putFile(t, filepath.Join(at, addedID, "whole.bin")),
		putFile(t, filepath.Join(at, "comesin", ".new-2")),   // now
		putFile(t, filepath.Join(at, "ofanother", ".new-3")), // Workmate does not know it
		putFile(t, filepath.Join(own, "added-2", addedID, "whole.bin")),
	}
	a.adding.Store(filepath.Join(at, "comesin"), true)
	ctx, cancel := context.WithCancel(t.Context())
	over := make(chan struct{})
	go func() { a.Run(ctx); close(over) }()
	defer func() { cancel(); <-over }()
	there := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	for end := time.Now().Add(10 * time.Second); there(gone[0]) && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	for _, path := range gone {
		if there(path) {
			t.Errorf("%s stays", path)
		}
	}
	for _, path := range stays {
		if !there(path) {
			t.Errorf("%s went", path)
		}
	}
	if there(filepath.Join(own, "added-1")) {
		t.Error("an empty folder stays")
	}
}

// What comes in is known as such, so that nothing clears it up.
func TestAFileThatComesInIsInUse(t *testing.T) {
	a, _ := breaksOff(t, 1<<20, 1<<20, false)
	folder, seen := t.TempDir(), false
	at, _ := takenAt(folder, addedTo)
	at = filepath.Join(at, addedID)
	a.diskOf = func(string) (store.Disk, error) {
		if half := pathsLike(at, newFile); len(half) == 1 {
			a.dropHalf(filepath.Dir(filepath.Dir(filepath.Dir(at))), at)
			_, err := os.Stat(half[0])
			_, now := a.adding.Load(at)
			seen = err == nil && now
		}
		return store.Disk{Free: 50 << 30, Total: 100 << 30}, nil
	}
	got, _, err := a.bringAdded(t.Context(), withAdded(folder, wire.File{ID: addedID, Name: "x", Size: 1 << 20}), nil)
	if err != nil || !seen {
		t.Fatal(err, seen)
	}
	isPattern(t, got[0].Path, 1<<20)
	if _, now := a.adding.Load(at); now {
		t.Error("it counts as in use for ever")
	}
}

// pathsLike are the paths of what is in a folder and has such a name. It is not filepath.Glob,
// which also takes a [ in the path of the folder itself for a pattern.
func pathsLike(dir, name string) (list []string) {
	all, _ := os.ReadDir(dir)
	for _, x := range all {
		if is, _ := filepath.Match(name, x.Name()); is {
			list = append(list, filepath.Join(dir, x.Name()))
		}
	}
	return list
}
