package kinds

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	for ref, want := range map[string]string{
		"main": "[main] [main]", "a/b": "[a/b] [a/b]", "refs/heads/main": "[main] []", "refs/tags/t": "[] [t]", "refs/for/main": "[refs/for/main] [refs/for/main]",
		"heads/main": "[heads/main main] [heads/main]", "tags/t": "[tags/t] [tags/t t]", "heads/a/b": "[heads/a/b a/b] [heads/a/b]",
		"refs/heads/heads/x": "[heads/x] [heads/x]", "refs/heads/tags/x": "[tags/x] [tags/x]", "headsman": "[headsman] [headsman]",
	} {
		branches, tags := Names(ref)
		if got := fmt.Sprint(branches, tags); got != want {
			t.Errorf("%s: %s, want %s", ref, got, want)
		}
	}
}

func TestTheNamesOfAPush(t *testing.T) {
	for c, want := range map[string]string{
		"git push origin refs/heads/main": "push origin main", "git push origin heads/main": "push origin heads/main", "git push origin +heads/main": "push origin heads/main", "git push origin HEAD:heads/main": "push origin heads/main",
		"git push origin -d heads/main": "push origin heads/main", "git push origin tags/t": "push origin tags/t", "git push origin x:tags/t": "push origin tags/t",
		"git push origin refs/heads/heads/x": "push origin refs/heads/heads/x", "git push origin HEAD:refs/heads/tags/x": "push origin refs/heads/tags/x",
		"git tag x && git push origin --delete x": "push origin refs/heads/x", "git push origin --delete v2": "push origin refs/heads/v2", "git push origin --delete refs/tags/t": "push origin",
	} {
		for _, power := range []bool{false, true} {
			if got := landed(Landings(c, inShop(power)), inShop(power).Dir); got != want {
				t.Errorf("%q: %q, want %q", c, got, want)
			}
		}
	}
	for c, want := range map[string]bool{
		"git push origin tags/v1.2": true, "git push origin HEAD:tags/v1.2": true, "git push origin refs/tags/t": true, "git tag t && git push origin tags/t": true, "git tag tags/t && git push origin tags/t": true, "git push origin tag t": true,
		"git push origin refs/tags/t:new": true, "git push origin v1.2:new": true, "git push origin tags/v1.2:new": true, "git tag t && git push origin t:new": true, "git push origin v1.2:refs/heads/x": false, "git push origin x:new": false, "git tag t && git push origin x:new": false,
		"git push origin heads/x": false, "git push origin feature/tags/v1": false, "git push origin --delete tags/v1.2": false, "git tag t && git push origin heads/x": false, "git push origin refs/heads/tags/x": false,
	} {
		if got := Release(c, inShop(false)) != ""; got != want {
			t.Errorf("%q: a release: %v, want %v", c, got, want)
		}
	}
}

func TestWhereASwitchStarts(t *testing.T) {
	for c, want := range map[string]Switch{
		"git switch x; git push":                             {Name: "x", Made: true},
		"git checkout x; git push":                           {Name: "x"},
		"git switch -c x; git push":                          {Name: "x", Made: true, New: true},
		"git switch -c x hub/x; git push":                    {Name: "x", Made: true, New: true, Start: "hub/x"},
		"git checkout -b x --track hub/x; git push":          {Name: "x", Made: true, New: true, Track: true, Start: "hub/x"},
		"git checkout --no-track -b x hub/x; git push":       {Name: "x", Made: true, New: true},
		"git switch --track hub/x; git push":                 {Name: "hub/x", Made: true, Track: true},
		"git checkout -t hub/x && git push --force":          {Name: "hub/x", Made: true, Track: true},
		"git switch -C x hub/x && git add . && git push hub": {Name: "x", Made: true, New: true, Start: "hub/x"},
		"git switch x && git push -u hub HEAD && git status": {Name: "x", Made: true},
	} {
		list := Landings(c, inShop(false))
		if len(list) != 1 || len(list[0].On) != 1 || list[0].On[0] != want {
			t.Errorf("%q: %+v, want %+v", c, list, want)
		}
	}
}

// What a push says of the names in it.
func TestWhatAPushSays(t *testing.T) {
	for c, want := range map[string]string{
		"git push": "[] [] [HEAD]", "git push origin": "[] [] [HEAD]", "git push origin HEAD": "[] [] [HEAD]", "git push -u origin @": "[] [] [@]", "git push origin x": "[x] [] [x]", "git push -u origin x a/b": "[x a/b] [] [x a/b]",
		"git push origin refs/heads/x": "[refs/heads/x] [] [refs/heads/x]", "git push origin +x": "[] [] [x]", "git push origin x:x": "[] [{x x}] [x]", "git push origin x:refs/heads/y": "[] [] [x]", "git push origin HEAD:y": "[] [] [HEAD]", "git push origin @:y": "[] [] [@]",
		"git push origin --delete x": "[] [] []", "git push origin :x": "[] [] []", "git push --all": "[] [] []",
		"git push origin $(git branch --show-current)": "[HEAD] [] [HEAD]", `git push -u origin "$(git rev-parse --abbrev-ref HEAD)"`: "[HEAD] [] [HEAD]", "git push origin refs/heads/$(git branch --show-current)": "[HEAD] [] [HEAD]", "B=$(git branch --show-current); git push origin $B": "[HEAD] [] [HEAD]",
		"git push origin HEAD:$(git branch --show-current)": "[] [] [HEAD]", "git push origin $(git branch --show-current):y": "[] [] [HEAD]", `eval "git push origin $(git branch --show-current)"`: "[HEAD] [] [HEAD]",
	} {
		list := Landings(c, inShop(false))
		if len(list) != 1 {
			t.Fatalf("%q: %+v", c, list)
		}
		if got := fmt.Sprint(list[0].Plain, list[0].Moves, list[0].Sent); got != want {
			t.Errorf("%q: %s, want %s", c, got, want)
		}
	}
	for _, c := range []string{"$b = git branch --show-current; git push origin $b", "git push origin (git branch --show-current)", `git push -u origin "$(git branch --show-current)"`} {
		if list := Landings(c, inShop(true)); len(list) != 1 || fmt.Sprint(list[0].Plain, list[0].To) != "[HEAD] [HEAD]" {
			t.Errorf("PowerShell: %q: %+v", c, list)
		}
	}
	for c, want := range map[string]bool{
		"git switch -c x $A && git push origin x": false, "git switch -c $A && git push origin x": true, "git switch -c x || true; git push origin x": true, "git switch -c y || true; git push origin x": false, "git switch x || true; git push origin x": false, "git switch -c x && git push": false,
	} {
		if list := Landings(c, inShop(false)); len(list) != 1 || list[0].Fresh != want {
			t.Errorf("%q: %+v, want %v", c, list, want)
		}
	}
	for c, want := range map[string]string{
		"git push": "||false", "git push --no-follow-tags": "||true", "git tag x; git push": "|x|false", "git tag -f x; git push": "|x|false", "git tag -a x -m y; git push": "x|y|false", "git tag -am y x; git push": "y|x|false", "git tag -s x; git push --no-follow-tags": "x||true",
		"git tag -d x; git push": "||false", "git tag -l 'v*'; git push": "||false", "git tag; git push": "||false", "git tag --points-at x; git push": "||false",
	} {
		if list := Landings(c, inShop(false)); len(list) != 1 || fmt.Sprintf("%s|%s|%v", list[0].Tag, list[0].Light, list[0].Stay) != want {
			t.Errorf("%q: %+v, want %s", c, list, want)
		}
	}
}

// A command can give git settings of its own. Then those here do not say where a push
// goes.
func TestSettingsInACommand(t *testing.T) {
	for _, x := range []struct {
		vague bool
		list  []string
	}{
		{true, []string{
			"git -c push.default=upstream push", "git -c PUSH.Default=upstream push origin x", "git -c remote.pushDefault=fork push", "git -c branch.x.merge=refs/heads/y push", "git -c url.a.insteadOf=b push origin x", "git -c include.path=x push", "git -c includeIf.gitdir:x.path=y push", "git -c alias.p=push push", "git -c user.name=x -c push.default=upstream push",
			"git -c push.followTags push", "git -c $X push", "git -c $X=y push", "git --config-env=push.default=X push", "git --config-env push.default=X push", "git -c alias.p=push p", "git -c alias.p='push origin x' p", "git -c alias.p='!git push' p", "git --config-env=alias.p=X p", "git --config-env alias.p=X p",
			"git -c alias.push=status push origin main", "git -c 'alias.push=!ls' push origin main", "git -c alias.p='push origin a b c d' p", "git -c alias.P=push p x", "git -c alias.p=push P", "git -c alias.p.command=push p", "git -c alias.st=status st", "git -c alias.x='!ls' x", "git -c alias.p=b -c alias.b='push origin main' p", "git -c alias.p='--no-pager push origin main' p", "git -c alias.p p",
			"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=push.default GIT_CONFIG_VALUE_0=upstream git push", "export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=push.default GIT_CONFIG_VALUE_0=upstream; git push", "env GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0='push.default' GIT_CONFIG_VALUE_0=upstream git push", "GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=$K GIT_CONFIG_VALUE_0=x git push",
			"GIT_CONFIG_COUNT=2 GIT_CONFIG_KEY_0=user.name GIT_CONFIG_VALUE_0=x GIT_CONFIG_KEY_1=remote.origin.push GIT_CONFIG_VALUE_1=y git push", "GIT_CONFIG_COUNT=1 git push", "GIT_CONFIG_GLOBAL=x git push", "GIT_CONFIG_PARAMETERS=\"'a.b=c'\" git push origin x", "GIT_CONFIG_SYSTEM=x git push", "GIT_COMMON_DIR=x git push",
		}},
		{false, []string{
			"git -c user.name=x push", "git -c core.autocrlf=false push origin x", "git -c a.b=c push -u origin x", "git -c http.extraHeader=$X push", "git --config-env=http.extraHeader=X push", "git --config-env http.extraHeader=X push origin x", "git -c user.name=pushy push", "git -c pushy.x=y push",
			"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=user.name GIT_CONFIG_VALUE_0=x git push", "export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=safe.directory GIT_CONFIG_VALUE_0='*'; git push origin x", "GIT_TERMINAL_PROMPT=0 git push", "GIT_SSH_COMMAND='ssh -v' git push", "git -c push.default=upstream status; git push origin x", "git config user.name x && git push",
		}},
	} {
		for _, c := range x.list {
			list := Landings(c, inShop(false))
			if len(list) != 1 {
				t.Errorf("%q: %+v", c, list)
			} else if got := list[0].Vague && list[0].Remote == "$"; got != x.vague || list[0].Vague && !got {
				t.Errorf("%q: %+v, want %v", c, list, x.vague)
			}
		}
	}
	for c, want := range map[bool][]string{
		true:  {"$env:GIT_CONFIG_COUNT = 1; $env:GIT_CONFIG_KEY_0 = 'push.default'; $env:GIT_CONFIG_VALUE_0 = 'upstream'; git push", "Set-Item env:GIT_CONFIG_GLOBAL x; git push", "[Environment]::SetEnvironmentVariable('GIT_CONFIG_GLOBAL', 'x'); git push"},
		false: {"$env:GIT_CONFIG_COUNT = 1; $env:GIT_CONFIG_KEY_0 = 'user.name'; $env:GIT_CONFIG_VALUE_0 = 'x'; git push", "$env:GIT_TERMINAL_PROMPT = 0; git push"},
	} {
		for _, p := range want {
			if list := Landings(p, inShop(true)); len(list) != 1 || list[0].Vague != c {
				t.Errorf("PowerShell: %q: %+v, want %v", p, list, c)
			}
		}
	}
	for _, c := range []string{"git -c push.default=upstream status", "git --config-env=push.default=X log", "git -c alias.p='push origin main' status", "git -c alias.status=push status", "git -c alias.p=push log p"} {
		if list := Landings(c, inShop(false)); len(list) != 0 {
			t.Errorf("%q: %+v", c, list)
		}
	}
}

func TestTheStepsToABranch(t *testing.T) {
	unknown := &Switch{Name: "$", Made: true, New: true}
	for c, want := range map[string]*Switch{
		"switch '@{-1}'": {Name: "$", Made: true}, "checkout '@{-1}'": {Name: "$"}, "switch -": {Name: "$", Made: true}, "checkout -": {Name: "$"},
		"checkout main --": {Name: "main"}, "switch main --": {Name: "main", Made: true}, "switch -- main": {Name: "main", Made: true}, "checkout --end-of-options main": {Name: "main"},
		"switch --force-create main x": {Name: "main", Made: true, New: true, Start: "x"}, "switch --force-create=main x": {Name: "main", Made: true, New: true, Start: "x"}, "switch --create=w": {Name: "w", Made: true, New: true}, "switch --orphan=w": {Name: "w", Made: true, New: true},
		"switch -Cmain x": {Name: "main", Made: true, New: true, Start: "x"}, "checkout -Bmain x": {Name: "main", Made: true, New: true, Start: "x"}, "checkout -fBmain x": {Name: "main", Made: true, New: true, Start: "x"}, "checkout -qB main x": {Name: "main", Made: true, New: true, Start: "x"}, "checkout -bw --": {Name: "w", Made: true, New: true},
		"checkout -t -bw hub/x": {Name: "w", Made: true, New: true, Track: true, Start: "hub/x"}, "checkout hub/x -b w": {Name: "w", Made: true, New: true, Start: "hub/x"}, "switch --track=direct -c w hub/x": {Name: "w", Made: true, New: true, Track: true, Start: "hub/x"},
		"switch --conflict diff3 main": {Name: "main", Made: true}, "checkout --conflict=merge main": {Name: "main"}, "checkout -qf main": {Name: "main"}, "checkout --quiet main": {Name: "main"}, "switch --discard-changes main": {Name: "main", Made: true}, "switch --recurse-submodules=no main": {Name: "main", Made: true}, "checkout a.txt": {Name: "a.txt"},
		"switch --disc main": unknown, "switch --forc=main": unknown, "checkout --new-option main": unknown, "checkout -z main": unknown, "switch --track=inherit -c w main": unknown, "switch -c $(git branch --show-current)": {Name: "$", Made: true, New: true}, "switch -c -x": {Name: "$", Made: true, New: true}, "checkout -b --quiet x": {Name: "$", Made: true, New: true, Start: "x"},
		"checkout -- a.txt": nil, "checkout main -- a.txt": nil, "checkout main a.txt": nil, "checkout HEAD": nil, "checkout HEAD -- .": nil, "checkout --ours a.txt": nil, "checkout -p main": nil, "checkout --new-option -- a.txt": nil, "checkout": nil, "switch": nil, "switch $(git branch --show-current)": nil,
	} {
		for _, power := range []bool{false, true} {
			list := Landings("git "+c+"; git push origin HEAD", inShop(power))
			if len(list) != 1 {
				t.Fatalf("%q: %+v", c, list)
			}
			on := list[0].On
			if want == nil && len(on) != 0 || want != nil && (len(on) != 1 || on[0] != *want) {
				t.Errorf("PowerShell %v: %q: %+v, want %+v", power, c, on, want)
			}
		}
	}
	for _, c := range []string{"git switch main 2>$null; git push origin HEAD", "git checkout main 2>&1 | Out-Null; git push origin HEAD", "git checkout main > $null; git push origin HEAD"} {
		if list := Landings(c, inShop(true)); len(list) != 1 || len(list[0].On) != 1 || list[0].On[0].Name != "main" {
			t.Errorf("PowerShell: %q: %+v", c, list)
		}
	}
	for _, power := range []bool{false, true} { // PowerShell ends the word at a brace
		if list := Landings("git switch @{-1}; git push origin HEAD", inShop(power)); len(list) != 1 || !list[0].Vague && len(list[0].On) != 1 {
			t.Errorf("PowerShell %v: %+v", power, list)
		}
	}
	if list := Landings("git -c branch.autoSetupMerge=always switch -c x && git push origin x", inShop(false)); len(list) != 1 || !list[0].Fresh {
		t.Errorf("a step with settings of its own: %+v", list)
	}
}

// Where PowerShell sends what a program says is no part of what it does. Between
// quotes, and in another shell, it is a word.
func TestWhereItIsSent(t *testing.T) {
	for c, want := range map[string]string{
		"git push 2>&1": "push HEAD", "git push 2>&1 | Out-String": "push HEAD", "git push > out.txt": "push HEAD", "git push *> out.txt": "push HEAD", "git push origin x *> out.txt": "push origin x", "git push origin x 2>$null": "push origin x", "git push origin x 2> $null": "push origin x", "git push origin x >> out.txt": "push origin x", "git push origin x>out.txt": "push origin x",
		"git push origin main 2>&1": "push origin main", "git push origin main *> out.txt": "push origin main", "git push origin main>out.txt": "push origin main", "git push 2>$null origin main": "push origin main", "git push > out.txt origin main": "push origin main", "git push origin x2>&1": "push origin x2",
		"git push origin '>x:main'": "push origin main", "git push origin '2>' main": "push origin 2>,main", "git push origin `>x:main": "push origin main", "git switch main 2>$null; git push origin HEAD": "push on main true origin HEAD", "git switch main>out.txt; git push": "push on main true HEAD", "git switch -c y x > $null; git push": "push on y true HEAD",
		"cmd /c 'git push origin main 2>&1'": "push origin main", "cmd /c 'git push origin ^>x:main'": "push origin main", "$b = git branch --show-current 2>$null; git push origin $b": "push origin HEAD",
	} {
		if got := landed(Landings(c, inShop(true)), inShop(true).Dir); got != want {
			t.Errorf("PowerShell: %q: %q, want %q", c, got, want)
		}
	}
	for c, want := range map[string]string{
		"git push 2>&1": "push HEAD", "git push origin x > out.txt": "push origin x", "git push origin '>x:main'": "push origin main", "git push origin '>' main": "push origin >,main", "git push origin \\>x:main": "push origin main",
	} {
		if got := landed(Landings(c, inShop(false)), inShop(false).Dir); got != want {
			t.Errorf("%q: %q, want %q", c, got, want)
		}
	}
}

// A name can have any sign in it. One that this reader does not know as itself makes
// that a push cannot be told.
func TestEachSignInAName(t *testing.T) {
	places := []string{"git push origin %", "git push origin x%", "git push origin x%y", "git push origin x%:y", "git push origin y:x%", "git push hub% x", "git push --repo=hub% x", "git -C web% push origin x", "git push origin x; git tag %", `bash -c "git push origin x%"`, "eval git push origin x%"}
	for _, sign := range []string{byName, elsewhere, byName + "x" + elsewhere} {
		for _, power := range []bool{false, true} {
			for _, place := range append(places, "git switch x%; git push", "git switch -c x%; git push", "cmd /c 'git push origin x%'", "powershell -Command 'git push origin x%'") {
				c := strings.ReplaceAll(place, "%", sign)
				if list := Landings(c, inShop(power)); len(list) == 0 || !list[0].Vague || list[0].Remote != "$" {
					t.Errorf("PowerShell %v: %q: %+v", power, c, list)
				}
			}
		}
	}
	unclear := func(g Landing) bool {
		return g.Vague || strings.Contains(strings.Join(g.Sent, " "), "$") || len(g.On) > 0 && strings.Contains(g.On[0].Name, "$")
	}
	places = []string{"git push origin %", "git push origin %:y", "git push origin y:%", "git push % x", "git switch %; git push", "git switch -c %; git push"}
	for _, x := range []struct {
		power  bool
		places []string
		names  []string
	}{
		{false, places, []string{`$'x\ue338'`, `$'x\uE339y'`, `$'\U0000e338'`, `$'x\xee\x8c\xb8'`, `$'x\xee'$'\x8c\xb8'`, `x$'\356\214\270'`, `$'m\x61in'`, `$'x\x4'`}},
		{false, []string{"%"}, []string{`bash -c $'git push origin x\ue338'`, `bash -c "git push origin \$'x\ue338'"`, `eval $'git push origin x\ue338'`, `printf 'git push origin x\ue338' | sh`, `printf 'git push origin m\x61in' | sh`, `A=$'x\ue338'; git push origin $A`}},
		{true, places, []string{"\"x`u{e338}\"", "\"`u{E339}\"", "\"m`u{61}in\"", "x`u{e338}", "\"main`0x\"", "main`0x"}},
		{true, []string{"$c = [char]0xe338; %", "$c = 'x' + [char]57144; %", "$c = [char[]]57144 -join ''; %"}, []string{`git push origin "x$c"`, "git push origin $c", `git push origin "y:$c"`, `git push "hub$c" x`}},
		{true, []string{"%"}, []string{"pwsh -c \"git push origin 'x`u{e338}'\"", "bash -c \"git push origin 'x`u{e338}'\"", "$c = \"x`u{e338}\"; git push origin $c", "$c = @\"\nx`u{e338}\n\"@\ngit push origin $c", "git push origin @\"\nm`u{61}in\n\"@"}},
	} {
		for _, place := range x.places {
			for _, name := range x.names {
				c := strings.ReplaceAll(place, "%", name)
				if list := Landings(c, inShop(x.power)); len(list) != 1 || !unclear(list[0]) {
					t.Errorf("PowerShell %v: %q: %+v", x.power, c, list)
				}
			}
		}
	}
	for _, name := range []string{"één", "naïve/ß", "修正", "fix-🎉", "\ue337", "\ue33a", "e\u0301"} {
		for _, power := range []bool{false, true} {
			for c, want := range map[string]string{
				"git push origin " + name: "push origin " + name, "git push origin '" + name + "'": "push origin " + name, "git push origin x:" + name: "push origin " + name,
				"git switch -c " + name + "; git push": "push on " + name + " true HEAD", `bash -c "git push origin ` + name + `"`: "push origin " + name,
			} {
				if got := landed(Landings(c, inShop(power)), inShop(power).Dir); got != want {
					t.Errorf("PowerShell %v: %q: %q, want %q", power, c, got, want)
				}
			}
		}
	}
	for _, c := range []string{`git commit -m $'a\u2022\nb'; git push origin x`, `printf 'x\n'; git push origin x`, `git push origin $'x'`} {
		if got := landed(Landings(c, inShop(false)), inShop(false).Dir); got != "push origin x" {
			t.Errorf("%q: %q", c, got)
		}
	}
	for _, c := range []string{"git commit -m \"a`nb`u{2022}\"; git push origin x", "$m = '[x] y'; git commit -m $m; git push origin x", "$b = 'x'; git push origin $b", `bash -c "git push origin x">main`, `cmd /c "git push origin x" > main`} {
		if got := landed(Landings(c, inShop(true)), inShop(true).Dir); got != "push origin x" {
			t.Errorf("PowerShell: %q: %q", c, got)
		}
	}
}

// What stands behind a text is found as it is without that text.
func TestWhatStandsBehindAText(t *testing.T) {
	behind := []string{"git push origin main", "git push origin x", "git switch main; git push", "git switch -c x; git push", "git tag v1; git push origin v1", "git push --tags", "gh release create v1"}
	for _, x := range []struct {
		power bool
		texts []string
	}{
		{true, []string{"echo \"`u{41\"; %", "echo \"`u{41\"; %; echo \"}\"", "echo \"`u{\"\n%\necho }", "echo \"`u{}\"; %", "echo \"`u{xyz}\"; %", "echo \"`u{1234567}\"; %",
			"echo \"`u{41}\"; %", "echo `u{41} ; %", "echo `u{41}\n%", "echo \"`0\"; %", "echo `0; %", "echo \"`u\"; %", "echo '`u{41'; %; echo '}'", "echo @\"\n`u{41\n\"@\n%", "echo @\"\n`u{41\n\"@\n%\necho }", "echo @'\n`u{41\n'@\n%\necho }",
			"bash -c @\"\necho a`u{41}'a\\'; % # '\n\"@", "bash -c \"echo a`u{41}'a\\'; % # '\"", "bash -c \"echo a`0'a\\'; % # '\"", "bash -c \"echo a`0{x; %; echo }\"",
			"pwsh -c \"echo a`u{0a}%\"", "pwsh -c \"`u{3b}%\"", "pwsh -c @\"\necho a`u{0a}%\n\"@", "cmd /c \"echo a`u{26}%\""}},
		{false, []string{`echo "\x41"; %`, `echo $'\x4'; %; echo $'\u'`, `echo "\u{41"; %; echo "}"`, `echo \x41; %`, `echo $'\1'; %`, "echo $'\\x4\n'\n%", `bash -c "echo \x41'a\\'; % # '"`, `eval "echo \x41'a\\'; % # '"`, `printf "echo \x41'a\\'; % # '" | sh`, `bash -c $'echo \x41{x; %; echo }'`, `bash -c "echo \101{x; %; echo }"`}},
	} {
		for _, text := range x.texts {
			for _, c := range behind {
				if x.power && strings.HasPrefix(text, "cmd") {
					c = strings.ReplaceAll(c, ";", " &&")
				}
				all := strings.ReplaceAll(text, "%", c)
				if got, want := landed(Landings(all, inShop(x.power)), inShop(x.power).Dir), landed(Landings(c, inShop(x.power)), inShop(x.power).Dir); got != want {
					t.Errorf("PowerShell %v: %q: %q, want %q", x.power, all, got, want)
				}
				if got, want := Release(all, inShop(x.power)), Release(c, inShop(x.power)); got != want {
					t.Errorf("PowerShell %v: %q: release %v, want %v", x.power, all, got, want)
				}
			}
		}
	}
}

// A brace that no text holds begins a block, and what is in that asks.
func TestWhatStandsInABlock(t *testing.T) {
	for _, text := range []string{"echo `u{41; %", "echo `u{; %; echo }", "echo a`u{41 ; %", "echo u{41; %", "bash -c @\"\necho `u{41 ; % ; echo }\n\"@", "pwsh -c @\"\necho `u{41 ; % ; echo }\n\"@"} {
		for _, c := range []string{"git push origin main", "git switch main; git push", "git tag v1; git push origin v1", "git push --tags"} {
			all := strings.ReplaceAll(text, "%", c)
			if list := Landings(all, inShop(true)); len(list) != 1 || !list[0].Vague {
				t.Errorf("%q: %+v", all, list)
			}
			if got, want := Release(all, inShop(true)), Release(c, inShop(true)); got != want {
				t.Errorf("%q: release %q, want %q", all, got, want)
			}
		}
	}
}

// Whatever a command is, it is read to its end, and a text before a push hides nothing.
func TestNoCommandStopsTheProgram(t *testing.T) {
	words := strings.Fields(`git git git git git push push push p st switch checkout tag commit merge branch status log gh pr merge 3 -R me/shop origin fork main x HEAD @ @{-1} - -- + : +x :x x: x:y +HEAD:main heads/x refs/tags/t tags/t refs/ ^x $X $ --output=f +--output=f:x
		-C -C -c -c ../x web alias.p=push alias.p='push_origin_a_b_c_d' alias.push=status alias.p alias. = push.default=x user.name=x --config-env --config-env=alias.p=X --config-env= --git-dir --git-dir=x --work-tree --namespace -u -d -n -o -b -B -c -Cx -tdirect -t -fBmain --orphan --create= --force-create --conflict --track=inherit --new
		--delete --tags --all --mirror --repo --repo= --no-follow-tags --follow-tags -a -m -am -l > >> 2> 2>&1 *> >x '>x' '' "" ; ; && || | & ( ) { } $( ) \x60 cd popd env sudo xargs wsl timeout alias g=git g bash sh cmd /c pwsh eval if then fi for in do done GIT_DIR=x GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=push.x A=x
		$'x\ue338' $'\xee\x8c\xb9' $'\x4 $'\ "\x60u{e339}" x\x60u{e338} "\x600 [char]0xe338 printf`)
	words = append(words, byName, elsewhere, "x"+byName, elsewhere+">", "x:"+elsewhere+"y", "'"+byName+"'")
	begins := []string{"-c alias.p=push", "-c alias.p='push origin a b c d'", "-c 'alias.p=!git push'", "-c alias.push=status", "-c alias.push='status a b c d'", "-c user.name=x", "-c push.default=x", "--config-env alias.p=X", "--config-env=alias.p=X", "-c alias.p", "-c", "-C ../x", "-C", "--git-dir=x", "--git-dir", "--no-pager"}
	does := []string{"p", "p", "push", "push", "send-pack", "switch", "checkout", "tag", "status", "st"}
	texts := map[bool][]string{
		false: {`"\x4"`, `$'\x41'`, `$'\u'`, `"\u{41"`, `\101`, `'\x'`},
		true:  {"\"`u{41\"", "\"`u{\"", "\"`u{41}\"", "\"`0\"", "`u{41}", "`0", "\"a`u{x}\"", "@\"\n`u{41\n\"@"},
	}
	r := rand.New(rand.NewPCG(3, 38))
	for i := range 4000 {
		list, most := []string{}, 12
		if i%2 == 0 { // what stands before the command of git, that, and a few words
			list, most = append(list, "git"), 4
			for range r.IntN(3) {
				list = append(list, begins[r.IntN(len(begins))])
			}
			list = append(list, does[r.IntN(len(does))])
		}
		for range r.IntN(most) {
			list = append(list, strings.ReplaceAll(words[r.IntN(len(words))], "_", " "))
		}
		c := strings.Join(list, " ")
		func() {
			defer func() {
				if why := recover(); why != nil {
					t.Errorf("%q: %v", c, why)
				}
			}()
			for _, power := range []bool{false, true} {
				Landings(c, inShop(power))
				Release(c, inShop(power))
				AtGitHub(c, inShop(power))
				text := "echo " + texts[power][i%len(texts[power])]
				for _, c := range []string{c, "git push origin main; " + c} {
					if got, want := len(Landings(text+"\n"+c, inShop(power))), len(Landings(c, inShop(power))); got < want {
						t.Errorf("PowerShell %v: %q: %d behind %s, want %d", power, c, got, text, want)
					}
				}
			}
		}()
	}
}
