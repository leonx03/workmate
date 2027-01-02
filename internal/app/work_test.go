package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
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

// A folder can get another place, and git finds the copies in it nowhere by itself. Each
// is whole again at the next turn, and no other session makes git forget it.
func TestACopyIsMendedBeforeATurn(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	was := folder(t, home, "was")
	repo, group := folder(t, was, "repo"), folder(t, was, "group")
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "first")
	a.LinkFolder(group)
	let(t, a, link(group, "me/shop", wire.Yes), wire.Change{Folder: group, What: wire.Direct, To: wire.Yes})
	a.getRepos(t.Context())
	command := func(session, folder string) wire.Command {
		a.works.change(session, func(w *work) { w.Folder, w.Account, w.Place = folder, "o", wire.Direct })
		return wire.Command{Session: session, Folder: folder, Account: "o", Place: wire.Direct}
	}
	place := func(session, folder string) string {
		t.Helper()
		dir, err := a.place(t.Context(), command(session, folder))
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	place("first-one1", repo)
	place("asleep-one", repo)
	place("cloned-one", group)
	place("cloned-two", group)
	for session, dir := range map[string]string{"first-one1": "", "asleep-one": "", "cloned-one": "shop", "cloned-two": "shop"} {
		os.WriteFile(filepath.Join(a.works.get(session).Dir, dir, "work.txt"), []byte(session), 0o600)
	}
	a.repos.pending.Wait()

	now := filepath.Join(home, "now")
	if err := move(was, now); err != nil {
		t.Fatal(err)
	}
	to := func(path string) string { return now + strings.TrimPrefix(path, was) }
	for _, session := range []string{"first-one1", "asleep-one", "cloned-one", "cloned-two"} {
		a.works.change(session, func(w *work) {
			w.Folder, w.Dir = to(w.Folder), to(w.Dir)
			w.Copies = slices.Clone(w.Copies)
			for i := range w.Copies {
				w.Copies[i].Clone, w.Copies[i].Dir = to(w.Copies[i].Clone), to(w.Copies[i].Dir)
			}
		})
	}
	a.keep(func(c *Config) {
		for i := range c.Folders {
			c.Folders[i].Path = to(c.Folders[i].Path)
		}
	})
	repo, group = to(repo), to(group)

	whole := func(session, dir string) {
		t.Helper()
		if got := gitIn(t, dir, "status", "--porcelain", "--branch"); got != "## workmate/"+session[:8]+"\n?? work.txt" {
			t.Errorf("%s: %q", session, got)
		}
	}
	place("brand-new1", repo) // this one makes git clean up its list
	whole("asleep-one", a.works.get("asleep-one").Dir)
	whole("first-one1", place("first-one1", repo))
	if got := a.works.get("first-one1").Branch; got != "workmate/first-on" {
		t.Errorf("its branch is %q", got)
	}
	whole("cloned-one", filepath.Join(place("cloned-one", group), "shop"))
	place("cloned-new", group)
	whole("cloned-two", filepath.Join(a.works.get("cloned-two").Dir, "shop"))
}

// A folder that a person deleted waits until they put it back. A copy in it can be of a
// repository outside it, and git finds that nowhere meanwhile. Nobody makes git forget it.
func TestACopyInADeletedFolderStaysWhole(t *testing.T) {
	for name, also := range map[string]func(a *App){
		"its session stays": func(a *App) {},
		"its session is deleted too": func(a *App) {
			a.forget(context.Background(), wire.Command{ID: "f1", Session: "deep-one1"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, home := newApp(t)
			withGitHub(t, a, home, "me/shop")
			group := folder(t, home, "group")
			deep := folder(t, group, "deep")
			ok(t, a.LinkFolder(group))
			let(t, a, link(group, "me/shop", wire.Yes), wire.Change{Folder: group, What: wire.Direct, To: wire.Yes})
			a.getRepos(t.Context())
			place := func(session, folder string) string {
				t.Helper()
				a.works.change(session, func(w *work) { w.Folder, w.Account, w.Place = folder, "o", wire.Direct })
				dir, err := a.place(t.Context(), wire.Command{Session: session, Folder: folder, Account: "o", Place: wire.Direct})
				ok(t, err)
				return filepath.Join(dir, "shop")
			}
			dir := place("deep-one1", deep)
			holds := func() string {
				t.Helper()
				out := gitIn(t, dir, "log", "--format=%H %s") + "\n" + gitIn(t, dir, "status", "--porcelain", "--branch") + "\n" + gitIn(t, dir, "ls-files", "--stage")
				for _, name := range []string{"is.txt", "commit.txt", "staged.txt", "new.txt"} {
					b, err := os.ReadFile(filepath.Join(dir, name))
					ok(t, err)
					out += "\n" + name + ": " + string(b)
				}
				return out
			}
			write(t, "in a commit", dir, "commit.txt")
			gitIn(t, dir, "add", ".")
			gitIn(t, dir, "commit", "-q", "-m", "only here")
			write(t, "staged", dir, "staged.txt")
			gitIn(t, dir, "add", ".")
			write(t, "changed", dir, "is.txt")
			write(t, "new", dir, "new.txt")
			was := holds()

			ok(t, a.DeleteFolder(t.Context(), deep, nil))
			if there(dir) {
				t.Fatal("the folder is still there")
			}
			also(a)
			place("other-one", group) // this one lets git clean up
			_, err := a.PutBack(a.DeletedFolders()[0].ID)
			ok(t, err)
			if now := holds(); now != was {
				t.Errorf("the copy holds\n%s\nand it was\n%s", now, was)
			}
		})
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

// Of a session that just ended a turn, the pull request can be new. So one of which
// the question failed is asked about again, also if nothing of it is open.
func TestAFailedQuestionIsAskedAgain(t *testing.T) {
	down, asked := true, 0
	was := http.DefaultClient.Transport
	defer func() { http.DefaultClient.Transport = was }()
	http.DefaultClient.Transport = gitHubSays(func(r *http.Request) (*http.Response, error) {
		var q struct{ Variables map[string]any }
		json.NewDecoder(r.Body).Decode(&q)
		rows := []string{}
		for i := range len(q.Variables) / 3 {
			repo, number := q.Variables[fmt.Sprint("n", i)], q.Variables[fmt.Sprint("k", i)]
			if repo == "new" {
				if asked++; down {
					return &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
				}
			}
			if repo == "hidden" {
				rows = append(rows, fmt.Sprintf(`"r%d":null`, i))
				continue
			}
			rows = append(rows, fmt.Sprintf(`"r%d":{"pullRequest":{"number":%v,"state":"MERGED","repository":{"nameWithOwner":"a/%v"}}}`, i, number, repo))
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"data":{` + strings.Join(rows, ",") + `}}`))}, nil
	})
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}, GitHub: &github.Client{Token: func(context.Context) (string, error) { return "made-up", nil }}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	made := func(repo string, n int) wire.PR { return wire.PR{Repo: "a/" + repo, Number: n, State: wire.Merged} }
	many := []wire.PR{} // that are open, so it is always asked about them
	for i := range 40 {
		many = append(many, made("old", i+1))
		many[i].State = wire.Review
	}
	a.works.change("many", func(w *work) { w.Made, w.PRs = many, many })
	a.works.change("s", func(w *work) { w.Made, w.PRs = []wire.PR{made("old", 1), made("new", 2)}, []wire.PR{made("old", 1)} })
	a.works.fresh["s"] = true
	a.lookAtPRs(t.Context())
	if asked == 0 || len(a.works.fresh) != 1 || !a.works.fresh["s"] {
		t.Fatalf("asked %d times, and looks again at %v", asked, a.works.fresh)
	}
	down = false
	// GitHub answers that it cannot tell of this one, so there is nothing to wait for.
	a.works.change("hidden", func(w *work) { w.Made, w.PRs = []wire.PR{made("hidden", 1)}, []wire.PR{made("old", 1)} })
	a.works.fresh["hidden"] = true
	a.lookAtPRs(t.Context())
	if got := a.works.get("s").PRs; len(got) != 2 || len(a.works.fresh) != 0 {
		t.Errorf("%+v, and looks again at %v", got, a.works.fresh)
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

// A message can come in just when the one before it is on its way, while the app closes
// or a test waits for that. With one processor the order is always the same: of all who
// wait, the first goes on and begins something new before the others see that they may.
func TestWorkMayBeginWhileSomebodyWaits(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	var w works
	if err := w.open(filepath.Join(t.TempDir(), "work.json")); err != nil {
		t.Fatal(err)
	}
	const waiting = 5
	free, waits, over := make(chan struct{}), make(chan struct{}, waiting), make(chan struct{}, waiting)
	w.inOrder("one", func() { <-free })
	for range waiting {
		go func() {
			waits <- struct{}{}
			w.pending.Wait()
			w.inOrder("two", func() {})
			over <- struct{}{}
		}()
	}
	for range waiting {
		<-waits
	}
	time.Sleep(20 * time.Millisecond) // until all of them wait
	select {
	case <-over:
		t.Fatal("it did not wait for the end")
	default:
	}
	close(free)
	for range waiting {
		<-over
	}
	w.pending.Wait()
}

// This program can be git itself, that never answers. A test puts a copy of it in PATH.
func init() {
	if name := filepath.Base(os.Args[0]); strings.TrimSuffix(name, ".exe") == "git" {
		if self, err := os.Executable(); err == nil {
			os.WriteFile(filepath.Join(filepath.Dir(self), "began"), nil, 0o600)
		}
		time.Sleep(time.Minute)
		os.Exit(1)
	}
}

// A disk that does not answer holds git up while it mends the copies of repositories. That ends,
// because a folder that gets another place waits for it.
func TestMendingTheCopiesOfRepositoriesEnds(t *testing.T) {
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	was := folder(t, home, "was")
	ok(t, a.LinkFolder(was))
	let(t, a, link(was, "me/shop", wire.Yes), wire.Change{Folder: was, What: wire.Direct, To: wire.Yes})
	a.getRepos(t.Context())
	a.works.change("cloned-one", func(w *work) { w.Folder, w.Account, w.Place = was, "o", wire.Direct })
	c := wire.Command{Session: "cloned-one", Folder: was, Account: "o", Place: wire.Direct}
	dir, err := a.place(t.Context(), c)
	ok(t, err)
	a.repos.pending.Wait()
	// The clone went to another place, so its copy is broken.
	clone := filepath.Join(folder(t, home, "now"), "shop")
	ok(t, move(filepath.Join(was, "shop"), clone))
	a.works.change("cloned-one", func(w *work) { w.Copies = slices.Clone(w.Copies); w.Copies[0].Clone = clone })

	self, err := os.Executable()
	ok(t, err)
	b, err := os.ReadFile(self)
	ok(t, err)
	bin, name := t.TempDir(), "git"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	ok(t, os.WriteFile(filepath.Join(bin, name), b, 0o700))
	defer func(was time.Duration) { mendTime = was }(mendTime)
	mendTime = 2 * time.Second
	t.Setenv("PATH", bin)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	over := make(chan struct{})
	go func() { a.placeRepos(ctx, c); close(over) }()
	eventually(t, "git begins", func() bool { return there(filepath.Join(bin, "began")) })
	if err := git.Moving(func() error { return nil }); err != nil {
		t.Errorf("a folder waits for it: %v", err)
	}
	cancel()
	<-over
	if !there(filepath.Join(dir, "shop", ".git")) {
		t.Error("the copy is gone")
	}
}

// Every session but a coordinator can keep its list of steps, and sees that tool from the start.
func TestWhoGetsTheToolForTheList(t *testing.T) {
	find := func(role string) (x agent.Tool, n int) {
		for _, tool := range slices.Concat(tools, roleTools(role)) {
			if tool.Name == "keep_tasks" {
				x, n = tool, n+1
			}
		}
		return x, n
	}
	for role, want := range map[string]int{"": 1, wire.Lead: 1, wire.Coordinator: 0} {
		x, n := find(role)
		if n != want || n > 0 && !x.Always {
			t.Errorf("with the role %q: %d times, always %v", role, n, x.Always)
		}
	}
	if list := roleTools(""); len(list) != 1 {
		t.Errorf("a session without a role gets %d tools with it", len(list))
	}
	// A lead keeps its own text. The other one has no tool that gives the list back.
	mine, _ := find("")
	lead, _ := find(wire.Lead)
	if lead.Brief != "" || !strings.Contains(lead.Description, "show_sessions") || mine.Brief == "" || strings.Contains(mine.Description, "show_sessions") {
		t.Errorf("%+v\n%+v", mine, lead)
	}
	if b, _ := json.Marshal([]any{mine.Name, mine.Description, mine.Input, mine.Brief}); len(b) > 1200 {
		t.Errorf("it takes %d characters of each session", len(b))
	}
}

// Each kind of agent hears of it when it starts, also if Workmate wakes it without a message, and
// what the app keeps of the notes does not change by it.
func TestAnAgentHearsOfItsList(t *testing.T) {
	const line = "If you have the tool keep_tasks"
	for _, kind := range []string{wire.Claude, wire.OpenAI, wire.Own} {
		for _, wakes := range []bool{false, true} {
			t.Run(fmt.Sprint(kind, wakes), func(t *testing.T) {
				t.Parallel()
				n := newNoted(t, kind)
				if wakes {
					if err := n.a.wake(t.Context(), n.command(wire.User, "", "")); err != nil {
						t.Fatal(err)
					}
				}
				n.says("a (ends)")
				eventually(t, "it started", func() bool { return len(n.briefs()) > 0 })
				list := n.briefs()
				if len(list) != 1 || strings.Count(list[0], line) != 1 || !strings.Contains(list[0], "be kind") {
					t.Fatalf("%q", list)
				}
				if kept := n.a.toldText(n.a.works.get("s").Told["c"]); strings.Contains(kept, line) || !strings.Contains(kept, "be kind") {
					t.Errorf("the notes that it has: %q", kept)
				}
				n.says("b (ends)")
				n.got("b", noNews)
			})
		}
	}
}

func TestAnOlderServerKeepsNoList(t *testing.T) {
	a, _ := newApp(t)
	a.keep(func(c *Config) { c.Server = "server" })
	var asked []wire.SupervisorAsk
	var answers []string // the first ones are refusals, and after those it is kept
	code := http.StatusForbidden
	a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
		var q wire.SupervisorAsk
		json.NewDecoder(r.Body).Decode(&q)
		asked = append(asked, q)
		says, now := `{"text":"Kept."}`, http.StatusOK
		if len(answers) > 0 {
			says, now, answers = answers[0], code, answers[1:]
		}
		return &http.Response{StatusCode: now, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
	})
	in := json.RawMessage(`{"tasks":[{"text":"one","state":"busy"}]}`)
	keep := func() (string, bool) {
		asked = nil
		return a.supervise("s", "keep_tasks", in)
	}
	if text, ok := keep(); !ok || text != "Kept." || len(asked) != 1 || asked[0].Do != "tasks" || len(asked[0].Tasks) != 1 {
		t.Errorf("%v %q %+v", ok, text, asked)
	}
	// It is no error: that would show in the conversation each time.
	answers = []string{"this session does not lead others\n"}
	if text, ok := keep(); !ok || text != "The server is older than Workmate on this computer and does not keep this yet. Go on without it." {
		t.Errorf("an older one: %v %q", ok, text)
	}
	// The server can get the list before the step with which the turn began.
	answers = []string{"this session is not at work\n", "this session is not at work\n"}
	if text, ok := keep(); !ok || text != "Kept." || len(asked) != 3 {
		t.Errorf("a turn that it does not know of yet: %v %q after %d", ok, text, len(asked))
	}
	// While the app connects again the server has no link to it, which says nothing of its version.
	const away = "this computer has no link to the server right now, so nothing was done; try again in a moment\n"
	answers = []string{away, "this session is not at work\n", away}
	if text, ok := keep(); !ok || text != "Kept." || len(asked) != 4 {
		t.Errorf("a link that comes back: %v %q after %d", ok, text, len(asked))
	}
	answers = slices.Repeat([]string{away}, 20)
	if text, ok := keep(); ok || !strings.Contains(text, "not kept this time") || !strings.Contains(text, "again at your next step") || strings.Contains(text, "without it") || len(asked) != 11 {
		t.Errorf("a link that stays away: %v %q after %d", ok, text, len(asked))
	}
	code, answers = http.StatusBadRequest, []string{"at most 40 tasks fit; put small ones together\n"}
	if text, ok := keep(); ok || text != "at most 40 tasks fit; put small ones together" || len(asked) != 1 {
		t.Errorf("a list that is wrong: %v %q", ok, text)
	}
}

// The server refuses a list until it knows of the turn. What a turn that is over still tries
// would then be kept as the list of the next one.
func TestAListEndsWithItsTurn(t *testing.T) {
	for what, ends := range map[string]func(n *noted){
		"the next turn began": func(n *noted) {
			n.goes()
			n.rests()
			n.gives(wire.User, "b (waits)")
		},
		"a person stopped it, and the agent did not end it yet": func(n *noted) { n.a.opt.Agent.Interrupt("s") },
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			n := newNoted(t, wire.Claude)
			var knows, kept atomic.Bool
			asked := make(chan struct{}, 20)
			rest := n.a.opt.Client.Transport
			n.a.opt.Client.Transport = trip(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/api/app/lead" {
					return rest.RoundTrip(r)
				}
				defer func() { asked <- struct{}{} }()
				says, code := "this session is not at work", http.StatusForbidden
				if knows.Load() {
					kept.Store(true)
					says, code = `{"text":"Kept."}`, http.StatusOK
				}
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(says)), Request: r}, nil
			})
			n.gives(wire.User, "a (waits)")
			eventually(t, "it is at work", func() bool { return n.a.atWork("s") && len(n.heard()) == 1 })
			over := make(chan bool)
			go func() {
				_, ok := n.a.supervise("s", "keep_tasks", json.RawMessage(`{"tasks":[{"text":"one","state":"busy"}]}`))
				over <- ok
			}()
			<-asked
			ends(n)
			knows.Store(true)
			if ok := <-over; ok || kept.Load() {
				t.Error("the list of a turn that is over was kept")
			}
		})
	}
}

// The coordinator hears in the tool and in its note how a locked lead goes on, and nobody else does.
func TestCountedHowALockedLeadGoesOn(t *testing.T) {
	const says = "If a choice is about a lead that is locked, always give that session with it. Only the answer to such a choice lets it go on, or what the user does there. Workmate shows that on the card, so do not write it yourself. Start no other lead for that work."
	for role, want := range map[string]int{wire.Coordinator: 1, wire.Lead: 0, "": 0} {
		if n := strings.Count(roleNote(role), says); n != want {
			t.Errorf("the note with the role %q has it %d times", role, n)
		}
		n := 0
		for _, tool := range slices.Concat(tools, roleTools(role)) {
			has := strings.Count(tool.Description, says)
			if n += has; has > 0 && tool.Name != "leave_choice" {
				t.Errorf("%s has it", tool.Name)
			}
		}
		if n != want {
			t.Errorf("the tools with the role %q have it %d times", role, n)
		}
	}
}
