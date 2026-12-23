package desk

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// TestWindows looks for a real window, if this computer shows any.
func TestWindows(t *testing.T) {
	cmd := exec.Command("notepad.exe")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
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
		t.Skipf("no window of Notepad on this computer: %v", found)
	}
	if !strings.HasSuffix(strings.ToLower(found[0].Path), `notepad.exe`) || found[0].Name == "" {
		t.Errorf("%+v", found[0])
	}
	w, err := Raise(found[0])
	if err != nil {
		t.Skipf("this computer brings no window to the front: %v", err)
	}
	if front, err := Front(); err != nil || front.ID != w.ID || !front.Program.Same(found[0]) || front.Bounds.Width < 50 {
		t.Errorf("in front: %+v, %v, not %+v", front, err, w)
	}
	at, err := At(w.Bounds.X+w.Bounds.Width/2, w.Bounds.Y+w.Bounds.Height/2)
	if err != nil || !at.Program.Same(found[0]) {
		t.Errorf("under its centre: %+v, %v", at, err)
	}
	t.Logf("found %s at %+v", found[0].Name, w.Bounds)
}

// TestResident: a DeskDive of somebody else would get what Workmate asks.
func TestResident(t *testing.T) {
	if resident() {
		t.Skip("a DeskDive runs here")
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
