package app

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// A linked folder can have more names than the one that a person linked, and so
// can a path in it. The rules hold by every name, and the strictest of them counts.

// ruler knows the linked folders by each name they have at this moment.
type ruler struct {
	list  []wire.Folder
	names []wire.Folder // only their paths
	of    []int         // which one of list each of those is
}

// with adds names to a list that are not there yet.
func with(list []string, more ...string) []string {
	for _, name := range more {
		if !slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, name) }) {
			list = append(list, name)
		}
	}
	return list
}

func rulerOf(list []wire.Folder) (r ruler) {
	r.list = list
	for i, f := range list {
		for _, name := range with([]string{f.Path}, ownNames(f.Path)...) {
			r.names, r.of = append(r.names, wire.Folder{Path: name}), append(r.of, i)
		}
	}
	return r
}

// around gives the linked folders with a say about a path: for each name of it the
// nearest one, and first the one for the path as it is. More than one can be the
// nearest, if they are the same place.
func (r ruler) around(path string) (out []*wire.Folder) {
	if f := rights.Around(r.list, path); f != nil {
		out = append(out, f)
	}
	for _, name := range allNames(path) {
		near := rights.Around(r.names, name)
		if near == nil {
			continue
		}
		for i, x := range r.names {
			if f := &r.list[r.of[i]]; strings.EqualFold(x.Path, near.Path) && !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	return out
}

// others is around without the folder that has the rules for a session.
func (r ruler) others(w work, path string) []*wire.Folder {
	here := rights.Around(r.list, w.Folder)
	return slices.DeleteFunc(r.around(path), func(f *wire.Folder) bool { return f == here })
}

// never reports whether a path is in a linked folder that this model may never
// reach. There it cannot ask either.
func (r ruler) never(path, account, model string) bool {
	return slices.ContainsFunc(r.around(path), func(f *wire.Folder) bool { return rights.Reach(f, account, model) == wire.No })
}

func never(list []wire.Folder, path, account, model string) bool {
	return rulerOf(list).never(path, account, model)
}

// in gives the names that a linked folder has in another folder, also if that one
// has more names itself.
func in(folder string, f wire.Folder) (out []string) {
	for _, at := range with([]string{folder}, allNames(folder)...) {
		for _, name := range with([]string{f.Path}, ownNames(f.Path)...) {
			if rel, err := filepath.Rel(at, name); err == nil && filepath.IsLocal(rel) && rel != "." {
				out = with(out, filepath.Join(folder, rel))
			}
		}
	}
	return out
}
