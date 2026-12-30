package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/app"
)

// madeUp is a Windows of the test itself: nothing here touches the real registry or Start menu.
type madeUp struct {
	menu        string // what the line in the Start menu opens
	keys        map[string]map[string]any
	fails       string // the step that Windows refuses
	open, admin bool
}

var errNo = errors.New("Windows says no")

func (m *madeUp) can(step string) error {
	if m.fails == step {
		return errNo
	}
	return nil
}
func (m *madeUp) Menu(program string) error {
	if err := m.can("menu"); err != nil {
		return err
	}
	m.menu = program
	return nil
}
func (m *madeUp) NoMenu() error {
	if err := m.can("nomenu"); err != nil {
		return err
	}
	m.menu = ""
	return nil
}
func (m *madeUp) Set(key string, values map[string]any) error {
	if err := m.can("set " + key); err != nil {
		return err
	}
	m.keys[key] = maps.Clone(values)
	return nil
}
func (m *madeUp) Unset(key string) error { delete(m.keys, key); return m.can("unset " + key) }
func (m *madeUp) Has(key string) bool    { return m.keys[key] != nil }
func (m *madeUp) Get(key, name string) string {
	text, _ := m.keys[key][name].(string)
	return text
}
func (m *madeUp) Opens() string { return m.menu }
func (m *madeUp) Open() bool    { return m.open }
func (m *madeUp) Admin() bool   { return m.admin }

// download is a computer on which somebody downloaded the program and opens it. Beside it lies
// what they did not choose: a file with the name of the helper for Admin, from a web page.
func download(t *testing.T) (p *place, m *madeUp, self string) {
	t.Helper()
	dir := t.TempDir()
	self = filepath.Join(dir, "Downloads", "workmate (1).exe")
	writes(t, self, "the program")
	writes(t, filepath.Join(dir, "Downloads", helperFile), planted)
	m = &madeUp{keys: map[string]map[string]any{}}
	return &place{dir: filepath.Join(dir, "Local", "Programs", "Workmate"), data: filepath.Join(dir, "Roaming", "workmate"), sys: m, copy: copyWhole, from: madeFrom}, m, self
}

// madeFrom is from when a made-up program is, by what is in it.
func madeFrom(program string) time.Time {
	b, _ := os.ReadFile(program)
	day := map[string]int{"older": 1, "the program": 2, "newer": 3}[string(b)]
	if day == 0 {
		return time.Time{}
	}
	return time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC)
}

const planted = "not the helper"

func writes(t *testing.T, path, text string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o700)); err != nil {
		t.Fatal(err)
	}
}

// all gives each file below a folder with what is in it.
func all(t *testing.T, dir string) map[string]string {
	t.Helper()
	out, err := allOf(dir)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// allOf counts a socket as there, because nobody can read one.
func allOf(dir string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name, _ := filepath.Rel(dir, path)
		if d.Type()&fs.ModeSocket != 0 {
			out[filepath.ToSlash(name)] = "(a socket)"
			return nil
		}
		b, err := os.ReadFile(path)
		out[filepath.ToSlash(name)] = string(b)
		return err
	})
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return out, err
}

func isWhole(t *testing.T, p *place, m *madeUp) {
	t.Helper()
	want := map[string]string{programFile: "the program"}
	if now := all(t, p.dir); !maps.Equal(now, want) {
		t.Errorf("in its place are %q, and not %q", now, want)
	}
	list := m.keys[uninstallKey]
	if m.menu != p.program() || m.keys[appPathsKey][""] != p.program() || m.keys[appPathsKey]["Path"] != p.dir ||
		list["DisplayName"] != "Workmate" || list["UninstallString"] != `"`+p.program()+`" -remove` || list["InstallLocation"] != p.dir {
		t.Errorf("Windows has %q and %v", m.menu, m.keys)
	}
	// After an update it would be a wrong one.
	for name := range list {
		if strings.Contains(name, "Version") || name == "EstimatedSize" || name == "InstallDate" {
			t.Errorf("the list of installed apps has %s, which an update does not change", name)
		}
	}
}

func isNothing(t *testing.T, p *place, m *madeUp) {
	t.Helper()
	if _, err := os.Stat(p.dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the place is still there, with %q", all(t, p.dir))
	}
	if m.menu != "" || len(m.keys) > 0 {
		t.Errorf("Windows still has %q and %v", m.menu, m.keys)
	}
	if now := all(t, p.data); len(now) > 0 {
		t.Errorf("settings were made: %q", now)
	}
}

func TestInstallAsksOnlyANewComputer(t *testing.T) {
	p, _, self := download(t)
	is := func(what string, want bool, self, given string) {
		t.Helper()
		if p.asks(self, given) != want {
			t.Errorf("%s: asked is %v", what, !want)
		}
	}
	is("downloaded, on a new computer", true, self, "")
	is("with WORKMATE_DIR", false, self, filepath.Join(t.TempDir(), "own"))
	is("in its place", false, p.program(), "")
	is("in its place, in other letters", false, filepath.Join(strings.ToUpper(p.dir), programFile), "")
	if len(all(t, p.data)) > 0 {
		t.Error("asking made settings")
	}
	if err := os.MkdirAll(p.data, 0o700); err != nil {
		t.Fatal(err)
	}
	is("with an empty folder", true, self, "")
	for _, name := range []string{"config.json", "offer.json", "replace.json", "server/sessions/x"} { // the middle two are of an update
		writes(t, filepath.Join(p.data, name), "{}")
		is("with "+name, false, self, "")
		if err := os.RemoveAll(p.data); err != nil {
			t.Fatal(err)
		}
	}
	writes(t, p.data, "no folder, so it cannot be read")
	is("with settings that cannot be read", false, self, "")
}

func TestInstall(t *testing.T) {
	p, m, self := download(t)
	before := all(t, filepath.Dir(self))
	if err := p.install(self); err != nil {
		t.Fatal(err)
	}
	isWhole(t, p, m)
	if now := all(t, filepath.Dir(self)); !maps.Equal(now, before) {
		t.Errorf("the folder of the download has %q now", now)
	}
	if len(all(t, p.data)) > 0 {
		t.Error("installing made settings")
	}
}

// A web page can put a file in the folder for downloads, and the app starts its helper as
// administrator. So nothing but the program that the person opened comes along, however
// often it is tried and also where the install fails, and nothing names that file.
func TestInstallTakesOnlyWhatWasOpened(t *testing.T) {
	p, m, self := download(t)
	beside := filepath.Join(filepath.Dir(self), helperFile)
	copied := []string{}
	p.copy = func(to, from string) error { copied = append(copied, from); return copyWhole(to, from) }
	window := app.Placing{Place: p.dir, Install: func() error { return p.install(self) }}.Window()
	ask := func(method, path, body string) string {
		w := httptest.NewRecorder()
		window.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w.Body.String()
	}
	says := ask(http.MethodGet, "/app/status", "")
	m.fails = "menu"
	says += ask(http.MethodPost, "/app/place", `{"install": true}`)
	isNothing(t, p, m)
	m.fails = ""
	says += ask(http.MethodPost, "/app/place", `{"install": true}`)
	isWhole(t, p, m)
	if !slices.Equal(copied, []string{self, self}) {
		t.Errorf("it copied %q", copied)
	}
	if says += fmt.Sprint(m.keys, m.menu); strings.Contains(strings.ToLower(says), "admin") {
		t.Errorf("it names the helper: %s", says)
	}
	if b, err := os.ReadFile(beside); err != nil || string(b) != planted {
		t.Errorf("the file beside the download is %q now: %v", b, err)
	}
	// Removing does not count on a helper, and leaves the one of the download alone.
	if err := p.remove(os.Remove); err != nil {
		t.Fatal(err)
	}
	isNothing(t, p, m)
	if b, err := os.ReadFile(beside); err != nil || string(b) != planted {
		t.Errorf("after removing, the file beside the download is %q: %v", b, err)
	}
}

// A cut can leave any of these, and the next try makes it whole.
func TestInstallAfterACut(t *testing.T) {
	for name, left := range map[string]map[string]string{
		"while it copied":       {programFile + freshExt: "the pro"},
		"without entries":       {programFile: "the program"},
		"between two names":     {programFile + beforeExt: "older", programFile + freshExt: "the program"},
		"before it cleaned up":  {programFile: "the program", programFile + beforeExt: "older"},
		"an older one was here": {programFile: "older"},
	} {
		t.Run(name, func(t *testing.T) {
			p, m, self := download(t)
			for name, text := range left {
				writes(t, filepath.Join(p.dir, name), text)
			}
			m.menu = p.program() // it can have come this far too
			if !p.asks(self, "") {
				t.Fatal("it is not asked again")
			}
			if err := p.install(self); err != nil {
				t.Fatal(err)
			}
			isWhole(t, p, m)
		})
	}
}

func TestInstallThatFails(t *testing.T) {
	full := syscall.ENOSPC
	if runtime.GOOS == "windows" {
		full = syscall.Errno(112)
	}
	for _, x := range []struct {
		name, step, says string
		copy             error
	}{
		{"the disk is full", "", "the disk is full, so nothing was installed. Make room and try again", full},
		{"the Start menu cannot be written", "menu", "the Start menu of Windows cannot be written, so nothing was installed", nil},
		{"no App Paths", "set " + appPathsKey, "Windows does not let Workmate make its entries, so nothing was installed", nil},
		{"no list of apps", "set " + uninstallKey, "Windows does not let Workmate make its entries, so nothing was installed", nil},
	} {
		t.Run(x.name, func(t *testing.T) {
			p, m, self := download(t)
			m.fails = x.step
			if x.copy != nil {
				p.copy = func(to, _ string) error {
					writes(t, to, "the p") // more does not fit
					return &os.PathError{Op: "write", Path: to, Err: x.copy}
				}
			}
			if err := p.install(self); err == nil || err.Error() != x.says {
				t.Fatalf("it says %v", err)
			}
			isNothing(t, p, m)
			// The same computer, when that is over.
			m.fails, p.copy = "", copyWhole
			if err := p.install(self); err != nil {
				t.Fatal(err)
			}
			isWhole(t, p, m)
		})
	}
	t.Run("what stood there comes back", func(t *testing.T) {
		p, m, self := download(t)
		if err := p.install(self); err != nil {
			t.Fatal(err)
		}
		writes(t, self, "a newer program")
		m.fails = "menu"
		if err := p.install(self); err == nil {
			t.Fatal("it did not fail")
		}
		isWhole(t, p, m)
	})
	t.Run("a part stays, and it says so", func(t *testing.T) {
		p, m, self := download(t)
		m.fails = "set " + appPathsKey
		p.sys = stuck{m}
		if err := p.install(self); err == nil || !strings.Contains(err.Error(), "A part could not be taken away again: "+errNo.Error()) {
			t.Fatalf("it says %v", err)
		}
	})
}

// stuck lets nobody take the line in the Start menu away.
type stuck struct{ *madeUp }

func (stuck) NoMenu() error { return errNo }

func TestRemove(t *testing.T) {
	p, m, self := download(t)
	if err := p.install(self); err != nil {
		t.Fatal(err)
	}
	kept := map[string]string{"config.json": "mine", "server/sessions/a": "a session", "accounts/b/.credentials": "a sign-in", "replace.json": `{"step": "over"}`}
	for name, text := range kept {
		writes(t, filepath.Join(p.data, name), text)
	}
	for _, ext := range []string{".before", ".update-old", ".update-new", freshExt, beforeExt} { // of updates and installs
		writes(t, p.program()+ext, "older")
	}
	for _, ext := range []string{"", ".update-new"} { // an update from a release lays the helper there
		writes(t, filepath.Join(p.dir, helperFile+ext), "the helper of an update")
	}
	if err := p.mayLeave(p.program()); err != nil {
		t.Fatal(err)
	}
	if says := p.stays(); !strings.Contains(says, "Your settings, sign-ins, sessions and files stay in "+p.data+".") {
		t.Errorf("it says %s", says)
	}
	if err := p.remove(os.Remove); err != nil {
		t.Fatal(err)
	}
	if now := all(t, p.data); !maps.Equal(now, kept) {
		t.Errorf("the settings are %q now", now)
	}
	if err := os.RemoveAll(p.data); err != nil {
		t.Fatal(err)
	}
	isNothing(t, p, m)
	if err := p.remove(func(string) error { return nil }); err != nil {
		t.Errorf("once more: %v", err)
	}
}

func TestRemoveLeavesWhatIsNotOfTheInstall(t *testing.T) {
	p, _, self := download(t)
	if err := p.install(self); err != nil {
		t.Fatal(err)
	}
	writes(t, filepath.Join(p.dir, "my notes.txt"), "mine")
	writes(t, filepath.Join(p.dir, "data", "config.json"), "somebody chose this folder for the settings")
	if err := p.remove(os.Remove); err != nil {
		t.Fatal(err)
	}
	if now := all(t, p.dir); len(now) != 2 || now["my notes.txt"] != "mine" {
		t.Errorf("there is %q", now)
	}
}

func TestRemoveNotNow(t *testing.T) {
	p, m, self := download(t)
	if err := p.install(self); err != nil {
		t.Fatal(err)
	}
	is := func(self, words string) {
		t.Helper()
		if err := p.mayLeave(self); err == nil || !strings.Contains(err.Error(), words) {
			t.Errorf("it says %v, and not %s", err, words)
		}
	}
	is(self, "was not installed on this computer")
	m.open = true
	is(p.program(), "still open")
	m.open = false
	writes(t, filepath.Join(p.data, "replace.json"), `{"step": "app"}`)
	is(p.program(), "An update of Workmate is not over yet")
	os.Remove(filepath.Join(p.data, "replace.json"))
	m.admin = true
	is(p.program(), "The helper for Admin is still on this computer")
}

func TestRemoveThatFails(t *testing.T) {
	for _, step := range []string{"nomenu", "unset " + appPathsKey, "the program"} {
		p, m, self := download(t)
		if err := p.install(self); err != nil {
			t.Fatal(err)
		}
		writes(t, filepath.Join(p.data, "config.json"), "mine")
		m.fails = step
		err := p.remove(func(program string) error { return errors.Join(m.can(step), os.Remove(program)) })
		if step == "the program" {
			err = p.remove(func(string) error { return errNo })
		}
		if err == nil || !strings.Contains(err.Error(), "Try it once more. Your settings, sign-ins, sessions and files are still in "+p.data) {
			t.Fatalf("%s: it says %v", step, err)
		}
		if m.keys[uninstallKey] == nil {
			t.Errorf("%s: nobody can try again from the list of installed apps", step)
		}
		m.fails = ""
		if err := p.remove(gone); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(p.dir); err == nil || len(m.keys) > 0 || all(t, p.data)["config.json"] != "mine" {
			t.Errorf("%s: after the second try there are %q and %v", step, all(t, p.dir), m.keys)
		}
	}
}

func TestInstallOpensTheOtherOnceThisOneEnded(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	over := make(chan struct{})
	go func() { waits(r, time.Minute); close(over) }()
	select {
	case <-over:
		t.Fatal("it did not wait")
	case <-time.After(50 * time.Millisecond):
	}
	w.Close() // as Windows does when that program ends
	select {
	case <-over:
	case <-time.After(20 * time.Second):
		t.Fatal("it still waits")
	}
	hangs, _ := io.Pipe()
	waits(hangs, time.Millisecond) // it does not wait for ever
	if !slices.Equal([]string{openArg}, []string{"-open"}) {
		t.Error("an older program does not know that word")
	}
}

// The window of the question can do these two things, and nothing of an app.
func TestInstallWindow(t *testing.T) {
	p, m, self := download(t)
	opened := 0
	window := app.Placing{Place: p.dir, Install: func() error { return p.install(self) }, Open: func() error { opened++; return nil }}.Window()
	asks := func(method, path, body string, code int, has string) {
		t.Helper()
		w := httptest.NewRecorder()
		window.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != code || !strings.Contains(w.Body.String(), has) {
			t.Errorf("%s %s %s: %d %s", method, path, body, w.Code, w.Body)
		}
	}
	name := strings.Trim(strings.ReplaceAll(p.dir, `\`, `\\`), "/")
	asks(http.MethodGet, "/app/status", "", 200, name)
	asks(http.MethodGet, "/", "", 200, "<html")
	for _, path := range []string{"/api/state", "/api/sessions", "/app/live", "/app/accounts", "/app/home"} {
		asks(http.MethodGet, path, "", 502, "not open yet")
		asks(http.MethodPost, path, "{}", 502, "not open yet")
	}
	for _, body := range []string{"", "{}", "x"} { // nothing happens by accident
		asks(http.MethodPost, "/app/place", body, 400, "unreadable")
	}
	m.fails = "menu"
	asks(http.MethodPost, "/app/place", `{"install": true}`, 409, "the Start menu of Windows cannot be written")
	isNothing(t, p, m)
	m.fails = ""
	asks(http.MethodPost, "/app/place", `{"install": false}`, 204, "")
	isNothing(t, p, m) // "Only open it" changes nothing on the computer
	asks(http.MethodPost, "/app/place", `{"install": true}`, 204, "")
	if isNothing(t, p, m); opened != 1 {
		t.Errorf("it was opened %d times", opened)
	}

	window = app.Placing{Place: p.dir, Install: func() error { return p.install(self) }, Open: func() error { return errNo }}.Window()
	asks(http.MethodPost, "/app/place", `{"install": false}`, 409, "Windows says no")
	asks(http.MethodPost, "/app/place", `{"install": true}`, 204, "")
	isWhole(t, p, m)
	writes(t, p.program(), "it runs already")
	asks(http.MethodPost, "/app/place", `{"install": true}`, 204, "") // a second press
	if all(t, p.dir)[programFile] != "it runs already" {
		t.Error("it was installed twice")
	}
}

// used is a computer on which somebody chose "Only open it", or removed Workmate before.
func used(t *testing.T) (p *place, m *madeUp, self string, kept map[string]string) {
	t.Helper()
	p, m, self = download(t)
	kept = map[string]string{"config.json": "mine", "server/sessions/a": "a session", "accounts/b/.credentials": "a sign-in"}
	for name, text := range kept {
		writes(t, filepath.Join(p.data, name), text)
	}
	if p.asks(self, "") {
		t.Fatal("who has settings gets the question")
	}
	return p, m, self, kept
}

func TestInstallRowOnlyWhereItCanBe(t *testing.T) {
	p, _, self, _ := used(t)
	if x := p.row(self, ""); x == nil || x.From != self || x.Place != p.dir || x.There() {
		t.Fatalf("a download with settings has %+v", x)
	}
	for what, x := range map[string]*app.Installs{
		"with WORKMATE_DIR":              p.row(self, filepath.Join(t.TempDir(), "own")),
		"in its place":                   p.row(p.program(), ""),
		"in its place, in other letters": p.row(filepath.Join(strings.ToUpper(p.dir), programFile), ""),
	} {
		if x != nil {
			t.Errorf("%s there is a row", what)
		}
	}
	if err := p.install(self); err != nil {
		t.Fatal(err)
	}
	if !p.row(self, "").There() {
		t.Error("it does not see that it is installed")
	}
}

func TestInstallFromSettings(t *testing.T) {
	p, m, self, kept := used(t)
	copied := []string{}
	p.copy = func(to, from string) error { copied = append(copied, from); return copyWhole(to, from) }
	before := all(t, filepath.Dir(self))
	if err := p.row(self, "").Install(); err != nil {
		t.Fatal(err)
	}
	isWhole(t, p, m) // and so nothing of the helper that lies beside the download
	if !slices.Equal(copied, []string{self}) {
		t.Errorf("it copied %q", copied)
	}
	if now := all(t, p.data); !maps.Equal(now, kept) {
		t.Errorf("the settings are %q now", now)
	}
	if now := all(t, filepath.Dir(self)); !maps.Equal(now, before) {
		t.Errorf("where it was opened there is %q now", now)
	}
	// And the list of installed apps can take it away again.
	if err := errors.Join(p.mayLeave(p.program()), p.remove(os.Remove)); err != nil {
		t.Fatal(err)
	}
	if now := all(t, p.data); !maps.Equal(now, kept) || len(m.keys) > 0 || m.menu != "" || len(all(t, p.dir)) > 0 {
		t.Errorf("after removing there are %q, %v and %q", now, m.keys, m.menu)
	}
	if p.row(self, "").There() {
		t.Error("who removed it cannot install it again")
	}
}

// A cut leaves no installed one, so the row is still there, and a second press makes it whole.
func TestInstallFromSettingsAfterACut(t *testing.T) {
	for name, left := range map[string]map[string]string{
		"while it copied":      {programFile + freshExt: "the pro"},
		"without entries":      {programFile: "the program"},
		"between two names":    {programFile + beforeExt: "older", programFile + freshExt: "the program"},
		"before it cleaned up": {programFile: "the program", programFile + beforeExt: "older"},
	} {
		t.Run(name, func(t *testing.T) {
			p, m, self, _ := used(t)
			for name, text := range left {
				writes(t, filepath.Join(p.dir, name), text)
			}
			if left[programFile] != "" { // it can have come this far too
				m.menu = p.program()
				m.Set(appPathsKey, map[string]any{"": p.program(), "Path": p.dir})
			}
			x := p.row(self, "")
			if x.There() {
				t.Fatal("half of one counts as installed")
			}
			if err := x.Install(); err != nil {
				t.Fatal(err)
			}
			isWhole(t, p, m)
		})
	}
}

func TestInstallFromSettingsThatFails(t *testing.T) {
	for step, says := range map[string]string{
		"menu":                "the Start menu of Windows cannot be written, so nothing was installed",
		"set " + appPathsKey:  "Windows does not let Workmate make its entries, so nothing was installed",
		"set " + uninstallKey: "Windows does not let Workmate make its entries, so nothing was installed",
	} {
		p, m, self, kept := used(t)
		m.fails = step
		x := p.row(self, "")
		if err := x.Install(); err == nil || err.Error() != says {
			t.Errorf("%s: it says %v", step, err)
		}
		if _, err := os.Stat(p.dir); err == nil || x.There() || m.menu != "" || len(m.keys) > 0 || !maps.Equal(all(t, p.data), kept) {
			t.Errorf("%s: it left %q, %v and %q", step, all(t, p.dir), m.keys, m.menu)
		}
		m.fails = ""
		if err := x.Install(); err != nil {
			t.Fatal(err)
		}
		isWhole(t, p, m)
	}
}

// Somebody can have a build of their own elsewhere, with entries that a script of theirs made.
func TestInstallFromSettingsKeepsOwnEntries(t *testing.T) {
	for what, enters := range map[string]func(m *madeUp, own string){
		"the Start menu":             func(m *madeUp, own string) { m.menu = own },
		"App Paths of Windows":       func(m *madeUp, own string) { m.Set(appPathsKey, map[string]any{"": `"` + own + `"`}) },
		"the list of installed apps": func(m *madeUp, own string) { m.Set(uninstallKey, map[string]any{"InstallLocation": own}) },
	} {
		p, m, self, _ := used(t)
		enters(m, self)
		menu, keys := m.menu, maps.Clone(m.keys)
		err := p.row(self, "").Install()
		if err == nil || err.Error() != what+" has a Workmate already, which leads to "+self+". That stays as it is, so nothing was installed. Take that entry away first if you want this one" {
			t.Errorf("%s: it says %v", what, err)
		}
		if _, err := os.Stat(p.dir); err == nil || m.menu != menu || !maps.EqualFunc(m.keys, keys, maps.Equal) {
			t.Errorf("%s: there are %q, %q and %v", what, all(t, p.dir), m.menu, m.keys)
		}
	}
}

func TestInstallFromSettingsNeverOverANewerOne(t *testing.T) {
	for there, says := range map[string]string{
		"older":          "",
		"the program":    "",
		"newer":          "a newer Workmate stands in ",
		"without a time": "nobody can tell which one is newer, so nothing was installed",
	} {
		p, m, self, _ := used(t)
		writes(t, p.program(), there)
		err := p.row(self, "").Install()
		if says == "" {
			if err != nil {
				t.Errorf("over %s: %v", there, err)
			}
			isWhole(t, p, m)
			continue
		}
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("over %s it says %v", there, err)
		}
		if now := all(t, p.dir); len(now) != 1 || now[programFile] != there || m.menu != "" || len(m.keys) > 0 {
			t.Errorf("over %s: there are %q, %q and %v", there, now, m.menu, m.keys)
		}
	}
	p, _, self, _ := used(t)
	writes(t, self, "an own build without a time")
	writes(t, p.program(), "older")
	if err := p.row(self, "").Install(); err == nil || !strings.Contains(err.Error(), "nobody can tell") {
		t.Errorf("a build without a time says %v", err)
	}
}

// The time of a build is what Go wrote in it. This test is one, but go test writes no time.
func TestInstallKnowsNoTimeOfWhatIsNoBuild(t *testing.T) {
	file := filepath.Join(t.TempDir(), programFile)
	writes(t, file, "no program")
	if at := builtFrom(file); !at.IsZero() {
		t.Errorf("it is from %v", at)
	}
}

// Two files whose names differ only in capitals are two, on a disk that keeps them apart.
func TestInstallKeepsTwoFilesApart(t *testing.T) {
	dir := t.TempDir()
	one, other := filepath.Join(dir, "Workmate"), filepath.Join(dir, "workmate")
	writes(t, one, "one")
	if isSame(one, filepath.Join(dir, "another")) {
		t.Error("what is there is the same as what is not")
	}
	if _, err := os.Stat(other); err == nil {
		t.Skip("this disk does not keep names apart by their capitals")
	}
	if isSame(one, other) {
		t.Error("only one of the two is there, and they are the same")
	}
	writes(t, other, "other")
	if isSame(one, other) {
		t.Error("two files are the same")
	}
}
