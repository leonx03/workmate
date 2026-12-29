package app

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// at makes that something is known of a remote.
func at(t *testing.T, dir string, refs ...string) {
	t.Helper()
	for _, ref := range refs {
		gitIn(t, dir, "update-ref", ref, "HEAD")
	}
}

func judged(t *testing.T, a *App, session string, want string, commands ...string) {
	t.Helper()
	for _, c := range commands {
		act := agent.Action{What: wire.Run, Command: c, Now: begins(a, session)}
		if got := a.decide(session, act); got != want {
			t.Errorf("%s, want %s: %s (%s)", got, want, c, a.why(session, act))
		}
	}
}

// The promise about the main branch and about tags holds for every way to write a
// name.
func TestEveryWayToWriteAName(t *testing.T) {
	a, dir := hasAll(t)
	at(t, dir, "refs/heads/fix", "refs/heads/a/b", "refs/heads/tags/own", "refs/heads/heads/own", "refs/tags/autumn", "refs/remotes/origin/far", "refs/remotes/origin/main", "refs/remotes/origin/tags/far")
	gitIn(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	judged(t, a, "copy", wire.Asks,
		"git push origin main", "git push origin heads/main", "git push origin refs/heads/main", "git push origin +main", "git push origin +heads/main", "git push -u origin heads/main", "git push --force origin heads/main",
		"git push origin HEAD:main", "git push origin HEAD:heads/main", "git push origin +HEAD:heads/main", "git push origin fix:heads/main", "git push origin heads/fix:heads/main", "git push origin heads/main:heads/main", "git push origin fix heads/main",
		"git push origin --delete main", "git push origin --delete heads/main", "git push origin -d heads/main", "git push -d origin heads/main", "git push origin :main", "git push origin :heads/main", "git push origin :refs/heads/main",
		"git switch main && git push", "git checkout heads/main && git push origin HEAD", "git checkout main && git push origin HEAD",
		"git push origin autumn", "git push origin tags/autumn", "git push origin refs/tags/autumn", "git push origin +tags/autumn", "git push origin HEAD:tags/autumn", "git push origin autumn:tags/autumn", "git push origin tag autumn", "git push origin --delete tags/autumn",
		"git push origin tags/v1.2", "git push origin HEAD:tags/v1.2", "git push origin HEAD:tags/new", "git tag new && git push origin new", "git tag new && git push origin tags/new", "git tag -a new -m x && git push origin tags/new",
		"git tag main && git push origin --delete main",
		"git push origin autumn:new", "git push origin tags/autumn:new", "git push origin refs/tags/autumn:new", "git push origin +autumn:new", "git push origin autumn:heads/new", "git push origin v1.2:new", "git tag new && git push origin new:other", "git push origin $X:new",
		"git switch main -- && git push origin HEAD", "git checkout main -- && git push origin HEAD", "git switch @{-1} && git push origin HEAD", "git checkout @{-1} && git push origin HEAD", "git switch --force-create main fix && git push origin HEAD", "git switch --force-create=main fix && git push origin HEAD", "git switch -Cmain fix && git push origin HEAD", "git checkout -fBmain fix && git push", "git switch --new-option main && git push origin HEAD",
		"git -c alias.push=status push origin main", "git -c 'alias.push=!ls' push origin main", "git -c alias.p='push origin a b c d' p", "git -c alias.P='push origin main' p", "git -c alias.switch=status switch main && git push origin HEAD",
		"git -c push.default=upstream push", "git -c push.default=upstream push origin fix", "git -c remote.pushDefault=fork push", "git --config-env=push.default=X push", "GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=push.default GIT_CONFIG_VALUE_0=upstream git push", "export GIT_CONFIG_GLOBAL=x; git push",
	)
	judged(t, a, "copy", wire.Yes,
		"git push", "git push origin fix", "git push -u origin fix", "git push origin new", "git push -u origin new", "git push origin a/b", "git push origin heads/a/b", "git push origin HEAD", "git push -u origin HEAD", "git push origin HEAD:new", "git push origin HEAD:refs/heads/a/c",
		"git push origin heads/fix", "git push origin refs/heads/fix", "git push origin HEAD:heads/fix", "git push origin +fix", "git push --force-with-lease origin fix", "git push origin fix:fix",
		"git push origin heads/own", "git push origin tags/own", "git push origin refs/heads/tags/own", "git push origin refs/heads/heads/own", "git push origin HEAD:refs/heads/heads/main", "git push origin HEAD:refs/heads/tags/new",
		"git push origin --delete fix", "git push origin -d heads/fix", "git push origin :fix", "git push origin --delete tags/far", "git push origin --delete a/b",
		"git switch -c tags/mine && git push -u origin tags/mine", "git switch -c new && git push -u origin HEAD", "git switch -c new && git push", "git checkout -b new origin/main && git push -u origin new", "git switch fix && git push", "git checkout heads/fix && git push",
		"git tag -d old && git push origin --delete old", "git tag new && git push origin fix",
		"git push origin fix:new", "git push origin heads/fix:new", "git push origin tags/own:new", "git push origin autumn:far", "git push origin $X:far", "git push origin fix:heads/new",
		"git checkout -- a.txt && git push origin HEAD", "git checkout main -- a.txt && git push origin HEAD", "git checkout HEAD && git push origin HEAD", "git switch -Cnew fix && git push -u origin HEAD", "git switch --create=new && git push", "git checkout -qb new && git push -u origin new", "git switch fix -- && git push", "git checkout --conflict=merge fix && git push",
		"git -c user.name=x push", "git -c core.autocrlf=false push origin fix", "git -c user.name=x push -u origin HEAD", "GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=user.name GIT_CONFIG_VALUE_0=x git push", "GIT_TERMINAL_PROMPT=0 git push", "git -c push.default=upstream status && git push",
	)
	t.Run("no time left", func(t *testing.T) {
		long := longSeen
		defer func() { longSeen = long }()
		longSeen = -1
		judged(t, a, "copy", wire.Asks, "git push origin heads/main", "git push origin tags/own", "git push origin heads/fix", "git push origin fix", "git push", "git switch fix && git push")
	})
	t.Run("git gives an error", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
		judged(t, a, "copy", wire.Asks, "git push origin heads/main", "git push origin tags/own", "git push origin heads/fix", "git push origin fix", "git push", "git switch fix && git push")
	})
}

// A push that names nothing is judged by the remote and the branch that git uses.
func TestTheRemoteThatGitUses(t *testing.T) {
	const fork = "https://github.com/me/fork.git"
	for when, x := range map[string]struct {
		do         []string
		asks, goes []string
		offers     string // for the first that asks
	}{
		"origin only": {
			goes: []string{"git push", "git push -u origin HEAD", "git switch -c new && git push", "git switch fix && git push"},
			asks: []string{"git switch main && git push"}, offers: "land me/shop",
		},
		"one remote of another name": {
			do:   []string{"remote rename origin hub", "update-ref refs/remotes/hub/stable HEAD", "symbolic-ref refs/remotes/hub/HEAD refs/remotes/hub/stable"},
			goes: []string{"git push", "git push -u hub HEAD", "git push hub fix", "git switch -c new && git push"},
			asks: []string{"git switch -c stable && git push", "git push hub stable", "git switch main && git push"}, offers: "land me/shop",
		},
		"one remote of another name that says nothing": {
			do:   []string{"remote rename origin hub"},
			goes: []string{"git push", "git push -u hub HEAD", "git switch -c new && git push"},
			asks: []string{"git switch main && git push"}, offers: "land me/shop",
		},
		"a healthy fork": {
			do:   []string{"remote add up " + fork, "update-ref refs/remotes/up/main HEAD", "update-ref refs/remotes/origin/main HEAD", "symbolic-ref refs/remotes/up/HEAD refs/remotes/up/main", "symbolic-ref refs/remotes/origin/HEAD refs/remotes/origin/main", "config remote.pushDefault origin", "config branch.workmate/abc.remote up", "config branch.workmate/abc.merge refs/heads/main"},
			goes: []string{"git push", "git push -u origin HEAD", "git push origin fix", "git switch -c new && git push", "git switch -c new up/main && git push", "git switch fix && git push", "git push up fix"},
			asks: []string{"git switch main && git push", "git push up main"}, offers: "land me/shop",
		},
		"the branch goes to a fork": {
			do:   []string{"remote add fork " + fork, "update-ref refs/remotes/fork/stable HEAD", "symbolic-ref refs/remotes/fork/HEAD refs/remotes/fork/stable", "config branch.workmate/abc.pushRemote fork", "branch stable", "config branch.stable.pushRemote fork"},
			goes: []string{"git push", "git switch fix && git push", "git switch -c new && git push"},
			asks: []string{"git switch stable && git push", "git switch stable && git push fork", "git switch -c other && git switch stable && git push"}, offers: "land me/fork",
		},
		"a branch that only the fork has": {
			do:   []string{"remote add fork " + fork, "update-ref refs/remotes/fork/stable HEAD", "update-ref refs/remotes/fork/topic HEAD", "symbolic-ref refs/remotes/fork/HEAD refs/remotes/fork/stable"},
			goes: []string{"git push", "git switch topic && git push", "git checkout topic && git push", "git checkout a.txt && git push"},
			asks: []string{"git switch stable && git push", "git checkout stable && git push", "git switch -c stable fork/stable && git push", "git switch --track fork/stable && git push"}, offers: "land me/fork",
		},
		"every branch on both sides": {
			do:   []string{"config push.default matching"},
			goes: []string{"git push origin HEAD", "git push origin fix"},
			asks: []string{"git push", "git push origin", "git switch -c new && git push"}, offers: "land me/shop",
		},
		"the remote gets each branch by its name": {
			do:   []string{"config remote.origin.push refs/heads/*:refs/heads/me/*"},
			goes: []string{"git push origin fix", "git push -u origin $(git branch --show-current)"},
			asks: []string{"git push origin main"}, offers: "land me/shop",
		},
		"the remote gets one branch as the main one": {
			do:   []string{"config remote.origin.push refs/heads/fix:refs/heads/main"},
			goes: []string{"git push origin new", "git push origin HEAD", "git push origin fix:fix", "git push origin +fix"},
			asks: []string{"git push origin fix", "git push -u origin heads/fix", "git push origin refs/heads/fix"}, offers: "land me/shop",
		},
		"each new one follows where it starts": {
			do:   []string{"config push.default upstream"},
			goes: []string{"git push -u origin fix", "git push -u origin new", "git switch -c new && git push -u origin new", "git switch -c new --no-track origin/main && git push -u origin new", "git switch -c new origin/fix && git push origin new", "git switch -c new origin/main && git push -u origin HEAD", "git switch -c new origin/main && git push origin fix"},
			asks: []string{"git switch -c new origin/main && git push -u origin new", "git checkout -b new origin/main && git push origin $(git branch --show-current)", "git switch -c new origin/main || true; git push origin new"}, offers: "land me/shop",
		},
		"a fork that is kept under another name": {
			do:   []string{"remote add fork " + fork, "config remote.fork.fetch +refs/heads/*:refs/remotes/hub/*", "update-ref refs/remotes/hub/stable HEAD", "symbolic-ref refs/remotes/hub/HEAD refs/remotes/hub/stable", "branch stable", "config branch.stable.pushRemote fork", "config branch.workmate/abc.pushRemote fork"},
			goes: []string{"git push", "git push fork fix", "git push -u fork HEAD"},
			asks: []string{"git switch stable && git push", "git push fork stable", "git push fork HEAD:stable", "git push fork main"}, offers: "land me/fork",
		},
		"the remote gets all": {
			do:   []string{"config remote.origin.push refs/heads/*:refs/heads/*"},
			goes: []string{"git push origin HEAD"},
			asks: []string{"git push", "git push origin"}, offers: "land me/shop",
		},
		"the remote gets the main branch": {
			do:   []string{"config remote.origin.push HEAD:refs/heads/main"},
			goes: []string{"git push origin HEAD:fix"},
			asks: []string{"git push", "git push origin"}, offers: "land me/shop",
		},
		"the remote gets one other": {
			do:   []string{"config remote.origin.push HEAD:refs/heads/fix"},
			goes: []string{"git push", "git push origin"},
		},
		"it follows the main branch": {
			do:   []string{"config push.default upstream", "config branch.workmate/abc.remote origin", "config branch.workmate/abc.merge refs/heads/main"},
			goes: []string{"git switch -c new && git push", "git push origin HEAD", "git push origin @", "git push origin fix", "git push origin workmate/abc:workmate/abc"},
			asks: []string{"git push", "git switch -c new origin/main && git push", "git switch -c -x; git push", "git push origin workmate/abc", "git push -u origin $(git branch --show-current)", "git push origin heads/workmate/abc"}, offers: "land me/shop",
		},
		"simple, current and nothing": {
			do:   []string{"config push.default nothing"},
			goes: []string{"git push", "git -C . push", "git push origin fix"},
			asks: []string{"git switch main && git push"}, offers: "land me/shop",
		},
		"an address": {
			do:   []string{"config branch.workmate/abc.pushRemote " + fork, "config branch.main.pushRemote " + fork},
			goes: []string{"git push"},
			asks: []string{"git switch main && git push"}, offers: "land me/fork",
		},
		"on no branch": {
			do:   []string{"-C .workmate/one checkout -q --detach"},
			goes: []string{"git push origin HEAD:fix", "git switch -c new && git push"},
			asks: []string{"git push", "git push origin HEAD"}, offers: "land me/shop",
		},
	} {
		t.Run(when, func(t *testing.T) {
			a, dir := hasAll(t)
			at(t, dir, "refs/heads/fix", "refs/remotes/origin/fix", "refs/remotes/origin/main")
			for _, c := range x.do {
				gitIn(t, dir, strings.Fields(c)...)
			}
			judged(t, a, "copy", wire.Yes, x.goes...)
			judged(t, a, "copy", wire.Asks, x.asks...)
			if len(x.asks) > 0 {
				act := agent.Action{What: wire.Run, Command: x.asks[0], Now: begins(a, "copy")}
				if got := a.kindsOf("copy", act); !slices.Equal(got, []string{x.offers}) {
					t.Errorf("it offers %q, want %q: %s", got, x.offers, x.asks[0])
				}
			}
		})
	}
}

// The promise holds for each sign in a name.
func TestEverySignInAName(t *testing.T) {
	a, dir := hasAll(t)
	at(t, dir, "refs/heads/fix", "refs/heads/één", "refs/remotes/origin/main")
	for _, x := range []struct {
		power  bool
		want   string
		names  []string
		places []string
	}{
		{false, wire.Asks, []string{"\ue338", "\ue339", "fix\ue338", "fix\ue339x", `$'fix\ue338'`, `$'\xee\x8c\xb9'`}, []string{"git push origin %", "git push origin %:new", "git push origin fix:%", "git push % fix", "git switch % && git push", "git switch -c % && git push"}},
		{true, wire.Asks, []string{"\ue338", "\ue339", "fix\ue338", "fix\ue339x", "\"fix`u{e338}\"", "\"`u{e339}\""}, []string{"git push origin %", "git push origin %:new", "git push origin fix:%", "git push % fix", "git switch %; git push", "git switch -c %; git push"}},
		{false, wire.Yes, []string{"één", "naïve", "修正", "fix-🎉"}, []string{"git push origin %", "git push -u origin fix:%", "git switch -c x-% && git push -u origin HEAD"}},
		{true, wire.Yes, []string{"één", "naïve", "修正", "fix-🎉"}, []string{"git push origin %", "git push -u origin fix:%", "git switch -c x-%; git push -u origin HEAD"}},
	} {
		for _, place := range x.places {
			for _, name := range x.names {
				act := agent.Action{What: wire.Run, Command: strings.ReplaceAll(place, "%", name), Now: begins(a, "copy"), Power: x.power}
				if got := a.decide("copy", act); got != x.want {
					t.Errorf("PowerShell %v: %s, want %s: %q (%s)", x.power, got, x.want, act.Command, a.why("copy", act))
				}
			}
		}
	}
}

// A tag that goes along by the settings is a push of a tag.
func TestATagThatGoesAlong(t *testing.T) {
	a, dir := hasAll(t)
	t.Setenv("GIT_COMMITTER_DATE", "1500000000 +0000")
	at(t, dir, "refs/heads/fix", "refs/remotes/origin/main", "refs/remotes/origin/fix")
	gitIn(t, dir, "tag", "light")
	pushes := []string{"git push", "git push origin fix", "git push -u origin HEAD", "git push -u origin new", "git switch -c new && git push", "git push origin fix:new"}
	judged(t, a, "copy", wire.Yes, append(pushes, "git tag -a new -m x && git push")...)
	gitIn(t, dir, "config", "push.followTags", "true")
	judged(t, a, "copy", wire.Yes, append(pushes, "git tag new && git push", "git tag -l && git push", "git tag -a new -m x && git push --no-follow-tags")...)
	judged(t, a, "copy", wire.Asks, "git tag -a new -m x && git push", "git tag -am x new; git push origin fix")
	t.Run("a tag that was there before", func(t *testing.T) {
		t.Setenv("GIT_COMMITTER_DATE", "1400000000 +0000")
		gitIn(t, dir, "tag", "-a", "old", "-m", "x")
		judged(t, a, "copy", wire.Yes, pushes...)
		for c, want := range map[string]string{
			"git push 2>&1": wire.Yes, "git push 2>&1 | Out-String": wire.Yes, "git push origin fix *> out.txt": wire.Yes, "git push origin fix 2>$null": wire.Yes, "git push -u origin HEAD > out.txt": wire.Yes,
			"git push origin main 2>&1": wire.Asks, "echo \"`u{41\"; git push origin main": wire.Asks, "echo \"`u{41\"; git push origin fix": wire.Yes, "git push origin main *> out.txt": wire.Asks, "git push origin main>out.txt": wire.Asks, "git switch main 2>&1 | Out-Null; git push": wire.Asks, "git push origin '>x:main'": wire.Asks,
		} {
			act := agent.Action{What: wire.Run, Command: c, Now: begins(a, "copy"), Power: true}
			if got := a.decide("copy", act); got != want {
				t.Errorf("PowerShell: %s, want %s: %s (%s)", got, want, c, a.why("copy", act))
			}
		}
	})
	gitIn(t, dir, "config", "tag.gpgSign", "true")
	judged(t, a, "copy", wire.Asks, "git tag new && git push")
	gitIn(t, dir, "config", "tag.gpgSign", "false")

	t.Setenv("GIT_COMMITTER_DATE", "1600000000 +0000")
	gitIn(t, dir, "tag", "-a", "autumn", "-m", "x")
	judged(t, a, "copy", wire.Asks, pushes...)
	keep := filepath.Join(a.works.get("copy").Dir, "notes.txt")
	put1(t, keep, "keep")
	judged(t, a, "copy", wire.Asks, "git push origin +--output=notes.txt:x", "git push origin +--output=new.txt:x", "git switch -c --output=notes.txt && git push", "git push origin $X:refs/heads/x")
	if got, err := os.ReadFile(keep); err != nil || string(got) != "keep" {
		t.Errorf("a file changed: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(keep), "new.txt")); err == nil {
		t.Error("there is a new file")
	}
	judged(t, a, "copy", wire.Yes, "git push --no-follow-tags", "git push --no-follow-tags origin fix")
	act := agent.Action{What: wire.Run, Command: "git push", Now: begins(a, "copy")}
	if got := a.why("copy", act); got != whyRelease+": the tag autumn" {
		t.Errorf("it says %q", got)
	}
	let(t, a, wire.Change{Folder: dir, What: wire.Always, Allow: "land me/shop", To: wire.Yes})
	judged(t, a, "copy", wire.Asks, "git push", "git push origin main")
	gitIn(t, dir, "config", "push.followTags", "false")
	judged(t, a, "copy", wire.Yes, append(pushes, "git push origin main")...)
}

// A folder that is open for one repository goes by the remote that git uses.
func TestAnOpenFolderAndTheRemoteThatGitUses(t *testing.T) {
	x := newLone(t)
	gitIn(t, x.shop, "remote", "add", "upstream", x.url("me/site"))
	at(t, x.shop, "refs/heads/fix", "refs/heads/far", "refs/remotes/upstream/topic")
	gitIn(t, x.shop, "config", "branch.far.remote", "upstream")
	judged(t, x.a, "in", wire.Yes, "git push", "git push origin fix", "git push -u origin HEAD", "git switch fix && git push", "git switch -c new && git push", "git switch -c new && git push -u origin HEAD")
	judged(t, x.a, "in", wire.No, "git push upstream fix", "git switch far && git push", "git switch topic && git push", "git switch -c new upstream/topic && git push")
	for key, value := range map[string]string{"branch.main.pushRemote": "upstream", "remote.pushDefault": "upstream"} {
		gitIn(t, x.shop, "config", key, value)
		judged(t, x.a, "in", wire.No, "git push")
		judged(t, x.a, "in", wire.Yes, "git push origin fix")
		gitIn(t, x.shop, "config", "--unset", key)
	}
	judged(t, x.a, "in", wire.Yes, "git push", "git -c user.name=x push", "git -c user.name=x push origin fix", "git checkout -- a.txt && git push")
	judged(t, x.a, "in", wire.No, "git -c remote.pushDefault=upstream push", "git -c url.a.insteadOf=b push origin fix", "git --config-env=remote.pushDefault=X push", "GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=remote.pushDefault GIT_CONFIG_VALUE_0=upstream git push", "git switch @{-1} && git push", "git switch --new-option far && git push")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	judged(t, x.a, "in", wire.No, "git push", "git push origin fix")
}

// The main branch of a repository counts by whatever name a folder knows it.
func TestTheMainBranchOfTheRepositoryOfARequest(t *testing.T) {
	a, home := newApp(t)
	says := func(w work, repo, branch string) string {
		return a.endsMain(httptest.NewRequest("DELETE", "http://api.github.com/repos/"+repo+"/git/refs/heads/"+branch, nil), w)
	}
	knows := func(dir, remote, address, main string, others ...string) {
		t.Helper()
		if remote != "origin" {
			gitIn(t, dir, "remote", "add", remote, address)
		}
		for _, b := range append(others, main) {
			if b != "" {
				at(t, dir, "refs/remotes/"+remote+"/"+b)
			}
		}
		if main != "" {
			gitIn(t, dir, "symbolic-ref", "refs/remotes/"+remote+"/HEAD", "refs/remotes/"+remote+"/"+main)
		}
	}
	shop, plain := project(t, "me/shop", home, "shop"), folder(t, home, "plain")
	knows(shop, "origin", "", "main", "old")
	knows(shop, "fork", "https://github.com/me/fork.git", "stable", "old")
	knows(shop, "lab", "https://gitlab.example.com/me/fork.git", "trunk")
	knows(shop, "work", "gh:me/other", "next")
	for _, w := range []work{{Folder: shop}, {Folder: plain, Copies: []repoCopy{{Clone: shop}}}} {
		for _, x := range []struct{ repo, branch, want string }{
			{"me/shop", "main", whyMain}, {"me/shop", "old", ""}, {"me/shop", "stable", ""}, {"me/shop", "a/b", ""}, {"me/shop", "heads/main", ""},
			{"me/fork", "stable", whyMain}, {"ME/Fork", "Stable", whyMain}, {"me/fork", "main", whyMain}, {"me/fork", "old", ""}, {"me/fork", "trunk", ""},
			{"me/fork", "next", whyMain}, {"me/shop", "next", whyMain},
		} {
			if got := says(w, x.repo, x.branch); got != x.want {
				t.Errorf("%d clones: deleting %s in %s: %q, want %q", len(w.Copies), x.branch, x.repo, got, x.want)
			}
		}
	}

	knows(shop, "far", "https://github.com/me/far.git", "", "trunk", "old")
	if got := says(work{Folder: shop}, "me/far", "old"); got != whyMaybe {
		t.Errorf("only other branches are known of it: %q", got)
	}
	if got := says(work{Folder: shop}, "me/shop", "old"); got != "" {
		t.Errorf("that is of another repository: %q", got)
	}
	hub := project(t, "me/hub", home, "hub")
	gitIn(t, hub, "remote", "rename", "origin", "hub")
	knows(hub, "origin", "", "")
	at(t, hub, "refs/remotes/hub/stable")
	gitIn(t, hub, "symbolic-ref", "refs/remotes/hub/HEAD", "refs/remotes/hub/stable")
	for branch, want := range map[string]string{"stable": whyMain, "main": whyMain, "old": ""} {
		if got := says(work{Folder: hub}, "me/hub", branch); got != want {
			t.Errorf("one remote of another name: deleting %s: %q, want %q", branch, got, want)
		}
	}
	put1(t, filepath.Join(hub, ".git", "config"), "[broken")
	if got := says(work{Folder: hub}, "me/hub", "old"); got != whyMaybe {
		t.Errorf("git gives an error: %q", got)
	}
}
