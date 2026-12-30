package box

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
)

// What a person takes out of a private thread is read here: see "Taking something out" in the plan.
//
// It is read as a command of the thread itself could read it. So nothing comes along that the thread
// could not have put in a file, and never what its agent keeps. Whatever comes out is of the other side
// of the wall, and who reads it does not trust it.

var (
	// ErrNoFile says that a file is gone, or is a link, a folder, a pipe or the like.
	ErrNoFile = errors.New("this file is not there any more, or it is not a plain file")
	// ErrNoCommits says that the thread has no repository with a commit in its own folder.
	ErrNoCommits = errors.New("there are no commits in the folder where this thread works. You can ask it to make them there")
	// ErrLarge says that there is more than Workmate takes out at once.
	ErrLarge = errors.New("this is more than the 100 MB that Workmate takes out at once")
	// ErrNotRead is all else. What went wrong can have a name in it, so it does not say that.
	ErrNotRead = errors.New("the sandbox of this thread could not be read now; try it again in a moment")
)

// Each of these is one fixed word for Docker. How they end says why, as their words are not passed on.
const (
	noFile    = 3
	noCommits = 4

	// listOut names all plain files, each with its size and when it was written. Find follows no link.
	listOut = `cd /work && { find . -xdev -name .git -prune -o -type f -printf '%s %T@ %P\0' 2>/dev/null | head -c 8000000; exit 0; }`

	// fileOut opens one step by step, so that no link counts on the way, and does not wait for a pipe.
	fileOut = `import os, stat, sys
left = 100 * 1024 * 1024 + 1
try:
    *way, name = sys.stdin.buffer.read().split(b"/")
    at = os.open("/work", os.O_RDONLY | os.O_DIRECTORY)
    disk = os.fstat(at).st_dev
    for x in way:
        at = os.open(x, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=at)
    f = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=at)
    is_ = os.fstat(f)
except (OSError, ValueError):
    sys.exit(3)
if not stat.S_ISREG(is_.st_mode) or is_.st_dev != disk:
    sys.exit(3)
while left > 0:
    b = os.read(f, min(left, 1 << 20))
    if not b:
        break
    left -= len(b)
    sys.stdout.buffer.write(b)
`

	// commitsOut gives the name of the last commit, and then each object that this leads to, as it is.
	commitsOut = `cd /work/thread 2>/dev/null || exit 4
export GIT_NO_REPLACE_OBJECTS=1 GIT_NO_LAZY_FETCH=1 GIT_OPTIONAL_LOCKS=0
g() { git -c safe.directory='*' -c core.fsmonitor=false "$@" 2>/dev/null; }
tip=$(g rev-parse --quiet --verify 'HEAD^{commit}') || exit 4
echo "$tip"; set -o pipefail
g rev-list --objects "$tip" | cut -d ' ' -f 1 | g cat-file --batch --buffer`
)

// ListOut writes the files of a private thread: for each its size, when it was written, its path under
// Work, and a zero.
func (b *Box) ListOut(ctx context.Context, to io.Writer) error {
	return b.out(ctx, "", 8<<20, to, "/bin/bash", "-c", listOut)
}

// FileOut writes what is in one file now, by its path under Work.
func (b *Box) FileOut(ctx context.Context, path string, to io.Writer) error {
	return b.out(ctx, path, MaxChosen, to, "/usr/bin/python3", "-I", "-c", fileOut)
}

// CommitsOut writes the commits of now, for git.ReadHistory.
func (b *Box) CommitsOut(ctx context.Context, to io.Writer) error {
	return b.out(ctx, "", MaxChosen, to, "/bin/bash", "-c", commitsOut)
}

func (b *Box) out(ctx context.Context, in string, most int64, to io.Writer, args ...string) error {
	if b.id == "" {
		return ErrNotRead // an ordinary session has other ways
	}
	c, err := b.Command(ctx, "/", args...)
	if err != nil {
		return ErrNotRead
	}
	l := &limited{w: to, left: most}
	c.Stdin, c.Stdout = strings.NewReader(in), l
	_, err = run(c, nil)
	bad := (*exec.ExitError)(nil)
	switch {
	case l.left < 0:
		return ErrLarge
	case err == nil:
		return nil
	case errors.As(err, &bad) && bad.ExitCode() == noFile:
		return ErrNoFile
	case errors.As(err, &bad) && bad.ExitCode() == noCommits:
		return ErrNoCommits
	}
	return ErrNotRead
}
