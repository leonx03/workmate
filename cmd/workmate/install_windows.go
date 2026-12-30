package main

import (
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"time"
	"unsafe"

	"github.com/leonx03/workmate/internal/admin"
	"github.com/leonx03/workmate/internal/app"
	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// first does what comes before there is an app: the question of the first install, taking the
// program away again, or waiting for the one that asked. It reports whether that was all.
func first(args []string, data string) (bool, error) {
	self, err := os.Executable()
	if err != nil {
		return false, nil // then it opens as ever
	}
	removes := slices.Equal(args, []string{removeArg})
	p, err := here(data)
	if err != nil {
		if removes {
			return true, err
		}
		return false, nil // it can open without them
	}
	switch {
	case removes:
		p.leaves(self)
		return true, nil
	case slices.Equal(args, []string{openArg}):
		waits(os.Stdin, 30*time.Second)
	case p.asks(self, os.Getenv("WORKMATE_DIR")):
		return true, p.question(self)
	}
	return false, nil
}

// here is the place on this computer.
func here(data string) (*place, error) {
	programs, err1 := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DONT_VERIFY)
	menu, err2 := windows.KnownFolderPath(windows.FOLDERID_Programs, windows.KF_FLAG_DONT_VERIFY)
	if err := errors.Join(err1, err2); err != nil {
		return nil, err
	}
	return &place{dir: filepath.Join(programs, "Programs", "Workmate"), data: data, sys: realSystem{filepath.Join(menu, "Workmate.lnk")}, copy: copyWhole, from: builtFrom}, nil
}

// installs is the row in Settings, or nothing.
func installs(data string) *app.Installs {
	self, err1 := os.Executable()
	p, err2 := here(data)
	if errors.Join(err1, err2) != nil {
		return nil
	}
	return p.row(self, os.Getenv("WORKMATE_DIR"))
}

// question is a window with nothing but the question. No settings are opened or made, and
// nothing is asked of a network. Who closes it is asked again the next time.
func (p *place) question(self string) error {
	var ui *application.App
	var window *application.WebviewWindow
	then := func(program string, after time.Duration) error {
		if err := opens(program); err != nil {
			return err
		}
		time.AfterFunc(after, func() { ui.Quit() })
		return nil
	}
	ui = application.New(application.Options{
		Name: "Workmate", Description: "Your AI sessions, on every device", Icon: icon,
		Assets: application.AssetOptions{DisableLogging: true, Handler: app.Placing{
			Place: p.dir,
			Install: func() error {
				if err := p.install(self); err != nil {
					return err
				}
				if err := then(p.program(), 1500*time.Millisecond); err != nil { // time to read what it says
					return errors.New("Workmate is installed, but Windows did not open it: " + err.Error() + ". Close this window and open it from the Start menu")
				}
				return nil
			},
			Open: func() error { return then(self, 300*time.Millisecond) },
		}.Window()},
		SingleInstance: &application.SingleInstanceOptions{UniqueID: instance,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { window.Show(); window.Focus() }},
	})
	window = ui.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "Workmate", Width: 640, Height: 480, MinWidth: 360, MinHeight: 480, URL: "/",
		BackgroundColour: application.NewRGB(11, 34, 39),
	})
	return ui.Run()
}

// leaves asks once whether the program may go, and says where the rest stays.
func (p *place) leaves(self string) {
	say := func(text string, how uint32) int32 {
		to, _ := windows.UTF16PtrFromString(text)
		title, _ := windows.UTF16PtrFromString("Workmate")
		n, _ := windows.MessageBox(0, to, title, how|windows.MB_SETFOREGROUND)
		return n
	}
	const ok = 1 // IDOK
	err := p.mayLeave(self)
	if err == nil {
		if say(p.stays(), windows.MB_OKCANCEL|windows.MB_ICONQUESTION) != ok {
			return
		}
		if err = p.mayLeave(self); err == nil { // it can be opened while the question stood there
			os.Chdir(os.TempDir()) // Windows keeps the folder in which a program runs
			err = p.remove(shift)
		}
	}
	if err != nil {
		say(err.Error(), windows.MB_OK|windows.MB_ICONWARNING)
	}
}

// shift takes the program that runs out of its place. Windows lets nobody delete it, but it
// can get another name. It goes to the folder for temporary files, where a program of Windows
// deletes it as soon as this one has ended. If that fails, Windows clears that folder itself.
func shift(program string) error {
	name := "workmate-removed-" + rand.Text() + ".exe"
	to := filepath.Join(os.TempDir(), name)
	if err := os.Rename(program, to); err != nil {
		// That folder can be on another disk. This one is beside the place.
		to = filepath.Join(filepath.Dir(filepath.Dir(program)), name)
		if err := os.Rename(program, to); err != nil {
			return err
		}
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil
	}
	// The path is in a variable, so nothing in it can be a command. set /p waits for the end
	// of the input, which is that of this program; the pings are a second each.
	c := exec.Command(filepath.Join(system, "cmd.exe"))
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW,
		CmdLine: `cmd.exe /d /v:off /s /c "set /p x=& for /l %i in (1,1,20) do @if exist "%WORKMATE_REMOVED%" (del /f /q "%WORKMATE_REMOVED%" & if exist "%WORKMATE_REMOVED%" "` + filepath.Join(system, "ping.exe") + `" -n 2 127.0.0.1)"`}
	c.Env = append(os.Environ(), "WORKMATE_REMOVED="+to)
	c.Dir = system
	in, err := c.StdinPipe()
	if err == nil && c.Start() == nil {
		held = append(held, in)
	}
	return nil
}

// realSystem is Windows itself, for the one user.
type realSystem struct{ menu string } // the file in the Start menu

func (realSystem) Set(key string, values map[string]any) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	for name, v := range values {
		switch v := v.(type) {
		case string:
			err = errors.Join(err, k.SetStringValue(name, v))
		case int:
			err = errors.Join(err, k.SetDWordValue(name, uint32(v)))
		}
	}
	return err
}

func (realSystem) Unset(key string) error {
	if err := registry.DeleteKey(registry.CURRENT_USER, key); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func (realSystem) Has(key string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE)
	if err == nil {
		k.Close()
	}
	return err == nil
}

func (realSystem) Get(key, name string) string {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	text, kind, err := k.GetStringValue(name)
	if err != nil {
		return ""
	}
	if kind == registry.EXPAND_SZ {
		return expanded(text)
	}
	return text
}

// expanded fills in what stands between two percent signs, such as %LocalAppData%.
func expanded(text string) string {
	if full, err := registry.ExpandString(text); err == nil {
		return full
	}
	return text
}

// Open looks for the mark by which Wails knows that one runs already.
func (realSystem) Open() bool {
	name, err := windows.UTF16PtrFromString("wails-app-" + instance + "-sim")
	if err != nil {
		return false
	}
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, name)
	if err == nil {
		windows.CloseHandle(h)
	}
	return err == nil
}

func (realSystem) Admin() bool { return !errors.Is(admin.Ready("", nil), admin.ErrNotSet) }

func (s realSystem) NoMenu() error { return gone(s.menu) }

func (s realSystem) Menu(program string) error {
	if err := os.MkdirAll(filepath.Dir(s.menu), 0o755); err != nil {
		return err
	}
	return writeLink(s.menu, program)
}

func (s realSystem) Opens() string {
	program, err := readLink(s.menu)
	if err == nil && program == "" {
		return "something that is not a program" // such as a page or an app of the Store
	}
	return expanded(program)
}

var (
	createInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	shellLink      = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	isShellLink    = windows.GUID{Data1: 0x000214f9, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}} // IShellLinkW
	isPersistFile  = windows.GUID{Data1: 0x0000010b, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}} // IPersistFile
)

// object is one of COM: its first word leads to its methods.
type object struct{ methods *[32]uintptr }

// A pointer that goes along as a number has to stay where it is until Windows wrote there.
//
//go:uintptrescapes
func (o *object) call(n int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(o.methods[n], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(r) < 0 {
		return syscall.Errno(uint32(r))
	}
	return nil
}

// Where the methods stand, in the order of Windows: of each object, of a shortcut, and of its file.
const (
	toQuery, toRelease             = 0, 2
	toGetPath, toSetDir, toSetIcon = 3, 9, 17
	toSetPath                      = 20
	toLoad, toSave                 = 5, 6
)

// shortcut does something with one, and with its file. Only Windows itself knows the form.
func shortcut(do func(link, disk *object) error) error {
	done := make(chan error)
	go func() {
		runtime.LockOSThread() // it ends with this, so what COM sets there touches nothing else
		done <- withLink(do)
	}()
	return <-done
}

func withLink(do func(link, disk *object) error) error {
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(windows.S_FALSE) {
		return err
	}
	defer windows.CoUninitialize()
	var link, disk *object
	if r, _, _ := createInstance.Call(uintptr(unsafe.Pointer(&shellLink)), 0, 1, uintptr(unsafe.Pointer(&isShellLink)), uintptr(unsafe.Pointer(&link))); int32(r) < 0 {
		return syscall.Errno(uint32(r))
	}
	defer link.call(toRelease)
	if err := link.call(toQuery, uintptr(unsafe.Pointer(&isPersistFile)), uintptr(unsafe.Pointer(&disk))); err != nil {
		return err
	}
	defer disk.call(toRelease)
	return do(link, disk)
}

// writeLink writes a file that opens a program.
func writeLink(file, program string) error {
	at, err1 := windows.UTF16PtrFromString(program)
	dir, err2 := windows.UTF16PtrFromString(filepath.Dir(program))
	to, err3 := windows.UTF16PtrFromString(file)
	if err := errors.Join(err1, err2, err3); err != nil {
		return err
	}
	return shortcut(func(link, disk *object) error {
		return inTurn(
			func() error { return link.call(toSetPath, uintptr(unsafe.Pointer(at))) },
			func() error { return link.call(toSetDir, uintptr(unsafe.Pointer(dir))) },
			func() error { return link.call(toSetIcon, uintptr(unsafe.Pointer(at)), 0) },
			func() error { return disk.call(toSave, uintptr(unsafe.Pointer(to)), 1) },
		)
	})
}

// readLink gives what such a file opens. One that cannot be read, such as one that was cut
// off, opens nothing.
func readLink(file string) (program string, err error) {
	from, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return "", err
	}
	path := make([]uint16, 1<<15)
	err = shortcut(func(link, disk *object) error {
		const readOnly, asItIs = 0, 4 // the second gives the path as it is in the file
		return inTurn(
			func() error { return disk.call(toLoad, uintptr(unsafe.Pointer(from)), readOnly) },
			func() error {
				return link.call(toGetPath, uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)), 0, asItIs)
			},
		)
	})
	return windows.UTF16ToString(path), err
}
