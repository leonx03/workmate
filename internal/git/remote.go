package git

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// signedIn lets git sign in to GitHub for one command. The token goes along in
// the environment, so it is not in the list of programs and in no file.
func signedIn(token string) []string {
	if token == "" {
		return nil
	}
	return []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.https://github.com/.extraHeader",
		"GIT_CONFIG_VALUE_0=Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))}
}

// Inside reports whether a folder is a repository or somewhere in one.
func Inside(ctx context.Context, folder string) bool {
	_, err := run(ctx, folder, "rev-parse", "--git-dir")
	return err == nil
}

// Clone gets a repository and puts it at path, which must not be there yet or
// be empty. It is made at temp first, so half a clone never shows.
func Clone(ctx context.Context, url, temp, path, token string) error {
	if err := os.RemoveAll(temp); err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	if err := os.MkdirAll(filepath.Dir(temp), 0o755); err != nil {
		return err
	}
	if _, err := runWith(ctx, signedIn(token), filepath.Dir(temp), "clone", "--quiet", "--no-recurse-submodules", "--", url, temp); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("there is something else at " + path)
	}
	return os.Rename(temp, path)
}

// Fetch gets the newest branches of a repository. No file and no branch of
// the person changes. The address is not taken from the settings in the
// repository.
func Fetch(ctx context.Context, folder, url, token string) error {
	env := signedIn(token)
	if _, err := runWith(ctx, env, folder, "-c", "gc.auto=0", "-c", "maintenance.auto=false", "fetch", "--quiet", "--no-tags",
		"--no-write-fetch-head", "--no-recurse-submodules", "--", url, "+refs/heads/*:refs/remotes/origin/*"); err != nil {
		return err
	}
	out, err := runWith(ctx, env, folder, "ls-remote", "--symref", "--", url, "HEAD")
	if err != nil {
		return err
	}
	for _, l := range strings.Split(out, "\n") {
		if ref, ok := strings.CutPrefix(l, "ref: refs/heads/"); ok {
			name, _, _ := strings.Cut(ref, "\t")
			_, err = run(ctx, folder, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/"+name)
			return err
		}
	}
	return nil
}

// Newest names the commit at which new work starts: the default branch as it
// was on GitHub at the last fetch, or else the current one of the clone.
func Newest(ctx context.Context, folder string) (string, error) {
	for _, name := range []string{"refs/remotes/origin/HEAD", "HEAD"} {
		if ok, err := has(ctx, folder, name); err != nil {
			return "", err
		} else if ok {
			return name, nil
		}
	}
	return "", errors.New("this repository has no commit yet")
}

// Start makes a branch for a session, if it is not there yet.
func Start(ctx context.Context, folder, branch, at string) error {
	if HasBranch(ctx, folder, branch) {
		return nil
	}
	_, err := run(ctx, folder, "branch", "--no-track", "--", branch, at)
	return err
}
