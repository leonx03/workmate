package rights

import (
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// A folder in one that is unlinked from GitHub can be open for one repository there:
// wire.Folder.OnlyFor. A folder that is closed can still have that. Then it is the
// one that it was open for, so that it is never linked again to all of GitHub.

// IsOnly reports whether a folder is open for one repository.
func IsOnly(f *wire.Folder) bool { return f.OnlyFor != "" && !f.Local }

// loosens reports whether b forgets or changes for which one repository a is. The
// rules of a folder around it, which stays away from GitHub, take nothing away.
func loosens(a, b wire.Folder) bool {
	return a.OnlyFor != "" && !strings.EqualFold(a.OnlyFor, b.OnlyFor) && !(b.Local && b.OnlyFor == "")
}

// Loosens reports whether a folder that is only for one repository is opened, or is
// not only for that one any more. Only a person at that computer does that.
func Loosens(old, now []wire.Folder) bool {
	return slices.ContainsFunc(old, func(was wire.Folder) bool {
		f := Around(now, was.Path)
		return was.OnlyFor != "" && f != nil && (was.Local && !f.Local || loosens(was, *f))
	})
}

// Outer gives the folder with the rules that count around a folder, without those of
// that folder itself, also if they have its name in other capitals.
func Outer(list []wire.Folder, path string) *wire.Folder {
	for _, up := range outward(list, &wire.Folder{Path: path}) {
		if small(up.Path) != small(path) {
			return up
		}
	}
	return nil
}

// Named gives the paths of the rules for a place. On some systems a name in other capitals
// is the same folder, so those rules count there too, and Find does not see them.
func Named(list []wire.Folder, path string) (out []string) {
	for _, f := range list {
		if small(f.Path) == small(path) {
			out = append(out, f.Path)
		}
	}
	return out
}

// Held reports whether what is in a folder does not reach all of GitHub: the folder
// stays away from it, or is only for one repository.
func Held(f *wire.Folder) bool { return f != nil && (f.Local || f.OnlyFor != "") }

// Reaches reports whether the rules for these paths let work go to a repository, as
// far as folders are only for one.
func Reaches(list []wire.Folder, repo string, paths ...string) bool {
	return !slices.ContainsFunc(paths, func(p string) bool {
		f := Around(list, p)
		return f != nil && IsOnly(f) && !strings.EqualFold(f.OnlyFor, repo)
	})
}

// OnlyTo binds a folder with rules of its own to one repository. What was approved
// for good about GitHub does not come along to another one: in a folder that begins
// as a copy of an unlinked one it slept there, and nobody was asked about it here.
func OnlyTo(list []wire.Folder, path, repo string) []wire.Folder {
	list = Clone(list)
	if f := Find(list, path); f != nil && !strings.EqualFold(f.OnlyFor, repo) {
		for id := range f.Always {
			f.Always[id] = slices.DeleteFunc(f.Always[id], sleeps)
		}
		f.OnlyFor, f.LocalAround = repo, false // see shutIn
	}
	return list
}

// sleeps reports whether a kind that was approved for good does nothing in a folder
// that stays away from GitHub.
func sleeps(k string) bool {
	if command, ok := strings.CutPrefix(k, kinds.Run); ok {
		return kinds.GitHub(command + " x")
	}
	return slices.ContainsFunc([]string{kinds.Issues, kinds.Pulls, kinds.Comments, kinds.Labels, kinds.People}, func(p string) bool { return strings.HasPrefix(k, p) })
}

// Unbind lets a folder go to all of GitHub, because the one around it does. Its own
// rules go away if they say nothing else than those. What OnlyTo left out is no rule
// of its own.
func Unbind(list []wire.Folder, path string, s Setting) []wire.Folder {
	list = Clone(list)
	f, up := Find(list, path), Outer(list, path)
	if f == nil {
		return list
	}
	f.OnlyFor = ""
	if up == nil {
		return list
	}
	like := Clone(list)
	g := Find(like, path)
	for id, l := range up.Always {
		for _, k := range l {
			if id != "" && sleeps(k) && !slices.Contains(g.Always[id], k) {
				g.Always[id] = append(g.Always[id], k)
			}
		}
	}
	if out := Follow(like, path, s); Find(out, path) == nil {
		return out
	}
	return list
}
