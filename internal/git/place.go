package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Aside is where something for a new folder is made, before it gets its place: in the
// folder around it, so on the same disk, and where no session looks.
func Aside(folder, name string) string { return filepath.Join(folder, Dir, name) }

// Move gives a folder that was made aside its place, in one step. It writes over nothing,
// also not over an empty folder.
func Move(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return ErrTaken
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	err := move(from, to)
	if err == nil {
		return nil
	}
	if _, look := os.Lstat(to); look == nil {
		return ErrTaken
	}
	return whyNot(err)
}

// Untouched reports whether a folder holds what Begin made of an empty one, and nothing
// that somebody did since: no file, no other commit, branch or stash, also none that only
// git remembers, nothing that waits for a commit, no copy of a session and no address.
// What it cannot tell counts as touched.
func Untouched(ctx context.Context, dir, branch, commit string) bool {
	in, err := os.ReadDir(dir)
	if err != nil || len(in) != 1 || in[0].Name() != ".git" || !in[0].IsDir() || branch == "" || commit == "" {
		return false
	}
	for args, want := range map[string]string{
		"for-each-ref --format=%(refname)=%(objectname)": "refs/heads/" + branch + "=" + commit,
		"symbolic-ref HEAD":         "refs/heads/" + branch,
		"rev-list --all --reflog":   commit,
		"ls-tree " + commit:         "",
		"ls-files --stage":          "",
		"worktree list --porcelain": "",
		"config --local --name-only --get-regexp ^(remote|branch|include|includeif|submodule)\\.": "",
	} {
		got, err := run(ctx, dir, strings.Fields(args)...)
		if strings.HasPrefix(args, "worktree") {
			if strings.Count(got, "worktree ") != 1 {
				return false
			}
			continue
		}
		if f := (*failure)(nil); strings.HasPrefix(args, "config") && errors.As(err, &f) && f.text == "" { // nothing was found
			err = nil
		}
		if err != nil || strings.TrimSpace(got) != want {
			return false
		}
	}
	// What was added and taken back is in no name any more, but it is still there.
	held, err := run(ctx, dir, "count-objects", "-v")
	if err != nil {
		return false
	}
	objects := 0
	for l := range strings.Lines(held) {
		if name, n, _ := strings.Cut(strings.TrimSpace(l), ": "); name == "count" || name == "in-pack" {
			i, err := strconv.Atoi(n)
			if err != nil {
				return false
			}
			objects += i
		}
	}
	return objects <= 2 // the commit, and that nothing is in it
}

// Away removes a folder that was made aside, with all that is in it.
func Away(path string) error { return away(path) }
