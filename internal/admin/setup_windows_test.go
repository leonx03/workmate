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

// Nobody else on the computer can read what comes in the folder of the helper.
func TestOthersCannotReadTheLog(t *testing.T) {
	dir := t.TempDir()
	me, err := mySID()
	if err != nil {
		t.Fatal(err)
	}
	early := filepath.Join(dir, "early.txt") // one that was there before the setup
	if err := os.WriteFile(early, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Making the administrators its owner takes their rights; TestForReal does that.
	if err := shut(dir, me, false); err != nil {
		t.Fatal(err)
	}
	// An administrator may write there. The checks at GitHub run as one.
	if err := os.WriteFile(filepath.Join(dir, logged), []byte("x"), 0o644); err == nil && !windows.GetCurrentProcessToken().IsElevated() {
		t.Error("the user can write there")
	}
	if b, err := os.ReadFile(early); err != nil || string(b) != "x" {
		t.Errorf("the user cannot read there: %v", err)
	}
	// Windows writes a well-known user in another way than its number.
	reads, err := windows.SecurityDescriptorFromString("D:(A;;0x1200a9;;;" + me + ")")
	if err != nil {
		t.Fatal(err)
	}
	mine := strings.TrimPrefix(reads.String(), "D:(A;;")
	for _, name := range []string{dir, early} {
		sd, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		if s := sd.String(); strings.Count(s, "(") != 3 || !strings.Contains(s, mine) || !strings.Contains(s, ";;;BA)") || !strings.Contains(s, ";;;SY)") {
			t.Errorf("who may what with %s: %s", name, s)
		}
	}
	// So that it can be taken away.
	open, _ := windows.SecurityDescriptorFromString("D:(A;OICI;FA;;;" + me + ")")
	dacl, _, _ := open.DACL()
	windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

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
	b, err := os.ReadFile(helper)
	if err != nil {
		t.Fatal(err)
	}
	Mark = MarkOf(b)
	defer func() { Mark = "" }()
	if err := Setup(helper, t.TempDir(), exe, pub); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := Remove(helper, t.TempDir()); err != nil {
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
	for _, name := range []string{"", program, settings, logged} { // another user of this computer may not read the log
		sd, err := windows.GetNamedSecurityInfo(filepath.Join(dir, name), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
		if err != nil {
			t.Error(err)
		} else if s := sd.String(); !strings.HasPrefix(s, "O:BA") || strings.Contains(s, ";;;BU)") || strings.Contains(s, ";;;WD)") || strings.Contains(s, ";;;AU)") {
			t.Errorf("who may what with %q: %s", name, s)
		}
	}
	tasks, _ := system("schtasks.exe")
	if exec.Command(tasks, "/change", "/tn", task, "/tr", "cmd.exe").Run() == nil {
		t.Error("a program without those rights can change the task")
	}
	if exec.Command(tasks, "/delete", "/f", "/tn", task).Run() == nil {
		t.Error("a program without those rights can take the task away")
	}
}
