package box

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// What is removed from a sandbox is only what was named: not what else is in
// that folder, and nothing behind a link.
func TestDropOnlyWhatIsNamed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("this runs in the sandbox, which is Linux")
	}
	top := t.TempDir()
	at := func(parts ...string) string { return filepath.Join(append([]string{top}, parts...)...) }
	put := func(parts ...string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(at(parts...)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at(parts...), []byte("work"), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	link := func(to string, parts ...string) {
		t.Helper()
		if err := os.Symlink(to, at(parts...)); err != nil {
			t.Fatal(err)
		}
	}
	drop := func(dir string, names ...string) error {
		out, err := exec.Command("bash", append([]string{"-c", drop, "drop", dir}, names...)...).CombinedOutput()
		t.Logf("%s", out)
		return err
	}
	there := func(want bool, parts ...string) {
		t.Helper()
		if _, err := os.Lstat(at(parts...)); (err == nil) != want {
			t.Errorf("%v: there is %v, want %v", parts, err == nil, want)
		}
	}
	put("repo", "closed", "work.txt")
	put("shared", "one", "photo.png")
	put("shared", "one", "deep", "deeper", "x")
	put("shared", "made-by-agent.txt")
	put("shared", "taken", "x")
	put("shared", "-two", "with a space")
	link(at("repo"), "shared", "one", "out")
	link(at("repo"), "shared", "linked")
	if err := os.Link(at("repo", "closed", "work.txt"), at("shared", "one", "same.txt")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{at("repo", "closed"), at("shared", "one", "deep", "deeper"), at("shared", "one", "deep"), at("shared", "one"), at("shared")} {
		mode := os.FileMode(0o555)
		if filepath.Base(dir) == "deep" {
			mode = 0
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0o700)
	}
	if err := drop(at("shared"), "one", "-two", "linked", "never-came"); err != nil {
		t.Error(err)
	}
	there(false, "shared", "one")
	there(false, "shared", "-two")
	there(false, "shared", "linked")
	there(true, "shared", "made-by-agent.txt")
	there(true, "shared", "taken", "x")
	there(true, "repo", "closed", "work.txt")
	for file, want := range map[string]os.FileMode{at("repo", "closed"): 0o555, at("repo", "closed", "work.txt"): 0o400} {
		if st, err := os.Stat(file); err != nil || st.Mode().Perm() != want {
			t.Errorf("%s changed: %v %v", file, st.Mode(), err)
		}
	}
	// The agent can also put a link in the place of the folder itself.
	put("other", "one", "x")
	link(at("other"), "shared-link")
	if err := drop(at("shared-link"), "one"); err != nil {
		t.Error(err)
	}
	there(true, "other", "one", "x")
	if err := drop(at("nothing"), "one"); err != nil {
		t.Error("no folder is no problem:", err)
	}
}
