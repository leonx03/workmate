package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// A script goes by the exit codes, so they stay as they are.
func TestExitCodesOfAnUpdate(t *testing.T) {
	dir, err := os.MkdirTemp("", "wm") // the path of a socket may not be long
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	run := func(want int, says string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		if got := server.UpdateCommand(socket(dir), args, &out); got != want || !strings.Contains(out.String(), says) {
			t.Errorf("%q: %d %q, want %d %q", args, got, &out, want, says)
		}
	}
	run(5, "does not answer", "prepare")
	srv, err := server.New(server.Options{Dir: t.TempDir(), HostOK: func(string) bool { return true }, Identify: func(*http.Request) (wire.Peer, error) { return wire.Peer{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	ln, err := net.Listen("unix", socket(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go http.Serve(ln, adminHandler(srv))
	run(2, "no such computer", "prepare")
	run(2, "no such computer", "prepare", "pc")
	run(2, "no update", "cancel")
	run(2, "waits for", "stop", "x")
	run(2, "not ready", "quit")
	run(1, `"phase": ""`, "status")
	run(1, "No update", "wait")
	run(2, "update prepare", "nonsense")
}

func TestWhatAnUpdateShows(t *testing.T) {
	x := server.UpdateState{Phase: wire.UpdateGathering, Code: server.UpdateChoose, Computer: "pc", Steps: []server.UpdateStep{
		{Step: wire.Step{ID: "a1", Kind: wire.StepBackground, Text: "make\nserve", Since: 1}, Title: "The \x1b[31mshop", Long: true},
		{Step: wire.Step{ID: "b2", Kind: wire.StepHelper, Session: "s", Asked: "s", Said: wire.LookWorks, Why: "half\nway"}},
		{Step: wire.Step{ID: "c3", Kind: wire.StepHelper, Session: "s", Asked: "boss"}}},
		Went: []server.UpdateWent{{Title: "One", State: "not", Why: "stopped"}}}
	got := x.Text()
	for _, want := range []string{"update stop ID", `"pc" is off`, `a1  background in "The \x1b[31mshop": "make\nserve"`, `"One": does not go on: stopped`,
		`its session says works: "half\nway"`, `the session that leads it says nothing clear: ""`} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is not in %q", want, got)
		}
	}
}

// The server from before this one can still be ending. One that goes on is no reason to
// wait for ever.
func TestWaitsForTheServerBeforeIt(t *testing.T) {
	was := patience
	defer func() { patience = was }()
	opt := server.Options{Dir: t.TempDir()}
	first, err := server.New(opt)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	patience = 300 * time.Millisecond
	if _, err := open(context.Background(), opt); !errors.Is(err, store.ErrTaken) || !strings.Contains(err.Error(), "another Workmate server uses this folder") {
		t.Errorf("while the first goes on: %v", err)
	}
	patience = time.Minute
	time.AfterFunc(300*time.Millisecond, first.Close)
	second, err := open(context.Background(), opt)
	if err != nil {
		t.Fatalf("after the first ended: %v", err)
	}
	defer second.Close()
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if _, err := open(ctx, opt); !errors.Is(err, store.ErrTaken) {
		t.Errorf("when it has to stop itself: %v", err)
	}
}
