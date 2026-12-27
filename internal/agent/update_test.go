package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// TestMain lets the test program play Workmate and the agent that is updated.
func TestMain(m *testing.M) {
	asAgent()
	if os.Getenv("CHECK_BUSY_AGENT") != "" {
		busyAgent()
		os.Exit(0)
	}
	mark := os.Getenv("CHECK_UPDATE")
	if mark == "" {
		os.Exit(m.Run())
	}
	if len(os.Args) > 1 && os.Args[1] == "update" {
		f, _ := os.OpenFile(mark, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		f.WriteString("began ")
		time.Sleep(2 * time.Second)
		if _, err := os.Stdout.WriteString("still here\n"); err != nil {
			os.Exit(1)
		}
		f.WriteString("ended ")
		os.Exit(0)
	}
	// Workmate, that closes while the update runs.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for read(mark) == "" {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	self, _ := os.Executable()
	(&Host{Codex: self}).Update(ctx, Account{Kind: wire.OpenAI})
	os.Exit(0)
}

func read(name string) string {
	b, _ := os.ReadFile(name)
	return string(b)
}

func TestUpdateOutlivesWorkmate(t *testing.T) {
	dir := t.TempDir()
	mark := filepath.Join(dir, "mark")
	for _, name := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(name, dir)
	}
	t.Setenv("DISABLE_AUTOUPDATER", "")
	t.Setenv("DISABLE_UPDATES", "")
	t.Setenv("CHECK_UPDATE", mark)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := &Host{Codex: self}
	workmate, err := h.command(context.Background(), Account{Kind: wire.OpenAI})
	if err != nil {
		t.Fatal(err)
	}
	if err := workmate.Run(); err != nil {
		t.Fatal(err)
	}
	if got := read(mark); got != "began " {
		t.Fatalf("Workmate closed, and the update: %q", got)
	}
	// Workmate starts again meanwhile: not a second one at the same time.
	if err := h.Update(context.Background(), Account{Kind: wire.OpenAI}); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if strings.Contains(read(mark), "ended") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got := read(mark); got != "began ended " {
		t.Errorf("the update did not go on by itself: %q", got)
	}
}
