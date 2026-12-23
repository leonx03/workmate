package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// linkTo connects an app with one linked folder to a made-up server.
func linkTo(t *testing.T, a *App, dir string, link, folders http.HandlerFunc) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("{}")) })
	mux.HandleFunc("GET /api/app/link", func(w http.ResponseWriter, r *http.Request) {
		link(w, r)
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("POST /api/app/folders", folders)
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

func TestAFolderUnlinkedWhileConnecting(t *testing.T) {
	a, home := newApp(t)
	dir, told := folder(t, home, "work"), make(chan []wire.Folder, 10)
	linkTo(t, a, dir, func(http.ResponseWriter, *http.Request) {
		// What the app said of itself is on its way, with the folder in it.
		if err := a.Change("me", true, false, wire.Change{Folder: dir, What: wire.Link, To: wire.No}); err != nil {
			t.Error(err)
		}
	}, func(w http.ResponseWriter, r *http.Request) {
		var list []wire.Folder
		json.NewDecoder(r.Body).Decode(&list)
		told <- list
		w.WriteHeader(http.StatusNoContent)
	})
	select {
	case list := <-told:
		if len(list) != 0 {
			t.Errorf("%+v", list)
		}
	case <-time.After(5 * time.Second):
		t.Error("the server still thinks that the folder is linked")
	}
}

func TestNewsAboutFoldersThatDoesNotArrive(t *testing.T) {
	a, home := newApp(t)
	dir, again := folder(t, home, "work"), make(chan bool, 10)
	a.relink = func() { again <- true }
	linkTo(t, a, dir, func(http.ResponseWriter, *http.Request) {}, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusBadGateway)
	})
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
