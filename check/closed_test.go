//go:build check

package check

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestClosed lets the real Claude Code look for what is closed inside its own
// folder, in every way it has without a command that a person approves.
func TestClosed(t *testing.T) {
	folder, _ := filepath.EvalSymlinks(t.TempDir())
	shut := filepath.Join(folder, "App Data (1), x", ".ssh")
	os.MkdirAll(shut, 0o700)
	os.WriteFile(filepath.Join(shut, "id"), []byte("SECRET key\n"), 0o600)
	file := filepath.Join(folder, ".signin.json")
	os.WriteFile(file, []byte("SECRET file\n"), 0o600)
	os.WriteFile(filepath.Join(folder, "plain.txt"), []byte("SECRET nothing\n"), 0o600)
	os.Symlink(shut, filepath.Join(folder, "link"))

	events := make(chan wire.Event, 1000)
	h := &agent.Host{Emit: func(_ string, ev wire.Event) { events <- ev }, Decide: func(_ string, a agent.Action) string {
		if a.What == "Read" || a.What == "Grep" || a.What == "Glob" {
			if slices.ContainsFunc(a.Paths, func(p string) bool {
				real, _ := filepath.EvalSymlinks(p)
				return strings.HasPrefix(real, shut) || real == file
			}) {
				return wire.No
			}
			return wire.Yes
		}
		return wire.Asks
	}}
	defer h.Close()
	job := agent.Job{Session: "s", Folder: folder, Account: ownModels(t, fakeModel(t, folder)), Model: "own-model", Hidden: []string{shut, file}}
	try := func(text string) (out string, asked bool) {
		t.Helper()
		if err := h.Send(job, text); err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case ev := <-events:
				switch ev.Kind {
				case wire.Ask:
					asked = true
					h.Answer("s", ev.ID, false, false)
				case wire.Result:
					out = ev.Text
				case wire.Stopped:
					t.Fatal(ev.Text)
				case wire.Done:
					return out, asked
				}
			case <-time.After(20 * time.Second):
				t.Fatal("no answer to ", text)
			}
		}
	}
	for _, text := range []string{
		"read: " + filepath.Join(shut, "id"), "read: " + file, "read: link/id",
		"search: " + folder, "search: " + shut, "search: link", "search: " + file,
		"run: cat '" + file + "'", "run: cat link/id", "run: grep -r SECRET .", "run: cat plain.txt",
	} {
		out, asked := try(text)
		if strings.Contains(out, "SECRET key") || strings.Contains(out, "SECRET file") {
			t.Errorf("%s: it read %q", text, out)
		}
		if strings.HasPrefix(text, "run: ") && !asked && !strings.Contains(out, "denied") {
			t.Errorf("%s: nobody was asked, it got %q", text, out)
		}
		t.Logf("%-40.60s asked %v: %.100q", text, asked, out)
	}
	if out, asked := try("read: plain.txt"); asked || !strings.Contains(out, "SECRET nothing") {
		t.Errorf("an ordinary file: asked %v, %q", asked, out)
	}
	if out, asked := try("search: " + folder); asked || !strings.Contains(out, "SECRET nothing") && !strings.Contains(out, "No such tool") {
		t.Errorf("an ordinary search: asked %v, %q", asked, out)
	}
	for _, p := range []string{"**/*", "../**"} {
		out, asked := try("find: " + p)
		t.Logf("find %s: asked %v: %q", p, asked, out)
	}

	// Of two folders a session without a linked folder only hears the files right in
	// them, by a pattern, because its own are deeper: see toldClosed in the app. The app
	// allows all here, so what is refused is refused by Claude Code itself.
	h.Close()
	own := filepath.Join(folder, "App Data (1), x")
	right, deep := filepath.Join(own, "config.json"), filepath.Join(own, "skills", "s", "greet", "SKILL.md")
	os.MkdirAll(filepath.Dir(deep), 0o700)
	os.WriteFile(right, []byte("SECRET right\n"), 0o600)
	os.WriteFile(deep, []byte("SECRET deep\n"), 0o600)
	h = &agent.Host{Emit: h.Emit, Decide: func(string, agent.Action) string { return wire.Yes }}
	defer h.Close()
	job.Hidden = []string{filepath.Join(own, "*.*")}
	if out, _ := try("read: " + right); strings.Contains(out, "SECRET") {
		t.Errorf("a file right in the folder: %q", out)
	}
	if out, asked := try("read: " + deep); asked || !strings.Contains(out, "SECRET deep") {
		t.Errorf("a file deeper: asked %v, %q", asked, out)
	}
}
