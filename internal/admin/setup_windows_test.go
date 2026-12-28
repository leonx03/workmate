package admin

import (
	"crypto/ed25519"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// TestForReal sets the helper up on this computer, so it needs a person for the
// prompts of Windows: WORKMATE_ADMIN is the program that was built.
func TestForReal(t *testing.T) {
	helper := os.Getenv("WORKMATE_ADMIN")
	if helper == "" {
		t.Skip("WORKMATE_ADMIN is not set")
	}
	if windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("this has to start without the rights of an administrator")
	}
	exe, _ := os.Executable()
	pub, key, _ := ed25519.GenerateKey(nil)
	if err := Ready(exe, pub); !errors.Is(err, ErrNotSet) {
		t.Fatalf("there is a helper already: %v", err)
	}
	if err := Setup(helper, exe, pub); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := Remove(helper); err != nil {
			t.Error(err)
		}
		dir, _ := place()
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) || known() {
			t.Errorf("something is left: %v, task %v", err, known())
		}
	}()
	if err := Ready(exe, pub); err != nil {
		t.Fatal(err)
	}
	for i := range 2 { // the second time right after the first
		h, err := Start(t.Context(), key)
		if err != nil {
			t.Fatal(i, err)
		}
		text, err := h.Run(t.Context(), Task{"s1", "whoami /groups", `C:\`})
		if err != nil || !strings.Contains(text, "S-1-16-12288") {
			t.Errorf("no rights of an administrator: %v\n%s", err, text)
		}
		name, _ := windows.UTF16PtrFromString(pipeName)
		if p, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX, 0, windows.PIPE_UNLIMITED_INSTANCES, 512, 512, 0, nil); err == nil {
			windows.CloseHandle(p)
			t.Error("a program without those rights can sit on the pipe")
		}
		h.Close()
	}
	if list, err := Log(9); err != nil || len(list) != 2 {
		t.Errorf("log: %+v, %v", list, err)
	}
	dir, _ := place()
	for _, name := range []string{program, settings, logged} {
		if f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY, 0); err == nil {
			f.Close()
			t.Error("a program without those rights can write " + name)
		}
	}
	if f, err := os.Create(filepath.Join(dir, "x.dll")); err == nil {
		f.Close()
		t.Error("a program without those rights can put a file beside the helper")
	}
	tasks, _ := system("schtasks.exe")
	if exec.Command(tasks, "/change", "/tn", task, "/tr", "cmd.exe").Run() == nil {
		t.Error("a program without those rights can change the task")
	}
	if exec.Command(tasks, "/delete", "/f", "/tn", task).Run() == nil {
		t.Error("a program without those rights can take the task away")
	}
}
