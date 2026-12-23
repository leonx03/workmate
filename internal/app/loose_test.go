package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/wire"
)

func TestLooseFilesGoInAndOut(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "papers")
	write := func(at, name, text string) {
		t.Helper()
		p := filepath.Join(at, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(dir, "plan.txt", "one\r\n")
	write(dir, "sub/old.txt", "old")
	write(dir, "key.txt", "secret")
	write(dir, ".gitignore", "key.txt\n")
	write(dir, "client/x.txt", "secret")
	a.LinkFolder(dir)
	a.LinkFolder(filepath.Join(dir, "client"))
	a.works.change("s", func(w *work) { *w = work{Folder: dir, Account: "o", Place: wire.Sandbox} })
	repo := a.looseAt("s")
	os.MkdirAll(filepath.Dir(repo), 0o700)
	start, err := git.Snapshot(t.Context(), dir, repo, a.notLoose(a.works.get("s")))
	if err != nil {
		t.Fatal(err)
	}
	// What a session made of it.
	other := folder(t, home, "copy")
	gitIn(t, other, "clone", "-q", "-c", "core.autocrlf=false", repo, "in")
	in := filepath.Join(other, "in")
	if _, err := os.Stat(filepath.Join(in, "client")); err == nil {
		t.Error("a folder with rules of its own went along")
	}
	next := func() put {
		t.Helper()
		gitIn(t, in, "add", "-A", "-f")
		gitIn(t, in, "-c", "user.name=x", "-c", "user.email=x@example.com", "commit", "-q", "-m", "x")
		gitIn(t, repo, "fetch", "-q", in, "+HEAD:refs/heads/x")
		now, err := git.Commit(t.Context(), repo, "refs/heads/x")
		if err != nil {
			t.Fatal(err)
		}
		list, err := git.Changes(t.Context(), repo, start, now)
		if err != nil {
			t.Fatal(err)
		}
		return put{a: a, w: a.works.get("s"), repo: repo, list: list}
	}
	write(in, "plan.txt", "one\r\ntwo\r\n")
	write(in, "new/a.txt", "new")
	os.RemoveAll(filepath.Join(in, "sub"))
	p := next()
	if text := p.check(t.Context(), nil, "s"); text != "" {
		t.Fatal(text)
	}
	if err := p.write(t.Context()); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"plan.txt": "one\r\ntwo\r\n", "new/a.txt": "new", "key.txt": "secret", "client/x.txt": "secret"} {
		if b, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name))); string(b) != want {
			t.Errorf("%s holds %q", name, b)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "sub")); err == nil {
		t.Error("a removed file stays")
	}
	// A file that did not go along is not told about, and not replaced.
	write(in, "key.txt", "guess")
	if text := next().check(t.Context(), nil, "s"); !strings.Contains(text, "key.txt: a file with this name") || strings.Contains(text, "secret") {
		t.Errorf("%q", text)
	}
	os.Remove(filepath.Join(in, "key.txt"))
	write(in, "client/x.txt", "mine")
	if text := next().check(t.Context(), nil, "s"); !strings.Contains(text, "client/x.txt: this cannot") {
		t.Errorf("%q", text)
	}
}

func TestPlainPaths(t *testing.T) {
	for _, p := range []string{"../x", "/x", "a/../../x", ".git/hooks/x", "a/.GIT/x", "a/.workmate/x", "a:b", `a\..\b`, "a./x", "a /x", "x\n", "", "git~1/x", "C:/x"} {
		if plainPath(p) {
			t.Errorf("%q", p)
		}
	}
	for _, p := range []string{"x", "a b/c-d.txt", ".github/x.yml", ".gitignore", "é.txt"} {
		if !plainPath(p) {
			t.Errorf("not %q", p)
		}
	}
}
