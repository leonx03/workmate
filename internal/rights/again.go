package rights

import (
	"maps"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// An Again is a folder that is linked to GitHub again, with who goes there from then on without
// a question. That is also a session in another folder, if it gets a copy of what is in this one.
type Again struct {
	Folder string
	Push   []string            // accounts that push
	Auto   []string            // accounts that only push so by auto mode, where a rule asks that nobody set
	Merge  map[string][]string // accounts that merge, for each repository where that was approved for good
}

// Relinked gives the folders that are linked again between two lists, each of Fill. Inside says
// of a folder whether it is a repository or in one: a session there gets no copies.
func Relinked(old, now []wire.Folder, accounts []string, inside func(path string) bool) (out []Again) {
	paths := []string{}
	for _, f := range slices.Concat(old, now) {
		if Local(old, f.Path) && Around(now, f.Path) != nil && !Local(now, f.Path) {
			paths = append(paths, f.Path)
		}
	}
	slices.Sort(paths)
	for _, path := range slices.Compact(paths) {
		x := Again{Folder: path, Merge: map[string][]string{}}
		for _, id := range accounts {
			x.look(now, id, inside(path))
		}
		out = append(out, x)
	}
	return out
}

// look adds what an account does, with any of its models.
func (x *Again) look(list []wire.Folder, id string, itself bool) {
	all, places := []*wire.Folder{}, []string{x.Folder}
	for i := range list {
		if all = append(all, &list[i]); list[i].Path != x.Folder {
			places = append(places, list[i].Path)
		}
	}
	push, auto, merge := false, false, map[string]bool{}
	for _, m := range slices.Compact(slices.Sorted(slices.Values(modelsIn(id, all...)))) {
		direct := slices.ContainsFunc(all, func(f *wire.Folder) bool { // a session there can merge what is elsewhere
			return f.Direct && !f.Local && Free(f, id) && Of(f, id).Push == wire.Yes && Reach(f, id, m) != wire.No
		})
		for _, at := range places {
			f, here := Around(list, at), at == x.Folder
			if !f.Sandbox && !f.Direct || Reach(f, id, m) == wire.No {
				continue
			}
			from := ReposFor(list, at, id, m)
			if here && (from == nil || itself) {
				from = nil
				push = push || !f.Local && Least(Of(f, id).Push, Least(Of(f, id).Write, wire.Yes)) == wire.Yes
			}
			about := []string{} // the repositories of a session there that this folder has a say in
			if from != nil {
				for _, r := range from.Repos {
					if !here && from.Path != x.Folder && !Within(x.Folder, cloneIn(from.Path, r)) {
						continue
					}
					about = append(about, r)
					to, set, _ := pushes(list, at, id, m, r)
					push, auto = push || to == wire.Yes, auto || to != wire.Yes && sendsBy(f, id, to, set) == wire.Yes
				}
			}
			for _, r := range landed(list) {
				if (here || holds(about, r)) && direct && Free(f, id) && merges(list, at, id, m, r) == wire.Yes {
					merge[r] = true
				}
			}
		}
	}
	if push {
		x.Push = append(x.Push, id)
	} else if auto {
		x.Auto = append(x.Auto, id)
	}
	for r := range merge {
		x.Merge[r] = append(x.Merge[r], id)
	}
}

// Says tells that to a person, one line for each thing, in the words of the page before a move.
// Without any, each of them asks or may not.
func (x Again) Says(name func(id string) string) (out []string) {
	names := func(ids []string) string {
		l := []string{}
		for _, id := range ids {
			l = append(l, name(id))
		}
		slices.Sort(l)
		if n := len(l) - 1; n > 0 {
			return strings.Join(l[:n], ", ") + " and " + l[n]
		}
		return strings.Join(l, "")
	}
	if len(x.Push) > 0 {
		out = append(out, "Agents may push there without asking: "+names(x.Push))
	}
	if len(x.Auto) > 0 {
		out = append(out, "With auto mode agents also push there without a question: "+names(x.Auto))
	}
	for _, r := range slices.Sorted(maps.Keys(x.Merge)) {
		out = append(out, "Merging into the main branch of "+r+" was approved for good before, and counts here from now on: "+names(x.Merge[r]))
	}
	return out
}

// landed gives the repositories where merging was approved for good. That counts in every folder
// that can push.
func landed(list []wire.Folder) (out []string) {
	for _, f := range list {
		for _, k := range f.Always[""] {
			if repo, ok := strings.CutPrefix(k, kinds.Land); ok && !holds(out, repo) {
				out = append(out, repo)
			}
		}
	}
	return out
}

// sendsBy gives what the tool for pushing does with a repository, where the rules say to: auto mode
// of the folder that the session works in lets it go on where nobody set that it asks.
func sendsBy(f *wire.Folder, account, to string, set bool) string {
	if to != wire.No && !set && GoesOn(f, account) {
		return wire.Yes
	}
	return to
}
