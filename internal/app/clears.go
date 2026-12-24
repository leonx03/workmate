package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// clears reports whether all that a command deletes is surely the session's
// own, by a look at the disk just before it runs. See kinds.Clears for the form
// that the command must have. After such a deletion only another one may delete,
// because anything else could change what is there first. The rest does not
// matter for it: that would also go on as a command of its own.
func (a *App) clears(session string, w work, act agent.Action) bool {
	if !act.Power && kinds.Speaks(kinds.Bare(act.Command)) {
		return len(a.kindsOf(session, act)) > 0 // the word is only in a text
	}
	rest, now := kinds.Bare(act.Command), act.Now
	for deep := 0; kinds.Deletes(rest); deep++ {
		c, ok := kinds.Clears(rest, now, act.Power)
		if !ok || deep > 20 {
			return false
		}
		this := act
		if this.Command = c.Text; len(a.kindsOf(session, this)) == 0 {
			return false
		}
		for _, p := range c.Paths {
			if (c.Deep || !isFile(p)) && !a.mine(session, w, p, act.Power) && !a.scratch(act, p) {
				return false
			}
		}
		rest, now = c.Rest, c.Now
	}
	return true
}

// takes reports whether a command moves something that is not surely the
// session's own. In its own folder that would look like its own work, and go
// with the next deletion.
func (a *App) takes(session string, w work, act agent.Action) bool {
	c := kinds.Bare(act.Command)
	if !kinds.Takes(c) {
		return false
	}
	list, ok := kinds.Moves(c, act.Now, act.Power)
	if !ok {
		return true
	}
	for i, x := range list {
		if slices.ContainsFunc(list[:i], func(y kinds.Take) bool {
			return touch(x.From, y.From) || touch(x.From, y.To)
		}) {
			return true // it can be something else by then
		}
		if !isFile(x.From) && !a.mine(session, w, x.From, act.Power) && !a.scratch(act, x.From) && !(w.shared() && a.inShared(w, x.From) && a.inShared(w, x.To)) {
			return true
		}
	}
	return false
}

func touch(a, b string) bool { return under(a, b) || under(b, a) }

func isFile(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode().IsRegular()
}

// shared reports whether a session works in the linked folder itself, where
// others can work too.
func (w work) shared() bool { return w.Dir == "" || w.Dir == w.Folder }

// inShared reports whether something is in that folder, and has the same rules.
func (a *App) inShared(w work, path string) bool {
	real, names, ok := onDisk(w.Folder, path)
	return ok && !slices.ContainsFunc(names, protected) && !a.kept(w, w.Folder, real)
}

// scratch reports whether something is in the folder for temporary files that
// Claude Code gives to one conversation. Its path holds the name of that, which
// the program says and not the model, so it is of no other session.
func (a *App) scratch(act agent.Action, path string) bool {
	return conversation.MatchString(act.Conversation) && slices.ContainsFunc([]string{os.TempDir(), "/tmp"}, func(temp string) bool {
		real, names, ok := onDisk(temp, path)
		return ok && len(names) > 4 && claudeTemp.MatchString(names[0]) && names[2] == act.Conversation && names[3] == "scratchpad" &&
			!slices.ContainsFunc(names, protected) && !slices.ContainsFunc(a.closed(), func(c string) bool { return touch(c, real) }) &&
			rights.Around(a.Config().Folders, real) == nil && clean(real, act.Power)
	})
}

// mine reports whether a session may delete something without a question: it is
// in the session's own copy. Never the whole of that, a repository, a place with
// rules of its own, or one of another session.
func (a *App) mine(session string, w work, path string, power bool) bool {
	if w.shared() || w.Place == wire.Sandbox {
		return false
	}
	real, names, ok := onDisk(w.Dir, path)
	if !ok || !noLinks(w.Folder, w.Dir) || slices.ContainsFunc(names, protected) || a.kept(w, w.Dir, real) || a.others(session, w.Dir, real) {
		return false
	}
	// A repository around it, that is not the copy itself.
	for at := filepath.Dir(real); within(w.Dir, at) && at != w.Dir; at = filepath.Dir(at) {
		if hasGit(at) && !slices.ContainsFunc(w.Copies, func(x repoCopy) bool { return x.Dir == at }) {
			return false
		}
	}
	return clean(real, power)
}

// onDisk follows a path from a folder that surely is what it seems, and gives
// where it really is, with the names on the way. There can be no link on the
// way, and each name must be written as it is on the disk: some systems take
// others for the same.
func onDisk(root, path string) (real string, names []string, ok bool) {
	top, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", nil, false
	}
	for _, d := range []string{root, top} {
		if rel, err := filepath.Rel(d, path); err == nil && filepath.IsLocal(rel) && rel != "." {
			names = strings.Split(filepath.ToSlash(rel), "/")
			break
		}
	}
	real = top
	there := true
	for _, name := range names {
		up := real
		if real = filepath.Join(up, name); !there {
			continue
		}
		st, err := os.Lstat(real)
		if errors.Is(err, os.ErrNotExist) {
			there = false // so there is nothing to delete either
			continue
		}
		list, err2 := os.ReadDir(up)
		if err != nil || err2 != nil || linked(st.Mode()) || !slices.ContainsFunc(list, func(x os.DirEntry) bool { return x.Name() == name }) {
			return "", nil, false
		}
	}
	return real, names, len(names) > 0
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

// How much is looked through before a deletion. If there is more, it asks.
const (
	mostSeen = 200000
	longSeen = 5 * time.Second
)

// clean reports whether there is no repository in something and no place of
// Workmate. On Windows, a program can also follow a link in a folder that it
// deletes.
func clean(path string, power bool) bool {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return true
	}
	seen, until := 0, time.Now().Add(longSeen)
	return filepath.WalkDir(path, func(p string, x fs.DirEntry, err error) error {
		seen++
		name := strings.ToLower(x.Name())
		there := func(s string) bool { _, err := os.Lstat(filepath.Join(filepath.Dir(p), s)); return err == nil }
		switch {
		case err != nil:
			return err
		case seen > mostSeen || time.Now().After(until),
			name == ".git" || name == ".workmate" || strings.HasPrefix(name, "git~"),
			name == "objects" && x.IsDir() && there("HEAD") && there("refs"), // a repository without files
			(power || runtime.GOOS == "windows") && linked(x.Type()):
			return fs.ErrInvalid
		}
		return nil
	}) == nil
}
