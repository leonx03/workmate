package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// looksAtItself is this program when a command of a session starts it: it writes down
// whether it can tell that.
func looksAtItself(file string) int {
	if os.WriteFile(file+".part", fmt.Append(nil, agent.InSession()), 0o600) != nil || os.Rename(file+".part", file) != nil {
		return 1
	}
	return 0
}

// A command that a session gives to another computer is of a session there too, also
// if the command clears its environment and takes the place of its shell.
func TestACommandFromElsewhereIsOfASession(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, do := range []string{wire.FarRun, wire.FarStart} {
		ways := map[string]string{"as it is": "'%s' look '%s'", "cleared": "exec env -i '%s' look '%s'", "cut loose": "(env -i setsid '%s' look '%s' &)"}
		if runtime.GOOS == "windows" {
			ways = map[string]string{"as it is": "& '%s' look '%s'", "cleared": "Get-ChildItem Env:WORKMATE* | Remove-Item; & '%s' look '%s'",
				"cut loose": "Get-ChildItem Env:WORKMATE* | Remove-Item; Start-Process -WindowStyle Hidden '%s' -ArgumentList 'look','\"%s\"'"}
		}
		for name, command := range ways {
			file := filepath.Join(dir, do+name)
			out, err := carry(t.Context(), do, fmt.Sprintf(command, self, file), dir)
			for range 200 {
				if _, e := os.Stat(file); e == nil {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			if b, _ := os.ReadFile(file); string(b) != "true" {
				t.Errorf("%s, %s: %q; %s %v", do, name, b, out, err)
			}
		}
	}
}
