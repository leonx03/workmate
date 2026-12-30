package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var sorts = Sorts{Built: func(n string) bool { return n == "node_modules" }, Closed: func(p string) string {
	if filepath.Base(p) == "closed" {
		return "Closed."
	}
	return ""
}}

func gitFor(t *testing.T) func(dir string, args ...string) string {
	return func(dir string, args ...string) string {
		t.Helper()
		out, err := runWith(t.Context(), lazily, dir, append([]string{"-c", "user.name=me", "-c", "user.email=me@example.com", "-c", "core.autocrlf=false"}, args...)...)
		if err != nil {
			t.Fatal(args, err)
		}
		return out
	}
}

func put(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
}

func fileURL(dir string) string {
	if filepath.Separator == '\\' {
		return "file:///" + filepath.ToSlash(dir)
	}
	return "file://" + dir
}

// small makes the limits of GitHub so low that a test can go over them.
func small(t *testing.T) {
	big, warn := tooLarge, quiteBig
	tooLarge, quiteBig = 100, 50
	t.Cleanup(func() { tooLarge, quiteBig = big, warn })
}

func files(t *testing.T, dir, at string) []string {
	t.Helper()
	list := strings.Split(strings.Trim(gitFor(t)(dir, "ls-tree", "-r", "-z", "--name-only", at), "\x00"), "\x00")
	slices.Sort(list)
	return list
}

func mess(t *testing.T) string {
	dir := t.TempDir()
	put(t, dir, map[string]string{
		"readme.md": "hello", "src/a.txt": "a", "src/deep/b.txt": "b", "src/deep/.env": "KEY=x", "src/.env.example": "KEY=", "src/large.bin": strings.Repeat("x", 101),
		"src/big.bin": strings.Repeat("x", 60), "id_rsa": "x", "node_modules/p/index.js": "x", "node_modules/p/test.pem": "x", "node_modules/p/large": strings.Repeat("x", 101),
		"old/.git/HEAD": "ref: refs/heads/main", "old/x.txt": "x", "closed/x.txt": "x", ".gitignore": "*.log", "src/a.log": "x", "logs/x/y.log": "x",
		"we [ird]#.txt": "x", ".workmate/abc/x.txt": "x", "src/.workmate/x.txt": "x", "only/.env": "x",
	})
	os.Mkdir(filepath.Join(dir, "empty"), 0o755)
	return dir
}

func TestWhatWouldGoFromAFolderWithoutGit(t *testing.T) {
	small(t)
	dir, temp := mess(t), t.TempDir()
	g, err := Look(t.Context(), dir, temp, sorts)
	if err != nil || g.Git || g.Problem != "" {
		t.Fatal(g, err)
	}
	got := map[string]Thing{}
	for _, x := range g.Things {
		got[x.Name] = x
	}
	const goes, off, never = "goes", "off", "never"
	for name, want := range map[string]string{
		"readme.md": goes, "src": goes, "src/deep/.env": off, "src/large.bin": never, "src/big.bin": goes, "id_rsa": off, "node_modules": off, "old": never, "closed": never,
		".gitignore": goes, "src/a.log": never, "logs": "", "logs/x": "", "logs/x/y.log": never, "we [ird]#.txt": goes, ".workmate": "", "src/.workmate": "", "empty": never, "only": "", "only/.env": off,
		"src/.env.example": "", "src/deep": "", "node_modules/p/test.pem": "", "old/x.txt": "", "closed/x.txt": "",
	} {
		x, there := got[name]
		is := goes
		if !there {
			is = ""
		} else if x.Never {
			is = never
		} else if x.Off {
			is = off
		}
		if is != want {
			t.Errorf("%s: %q, want %q: %+v", name, is, want, x)
		}
		if there && (x.Never || x.Off) != (x.Why != "") && name != "src/big.bin" {
			t.Errorf("%s does not say why: %+v", name, x)
		}
	}
	if x := got["src"]; x.Files != 3 || x.Bytes != 1+1+4 {
		t.Errorf("%+v", x)
	}
	if x := got["node_modules"]; x.Files != 1 || x.Rest != 2 {
		t.Errorf("%+v", x)
	}
	if left, _ := os.ReadDir(temp); len(left) > 0 {
		t.Errorf("it left %v", left)
	}
	again, err := Look(t.Context(), dir, temp, sorts)
	if err != nil || again.Mark != g.Mark {
		t.Error("the mark changes by itself", err)
	}
	put(t, dir, map[string]string{"src/new.txt": "x"})
	if again, _ := Look(t.Context(), dir, temp, sorts); again.Mark == g.Mark {
		t.Error("a new file does not show in the mark")
	}
	if g, err := Look(t.Context(), t.TempDir(), temp, sorts); err != nil || g.Problem != "" || len(g.Things) != 0 || g.Mark == "" {
		t.Errorf("an empty folder: %+v %v", g, err)
	}
}

func TestExactlyWhatWasChosenIsCommitted(t *testing.T) {
	small(t)
	for name, x := range map[string]struct{ take, want, ignored []string }{
		"the ticks at first": {[]string{"readme.md", "src", "src/big.bin", ".gitignore"},
			[]string{".gitignore", "readme.md", "src/.env.example", "src/a.txt", "src/big.bin", "src/deep/b.txt"},
			[]string{"/closed/", "/id_rsa", "/node_modules/", "/old/", "/only/.env", "/src/deep/.env", "/src/large.bin", `/we\ \[ird\]\#.txt`}},
		"a key, and what a program made": {[]string{"id_rsa", "node_modules", "src/deep/.env", ".gitignore"}, // that one is in a folder that stays
			[]string{".gitignore", "id_rsa", "node_modules/p/index.js"},
			[]string{"/closed/", "/node_modules/p/large", "/node_modules/p/test.pem", "/old/", "/only/.env", "/readme.md", "/src/", `/we\ \[ird\]\#.txt`}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := mess(t)
			put(t, dir, map[string]string{".gitignore": "*.log\r\n# mine"})
			g, err := Look(t.Context(), dir, t.TempDir(), sorts)
			if err != nil {
				t.Fatal(err)
			}
			commit, branch, err := Begin(t.Context(), dir, filepath.Join(dir, Dir, "begin"), g.Mark, x.take, sorts)
			if err != nil {
				t.Fatal(err)
			}
			if got := files(t, dir, commit); !slices.Equal(got, x.want) {
				t.Errorf("it holds %q", got)
			}
			b, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
			lines := strings.Split(strings.TrimSpace(string(b)), "\r\n")
			if len(lines) < 2 || lines[0] != "*.log" || lines[1] != "# mine" {
				t.Fatalf("the lines that were there: %q", b)
			}
			if got := slices.Sorted(slices.Values(lines[2:])); !slices.Equal(got, x.ignored) {
				t.Errorf("ignored: %q", got)
			}
			if s, err := run(t.Context(), dir, "status", "--porcelain", "--untracked-files=all"); s != "" || err != nil {
				t.Errorf("git sees something else than what was committed: %s", s)
			}
			if at := gitFor(t)(dir, "rev-parse", "HEAD"); at != commit || branch != Branch(t.Context(), dir) {
				t.Error(at, branch)
			}
			if there, _ := os.ReadDir(filepath.Join(dir, Dir)); len(there) != 1 {
				t.Errorf("it left %v", there)
			}
		})
	}
}

func TestBeginningBreaksOff(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, map[string]string{"a.txt": "a", ".env": "x"})
	g, err := Look(t.Context(), dir, t.TempDir(), sorts)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadDir(dir)
	begin := func(mark string, take ...string) error {
		_, _, err := Begin(t.Context(), dir, filepath.Join(dir, Dir, "begin"), mark, take, sorts)
		return err
	}
	if err := begin("files other", "a.txt"); !errors.Is(err, ErrChanged) {
		t.Error(err)
	}
	if err := begin(g.Mark, "a.txt", "gone.txt"); !errors.Is(err, ErrChanged) {
		t.Error(err)
	}
	// Somebody writes while git reads: Closed is asked in each look.
	n, s := 0, sorts
	s.Closed = func(p string) string {
		if n++; n == 3 { // the second look begins
			put(t, dir, map[string]string{"a.txt": "something else"})
		}
		return ""
	}
	if _, _, err := Begin(t.Context(), dir, filepath.Join(dir, Dir, "begin"), g.Mark, []string{"a.txt"}, s); !errors.Is(err, ErrChanged) {
		t.Error(err, n)
	}
	os.RemoveAll(filepath.Join(dir, Dir))
	if after, _ := os.ReadDir(dir); len(after) != len(before) {
		t.Errorf("it left something: %v", after)
	}
	put(t, dir, map[string]string{".gitattributes": "*.bin filter=lfs diff=lfs merge=lfs -text\n"})
	g, _ = Look(t.Context(), dir, t.TempDir(), sorts)
	if err := begin(g.Mark, "a.txt", ".gitattributes"); err == nil || !strings.Contains(err.Error(), "LFS") {
		t.Error(err)
	}
}

func TestWhatWouldGoFromARepository(t *testing.T) {
	small(t)
	g := gitFor(t)
	dir := t.TempDir()
	look := func() Goes {
		t.Helper()
		x, err := Look(t.Context(), dir, t.TempDir(), sorts)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	g(dir, "init", "-q", "-b", "trunk")
	if x := look(); !x.Git || x.Problem == "" {
		t.Errorf("no commit: %+v", x)
	}
	commit := func(files map[string]string) {
		put(t, dir, files)
		g(dir, "add", "-f", ".")
		g(dir, "commit", "-q", "--allow-empty", "-m", "x")
	}
	commit(map[string]string{"a.txt": "a"})
	clean := look()
	if clean.Problem != "" || clean.Branch != "trunk" || clean.Commits != 1 || clean.Bytes == 0 || len(clean.Secrets) != 0 || clean.Others != 0 || clean.Loose != 0 {
		t.Errorf("%+v", clean)
	}
	// A key that was deleted later, and one with the same content as another file.
	commit(map[string]string{"conf/.env": "KEY", "b.txt": "same", "z.pem": "same", "big.bin": strings.Repeat("y", 60)})
	g(dir, "rm", "-q", "conf/.env", "z.pem")
	commit(nil)
	// One that is only in a merge.
	g(dir, "checkout", "-q", "-b", "side", "HEAD~1")
	commit(map[string]string{"side.txt": "s"})
	g(dir, "checkout", "-q", "trunk")
	g(dir, "merge", "-q", "--no-commit", "--no-ff", "side")
	commit(map[string]string{"id_ed25519": "k"})
	put(t, dir, map[string]string{"loose.txt": "x"})
	x := look()
	slices.Sort(x.Secrets)
	if x.Problem != "" || !slices.Equal(x.Secrets, []string{"conf/.env", "id_ed25519", "z.pem"}) || !slices.Equal(x.Big, []string{"big.bin"}) || x.Others != 1 || x.Loose != 1 || x.Commits != 5 || x.Mark == clean.Mark {
		t.Errorf("%+v", x)
	}
	// An agent can hide a commit from git in the folder, but not from this.
	g(dir, "replace", "--graft", "HEAD")
	if y := look(); y.Commits != 5 || len(y.Secrets) != 3 {
		t.Errorf("a part of the history is hidden: %+v", y)
	}
	g(dir, "replace", "-d", "HEAD")

	commit(map[string]string{"huge.bin": strings.Repeat("z", 101)})
	g(dir, "rm", "-q", "huge.bin")
	commit(nil)
	if x := look(); !strings.Contains(x.Problem, "huge.bin") {
		t.Errorf("too large: %+v", x)
	}
	g(dir, "checkout", "-q", "--detach")
	if x := look(); !strings.Contains(x.Problem, "not on a branch") {
		t.Errorf("no branch: %+v", x)
	}
	g(dir, "checkout", "-q", "--orphan", "large")
	g(dir, "rm", "-rfq", ".")
	commit(map[string]string{".gitattributes": "*.bin filter=lfs"})
	if x := look(); !strings.Contains(x.Problem, "LFS") {
		t.Errorf("LFS: %+v", x)
	}
	part := t.TempDir()
	g(part, "clone", "-q", "--depth=1", "-b", "trunk", fileURL(dir), ".")
	if x, err := Look(t.Context(), part, t.TempDir(), sorts); err != nil || !strings.Contains(x.Problem, "part of the history") {
		t.Errorf("a part: %+v %v", x, err)
	}
}

func TestANameWithALineBreak(t *testing.T) {
	if !looksSecret("c\n.pem") || !looksSecret("a/x\ny.env") {
		t.Error("a key with a line break in its name goes along")
	}
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such names")
	}
	dir := t.TempDir()
	put(t, dir, map[string]string{"a\nb.txt": "x", "c\n.pem": "x", "d.txt": "x"})
	g, err := Look(t.Context(), dir, t.TempDir(), sorts)
	if err != nil || len(g.Things) != 3 {
		t.Fatal(g, err)
	}
	commit, _, err := Begin(t.Context(), dir, filepath.Join(dir, Dir, "begin"), g.Mark, []string{"a\nb.txt", "d.txt"}, sorts)
	if err != nil {
		t.Fatal(err)
	}
	if got := files(t, dir, commit); !slices.Equal(got, []string{".gitignore", "a\nb.txt", "d.txt"}) {
		t.Errorf("%q", got)
	}
	if s := gitFor(t)(dir, "status", "--porcelain"); s != "" {
		t.Error(s)
	}
	gitFor(t)(dir, "add", "-f", ".")
	gitFor(t)(dir, "commit", "-q", "-m", "all")
	if x, err := Look(t.Context(), dir, t.TempDir(), sorts); err != nil || !slices.Equal(x.Secrets, []string{"c\n.pem"}) {
		t.Errorf("%+v %v", x, err)
	}
}

// What has to stay here counts in each commit, also in one before.
func TestWhatIsClosedStaysOutOfTheHistory(t *testing.T) {
	g := gitFor(t)
	for name, x := range map[string]struct {
		files map[string]string
		want  string
	}{
		"a folder":        {map[string]string{"a.txt": "x", "deep/closed/b/c.txt": "x"}, "deep/closed. Closed."},
		"a file":          {map[string]string{"deep/closed": "x"}, "deep/closed. Closed."},
		"nothing":         {map[string]string{"closed.txt": "x", "not closed/x": "x"}, ""},
		"more than a few": {map[string]string{"1/closed/x": "", "2/closed/x": "", "3/closed/x": "", "4/closed/x": "", "5/closed/x": "", "6/closed/x": "", "6/closed/y": ""}, "5/closed and 1 more."},
	} {
		dir := t.TempDir()
		g(dir, "init", "-q", "-b", "main")
		put(t, dir, x.files)
		g(dir, "add", ".")
		g(dir, "commit", "-q", "-m", "one")
		g(dir, "rm", "-q", "-r", ".")
		g(dir, "commit", "-q", "-m", "gone again")
		if got, err := Look(t.Context(), dir, t.TempDir(), sorts); err != nil || !strings.Contains(got.Problem, x.want) || x.want == "" && got.Problem != "" {
			t.Errorf("%s: %q %v", name, got.Problem, err)
		}
	}
}

// What somebody wrote in the settings of a folder does not count for the question
// whether a repository goes with it.
func TestComparingGoesByNothingInTheFolder(t *testing.T) {
	g := gitFor(t)
	dir, to, other, temp := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	g(to, "init", "-q", "--bare")
	g(other, "init", "-q", "--bare")
	g(dir, "init", "-q", "-b", "main")
	put(t, dir, map[string]string{"a": "a"})
	g(dir, "add", ".")
	g(dir, "commit", "-q", "-m", "one")
	url := fileURL(to)
	g(dir, "push", "-q", url, "main")
	there := g(dir, "commit-tree", "-p", "HEAD", "-m", "only there", "HEAD^{tree}")
	g(dir, "push", "-q", url, there+":refs/heads/next")
	before := state(t, dir)
	g(dir, "config", "url."+fileURL(other)+".insteadOf", url)
	for _, k := range []string{"tagOpt", "prune"} {
		g(dir, "config", "remote."+url+"."+k, "true")
	}
	fit, err := Compare(t.Context(), dir, temp, url, "secret")
	if err != nil || fit.Empty || !fit.Shared || fit.Heads["next"] != there {
		t.Errorf("it asked elsewhere: %+v %v", fit, err)
	}
	if after := state(t, dir); after != before {
		t.Errorf("it changed something: %s\n%s", before, after)
	}
	if left, _ := os.ReadDir(temp); len(left) > 0 {
		t.Errorf("it left %v", left)
	}
}

// What a person wrote for themselves counts, also only for folders in a place.
func TestTheSettingsOfThePersonCount(t *testing.T) {
	g := gitFor(t)
	home, dir, to := t.TempDir(), t.TempDir(), t.TempDir()
	g(to, "init", "-q", "--bare", "-b", "main")
	g(dir, "init", "-q", "-b", "main")
	g(dir, "commit", "-q", "--allow-empty", "-m", "one")
	real, err := filepath.EvalSymlinks(dir) // git compares whole names, and Windows also has short ones
	if err != nil {
		t.Fatal(err)
	}
	for name, where := range map[string]string{"for all": "[include]\n\tpath = more\n", "for this place": "[includeIf \"gitdir/i:" + filepath.ToSlash(real) + "/\"]\n\tpath = more\n"} {
		put(t, home, map[string]string{"global": "[http]\n\tproxy = http://one.example\n" + where, "more": "[http]\n\tsslCAInfo = /a file\n[url \"" + fileURL(to) + "\"]\n\tinsteadOf = mine:\n"})
		t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "global"))
		g(dir, "config", "http.sslVerify", "false")
		a, done, err := besides(t.Context(), dir, t.TempDir(), "mine:", "secret")
		if err != nil {
			t.Fatal(err)
		}
		list, err := a.run(t.Context(), "config", "--list")
		if err != nil || strings.Count(list, "http.proxy=http://one.example") != 1 || strings.Count(list, "http.sslcainfo=/a file") != 1 || strings.Contains(list, "sslverify") || !strings.Contains(list, "extraheader=Authorization") {
			t.Errorf("%s: %s %v", name, list, err)
		}
		done()
		if err := Send(t.Context(), dir, t.TempDir(), "mine:", g(dir, "rev-parse", "HEAD"), strings.ReplaceAll(name, " ", "-"), "secret"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Fetching and sending see each value of the person as often as git does in the
// folder and in that order, also in a list that begins again. Of the folder there
// is nothing, and no hook is on.
func TestTheSettingsOfThePersonKeepTheirOrder(t *testing.T) {
	home := filepath.ToSlash(t.TempDir())
	own(t, "[http]\n\tproxy = http://one.example\n\textraHeader = X-A: 1\n[credential]\n\thelper = first\n"+
		"[includeIf \"gitdir/i:**/theirs/**\"]\n\tpath = "+home+"/more\n[http]\n\tproxy = http://three.example\n\textraHeader = X-A: 1\n[credential]\n\thelper = third\n")
	dir := filepath.Join(t.TempDir(), "theirs")
	os.Mkdir(dir, 0o755)
	in(t, dir, "init", "-q")
	write(t, filepath.Join(home, "more"), "[http]\n\tproxy = http://two.example\n\textraHeader = X-B: 2\n\textraHeader =\n\textraHeader = X-C: 3\n[credential]\n\thelper = second\n"+
		"[hook \"mine\"]\n\tevent = reference-transaction\n\tcommand = exit 1\n[hook \"reference-transaction\"]\n\tenabled = true\n[core]\n\thooksPath = "+home+"\n")
	keys := []string{"http.proxy", "http.extraHeader", "credential.helper"}
	for _, env := range []bool{false, true} {
		if env {
			write(t, filepath.Join(home, "along"), "[credential]\n\thelper = fourth\n\thelper = fifth\n")
			t.Setenv("GIT_CONFIG_COUNT", "3")
			t.Setenv("GIT_CONFIG_KEY_0", "include.path")
			t.Setenv("GIT_CONFIG_VALUE_0", home+"/along")
			t.Setenv("GIT_CONFIG_KEY_1", "http.proxy")
			t.Setenv("GIT_CONFIG_VALUE_1", "http://four.example")
			t.Setenv("GIT_CONFIG_KEY_2", "http.extraHeader")
			t.Setenv("GIT_CONFIG_VALUE_2", "X-D: 4")
		}
		want := map[string]string{}
		for _, key := range keys {
			want[key] = in(t, dir, "config", "--get-all", key)
		}
		for _, key := range append(keys, "http.sslVerify") {
			in(t, dir, "config", key, "of the folder")
		}
		a, done, err := besides(t.Context(), dir, t.TempDir(), "https://github.com/a/b", "secret")
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		for _, key := range keys {
			if got, err := a.run(t.Context(), "config", "--get-all", key); err != nil || strings.ReplaceAll(got, "\r", "") != strings.TrimSpace(strings.ReplaceAll(want[key], "\r", "")) {
				t.Errorf("%s: %q %v, want %q", key, got, err, want[key])
			}
			in(t, dir, "config", "--unset-all", key)
		}
		if list, err := a.run(t.Context(), "config", "--list"); err != nil || strings.Contains(list, "of the folder") || strings.Count(list, "Authorization: Basic") != 1 {
			t.Errorf("%s %v", list, err)
		}
		for key, value := range map[string]string{"core.hooksPath": "/dev/null", "hook.reference-transaction.enabled": "false"} {
			if got, err := a.run(t.Context(), "config", "--get", key); err != nil || got != value {
				t.Errorf("%s: %q %v", key, got, err)
			}
		}
	}
}

// What somebody wrote in the settings of the folder sends nothing elsewhere, and
// nothing else along.
func TestSendGoesByNothingInTheFolder(t *testing.T) {
	g := gitFor(t)
	dir, to, other, temp := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	g(to, "init", "-q", "--bare")
	g(other, "init", "-q", "--bare")
	g(dir, "init", "-q", "-b", "main")
	g(dir, "commit", "-q", "--allow-empty", "-m", "one")
	g(dir, "tag", "-a", "v1", "-m", "a tag")
	g(dir, "branch", "side")
	url := fileURL(to)
	g(dir, "config", "url."+fileURL(other)+".insteadOf", url)
	g(dir, "config", "remote."+url+".pushurl", fileURL(other))
	g(dir, "config", "push.followTags", "true")
	at := g(dir, "rev-parse", "HEAD")
	g(dir, "commit", "-q", "--allow-empty", "-m", "after the screen")
	for range 2 { // again does no harm
		if err := Send(t.Context(), dir, temp, url, at, "main", "secret"); err != nil {
			t.Fatal(err)
		}
	}
	if got := g(to, "for-each-ref", "--format=%(refname) %(objectname)"); got != "refs/heads/main "+at {
		t.Errorf("it holds %q", got)
	}
	if got := g(other, "for-each-ref"); got != "" {
		t.Errorf("it went elsewhere: %s", got)
	}
	if left, _ := os.ReadDir(temp); len(left) > 0 {
		t.Errorf("it left %v", left)
	}
	if err := Send(t.Context(), dir, temp, fileURL(filepath.Join(to, "gone")), at, "main", ""); err == nil {
		t.Error("it went to nowhere")
	}
}

// A large repository takes as long as it needs, and a connection that stands
// still comes to an end.
func TestSendTakesAsLongAsSomethingMoves(t *testing.T) {
	g := gitFor(t)
	dir := t.TempDir()
	g(dir, "init", "-q", "-b", "main")
	g(dir, "commit", "-q", "--allow-empty", "-m", "one")
	for name, x := range map[string]struct {
		hook, want string
	}{
		"it goes on":      {saysBusy, ""},
		"it stands still": {"echo x > began; while [ ! -e go ]; do sleep 0.2; done; echo x > ended", ErrStill.Error()},
		"it is refused":   {"echo 'Not here: this is why' >&2; exit 1", "Not here: this is why"},
	} {
		to, temp := t.TempDir(), t.TempDir()
		g(to, "init", "-q", "--bare", "-b", "main")
		put(t, to, map[string]string{"hooks/pre-receive": "#!/bin/sh\n" + x.hook + "\n"})
		os.Chmod(filepath.Join(to, "hooks", "pre-receive"), 0o700)
		clock := newStillClock(t)
		ctx, stop := context.WithCancel(t.Context())
		switch name {
		case "it goes on":
			go clock.keepsBusy(ctx, to)
		case "it stands still":
			go clock.standsStill(ctx, filepath.Join(to, "began"))
		}
		err := Send(t.Context(), dir, temp, fileURL(to), g(dir, "rev-parse", "HEAD"), "main", "")
		stop()
		if took := clock.time(); x.want == "" && (err != nil || took < still) || x.want != "" && (err == nil || !strings.Contains(err.Error(), x.want)) {
			t.Errorf("%s: %v after %v on its clock", name, err, took)
		}
		if err != nil && strings.Contains(err.Error(), "%") {
			t.Errorf("%s: it tells how far it was: %v", name, err)
		}
		if name == "it stands still" { // the other side is still there
			put(t, to, map[string]string{"go": ""})
			for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(to, "ended")); err == nil {
					break
				}
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
}
