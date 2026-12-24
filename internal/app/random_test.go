package app

import (
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// Commands made at random, that a shell really runs if they go without a
// question. Whatever they are, the work of others is still there after them.
func TestRandomCommandsLeaveOthersAlone(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("needs bash")
	}
	rounds, seed := 60, uint64(1)
	if n, err := strconv.ParseUint(os.Getenv("WORKMATE_RANDOM"), 10, 64); err == nil { // to look for more
		rounds, seed = 400, n
	}
	r := rand.New(rand.NewPCG(seed, 7))
	pick := func(list []string) string { return list[r.IntN(len(list))] }
	went, deleted := 0, 0
	for range rounds {
		x := newClearing(t)
		inner := folder(t, x.dir, "sub", "client")
		x.LinkFolder(inner)
		keep := []string{}
		for _, p := range []string{"other/sub/a/keep", "work/.workmate/two/build/a/keep", "work/.workmate/two/other/a/keep", "work/sub/client/a/keep", "work/build/a/keep", "work/.workmate/one/sub/client/a/keep", "work/.workmate/one/clones/a/.git/a/keep", "work/.workmate/one/clones/a/b/keep"} {
			keep = append(keep, x.file(x.home, filepath.FromSlash(p)))
		}
		x.file(x.copy, "build", "deep", "x")
		x.file(x.copy, "sub", "mine", "x")
		x.file(x.copy, ".git")
		own, other := slash(x.copy), slash(x.home, "other")
		paths := []string{"build", "build/deep", "l", "l/sub", "l/", "sub", "sub/client", "sub/mine", "client", "mine", "clones", "clones/a", "two", "one", "other", "deep", ".", "..", "../two", "../../build", "./build", "build/../../two", "*", "l*", "build*", "$d", `"$d"`, "$_", `"build$d"`, "'build'", `"l"`, "${d:-build}", "{build,l}",
			own, own + "/build", own + "/l/sub", other, other + "/sub", own + "/../two", "'" + other + " x'", "$PWD/build", "$OLDPWD", "-rf", "--", "''", ".git", ".workmate", `bui"ld"`, "--recursive"}
		part := func() string {
			p := func() string { return pick(paths) }
			switch r.IntN(16) {
			case 0, 1:
				return "rm -rf " + p()
			case 2, 3, 4:
				return pick([]string{"rm -rf ", "rm -r ", "rm -fr ", "/bin/rm -rf ", "rm ", "git rm -r ", "rm -rf build ", `rm "-rf" `, "command rm -rf "}) + p()
			case 5, 6:
				return "cd " + p()
			case 7:
				return pick([]string{"ln -s ", "ln -sfn ", "env ln -s "}) + p() + " " + p()
			case 8, 9:
				return pick([]string{"mv ", "mv -f ", "mv -t ", "env mv "}) + p() + " " + p()
			case 10:
				return "mkdir -p " + p()
			case 11:
				return pick([]string{"d=", ": ${d:=", "export d="}) + pick([]string{"build", "l", "/../../two", other, "-rf"}) + pick([]string{"", "}"})
			case 12:
				return "echo " + p()
			case 13:
				return "bash -c '" + pick([]string{"rm -rf ", "cd ", "mv l/sub "}) + pick([]string{"build", "l/sub", "../two", other}) + "'"
			case 14:
				return "d=$(mktemp -d '" + other + " x.XXX')"
			}
			return "false"
		}
		now := x.copy
		for range 1 + r.IntN(5) {
			c := part()
			for range r.IntN(3) {
				c += pick([]string{"; ", " && ", " || ", "\n", " | ", " & "}) + part()
			}
			act := agent.Action{What: wire.Run, Command: c, Now: now, Conversation: talk}
			if x.decide("s", act) != wire.Yes {
				continue
			}
			went++
			if strings.Contains(c, "rm -") {
				deleted++
			}
			run := exec.Command(bash, "-c", c+"\nwait\npwd -P >&3") // also for what runs beside it
			out, in, _ := os.Pipe()
			run.ExtraFiles = []*os.File{in}
			run.Dir = now
			run.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + x.home}
			run.Run()
			in.Close()
			b := make([]byte, 4096)
			n, _ := out.Read(b)
			out.Close()
			// As Claude Code does it: a cd stays, but not outside its folder.
			if to := strings.TrimSpace(string(b[:n])); to != "" && within(x.copy, to) {
				now = to
			} else {
				now = x.copy
			}
			for _, k := range keep {
				if _, err := os.Stat(k); err != nil {
					t.Fatalf("in %s, this went on and deleted %s:\n%s", now, k, c)
				}
			}
			if _, err := os.Stat(now); err != nil {
				now = x.copy
			}
		}
	}
	t.Logf("%d commands went on, %d with a deletion", went, deleted)
	if deleted == 0 {
		t.Error("nothing was tried")
	}
}
