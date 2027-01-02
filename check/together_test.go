//go:build check

package check

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/madeup"
	"github.com/leonx03/workmate/internal/ready"
	"github.com/leonx03/workmate/internal/wire"
)

// TestTogether lets the app that people get find a made-up release, and presses Update in its
// window. That replaces the app and its server in the real Docker. The builds differ from what
// people get only in the address where they look, the keys that they trust and the project in
// Docker, which check/build.sh gives them: no setting can. What workmate-update does when
// something does not fit or is cut off is in TestInstall, and the change of keys in
// TestRealUpdate on Windows.
//
// The app runs as root here. Else its network would go around the made-up one, which is on
// this same computer: see netns in the library of Tailscale.
func TestTogether(t *testing.T) {
	if os.Getenv(installMay) != "1" {
		t.Skipf("it replaces a server in the real Docker of this computer, so it only runs on one that is thrown away. The job linux-together at GitHub has %s=1", installMay)
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || os.Getuid() != 0 {
		t.Skip("the job for this is on Linux, as root")
	}
	madeup.Listens(t)
	step := func(format string, a ...any) { t.Helper(); t.Logf("✓ "+format, a...) }
	w, hub, win := newInstall(t), madeup.NewGitHub(t), openWindow(t)
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	w.pcs = []string{"workmate-" + host, "phone"}
	github, other := madeup.NewKey(t, "github"), madeup.NewKey(t, "github")
	trial := func(version string) string {
		t.Helper()
		dir := filepath.Join(w.dir, "built-"+version)
		c := exec.Command("sh", ours("build.sh"), "linux", "trial", hub.Address(), github.Public())
		c.Dir, c.Env = "..", append(os.Environ(), "RELEASE="+version, "OUT="+dir)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		// What looks at the programs for people never lets one of these through.
		look := exec.Command("go", "run", "./internal/release/make", "fixed", filepath.Join(dir, "workmate"), filepath.Join(dir, "workmate-update"))
		look.Dir = ".."
		if out, err := look.CombinedOutput(); err == nil || !strings.Contains(string(out), " the key ") {
			t.Errorf("a build for a test could go to people: %v\n%s", err, out)
		}
		return dir
	}
	first, second, mine := trial("2000.01.01"), trial("2000.01.03"), trial("")
	b, err := exec.Command("git", "rev-parse", "HEAD").Output() // what each of them says that it is
	if err != nil {
		t.Fatal(err)
	}
	version := string(b[:7])
	broken := filepath.Join(w.dir, installBroken)
	w.writes(broken, "#!/bin/sh\nexit 1\n", 0o700)

	w.clean()
	w.app = filepath.Join(w.dir, "app", "workmate")
	settings := filepath.Join(w.dir, "settings")
	ends := func() {
		exec.Command("pkill", "-9", "-f", "^"+w.app).Run()
		for end := time.Now().Add(20 * time.Second); exec.Command("pgrep", "-f", "^"+w.app).Run() == nil; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the app does not end")
			}
		}
	}
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := exec.Command("docker", w.compose("logs", "--tail", "40")...).CombinedOutput()
			b, _ := os.ReadFile(filepath.Join(settings, "workmate.log"))
			how, _ := os.ReadFile(filepath.Join(settings, "replace.json"))
			t.Logf("the server:\n%s\nthe app:\n%s\nreplace.json:\n%s", out, b[max(0, len(b)-4000):], how)
		}
		exec.Command("pkill", "-9", "-f", "^"+w.app).Run()
		w.clean()
	})
	old := w.starts(commit(1))
	fresh := w.builds("2000.01.03", "", "--build-arg", "COMMIT="+commit(3), "--build-arg", "RELEASE=2000.01.03")
	from := "FROM " + installServer + ":2000.01.03\n"
	w.builds("2000.01.02", from+"LABEL made-for=two\n")
	last := w.builds("2000.01.04", from+"LABEL made-for=four\n")
	images := map[string][]byte{}
	for _, v := range []string{"2000.01.02", "2000.01.03", "2000.01.04"} {
		if images[v], err = w.saved(v); err != nil {
			t.Fatal(err)
		}
		w.must("", "image", "rm", installServer+":"+v)
	}
	publish := func(key madeup.Key, version, dir, app string) {
		t.Helper()
		programs := []madeup.Program{{For: ready.ForServer, System: "linux/amd64", Bytes: images[version]}}
		for use, path := range map[string]string{ready.ForApp: app, ready.ForUpdate: filepath.Join(dir, "workmate-update")} {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			programs = append(programs, madeup.Program{For: use, System: ready.System, Bytes: b})
		}
		hub.Publish(key, version, programs...)
	}
	step("two releases and an own build are built, and a server from before them runs")

	// The person: a phone, an account with a sign-in of its own, a folder and a session.
	x := &world{t: t, control: w.control.HTTPTestServer.URL, folder: filepath.Join(w.dir, "work")}
	x.phone = x.node("phone", t.TempDir()).HTTPClient()
	x.phone.Timeout = 10 * time.Second
	approves := func() {
		t.Helper()
		for end := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
			out, err := w.docker("y\n", w.compose("exec", "-T", "server", "workmate-server", "approve")...)
			if strings.Contains(out, "Linked.") {
				return
			} else if time.Now().After(end) {
				t.Fatalf("nothing comes to the server: %v\n%s", err, out)
			}
		}
	}
	x.until("the page is there", func() bool { code, _ := do(x.phone, "GET", "/", nil, nil); return code == 200 })
	do(x.phone, "GET", "/api/live", nil, nil)
	approves()
	w.writes(filepath.Join(x.folder, "about.txt"), "the work of the person", 0o600)
	set, err := json.Marshal(map[string]any{"home": "server", "server": "workmate", "name": "check", "mode": "auto", "chosen": true, "direct": true, "asking": true,
		"accounts": []any{map[string]any{"id": "own", "name": "Made up", "kind": "own", "dir": filepath.Join(w.dir, "agent"), "url": fakeModel(t, x.folder), "key": "a made-up key"}},
		"folders":  []any{map[string]any{"path": x.folder, "root": true, "sandbox": true, "direct": true, "who": map[string]any{}}}})
	if err != nil {
		t.Fatal(err)
	}
	w.writes(filepath.Join(settings, "config.json"), string(set), 0o600)
	w.env = append(w.env, "WORKMATE_DIR="+settings, "DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	starts := func(program string) { // as a person puts it there and opens it
		t.Helper()
		ends()
		b, err := os.ReadFile(program)
		if err != nil {
			t.Fatal(err)
		}
		os.Remove(w.app) // Linux writes in no file that runs
		w.writes(w.app, string(b), 0o700)
		c := exec.Command(w.app)
		c.Env, c.Stderr = w.env, os.Stderr
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		go c.Wait()
	}
	starts(filepath.Join(first, "workmate"))
	approves()
	var computer wire.Computer
	x.until("the computer has its account", func() bool {
		for _, c := range x.state().Computers {
			computer = c
		}
		return computer.Online && len(computer.Folders) == 1 && len(computer.Accounts) == 1 && len(computer.Accounts[0].Models) > 0
	})
	const words = "a plum for the update"
	var made struct{ ID string }
	if code, why := do(x.phone, "POST", "/api/sessions", map[string]string{"computer": computer.ID, "folder": x.folder, "account": "own", "model": computer.Accounts[0].Models[0].ID, "text": words}, &made); code != 200 {
		t.Fatalf("the session is refused: %d %s", code, why)
	}
	answered := func(events []wire.Event) bool {
		return slices.ContainsFunc(events, func(e wire.Event) bool { return e.Kind == wire.Text && strings.Contains(e.Text, words) })
	}
	x.until("the made-up model answers", func() bool {
		events := x.events(made.ID)
		for _, e := range events { // it works on the computer itself, so a person is asked first
			if e.Kind == wire.Ask && !slices.ContainsFunc(events, func(a wire.Event) bool { return a.Kind == wire.Answer && a.ID == e.ID }) {
				do(x.phone, "POST", "/api/sessions/"+made.ID+"/answer", map[string]any{"id": e.ID, "ok": true}, nil)
			}
		}
		return answered(events)
	}, func() string { return x.about(made.ID) })
	w.works(version, old, commit(1))
	config := func() (m map[string]any) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(settings, "config.json"))
		if err := errors.Join(err, json.Unmarshal(b, &m)); err != nil {
			t.Fatal(err)
		}
		return m
	}
	before, said := config(), x.events(made.ID)
	step("the app works with that server, and has a session, an account and a folder")

	// same looks whether this app and this server are there, with all that the person had.
	same := func(dir, image, commit string) {
		t.Helper()
		w.works(version, image, commit)
		a, err1 := os.ReadFile(w.app)
		b, err2 := os.ReadFile(filepath.Join(dir, "workmate"))
		if err := errors.Join(err1, err2); err != nil || !bytes.Equal(a, b) {
			t.Fatalf("another app is there: %v", err)
		}
		if now := config(); !reflect.DeepEqual(now, before) {
			for name := range now {
				if !reflect.DeepEqual(now[name], before[name]) {
					t.Errorf("%s in the settings is not what it was", name)
				}
			}
			t.Errorf("the settings have %d parts, and had %d", len(now), len(before))
		}
		x.until("the phone has the same conversation", func() bool {
			now := x.events(made.ID)
			return len(now) >= len(said) && reflect.DeepEqual(now[:len(said)], said)
		}, func() string { return x.about(made.ID) })
	}
	looks := func(says string) {
		t.Helper()
		win.leads("Settings says "+says, func(now []string) bool { return has(now, says) }, func(now []string) string {
			switch {
			case slices.Contains(now, "Look now"):
				return "Look now"
			case slices.Contains(now, "Diagnostics"): // it looks now
				return ""
			}
			return "Settings"
		})
	}
	const list = "/releases/latest/download/release.signed"
	refused := func(says string) {
		t.Helper()
		hub.Asked()
		looks(says + " Nothing of it was started, and it was thrown away.")
		if now, _ := win.reads(""); slices.Contains(now, "Update") {
			t.Error("there is a button for it")
		}
		if asked := hub.Asked(); !slices.Equal(asked, []string{list}) {
			t.Errorf("it asked for %q", asked)
		}
	}
	updates := func(version string) ready.Went {
		t.Helper()
		looks("On. Version " + version + " is ready. Press Update to install it.")
		b, err := os.ReadFile(ready.Path(settings))
		var o struct {
			ID     string
			Docker bool
		}
		if err := errors.Join(err, json.Unmarshal(b, &o)); err != nil || !o.Docker {
			t.Fatalf("the server is not in what is ready: %v", err)
		}
		// The button under the list, and the one in what it opens. Both are called Update.
		is := "Version " + version + " is ready."
		win.leads("what Update does", func(now []string) bool {
			return has(now, is) && has(now, "The server in Docker on this computer is replaced too.")
		}, func([]string) string { return "Update" })
		win.leads("the update begins", func([]string) bool { return ready.Last(settings).Offer == o.ID }, func(now []string) string {
			if has(now, is) {
				return "Update"
			}
			return ""
		})
		for end := time.Now().Add(6 * time.Minute); ready.Last(settings).Step != ready.Over; time.Sleep(200 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("the update does not end: %+v", ready.Last(settings))
			}
		}
		return ready.Last(settings)
	}

	publish(other, "2000.01.02", second, broken)
	refused("A new version was refused: it is not proved to come from Workmate.")
	step("one that another key signed gives no button")

	publish(github, "2000.01.02", second, broken)
	starts(filepath.Join(first, "workmate")) // a person may ask for a look once a minute, and after a start at once
	if went := updates("2000.01.02"); went.Code == 0 || went.Outcome != "back" || went.Left != "" {
		t.Fatalf("it went %+v", went)
	}
	same(first, old, commit(1))
	step("an app that does not start goes back, and the server with it")

	publish(github, "2000.01.03", second, filepath.Join(second, "workmate"))
	if went := updates("2000.01.03"); went.Code != 0 || went.Outcome != "replaced" {
		t.Fatalf("it went %+v", went)
	}
	same(second, fresh, commit(3))
	step("a release is found, and one press replaces the app and the server")

	publish(github, "2000.01.02", second, filepath.Join(second, "workmate"))
	refused("Version 2000.01.02 was refused: it is older than a version that was here before.")
	step("an older one gives no button")

	// The app in this release is that of the one before, as only its server differs.
	publish(github, "2000.01.04", second, filepath.Join(second, "workmate"))
	starts(filepath.Join(mine, "workmate"))
	if went := updates("2000.01.04"); went.Code != 0 || went.Outcome != "replaced" {
		t.Fatalf("it went %+v", went)
	}
	same(second, last, commit(3))
	step("the same from an own build without a number")
}
