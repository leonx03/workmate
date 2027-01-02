package agent

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// Right after the start of a program Linux can show nothing of its environment yet, and
// that is where the mark of an agent stands. It counts and ends all the same.
func TestAnAgentThatOnlyJustStarted(t *testing.T) {
	for range 200 {
		c := exec.Command(thisProgram(), "-test.run", "^TestAProcess$")
		c.Env = append(os.Environ(), "WORKMATE_TEST_PROCESS=deaf")
		g := newGroup(c, "test")
		if err := g.start(); err != nil {
			t.Fatal(err)
		}
		pid := c.Process.Pid
		if n, ok := g.memory(); !ok || n == 0 {
			t.Errorf("it uses %d, %v", n, ok)
		}
		if in, ok := g.programs(); !ok || !in[pid] {
			t.Errorf("it runs %v, %v", in, ok)
		}
		g.kill()
		over := make(chan exit, 1)
		go func() { over <- g.wait() }()
		select {
		case <-over:
		case <-time.After(5 * time.Second):
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("it was not ended")
		}
	}
}
