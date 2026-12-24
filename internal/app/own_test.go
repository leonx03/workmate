package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// inAuto gives a session directly on the computer in auto mode, in its own copy.
func inAuto(t *testing.T) (a *App, dir string, run func(command string) string) {
	a, dir, run = direct(t)
	if err := a.Change("me", true, false, always(dir, kinds.Auto, wire.Yes)); err != nil {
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
		"bash " + at + "/go.sh a b", `node "` + at + `/go.sh"`, at + "/go.sh", "cat '" + at + "/SKILL.md' | head -5", "ls " + at, "npm test && bash " + at + "/go.sh",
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
	a, _, _ := inAuto(t)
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

// Next to a file of its own, what merges or deletes asks like without it, and
// the reading tools do not depend on auto mode.
func TestItsOwnFilesLoosenNothingElse(t *testing.T) {
	a, dir, run := inAuto(t)
	if err := a.giveFiles("s", map[string]string{"ship/go.sh": "x"}); err != nil {
		t.Fatal(err)
	}
	file := slash(a.skillsAt("s", wire.Direct), "ship", "go.sh")
	check := func(mode string) {
		t.Helper()
		for _, c := range []string{"gh pr merge 3", "gh pr view 3 --json mergedAt", `gh pr create --title "a merge"`, "rm x", "rm -rf build", "rm -rf /opt/x", "rm -rf $x", "find . -delete", "ls | xargs rm", "git clean -fd", "git reset --hard", "Remove-Item x"} {
			for _, whole := range []string{"cat " + file + "; " + c, c + "; bash " + file} {
				for _, power := range []bool{false, true} {
					if got := a.decide("s", agent.Action{What: wire.Run, Command: whole, Power: power}); got != wire.Asks {
						t.Errorf("%s: %s: %s", mode, whole, got)
					}
				}
			}
		}
	}
	check("auto mode")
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
	check("all commands")
}
