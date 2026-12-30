package git

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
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

// sent is what a sandbox can say without asking its git.
type sent struct{ bytes.Buffer }

func (s *sent) add(kind string, b []byte) (id string) {
	head := fmt.Sprintf("%s %d", kind, len(b))
	sum := sha1.New()
	sum.Write([]byte(head + "\x00"))
	sum.Write(b)
	id = hex.EncodeToString(sum.Sum(nil))
	fmt.Fprintf(s, "%s %s\n", id, head)
	s.Write(b)
	s.WriteByte('\n')
	return id
}

func line(mode, name, id string) string {
	raw, _ := hex.DecodeString(id)
	return mode + " " + name + "\x00" + string(raw)
}

func (s *sent) commit(root, more string) (id string) {
	return s.add("commit", []byte("tree "+root+"\n"+more+"author a <a@example.com> 1 +0000\ncommitter a <a@example.com> 1 +0000\n\nx\n"))
}

func (s *sent) from(tip string) []byte { return append([]byte(tip+"\n"), s.Bytes()...) }

// What is looked at is all of what goes out, so what is too long is refused and never cut.
func TestALongNameIsWholeOrRefused(t *testing.T) {
	for _, n := range []int{4000, 4088, 4089, 4090, 4095, 4096, 4097, 5000} {
		for _, folder := range []string{"", "deep"} {
			for _, mode := range []string{"100644", "40000"} {
				s, end := &sent{}, "-the-end"
				name := strings.Repeat("x", n-len(end)) + end
				what := s.add("blob", []byte("x"))
				if mode == "40000" {
					what = s.add("tree", []byte(line("100644", "x", what)))
				}
				all := name
				if folder != "" {
					name = name[len(folder)+1:]
				}
				root := s.add("tree", []byte(line(mode, name, what)))
				if folder != "" {
					root = s.add("tree", []byte(line("40000", folder, root)))
					all = folder + "/" + name
				}
				h, err := ReadHistory(s.from(s.commit(root, "")))
				if n >= 4096 || mode == "40000" && n >= 4094 { // with what is in the folder
					if !errors.Is(err, errWide) {
						t.Errorf("a name of %d (%s %s): %v", n, mode, folder, err)
					}
				} else if err != nil {
					t.Errorf("a name of %d (%s %s): %v", n, mode, folder, err)
				} else if !slices.ContainsFunc(h.Parts, func(p Part) bool { return p.Is == PartName && string(p.Text) == all }) {
					t.Errorf("a name of %d (%s %s) is not looked at as a whole", n, mode, folder)
				}
			}
		}
	}
	// The same for what stands in front of an object, and for a line of a commit that comes too late.
	s := &sent{}
	root := s.add("tree", nil)
	tip := s.commit(root, "")
	if _, err := ReadHistory(bytes.Replace(s.from(tip), []byte("tree 0\n"), []byte("tree "+strings.Repeat("0", 200)+"\n"), 1)); err == nil {
		t.Error("a size of 200 characters passes")
	}
	late := "author a <a@example.com> 1 +0000\nparent the words of somebody\ntree more words\n"
	if h, err := ReadHistory(s.from(s.commit(root, late))); err != nil {
		t.Error(err)
	} else if !slices.ContainsFunc(h.Parts, func(p Part) bool {
		return p.Is == PartPeople && bytes.Contains(p.Text, []byte("the words of somebody\ntree more words\n"))
	}) {
		t.Error("a line that git does not read as a parent is not looked at")
	}
}

// Whatever the sandbox sends, the app holds no more of it than the plan says.
func TestAHistoryStaysSmallInMemory(t *testing.T) {
	const most = 450 << 20 // beside what was sent
	held := func(what string, b []byte, wide bool) {
		t.Helper()
		var from, to runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&from)
		peak, stop, done := uint64(0), make(chan bool), make(chan bool)
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				case <-time.After(10 * time.Millisecond):
					var x runtime.MemStats
					runtime.ReadMemStats(&x)
					peak = max(peak, x.HeapAlloc)
				}
			}
		}()
		h, err := ReadHistory(b)
		close(stop)
		<-done
		runtime.GC()
		runtime.ReadMemStats(&to)
		t.Logf("%s: %d MB came, %d MB more is held and %d MB at most, %v", what, len(b)>>20, int64(to.HeapAlloc-from.HeapAlloc)>>20, int64(peak-min(peak, from.HeapAlloc))>>20, err)
		if wide != errors.Is(err, errWide) || !wide && err != nil {
			t.Errorf("%s: %v", what, err)
		}
		if peak > from.HeapAlloc+most {
			t.Errorf("%s: it takes %d MB", what, (peak-from.HeapAlloc)>>20)
		}
		runtime.KeepAlive(b)
		runtime.KeepAlive(h)
	}
	files := func(s *sent, id string, n int) string {
		var b strings.Builder
		for i := range n {
			b.WriteString(line("100644", fmt.Sprintf("%06d", i), id))
		}
		return s.add("tree", []byte(b.String()))
	}
	s := &sent{}
	held("a long name of a folder with many files", s.from(s.commit(s.add("tree", []byte(line("40000", strings.Repeat("x", 4000), files(s, s.add("blob", nil), 299000)))), "")), true)
	s = &sent{}
	var all strings.Builder
	for i := range 145000 { // each its own folder and file, with names as long as may be
		name := fmt.Sprintf("%06d", i) + strings.Repeat("x", 60)
		all.WriteString(line("40000", name, s.add("tree", []byte(line("100644", name, s.add("blob", fmt.Appendf(nil, "%d", i)))))))
	}
	held("as many files and folders as pass", s.from(s.commit(s.add("tree", []byte(all.String())), "")), false)
	s = &sent{}
	root := s.add("tree", nil)
	tip := s.commit(root, "")
	for range 290000 {
		tip = s.commit(root, "parent "+tip+"\n")
	}
	held("as many commits as pass", s.from(tip), false)
	s = &sent{}
	root = s.add("tree", nil)
	first := s.commit(root, "")
	held("many parents", s.from(s.commit(root, strings.Repeat("parent "+first+"\n", 400000))), true)
	s = &sent{}
	root = s.add("tree", nil)
	for i := range 700000 {
		s.add("blob", fmt.Appendf(nil, "%d", i))
	}
	held("many objects", s.from(s.commit(root, "")), true)
}

// allThere says whether a branch is there, and that all that it leads to is there too.
func allThere(t *testing.T, dir, branch string) bool {
	t.Helper()
	if exec.Command("git", "-C", dir, "show-ref", "--quiet", "--verify", "refs/heads/"+branch).Run() != nil {
		return false
	}
	in(t, dir, "rev-list", "--objects", branch)
	return true
}

func packs(dir string) int {
	list, _ := filepath.Glob(filepath.Join(dir, ".git", "objects", "pack", "*"))
	return len(list)
}

func TestATakeThatIsBrokenOff(t *testing.T) {
	was := lastTime
	t.Cleanup(func() { lastTime = was })
	from, to := repo(t), repo(t)
	take := func(ctx context.Context, i int) (branch string, err error) {
		in(t, from, "commit", "-q", "--allow-empty", "-m", fmt.Sprint(i))
		branch = fmt.Sprintf("workmate/out-%d", i)
		return branch, history(t, from).PutIn(ctx, to, branch, nothing)
	}
	// The time of all is over, or the app closes, once the commits are there or the branch is.
	n := 0
	for range 4 {
		for _, sign := range []string{"objects/pack/*.idx", "refs/heads/workmate/*"} {
			ctx, cancel := context.WithCancel(t.Context())
			look := func() int { l, _ := filepath.Glob(filepath.Join(to, ".git", sign)); return len(l) }
			before := look()
			go func() {
				for ctx.Err() == nil && look() == before {
				}
				cancel()
			}()
			n++
			branch, err := take(ctx, n)
			cancel()
			if there := allThere(t, to, branch); !there || err != nil {
				t.Errorf("broken off at %s: the branch is there: %v, and it says %v", sign, there, err)
			}
		}
	}
	// Before that nothing is there.
	ctx, cancel := context.WithCancel(t.Context())
	before := packs(to)
	in(t, from, "commit", "-q", "--allow-empty", "-m", "early")
	if err := history(t, from).PutIn(ctx, to, "workmate/out-early", func(string) error { cancel(); return nil }); err == nil || allThere(t, to, "workmate/out-early") || packs(to) != before {
		t.Errorf("broken off early: %v, and %d files became %d", err, before, packs(to))
	}
	// The last step itself takes too long. Whatever git did by then, no branch is without its commits.
	for _, last := range []time.Duration{1, 5 * time.Millisecond, 15 * time.Millisecond, 25 * time.Millisecond, 35 * time.Millisecond, 50 * time.Millisecond, 80 * time.Millisecond} {
		lastTime = last
		n++
		before := packs(to)
		branch, err := take(t.Context(), n)
		if there := allThere(t, to, branch); err == nil && !there {
			t.Errorf("after %s it says that the branch is there", last)
		} else if last == 1 && (!errors.Is(err, errUnsure) || packs(to) == before) {
			t.Errorf("nobody knows whether it is there, and the commits went: %v", err)
		}
	}
	in(t, to, "fsck", "--no-dangling")
}

func TestWaitingForAProjectEnds(t *testing.T) {
	r := repo(t)
	h, done := history(t, r), turn(r)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	got := make(chan error, 1)
	go func() { got <- h.PutIn(ctx, r, "workmate/out-one", nothing) }()
	select {
	case err := <-got:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("it waits on after its time")
	}
	done()
	if err := h.PutIn(t.Context(), r, "workmate/out-two", nothing); err != nil { // the turn is free
		t.Error(err)
	}
}
