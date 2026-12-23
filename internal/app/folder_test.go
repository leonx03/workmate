package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// linkTo connects an app with one linked folder to a made-up server.
func linkTo(t *testing.T, a *App, dir string, folders http.HandlerFunc, missing chan []string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("{}")) })
	mux.HandleFunc("GET /api/app/link", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("POST /api/app/folders", folders)
	mux.HandleFunc("POST /api/app/missing", func(w http.ResponseWriter, r *http.Request) {
		var list []string
		json.NewDecoder(r.Body).Decode(&list)
		if missing != nil {
			missing <- list
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Cleanup(srv.CloseClientConnections)
	a.keep(func(c *Config) {
		c.Server, c.Folders = strings.TrimPrefix(srv.URL, "http://"), []wire.Folder{{Path: dir, Sandbox: true}}
	})
	done := make(chan struct{})
	go func() { a.connect(t.Context(), t.Context()); close(done) }()
	t.Cleanup(func() { <-done })
}

func TestNewsAboutFoldersThatDoesNotArrive(t *testing.T) {
	a, home := newApp(t)
	dir, again := folder(t, home, "work"), make(chan bool, 10)
	a.relink = func() { again <- true }
	linkTo(t, a, dir, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusBadGateway)
	}, nil)
	for a.LinkState() != Linked && t.Context().Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if err := a.Change("me", true, false, wire.Change{Folder: dir, What: wire.Link, To: wire.No}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-again:
	case <-time.After(5 * time.Second):
		t.Error("the app leaves the server with the old folders")
	}
}

// A folder that is not on the disk is told and never unlinked, and told again
// when it is back.
func TestAFolderThatIsNotOnTheDisk(t *testing.T) {
	a, home := newApp(t)
	dir, missing := folder(t, home, "work"), make(chan []string, 10)
	linkTo(t, a, dir, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }, missing)
	a.works.change("s1", func(w *work) { w.Folder = folder(t, dir, "shop") })
	hears := func(what string, want ...string) {
		t.Helper()
		select {
		case got := <-missing:
			if !slices.Equal(got, want) {
				t.Errorf("%s: %q", what, got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("nothing told: " + what)
		}
	}
	hears("at first")
	away := filepath.Join(home, "away")
	if err := os.Rename(dir, away); err != nil {
		t.Fatal(err)
	}
	a.tellMissing(t.Context(), false)
	hears("the disk is away", dir)
	if err := a.workable(dir); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Error(err)
	}
	if rights.Find(a.Config().Folders, dir) == nil {
		t.Error("unlinked by itself")
	}
	if err := os.Rename(away, dir); err != nil {
		t.Fatal(err)
	}
	a.tellMissing(t.Context(), false)
	hears("it is back")
	if err := os.Remove(filepath.Join(dir, "shop")); err != nil {
		t.Fatal(err)
	}
	a.tellMissing(t.Context(), false)
	hears("the folder of a session", filepath.Join(dir, "shop"))
	a.tellMissing(t.Context(), false)
	if len(missing) != 0 {
		t.Error("the same is told again")
	}
}

func TestAFolderWithASessionAtWorkStaysLinked(t *testing.T) {
	m := newMemoryTest(t, 16<<30)
	dir := m.Config().Folders[0].Path
	m.say(t.Context(), "session1", "think")
	m.until("it is at work", func() bool { return len(m.busyIn(m.sessionsIn(dir))) == 1 })
	unlink := wire.Change{Folder: dir, What: wire.Link, To: wire.No}
	if err := m.ChangeHere(unlink); err == nil || rights.Find(m.Config().Folders, dir) == nil {
		t.Errorf("unlinked under a session at work: %v", err)
	}
	m.opt.Agent.Stop("session1")
	m.until("it stopped", func() bool { return len(m.opt.Agent.Live()) == 0 })
	if err := m.ChangeHere(unlink); err != nil || rights.Find(m.Config().Folders, dir) != nil {
		t.Errorf("at rest: %v", err)
	}
}
