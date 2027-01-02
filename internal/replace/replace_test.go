package replace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/wire"
)

// The test program plays all parts, each as a process of its own. Copies of it stand
// for versions of the app: what one does is written behind the end of its file, so
// that each is another file, as real versions are. None of them opens a port, and the
// server is a file; for the real app and server see real_test.go.

const tail = "\nstand-in:"

// stand is a copy of this program that acts as something else.
func stand(t *testing.T, to, role string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if i := bytes.LastIndex(b[max(0, len(b)-200):], []byte(tail)); i >= 0 {
		t.Fatal("this is a copy already")
	}
	// A program that another test starts just now would get this file with it, open to
	// write, until it runs. Linux starts no file that somebody can write: "text file
	// busy". With this lock no program begins until the file is closed.
	syscall.ForkLock.RLock()
	err = os.WriteFile(to, append(b, tail+role...), 0o700)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
}

func roleOf(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, 200)
	i, err := f.Stat()
	if err != nil {
		return ""
	}
	n, _ := f.ReadAt(b, max(0, i.Size()-200))
	_, role, _ := strings.Cut(string(b[:n]), tail)
	return role
}

var quick = times{Look: 20 * time.Millisecond, Ask: 20 * time.Second, Lost: 3 * time.Second, Answer: 2 * time.Second, Link: 6 * time.Second, Relink: time.Second, Silent: 9 * time.Second,
	Settle: 300 * time.Millisecond, Close: time.Second, End: 10 * time.Second, Gone: time.Minute, InUse: 2 * time.Second, Command: 20 * time.Second}

// cutAt makes the program end hard at that point: its name, or counted from 1. With #2
// behind the name it is the second time that it comes there.
const cutAt = "WORKMATE_TEST_CUT"

// A session can run these tests, so what they start only looks whether that is so if
// it has this in its environment.
const looksItself = "WORKMATE_TEST_LOOKS"

// ofSession is so if a session runs them.
var ofSession = agent.InSession()

func TestMain(m *testing.M) {
	self, _ := os.Executable()
	args := os.Args[1:]
	if os.Getenv(looksItself) == "" {
		inSession = func() bool { return false }
	}
	trustsTheTest()
	theDocker = func() docker { return madeUp{os.Getenv(dockerAt)} } // never the real one
	switch role := roleOf(self); {
	case os.Getenv(triesTo) != "":
		tries(os.Getenv(triesTo))
	case realRole(role, args):
	case role == "updater": // the program with nothing before its words, as a button starts it
		t := quick
		if os.Getenv(isReal) != "" {
			t = slower
		}
		os.Exit(run(args, os.Stdin, os.Stdout, t))
	case role != "":
		os.Exit(standIn(role))
	case len(args) > 1 && args[0] == "reach":
		os.Exit(reaches(args[1], args[2:]))
	case len(args) > 2 && args[0] == "renew":
		os.Exit(renews(args[1], args[2]))
	case len(args) > 0 && args[0] == "update":
		n, _ := strconv.Atoi(os.Getenv(cutAt))
		name, nth, _ := strings.Cut(os.Getenv(cutAt), "#")
		times, _ := strconv.Atoi(nth)
		passed = func(point string) {
			if point == name {
				times--
			}
			if n--; n == 0 || point == name && times <= 0 {
				os.Exit(99)
			}
		}
		t := quick
		if os.Getenv(isReal) != "" {
			t = slower
		}
		os.Exit(run(args[1:], os.Stdin, os.Stdout, t))
	default:
		os.Exit(m.Run())
	}
}

// fake is the server: a file in a folder of its own.
type fake struct {
	Phase, Run, Version string
	Silent, Far         bool // it does not answer; no app can link to it
	Asked               []string

	Whose  string   // by ID, the computer that the update is about
	Others []string // more computers that are linked, by ID: the name is before the point
	Next   string   // whose update begins as soon as this one is over
}

// here is the ID of the computer with the app of the test. Its name is "pc".
const here = "pc.1"

func nameOf(id string) string { name, _, _ := strings.Cut(id, "."); return name }

// read tries again, because on Windows it fails for a moment while somebody puts a new
// file there. Else the server would be one without a version, which is no answer.
func (f *fake) read(dir string) {
	var b []byte
	patient(time.Second, func() (err error) { b, err = os.ReadFile(filepath.Join(dir, "server.json")); return err })
	json.Unmarshal(b, f)
}

func (f fake) write(dir string) {
	b, _ := json.Marshal(f)
	whole(filepath.Join(dir, "server.json"), b)
}

// change is for all that read the server and write it again: a command that asks it, a
// person on the page, an app that links. One at a time, or one writes over what another
// changed meanwhile.
func change(dir string, f func(*fake)) {
	free, err := lock(filepath.Join(dir, "server.lock"))
	for began := time.Now(); err != nil; free, err = lock(filepath.Join(dir, "server.lock")) {
		if time.Since(began) > 20*time.Second {
			panic(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	defer free()
	var x fake
	x.read(dir)
	f(&x)
	x.write(dir)
}

// whole writes a file in one step, so that nobody reads half of it. On Windows that
// fails for a moment while somebody reads.
func whole(path string, b []byte) {
	part := fmt.Sprintf("%s.%d-%d", path, os.Getpid(), time.Now().UnixNano())
	if os.WriteFile(part, b, 0o600) != nil {
		return
	}
	if patient(time.Second, func() error { return os.Rename(part, path) }) != nil {
		os.Remove(part)
	}
}

// linked gives the run of the app that is there now. An app that is ended counts a
// little longer, because on a busy computer a living one can be silent that long.
func linked(dir string) string {
	i, err := os.Stat(filepath.Join(dir, "run"))
	if err != nil || time.Since(i.ModTime()) > 3*time.Second {
		return ""
	}
	b, _ := os.ReadFile(filepath.Join(dir, "run"))
	return string(b)
}

func reaches(dir string, args []string) (code int) {
	change(dir, func(f *fake) { code = f.answers(dir, args, os.Stdout) })
	return code
}

func (f *fake) answers(dir string, args []string, out io.Writer) int {
	if f.Silent {
		fmt.Fprintln(os.Stderr, "no such container")
		return 1
	}
	if len(args) < 2 || args[0] != "update" {
		return 2
	}
	f.Asked = append(f.Asked, args[1])
	run := linked(dir)
	if f.Far || os.Remove(filepath.Join(dir, "away")) == nil { // away is for one answer only
		run = ""
	}
	if f.Whose == "" {
		f.Whose = here
	}
	if f.Phase == wire.UpdateReady && f.Whose == here && run != "" && run != f.Run {
		if f.Phase = wire.UpdateDone; f.Next != "" {
			f.Phase, f.Whose, f.Run = wire.UpdateReady, f.Next, "run of "+f.Next
		}
	}
	x := server.UpdateState{Computer: nameOf(f.Whose), ComputerID: f.Whose, Run: f.Run, Linked: run != "" || f.Whose != here, Server: f.Version, Apps: []server.UpdateApp{}}
	for _, id := range f.Others {
		x.Apps = append(x.Apps, server.UpdateApp{Name: nameOf(id), ID: id, Run: "run of " + id, Version: "old", Pauses: true})
	}
	if run != "" {
		x.Apps = append(x.Apps, server.UpdateApp{Name: "pc", ID: here, Run: run, Version: strings.Split(run, "-")[0], Pauses: true})
	}
	switch args[1] {
	case "prepare":
		on := slices.Clone(x.Apps)
		if len(args) > 2 {
			on = slices.DeleteFunc(on, func(a server.UpdateApp) bool { return a.Name != args[2] && a.ID != args[2] })
		}
		switch active := f.Phase == wire.UpdateReady || f.Phase == wire.UpdateGathering; {
		case len(on) == 0:
			fmt.Fprintln(out, "no such computer is linked now")
			return 2
		case len(on) > 1:
			fmt.Fprintln(out, "more than one computer is linked; say which one")
			return 2
		case active && f.Whose != on[0].ID:
			fmt.Fprintln(out, "an update of another computer goes on; call that off first")
			return 2
		}
		f.Phase, f.Whose, f.Run = wire.UpdateReady, on[0].ID, on[0].Run
		if is(dir, "choose") {
			f.Phase = wire.UpdateGathering
		}
		return 0
	case "status", "wait":
		if f.Phase == wire.UpdateGathering && args[1] == "wait" && is(dir, "waited") {
			f.Phase = wire.UpdateReady
		}
		x.Phase = f.Phase
		switch f.Phase {
		case wire.UpdateGathering:
			x.Code = server.UpdateChoose
			x.Steps = []server.UpdateStep{{Step: wire.Step{ID: "long1", Kind: wire.StepBackground}, Long: true}}
			if args[1] == "wait" {
				os.WriteFile(filepath.Join(dir, "waited"), nil, 0o600)
			}
		case "", wire.UpdateOff:
			x.Code = server.UpdateOffNow
		}
		if args[1] == "wait" {
			fmt.Fprint(out, x.Text())
		} else {
			fmt.Fprintln(out, "a word of the program in between")
			json.NewEncoder(out).Encode(x)
		}
		return x.Code
	case "stop":
		if len(args) < 3 || args[2] != "long1" {
			fmt.Fprintln(out, "nothing that an update waits for has this ID")
			return 2
		}
		f.Phase = wire.UpdateReady
		return 0
	case "quit":
		if f.Whose != here { // the app there closes, and nobody starts it again
			f.Others = slices.DeleteFunc(f.Others, func(id string) bool { return id == f.Whose })
			return 0
		}
		if is(dir, "deaf") {
			return 2
		}
		os.WriteFile(filepath.Join(dir, "quit"), nil, 0o600)
		return 0
	case "cancel":
		if f.Phase != wire.UpdateReady && f.Phase != wire.UpdateGathering {
			return 2
		}
		f.Phase = wire.UpdateOff
		return 0
	}
	return 2
}

// renews is the command that replaces the server.
func renews(dir, how string) int {
	change(dir, func(f *fake) { f.Version, f.Silent, f.Far = how, how == "silent", how == "far" })
	if how == "fails" {
		return 3
	}
	return 0
}

// standIn is a version of the app without its window.
func standIn(role string) int {
	dir, far := os.Getenv("WORKMATE_DIR"), os.Getenv("WORKMATE_TEST_SERVER")
	os.Remove(filepath.Join(far, "quit"))
	if role != "old" && role != "new" {
		// It wrote something before it failed: its settings, and what sessions did.
		os.WriteFile(filepath.Join(dir, "config.json"), []byte(strings.Replace(mySettings, "mine", "changed", 1)), 0o600)
		for _, name := range newer {
			f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				return 7
			}
			f.WriteString("new\n")
			f.Close()
		}
	}
	goes := true
	switch role {
	case "ends":
		return 1
	case "rights": // a person changed the rights before it failed
		f, _ := os.OpenFile(filepath.Join(dir, "setup.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
		f.WriteString("{}\n")
		f.Close()
		return 1
	case "mute":
		goes = false
	case "far", "desk": // a person switches that off in its window, and nothing is in the history
		goes = false
		os.WriteFile(filepath.Join(dir, "config.json"), []byte(strings.Replace(mySettings, `"`+role+`":true,`, "", 1)), 0o600)
	}
	run := fmt.Sprintf("%s-%d-%d", role, os.Getpid(), time.Now().UnixNano())
	if goes {
		whole(filepath.Join(far, "run"), []byte(run))
	}
	if role == "flash" { // it links, and is gone so soon that nobody can be sure to see it
		// The real server has a link on disk before the app hears of it. So this ends
		// only after that is written.
		change(far, func(f *fake) { f.Phase = wire.UpdateDone })
		time.AfterFunc(2*quick.Look, func() { os.Exit(1) })
	}
	for began := time.Now(); time.Since(began) < 3*time.Minute && is(far, ""); time.Sleep(20 * time.Millisecond) {
		if now := time.Now(); goes && os.Chtimes(filepath.Join(far, "run"), now, now) != nil { // it is there, and stays as it is
			whole(filepath.Join(far, "run"), []byte(run))
		}
		if is(far, "quit") && !is(far, "deaf") {
			os.Remove(filepath.Join(far, "quit"))
			os.Remove(filepath.Join(far, "run"))
			return 0
		}
	}
	return 0
}

// mySettings are those of the old app. What a person switches off is not in the file any more.
const mySettings = `{"name":"pc","home":"server","key":"a-made-up-key","far":true,"desk":true,"made":"mine"}`

// newer are the files that never go back.
var newer = []string{"work.json", "outbox.jsonl", "servers.json", "files.json", filepath.Join("server", "sessions", "a.jsonl")}

// place is a computer with an app and a server.
type place struct {
	t                        *testing.T
	dir, app, fresh, set, at string // at is of the server
	self                     string
}

func newPlace(t *testing.T, fresh string) *place {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &place{t: t, dir: dir, set: filepath.Join(dir, "the settings"), at: filepath.Join(dir, "far server")}
	if p.self, err = os.Executable(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(p.set, "server", "sessions"), p.at, filepath.Join(dir, "my apps"), filepath.Join(dir, "a build")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p.app, p.fresh = filepath.Join(dir, "my apps", "work mate.exe"), filepath.Join(dir, "a build", "work mate.exe")
	stand(t, p.app, "old")
	stand(t, p.fresh, fresh)
	p.put("config.json", mySettings)
	p.put("vpn.conf", "a key")
	p.put("setup.jsonl", "{}\n")
	for _, name := range newer {
		p.put(name, "old\n")
	}
	fake{Version: "old"}.write(p.at)
	t.Cleanup(func() {
		os.Remove(filepath.Join(p.at, "run"))
		for range 100 { // also what a failed test left
			list, _ := runsFrom(p.app)
			for _, pid := range list {
				end(pid)
			}
			if len(list) == 0 {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Error("an app still runs")
	})
	return p
}

func (p *place) put(name, text string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.set, name), []byte(text), 0o600); err != nil {
		p.t.Fatal(err)
	}
}

func (p *place) has(name string) string {
	b, _ := os.ReadFile(filepath.Join(p.set, name))
	return string(b)
}

func (p *place) env(more ...string) []string {
	return append(os.Environ(), append([]string{"WORKMATE_DIR=" + p.set, "WORKMATE_TEST_SERVER=" + p.at}, more...)...)
}

// open starts the app by hand, and waits until it is linked if it does that.
func (p *place) open() {
	p.t.Helper()
	was := linked(p.at)
	c, err := startApart(func() *exec.Cmd {
		c := exec.Command(p.app)
		c.Env = p.env()
		return c
	})
	if err != nil {
		p.t.Fatal(err)
	}
	go c.Wait()
	if r := roleOf(p.app); r == "old" || r == "new" {
		p.soon("the app links", func() bool { run := linked(p.at); return run != "" && run != was })
	}
}

func (p *place) soon(what string, ok func() bool) {
	p.t.Helper()
	for began := time.Now(); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Since(began) > 20*time.Second {
			p.t.Fatalf("waited in vain: %s; %s", what, p.has("replace.json"))
		}
	}
}

func (p *place) quoted(words ...string) string { return `"` + strings.Join(words, `" "`) + `"` }

func (p *place) appArgs() []string { return []string{"-app", p.app, "-new", p.fresh} }

func (p *place) serverArgs(how string) []string {
	return []string{"-replace", p.quoted(p.self, "renew", p.at, how), "-back", p.quoted(p.self, "renew", p.at, "old")}
}

func (p *place) command(env []string, args ...string) *exec.Cmd {
	c := exec.Command(p.self, append([]string{"update", "-server", p.quoted(p.self, "reach", p.at)}, args...)...)
	c.Env = p.env(env...)
	return c
}

func code(err error) int {
	var no *exec.ExitError
	if errors.As(err, &no) {
		return no.ExitCode()
	} else if err != nil {
		return -1
	}
	return 0
}

// update runs the program to its end.
func (p *place) update(want int, args ...string) string {
	p.t.Helper()
	b, err := p.command(nil, args...).CombinedOutput()
	if got := code(err); got != want {
		p.t.Fatalf("it ended with %d, want %d:\n%s\n%s", got, want, b, p.has("replace.json"))
	}
	return string(b)
}

func (p *place) state() (s state) {
	json.Unmarshal([]byte(p.has("replace.json")), &s)
	return s
}

func (p *place) server() (f fake) {
	f.read(p.at)
	return f
}

// check looks how it is at the end: which app runs, once, and that nothing is left.
func (p *place) check(role, outcome string) {
	p.t.Helper()
	if got := roleOf(p.app); got != role {
		p.t.Errorf("the app is %q, want %q", got, role)
	}
	if list, err := runsFrom(p.app); len(list) != 1 {
		p.t.Errorf("%d apps run: %v", len(list), err)
	}
	p.soon("the app is linked", func() bool { return strings.HasPrefix(linked(p.at), role+"-") })
	if s := p.state(); s.Step != stepOver || s.Outcome != outcome || s.Left != "" {
		p.t.Errorf("%+v", s)
	}
	if f := p.server(); f.Phase == wire.UpdateReady || f.Phase == wire.UpdateGathering {
		p.t.Errorf("the sessions are still held: %+v", f)
	}
	if is(p.set, "before") || is(p.app+newExt, "") || is(p.app+oldExt, "") {
		p.t.Errorf("something is left")
	}
	if role == "new" && !is(p.app+keptExt, "") {
		p.t.Errorf("the old app is not kept")
	}
	if b, _ := filepath.Glob(filepath.Join(p.set, ".new-*")); len(b) > 0 {
		p.t.Errorf("left: %q", b)
	}
}

// keeps checks that what the new version wrote for the sessions is still there.
func (p *place) keeps() {
	p.t.Helper()
	for _, name := range newer {
		if got := p.has(name); !strings.HasPrefix(got, "old\nnew\n") {
			p.t.Errorf("%s went back: %q", name, got)
		}
	}
}

func TestReplacesAppAndServer(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	p.update(exitDone, append(p.appArgs(), p.serverArgs("newer")...)...)
	p.check("new", outcomeNew)
	if s := p.state(); s.App != partNew || s.Server != partNew || s.OldApp != "old" || s.NewApp != "new" || s.OldServer != "old" || s.NewServer != "newer" {
		t.Errorf("%+v", s)
	}
	if roleOf(p.app+keptExt) != "old" || p.has("config.json") != mySettings {
		t.Error("the old app or the settings are not there")
	}
	// Once more with the same app: only the server is replaced then.
	p.update(exitCannot, p.appArgs()...)
	if s := p.state(); s.Outcome != outcomeNothing || !strings.Contains(s.Why, "there already") {
		t.Errorf("%+v", s)
	}
}

func TestReplacesOnlyTheServer(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	was := linked(p.at)
	p.update(exitDone, p.serverArgs("newer")...)
	if f := p.server(); linked(p.at) != was || f.Version != "newer" || f.Phase != wire.UpdateOff || slices.Contains(f.Asked, "quit") {
		t.Errorf("the app was touched, or the sessions are held: %+v", f)
	}
	for _, how := range []string{"silent", "far", "fails"} {
		out := p.update(exitBack, p.serverArgs(how)...)
		if f, s := p.server(), p.state(); linked(p.at) != was || f.Version != "old" || f.Phase != wire.UpdateOff || s.Outcome != outcomeBack || s.Server != partOld || s.App != "" {
			t.Errorf("%s: %+v %+v\n%s", how, f, s, out)
		}
	}
}

func TestGoesBackToTheOldApp(t *testing.T) {
	for role, back := range map[string]bool{"ends": true, "mute": true, "rights": false, "flash": false, "far": false, "desk": false} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, role)
			p.open()
			p.update(exitBack, append(p.appArgs(), p.serverArgs("newer")...)...)
			p.check("old", outcomeBack)
			p.keeps()
			if got := p.has("config.json") == mySettings; got != back {
				t.Errorf("the settings went back: %v, want %v: %s", got, back, p.has("config.json"))
			}
			if s := p.state(); s.Why == "" || s.NewApp == "old" || p.server().Version != "old" {
				t.Errorf("%+v", s)
			}
		})
	}
}

// Wherever it is cut off, a whole version stands there, a person can start that, and
// this program puts all right when it is started again.
func TestCutOffAtEachPoint(t *testing.T) {
	const parts = 4 // beside each other; each has a computer of its own
	for _, role := range []string{"new", "ends"} {
		for part := range parts {
			t.Run(fmt.Sprint(role, part+1), func(t *testing.T) {
				t.Parallel()
				p := newPlace(t, role)
				p.open()
				for point := part + 1; ; point += parts { // each cut is repaired, so the next one can come
					c := p.command([]string{cutAt + "=" + strconv.Itoa(point)}, append(p.appArgs(), p.serverArgs("newer")...)...)
					out, err := c.CombinedOutput()
					if code(err) != 99 {
						if want := map[string]int{"new": exitDone, "ends": exitBack}[role]; code(err) != want || point < 8 {
							t.Fatalf("point %d: %v\n%s", point, err, out)
						}
						return // it came to its end before that point
					}
					if point > 60 {
						t.Fatal("it never comes to an end")
					}
					p.cut(point, role)
				}
			})
		}
	}
}

func (p *place) cut(point int, role string) {
	p.t.Helper()
	if now := roleOf(p.app); now != "old" && now != role {
		p.t.Fatalf("point %d: at the place of the app is %q", point, now)
	}
	if point%2 == 0 { // a person starts what is there
		if list, _ := runsFrom(p.app); len(list) == 0 {
			p.open()
		}
	}
	out, err := p.command(nil, append(p.appArgs(), p.serverArgs("newer")...)...).CombinedOutput()
	if got := code(err); got != exitDone && got != exitBack {
		p.t.Fatalf("point %d: %d\n%s", point, got, out)
	}
	now := roleOf(p.app)
	if now != "old" && now != "new" {
		p.t.Fatalf("point %d: %q stays\n%s", point, now, out)
	}
	p.check(now, map[string]string{"new": outcomeNew, "old": outcomeBack}[now])
	if p.t.Failed() {
		p.t.Fatalf("point %d\n%s", point, out)
	}
	if !strings.Contains(p.has("config.json"), "mine") && role == "new" {
		p.t.Errorf("point %d: %s", point, p.has("config.json"))
	}
	if now == "new" { // the old one again, for the next point
		for list, _ := runsFrom(p.app); len(list) > 0; list, _ = runsFrom(p.app) {
			end(list[0])
			time.Sleep(20 * time.Millisecond)
		}
		if err := patient(5*time.Second, func() error { return os.Rename(p.app+keptExt, p.app) }); err != nil {
			p.t.Fatal(err)
		}
		p.open()
	}
	f := p.server()
	f.Phase, f.Version = "", "old"
	f.write(p.at)
}

// A next start never puts settings over what an app wrote since then.
func TestSettingsOnlyGoBackAtOnce(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "ends")
	r := &runner{t: quick, dir: p.set, out: io.Discard, st: state{Place: p.app}}
	r.ask = func(_ context.Context, out io.Writer, _ ...string) int {
		json.NewEncoder(out).Encode(server.UpdateState{Phase: wire.UpdateReady, Server: "x"})
		return 0
	}
	r.o.reach = []string{"x"}
	if err := r.keepSettings(); err != nil {
		t.Fatal(err)
	}
	p.put("config.json", strings.Replace(mySettings, "mine", "changed", 1))
	r.judge()
	p.put("config.json", "of the old one, later")
	r.settingsBack()
	if got := p.has("config.json"); got != "of the old one, later" {
		t.Errorf("%q", got)
	}
	p.put("config.json", strings.Replace(mySettings, "mine", "changed", 1))
	r.settingsBack()
	if got := p.has("config.json"); !strings.Contains(got, "mine") {
		t.Errorf("%q", got)
	}
}

func TestAnAppThatDoesNotClose(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	os.WriteFile(filepath.Join(p.at, "deaf"), nil, 0o600)
	p.open()
	p.update(exitDone, p.appArgs()...)
	p.check("new", outcomeNew)
}

// On a busy computer a look at what runs can take longer than the app may take to end.
// It was ended then, and going back may not stop there with the new one in place.
func TestAnAppThatIsGoneOnlyLater(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "mute")
	c := exec.Command(p.fresh)
	c.Env = p.env()
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	go c.Wait()
	r := &runner{t: quick, dir: p.set, out: io.Discard, st: state{Place: p.fresh}}
	r.t.End = time.Nanosecond
	if err := r.endApp(); err != nil || !r.closed() {
		t.Errorf("%v, closed: %v", err, r.closed())
	}
}

// The time for a refusal counts from the first one in a row: one look that goes wrong
// after a long wait is none, nor is a second start that is gone before it can be ended.
func TestOneRefusalAfterALongWait(t *testing.T) {
	t.Parallel()
	r := &runner{t: quick, out: io.Discard}
	r.t.Look, r.t.End = 5*time.Millisecond, 50*time.Millisecond
	began, failed, again := time.Now(), false, false
	r.looks = func() ([]int, error) {
		switch long := time.Since(began); {
		case long < 2*r.t.End:
			return []int{1}, nil
		case !failed:
			failed = true
			return nil, errors.New("no list")
		case !again:
			again = true
			return []int{1, 2}, nil
		case long < 4*r.t.End:
			return []int{1}, nil
		}
		return nil, nil
	}
	r.ends = func(pid int) error {
		if pid == 2 {
			return errors.New("it is gone")
		}
		return nil
	}
	if err := r.endApp(); err != nil {
		t.Error(err)
	}
	r.looks, r.ends = func() ([]int, error) { return []int{2}, nil }, func(int) error { return errors.New("no") }
	if err := r.endApp(); err == nil { // that one is refused each time
		t.Error("it waits for what never ends")
	}
}

// resting is the program in this process, at the moment that the sessions rest and all
// is laid ready. What it starts gets the environment of this process, so a test that
// uses it is not beside others.
func (p *place) resting() *runner {
	p.t.Helper()
	p.t.Setenv("WORKMATE_TEST_SERVER", p.at)
	p.open()
	r := p.runner()
	if err := r.begin(context.Background()); err != nil {
		p.t.Fatal(err)
	}
	if err := r.ready(context.Background()); err != nil {
		p.t.Fatal(err)
	}
	r.st.Step, r.st.App = stepApp, partBegun
	if err := r.save(); err != nil {
		p.t.Fatal(err)
	}
	return r
}

func (p *place) runner() *runner {
	r := &runner{t: quick, dir: p.set, out: io.Discard}
	r.o = options{reach: []string{p.self, "reach", p.at}, app: p.app, fresh: p.fresh, name: "pc", settings: p.set, moved: true}
	r.reaches()
	return r
}

// freeSoon lets go of a file a second after that is so. Until then nothing starts it.
func freeSoon(free func(), ok func() bool) {
	go func() {
		for began := time.Now(); !ok() && time.Since(began) < 20*time.Second; {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(time.Second)
		free()
	}()
}

// No system starts a program that something has open to write. If that is so just after
// the app was put in place, a good update may not go back for it.
func TestTheNewAppStartsOnceItsFileIsFree(t *testing.T) {
	p := newPlace(t, "new")
	r := p.resting()
	freeSoon(writes(t, p.app+newExt), func() bool { return !is(p.app+newExt, "") })
	if err := r.renewApp(); err != nil {
		t.Fatal(err)
	}
	if list, err := runsFrom(p.app); len(list) != 1 || !strings.HasPrefix(linked(p.at), "new-") {
		t.Errorf("%d apps run, linked %q: %v", len(list), linked(p.at), err)
	}
}

// The same for the old one, or no Workmate runs at the end.
func TestTheOldAppStartsOnceItsFileIsFree(t *testing.T) {
	p := newPlace(t, "ends")
	r := p.resting()
	why := r.renewApp()
	if why == nil {
		t.Fatal("it works")
	}
	freeSoon(writes(t, p.app+oldExt), func() bool { return slices.Contains(p.server().Asked, "back") }) // that is just before it starts
	if got := r.goBack(why.Error()); got != exitBack {
		t.Errorf("%d", got)
	}
	p.check("old", outcomeBack)
}

// The old app was asked to close, and is only gone after the program gave up on that.
// Somebody has to start it again then, and never while it still runs.
func TestTheOldAppStartsAgainOnceItIsGone(t *testing.T) {
	p := newPlace(t, "new")
	os.WriteFile(filepath.Join(p.at, "deaf"), nil, 0o600)
	r := p.resting()
	was := linked(p.at)
	r.t.Close, r.t.End = 50*time.Millisecond, 100*time.Millisecond
	r.ends = func(int) error { return errors.New("the system does not let it") }
	why := r.renewApp()
	if why == nil {
		t.Fatal("it was ended")
	}
	time.AfterFunc(3*time.Second, func() {
		list, _ := runsFrom(p.app)
		for _, pid := range list {
			end(pid)
		}
	})
	if got := r.goBack(why.Error()); got != exitBack {
		t.Errorf("%d", got)
	}
	p.check("old", outcomeBack)
	if linked(p.at) == was {
		t.Error("it was not started again")
	}
}

// If a person starts the app while the program tries, it does not start a second one.
func TestThereAreNeverTwoApps(t *testing.T) {
	p := newPlace(t, "new")
	r := p.resting()
	if gone, began, err := r.start(); gone != nil || began || err != nil {
		t.Errorf("began %v: %v", began, err)
	}
	if list, err := runsFrom(p.app); len(list) != 1 {
		t.Errorf("%d apps run: %v", len(list), err)
	}
}

// The pages may not say that the old version is back while the new one is in place. The
// next start goes on with it, and then they do.
func TestThePagesHearWhatIsNotBack(t *testing.T) {
	p := newPlace(t, "mute")
	r := p.resting()
	r.t.Link, r.t.End = 300*time.Millisecond, 100*time.Millisecond
	why := r.renewApp()
	if why == nil {
		t.Fatal("it works")
	}
	r.ends = func(int) error { return errors.New("the system does not let it") }
	if got := r.goBack(why.Error()); got != exitBack || roleOf(p.app) != "mute" {
		t.Errorf("%d, the app is %q", got, roleOf(p.app))
	}
	if asked := p.server().Asked; !slices.Contains(asked, "unfinished") || slices.Contains(asked, "back") {
		t.Errorf("the pages hear %q", asked)
	}
	if s := p.state(); s.Step != stepBack || s.Left == "" || s.Ended == 0 {
		t.Errorf("%+v", s)
	}
	r = p.runner()
	if err := r.load(); err != nil {
		t.Fatal(err)
	}
	if got := r.repair(); got != exitBack || !slices.Contains(p.server().Asked, "back") {
		t.Errorf("%d, the pages hear %q", got, p.server().Asked)
	}
	p.check("old", outcomeBack)
}

func TestAFullDiskTouchesNothing(t *testing.T) {
	p := newPlace(t, "new")
	p.open()
	was := linked(p.at)
	room = func(f *os.File) io.Writer { return fullDisk{} }
	defer func() { room = func(f *os.File) io.Writer { return f } }()
	t.Setenv("WORKMATE_DIR", p.set)
	var out bytes.Buffer
	args := append([]string{"-server", p.quoted(p.self, "reach", p.at)}, p.appArgs()...)
	if got := run(args, nil, &out, quick); got != exitCannot || !strings.Contains(out.String(), "no room") {
		t.Errorf("%d %s", got, &out)
	}
	if linked(p.at) != was || slices.Contains(p.server().Asked, "prepare") {
		t.Error("the app or its sessions were touched")
	}
	p.check("old", outcomeNothing)
}

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("no room") }

func TestOnlyOneAtATime(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	free, err := lock(filepath.Join(p.set, "replace.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if out := p.update(exitCannot, p.appArgs()...); !strings.Contains(out, "at work already") || p.has("replace.json") != "" {
		t.Error(out)
	}
	if out := p.update(exitCannot, append(p.appArgs(), "-apart")...); !strings.Contains(out, "at work already") {
		t.Error(out)
	}
	free()
	// On Unix a program that another test starts just now has the files of this one open too,
	// until it runs, and the lock goes with the last of them.
	p.soon("the lock is free", func() bool {
		free, err := lock(filepath.Join(p.set, "replace.lock"))
		if err == nil {
			free()
		} else if !errors.Is(err, errTaken) {
			t.Fatal(err)
		}
		return err == nil
	})
}

func TestAPersonChooses(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]struct {
		code  int
		asked string
	}{"w\n": {exitDone, "wait"}, "nonsense\nlong1\n": {exitDone, "stop"}, "c\n": {exitOff, "cancel"}} {
		p := newPlace(t, "new")
		os.WriteFile(filepath.Join(p.at, "choose"), nil, 0o600)
		p.open()
		c := p.command(nil, p.appArgs()...)
		c.Stdin = strings.NewReader(in)
		out, err := c.CombinedOutput()
		if got := code(err); got != want.code || !slices.Contains(p.server().Asked, want.asked) || !strings.Contains(string(out), "long1") {
			t.Errorf("%q: %d %q\n%s", in, got, p.server().Asked, out)
		}
	}
}

// Without a window the choice is for the page, and it lives on without its starter.
func TestApart(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	os.WriteFile(filepath.Join(p.at, "choose"), nil, 0o600)
	p.open()
	c := p.command(nil, append(p.appArgs(), "-apart")...)
	var out bytes.Buffer
	c.Stdout = &out
	ended := endsWithStarter(t, c)
	if err := c.Wait(); err != nil || !strings.Contains(out.String(), "replace.json") {
		t.Fatalf("%v %s", err, &out)
	}
	ended()
	p.soon("it looks how far that is", func() bool { return p.server().Phase == wire.UpdateGathering })
	time.Sleep(300 * time.Millisecond)
	f := p.server()
	if f.Phase != wire.UpdateGathering || slices.Contains(f.Asked, "wait") || slices.Contains(f.Asked, "stop") {
		t.Errorf("it chose itself: %+v", f)
	}
	p.goesOn()
	p.soon("it is done", func() bool { return p.state().Step == stepOver })
	p.soon("nothing is left", func() bool { return !is(p.set, "before") })
	p.check("new", outcomeNew)
}

func TestWhatItRefuses(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	secret := "hunter2"
	for says, args := range map[string][]string{
		"belong together":     {"-app", p.app},
		"nothing to replace":  {"-computer", "pc"},
		"does not know":       append(p.appArgs(), "-replace", "x", secret),
		"that program is not": append(p.appArgs(), "-replace", "no-such-program-here "+secret, "-back", "x"),
		"quote does not":      append(p.appArgs(), "-replace", `"x `+secret, "-back", "x"),
		"is not there":        {"-app", p.app + "x", "-new", p.fresh},
		"not a program":       {"-app", p.app, "-new", p.set},
	} {
		if out := p.update(exitCannot, args...); !strings.Contains(out, says) || strings.Contains(out, secret) {
			t.Errorf("%q: %s", says, out)
		}
	}
	c := exec.Command(p.self, append([]string{"update"}, p.appArgs()...)...)
	c.Env = p.env()
	if b, err := c.CombinedOutput(); code(err) != exitCannot || !strings.Contains(string(b), "Give -server") || !strings.Contains(string(b), "admin.sock") {
		t.Errorf("without a server: %v %s", err, b)
	}
	if len(p.server().Asked) > 1 { // that of the app that is not there
		t.Logf("asked %q", p.server().Asked)
	}
	if slices.Contains(p.server().Asked, "prepare") {
		t.Error("it began")
	}
	// Commands do not come into what it leaves behind.
	args := append(p.appArgs(), "-replace", p.quoted(p.self, "renew", p.at, "fails")+" "+secret, "-back", p.quoted(p.self, "renew", p.at, "old"))
	if out := p.update(exitBack, args...); strings.Contains(out+p.has("replace.json"), secret) {
		t.Errorf("%s %s", out, p.has("replace.json"))
	}
}

func TestWords(t *testing.T) {
	for in, want := range map[string][]string{
		"a b  c": {"a", "b", "c"}, `"C:\My Apps\x.exe" -f 'a b'`: {`C:\My Apps\x.exe`, "-f", "a b"}, `a "" b`: {"a", "", "b"}, `x="a b"`: {"x=a b"}, `a\ b`: {`a\`, "b"},
		"": nil, "  ": nil, `a "b`: nil, `"" a`: nil,
	} {
		if got, err := words(in); !slices.Equal(got, want) || (err == nil) != (want != nil) {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}

// handed gives the program to a person who keeps versions beside each other, and
// goes on from an update that worked: "old" is kept, and "new" is in use.
func handed(t *testing.T) *place {
	t.Helper()
	p := newPlace(t, "new")
	p.open()
	p.update(exitDone, p.appArgs()...)
	p.check("new", outcomeNew)
	return p
}

// A person who wants the earlier version back gives the one that was kept.
func TestGoesBackByHand(t *testing.T) {
	t.Parallel()
	p := handed(t)
	kept := p.app + keptExt
	back := []string{"-app", p.app, "-new", kept}
	// It does not go through at first. What was kept is still there each time.
	for name, begin := range map[string]func() (args []string, code int){
		"the app is away": func() ([]string, int) {
			f := p.server()
			f.Silent = true
			f.write(p.at)
			return back, exitCannot
		},
		"called off": func() ([]string, int) {
			os.WriteFile(filepath.Join(p.at, "choose"), nil, 0o600)
			return back, exitOff
		},
		"another one fails": func() ([]string, int) {
			ends := filepath.Join(p.dir, "a build", "ends.exe")
			stand(t, ends, "ends")
			return []string{"-app", p.app, "-new", ends}, exitBack
		},
	} {
		args, want := begin()
		c := p.command(nil, args...)
		c.Stdin = strings.NewReader("c\n")
		if out, err := c.CombinedOutput(); code(err) != want {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		if a, b := roleOf(p.app), roleOf(kept); a != "new" || b != "old" {
			t.Fatalf("%s: %q is in use and %q is kept", name, a, b)
		}
		os.Remove(filepath.Join(p.at, "choose"))
		f := p.server()
		f.Silent, f.Phase = false, ""
		f.write(p.at)
		p.soon("the app is linked", func() bool { return strings.HasPrefix(linked(p.at), "new-") })
	}
	for _, x := range [][2]string{{"old", "new"}, {"new", "old"}} { // and forward again
		p.update(exitDone, back...)
		p.check(x[0], outcomeNew)
		if got := roleOf(kept); got != x[1] {
			t.Errorf("%q is kept, want %q", got, x[1])
		}
	}
}

// Any name beside the app can be the new version. It is only read.
func TestTheNewVersionBesideTheApp(t *testing.T) {
	t.Parallel()
	for _, ext := range []string{".new", ".old", keptExt} {
		p := newPlace(t, "new")
		p.open()
		beside := p.app + ext
		stand(t, beside, "new")
		p.update(exitDone, "-app", p.app, "-new", beside)
		p.check("new", outcomeNew)
		if want := map[bool]string{true: "old", false: "new"}[ext == keptExt]; roleOf(beside) != want {
			t.Errorf("%s is %q now", ext, roleOf(beside))
		}
	}
}

// Its own files beside the app are no version, and no file is copied over itself.
func TestItsOwnFilesAreNoVersion(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	for _, ext := range []string{newExt, oldExt} {
		stand(t, p.app+ext, "new")
		if out := p.update(exitCannot, "-app", p.app, "-new", p.app+ext); !strings.Contains(out, "of this program itself") {
			t.Error(out)
		}
		if roleOf(p.app+ext) != "new" || roleOf(p.app) != "old" {
			t.Errorf("%s: %q, and the app is %q", ext, roleOf(p.app+ext), roleOf(p.app))
		}
		os.Remove(p.app + ext)
	}
	if _, err := copyFile(p.fresh, p.fresh, 0o700); err == nil || roleOf(p.fresh) != "new" {
		t.Errorf("%v, and it is %q", err, roleOf(p.fresh))
	}
}

// beside puts more computers on the server.
func (p *place) beside(f func(*fake), ids ...string) {
	x := p.server()
	x.Others = ids
	if f != nil {
		f(&x)
	}
	x.write(p.at)
}

// Another computer on the same server has sessions and an update of its own.
func TestTwoComputers(t *testing.T) {
	theirs := func(f *fake) { f.Phase, f.Whose, f.Run = wire.UpdateReady, "there.1", "run of there.1" }
	untouched := func(t *testing.T, p *place, phase string) {
		t.Helper()
		f := p.server()
		if !slices.Contains(f.Others, "there.1") || phase != "" && (f.Whose != "there.1" || f.Phase != phase) || phase == "" && f.Whose == "there.1" {
			t.Errorf("the other computer was touched: %+v", f)
		}
		if roleOf(p.app) != "old" {
			t.Errorf("the app is %q", roleOf(p.app))
		}
	}
	t.Run("the other one is being updated", func(t *testing.T) {
		t.Parallel()
		for _, more := range [][]string{nil, {"-computer", "pc"}} {
			p := newPlace(t, "new")
			p.open()
			was := linked(p.at)
			p.beside(theirs, "there.1")
			for _, args := range [][]string{p.appArgs(), p.serverArgs("newer"), append(p.appArgs(), p.serverArgs("newer")...)} {
				if out := p.update(exitCannot, append(args, more...)...); !strings.Contains(out, "another computer") {
					t.Error(out)
				}
				untouched(t, p, wire.UpdateReady)
				if linked(p.at) != was || p.server().Version != "old" {
					t.Error("it replaced something, with its sessions at work")
				}
			}
		}
	})
	t.Run("the app here does not run", func(t *testing.T) {
		t.Parallel()
		p := newPlace(t, "new")
		p.beside(nil, "there.1")
		p.update(exitCannot, p.appArgs()...)
		untouched(t, p, "")
	})
	t.Run("the name of the other one", func(t *testing.T) {
		t.Parallel()
		p := newPlace(t, "new")
		p.open()
		p.beside(nil, "there.1")
		for _, name := range []string{"there", "there.1"} {
			if out := p.update(exitCannot, append(p.appArgs(), "-computer", name)...); !strings.Contains(out, "this computer") {
				t.Error(out)
			}
			untouched(t, p, "")
		}
	})
	t.Run("both at rest", func(t *testing.T) {
		t.Parallel()
		p := newPlace(t, "new")
		p.open()
		p.beside(nil, "there.1")
		p.update(exitDone, append(p.appArgs(), p.serverArgs("newer")...)...)
		p.check("new", outcomeNew)
		if f := p.server(); len(f.Others) != 1 || f.Whose != here {
			t.Errorf("%+v", f)
		}
	})
	t.Run("the other one is next", func(t *testing.T) {
		t.Parallel()
		p := newPlace(t, "new")
		p.open()
		p.beside(func(f *fake) { f.Next = "there.1" }, "there.1")
		p.update(exitDone, p.appArgs()...)
		if f := p.server(); roleOf(p.app) != "new" || p.state().Outcome != outcomeNew || f.Whose != "there.1" || f.Phase != wire.UpdateReady || len(f.Others) != 1 {
			t.Errorf("%q %+v %+v", roleOf(p.app), p.state(), f)
		}
	})
	t.Run("one name for both", func(t *testing.T) {
		t.Parallel()
		p := newPlace(t, "new")
		p.open()
		p.beside(nil, "pc.2")
		if out := p.update(exitCannot, p.appArgs()...); !strings.Contains(out, here) || !strings.Contains(out, "pc.2") {
			t.Error(out)
		}
		p.update(exitDone, append(p.appArgs(), "-computer", here)...)
		p.check("new", outcomeNew)
		if f := p.server(); len(f.Others) != 1 {
			t.Errorf("%+v", f)
		}
	})
}

// What counts is the update of this computer, also for whether the settings go back.
func TestOnlyItsOwnUpdateCounts(t *testing.T) {
	t.Parallel()
	x := server.UpdateState{Phase: wire.UpdateReady, Server: "x", Computer: "pc", ComputerID: "pc.2"}
	r := &runner{t: quick, dir: t.TempDir(), out: io.Discard, st: state{Computer: "pc", ComputerID: here}}
	r.o.reach = []string{"x"}
	asked := []string{}
	r.ask = func(_ context.Context, out io.Writer, args ...string) int {
		asked = append(asked, args[0])
		json.NewEncoder(out).Encode(x)
		return 0
	}
	if r.neverLinked() || r.closeApp() == nil {
		t.Error("the update of another computer counts")
	}
	if r.letGo(); slices.Contains(asked, "cancel") || slices.Contains(asked, "quit") {
		t.Errorf("asked %q", asked)
	}
	if x.ComputerID = here; !r.neverLinked() {
		t.Error("its own does not count")
	}
	if r.letGo(); !slices.Contains(asked, "cancel") {
		t.Errorf("asked %q", asked)
	}
}

// Each setting of the app can be a right that a person took away meanwhile, so only
// what surely gives none may differ. A new setting has to be thought of: it stays.
func TestARightThatWasTakenAwayStaysAway(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "ends")
	was := map[string]any{"later": map[string]any{"x": 1}}
	config := reflect.TypeFor[app.Config]()
	for i := range config.NumField() {
		name, _, _ := strings.Cut(config.Field(i).Tag.Get("json"), ",")
		was[name] = "was"
	}
	if len(was) < 18 {
		t.Fatalf("%d settings", len(was))
	}
	text := func(change func(map[string]any)) string {
		now := maps.Clone(was)
		change(now)
		b, _ := json.Marshal(now)
		return string(b)
	}
	goesBack := func(now string) bool {
		t.Helper()
		r := &runner{t: quick, dir: p.set, out: io.Discard, st: state{Place: p.app, Computer: "pc"}}
		r.ask = func(_ context.Context, out io.Writer, _ ...string) int {
			json.NewEncoder(out).Encode(server.UpdateState{Phase: wire.UpdateReady, Server: "x", Computer: "pc"})
			return 0
		}
		r.o.reach = []string{"x"}
		kept := text(func(map[string]any) {})
		p.put("config.json", kept)
		p.put("vpn.conf", "the old way out")
		if err := r.keepSettings(); err != nil {
			t.Fatal(err)
		}
		p.put("config.json", now)
		p.put("vpn.conf", "the new way out")
		r.judge()
		r.settingsBack()
		if p.has("vpn.conf") != "the new way out" {
			t.Error("the VPN went back")
		}
		got := p.has("config.json")
		if got != kept && got != now {
			t.Errorf("neither the old nor the new settings: %s", got)
		}
		return got == kept
	}
	for name := range was {
		for how, now := range map[string]string{"gone": text(func(m map[string]any) { delete(m, name) }), "other": text(func(m map[string]any) { m[name] = "now" })} {
			if got := goesBack(now); got != (name == "made" || name == "name") {
				t.Errorf("%s is %s: the settings go back: %v", name, how, got)
			}
		}
	}
	for _, now := range []string{text(func(m map[string]any) { m["new"] = true }), "", "{", "null", "[]"} {
		if goesBack(now) {
			t.Errorf("%q goes back", now)
		}
		// The old app may not be able to open these, so what it had is not thrown away.
		r := &runner{t: quick, dir: p.set, out: io.Discard}
		r.tidy()
		if _, ok := readSettings([]byte(now)); is(r.before(), "config.json") == ok {
			t.Errorf("%q: the copy is there: %v", now, !ok)
		}
	}
}

// triesTo makes this program an agent that starts the updater. It is the folder for
// what came of that, with the words in it.
const triesTo = "WORKMATE_TEST_UPDATES"

func tries(dir string) {
	var words []string
	b, _ := os.ReadFile(filepath.Join(dir, "words"))
	json.Unmarshal(b, &words)
	var button []string
	b, _ = os.ReadFile(filepath.Join(dir, "button"))
	json.Unmarshal(b, &button)
	with := func(more string) []string { return append(slices.Clone(words), more) }
	for name, words := range map[string][]string{"as it is": words, "cleared": words, "apart": with("-apart"), "as the part apart": words, "to put it ready": with("-ready"), "as the button": button} {
		c := exec.Command(thisProgram(), words...)
		c.Env = slices.DeleteFunc(os.Environ(), func(e string) bool {
			return strings.HasPrefix(e, triesTo) || name != "as it is" && strings.HasPrefix(e, "WORKMATE_AGENT")
		})
		if name == "as the part apart" {
			c.Env = append(c.Env, apartMark+"=1")
		}
		out, err := c.CombinedOutput()
		file := filepath.Join(dir, name)
		os.WriteFile(file+".part", fmt.Appendf(nil, "%d %s", code(err), out), 0o600)
		os.Rename(file+".part", file)
	}
	time.Sleep(time.Minute) // the app ends it before
}

// No agent that the app starts can start it. The app itself can, for a person who
// presses a button, also with agents at work beside it.
func TestASessionCannotStartIt(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	was := linked(p.at)
	words, _ := json.Marshal(p.command(nil, p.appArgs()...).Args[1:])
	p.update(exitDone, append(p.appArgs(), "-ready")...) // a person did
	offer, asked := p.has("offer.json"), len(p.server().Asked)
	button, _ := json.Marshal([]string{"update", "-go", p.offer().ID, "-settings", p.set, "-apart"})
	for _, kind := range []string{wire.Claude, wire.OpenAI, wire.Own} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "words"), words, 0o600)
		os.WriteFile(filepath.Join(dir, "button"), button, 0o600)
		h := &agent.Host{Claude: p.self, Codex: p.self, Mark: "test", Emit: func(string, wire.Event) {},
			Env: []string{triesTo + "=" + dir, looksItself + "=1", "WORKMATE_DIR=" + p.set, "WORKMATE_TEST_SERVER=" + p.at}}
		t.Cleanup(h.Close)
		go h.Send(agent.Job{Session: "s", Message: "m", Folder: dir, Model: "x", Account: agent.Account{ID: "a", Kind: kind, Dir: dir, URL: "http://127.0.0.1:1"}}, "hello")
		for _, name := range []string{"as it is", "cleared", "apart", "as the part apart", "to put it ready", "as the button"} {
			var b []byte // just after it got its name, Windows can still refuse to read it
			p.soon(kind+" tries, "+name, func() (ok bool) {
				var err error
				b, err = os.ReadFile(filepath.Join(dir, name))
				return err == nil
			})
			if !strings.HasPrefix(string(b), "2 ") || !strings.Contains(string(b), "a session cannot") {
				t.Errorf("%s, %s: %s", kind, name, b)
			}
		}
	}
	if linked(p.at) != was || len(p.server().Asked) > asked || p.has("replace.json") != "" || p.has("offer.json") != offer {
		t.Fatalf("it began: %q", p.server().Asked)
	}
	if ofSession {
		t.Skip("a session runs this test, so the rest cannot be seen")
	}
	c := p.command([]string{looksItself + "=1"}, append(p.appArgs(), "-apart")...)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	p.soon("it is done", func() bool { return p.state().Step == stepOver })
	p.soon("nothing is left", func() bool { return !is(p.set, "before") })
	p.check("new", outcomeNew)
}

// ---- What a person puts ready ----

func (p *place) offer() ready.Offer {
	p.t.Helper()
	x, err := ready.Read(p.set)
	if err != nil || x == nil {
		p.t.Fatalf("nothing is ready: %v", err)
	}
	return *x
}

// presses starts the program as the button does it, and gives what it says first.
func (p *place) presses(want int, id string) string {
	p.t.Helper()
	at := filepath.Join(p.dir, "updater.exe")
	if !is(at, "") {
		stand(p.t, at, "updater")
	}
	c := exec.Command(at, "-go", id, "-settings", p.set, "-apart")
	c.Env = p.env()
	b, err := c.CombinedOutput()
	if got := code(err); got != want {
		p.t.Fatalf("it said %d, want %d:\n%s", got, want, b)
	}
	return string(b)
}

func (p *place) ends(outcome string) {
	p.t.Helper()
	p.soon("it is over", func() bool { s := p.state(); return s.Step == stepOver && s.Outcome == outcome })
	// It tidies after it wrote that down, and holds this until it ends.
	p.soon("workmate-update has ended", func() bool {
		free, err := lock(filepath.Join(p.set, "replace.lock"))
		if err == nil {
			free()
		}
		return err == nil
	})
}

func TestTheButtonReplacesWhatAPersonPutReady(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	was := linked(p.at)
	p.update(exitDone, append(append(p.appArgs(), p.serverArgs("newer")...), "-ready", "-commit", "0123456789abc")...)
	x := p.offer()
	if x.Version != "0123456" || linked(p.at) != was || p.server().Phase != "" || p.has("replace.json") != "" || roleOf(p.app) != "old" {
		t.Fatalf("it did more than to put it ready: %+v", x)
	}
	if out := p.presses(exitCannot, "another"); !strings.Contains(out, "not ready any more") {
		t.Error(out)
	}
	p.presses(exitDone, x.ID)
	p.ends(outcomeNew)
	p.check("new", outcomeNew)
	if p.server().Version != "newer" || p.has("offer.json") != "" || p.state().Offer != x.ID {
		t.Errorf("%+v, ready is %s", p.server(), p.has("offer.json"))
	}
	p.presses(exitCannot, x.ID) // it is no update any more

	// The version that runs is no update either.
	if out := p.update(exitDone, append(p.appArgs(), "-ready")...); !strings.Contains(out, "there already") || p.has("offer.json") != "" {
		t.Errorf("%s %s", out, p.has("offer.json"))
	}
	for says, args := range map[string][]string{"-ready needs": append(p.serverArgs("x"), "-ready"), "only writes": append(p.appArgs(), "-ready", "-apart"), "belongs to": append(p.appArgs(), "-commit", "x"), "all the rest": append(p.appArgs(), "-go", "x")} {
		if out := p.update(exitCannot, args...); !strings.Contains(out, says) {
			t.Errorf("%q: %s", says, out)
		}
	}
}

// A button that can only fail is none, so -ready asks what the start of an update asks.
func TestNothingIsPutReadyThatCannotBegin(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	puts := func(want int, says string, args ...string) {
		t.Helper()
		was := p.has("offer.json")
		c := exec.Command(p.self, append(append([]string{"update"}, args...), append(p.appArgs(), "-ready")...)...)
		c.Env = p.env()
		out, err := c.CombinedOutput()
		if code(err) != want || !strings.Contains(string(out), says) {
			t.Errorf("want %d and %q, got %v: %s", want, says, err, out)
		}
		if now := p.has("offer.json"); want != exitDone && now != was {
			t.Errorf("%q: it was %q, and now ready is %q", says, was, now)
		} else if want == exitDone && now == was {
			t.Errorf("nothing was put ready: %s", out)
		} else if want != exitDone && strings.Contains(string(out), "before was not touched") != (was != "") {
			t.Errorf("what it says of an earlier one: %s", out)
		}
	}
	reach := []string{"-server", p.quoted(p.self, "reach", p.at)}
	change := func(f func(*fake)) { x := p.server(); f(&x); x.write(p.at) }
	for range 2 { // without a version that was put ready before, and with one
		puts(exitCannot, "Give -server")
		change(func(x *fake) { x.Silent = true })
		puts(exitCannot, "to the command of -server", reach...)
		change(func(x *fake) { x.Silent, x.Far, x.Others = false, true, []string{"laptop.1"} })
		puts(exitCannot, `no app of the computer "pc" is linked`, reach...)
		change(func(x *fake) { x.Far, x.Others = false, []string{"pc.2"} })
		puts(exitCannot, "more than one computer", reach...)
		change(func(x *fake) { x.Others = nil })
		puts(exitCannot, "-computer names another one", append(slices.Clone(reach), "-computer", "laptop")...)
		puts(exitDone, "is ready", reach...)
	}
	// An app that is away for a moment is waited for. The server itself knows when that is
	// over: it writes its file at each answer, so a change of the test then can get lost.
	os.WriteFile(filepath.Join(p.at, "away"), nil, 0o600)
	puts(exitDone, "is ready", reach...)
	if is(p.at, "away") {
		t.Error("nobody asked while it was away")
	}
	// With the app and the server that are there already nothing is left to do, and what
	// was put ready before is older. With another server there still is.
	b, _ := os.ReadFile(p.app)
	os.WriteFile(p.fresh, b, 0o700)
	both := append(append(p.appArgs(), p.serverArgs("newer")...), "-ready", "-commit")
	if out := p.update(exitDone, append(slices.Clone(both), "newer")...); !strings.Contains(out, "is ready") {
		t.Error(out)
	}
	if out := p.update(exitDone, append(slices.Clone(both), "old")...); !strings.Contains(out, "there already") || p.has("offer.json") != "" {
		t.Errorf("%s, ready is %s", out, p.has("offer.json"))
	}
	if f := p.server(); slices.Contains(f.Asked, "prepare") || p.has("replace.json") != "" {
		t.Errorf("it began: %+v", f)
	}
}

// A server that needs longer for one answer than an app may be away still gets a second
// question. One that stays away has an end.
func TestASlowServerAndAnAppThatIsAway(t *testing.T) {
	t.Parallel()
	for _, back := range []bool{true, false} {
		asked := 0
		r := &runner{o: options{name: "pc"}, t: times{Look: time.Millisecond, Ask: time.Minute, Relink: 20 * time.Millisecond}, out: io.Discard}
		r.ask = func(_ context.Context, out io.Writer, _ ...string) int {
			time.Sleep(2 * r.t.Relink)
			x := server.UpdateState{Server: "old"}
			if asked++; back && asked > 1 {
				x.Apps = []server.UpdateApp{{Name: "pc", ID: here}}
			}
			json.NewEncoder(out).Encode(x)
			return 0
		}
		if err := r.knowsSoon(t.Context()); (err == nil) != back || !back && !errors.Is(err, errNotLinked) || asked != 2 {
			t.Errorf("back %v: %v after %d questions", back, err, asked)
		}
	}
}

// Who reads the stand-in for the server while another one writes it, gets all of it.
func TestTheStandInIsReadWhole(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fake{Version: "old"}.write(dir)
	done := make(chan bool)
	go func() {
		for range 300 {
			fake{Version: "old"}.write(dir)
		}
		close(done)
	}()
	for n := 1; ; n++ {
		select {
		case <-done:
			return
		default:
		}
		var f fake
		if f.read(dir); f.Version != "old" {
			t.Errorf("read %d gives %+v", n, f)
			<-done
			return
		}
	}
}

func TestAVersionThatChangedIsNotPutThere(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	was := linked(p.at)
	script := filepath.Join(p.dir, "renew.txt")
	os.WriteFile(script, []byte("the script of the server"), 0o600)
	server := []string{"-replace", p.quoted(p.self, "renew", p.at, "newer", script), "-back", p.quoted(p.self, "renew", p.at, "old")}
	puts := func() ready.Offer {
		t.Helper()
		p.update(exitDone, append(append(p.appArgs(), server...), "-ready")...)
		return p.offer()
	}
	same := func(what string) {
		t.Helper()
		if roleOf(p.app) != "old" || linked(p.at) != was || p.server().Version != "old" {
			t.Fatalf("%s: something was replaced: %+v", what, p.server())
		}
	}
	x := puts()
	b, _ := os.ReadFile(p.fresh)
	os.WriteFile(p.fresh, append(slices.Clone(b), ' '), 0o700)
	if out := p.presses(exitCannot, x.ID); !strings.Contains(out, "it changed after") {
		t.Error(out)
	}
	same("the app")
	os.WriteFile(p.fresh, b, 0o700)
	os.WriteFile(script, []byte("something else"), 0o600)
	if out := p.presses(exitCannot, x.ID); !strings.Contains(out, "it changed after") {
		t.Error(out)
	}
	same("a script")
	if slices.Contains(p.server().Asked, "prepare") {
		t.Error("the sessions were held for it")
	}

	// It is looked at once more when no session is at work any more.
	x = puts()
	os.WriteFile(filepath.Join(p.at, "choose"), nil, 0o600)
	p.presses(exitDone, x.ID)
	p.soon("it waits", func() bool { return p.server().Phase == wire.UpdateGathering })
	os.WriteFile(script, []byte("changed while it waits"), 0o600)
	p.goesOn()
	p.ends(outcomeNothing)
	same("a script, later")
	if s := p.state(); s.Code != exitCannot || !strings.Contains(s.Why, "it changed after") || p.server().Phase != wire.UpdateOff {
		t.Errorf("%+v %+v", s, p.server())
	}
}

// goesOn is somebody who chooses on the page.
func (p *place) goesOn() {
	change(p.at, func(f *fake) { f.Phase = wire.UpdateReady })
}

// What a person puts ready while another version is put there is not lost.
func TestAVersionThatIsPutReadyMeanwhile(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	p.open()
	p.update(exitDone, append(p.appArgs(), "-ready")...)
	first := p.offer().ID
	os.WriteFile(filepath.Join(p.at, "choose"), nil, 0o600)
	p.presses(exitDone, first)
	p.soon("it waits", func() bool { return p.server().Phase == wire.UpdateGathering })
	if out := p.presses(exitCannot, first); !strings.Contains(out, "at work already") { // pressed twice
		t.Error(out)
	}
	later := filepath.Join(p.dir, "later.exe")
	stand(t, later, "ends")
	p.update(exitDone, "-app", p.app, "-new", later, "-ready")
	next := p.offer().ID
	p.goesOn()
	p.ends(outcomeNew)
	p.check("new", outcomeNew)
	if next == first || p.offer().ID != next {
		t.Errorf("ready is %s", p.has("offer.json"))
	}
	// That one does not start. The old one comes back, the pages hear it, and it stays
	// ready for another try.
	os.Remove(filepath.Join(p.at, "choose"))
	p.presses(exitDone, next)
	p.ends(outcomeBack)
	if s := p.state(); roleOf(p.app) != "new" || s.Offer != next || s.Code != exitBack || s.Why == "" || p.offer().ID != next || !slices.Contains(p.server().Asked, "back") {
		t.Errorf("%+v, asked %q", s, p.server().Asked)
	}
}

// Somebody chooses on the page while the program asks the same in its window.
func TestSomebodyChoosesOnThePage(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "new")
	os.WriteFile(filepath.Join(p.at, "choose"), nil, 0o600)
	p.open()
	c := p.command(nil, p.appArgs()...)
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close() // nobody types
	said := filepath.Join(p.dir, "said")
	f, err := os.Create(said)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	c.Stdout, c.Stderr = f, f
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Process.Kill()
	reads := func() string { b, _ := os.ReadFile(said); return string(b) }
	p.soon("it asks", func() bool { return strings.Contains(reads(), "Type w") })
	p.goesOn()
	if err := c.Wait(); err != nil || !strings.Contains(reads(), "chosen on the page") {
		t.Errorf("%v\n%s", err, reads())
	}
	p.check("new", outcomeNew)
}

// thisProgram is its full path. os.Args[0] is only what somebody typed.
func thisProgram() string {
	path, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return path
}
