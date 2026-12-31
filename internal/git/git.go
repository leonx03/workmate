// Package git gives each session its own copy of a repository, and tells which
// branches the session worked on.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Dir is the folder inside a repository that holds the copies.
const Dir = ".workmate"

// copies holds a lock for each repository. Git reads the list of copies while
// it makes one, and fails on another that is half made. So sessions that begin
// at the same moment take turns.
var copies sync.Map

func turn(folder string) (done func()) {
	done, _ = turnUntil(context.Background(), folder)
	return done
}

// turnUntil waits for its turn no longer than ctx.
func turnUntil(ctx context.Context, folder string) (done func(), err error) {
	x, _ := copies.LoadOrStore(filepath.Clean(folder), make(chan struct{}, 1))
	held := x.(chan struct{})
	select {
	case held <- struct{}{}:
		return func() { <-held }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var (
	errNoGit    = errors.New("git is not installed on this computer")
	errNotAsked = errors.New("git was not asked")
)

// run starts git in dir. What an agent may have written in the repository does
// not get a chance to start programs here: no hooks, no file monitor, and nothing
// that is not on this computer is fetched. The last one is not so with lazily.
func run(ctx context.Context, dir string, args ...string) (string, error) {
	return runWith(ctx, nil, dir, args...)
}

func runWith(ctx context.Context, env []string, dir string, args ...string) (string, error) {
	var out bytes.Buffer
	err := intoWith(ctx, env, dir, &out, args...)
	return strings.TrimSpace(out.String()), err
}

func into(ctx context.Context, dir string, out io.Writer, args ...string) error {
	return intoWith(ctx, nil, dir, out, args...)
}

func intoWith(ctx context.Context, env []string, dir string, out io.Writer, args ...string) error {
	return feedWith(ctx, env, dir, nil, out, args...)
}

func feed(ctx context.Context, dir string, in io.Reader, args ...string) error {
	return feedWith(ctx, nil, dir, in, nil, args...)
}

func feedWith(ctx context.Context, env []string, dir string, in io.Reader, out io.Writer, args ...string) error {
	var problem bytes.Buffer
	if err := start(ctx, env, dir, in, out, &problem, args...); err != nil {
		return failed(problem.String(), err)
	}
	return nil
}

func start(ctx context.Context, env []string, dir string, in io.Reader, out, problem io.Writer, args ...string) error {
	c, err := command(ctx, env, dir, args...)
	if err != nil {
		return err
	}
	c.Stdin, c.Stdout, c.Stderr = in, out, problem
	return c.Run()
}

func command(ctx context.Context, env []string, dir string, args ...string) (*exec.Cmd, error) {
	path, err := exec.LookPath("git")
	if err != nil {
		return nil, errNoGit
	}
	if onlyByName(ctx, path) {
		if env, err = offByName(ctx, path, dir, env); err != nil {
			// Not the error itself: its code would look like an answer to the question
			// that git did not get.
			return nil, &failure{"it is not known which hooks the settings name: " + err.Error(), errNotAsked}
		}
	}
	return bare(ctx, path, dir, env, append(slices.Clone(safe), args...)...), nil
}

// bare is git as command makes it, without what keeps programs from running.
func bare(ctx context.Context, path, dir string, env []string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, path, append([]string{"-C", dir}, args...)...)
	c.Env = append(slices.DeleteFunc(os.Environ(), func(e string) bool {
		name, _, _ := strings.Cut(e, "=")
		return slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR"}, strings.ToUpper(name))
	}), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GIT_NO_LAZY_FETCH=1")
	c.Env = append(c.Env, env...)
	c.WaitDelay = 5 * time.Second
	quiet(c)
	return c
}

// lazily lets git fetch what a repository left at its address.
var lazily = []string{"GIT_NO_LAZY_FETCH=0"}

// safe goes with each command. The settings can hold hooks too, and git has a
// switch for each event of githooks(5).
var safe = func() []string {
	out := []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.longpaths=true"}
	for _, event := range strings.Fields(`applypatch-msg pre-applypatch post-applypatch pre-commit pre-merge-commit prepare-commit-msg commit-msg
		post-commit pre-rebase post-checkout post-merge pre-push pre-receive update proc-receive post-receive post-update reference-transaction
		push-to-checkout pre-auto-gc post-rewrite sendemail-validate fsmonitor-watchman p4-changelist p4-prepare-changelist p4-post-changelist
		p4-pre-submit post-index-change`) {
		out = append(out, "-c", "hook."+event+".enabled=false")
	}
	return out
}()

// versions remembers what onlyByName found, for each git that was on this
// computer. It can get another one while Workmate runs.
var versions sync.Map

// onlyByName reports whether this git has hooks in its settings and no switch for
// an event yet. That is 2.54, and one that does not say what it is.
func onlyByName(ctx context.Context, path string) bool {
	key := path
	if info, err := os.Stat(path); err == nil {
		key += info.ModTime().String()
	}
	if known, ok := versions.Load(key); ok {
		return known.(bool)
	}
	said, err := bare(ctx, path, ".", nil, "version").Output()
	if err != nil {
		return true
	}
	is := !strings.HasPrefix(string(said), "git version ") || strings.HasPrefix(string(said), "git version 2.54.")
	versions.Store(key, is)
	return is
}

// offByName switches off each hook that the settings name.
func offByName(ctx context.Context, path, dir string, env []string) ([]string, error) {
	list, err := bare(ctx, path, dir, env, "config", "--null", "--name-only", "--get-regexp", `^hook\.`).Output()
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && exit.ExitCode() == 1 && len(exit.Stderr) == 0 && ctx.Err() == nil {
		return env, nil // there are none
	} else if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, key := range strings.Split(string(list), "\x00") {
		if i := strings.LastIndex(key, "."); i > len("hook.") {
			names[key[len("hook."):i]] = true
		}
	}
	off := []setting{}
	for _, n := range slices.Sorted(maps.Keys(names)) {
		off = append(off, setting{key: "hook." + n + ".enabled", value: "false"})
	}
	return also(env, off), nil
}

// failed keeps the problem of a git that is not there or was not asked as it is.
func failed(text string, err error) error {
	if f := (*failure)(nil); errors.Is(err, errNoGit) || errors.As(err, &f) {
		return err
	}
	return &failure{strings.TrimSpace(text), err}
}

type failure struct {
	text string
	err  error
}

func (f *failure) Error() string {
	if f.text == "" {
		return "git: " + f.err.Error()
	}
	return "git: " + f.text
}

// ended gives what git said, if it ended by itself with this code. On Windows a
// git that was stopped ends with 1 too, so there must be time left.
func ended(ctx context.Context, err error, code int) (text string, ok bool) {
	var f *failure
	var e *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &f) || !errors.As(f.err, &e) || e.ExitCode() != code {
		return "", false
	}
	return f.text, true
}

// no reports whether git gave the answer no to a question that it was asked
// with --quiet. Any other error means that the answer is not known.
func no(ctx context.Context, err error) bool {
	text, ok := ended(ctx, err, 1)
	return ok && text == ""
}

// has reports whether a name stands for a commit.
func has(ctx context.Context, dir, name string) (bool, error) {
	_, err := run(ctx, dir, "rev-parse", "--quiet", "--verify", name+"^{commit}")
	if no(ctx, err) {
		return false, nil
	}
	return err == nil, err
}

// there reports whether there is a branch or a tag with this full name, also if
// what it stands for is not on this computer or is no commit.
func there(ctx context.Context, dir, ref string) (bool, error) {
	_, err := run(ctx, dir, "rev-parse", "--quiet", "--verify", ref)
	if no(ctx, err) {
		return false, nil
	}
	return err == nil, err
}

// Ready reports whether folder is the top of a repository with a commit in it.
// Only then a session can have its own copy. A folder deeper in a repository
// does not count: a copy would show the agent more than the linked folder.
func Ready(ctx context.Context, folder string) (bool, error) {
	if _, err := os.Lstat(filepath.Join(folder, ".git")); err != nil {
		return false, nil
	}
	return has(ctx, folder, "HEAD")
}

// Worktree makes sure that there is a copy of folder at path, and returns the
// branch it is on. A new copy starts at the current commit of the folder, on
// branch, or goes on with branch if that is there already. Known are the copies that
// Workmate has of this folder: git does not forget those.
func Worktree(ctx context.Context, folder, path, branch string, known func() Known, hide ...string) (string, error) {
	return WorktreeFrom(ctx, folder, path, branch, "HEAD", known, hide...)
}

// WorktreeFrom is Worktree, with another commit to start at.
func WorktreeFrom(ctx context.Context, folder, path, branch, start string, known func() Known, hide ...string) (string, error) {
	defer turn(folder)()
	if err := straight(path); err != nil {
		return "", err
	}
	if half(path) { // nobody makes it now, for that needs the turn
		if err := putAside(ctx, folder, path); err != nil {
			return "", err
		}
	}
	if _, err := os.Lstat(filepath.Join(path, ".git")); err != nil {
		// Forget the copy of this place if somebody deleted it by hand. This also sees whether the
		// repository is in this folder itself, so it is before anything is written.
		if err := makeWay(ctx, folder, path, branch, known); err != nil {
			return "", err
		}
		if err := exclude(ctx, folder, append(hide, Dir+"/")); err != nil {
			return "", err
		}
		begun, err := has(ctx, folder, "refs/heads/"+branch)
		if err != nil {
			return "", err
		}
		args := []string{"worktree", "add", "--no-track", "-b", branch, path, start}
		if begun {
			args = []string{"worktree", "add", path, branch}
		}
		if _, err := runWith(ctx, lazily, folder, args...); err != nil {
			// Half a copy would look like deleted files.
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
			defer cancel()
			run(clean, folder, "worktree", "remove", "--force", "--force", path)
			return "", err
		}
	}
	return Branch(ctx, path), nil
}

// ErrWork says that a copy holds work that is nowhere else.
var ErrWork = errors.New("there is work here that is not committed and pushed")

// Remove takes away a copy and the branch that was made for it, but only if no
// work gets lost: everything is committed, and each commit is also on another
// branch or was pushed. Files that git ignores do not count as work. Known is as for
// Worktree.
func Remove(ctx context.Context, folder, path, branch string, known func() Known) error {
	if err := straight(path); err != nil {
		return err
	}
	Mend(ctx, folder, known, path) // if it cannot, git says below what is wrong
	defer turn(folder)()
	elsewhere := func(name string) error {
		only, err := run(ctx, folder, "rev-list", "-n", "1", name, "--not", "--exclude="+branch, "--branches", "--remotes", "--")
		if err == nil && only != "" {
			err = ErrWork
		}
		return err
	}
	if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
		head, err := run(ctx, path, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			return err
		}
		if err := elsewhere(head); err != nil {
			return err
		}
		// In full, whatever the settings of the repository say, and as the last thing
		// before the copy goes.
		seen, err := lookIn(ctx, path, true, true)
		if err != nil {
			return err
		}
		if len(seen.changes) > 0 {
			return ErrWork
		}
		// The commits of a submodule can be nowhere else, and they go with the copy.
		modules, err := run(ctx, path, "rev-parse", "--path-format=absolute", "--git-path", "modules")
		if err != nil {
			return err
		}
		if _, err := os.Lstat(modules); seen.filled || !errors.Is(err, os.ErrNotExist) {
			return errors.New("this copy has submodules, so Workmate does not remove it")
		}
		// Without force git looks once more, by the settings of the folder. Force given
		// once still leaves a copy that is locked.
		if err := takeAway(ctx, folder, path); err != nil {
			return err
		}
	} else if err := makeWay(ctx, folder, path, branch, known); err != nil {
		return err
	}
	if known, err := has(ctx, folder, "refs/heads/"+branch); err != nil || !known {
		return err
	}
	if err := elsewhere("refs/heads/" + branch); err != nil {
		return err
	}
	_, err := run(ctx, folder, "branch", "-D", "--", branch)
	return err
}

// Hide keeps what Workmate puts in a folder out of git, if the folder is in a
// repository.
func Hide(ctx context.Context, folder string) error {
	under, err := run(ctx, folder, "rev-parse", "--show-prefix")
	if err != nil {
		return nil
	}
	return exclude(ctx, folder, []string{strings.TrimSpace(under) + Dir})
}

// exclude hides what Workmate puts in a folder from git, for this computer
// only: nothing in the repository itself changes.
func exclude(ctx context.Context, folder string, names []string) error {
	file, err := run(ctx, folder, "rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return err
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(folder, file)
	}
	old, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lines := strings.Split(strings.ReplaceAll(string(old), "\r\n", "\n"), "\n")
	add := ""
	for _, n := range names {
		if !slices.Contains(lines, "/"+n) {
			add += "/" + n + "\n"
		}
	}
	if add == "" {
		return nil
	}
	if len(old) > 0 && old[len(old)-1] != '\n' {
		add = "\n" + add
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(add)
	return errors.Join(err, f.Close())
}

// At says where a folder is now, for a person: the branch and the short commit.
func At(ctx context.Context, dir string) string {
	c, err := run(ctx, dir, "rev-parse", "--short", "HEAD")
	if err != nil {
		return ""
	}
	if b := Branch(ctx, dir); b != "" {
		return b + " at " + c
	}
	return "commit " + c
}

// Branch returns the branch that dir is on, or nothing, also if that is not
// known. What decides whether something asks uses BranchOf.
func Branch(ctx context.Context, dir string) string {
	b, _ := BranchOf(ctx, dir)
	return b
}

// BranchOf returns the branch that dir is on, or nothing if it is on none. With
// an error that is not known.
func BranchOf(ctx context.Context, dir string) (string, error) {
	// Not the short name: with a tag of the same name that is heads/ and the name.
	b, err := run(ctx, dir, "symbolic-ref", "--quiet", "HEAD")
	if no(ctx, err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return strings.TrimPrefix(b, "refs/heads/"), nil
}

var (
	moved   = regexp.MustCompile(`^checkout: moving from (\S+) to \S+$`)
	renamed = regexp.MustCompile(`^Branch: renamed refs/heads/(\S+) to refs/heads/\S+$`)
	// Bringing in others counts only if that made a commit. Without one, the branch
	// just went on to where they are.
	worked = regexp.MustCompile(`^((commit|cherry-pick|revert|rebase|am)\b|(merge|pull)\b.*: (Merge made by |In-index merge))`)
)

// Worked returns the branches on which something was committed in this copy.
// Git keeps a log per copy, so work of other sessions is not in it, and a
// branch that was only looked at does not count.
func Worked(ctx context.Context, dir string) ([]string, error) {
	log, err := run(ctx, dir, "log", "--no-show-signature", "--walk-reflogs", "--format=%gs", "-n", "2000", "HEAD", "--")
	if err != nil {
		return nil, err
	}
	return workedIn(Branch(ctx, dir), strings.Split(log, "\n")), nil
}

// workedIn reads a log from new to old, starting at the current branch.
func workedIn(now string, log []string) []string {
	names := []string{now} // of the branch at this point; more after a rename
	out := []string{}
	for _, l := range log {
		if m := moved.FindStringSubmatch(l); m != nil {
			names = []string{m[1]}
		} else if m := renamed.FindStringSubmatch(l); m != nil {
			names = append(names, m[1])
		} else if worked.MatchString(l) {
			for _, n := range names {
				if n != "" && !slices.Contains(out, n) {
					out = append(out, n)
				}
			}
		}
	}
	return out
}

var onGitHub = regexp.MustCompile(`(?i)(?:^|[/@])github\.com[\w.-]*(?::\d+)?[:/]+([\w.-]+/[\w.-]+?)(?:\.git)?/?$`)

// GitHub returns the repositories on GitHub that dir is connected to, as
// owner/name.
func GitHub(ctx context.Context, dir string) ([]string, error) {
	list, err := run(ctx, dir, "remote", "-v")
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, l := range strings.Split(list, "\n") {
		if f := strings.Fields(l); len(f) >= 2 {
			if m := onGitHub.FindStringSubmatch(f[1]); m != nil && !slices.Contains(out, m[1]) {
				out = append(out, m[1])
			}
		}
	}
	return out, nil
}

// Projects returns where a push to a remote or an address goes: a repository on
// GitHub as owner/name, and another one by its address, without a sign-in. It is
// nothing if one of them cannot be named.
func Projects(ctx context.Context, dir, remote string) (out []string) {
	list := remote
	if !strings.ContainsAny(remote, `/\:`) {
		var err error
		if list, err = run(ctx, dir, "remote", "get-url", "--push", "--all", "--", remote); err != nil {
			return nil
		}
	}
	for _, l := range strings.Split(list, "\n") {
		l = strings.TrimSpace(l)
		name := ""
		if m := onGitHub.FindStringSubmatch(l); m != nil {
			name = m[1]
		} else if name = plain(l); strings.HasPrefix(name, ".") { // git goes on from the top of the repository
			top, err := run(ctx, dir, "rev-parse", "--show-toplevel")
			if err != nil {
				return nil
			}
			name = filepath.ToSlash(filepath.Join(top, name))
		}
		if name == "" || len(name) > 250 || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsGraphic(r) }) {
			return nil
		} else if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

var (
	// atHost is the short way to write an address for ssh. One letter is a disk.
	atHost = regexp.MustCompile(`^(?:[^@/\\:]+@)?([\w.-]{2,}:[^:@][^@]*)$`)
	aPath  = regexp.MustCompile(`^(?:/|\.\.?/|[A-Za-z]:[/\\]|\\\\)`)
)

// plain gives an address without a sign-in, or nothing if it is not surely one
// without. It never looks like owner/name.
func plain(address string) string {
	short := func(s string) string { return strings.TrimSuffix(strings.TrimRight(s, "/"), ".git") }
	if strings.Contains(address, "://") {
		u, err := url.Parse(address)
		if err != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" || strings.Contains(u.Path, "@") {
			return ""
		}
		u.User = nil
		return short(u.String())
	}
	if aPath.MatchString(address) {
		return short(address)
	}
	if m := atHost.FindStringSubmatch(address); m != nil {
		return short(m[1])
	}
	return ""
}

// aRemote reports whether a push goes to a remote with a name, and not to an
// address or a folder.
func aRemote(to string) bool {
	return !strings.ContainsAny(to, `:\~`) && !strings.HasPrefix(to, "/") && !strings.HasPrefix(to, ".")
}

// MainOf returns the names that the main branch can have for a push to remotes
// or addresses: the one that origin says, and the one that each of these says. If
// one of them says nothing here, the two usual names count for it. With an error
// it is not known.
func MainOf(ctx context.Context, dir string, remotes ...string) (names []string, err error) {
	from := []string{"origin"}
	for _, r := range remotes {
		if !slices.Contains(from, r) {
			from = append(from, r)
		}
	}
	for _, r := range from {
		says, err := MainAt(ctx, dir, r)
		if err != nil {
			return nil, err
		}
		for _, n := range says {
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	return names, nil
}

// MainAt is MainOf for what one remote or address says itself.
func MainAt(ctx context.Context, dir, remote string) ([]string, error) {
	usual := []string{"main", "master"}
	if !aRemote(remote) {
		return usual, nil
	}
	at := "refs/remotes/" + remote + "/"
	unknown := fmt.Errorf("it is not known here what the main branch of %s is", remote)
	// In full: git makes the short name longer if something else has it too.
	head, err := run(ctx, dir, "symbolic-ref", "--quiet", at+"HEAD")
	if err == nil {
		if name, ok := strings.CutPrefix(head, at); ok && name != "" {
			return []string{name}, nil
		}
		return nil, unknown
	} else if !no(ctx, err) {
		return nil, err
	}
	list, err := run(ctx, dir, "for-each-ref", "--format=%(refname)", at)
	if err != nil {
		return nil, err
	}
	if known := strings.Fields(list); len(known) > 0 && !slices.ContainsFunc(usual, func(n string) bool { return slices.Contains(known, at+n) }) {
		return nil, unknown
	}
	return usual, nil
}

// PushOf returns where the last push went that git keeps, for one that names
// nothing. Without that it is the branch itself, at origin. The branch is empty if
// the folder is on none. With an error it is not known. PushesOf says where the
// next one goes.
func PushOf(ctx context.Context, dir string) (remote, branch string, err error) {
	to, err := run(ctx, dir, "rev-parse", "--symbolic-full-name", "@{push}")
	if err == nil {
		if to, ok := strings.CutPrefix(to, "refs/remotes/"); ok {
			if remote, branch, ok := strings.Cut(to, "/"); ok {
				return remote, branch, nil
			}
		}
	} else if _, ok := ended(ctx, err, 128); !ok { // with that git says that there is no such place
		return "", "", err
	}
	if branch, err = BranchOf(ctx, dir); err != nil {
		return "", "", err
	}
	return "origin", branch, nil
}

// IsTag reports whether there is a tag with this name. With an error that is not
// known.
func IsTag(ctx context.Context, folder, name string) (bool, error) {
	return there(ctx, folder, "refs/tags/"+name)
}

// GitHubToken returns a sign-in to GitHub that is on this computer already: of
// GitHub's own program, or the one git uses to push. It never asks for one.
func GitHubToken(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// Not in a linked folder: the settings there could name another program.
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	ask := func(name, stdin string, args ...string) string {
		path, err := exec.LookPath(name)
		if err != nil {
			return ""
		}
		c := exec.CommandContext(ctx, path, args...)
		c.Dir, c.Stdin, c.WaitDelay = home, strings.NewReader(stdin), time.Second
		c.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_ASKPASS=", "SSH_ASKPASS=")
		whole(c)
		out, _ := c.Output()
		return strings.TrimSpace(string(out))
	}
	if t := ask("gh", "", "auth", "token", "--hostname", "github.com"); t != "" {
		return t, nil
	}
	for _, l := range strings.Split(ask("git", "protocol=https\nhost=github.com\n\n", "-c", "credential.interactive=false", "credential", "fill"), "\n") {
		if t, ok := strings.CutPrefix(strings.TrimSpace(l), "password="); ok && t != "" {
			return t, nil
		}
	}
	return "", fmt.Errorf("no sign-in to GitHub was found on this computer")
}

// Commit returns the commit that a name stands for.
func Commit(ctx context.Context, folder, name string) (string, error) {
	return run(ctx, folder, "rev-parse", "--verify", name+"^{commit}")
}

// HasBranch reports whether there is a branch with this name, with its commit. It
// is also no if that is not known. What decides whether something asks uses IsBranch.
func HasBranch(ctx context.Context, folder, branch string) bool {
	ok, _ := has(ctx, folder, "refs/heads/"+branch)
	return ok
}

// IsBranch reports whether there is a branch with this name. With an error that
// is not known.
func IsBranch(ctx context.Context, folder, name string) (bool, error) {
	return there(ctx, folder, "refs/heads/"+name)
}

// Outside reports whether git says that a folder is in no repository. It is no if
// git could not tell.
func Outside(ctx context.Context, folder string) bool {
	_, err := run(ctx, folder, "rev-parse", "--git-dir")
	text, ok := ended(ctx, err, 128)
	return ok && strings.Contains(text, "not a git repository (or any ")
}

// Holds reports whether a folder inside a repository is part of what is
// committed there, now or at any time before.
func Holds(ctx context.Context, folder, name, inside string) (bool, error) {
	out, err := run(ctx, folder, "rev-list", "-1", name, "--", inside)
	return out != "", err
}

// Bundle writes a branch or HEAD with its whole history.
func Bundle(ctx context.Context, folder, name string, w io.Writer) error {
	return intoWith(ctx, lazily, folder, w, "bundle", "create", "--quiet", "-", name)
}

// Take reads a bundle that a session made in its sandbox, and moves branch to
// what is in it. Everything in the bundle is checked, no hook runs, and no
// file outside .git changes. It happens aside, so the settings of the folder do
// not count.
func Take(ctx context.Context, folder, bundle, branch string) error {
	bundle, err := filepath.Abs(bundle)
	if err != nil {
		return err
	}
	a, done, err := besides(ctx, folder, "", bundle, "")
	if err != nil {
		return err
	}
	defer done()
	commit, err := a.take(ctx, folder, bundle)
	if err != nil {
		return err
	}
	// Git refuses this for a branch on which somebody works, also halfway a rebase.
	_, err = run(ctx, folder, "branch", "--force", "--no-track", "--", branch, commit)
	return err
}

// Push sends one branch to where the repository came from, with the sign-in
// on this computer. The token, if any, only goes to GitHub. The address is the
// one in the repository; its other settings do not count.
func Push(ctx context.Context, folder, branch, token string) (string, error) {
	return push(ctx, folder, branch, token, func([]string) error { return nil })
}

// push does that if may says nothing against the addresses.
func push(ctx context.Context, folder, branch, token string, may func(addresses []string) error) (string, error) {
	commit, err := Commit(ctx, folder, "refs/heads/"+branch)
	if err != nil {
		return "", err
	}
	list, _ := run(ctx, folder, "config", "--get-all", "remote.origin.pushurl")
	if list == "" {
		if list, err = run(ctx, folder, "config", "--get-all", "remote.origin.url"); err != nil || list == "" {
			return "", errors.New("this repository has no origin to push to")
		}
	}
	addresses := strings.Split(list, "\n")
	for i, x := range addresses {
		addresses[i] = strings.TrimSpace(x)
	}
	if err := may(addresses); err != nil {
		return "", err
	}
	said := []string{}
	for _, url := range addresses {
		if url, err = fromTop(ctx, folder, url); err != nil {
			return "", err
		}
		a, done, err := besides(ctx, folder, "", url, token)
		if err != nil {
			return "", err
		}
		out, err := a.run(ctx, "push", "--porcelain", "--no-recurse-submodules", "--", url, commit+":refs/heads/"+branch)
		done()
		if err != nil {
			return out, err
		}
		said = append(said, out)
	}
	// Git does this by itself for a push by the name of a remote.
	run(ctx, folder, "update-ref", "--no-deref", origins+branch, commit)
	return strings.Join(said, "\n"), nil
}

// fromTop makes an address that goes on from the top of a repository a whole one.
func fromTop(ctx context.Context, folder, url string) (string, error) {
	if strings.Contains(url, "://") || filepath.IsAbs(url) || strings.HasPrefix(url, "/") {
		return url, nil
	}
	top, err := run(ctx, folder, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	if p := filepath.Join(top, filepath.FromSlash(url)); !strings.Contains(url, ":") && isDir(p) {
		return filepath.ToSlash(p), nil
	}
	return url, nil // such as host:path, or a short name of the person
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// About returns who commits here, and where the repository came from, without
// any sign-in that is in that address.
func About(ctx context.Context, folder string) (name, email, origin string) {
	name, _ = run(ctx, folder, "config", "user.name")
	email, _ = run(ctx, folder, "config", "user.email")
	origin, _ = run(ctx, folder, "config", "remote.origin.url")
	if u, err := url.Parse(origin); err == nil && u.User != nil {
		u.User = nil
		origin = u.String()
	}
	if name == "" {
		name = "Workmate"
	}
	if email == "" {
		email = "workmate@localhost"
	}
	return name, email, origin
}

// Init makes a repository with an empty first commit.
func Init(ctx context.Context, folder string) error {
	if _, err := run(ctx, folder, "init", "--quiet"); err != nil {
		return err
	}
	name, email, _ := About(ctx, folder)
	_, err := run(ctx, folder, "-c", "user.name="+name, "-c", "user.email="+email, "-c", "commit.gpgSign=false", "commit", "--quiet", "--allow-empty", "--message", "Start")
	return err
}
