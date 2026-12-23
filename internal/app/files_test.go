package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

const session, fileID = "abcdefghijklmnop", "filefilefilefile"

// serving is an app whose server gives the same for every file.
func serving(t *testing.T, body string) *App {
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sessions/"+session+"/files/"+fileID {
			t.Errorf("asked for %s", r.URL.Path)
		}
		io.WriteString(w, body)
	}))
	t.Cleanup(hs.Close)
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}, Client: hs.Client()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.outbox.file.Close() })
	a.cfg.Server = strings.TrimPrefix(hs.URL, "http://")
	return a
}

// The server cannot make the app write elsewhere, or start with half a file.
func TestFetchBelievesNothing(t *testing.T) {
	a := serving(t, "hello")
	for _, name := range []string{"note.txt", "../../../config.json", `..\..\..\config.json`, "/etc/x", `C:\x`, "", "..", "NUL", "x:y"} {
		got, err := a.fetch(t.Context(), wire.Command{Session: session, Files: []wire.File{{ID: fileID, Name: name, Size: 5, Type: "image/png"}}})
		if err != nil {
			t.Errorf("%q: %v", name, err)
			continue
		}
		if filepath.Dir(got[0].Path) != filepath.Join(a.filesOf(session), fileID) || got[0].Type != "" {
			t.Errorf("%q became %+v", name, got[0])
		}
		if b, _ := os.ReadFile(got[0].Path); string(b) != "hello" {
			t.Errorf("%q holds %q", name, b)
		}
	}
	good := wire.File{ID: fileID, Name: "x", Size: 5}
	for what, c := range map[string]wire.Command{
		"a session that is a path": {Session: "../../abcdefghij", Files: []wire.File{good}},
		"a file that is a path":    {Session: session, Files: []wire.File{{ID: "../../abcdefghij", Name: "x", Size: 5}}},
		"half a file":              {Session: session, Files: []wire.File{{ID: fileID, Name: "x", Size: 6}}},
		"too many":                 {Session: session, Files: make([]wire.File, 11)},
	} {
		if got, err := a.fetch(t.Context(), c); err == nil {
			t.Errorf("%s: %+v", what, got)
		}
	}
	big := serving(t, strings.Repeat("x", 10<<20+1))
	if _, err := big.fetch(t.Context(), wire.Command{Session: session, Files: []wire.File{{ID: fileID, Name: "x", Size: 10<<20 + 1}}}); err == nil {
		t.Error("a file over the limit was taken")
	}
}

// An agent reads what a person added to its own session without a question, and
// nothing else beside it.
func TestOnlyAddedFilesAreReadWithoutAsking(t *testing.T) {
	a := serving(t, "hello")
	folder := t.TempDir()
	a.cfg.Folders = []wire.Folder{{Path: folder, Direct: true, Sandbox: true, Who: map[string]wire.Rule{"a": {Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}}}}
	a.works.change(session, func(w *work) { w.Folder, w.Account, w.Place = folder, "a", wire.Direct })
	got, err := a.fetch(t.Context(), wire.Command{Session: session, Files: []wire.File{{ID: fileID, Name: "x.txt", Size: 5}}})
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(a.filesOf("ponmlkjihgfedcba"), fileID, "x.txt")
	os.MkdirAll(filepath.Dir(other), 0o700)
	os.WriteFile(other, nil, 0o600)
	mine := a.filesOf(session)
	for path, want := range map[string]string{
		got[0].Path: wire.Yes, other: wire.Asks, mine: wire.Asks, filepath.Join(a.opt.Dir, "config.json"): wire.Asks,
		mine + "/../../config.json": wire.Asks, mine + "/../ponmlkjihgfedcba/" + fileID + "/x.txt": wire.Asks, mine + "x": wire.Asks, "x.txt": wire.Asks, "": wire.Asks,
	} {
		if level := a.decide(session, agent.Action{What: "Read", Paths: []string{path}}); level != want {
			t.Errorf("read %q: %s", path, level)
		}
	}
	if level := a.decide(session, agent.Action{What: wire.Write, Paths: []string{got[0].Path}}); level != wire.Asks {
		t.Errorf("write: %s", level)
	}
	if err := os.Symlink(filepath.Join(a.opt.Dir, "config.json"), filepath.Join(mine, "link")); err == nil {
		if level := a.decide(session, agent.Action{What: "Read", Paths: []string{filepath.Join(mine, "link")}}); level != wire.Asks {
			t.Errorf("a link: %s", level)
		}
	}
	a.works.change(session, func(w *work) { w.Place = wire.Sandbox })
	if level := a.decide(session, agent.Action{What: "Read", Paths: []string{got[0].Path}}); level != wire.No {
		t.Errorf("from the sandbox: %s", level)
	}
	// Who may not work in the folder any more reads nothing.
	a.works.change(session, func(w *work) { w.Place, w.Account = wire.Direct, "gone" })
	if level := a.decide(session, agent.Action{What: "Read", Paths: []string{got[0].Path}}); level != wire.No {
		t.Errorf("without the folder: %s", level)
	}
}

// Files of a message are not in the copy of the repository, and go with their
// session.
func TestFilesStayOutOfGitAndGo(t *testing.T) {
	a := serving(t, "hello")
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=me", "-c", "user.email=me@example.com", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	a.cfg.Folders = []wire.Folder{{Path: repo, Direct: true}}
	c := wire.Command{Session: session, Folder: repo, Files: []wire.File{{ID: fileID, Name: "x.txt", Size: 5}}}
	dir, err := a.place(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.fetch(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{repo, dir} {
		if out, err := exec.Command("git", "-C", d, "status", "--porcelain", "--untracked-files=all", "--ignored").CombinedOutput(); err != nil || strings.Contains(string(out), "x.txt") || within(d, got[0].Path) {
			t.Errorf("%s: %v %s", d, err, out)
		}
	}
	a.do(t.Context(), wire.Command{Type: wire.Forget, Session: session, ID: session})
	a.works.pending.Wait()
	if _, err := os.Stat(a.filesOf(session)); err == nil {
		t.Error("the files of a deleted session stay")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("its copy stays because of them")
	}
}

// If a file does not arrive, the agent does not start without it.
func TestAMissingFileIsTold(t *testing.T) {
	a := serving(t, "hell")
	folder := t.TempDir()
	c := wire.Command{Session: session, Folder: folder, Place: wire.Direct, Files: []wire.File{{ID: fileID, Name: "x.txt", Size: 5}}}
	a.prepare(t.Context(), c, agent.Job{Session: session})
	a.works.pending.Wait()
	if last := a.outbox.queue[len(a.outbox.queue)-1].Event; last.Kind != wire.Stopped || !strings.Contains(last.Text, "x.txt did not reach this computer") {
		t.Errorf("%+v", last)
	}
}
