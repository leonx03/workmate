package kinds

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestPathsWithCommas: a comma stands between two paths or in the name of one. Each way to
// read a word counts.
func TestPathsWithCommas(t *testing.T) {
	dir := t.TempDir()
	w := Where{Dir: dir, Inside: func(p string) bool {
		rel, err := filepath.Rel(dir, p)
		return err == nil && filepath.IsLocal(rel) && !slices.ContainsFunc([]string{"a,b", "c,,d", ",e", "f,"}, func(shut string) bool {
			return rel == shut || strings.HasPrefix(rel, shut+string(filepath.Separator))
		})
	}}
	full := filepath.ToSlash(dir)
	for command, ok := range map[string]bool{
		"cat a,b/x": false, "cat x,a,b/y": false, "cat a,b/x,y": false, "cat --file=a,b/x": false, "cat -fa,b": false, "cat c,,d/x": false, "cat ,e/x": false, "ls f,": false, "cat x,,e/y": false, "cat '" + full + "/a,b/x'": false, "cat y,'" + full + "/a,b/x'": false,
		"cat a b": true, "cat a,c": true, "cat x,y/z,b": true, "cat '" + full + "/x','" + full + "/y'": true, "git log --format=%h,%an,%s": true, "cat https://a.example.com/a,b": true,
		"cat " + strings.Repeat("x,", 15) + "x": true, "cat " + strings.Repeat("x,", 200) + "x": false,
	} {
		for _, power := range []bool{false, true} {
			if power && strings.Contains(command, "%") {
				continue // that is not read there
			}
			if w.Power = power; (Of(command, w) != nil) != ok {
				t.Errorf("PowerShell %v on %s: %q: %s", power, runtime.GOOS, Of(command, w), command[:min(len(command), 60)])
			}
		}
	}
}
