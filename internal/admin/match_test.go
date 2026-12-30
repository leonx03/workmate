package admin

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMarked(t *testing.T) {
	one, two := MarkOf([]byte("helper 1")), MarkOf([]byte("helper 2"))
	for name, c := range map[string]struct {
		app string
		ok  bool
	}{
		"names it":       {"\x00app" + one + "app", true},
		"names it twice": {one + "\x00" + one, true},
		"names two":      {one + "\x00" + two, false},
		"names none":     {"app " + markIs + " app", false},
		"cut off":        {one[:len(one)-1] + "\x00", false},
	} {
		sum, err := Marked([]byte(c.app))
		if (err == nil) != c.ok || c.ok && markIs+sum != one {
			t.Errorf("%s: %q, %v", name, sum, err)
		}
	}
}

func TestOnlyTheHelperOfThisApp(t *testing.T) {
	file := filepath.Join(t.TempDir(), "workmate-admin.exe")
	mark := MarkOf([]byte("helper 1"))
	if _, err := matching(file, mark); err == nil || !strings.Contains(err.Error(), "is not in the folder") {
		t.Errorf("without a helper: %v", err)
	}
	if err := os.WriteFile(file, []byte("helper 1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if b, err := matching(file, mark); err != nil || string(b) != "helper 1" {
		t.Errorf("its own: %q, %v", b, err)
	}
	if _, err := matching(file, MarkOf([]byte("helper 2"))); !errors.Is(err, ErrNoMatch) {
		t.Errorf("another one: %v", err)
	}
	if _, err := matching(file, ""); !errors.Is(err, ErrNoMark) {
		t.Errorf("a build without a mark: %v", err)
	}
}
