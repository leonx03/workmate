package git

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// asRead gives what the sandbox of a private thread would say of the last commit of a repository.
func asRead(t *testing.T, dir string) []byte {
	t.Helper()
	ids := []string{}
	for _, line := range strings.Split(in(t, dir, "rev-list", "--objects", "HEAD"), "\n") {
		id, _, _ := strings.Cut(line, " ")
		ids = append(ids, id)
	}
	c := exec.Command("git", "-C", dir, "cat-file", "--batch", "--buffer")
	c.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	b, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte(in(t, dir, "rev-parse", "HEAD")+"\n"), b...)
}

func history(t *testing.T, dir string) *History {
	t.Helper()
	h, err := ReadHistory(asRead(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func nothing(string) error { return nil }

// within gives each file under a folder with what is in it.
func within(t *testing.T, dir string) map[string]string {
	t.Helper()
	all := map[string]string{}
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(path)
			all[path] = string(b)
		}
		return nil
	})
	return all
}

func TestAHistoryShowsAllThatIsInIt(t *testing.T) {
	r := repo(t)
	os.MkdirAll(filepath.Join(r, "deep", "er"), 0o755)
	write(t, filepath.Join(r, "deep", "er", "was here.txt"), "in an older one")
	in(t, r, "add", ".")
	in(t, r, "commit", "-q", "-m", "older words", "--author", "Some Body <body@example.com>")
	in(t, r, "rm", "-q", "-r", "deep")
	in(t, r, "update-index", "--add", "--cacheinfo", "160000,"+in(t, r, "rev-parse", "HEAD")+",other")
	in(t, r, "commit", "-q", "-m", "newer words")
	signed(t, r)
	in(t, r, "branch", "side", "HEAD~1")
	in(t, r, "merge", "-q", "--no-ff", "-m", "together", in(t, r, "commit-tree", "-p", "side", "-m", "beside", "side^{tree}"))
	h := history(t, r)
	if h.Commits != 5 {
		t.Errorf("it has %d commits", h.Commits)
	}
	for _, want := range []Part{
		{Is: PartMessage, Text: []byte("older words")}, {Is: PartMessage, Text: []byte("beside")}, {Is: PartMessage, Text: []byte("together")},
		{Is: PartPeople, Text: []byte("author Some Body <body@example.com>")}, {Is: PartPeople, Text: []byte("made up\n -----END PGP")},
		{Is: PartName, Name: "deep"}, {Is: PartName, Name: "deep/er/was here.txt"},
		{Is: PartFile, Name: "deep/er/was here.txt", Text: []byte("in an older one")}, {Is: PartModule, Name: "other"},
	} {
		if !slices.ContainsFunc(h.Parts, func(p Part) bool {
			return p.Is == want.Is && p.Name == want.Name && bytes.Contains(p.Text, want.Text) && len(p.Commit) == 40
		}) {
			t.Errorf("not there: %d %q %q", want.Is, want.Name, want.Text)
		}
	}
	if again := history(t, r); again.Sum != h.Sum {
		t.Error("the same commits have another sum")
	}
}

// Whatever the sandbox says, a byte that is not what its name says does not pass.
func TestAHistoryThatIsNotWhole(t *testing.T) {
	b := asRead(t, repo(t))
	for i := range b { // each byte: the ones that matter are nearly all of them
		c := slices.Clone(b)
		c[i] ^= 1
		if _, err := ReadHistory(c); err == nil {
			t.Errorf("a changed byte %d passes", i)
		}
	}
	for i := range b {
		if _, err := ReadHistory(b[:i]); err == nil {
			t.Errorf("it passes without its end from %d", i)
		}
	}
	for _, odd := range []string{"", "\n", "x\n", strings.Repeat("0", 40) + "\n", strings.Repeat("0", 40) + "\n" + strings.Repeat("0", 40) + " missing\n", "a\nb commit 99999999999999999999\n", "a\nb commit -1\n\n"} {
		if _, err := ReadHistory([]byte(odd)); err == nil {
			t.Errorf("%q passes", odd)
		}
	}
}

func TestOnlyTheCommitsComeAlong(t *testing.T) {
	from, to := repo(t), filepath.Join(t.TempDir(), "a [b] c")
	if err := os.CopyFS(to, os.DirFS(repo(t))); err != nil {
		t.Fatal(err)
	}
	command, ran := leaves(t)
	loose := []string{}
	keep := func(id string) { loose = append(loose, id) }
	in(t, from, "commit", "-q", "--allow-empty", "-m", "on another branch")
	keep(in(t, from, "rev-parse", "HEAD"))
	in(t, from, "branch", "other")
	in(t, from, "reset", "-q", "--hard", "HEAD~1")
	in(t, from, "tag", "-a", "-m", "words of a tag", "v1")
	keep(in(t, from, "rev-parse", "v1"))
	in(t, from, "notes", "add", "-m", "words of a note")
	keep(in(t, from, "rev-parse", "refs/notes/commits"))
	write(t, filepath.Join(from, "a.txt"), "put away")
	in(t, from, "stash")
	keep(in(t, from, "rev-parse", "stash"))
	write(t, filepath.Join(from, "loose"), "loose")
	keep(in(t, from, "hash-object", "-w", "loose"))
	os.Remove(filepath.Join(from, "loose"))
	// What is in a commit counts nowhere either: not for the check, and not for who gets it.
	write(t, filepath.Join(from, ".gitattributes"), "* filter=proof diff=proof\n")
	write(t, filepath.Join(from, "b.txt"), "b")
	for _, x := range []string{from, to} {
		in(t, x, "config", "gc.auto", "0")
	}
	in(t, from, "add", ".")
	in(t, from, "commit", "-q", "-m", "second")

	for _, dir := range []string{from, to} {
		for _, name := range []string{"reference-transaction", "post-index-change", "post-checkout", "post-commit", "post-rewrite", "pre-auto-gc", "proc-receive"} {
			write(t, filepath.Join(dir, ".git", "hooks", name), "#!/bin/sh\n"+command+"\n")
		}
		for key, value := range map[string]string{"filter.proof.clean": command, "filter.proof.smudge": command, "diff.proof.textconv": command, "core.fsmonitor": command, "core.alternateRefsCommand": command, "uploadpack.packObjectsHook": command} {
			in(t, dir, "config", key, value)
		}
	}
	in(t, to, "branch", "proof")
	if !ran() {
		t.Log("hooks do not run here at all")
	}
	tip, was, settings := in(t, from, "rev-parse", "HEAD"), in(t, to, "for-each-ref"), within(t, filepath.Join(to, ".git", "hooks"))
	config, _ := os.ReadFile(filepath.Join(to, ".git", "config"))
	h := history(t, from)
	ran()
	places := []string{}
	if err := h.PutIn(t.Context(), to, "workmate/out-one", func(dir string) error { places = append(places, dir); return nil }); err != nil {
		t.Fatal(err)
	}
	if ran() {
		t.Error("a program of one of the repositories started")
	}
	if len(places) != 2 || !strings.HasPrefix(filepath.Base(places[0]), asideName) || places[1] != "" {
		t.Errorf("it told %q", places)
	} else if _, err := os.Stat(places[0]); err == nil {
		t.Error("the folder aside is still there")
	}
	if now := in(t, to, "for-each-ref", "--exclude=refs/heads/workmate"); now != was {
		t.Errorf("other names changed:\n%s\n%s", was, now)
	}
	if got := in(t, to, "rev-parse", "workmate/out-one"); got != tip {
		t.Errorf("the branch is at %s", got)
	}
	in(t, to, "fsck", "--strict", "--no-dangling")
	if got, _ := os.ReadFile(filepath.Join(to, ".git", "config")); !bytes.Equal(got, config) || len(within(t, filepath.Join(to, ".git", "hooks"))) != len(settings) {
		t.Error("the settings or hooks of the project changed")
	}
	if _, err := os.Stat(filepath.Join(to, "b.txt")); err == nil {
		t.Error("a file of the project changed")
	}
	for _, id := range loose {
		if exec.Command("git", "-C", to, "cat-file", "-e", id).Run() == nil {
			t.Errorf("%s came along", id)
		}
	}
	// The same ones once more, for another press, and never over a branch that is there.
	if err := h.PutIn(t.Context(), to, "workmate/out-two", nothing); err != nil {
		t.Error(err)
	}
	before := within(t, filepath.Join(to, ".git", "objects"))
	if err := h.PutIn(t.Context(), to, "main", nothing); err == nil {
		t.Error("it goes over a branch that is there")
	}
	if after := within(t, filepath.Join(to, ".git", "objects")); len(after) != len(before) {
		t.Errorf("%d files became %d", len(before), len(after))
	}
	in(t, to, "log", "-3", "workmate/out-two")
}

func TestAProjectThatDoesNotTakeThemStaysAsItWas(t *testing.T) {
	from, to := repo(t), repo(t)
	// Git itself takes no folder that would become its own, or a file with settings that starts a program.
	blob := in(t, from, "hash-object", "-w", "a.txt")
	tree := func(line string) string {
		c := exec.Command("git", "-C", from, "mktree")
		c.Stdin = strings.NewReader(line + "\n")
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	inner := tree("100644 blob " + blob + "\tconfig")
	in(t, from, "reset", "-q", "--soft", in(t, from, "commit-tree", "-m", "x", tree("040000 tree "+inner+"\t.git")))
	before := within(t, to)
	told := ""
	err := history(t, from).PutIn(t.Context(), to, "workmate/out-one", func(dir string) error { told += dir + "|"; return nil })
	if !errors.Is(err, errPut) {
		t.Errorf("git takes a folder with the name of its own: %v", err)
	}
	if !strings.HasSuffix(told, "||") {
		t.Errorf("it told %q", told)
	}
	no := errors.New("no")
	if err := history(t, repo(t)).PutIn(t.Context(), to, "workmate/out-one", func(string) error { return no }); err != no {
		t.Error(err)
	}
	fresh := repo(t)
	in(t, fresh, "commit", "-q", "--allow-empty", "-m", "not in the project")
	if err := history(t, fresh).PutIn(t.Context(), to, "main", nothing); !errors.Is(err, errPut) {
		t.Errorf("it goes over a branch that is there: %v", err)
	}
	after := within(t, to)
	for path, text := range after {
		if before[path] != text {
			t.Errorf("%s changed", path)
		}
	}
	if len(after) != len(before) {
		t.Errorf("%d files became %d", len(before), len(after))
	}
	other := t.TempDir()
	in(t, other, "init", "-q", "--object-format=sha256")
	if err := history(t, repo(t)).PutIn(t.Context(), other, "workmate/out-one", nothing); !errors.Is(err, errFormat) {
		t.Error(err)
	}
}

func TestOnlyAFolderAsideIsCleared(t *testing.T) {
	top := t.TempDir()
	mine, other := filepath.Join(top, asideName+"1"), filepath.Join(top, "mine")
	for _, dir := range []string{mine, other} {
		os.Mkdir(dir, 0o755)
		write(t, filepath.Join(dir, "x"), "x")
	}
	for _, dir := range []string{"", ".", asideName + "1", other, mine} {
		if err := ClearAside(dir); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(mine); err == nil {
		t.Error("it is still there")
	}
	if _, err := os.Stat(filepath.Join(other, "x")); err != nil {
		t.Error("something else is gone")
	}
}
