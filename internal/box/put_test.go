package box

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// To the command in the sandbox, a file that broke off on the way there just ends.
func TestHalfAFileIsNotPutInPlace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command is for the sandbox, which is Linux")
	}
	dir := filepath.Join(t.TempDir(), "made")
	for _, x := range []struct {
		name, size string
		whole      bool
	}{{"half", "9", false}, {"whole", "4", true}, {"unknown", "-1", true}} {
		c := exec.Command("bash", "-c", put, "put", dir, x.name, x.size)
		c.Stdin = strings.NewReader("abcd")
		out, err := c.CombinedOutput()
		b, _ := os.ReadFile(filepath.Join(dir, x.name))
		if (err == nil) != x.whole || (string(b) == "abcd") != x.whole {
			t.Errorf("%s: %v %s, and it holds %q", x.name, err, out, b)
		}
		if _, err := os.Stat(filepath.Join(dir, ".new")); err == nil {
			t.Errorf("%s: half a file stays", x.name)
		}
	}
}
