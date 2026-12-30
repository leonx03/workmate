package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// An app in a test starts no update of a real agent. That would go on after the test, and
// put a whole new one in the home folder that the test just took away.
func TestNoTestUpdatesAnAgent(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} { // an update that runs already is known there
		t.Setenv(name, dir)
	}
	program, text := filepath.Join(dir, "claude"), "#!/bin/sh\n: > \"$0.ran\"\n"
	if runtime.GOOS == "windows" {
		program, text = program+".bat", "@type nul > \"%~f0.ran\"\r\n"
	}
	if err := os.WriteFile(program, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
	update := func() (ran bool) {
		t.Helper()
		if err := (&agent.Host{Claude: program}).Update(t.Context(), agent.Account{Kind: wire.Claude}); err != nil {
			t.Fatal(err)
		}
		return there(program + ".ran")
	}
	if update() {
		t.Error("a test updates the agents of this computer")
	}
	t.Setenv("DISABLE_UPDATES", "")
	t.Setenv("DISABLE_AUTOUPDATER", "")
	if !update() {
		t.Error("the test proves nothing: nothing ran where updates are on")
	}
}
