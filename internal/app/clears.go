package app

import (
	"context"
	"errors"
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

// How much is looked through before a command goes on. If there is more, it
// asks.
var (
	mostSeen = 200000
	longSeen = 5 * time.Second
)

// A glance is one look at the disk, just before a command runs.
type glance struct {
	*App
	session string
	w       work
	act     agent.Action
	moved   []string // what an earlier step takes away or puts somewhere
	seen    int
	until   time.Time
}

// takesOthers reports whether a command deletes, moves or throws away something
// that is not surely the session's own, or if that cannot be told.
func (a *App) takesOthers(session string, w work, act agent.Action) bool {
	list, ok := kinds.Plan(act.Command, act.Now, act.Power)
	if !ok {
		return true
	}
	l := &glance{App: a, session: session, w: w, act: act, until: time.Now().Add(longSeen)}
	for _, x := range list {
		for _, dir := range x.Dirs {
			if !l.may(x, dir) {
				return true
			}
		}
	}
	return false
}

func (l *glance) may(x kinds.Act, dir string) bool {
	switch x.What {
	case kinds.Throw:
		return l.throws(x, dir)
	case kinds.Move:
		return l.moves(x, dir)
	}
	for _, f := range x.Files {
		raw, ok := kinds.Raw(dir, f.Text, l.act.Power)
		if !ok {
			return false
		}
		if x.Maybe && !x.Changed && isFile(raw) {
			continue
		}
		g, ok := l.ground(raw)
		if !ok {
			return false
		}
		list, ok := l.reach(g, raw, f.Glob, x)
		if !ok || slices.ContainsFunc(list, func(s spot) bool { return !l.deletes(g, s, x) }) {
			return false
		}
		for _, s := range list {
			l.moved = append(l.moved, s.real)
		}
	}
	return true
}

// throws reports whether work that is not committed may go: that of the
// session's own copy.
func (l *glance) throws(x kinds.Act, dir string) bool {
	if dir == "" || l.w.shared() || !l.copyIsReal() {
		return false
	}
	g, ok := l.ground(dir)
	if !ok || g.kind != ownCopy {
		return false
	}
	list, ok := l.reach(g, dir+"/.", false, x)
	if !ok || len(list) != 1 || x.Repos && l.ofOthers(g, g.root) {
		return false
	}
	for at := list[0].real; ; at = filepath.Dir(at) {
		if hasGit(at) {
			return true
		}
		if at == g.root {
			return false
		}
	}
}

func (l *glance) moves(x kinds.Act, dir string) bool {
	to, ok := kinds.Raw(dir, x.To.Text, l.act.Power)
	if !ok || x.To.Glob {
		return false
	}
	from := []string{}
	files := !x.Changed && !protected(filepath.Base(to))
	for _, f := range x.Files {
		raw, ok := kinds.Raw(dir, f.Text, l.act.Power)
		if !ok {
			return false
		}
		from = append(from, raw)
		files = files && !f.Glob && isFile(raw) && !protected(filepath.Base(raw))
	}
	if files { // as a file that is written there
		l.moved = append(l.moved, from...)
		l.moved = append(l.moved, to)
		return true
	}
	there, ok := l.ground(to)
	if !ok {
		return false
	}
	ends, ok := l.reach(there, to, false, x)
	if !ok || len(ends) != 1 || ends[0].link || slices.ContainsFunc(ends[0].names, protected) || !l.free(there, ends[0].real, true) ||
		there.kind == linkedFolder && slices.ContainsFunc(ends[0].names, isBuilt) { // it would go with what is made there
		return false
	}
	for i, f := range x.Files {
		g, ok := l.ground(from[i])
		if !ok || (g.kind == linkedFolder) != (there.kind == linkedFolder) || g.kind == linkedFolder && f.Glob {
			return false
		}
		list, ok := l.reach(g, from[i], f.Glob, x)
		if !ok {
			return false
		}
		for _, s := range list {
			if s.below != "" || len(s.names) == 0 || slices.ContainsFunc(s.names, protected) || !l.free(g, s.real, false) {
				return false
			}
			l.moved = append(l.moved, s.real)
		}
	}
	l.moved = append(l.moved, ends[0].real)
	return true
}

func touch(a, b string) bool { return under(a, b) || under(b, a) }

func isFile(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode().IsRegular()
}

// shared reports whether a session works in the linked folder itself, where
// others can work too.
func (w work) shared() bool { return w.Dir == "" || w.Dir == w.Folder }

// A ground is a folder where a session may take things away, each by its own
// rules.
type ground struct {
	kind  int
	dir   string // as it is known
	root  string // the same without links
	names []string
}

const (
	ownCopy      = iota // of the repository
	scratchpad          // of the conversation
	linkedFolder        // that others use too
)

// parts gives the names of a path below a folder, as they are written.
func parts(root, raw string) ([]string, bool) {
	top, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, false
	}
	raw = filepath.ToSlash(raw)
	for _, d := range []string{root, top} {
		d = strings.TrimSuffix(filepath.ToSlash(d), "/")
		if len(raw) >= len(d) && (raw[:len(d)] == d || runtime.GOOS == "windows" && strings.EqualFold(raw[:len(d)], d)) && (len(raw) == len(d) || raw[len(d)] == '/') {
			return strings.Split(raw[len(d):], "/"), true
		}
	}
	return nil, false
}

func (l *glance) ground(raw string) (ground, bool) {
	// Claude Code gives each conversation a folder for temporary files. Its path
	// holds the name of that, which the program says and not the model, so it is
	// of no other session.
	if conversation.MatchString(l.act.Conversation) {
		for _, temp := range []string{os.TempDir(), "/tmp"} {
			names, ok := parts(temp, raw)
			names = slices.DeleteFunc(names, func(s string) bool { return s == "" })
			if !ok || len(names) < 4 || !claudeTemp.MatchString(names[0]) || protected(names[1]) || names[1] == ".." || names[2] != l.act.Conversation || names[3] != "scratchpad" {
				continue
			}
			top, err := filepath.EvalSymlinks(temp)
			below := filepath.Join(names[:4]...)
			root := filepath.Join(top, below)
			return ground{scratchpad, filepath.Join(temp, below), root, names[4:]}, err == nil && noLinks(top, root) && rights.Around(l.Config().Folders, root) == nil
		}
	}
	if l.w.Place == wire.Sandbox {
		return ground{}, false
	}
	g := ground{kind: ownCopy, dir: l.w.Dir}
	if l.w.shared() {
		g.kind, g.dir = linkedFolder, l.w.Folder
	} else if !l.copyIsReal() {
		return g, false
	}
	names, ok := parts(g.dir, raw)
	top, err := filepath.EvalSymlinks(g.dir)
	g.root, g.names = top, names
	return g, ok && err == nil
}

// copyIsReal reports whether the own copy is still a folder in the linked one.
func (l *glance) copyIsReal() bool { return noLinks(l.w.Folder, l.w.Dir) }

// A spot is one place that a path can mean.
type spot struct {
	real  string
	names []string // below the ground
	link  bool     // it is a link, that would go itself
	below string   // not this, but what is somewhere below it with such a name
}

// reach follows a path from a ground, as a shell does. There can be no link on
// the way, nor something that can be a link by the time that it runs, and each
// name must be written as it is on the disk: some systems take others for the
// same.
func (l *glance) reach(g ground, raw string, glob bool, x kinds.Act) ([]spot, bool) {
	at := []spot{{real: g.root}}
	names := g.names
	through := strings.HasSuffix(filepath.ToSlash(raw), "/") || strings.HasSuffix(filepath.ToSlash(raw), "/.")
	names = slices.DeleteFunc(slices.Clone(names), func(s string) bool { return s == "" || s == "." })
	for i, name := range names {
		last := i == len(names)-1
		if glob && name == "**" {
			if x.Changed || slices.Contains(names, "..") || !l.walk(at, func(_ string, link bool) bool { return !link }) {
				return nil, false
			}
			for j := range at {
				at[j].below = names[len(names)-1]
			}
			return at, true
		}
		next := []spot{}
		for _, s := range at {
			list, ok := l.step(g, s, name, glob && strings.ContainsAny(name, "*?["), last, through, x)
			if !ok {
				return nil, false
			}
			next = append(next, list...)
		}
		at = next
	}
	return at, true
}

func (l *glance) step(g ground, s spot, name string, glob, last, through bool, x kinds.Act) ([]spot, bool) {
	if name == ".." {
		if st, err := os.Lstat(s.real); err != nil || !st.IsDir() || s.real == g.root {
			return nil, false
		}
		return []spot{{real: filepath.Dir(s.real), names: s.names[:len(s.names)-1]}}, true
	}
	all, err := os.ReadDir(s.real)
	if l.seen += len(all); l.seen > mostSeen || time.Now().After(l.until) {
		return nil, false
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		if st, err2 := os.Lstat(s.real); err2 != nil || st.IsDir() || x.Changed {
			return nil, false
		}
		return nil, true // there is nothing below a file
	}
	list := []string{name}
	if glob {
		if !last && x.Changed || strings.Contains(name, "[") || strings.Contains(name, `\`) {
			return nil, false
		}
		list = nil
		for _, d := range all {
			if fits(name, d.Name(), x.Hidden) {
				list = append(list, d.Name())
			}
		}
	}
	out := []spot{}
	for _, name := range list {
		n := spot{real: filepath.Join(s.real, name), names: append(slices.Clone(s.names), name)}
		st, err := os.Lstat(n.real)
		inside := !last || through // so a link counts for what it leads to
		switch {
		case inside && slices.ContainsFunc(l.moved, func(m string) bool { return under(m, n.real) }):
			return nil, false // it can be something else by then
		case errors.Is(err, fs.ErrNotExist):
			if inside && x.Changed {
				return nil, false
			}
		case err != nil, !slices.ContainsFunc(all, func(d os.DirEntry) bool { return d.Name() == name }):
			return nil, false
		case linked(st.Mode()):
			if n.link = true; inside || l.act.Power || runtime.GOOS == "windows" {
				return nil, false
			}
		}
		out = append(out, n)
	}
	return out, true
}

// fits reports whether a pattern can stand for a name. Some shells do not mind
// capitals.
func fits(pattern, name string, hidden bool) bool {
	if strings.HasPrefix(name, ".") && !strings.HasPrefix(pattern, ".") && !hidden {
		return false
	}
	ok, err := filepath.Match(strings.ToLower(pattern), strings.ToLower(name))
	return ok || err != nil
}

// walk looks at all that is in some folders, until something is not good or it
// takes too long.
func (l *glance) walk(at []spot, good func(path string, link bool) bool) bool {
	for _, s := range at {
		err := filepath.WalkDir(s.real, func(p string, d fs.DirEntry, err error) error {
			l.seen++
			switch {
			case errors.Is(err, fs.ErrNotExist) && p == s.real:
				return nil
			case err != nil:
				return err
			case l.seen > mostSeen || time.Now().After(l.until) || !good(p, linked(d.Type())):
				return fs.ErrInvalid
			}
			return nil
		})
		if err != nil {
			return false
		}
	}
	return true
}

// free reports whether a place is not of others: a linked folder with rules of
// its own, a closed place, or one of another session. For a place where
// something comes, the ground itself is free too.
func (l *glance) free(g ground, real string, to bool) bool {
	if to && real == g.root {
		return true
	}
	return !l.ofOthers(g, real) && !l.isCopy(g, real)
}

func (l *glance) ofOthers(g ground, real string) bool {
	rel, err := filepath.Rel(g.root, real)
	known := filepath.Join(g.dir, rel)
	return err != nil || l.kept(l.w, g.root, real) || l.others(l.session, g.root, real) ||
		g.dir != g.root && (l.kept(l.w, g.dir, known) || l.others(l.session, g.dir, known))
}

// isCopy reports whether something holds what makes a folder the session's copy.
// Without that, git would work in the linked folder.
func (l *glance) isCopy(g ground, real string) bool {
	if g.kind != ownCopy {
		return false
	}
	return real == g.root || touch(filepath.Join(g.root, ".git"), real) || slices.ContainsFunc(l.w.Copies, func(c repoCopy) bool {
		dir, err := filepath.EvalSymlinks(c.Dir)
		return err == nil && (under(real, dir) || touch(filepath.Join(dir, ".git"), real))
	})
}

func (l *glance) deletes(g ground, s spot, x kinds.Act) bool {
	power := l.act.Power || runtime.GOOS == "windows"
	names := x.Below
	if s.below != "" {
		names = []string{s.below}
	}
	whole := s.real == g.root
	if whole {
		// Only some names in it, and none that makes it what it is.
		own := []string{".git"}
		for _, c := range l.w.Copies {
			own = append(own, filepath.Base(c.Dir))
		}
		if g.kind != ownCopy || len(names) == 0 || slices.ContainsFunc(names, func(n string) bool {
			return strings.ContainsAny(n, `[\`) || slices.ContainsFunc(own, func(o string) bool { return fits(n, o, x.Hidden) })
		}) || l.ofOthers(g, g.root) {
			return false
		}
	} else if !l.free(g, s.real, false) {
		return false
	}
	if g.kind == ownCopy {
		// On Windows a program can follow a link in a folder that it deletes.
		return !power || l.walk([]spot{s}, func(p string, link bool) bool {
			if !link {
				return true
			}
			real, err := filepath.EvalSymlinks(p)
			return err == nil && within(g.root, real) && l.free(g, real, false)
		})
	}
	if slices.ContainsFunc(s.names, protected) || !l.walk([]spot{s}, func(p string, link bool) bool {
		name := strings.ToLower(filepath.Base(p))
		there := func(s string) bool { _, err := os.Lstat(filepath.Join(filepath.Dir(p), s)); return err == nil }
		return !(link && power || name == ".git" || name == ".workmate" || strings.HasPrefix(name, "git~") ||
			name == "objects" && there("HEAD") && there("refs")) // a repository without files
	}) {
		return false
	}
	return g.kind == scratchpad || l.built(g, s)
}

// isBuilt knows the folders that programs make, and can make again.
var isBuilt = regexp.MustCompile(`^(?:build|dist|target|node_modules|coverage|__pycache__|\.(?:next|nuxt|svelte-kit|turbo|parcel-cache|pytest_cache|mypy_cache|ruff_cache))$`).MatchString

// built reports whether something in the linked folder is in such a folder, that
// git ignores and holds nothing of.
func (l *glance) built(g ground, s spot) bool {
	i := slices.IndexFunc(s.names, isBuilt)
	if i < 0 || s.link {
		return false
	}
	dir := filepath.Join(g.root, filepath.Join(s.names[:i+1]...))
	ctx, cancel := context.WithDeadline(context.Background(), l.until)
	defer cancel()
	return git.OnlyIgnored(ctx, dir)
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
	list := a.Config().Folders
	if slices.ContainsFunc(a.closed(), func(c string) bool { return touch(c, real) }) || never(list, real, w.Account, w.Real) {
		return true
	}
	from := []repoCopy{{Clone: w.Folder, Dir: w.Dir}}
	from = append(from, w.Copies...)
	for _, f := range list {
		if f.Path == w.Folder {
			continue
		}
		places := []string{f.Path}
		for _, x := range from {
			if rel, err := filepath.Rel(x.Clone, f.Path); x.Dir != "" && err == nil && filepath.IsLocal(rel) {
				places = append(places, filepath.Join(x.Dir, rel))
			}
		}
		if slices.ContainsFunc(places, func(p string) bool { return under(real, p) || under(p, real) && !under(p, top) }) {
			return true
		}
	}
	return rights.Around(list, top) != rights.Around(list, real)
}

// others reports whether something holds, or is in, a place of another session.
func (a *App) others(session, top, real string) bool {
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
