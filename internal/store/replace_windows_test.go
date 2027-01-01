package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// opens has a file open as a program that lets nobody replace it meanwhile.
func opens(t *testing.T, path string) func() {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { windows.CloseHandle(h) }
}

// TestAFileThatIsOpen: a virus scanner that looks at the settings for a moment does not cost a
// change of them. If it lasts, what was there stays, and the error says what is in the way.
func TestAFileThatIsOpen(t *testing.T) {
	t.Cleanup(func() { pause = time.Sleep })
	for name, x := range map[string]struct {
		readOnly bool
		closes   int // at which pause the other program is done
		pauses   int
		says     string
	}{
		"for a moment":  {closes: 3, pauses: 3},
		"all the time":  {pauses: 8, says: "config.json could not be replaced, probably because another program has it open"},
		"and read-only": {readOnly: true, pauses: 0, says: "Access is denied"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.json")
			if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			if x.readOnly {
				if err := os.Chmod(path, 0o400); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(path, 0o600) })
			}
			closes, pauses, all := opens(t, path), 0, time.Duration(0)
			pause = func(d time.Duration) {
				all += d
				if pauses++; pauses == x.closes {
					closes()
				}
			}
			err := WriteFile(path, []byte("new"))
			if x.closes == 0 {
				closes()
			}
			want := "new"
			if x.says != "" {
				want = "old"
				if err == nil || !strings.Contains(err.Error(), x.says) || !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
					t.Errorf("it says %v", err)
				}
			} else if err != nil {
				t.Error(err)
			}
			if b, err := os.ReadFile(path); string(b) != want {
				t.Errorf("the file has %q, %v", b, err)
			}
			if pauses != x.pauses || all > 2*time.Second {
				t.Errorf("%d pauses, %v in all", pauses, all)
			}
			if left, _ := filepath.Glob(filepath.Join(dir, ".new-*")); len(left) > 0 {
				t.Errorf("there is still %q", left)
			}
		})
	}
}
