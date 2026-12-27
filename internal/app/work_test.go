package app

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/github"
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
	if got := a.works.get("s").Made; !slices.EqualFunc(got, []wire.PR{{Repo: "a/b", Number: 2}}, wire.PR.Same) {
		t.Errorf("%+v", got)
	}
}

func TestMergeKeepsWhatIsUnsure(t *testing.T) {
	was := []wire.PR{{Repo: "a/b", Number: 1, State: wire.Review}, {Repo: "a/c", Number: 1, State: wire.Review}}
	got := merge([]wire.PR{{Repo: "a/b", Number: 1, State: wire.Approved}}, was, true)
	if want := []wire.PR{{Repo: "a/b", Number: 1, State: wire.Approved}, was[1]}; !slices.EqualFunc(got, want, wire.PR.Same) {
		t.Errorf("%+v", got)
	}
}

// GitHub works out anew whether a pull request can be merged, and says for a
// moment that it does not know.
func TestAnUnknownMergeStaysOnTheSameCommit(t *testing.T) {
	is := wire.PR{Repo: "a/b", Number: 1, State: wire.Review, Checks: wire.ChecksPassed, Commit: "one", Merge: wire.MergeReady}
	for what, x := range map[string]struct {
		change func(*wire.PR)
		want   string
	}{
		"the same":       {func(*wire.PR) {}, wire.MergeReady},
		"a new commit":   {func(p *wire.PR) { p.Commit = "two" }, ""},
		"another state":  {func(p *wire.PR) { p.State = wire.Changes }, ""},
		"other checks":   {func(p *wire.PR) { p.Checks = wire.ChecksRunning }, ""},
		"another number": {func(p *wire.PR) { p.Number = 2 }, ""},
	} {
		now := is
		now.Merge = github.MergeUnsure
		x.change(&now)
		if got := merge([]wire.PR{now}, []wire.PR{is}, false); len(got) != 1 || got[0].Merge != x.want {
			t.Errorf("%s: %+v, want %q", what, got, x.want)
		}
	}
}

type gitHubSays func(*http.Request) (*http.Response, error)

func (f gitHubSays) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAnEqualAnswerSendsNoStep(t *testing.T) {
	check, mergeable := "IN_PROGRESS", "MERGEABLE"
	was := http.DefaultClient.Transport
	defer func() { http.DefaultClient.Transport = was }()
	http.DefaultClient.Transport = gitHubSays(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"data":{"r0":{"pullRequest":{"number":1,"state":"OPEN","mergeable":"` + mergeable + `","repository":{"nameWithOwner":"a/b"},
			"commits":{"nodes":[{"commit":{"oid":"one","statusCheckRollup":{"state":"PENDING","contexts":{"totalCount":2,"nodes":[{"__typename":"CheckRun","name":"slow","status":"IN_PROGRESS"},{"__typename":"CheckRun","name":"test","status":"` + check + `"}]}}}}]}}}}}`))}, nil
	})
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}, GitHub: &github.Client{Token: func(context.Context) (string, error) { return "made-up", nil }}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	a.works.change("s", func(w *work) { w.Made = []wire.PR{{Repo: "a/b", Number: 1}} })
	a.works.fresh["s"] = true
	look := func(want int, last string) {
		t.Helper()
		a.lookAtPRs(t.Context())
		if n := len(a.outbox.queue); n != want {
			t.Fatalf("%d steps, not %d", n, want)
		}
		if p := a.outbox.queue[want-1].Event.PRs; len(p) != 1 || len(p[0].Runs) != 2 || p[0].Runs[1] != (wire.Check{Name: "test", State: last}) || p[0].Merge != "" {
			t.Errorf("%+v", p)
		}
	}
	look(1, wire.ChecksRunning)
	look(1, wire.ChecksRunning)
	mergeable = "UNKNOWN" // and never "unknown" for the server
	look(1, wire.ChecksRunning)
	check = "QUEUED" // the total is the same
	look(2, wire.ChecksWaiting)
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
