package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// own gives a test settings of a person that are not those of who runs it.
func own(t *testing.T, more string) {
	t.Helper()
	home := t.TempDir()
	write(t, filepath.Join(home, "global"), "[user]\n\tname = me\n\temail = me@example.com\n[core]\n\tautocrlf = false\n[protocol \"file\"]\n\tallow = always\n"+more)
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
	if len(after) != len(before) {
		t.Errorf("there were %d files, and now %d", len(before), len(after))
	}
	lines := linesOf(got.changes)
	if want := plainly(t, dir); !slices.Equal(lines, want) {
		t.Errorf("the look says %q, and git %q", lines, want)
	}
	return lines
}

// touched gives files another time, so that git reads them again.
func touched(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		at := time.Now().Add(-time.Hour)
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
