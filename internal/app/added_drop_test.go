package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/wire"
)

// standIn is a Docker with one sandbox, whose /work is a made-up folder here.
// Its files say how it behaves: "clean" that there is no unfinished work,
// "stuck" that no command can remove anything, and "off" that nothing starts.
const standIn = `#!/bin/bash
here=HERE
case $1 in
version) echo linux ;;
image) echo there ;;
run) [ ! -e "$here/off" ] || { echo "no Docker" >&2; exit 1; }; printf 'H\0\0\0\0\0\0\0\0'; cat >/dev/null ;;
volume) rm -rf "$here/work"; echo "$*" >> "$here/forgotten" ;;
exec)
  while [ "$1" != /opt/box/enter ]; do shift; done; shift 2
  if [ "$1" = /opt/box/clean ]; then echo looked >> "$here/looked"; [ ! -e "$here/clean" ] || echo clean; exit 0; fi
  [ ! -e "$here/stuck" ] || { echo "cannot remove" >&2; exit 1; }
  args=(); for a; do case $a in /work*) a=$here$a ;; esac; args+=("$a"); done
  exec "${args[@]}" ;;
esac
`

func withStandIn(t *testing.T, a *App) (here string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for Docker is a script of bash")
	}
	here, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(strings.ReplaceAll(standIn, "HERE", here)), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	a.opt.Sandbox = &box.Engine{}
	return here
}

func putFile(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func isThere(t *testing.T, want bool, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); (err == nil) != want {
			t.Errorf("%s: there is %v, want %v", p, err == nil, want)
		}
	}
}

func repository(t *testing.T) string {
	t.Helper()
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=me", "-c", "user.email=me@example.com", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	return repo
}

func (a *App) forgetNow(t *testing.T) {
	a.do(t.Context(), wire.Command{Type: wire.Forget, Session: addedTo, ID: addedTo})
	a.works.pending.Wait()
}

// Deleting a session takes what people added out of its sandbox. All else goes
// only with the whole sandbox, and so only without unfinished work.
func TestAddedFilesLeaveTheSandbox(t *testing.T) {
	for _, k := range []struct {
		name                  string
		clean, stuck, linked  bool
		volume, added, looked bool // what is left, and whether the work was looked at
	}{
		{name: "unfinished work", linked: true, volume: true, looked: true},
		{name: "no work left", linked: true, clean: true, looked: true},
		{name: "removing fails", linked: true, clean: true, stuck: true, looked: true},
		{name: "removing fails beside unfinished work", linked: true, stuck: true, volume: true, added: true, looked: true},
		{name: "not linked any more", clean: true, volume: true},
	} {
		t.Run(k.name, func(t *testing.T) {
			a, repo := serving(t, "hello"), repository(t)
			here := withStandIn(t, a)
			if k.linked {
				a.cfg.Folders = []wire.Folder{{Path: repo, Sandbox: true}}
			}
			a.works.change(addedTo, func(w *work) {
				w.Folder, w.Place, w.Box, w.Added = repo, wire.Sandbox, "/work/shop", []string{addedID}
			})
			shared := filepath.Join(here, "work", ".shared")
			photo := putFile(t, filepath.Join(shared, addedID, "closed", "photo.png"))
			rest := []string{putFile(t, filepath.Join(shared, "made.txt")), putFile(t, filepath.Join(shared, "own", "x")), putFile(t, filepath.Join(here, "work", "shop", "work.txt"))}
			if err := os.Chmod(filepath.Dir(photo), 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(filepath.Dir(photo), 0o700) })
			for name, on := range map[string]bool{"clean": k.clean, "stuck": k.stuck} {
				if on {
					putFile(t, filepath.Join(here, name))
				}
			}
			a.forgetNow(t)
			isThere(t, k.volume, rest...)
			isThere(t, k.looked, filepath.Join(here, "looked"))
			isThere(t, !k.volume, filepath.Join(here, "forgotten"))
			if k.volume {
				isThere(t, k.added, photo)
			}
		})
	}
}

// Files that people added go with their session, also when the folder is not
// linked any more. Then all else in it is left alone.
func TestAddedFilesGoFromAnUnlinkedFolder(t *testing.T) {
	a, repo := serving(t, "hello"), repository(t)
	a.works.change(addedTo, func(w *work) { w.Folder, w.Place = repo, wire.Direct })
	got, _, err := a.bringAdded(t.Context(), withAdded(repo, wire.File{ID: addedID, Name: "x.txt", Size: 5}), nil)
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := takenAt(repo, addedTo)
	name, _ := ownBranch(addedTo)
	rest := []string{putFile(t, filepath.Join(dir, "taken.txt")), putFile(t, filepath.Join(filepath.Dir(dir), name, "work.txt")), putFile(t, filepath.Join(repo, "mine.txt"))}
	closed := filepath.Dir(putFile(t, filepath.Join(dir, addedID, "closed", "y")))
	if runtime.GOOS != "windows" {
		if err := os.Symlink(repo, filepath.Join(dir, addedID, "out")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(closed, 0o500); err != nil {
		t.Fatal(err)
	}
	a.forgetNow(t)
	isThere(t, false, got[0].Path, filepath.Join(dir, addedID))
	isThere(t, true, rest...)

	// A link in the place of the folder is not followed.
	other, elsewhere := repository(t), t.TempDir()
	mine := putFile(t, filepath.Join(elsewhere, addedID, "x.txt"))
	at, _ := takenAt(other, addedTo)
	os.MkdirAll(filepath.Dir(at), 0o700)
	if os.Symlink(elsewhere, at) == nil {
		a.works.change(addedTo, func(w *work) { w.Folder, w.Place, w.Added = other, wire.Direct, []string{addedID} })
		a.forgetNow(t)
		isThere(t, true, mine)
	}
}

// The page has cleared a message by the time its files are fetched, so a short
// break in the connection must not lose it.
func TestAddedFilesAreFetchedAgain(t *testing.T) {
	old := addedWaits
	addedWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { addedWaits = old })
	cut := func(w http.ResponseWriter) { // half of it, and then the connection is gone
		w.Header().Set("Content-Length", "5")
		io.WriteString(w, "he")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	for _, k := range []struct {
		name  string
		bad   func(http.ResponseWriter)
		times int // that it goes wrong
		tries int
		ok    bool
	}{
		{"no answer", func(http.ResponseWriter) { panic(http.ErrAbortHandler) }, 2, 3, true},
		{"half an answer", cut, 2, 3, true},
		{"the server starts again", func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) }, 2, 3, true},
		{"it stays away", cut, 99, 4, false},
		{"the file is gone", func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) }, 99, 1, false},
	} {
		t.Run(k.name, func(t *testing.T) {
			tries := 0
			hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tries++; tries <= k.times {
					k.bad(w)
					return
				}
				io.WriteString(w, "hello")
			}))
			t.Cleanup(hs.Close)
			// No connection is used twice: Go itself tries again on an old one.
			a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}, Client: &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { a.outbox.file.Close() })
			a.cfg.Server = strings.TrimPrefix(hs.URL, "http://")
			got, done, err := a.bringAdded(t.Context(), withAdded(t.TempDir(), wire.File{ID: addedID, Name: "x.txt", Size: 5}), nil)
			done()
			if (err == nil) != k.ok || tries != k.tries {
				t.Fatalf("%d tries: %v", tries, err)
			}
			if k.ok {
				if b, _ := os.ReadFile(got[0].Path); string(b) != "hello" {
					t.Errorf("it holds %q", b)
				}
			}
		})
	}
	// Whoever stops the session does not wait for it.
	addedWaits = []time.Duration{time.Hour}
	hs := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer hs.Close()
	a := serving(t, "hello")
	a.cfg.Server = strings.TrimPrefix(hs.URL, "http://")
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, _, err := a.bringAdded(ctx, withAdded(t.TempDir(), wire.File{ID: addedID, Name: "x.txt", Size: 5}), nil); err == nil {
		t.Error("it came from nowhere")
	}
}

// answeredForget says whether the server heard that a deleted session is cleaned up.
// If not, it asks again.
func (a *App) answeredForget() bool {
	a.outbox.mu.Lock()
	defer a.outbox.mu.Unlock()
	return slices.ContainsFunc(a.outbox.queue, func(p wire.Posted) bool { return p.Event.ID == wire.Forget+":"+addedTo })
}

// startAgain is what a new start of the app changes for a deleted session.
func (a *App) startAgain(t *testing.T) {
	t.Helper()
	a.mu.Lock()
	clear(a.taken)
	a.mu.Unlock()
	if err := a.works.open(a.works.path); err != nil {
		t.Fatal(err)
	}
}

// What cannot be removed now, for example without Docker, goes at a later start.
func TestAddedFilesGoLater(t *testing.T) {
	for _, k := range []struct {
		name          string
		linked, clean bool
		problem       string
	}{
		{"without Docker", true, false, "off"},
		{"without Docker, the whole sandbox", true, true, "off"},
		{"without Docker, not linked any more", false, false, "off"},
		{"beside unfinished work", true, false, "stuck"},
	} {
		t.Run(k.name, func(t *testing.T) {
			a, repo := serving(t, "hello"), repository(t)
			here := withStandIn(t, a)
			if k.linked {
				a.cfg.Folders = []wire.Folder{{Path: repo, Sandbox: true}}
			}
			a.works.change(addedTo, func(w *work) {
				w.Folder, w.Place, w.Box, w.Added = repo, wire.Sandbox, "/work/shop", []string{addedID}
			})
			photo := putFile(t, filepath.Join(here, "work", ".shared", addedID, "photo.png"))
			mine := putFile(t, filepath.Join(here, "work", "shop", "work.txt"))
			if k.clean {
				putFile(t, filepath.Join(here, "clean"))
			}
			problem := putFile(t, filepath.Join(here, k.problem))
			a.forgetNow(t)
			isThere(t, true, photo, mine)
			if a.answeredForget() {
				t.Error("the server hears that all is gone")
			}
			os.Remove(problem)
			a.startAgain(t)
			a.forgetNow(t)
			isThere(t, false, photo)
			isThere(t, !k.clean, mine)
			if !a.answeredForget() || len(a.works.get(addedTo).Added) > 0 {
				t.Error("it does not end")
			}
		})
	}
}

// Another try only takes the files. The copy had its turn, and what is there
// later is not judged again.
func TestAddedFilesGoLaterFromAFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a read-only folder stops nothing there")
	}
	a, repo := serving(t, "hello"), repository(t)
	a.cfg.Folders = []wire.Folder{{Path: repo, Direct: true}}
	c := withAdded(repo, wire.File{ID: addedID, Name: "x.txt", Size: 5})
	dir, err := a.place(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	a.works.change(addedTo, func(w *work) { w.Folder, w.Place, w.Dir = repo, wire.Direct, dir })
	got, _, err := a.bringAdded(t.Context(), c, nil)
	if err != nil {
		t.Fatal(err)
	}
	work := putFile(t, filepath.Join(dir, "work.txt"))
	up, at := filepath.Dir(dir), filepath.Dir(filepath.Dir(got[0].Path))
	os.Chmod(up, 0o500)
	t.Cleanup(func() { os.Chmod(up, 0o700) })
	a.forgetNow(t)
	isThere(t, true, at, work)
	if a.answeredForget() {
		t.Error("the server hears that all is gone")
	}
	os.Chmod(up, 0o700)
	os.Remove(work) // now the copy looks like one without work
	a.startAgain(t)
	a.forgetNow(t)
	isThere(t, false, at)
	isThere(t, true, dir)
	if !a.answeredForget() {
		t.Error("it does not end")
	}
}

// A server that says nothing costs one try and not the message, and a slow one
// gets the time it needs.
func TestAddedFilesFromASilentServer(t *testing.T) {
	waits, quiet := addedWaits, addedQuiet
	addedWaits, addedQuiet = []time.Duration{time.Millisecond}, 400*time.Millisecond
	t.Cleanup(func() { addedWaits, addedQuiet = waits, quiet })
	silent := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	for _, k := range []struct {
		name  string
		first http.HandlerFunc
		tries int32
	}{
		{"no answer", silent, 2},
		{"silent halfway", func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, "he")
			w.(http.Flusher).Flush()
			silent(w, r)
		}, 2},
		{"slow", func(w http.ResponseWriter, _ *http.Request) { // longer than the silence that is allowed
			for _, c := range "hello" {
				time.Sleep(150 * time.Millisecond)
				io.WriteString(w, string(c))
				w.(http.Flusher).Flush()
			}
		}, 1},
	} {
		t.Run(k.name, func(t *testing.T) {
			var tries atomic.Int32
			hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tries.Add(1) == 1 {
					k.first(w, r)
					return
				}
				io.WriteString(w, "hello")
			}))
			defer hs.Close()
			a := serving(t, "")
			a.cfg.Server = strings.TrimPrefix(hs.URL, "http://")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if _, _, err := a.bringAdded(ctx, withAdded(t.TempDir(), wire.File{ID: addedID, Name: "x.txt", Size: 5}), nil); err != nil || tries.Load() != k.tries {
				t.Errorf("%d tries: %v", tries.Load(), err)
			}
		})
	}
}

// An idle agent, and with it its sandbox, stays while files for it come in.
func TestAnAgentWaitsForAddedFiles(t *testing.T) {
	m := newMemoryTest(t, 15<<30)
	coming, come := make(chan struct{}), make(chan struct{})
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/files/"+addedID) {
			http.NotFound(w, r)
			return
		}
		close(coming)
		<-come
		io.WriteString(w, "hello")
	}))
	t.Cleanup(hs.Close)
	m.cfg.Server = strings.TrimPrefix(hs.URL, "http://")
	host := m.opt.Agent
	m.say(t.Context(), addedTo, "hello")
	m.until("the agent rests", func() bool { return m.has(addedTo, wire.Done) && host.Idle() == 1 })
	c := withAdded(m.cfg.Folders[0].Path, wire.File{ID: addedID, Name: "x.txt", Size: 5})
	c.Account, c.Text = "default", "think"
	m.prepare(t.Context(), c, agent.Job{Session: addedTo, Folder: c.Folder, Account: m.cfg.Accounts[0]})
	<-coming
	if n := host.Trim(0); n != 0 || host.Idle() != 0 || host.Busy() != 1 {
		t.Errorf("%d agents went; %d idle, %d busy", n, host.Idle(), host.Busy())
	}
	close(come)
	m.works.pending.Wait()
	m.until("it works", func() bool { return slices.Contains(host.Live(), addedTo) })
	host.Stop(addedTo)

	// Afterwards it is idle again, also if no message came.
	m.say(t.Context(), "resting0", "hello")
	m.until("another rests", func() bool { return m.has("resting0", wire.Done) && host.Idle() == 1 })
	letGo := host.Hold("resting0")
	letGo()
	letGo()
	if host.Idle() != 1 || host.Trim(0) != 1 {
		t.Error("it stays for ever")
	}
}
