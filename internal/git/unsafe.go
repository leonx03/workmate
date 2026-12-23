package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Unsaved is work that is only in this folder.
type Unsaved struct {
	Changed int  `json:"changed,omitempty"` // files that are not in a commit
	Commits int  `json:"commits,omitempty"` // that no remote has
	Alone   bool `json:"alone,omitempty"`   // there is no remote at all
}

// Unsafe counts what would be lost with a repository, a worktree, or a folder
// in one. It counts by what is known here and asks no server.
func Unsafe(ctx context.Context, folder string) (Unsaved, error) {
	var out Unsaved
	changed, err := run(ctx, folder, "status", "--porcelain", "--untracked-files=all", "--", ".")
	if err != nil {
		return out, err
	}
	if changed != "" {
		out.Changed = strings.Count(strings.TrimRight(changed, "\n"), "\n") + 1
	}
	if _, err := os.Lstat(filepath.Join(folder, ".git")); err != nil {
		return out, nil // a part of a repository, which keeps the commits
	}
	dirs, err := run(ctx, folder, "rev-parse", "--absolute-git-dir", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return out, err
	}
	if own, common, _ := strings.Cut(strings.TrimSpace(dirs), "\n"); filepath.Clean(own) != filepath.Clean(strings.TrimSpace(common)) {
		return out, nil // a worktree: the same
	}
	remotes, err := run(ctx, folder, "remote")
	if err != nil {
		return out, err
	}
	n, err := run(ctx, folder, "rev-list", "--count", "--all", "--not", "--remotes")
	if err != nil {
		return out, err
	}
	if out.Commits, err = strconv.Atoi(strings.TrimSpace(n)); err != nil {
		return out, errors.New("git gave no number")
	}
	out.Alone = strings.TrimSpace(remotes) == "" && out.Commits > 0
	return out, nil
}
