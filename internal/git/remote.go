package git

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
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

// linkRefs is where the branches of a repository are while Workmate looks whether
// it goes with a folder. wasRefs keeps what no other name leads to any more.
const (
	linkRefs = "refs/workmate/link/"
	wasRefs  = "refs/workmate/was/"
	origins  = "refs/remotes/origin/"
)

// Refs lists the branches and tags of a repository at an address, without
// getting it.
func Refs(ctx context.Context, dir, url, token string) (map[string]string, error) {
	list, err := runWith(ctx, signedIn(token), dir, "ls-remote", "--", url)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, l := range strings.Split(list, "\n") {
		if id, name, ok := strings.Cut(l, "\t"); ok && name != "HEAD" && !strings.HasSuffix(name, "^{}") {
			out[name] = id
		}
	}
	return out, nil
}

// Fit is how a repository goes with a folder that has git.
type Fit struct {
	Empty  bool              // there is nothing in it
	Shared bool              // they have a commit in common
	Heads  map[string]string // its branches, by name
	Head   string            // the default one
}

// Compare gets a repository, and looks how it goes with the one in a folder. No
// file, branch or setting of the folder changes. The commits come along, and
// their names go away again.
func Compare(ctx context.Context, folder, url, token string) (out Fit, err error) {
	if err := dropRefs(ctx, folder, linkRefs); err != nil { // of a time that broke off
		return out, err
	}
	refs, err := Refs(ctx, folder, url, token)
	if err != nil {
		return out, err
	}
	if len(refs) == 0 {
		return Fit{Empty: true}, nil
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		if e := dropRefs(clean, folder, linkRefs); err == nil {
			err = e
		}
	}()
	if _, err := runWith(ctx, signedIn(token), folder, "-c", "gc.auto=0", "-c", "maintenance.auto=false", "fetch", "--quiet", "--no-tags",
		"--no-write-fetch-head", "--no-recurse-submodules", "--", url, "+refs/heads/*:"+linkRefs+"*"); err != nil {
		return out, err
	}
	if out.Heads, err = refsIn(ctx, folder, linkRefs); err != nil {
		return out, err
	}
	head, err := runWith(ctx, signedIn(token), folder, "ls-remote", "--symref", "--", url, "HEAD")
	if err != nil {
		return out, err
	}
	for _, l := range strings.Split(head, "\n") {
		if ref, ok := strings.CutPrefix(l, "ref: refs/heads/"); ok {
			out.Head, _, _ = strings.Cut(ref, "\t")
		}
	}
	// Who has a commit in common also has the first one before it in common.
	theirs, err := run(ctx, folder, "rev-list", "--max-parents=0", "--glob="+linkRefs+"*")
	if err != nil {
		return out, err
	}
	args := []string{"rev-list", "--max-parents=0", "--branches"}
	if ok, err := has(ctx, folder, "HEAD"); err != nil {
		return out, err
	} else if ok {
		args = append(args, "HEAD")
	}
	ours, err := run(ctx, folder, args...)
	out.Shared = slices.ContainsFunc(strings.Fields(ours), func(c string) bool { return slices.Contains(strings.Fields(theirs), c) })
	return out, err
}

// refsIn lists the names under a prefix, without that. One that only leads to
// another one is not among them.
func refsIn(ctx context.Context, dir, prefix string) (map[string]string, error) {
	list, err := run(ctx, dir, "for-each-ref", "--format=%(objectname) %(refname) %(symref)", prefix)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, l := range strings.Split(list, "\n") {
		if f := strings.Fields(l); len(f) == 2 {
			out[strings.TrimPrefix(f[1], prefix)] = f[0]
		}
	}
	return out, nil
}

func dropRefs(ctx context.Context, dir, prefix string) error {
	old, err := refsIn(ctx, dir, prefix)
	if err != nil || len(old) == 0 {
		return err
	}
	return changeRefs(ctx, dir, prefix, old, nil)
}

// changeRefs puts other names under a prefix, all at once.
func changeRefs(ctx context.Context, dir, prefix string, old, now map[string]string) error {
	var gone, made strings.Builder
	for n := range old {
		if now[n] == "" {
			gone.WriteString("delete " + prefix + n + "\n")
		}
	}
	for _, n := range slices.Sorted(maps.Keys(now)) {
		made.WriteString("update " + prefix + n + " " + now[n] + "\n")
	}
	if feed(ctx, dir, strings.NewReader(gone.String()+made.String()), "update-ref", "--no-deref", "--stdin") == nil {
		return nil
	}
	// Git cannot put a/b in the place of a in one step.
	if err := feed(ctx, dir, strings.NewReader(gone.String()), "update-ref", "--no-deref", "--stdin"); err != nil {
		return err
	}
	return feed(ctx, dir, strings.NewReader(made.String()), "update-ref", "--no-deref", "--stdin")
}

// Origin tells which repository on GitHub origin is, and whether it leads to a
// place elsewhere, also only for pushing.
func Origin(ctx context.Context, dir string) (repo string, elsewhere bool) {
	list, _ := run(ctx, dir, "config", "--local", "--get-regexp", `^remote\.origin\.(url|pushurl)$`)
	for _, l := range strings.Split(list, "\n") {
		_, address, ok := strings.Cut(l, " ")
		if !ok {
			continue
		}
		if m := onGitHub.FindStringSubmatch(address); m == nil {
			elsewhere = true
		} else if repo == "" {
			repo = m[1]
		}
	}
	return repo, elsewhere
}

// Point makes origin lead to a repository, of which these are the branches. What
// was known of the one before goes, and its commits stay. If it breaks off, the
// folder has either the old address, none, or the new one. No file and no branch
// of the person changes.
func Point(ctx context.Context, folder, url string, heads map[string]string, head string) error {
	old, err := refsIn(ctx, folder, origins)
	if err != nil {
		return err
	}
	// Also with the same address: that can be another repository by now.
	if err := keepOnly(ctx, folder, old, heads); err != nil {
		return err
	}
	if now, _ := run(ctx, folder, "config", "--local", "--get-all", "remote.origin.url"); now != url {
		if err := Unpoint(ctx, folder); err != nil {
			return err
		}
	}
	if head = strings.TrimSpace(head); heads[head] == "" {
		head = ""
	}
	if head == "" {
		run(ctx, folder, "symbolic-ref", "--delete", origins+"HEAD") // there may be none
	}
	if err := changeRefs(ctx, folder, origins, old, heads); err != nil {
		return err
	}
	if head != "" {
		if _, err := run(ctx, folder, "symbolic-ref", origins+"HEAD", origins+head); err != nil {
			return err
		}
	}
	if _, err := run(ctx, folder, "config", "--local", "--replace-all", "remote.origin.fetch", "+refs/heads/*:"+origins+"*"); err != nil {
		return err
	}
	_, err = run(ctx, folder, "config", "--local", "--replace-all", "remote.origin.url", url)
	return err
}

// Unpoint takes the address of origin away.
func Unpoint(ctx context.Context, folder string) error {
	if list, _ := run(ctx, folder, "config", "--local", "--get-regexp", `^remote\.origin\.`); list == "" {
		return nil
	}
	_, err := run(ctx, folder, "config", "--local", "--remove-section", "remote.origin")
	return err
}

// keepOnly gives a name of its own to each commit of the repository before that
// no other name leads to. Git removes such commits after some weeks.
func keepOnly(ctx context.Context, folder string, old, now map[string]string) error {
	if len(old) == 0 {
		return nil
	}
	var known strings.Builder
	for _, id := range now {
		known.WriteString("^" + id + "\n")
	}
	var b bytes.Buffer
	if err := feedWith(ctx, nil, folder, strings.NewReader(known.String()), &b, "rev-list", "--glob="+origins+"*", "--not", "--branches", "--tags", "--stdin"); err != nil {
		return err
	}
	only, keep := map[string]bool{}, map[string]string{}
	for _, id := range strings.Fields(b.String()) {
		only[id] = true
	}
	for _, id := range old {
		if only[id] {
			keep[id] = id
		}
	}
	if len(keep) == 0 {
		return nil
	}
	return changeRefs(ctx, folder, wasRefs, nil, keep)
}
