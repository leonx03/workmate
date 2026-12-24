package kinds

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// told gives in one line what a plan says: what, where, and with what.
func told(list []Act) string {
	out := []string{}
	for _, a := range list {
		s := []string{"rm", "mv", "throw"}[a.What]
		if a.What != Throw {
			for _, f := range a.Files {
				s += " " + f.Text
			}
		}
		if a.What == Move {
			s += " > " + a.To.Text
		}
		if len(a.Below) > 0 {
			s += fmt.Sprint(" ", a.Below)
		}
		if a.Changed {
			s += " later"
		}
		out = append(out, s+" @"+strings.Join(a.Dirs, "|"))
	}
	return strings.Join(out, "; ")
}

func TestWhatACommandDeletes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the folders here are written as elsewhere")
	}
	for c, want := range map[string]string{
		"rm -rf a 'b c' d\\ e":                     "rm a b c d e @/w",
		"rm -rf build/* {a,b}":                     "rm build/* a b @/w",
		"rm f; rm -f g":                            "",
		"rm f\nls -r":                              "",
		"rm a -rf; rm --rec b":                     "rm a @/w; rm b @/w",
		"npm run build && rm -rf build":            "rm build later @/w",
		"cd s && rm -rf a":                         "rm a @/w/s",
		"cd s; rm -rf a":                           "rm a @/w/s|/w",
		"cd s || rm -rf a":                         "rm a @/w",
		"(cd s && rm -rf a); rm -rf b":             "rm a @/w/s; rm b @/w",
		"cd s && x; rm -rf a":                      "rm a later @/w/s|/w",
		"cd $x; rm -rf a":                          "rm a @|/w",
		"cd - && rm -rf a":                         "rm a @",
		"eval $x; rm -rf a":                        "rm a later @",
		"x | cd s; rm -rf a":                       "rm a later @/w|/w/s",
		"if cd s; then rm -rf a; fi":               "rm a @/w/s|/w",
		"for i in 1 2; do cd s; done":              "",
		"for i in 1 2; do rm -rf a; cd s;done":     "rm a @/w; rm a @/w|/w/s; rm a @",
		"bash -lc 'cd s && rm -rf \"a b\"'":        "rm a b @/w/s",
		"bash <<'E'\ncd s && rm -rf a\nE":          "rm a @/w/s",
		"npx rimraf 'a/**' b":                      "rm a/** b @/w",
		"find a b -name '*.x' -delete":             "rm a b [*.x] @/w",
		"find -name x -exec rm -rf {} +":           "rm . [x] @/w",
		"find a -name x -o -delete":                "rm a @/w",
		"git rm -r a; git rm b":                    "rm a @/w",
		"git -C s clean -fd":                       "throw @/w/s",
		"git reset --hard":                         "throw @/w",
		"mv a b c d":                               "mv a b c > d @/w",
		"mv -t d a b && rm -rf d":                  "mv a b > d @/w; rm d later @/w",
		"echo 'rm -rf a' > f":                      "",
		"cat > f <<E\nMove x\nmv a b\nrm -rf a\nE": "",
		"git commit -m \"$(cat <<'E'\nMove it\n- mv a b, rm -rf c\nE\n)\"":         "",
		"git commit -F - <<'E'\nMove the rest\nrm -rf x and git stash drop\nE\nls": "",
		"gh pr create --body 'git branch -D x'":                                    "",
		"echo 'git stash drop' | grep x":                                           "",
		"git branch -d x && git branch -d f-x":                                     "",
		"git branch --delete x; git stash; git stash pop":                          "",
	} {
		list, ok := Plan(c, "/w", false)
		if got := told(list); !ok || got != want {
			t.Errorf("%q: %v\n got %q\nwant %q", c, ok, got, want)
		}
	}
	for c, want := range map[string]string{
		"Remove-Item -Recurse -Force a, 'b c'":          "rm a b c @/w",
		"rm a -r; cd s; Remove-Item -Recurse b":         "rm a @/w; rm b @/w/s|/w",
		"Remove-Item a":                                 "",
		"Move-Item a -Destination b; move c d":          "mv a > b @/w; mv c > d later @/w",
		"cd s && del -Recurse a -ErrorAction Stop":      "rm a @/w/s",
		"npx rimraf a; git reset --hard":                "rm a @/w; throw later @/w",
		"Remove-Item -Recurse a; ./x $y | Format-Table": "rm a @/w",
	} {
		list, ok := Plan(c, "/w", true)
		if got := told(list); !ok || got != want {
			t.Errorf("PowerShell: %q: %v\n got %q\nwant %q", c, ok, got, want)
		}
	}
}

func TestWhatCannotBeTold(t *testing.T) {
	for _, c := range []string{
		"rm -rf $x", `rm -rf "$x"`, "rm -rf ~/x", "rm -rf $(x)", "rm -rf =x", "rm -rf $'a'", "rm -rf '*'*", "x=-rf; rm $x a", "r=rm; $r -rf a", "for d in a; do rm -rf $d; done", "rm -rf {1..9999}",
		"ln -s x l; rm -rf l/a", "env ln -s x l && mv l/a b", "cp -as x l; rm -rf l/a",
		"sudo rm -rf a", "env rm -rf a", "command rm -rf a", "./rm -rf a", "X=1 rm -rf a", "ls | xargs rm -rf", "rm() { x; }; rm -rf a", "alias rm=x; rm -rf a",
		"echo 'rm -rf a' | sh", "echo 'rm -rf a' |\nsh", "cat <<E | sh\nrm -rf a\nE", "echo 'rm -rf a' > f; sh f", "cat > f <<E\nrm -rf a\nE\nsh f", "echo 'rm -rf a' | tee f; ./f", "echo 'rm -rf a' > >(sh)", "x='rm -rf a'; eval \"$x\"", "bash <<E\nrm -rf $x\nE", "bash -c \"rm -rf $x\"",
		"python3 - <<E\nimport shutil\nshutil.rmtree('a')\nE", "node -e 'fs.rmSync(1)'", "python3 -c 'shutil.move(1, 2)'",
		"find -L a -delete", "find a -exec rm -rf {}/x \\;", "find a -exec sh -c 'rm -rf $1' _ {} \\;", "find -P a -delete", "find $x -delete",
		"mv $x a", "mv a $x", "mv */* --", "mv -t", "mv a b --suffix c", "env mv a b", "/bin/env mv a b",
		"git rm -r ':/'", "git --work-tree=x clean -fd", "GIT_DIR=x git reset --hard", "export GIT_DIR=x; git clean -fd",
		"npx rimraf $x", "npx rimraf --impl=x a", "npx -p x rimraf a", "rm -rf 'a", "case $(rm -rf $x) in a) ;; esac", "echo ${a:-$(rm -rf $x)}", "echo $((1+$(rm -rf $x)))", "[[ -n $(rm -rf $x) ]]", "a[$(rm -rf $x)]=1", "ls > $(rm -rf $x)", "cat <<E\n$(rm -rf $x)\nE", "coproc \"$(rm -rf $x)\" a", "for ((i=$(rm -rf $x);;)); do a; done", "((i=$(rm -rf $x)))", "bash -c 'rm -rf (a'",
		// what all copies share
		"git stash drop", "git stash clear", "git stash drop 'stash@{1}'", "git -C x stash drop", "git branch -D x", "git branch -Dr x", "git branch -d -f x", "git branch -f -d x", "git branch -df x", "git branch -fd x", "git branch --delete --force x", "git branch --force --delete x", "git branch --del --fo x", "git branch x --delete -f", "g''it stash drop", "git \"stash\" drop", "env git branch -D x", "bash -c 'git branch -D x'", "echo 'git stash clear' | sh", "git update-ref -d refs/heads/x", "git update-ref --stdin < x", "git reflog expire --all",
	} {
		if list, ok := Plan(c, "/w", false); ok {
			t.Errorf("%q: %s", c, told(list))
		}
	}
	for _, c := range []string{"Remove-Item -Recurse $x", "Remove-Item -Recurse a -Exclude b", "Remove-Item -Recurse Env:a", "Get-ChildItem | Remove-Item", "gci a | mi -Destination b", "mi a $x", "'rm -r a' | iex", "cmd /c rd /s a", "rd /s /q a", "New-Item -ItemType Junction l; Remove-Item -Recurse l/a", "git stash drop", "git branch -D x", "[IO.Directory]::Delete('a', $true)", "Remove-Item `\n-Recurse a", "sal x rm; rm -Recurse a"} {
		if list, ok := Plan(c, "/w", true); ok {
			t.Errorf("PowerShell: %q: %s", c, told(list))
		}
	}
	// Only PowerShell knows these.
	if _, ok := Plan("mi a b; ./move a b", "/w", false); !ok {
		t.Error("mi is no program for moving here")
	}
}
