package app

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// inAuto gives a session directly on the computer in auto mode, in its own copy.
func inAuto(t *testing.T) (a *App, dir string, run func(command string) string) {
	a, dir, run = direct(t)
	if err := a.Change("me", true, false, onward(dir)...); err != nil {
		t.Fatal(err)
	}
	own := folder(t, dir, "copy")
	a.works.change("s", func(w *work) { w.Dir = own })
	return a, dir, run
}

func put1(t *testing.T, path, text string) string {
	t.Helper()
	folder(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(path)
}

func TestASkillOfTheSession(t *testing.T) {
	a, _, run := inAuto(t)
	if err := a.giveFiles("s", map[string]string{"ship/go.sh": "x", "ship/SKILL.md": "x"}); err != nil {
		t.Fatal(err)
	}
	at := slash(a.skillsAt("s", wire.Direct), "ship")
	other := put1(t, filepath.Join(a.skillsAt("s2", wire.Direct), "ship", "go.sh"), "x")
	key := put1(t, filepath.Join(a.opt.Dir, "key"), "x")
	for _, c := range []string{
		"bash " + at + "/go.sh a b", `node "` + at + `/go.sh"`, "sh " + at + "/go.sh", "python " + at + "/go.sh", "python3 " + at + "/go.sh a", at + "/go.sh", "cat '" + at + "/SKILL.md' | head -5", "ls " + at, "cd build~1 && bash " + at + "/go.sh 2>&1 | tail -5",
		"echo a; grep -n 'a b' " + at + "/go.sh 2>/dev/null || cat \"" + at + "/SKILL.md\"",
	} {
		if got := run(c); got != wire.Yes {
			t.Errorf("%s: %s", c, got)
		}
	}
	for _, c := range []string{
		"cat " + key, "cat " + at + "/../../../key", "bash " + other, "cat " + other, "bash " + at + "/go.sh " + key, "bash " + at + "/go.sh; cat " + key, "cat " + at + "/SKILL.md " + key,
		"echo x > " + at + "/go.sh", "cp x " + at + "/go.sh", "rm " + at + "/go.sh", "sed -i s/a/b/ " + at + "/go.sh", "cd " + at + " && rm go.sh", "tee " + at + "/go.sh",
		"x=" + at + "; cat $x/../../../key", "cat " + at + "/$x", "cat " + at + "/*", "cat() { rm $1; }; cat " + at + "/go.sh", "alias cat=rm; cat " + at + "/go.sh", "bash -c 'cat " + at + "/go.sh " + key + "'",
		"cat " + at + "/nothing", "cat " + at + "/go.sh | tee " + key,
		"cd " + at, "echo " + at + "/go.sh", "bash " + at + "/go.sh " + at + "/SKILL.md", at + "/go.sh " + at + "/SKILL.md",
	} {
		if got := run(c); got != wire.Asks {
			t.Errorf("%s: %s", c, got)
		}
	}
	reads := func(p string) string { return a.decide("s", agent.Action{What: "Read", Paths: []string{p}}) }
	if got := reads(filepath.FromSlash(at + "/SKILL.md")); got != wire.Yes {
		t.Error("the tool to read:", got)
	}
	for _, p := range []string{key, other} {
		if got := reads(filepath.FromSlash(p)); got != wire.No {
			t.Errorf("the tool reads %s: %s", p, got)
		}
	}
	if got := a.decide("s", agent.Action{What: wire.Write, Paths: []string{at + "/go.sh"}}); got == wire.Yes {
		t.Error("it can change its skill")
	}
	power := func(c string) string { return a.decide("s", agent.Action{What: wire.Run, Command: c, Power: true}) }
	if got := power("Get-Content '" + at + "/SKILL.md'"); got != wire.Yes {
		t.Error("PowerShell:", got)
	}
	for _, c := range []string{"Set-Content '" + at + "/go.sh' x", "Get-Content '" + at + "/SKILL.md'; Get-Content '" + key + "'", "Get-Content '" + at + "/SKILL.md' > " + at + "/go.sh"} {
		if got := power(c); got != wire.Asks {
			t.Errorf("PowerShell: %s: %s", c, got)
		}
	}
	if runtime.GOOS != "windows" {
		os.Symlink(filepath.Join(a.opt.Dir, "key"), filepath.FromSlash(at+"/link"))
		if got := run("cat " + at + "/link"); got != wire.Asks || reads(at+"/link") != wire.No {
			t.Error("through a link:", got)
		}
	}
}

func TestItsOwnOutput(t *testing.T) {
	a, work1, _ := inAuto(t)
	home := filepath.Dir(a.opt.Dir)
	temp := folder(t, home, "temp")
	for _, name := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(name, temp)
	}
	const id, other = "0a1b2c3d-1111-4222-8333-0123456789ab", "0a1b2c3d-1111-4222-8333-0123456789ac"
	a.keep(func(c *Config) { c.Accounts[1].Dir = folder(t, home, "claude-own") })
	dir := filepath.Join(home, "claude-own")
	saved := put1(t, filepath.Join(dir, "projects", "x-work", id, "tool-results", "a.txt"), "x")
	task := put1(t, filepath.Join(temp, "claude", "x-work", id, "tasks", "b.output"), "x")
	do := func(what, conversation, x string) string {
		act := agent.Action{What: what, Conversation: conversation}
		if what == wire.Run {
			act.Command = x
		} else {
			act.Paths = []string{filepath.FromSlash(x)}
		}
		return a.decide("s", act)
	}
	for _, c := range []string{"cat " + saved, "tail -50 '" + saved + "' | grep x", "cat " + task} {
		if got := do(wire.Run, id, c); got != wire.Yes {
			t.Errorf("%s: %s", c, got)
		}
	}
	for _, p := range []string{saved, task} {
		if got := do("Read", id, p); got != wire.Yes {
			t.Errorf("the tool to read %s: %s", p, got)
		}
		let(t, a, always(work1, kinds.Auto, wire.No)) // else it reads everywhere
		if got := do("Read", id, p); got != wire.Yes {
			t.Errorf("the tool to read %s, without auto mode: %s", p, got)
		}
		for _, who := range []string{other, "", "..", "*"} {
			if got := do("Read", who, p); got != wire.No {
				t.Errorf("conversation %q reads %s: %s", who, p, got)
			}
		}
	}
	login := put1(t, filepath.Join(dir, ".credentials.json"), "x")
	talk := put1(t, filepath.Join(dir, "projects", "x-work", id+".jsonl"), "x")
	theirs := put1(t, filepath.Join(dir, "projects", "x-work", other, "tool-results", "a.txt"), "x")
	deeper := put1(t, filepath.Join(dir, "projects", "x-work", id, "else", "a.txt"), "x")
	for _, p := range []string{login, talk, theirs, deeper} {
		if got := do("Read", id, p); got != wire.No {
			t.Errorf("reads %s: %s", p, got)
		}
		if got := do(wire.Run, id, "cat "+saved+" "+p); got != wire.Asks {
			t.Errorf("a command reads %s: %s", p, got)
		}
	}
	for _, c := range []string{"bash " + saved, "rm " + saved, "echo x > " + saved, "cat " + filepath.ToSlash(filepath.Dir(saved)) + "/../../../../.credentials.json"} {
		if got := do(wire.Run, id, c); got != wire.Asks {
			t.Errorf("%s: %s", c, got)
		}
	}
	if got := do(wire.Run, other, "cat "+saved); got != wire.Asks {
		t.Error("another conversation:", got)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(filepath.Dir(filepath.FromSlash(saved)), "link.txt")
		os.Symlink(login, link)
		if do("Read", id, link) != wire.No || do(wire.Run, id, "cat "+link) != wire.Asks {
			t.Error("it reads through a link")
		}
	}
}

// Next to a file of its own, what merges or deletes asks like without it, unless
// a person let all commands go, and
// the reading tools do not depend on auto mode.
func TestItsOwnFilesLoosenNothingElse(t *testing.T) {
	a, dir, run := inAuto(t)
	if err := a.giveFiles("s", map[string]string{"ship/go.sh": "x"}); err != nil {
		t.Fatal(err)
	}
	file := slash(a.skillsAt("s", wire.Direct), "ship", "go.sh")
	check := func(mode string, all bool) {
		t.Helper()
		for _, c := range []string{"gh pr merge 3", "gh pr view 3 --json mergedAt", `gh pr create --title "a merge"`, "rm x", "rm -rf build", "rm -rf /opt/x", "rm -rf $x", "find . -delete", "ls | xargs rm", "git clean -fd", "git reset --hard", "Remove-Item x"} {
			for _, whole := range []string{"cat " + file + "; " + c, c + "; bash " + file} {
				for _, power := range []bool{false, true} {
					want := wire.Asks
					if all && c != "gh pr merge 3" { // pushing is on ask here
						want = wire.Yes
					}
					if got := a.decide("s", agent.Action{What: wire.Run, Command: whole, Power: power}); got != want {
						t.Errorf("%s: %s: %s", mode, whole, got)
					}
				}
			}
		}
	}
	check("auto mode", false)
	a.Change("me", true, false, always(dir, kinds.Auto, wire.No))
	read := agent.Action{What: "Read", Paths: []string{filepath.FromSlash(file)}}
	if a.decide("s", read) != wire.Yes || run("cat "+file) != wire.Asks {
		t.Error("without auto mode the tool has to read it, and a command to ask")
	}
	if err := a.Change("me", true, false, always(dir, kinds.Any, wire.Yes)); err != nil {
		t.Fatal(err)
	}
	if run("bash "+file) != wire.Yes {
		t.Error("it asks with all commands on")
	}
	check("all commands", true)
}

// Next to a file of its own, another part of a command could use its name again
// without writing it. So only a few plain forms go on, and all else asks.
func TestOnlyPlainCommandsUseItsOwnFiles(t *testing.T) {
	a, _, _ := inAuto(t)
	if err := a.giveFiles("s", map[string]string{"ship/go.sh": "x", "ship/SKILL.md": "x"}); err != nil {
		t.Fatal(err)
	}
	ship := slash(a.skillsAt("s", wire.Direct), "ship")
	file := ship + "/go.sh"
	fill := func(c string) string {
		return regexp.MustCompile(`\b(F|SHIP)\b`).ReplaceAllStringFunc(c, func(name string) string { return map[string]string{"F": file, "SHIP": ship}[name] })
	}
	for power, list := range map[bool][]string{
		false: {
			`cat F; cat "$(dirname "$_")/../../../key"`, `cat F; cp evil "$_"`, `ls F | xargs cp evil`, "cat F; cat `dirname $_`/x", `cat F; cat ${_%/*}/x`, "cat F\ncp evil $_",
			`cat F && cp evil $_`, `cat F & cp evil $_`, `cat F; { cp evil $_; }`, `cat F; (cp evil $_)`, `if cat F; then cp evil $_; fi`, `cat F; eval 'cp evil $_'`, `cat F; trap 'cp evil $_' EXIT`,
			`trap 'cp evil $_' DEBUG; cat F`, `alias cat='cp evil'; cat F`, `cat F; . ./go`, `cat F; source go`, `cat F; test -v 'a[$(cp evil $_)]'`, `cat F; [ -v 'a[$(cp evil $_)]' ]`, `cat F; printf -v 'a[$(cp evil $_)]' x`,
			`cat F; read 'a[$(cp evil $_)]'`, `cat F; command eval 'cp evil $_'`, `cat F; builtin eval 'cp evil $_'`, `ls F | sh`, `ls F | bash -s`, `ls F | python3`, `ls F | node -`, `ls F | sed s/^/rm/e`, `ls F | tee out`, `ls F | cpio -p x`,
			`ls F > list; xargs cp evil < list`, `ls F >list`, `ls F 1>list`, `ls F &>list`, `ls F >>list`, `ls F >| list`, `cat <(ls F)`, `ls F | while read x; do cp evil $x; done`, `ls F | go run .`, `ls F | F`, `ls F | bash F`, `ls F |& xargs rm`,
			`for x in F; do cp evil $x; done`, `x=F; cp evil $x`, `cat() { cp evil $1; }; cat F`, `function ls { cp evil $1; }; ls F`, `PATH=. cat F`, `BASH_ENV=x bash F`, `env cat F`, `exec cat F`, `time cat F`, `! cat F`, `coproc cat F`,
			`ls F | wc --files0-from=-`, `ls F | wc --fi=-`, `ls F | jq -Rf /dev/stdin`, `ls F | jq -n --from-file /dev/stdin`, `cat F | jq -L / .`, `bash F ../../../key`, `cat F ../key`, `cat F; cat ..`, `cat 'F'/../../../../key`,
			`cat F*`, `cat F{,x}`, `cat F?`, `cat F[a]`, `cat F\x`, `cat F''x`, `cat "F"'x'`, `cat F <<< x`, "cat F <<E\n$_\nE", `cat $'F'`, `cat F; echo "$_"`, `cat F; echo $((x))`, `cat F #x`, `cat F; fc -s cat=rm`, `cat F; set -- x`, `bash -x F`, `python3 -c x F`, `bash x F`,
			`find F -exec cp evil {} +`, `cp evil F`, `ln -s x F`, `sort -o F x`, `cd SHIP; cat go.sh`, `cd SHIP && ls`, `pushd SHIP`, `cat F; npm test`, `cat F; cat ~/x`, `cat F; cat a=~/x`, `cat F; cat a:~/x`, `cat F;; ls`, `; cat F`, "cat F '.\x00./key'", "cat F \"a\rb\"",
		},
		true: {
			"Get-ChildItem F | Set-Content -Value x", "gci F | sc -Value x", "Get-ChildItem F | Out-File x", "Get-ChildItem F | Remove-Item", "Get-ChildItem F | Copy-Item -Destination x", "Get-ChildItem F | Move-Item", "Get-ChildItem F | Clear-Content", "Get-ChildItem F | Tee-Object x",
			"Get-ChildItem F | % { $_ }", "Get-ChildItem F | % Delete", "Get-ChildItem F | ForEach-Object Delete", "Get-ChildItem F | Invoke-Item", "Get-Content F | Invoke-Expression", "Get-Content F | iex", "ls F | xargs rm", "Get-ChildItem F | jq -R . | Get-Content",
			"Get-ChildItem F | jq -R . | cat", "Get-ChildItem F | gci", "Get-ChildItem F -OutVariable x; Set-Content $x 1", "Get-ChildItem F -OutVariable x", "gci F -ov x", "gci F -PipelineVariable x", "gci F -pv x", "gci F '-ov' x", "Get-Content -Path:F", "Get-Content F -ReadCount 0",
			"Get-Content F; Get-Content Variable:x", "Get-Content F; $^", "Get-Content F; Set-Content $$ x", "Get-Content F > x", "Get-Content F >> x", "Get-Content F; Set-Alias cat ri", "sal cat ri; cat F", "Get-Content F; New-PSDrive x", "Get-Content F,x", "Get-Content @x F",
			"Get-Content F; . x", "& F", "Get-Content (F)", "Get-Content \"$(F)\"", "'F' | Set-Content x", "'F'", "Get-Content 'F'x", "Get-Content F../../key", "Get-Content F ../key", "Get-Content F &", "Get-Content F; cat ~/x", "Get-Content F `\n x", "Get-Content F; trap { x }", "Get-ChildItem F | bash", "Get-Content F \u201cx\u201d",
			"Get-Content F; Get-Content Microsoft.PowerShell.Core\\Variable::x", "cd SHIP; cat go.sh", "Get-Content F; npm test", "Get-ChildItem F | select Directory", "Get-Content F --% x", "Get-Content F #x", "Get-ChildItem F | F", "Get-Content F 'a\u2019b'",
		},
	} {
		for _, c := range list {
			c = fill(c)
			if got := a.decide("s", agent.Action{What: wire.Run, Command: c, Power: power}); got != wire.Asks {
				t.Errorf("PowerShell %t: %s: %s", power, c, got)
			}
		}
	}
	for _, c := range []string{"Get-Content F -Tail 5 | Select-String -Pattern x", "Get-ChildItem SHIP -Recurse 2>$null", "cat F | head -5; ls 'F'", "cd build; bash F a", "F a"} {
		c = fill(c)
		if got := a.decide("s", agent.Action{What: wire.Run, Command: c, Power: true}); got != wire.Yes {
			t.Errorf("PowerShell: %s: %s", c, got)
		}
	}
}

// A reader next to an own file may only have options that are known to do
// nothing but read. All others ask, also those that a program gets later.
func TestReadersHaveFewOptions(t *testing.T) {
	a, _, _ := inAuto(t)
	if err := a.giveFiles("s", map[string]string{"ship/go.sh": "x"}); err != nil {
		t.Fatal(err)
	}
	file := slash(a.skillsAt("s", wire.Direct), "ship", "go.sh")
	try := func(power bool, command, want string) {
		t.Helper()
		if got := a.decide("s", agent.Action{What: wire.Run, Command: command, Power: power}); got != want {
			t.Errorf("PowerShell %t: %s: %s, not %s", power, command, got, want)
		}
	}
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789%+@.,:="
	digits := "0123456789"
	may := map[string]string{"cat": "nbsA", "head": "nc" + digits, "tail": "nc" + digits, "wc": "lwcm", "ls": "laAh1tSrRd", "grep": "nivclowhEFrABCme", "diff": "uqbwi", "jq": ""}
	for name, known := range may {
		for _, power := range []bool{false, true} {
			if power && strings.Contains("cat ls diff", name) { // those are other commands there
				continue
			}
			for _, x := range letters {
				if power && strings.ContainsRune("%@,", x) {
					continue // never plain there
				}
				want := wire.Asks
				if strings.ContainsRune(known, x) {
					want = wire.Yes
				}
				try(power, name+" -"+string(x)+" "+file, want)
				try(power, "ls "+file+" | "+name+" -"+string(x)+" x", want)
				if want == wire.Asks {
					try(power, name+" '-"+string(x)+"' "+file, want)
					try(power, name+" -"+known[:min(1, len(known))]+string(x)+" "+file, want)
				}
			}
			for _, x := range []string{"--", "--from=-", "--files0-from=-", "--file=x", "--pager=x", "--config=x", "--filter=x", "--format=x", "--view=x", "--include=x", "--help", "--x", "-n-5", "-A5x", "-e5"} {
				try(power, name+" "+x+" "+file, wire.Asks)
				try(power, "ls "+file+" | "+name+" "+x, wire.Asks)
			}
		}
	}
	for _, c := range []string{"jq . F", "ls F | jq .", "cat F; jq -n 1", "jq --arg a b . F", "jq --args . F", "jq --slurpfile a F .", "jq --rawfile a F .", "cd -P; cat F", "cd -; cat F", "dir F", "type F"} {
		try(false, strings.ReplaceAll(c, "F", file), wire.Asks)
	}
	for _, name := range []string{"jq .", "diff x"} {
		try(true, name+" "+file, wire.Asks)
	}
	for _, name := range []string{"Get-Content", "gc", "cat", "type", "Get-ChildItem", "gci", "ls", "dir", "Select-String -Pattern x", "sls x"} {
		for _, x := range []string{"-Wait", "-Stream", "-Delimiter", "-ReadCount", "-Filter", "-Include", "-Exclude", "-FollowSymlink", "-Credential", "-OutVariable", "-ov", "-PipelineVariable", "-OutBuffer", "-ErrorVariable", "-InputObject", "-P", "-x", "--", "'-ov'"} {
			try(true, name+" "+file+" "+x+" y", wire.Asks)
		}
		try(true, name+" -LiteralPath "+file, wire.Yes)
	}
	try(true, "echo -OutVariable y; cat "+file, wire.Asks)
	for _, c := range []string{"head -n 5 F", "tail -20 F", "grep -rn -A3 x F", "cat F | grep -e x -m 1 | wc -l", "ls -la F", "diff -u F F", "echo -n a; cat -n F", "tail -n +3 F", "ls F | cat -"} {
		try(false, strings.ReplaceAll(c, " F", " "+file), wire.Yes)
	}
}

// A link instead of a folder of Workmate itself, or in a skill, gives nothing.
func TestItsOwnFilesAreNoLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("making a link needs rights there")
	}
	a, _, run := inAuto(t)
	if err := a.giveFiles("s", map[string]string{"ship/go.sh": "x"}); err != nil {
		t.Fatal(err)
	}
	shut := folder(t, a.opt.Dir, "shut")
	put1(t, filepath.Join(shut, "ship", "go.sh"), "x")
	dir := a.skillsAt("s", wire.Direct)
	asks := func(what, path string) {
		t.Helper()
		act := agent.Action{What: "Read", Paths: []string{path}}
		if got := a.decide("s", act); got != wire.No {
			t.Errorf("%s: the tool: %s", what, got)
		}
		for _, c := range []string{"cat ", "bash ", "ls "} {
			if got := run(c + path); got != wire.Asks {
				t.Errorf("%s: %s: %s", what, c, got)
			}
			if got := a.decide("s", agent.Action{What: wire.Run, Command: c + path, Power: true}); got != wire.Asks {
				t.Errorf("%s: %s in PowerShell: %s", what, c, got)
			}
		}
	}
	if run("ls "+dir+"/ship") != wire.Yes || run("grep -r x "+dir+"/ship") != wire.Yes {
		t.Fatal("its own folder asks")
	}
	os.Symlink(shut, filepath.Join(dir, "ship", "more"))
	for _, c := range []string{"ls ", "grep -r x "} { // without the link these go on
		if got := run(c + dir + "/ship"); got != wire.Asks {
			t.Errorf("%sa folder with a link in it: %s", c, got)
		}
	}
	swap := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, from+"-was"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, from); err != nil {
			t.Fatal(err)
		}
	}
	swap(dir, shut)
	asks("the folder of the session", dir+"/ship/go.sh")
	os.Remove(dir)
	os.Rename(shut, filepath.Join(a.opt.Dir, "s"))
	swap(filepath.Dir(dir), a.opt.Dir)
	asks("the folder of all sessions", dir+"/ship/go.sh")
}
