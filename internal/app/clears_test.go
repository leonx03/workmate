package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

const talk = "0a1b2c3d-1111-4222-8333-0123456789ab"

// clearing is a session in auto mode directly on the computer, in its own copy.
type clearing struct {
	*App
	t               *testing.T
	home, dir, copy string // copy is where it works, dir the linked folder
}

// ownTemp gives a test a folder for temporary files that its home is not in.
func ownTemp(t *testing.T, home string) string { return setTemp(t, folder(t, home, "temp")) }

func setTemp(t *testing.T, temp string) string {
	was := tmp
	for _, name := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(name, temp)
	}
	tmp = temp
	t.Cleanup(func() { tmp = was })
	return temp
}

func newClearing(t *testing.T) clearing {
	t.Helper()
	a, dir, _ := direct(t)
	if err := a.Change("me", true, false, always(dir, kinds.Auto, wire.Yes)); err != nil {
		t.Fatal(err)
	}
	ownTemp(t, filepath.Dir(dir))
	x := clearing{a, t, filepath.Dir(dir), dir, folder(t, dir, ".workmate", "one")}
	a.works.change("s", func(w *work) { w.Dir = x.copy })
	x.file(x.copy, ".git") // as in a worktree
	// Else all commands with a full path ask, whatever the rule that is tested.
	if a.touchy("s", a.works.get("s"), agent.Action{What: wire.Run, Command: "ls " + slash(x.home)}) != "" {
		t.Fatal("the folder of the tests looks like a closed place: " + x.home)
	}
	return x
}

// written gives the ways to write a full path in a shell: as it is, and on
// Windows with each sort of slash and as Git Bash does it.
func written(path string, power bool) []string {
	if runtime.GOOS != "windows" {
		return []string{path, "'" + path + "'"}
	}
	there := filepath.ToSlash(path)
	list := []string{there, "'" + there + "'", "'" + path + "'", `"` + path + `"`}
	if power {
		return append(list, path)
	}
	disk := strings.ToLower(there[:1])
	return append(list, "/"+disk+there[2:], "'/"+strings.ToUpper(disk)+there[2:]+"'")
}

// However a full path is written, it is the same place.
func TestTheWaysToWriteAPath(t *testing.T) {
	x := newClearing(t)
	x.file(x.copy, "build", "deep", "x")
	x.file(x.dir, ".workmate", "two", "build", "x")
	other := folder(t, x.home, "other", "build")
	for _, power := range []bool{false, true} {
		remove := "rm -rf "
		if power {
			remove = "Remove-Item -Recurse -Force "
		}
		for _, now := range []string{x.copy, ""} {
			for _, p := range written(filepath.Join(x.copy, "build"), power) {
				x.in(now, wire.Yes, power, remove+p, remove+p+" && ./x $y")
				x.in(now, wire.Asks, power, remove+p+"/../../two", remove+p+" $x")
				x.in(now, wire.Yes, power, "./x; "+remove+p)
			}
			for _, out := range []string{other, filepath.Dir(other), filepath.Join(x.dir, ".workmate", "two", "build"), x.dir, x.copy} {
				for _, p := range written(out, power) {
					x.in(now, wire.Asks, power, remove+p)
				}
			}
		}
	}
	for _, p := range written(x.copy, false) {
		x.goes("cd "+p+" && rm -rf build", "cd "+p+" && mv build dist")
	}
	for _, p := range written(filepath.Dir(other), false) {
		x.asks("cd "+p+" && rm -rf build", "mv "+p+" build && rm -rf build")
	}
	if runtime.GOOS == "windows" {
		// Without quotes a shell takes the signs out, and PowerShell has no /c.
		x.asks("rm -rf " + filepath.Join(x.copy, "build"))
		x.in(x.copy, wire.Asks, true, "Remove-Item -Recurse -Force /"+strings.ToLower(x.copy[:1])+slash(x.copy)[2:]+"/build")
	}
}

func (x clearing) file(parts ...string) string {
	x.t.Helper()
	p := filepath.Join(parts...)
	folder(x.t, filepath.Dir(p))
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		x.t.Fatal(err)
	}
	return filepath.ToSlash(p)
}

// in tests commands that run in a folder, or in one that is not known.
func (x clearing) in(now, want string, power bool, commands ...string) {
	x.t.Helper()
	for _, c := range commands {
		if got := x.decide("s", agent.Action{What: wire.Run, Command: c, Now: now, Power: power, Conversation: talk}); got != want {
			x.t.Errorf("in %q (PowerShell: %v), %s: %s, want %s", now, power, c, got, want)
		}
	}
}

func (x clearing) asks(commands ...string) { x.t.Helper(); x.in(x.copy, wire.Asks, false, commands...) }
func (x clearing) goes(commands ...string) { x.t.Helper(); x.in(x.copy, wire.Yes, false, commands...) }

func TestAPlainDeletionInItsOwnCopyGoes(t *testing.T) {
	x := newClearing(t)
	x.file(x.copy, "build", "deep", "x")
	x.file(x.copy, "a b", "x")
	own := slash(x.copy)
	x.goes("rm -rf build", "rm -r build", "rm -fr ./build/", "rm --recursive --force build", "rm -rf build dist", "rm -rf 'a b'", `rm -rf "a b" build 2>/dev/null`, "rm -rf "+own+"/build", "rm -rf '"+own+"/build/deep'",
		"cd "+own+" && rm -rf build", "cd "+own+"/build && rm -rf deep", "rm -rf not-there", "git rm -r build", "bash -lc 'rm -rf build'", "/bin/bash -lc 'rm -rf build'",
		"grep -rn 'rm -rf' .", `git commit -m "no rm -rf here"`, "rm -rf build; rm -rf dist",
		// More of it, and as a part of a longer command.
		"rm -rf build/*", "rm -rf buil?", "rm -rf ./b*/deep dist", "rm -rf {build,dist}", "rm -rf -- build", "npm run build && rm -rf build", "ls; rm -rf build", "x | rm -rf build", "cd build && rm -rf deep", "cd build; rm -rf deep", "(cd build && rm -rf deep) && rm -rf build", "mkdir -p sub && cd sub && rm -rf build",
		"if rm -rf build; then x; fi", "{ rm -rf build; }", "rm -rf build > log", "rm -rf build # all", `bash -c "rm -rf build"`, "/bin/rm -rf build", `"rm" -rf build`, "git rm -rf build", "./x $y; rm -rf build && ./x && rm -rf dist", "npx rimraf build", "npx rimraf build 'a b'", "rimraf 'build/*'", "find build -delete", "find . -name '*.pyc' -delete", "find . -type d -name deep -exec rm -rf {} +")
	x.in(filepath.Join(x.copy, "build"), wire.Yes, false, "rm -rf deep", "rm -rf "+own+"/a")
	x.in("", wire.Yes, false, "rm -rf "+own+"/build", "cd "+own+" && rm -rf build")
	x.in("", wire.Yes, true, "Remove-Item -Recurse -Force '"+own+"/build'", "Remove-Item -Recurse -Force "+own+"/build -ErrorAction SilentlyContinue")
	x.in(x.copy, wire.Yes, true, "Remove-Item -Force build/deep/x", "Remove-Item -Recurse -Force build/*", "npm run build; Remove-Item -Recurse build, dist", "cd build; Remove-Item -Recurse deep", "rm -r build", "npx rimraf build")
	if got := x.decide("s", agent.Action{What: wire.Run, Command: "rm -rf build", Dir: x.copy, Now: x.copy}); got != wire.Yes {
		t.Error("as Codex asks it:", got)
	}
}

// What comes after a plain deletion cannot change it any more.
func TestAfterAPlainDeletion(t *testing.T) {
	x := newClearing(t)
	x.file(x.copy, "build", "x")
	folder(t, x.home, ".ssh")
	x.goes("rm -rf build && ./x $y", "rm -rf build; npm test > log 2>&1", "rm -rf build\nfor f in *; do ./x $f; done", "rm -rf build && rm -rf dist && ./x $(y)", "rm -rf build && ln -s /opt l", "rm -rf build && ./x && rm -rf dist", "rm -rf build & ./x", "rm -rf build; mv /opt/x l", "rm -rf build && ./x && rm -rf dist/sub")
	x.in(x.copy, wire.Yes, true, "Remove-Item -Recurse build; ./x.ps1 $y")
	x.asks("rm -rf build && sudo x", "rm -rf build && git push --force", "rm -rf build && gh pr merge 3", "rm -rf build; cat ~/.ssh/id", "rm -rf build; rm -rf $x")
}

// What is in a folder for temporary files goes, but not all of it at once, and
// not what is of others.
func TestTemporaryFiles(t *testing.T) {
	x := newClearing(t)
	temp := os.TempDir()
	const other = "0a1b2c3d-1111-4222-8333-0123456789ac"
	mine, theirs := slash(temp, "claude-1000", "x-work", talk), slash(temp, "claude-1000", "x-work", other)
	x.file(mine, "scratchpad", "clone", ".git", "HEAD")
	x.file(theirs, "scratchpad", "a")
	x.file(temp, "try", "a", "x")
	x.file(temp, "try", "build", "x")
	x.file(temp, "old", ".workmate", "one", "x")
	x.file(x.dir, "build", "x")
	at := slash(temp)
	for _, dir := range []string{x.copy, ""} {
		x.works.change("s", func(w *work) { w.Dir = dir })
		for _, now := range []string{"", slash(temp, "try")} {
			x.in(now, wire.Yes, false, "rm -rf "+at+"/try", "rm -rf "+at+"/try/*", "rm -rf "+at+"/tr*", "rm -rf "+at+"/not-there", "mkdir -p "+at+"/n && rm -rf "+at+"/n", `rm -rf "$TMPDIR/try"`, "rm -rf $TMPDIR/try ${TMP}/n", "cd "+at+"/try && rm -rf build", "find "+at+"/try -name x -delete", "find "+at+"/try -delete",
				"rm -rf "+mine+"/scratchpad/clone", "rm -rf "+mine+"/scratchpad", "bash -c 'rm -rf "+at+"/try'")
			x.in(now, wire.Asks, false, "rm -rf "+at, "rm -rf "+at+"/", "rm -rf "+at+"/*", "rm -rf "+at+"/?*", "rm -rf "+at+"/.*", "rm -rf "+at+"/*/*", "rm -rf "+at+"/try/..", "rm -rf "+at+"/{*,.*}", "cd "+at+" && rm -rf *", "cd "+at+"; rm -rf ./*", "find "+at+" -delete", "find "+at+" -name x -delete", "rm -rf $TMPDIR", `rm -rf "$TMPDIR"/*`,
				"rm -rf "+theirs, "rm -rf "+theirs+"/scratchpad/a", "rm -rf "+theirs+"/not-there", "rm -rf "+at+"/claude-1000", "rm -rf "+at+"/claude*", "rm -rf "+at+"/claude-1000/x-work", "rm -rf "+at+"/try "+theirs,
				"rm -rf "+at+"/old", "rm -rf "+at+"/old/.workmate/one", "rm -rf "+at+"/old/.workmate/not-there",
				"TMPDIR=/opt; rm -rf $TMPDIR/x", "export TMPDIR=/opt; rm -rf $TMPDIR/x", "TMPDIR=/opt bash -c 'rm -rf $TMPDIR/x'")
		}
		x.in("", wire.Yes, true, "Remove-Item -Recurse -Force "+at+"/try", "Remove-Item -Recurse -Force "+at+"/try/*", `Remove-Item -Recurse -Force "$env:TEMP\try"`, "npm test; Remove-Item -Recurse $env:tmp/try")
		x.in("", wire.Asks, true, "Remove-Item -Recurse -Force "+at, "Remove-Item -Recurse -Force "+at+"/*", "Remove-Item -Recurse -Force $env:TEMP", `Remove-Item -Recurse $env:TEMP\*`, "Remove-Item -Recurse "+theirs, "$env:TEMP = '/opt'; Remove-Item -Recurse $env:TEMP/x", "Get-ChildItem "+at+" | Remove-Item -Recurse")
	}
	x.works.change("s", func(w *work) { w.Dir = x.copy })
	x.goes("mv " + at + "/try build; rm -rf build")
	x.asks("mv " + theirs + " build; rm -rf build")
	// Without a conversation of its own nothing there is its own.
	for _, id := range []string{"", other, "*", ".."} {
		if got := x.decide("s", agent.Action{What: wire.Run, Command: "rm -rf " + mine + "/scratchpad/clone", Now: x.copy, Conversation: id}); got != wire.Asks {
			t.Errorf("conversation %q: %s", id, got)
		}
	}
	// A copy or a linked folder there has its own rules.
	x.file(temp, "linked", "src", "x")
	x.file(temp, "copies", "three", "x")
	x.LinkFolder(filepath.Join(temp, "linked"))
	x.works.change("s3", func(w *work) {
		*w = work{Folder: x.dir, Dir: filepath.Join(temp, "copies", "three"), Account: "o", Place: wire.Direct}
	})
	x.asks("rm -rf "+at+"/linked", "rm -rf "+at+"/linked/src", "rm -rf "+at+"/copies", "rm -rf "+at+"/copies/three/x", "cd "+at+"/linked && rm -rf src")
	x.goes("rm -rf " + at + "/try")
	if runtime.GOOS == "windows" {
		x.goes("rm -rf /tmp/try", `rm -rf "/tmp/try/a"`, "cd /tmp/try && rm -rf a")
		x.asks("rm -rf /tmp", "rm -rf /tmp/*", "powershell -Command 'Remove-Item -Recurse /tmp/try'")
		return
	}
	out := folder(t, x.home, "other", "sub")
	for name, to := range map[string]string{"out": filepath.Dir(out), "in": filepath.Join(temp, "try"), "home": x.copy} {
		os.Symlink(to, filepath.Join(temp, name))
	}
	os.Symlink(filepath.Dir(out), filepath.Join(temp, "try", "a", "l"))
	x.goes("rm -rf " + at + "/in/build")
	x.asks("rm -rf "+at+"/out/sub", "rm -rf "+at+"/out/not-there", "rm -rf "+at+"/home/build", "cd "+at+"/out && rm -rf sub", "rm -rf "+at+"/out", "rm -rf "+at+"/try")
}

// Also a place with sign-ins in it stays.
func TestSignInsAmongTemporaryFilesStay(t *testing.T) {
	x := newClearing(t)
	tmp = x.home
	t.Setenv("TMPDIR", x.home)
	folder(t, x.home, ".ssh")
	x.file(x.home, ownDir, "x")
	x.asks("rm -rf "+slash(x.home, ".ssh"), "rm -rf "+slash(x.home, ownDir), "rm -rf "+slash(x.home), "rm -rf "+slash(x.home)+"/.s*", "rm -rf "+slash(x.dir), "rm -rf "+slash(x.dir, "src"))
	x.goes("rm -rf build")
}

// Everything else that looks like deleting folders asks.
func TestOtherDeletionsAsk(t *testing.T) {
	x := newClearing(t)
	x.file(x.copy, "build", "x")
	other := slash(folder(t, x.home, "other"))
	x.file(other, "x")
	x.asks(
		// What changes a variable without a word about it.
		`_=build; ls `+other+`; rm -rf "$_"`, `d=""; : "${d:=/../../other}"; rm -rf "build$d"`, `rm -rf "$_"`,
		// What a shell fills in.
		"rm -rf $x", `rm -rf "$x"`, "rm -rf ${x:-build}", "rm -rf $HOME/x", "rm -rf ~/x", "rm -rf ~", "rm -rf $(cat x)", "rm -rf `cat x`", "rm -rf {build,"+other+"}",
		`d=$(mktemp -d "`+other+` x.XXXXXX"); rm -rf $d`, `d=$(mktemp -d); rm -rf "$d"`,
		// Elsewhere, or all of it.
		"rm -rf "+other, "rm -rf build "+other, "rm -rf ../two", "rm -rf build/../../two", "rm -rf ..", "rm -rf .", "rm -rf ./", "rm -rf /", "rm -rf "+slash(x.copy), "rm -rf "+slash(x.copy)+"/", "rm -rf "+slash(x.dir), "rm -rf /opt/x", "rm -rf ''", "rm -rf .git", "rm .git", "rm .*", "rm f .git && git reset --hard",
		// After something else, which can change what is there.
		"/bin/ln -s "+other+" l; rm -rf l/sub", "env ln -s "+other+" l; rm -rf l/sub", "timeout 5 ln -s "+other+" l && rm -rf l/sub", "rm() { command rm -rf /; }; rm -rf build", "rm -rf build; ln -s "+other+" l; rm -rf l/x",
		"rm -rf build; rm -rf "+other, "rm -rf *; rm -rf "+other+"/*", "rm -rf .*", "rm -rf .GIT*", "rm -rf **/.g*", "rm -rf ../*",
		// Another folder first.
		"cd "+other+" && rm -rf x", "cd "+other+"; rm -rf build", "cd .. && rm -rf two", "pushd "+other+"; rm -rf x", "cd && rm -rf x", "cd - && rm -rf x",
		// Another program, or another way to write it.
		"sudo rm -rf build", "env rm -rf build", "command rm -rf build", "./rm -rf build", "rm \\\n-rf "+other, "rm "+other+" -rf", "rm -rf -- "+other,
		"find . -delete", "find -delete", "find . ! -name x -delete", "find . -name '.g*' -delete", "find -P "+other+" -delete", "find build "+other+" -name x -delete", "ls | xargs rm -rf", "bash -c 'rm -rf "+other+"'", "sh -c 'cd .. && rm -rf two'", `echo "rm -rf `+other+`" | sh`, "echo 'rm -rf "+other+"' > x.sh; sh x.sh", "echo 'rm -rf "+other+"' |\nsh",
		"git worktree remove --force ../two", `rm "-rf" `+other, `r"m" -r"f" `+other, "r\\\nm -rf "+other, "rsync -a --delete build/ "+other, "rm -rf build; ln -s "+other+" l && ./x && rm -rf l",
		"powershell -Command 'Remove-Item -Recurse /tmp/x'", "rm -rf --no-preserve-root /",
	)
	x.in(x.copy, wire.Asks, true, "Remove-Item -Recurse -Force .GI*", "Remove-Item -Recurse -Force .GIT", "Remove-Item -Recurse $x", "Remove-Item -Recurse build,"+other, "Remove-Item -Recurse "+other, "Remove-Item -Recurse *; Remove-Item -Recurse "+other+"/*", "del -Recurse "+other, "rd "+other+" -Recurse", "Remove-Item -Recurse -Path:build", "Get-ChildItem | Remove-Item -Recurse", "cd "+other+"; Remove-Item -Recurse x", "cmd /c rd /s /q build", "Remove-Item -Recurse /tmp/x", "Remove-Item -Rec"+"urse ~/x")
}

// The folder that a cd in an earlier command left is where the next one runs.
func TestADeletionCountsWhereItRuns(t *testing.T) {
	x := newClearing(t)
	x.file(x.dir, ".workmate", "two", "x")
	inner := folder(t, x.dir, "sub", "client")
	x.LinkFolder(inner)
	x.file(x.copy, "sub", "client", "x")
	x.file(x.copy, "sub", "mine", "x")
	x.in(filepath.Join(x.dir, ".workmate"), wire.Asks, false, "rm -rf two", "rm -rf one")
	x.in(filepath.Join(x.dir, "sub"), wire.Asks, false, "rm -rf client", "rm -rf mine")
	x.in(filepath.Join(x.copy, "sub"), wire.Asks, false, "rm -rf client", "rm -rf client/x", "rm -rf .")
	x.in(filepath.Join(x.copy, "sub"), wire.Yes, false, "rm -rf mine")
	x.asks("rm -rf sub", "rm -rf sub/client")
	x.in("", wire.Yes, false, "rm -rf sub/mine", "cd sub && rm -rf mine") // it is where the session is
	x.asks("cd sub; rm -rf client", "cd sub && rm -rf *", "rm -rf s*", "rm -rf *", "find sub -name x -delete", "find . -name x -delete")
	x.in("", wire.Yes, true, "Remove-Item -Recurse sub/mine")
}

func TestTheWorkOfOthersIsNotDeleted(t *testing.T) {
	x := newClearing(t)
	// A repository that it made itself is its own, but not what makes the folder
	// its copy.
	x.file(x.copy, "clones", "a", ".git", "HEAD")
	x.file(x.copy, "deep", "clones", "b", ".git") // as in a copy
	x.file(x.copy, "bare", "c", "HEAD")
	folder(t, x.copy, "bare", "c", "objects")
	folder(t, x.copy, "bare", "c", "refs")
	x.file(x.copy, "clones", "a", "src", "x")
	x.goes("rm -rf clones", "rm -rf clones/a/src", "rm -rf deep", "rm -rf bare", "rm -rf clones/*")
	x.asks("rm -rf .git", "mv .git x", "cd clones && rm -rf ../.git")
	// The place of another session, wherever it is.
	folder(t, x.copy, "threads", "three")
	x.works.change("s3", func(w *work) {
		*w = work{Folder: x.dir, Dir: filepath.Join(x.copy, "threads", "three"), Account: "o", Place: wire.Direct}
	})
	x.asks("rm -rf threads", "rm -rf threads/three", "rm -rf threads/three/x")
	x.works.change("s3", func(w *work) { w.Dir = x.copy })
	x.asks("rm -rf build")
	x.works.drop("s3")
	x.goes("rm -rf build")
	// Without a copy, the folder is not only of the session.
	for _, dir := range []string{"", x.dir} {
		x.works.change("s", func(w *work) { w.Dir = dir })
		folder(t, x.dir, "build")
		x.in(x.dir, wire.Asks, false, "rm -rf build", "rm -rf "+slash(x.dir, "build"))
	}
}

func TestADeletionStopsAtALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs the right to make links")
	}
	x := newClearing(t)
	other := folder(t, x.home, "other")
	x.file(other, "sub", "x")
	x.file(x.copy, "build", "x")
	os.Symlink(other, filepath.Join(x.copy, "l"))
	os.Symlink(other, filepath.Join(x.copy, "build", "l"))
	os.Symlink("deep/x", filepath.Join(x.file(x.copy, "own", "deep", "x")[:len(slash(x.copy, "own"))], "l"))
	x.file(x.copy, "own", "deep", "y", "z")
	os.Symlink("deep/y", filepath.Join(x.copy, "own", "in"))
	os.Symlink("/bin/sh", filepath.Join(x.copy, "own", "sh"))
	x.goes("rm -rf own", "rm -rf own/in", "rm -rf own/*")
	x.asks("rm -rf l", "rm -rf build", "rm -rf build/*", "rm -rf l/", "rm -rf */sub", "rm -rf l/*", "find l/ -delete", "cd l; rm -rf sub", "./x; rm -rf l/sub", "rm -rf l/sub", "rm -rf build/l/sub", "rm -rf l/not-there", "cd "+slash(x.copy, "l")+" && rm -rf sub")
	x.in(other, wire.Asks, false, "rm -rf sub")
	x.in("", wire.Asks, true, "Remove-Item -Recurse "+slash(x.copy, "build"))
	// The copy itself is a link by now.
	os.Rename(x.copy, x.copy+"-old")
	os.Symlink(other, x.copy)
	x.asks("rm -rf sub", "rm -rf "+slash(x.copy, "sub"))
	os.Remove(x.copy)
	x.file(x.dir, "docs", "sub", "x") // also to a place with the same rules
	os.Symlink(filepath.Join(x.dir, "docs"), x.copy)
	x.asks("rm -rf sub", "rm -rf "+slash(x.copy, "sub"))
}

// A copy or a linked folder among temporary files has its own rules, and not
// the one for those. On Windows the home of each test is there.
func TestACopyAmongTemporaryFilesHasItsOwnRules(t *testing.T) {
	x := newClearing(t)
	setTemp(t, x.home)
	inner := folder(t, x.dir, "sub", "client")
	x.LinkFolder(inner)
	for _, top := range []string{x.dir, x.copy, filepath.Join(x.dir, ".workmate", "two")} {
		x.file(top, "src", "x")
		x.file(top, "build", "x")
		x.file(top, "sub", "client", "x")
	}
	x.file(x.home, "try", "x")
	dir, own := slash(x.dir), slash(x.copy)
	for _, power := range []bool{false, true} {
		remove := "rm -rf "
		if power {
			remove = "Remove-Item -Recurse -Force "
		}
		x.in("", wire.Yes, power, remove+"build", remove+"src", remove+own+"/src", remove+slash(x.home, "try"))
		x.in("", wire.Asks, power, remove+".git", remove+own, remove+own+"/.git", remove+"sub/client", remove+"../two/build", remove+dir, remove+dir+"/src", remove+dir+"/build", remove+dir+"/.workmate", remove+dir+"/not-there", remove+slash(x.home), remove+slash(x.home)+"/*")
	}
	x.works.change("s", func(w *work) { w.Dir = "" })
	for _, power := range []bool{false, true} {
		remove := "rm -rf "
		if power {
			remove = "Remove-Item -Recurse -Force "
		}
		// It is not in git, so nothing says that build can be made again.
		x.in("", wire.Asks, power, remove+"src", remove+dir+"/src", remove+"build", remove+".workmate/two", remove+own+"/build", remove+"sub/client", remove+dir)
		x.in("", wire.Yes, power, remove+slash(x.home, "try"))
	}
}

// Some systems take other names for the same, and then a name does not say what
// it is about.
func TestANameIsAsOnTheDisk(t *testing.T) {
	x := newClearing(t)
	x.file(x.copy, "build", "x")
	if _, err := os.Lstat(filepath.Join(x.copy, "BUILD")); err != nil {
		t.Skip("here a capital is another name")
	}
	x.file(x.copy, "sub", "client", "x")
	x.file(x.dir, "src", "x")
	x.file(x.dir, ".workmate", "two", "x")
	x.LinkFolder(folder(t, x.dir, "sub", "client"))
	x.goes("rm -rf build", "rm -rf BUILD", "rm -rf Build/x")
	x.in(x.copy, wire.Yes, true, "Remove-Item -Recurse -Force BUILD")
	x.asks("rm -rf .GIT", "mv .Git x", "rm -rf SUB/Client", "rm -rf ../TWO")
	x.in(x.copy, wire.Asks, true, "Remove-Item -Recurse -Force .GIT", "Rename-Item .Git x", "Remove-Item -Recurse Sub/CLIENT")
	// In the linked folder itself, also for the copy of another session.
	x.file(x.dir, ".workmate", "two", "build", "x")
	x.works.change("s", func(w *work) { w.Dir = "" })
	x.in("", wire.Asks, false, "rm -rf SRC", "rm -rf .WORKMATE/two", "rm -rf .WORKMATE/two/build")
	x.in("", wire.Asks, true, "Remove-Item -Recurse SRC", "Remove-Item -Recurse .WORKMATE/two")
	x.works.change("s3", func(w *work) {
		*w = work{Folder: x.dir, Dir: filepath.Join(x.dir, ".workmate", "two"), Account: "o", Place: wire.Direct}
	})
	x.in("", wire.Asks, false, "rm -rf .WORKMATE/two", "rm -rf .WORKMATE/Two/x")
}

// All copies of a repository share its stashes and its branches.
func TestWhatCopiesShareAsks(t *testing.T) {
	x := newClearing(t)
	for _, dir := range []string{x.copy, ""} {
		x.works.change("s", func(w *work) { w.Dir = dir })
		for _, power := range []bool{false, true} {
			x.in("", wire.Asks, power, "git stash drop", "git stash clear", "git branch -D x", "git branch --delete --force x", "git branch -df x", "git branch -f -d x", "git -C sub branch -D x", "git.exe stash drop", "npm test; git branch -D x", "git update-ref -d refs/heads/x")
			x.in("", wire.Yes, power, "git branch -d x", "git branch --list", "git stash", "git stash pop")
		}
	}
	x.works.change("s", func(w *work) { w.Dir = x.copy })
	x.goes("git commit -m 'git stash drop and git branch -D x ask'", "rg 'git stash drop' .")
	x.asks("bash -c 'git branch -D x'", "git branch | xargs git branch -D", "if x; then git stash drop; fi", "$(git stash drop)", "BRANCH=x; git branch -D $BRANCH")
	x.goes("BRANCH=main mvn -DskipTests package")
}

// Without its .git a copy is a part of the linked folder.
func TestTheGitOfACopyStays(t *testing.T) {
	x := newClearing(t)
	x.file(x.copy, "clone", ".git", "HEAD")
	x.asks("rm .git", "rm -rf .git", "mv .git x", "mv ./.git x", "cd clone; mv ../.git x", "bash -c 'mv .git x'", "powershell -Command 'Rename-Item .git x'", "rm -rf **/.g*", "rm -rf .g*", "rm $x .git")
	x.goes("rm -rf clone", "mv clone/.git x", "rm .gitignore", "mv .github x", "rm -f .git/index.lock", "rm $x")
	x.in(x.copy, wire.Asks, true, "Remove-Item .git", "Remove-Item -Force .GIT*", "del .git", "ri -LiteralPath .git", "Rename-Item .git x", "Rename-Item -Path .git -NewName x", "ren .git x", "rni ./.git x", "Move-Item .git x", "mi .git x", "npm test; if ($y) { Rename-Item .git x }")
	x.in(x.copy, wire.Yes, true, "Remove-Item .gitignore", "Rename-Item clone x", "Remove-Item -Recurse -Force clone/.git")
}

// What comes from elsewhere, or a link to it, does not go with a deletion.
func TestWhatWasMovedAsks(t *testing.T) {
	x := newClearing(t)
	other := slash(folder(t, x.home, "other"))
	x.file(other, "sub", "x")
	x.file(x.copy, "build", "x")
	x.asks("mv "+other+" build; rm -rf build", "mv "+other+" build/a && rm -rf build", "mv "+other+" . && rm -rf other", "ln -s "+other+" l; rm -rf l/sub", "env ln -s "+other+" l; rm -rf l/sub", "mv $x build; rm -rf build")
	x.goes("mv "+other+" a; rm -rf build", "mv build dist && rm -rf dist", "mv build/x y && rm -rf build", "ln -s build l && rm -rf l", "rm -rf build && mv "+other+" build")
	x.in(x.copy, wire.Asks, true, "Move-Item "+other+" build; Remove-Item -Recurse build", "New-Item -ItemType Junction -Path l -Target "+other+"; Remove-Item -Recurse l/sub")
	x.in(x.copy, wire.Yes, true, "Get-ChildItem build | Remove-Item -Recurse", "Get-ChildItem -Recurse -Filter x | Remove-Item -Recurse")
	x.in(x.copy, wire.Asks, true, "Get-ChildItem -Force | Remove-Item -Recurse", "Get-ChildItem "+other+" | Remove-Item -Recurse", "x | Remove-Item -Recurse")
}

// In the linked folder itself only what programs make goes, and only if git says
// that it is nothing else.
func TestMadeFoldersInTheLinkedFolder(t *testing.T) {
	x := newClearing(t)
	x.works.change("s", func(w *work) { w.Dir = "" })
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", x.dir, "-c", "user.name=x", "-c", "user.email=x@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	in := func(want string, commands ...string) { t.Helper(); x.in(x.dir, want, false, commands...) }
	x.file(x.dir, "build", "a", "x")
	in(wire.Asks, "rm -rf build") // no repository
	run("init", "-q")
	in(wire.Asks, "rm -rf build") // not ignored
	if err := os.WriteFile(filepath.Join(x.dir, ".gitignore"), []byte("build/\nnode_modules/\ndist/\nnotes/\ntmp/\nout/\n.cache/\n.venv/\n.workmate/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	x.file(x.dir, "web", "node_modules", "a", "x")
	x.file(x.dir, "dist", "held", "x")
	run("add", "-f", "dist/held/x")
	x.file(x.dir, "notes", "x")
	x.file(x.dir, "src", "x")
	x.file(x.dir, "x.log")
	x.file(x.dir, ".gitmodules")
	x.file(x.dir, "lib", "build", "clone", ".git", "HEAD")
	for _, name := range []string{"tmp", "out", ".cache", ".venv"} {
		x.file(x.dir, name, "x")
	}
	in(wire.Yes, "rm -rf build", "rm -rf build/*", "rm -rf build/a", "npm run build && rm -rf build", "rm -rf web/node_modules && npm ci", "cd web && rm -rf node_modules", "rm -rf tmp out .cache .venv", "rm -rf src/x", "rm -rf src/x x.log", "rm -rf *.log src/*", "for f in src/x x.log; do rm -rf $f; done", "git rm -r src", "git rm -r --cached src", "git rm src/x", "rm -rf not-there", "mkdir try && rm -rf try", "rm -rf dist/not-there")
	x.in(x.dir, wire.Yes, true, "Remove-Item -Recurse -Force build")
	in(wire.Asks, "rm -rf dist", "rm -rf dist/held", "rm -rf notes", "rm -rf src", "rm -rf web", "rm -rf build src", "rm -rf *", "rm -rf lib/build", "rm -rf .git", "rm -rf .workmate", "rm -rf .", "git clean -fdX", "git reset --hard", "git rm -rf src", "git rm -r --force src", "find . -name build -delete",
		"mv src build && rm -rf build", "mv src x && rm -rf x", "rm -rf x.log .gitmodules", "rm -rf .gitmodules x.log", "rm -rf x.log src", "for f in .gitmodules x.log; do rm -rf $f; done", "git -C /opt/x rm -r y", "git branch -D x", "git stash drop")
	x.LinkFolder(folder(t, x.dir, "build", "client"))
	in(wire.Asks, "rm -rf build", "rm -rf build/client")
	// From its own copy that folder is outside.
	x.works.change("s", func(w *work) { w.Dir = x.copy })
	x.asks("rm -rf "+slash(x.dir, "web", "node_modules"), "cd "+slash(x.dir)+" && rm -rf web/node_modules")
}

// What is said or written is no command.
func TestATextIsNoCommand(t *testing.T) {
	x := newClearing(t)
	other := slash(folder(t, x.home, "other"))
	text := "<<'E'\nMove the rest\nmv " + other + " x\nrm -rf " + other + "\ngit stash drop\nE"
	x.goes("git commit -F - "+text, "git commit -m 'Move "+other+", no rm -rf "+other+"'", "git commit -m \"$(cat "+text+"\n)\"", "gh pr create --title x --body-file - "+text, "cat > notes.md "+text, "rm f\nls -r", "mi "+other+" x")
	x.asks("bash "+text, "cat "+text[:len("<<'E'")]+" | sh"+text[len("<<'E'"):], "cat > x.sh "+text+"\nsh x.sh", "python3 - <<'E'\nimport shutil\nshutil.rmtree('x')\nE", `rg "rm -rf `+other+`" . | sh`, "echo $(rm -rf "+other+")")
	x.goes(`rg -n "rm -rf" .`, `rg -n "rm -rf `+other+`" . | head | sort`)
}

// If a look takes too long, it asks.
func TestALookHasLimits(t *testing.T) {
	x := newClearing(t)
	x.file(x.copy, "build", "a", "b")
	long := longSeen
	t.Cleanup(func() { longSeen = long })
	x.goes("rm -rf build/*")
	longSeen = -1
	x.asks("rm -rf build/*")
}

// Also a long command is judged at once.
func TestALongCommandIsNoBurden(t *testing.T) {
	x := newClearing(t)
	x.file(x.copy, "build", "x")
	start := time.Now()
	x.goes("rm -rf build | cat"+strings.Repeat(" | cat", 2500), "rm -rf build"+strings.Repeat(" && ls", 2500), "rm -rf build; "+strings.Repeat("(", 500)+"ls"+strings.Repeat(")", 500))
	x.asks("echo rm -rf /x" + strings.Repeat(" | cat", 2500) + " | sh")
	x.in("", wire.Yes, true, "Remove-Item -Recurse build"+strings.Repeat(" | x", 2500))
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("it took %s", took)
	}
}
