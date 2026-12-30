package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/leonx03/workmate/internal/ready"
	"golang.org/x/net/websocket"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// TestRealInstall opens the program that people download and presses its buttons: only open
// it, install, open it from there, update it and remove it. It writes in the registry of who
// runs it, so it only does so on a computer that is thrown away. WORKMATE_TEST_BUILT is the
// folder with the programs, and WORKMATE_TEST_NEXT the one with those of a later version.
func TestRealInstall(t *testing.T) {
	if os.Getenv("WORKMATE_TEST_INSTALL") != "1" {
		t.Skip("it installs Workmate for real, which it only does with WORKMATE_TEST_INSTALL=1 on a computer that is thrown away")
	}
	c := newComputer(t)
	download := filepath.Join(c.user, "Downloads", "workmate (1).exe") // as a second download is called
	copies(t, download, filepath.Join(c.built, programFile))
	copies(t, filepath.Join(filepath.Dir(download), helperFile), filepath.Join(c.built, helperFile))
	if err := os.WriteFile(download+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const question, begins = "Put Workmate on this computer?", "Where do you want to work?"

	step(t, "a window that is closed changes nothing", func(t *testing.T) {
		c.start(t, download)
		c.title(t, question)
		c.ends(t)
		c.nothing(t)
		if _, err := os.Stat(c.data); err == nil {
			t.Error("the question made settings")
		}
	})
	step(t, "only open it", func(t *testing.T) {
		c.start(t, download)
		c.title(t, question)
		c.press(t, "Only open it")
		c.title(t, begins)
		c.nothing(t)
		c.ends(t)
		c.start(t, download)
		c.title(t, begins) // it has settings now, so it is not asked again
		c.ends(t)
		c.nothing(t)
	})
	// A new computer once more. The browser may have its files a moment longer.
	c.until(t, "the settings are gone", func() bool { return os.RemoveAll(c.data) == nil })
	step(t, "a Start menu that cannot be written", func(t *testing.T) {
		inWay := filepath.Dir(c.menu)
		if err := errors.Join(os.MkdirAll(filepath.Dir(inWay), 0o700), os.WriteFile(inWay, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		c.start(t, download)
		c.title(t, question)
		c.press(t, "Install")
		c.until(t, "it says why", func() bool {
			return c.asks(`document.querySelector('[role=alert]')?.textContent || ''`) == "The Start menu of Windows cannot be written, so nothing was installed."
		})
		c.nothing(t)
		if err := os.Remove(inWay); err != nil {
			t.Fatal(err)
		}
	})
	step(t, "install", func(t *testing.T) { // in the same window, now that it can
		c.press(t, "Install")
		c.until(t, "it runs in its place, and the download does not", func() bool {
			return len(c.runs(c.program)) > 0 && len(c.runs(download)) == 0
		})
		c.title(t, begins)
		c.whole(t, c.built)
		if _, err := os.Stat(c.program + ":Zone.Identifier"); err == nil {
			t.Error("the mark of the download came along, so Windows would warn again")
		}
		cmd := exec.Command("powershell", "-NoProfile", "-Command", "(New-Object -ComObject WScript.Shell).CreateShortcut($env:LINK).TargetPath")
		cmd.Env = append(c.env, "LINK="+c.menu)
		if out, err := cmd.Output(); err != nil || !same(strings.TrimSpace(string(out)), c.program) {
			t.Errorf("the Start menu opens %s: %v", out, err)
		}
		c.ends(t)
	})
	step(t, "open it again", func(t *testing.T) {
		cmd := exec.Command("cmd", "/c", "start", "", "workmate") // as a person types it, by App Paths
		cmd.Env = c.env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		c.title(t, begins)
		if len(c.runs(c.program)) == 0 {
			t.Error("another program was opened")
		}
	})
	entries := c.entries(t)
	step(t, "an update in that place", func(t *testing.T) {
		c.press(t, "Work here")
		c.title(t, "Where is your work?")
		cmd := exec.Command(filepath.Join(c.built, "workmate-update.exe"), "-app", c.program, "-new", filepath.Join(c.next, programFile), "-apart")
		cmd.Env = c.env
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
		c.until(t, "the update is over", func() bool { return ready.Last(c.data).Step == ready.Over })
		if went := ready.Last(c.data); went.Code != 0 {
			t.Fatalf("it went %+v", went)
		}
		c.title(t, "Where is your work?") // with the same settings, and no question
		c.whole(t, c.next, helperFile)
		if now := c.entries(t); now != entries {
			t.Errorf("Windows has %s, and had %s", now, entries)
		}
	})
	removes := func(t *testing.T) *exec.Cmd {
		t.Helper()
		k, err := registry.OpenKey(registry.CURRENT_USER, uninstallKey, registry.QUERY_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		defer k.Close()
		line, _, err := k.GetStringValue("UninstallString")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(c.program)
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line} // as the list of installed apps starts it
		cmd.Dir, cmd.Env = filepath.Dir(c.program), c.env
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	const yes, no = 1, 2 // IDOK and IDCANCEL
	step(t, "not while it is open", func(t *testing.T) {
		cmd := removes(t)
		c.box(t, cmd, "Workmate is still open.", yes)
		c.whole(t, c.next, helperFile)
		c.ends(t)
	})
	before := all(t, c.data)
	step(t, "remove", func(t *testing.T) {
		c.box(t, removes(t), "stay in "+c.data, no)
		if now := c.entries(t); now != entries {
			t.Error("Cancel took something away")
		}
		c.whole(t, c.next, helperFile)
		c.box(t, removes(t), "stay in "+c.data, yes)
		c.nothing(t)
		if now := all(t, c.data); len(now) == 0 || !maps.Equal(now, before) {
			t.Errorf("the settings are not the same: %q and %q", slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(now)))
		}
		c.until(t, "the program is gone from the folder for temporary files too", func() bool {
			left, _ := filepath.Glob(filepath.Join(c.user, "AppData", "Local", "Temp", "workmate-removed-*"))
			return len(left) == 0
		})
	})
}

// step stops the whole test if it fails, because each one goes on from the one before.
func step(t *testing.T, name string, f func(*testing.T)) {
	t.Helper()
	if !t.Run(name, f) {
		t.FailNow()
	}
}

// computer is a user folder of the test, in which nothing was ever installed.
type computer struct {
	user, data, program, menu, built, next string
	env                                    []string
}

const debugPort = "9413"

func newComputer(t *testing.T) *computer {
	real := realSystem{}
	if real.Open() || real.Has(uninstallKey) || real.Has(appPathsKey) {
		t.Fatal("this computer has a Workmate already, so nothing is tried here")
	}
	built, next := os.Getenv("WORKMATE_TEST_BUILT"), os.Getenv("WORKMATE_TEST_NEXT")
	if built == "" || next == "" {
		t.Fatal("WORKMATE_TEST_BUILT and WORKMATE_TEST_NEXT have to say where the programs are")
	}
	user, err := os.MkdirTemp("", "user")
	if err != nil {
		t.Fatal(err)
	}
	if user, err = filepath.EvalSymlinks(user); err != nil { // without the short names of Windows
		t.Fatal(err)
	}
	local, roaming := filepath.Join(user, "AppData", "Local"), filepath.Join(user, "AppData", "Roaming")
	c := &computer{user: user, data: filepath.Join(roaming, "workmate"), program: filepath.Join(local, "Programs", "Workmate", programFile),
		menu: filepath.Join(roaming, "Microsoft", "Windows", "Start Menu", "Programs", "Workmate.lnk"), built: built, next: next}
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); !strings.HasPrefix(name, "WORKMATE_") {
			c.env = append(c.env, kv)
		}
	}
	// The last one of a name counts. The page is steered over a port of this computer itself.
	c.env = append(c.env, "USERPROFILE="+user, "LOCALAPPDATA="+local, "APPDATA="+roaming, "TEMP="+filepath.Join(local, "Temp"), "TMP="+filepath.Join(local, "Temp"),
		"WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS=--remote-debugging-port="+debugPort+" --remote-allow-origins=*")
	for _, dir := range []string{filepath.Join(local, "Temp"), roaming, filepath.Join(user, "Downloads")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		c.kill()
		for _, key := range []string{appPathsKey, uninstallKey} {
			real.Unset(key)
		}
		os.RemoveAll(user) // the browser may still have a file of it
	})
	return c
}

func copies(t *testing.T, to, from string) {
	t.Helper()
	if err := copyWhole(to, from); err != nil {
		t.Fatal(err)
	}
}

func same(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

func (c *computer) until(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Minute); !f(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not in time: %s. The page has: %s. There run: %v", what, c.asks("document.body?.innerText || ''"), c.running())
		}
	}
}

func (c *computer) start(t *testing.T, program string) {
	t.Helper()
	cmd := exec.Command(program)
	cmd.Env, cmd.Dir = c.env, filepath.Dir(program)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
}

// running gives what runs from the folder of this user, by the number of the program.
func (c *computer) running() map[uint32]string {
	out := map[uint32]string{}
	list, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return out
	}
	defer windows.CloseHandle(list)
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(list, &e); err == nil; err = windows.Process32Next(list, &e) {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID)
		if err != nil {
			continue
		}
		name := make([]uint16, 1<<10)
		n := uint32(len(name))
		if windows.QueryFullProcessImageName(h, 0, &name[0], &n) == nil {
			if path := windows.UTF16ToString(name[:n]); strings.HasPrefix(strings.ToLower(path), strings.ToLower(c.user)) {
				out[e.ProcessID] = path
			}
		}
		windows.CloseHandle(h)
	}
	return out
}

func (c *computer) runs(program string) (ids []uint32) {
	for id, path := range c.running() {
		if same(path, program) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (c *computer) kill() {
	for id := range c.running() {
		if p, err := os.FindProcess(int(id)); err == nil {
			p.Kill()
		}
	}
}

// ends stops the app, and waits until its page is gone too, or the next one would be taken for it.
func (c *computer) ends(t *testing.T) {
	t.Helper()
	c.kill()
	c.until(t, "it has ended", func() bool { return len(c.running()) == 0 && c.asks("1+1") == "" })
}

// asks lets the page work something out, and gives nothing if there is no page.
func (c *computer) asks(js string) string {
	client := http.Client{Timeout: 5 * time.Second}
	r, err := client.Get("http://127.0.0.1:" + debugPort + "/json/list")
	if err != nil {
		return ""
	}
	defer r.Body.Close()
	var pages []struct{ Type, URL, WebSocketDebuggerURL string }
	if json.NewDecoder(r.Body).Decode(&pages) != nil {
		return ""
	}
	for _, p := range pages {
		if p.Type != "page" || p.WebSocketDebuggerURL == "" {
			continue
		}
		ws, err := websocket.Dial(p.WebSocketDebuggerURL, "", "http://127.0.0.1")
		if err != nil {
			continue
		}
		defer ws.Close()
		ws.SetDeadline(time.Now().Add(5 * time.Second))
		var says struct {
			Result struct{ Result struct{ Value any } }
		}
		if websocket.JSON.Send(ws, map[string]any{"id": 1, "method": "Runtime.evaluate", "params": map[string]any{"expression": js, "returnByValue": true}}) != nil ||
			websocket.JSON.Receive(ws, &says) != nil || says.Result.Result.Value == nil {
			return ""
		}
		return fmt.Sprint(says.Result.Result.Value)
	}
	return ""
}

func (c *computer) title(t *testing.T, want string) {
	t.Helper()
	c.until(t, "the page says "+want, func() bool { return c.asks("document.querySelector('main h1')?.textContent || ''") == want })
}

func (c *computer) press(t *testing.T, button string) {
	t.Helper()
	c.until(t, "there is a button "+button, func() bool {
		return c.asks(fmt.Sprintf("(() => { const b = [...document.querySelectorAll('main button')].find(b => b.textContent === %q && !b.disabled); b?.click(); return !!b })()", button)) == "true"
	})
}

// whole looks whether all of an install is there, with the programs of the folder from.
func (c *computer) whole(t *testing.T, from string, but ...string) {
	t.Helper()
	for _, name := range []string{programFile, helperFile} {
		if slices.Contains(but, name) {
			continue
		}
		a, err1 := os.ReadFile(filepath.Join(filepath.Dir(c.program), name))
		b, err2 := os.ReadFile(filepath.Join(from, name))
		if err := errors.Join(err1, err2); err != nil || !bytes.Equal(a, b) {
			t.Errorf("%s in its place is not that of %s: %v", name, from, err)
		}
	}
	if _, err := os.Stat(c.menu); err != nil {
		t.Error(err)
	}
	if now := c.entries(t); !strings.Contains(now, `UninstallString="`+c.program+`" -remove`) || !strings.Contains(now, "Path="+filepath.Dir(c.program)+"\n") || strings.Contains(now, "Version") {
		t.Errorf("Windows has %s", now)
	}
}

func (c *computer) nothing(t *testing.T) {
	t.Helper()
	for _, path := range []string{filepath.Dir(c.program), c.menu} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s is there", path)
		}
	}
	if now := c.entries(t); now != "" {
		t.Errorf("Windows has %s", now)
	}
}

// entries reads all that the registry has of the install.
func (c *computer) entries(t *testing.T) (out string) {
	t.Helper()
	for _, key := range []string{appPathsKey, uninstallKey} {
		k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		names, err := k.ReadValueNames(0)
		if err != nil && err != io.EOF {
			t.Fatal(err)
		}
		slices.Sort(names)
		out += key + "\n"
		for _, name := range names {
			text, _, err := k.GetStringValue(name)
			if err != nil {
				n, _, _ := k.GetIntegerValue(name)
				text = fmt.Sprint(n)
			}
			out += cmp.Or(name, "(itself)") + "=" + text + "\n"
		}
		k.Close()
	}
	return out
}

var (
	user32       = windows.NewLazySystemDLL("user32.dll")
	findWindow   = user32.NewProc("FindWindowExW")
	windowOf     = user32.NewProc("GetWindowThreadProcessId")
	itemOf       = user32.NewProc("GetDlgItem")
	sendMessage  = user32.NewProc("SendMessageW")
	postsMessage = user32.NewProc("PostMessageW")
)

// box waits for the window with a question of a program, reads it, presses a button, and
// waits until that program ended.
func (c *computer) box(t *testing.T, cmd *exec.Cmd, words string, button uintptr) {
	t.Helper()
	class, _ := windows.UTF16PtrFromString("#32770") // of each such window
	text, at := "", uintptr(0)
	c.until(t, "a window says "+words, func() bool {
		for at, _, _ = findWindow.Call(0, 0, uintptr(unsafe.Pointer(class)), 0); at != 0; at, _, _ = findWindow.Call(0, at, uintptr(unsafe.Pointer(class)), 0) {
			var id uint32
			if windowOf.Call(at, uintptr(unsafe.Pointer(&id))); int(id) != cmd.Process.Pid {
				continue
			}
			const itsText, getText = 0xffff, 0x000d
			label, _, _ := itemOf.Call(at, itsText)
			b := make([]uint16, 1<<12)
			sendMessage.Call(label, getText, uintptr(len(b)), uintptr(unsafe.Pointer(&b[0])))
			text = windows.UTF16ToString(b)
			return text != ""
		}
		return false
	})
	if !strings.Contains(text, words) {
		t.Errorf("it says %q, and not %s", text, words)
	}
	const command = 0x0111
	postsMessage.Call(at, command, button, 0)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(time.Minute):
		cmd.Process.Kill()
		t.Fatal("it did not end after the button")
	}
}
