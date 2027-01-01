package desk

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// cannot skips what this computer cannot show. The build machine of GitHub has a
// screen, so there it is a fault: else nobody hears that nothing was checked.
func cannot(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv("GITHUB_ACTIONS") != "" {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}

// TestWindows looks for a real window, if this computer shows any.
func TestWindows(t *testing.T) {
	cmd := exec.Command("notepad.exe")
	if err := cmd.Start(); err != nil {
		cannot(t, "%v", err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	var found []Program
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end) && len(found) == 0; time.Sleep(200 * time.Millisecond) {
		list, err := Programs()
		if err != nil {
			t.Fatal(err)
		}
		found = Pick(list, "notepad")
	}
	if len(found) != 1 {
		cannot(t, "no window of Notepad on this computer: %v", found)
	}
	if !strings.HasSuffix(strings.ToLower(found[0].Path), `notepad.exe`) || found[0].Name == "" {
		t.Errorf("%+v", found[0])
	}
	w, err := Raise(found[0])
	if err != nil {
		cannot(t, "this computer brings no window to the front: %v", err)
	}
	if front, err := Front(); err != nil || front.ID != w.ID || !front.Program.Same(found[0]) || front.Bounds.Width < 50 {
		t.Errorf("in front: %+v, %v, not %+v", front, err, w)
	}
	at, err := At(w.Bounds.X+w.Bounds.Width/2, w.Bounds.Y+w.Bounds.Height/2)
	if err != nil || !at.Program.Same(found[0]) {
		t.Errorf("under its centre: %+v, %v", at, err)
	}
	if in := front(t).Process; in == 0 || in != at.Process {
		t.Errorf("one window, of the processes %d and %d", in, at.Process)
	}
	if !front(t).Of(found[0]) || !at.Of(found[0]) || found[0].Terminal {
		t.Errorf("Notepad is a terminal: %v, %v", front(t).Classes, at.Classes)
	}
	t.Logf("found %s at %+v", found[0].Name, w.Bounds)
}

func front(t *testing.T) Window {
	t.Helper()
	w, err := Front()
	if err != nil {
		t.Error(err)
	}
	return w
}

// TestConsole: the window of a console belongs to the program in it, so its name
// tells nothing.
func TestConsole(t *testing.T) {
	cmd := exec.Command("ping.exe", "-n", "60", "127.0.0.1")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE}
	if err := cmd.Start(); err != nil {
		cannot(t, "%v", err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	seen := []Window{}
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		seen = nil
		for _, w := range tops() {
			x := look(w)
			seen = append(seen, x)
			if !x.Terminal() || !strings.Contains(strings.ToLower(x.Program.Path), "ping") && !strings.Contains(strings.ToLower(x.Program.Path), "terminal") {
				continue
			}
			list, err := Programs()
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range list {
				if p.Same(x.Program) && Allowed(p, "") {
					t.Errorf("%+v can be used", p)
				}
			}
			if x.Of(x.Program) {
				t.Errorf("a step can land in %+v", x)
			}
			t.Logf("a console is %v of %s", x.Classes, x.Program.Path)
			return
		}
	}
	cannot(t, "no window of a console on this computer: %+v", seen)
}

// TestAWindowThatNobodyKnows: Windows tells nothing of one that is not there.
func TestAWindowThatNobodyKnows(t *testing.T) {
	w := look(0)
	if w.Process != 0 || w.Program.Path != "" {
		t.Errorf("%+v", w)
	}
	if d, _ := begin(t, "good"); d.Owns(w) {
		t.Error("it counts as the card")
	}
}

// TestUsed: Windows tells when the mouse or keyboard was used, and that is over.
func TestUsed(t *testing.T) {
	boot := time.Now().Add(-windows.DurationSinceBoot() - time.Second)
	if at := Used(); at.Before(boot) || at.After(time.Now()) {
		t.Errorf("%v, and Windows began at %v", at, boot)
	}
}

// TestTied: what is in the job ends with it, and Windows closes that when
// Workmate is gone.
func TestTied(t *testing.T) {
	d, _ := begin(t, "good")
	d.free()
	select {
	case <-d.gone:
	case <-time.After(5 * time.Second):
		t.Error("it goes on without Workmate")
	}
}

// TestResident: a DeskDive of somebody else would get what Workmate asks.
func TestResident(t *testing.T) {
	if resident() {
		cannot(t, "a DeskDive runs here")
	}
	name, _ := windows.UTF16PtrFromString(`\\.\pipe\deskdive-ipc-test`)
	h, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX, 0, 1, 100, 100, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !resident() {
		t.Error("it is not seen")
	}
	if _, err := Start(t.Context(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Errorf("Workmate starts one beside it: %v", err)
	}
	windows.CloseHandle(h)
	if resident() {
		t.Error("it is still seen")
	}
}

// TestWindowsElevated reads the own process, of which Windows tells it in another way too.
func TestWindowsElevated(t *testing.T) {
	want := windows.GetCurrentProcessToken().IsElevated()
	if got := elevatedOf(uint32(os.Getpid())); got != want || Elevated() != want {
		t.Errorf("this process is of an administrator: %v and %v, not %v", got, Elevated(), want)
	}
	if !elevatedOf(0) || !elevatedOf(3) { // a process never has an odd number
		t.Error("a process that Windows does not tell of counts as an ordinary one")
	}
}
