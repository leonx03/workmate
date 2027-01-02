//go:build check

package check

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/packed"
)

// TestAgentsInTheHolder is TestAgents with the agents in the program that holds them. The time
// to the first answer of each has the start of that program in it, as when a person switched it
// on before the app began.
func TestAgentsInTheHolder(t *testing.T) { agents(t, inHolder(t)) }

// TestAgentsTemporaryFolderInTheHolder is TestAgentsTemporaryFolder with the agents in there.
func TestAgentsTemporaryFolderInTheHolder(t *testing.T) { temporary(t, inHolder(t)) }

// inHolder gives a host the program that holds agents, and looks that all of them started in there.
func inHolder(t *testing.T) func(*testing.T, *agent.Host) {
	program, err := packed.Build("..")
	if err != nil {
		t.Fatal(err)
	}
	job := ""
	if agent.InSession() {
		job = fmt.Sprintf(`Local\workmate-test-%x`, rand.Uint64())
	}
	return func(t *testing.T, h *agent.Host) {
		file := filepath.Join(t.TempDir(), "workmate-holder.exe")
		if err := os.WriteFile(file, program, 0o700); err != nil {
			t.Fatal(err)
		}
		starts := 0
		h.Holder = agent.Holder{On: func() bool { return true }, Sessions: job, Gone: func() {},
			File: func() (string, func(), error) { starts++; return file, func() {}, nil },
			Says: func(why string) {
				if why != "" {
					t.Errorf("an agent did not start in the holder: %s", why)
				}
			}}
		t.Cleanup(func() {
			h.Close()
			if starts != 1 {
				t.Errorf("the holder started %d times", starts)
			}
			for end := time.Now().Add(5 * time.Second); os.Remove(file) != nil; time.Sleep(50 * time.Millisecond) { // Windows keeps it while it runs
				if time.Now().After(end) {
					t.Error("the holder still runs after 5 seconds")
					return
				}
			}
		})
	}
}
