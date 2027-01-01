package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestRealDesk uses the program that people download, with the real mouse and keyboard: a
// session with a yes for one program types a text, waits for a yes to Enter in the window of
// Workmate, and goes on after it. The agent is the real one, and the model is made up. It tells
// how much memory the app takes before, during and after such a wait. As TestRealInstall it only
// runs on a computer that is thrown away.
func TestRealDesk(t *testing.T) {
	if os.Getenv("WORKMATE_TEST_INSTALL") != "1" {
		t.Skip("it uses the real mouse and keyboard, which it only does with WORKMATE_TEST_INSTALL=1 on a computer that is thrown away")
	}
	c := newComputer(t)
	c.given(t)
	// A name of its own, beside the installs of the other test.
	program, editor := filepath.Join(c.user, "app", programFile), filepath.Join(c.user, "Check Editor.exe")
	if err := os.MkdirAll(filepath.Dir(program), 0o700); err != nil {
		t.Fatal(err)
	}
	copies(t, program, filepath.Join(c.built, programFile))
	compiles(t, editor, "./testdata/editor")
	work := filepath.Join(c.user, "work")
	at := c.model(t, work)
	set, err := json.Marshal(map[string]any{"home": "here", "name": "check", "mode": "auto", "chosen": true, "direct": true, "asking": true, "desk": true,
		"accounts": []any{map[string]any{"id": "own", "name": "Made up", "kind": "own", "dir": filepath.Join(c.user, "agent"), "url": "http://" + at,
			"sees": []string{"own-model"}, "aims": []any{map[string]any{"model": "own-model", "way": "scale", "hits": 24, "of": 24}}}},
		"folders": []any{map[string]any{"path": work, "root": true, "sandbox": true, "direct": true, "who": map[string]any{}}}})
	if err := errors.Join(err, os.MkdirAll(work, 0o700), os.MkdirAll(c.data, 0o700), os.WriteFile(filepath.Join(c.data, "config.json"), set, 0o600)); err != nil {
		t.Fatal(err)
	}
	c.start(t, editor)
	c.until(t, "the editor is open", func() bool { return c.typed() == "Text:" })
	c.start(t, program)

	// The field for a message is near the end of each page here, so with it the page is there as a whole.
	hasNo := func(name string) func([]string) bool {
		return func(now []string) bool { return slices.Contains(now, "Message") && !slices.Contains(now, name) }
	}
	c.newSession(t)
	steps := []any{map[string]any{"do": "type", "text": "one"}, map[string]any{"do": "key", "keys": []string{"enter"}}, map[string]any{"do": "type", "text": "two"}}
	for range 4 { // so that there is time to look at the memory
		steps = append(steps, map[string]any{"do": "wait", "seconds": 5})
	}
	act, _ := json.Marshal(map[string]any{"do": "act", "steps": steps})
	c.fills(t, "Message", `first: call: use_desktop {"do":"start","program":"Check Editor","task":"write two lines"} then: call: use_desktop `+string(act))
	c.memory(t, "before a session")
	// From here on each press counts for something, so each has to work at once.
	c.once(t, "the question for the desktop", has("Approve for 10 minutes"), "Start")
	c.once(t, "the card for Enter", has("Press Enter in Check Editor?"), "Approve for 10 minutes")
	c.memory(t, "while a step waits for a yes")
	if now := c.typed(); now != "Text:one" {
		t.Fatalf("before the yes the editor has %q", now)
	}
	c.once(t, "the card is gone after the yes", hasNo("Approve this step"), "Approve this step")
	c.until(t, "the step and the one after it are done", func() bool { return c.typed() == "Text:one\r\ntwo" })
	c.memory(t, "while it works on the desktop")
	c.leads(t, "the task is over", hasNo("Stop using the desktop"), func([]string) string { return "" })
	if now := c.typed(); now != "Text:one\r\ntwo" {
		t.Errorf("at the end the editor has %q", now)
	}
	c.memory(t, "after it")
	t.Log("✓ Enter waits for a yes in the window of Workmate, and happens once after it")
}

// has goes by the window.
func has(name string) func([]string) bool {
	return func(now []string) bool { return slices.Contains(now, name) }
}

func compiles(t *testing.T, to, from string) {
	t.Helper()
	if out, err := exec.Command("go", "build", "-ldflags=-H windowsgui", "-o", to, from).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", from, err, out)
	}
}

// model starts a made-up model for the work in this folder, and gives its address.
func (c *computer) model(t *testing.T, work string) string {
	t.Helper()
	program, at := filepath.Join(c.user, "fake-model.exe"), freeAddr(t)
	compiles(t, program, "../fake-model")
	c.env = append(c.env, "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	c.start(t, program, "-addr", at, "-dir", work, "-keep", "60")
	c.until(t, "the made-up model answers", func() bool {
		x, err := net.Dial("tcp", at)
		if err == nil {
			x.Close()
		}
		return err == nil
	})
	return at
}

// newSession opens the form and chooses the made-up model in it.
func (c *computer) newSession(t *testing.T) {
	t.Helper()
	c.leads(t, "the form of a new session", has("Choose a model ▾"), func([]string) string { return "New session" })
	c.leads(t, "the model is chosen", has("own-model ▾"), func(now []string) string {
		switch {
		case slices.Contains(now, "own-model"):
			return "own-model"
		case slices.Contains(now, "Choose a model ▾"):
			return "Choose a model ▾"
		case slices.Contains(now, "Choose a model"): // the list itself, open from before the model answered
			return "Close"
		}
		return ""
	})
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// typed is what stands in the editor.
func (c *computer) typed() string {
	user32 := windows.NewLazySystemDLL("user32.dll")
	class, _ := windows.UTF16PtrFromString("EDIT")
	for w := uintptr(0); ; {
		if w, _, _ = user32.NewProc("FindWindowExW").Call(0, w, uintptr(unsafe.Pointer(class)), 0); w == 0 {
			return ""
		}
		var id uint32
		windows.GetWindowThreadProcessId(windows.HWND(w), &id)
		if !strings.HasSuffix(c.running()[id], "Check Editor.exe") {
			continue
		}
		b := make([]uint16, 200)
		user32.NewProc("SendMessageW").Call(w, 0x0d, uintptr(len(b)), uintptr(unsafe.Pointer(&b[0]))) // WM_GETTEXT
		return windows.UTF16ToString(b)
	}
}

// memory tells what the app has in memory for itself alone, with its window and without the
// agents, as docs/plan.md counts it.
func (c *computer) memory(t *testing.T, when string) {
	t.Helper()
	ids := c.runs(filepath.Join(c.user, "app", programFile))
	if len(ids) == 0 {
		t.Fatal("the app does not run")
	}
	const sums = `$all = Get-CimInstance Win32_Process
$ids = @(%d); do { $n = $ids.Count; $ids = @($all | Where-Object { $ids -contains $_.ProcessId -or ($ids -contains $_.ParentProcessId -and $_.Name -match '^(workmate|msedgewebview2)\.exe$') } | ForEach-Object ProcessId | Select-Object -Unique) } while ($ids.Count -gt $n)
$of = @{}; Get-CimInstance Win32_PerfRawData_PerfProc_Process | Where-Object { $ids -contains $_.IDProcess } | ForEach-Object { $name = $_.Name -replace '#.*'; $of[$name] += $_.WorkingSetPrivate / 1MB }
$sum = 0; $of.Values | ForEach-Object { $sum += $_ }
'{0:N0} MB, of which {1:N0} MB for the app itself' -f $sum, $of['workmate']`
	out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", fmt.Sprintf(sums, slices.Min(ids))).CombinedOutput()
	if err != nil {
		t.Fatalf("the memory: %v %s", err, out)
	}
	t.Logf("App memory %s: %s", when, strings.TrimSpace(string(out)))
}
