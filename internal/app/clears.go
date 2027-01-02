package app

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// longSeen is how long a look at the disk may take before a command goes on. If
// it takes longer, it asks.
var longSeen = 5 * time.Second

// A glance is one look at the disk, just before a command runs.
type glance struct {
	*App
	session string
	w       work
	act     agent.Action
	until   time.Time
	files   map[string]bool // the plain files that go from the linked folder
	odd     bool            // one of those has a protected name
}

// spares reports whether a command, directly on the computer, deletes nothing
// but what the session may delete without a question.
func (a *App) spares(session string, w work, act agent.Action) bool {
	at := kinds.Where{Power: act.Power, Dir: act.Dir, Now: act.Now, Temp: act.Temp}
	at.Home, _ = os.UserHomeDir()
	for _, d := range []string{w.Dir, w.Folder} {
		if at.Dir == "" {
			at.Dir = d
		}
	}
	at.Look = a.looks(w)
	at.Inside = a.nearby(a.rules(w), w, session, at.Dir)
	l := &glance{App: a, session: session, w: w, act: act, until: time.Now().Add(longSeen), files: map[string]bool{}}
	return kinds.Spares(act.Command, at, l.may)
}

// shared reports whether a session works in the linked folder itself, where
// others can work too.
func (w work) shared() bool { return w.Dir == "" || w.Dir == w.Folder }

func (l *glance) may(x kinds.Loss) bool {
	small := !x.Whole && !x.Kept // so that only the .git matters
	if x.Path == "" {
		return small && !x.From
	}
	real, err := l.realOf(l.w, filepath.Dir(x.Path))
	if err != nil {
		return small && !x.From
	}
	real = filepath.Join(real, filepath.Base(x.Path))
	st, err := os.Lstat(real)
	there := err == nil
	if there && !linked(st.Mode()) { // the name as it is on the disk
		if real, err = filepath.EvalSymlinks(real); err != nil {
			return false
		}
	}
	if small && !x.From {
		return !l.isCopy(real)
	}
	if x.All {
		return !slices.ContainsFunc(temps(), func(d string) bool {
			temp, err := filepath.EvalSymlinks(d)
			return err == nil && within(real, temp)
		})
	}
	root, ok := l.temporary(x.Path, real)
	if !ok {
		return false
	}
	made, stop := false, ""
	if root != "" {
		stop = ".workmate"
	} else {
		if made = l.w.shared(); !made && !noLinks(l.w.Folder, l.w.Dir) {
			return false
		}
		if root, err = filepath.EvalSymlinks(l.own()); err != nil {
			return false
		}
	}
	if x.From {
		return within(root, real)
	}
	switch {
	case !within(root, real) || l.kept(l.w, root, real) || l.others(l.session, root, real):
		return false
	case x.Kept:
		return true
	case x.Below != "" && !made: // so not the .git
		ok, err := filepath.Match(strings.ToLower(x.Below), ".git")
		return err == nil && !ok
	case real == root || l.isCopy(real):
		return false
	case made && x.After:
		return false
	case !there:
		return true
	case !noLinks(root, filepath.Dir(real)):
		return false
	case st.Mode().IsRegular():
		if made {
			rel, _ := filepath.Rel(root, real)
			l.files[real] = true
			l.odd = l.odd || slices.ContainsFunc(strings.Split(filepath.ToSlash(rel), "/"), protected)
		}
		return !l.odd || len(l.files) < 2
	}
	if made {
		return l.built(root, real) && l.walk(real, real, ".git")
	}
	return l.walk(root, real, stop)
}

func (l *glance) own() string {
	if l.w.shared() {
		return l.w.Folder
	}
	return l.w.Dir
}

// tmp is the folder for temporary files that all programs on Unix know.
var tmp = "/tmp"

// temps gives the folders for temporary files. For Git Bash on Windows, /tmp is
// that of the user, and the reader of commands knows that.
func temps() []string {
	if runtime.GOOS == "windows" {
		return []string{os.TempDir()}
	}
	return []string{os.TempDir(), tmp}
}

// temporary gives the folder for temporary files that something is in, or
// nothing if it has the rules of another place. It is not ok if it may not go:
// it holds such a folder, a link leads out of it, or it is of another session.
// Claude Code gives each conversation a folder there. Its path holds the name of
// that, which the program says and not the model.
func (l *glance) temporary(path, real string) (root string, ok bool) {
	for _, written := range temps() {
		temp, err := filepath.EvalSymlinks(written)
		if err != nil || filepath.Dir(temp) == temp {
			continue
		}
		if within(real, temp) {
			return "", false
		}
		if !within(temp, real) {
			if within(written, path) || within(temp, path) {
				return "", false
			}
			continue
		}
		if f := rights.Around(l.rules(l.w), real); f != nil && within(temp, f.Path) {
			continue
		}
		rel, _ := filepath.Rel(temp, real)
		names, at := strings.Split(filepath.ToSlash(rel), "/"), temp
		if strings.EqualFold(names[0], tempsName()) { // it holds those of all sessions, each with the rules of this one
			if len(names) < 3 || names[1] != l.session {
				return "", false
			}
			names, at = names[2:], filepath.Join(temp, names[0], names[1])
		}
		mine := len(names) > 2 && names[2] == l.act.Conversation && conversation.MatchString(names[2])
		if claudeTemp.MatchString(names[0]) && !mine || slices.ContainsFunc(names, isPlace) {
			return "", false
		}
		if root == "" || within(at, root) {
			root = at
		}
	}
	return root, true
}

// isPlace knows the folder where Workmate keeps the copies of sessions.
func isPlace(name string) bool { return strings.EqualFold(name, ".workmate") }

// isCopy reports whether something is or holds the .git of the folder where the
// session works. Without that, git would work in another folder.
func (l *glance) isCopy(real string) bool {
	dirs := []string{l.own()}
	for _, c := range l.w.Copies {
		dirs = append(dirs, c.Dir)
	}
	return slices.ContainsFunc(dirs, func(d string) bool {
		top, err := filepath.EvalSymlinks(d)
		return d != "" && err == nil && under(real, filepath.Join(top, ".git"))
	})
}

// walk looks at all that would go, until something is not good or it takes too
// long. On some systems a program can follow a link to a folder, so that may not
// lead out. A repository in what programs make can hold work, and so can a copy
// of a session among temporary files; stop is the name of those.
func (l *glance) walk(root, dir, stop string) bool {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case time.Now().After(l.until), strings.EqualFold(d.Name(), stop), linked(d.Type()) && leaves(root, p):
			return fs.ErrInvalid
		}
		return nil
	}) == nil
}

// leaves reports whether a link leads to a folder that is not in root.
func leaves(root, link string) bool {
	to, err := os.Readlink(link)
	if err != nil {
		return true
	}
	if !filepath.IsAbs(to) {
		to = filepath.Join(filepath.Dir(link), to)
	}
	if _, out := elsewhere(to); out {
		if _, all := elsewhere(root); !all {
			return true
		}
	}
	st, err := os.Stat(to)
	if err != nil || !st.IsDir() {
		return false
	}
	real, err := realPath(to)
	return err != nil || !within(root, real)
}

// isBuilt knows the folders that programs make, and can make again.
var isBuilt = regexp.MustCompile(`(?i)^(?:build|dist|out|target|bin|obj|tmp|node_modules|vendor|coverage|htmlcov|test-results|playwright-report|storybook-static|deriveddata|pods|__pycache__|venv|.*\.egg-info|` +
	`\.(?:venv|cache|next|nuxt|output|svelte-kit|astro|docusaurus|angular|vite|turbo|parcel-cache|nyc_output|expo|gradle|dart_tool|tox|nox|eggs|hypothesis|ipynb_checkpoints|pytest_cache|mypy_cache|ruff_cache|sass-cache|terraform))$`).MatchString

// built reports whether something in the linked folder is in such a folder, that
// git ignores and holds nothing of.
func (l *glance) built(root, real string) bool {
	rel, _ := filepath.Rel(root, real)
	names := strings.Split(filepath.ToSlash(rel), "/")
	i := slices.IndexFunc(names, isBuilt)
	if i < 0 || slices.ContainsFunc(names, protected) {
		return false
	}
	ctx, cancel := context.WithDeadline(context.Background(), l.until)
	defer cancel()
	return git.OnlyIgnored(ctx, filepath.Join(root, filepath.Join(names[:i+1]...)))
}

// noLinks reports whether there is no link on the way from one folder to one in
// it.
func noLinks(from, to string) bool {
	for at := to; at != from; at = filepath.Dir(at) {
		if st, err := os.Lstat(at); err != nil || linked(st.Mode()) || !within(from, at) {
			return false
		}
	}
	return true
}

// kept reports whether something in a folder of a session is closed, or has
// rules of its own: a linked folder in it, or the same place in a copy.
func (a *App) kept(w work, top, real string) bool {
	list, at := a.rules(w), allNames(real)
	if slices.ContainsFunc(a.closed(), func(c string) bool {
		return slices.ContainsFunc(at, func(name string) bool { return touch(c, name) })
	}) || never(list, real, w.Account, w.Real) {
		return true
	}
	from := []repoCopy{{Clone: w.Folder, Dir: w.Dir}}
	from = append(from, w.Copies...)
	for _, f := range list {
		if f.Path == w.Folder {
			continue
		}
		places := with([]string{f.Path}, ownNames(f.Path)...)
		for _, x := range from {
			if rel, err := filepath.Rel(x.Clone, f.Path); x.Dir != "" && err == nil && filepath.IsLocal(rel) {
				places = append(places, filepath.Join(x.Dir, rel))
			}
		}
		if slices.ContainsFunc(places, func(p string) bool { return under(real, p) || under(p, real) && !under(p, top) }) {
			return true
		}
	}
	rules := rulerOf(list)
	return !slices.Equal(rules.around(top), rules.around(real))
}

// others reports whether something holds, or is in, a place of another session.
func (a *App) others(session, top, real string) bool {
	return a.inApart(session, top, real) || a.inCopy(session, top, real)
}

// inApart is that for the folders of sessions without a linked one, by every name.
func (a *App) inApart(session, top, real string) bool {
	theirs := a.apartFolders(session)
	if len(theirs) == 0 {
		return false
	}
	in := func(dirs, paths []string) bool {
		return slices.ContainsFunc(paths, func(p string) bool { return shut(dirs, p) })
	}
	at, own := with([]string{real}, allNames(real)...), with([]string{top}, allNames(top)...)
	return slices.ContainsFunc(theirs, func(folder string) bool {
		names := with([]string{folder}, ownNames(folder)...)
		return in(at, names) || in(names, at) && (in(own, names) || !in(names, own)) // a person can link a folder in it
	})
}

func (a *App) inCopy(session, top, real string) bool {
	a.works.mu.Lock()
	defer a.works.mu.Unlock()
	for id, x := range a.works.all {
		if id == session || x.Place == wire.Sandbox {
			continue
		}
		places := []string{x.Dir}
		for _, c := range x.Copies {
			places = append(places, c.Dir)
		}
		if slices.ContainsFunc(places, func(p string) bool {
			return p != "" && (under(real, p) || under(p, real) && under(top, p))
		}) {
			return true
		}
	}
	return false
}

func touch(a, b string) bool { return under(a, b) || under(b, a) }
