package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func in(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=me", "-c", "user.email=me@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

func repo(t *testing.T) string {
	dir := t.TempDir()
	in(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "a.txt"), "first")
	in(t, dir, "add", ".")
	in(t, dir, "commit", "-q", "-m", "first")
	return dir
}

func TestReady(t *testing.T) {
	plain, empty := t.TempDir(), t.TempDir()
	in(t, empty, "init", "-q")
	r := repo(t)
	deeper := filepath.Join(r, "deeper")
	os.Mkdir(deeper, 0o755)
	for dir, want := range map[string]bool{plain: false, empty: false, deeper: false, r: true} {
		if got, err := Ready(t.Context(), dir); err != nil || got != want {
			t.Errorf("%s: %v %v, want %v", dir, got, err, want)
		}
	}
	os.WriteFile(filepath.Join(r, ".git", "HEAD"), []byte("broken"), 0o644)
	if _, err := Ready(t.Context(), r); err == nil {
		t.Error("a broken repository passes for a folder without git")
	}
}

func TestEachCopyIsItsOwn(t *testing.T) {
	ctx, r := t.Context(), repo(t)
	one, two := filepath.Join(r, Dir, "one"), filepath.Join(r, Dir, "two")
	for dir, branch := range map[string]string{one: "workmate/one", two: "workmate/two"} {
		if got, err := Worktree(ctx, r, dir, branch, ".marker"); err != nil || got != branch {
			t.Fatal(got, err)
		}
	}
	write(t, filepath.Join(one, "a.txt"), "changed by one")
	for _, dir := range []string{r, two} {
		if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "first" {
			t.Errorf("%s sees the change: %q", dir, b)
		}
	}
	write(t, filepath.Join(r, ".marker"), "")
	if s := in(t, r, "status", "--porcelain"); s != "" {
		t.Errorf("the folder of the person changed: %s", s)
	}

	// Going on later finds the work as it was.
	if _, err := Worktree(ctx, r, one, "workmate/one"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(one, "a.txt")); string(b) != "changed by one" {
		t.Errorf("unfinished work is gone: %q", b)
	}
	// A copy that was deleted comes back with what was committed.
	in(t, one, "commit", "-q", "-a", "-m", "work")
	os.RemoveAll(one)
	if _, err := Worktree(ctx, r, one, "workmate/one"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(one, "a.txt")); string(b) != "changed by one" {
		t.Errorf("committed work is gone: %q", b)
	}
}

func TestHooksDoNotRun(t *testing.T) {
	r := repo(t)
	proof := filepath.ToSlash(filepath.Join(t.TempDir(), "proof"))
	write(t, filepath.Join(r, ".git", "hooks", "post-checkout"), "#!/bin/sh\necho ran > '"+proof+"'\n")
	in(t, r, "checkout", "-q", "-b", "other")
	if _, err := os.Stat(proof); err != nil {
		t.Skip("hooks do not run here at all")
	}
	os.Remove(proof)
	if _, err := Worktree(t.Context(), r, filepath.Join(r, Dir, "x"), "workmate/x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(proof); err == nil {
		t.Error("a hook from the repository ran")
	}
}

func TestWorked(t *testing.T) {
	ctx, r := t.Context(), repo(t)
	in(t, r, "branch", "looked-at")
	dir := filepath.Join(r, Dir, "x")
	if _, err := Worktree(ctx, r, dir, "workmate/x"); err != nil {
		t.Fatal(err)
	}
	if got, err := Worked(ctx, dir); err != nil || len(got) != 0 {
		t.Errorf("before any work: %q %v", got, err)
	}
	commit := func(name string) {
		write(t, filepath.Join(dir, name), name)
		in(t, dir, "add", ".")
		in(t, dir, "commit", "-q", "-m", "checkout: moving from fake to fake")
	}
	commit("one")
	in(t, dir, "checkout", "-q", "looked-at")
	in(t, dir, "checkout", "-q", "-b", "second")
	commit("two")
	in(t, dir, "branch", "-m", "second", "renamed")
	got, err := Worked(ctx, dir)
	slices.Sort(got)
	if want := []string{"renamed", "second", "workmate/x"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%q %v, want %q", got, err, want)
	}
	// The work of this session is not that of the folder.
	if got, _ := Worked(ctx, r); !slices.Equal(got, []string{"main"}) {
		t.Errorf("the folder itself: %q", got)
	}
}

// A merge that made a commit is work on that branch. Bringing a branch up to date is
// not, and neither is what a merge brings in work on the branch that it came from.
func TestAMergeIsWork(t *testing.T) {
	ctx, r := t.Context(), repo(t)
	commit := func(dir, name string) {
		write(t, filepath.Join(dir, name), name)
		in(t, dir, "add", ".")
		in(t, dir, "commit", "-q", "-m", name)
	}
	in(t, r, "branch", "behind")
	in(t, r, "checkout", "-q", "-b", "theirs")
	commit(r, "theirs")
	in(t, r, "branch", "pulled")
	in(t, r, "branch", "merged")
	in(t, r, "checkout", "-q", "main")
	commit(r, "newer")
	dir := filepath.Join(r, Dir, "x")
	if _, err := Worktree(ctx, r, dir, "workmate/x"); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		branch string
		do     []string
		want   []string
	}{
		{"behind", []string{"merge", "-q", "main"}, []string{}},
		{"behind", []string{"pull", "-q", "--no-rebase", ".", "main"}, []string{}},
		{"merged", []string{"merge", "-q", "--no-edit", "main"}, []string{"merged"}},
		{"pulled", []string{"pull", "-q", "--no-rebase", "--no-edit", ".", "main"}, []string{"merged", "pulled"}},
	} {
		in(t, dir, "checkout", "-q", x.branch)
		in(t, dir, x.do...)
		got, err := Worked(ctx, dir)
		slices.Sort(got)
		if err != nil || !slices.Equal(got, x.want) {
			t.Errorf("%s, after %q: %q %v, want %q", x.branch, x.do, got, err, x.want)
		}
	}
}

func TestGitHub(t *testing.T) {
	r := repo(t)
	for name, url := range map[string]string{"a": "https://github.com/someone/thing.git", "b": "git@github.com:someone/thing.git",
		"c": "ssh://git@github.com:22/other/x.y", "d": "https://name@github.com/third/z/", "e": "https://example.com/github.com/no", "f": "git@github.com-work:fourth/w.git"} {
		in(t, r, "remote", "add", name, url)
	}
	got, err := GitHub(t.Context(), r)
	slices.Sort(got)
	if want := []string{"fourth/w", "other/x.y", "someone/thing", "third/z"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%q %v, want %q", got, err, want)
	}
}

func TestWhereAPushGoes(t *testing.T) {
	ctx, r := t.Context(), repo(t)
	in(t, r, "remote", "add", "origin", "https://github.com/me/shop.git")
	in(t, r, "remote", "add", "fork", "git@github.com:you/shop.git")
	in(t, r, "remote", "add", "lab", "https://gitlab.example.com/me/shop.git")
	in(t, r, "remote", "add", "both", "https://github.com/me/shop.git")
	in(t, r, "remote", "set-url", "--add", "--push", "both", "https://github.com/me/shop.git")
	in(t, r, "remote", "set-url", "--add", "--push", "both", "https://github.com/me/other.git")
	in(t, r, "remote", "add", "signed", "https://me:plum@gitlab.example.com:8443/me/shop.git/")
	top, _ := run(ctx, r, "rev-parse", "--show-toplevel")
	for remote, want := range map[string]string{
		"origin": "me/shop", "fork": "you/shop", "https://github.com/me/site": "me/site", "git@github.com:me/site.git": "me/site", "both": "me/shop me/other", "nothing": "", "--all": "",
		"lab": "https://gitlab.example.com/me/shop", "signed": "https://gitlab.example.com:8443/me/shop", "ssh://git@example.com/me/shop.git": "ssh://example.com/me/shop", "git@example.com:me/shop.git": "example.com:me/shop", "box:shop": "box:shop",
		"/srv/git/shop.git": "/srv/git/shop", "../other": path.Join(path.Dir(top), "other"), "C:/git/shop.git": "C:/git/shop",
		// With these a sign-in could be left, or it runs a program.
		"https://example.com/me/shop?token=plum": "", "https://me:pl/um@example.com/me/shop": "", "https://me:pl%um@example.com/me/shop": "", "me:plum@example.com:me/shop": "", "ext::sh -c plum": "", "http::https://plum@example.com/me/shop": "", "me/shop": "",
	} {
		if got := strings.Join(Projects(ctx, r, remote), " "); got != want {
			t.Errorf("%s: %q, want %q", remote, got, want)
		}
	}
	if got := Main(ctx, r); !slices.Equal(got, []string{"main", "master"}) {
		t.Errorf("%q", got)
	}
	if remote, branch := PushesTo(ctx, r); remote != "origin" || branch != "main" {
		t.Errorf("%s %s", remote, branch)
	}
	in(t, r, "update-ref", "refs/remotes/origin/feature/next", "HEAD")
	in(t, r, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/feature/next")
	if got := Main(ctx, r); !slices.Equal(got, []string{"feature/next"}) {
		t.Errorf("%q", got)
	}
	in(t, r, "config", "push.default", "upstream")
	in(t, r, "checkout", "-q", "-b", "x", "--track", "origin/feature/next")
	if remote, branch := PushesTo(ctx, r); remote != "origin" || branch != "feature/next" {
		t.Errorf("%s %s", remote, branch)
	}
	in(t, r, "tag", "v1")
	if !HasTag(ctx, r, "v1") || HasTag(ctx, r, "main") {
		t.Error("tags")
	}
}

// Main, PushesTo and HasTag give only the answer, for the tests in which git
// always has one.
func Main(ctx context.Context, dir string) []string { return must(MainOf(ctx, dir, "origin")) }

func HasTag(ctx context.Context, folder, tag string) bool { return must(IsTag(ctx, folder, tag)) }

func PushesTo(ctx context.Context, dir string) (remote, branch string) {
	remote, branch, err := PushOf(ctx, dir)
	return remote, must(branch, err)
}

func must[T any](x T, err error) T {
	if err != nil {
		panic(err)
	}
	return x
}

// If git gives an error or is stopped, that is no answer.
func TestNotKnownIsNotNo(t *testing.T) {
	r := repo(t)
	in(t, r, "tag", "v1")
	ask := func(when string, ctx context.Context, dir string) {
		t.Helper()
		for _, name := range []string{"v1", "main", "nothing"} {
			if yes, err := IsTag(ctx, dir, name); err == nil || yes {
				t.Errorf("%s: is %s a tag: %v %v", when, name, yes, err)
			}
			if yes, err := IsBranch(ctx, dir, name); err == nil || yes {
				t.Errorf("%s: is %s a branch: %v %v", when, name, yes, err)
			}
		}
		if got, err := BranchOf(ctx, dir); err == nil || got != "" {
			t.Errorf("%s: it is on %q %v", when, got, err)
		}
		if got, err := MainOf(ctx, dir, "origin"); err == nil || got != nil {
			t.Errorf("%s: the main branch is %q %v", when, got, err)
		}
		if remote, branch, err := PushOf(ctx, dir); err == nil || remote != "" || branch != "" {
			t.Errorf("%s: it pushes to %q %q %v", when, remote, branch, err)
		}
	}
	over, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	ask("no time left", over, r)
	ask("no folder", t.Context(), filepath.Join(r, "gone"))
	ask("no repository", t.Context(), t.TempDir())
	if Outside(over, t.TempDir()) || Outside(t.Context(), r) || Outside(t.Context(), filepath.Join(r, "gone")) || !Outside(t.Context(), t.TempDir()) {
		t.Error("what is in no repository")
	}

	// On Windows a git that was stopped ends with 1 too, as one that says no.
	_, err := run(t.Context(), r, "rev-parse", "--quiet", "--verify", "refs/tags/nothing^{commit}")
	if !no(t.Context(), err) || no(over, err) {
		t.Errorf("without time left it is a no: %v", err)
	}

	// A tag does not have to be of a commit.
	in(t, r, "tag", "tree", "HEAD^{tree}")
	if yes, err := IsTag(t.Context(), r, "tree"); err == nil || yes {
		t.Errorf("a tag of a tree: %v %v", yes, err)
	}

	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	ask("the folder is of another person", t.Context(), r)
	if Outside(t.Context(), r) {
		t.Error("a repository that git refuses is one")
	}
}

func TestTheMainBranchOfEachRemote(t *testing.T) {
	r := repo(t)
	check := func(when, remote string, want ...string) {
		t.Helper()
		got, err := MainOf(t.Context(), r, remote)
		if (err == nil) != (want != nil) || !slices.Equal(got, want) {
			t.Errorf("%s: %q %v, want %q", when, got, err, want)
		}
	}
	at := func(name string) { t.Helper(); in(t, r, "update-ref", "refs/remotes/"+name, "HEAD") }
	head := func(remote, to string) {
		t.Helper()
		in(t, r, "symbolic-ref", "refs/remotes/"+remote+"/HEAD", to)
	}
	check("nothing is known here", "fork", "main", "master")
	at("fork/trunk")
	check("only another branch is known", "fork")
	check("that is about the other remote", "origin", "main", "master")
	at("fork/master")
	check("a usual one is among them", "fork", "main", "master")
	head("fork", "refs/remotes/fork/trunk")
	check("each its own", "fork", "main", "master", "trunk")
	at("origin/next")
	check("origin counts too", "fork")
	head("origin", "refs/remotes/origin/next")
	check("each its own", "fork", "next", "trunk")
	for _, address := range []string{"https://example.com/me/shop.git", "git@example.com:me/shop.git", "../other", "/srv/shop.git", `C:\shop`, "C:/shop", "~/shop.git", "."} {
		check(address, address, "next", "main", "master")
	}

	// With a branch or a tag of the same name git makes the short name longer.
	in(t, r, "branch", "origin/next")
	in(t, r, "tag", "origin/next")
	check("in full", "origin", "next")
	in(t, r, "config", "push.default", "upstream")
	in(t, r, "remote", "add", "origin", "https://example.com/me/shop.git")
	in(t, r, "config", "branch.main.remote", "origin")
	in(t, r, "config", "branch.main.merge", "refs/heads/next")
	if remote, branch, err := PushOf(t.Context(), r); remote != "origin" || branch != "next" || err != nil {
		t.Errorf("it pushes to %q %q %v", remote, branch, err)
	}

	head("origin", "refs/heads/main")
	check("it names no branch of the remote", "origin")
}

func TestTokenOfGit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the settings of the person are elsewhere there")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	path, _ := exec.LookPath("git")
	bin := t.TempDir() // without gh
	os.Symlink(path, filepath.Join(bin, "git"))
	os.Symlink("/bin/sh", filepath.Join(bin, "sh"))
	t.Setenv("PATH", bin)
	if tok, err := GitHubToken(t.Context()); err == nil {
		t.Errorf("a sign-in out of nothing: %d characters", len(tok))
	}
	write(t, filepath.Join(home, ".gitconfig"), "[credential]\n\thelper = \"!f() { echo username=me; echo password=made-up; }; f\"\n")
	if tok, err := GitHubToken(t.Context()); tok != "made-up" {
		t.Errorf("%q %v", tok, err)
	}
}

// What git asks for a sign-in can hang. Then that has to stop too, and not only git:
// it is in the home folder, and Windows lets nobody take that away as long as it runs.
func TestNothingGoesOnAfterAskingForAToken(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	for name, text := range map[string]string{"gh": "#!/bin/sh\nexit 1\n", "gh.bat": "@exit /b 1\r\n"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1") // not the real sign-in of this computer
	beats := filepath.Join(home, "beats")
	size := func() int64 {
		i, err := os.Stat(beats)
		if err != nil {
			return 0
		}
		return i.Size()
	}
	// It ends by itself after a while, so a test that fails leaves nothing for long.
	write(t, filepath.Join(home, ".gitconfig"), "[credential]\n\thelper = \"!f() { for i in $(seq 150); do echo x >> beats; sleep 0.2; done; }; f\"\n")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for size() == 0 && ctx.Err() == nil {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	if tok, err := GitHubToken(ctx); err == nil {
		t.Errorf("a sign-in out of nothing: %d characters", len(tok))
	}
	if size() == 0 {
		t.Fatal("the test proves nothing")
	}
	for range 5 { // stopping takes a moment on a slow computer
		was := size()
		time.Sleep(2 * time.Second)
		if size() == was {
			return
		}
	}
	t.Error("what git started goes on")
}

func TestRemoveLosesNoWork(t *testing.T) {
	const branch = "workmate/x"
	there := func(path string) bool { _, err := os.Stat(path); return err == nil }
	for name, c := range map[string]struct {
		work func(t *testing.T, r, dir string)
		goes bool // the copy
	}{
		"nothing done": {func(t *testing.T, r, dir string) {}, true},
		"a new file": {func(t *testing.T, r, dir string) {
			in(t, r, "config", "status.showUntrackedFiles", "no")
			write(t, filepath.Join(dir, "new.txt"), "x")
		}, false},
		"a change":      {func(t *testing.T, r, dir string) { write(t, filepath.Join(dir, "a.txt"), "x") }, false},
		"only a commit": {func(t *testing.T, r, dir string) { in(t, dir, "commit", "-q", "--allow-empty", "-m", "x") }, false},
		"a commit on no branch": {func(t *testing.T, r, dir string) {
			in(t, dir, "checkout", "-q", "--detach")
			in(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
		}, false},
		"a pushed commit": {func(t *testing.T, r, dir string) {
			in(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
			far := t.TempDir()
			in(t, far, "init", "-q", "--bare")
			in(t, r, "remote", "add", "origin", far)
			in(t, dir, "push", "-q", "origin", "HEAD")
		}, true},
		"a branch of its own": {func(t *testing.T, r, dir string) {
			in(t, dir, "checkout", "-q", "-b", "feature")
			in(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
		}, true},
		"deleted by hand": {func(t *testing.T, r, dir string) { os.RemoveAll(dir) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, r := t.Context(), repo(t)
			dir := filepath.Join(r, Dir, "x")
			if _, err := Worktree(ctx, r, dir, branch); err != nil {
				t.Fatal(err)
			}
			c.work(t, r, dir)
			err := Remove(ctx, r, dir, branch)
			if c.goes && err != nil || !c.goes && err != ErrWork {
				t.Error(err)
			}
			known, _ := has(ctx, r, "refs/heads/"+branch)
			if there(dir) == c.goes || known == c.goes {
				t.Errorf("copy there: %v, branch there: %v", there(dir), known)
			}
			if name == "a branch of its own" {
				if kept, _ := has(ctx, r, "refs/heads/feature"); !kept {
					t.Error("the branch of the agent is gone")
				}
			}
		})
	}

	// Work on the first branch, while the copy is on another one.
	ctx, r := t.Context(), repo(t)
	dir := filepath.Join(r, Dir, "x")
	Worktree(ctx, r, dir, branch)
	in(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
	in(t, dir, "checkout", "-q", "-b", "other", "main")
	if err := Remove(ctx, r, dir, branch); err != ErrWork {
		t.Error(err)
	}
	if known, _ := has(ctx, r, "refs/heads/"+branch); !known {
		t.Error("a commit is lost")
	}
}

// Sessions that begin at the same moment each get their copy.
func TestCopiesAtOnce(t *testing.T) {
	for range 8 {
		dir := repo(t)
		var all sync.WaitGroup
		for i := range 8 {
			all.Go(func() {
				name := fmt.Sprint("s", i)
				if _, err := Worktree(t.Context(), dir, filepath.Join(dir, Dir, name), "workmate/"+name); err != nil {
					t.Errorf("copy %d: %v", i, err)
				}
			})
		}
		all.Wait()
	}
}

// With a tag of the same name git calls a branch heads/ and its name.
func TestABranchWithTheNameOfATag(t *testing.T) {
	g := gitFor(t)
	dir := t.TempDir()
	g(dir, "init", "-q", "-b", "v1")
	g(dir, "commit", "-q", "--allow-empty", "-m", "one")
	g(dir, "tag", "v1")
	if got := Branch(t.Context(), dir); got != "v1" {
		t.Errorf("it is on %q", got)
	}
	if x, err := Look(t.Context(), dir, t.TempDir(), sorts); err != nil || x.Branch != "v1" {
		t.Errorf("%q would go: %v", x.Branch, err)
	}
	g(dir, "checkout", "-q", "--detach")
	if got := Branch(t.Context(), dir); got != "" {
		t.Errorf("it is on no branch, and on %q", got)
	}
}
