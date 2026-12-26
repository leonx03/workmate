package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCloneAndFetch(t *testing.T) {
	ctx, top := t.Context(), t.TempDir()
	g := func(dir string, args ...string) string {
		t.Helper()
		out, err := run(ctx, dir, append([]string{"-c", "user.name=me", "-c", "user.email=me@example.com"}, args...)...)
		if err != nil {
			t.Fatal(args, err)
		}
		return out
	}
	from, to, temp := filepath.Join(top, "from"), filepath.Join(top, "to"), filepath.Join(top, "tmp", "half")
	os.Mkdir(from, 0o755)
	g(from, "init", "-q", "-b", "trunk")
	g(from, "commit", "-q", "--allow-empty", "-m", "one")
	url := "file://" + filepath.ToSlash(from)
	if filepath.Separator == '\\' {
		url = "file:///" + filepath.ToSlash(from)
	}

	os.MkdirAll(temp, 0o755) // of a clone that was cut off
	os.WriteFile(filepath.Join(temp, "old"), nil, 0o600)
	os.Mkdir(to, 0o755) // empty is fine
	if err := Clone(ctx, url, temp, to, "secret"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(to, ".git", "config")); strings.Contains(strings.ToLower(string(b)), "extraheader") {
		t.Errorf("the sign-in was kept: %s", b)
	}
	if err := Clone(ctx, url, temp, to, ""); err == nil {
		t.Error("it wrote over what was there")
	}

	// The default branch moves and gets another name. The files here stay.
	g(from, "commit", "-q", "--allow-empty", "-m", "two")
	g(from, "branch", "-m", "main")
	before := g(to, "rev-parse", "HEAD")
	if err := Fetch(ctx, to, url, ""); err != nil {
		t.Fatal(err)
	}
	at, err := Newest(ctx, to)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := g(to, "rev-parse", at), g(from, "rev-parse", "HEAD"); got != want || g(to, "rev-parse", "HEAD") != before {
		t.Errorf("newest is %s, want %s", got, want)
	}
	if !Inside(ctx, filepath.Join(to, ".git")) || Inside(ctx, top) {
		t.Error("where is git?")
	}
}

// state is what linking may not change: the files, the branches, the tags and
// where the person is.
func state(t *testing.T, dir string) string {
	t.Helper()
	g := gitFor(t)
	return g(dir, "status", "--porcelain", "--untracked-files=all") + "\n" + g(dir, "for-each-ref", "refs/heads", "refs/tags") + "\n" + g(dir, "rev-parse", "HEAD") + Branch(t.Context(), dir)
}

func TestHowARepositoryGoesWithAFolder(t *testing.T) {
	ctx, g := t.Context(), gitFor(t)
	bare := func() string { d := t.TempDir(); g(d, "init", "-q", "--bare", "-b", "main"); return d }
	begin := func(names ...string) string {
		d := t.TempDir()
		g(d, "init", "-q", "-b", "main")
		for _, n := range names {
			put(t, d, map[string]string{n: n})
			g(d, "add", ".")
			g(d, "commit", "-q", "-m", n)
		}
		return d
	}
	dir, same, other, empty, tags := begin("one", "two"), bare(), bare(), bare(), bare()
	g(dir, "push", "-q", same, "HEAD~1:refs/heads/main", "HEAD~1:refs/heads/a/b")
	g(begin("else"), "push", "-q", other, "HEAD:refs/heads/main")
	g(begin("tagged"), "push", "-q", tags, "HEAD:refs/tags/v1")
	put(t, dir, map[string]string{"one": "changed", "new": "x"})
	before := state(t, dir)
	for name, x := range map[string]struct {
		url           string
		empty, shared bool
	}{"shared": {same, false, true}, "other history": {other, false, false}, "empty": {empty, true, false}, "only a tag": {tags, false, false}} {
		fit, err := Compare(ctx, dir, t.TempDir(), fileURL(x.url), "")
		if err != nil || fit.Empty != x.empty || fit.Shared != x.shared {
			t.Errorf("%s: %+v %v", name, fit, err)
		}
	}
	if fit, err := Compare(ctx, begin(), t.TempDir(), fileURL(same), ""); err != nil || fit.Shared {
		t.Errorf("a folder without a commit: %+v %v", fit, err)
	}
	if _, err := Compare(ctx, dir, t.TempDir(), fileURL(filepath.Join(same, "gone")), ""); err == nil {
		t.Error("it compared with nothing")
	}
	if after := state(t, dir); after != before || g(dir, "remote") != "" {
		t.Errorf("comparing changed something: %s\n%s", before, after)
	}

	// Linked, and then to another one. What only the first one had stays.
	fit, _ := Compare(ctx, dir, t.TempDir(), fileURL(same), "")
	if err := Point(ctx, dir, "https://github.com/me/one.git", fit.Heads, fit.Head); err != nil {
		t.Fatal(err)
	}
	if repos, _, unsent := Linked(ctx, dir); len(repos) != 1 || repos[0] != "me/one" || unsent || fit.Head != "main" {
		t.Errorf("%q %v %q", repos, unsent, fit.Head)
	}
	if at, _ := Newest(ctx, dir); at != "refs/remotes/origin/HEAD" || g(dir, "rev-parse", at) != g(dir, "rev-parse", "HEAD~1") {
		t.Error("the default branch is not known")
	}
	only := g(dir, "commit-tree", "-m", "only there", "HEAD^{tree}")
	g(dir, "update-ref", "refs/remotes/origin/only", only)
	g(dir, "config", "remote.origin.pushurl", "https://github.com/me/one.git")
	if err := Point(ctx, dir, "https://github.com/me/two.git", map[string]string{"a": g(dir, "rev-parse", "HEAD")}, "gone"); err != nil {
		t.Fatal(err)
	}
	if repo, elsewhere := Origin(ctx, dir); repo != "me/two" || elsewhere || strings.Contains(g(dir, "remote", "-v"), "me/one") {
		t.Errorf("%s: %s", repo, g(dir, "remote", "-v"))
	}
	if got := g(dir, "for-each-ref", "--format=%(refname)", "refs/remotes"); got != "refs/remotes/origin/a" {
		t.Errorf("it still knows branches of the one before: %s", got)
	}
	if g(dir, "for-each-ref", "--format=%(refname)", "--contains", only) == "" {
		t.Error("a commit of the one before gets lost")
	}
	// Another repository can have the same address, after the first was deleted.
	again := g(dir, "commit-tree", "-m", "only in the one before", "HEAD^{tree}")
	g(dir, "update-ref", "refs/remotes/origin/again", again)
	if err := Point(ctx, dir, "https://github.com/me/two.git", nil, ""); err != nil {
		t.Fatal(err)
	}
	if g(dir, "for-each-ref", "refs/remotes") != "" || g(dir, "for-each-ref", "--format=%(refname)", "--contains", again) != wasRefs+again {
		t.Errorf("a commit of the one with the same address gets lost: %s", g(dir, "for-each-ref"))
	}
	if after := state(t, dir); after != before {
		t.Errorf("linking changed something: %s\n%s", before, after)
	}
	g(dir, "config", "--add", "remote.origin.pushurl", "https://git.example/me/one.git")
	if _, elsewhere := Origin(ctx, dir); !elsewhere {
		t.Error("it does not see that a push goes elsewhere")
	}
}
