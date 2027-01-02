//go:build check

package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/server"
)

// A person missed a question of a thread, asks the coordinator how things are, presses Ask again in
// the list that shows, and approves the new question there: in a real browser, with a real agent. The
// time that a question waits is short here, so this has a server of its own.
func TestMissedQuestion(t *testing.T) {
	if exec.Command("node", "-e", "require('playwright')").Run() != nil {
		t.Skip("Playwright is not installed")
	}
	folder, phone, _ := small(t, server.NobodyTimes{Wait: 20 * time.Second, Look: 200 * time.Millisecond})
	c := exec.Command("node", ours("page.js"), phone, "missed", "", "", folder)
	c.Env = append(os.Environ(), "SHOTS="+os.Getenv("CHECK_SHOTS"))
	said, err := c.CombinedOutput()
	t.Logf("%s", said)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(folder, "missed.txt")); err != nil || strings.TrimSpace(string(b)) != "once" {
		t.Errorf("the command wrote %q, %v", b, err)
	}
}
