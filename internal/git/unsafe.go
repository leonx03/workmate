package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/leonx03/workmate/internal/inorder"
	"github.com/leonx03/workmate/internal/wire"
)

// Unsaved is work that is only in this folder.
type Unsaved struct {
	Changed int  `json:"changed,omitempty"` // files that are not in a commit
	Commits int  `json:"commits,omitempty"` // that no remote has
	Alone   bool `json:"alone,omitempty"`   // there is no remote at all

	// Skipped names the filters that only the folder names. They were not started, so
	// Changed can be too high.
	Skipped string `json:"skipped,omitempty"`
}

// Unsafe counts what would be lost with a repository, a worktree, or a folder
// in one. It counts by what is known here and asks no server.
func Unsafe(ctx context.Context, folder string) (Unsaved, error) {
	var out Unsaved
	var err error
	if out.Changed, out.Skipped, err = changed(ctx, folder); err != nil {
		return out, err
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

// changed counts the files in a folder that are in no commit. The count can be too
// high by the filters that were skipped, and it is never too low.
func changed(ctx context.Context, folder string) (n int, skipped string, err error) {
	found, err := look(ctx, folder, false)
	if err != nil || len(found.changes) == 0 {
		return 0, "", err
	}
	return len(found.changes), strings.Join(found.skipped, ", "), nil
}

// maxAhead is how many branches Only names.
const maxAhead = 50

// OnlyHere tells what no remote has of a repository. It counts by what is known
// here and asks no server. A commit on two branches counts for both.
func OnlyHere(ctx context.Context, folder string) (out wire.Only, err error) {
	if out.Files, out.Skipped, err = changed(ctx, folder); err != nil {
		return out, err
	}
	refs, err := run(ctx, folder, "for-each-ref", "--format=%(objectname) %(refname:strip=2)", "refs/heads")
	if err != nil {
		return out, err
	}
	heads := strings.Split(refs, "\n")
	args := []string{"rev-list", "--parents", "--branches"}
	if Branch(ctx, folder) == "" {
		if at, err := run(ctx, folder, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
			heads, args = append(heads, at+" "), append(args, at)
		}
	}
	graph, err := run(ctx, folder, append(args, "--not", "--remotes")...)
	if err != nil {
		return out, err
	}
	parents := map[string][]string{} // of the commits that no remote has
	for _, l := range strings.Split(graph, "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			parents[f[0]] = f[1:]
		}
	}
	for _, h := range heads {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		at, name, _ := strings.Cut(h, " ")
		seen, todo := map[string]bool{}, []string{at}
		for len(todo) > 0 {
			c := todo[len(todo)-1]
			todo = todo[:len(todo)-1]
			if up, in := parents[c]; in && !seen[c] {
				seen[c] = true
				todo = append(todo, up...)
			}
		}
		if len(seen) > 0 {
			out.Branches = append(out.Branches, wire.Ahead{Name: name, Commits: len(seen)})
		}
	}
	inorder.SortStable(out.Branches, func(a, b wire.Ahead) int { return b.Commits - a.Commits })
	if out.More = max(0, len(out.Branches)-maxAhead); out.More > 0 {
		out.Branches = out.Branches[:maxAhead]
	}
	return out, nil
}

// Linked tells where a repository is linked to: the ones on GitHub, or else the
// address of another place, without a sign-in. Unsent is that it has one on
// GitHub, and no branch of that is known here. With an error git cannot read it,
// or not in time, and then nobody knows.
func Linked(ctx context.Context, dir string) (repos []string, elsewhere string, unsent bool, err error) {
	list, err := run(ctx, dir, "remote", "-v")
	if err != nil {
		return nil, "", false, err
	}
	known := false
	for _, l := range strings.Split(list, "\n") {
		name, address, ok := strings.Cut(l, "\t")
		if !ok {
			continue
		}
		address = strings.TrimSuffix(strings.TrimSuffix(address, " (fetch)"), " (push)")
		m := onGitHub.FindStringSubmatch(address)
		if m == nil {
			if elsewhere == "" {
				if elsewhere = plain(address); elsewhere == "" {
					elsewhere = "an address that Workmate cannot show without its sign-in"
				}
			}
			continue
		}
		if !slices.Contains(repos, m[1]) {
			repos = append(repos, m[1])
		}
		if !known {
			ref, err := run(ctx, dir, "for-each-ref", "--count=1", "--format=%(refname)", "refs/remotes/"+name+"/")
			known = err != nil || ref != ""
		}
	}
	if len(repos) > 0 {
		elsewhere = ""
	}
	return repos, elsewhere, len(repos) > 0 && !known, nil
}
