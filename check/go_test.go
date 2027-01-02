//go:build check

package check

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// What go.sh leaves behind fills the memory of a computer with /tmp in memory,
// so nothing may stay after a run that worked, failed or was stopped.
func TestGoInAContainerLeavesNothing(t *testing.T) {
	running := func() string {
		out, err := exec.Command("docker", "ps", "-aq", "--filter", "label=workmate-go").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	tmp := t.TempDir()
	run := func(what string) *exec.Cmd {
		c := exec.Command("sh", ours("go.sh"), what)
		c.Env = append(os.Environ(), "TMPDIR="+tmp)
		return c
	}
	before := running()

	c := run("echo x > /tmp/left && go env GOCACHE GOMODCACHE")
	var said strings.Builder
	c.Stderr = &said
	out, err := c.Output()
	if got := strings.Fields(string(out)); err != nil || len(got) != 2 || got[0] != "/root/.cache/go-build" || got[1] != "/go/pkg/mod" {
		t.Fatalf("the caches are not where the volumes are: %q, %v\n%s", out, err, said.String())
	}
	if err := run("echo x > /tmp/left && exit 3").Run(); err == nil || err.(*exec.ExitError).ExitCode() != 3 {
		t.Errorf("a run that failed gave %v, not its own exit code", err)
	}

	c = run("echo started; sleep 300")
	r, _ := c.StdoutPipe()
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(make([]byte, 8)); err != nil {
		t.Fatal(err)
	}
	c.Process.Signal(syscall.SIGTERM)
	c.Wait()

	for end := time.Now().Add(20 * time.Second); running() != before; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("a container stayed: %q, before %q", running(), before)
		}
	}
	if left, _ := os.ReadDir(tmp); len(left) > 0 {
		t.Errorf("left in the folder for temporary files: %v", left)
	}
}
