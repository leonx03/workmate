package box

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The files of a sandbox go if this says "clean". Git itself says nothing of what stands in
// the folder of a submodule that is not filled.
func TestCleanSeesASubmoduleThatIsNotFilled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash can be anything there; the sandbox is always Linux")
	}
	script, err := files.ReadFile("image/clean")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	repo, sub, file := filepath.Join(dir, "shop"), filepath.Join(dir, "shop", "lib", "a sub"), filepath.Join(dir, "clean")
	text := strings.Replace(string(script), "/work/$1", dir+"/$1", 1)
	if text == string(script) {
		t.Fatal("the script names no folder")
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "first")
	git("update-index", "--add", "--cacheinfo", "160000,"+git("rev-parse", "HEAD")+",lib/a sub")
	git("commit", "-q", "-m", "with a submodule")
	says := func(what, want string) {
		t.Helper()
		out, err := exec.Command("bash", file, "shop", git("rev-parse", "HEAD")).CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", what, got, err, want)
		}
	}
	says("not filled", "clean")
	if err := os.WriteFile(filepath.Join(sub, "work.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	says("a file in it", "")

	// The same for one inside a submodule that is filled.
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}
	top := repo
	inner := filepath.Join(sub, "deep", "er")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	repo = sub
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "inside")
	git("update-index", "--add", "--cacheinfo", "160000,"+git("rev-parse", "HEAD")+",deep/er")
	git("commit", "-q", "-m", "with one of its own")
	at := git("rev-parse", "HEAD")
	repo = top
	git("update-index", "--cacheinfo", "160000,"+at+",lib/a sub")
	git("commit", "-q", "-m", "filled")
	says("one inside it that is not filled", "clean")
	if err := os.WriteFile(filepath.Join(inner, "work.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	says("a file in the one inside", "")
}
