//go:build check

package check

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// Files with a message, from a real browser to a real agent, on a phone and in
// the window of the app. It needs Playwright and Claude Code, and no Docker.
func TestAddedFiles(t *testing.T) {
	if exec.Command("node", "-e", "require('playwright')").Run() != nil {
		t.Skip("Playwright is not installed")
	}
	folder, phone, window := small(t, server.NobodyTimes{})
	c := exec.Command("node", "added.js", phone, window)
	c.Env = append(os.Environ(), "SHOTS="+os.Getenv("CHECK_SHOTS"))
	said, err := c.CombinedOutput()
	t.Logf("%s", said)
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(folder, ".workmate", "*-files", "*", "page.html")); len(left) != 2 {
		t.Errorf("not beside the folder's own files: %v", left)
	}
	large, _ := filepath.Glob(filepath.Join(folder, ".workmate", "*-files", "*", "plants.json"))
	for _, path := range large {
		if b, err := os.ReadFile(path); err != nil || string(b) != strings.Repeat("plum", 10<<20) {
			t.Errorf("the large file is not as it was: %d bytes, %v", len(b), err)
		}
	}
	if len(large) != 2 {
		t.Errorf("large files: %v", large)
	}
}

// small is a server and an app in this process, with a made-up model on this computer. It gives
// the folder where agents work, and the addresses of the page on a phone and in the window. A
// question that nobody answers waits as long as nobody says, or as usual.
func small(t *testing.T, nobody server.NobodyTimes) (folder, phone, window string) {
	t.Helper()
	folder = t.TempDir()
	model := fakeModel(t, folder)
	srv, err := server.New(server.Options{Dir: t.TempDir(), Nobody: nobody, HostOK: func(string) bool { return true }, Identify: func(r *http.Request) (wire.Peer, error) {
		id := r.Header.Get("X-Peer")
		if id == "" {
			id = "phone"
		}
		return wire.Peer{ID: id, Name: id, Owner: "me", Addr: "addr-" + id}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	t.Cleanup(hs.CloseClientConnections)
	pc := &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.Header.Set("X-Peer", "pc")
		r.URL.Host = strings.TrimPrefix(hs.URL, "http://")
		return http.DefaultTransport.RoundTrip(r)
	})}
	dir, err := os.MkdirTemp("", "workmate-check-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	cfg, _ := json.Marshal(app.Config{Server: "workmate", Name: "pc", Key: "key", Accounts: []agent.Account{{ID: "own", Name: "Home", Kind: wire.Own, Dir: t.TempDir(), URL: model}},
		Folders: []wire.Folder{{Path: folder, Direct: true, Who: map[string]wire.Rule{"own": {Write: wire.Asks, Run: wire.Asks, Net: wire.Asks, Push: wire.Asks}}}}})
	os.WriteFile(filepath.Join(dir, "config.json"), cfg, 0o600)
	core, err := app.Open(app.Options{Dir: dir, Version: "check", Client: pc, Agent: &agent.Host{},
		GitHub: &github.Client{Token: func(context.Context) (string, error) { return "", github.ErrNoSignIn }}})
	if err != nil {
		t.Fatal(err)
	}
	win := httptest.NewServer(core.Window(app.Desktop{LoginURL: func() string { return "" }}))
	t.Cleanup(win.Close)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { core.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		if err := core.LetGo(); err != nil {
			t.Error(err)
		}
	})
	http.Get(hs.URL + "/api/me")
	for core.LinkState() != app.Linked {
		for _, d := range srv.Devices() {
			srv.Approve(d.ID)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return folder, hs.URL, win.URL
}
