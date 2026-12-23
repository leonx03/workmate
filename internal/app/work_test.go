package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

func TestWhereASessionWorks(t *testing.T) {
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	plain, repo := t.TempDir(), t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=me", "-c", "user.email=me@example.com", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	at := func(what string, c wire.Command, want string) {
		t.Helper()
		if got, err := a.place(t.Context(), c); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", what, got, err, want)
		}
	}
	own := filepath.Join(repo, ".workmate", "abcdefgh")
	at("a folder without git", wire.Command{Session: "abcdefghij", Folder: plain}, plain)
	at("a session from before", wire.Command{Session: "older12345", Folder: repo, Agent: "talk"}, repo)
	at("a new session", wire.Command{Session: "abcdefghij", Folder: repo}, own)
	at("the same with a server that does not know branches", wire.Command{Session: "abcdefghij", Folder: repo, Agent: "talk"}, own)

	os.MkdirAll(filepath.Join(repo, ".workmate", "inthewa1"), 0o755)
	os.WriteFile(filepath.Join(repo, ".workmate", "inthewa1", "file"), nil, 0o600)
	if got, err := a.place(t.Context(), wire.Command{Session: "inthewa1xx", Folder: repo}); err == nil {
		t.Errorf("without a copy it works in %q", got)
	}
	if _, err := os.Stat(filepath.Join(repo, ".workmate", "inthewa1", "file")); err != nil {
		t.Error("a file that was in the way is gone")
	}
}

func TestPullRequestsMadeWithGh(t *testing.T) {
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	say := func(command, result string) {
		a.notice("s", wire.Event{Kind: wire.Tool, ID: "t", Text: command})
		a.notice("s", wire.Event{Kind: wire.Result, ID: "t", OK: true, Text: result})
	}
	say("gh pr list", "https://github.com/a/b/pull/1")
	say("gh pr create --fill", "Creating\nhttps://github.com/a/b/pull/2")
	if got := a.works.get("s").Made; !slices.Equal(got, []wire.PR{{Repo: "a/b", Number: 2}}) {
		t.Errorf("%+v", got)
	}
}

func TestMergeKeepsWhatIsUnsure(t *testing.T) {
	was := []wire.PR{{Repo: "a/b", Number: 1, State: wire.Review}, {Repo: "a/c", Number: 1, State: wire.Review}}
	got := merge([]wire.PR{{Repo: "a/b", Number: 1, State: wire.Approved}}, was, true)
	if want := []wire.PR{{Repo: "a/b", Number: 1, State: wire.Approved}, was[1]}; !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
}

func TestForget(t *testing.T) {
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=me", "-c", "user.email=me@example.com", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	for _, c := range []struct {
		session, linked string
		goes            bool
	}{{"abcdefghij", repo, true}, {"elsewhere1", t.TempDir(), false}} {
		dir, err := a.place(t.Context(), wire.Command{Session: c.session, Folder: repo})
		if err != nil {
			t.Fatal(err)
		}
		a.cfg.Folders = []wire.Folder{{Path: c.linked, Direct: true}}
		a.do(t.Context(), wire.Command{Type: wire.Forget, Session: c.session, ID: c.session})
		a.works.pending.Wait()
		if _, err := os.Stat(dir); (err != nil) != c.goes {
			t.Errorf("%s: %v", c.session, err)
		}
		if a.works.get(c.session).Dir != "" {
			t.Error("it is still known")
		}
		if last := a.outbox.queue[len(a.outbox.queue)-1]; last.Event.Kind != wire.Got || last.Event.ID != "forget:"+c.session {
			t.Errorf("not confirmed: %+v", last)
		}
	}
}

// The server cannot bring a session under the rights of another folder or place.
func TestASessionStaysWhereItIs(t *testing.T) {
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	is := work{Folder: t.TempDir(), Account: "a", Place: wire.Direct}
	a.works.change("s", func(w *work) { *w = is })
	for _, c := range []wire.Command{
		{Session: "s", Folder: is.Folder, Account: "b", Place: wire.Sandbox},
		{Session: "s", Folder: t.TempDir(), Account: "b", Place: wire.Direct},
	} {
		a.prepare(t.Context(), c, agent.Job{Session: "s"})
		a.works.pending.Wait()
		if w := a.works.get("s"); w.Folder != is.Folder || w.Place != is.Place || w.Account != is.Account {
			t.Errorf("it moved: %+v", w)
		}
		if last := a.outbox.queue[len(a.outbox.queue)-1]; last.Event.Kind != wire.Stopped {
			t.Errorf("nobody hears of it: %+v", last)
		}
	}
}
