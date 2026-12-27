package app

import (
	"path/filepath"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// TestAWrittenFileIsOnlyLookedAtWhenAllowed: a command that writes a file is judged by
// the same rule for the network as anything else.
func TestAWrittenFileIsOnlyLookedAtWhenAllowed(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	w := atWork(a, dir, true)
	opened := opensNothing(t)
	linkedAs(a, `P:\shop`, wire.Rule{Use: wire.Asks, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes})
	was, n := writtenBy, 0
	t.Cleanup(func() { writtenBy = was })
	writtenBy = func(command string, at kinds.Where) (string, []string, bool) {
		n++
		if at.Look == nil || at.Look(`P:\shop\x.txt`) || !at.Look(filepath.Join(dir, "x.txt")) {
			t.Error("it does not know where it may look")
		}
		return was(command, at)
	}
	for path, plain := range map[string]bool{`P:/shop/x.txt`: false, "x.txt": true} {
		act := agent.Action{What: wire.Run, Command: "echo 'gh pr merge 3' > " + path, Now: dir}
		if got := a.unwritten("s", w, act); (got.Command != act.Command) != plain {
			t.Errorf("%s: judged as %q", path, got.Command)
		}
		if got, want := a.decide("s", act), map[bool]string{true: wire.Yes, false: wire.Asks}[plain]; got != want {
			t.Errorf("%s: %s, not %s", path, got, want)
		}
	}
	if list := opened(); n == 0 || len(list) > 0 {
		t.Errorf("%d times, opened %q", n, list)
	}
}
