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
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

const addedTo, addedID = "abcdefghijklmnop", "filefilefilefile"

// serving is an app whose server gives the same for every file.
func serving(t *testing.T, body string) *App {
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/sessions/"+addedTo+"/files/"+addedID {
			io.WriteString(w, body)
			return
		}
		io.WriteString(w, "{}")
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

func withAdded(folder string, files ...wire.File) wire.Command {
	return wire.Command{Session: addedTo, Folder: folder, Place: wire.Direct, Files: files}
}

// The server cannot make the app write elsewhere, or start with half a file.
func TestAddedFilesBelieveNothing(t *testing.T) {
	a, folder := serving(t, "hello"), t.TempDir()
	good := wire.File{ID: addedID, Name: "note.txt", Size: 5, Type: "image/png"}
	got, done, err := a.bringAdded(t.Context(), withAdded(folder, good), nil)
	done()
	if err != nil {
		t.Fatal(err)
	}
	at, _ := takenAt(folder, addedTo)
	if b, _ := os.ReadFile(got[0].Path); string(b) != "hello" || got[0].Path != filepath.Join(at, addedID, "note.txt") || got[0].Type != "" {
		t.Errorf("%+v holds %q", got[0], b)
	}
	bad := map[string]wire.Command{
		"a file that is a path": withAdded(folder, wire.File{ID: "../../abcdefghij", Name: "x", Size: 5}),
		"half a file":           withAdded(folder, wire.File{ID: addedID, Name: "x", Size: 6}),
		"too many":              withAdded(folder, make([]wire.File, wire.MostAdded+1)...),
	}
	for _, name := range []string{"../../../config.json", `..\..\config.json`, "/etc/x", `C:\x`, "", "..", ".git", "a/b"} {
		if name == `..\..\config.json` && filepath.Separator == '/' || name == `C:\x` && filepath.Separator == '/' {
			continue // an ordinary name there
		}
		bad["the name "+name] = withAdded(folder, wire.File{ID: addedID, Name: name, Size: 5})
	}
	path := withAdded(folder, good)
	path.Session = "../../abcdefghij"
	bad["a session that is a path"] = path
	for what, c := range bad {
		if got, _, err := a.bringAdded(t.Context(), c, nil); err == nil {
			t.Errorf("%s: %+v", what, got)
		}
	}
	big := serving(t, strings.Repeat("x", wire.MaxAdded+1))
	if _, _, err := big.bringAdded(t.Context(), withAdded(folder, wire.File{ID: addedID, Name: "x", Size: wire.MaxAdded + 1}), nil); err == nil {
		t.Error("a file over the limit was taken")
	}
	// A link in the place of the folder is not followed.
	elsewhere, other := t.TempDir(), t.TempDir()
	real, _ := takenAt(other, addedTo)
	os.MkdirAll(filepath.Dir(real), 0o700)
	if os.Symlink(elsewhere, real) == nil {
		if _, _, err := a.bringAdded(t.Context(), withAdded(other, good), nil); err == nil {
			t.Error("it wrote through a link")
		}
		if list, _ := filepath.Glob(filepath.Join(elsewhere, "*", "*")); len(list) > 0 {
			t.Errorf("through a link: %v", list)
		}
	}
}

// An agent reads what was added without a question, in no other place than what
// it may read already, and cannot change it without one.
func TestAddedFilesAreReadWithoutAsking(t *testing.T) {
	a, folder := serving(t, "hello"), t.TempDir()
	a.cfg.Folders = []wire.Folder{{Path: folder, Direct: true, Sandbox: true, Who: map[string]wire.Rule{"a": {Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}}}}
	a.works.change(addedTo, func(w *work) { w.Folder, w.Account, w.Place = folder, "a", wire.Direct })
	got, _, err := a.bringAdded(t.Context(), withAdded(folder, wire.File{ID: addedID, Name: "x.txt", Size: 5}), nil)
	if err != nil {
		t.Fatal(err)
	}
	level := func(what string) string {
		return a.decide(addedTo, agent.Action{What: what, Paths: []string{got[0].Path}})
	}
	if now := level("Read"); now != wire.Yes {
		t.Errorf("read: %s", now)
	}
	if now := level(wire.Write); now != wire.Asks {
		t.Errorf("write: %s", now)
	}
	a.works.change(addedTo, func(w *work) { w.Place = wire.Sandbox })
	if now := level("Read"); now != wire.No {
		t.Errorf("from the sandbox: %s", now)
	}
	a.works.change(addedTo, func(w *work) { w.Place, w.Account = wire.Direct, "gone" })
	if now := level("Read"); now != wire.No {
		t.Errorf("without the folder: %s", now)
	}
}

// Files of a message are not in git, and go with their session.
func TestAddedFilesStayOutOfGitAndGo(t *testing.T) {
	a, repo := serving(t, "hello"), t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=me", "-c", "user.email=me@example.com", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	a.cfg.Folders = []wire.Folder{{Path: repo, Direct: true}}
	c := withAdded(repo, wire.File{ID: addedID, Name: "x.txt", Size: 5})
	a.works.change(addedTo, func(w *work) { w.Folder, w.Place = repo, wire.Direct })
	got, _, err := a.bringAdded(t.Context(), c, nil) // before there is a copy: it hides itself
	if err != nil {
		t.Fatal(err)
	}
	dir, err := a.place(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{repo, dir} {
		if out, err := exec.Command("git", "-C", d, "status", "--porcelain", "--untracked-files=all").CombinedOutput(); err != nil || len(out) > 0 || within(dir, got[0].Path) {
			t.Errorf("%s: %v %s", d, err, out)
		}
	}
	a.do(t.Context(), wire.Command{Type: wire.Forget, Session: addedTo, ID: addedTo})
	a.works.pending.Wait()
	for _, x := range []string{got[0].Path, dir} {
		if _, err := os.Stat(x); err == nil {
			t.Errorf("%s stays with a deleted session", x)
		}
	}
}

// A crash can leave files on their way to a sandbox. Those of a message that is
// on its way now stay.
func TestAddedFilesAfterACrash(t *testing.T) {
	a := serving(t, "hello")
	old, now := filepath.Join(a.opt.Dir, "added-1"), filepath.Join(a.opt.Dir, "added-2")
	for _, dir := range []string{old, now} {
		if err := os.MkdirAll(filepath.Join(dir, addedID), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	then := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	a.sweepAdded()
	if _, err := os.Stat(old); err == nil {
		t.Error("what a crash left stays")
	}
	if _, err := os.Stat(now); err != nil {
		t.Error("what is on its way went too")
	}
}
