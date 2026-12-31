package admin

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Here says whether this system can have the helper.
const Here = true

const (
	task     = `\Workmate\Admin`
	program  = "workmate-admin.exe"
	settings = "setup.json"
	logged   = "log.jsonl"
	// How setup and remove end, for the app that started them.
	exitFailed  = 1
	exitNoAdmin = 3
)

var (
	shell32      = windows.NewLazySystemDLL("shell32.dll")
	shellExecute = shell32.NewProc("ShellExecuteExW")
)

// place is the folder of the helper. It comes from Windows and not from a variable,
// which any program can set for what it starts.
func place() (string, error) {
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	return filepath.Join(files, "Workmate Admin"), err
}

// Folder is that place, or nothing if Windows does not say it. The log in it can hold a
// password that stood in a command.
func Folder() string {
	dir, err := place()
	if err != nil {
		return ""
	}
	return dir
}

func system(name string) (string, error) {
	dir, err := windows.GetSystemDirectory()
	return filepath.Join(dir, name), err
}

// approved reads what a person approved at the setup.
func approved() (conf, error) {
	var c conf
	dir, err := place()
	if err != nil {
		return c, err
	}
	b, err := os.ReadFile(filepath.Join(dir, settings))
	if errors.Is(err, os.ErrNotExist) {
		return c, ErrNotSet
	} else if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("what the helper was set up with cannot be read: %w", err)
	}
	return c, nil
}

// Ready says whether the helper is set up, by this version, for this program and key.
func Ready(app string, key ed25519.PublicKey) error {
	c, err := approved()
	if err == nil && (c.Version != Version || !strings.EqualFold(c.App, app) || !key.Equal(ed25519.PublicKey(c.Key))) {
		return ErrOld
	}
	return err
}

// Setup asks a person, through the prompt of Windows, to set the helper up. app is the
// program that may use it and key what it signs with. The helper has to be the one that
// belongs to this app, see Mark. It is started from a folder of its own in dir.
func Setup(helper, dir, app string, key ed25519.PublicKey) error {
	b, err := matching(helper, Mark)
	if err != nil {
		return err
	}
	me, err := mySID()
	if err != nil {
		return err
	}
	return starts(dir, b, func(file string) error {
		return elevates(file, "setup", me, app, base64.StdEncoding.EncodeToString(key))
	})
}

// Remove takes the helper, its task and its log away, after the same prompt.
func Remove(helper, dir string) error {
	at, err := place()
	if err != nil {
		return err
	}
	b, err := removes(helper, filepath.Join(at, program))
	if err != nil {
		return err
	}
	return starts(dir, b, func(file string) error { return elevates(file, "remove") })
}

// removes gives the program that takes the helper away: the one of this app, or else the
// one that was set up. A person approved that one, and it lies where only an administrator
// can write. So an app of another version can still take it away.
func removes(helper, placed string) ([]byte, error) {
	b, err := matching(helper, Mark)
	if err == nil {
		return b, nil
	}
	if own, e := readMost(placed); e == nil {
		return own, nil
	}
	return nil, err
}

func mySID() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}

// elevates is elevated. A test has another function here, so that Windows asks nobody.
var elevates = elevated

// elevated starts a program as administrator and waits for it. Windows asks a person.
func elevated(file string, args ...string) error {
	for i, a := range args {
		args[i] = syscall.EscapeArg(a)
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	name, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(strings.Join(args, " "))
	if err != nil {
		return err
	}
	x := struct {
		size     uint32
		mask     uint32
		window   windows.HWND
		verb     *uint16
		file     *uint16
		params   *uint16
		dir      *uint16
		show     int32
		app      windows.Handle
		list     uintptr
		class    *uint16
		classKey windows.Handle
		hot      uint32
		icon     windows.Handle
		process  windows.Handle
	}{mask: 0x40 | 0x100, verb: verb, file: name, params: line} // keep the process, and do not return before it is there
	x.size = uint32(unsafe.Sizeof(x))
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil {
		defer windows.CoUninitialize()
	}
	if ok, _, err := shellExecute.Call(uintptr(unsafe.Pointer(&x))); ok == 0 {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return ErrRefused
		}
		return fmt.Errorf("Windows does not start %s as administrator: %w", filepath.Base(file), err)
	}
	if x.process == 0 {
		return errors.New("Windows does not say how the setup went")
	}
	defer windows.CloseHandle(x.process)
	if s, err := windows.WaitForSingleObject(x.process, 60_000); err != nil || s != windows.WAIT_OBJECT_0 {
		return errors.New("the setup of the helper did not finish within a minute")
	}
	var code uint32
	if err := windows.GetExitCodeProcess(x.process, &code); err != nil {
		return err
	}
	switch code {
	case 0:
		return nil
	case exitNoAdmin:
		return ErrNoAdmin
	}
	return errors.New("the setup of the helper did not work")
}

// Main is the program of the helper. It returns how it ended.
func Main(args []string) int {
	var err error
	switch {
	case !windows.GetCurrentProcessToken().IsElevated():
		return exitNoAdmin
	case len(args) == 4 && args[0] == "setup":
		err = install(args[1], args[2], args[3])
	case len(args) == 1 && args[0] == "remove":
		err = uninstall()
	case len(args) == 1 && args[0] == "serve":
		err = serveHere()
	default:
		err = errors.New("this program is started by Workmate")
	}
	switch {
	case errors.Is(err, ErrNoAdmin):
		return exitNoAdmin
	case err != nil:
		fmt.Fprintln(os.Stderr, err)
		return exitFailed
	}
	return 0
}

// install puts the helper in its place and makes the task that starts it.
func install(user, app, key string) error {
	// Somebody else can sign in at the prompt. Then the helper would run as them.
	if me, err := mySID(); err != nil {
		return err
	} else if me != user {
		return ErrNoAdmin
	}
	pub, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("that is not a key")
	}
	if !filepath.IsAbs(app) {
		return errors.New("the program that may ask needs its full path")
	}
	dir, err := place()
	if err != nil {
		return err
	}
	if err := stop(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := shut(dir, user, true); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	to := filepath.Join(dir, program)
	if !strings.EqualFold(self, to) {
		if err := copyFile(self, to); err != nil {
			return err
		}
	}
	// Last, because it says that the helper is there.
	if err := makeTask(dir, user, to); err != nil {
		return err
	}
	b, err := json.Marshal(conf{Version: Version, User: user, App: app, Key: pub})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, settings), b, 0o644)
}

// shut leaves the folder to administrators. The user of the setup may read in it and
// start the helper. Others may not even read: there can be a password in a command, and
// so in the log. All that comes in it later gets the same.
func shut(dir, user string, owner bool) error {
	sd, err := windows.SecurityDescriptorFromString("O:BAD:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)(A;OICI;0x1200a9;;;" + user + ")")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	what := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	var who *windows.SID
	if owner { // an owner may change who may what
		if who, _, err = sd.Owner(); err != nil {
			return err
		}
		what |= windows.OWNER_SECURITY_INFORMATION
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, what, who, nil, dacl, nil); err != nil {
		return fmt.Errorf("the folder of the helper cannot be closed for others: %w", err)
	}
	return nil
}

func uninstall() error {
	dir, err := place()
	if err != nil {
		return err
	}
	if err := stop(); err != nil {
		return err
	}
	if known() {
		if _, err := schtasks("/delete", "/f", "/tn", task); err != nil {
			return err
		}
	}
	return os.RemoveAll(dir)
}

func known() bool {
	_, err := schtasks("/query", "/tn", task)
	return err == nil
}

// stop ends a helper that runs, and waits until its file is free.
func stop() error {
	if !known() {
		return nil
	}
	schtasks("/end", "/tn", task) // it fails if it does not run
	dir, err := place()
	if err != nil {
		return err
	}
	for range 50 {
		f, err := os.OpenFile(filepath.Join(dir, program), os.O_RDWR, 0)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			f.Close()
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("the helper does not stop")
}

func copyFile(from, to string) error {
	r, err := os.Open(from)
	if err != nil {
		return err
	}
	defer r.Close()
	w, err := os.Create(to)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r)
	return errors.Join(err, w.Close())
}

// schtasks runs the program of Windows for tasks, by its full path.
func schtasks(args ...string) (string, error) {
	exe, err := system("schtasks.exe")
	if err != nil {
		return "", err
	}
	c := exec.Command(exe, args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	out, err := c.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("the task for the helper: %s: %w", strings.TrimSpace(strings.ToValidUTF8(string(out), "?")), err)
	}
	return string(out), nil
}

// makeTask makes the task without a trigger, for one user, with the highest rights.
func makeTask(dir, user, exe string) error {
	esc := func(s string) string {
		var b bytes.Buffer
		xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	text := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
<RegistrationInfo><Description>Runs commands with administrator rights for Workmate, while a person has that switched on.</Description></RegistrationInfo>
<Principals><Principal id="user"><UserId>` + esc(user) + `</UserId><LogonType>InteractiveToken</LogonType><RunLevel>HighestAvailable</RunLevel></Principal></Principals>
<Settings><MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy><DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries><StopIfGoingOnBatteries>false</StopIfGoingOnBatteries><AllowStartOnDemand>true</AllowStartOnDemand><ExecutionTimeLimit>PT0S</ExecutionTimeLimit><Priority>5</Priority></Settings>
<Actions Context="user"><Exec><Command>` + esc(`"`+exe+`"`) + `</Command><Arguments>serve</Arguments></Exec></Actions>
</Task>`
	var b bytes.Buffer
	b.Write([]byte{0xff, 0xfe})
	binary.Write(&b, binary.LittleEndian, utf16.Encode([]rune(text)))
	file := filepath.Join(dir, "task.xml")
	if err := os.WriteFile(file, b.Bytes(), 0o644); err != nil {
		return err
	}
	defer os.Remove(file)
	_, err := schtasks("/create", "/f", "/tn", task, "/xml", file)
	return err
}
