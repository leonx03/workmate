package app

import (
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// Commands that sessions use every day, in auto mode directly on the computer.
// Each line has what happens now, what happened before there were rules for
// deleting, and the rule if it asks since then:
//
//  1. outside its own copy, or outside the linked folder of a session there, and
//     not in the folder for temporary files, or all of that at once
//  2. in the linked folder, no folder that programs make and git ignores
//  3. a stash or a branch by force, that all copies share
//
// and "git" if it takes away the .git of the folder where the session works.
//
//go:embed testdata/everyday.txt
var everyday string

func TestEverydayCommands(t *testing.T) {
	t.Run("temporary files elsewhere", func(t *testing.T) { testEveryday(t, false) })
	t.Run("all among temporary files", func(t *testing.T) { testEveryday(t, true) })
}

func testEveryday(t *testing.T, among bool) {
	a, dir, _ := direct(t)
	if err := a.Change("me", true, false, onward(dir)...); err != nil {
		t.Fatal(err)
	}
	home := filepath.Dir(dir)
	temp := ownTemp(t, home)
	if among {
		temp = setTemp(t, home)
	}
	copy := folder(t, dir, ".workmate", "one")
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "first")
	gitIn(t, dir, "worktree", "add", "-q", "-b", "workmate/one", copy)
	put := func(parts ...string) {
		p := filepath.Join(parts...)
		folder(t, filepath.Dir(p))
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, top := range []string{dir, copy, filepath.Join(dir, ".workmate", "two")} {
		for _, f := range []string{"src/x", "docs/x", "notes.txt", "x.log", "web/src/x", "web/dist/x", "web/node_modules/a/x", "build/x", "dist/x", "out/x", "tmp/x", "data/x", ".cache/x", ".venv/lib/x", "node_modules/a/x", "coverage/x"} {
			put(top, f)
		}
	}
	put(temp, "try", "build", "x")
	put(temp, "claude-1000", "x", "0a1b2c3d-1111-4222-8333-0123456789ac", "scratchpad", "x")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("build/\ndist/\nout/\ntmp/\ndata/\n.cache/\n.venv/\nnode_modules/\ncoverage/\n__pycache__/\n.workmate/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	count, power, all, more, fewer := map[string]int{}, false, 0, 0, 0
	for _, line := range strings.Split(strings.ReplaceAll(everyday, "\r\n", "\n"), "\n") {
		if where, ok := strings.CutPrefix(line, "# "); ok {
			power = strings.HasSuffix(where, "PowerShell")
			a.works.change("s", func(w *work) {
				if w.Dir = copy; strings.HasPrefix(where, "linked folder") {
					w.Dir = ""
				}
			})
			continue
		}
		result, command, ok := strings.Cut(line, " | ")
		if !ok || among && strings.Contains(command, "/other") { // there that is a temporary file
			continue
		}
		say := strings.Fields(result)
		short := filepath.ToSlash(temp)
		if runtime.GOOS == "windows" && !power { // Git Bash has that name for it too
			short = "/tmp"
		}
		command = strings.NewReplacer(`⏎`, "\n", "COPY", filepath.ToSlash(copy), "WORK", filepath.ToSlash(dir), "/tmp", short).Replace(command)
		got := a.decide("s", agent.Action{What: wire.Run, Command: command, Power: power})
		if os.Getenv("WORKMATE_SHOW") != "" {
			t.Logf("%s | %s", got, line)
			continue
		}
		if got != map[string]string{"goes": wire.Yes, "asks": wire.Asks}[say[0]] {
			t.Errorf("%s, want %s (PowerShell: %v): %s", got, say[0], power, command)
		}
		all++
		if say[0] == "asks" && say[1] == "went" {
			if more++; len(say) != 3 {
				t.Errorf("no rule says why this asks: %s", command)
			} else {
				count[say[2]]++
			}
		} else if say[0] == "goes" && say[1] == "asked" {
			fewer++
		}
	}
	t.Logf("%d commands: %d ask that did not %v, %d go that asked", all, more, count, fewer)
}
