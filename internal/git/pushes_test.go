package git

import (
	"cmp"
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
	global := filepath.Join(t.TempDir(), "global")
	// Git would tidy up in the background, while the test copies the folder.
	write(t, global, "[maintenance]\n\tauto = false\n[gc]\n\tauto = 0\n")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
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
		does    string // what git then sends to, or that it refuses
	}{
		{"nothing is set", "origin", nil, "origin", "refs/heads/x", "refuses"},
		{"one remote of another name", "hub", nil, "hub", "refs/heads/x", "refuses"},
		{"one remote of another name, current", "hub", []string{"push.default current"}, "hub", "refs/heads/x", "refs/heads/x"},
		{"a remote with a slash", "my/hub", []string{"push.default current"}, "my/hub", "refs/heads/x", "refs/heads/x"},
		{"two remotes, none is origin", "one two", []string{"push.default current"}, "origin", "refs/heads/x", "refuses"},
		{"two remotes", "origin fork", []string{"push.default current"}, "origin", "refs/heads/x", "refs/heads/x"},
		{"the settings of a remote that is not there", "hub", []string{"remote.origin.prune true", "push.default current"}, "origin", "refs/heads/x", "refuses"},
		{"pushDefault", "origin fork", []string{"push.default current", "remote.pushDefault fork"}, "fork", "refs/heads/x", "refs/heads/x"},
		{"pushRemote", "origin fork", []string{"push.default current", "remote.pushDefault origin", "branch.x.pushRemote fork"}, "fork", "refs/heads/x", "refs/heads/x"},
		{"the remote of the branch", "origin fork", []string{"push.default current", "branch.x.remote fork"}, "fork", "refs/heads/x", "refs/heads/x"},
		{"pushDefault goes first", "origin fork", []string{"push.default current", "remote.pushDefault origin", "branch.x.remote fork"}, "origin", "refs/heads/x", "refs/heads/x"},
		{"the last one counts", "origin fork", []string{"push.default current", "remote.pushDefault origin", "remote.pushDefault fork"}, "fork", "refs/heads/x", "refs/heads/x"},
		{"an address", "origin", []string{"push.default current", "branch.x.pushRemote " + away}, away, "refs/heads/x", "refs/heads/x"},
		{"simple, another name there", "origin", []string{"branch.x.remote origin", "branch.x.merge refs/heads/stable"}, "origin", "refs/heads/x", "refuses"},
		{"simple, to a fork", "origin fork", []string{"branch.x.remote origin", "branch.x.merge refs/heads/stable", "branch.x.pushRemote fork"}, "fork", "refs/heads/x", "refs/heads/x"},
		{"upstream", "origin", []string{"push.default upstream", "branch.x.remote origin", "branch.x.merge refs/heads/stable"}, "origin", "refs/heads/stable", "refs/heads/stable"},
		{"tracking is the old name of that", "origin", []string{"push.default tracking", "branch.x.remote origin", "branch.x.merge refs/heads/stable"}, "origin", "refs/heads/stable", "refs/heads/stable"},
		{"upstream, nothing followed", "origin", []string{"push.default upstream", "push.autoSetupRemote true"}, "origin", "refs/heads/x", "refs/heads/x"},
		{"current, another name there", "origin", []string{"push.default current", "branch.x.remote origin", "branch.x.merge refs/heads/stable"}, "origin", "refs/heads/x", "refs/heads/x"},
		{"nothing", "origin", []string{"push.default nothing"}, "origin", "refs/heads/x", "refuses"},
		{"matching", "origin", []string{"push.default matching"}, "origin", "", "refs/heads/main refs/heads/stable"},
		{"matching at a fork", "origin fork", []string{"push.default matching", "branch.x.pushRemote fork"}, "fork", "", "refs/heads/main refs/heads/stable"},
		{"a remote gets all", "origin", []string{"remote.origin.push refs/heads/*:refs/heads/*"}, "origin", "", "refs/heads/main refs/heads/stable refs/heads/x"},
		{"a remote gets two", "origin", []string{"remote.origin.push refs/heads/x:refs/heads/x", "remote.origin.push refs/heads/main:refs/heads/main"}, "origin", "", "refs/heads/main refs/heads/x"},
		{"a remote gets one", "origin", []string{"remote.origin.push HEAD:refs/heads/stable"}, "origin", "refs/heads/stable", "refs/heads/stable"},
		{"a remote gets one by its name", "origin", []string{"remote.origin.push +refs/heads/x:refs/heads/stable"}, "origin", "refs/heads/stable", "refs/heads/stable"},
		{"a remote gets the branch", "origin", []string{"remote.origin.push HEAD"}, "origin", "refs/heads/x", "refs/heads/x"},
		{"a remote gets a tag", "origin", []string{"remote.origin.push refs/tags/t:refs/tags/t"}, "origin", "", "refs/tags/t"},
		{"a mirror", "origin", []string{"remote.origin.mirror true"}, "origin", "", "refs/heads/main refs/heads/stable refs/heads/x refs/remotes/origin/HEAD refs/remotes/origin/main refs/remotes/origin/stable refs/tags/t"},
		{"no mirror", "origin", []string{"remote.origin.mirror false", "push.default current"}, "origin", "refs/heads/x", "refs/heads/x"},
		{"another remote gets all", "origin fork", []string{"remote.fork.push refs/heads/*:refs/heads/*", "push.default current"}, "origin", "refs/heads/x", "refs/heads/x"},
	} {
		t.Run(x.when, func(t *testing.T) {
			r := two(t, strings.Fields(x.remotes)...)
			if !isDir(away) {
				in(t, r, "init", "-q", "--bare", away)
			}
			in(t, r, "tag", "t")
			in(t, r, "branch", "--no-track", "stable", "main")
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
				if does := cmp.Or(strings.Join(to, " "), "refuses"); does != x.does {
					t.Errorf("git: %s, want %s", does, x.does)
				} else if does != "refuses" && address != addressOf(t, r, x.remote) {
					t.Errorf("git goes to %s", address)
				}
				if x.branch != "" && len(to) > 0 && !slices.Equal(to, []string{x.branch}) {
					t.Errorf("git pushes %q", to)
				} else if x.branch == "" && len(to) == 1 && strings.HasPrefix(to[0], "refs/heads/") {
					t.Errorf("git pushes only %q", to)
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

// A push that names a branch without a colon goes where the settings send that branch.
func TestThePushOfANamedBranch(t *testing.T) {
	r := two(t, "origin", "fork")
	in(t, r, "tag", "t")
	in(t, r, "switch", "-q", "-c", "a/b", "--no-track")
	in(t, r, "switch", "-q", "-c", "x")
	in(t, r, "commit", "-q", "--allow-empty", "-m", "of x")
	config := filepath.Join(r, ".git", "config")
	begin, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	upstream := []string{"push.default upstream", "branch.x.remote origin", "branch.x.merge refs/heads/main"}
	for _, x := range []struct {
		when string
		set  []string
		args string
		want string // nothing if it is not surely one place
		does string // of git
	}{
		{"nothing is set", nil, "origin x", "refs/heads/x", "refs/heads/x"},
		{"nothing is set", nil, "-u origin a/b", "refs/heads/a/b", "refs/heads/a/b"},
		{"simple, another name there", upstream[1:], "origin x", "refs/heads/x", "refs/heads/x"},
		{"current", []string{"push.default current"}, "origin x", "refs/heads/x", "refs/heads/x"},
		{"matching", []string{"push.default matching"}, "origin x", "refs/heads/x", "refs/heads/x"},
		{"upstream", upstream, "origin x", "refs/heads/main", "refs/heads/main"},
		{"upstream", upstream, "-u origin x", "refs/heads/main", "refs/heads/main"},
		{"upstream", upstream, "origin refs/heads/x", "refs/heads/main", "refs/heads/main"},
		{"upstream", upstream, "origin heads/x", "refs/heads/main", "refs/heads/main"},
		{"upstream, at a fork", upstream, "fork x", "refs/heads/main", "refs/heads/main"},
		{"upstream, another branch", upstream, "origin a/b", "refs/heads/a/b", "refs/heads/a/b"},
		{"tracking", append([]string{"push.default tracking"}, upstream[1:]...), "origin x", "refs/heads/main", "refs/heads/main"},
		{"upstream, of here", []string{"push.default upstream", "branch.x.remote .", "branch.x.merge refs/heads/main"}, "origin x", "refs/heads/main", "refs/heads/main"},
		{"upstream, two of them", append([]string{"branch.x.merge refs/heads/stable"}, upstream...), "origin x", "refs/heads/x", "refs/heads/x"},
		{"upstream, without a remote", []string{"push.default upstream", "branch.x.merge refs/heads/main"}, "origin x", "refs/heads/x", "refs/heads/x"},
		{"upstream, a short name", []string{"push.default upstream", "branch.x.remote origin", "branch.x.merge main"}, "origin x", "", "refs/heads/main"},
		{"the remote gets it", []string{"remote.origin.push refs/heads/x:refs/heads/main"}, "origin x", "refs/heads/main", "refs/heads/main"},
		{"the remote gets it, and upstream", append([]string{"remote.origin.push refs/heads/x:refs/heads/stable"}, upstream...), "origin x", "refs/heads/stable", "refs/heads/stable"},
		{"the remote gets another one", append([]string{"remote.origin.push refs/heads/a/b:refs/heads/stable"}, upstream...), "origin x", "refs/heads/main", "refs/heads/main"},
		{"another remote gets it", []string{"remote.fork.push refs/heads/x:refs/heads/main"}, "origin x", "refs/heads/x", "refs/heads/x"},
		{"the remote gets it by a short name", []string{"remote.origin.push refs/heads/x:main"}, "origin x", "", "refs/heads/main"},
		{"the remote gets it as it is", []string{"remote.origin.push refs/heads/x"}, "origin x", "refs/heads/x", "refs/heads/x"},
		{"the remote gets HEAD", []string{"remote.origin.push HEAD:refs/heads/main"}, "origin x", "refs/heads/x", "refs/heads/x"},
		{"the remote gets a short one", []string{"remote.origin.push x:refs/heads/main"}, "origin x", "refs/heads/x", "refs/heads/x"},
		{"the remote gets all", []string{"remote.origin.push +refs/heads/*:refs/heads/*"}, "origin x", "refs/heads/x", "refs/heads/x"},
		{"the remote gets all elsewhere", []string{"remote.origin.push refs/heads/*:refs/heads/me/*"}, "origin a/b", "refs/heads/me/a/b", "refs/heads/me/a/b"},
		{"the first one counts", []string{"remote.origin.push refs/heads/*:refs/heads/me/*", "remote.origin.push refs/heads/x:refs/heads/main"}, "origin x", "refs/heads/me/x", "refs/heads/me/x"},
		{"the remote gets all as tags", []string{"remote.origin.push refs/heads/*:refs/tags/*"}, "origin x", "refs/tags/x", "refs/tags/x"},
		{"the remote does not get it", []string{"remote.origin.push ^refs/heads/x", "remote.origin.push refs/heads/*:refs/heads/me/*"}, "origin x", "", "refs/heads/me/x"},
		{"the remote gets it for a review", []string{"remote.origin.push refs/heads/*:refs/for/*"}, "origin x", "", "refs/for/x"},
		{"a mirror", []string{"remote.origin.mirror true"}, "origin x", "refs/heads/x", "refuses"},
		// These do not go by the settings.
		{"HEAD", upstream, "origin HEAD", "", "refs/heads/x"},
		{"@", upstream, "origin @", "", "refs/heads/x"},
		{"with force", upstream, "origin +x", "", "refs/heads/x"},
		{"both sides", upstream, "origin x:x", "", "refs/heads/x"},
		{"HEAD, the remote gets it", []string{"remote.origin.push refs/heads/x:refs/heads/main"}, "origin HEAD", "", "refs/heads/x"},
	} {
		if err := os.WriteFile(config, begin, 0o644); err != nil {
			t.Fatal(err)
		}
		set(t, r, x.set...)
		words := strings.Fields(strings.TrimPrefix(x.args, "-u "))
		if ref := words[1]; !strings.ContainsAny(ref, ":+@") && ref != "HEAD" {
			p, err := PushesOf(t.Context(), r)
			names, _ := kinds.Names(ref)
			if got := p.Named(words[0], names[len(names)-1], false); err != nil || got != x.want {
				t.Errorf("%s: %s: %q %v, want %q", x.when, x.args, got, err, x.want)
			}
			if x.want != "" && x.does != "refuses" && x.want != x.does {
				t.Errorf("%s: %s: that is not what git does", x.when, x.args)
			}
		}
		_, to := went(t, r, append([]string{"--dry-run"}, strings.Fields(x.args)...)...)
		if does := cmp.Or(strings.Join(to, " "), "refuses"); does != x.does {
			t.Errorf("%s: %s: git: %s, want %s", x.when, x.args, does, x.does)
		}
	}
	p, err := PushesOf(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	p.set["push.default"] = []string{"upstream"}
	if got := p.Named("origin", "y", true); got != "" {
		t.Errorf("it is not told what y follows: %q", got)
	}
}

// Tags that go along are held against what git sends.
func TestTagsThatGoAlong(t *testing.T) {
	base := two(t, "origin", "fork")
	in(t, base, "switch", "-q", "-c", "x", "--no-track")
	in(t, base, "commit", "-q", "--allow-empty", "-m", "of x")
	in(t, base, "config", "push.followTags", "true")
	const later, before = "2100000000 +0000", "1000000000 +0000"
	for _, x := range []struct {
		when string
		do   []string
		made string // when a tag was made
		args string
		want string // the tag that goes along
		does string // of git, if that is something else
	}{
		{"no tag", nil, later, "origin x", "", ""},
		{"a tag without a text", []string{"tag light"}, later, "origin x", "", ""},
		{"on what goes", []string{"tag -a deep -m d"}, later, "origin x", "deep", ""},
		{"on what goes, by HEAD", []string{"tag -a deep -m d"}, later, "origin HEAD", "deep", ""},
		{"on what goes, made long ago", []string{"tag -a deep -m d"}, before, "origin x", "deep", ""},
		{"on what the remote has", []string{"tag -a new -m d main"}, later, "origin x", "new", ""},
		{"on what the remote has, with a delete", []string{"tag -a new -m d main"}, later, "origin :stable", "new", ""},
		{"on what the remote has, and it has the tag", []string{"tag -a old -m d main", "push -q --no-follow-tags origin old"}, before, "origin x", "", ""},
		{"a tag of something else", []string{"switch -q -c z", "commit -q --allow-empty -m z", "tag -a side -m d", "switch -q x"}, later, "origin x", "", ""},
		{"the remote has it all", []string{"tag -a deep -m d", "push -q origin x"}, before, "origin x", "", ""},
		{"the remote has it all, not the fork", []string{"tag -a deep -m d", "push -q origin x"}, before, "fork x", "deep", ""},
		{"a tag that the remote has", []string{"tag -a deep -m d", "push -q origin deep"}, before, "origin x", "deep", "nothing"},
	} {
		t.Run(x.when, func(t *testing.T) {
			r := t.TempDir()
			if err := os.CopyFS(r, os.DirFS(base)); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_COMMITTER_DATE", x.made)
			for _, c := range x.do {
				in(t, r, strings.Fields(c)...)
			}
			p, err := PushesOf(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			f := strings.Fields(x.args)
			from, _, _ := strings.Cut(f[1], ":")
			sent := []string{}
			if from != "" {
				sent = append(sent, from)
			}
			got, err := p.Along(t.Context(), f[0], false, sent...)
			if along, _ := p.Tags(); err != nil || !along || got != x.want {
				t.Errorf("%q %v %v, want %q", got, along, err, x.want)
			}
			_, to := went(t, r, append([]string{"--dry-run"}, f...)...)
			tags := []string{}
			for _, ref := range to {
				if t, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
					tags = append(tags, t)
				}
			}
			if does := strings.Join(tags, " "); len(to) == 0 || does != x.want && !(x.does == "nothing" && does == "") {
				t.Errorf("git sends %q", to)
			}
		})
	}

	in(t, base, "tag", "-a", "deep", "-m", "d")
	p, err := PushesOf(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	over, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	if got, err := p.Along(over, "origin", false, "x"); err == nil {
		t.Errorf("no time left: %q", got)
	}
	notes := filepath.Join(base, "notes.txt")
	write(t, notes, "keep")
	for _, name := range []string{"--output=notes.txt", "--output=new.txt", "-x", "--branches"} {
		if got, err := p.Along(t.Context(), "origin", false, "x", name); err == nil {
			t.Errorf("%s is no name: %q", name, got)
		}
	}
	if got, err := os.ReadFile(notes); err != nil || string(got) != "keep" {
		t.Errorf("a file changed: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(base, "new.txt")); err == nil {
		t.Error("there is a new file")
	}
	if got, err := p.Along(t.Context(), "origin", true, "gone"); err != nil || got != "deep" {
		t.Errorf("each branch: %q %v", got, err)
	}
	for key, want := range map[string][2]bool{"true": {true, true}, "YES": {true, true}, "false": {}, "0": {}} {
		in(t, base, "config", "push.followTags", key)
		in(t, base, "config", "tag.gpgSign", key)
		p, err := PushesOf(t.Context(), base)
		if along, all := p.Tags(); err != nil || along != want[0] || all != want[1] {
			t.Errorf("%s: %v %v %v", key, along, all, err)
		}
	}
}

func TestWhereARemoteIsKept(t *testing.T) {
	for _, x := range []struct {
		fetch []string
		want  string
		fails bool
	}{
		{nil, "fork", false},
		{[]string{"+refs/heads/*:refs/remotes/fork/*"}, "fork", false},
		{[]string{"+refs/heads/main:refs/remotes/fork/main", "+refs/tags/*:refs/tags/*"}, "fork", false},
		{[]string{"+refs/heads/*:refs/remotes/hub/*"}, "hub", false},
		{[]string{"+refs/heads/*:refs/heads/*"}, "fork", false},
		{[]string{"+refs/heads/*:refs/remotes/hub/*", "+refs/heads/x:refs/remotes/lab/x"}, "", true},
		{[]string{"+refs/heads/*:refs/remotes/hub/my-*"}, "", true},
	} {
		p := Pushes{set: map[string][]string{"remote.fork.fetch": x.fetch}}
		if got, err := p.Place("fork"); got != x.want || (err != nil) != x.fails {
			t.Errorf("%q: %q %v", x.fetch, got, err)
		}
	}
}
