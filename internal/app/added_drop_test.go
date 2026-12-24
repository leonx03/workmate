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
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/box"
	"github.com/leonx03/workmate/internal/wire"
)

// standIn is a Docker with one sandbox, whose /work is a made-up folder here.
// Its files say how it behaves: "clean" that there is no unfinished work, and
// "stuck" that no command can remove anything.
const standIn = `#!/bin/bash
here=HERE
case $1 in
version) echo linux ;;
image) echo there ;;
run) printf 'H\0\0\0\0\0\0\0\0'; cat >/dev/null ;;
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
