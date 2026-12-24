package agent

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

// A pattern can look in another folder than the one that it is given.
func TestWhereAPatternLooks(t *testing.T) {
	home := t.TempDir()
	dir, other := filepath.Join(home, "work"), filepath.Join(home, "other")
	for pattern, want := range map[string]string{
		filepath.ToSlash(other) + "/**/*.go": other,
		filepath.ToSlash(other) + "/x.go":    other,
		"../other/*":                         other,
		"~/x/*":                              "",
		"*/../../x":                          "",
		"{a,../../x}":                        "",
	} {
		in, _ := json.Marshal(map[string]string{"pattern": pattern})
		if got := action("Glob", in, dir); got.Far != want || len(got.Paths) > 0 {
			t.Errorf("%s: %+v, want %q", pattern, got, want)
		}
	}
	in, _ := json.Marshal(map[string]string{"pattern": "**/*.go"})
	if got := action("Glob", in, dir); got.Far != "" || len(got.Paths) != 1 || got.Paths[0] != dir {
		t.Errorf("%+v", got)
	}
}
