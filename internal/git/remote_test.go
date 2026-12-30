package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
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
	if err := Fetch(ctx, to, top, url, ""); err != nil {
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

// TestCloneTakesAsLongAsSomethingMoves holds the other side up. A clone that ends
// leaves nothing of itself, and no program that goes on.
func TestCloneTakesAsLongAsSomethingMoves(t *testing.T) {
	g := gitFor(t)
	from := t.TempDir()
	g(from, "init", "-q", "-b", "main")
	put(t, from, map[string]string{"is.txt": "x"})
	g(from, "add", ".")
	g(from, "commit", "-q", "-m", "one")
	const waits = "echo x > began; while [ ! -e go ]; do sleep 0.2; done; echo x > ended"
	for name, x := range map[string]struct {
		hook string
		stop bool
		want error
	}{
		"it goes on":      {saysBusy, false, nil},
		"it stands still": {waits, false, ErrStill},
		"it is stopped":   {waits, true, context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			top, clock := t.TempDir(), newStillClock(t)
			temp, to := filepath.Join(top, "tmp", "half"), filepath.Join(top, "to")
			hook := func(text string) {
				put(t, top, map[string]string{"hook": "(cd '" + filepath.ToSlash(top) + "'; " + text + ")\nexec \"$@\"\n"})
			}
			hook(x.hook)
			t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(top, "global"))
			g(top, "config", "--file", "global", "uploadpack.packObjectsHook", "sh '"+filepath.ToSlash(filepath.Join(top, "hook"))+"'")
			is := func(name string) bool { _, err := os.Lstat(filepath.Join(top, name)); return err == nil }
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			if x.stop {
				go func() {
					for !is("began") && ctx.Err() == nil {
						time.Sleep(20 * time.Millisecond)
					}
					stop()
				}()
			}
			switch x.want {
			case nil:
				go clock.keepsBusy(ctx, top)
			case ErrStill:
				go clock.standsStill(ctx, filepath.Join(top, "began"))
			}
			err := Clone(ctx, fileURL(from), temp, to, "")
			if took := clock.time(); err != x.want || x.want == nil && took < still {
				t.Fatalf("%v after %v on its clock", err, took)
			}
			if is("tmp/half") {
				t.Error("half a clone stays")
			}
			if x.want == nil {
				return
			}
			if !is("began") || is("to") {
				t.Error("it did not begin, or it shows")
			}
			put(t, top, map[string]string{"go": ""}) // whoever still waits goes on now
			if time.Sleep(time.Second); is("ended") {
				t.Error("something of it goes on")
			}
			hook(":")
			if err := Clone(t.Context(), fileURL(from), temp, to, ""); err != nil || !is("to/is.txt") {
				t.Errorf("once more: %v", err)
			}
		})
	}
}

// TestCloneLeavesWhatCameMeanwhile puts something at the place while the other side
// is slow. All but an empty folder stays, and the half clone goes.
func TestCloneLeavesWhatCameMeanwhile(t *testing.T) {
	g := gitFor(t)
	from := t.TempDir()
	g(from, "init", "-q", "-b", "main")
	put(t, from, map[string]string{"is.txt": "x"})
	g(from, "add", ".")
	g(from, "commit", "-q", "-m", "one")
	for name, x := range map[string]struct {
		comes func(to, aside string) error
		taken bool
	}{
		"a file": {func(to, _ string) error { return os.WriteFile(to, []byte("mine"), 0o600) }, true},
		"a folder": {func(to, _ string) error {
			return errors.Join(os.Mkdir(to, 0o700), os.WriteFile(filepath.Join(to, "f"), []byte("mine"), 0o600))
		}, true},
		"a link to a file":   {func(to, aside string) error { return os.Symlink(filepath.Join(aside, "f"), to) }, true},
		"a link to a folder": {func(to, aside string) error { return os.Symlink(aside, to) }, true},
		"an empty folder":    {func(to, _ string) error { return os.Mkdir(to, 0o700) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			top, aside := t.TempDir(), t.TempDir()
			put(t, aside, map[string]string{"f": "mine"})
			temp, to := filepath.Join(top, "tmp", "half"), filepath.Join(top, "to")
			put(t, top, map[string]string{"hook": "(cd '" + filepath.ToSlash(top) + "'; echo x > began; while [ ! -e go ]; do sleep 0.1; done)\nexec \"$@\"\n"})
			g(top, "config", "--file", "global", "uploadpack.packObjectsHook", "sh '"+filepath.ToSlash(filepath.Join(top, "hook"))+"'")
			t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(top, "global"))
			got := make(chan error, 1)
			go func() { got <- Clone(t.Context(), fileURL(from), temp, to, "") }()
			for {
				if _, err := os.Lstat(filepath.Join(top, "began")); err == nil {
					break
				}
				select {
				case err := <-got:
					t.Fatal("the test proves nothing: it ended", err)
				case <-time.After(20 * time.Millisecond):
				}
			}
			come := x.comes(to, aside)
			put(t, top, map[string]string{"go": ""})
			err := <-got
			if come != nil {
				t.Skip("this computer does not let the test make it: ", come)
			}
			was, _ := os.Lstat(to)
			if x.taken != errors.Is(err, ErrTaken) || !x.taken && err != nil || was == nil {
				t.Fatalf("%v, and at the place is %v", err, was)
			}
			if _, err := os.Lstat(filepath.Join(to, ".git")); (err == nil) == x.taken {
				t.Error("the clone is there, or it is not")
			}
			if b, _ := os.ReadFile(filepath.Join(aside, "f")); string(b) != "mine" {
				t.Error("where the link leads changed")
			}
			if _, err := os.Lstat(temp); err == nil {
				t.Error("half a clone stays")
			}
		})
	}
}

// Between the last look and the move something can come as well.
func TestMovingWritesOverNothing(t *testing.T) {
	top := t.TempDir()
	put(t, top, map[string]string{"from/is.txt": "x", "to": "mine"})
	if err := move(filepath.Join(top, "from"), filepath.Join(top, "to")); err == nil {
		t.Error("it moved")
	}
	if b, err := os.ReadFile(filepath.Join(top, "to")); err != nil || string(b) != "mine" {
		t.Errorf("%q %v", b, err)
	}
	if err := move(filepath.Join(top, "from"), filepath.Join(top, "other")); err != nil {
		t.Error(err)
	}
}

func TestCloneOfANameThatCannotBe(t *testing.T) {
	bad := strings.Repeat("x", 300)
	if runtime.GOOS == "windows" {
		bad = "aux.txt"
	}
	g := gitFor(t)
	from, top := t.TempDir(), t.TempDir()
	g(from, "init", "-q", "-b", "main")
	put(t, from, map[string]string{"is.txt": "x"})
	id := g(from, "hash-object", "-w", "is.txt")
	var tree bytes.Buffer
	if err := feedWith(t.Context(), nil, from, strings.NewReader("100644 blob "+id+"\t"+bad+"\n100644 blob "+id+"\tis.txt\n"), &tree, "mktree"); err != nil {
		t.Fatal(err)
	}
	g(from, "update-ref", "refs/heads/main", g(from, "commit-tree", "-m", "one", strings.TrimSpace(tree.String())))
	err := Clone(t.Context(), fileURL(from), filepath.Join(top, "half"), filepath.Join(top, "to"), "")
	if b := (*BadName)(nil); !errors.As(err, &b) || b.Name != bad {
		t.Errorf("%v", err)
	}
	if left, _ := os.ReadDir(top); len(left) > 0 {
		t.Errorf("it left %v", left)
	}
}

func TestWhyThereIsNoClone(t *testing.T) {
	for text, want := range map[string]string{
		"fatal: write error: No space left on device\nfatal: fetch-pack: invalid index-pack output":                                                      ErrFull.Error(),
		"error: unable to create file a/b.txt: No space left on device\nerror: invalid path 'c'":                                                         ErrFull.Error(),
		"mkdir x: There is not enough space on the disk.":                                                                                                ErrFull.Error(),
		"fatal: unable to write file x: Disk quota exceeded":                                                                                             ErrFull.Error(),
		"error: invalid path 'docs/what?.md'\nerror: invalid path 'nul'\nfatal: unable to checkout working tree\nwarning: Clone succeeded, but checkout": "docs/what?.md",
		"error: unable to create file a: b/c d.txt: Invalid argument":                                                                                    "a: b/c d.txt",
		"error: unable to create file long: File name too long":                                                                                          "long",
		"fatal: cannot create directory at 'a/b': Filename too long":                                                                                     "a/b",
		"error: cannot stat 'longer': File name too long\nfatal: unable to checkout working tree":                                                        "longer",
		"error: unable to create file x: Permission denied":                                                                                              "",
		"remote: No space left on device\nremote: error: invalid path 'x'\nfatal: early EOF":                                                             "",
	} {
		err := &failure{text: text}
		if got := whyNot(err); want == "" && got != error(err) || want != "" && !strings.HasSuffix(got.Error(), want) {
			t.Errorf("%s: %v", text, got)
		}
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
	if repos, _, unsent, _ := Linked(ctx, dir); len(repos) != 1 || repos[0] != "me/one" || unsent || fit.Head != "main" {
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

// started gives a repository with two commits, and its address.
func started(t *testing.T) (dir, url string) {
	g := gitFor(t)
	dir = t.TempDir()
	g(dir, "init", "-q", "--bare", "-b", "main")
	from := t.TempDir()
	g(from, "init", "-q", "-b", "main")
	for _, n := range []string{"one", "two"} {
		put(t, from, map[string]string{"is.txt": n})
		g(from, "add", ".")
		g(from, "commit", "-q", "-m", n)
	}
	url = fileURL(dir)
	g(from, "push", "-q", url, "main", "main:gone", "main:side")
	g(dir, "repack", "-q", "-a", "-d", "-b") // so it sends nothing that a clone should have
	g(dir, "config", "uploadpack.allowFilter", "true")
	g(dir, "config", "uploadpack.allowAnySHA1InWant", "true")
	return dir, url
}

// Fetching and pushing go by the settings of the person. In the repository only
// the address counts, and each sort of clone works as before.
func TestFetchAndPushGoByNothingInTheFolder(t *testing.T) {
	ctx, g := t.Context(), gitFor(t)
	for name, how := range map[string][]string{"whole": nil, "a part of the history": {"--depth=1", "--no-single-branch"}, "without the files": {"--filter=blob:none"}} {
		to, url := started(t)
		dir, temp, other := filepath.Join(t.TempDir(), "clone"), t.TempDir(), t.TempDir()
		g(temp, append(append([]string{"clone", "-q"}, how...), url, dir)...)
		g(other, "init", "-q", "--bare")
		// Something new there: main goes back to what was in its first commit, a name is
		// now a folder, and one is gone.
		main := g(to, "commit-tree", "-p", "main", "-m", "three", "main~1^{tree}")
		g(to, "update-ref", "refs/heads/main", main)
		g(to, "update-ref", "-d", "refs/heads/side")
		g(to, "update-ref", "refs/heads/side/new", main)
		g(to, "update-ref", "-d", "refs/heads/gone")
		only := g(dir, "commit-tree", "-m", "only in side", "HEAD^{tree}")
		g(dir, "update-ref", "refs/remotes/origin/side", only)
		loose := func() (n int) { fmt.Sscan(g(dir, "count-objects"), &n); return n }
		g(dir, "config", "url."+fileURL(other)+".insteadOf", url)
		g(dir, "config", "push.followTags", "true")
		g(dir, "config", "fetch.prune", "true")
		g(dir, "tag", "-a", "v1", "-m", "a tag")
		before := loose()
		if err := Fetch(ctx, dir, temp, url, "secret"); err != nil {
			t.Fatal(name, err)
		}
		if got := g(dir, "for-each-ref", "--format=%(refname:strip=3) %(objectname)", "refs/remotes"); !strings.Contains(got, "main "+main) || !strings.Contains(got, "side/new "+main) || !strings.Contains(got, "gone ") || strings.Contains(got, "side "+only) {
			t.Errorf("%s: it knows %s", name, got)
		}
		if g(dir, "for-each-ref", "--contains", only) == "" {
			t.Errorf("%s: a commit gets lost", name)
		}
		if n := loose() - before; n != map[string]int{"a part of the history": 3}[name] && n != 1 { // with the files of that commit
			t.Errorf("%s: %d things came", name, n)
		}
		if at, _ := Newest(ctx, dir); g(dir, "rev-parse", at) != main {
			t.Errorf("%s: the default branch is %s", name, at)
		}
		if fit, err := Compare(ctx, dir, temp, url, ""); err != nil || !fit.Shared || fit.Head != "main" {
			t.Errorf("%s: %+v %v", name, fit, err)
		}
		if name != "without the files" {
			g(dir, "fsck", "--connectivity-only")
		}

		// A session works in a copy of its own.
		work := filepath.Join(t.TempDir(), "work")
		g(dir, "config", "--unset", "url."+fileURL(other)+".insteadOf")
		g(dir, "worktree", "add", "-q", "-b", "mine", work, main) // which can get files from there
		g(dir, "config", "url."+fileURL(other)+".insteadOf", url)
		put(t, work, map[string]string{"new": "x"})
		g(work, "add", ".")
		g(work, "commit", "-q", "-m", "mine")
		said, err := Push(ctx, work, "mine", "secret")
		if err != nil || !strings.Contains(said, "refs/heads/mine") {
			t.Fatal(name, said, err)
		}
		if got := g(to, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/mine", "refs/tags"); got != "refs/heads/mine "+g(work, "rev-parse", "HEAD") || g(other, "for-each-ref") != "" {
			t.Errorf("%s: it holds %q, and the other one %q", name, got, g(other, "for-each-ref"))
		}
		if g(dir, "rev-parse", "refs/remotes/origin/mine") != g(dir, "rev-parse", "mine") {
			t.Errorf("%s: it does not know what was pushed", name)
		}

		// Another history does not go over it.
		g(dir, "update-ref", "refs/heads/mine", only)
		if _, err := Push(ctx, dir, "mine", ""); err == nil {
			t.Errorf("%s: it went over what is there", name)
		}
	}
}

// Where a push goes is in the repository: more than one place, or one beside it.
func TestPushGoesToEachAddress(t *testing.T) {
	ctx, g, top := t.Context(), gitFor(t), t.TempDir()
	dir, one, two := filepath.Join(top, "dir"), filepath.Join(top, "one"), filepath.Join(top, "two")
	for _, d := range []string{dir, one, two} {
		os.Mkdir(d, 0o755)
	}
	g(one, "init", "-q", "--bare")
	g(two, "init", "-q", "--bare")
	g(dir, "init", "-q", "-b", "main")
	g(dir, "commit", "-q", "--allow-empty", "-m", "one")
	if _, err := Push(ctx, dir, "main", ""); err == nil {
		t.Error("there is no address")
	}
	g(dir, "remote", "add", "origin", "../one")
	if _, err := Push(ctx, dir, "main", ""); err != nil || g(one, "for-each-ref") == "" {
		t.Error(err)
	}
	g(dir, "branch", "next")
	for _, u := range []string{fileURL(one), two} {
		g(dir, "config", "--add", "remote.origin.pushurl", u)
	}
	if _, err := Push(ctx, dir, "next", ""); err != nil || !strings.Contains(g(one, "for-each-ref"), "next") || !strings.Contains(g(two, "for-each-ref"), "next") {
		t.Error(err)
	}
}
