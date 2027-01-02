package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/server"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// TestRealInstall opens the program that people download and presses its buttons: only open
// it, install it from Settings and remove it, and then install, open it from there, update it
// and remove it. It writes in the registry of who
// runs it, so it only does so on a computer that is thrown away. WORKMATE_TEST_BUILT is the
// folder with the programs, and WORKMATE_TEST_NEXT the one with those of a later version.
func TestRealInstall(t *testing.T) {
	if os.Getenv("WORKMATE_TEST_INSTALL") != "1" {
		t.Skip("it installs Workmate for real, which it only does with WORKMATE_TEST_INSTALL=1 on a computer that is thrown away")
	}
	c := newComputer(t)
	c.given(t)
	download := filepath.Join(c.user, "Downloads", "workmate (1).exe") // as a second download is called
	copies(t, download, filepath.Join(c.built, programFile))
	// Even the real helper does not come along from there: nobody chose to open it.
	beside, placed := filepath.Join(filepath.Dir(download), helperFile), filepath.Join(filepath.Dir(c.program), helperFile)
	copies(t, beside, filepath.Join(c.built, helperFile))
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
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line, Token: c.person} // as the list of installed apps starts it
		cmd.Dir, cmd.Env = filepath.Dir(c.program), c.env
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	const yes, no = 1, 2          // IDOK and IDCANCEL
	typed := func(t *testing.T) { // as a person types it, by App Paths
		t.Helper()
		if out, err := c.does(t, exec.Command("cmd", "/c", "start", "", "workmate")); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	// The browser of the window ends a moment later, and may write until then.
	atRest := func(t *testing.T) (now map[string]string) {
		t.Helper()
		c.until(t, "the settings are at rest", func() bool {
			last := now
			var err error
			if now, err = allOf(c.data); err != nil {
				t.Log(err)
			}
			time.Sleep(2 * time.Second)
			return err == nil && len(now) > 0 && maps.Equal(now, last)
		})
		return now
	}
	const row, installed = "Put Workmate on this computer", "It is installed. Nothing was stopped, and this window is still the old one. When no session is at work, quit Workmate in its tray and open it from the Start menu."
	work := filepath.Join(c.user, "work")
	step(t, "the row in Settings, for who has settings", func(t *testing.T) {
		c.start(t, download)
		c.press(t, "Work here")
		c.title(t, "Where is your work?")
		c.ends(t)
		c.worksIn(t, work) // the page asks it with a window of Windows
		c.start(t, download)
		c.settings(t, row)
		ids := c.runs(download)

		inWay := filepath.Dir(c.menu)
		if err := errors.Join(os.MkdirAll(filepath.Dir(inWay), 0o700), os.WriteFile(inWay, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		c.press(t, "Install")
		c.title(t, "The Start menu of Windows cannot be written, so nothing was installed.")
		c.nothing(t)
		if err := os.Remove(inWay); err != nil {
			t.Fatal(err)
		}
		c.press(t, "Install")
		c.title(t, installed)
		c.whole(t, c.built)
		if _, err := os.Stat(placed); err == nil {
			t.Error("the helper came along from the folder for downloads")
		}
		c.start(t, c.program) // it shows the window that is open, and never runs beside it
		c.until(t, "the second one ended", func() bool { return len(c.runs(c.program)) == 0 })
		if now := c.runs(download); len(ids) != 1 || !slices.Equal(now, ids) {
			t.Errorf("the one that was open is %v now, and was %v", now, ids)
		}
		c.ends(t)
	})
	step(t, "the installed one has the same settings", func(t *testing.T) {
		typed(t)
		c.settings(t, "Diagnostics") // near the end of that page
		if now := c.reads(""); slices.Contains(now, row) || len(c.runs(c.program)) != 1 || len(c.runs(download)) > 0 {
			t.Errorf("there run %v, and the window has %q", c.running(), now)
		}
		if b, err := os.ReadFile(filepath.Join(c.data, "config.json")); err != nil || !strings.Contains(string(b), string(quoted(work))) {
			t.Errorf("the work folder is gone from the settings: %v", err)
		}
		c.ends(t)
	})
	step(t, "remove what the row installed", func(t *testing.T) {
		before := atRest(t)
		c.box(t, removes(t), "stay in "+c.data, yes)
		c.nothing(t)
		if now := all(t, c.data); !maps.Equal(now, before) {
			t.Errorf("the settings are not the same: %q and %q", slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(now)))
		}
		c.start(t, download)
		c.settings(t, row) // who removed it can install it again
		c.ends(t)
		os.Remove(filepath.Dir(c.menu)) // it is empty, and below a file stands there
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
			return slices.Contains(c.reads(""), "The Start menu of Windows cannot be written, so nothing was installed.")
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
		if _, err := os.Stat(placed); err == nil {
			t.Error("the helper came along from the folder for downloads")
		}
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
		typed(t)
		c.title(t, begins)
		if len(c.runs(c.program)) == 0 {
			t.Error("another program was opened")
		}
	})
	entries := c.entries(t)
	step(t, "an update in that place", func(t *testing.T) {
		c.press(t, "Work here")
		c.title(t, "Where is your work?")
		c.linked(t)
		cmd := exec.Command(filepath.Join(c.built, "workmate-update.exe"), "-app", c.program, "-new", filepath.Join(c.next, programFile), "-apart")
		out, err := c.does(t, cmd)
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
		c.until(t, "the update is over", func() bool { return ready.Last(c.data).Step == ready.Over })
		if went := ready.Last(c.data); went.Code != 0 {
			t.Fatalf("it went %+v", went)
		}
		c.title(t, "Where is your work?") // with the same settings, and no question
		c.whole(t, c.next)
		a, err1 := os.ReadFile(placed)
		b, err2 := os.ReadFile(filepath.Join(c.next, helperFile))
		if err := errors.Join(err1, err2); err != nil || !bytes.Equal(a, b) {
			t.Errorf("the update did not lay its helper beside the app: %v", err)
		}
		if now := c.entries(t); now != entries {
			t.Errorf("Windows has %s, and had %s", now, entries)
		}
	})
	step(t, "not while it is open", func(t *testing.T) {
		cmd := removes(t)
		c.box(t, cmd, "Workmate is still open.", yes)
		c.whole(t, c.next)
		c.ends(t)
	})
	before := atRest(t)
	step(t, "remove", func(t *testing.T) {
		c.box(t, removes(t), "stay in "+c.data, no)
		if now := c.entries(t); now != entries {
			t.Error("Cancel took something away")
		}
		c.whole(t, c.next)
		c.box(t, removes(t), "stay in "+c.data, yes)
		c.nothing(t)
		if now := all(t, c.data); len(now) == 0 || !maps.Equal(now, before) {
			t.Errorf("the settings are not the same: %q and %q", slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(now)))
		}
		c.until(t, "the program is gone from the folder for temporary files too", func() bool {
			left, _ := filepath.Glob(filepath.Join(c.user, "AppData", "Local", "Temp", "workmate-removed-*"))
			return len(left) == 0
		})
		if _, err := os.Stat(beside); err != nil {
			t.Errorf("the helper beside the download was taken too: %v", err)
		}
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
	person                                 syscall.Token // with which all is started
	to                                     io.Writer     // of the reader
	from                                   *bufio.Scanner
	wrong                                  string // what the reader last could not do
	again                                  bool   // Settings was pressed a second time: see settings
}

// reader reads the window of a program and presses its buttons, as a program for people who
// cannot see it does. Wails lets nobody steer its browser from outside, and that is right:
// who can, can press Approve. Each line it gets is a question, and each it writes an answer.
const reader = `
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object Text.UTF8Encoding $false
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
$el = [Windows.Automation.AutomationElement]
# A button that opens something, or that stays down, is pressed in another way than a plain one.
function Push-Button($e) {
  $how = $null
  if ($e.TryGetCurrentPattern([Windows.Automation.InvokePattern]::Pattern, [ref]$how)) { $how.Invoke() }
  elseif ($e.TryGetCurrentPattern([Windows.Automation.TogglePattern]::Pattern, [ref]$how)) { $how.Toggle() }
  elseif ($e.TryGetCurrentPattern([Windows.Automation.ExpandCollapsePattern]::Pattern, [ref]$how)) { $how.Expand() }
  else { throw "no way to press " + $e.Current.Name }
}
$buttons = 'Button', 'SplitButton', 'MenuItem', 'ComboBox' | ForEach-Object { [Windows.Automation.ControlType]::$_ }
while ($null -ne ($line = [Console]::In.ReadLine())) {
  $q = $line | ConvertFrom-Json; $names = @(); $pressed = $false; $wrong = ''
  try {
    foreach ($id in $q.ids) {
      $own = New-Object Windows.Automation.PropertyCondition($el::ProcessIdProperty, [int]$id)
      foreach ($w in $el::RootElement.FindAll('Children', $own)) {
        $names += 'window ' + $w.Current.ClassName
        foreach ($e in $w.FindAll('Descendants', [Windows.Automation.Condition]::TrueCondition)) {
          $name = $e.Current.Name
          if ($name) { $names += $name }
          if ($pressed -or -not $e.Current.IsEnabled) { continue }
          $type = $e.Current.ControlType
          if ($buttons -contains $type -and $q.press -and $name -ceq $q.press) {
            Push-Button $e; $pressed = $true
          } elseif ($type -eq [Windows.Automation.ControlType]::Edit -and $q.into -and $name -ceq $q.into) {
            # The page can take a new field at that moment, so it only counts once it is there.
            $field = $e.GetCurrentPattern([Windows.Automation.ValuePattern]::Pattern)
            if ($field.Current.Value -ceq $q.text) { $pressed = $true } else { $field.SetValue($q.text) }
          }
        }
      }
    }
  } catch { $wrong = "$_" }
  [Console]::Out.WriteLine((ConvertTo-Json -Compress @{names = @($names); pressed = $pressed; wrong = $wrong}))
}`

// reads gives all names in the windows of the programs of this user, and presses the button
// with that name, if one is given. A window that changes meanwhile gives a part. more are
// other programs of which it reads the windows too.
func (c *computer) reads(press string, more ...uint32) []string {
	return c.asks(map[string]any{"press": press}, more...)
}

// asks does one thing for the reader: it can also put a text into the field with a name.
func (c *computer) asks(q map[string]any, more ...uint32) []string {
	ids := slices.AppendSeq(more, maps.Keys(c.running()))
	if len(ids) == 0 {
		return nil
	}
	q["ids"] = ids
	json.NewEncoder(c.to).Encode(q)
	if !c.from.Scan() {
		return []string{"the reader stopped"}
	}
	var says struct {
		Names   []string
		Pressed bool
		Wrong   string
	}
	if err := json.Unmarshal(c.from.Bytes(), &says); err != nil {
		return []string{err.Error()}
	}
	if says.Pressed {
		says.Names = append(says.Names, pressed)
	}
	if says.Wrong != "" {
		c.wrong = says.Wrong
		says.Names = append(says.Names, wrongly+says.Wrong)
	}
	return says.Names
}

const (
	pressed = "(it was pressed)"
	wrongly = "wrong: "
)

// partly tells that the window changed while it was read, so what is not in the names can be there.
func partly(names []string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return strings.HasPrefix(n, wrongly) })
}

// startReader starts it as the person who runs the test, and not as the made-up one.
func (c *computer) startReader(t *testing.T) {
	t.Helper()
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", reader)
	cmd.Stderr = os.Stderr
	in, err1 := cmd.StdinPipe()
	out, err2 := cmd.StdoutPipe()
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); cmd.Wait() })
	c.to, c.from = in, bufio.NewScanner(out)
	c.from.Buffer(nil, 1<<20)
}

func newComputer(t *testing.T) *computer {
	real := realSystem{}
	if real.Open() || real.Has(uninstallKey) || real.Has(appPathsKey) {
		t.Fatal("this computer has a Workmate already, so nothing is tried here")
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
		menu: filepath.Join(roaming, "Microsoft", "Windows", "Start Menu", "Programs", "Workmate.lnk")}
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); !strings.HasPrefix(name, "WORKMATE_") {
			c.env = append(c.env, kv)
		}
	}
	// The last one of a name counts.
	c.env = append(c.env, "USERPROFILE="+user, "LOCALAPPDATA="+local, "APPDATA="+roaming, "TEMP="+filepath.Join(local, "Temp"), "TMP="+filepath.Join(local, "Temp"),
		// A program that people get looks for releases at GitHub, some minutes after its start. Not
		// from a test: what goes beyond this computer ends here.
		"HTTPS_PROXY=http://127.0.0.1:9", "NO_PROXY=127.0.0.1,localhost")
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
	if c.person, err = person(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.person.Close() })
	c.startReader(t)
	return c
}

// given takes the programs that were built before the test.
func (c *computer) given(t *testing.T) {
	t.Helper()
	if c.built, c.next = os.Getenv("WORKMATE_TEST_BUILT"), os.Getenv("WORKMATE_TEST_NEXT"); c.built == "" || c.next == "" {
		t.Fatal("WORKMATE_TEST_BUILT and WORKMATE_TEST_NEXT have to say where the programs are")
	}
}

// person gives the rights of somebody who opens a program: those of an administrator are
// off, as Windows does it for who is one. The computers of GitHub run all with them on, and
// then Windows skips what a user has in App Paths, because every program can write there.
func person() (syscall.Token, error) {
	var own, out windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_ADJUST_DEFAULT, &own); err != nil {
		return 0, err
	}
	defer own.Close()
	const luaToken = 4
	if ok, _, err := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken").Call(uintptr(own), luaToken, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&out))); ok == 0 {
		return 0, err
	}
	user, err1 := out.GetTokenUser()
	system, err2 := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	medium, err3 := windows.CreateWellKnownSid(windows.WinMediumLabelSid)
	if err := errors.Join(err1, err2, err3); err != nil {
		out.Close()
		return 0, err
	}
	// What it makes is of this user, and not of the administrators, who are off.
	var may []windows.EXPLICIT_ACCESS
	for _, sid := range []*windows.SID{user.User.Sid, system} {
		may = append(may, windows.EXPLICIT_ACCESS{AccessPermissions: windows.GENERIC_ALL, AccessMode: windows.GRANT_ACCESS,
			Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(sid)}})
	}
	acl, err := windows.ACLFromEntries(may, nil)
	if err == nil {
		label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: medium, Attributes: windows.SE_GROUP_INTEGRITY}}
		err = errors.Join(
			windows.SetTokenInformation(out, windows.TokenOwner, (*byte)(unsafe.Pointer(&user.User.Sid)), uint32(unsafe.Sizeof(user.User.Sid))),
			windows.SetTokenInformation(out, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&acl)), uint32(unsafe.Sizeof(acl))),
			windows.SetTokenInformation(out, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size()),
		)
	}
	if err != nil {
		out.Close()
		return 0, err
	}
	return syscall.Token(out), nil
}

// does runs a program to its end, as this person, and gives what it wrote. Windows can show
// a message that nobody closes, so it does not wait for ever, and says what stands there.
func (c *computer) does(t *testing.T, cmd *exec.Cmd) (string, error) {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	cmd.Env, cmd.Stdout, cmd.Stderr = c.env, file, file
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: c.person}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-time.After(2 * time.Minute):
		err = fmt.Errorf("%s did not end, and the windows have: %q", cmd.Path, c.reads("", uint32(cmd.Process.Pid)))
		cmd.Process.Kill()
		<-done
	}
	out, _ := os.ReadFile(file.Name())
	return string(out), err
}

// worksIn chooses the folder for all work, while no Workmate is open.
func (c *computer) worksIn(t *testing.T, folder string) {
	t.Helper()
	file := filepath.Join(c.data, "config.json")
	b, err := os.ReadFile(file)
	x := map[string]any{}
	if err := errors.Join(err, json.Unmarshal(b, &x), os.MkdirAll(folder, 0o700)); err != nil {
		t.Fatal(err)
	}
	x["folders"] = []any{map[string]any{"path": folder, "root": true, "sandbox": true, "direct": true, "who": map[string]any{}}}
	if b, err = json.Marshal(x); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// linked waits until the app is linked to the server that it is itself, as that says to an update.
// The page is there before, and an update that begins too soon is refused.
func (c *computer) linked(t *testing.T) {
	t.Helper()
	c.until(t, "the app is linked", func() bool {
		var now server.UpdateState
		return server.AskAdmin(server.AdminSocket(filepath.Join(c.data, "server")), http.MethodGet, "/update", &now) == nil && len(now.Apps) == 1
	})
}

func quoted(text string) []byte { b, _ := json.Marshal(text); return b }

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
			t.Fatalf("not in time: %s. The window has: %q. There run: %v. The reader said last: %q", what, c.reads(""), c.running(), c.wrong)
		}
	}
}

func (c *computer) start(t *testing.T, program string, args ...string) {
	t.Helper()
	cmd := exec.Command(program, args...)
	cmd.Env, cmd.Dir = c.env, filepath.Dir(program)
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: c.person}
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

func (c *computer) ends(t *testing.T) {
	t.Helper()
	c.kill()
	c.until(t, "it has ended", func() bool { return len(c.running()) == 0 })
}

func (c *computer) title(t *testing.T, want string) {
	t.Helper()
	c.until(t, "the page says "+want, func() bool { return slices.Contains(c.reads(""), want) })
}

func (c *computer) press(t *testing.T, button string) {
	t.Helper()
	c.until(t, "there is a button "+button, func() bool { return slices.Contains(c.reads(button), pressed) })
}

// settings opens Settings in an app that just started, and waits until the page says want. The browser
// of Windows can take that press from the reader and never pass it on, once in many starts: the page
// listens and the button is on, and it hears no click. So it presses once more if the first page still
// stands there. Only once in the whole test, so a page that loses presses itself still fails.
func (c *computer) settings(t *testing.T, want string) {
	t.Helper()
	c.press(t, "Settings")
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if slices.Contains(c.reads(""), want) {
			return
		}
	}
	if now := c.reads(""); slices.Contains(now, "Choose a session, or start a new one.") {
		if c.again {
			t.Fatalf("a press on Settings came to nothing for the second time. The window has: %q", now)
		}
		c.again = true
		t.Log("the press on Settings came to nothing, so it is pressed once more")
		c.press(t, "Settings")
	}
	c.title(t, want)
}

// leads presses its way to what the window has to show. A press can be lost: the page draws a form
// again for each piece of news until somebody is in it, and then the button that the reader saw is not
// there any more. So it looks each time, and presses what next gives for as long as the window does
// not show it. Both get all names that the window has, never a part. It gives what it pressed.
func (c *computer) leads(t *testing.T, to string, there func(names []string) bool, next func(names []string) string) []string {
	t.Helper()
	var did []string
	c.until(t, to, func() bool {
		now := c.reads("")
		if partly(now) {
			return false
		}
		if there(now) {
			return true
		}
		if b := next(now); b != "" && slices.Contains(c.reads(b), pressed) {
			did = append(did, b)
		}
		return false
	})
	t.Logf("%s, after the presses %q", to, did)
	return did
}

// once is leads for a button that has to work at the first press.
func (c *computer) once(t *testing.T, to string, there func(names []string) bool, button string) {
	t.Helper()
	if did := c.leads(t, to, there, func([]string) string { return button }); len(did) != 1 {
		t.Fatalf("%s: %q was pressed %d times, and not once", to, button, len(did))
	}
}

func (c *computer) fills(t *testing.T, field, text string) {
	t.Helper()
	c.until(t, "there is a field "+field, func() bool { return slices.Contains(c.asks(map[string]any{"into": field, "text": text}), pressed) })
}

// hasVersion finds a value with a version in its name. The names of the keys have that word too.
var hasVersion = regexp.MustCompile(`(?m)^[^=\\]*Version[^=]*=`)

// whole looks whether all of an install is there, with the program of the folder from.
func (c *computer) whole(t *testing.T, from string) {
	t.Helper()
	a, err1 := os.ReadFile(c.program)
	b, err2 := os.ReadFile(filepath.Join(from, programFile))
	if err := errors.Join(err1, err2); err != nil || !bytes.Equal(a, b) {
		t.Errorf("the program in its place is not that of %s: %v", from, err)
	}
	if _, err := os.Stat(c.menu); err != nil {
		t.Error(err)
	}
	if now := c.entries(t); !strings.Contains(now, `UninstallString="`+c.program+`" -remove`) || !strings.Contains(now, "Path="+filepath.Dir(c.program)+"\n") || hasVersion.MatchString(now) {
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
	key, _, _ := itemOf.Call(at, button)
	if key == 0 && button == 1 { // a window with nothing but OK gives that the number of Cancel, so that Esc works
		button = 2
		key, _, _ = itemOf.Call(at, button)
	}
	if key == 0 {
		t.Fatalf("there is no button %d", button)
	}
	postsMessage.Call(at, command, button, key) // what the button itself sends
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

// The reader itself works here too. It reads the windows of this test, which has none.
func TestInstallReader(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := &computer{user: filepath.Dir(self)}
	c.startReader(t)
	for range 2 {
		if now := c.reads("Install"); len(c.running()) == 0 || len(now) > 0 {
			t.Fatalf("it reads %q", now)
		}
	}
}

// So do the rights of a person, also where the test has more.
func TestInstallAsAPerson(t *testing.T) {
	who, err := person()
	if err != nil {
		t.Fatal(err)
	}
	defer who.Close()
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	c := &computer{person: who, env: os.Environ()}
	out, err := c.does(t, exec.Command(filepath.Join(system, "whoami.exe"), "/groups", "/fo", "csv", "/nh"))
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	const medium, administrators, enabled = `"S-1-16-8192"`, `"S-1-5-32-544"`, "Enabled group"
	if !strings.Contains(out, medium) {
		t.Errorf("it does not have the level of a person: %s", out)
	}
	for line := range strings.Lines(out) {
		if strings.Contains(line, administrators) && strings.Contains(line, enabled) {
			t.Errorf("it has the rights of an administrator: %s", line)
		}
	}
	if windows.Token(who).IsElevated() {
		t.Error("Windows counts it as an administrator")
	}
}

// The settings have a socket, which nobody can read as a file.
func TestInstallSeesASocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "s") // a short name, because that of a socket may not be long
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "a.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if now := all(t, dir); len(now) != 1 || now["a.sock"] != "(a socket)" {
		t.Errorf("there is %q", now)
	}
}

func TestInstallSeesAVersion(t *testing.T) {
	for text, want := range map[string]bool{uninstallKey + "\nDisplayName=Workmate\nInstallLocation=C:\\Version=1\n": false, uninstallKey + "\nDisplayVersion=1\n": true, uninstallKey + "\nVersionMajor=1\n": true} {
		if hasVersion.MatchString(text) != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
}
