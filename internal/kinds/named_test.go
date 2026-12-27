package kinds

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWhatACommandNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the paths here are those of Linux and macOS")
	}
	const shut = "/home/me/work/shut"
	at := Where{Dir: "/home/me/work/shop", Home: "/home/me"}
	for command, want := range map[string]bool{
		"cat " + shut + "/x.txt": true, "cat '" + shut + "/a b.txt'": true, `cat "` + shut + `/x"`: true, "cat ~/work/shut/x": true, "cat $HOME/work/shut/x": true, "cat ${HOME}/work/shut/x | head": true, "cat ../shut/x": true, "ls ../shut": true,
		"cd ../shut && cat x": true, "cd .. && cat shut/x": true, "cd .. && ls shut": true, "(cd ../shut; ls)": true, "git -C ../shut log": true, "git -C " + shut + " status": true, "rm -rf ../shop/../shut": true, "echo x > ../shut/x": true, "npm test >> " + shut + "/log 2>&1": true, "./go < ../shut/x": true,
		"grep -r x ../shut": true, "grep -f ../shut/x y": true, "tar --directory=" + shut + " -x": true, "tar -C../shut -x": true, "make -C ../shut": true, "X=" + shut + "; ls $X": true, "bash -c 'cat ../shut/x'": true, "python3 -c \"open('" + shut + "/x')\"": true, "cp x ../shut/": true, "ls ../shut/*": true, "cat <<E\n$(cat ../shut/x)\nE": true,
		"cat a:" + shut + "/x": true, "cat {" + shut + "/x,y}": true, "git commit -F ../shut/x": true, "git add . && git commit -m x && ls ../shut": true, "find ../shut -name x": true, "cat file://" + shut + "/x": true,

		"ls": false, "npm test": false, "cat x": false, "cat ./shut/x": false, "ls ../shutter": false, "cat ../other/shut": false, "git status": false, "./script.sh": false,
		`git commit -m "../shut/x"`: false, `git commit -m "` + shut + `"`: false, `git commit -am "shut: ` + shut + `/x"`: false, `gh pr create --title "x" --body "in ` + shut + `/x"`: false, "echo ../shut/x": false, "echo " + shut: false, "grep -rn '" + shut + "' .": false, "rg ../shut/x src": false,
		"git commit -F - <<'E'\n" + shut + "/x\nE": false, "curl https://x.example.com/home/me/work/shut": false, "git checkout shut": false, "cat $X/shut": false,
	} {
		got := Named(command, at)
		if slices.ContainsFunc(got, func(p string) bool { return p == shut || strings.HasPrefix(p, shut+"/") }) != want {
			t.Errorf("%s: %q", command, got)
		}
	}
	power := Where{Power: true, Dir: at.Dir, Home: at.Home}
	for command, want := range map[string]bool{"Get-Content ../shut/x": true, "Set-Location ../shut; Get-ChildItem": true, "Get-Content $HOME/work/shut/x": true, `git commit -m "` + shut + `/x"`: false, "Get-ChildItem": false} {
		got := Named(command, power)
		if slices.ContainsFunc(got, func(p string) bool { return p == shut || strings.HasPrefix(p, shut+"/") }) != want {
			t.Errorf("PowerShell: %s: %q", command, got)
		}
	}
}

func TestALongCommandIsNamedQuickly(t *testing.T) {
	for _, c := range []string{strings.Repeat("cat a/b; ", 20000), strings.Repeat("/", 200000), "cat " + strings.Repeat("a/", 100000), strings.Repeat("git commit -m 'a/b' && ", 5000), strings.Repeat("echo a/bcd; ", 8000), strings.Repeat("$HOME/", 30000)} {
		start := time.Now()
		if got := Named(c, Where{Dir: "/w", Home: "/home/me"}); len(got) > manyNamed {
			t.Errorf("%d paths", len(got))
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("%.20s: %v", c, took)
		}
	}
}

func TestWhereACommandUsesGh(t *testing.T) {
	top := t.TempDir()
	at, in := Where{Dir: top}, filepath.Join(top, "shop")
	for command, want := range map[string][]string{
		"gh pr list":                                {top},
		"cd shop && gh pr create --fill":            {in},
		"gh pr ls; (cd shop && gh.exe api repos/a)": {top, in},
		"cd shop && git push && cd .. && gh pr ls":  {top},
		"git push origin shop/x":                    nil,
		"echo gh pr list in shop":                   nil,
	} {
		if got := AtGitHub(command, at); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", command, got, want)
		}
	}
}

// TestAWebAddressIsNoPath: also not one on the network.
func TestAWebAddressIsNoPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows has these")
	}
	for _, power := range []bool{true, false} {
		w := Where{Power: power, Dir: `C:\w`, Inside: func(p string) bool {
			if strings.HasPrefix(p, `\\`) {
				t.Errorf("a look at %s", p)
			}
			return false
		}}
		for _, command := range []string{"curl -O https://files/team/x.txt", "git clone ssh://git@files/team/x", "git clone https://files/team/x y", `curl "HTTPS://files/team/x"`, "curl https://proxy/https://files/team/x", "curl --url=https://files/team/x", "tool -uhttp://files/team/x", "tool see:https://files/team/x", "git clone git+ssh://files/team/x", "curl sftp://files/team/x", "git clone git://files/team/x"} {
			if got := Named(command, w); slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, `\\`) }) {
				t.Errorf("%s: %q", command, got)
			}
			Of(command, w)
		}
		for _, command := range []string{"tool file://files/team/x.txt", "tool to://files/team/x.txt", "tool -xto://files/team/x.txt", "tool xhttps://files/team/x.txt", "curl https://web/a -o to://files/team/x.txt"} {
			if got := Named(command, w); !slices.Contains(got, `\\files\team\x.txt`) {
				t.Errorf("a path on the network: %s: %q", command, got)
			}
		}
	}
}

// TestAPatternDoesNotListWhatIsHeld: neither the folder of it, nor by a link in that.
func TestAPatternDoesNotListWhatIsHeld(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell with paths of Windows")
	}
	top, held := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(top, "a.txt"), nil, 0o600)
	os.WriteFile(filepath.Join(held, "b.txt"), nil, 0o600)
	link := filepath.Join(top, "link")
	if err := exec.Command("cmd", "/c", "mklink", "/J", link, held).Run(); err != nil {
		t.Skip(err)
	}
	for pattern, want := range map[string]string{held + `\*.txt`: "", top + `\*\*.txt`: "", top + `\*.txt`: filepath.Join(top, "a.txt")} {
		found := []string{}
		Spares("Remove-Item -Recurse '"+pattern+"'", Where{Power: true, Dir: top, Look: func(p string) bool { return !strings.HasPrefix(filepath.Clean(p), held) && !strings.HasPrefix(p, link) }}, func(x Loss) bool {
			found = append(found, x.Path)
			return true
		})
		if !slices.Contains(found, want) || slices.ContainsFunc(found, func(p string) bool { return strings.HasSuffix(p, "b.txt") }) {
			t.Errorf("%s: %q", pattern, found)
		}
	}
}

// TestAPathOnAShareIsNamed: it is not one of the disk where the command is.
func TestAPathOnAShareIsNamed(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows has these")
	}
	for command, want := range map[string]string{
		`Get-Content '\\files\team\x.txt'`: `\\files\team\x.txt`,
		`type \\files\d$\x.txt`:            `\\files\d$\x.txt`,
		`Get-Content "\\?\C:\made\x.txt"`:  `\\?\C:\made\x.txt`,
		`type \made\x.txt`:                 `C:\made\x.txt`,
	} {
		if got := Named(command, Where{Power: true, Dir: `C:\w`}); !slices.Contains(got, want) {
			t.Errorf("%s: %q, without %q", command, got, want)
		}
	}
}
