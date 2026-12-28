package git

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/leonx03/workmate/internal/kinds"
)

// two gives a repository with remotes that are folders beside it. Of each remote main
// and stable are known. It is made once, and each test gets a copy.
func two(t *testing.T, names ...string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	key := strings.Join(names, " ")
	if made[key] == nil {
		r := repo(t)
		for _, n := range names {
			bare := "remotes/" + n + ".git"
			in(t, r, "init", "-q", "--bare", "-b", "main", bare)
			in(t, r, "remote", "add", n, "./"+bare)
			in(t, r, "push", "-q", n, "main", "main:stable")
			in(t, r, "fetch", "-q", n)
		}
		files := fstest.MapFS{}
		if err := filepath.WalkDir(r, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(r, path)
			f := &fstest.MapFile{Mode: 0o755}
			if d.Name() == "hooks" { // only examples
				return filepath.SkipDir
			} else if d.IsDir() {
				f.Mode |= fs.ModeDir
			} else if f.Data, err = os.ReadFile(path); err != nil {
				return err
			}
			files[filepath.ToSlash(rel)] = f
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		delete(files, ".")
		made[key] = files
	}
	r := t.TempDir()
	if err := os.CopyFS(r, made[key]); err != nil {
		t.Fatal(err)
	}
	return r
}

var made = map[string]fstest.MapFS{}

func set(t *testing.T, r string, list ...string) {
	t.Helper()
	for _, x := range list {
		key, value, _ := strings.Cut(x, " ")
		in(t, r, "config", "--add", key, value)
	}
}

// went pushes, and gives the remote and the branches that git says it went to.
func went(t *testing.T, r string, args ...string) (address string, to []string) {
	t.Helper()
	out, _ := run(t.Context(), r, append([]string{"push", "--porcelain"}, args...)...) // it can refuse
	for l := range strings.Lines(out) {
		if a, ok := strings.CutPrefix(l, "To "); ok {
			address = strings.TrimSpace(a)
		} else if f := strings.Split(l, "\t"); len(f) == 3 {
			_, ref, _ := strings.Cut(f[1], ":")
			to = append(to, ref)
		}
	}
	return address, to
}

func addressOf(t *testing.T, r, remote string) string {
	t.Helper()
	if !slices.Contains(strings.Fields(in(t, r, "remote")), remote) {
		return remote
	}
	return in(t, r, "remote", "get-url", remote)
}

// What the settings say is held against what git then does, before and after
// something was pushed.
func TestThePushThatGitMakes(t *testing.T) {
	away := filepath.ToSlash(filepath.Join(t.TempDir(), "away.git"))
	for _, x := range []struct {
		when    string
		remotes string
		set     []string
		remote  string
		branch  string // nothing if it cannot be told
	}{
		{"nothing is set", "origin", nil, "origin", "refs/heads/x"},
		{"one remote of another name", "hub", nil, "hub", "refs/heads/x"},
		{"one remote of another name, current", "hub", []string{"push.default current"}, "hub", "refs/heads/x"},
		{"a remote with a slash", "my/hub", []string{"push.default current"}, "my/hub", "refs/heads/x"},
		{"two remotes, none is origin", "one two", []string{"push.default current"}, "origin", "refs/heads/x"},
		{"two remotes", "origin fork", []string{"push.default current"}, "origin", "refs/heads/x"},
		{"the settings of a remote that is not there", "hub", []string{"remote.origin.prune true", "push.default current"}, "origin", "refs/heads/x"},
		{"pushDefault", "origin fork", []string{"push.default current", "remote.pushDefault fork"}, "fork", "refs/heads/x"},
		{"pushRemote", "origin fork", []string{"push.default current", "remote.pushDefault origin", "branch.x.pushRemote fork"}, "fork", "refs/heads/x"},
		{"the remote of the branch", "origin fork", []string{"push.default current", "branch.x.remote fork"}, "fork", "refs/heads/x"},
		{"pushDefault goes first", "origin fork", []string{"push.default current", "remote.pushDefault origin", "branch.x.remote fork"}, "origin", "refs/heads/x"},
		{"the last one counts", "origin fork", []string{"push.default current", "remote.pushDefault origin", "remote.pushDefault fork"}, "fork", "refs/heads/x"},
		{"an address", "origin", []string{"push.default current", "branch.x.pushRemote " + away}, away, "refs/heads/x"},
		{"simple, another name there", "origin", []string{"branch.x.remote origin", "branch.x.merge refs/heads/stable"}, "origin", "refs/heads/x"},
		{"simple, to a fork", "origin fork", []string{"branch.x.remote origin", "branch.x.merge refs/heads/stable", "branch.x.pushRemote fork"}, "fork", "refs/heads/x"},
		{"upstream", "origin", []string{"push.default upstream", "branch.x.remote origin", "branch.x.merge refs/heads/stable"}, "origin", "refs/heads/stable"},
		{"tracking is the old name of that", "origin", []string{"push.default tracking", "branch.x.remote origin", "branch.x.merge refs/heads/stable"}, "origin", "refs/heads/stable"},
		{"upstream, nothing followed", "origin", []string{"push.default upstream", "push.autoSetupRemote true"}, "origin", "refs/heads/x"},
		{"current, another name there", "origin", []string{"push.default current", "branch.x.remote origin", "branch.x.merge refs/heads/stable"}, "origin", "refs/heads/x"},
		{"nothing", "origin", []string{"push.default nothing"}, "origin", "refs/heads/x"},
		{"matching", "origin", []string{"push.default matching"}, "origin", ""},
		{"matching at a fork", "origin fork", []string{"push.default matching", "branch.x.pushRemote fork"}, "fork", ""},
		{"a remote gets all", "origin", []string{"remote.origin.push refs/heads/*:refs/heads/*"}, "origin", ""},
		{"a remote gets two", "origin", []string{"remote.origin.push refs/heads/x:refs/heads/x", "remote.origin.push refs/heads/main:refs/heads/main"}, "origin", ""},
		{"a remote gets one", "origin", []string{"remote.origin.push HEAD:refs/heads/stable"}, "origin", "refs/heads/stable"},
		{"a remote gets one by its name", "origin", []string{"remote.origin.push +refs/heads/x:refs/heads/stable"}, "origin", "refs/heads/stable"},
		{"a remote gets the branch", "origin", []string{"remote.origin.push HEAD"}, "origin", "refs/heads/x"},
		{"a remote gets a tag", "origin", []string{"remote.origin.push refs/tags/t:refs/tags/t"}, "origin", ""},
		{"a mirror", "origin", []string{"remote.origin.mirror true"}, "origin", ""},
		{"no mirror", "origin", []string{"remote.origin.mirror false", "push.default current"}, "origin", "refs/heads/x"},
		{"another remote gets all", "origin fork", []string{"remote.fork.push refs/heads/*:refs/heads/*", "push.default current"}, "origin", "refs/heads/x"},
	} {
		t.Run(x.when, func(t *testing.T) {
			r := two(t, strings.Fields(x.remotes)...)
			if !isDir(away) {
				in(t, r, "init", "-q", "--bare", away)
			}
			in(t, r, "tag", "t")
			in(t, r, "switch", "-q", "-c", "x", "--no-track")
			set(t, r, x.set...)
			for _, time := range []string{"before", "after"} {
				p, err := PushesOf(t.Context(), r)
				w := p.To("")
				if err != nil || w.Remotes[0] != x.remote || w.Branch != x.branch {
					t.Errorf("%s a push: %+v %v, want %s %s", time, w, err, x.remote, x.branch)
				}
				if time == "after" {
					break
				}
				address, to := went(t, r)
				if address != "" && address != addressOf(t, r, x.remote) {
					t.Errorf("git goes to %s", address)
				}
				if x.branch != "" && len(to) > 0 && !slices.Equal(to, []string{x.branch}) {
					t.Errorf("git pushes %q", to)
				}
			}
		})
	}
}

// After a step to another branch it is about that one, as git writes it down.
func TestThePushAfterASwitch(t *testing.T) {
	for _, x := range []struct {
		do     string
		s      kinds.Switch
		set    []string
		remote string
		branch string
	}{
		{"switch -c y", kinds.Switch{Name: "y", Made: true, New: true}, nil, "origin", "refs/heads/y"},
		{"switch stable", kinds.Switch{Name: "stable", Made: true}, []string{"remote.fork.fetch +refs/heads/*:refs/remotes/fork/*"}, "origin", "refs/heads/stable"},
		{"switch only", kinds.Switch{Name: "only", Made: true}, nil, "fork", "refs/heads/only"},
		{"checkout only", kinds.Switch{Name: "only"}, nil, "fork", "refs/heads/only"},
		{"switch stable", kinds.Switch{Name: "stable", Made: true}, []string{"checkout.defaultRemote fork"}, "fork", "refs/heads/stable"},
		{"switch -c only fork/only", kinds.Switch{Name: "only", Made: true, New: true, Start: "fork/only"}, nil, "fork", "refs/heads/only"},
		{"switch -c y fork/stable", kinds.Switch{Name: "y", Made: true, New: true, Start: "fork/stable"}, nil, "fork", "refs/heads/y"},
		{"switch -c y fork/stable", kinds.Switch{Name: "y", Made: true, New: true, Start: "fork/stable"}, []string{"push.default upstream"}, "fork", "refs/heads/stable"},
		{"switch -c y remotes/fork/stable", kinds.Switch{Name: "y", Made: true, New: true, Start: "remotes/fork/stable"}, []string{"push.default upstream"}, "fork", "refs/heads/stable"},
		{"switch -c y fork/stable", kinds.Switch{Name: "y", Made: true, New: true, Start: "fork/stable"}, []string{"branch.autoSetupMerge false"}, "origin", "refs/heads/y"},
		{"switch -c y fork/stable", kinds.Switch{Name: "y", Made: true, New: true, Start: "fork/stable"}, []string{"branch.autoSetupMerge simple"}, "origin", "refs/heads/y"},
		{"switch -c y", kinds.Switch{Name: "y", Made: true, New: true}, []string{"branch.autoSetupMerge inherit", "branch.main.remote fork", "branch.main.merge refs/heads/stable", "push.default upstream"}, "fork", "refs/heads/stable"},
		{"switch -c y", kinds.Switch{Name: "y", Made: true, New: true}, []string{"branch.autoSetupMerge always", "push.default upstream"}, ".", "refs/heads/main"},
		{"switch --track fork/stable", kinds.Switch{Name: "fork/stable", Made: true, Track: true}, nil, "fork", "refs/heads/stable"},
		{"switch old", kinds.Switch{Name: "old", Made: true}, nil, "fork", "refs/heads/old"},
		{"switch old", kinds.Switch{Name: "old", Made: true}, []string{"remote.pushDefault origin"}, "origin", "refs/heads/old"},
		{"switch here", kinds.Switch{Name: "here", Made: true}, nil, "origin", "refs/heads/here"},
	} {
		t.Run(x.do+" "+strings.Join(x.set, " "), func(t *testing.T) {
			r := two(t, "origin", "fork")
			in(t, r, "push", "-q", "fork", "main:only")
			in(t, r, "fetch", "-q", "fork")
			in(t, r, "branch", "-q", "here")
			in(t, r, "branch", "-q", "old")
			set(t, r, append([]string{"branch.old.remote fork", "branch.old.merge refs/heads/old"}, x.set...)...)
			p, err := PushesOf(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			p, ok, err := p.After(t.Context(), x.s)
			if w := p.To(""); err != nil || !ok || w.Branch != x.branch || !slices.Contains(w.Remotes, x.remote) {
				t.Errorf("%+v %v %v, want %s %s", w, ok, err, x.remote, x.branch)
			}
			if _, err := run(t.Context(), r, strings.Fields(x.do)...); err != nil {
				return // on more than one remote, git makes no choice
			}
			now, err := PushesOf(t.Context(), r)
			if w := now.To(""); err != nil || w.Remotes[0] != x.remote || w.Branch != x.branch {
				t.Errorf("git wrote down %+v %v, want %s %s", w, err, x.remote, x.branch)
			}
		})
	}

	r := two(t, "origin", "fork")
	p, err := PushesOf(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if next, ok, err := p.After(t.Context(), kinds.Switch{Name: "a.txt"}); ok || err != nil {
		t.Errorf("a file: %+v %v %v", next, ok, err)
	}
	over, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	if _, _, err := p.After(over, kinds.Switch{Name: "here"}); err == nil {
		t.Error("no time left, and that is no error")
	}
}

func TestPushesOfWithoutAnAnswer(t *testing.T) {
	r := two(t, "origin")
	over, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	if p, err := PushesOf(over, r); err == nil {
		t.Errorf("no time left: %+v", p)
	}
	for when, dir := range map[string]string{"no folder": filepath.Join(r, "gone"), "no repository": t.TempDir()} {
		if p, err := PushesOf(t.Context(), dir); err == nil {
			t.Errorf("%s: %+v", when, p)
		}
	}
	in(t, r, "checkout", "-q", "--detach")
	if p, err := PushesOf(t.Context(), r); err != nil || p.Now != "" || p.To("").Branch != "" {
		t.Errorf("on no branch: %+v %v", p, err)
	}
	write(t, filepath.Join(r, ".git", "config"), "[broken")
	if p, err := PushesOf(t.Context(), r); err == nil {
		t.Errorf("settings that cannot be read: %+v", p)
	}
}

func TestRemotesTo(t *testing.T) {
	r := repo(t)
	for name, address := range map[string]string{
		"origin": "https://github.com/me/shop.git", "big": "git@github.com:Me/Shop.git", "fork": "https://github.com/you/shop.git", "work": "git@github.com-work:me/shop.git",
		"alias": "gh:me/shop", "alias2": "ssh://git@gh/me/shop", "lab": "https://gitlab.example.com/me/shop.git", "disk": "../shop", "disk2": "C:/git/shop", "odd": "ext::sh -c x",
	} {
		in(t, r, "remote", "add", name, address)
	}
	got, err := RemotesTo(t.Context(), r, "me/shop")
	slices.Sort(got)
	if want := []string{"alias", "alias2", "big", "odd", "origin", "work"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%q %v, want %q", got, err, want)
	}
	if got, err := RemotesTo(t.Context(), filepath.Join(r, "gone"), "me/shop"); err == nil {
		t.Errorf("no folder: %q", got)
	}
}
