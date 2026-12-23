package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A script that an agent runs cannot push by accident either.
func TestLocalWorkIsNotPushed(t *testing.T) {
	dir := t.TempDir()
	run := func(env []string, args ...string) (string, error) {
		c := exec.Command("git", args...)
		c.Dir, c.Env = dir, append(os.Environ(), env...)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	there, here := filepath.Join(dir, "there.git"), filepath.Join(dir, "here")
	for _, a := range [][]string{{"init", "-q", "--bare", there}, {"init", "-q", here}, {"-C", here, "remote", "add", "origin", there},
		{"-C", here, "-c", "user.name=a", "-c", "user.email=a@example.com", "commit", "-q", "--allow-empty", "-m", "x"}, {"-C", here, "push", "-q", "origin", "HEAD:one"}} {
		if out, err := run(nil, a...); err != nil {
			t.Fatal(a, out)
		}
	}
	env := localEnv()
	for _, to := range []string{"origin", there, "https://github.com/example/webshop.git"} {
		if out, err := run(env, "-C", here, "push", to, "HEAD:two"); err == nil || !strings.Contains(out, "only-on-this-computer") {
			t.Errorf("push to %s: %v %s", to, err, out)
		}
	}
	if out, err := run(env, "-C", here, "fetch", "origin"); err != nil {
		t.Error("nor can it fetch: ", out)
	}
	if out, _ := run(nil, "-C", there, "branch"); strings.Contains(out, "two") {
		t.Error("it was pushed")
	}
}
