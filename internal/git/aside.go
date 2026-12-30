package git

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// setting is one line of the settings of git.
type setting struct{ scope, key, value string }

// with gives settings to one command. They go along in the environment, so they
// are not in the list of programs and in no file.
func with(list []setting) (env []string) { return also(nil, list) }

// also adds settings to those that go along already. A person can have some in
// the environment too, and those stay.
func also(env []string, list []setting) []string {
	if len(list) == 0 {
		return env
	}
	n := along(env)
	env = slices.Clone(env)
	for _, s := range list {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n, s.key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, s.value))
		n++
	}
	return append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", n))
}

// along is how many settings go along already.
func along(env []string) (n int) {
	for _, e := range append(os.Environ(), env...) {
		if count, ok := strings.CutPrefix(e, "GIT_CONFIG_COUNT="); ok {
			n, _ = strconv.Atoi(count)
		}
	}
	return n
}

// signIn lets git sign in to GitHub.
func signIn(token string) []setting {
	if token == "" {
		return nil
	}
	return []setting{{key: "http.https://github.com/.extraHeader", value: "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))}}
}

func signedIn(token string) []string { return with(signIn(token)) }

// aside is an empty repository of Workmate itself, that uses the commits of the
// one in a folder. What needs the sign-in happens there. So the settings of the
// person count, such as a proxy or a certificate, and those in the folder do not.
type aside struct {
	dir string
	env []string
	// Of the repository in the folder: where its objects are, and how it names them.
	objects, format string
}

// besides makes one for one address. In temp it is there until done.
func besides(ctx context.Context, folder, temp, url, token string) (a aside, done func(), err error) {
	where, err := run(ctx, folder, "rev-parse", "--path-format=absolute", "--git-path", "objects", "--git-path", "shallow", "--show-object-format")
	if err != nil {
		return a, nil, err
	}
	at := strings.Split(strings.ReplaceAll(where, "\r\n", "\n"), "\n")
	if len(at) != 3 {
		return a, nil, errors.New("git gave an unknown answer")
	}
	a.objects, a.format = at[0], at[2]
	if a.dir, err = os.MkdirTemp(temp, "git-"); err != nil {
		return a, nil, err
	}
	done = func() { os.RemoveAll(a.dir) }
	defer func() {
		if err != nil {
			done()
		}
	}()
	if _, err = runWith(ctx, []string{"GIT_DEFAULT_REF_FORMAT=files"}, a.dir, "init", "--quiet", "--bare", "--template=", "--object-format="+at[2]); err != nil {
		return a, nil, err
	}
	// Only a part of the history can be on this computer.
	if part, err := os.ReadFile(at[1]); err == nil {
		if err := os.WriteFile(filepath.Join(a.dir, "shallow"), part, 0o600); err != nil {
			return a, nil, err
		}
	}
	a.env = append(also(personal(ctx, folder, a.dir, url), signIn(token)), "GIT_OBJECT_DIRECTORY="+at[0], lazily[0])
	return a, done, nil
}

// settings lists what counts in a repository, and where that comes from.
func settings(ctx context.Context, env []string, dir string) (out []setting, err error) {
	var b bytes.Buffer
	if err := intoWith(ctx, env, dir, &b, "config", "--null", "--show-scope", "--list"); err != nil {
		return nil, err // also with a git from before 2.26
	}
	parts := strings.Split(b.String(), "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		key, value, ok := strings.Cut(parts[i+1], "\n")
		if !ok {
			value = "true"
		}
		out = append(out, setting{parts[i], key, value})
	}
	return out, nil
}

// placed adds to env what makes the settings of the person count in the repository
// aside in dir as they do in the folder, of which this is the list. A person can
// write some for one place only, and then git does not find the same ones there. The
// last value of a key counts, and an empty one can begin a list again. So then all
// of them go along in the order of git, and git does not read the files of the
// person itself.
func placed(ctx context.Context, env []string, dir string, list []setting) ([]string, error) {
	theirs := func(list []setting) (out []setting) {
		for _, s := range list {
			if (s.scope == "system" || s.scope == "global") && !strings.HasPrefix(s.key, "include") {
				out = append(out, s)
			}
		}
		return out
	}
	if !slices.ContainsFunc(list, func(s setting) bool {
		return (s.scope == "system" || s.scope == "global") && strings.HasPrefix(s.key, "includeif.")
	}) {
		return env, nil
	}
	there, err := settings(ctx, env, dir)
	if err != nil {
		return nil, err
	}
	all := theirs(list)
	if slices.Equal(all, theirs(there)) {
		return env, nil
	}
	// What the person has in the environment comes after the files.
	for i := range along(nil) {
		n := strconv.Itoa(i)
		all = append(all, setting{key: os.Getenv("GIT_CONFIG_KEY_" + n), value: os.Getenv("GIT_CONFIG_VALUE_" + n)})
	}
	return also(append(slices.Clone(env), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_COUNT=0"), all), nil
}

// personal is placed for an address. Of the folder it takes only that some of its
// files are still at that address.
func personal(ctx context.Context, folder, dir, url string) []string {
	list, _ := settings(ctx, nil, folder)
	env, _ := placed(ctx, nil, dir, list)
	if slices.ContainsFunc(list, func(s setting) bool {
		return s.scope == "local" && strings.HasPrefix(s.key, "remote.") && strings.HasSuffix(s.key, ".promisor") && s.value == "true"
	}) {
		env = also(env, []setting{{key: "remote.origin.url", value: url}, {key: "remote.origin.promisor", value: "true"}})
	}
	return env
}

func (a aside) run(ctx context.Context, args ...string) (string, error) {
	return runWith(ctx, a.env, a.dir, args...)
}

// newRefs is where the branches are that aside got.
const newRefs = "refs/new/"

// fetch gets the branches at an address, and which one is the default. Only the
// commits land in the folder, and no name leads to them there yet.
func (a aside) fetch(ctx context.Context, folder, url string) (heads map[string]string, head string, err error) {
	// What is here already does not come again.
	have, err := run(ctx, folder, "for-each-ref", "--format=%(objectname)", "refs/heads", "refs/remotes", "refs/tags", "refs/workmate")
	if err != nil {
		return nil, "", err
	}
	if err := a.knows(strings.Fields(have)); err != nil {
		return nil, "", err
	}
	if _, err := a.run(ctx, "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "fetch.writeCommitGraph=false", "fetch", "--quiet", "--no-tags",
		"--no-write-fetch-head", "--no-recurse-submodules", "--", url, "+refs/heads/*:"+newRefs+"*"); err != nil {
		return nil, "", err
	}
	if heads, err = refsIn(ctx, a.dir, newRefs); err != nil {
		return nil, "", err
	}
	out, err := a.run(ctx, "ls-remote", "--symref", "--", url, "HEAD")
	if err != nil {
		return nil, "", err
	}
	for _, l := range strings.Split(out, "\n") {
		if ref, ok := strings.CutPrefix(l, "ref: refs/heads/"); ok {
			head, _, _ = strings.Cut(ref, "\t")
		}
	}
	return heads, strings.TrimSpace(head), nil
}

// knows gives a name to what the folder has already, in a repository that has no
// names yet.
func (a aside) knows(ids []string) error {
	var list strings.Builder
	seen := map[string]bool{}
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			fmt.Fprintf(&list, "%s refs/have/%08d\n", id, len(seen))
		}
	}
	return os.WriteFile(filepath.Join(a.dir, "packed-refs"), []byte(list.String()), 0o600)
}

// take gets the commits out of a bundle, and returns the last one. No name in the
// folder leads to them yet.
func (a aside) take(ctx context.Context, folder, bundle string) (string, error) {
	// A bundle can go on from any commit that is here, also from one on no branch.
	have, err := run(ctx, folder, "for-each-ref", "--format=%(objectname)")
	if err != nil {
		return "", err
	}
	ids := strings.Fields(have)
	if at, err := run(ctx, folder, "rev-parse", "--quiet", "--verify", "HEAD^{commit}"); err == nil {
		ids = append(ids, at)
	}
	if err := a.knows(ids); err != nil {
		return "", err
	}
	if _, err := a.run(ctx, "-c", "fetch.fsckObjects=true", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "fetch.writeCommitGraph=false", "fetch", "--quiet", "--no-tags",
		"--no-write-fetch-head", "--no-recurse-submodules", "--", bundle, "+HEAD:"+newRefs+"taken"); err != nil {
		return "", err
	}
	return a.run(ctx, "rev-parse", "--verify", newRefs+"taken^{commit}")
}
