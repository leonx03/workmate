package git

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Inside reports whether a folder is a repository or somewhere in one.
func Inside(ctx context.Context, folder string) bool {
	_, err := run(ctx, folder, "rev-parse", "--git-dir")
	return err == nil
}

var (
	// ErrFull says that there is no room for a clone.
	ErrFull = errors.New("the disk is full")
	// ErrTaken says that something else came at the place of a clone.
	ErrTaken = errors.New("there is something else at its place")
)

// BadName is the first file name in a repository that this system cannot have.
type BadName struct{ Name string }

func (b *BadName) Error() string {
	return "it holds a file name that this system cannot have: " + b.Name
}

var (
	full    = regexp.MustCompile(`(?i)no space left on device|not enough space on the disk|disk quota exceeded`)
	badName = regexp.MustCompile(`^error: invalid path '(.+)'$|^(?:error|fatal): (?:unable to create file|cannot create directory at|cannot stat) '?(.+?)'?: (?i:invalid argument|file ?name too long|illegal byte sequence)$`)
)

// whyNot finds in what git says whether it is this disk or this system that cannot
// have a clone. What the other side tells of itself does not count.
func whyNot(err error) error {
	for l := range strings.Lines(err.Error()) {
		l = strings.TrimPrefix(strings.TrimSpace(l), "git: ")
		if strings.HasPrefix(l, "remote:") {
			continue
		}
		if full.MatchString(l) {
			return ErrFull
		}
		if m := badName.FindStringSubmatch(l); m != nil {
			return &BadName{m[1] + m[2]}
		}
	}
	return err
}

// away removes a folder. On Windows a program that was just ended can hold a file
// in it for a moment more.
func away(path string) (err error) {
	for wait := 10 * time.Millisecond; ; wait *= 2 {
		if err = os.RemoveAll(path); err == nil || wait > 2*time.Second {
			return err
		}
		time.Sleep(wait)
	}
}

// Clone gets a repository and puts it at path, which must not be there yet or
// be empty. It is made at temp first, so half a clone never shows. It takes as long
// as something moves. However it ends, nothing of it goes on or stays at temp.
func Clone(ctx context.Context, url, temp, path, token string) error {
	clears := func() error {
		if err := straightTo(temp); err != nil {
			return err
		}
		return away(temp)
	}
	if err := clears(); err != nil {
		return err
	}
	defer clears()
	if err := os.MkdirAll(filepath.Dir(temp), 0o755); err != nil {
		return whyNot(err)
	}
	if err := asLongAs(ctx, signedIn(token), filepath.Dir(temp), nil, true, "clone", "--progress", "--no-recurse-submodules", "--", url, temp); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return whyNot(err)
	}
	// Getting it can take hours, so anything can be at that place by now.
	if st, err := os.Lstat(path); err == nil && (!st.IsDir() || syscall.Rmdir(path) != nil) { // that takes only an empty one
		return ErrTaken
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	err := move(temp, path)
	if _, look := os.Lstat(path); err != nil && look == nil {
		return ErrTaken
	}
	return err
}

// Fetch gets the newest branches of a repository. No file and no branch of
// the person changes. Neither the address nor anything else is taken from the
// settings in the repository.
func Fetch(ctx context.Context, folder, temp, url, token string) error {
	a, done, err := besides(ctx, folder, temp, url, token)
	if err != nil {
		return err
	}
	defer done()
	heads, head, err := a.fetch(ctx, folder, url)
	if err != nil {
		return err
	}
	old, err := refsIn(ctx, folder, origins)
	if err != nil {
		return err
	}
	// A branch that is gone there stays known, unless its name is in the way: git
	// cannot have both a and a/b.
	above := func(n string) (out []string) {
		for i, c := range n {
			if c == '/' {
				out = append(out, n[:i])
			}
		}
		return out
	}
	taken := map[string]bool{}
	for n := range heads {
		for _, up := range above(n) {
			taken[up] = true
		}
	}
	gone, now := map[string]string{}, map[string]string{}
	for n, id := range old {
		if taken[n] || slices.ContainsFunc(above(n), func(up string) bool { return heads[up] != "" }) {
			gone[n] = id
		}
	}
	for n, id := range heads {
		if old[n] != id {
			now[n] = id
		}
	}
	if err := keepOnly(ctx, folder, gone, heads); err != nil {
		return err
	}
	if len(gone)+len(now) > 0 {
		if err := changeRefs(ctx, folder, origins, gone, now); err != nil {
			return err
		}
	}
	if head != "" {
		_, err = run(ctx, folder, "symbolic-ref", origins+"HEAD", origins+head)
	}
	return err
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

// wasRefs keeps what no other name leads to any more.
const (
	wasRefs = "refs/workmate/was/"
	origins = "refs/remotes/origin/"
)

// Refs lists the branches and tags of a repository at an address, without
// getting it.
func Refs(ctx context.Context, dir, url, token string) (map[string]string, error) {
	return refsAt(ctx, dir, signedIn(token), url)
}

func refsAt(ctx context.Context, dir string, env []string, url string) (map[string]string, error) {
	list, err := runWith(ctx, env, dir, "ls-remote", "--", url)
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
// file, branch or setting of the folder changes, and its settings do not count.
// Only the commits come along.
func Compare(ctx context.Context, folder, temp, url, token string) (out Fit, err error) {
	a, done, err := besides(ctx, folder, temp, url, token)
	if err != nil {
		return out, err
	}
	defer done()
	refs, err := refsAt(ctx, a.dir, a.env, url)
	if err != nil {
		return out, err
	}
	if len(refs) == 0 {
		return Fit{Empty: true}, nil
	}
	if out.Heads, out.Head, err = a.fetch(ctx, folder, url); err != nil {
		return out, err
	}
	// Who has a commit in common also has the first one before it in common.
	theirs, err := a.run(ctx, "rev-list", "--max-parents=0", "--glob="+newRefs+"*")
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
