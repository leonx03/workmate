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
