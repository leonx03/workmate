package kinds

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func at(t *testing.T, power bool) Where {
	dir := t.TempDir()
	return Where{Power: power, Dir: dir, Home: "/home/me", Inside: func(p string) bool {
		rel, err := filepath.Rel(dir, p)
		tmp, err2 := filepath.Rel("/tmp/free", p)
		return err == nil && filepath.IsLocal(rel) && !strings.HasPrefix(rel, "closed") || err2 == nil && filepath.IsLocal(tmp)
	}}
}

func TestKinds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the paths are those of Unix")
	}
	for command, want := range map[string]string{
		`mkdir -p /tmp/free/src && cd /tmp/free/src && for f in skills/a.md docs/b.md; do echo "=== $f"; curl -fsSL "https://raw.example.com/x/main/$f"; done`: "run mkdir, site raw.example.com",
		`git status`:                       "run git status",
		`git -C sub fetch origin 2>&1`:     "run git fetch",
		`git log --oneline | head -5`:      "run git log, run head",
		`go test ./... > /dev/null`:        "run go test",
		`npm run build`:                    "run npm run build",
		`d=sub; ls $d`:                     "run ls",
		`gh pr view 3`:                     "run gh pr view",
		`echo hi`:                          "run echo",
		`grep -r "foo bar" .`:              "run grep",
		`if test -f a; then cat a; fi`:     "run cat",
		`/bin/bash -lc 'git diff && ls'`:   "run git diff, run ls",
		`curl -s https://A.example.com:81`: "site a.example.com:81",
	} {
		if got := strings.Join(Of(command, at(t, false)), ", "); got != want {
			t.Errorf("%s\n got %q\nwant %q", command, got, want)
		}
	}
	for command, want := range map[string]string{
		`Get-Command deskdive,cargo -ErrorAction SilentlyContinue 2>$null | Select-Object Name; git status`: "run get-command, run git status, run select-object",
		`Get-ChildItem "sub dir" -Recurse`: "run get-childitem",
		`Write-Output 'a b'`:               "run write-output",
	} {
		if got := strings.Join(Of(command, at(t, true)), ", "); got != want {
			t.Errorf("%s\n got %q\nwant %q", command, got, want)
		}
	}
}

// What can do something else than its name says has no kind.
func TestNoKind(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the paths are those of Unix")
	}
	for _, command := range []string{
		``, `(`, `ls; $(echo rm) -rf x`, "ls `id`", `ls $x`, `ls ${x:-a}`, `ls $1`, `ls "$@"`, `$HOME/x`, `./run.sh`, `/tmp/free/git status`,
		`bash x.sh`, `bash -c "$x"`, `eval ls`, `sudo ls`, `env ls`, `xargs rm`, `command ls`, `. x`, `exec ls`, `ls() { rm x; }; ls`, `alias ls=rm; ls`,
		`PATH=. git status`, `path=x; ls`, `PATH=.; git status`, `GIT_SSH_COMMAND=x git fetch`, `export a=b; ls`, `https_proxy=x; git fetch`, `IFS=x; ls`,
		`false && d=sub; ls $d`, `d=a; d=b; ls $d`, `for d in a; do ls; done; ls $d`, `for d in *; do ls $d; done`, `for d; do ls $d; done`,
		`ls > x`, `ls >> x`, `ls >| x`, `cat <<< x`, "cat <<E\nx\nE", `cat < ../x`, `ls >&x`, `ls 2>../x`, `diff <(ls) a`,
		`cat ~/.ssh/id`, `cat /etc/passwd`, `cat ../x`, `cat closed/x`, `cat "$HOME/.ssh/id"`, `cat sub/../../x`, `cat */../../x`, `ls ~other`, `cat /tmp/fre*/../x`,
		`cd ..; ls`, `cd; ls`, `cd -; ls`, `cd closed; cat x`, `cd sub; cat ../../x`, `cd sub && cat ../closed/x`, `grep --file=/etc/x a`, `grep -f/etc/x a`, `cat file:///etc/passwd`,
		`git push`, `git -c a=b status`, `git --git-dir=x status`, `git fetch --upload-pack=x`, `git config a b`, `git rebase -x ls`, `git clone ext::x`, `git diff --ext-diff`, `git grep -Ols x`, `git push origin main`,
		`git -C .. status`, `git diff --output=x`, `git clone -uls x`,
		`gh pr merge 3`, `gh api x`, `gh pr create`, `gh`, `git`, `npm -g x`, `npm run`,
		`find . -exec rm {} \;`, `find . -delete`, `find / -name x`, `rm -rf /`, `rm -rf /tmp/free/..`, `tar --to-command=x -xf a`,
		`curl https://a.example.com -o x`, `curl -d @x https://a.example.com`, `curl -K x https://a.example.com`, `curl a.example.com`, `curl file:///etc/passwd`, `curl https://me@a.example.com`, `curl -T x https://a.example.com`,
		`curl "https://{a,b}.example.com"`, `curl -sO https://a.example.com/x`, `curl https://a.example.com -X POST`, `curl "https://a.example.com\@b.example.com"`,
		`coproc ls`, `printf -v x y; ls`, `case a in a) ls;; esac`, `select x in a; do ls; done`, `[[ a = a ]]`, `((x=1))`,
		strings.Repeat("ls;", 600),
	} {
		if got := Of(command, at(t, false)); got != nil {
			t.Errorf("%s has %q", command, got)
		}
	}
	for _, command := range []string{
		`& ls`, `ls $x`, `ls (id)`, `iex ls`, `Invoke-Expression ls`, `irm https://a.example.com`, `curl https://a.example.com`, `Start-Process x`, `ls ‘a`, `ls “a”; rm x”`, `ls > x`, `ls @a`,
		`Get-Content ../x`, `Get-ChildItem Env:`, `Get-ChildItem Function:x`, `ls "$(id)"`, `powershell -enc x`, `git push`, `ls 'a''; rm x'`, `git --% status`, "ls `\nx", `ForEach-Object Delete`, `Set-Location ..`, `.\x.ps1`,
	} {
		if got := Of(command, at(t, true)); got != nil {
			t.Errorf("PowerShell: %s has %q", command, got)
		}
	}
}

// If a command runs elsewhere than where the session began, its paths have to be
// right from both.
func TestWhereItReallyRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the paths are those of Unix")
	}
	w := at(t, false)
	for _, x := range []struct {
		now, command string
		ok           bool
	}{
		{"", "cat x", true}, {w.Dir, "cat x", true}, {w.Dir + "/sub", "cat x", true},
		{w.Dir + "/closed", "cat x", false}, {"/opt", "cat x", false}, {w.Dir + "/sub", "cat ../x", false}, {w.Dir + "/sub", "cat ../closed/x", false}, {w.Dir + "/sub", "cd deep && cat ../../closed/x", false},
	} {
		w.Now = x.now
		if got := Of(x.command, w); (got != nil) != x.ok {
			t.Errorf("%s in %q has %q", x.command, x.now, got)
		}
	}
}

// In the sandbox the wall holds the command, so its paths do not matter.
func TestInASandbox(t *testing.T) {
	if got := Of(`cat /etc/passwd ../x`, Where{Dir: "/work/x"}); !slices.Equal(got, []string{"run cat"}) {
		t.Error(got)
	}
	if got := Of(`git push`, Where{Dir: "/work/x"}); got != nil {
		t.Error(got)
	}
}

func TestPushesAndMerges(t *testing.T) {
	for _, c := range []string{"git push", "git -C x push -f", "cd a && git.exe push"} {
		if !Pushes(c, false) {
			t.Error(c)
		}
	}
	for _, c := range []string{"gh pr merge 3", "gh api -X PUT repos/a/b/pulls/3/merge", "curl -X PUT https://api.github.com/repos/a/b/pulls/3/merge"} {
		if !Merges(c, false) {
			t.Error(c)
		}
	}
	if Pushes("git status", false) || Merges("git merge main", false) {
		t.Error("too much")
	}
}

// A tool of an outside service goes by the choice for that action, and never by a mode.
func TestAutoModeCoversNoTool(t *testing.T) {
	for _, k := range []string{"notes__make_note", "notes", "mcp__notes__search_notes", ""} {
		if ByAuto(k) {
			t.Errorf("auto mode covers %q", k)
		}
	}
}
