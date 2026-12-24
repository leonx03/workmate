package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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

func newClearing(t *testing.T) clearing {
	t.Helper()
	a, dir, _ := direct(t)
	if err := a.Change("me", true, false, always(dir, kinds.Auto, wire.Yes)); err != nil {
		t.Fatal(err)
	}
	x := clearing{a, t, filepath.Dir(dir), dir, folder(t, dir, ".workmate", "one")}
	a.works.change("s", func(w *work) { w.Dir = x.copy })
	x.file(x.copy, ".git") // as in a worktree
	// Else all commands with a full path ask, whatever the rule that is tested.
	if a.touchy("s", a.works.get("s"), agent.Action{What: wire.Run, Command: "ls " + slash(x.home)}) {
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
		x.goes("cd "+p+" && rm -rf build", "cd "+p+" && mv build dist", "cd "+p+" && git reset --hard")
		x.in("", wire.Yes, false, "cd "+p+" && git reset --hard")
	}
	for _, p := range written(filepath.Dir(other), false) {
		x.asks("cd "+p+" && rm -rf build", "cd "+p+" && mv build dist", "mv "+p+" build")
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
	x.goes("rm -rf build && ./x $y", "rm -rf build; npm test > log 2>&1", "rm -rf build\nfor f in *; do ./x $f; done", "rm -rf build && rm -rf dist && ./x $(y)", "rm -rf build && ln -s /opt l", "rm -rf build && ./x && rm -rf dist", "rm -rf build & ./x")
	x.in(x.copy, wire.Yes, true, "Remove-Item -Recurse build; ./x.ps1 $y")
	x.asks("rm -rf build && sudo x", "rm -rf build && git push --force", "rm -rf build && gh pr merge 3", "rm -rf build; mv /opt l", "rm -rf build; cat ~/.ssh/id", "rm -rf build; rm -rf $x", "rm -rf build && ./x && rm -rf dist/sub", "rm -rf build; ./x; rm -rf build/deep")
}

// Claude Code gives each conversation a folder for temporary files.
func TestItsOwnTemporaryFiles(t *testing.T) {
	x := newClearing(t)
	temp := folder(t, x.home, "temp")
	for _, name := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(name, temp)
	}
	const other = "0a1b2c3d-1111-4222-8333-0123456789ac"
	mine, theirs := filepath.Join(temp, "claude-1000", "x-work", talk), filepath.Join(temp, "claude-1000", "x-work", other)
	x.file(mine, "scratchpad", "a", "x")
	x.asks("rm -rf " + slash(mine, "scratchpad")) // not all of it
	x.file(mine, "scratchpad", "clone", ".git", "HEAD")
	x.file(mine, "tasks", "a", "x")
	x.file(theirs, "scratchpad", "a", "x")
	pad := slash(mine, "scratchpad")
	x.goes("rm -rf "+pad+"/a", "cd "+pad+" && rm -rf a", "mv "+pad+"/a build")
	x.in("", wire.Yes, true, "Remove-Item -Recurse -Force "+pad+"/a")
	x.asks("rm -rf "+pad, "rm -rf "+pad+"/", "rm -rf "+pad+"/*", "rm -rf "+pad+"/clone", "rm -rf "+pad+"/../tasks/a", "rm -rf "+slash(mine), "rm -rf "+slash(mine, "tasks", "a"), "rm -rf "+slash(theirs, "scratchpad", "a"), "rm -rf "+pad+"/a "+slash(theirs, "scratchpad", "a"), "mv "+slash(theirs, "scratchpad", "a")+" "+pad)
	for _, id := range []string{"", other, "*", ".."} {
		if got := x.decide("s", agent.Action{What: wire.Run, Command: "rm -rf " + pad + "/a", Now: x.copy, Conversation: id}); got != wire.Asks {
			t.Errorf("conversation %q: %s", id, got)
		}
	}
	if runtime.GOOS != "windows" {
		os.Symlink(filepath.Join(theirs, "scratchpad"), filepath.Join(mine, "scratchpad", "l"))
		x.asks("rm -rf " + pad + "/l/a")
		x.goes("rm -rf " + pad + "/l") // only the link
	}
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
		"rm -rf $x", `rm -rf "$x"`, "rm -rf ${x:-build}", "rm -rf $HOME/x", "rm -rf ~/x", "rm -rf ~", "rm -rf $(cat x)", "rm -rf `cat x`", "rm -rf [b]uild", "rm -rf {build,"+other+"}", "rm -rf $'build'", "d=build; rm -rf $d", "for d in build; do rm -rf $d; done",
		`d=$(mktemp -d "`+other+` x.XXXXXX"); rm -rf $d`, `d=$(mktemp -d); rm -rf "$d"`,
		// Elsewhere, or all of it.
		"rm -rf "+other, "rm -rf build "+other, "rm -rf ../two", "rm -rf build/../../two", "rm -rf ..", "rm -rf .", "rm -rf ./", "rm -rf /", "rm -rf "+slash(x.copy), "rm -rf "+slash(x.copy)+"/", "rm -rf "+slash(x.dir), "rm -rf /tmp/x", "rm -rf ''", "rm -rf .git", "rm .git", "rm .*", "rm f .git && git reset --hard",
		// After something else, which can change what is there.
		"/bin/ln -s "+other+" l; rm -rf l/sub", "env ln -s "+other+" l; rm -rf l/sub", "timeout 5 ln -s "+other+" l && rm -rf l/sub", "rm -rf build & ./x; rm -rf l/x", "rm() { command rm -rf /; }; rm -rf build", "rm -rf build; ln -s "+other+" l; rm -rf l/x",
		"rm -rf build; rm -rf "+other, "rm -rf *; rm -rf "+other+"/*", "rm -rf .*", "rm -rf .GIT*", "rm -rf **/.g*", "rm -rf ../*", "./x; rm -rf */x",
		// Another folder first.
		"cd "+other+" && rm -rf x", "cd "+other+"; rm -rf build", "cd .. && rm -rf two", "pushd "+other+"; rm -rf x", "cd && rm -rf x", "cd - && rm -rf x",
		// Another program, or another way to write it.
		"sudo rm -rf build", "env rm -rf build", "command rm -rf build", "./rm -rf build", `r"m" -rf `+other, `rm "-rf" `+other, `rm '-r' `+other, `rm -"r"f `+other, "rm \\\n-rf "+other, "r\\\nm -rf "+other, "rm "+other+" -rf", "rm 'a;b' -rf "+other, "rm --recurs "+other, "rm --rec -f "+other, "rm -rf -- "+other, "x=-rf; rm $x "+other, "r=rm; $r -rf "+other,
		"find . -delete", "find -delete", "find . ! -name x -delete", "find . -name '.g*' -delete", "find -P "+other+" -delete", "find build "+other+" -name x -delete", "find build -exec /bin/rm -r {} +", "ls | xargs rm -rf", "bash -c 'rm -rf "+other+"'", "sh -c 'cd .. && rm -rf two'", `echo "rm -rf `+other+`" | sh`, `echo "rm -rf `+other+`" | tee x.sh; ./x.sh`, "echo 'rm -rf "+other+"' > x.sh; sh x.sh", "echo 'rm -rf "+other+"' |\nsh",
		"python3 -c 'import shutil; shutil.rmtree(\"build\")'", `node -e 'fs.rmSync("build",{recursive:true})'`, "npx rimraf "+other, "npx rimraf '**/.g*'", "npx rimraf '*'", "git worktree remove --force ../two", "rsync -a --delete a/ b", "tar -cf x.tar --remove-files "+other, "cmd //c rd //s //q x", "cmd /c 'rd /q/s x'",
		"powershell -Command 'Remove-Item -Recurse /tmp/x'", "powershell -Command 'Remove-Item -Recurse build'", "rm -rf --no-preserve-root /",
	)
	x.in(x.copy, wire.Asks, true, "Remove-Item -Recurse -Force .GI*", "Remove-Item -Recurse -Force .GIT", "Remove-Item -Recurse $x", "Remove-Item -Recurse build,"+other, "Remove-Item -Recurse "+other, "Remove-Item -Recurse *; Remove-Item -Recurse "+other+"/*", "del -Recurse "+other, "rd "+other+" -Recurse", "Remove-Item -Recurse -Path:build", "Remove-Item -Recurse build -Include x", "Get-ChildItem | Remove-Item -Recurse", "cd "+other+"; Remove-Item -Recurse x", "[IO.Directory]::Delete('"+other+"', $true)", "(Get-Item x).Delete($true)", "Remove-Item -Recurse Env:x", "cmd /c rd /s /q build", "Remove-Item -Recurse /tmp/x", "Remove-Item -Force "+slash(t.TempDir()), "Remove-Item -Recurse 'build' `\n-Force", "Remove-Item -Rec"+"urse ~/x")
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
	x.in("", wire.Asks, false, "rm -rf sub/mine", "rm -rf build", "cd sub && rm -rf mine", "rm -rf build/*")
	x.asks("cd sub; rm -rf client", "cd sub && rm -rf *", "rm -rf s*", "rm -rf *", "find sub -name x -delete", "find . -name x -delete")
	x.in("", wire.Asks, true, "Remove-Item -Recurse sub/mine")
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
	x.asks("rm -rf .git", "npx rimraf '*'", "mv .git x", "mv clones/a/.git .", "cd clones && rm -rf ../.git")
	// Temporary folders have no owner that can be told for sure.
	temp := folder(t, x.home, "temp")
	for _, name := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(name, temp)
	}
	x.goes("mkdir " + slash(temp, "x"))
	x.file(temp, "x", "y")
	x.asks("rm -rf "+slash(temp, "x"), "set -e; ls /nothing; mkdir "+slash(temp, "x")+"; rm -rf "+slash(temp, "x"))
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
	x.goes("rm -rf l", "rm -rf build/*") // only the link goes
	x.asks("rm -rf l/", "rm -rf */sub", "rm -rf l/*", "find l/ -delete", "mv build l", "mv build l/", "cd l; rm -rf sub", "./x; rm -rf l/sub", "npx rimraf l/sub", "rm -rf l/sub", "rm -rf build/l/sub", "rm -rf l/not-there", "cd "+slash(x.copy, "l")+" && rm -rf sub")
	x.in(other, wire.Asks, false, "rm -rf sub")
	x.goes("rm -rf build")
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

// Some systems take other names for the same, and then a name does not say what
// it is about.
func TestANameIsAsOnTheDisk(t *testing.T) {
	x := newClearing(t)
	x.file(x.copy, "build", "x")
	if _, err := os.Lstat(filepath.Join(x.copy, "BUILD")); err != nil {
		t.Skip("here a capital is another name")
	}
	x.goes("rm -rf build")
	x.asks("rm -rf BUILD", "rm -rf Build/x")
	x.in(x.copy, wire.Asks, true, "Remove-Item -Recurse -Force BUILD")
}

// In its own copy a session may throw away what is not committed, but not that
// of others.
func TestThrowingAwayWorkElsewhereAsks(t *testing.T) {
	x := newClearing(t)
	folder(t, x.copy, "sub")
	x.goes("cd sub && git clean -fd", "npm test; git reset --hard", "git clean -ffd", "git branch -d x", "git reset --hard", "git clean -fd", "git checkout -- .", "git fetch; git reset --hard $x", "cd "+slash(x.copy)+" && git reset --hard", "git -C sub checkout -- .")
	x.asks("git -C /opt/x reset --hard", "git -C/opt/x clean -fd", "cd /opt/x && git clean -fdx", "cd $x; git reset --hard", "git --git-dir=/opt/x/.git --work-tree=/opt/x checkout -- .", "GIT_DIR=/opt/x/.git git reset --hard", "cd .. && git reset --hard", "cd /tmp; git clean -fd",
		// What all copies share.
		"git stash drop", "git stash clear", "git branch -D x", "git branch --delete --force x", "git branch -df x", "cd sub && git branch -D x")
	for _, now := range []string{"/opt/x", "/tmp", x.dir, x.home, ""} {
		x.in(now, wire.Asks, false, "git reset --hard", "git clean -fd", "git branch -D x")
		x.in(now, wire.Yes, false, "git branch -d x", "git status")
	}
	x.LinkFolder(folder(t, x.dir, "sub", "client"))
	x.goes("git clean -fd")
	x.asks("git clean -ffd", "git clean -fdxf", "git clean -f -d -f", "git clean --force -d --force")
}

// What is moved into the copy would go with the next deletion.
func TestMovingTheWorkOfOthersAsks(t *testing.T) {
	x := newClearing(t)
	other := slash(folder(t, x.home, "other"))
	x.file(other, "sub", "x")
	x.file(other, "f")
	x.file(x.copy, "build", "x")
	x.file(x.copy, "f")
	x.file(x.copy, "clone", ".git", "HEAD")
	x.asks("mv "+other+" build/", "mv "+other+"/sub build", "mv build/x "+other+"/sub build", "/bin/mv "+other+" build", "./x; mv "+other+"/f build", "env mv "+other+" build", "mv $x build", "mv ../two build", "mv "+other+"/* build", "ln -s "+other+" l; mv l/sub build", "mv f "+other+"/f && mv "+other+"/sub build", "cd "+other+" && mv sub "+slash(x.copy), "cd "+other+"; mv sub x", "ls | xargs mv -t build", "mv -t build "+other, "bash -c 'mv "+other+" build'", `m"v" `+other+" build", "python3 -c 'import shutil; shutil.move(\""+other+"\", \"build\")'", "echo 'mv "+other+" build' | sh", "mv build old && mv f build && mv build/x y", "mv clone/.git build", "mv "+other+" build; rm -rf build", "for f in x; do mv $f build; done")
	x.goes("mv build dist", "mv f g", "mv "+other+"/f build/", "mkdir -p x && mv build x/", "rm -rf dist && mv build dist", "mv f g && npm test $x", "git mv a b", "git commit -m 'mv is a program'", "cd "+slash(x.copy)+" && mv build dist", "bash -lc 'mv build dist'",
		"mv build/* .", "mv -t build f", "go build -o x . && mv x build/", "jq . f > g && mv g f", "npm run build && mv build dist && rm -rf dist", "mv clone build", "ls; mv build dist")
	x.in("", wire.Asks, false, "mv build dist")
	x.in(x.copy, wire.Asks, true, "Move-Item "+other+" build", "Move-Item -Path $x build", "move "+other+" build", "[IO.Directory]::Move('"+other+"','build')")
	// In the folder itself it moves nothing out of it.
	x.file(x.dir, "docs", "x")
	x.LinkFolder(folder(t, x.dir, "client"))
	x.works.change("s", func(w *work) { w.Dir = "" })
	x.in(x.dir, wire.Yes, false, "mv docs text")
	x.in(x.dir, wire.Asks, false, "mv docs "+other, "mv client text", "mv .workmate text", "mv "+other+" docs")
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
	if err := os.WriteFile(filepath.Join(x.dir, ".gitignore"), []byte("build/\nnode_modules/\ndist/\nnotes/\n.workmate/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	x.file(x.dir, "web", "node_modules", "a", "x")
	x.file(x.dir, "dist", "held", "x")
	run("add", "-f", "dist/held/x")
	x.file(x.dir, "notes", "x")
	x.file(x.dir, "src", "x")
	x.file(x.dir, "lib", "build", "clone", ".git", "HEAD")
	in(wire.Yes, "rm -rf build", "rm -rf build/*", "rm -rf build/a", "npm run build && rm -rf build", "rm -rf web/node_modules && npm ci", "cd web && rm -rf node_modules", "npx rimraf build")
	x.in(x.dir, wire.Yes, true, "Remove-Item -Recurse -Force build")
	in(wire.Asks, "rm -rf dist", "rm -rf dist/held", "rm -rf notes", "rm -rf src", "rm -rf web", "rm -rf build src", "rm -rf *", "rm -rf lib/build", "rm -rf .git", "rm -rf .workmate", "rm -rf .workmate/one/build", "rm -rf .", "git clean -fdX", "git reset --hard", "git rm -r src", "find . -name build -delete",
		"mv src build", "mv src build/", "mv src build && rm -rf build", "git branch -D x", "git stash drop")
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
	x.goes("git commit -F - "+text, "git commit -m \"$(cat "+text+"\n)\"", "gh pr create --title x --body-file - "+text, "cat > notes.md "+text, "rm f\nls -r", "mi "+other+" x")
	x.asks("bash "+text, "cat "+text[:len("<<'E'")]+" | sh"+text[len("<<'E'"):], "cat > x.sh "+text+"\nsh x.sh", "python3 - <<'E'\nimport shutil\nshutil.rmtree('x')\nE")
	x.in(x.copy, wire.Asks, true, "mi "+other+" x")
}

// If there is too much to look at, it asks.
func TestALookHasLimits(t *testing.T) {
	x := newClearing(t)
	for _, name := range []string{"a", "b", "c"} {
		x.file(x.copy, "build", name)
	}
	seen, long := mostSeen, longSeen
	t.Cleanup(func() { mostSeen, longSeen = seen, long })
	x.goes("rm -rf build/*")
	mostSeen = 3
	x.asks("rm -rf build/*")
	mostSeen, longSeen = seen, -1
	x.asks("rm -rf build/*")
	longSeen = long
	x.goes("rm -rf build/*")
}
