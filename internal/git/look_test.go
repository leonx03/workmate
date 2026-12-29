package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// own gives a test settings of a person that are not those of who runs it.
func own(t *testing.T, more string) {
	t.Helper()
	home := t.TempDir()
	write(t, filepath.Join(home, "global"), "[user]\n\tname = me\n\temail = me@example.com\n[core]\n\tautocrlf = false\n\tlongpaths = true\n"+
		// Git would tidy up after a commit, while the test looks which files there are.
		"[maintenance]\n\tauto = false\n[gc]\n\tauto = 0\n[protocol \"file\"]\n\tallow = always\n"+more)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "global"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// plainly is what git itself says of a folder.
func plainly(t *testing.T, dir string) []string {
	t.Helper()
	c := exec.Command("git", "-C", dir, "status", "--porcelain", "-z", "--untracked-files=all", "--", ".")
	c.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	out, err := c.Output()
	if err != nil {
		t.Fatalf("git status in %s: %v", dir, err)
	}
	return linesOf(readStatus(string(out)))
}

func linesOf(list []change) []string {
	out := []string{}
	for _, c := range list {
		if c.from != "" {
			c.path = c.from + " -> " + c.path
		}
		out = append(out, c.what+" "+c.path)
	}
	slices.Sort(out)
	return out
}

// everything is each file under a folder with its content and time.
func everything(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		if !d.IsDir() {
			info, _ := os.Lstat(p)
			b, _ := os.ReadFile(p)
			out[p] = info.ModTime().String() + "\n" + string(b)
		}
		return nil
	})
	return out
}

// leavesNothing gives a test its own place for what is there for a moment, and
// sees at the end that it is empty.
func leavesNothing(t *testing.T) (temp string) {
	t.Helper()
	temp = t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, temp)
	}
	t.Cleanup(func() {
		if left, _ := os.ReadDir(temp); len(left) > 0 {
			t.Errorf("a look left %v", left)
		}
	})
	return temp
}

// sameAsGit looks in a folder, and compares with git itself. It gives the lines.
func sameAsGit(t *testing.T, dir string) []string {
	t.Helper()
	before := everything(t, dir)
	got, err := look(t.Context(), dir, false)
	if err != nil {
		t.Errorf("the look: %v", err)
	}
	after := everything(t, dir)
	for p := range after {
		if after[p] != before[p] {
			t.Errorf("the look wrote in %s", p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Errorf("%s is gone after the look", p)
		}
	}
	lines := linesOf(got.changes)
	if want := plainly(t, dir); !slices.Equal(lines, want) {
		t.Errorf("the look says %q, and git %q", lines, want)
	}
	return lines
}

var touches atomic.Int64

// touched gives files another time each time, so that git reads them again.
func touched(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		at := time.Now().Add(-time.Hour * time.Duration(touches.Add(1)))
		if err := os.Chtimes(filepath.Join(dir, n), at, at); err != nil {
			t.Fatal(err)
		}
	}
}

func TestALookSaysTheSameAsGit(t *testing.T) {
	own(t, "")
	leavesNothing(t)
	commit := func(t *testing.T, dir string) { in(t, dir, "add", "-A"); in(t, dir, "commit", "-q", "-m", "more") }
	many := func(t *testing.T, dir string) {
		put(t, dir, map[string]string{"deep/er/one": "1", "deep/two": "2", "side/three": "3", "side/more/four": "4", "gone": "a longer text that is the same\nin more than one line\n"})
		commit(t, dir)
	}
	change := func(t *testing.T, dir string) {
		put(t, dir, map[string]string{"deep/er/one": "changed", "deep/new": "n", "new": "n", "side/three": "staged"})
		in(t, dir, "add", "side/three")
	}
	for name, x := range map[string]struct {
		init []string
		make func(t *testing.T, dir string) (look string)
		want int
	}{
		"clean":   {nil, func(t *testing.T, dir string) string { many(t, dir); return dir }, 0},
		"changed": {nil, func(t *testing.T, dir string) string { many(t, dir); change(t, dir); return dir }, 4},
		"deeper": {nil, func(t *testing.T, dir string) string {
			many(t, dir)
			change(t, dir)
			return filepath.Join(dir, "deep")
		}, 2},
		"a worktree": {nil, func(t *testing.T, dir string) string {
			many(t, dir)
			to := filepath.Join(t.TempDir(), "copy")
			in(t, dir, "worktree", "add", "-q", to)
			change(t, to)
			return to
		}, 4},
		"no commit yet": {nil, func(t *testing.T, dir string) string {
			to := t.TempDir()
			in(t, to, "init", "-q")
			put(t, to, map[string]string{"a": "a", "b/c": "c"})
			in(t, to, "add", "a")
			return to
		}, 2},
		"a conflict": {nil, func(t *testing.T, dir string) string {
			in(t, dir, "checkout", "-q", "-b", "other")
			put(t, dir, map[string]string{"a.txt": "theirs"})
			commit(t, dir)
			in(t, dir, "checkout", "-q", "main")
			put(t, dir, map[string]string{"a.txt": "ours"})
			commit(t, dir)
			exec.Command("git", "-C", dir, "merge", "-q", "other").Run()
			return dir
		}, 1},
		"renamed": {nil, func(t *testing.T, dir string) string {
			many(t, dir)
			in(t, dir, "mv", "gone", "found")
			return dir
		}, 1},
		"renamed, and counted as two": {nil, func(t *testing.T, dir string) string {
			many(t, dir)
			in(t, dir, "config", "status.renames", "false")
			in(t, dir, "mv", "gone", "found")
			return dir
		}, 2},
		"names with other signs": {nil, func(t *testing.T, dir string) string {
			put(t, dir, map[string]string{"with a space": "x", "é, ü": "x", "a.txt": "changed"})
			return dir
		}, 3},
		"line ends": {nil, func(t *testing.T, dir string) string {
			in(t, dir, "config", "core.autocrlf", "true")
			put(t, dir, map[string]string{"lines": "one\r\ntwo\r\n"})
			commit(t, dir)
			touched(t, dir, "lines")
			return dir
		}, 0},
		"left out here": {nil, func(t *testing.T, dir string) string {
			put(t, dir, map[string]string{"notes": "x", "seen": "x", "listed": "x"})
			write(t, filepath.Join(dir, ".git", "info", "exclude"), "/notes\n")
			list := filepath.Join(t.TempDir(), "list")
			write(t, list, "listed\n")
			in(t, dir, "config", "core.excludesFile", filepath.ToSlash(list))
			return dir
		}, 1},
		"attributes here": {nil, func(t *testing.T, dir string) string {
			write(t, filepath.Join(dir, ".git", "info", "attributes"), "lines text eol=crlf\n")
			put(t, dir, map[string]string{"lines": "one\r\ntwo\r\n"})
			commit(t, dir)
			touched(t, dir, "lines")
			return dir
		}, 0},
		"a sparse index": {nil, func(t *testing.T, dir string) string {
			many(t, dir)
			in(t, dir, "sparse-checkout", "set", "--cone", "--sparse-index", "deep")
			put(t, dir, map[string]string{"deep/two": "changed", "deep/new": "n"})
			in(t, dir, "add", "deep")
			return dir
		}, 2},
		"sparse, with a whole index": {nil, func(t *testing.T, dir string) string {
			many(t, dir)
			in(t, dir, "sparse-checkout", "set", "--cone", "--no-sparse-index", "deep")
			put(t, dir, map[string]string{"deep/fresh/five": "5"})
			in(t, dir, "add", "deep")
			in(t, dir, "config", "index.sparse", "true")
			return dir
		}, 1},
		"a split index": {nil, func(t *testing.T, dir string) string {
			many(t, dir)
			in(t, dir, "update-index", "--split-index")
			change(t, dir)
			return dir
		}, 4},
		"reftable": {[]string{"--ref-format=reftable"}, func(t *testing.T, dir string) string { many(t, dir); change(t, dir); return dir }, 4},
		"SHA-256":  {[]string{"--object-format=sha256"}, func(t *testing.T, dir string) string { many(t, dir); change(t, dir); return dir }, 4},
		"a partial clone": {nil, func(t *testing.T, dir string) string {
			many(t, dir)
			in(t, dir, "config", "uploadpack.allowFilter", "true")
			to := filepath.Join(t.TempDir(), "clone")
			in(t, dir, "clone", "-q", "--filter=blob:none", fileURL(dir), to)
			change(t, to)
			return to
		}, 4},
		"a repository inside": {nil, func(t *testing.T, dir string) string {
			in(t, dir, "init", "-q", "inner")
			put(t, dir, map[string]string{"inner/x": "x"})
			in(t, filepath.Join(dir, "inner"), "add", ".")
			in(t, filepath.Join(dir, "inner"), "commit", "-q", "-m", "x")
			return dir
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			in(t, dir, append([]string{"init", "-q", "-b", "main"}, x.init...)...)
			write(t, filepath.Join(dir, "a.txt"), "first")
			in(t, dir, "add", ".")
			in(t, dir, "commit", "-q", "-m", "first")
			if got := sameAsGit(t, x.make(t, dir)); len(got) != x.want {
				t.Errorf("%q, want %d", got, x.want)
			}
		})
	}
}

// A file can be back that belongs to a part that is not here. Then git works out
// the commits of the folders in its memory, and marks what it finds of those as
// used. It adds nothing.
func TestALookAddsNothingToASparseRepository(t *testing.T) {
	own(t, "")
	leavesNothing(t)
	r := repo(t)
	put(t, r, map[string]string{"deep/one": "1", "side/two": "2", "side/more/three": "3"})
	in(t, r, "add", ".")
	in(t, r, "commit", "-q", "-m", "more")
	in(t, r, "sparse-checkout", "set", "--cone", "--sparse-index", "deep")
	put(t, r, map[string]string{"deep/one": "staged", "side/two": "back"})
	in(t, r, "add", "deep")
	contents := func() []string {
		out := []string{}
		for p, x := range everything(t, r) {
			_, text, _ := strings.Cut(x, "\n")
			out = append(out, p+"\n"+text)
		}
		slices.Sort(out)
		return out
	}
	before := contents()
	got, err := look(t.Context(), r, false)
	if err != nil || !slices.Equal(linesOf(got.changes), []string{" M side/two", "M  deep/one"}) {
		t.Errorf("%+v %v", got, err)
	}
	if !slices.Equal(before, contents()) {
		t.Error("the look changed something")
	}
	if want := plainly(t, r); !slices.Equal(linesOf(got.changes), want) {
		t.Errorf("git says %q", want)
	}
}

// A person can have settings in the environment too, and git puts those first.
func TestALookGoesByTheEnvironmentOfThePerson(t *testing.T) {
	own(t, "")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	r := repo(t)
	in(t, r, "config", "core.autocrlf", "false")
	write(t, filepath.Join(r, "lines"), "one\r\ntwo\r\n")
	in(t, r, "add", ".")
	in(t, r, "commit", "-q", "-m", "lines")
	touched(t, r, "lines")
	if got := sameAsGit(t, r); len(got) != 0 {
		t.Errorf("%q", got)
	}
}

// Also what a person wrote for one place counts, and it can name a filter.
func TestALookUsesTheFiltersOfThePerson(t *testing.T) {
	command, ran := leaves(t)
	more := filepath.Join(t.TempDir(), "more")
	write(t, more, "[filter \"mine\"]\n\tclean = \"tr a-z A-Z; "+command+"\"\n")
	own(t, "[includeIf \"gitdir/i:**/theirs/\"]\n\tpath = "+filepath.ToSlash(more)+"\n")
	r := filepath.Join(t.TempDir(), "theirs")
	os.Mkdir(r, 0o755)
	in(t, r, "init", "-q")
	put(t, r, map[string]string{".gitattributes": "*.txt filter=mine\n", "a.txt": "small"})
	in(t, r, "add", ".")
	in(t, r, "commit", "-q", "-m", "x")
	touched(t, r, "a.txt")
	ran()
	if got, err := look(t.Context(), r, false); err != nil || len(got.changes) != 0 || !ran() {
		t.Errorf("%+v %v", got, err)
	}
	// Another text for the same name in the folder does not count.
	other, wrong := leaves(t)
	in(t, r, "config", "filter.mine.clean", other+"; cat")
	in(t, r, "config", "filter.mine.process", other)
	if got, err := look(t.Context(), r, false); err != nil || len(got.changes) != 0 || !ran() || wrong() {
		t.Errorf("%+v %v", got, err)
	}
}

// orders are the ways in which a person can set one value more than once. A list
// of names hides draft.txt or note.tmp, and the last one that is set counts.
var orders = map[string]struct {
	system, global string // drafts, notes and here stand for a list, or an includeIf with one
	env            string
	folder         string
	shows          []string
}{
	"again after the include":       {global: "drafts here\nnotes", shows: []string{"draft.txt"}},
	"the include after it":          {global: "notes\ndrafts here", shows: []string{"note.tmp"}},
	"the include in between":        {global: "drafts\nnotes here\ndrafts", shows: []string{"note.tmp"}},
	"the same again":                {global: "drafts\nnotes here\ndrafts\nnotes", shows: []string{"draft.txt"}},
	"the include for all computers": {system: "drafts here", global: "notes", shows: []string{"draft.txt"}},
	"all computers, then an own":    {system: "drafts", global: "notes here", shows: []string{"draft.txt"}},
	"emptied after the include":     {global: "drafts here\nnone", shows: []string{"draft.txt", "note.tmp"}},
	"emptied by the include":        {global: "drafts\nnone here", shows: []string{"draft.txt", "note.tmp"}},
	"the environment last":          {global: "drafts here\ndrafts", env: "notes", shows: []string{"draft.txt"}},
	"the folder after the person":   {global: "drafts here\ndrafts", folder: "notes", shows: []string{"draft.txt"}},
	"only for the look itself":      {global: "notes\ndrafts aside", shows: []string{"draft.txt"}},
}

// ordered sets one of orders for a test, and makes a repository for which it counts.
func ordered(t *testing.T, name string) (dir string, shows []string) {
	t.Helper()
	x, lists := orders[name], filepath.ToSlash(t.TempDir())
	write(t, filepath.Join(lists, "drafts"), "draft*\n")
	write(t, filepath.Join(lists, "notes"), "*.tmp\n")
	list := func(name string) string {
		if name == "none" {
			return ""
		}
		return lists + "/" + name
	}
	text := func(lines string) (out string) {
		for l := range strings.Lines(lines) {
			name, where, included := strings.Cut(strings.TrimSpace(l), " ")
			set := "[core]\n\texcludesFile = " + list(name) + "\n"
			if included {
				write(t, filepath.Join(lists, "with-"+name), set)
				set = "[includeIf \"gitdir/i:" + map[string]string{"here": "**/theirs/**", "aside": "**/workmate-look-*"}[where] + "\"]\n\tpath = " + lists + "/with-" + name + "\n"
			}
			out += set
		}
		return out
	}
	own(t, text(x.global))
	if x.system != "" {
		write(t, filepath.Join(lists, "system"), text(x.system))
		t.Setenv("GIT_CONFIG_SYSTEM", lists+"/system")
		t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
	}
	if x.env != "" {
		t.Setenv("GIT_CONFIG_COUNT", "1")
		t.Setenv("GIT_CONFIG_KEY_0", "core.excludesFile")
		t.Setenv("GIT_CONFIG_VALUE_0", list(x.env))
	}
	dir = filepath.Join(t.TempDir(), "theirs")
	os.Mkdir(dir, 0o755)
	in(t, dir, "init", "-q")
	put(t, dir, map[string]string{"a.txt": "a"})
	in(t, dir, "add", ".")
	in(t, dir, "commit", "-q", "-m", "x")
	if x.folder != "" {
		in(t, dir, "config", "core.excludesFile", list(x.folder))
	}
	return dir, x.shows
}

// What a person sets counts in the order in which git reads it, also where a part
// of it is for one place.
func TestALookKeepsTheOrderOfThePerson(t *testing.T) {
	for name := range orders {
		t.Run(name, func(t *testing.T) {
			r, shows := ordered(t, name)
			leavesNothing(t)
			put(t, r, map[string]string{"draft.txt": "d", "note.tmp": "n"})
			want := []string{}
			for _, f := range shows {
				want = append(want, "?? "+f)
			}
			if got := sameAsGit(t, r); !slices.Equal(got, want) {
				t.Errorf("%q, want %q", got, want)
			}
		})
	}
}

// TestMain lets this program stand in for git-crypt, where that is not there. It
// only takes the words that Workmate gives, and closes a file with the key.
func TestMain(m *testing.M) {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") != "git-crypt" {
		os.Exit(m.Run())
	}
	file, ok := "", false
	if len(os.Args) == 3 && os.Args[1] == "clean" {
		file, ok = strings.CutPrefix(os.Args[2], "--key-file=")
	}
	key, err := os.ReadFile(file)
	text, err2 := io.ReadAll(os.Stdin)
	if !ok || err != nil || err2 != nil || len(key) == 0 {
		fmt.Fprintln(os.Stderr, "the stand-in got", os.Args[1:], err)
		os.Exit(1)
	}
	for i := range text {
		text[i] ^= key[i%len(key)]
	}
	os.Stdout.Write(append([]byte("\x00GITCRYPT\x00"), text...))
	os.Exit(0)
}

// standIn puts the stand-in for git-crypt in the PATH.
func standIn(t *testing.T) {
	t.Helper()
	bin, me := filepath.Join(t.TempDir(), "it's a place"), os.Args[0]
	name := filepath.Join(bin, "git-crypt")
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	b, err := os.ReadFile(me)
	if err = errors.Join(err, os.Mkdir(bin, 0o755), os.WriteFile(name, b, 0o755)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// needs skips a test if a program is not here. In CI on Linux it has to be.
func needs(t *testing.T, name string) {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil && os.Getenv("WORKMATE_TEST_FILTERS") != "" {
		t.Fatalf("%s has to be here: %v", name, err)
	} else if err != nil {
		t.Skip(name + " is not on this computer")
	}
	said, _ := exec.Command(path, "version").CombinedOutput()
	t.Logf("with the real %s: %s", name, strings.TrimSpace(string(said)))
}

// filtered makes a repository in which some files go through a filter.
func filtered(t *testing.T, name, filter string, set func(dir string)) (dir string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), name)
	in(t, filepath.Dir(dir), "init", "-q", "-b", "main", dir)
	set(dir)
	put(t, dir, map[string]string{".gitattributes": "*.bin filter=" + filter + " -text\n", "one.bin": "the first file", "two.bin": "the second file"})
	in(t, dir, "add", ".")
	in(t, dir, "commit", "-q", "-m", "filtered")
	if held := in(t, dir, "cat-file", "blob", "HEAD:one.bin"); held == "the first file" {
		t.Fatal("the filter did nothing, so the test proves nothing")
	}
	// Git does not trust the time of a file that is as new as the index.
	touched(t, dir, ".gitattributes", "one.bin", "two.bin")
	in(t, dir, "update-index", "--refresh")
	return dir
}

// countsRight sees that a file counts only if its content changed, also if git
// has to read it again, and that git itself says the same.
func countsRight(t *testing.T, dir string, asGit bool) {
	t.Helper()
	for _, x := range []struct {
		change map[string]string
		want   []string
	}{{nil, []string{}}, {map[string]string{"one.bin": "the first line"}, []string{" M one.bin"}}} {
		put(t, dir, x.change)
		touched(t, dir, "one.bin", "two.bin")
		before := everything(t, dir)
		got, err := look(t.Context(), dir, false)
		if !maps.Equal(before, everything(t, dir)) {
			t.Error("the look wrote in the folder")
		}
		if err != nil || !slices.Equal(linesOf(got.changes), x.want) || len(got.skipped) > 0 {
			t.Errorf("%+v %v, want %q", got, err, x.want)
		}
		if asGit {
			if want := plainly(t, dir); !slices.Equal(want, x.want) {
				t.Errorf("git says %q, and not %q", want, x.want)
			}
		}
	}
}

const ofLFS = "[filter \"lfs\"]\n\tclean = git-lfs clean -- %f\n\tsmudge = git-lfs smudge -- %f\n\tprocess = git-lfs filter-process\n\trequired = true\n"

func TestALookWithGitLFS(t *testing.T) {
	needs(t, "git-lfs")
	t.Run("of the person", func(t *testing.T) {
		own(t, ofLFS)
		leavesNothing(t)
		dir := filtered(t, "shop", "lfs", func(string) {})
		countsRight(t, dir, true)
	})
	t.Run("only in the folder", func(t *testing.T) {
		own(t, "")
		leavesNothing(t)
		dir := filtered(t, "shop", "lfs", func(dir string) { in(t, dir, "lfs", "install", "--local") })
		countsRight(t, dir, true)
		put(t, dir, map[string]string{"one.bin": "the first file"})
		// What the folder says under that name is never used.
		command, ran := leaves(t)
		for _, key := range []string{"clean", "smudge", "process"} {
			in(t, dir, "config", "filter.lfs."+key, command)
		}
		in(t, dir, "config", "lfs.extension.mine.clean", command)
		in(t, dir, "config", "lfs.extension.mine.smudge", command)
		in(t, dir, "config", "lfs.extension.mine.priority", "0")
		countsRight(t, dir, false)
		if ran() {
			t.Error("a look started a program that the folder names")
		}
	})
}

func TestALookWithGitCrypt(t *testing.T) {
	needs(t, "git-crypt")
	crypt := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		c := exec.Command("git-crypt", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git-crypt %v: %v %s", args, err, out)
		}
	}
	for name, x := range map[string]struct {
		filter string
		init   []string
		lock   []string
	}{"one key": {"git-crypt", []string{"init"}, []string{"lock"}}, "a key with a name": {"git-crypt-team_a", []string{"init", "-k", "team_a"}, []string{"lock", "-k", "team_a"}}} {
		t.Run(name, func(t *testing.T) {
			own(t, "")
			leavesNothing(t)
			dir := filtered(t, "it's 100% mine", x.filter, func(dir string) { crypt(t, dir, x.init...) })
			countsRight(t, dir, true)
			in(t, dir, "checkout", "-q", "--", ".")
			command, ran := leaves(t)
			was := in(t, dir, "config", "filter."+x.filter+".clean")
			in(t, dir, "config", "filter."+x.filter+".clean", command)
			in(t, dir, "config", "filter."+x.filter+".process", command)
			countsRight(t, dir, false)
			if ran() {
				t.Error("a look started a program that the folder names")
			}
			in(t, dir, "config", "filter."+x.filter+".clean", was)
			in(t, dir, "config", "--unset", "filter."+x.filter+".process")
			in(t, dir, "checkout", "-q", "--", ".")

			crypt(t, dir, x.lock...)
			touched(t, dir, "one.bin")
			if got := sameAsGit(t, dir); len(got) != 0 {
				t.Errorf("locked: %q", got)
			}
		})
	}
}

// The same with the stand-in, which also sees how it is called.
func TestALookCallsGitCrypt(t *testing.T) {
	standIn(t)
	for _, key := range []string{"default", "team-a_1"} {
		t.Run(key, func(t *testing.T) {
			own(t, "")
			leavesNothing(t)
			filter := "git-crypt"
			if key != "default" {
				filter += "-" + key
			}
			command, ran := leaves(t)
			dir := filtered(t, "it's 100% mine", filter, func(dir string) {
				put(t, dir, map[string]string{".git/git-crypt/keys/" + key: "plum"})
				in(t, dir, "config", "filter."+filter+".clean", "git-crypt clean --key-file=.git/git-crypt/keys/"+key)
			})
			in(t, dir, "config", "filter."+filter+".clean", command)
			in(t, dir, "config", "filter."+filter+".process", command)
			countsRight(t, dir, false)
			if ran() {
				t.Error("a look started a program that the folder names")
			}
			// Without its key nobody knows what changed.
			os.Remove(filepath.Join(dir, ".git", "git-crypt", "keys", key))
			if got, err := look(t.Context(), dir, false); err == nil {
				t.Errorf("without a key: %+v", got)
			}
		})
	}
}

// If git-crypt is not here, that is only wrong for a file that needs it.
func TestALookWithoutGitCrypt(t *testing.T) {
	own(t, "")
	leavesNothing(t)
	standIn(t)
	with := os.Getenv("PATH")
	dir := filtered(t, "shop", "git-crypt", func(dir string) {
		put(t, dir, map[string]string{".git/git-crypt/keys/default": "plum"})
		in(t, dir, "config", "filter.git-crypt.clean", "git-crypt clean --key-file=.git/git-crypt/keys/default")
	})
	git, _ := exec.LookPath("git")
	if runtime.GOOS == "windows" {
		t.Setenv("PATH", filepath.Dir(git))
	} else {
		bin := t.TempDir()
		os.Symlink(git, filepath.Join(bin, "git"))
		t.Setenv("PATH", bin)
	}
	if got, err := look(t.Context(), dir, false); err != nil || len(got.changes) > 0 {
		t.Errorf("nothing to read again: %+v %v", got, err)
	}
	touched(t, dir, "one.bin")
	if got, err := look(t.Context(), dir, false); err == nil {
		t.Errorf("it says %+v, and it cannot know", got)
	}
	t.Setenv("PATH", with)
	if got, err := look(t.Context(), dir, false); err != nil || len(got.changes) > 0 {
		t.Errorf("%+v %v", got, err)
	}
}

// Another filter that only the folder names is not started. The file counts then,
// and the name is told.
func TestALookWithAnUnknownFilter(t *testing.T) {
	own(t, "")
	leavesNothing(t)
	command, ran := leaves(t)
	dir := filtered(t, "shop", "mine", func(dir string) { in(t, dir, "config", "filter.mine.clean", command+"; tr a-z A-Z") })
	ran()
	if got, err := look(t.Context(), dir, false); err != nil || len(got.changes) > 0 {
		t.Errorf("nothing to read again: %+v %v", got, err)
	}
	touched(t, dir, "one.bin")
	got, err := look(t.Context(), dir, false)
	if err != nil || !slices.Equal(linesOf(got.changes), []string{" M one.bin"}) || !slices.Equal(got.skipped, []string{"mine"}) {
		t.Errorf("%+v %v", got, err)
	}
	// Byte for byte what the commit holds is no work.
	put(t, dir, map[string]string{"one.bin": "THE FIRST FILE"})
	if got, err := look(t.Context(), dir, false); err != nil || len(got.changes) > 0 {
		t.Errorf("the same as in the commit: %+v %v", got, err)
	}
	if ran() {
		t.Error("a look started a program that the folder names")
	}
	// One that git reads only on the way to the folder says nothing here.
	in(t, dir, "config", "filter.other.smudge", command)
	in(t, dir, "config", "filter.a\u202eb\u00e9 "+strings.Repeat("x", 60)+".clean", command)
	in(t, dir, "config", "filter.git-crypt-a b.clean", command)
	in(t, dir, "config", "filter.fourth.process", command)
	got, err = look(t.Context(), dir, false)
	if want := []string{"mine", "ab\u00e9 " + strings.Repeat("x", 36), "git-crypt-a b"}; err != nil || !slices.Equal(got.skipped, want) {
		t.Errorf("%q %v, want %q", got.skipped, err, want)
	}
}

// nested makes a repository with a submodule that has one itself.
func nested(t *testing.T) (dir string) {
	t.Helper()
	at := t.TempDir()
	for _, name := range []string{"deep", "sub", "shop"} {
		dir = filepath.Join(at, name)
		in(t, at, "init", "-q", "-b", "main", dir)
		put(t, dir, map[string]string{name + ".txt": name})
		in(t, dir, "add", ".")
		if name == "sub" {
			in(t, dir, "submodule", "add", "-q", fileURL(filepath.Join(at, "deep")), "deep")
		} else if name == "shop" {
			in(t, dir, "submodule", "add", "-q", fileURL(filepath.Join(at, "sub")), "lib/sub")
			in(t, dir, "submodule", "update", "-q", "--init", "--recursive")
		}
		in(t, dir, "commit", "-q", "-m", name)
	}
	return dir
}

// A submodule counts as one changed file, as git counts it, and what is set for it
// keeps its meaning.
func TestALookInSubmodules(t *testing.T) {
	own(t, "")
	leavesNothing(t)
	first := nested(t)
	for name, x := range map[string]struct {
		do     func(t *testing.T, dir, sub string)
		counts map[string]int // for each value of ignore; "" is not set
	}{
		"clean": {func(t *testing.T, dir, sub string) {}, map[string]int{}},
		"a new file": {func(t *testing.T, dir, sub string) { put(t, sub, map[string]string{"new": "n"}) },
			map[string]int{"": 1, "none": 1}},
		"a changed file": {func(t *testing.T, dir, sub string) { put(t, sub, map[string]string{"sub.txt": "changed"}) },
			map[string]int{"": 1, "none": 1, "untracked": 1}},
		"a staged file": {func(t *testing.T, dir, sub string) {
			put(t, sub, map[string]string{"sub.txt": "changed"})
			in(t, sub, "add", ".")
		}, map[string]int{"": 1, "none": 1, "untracked": 1}},
		"another commit": {func(t *testing.T, dir, sub string) { commits(t, sub, 1) },
			map[string]int{"": 1, "none": 1, "untracked": 1, "dirty": 1}},
		"another commit that is staged": {func(t *testing.T, dir, sub string) {
			commits(t, sub, 1)
			in(t, dir, "add", "lib/sub")
			put(t, sub, map[string]string{"new": "n", "sub.txt": "changed"})
		}, map[string]int{"": 1, "none": 1, "untracked": 1, "dirty": 1, "all": 1}},
		"a new file deeper": {func(t *testing.T, dir, sub string) { put(t, sub, map[string]string{"deep/new": "n"}) },
			map[string]int{"": 1, "none": 1}},
		"a changed file deeper": {func(t *testing.T, dir, sub string) { put(t, sub, map[string]string{"deep/deep.txt": "changed"}) },
			map[string]int{"": 1, "none": 1, "untracked": 1}},
		"not filled": {func(t *testing.T, dir, sub string) { in(t, dir, "submodule", "deinit", "-q", "-f", "--all") }, map[string]int{}},
		"deleted": {func(t *testing.T, dir, sub string) { os.RemoveAll(sub) },
			map[string]int{"": 1, "none": 1, "untracked": 1, "dirty": 1}},
		"moved": {func(t *testing.T, dir, sub string) {
			in(t, dir, "mv", "lib/sub", "lib/other")
			put(t, dir, map[string]string{"lib/other/new": "n"})
		}, map[string]int{"": 2, "none": 2, "untracked": 2, "dirty": 2, "all": 2}},
		"beside other work": {func(t *testing.T, dir, sub string) {
			put(t, dir, map[string]string{"lib/new": "n", "shop.txt": "changed"})
		},
			map[string]int{"": 2, "none": 2, "untracked": 2, "dirty": 2, "all": 2}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "shop")
			if err := os.CopyFS(dir, os.DirFS(first)); err != nil {
				t.Fatal(err)
			}
			x.do(t, dir, filepath.Join(dir, "lib", "sub"))
			at := func(what string, args ...string) {
				t.Helper()
				ignore := args[len(args)-1]
				if ignore != "" {
					in(t, dir, append([]string{"config"}, args...)...)
				}
				got, err := look(t.Context(), dir, false)
				want := plainly(t, dir)
				if n := x.counts[ignore]; err != nil || len(got.changes) != len(want) || !slices.Contains(args, "-f") && len(want) != n {
					t.Errorf("%s %s: %q %v, git says %q, want %d", what, ignore, linesOf(got.changes), err, want, n)
				}
				if what != "not set" && ignore != "all" {
					return
				}
				if whole, err := look(t.Context(), dir, true); err != nil || len(whole.changes) < x.counts["none"] {
					t.Errorf("%s %s, in full: %q %v", what, ignore, linesOf(whole.changes), err)
				}
			}
			values := []string{"none", "untracked", "dirty", "all"}
			at("not set", "")
			for _, v := range values {
				at("in the settings", "submodule.lib/sub.ignore", v)
			}
			in(t, dir, "config", "--unset", "submodule.lib/sub.ignore")
			for _, v := range values {
				at("for each", "diff.ignoreSubmodules", v)
			}
			in(t, dir, "config", "diff.ignoreSubmodules", "all")
			at("one of them, against all", "submodule.lib/sub.ignore", "none")
			in(t, dir, "config", "--unset", "submodule.lib/sub.ignore")
			in(t, dir, "config", "--unset", "diff.ignoreSubmodules")
			for _, v := range values {
				at("in the file", "-f", ".gitmodules", "submodule.lib/sub.ignore", v)
			}
		})
	}
}

// Git says nothing of files in the folder of a submodule that is not filled. A copy of a
// session never has them filled, and what an agent writes there is nowhere else.
func TestALookInASubmoduleThatIsNotFilled(t *testing.T) {
	own(t, "")
	leavesNothing(t)
	dir := nested(t)
	in(t, dir, "submodule", "deinit", "-q", "-f", "--all")
	put(t, dir, map[string]string{"lib/sub/deep/new": "n"})
	if want := plainly(t, dir); len(want) != 0 {
		t.Fatalf("the test proves nothing, git says %q", want)
	}
	for ignore, n := range map[string]int{"none": 1, "untracked": 0, "dirty": 0, "all": 0} { // as for a new file in a filled one
		in(t, dir, "config", "submodule.lib/sub.ignore", ignore)
		for full, n := range map[bool]int{false: n, true: 1} {
			if got, err := look(t.Context(), dir, full); err != nil || len(got.changes) != n || got.filled {
				t.Errorf("%s, in full %v: %q %v, want %d", ignore, full, linesOf(got.changes), err, n)
			}
		}
	}
}

// What a submodule names in its settings is not started either.
func TestALookStartsNothingOfASubmodule(t *testing.T) {
	own(t, "")
	leavesNothing(t)
	dir := nested(t)
	command, ran := leaves(t)
	for _, name := range []string{"lib/sub", "lib/sub/deep"} {
		sub := filepath.Join(dir, name)
		file := filepath.Base(name) + ".txt"
		write(t, in(t, sub, "rev-parse", "--path-format=absolute", "--git-path", "info/attributes"), "*.txt filter=mine\n")
		in(t, sub, "config", "filter.mine.clean", command+"; tr a-z A-Z")
		touched(t, sub, file)
	}
	plainly(t, dir)
	if !ran() {
		t.Fatal("git does not start the filter, so the test proves nothing")
	}
	before := everything(t, dir)
	got, err := look(t.Context(), dir, false)
	if err != nil || ran() {
		t.Errorf("it started a program that a submodule names: %+v %v", got, err)
	}
	if !maps.Equal(before, everything(t, dir)) {
		t.Error("the look wrote in the folder")
	}
	touched(t, filepath.Join(dir, "lib", "sub", "deep"), "deep.txt")
	put(t, dir, map[string]string{"lib/sub/deep/deep.txt": "changed"})
	if got, err := look(t.Context(), dir, false); err != nil || ran() || !slices.Equal(linesOf(got.changes), []string{" M lib/sub"}) || !slices.Equal(got.skipped, []string{"mine"}) {
		t.Errorf("%+v %v", got, err)
	}
}

// A submodule that cannot be read is not clean, and what is around it is not it.
func TestALookInABrokenSubmodule(t *testing.T) {
	own(t, "")
	leavesNothing(t)
	first := nested(t)
	for name, do := range map[string]func(dir, sub string) error{
		"an empty .git": func(dir, sub string) error {
			return errors.Join(os.Remove(filepath.Join(sub, ".git")), os.Mkdir(filepath.Join(sub, ".git"), 0o755))
		},
		"no .git where it says": func(dir, sub string) error { return os.RemoveAll(filepath.Join(dir, ".git", "modules")) },
		"a broken index": func(dir, sub string) error {
			return os.WriteFile(filepath.Join(dir, ".git", "modules", "lib", "sub", "index"), []byte("broken"), 0o600)
		},
		"files at another place": func(dir, sub string) error {
			return exec.Command("git", "-C", sub, "config", "core.worktree", filepath.ToSlash(dir)).Run()
		},
	} {
		dir := filepath.Join(t.TempDir(), "shop")
		if err := errors.Join(os.CopyFS(dir, os.DirFS(first)), do(dir, filepath.Join(dir, "lib", "sub"))); err != nil {
			t.Fatal(name, err)
		}
		if got, err := look(t.Context(), dir, false); err == nil {
			t.Errorf("%s: %+v without an error", name, got)
		}
	}
	// A name that git does not take says nothing, and neither do two values.
	dir := filepath.Join(t.TempDir(), "shop")
	os.CopyFS(dir, os.DirFS(first))
	put(t, dir, map[string]string{"lib/sub/new": "n"})
	for _, text := range []string{
		"[submodule \"a/../b\"]\n\tpath = lib/sub\n\tignore = all\n",
		"[submodule \"lib/sub\"]\n\tpath = lib/sub\n\tignore = all\n\tignore = none\n",
		"[submodule \"lib/sub\"]\n\tpath = lib/sub\n[submodule \"x\"]\n\tpath = lib/sub\n\tignore = all\n",
		"[submodule \"x\"]\n\tpath = lib/other\n\tignore = all\n",
		"[submodule \"lib/sub\"]\n\tpath = lib/sub\n\tignore = most\n",
		"[broken",
	} {
		put(t, dir, map[string]string{".gitmodules": text})
		if got, err := look(t.Context(), dir, false); err != nil || !slices.Contains(linesOf(got.changes), " M lib/sub") {
			t.Errorf("%q: %+v %v", text, got, err)
		}
	}
}

// A filter in the settings of the folder is a program, and a look starts none.
func TestALookStartsNothingOfTheFolder(t *testing.T) {
	own(t, "")
	command, ran := leaves(t)
	r := repo(t)
	write(t, filepath.Join(r, ".gitattributes"), "*.txt filter=mine\n")
	in(t, r, "add", ".")
	in(t, r, "commit", "-q", "-m", "filtered")
	in(t, r, "config", "filter.mine.clean", command+"; cat")
	touched(t, r, "a.txt")
	plainly(t, r)
	if !ran() {
		t.Fatal("git does not start the filter, so the test proves nothing")
	}
	got, err := look(t.Context(), r, false)
	if err != nil || len(got.changes) != 0 {
		t.Errorf("%+v %v", got, err)
	}
	write(t, filepath.Join(r, "a.txt"), "other")
	if got, err := look(t.Context(), r, false); err != nil || len(got.changes) != 1 {
		t.Errorf("%+v %v", got, err)
	}
	if ran() {
		t.Error("a look started a program that the folder names")
	}
}

// Of the settings of a folder only this list goes along, whatever else is there.
func TestWhatALookTakesFromTheFolder(t *testing.T) {
	own(t, "")
	r, want := repo(t), []string{}
	for _, key := range strings.Fields(`core.autocrlf core.eol core.safecrlf core.filemode core.symlinks core.ignorecase core.precomposeunicode core.trustctime
		core.checkstat core.bigfilethreshold core.sparsecheckout core.sparsecheckoutcone index.sparse status.renames status.renamelimit diff.renames
		diff.renamelimit core.excludesfile core.attributesfile`) {
		in(t, r, "config", key, "1")
		want = append(want, key)
	}
	for _, key := range strings.Fields(`core.fsmonitor core.hookspath core.sshcommand core.pager core.editor core.askpass core.gitproxy core.alternaterefscommand
		diff.external diff.x.textconv diff.x.command filter.x.clean filter.x.process filter.x.smudge filter.lfs.clean filter.git-crypt.clean gpg.program log.showsignature
		hook.x.command hook.x.event credential.helper alias.status include.path uploadpack.packobjectshook remote.origin.url remote.origin.uploadpack url.a.insteadof
		extensions.partialclone submodule.x.update submodule.x.ignore diff.ignoresubmodules status.showuntrackedfiles made.up`) {
		in(t, r, "config", key, "1")
	}
	list, err := settings(t.Context(), nil, r)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, s := range taken(list) {
		if s.scope != "command" && !slices.Contains(got, s.key) {
			got = append(got, s.key)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%q goes along, want %q", got, want)
	}
	known, skipped := filters(list, "/keys")
	for _, s := range known {
		if s.value == "1" {
			t.Errorf("%s has the text of the folder", s.key)
		}
	}
	if len(known) != 5 || !slices.Equal(skipped, []string{"x"}) {
		t.Errorf("%+v %q", known, skipped)
	}
	// A list at another computer is not asked for, and hides nothing.
	for value, kept := range map[string]bool{"lists/a": true, "~/a": true, `\\elsewhere\share\a`: runtime.GOOS != "windows", "//elsewhere/share/a": runtime.GOOS != "windows", ":(optional)//elsewhere/share/a": runtime.GOOS != "windows"} {
		for _, key := range []string{"core.excludesfile", "core.attributesfile"} {
			if got := taken([]setting{{"local", key, value}}); len(got) != 1 || (got[0].value == value) != kept || !kept && got[0].value != "" {
				t.Errorf("%s %s: %+v", key, value, got)
			}
		}
	}
}

// What cannot be seen is an error, and never nothing.
func TestALookThatFails(t *testing.T) {
	own(t, "")
	temp := leavesNothing(t)
	over, cancel := context.WithCancel(t.Context())
	cancel()
	for name, x := range map[string]struct {
		ctx context.Context
		do  func(dir string) string
	}{
		"no time left":   {over, func(dir string) string { return dir }},
		"no repository":  {t.Context(), func(string) string { return temp }},
		"a broken index": {t.Context(), func(dir string) string { write(t, filepath.Join(dir, ".git", "index"), "broken"); return dir }},
		"a missing commit": {t.Context(), func(dir string) string {
			write(t, filepath.Join(dir, ".git", "refs", "heads", "main"), strings.Repeat("1", 40)+"\n")
			return dir
		}},
		"broken settings":         {t.Context(), func(dir string) string { write(t, filepath.Join(dir, ".git", "config"), "[broken"); return dir }},
		"the files are elsewhere": {t.Context(), func(dir string) string { in(t, dir, "config", "core.worktree", filepath.ToSlash(temp)); return dir }},
	} {
		if got, err := look(x.ctx, x.do(repo(t)), false); err == nil {
			t.Errorf("%s: %+v without an error", name, got)
		}
		if left, _ := os.ReadDir(temp); len(left) > 0 {
			t.Errorf("%s: it left %v", name, left)
		}
	}
	if _, err := settings(t.Context(), nil, filepath.Join(temp, "gone")); err == nil || errors.Is(err, errNoGit) {
		t.Errorf("settings that cannot be read: %v", err)
	}
}
