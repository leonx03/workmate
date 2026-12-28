package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only a folder in which nobody did anything may go, whatever somebody did there.
func TestUntouched(t *testing.T) {
	git := gitFor(t)
	for what, does := range map[string]func(dir string){
		"nothing": nil,
		"a look": func(dir string) {
			git(dir, "status")
			git(dir, "log")
			git(dir, "update-index", "--force-untracked-cache")
		},
		"a file":                  func(dir string) { put(t, dir, map[string]string{"is.txt": "x"}) },
		"a file that git ignores": func(dir string) { put(t, dir, map[string]string{"is.txt": "x", ".git/info/exclude": "is.txt"}) },
		"an empty folder":         func(dir string) { os.Mkdir(filepath.Join(dir, "in"), 0o755) },
		"another commit":          func(dir string) { git(dir, "commit", "--allow-empty", "-m", "x") },
		"another branch":          func(dir string) { git(dir, "branch", "x") },
		"a tag":                   func(dir string) { git(dir, "tag", "x") },
		"an address":              func(dir string) { git(dir, "remote", "add", "origin", "https://github.com/me/shop.git") },
		"a commit that was taken back": func(dir string) {
			git(dir, "commit", "--allow-empty", "-m", "x")
			git(dir, "reset", "--hard", "HEAD~1")
		},
		"a branch that was taken away": func(dir string) {
			git(dir, "switch", "-c", "x")
			git(dir, "commit", "--allow-empty", "-m", "x")
			git(dir, "switch", "main")
			git(dir, "branch", "-D", "x")
		},
		"a file that waits for a commit": func(dir string) {
			put(t, dir, map[string]string{"is.txt": "x"})
			git(dir, "add", "is.txt")
			os.Remove(filepath.Join(dir, "is.txt"))
		},
		"a file that was added and taken back": func(dir string) {
			put(t, dir, map[string]string{"is.txt": "x"})
			git(dir, "add", "is.txt")
			git(dir, "rm", "-q", "-f", "is.txt")
		},
		"a stash": func(dir string) {
			put(t, dir, map[string]string{"is.txt": "x"})
			git(dir, "stash", "-u")
		},
		"a copy of a session": func(dir string) {
			git(dir, "worktree", "add", "--detach", filepath.Join(t.TempDir(), "copy"))
		},
		"what waits is only in the index": func(dir string) {
			git(dir, "update-index", "--add", "--cacheinfo", "160000,"+strings.TrimSpace(git(dir, "rev-parse", "HEAD"))+",in")
		},
		"a file that is to come": func(dir string) {
			put(t, dir, map[string]string{"is.txt": "x"})
			git(dir, "add", "-N", "is.txt")
			os.Remove(filepath.Join(dir, "is.txt"))
		},
		"a hook":                func(dir string) { put(t, dir, map[string]string{".git/hooks/pre-commit": "x"}) },
		"a hook that changed":   func(dir string) { put(t, dir, map[string]string{".git/hooks/one.sample": "mine"}) },
		"a hook that is gone":   func(dir string) { os.Remove(filepath.Join(dir, ".git", "hooks", "one.sample")) },
		"a folder with hooks":   func(dir string) { git(dir, "config", "core.hooksPath", "x") },
		"a setting":             func(dir string) { git(dir, "config", "user.name", "x") },
		"what git ignores":      func(dir string) { put(t, dir, map[string]string{".git/info/exclude": "x"}) },
		"a note in .git":        func(dir string) { put(t, dir, map[string]string{".git/is.txt": "x"}) },
		"a file at the objects": func(dir string) { put(t, dir, map[string]string{".git/objects/is.txt": "x"}) },
		"no branch any more":    func(dir string) { git(dir, "checkout", "--detach") },
		"no git any more":       func(dir string) { os.RemoveAll(filepath.Join(dir, ".git")) },
		"it is gone":            func(dir string) { os.RemoveAll(dir) },
	} {
		t.Run(what, func(t *testing.T) {
			top := t.TempDir()
			dir, temp := filepath.Join(top, "new"), filepath.Join(top, "temp")
			os.Mkdir(dir, 0o755)
			g, err := Look(t.Context(), dir, top, sorts)
			if err != nil {
				t.Fatal(err)
			}
			_, branch, err := Begin(t.Context(), dir, temp, g.Mark, nil, sorts)
			if err != nil {
				t.Fatal(err)
			}
			if branch != "main" {
				git(dir, "branch", "main") // the setting of this computer
			}
			put(t, dir, map[string]string{".git/hooks/one.sample": "x"}) // as git itself can give one
			print, err := Print(dir)
			if err != nil {
				t.Fatal(err)
			}
			if does != nil {
				does(dir)
			}
			if got, want := Untouched(t.Context(), dir, print), what == "nothing" || what == "a look"; got != want {
				t.Errorf("%v", got)
			}
			if Untouched(t.Context(), dir, "") {
				t.Error("without a print nobody knows what was made")
			}
		})
	}
}
