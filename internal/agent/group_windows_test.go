package agent

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"testing"

	"github.com/leonx03/workmate/internal/memory"
	"golang.org/x/sys/windows"
)

// Windows itself refuses an agent more memory than its limit.
func TestWindowsHoldsTheLimit(t *testing.T) {
	const chunk = 256 << 20
	if os.Getenv("WORKMATE_TEST_GREEDY") != "" {
		bufio.NewReader(os.Stdin).ReadString('\n')
		n := 0
		for n < 1024 { // only reserved and never used, so this costs the computer little
			if _, err := windows.VirtualAlloc(0, chunk, windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE); err != nil {
				break
			}
			n++
		}
		fmt.Println(n)
		bufio.NewReader(os.Stdin).ReadString('\n')
		os.Exit(0)
	}
	m, err := memory.Now()
	if err != nil {
		t.Fatal(err)
	}
	limit := max(m.Total/2, 4<<30)
	c := exec.Command(os.Args[0], "-test.run", "^TestWindowsHoldsTheLimit$")
	c.Env = append(os.Environ(), "WORKMATE_TEST_GREEDY=1")
	in, _ := c.StdinPipe()
	out, _ := c.StdoutPipe()
	g := newGroup(c, "")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	g.started()
	defer func() { g.kill(); c.Wait() }()
	fmt.Fprintln(in)
	n := 0
	fmt.Fscan(bufio.NewReader(out), &n)
	got := uint64(n) * chunk
	use := used(map[string]*group{"s": g})["s"]
	t.Logf("limit %d MB, got %d MB, use %d MB, free %d MB", limit>>20, got>>20, use>>20, m.Free>>20)
	if got == 0 || got > limit || got < min(limit, m.Free)/2 {
		t.Errorf("it got %d MB", got>>20)
	}
	if use < got {
		t.Errorf("it counts as %d MB", use>>20)
	}
}
