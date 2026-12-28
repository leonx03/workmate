// Green says whether the checks were green already for exactly the files of a commit of
// main, in a run for a pull request:
//
//	go run ./check/green OWNER/REPO COMMIT
//
// It prints run=NUMBER for that run, or nothing. Then all has to run. It never fails: a
// question that got no answer is a reason to run all, and it says so.
//
// What a pull request tests is a commit that GitHub makes: the merge of its head into main
// as it was then. That is not the commit that comes on main, but often it has the same
// files. The run of a pull request leaves the name of its commit behind. By itself
// that name proves nothing: GitHub is asked which files are in it, and whose merge
// it is.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// workflow is the only one whose result counts, and mark is how the name begins of what its
// runs for a pull request leave behind. The rest of that name is the commit that they tested.
const workflow, mark = "build.yml", "tested-"

// ask puts one question about the repository to GitHub.
type ask func(path string, answer any) error

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "green: which repository, and which commit?")
		os.Exit(2)
	}
	repo := os.Args[1]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	run, err := green(repo, os.Args[2], func(path string, answer any) error {
		out, err := exec.CommandContext(ctx, "gh", "api", "repos/"+repo+"/"+path).Output()
		if err != nil {
			return fmt.Errorf("GitHub, about %s: %w", path, err)
		}
		return json.Unmarshal(out, answer)
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "::notice::All checks run: %v\n", err)
		return
	}
	fmt.Fprintf(os.Stderr, "::notice::These files were green already, so the programs are only built: https://github.com/%s/actions/runs/%d\n", repo, run)
	fmt.Printf("run=%d\n", run)
}

// commit is what has to be the same: the tree is the name of all files with what is in them.
type commit struct {
	SHA     string
	Tree    struct{ SHA string }
	Parents []struct{ SHA string }
}

var whole = regexp.MustCompile(`^[0-9a-f]{40}$`)

// merge looks up a commit that brings one head into main.
func merge(ask ask, sha string) (c commit, err error) {
	if !whole.MatchString(sha) {
		return c, fmt.Errorf("%q is not the full name of a commit", sha)
	}
	if err := ask("git/commits/"+sha, &c); err != nil {
		return c, err
	}
	if c.SHA != sha || !whole.MatchString(c.Tree.SHA) {
		return c, fmt.Errorf("GitHub does not say what is in %s", sha)
	}
	if len(c.Parents) != 2 || !whole.MatchString(c.Parents[1].SHA) {
		return c, fmt.Errorf("%s is not the merge of a pull request", sha)
	}
	return c, nil
}

// green gives the run that was green for the files of this commit, or says why there is none.
func green(repo, sha string, ask ask) (int64, error) {
	now, err := merge(ask, sha)
	if err != nil {
		return 0, err
	}
	head := now.Parents[1].SHA
	var runs struct {
		List []struct {
			ID                              int64
			Event, Status, Conclusion, Path string
			Head                            string `json:"head_sha"`
			From                            struct {
				Full string `json:"full_name"`
			} `json:"head_repository"`
		} `json:"workflow_runs"`
	}
	if err := ask("actions/workflows/"+workflow+"/runs?event=pull_request&status=success&per_page=100&head_sha="+head, &runs); err != nil {
		return 0, err
	}
	for _, r := range runs.List {
		if r.Event != "pull_request" || r.Status != "completed" || r.Conclusion != "success" || r.Head != head ||
			r.Path != ".github/workflows/"+workflow || r.From.Full != repo {
			continue
		}
		var left struct{ Artifacts []struct{ Name string } }
		if err := ask(fmt.Sprintf("actions/runs/%d/artifacts?per_page=100", r.ID), &left); err != nil {
			return 0, err
		}
		for _, a := range left.Artifacts {
			name, ok := strings.CutPrefix(a.Name, mark)
			if !ok {
				continue
			}
			was, err := merge(ask, name)
			if err != nil {
				return 0, err
			}
			if was.Parents[1].SHA == head && was.Tree.SHA == now.Tree.SHA {
				return r.ID, nil
			}
		}
	}
	return 0, errors.New("no run for a pull request was green with exactly these files")
}
