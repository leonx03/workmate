package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/madeup"
	"github.com/leonx03/workmate/internal/ready"
)

// TestRealUpdate lets the program that people download find a made-up release, and presses
// Update in its window. The builds differ from that program only in the address where they look
// and the keys that they trust, which check/build.sh gives them: no setting can. The steps are
// those of one computer, one after the other: an own build without a number, a release of the
// key at GitHub that trusts a second key too, and one that only the second key signed. As
// TestRealInstall it only runs on a computer that is thrown away.
func TestRealUpdate(t *testing.T) {
	if os.Getenv("WORKMATE_TEST_INSTALL") != "1" {
		t.Skip("it replaces Workmate for real, which it only does with WORKMATE_TEST_INSTALL=1 on a computer that is thrown away")
	}
	c := newComputer(t)
	hub := madeup.NewGitHub(t)
	github, own := madeup.NewKey(t, "github"), madeup.NewKey(t, "own")
	mine, first, second := c.trial(t, hub, "", github), c.trial(t, hub, "2000.01.03", github, own), c.trial(t, hub, "2000.01.04", own)
	broken := filepath.Join(t.TempDir(), "broken.exe")
	if err := os.WriteFile(filepath.Join(filepath.Dir(broken), "broken.go"), []byte("package main\n\nimport \"os\"\n\nfunc main() { os.Exit(1) }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	compiles(t, broken, filepath.Join(filepath.Dir(broken), "broken.go"))
	publish := func(key madeup.Key, version, from, app string) {
		t.Helper()
		var programs []madeup.Program
		for use, path := range map[string]string{ready.ForApp: app, ready.ForUpdate: filepath.Join(from, "workmate-update.exe"), ready.ForAdmin: filepath.Join(from, helperFile)} {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			programs = append(programs, madeup.Program{For: use, System: ready.System, Bytes: b})
		}
		hub.Publish(key, version, programs...)
	}

	// A person who works here already, with an account that has a sign-in of its own.
	const words = "a plum for the update"
	work := filepath.Join(c.user, "work")
	at := c.model(t, work)
	set, err := json.Marshal(map[string]any{"home": "here", "name": "check", "mode": "auto", "chosen": true, "direct": true, "asking": true,
		"accounts": []any{map[string]any{"id": "own", "name": "Made up", "kind": "own", "dir": filepath.Join(c.user, "agent"), "url": "http://" + at, "key": "a made-up key"}},
		"folders":  []any{map[string]any{"path": work, "root": true, "sandbox": true, "direct": true, "who": map[string]any{}}}})
	if err := errors.Join(err, os.MkdirAll(work, 0o700), os.MkdirAll(c.data, 0o700), os.MkdirAll(filepath.Dir(c.program), 0o700), os.WriteFile(filepath.Join(c.data, "config.json"), set, 0o600)); err != nil {
		t.Fatal(err)
	}
	copies(t, c.program, filepath.Join(mine, programFile))
	again := func(t *testing.T) { // a person may ask for a look once a minute, and after a start at once
		t.Helper()
		for _, id := range c.runs(c.program) {
			if p, err := os.FindProcess(int(id)); err == nil {
				p.Kill()
			}
		}
		c.until(t, "the app has ended", func() bool { return len(c.runs(c.program)) == 0 })
		c.start(t, c.program)
		c.linked(t)
	}
	c.start(t, c.program)
	c.linked(t)
	c.newSession(t)
	c.fills(t, "Message", words)
	c.once(t, "a person is asked first, as it works on the computer itself", has("May this model work here?"), "Start")
	c.once(t, "the made-up model answers", func(now []string) bool {
		return slices.ContainsFunc(now, func(n string) bool { return strings.Contains(n, "You said: "+words) })
	}, "Approve")
	kept := c.keeps(t, nil, words)
	if asked := hub.Asked(); len(asked) > 0 {
		t.Errorf("before a look it asked for %q", asked)
	}

	const list = "/releases/latest/download/release.signed"
	refused := func(t *testing.T, says string) {
		t.Helper()
		c.looks(t, says+" Nothing of it was started, and it was thrown away.")
		if now := c.reads(""); slices.Contains(now, "Update") {
			t.Error("there is a button for it")
		}
		if asked := hub.Asked(); !slices.Equal(asked, []string{list}) {
			t.Errorf("it asked for %q", asked)
		}
		if _, err := os.Stat(ready.Path(c.data)); err == nil {
			t.Error("it was put ready")
		}
	}
	runs := func(t *testing.T, from string) {
		t.Helper()
		a, err1 := os.ReadFile(c.program)
		b, err2 := os.ReadFile(filepath.Join(from, programFile))
		if err := errors.Join(err1, err2); err != nil || !bytes.Equal(a, b) || len(c.runs(c.program)) == 0 {
			t.Errorf("another app is there, or it does not run: %v", err)
		}
		c.linked(t)
		c.leads(t, "the session is in the window", func(now []string) bool {
			return slices.ContainsFunc(now, func(n string) bool { return strings.Contains(n, words) })
		}, func([]string) string { return "" })
		kept = c.keeps(t, kept, words)
	}

	step(t, "signed with another key", func(t *testing.T) {
		publish(madeup.NewKey(t, "github"), "2000.01.02", first, broken)
		refused(t, "A new version was refused: it is not proved to come from Workmate.")
	})
	step(t, "one that does not start goes back", func(t *testing.T) {
		publish(github, "2000.01.02", first, broken)
		again(t)
		went := c.updates(t, "2000.01.02")
		if went.Code == 0 || went.Outcome != "back" || went.Left != "" {
			t.Errorf("it went %+v", went)
		}
		runs(t, mine)
	})
	step(t, "an own build takes a release", func(t *testing.T) {
		publish(github, "2000.01.03", first, filepath.Join(first, programFile))
		if went := c.updates(t, "2000.01.03"); went.Code != 0 || went.Outcome != "replaced" {
			t.Fatalf("it went %+v", went)
		}
		runs(t, first)
		hub.Asked()
	})
	step(t, "an older one", func(t *testing.T) {
		publish(github, "2000.01.02", first, filepath.Join(first, programFile))
		refused(t, "Version 2000.01.02 was refused: it is older than a version that was here before.")
	})
	step(t, "a release takes one of the second key", func(t *testing.T) {
		publish(own, "2000.01.04", second, filepath.Join(second, programFile))
		again(t)
		if went := c.updates(t, "2000.01.04"); went.Code != 0 || went.Outcome != "replaced" {
			t.Fatalf("it went %+v", went)
		}
		runs(t, second)
		c.looks(t, "On. This is the newest version.")
	})
}

// trial builds the programs for a test, as check/build.sh does it for people.
func (c *computer) trial(t *testing.T, hub *madeup.GitHub, version string, keys ...madeup.Key) string {
	t.Helper()
	var lines []string
	for _, k := range keys {
		lines = append(lines, k.Public())
	}
	dir := t.TempDir()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", filepath.ToSlash(filepath.Join(root, "check", "build.sh")), "windows", "trial", hub.Address(), strings.Join(lines, ","))
	cmd.Dir, cmd.Env = root, append(os.Environ(), "RELEASE="+version, "OUT="+filepath.ToSlash(dir))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// What looks at the programs for people never lets one of these through.
	look := exec.Command("go", "run", "./internal/release/make", "fixed", filepath.Join(dir, programFile), filepath.Join(dir, "workmate-update.exe"))
	look.Dir = root
	if out, err := look.CombinedOutput(); err == nil || !strings.Contains(string(out), " the key ") {
		t.Errorf("a build for a test could go to people: %v\n%s", err, out)
	}
	return dir
}

// looks presses Look now in Settings, until the row there begins with these words.
func (c *computer) looks(t *testing.T, says string) {
	t.Helper()
	c.leads(t, "Settings says "+says, func(now []string) bool {
		return slices.ContainsFunc(now, func(n string) bool { return strings.HasPrefix(n, says) })
	}, func(now []string) string {
		switch {
		case slices.Contains(now, "Look now"):
			return "Look now"
		case slices.Contains(now, "Diagnostics"): // it looks now
			return ""
		}
		return "Settings"
	})
}

// updates looks, presses Update as a person does, and tells how it went.
func (c *computer) updates(t *testing.T, version string) ready.Went {
	t.Helper()
	c.looks(t, "On. Version "+version+" is ready. Press Update to install it.")
	b, err := os.ReadFile(ready.Path(c.data))
	var x struct{ ID string }
	if err := errors.Join(err, json.Unmarshal(b, &x)); err != nil {
		t.Fatal(err)
	}
	// The button under the list, and the one in what it opens. Both are called Update.
	is := "Version " + version + " is ready."
	c.leads(t, "what Update does", has(is), func([]string) string { return "Update" })
	c.leads(t, "the update begins", func([]string) bool { return ready.Last(c.data).Offer == x.ID }, func(now []string) string {
		if slices.Contains(now, is) {
			return "Update"
		}
		return ""
	})
	c.until(t, "the update is over", func() bool { return ready.Last(c.data).Step == ready.Over })
	return ready.Last(c.data)
}

// keeps reads what no update may change, and compares it with before: the settings with the
// sign-in in them, and all sessions. Those may only grow.
func (c *computer) keeps(t *testing.T, before map[string]string, words string) map[string]string {
	t.Helper()
	now := map[string]string{}
	all, err := filepath.Glob(filepath.Join(c.data, "server", "sessions", "*.jsonl"))
	if err != nil || len(all) == 0 {
		t.Fatalf("there are no sessions: %v", err)
	}
	const settings = "config.json"
	for _, path := range append(all, filepath.Join(c.data, settings)) {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		now[filepath.Base(path)] = string(b)
	}
	if !slices.ContainsFunc(slices.Collect(maps.Values(now)), func(text string) bool { return strings.Contains(text, words) }) {
		t.Error("the message is in no session")
	}
	for name, text := range before {
		if name != settings && !strings.HasPrefix(now[name], text) {
			t.Errorf("the session %s is not what it was", name)
		}
	}
	if before != nil {
		var a, b map[string]any
		if err := errors.Join(json.Unmarshal([]byte(before[settings]), &a), json.Unmarshal([]byte(now[settings]), &b)); err != nil {
			t.Fatal(err)
		}
		for name := range b {
			if !reflect.DeepEqual(a[name], b[name]) {
				t.Errorf("%s in the settings is not what it was", name)
			}
		}
		if len(a) != len(b) {
			t.Errorf("the settings have %d parts, and had %d", len(b), len(a))
		}
	}
	return now
}
