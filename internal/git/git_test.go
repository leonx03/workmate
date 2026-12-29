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
		if got, err := Worktree(ctx, r, dir, branch, nil, ".marker"); err != nil || got != branch {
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
	if _, err := Worktree(ctx, r, one, "workmate/one", nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(one, "a.txt")); string(b) != "changed by one" {
		t.Errorf("unfinished work is gone: %q", b)
	}
	// A copy that was deleted comes back with what was committed.
	in(t, one, "commit", "-q", "-a", "-m", "work")
	os.RemoveAll(one)
	if _, err := Worktree(ctx, r, one, "workmate/one", nil); err != nil {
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
	if _, err := Worktree(t.Context(), r, filepath.Join(r, Dir, "x"), "workmate/x", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(proof); err == nil {
		t.Error("a hook from the repository ran")
	}
}

// leaves gives a command that writes a line in a file, and says if one ran since
// it was last asked.
func leaves(t *testing.T) (command string, ran func() bool) {
	t.Helper()
	proof := filepath.Join(t.TempDir(), "proof")
	return "echo ran >> '" + filepath.ToSlash(proof) + "'", func() bool {
		_, err := os.Stat(proof)
		os.Remove(proof)
		return err == nil
	}
}

// signed puts a commit with a signature on top of a branch. Nothing has to be
// able to check it.
func signed(t *testing.T, dir string) {
	t.Helper()
	text := in(t, dir, "cat-file", "commit", "HEAD")
	head, message, _ := strings.Cut(text, "\n\n")
	file := filepath.Join(t.TempDir(), "commit")
	write(t, file, head+"\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n made up\n -----END PGP SIGNATURE-----\n\n"+message+"\n")
	in(t, dir, "reset", "-q", "--soft", in(t, dir, "hash-object", "-t", "commit", "-w", file))
}

// Since 2.54 git has hooks in its settings too, and a log can start a program for
// the signatures.
func TestNoProgramInTheSettingsRuns(t *testing.T) {
	ctx, r := t.Context(), repo(t)
	command, ran := leaves(t)
	program := filepath.Join(t.TempDir(), "program")
	write(t, program, "#!/bin/sh\n"+command+"\n")
	signed(t, r)
	in(t, r, "config", "log.showSignature", "true")
	in(t, r, "config", "gpg.program", filepath.ToSlash(program))
	in(t, r, "log", "-1")
	if !ran() {
		t.Fatal("no signature is looked at, so the test proves nothing")
	}
	in(t, r, "config", "hook.proof.command", command)
	for _, event := range []string{"post-checkout", "reference-transaction", "post-index-change"} {
		in(t, r, "config", "--add", "hook.proof.event", event)
	}
	in(t, r, "checkout", "-q", "-b", "other")
	if !ran() {
		t.Log("this git has no hooks in its settings, so only signatures are tried")
	}
	dir, at := filepath.Join(r, Dir, "x"), in(t, r, "rev-parse", "HEAD")
	ran()
	for _, x := range []struct {
		name string
		do   func() error
	}{
		{"making a copy", func() error { _, err := Worktree(ctx, r, dir, "workmate/x", nil); return err }},
		{"reading the log", func() error { _, err := Worked(ctx, dir); return err }},
		{"making a branch", func() error { return Start(ctx, r, "workmate/y", at) }},
		{"changing a name", func() error { return changeRefs(ctx, r, origins, nil, map[string]string{"main": at}) }},
		{"removing a copy", func() error { return Remove(ctx, r, dir, "workmate/x", nil) }},
	} {
		if err := x.do(); err != nil {
			t.Errorf("%s: %v", x.name, err)
		}
		if ran() {
			t.Errorf("%s started a program that the repository names", x.name)
		}
	}
}

// Git 2.54 can only switch them off by their names, whatever signs those have.
func TestHooksInSettingsGoOffByName(t *testing.T) {
	r := repo(t)
	command, ran := leaves(t)
	for _, name := range []string{"plain", "a=b", "with.dot and space"} {
		in(t, r, "config", "hook."+name+".command", command)
		in(t, r, "config", "hook."+name+".event", "post-checkout")
	}
	path, _ := exec.LookPath("git")
	env, err := offByName(t.Context(), path, r, []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=x.y", "GIT_CONFIG_VALUE_0=z"})
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(path, "-C", r, "config", "--get-regexp", `^(hook\..*\.enabled|x\.y)$`)
	c.Env = append(os.Environ(), env...)
	out, _ := c.Output()
	if got, want := strings.Fields(strings.ReplaceAll(string(out), "with.dot and space", "w")), []string{"x.y", "z", "hook.a=b.enabled", "false", "hook.plain.enabled", "false", "hook.w.enabled", "false"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	c = exec.Command(path, "-C", r, "checkout", "-q", "-b", "other")
	c.Env = append(os.Environ(), env...)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if ran() {
		t.Error("a hook ran that was switched off by its name")
	}
	if env, err := offByName(t.Context(), path, repo(t), nil); err != nil || len(env) > 0 {
		t.Errorf("without hooks: %q %v", env, err)
	}
}

func TestWorked(t *testing.T) {
	ctx, r := t.Context(), repo(t)
	in(t, r, "branch", "looked-at")
	dir := filepath.Join(r, Dir, "x")
	if _, err := Worktree(ctx, r, dir, "workmate/x", nil); err != nil {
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
	if _, err := Worktree(ctx, r, dir, "workmate/x", nil); err != nil {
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
	if yes, err := IsTag(t.Context(), r, "tree"); err != nil || !yes {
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

// With git 2.54 there is a question about hooks before each other one. If that
// goes wrong, git was not asked, whatever the code was that it ended with.
func TestAFaultAboutHooksIsNotNo(t *testing.T) {
	r := repo(t)
	path, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	key := path + info.ModTime().String()
	was := onlyByName(t.Context(), path)
	versions.Store(key, true)
	t.Cleanup(func() { versions.Store(key, was) })
	if yes, err := IsTag(t.Context(), r, "nothing"); yes || err != nil {
		t.Errorf("without a fault: %v %v", yes, err)
	}
	t.Setenv("GIT_TRACE", "1") // so it says something, and ends with 1 as there are no hooks
	if yes, err := IsTag(t.Context(), r, "nothing"); yes || err == nil {
		t.Errorf("a tag: %v %v", yes, err)
	}
	if yes, err := IsBranch(t.Context(), r, "nothing"); yes || err == nil {
		t.Errorf("a branch: %v %v", yes, err)
	}
	if got, err := BranchOf(t.Context(), r); got != "" || err == nil {
		t.Errorf("it is on %q %v", got, err)
	}
	if got, err := MainOf(t.Context(), r, "origin"); got != nil || err == nil {
		t.Errorf("the main branch is %q %v", got, err)
	}
	if remote, branch, err := PushOf(t.Context(), r); remote != "" || branch != "" || err == nil {
		t.Errorf("it pushes to %q %q %v", remote, branch, err)
	}
	if Outside(t.Context(), t.TempDir()) {
		t.Error("it is not known whether that is in a repository")
	}
}

// A name counts also if what it stands for is not on this computer: nothing is
// fetched for a question, but git can do that for the push itself.
func TestANameWithoutItsCommitIsThere(t *testing.T) {
	r := repo(t)
	lone := in(t, r, "commit-tree", "-m", "lone", "HEAD^{tree}")
	in(t, r, "tag", "light", lone)
	in(t, r, "tag", "-a", "-m", "x", "full", "HEAD")
	in(t, r, "branch", "lone", lone)
	for _, id := range []string{lone, in(t, r, "rev-parse", "refs/tags/full")} {
		if err := os.Remove(filepath.Join(r, ".git", "objects", id[:2], id[2:])); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"light", "full"} {
		if yes, err := IsTag(t.Context(), r, name); !yes || err != nil {
			t.Errorf("the tag %s: %v %v", name, yes, err)
		}
	}
	if yes, err := IsBranch(t.Context(), r, "lone"); !yes || err != nil {
		t.Errorf("the branch: %v %v", yes, err)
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
			if _, err := Worktree(ctx, r, dir, branch, nil); err != nil {
				t.Fatal(err)
			}
			c.work(t, r, dir)
			err := Remove(ctx, r, dir, branch, nil)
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
	Worktree(ctx, r, dir, branch, nil)
	in(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
	in(t, dir, "checkout", "-q", "-b", "other", "main")
	if err := Remove(ctx, r, dir, branch, nil); err != ErrWork {
		t.Error(err)
	}
	if known, _ := has(ctx, r, "refs/heads/"+branch); !known {
		t.Error("a commit is lost")
	}
}

// A copy with a file that git shows stays, in whatever order the person hides some.
func TestRemoveKeepsTheOrderOfThePerson(t *testing.T) {
	const branch = "workmate/x"
	for name := range orders {
		t.Run(name, func(t *testing.T) {
			r, shows := ordered(t, name)
			ctx, dir := t.Context(), filepath.Join(r, Dir, "x")
			if _, err := Worktree(ctx, r, dir, branch, nil); err != nil {
				t.Fatal(err)
			}
			for _, f := range shows {
				put(t, dir, map[string]string{f: "work"})
				if err := Remove(ctx, r, dir, branch, nil); err != ErrWork {
					t.Errorf("%s: %v", f, err)
				}
				if b, err := os.ReadFile(filepath.Join(dir, f)); string(b) != "work" {
					t.Fatalf("%s is gone: %v", f, err)
				}
				os.Remove(filepath.Join(dir, f))
			}
			if err := Remove(ctx, r, dir, branch, nil); err != nil {
				t.Errorf("without work: %v", err)
			}
		})
	}
}

// The look of Workmate is the only one before a copy goes, so what git itself kept
// back stays too, and nothing that the folder names is started.
func TestRemoveGoesByTheLookAlone(t *testing.T) {
	const branch = "workmate/x"
	own(t, "")
	leavesNothing(t)
	shop := func(t *testing.T, command string) string {
		return filtered(t, "shop", "mine", func(dir string) { in(t, dir, "config", "filter.mine.clean", command+"; tr a-z A-Z") })
	}
	first := nested(t)
	withSub := func(t *testing.T, _ string) string {
		dir := filepath.Join(t.TempDir(), "shop")
		if err := os.CopyFS(dir, os.DirFS(first)); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	for name, x := range map[string]struct {
		folder func(t *testing.T, command string) string
		do     func(t *testing.T, r, dir string)
		goes   bool
		work   bool // it says that there is work
	}{
		"nothing done":                {shop, func(t *testing.T, r, dir string) {}, true, false},
		"a file that git cannot read": {shop, func(t *testing.T, r, dir string) { put(t, dir, map[string]string{"one.bin": "the first file"}) }, false, true},
		"locked":                      {shop, func(t *testing.T, r, dir string) { in(t, r, "worktree", "lock", dir) }, false, false},
		"a submodule": {withSub, func(t *testing.T, r, dir string) {
			in(t, dir, "submodule", "update", "-q", "--init", "--recursive")
		}, false, false},
		"work in an ignored one": {withSub, func(t *testing.T, r, dir string) {
			in(t, dir, "submodule", "update", "-q", "--init", "--recursive")
			in(t, r, "config", "submodule.lib/sub.ignore", "all")
			in(t, r, "config", "diff.ignoreSubmodules", "all")
			put(t, dir, map[string]string{"lib/sub/deep/new": "n"})
		}, false, true},
		"one that was emptied": {withSub, func(t *testing.T, r, dir string) {
			in(t, dir, "submodule", "update", "-q", "--init")
			in(t, dir, "submodule", "deinit", "-q", "-f", "--all")
		}, false, false},
		"one never filled": {withSub, func(t *testing.T, r, dir string) {}, true, false},
		"work in one never filled": {withSub, func(t *testing.T, r, dir string) {
			in(t, r, "config", "submodule.lib/sub.ignore", "all")
			put(t, dir, map[string]string{"lib/sub/deep/new": "n"})
		}, false, true},
		"an empty folder in one never filled": {withSub, func(t *testing.T, r, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, "lib", "sub", "deep"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, true, false},
		"no index": {shop, func(t *testing.T, r, dir string) {
			write(t, in(t, dir, "rev-parse", "--path-format=absolute", "--git-path", "index"), "broken")
		}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			command, ran := leaves(t)
			ctx, r := t.Context(), x.folder(t, command)
			dir := filepath.Join(r, Dir, "x")
			if _, err := Worktree(ctx, r, dir, branch, nil); err != nil {
				t.Fatal(err)
			}
			x.do(t, r, dir)
			ran()
			err := Remove(ctx, r, dir, branch, nil)
			if x.goes != (err == nil) || x.work != (err == ErrWork) {
				t.Error(err)
			}
			_, gone := os.Stat(filepath.Join(dir, ".git"))
			if known, _ := has(ctx, r, "refs/heads/"+branch); x.goes == (gone == nil) || known == x.goes {
				t.Errorf("copy: %v, branch there: %v", gone, known)
			}
			if ran() {
				t.Error("it started a program that the folder names")
			}
		})
	}
}

// Commits come out of a sandbox in a bundle. Only what is in there moves the
// branch, whatever the settings of the folder say.
func TestTakeGoesByNothingInTheFolder(t *testing.T) {
	const branch = "workmate/x"
	own(t, "")
	leavesNothing(t)
	ctx, r, box := t.Context(), repo(t), filepath.Join(t.TempDir(), "box")
	in(t, r, "clone", "-q", fileURL(r), box)
	was := in(t, box, "rev-parse", "HEAD")
	commits(t, box, 2)
	now, dir := in(t, box, "rev-parse", "HEAD"), t.TempDir()
	bundle := func(name string, args ...string) string {
		p := filepath.Join(dir, name)
		in(t, box, append([]string{"bundle", "create", "-q", p}, args...)...)
		return p
	}
	whole, rest := bundle("whole", "HEAD"), bundle("rest", "HEAD", "^"+was)
	at := func() string { c, _ := run(ctx, r, "rev-parse", "--quiet", "--verify", "refs/heads/"+branch); return c }

	in(t, box, "checkout", "-q", "--orphan", "else")
	in(t, box, "commit", "-q", "--allow-empty", "-m", "another history")
	other := bundle("other", "HEAD")
	command, ran := leaves(t)
	in(t, r, "config", "url."+filepath.ToSlash(other)+".insteadOf", filepath.ToSlash(whole))
	in(t, r, "config", "--add", "url."+filepath.ToSlash(other)+".insteadOf", whole)
	in(t, r, "config", "core.alternateRefsCommand", command+"; true")
	in(t, r, "config", "hook.proof.command", command)
	in(t, r, "config", "hook.proof.event", "reference-transaction")
	write(t, filepath.Join(r, ".git", "objects", "info", "alternates"), filepath.ToSlash(filepath.Join(repo(t), ".git", "objects"))+"\n")
	take := func(dir, file string) error {
		t.Helper()
		ran() // git itself did, for what the test did before
		err := Take(ctx, dir, file, branch)
		if ran() {
			t.Error("it started a program that the folder names")
		}
		return err
	}

	before := everything(t, r)
	if err := take(r, whole); err != nil || at() != now {
		t.Errorf("a whole one: %s %v, want %s", at(), err, now)
	}
	for p, x := range everything(t, r) {
		if was, ok := before[p]; !strings.HasPrefix(p, filepath.Join(r, ".git")+string(filepath.Separator)) && (!ok || was != x) {
			t.Errorf("it changed %s", p)
		}
	}
	in(t, r, "update-ref", "refs/heads/"+branch, was)
	if err := take(r, rest); err != nil || at() != now {
		t.Errorf("one that goes on from what is here: %s %v, want %s", at(), err, now)
	}
	if err := take(r, other); err != nil || at() == now {
		t.Errorf("another history has to take its place: %s %v", at(), err)
	}
	in(t, r, "update-ref", "refs/heads/"+branch, was)

	// The folder can be at a commit on no branch, and work goes on from there.
	in(t, r, "checkout", "-q", "--detach")
	in(t, r, "commit", "-q", "--allow-empty", "-m", "on no branch")
	loose := in(t, r, "rev-parse", "HEAD")
	in(t, box, "fetch", "-q", fileURL(r), "HEAD")
	in(t, box, "checkout", "-q", "--detach", "FETCH_HEAD")
	commits(t, box, 1)
	if err := take(r, bundle("loose", "HEAD", "^"+loose)); err != nil || at() != in(t, box, "rev-parse", "HEAD") {
		t.Errorf("one that goes on from a commit on no branch: %s %v", at(), err)
	}
	in(t, r, "update-ref", "refs/heads/"+branch, was)

	commits(t, box, 1)
	b, _ := os.ReadFile(bundle("next", "HEAD"))
	b[len(b)-30] ^= 0xff
	broken := filepath.Join(dir, "broken")
	write(t, broken, string(b))
	for name, x := range map[string]struct{ dir, file string }{"broken": {r, broken}, "not there": {r, filepath.Join(dir, "gone")}, "what it goes on from is not here": {repo(t), rest}} {
		if name == "what it goes on from is not here" {
			in(t, x.dir, "commit", "-q", "--amend", "-m", "another first one")
			in(t, x.dir, "reflog", "expire", "--expire=now", "--all")
			in(t, x.dir, "gc", "-q", "--prune=now")
		}
		if err := take(x.dir, x.file); err == nil {
			t.Errorf("%s: it took it", name)
		}
	}
	if at() != was {
		t.Errorf("the branch moved to %s", at())
	}

	// A branch on which somebody works does not move, also while that is halfway.
	copied := filepath.Join(r, Dir, "x")
	if _, err := Worktree(ctx, r, copied, branch, nil); err != nil {
		t.Fatal(err)
	}
	if err := take(r, whole); err == nil || at() != was {
		t.Errorf("in use: %s %v", at(), err)
	}
	in(t, copied, "commit", "-q", "--allow-empty", "-m", "more")
	last := at()
	in(t, copied, "-c", "sequence.editor=echo break >", "rebase", "-q", "-i", "--keep-empty", "HEAD~1")
	if err := take(r, whole); err == nil || at() != last {
		t.Errorf("halfway a rebase: %s %v", at(), err)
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
				if _, err := Worktree(t.Context(), dir, filepath.Join(dir, Dir, name), "workmate/"+name, nil); err != nil {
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
