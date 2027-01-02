package rights

import (
	"maps"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// An Again is a folder that is linked to GitHub again, with who pushes or merges anywhere in it from
// then on without a question, by a tool or by a command, and could not before. It rather names
// somebody too many than too few.
type Again struct {
	Folder string
	Push   []string            // accounts that push
	Auto   []string            // accounts that only push so by auto mode, where changing files asks and nobody set that
	Merge  map[string][]string // accounts that merge, for each repository where that was approved for good
}

// Relinked gives the folders that are linked again between two lists, each of Fill.
func Relinked(old, now []wire.Folder, accounts []string) (out []Again) {
	paths := []string{}
	for _, f := range slices.Concat(old, now) {
		if Local(old, f.Path) && Around(now, f.Path) != nil && !Local(now, f.Path) {
			paths = append(paths, f.Path)
		}
	}
	slices.Sort(paths)
	for _, path := range slices.Compact(paths) {
		x := Again{Folder: path, Merge: map[string][]string{}}
		shut, places := shutAt(now, path), workedIn(now, path)
		for _, id := range accounts {
			x.look(now, shut, places, id)
		}
		out = append(out, x)
	}
	return out
}

// shutAt is a list in which only that folder is unlinked still.
func shutAt(list []wire.Folder, path string) []wire.Folder {
	list = Clone(list)
	f := Find(list, path)
	if f == nil { // it goes by the one around it
		x := *Around(list, path)
		x.Path, x.Root, x.Repos = path, false, nil
		list = append(list, x)
		f = &list[len(list)-1]
	}
	f.Local = true
	return list
}

// workedIn gives the places where a session may do something else once a folder is linked: that folder,
// the clones that go by its rules, and everywhere if it has a say in a repository that is linked.
func workedIn(list []wire.Folder, path string) []string {
	out, wide := []string{path}, false
	for _, f := range list {
		out = append(out, f.Path)
		for _, r := range f.Repos {
			clone := cloneIn(f.Path, r)
			out, wide = append(out, clone), wide || f.Path == path || Within(clone, path) || Within(path, clone)
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if !wide {
		own := Around(list, path)
		out = slices.DeleteFunc(out, func(p string) bool { return p != path && (Around(list, p) != own || !Within(path, p)) })
	}
	return out
}

// A way is one way to get something to GitHub without a question.
type way struct {
	how  string // by what, and from where
	auto bool   // a push that only goes by auto mode
	repo string // for a merge: of which repository
}

// look adds the ways that an account gets, with any of its models.
func (x *Again) look(list, shut []wire.Folder, places []string, id string) {
	all, lands := []*wire.Folder{}, landed(list)
	for i := range list {
		all = append(all, &list[i])
	}
	push, auto, merge, seen := false, false, map[string]bool{}, map[string]bool{}
	for _, m := range modelsIn(id, all...) {
		may := "" // models that may the same everywhere go the same ways
		for _, f := range all {
			may += Reach(f, id, m) + Level(f, id, m) + yesNo(SetToAsk(list, f, id, m)) + ","
		}
		if seen[may] {
			continue
		}
		seen[may] = true
		had := waysOf(shut, lands, x.Folder, places, id, m)
		for w := range waysOf(list, lands, x.Folder, places, id, m) {
			switch {
			case had[w]:
			case w.repo != "":
				merge[w.repo] = true
			case w.auto:
				auto = true
			default:
				push = true
			}
		}
		if push && len(merge) == len(lands) {
			break // there is no more to say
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

// waysOf gives what sessions at these places do without a question. What is not known here, such as
// which folders are repositories and where those lead to, counts as what lets more go.
func waysOf(list []wire.Folder, lands []string, folder string, places []string, id, m string) map[way]bool {
	out := map[way]bool{}
	sends := func(how string, f *wire.Folder, to string, asks bool) {
		if to == wire.Yes || sendsBy(f, id, to, asks) == wire.Yes {
			out[way{how: how, auto: to != wire.Yes}] = true
		}
	}
	commands := func(f *wire.Folder) bool { // also those that push
		return f != nil && !f.Local && f.Direct && Free(f, id) && Of(f, id).Push == wire.Yes && Reach(f, id, m) != wire.No
	}
	lets := func(f *wire.Folder) bool { // where only changing files asks, and nobody set that, it goes on
		r := Of(f, id)
		to := Least(r.Push, Least(r.Write, wire.Yes))
		return !f.Local && (to == wire.Yes || to == wire.Asks && !PushAsks(list, f, id)) && Reach(f, id, m) != wire.No
	}
	direct := false
	for i := range list {
		direct = direct || commands(&list[i])
	}
	for _, at := range places {
		f := Around(list, at)
		if f == nil || f.Local || !f.Sandbox && !f.Direct || Reach(f, id, m) == wire.No {
			continue
		}
		sends("from "+at, f, Least(Of(f, id).Push, Of(f, id).Write), PushAsks(list, f, id))
		if from := ReposFor(list, at, id, m); from != nil {
			for _, r := range from.Repos {
				to, asks, _ := pushes(list, at, id, m, r)
				sends("a copy of "+r+" from "+at, f, to, asks)
			}
		}
		free := !keepsAway(list, at, id, m) // else no command of a session with copies reaches GitHub
		if free && commands(f) && Within(folder, at) {
			out[way{how: "a command from " + at}] = true
		}
		for _, r := range lands {
			if direct && Free(f, id) && merges(list, at, id, m, r) == wire.Yes {
				out[way{how: "the tool at " + at, repo: r}] = true
			}
			if !commands(f) || !Reaches(list, r, at) {
				continue
			}
			if Within(folder, at) { // a push to the main branch of what is there
				out[way{how: "from " + at, repo: r}] = true
				if free {
					out[way{how: "a command from " + at, repo: r}] = true
				}
			}
			if to, asks, got := pushes(list, at, id, m, r); got && free && sendsBy(f, id, to, asks) == wire.Yes {
				out[way{how: "a copy from " + at, repo: r}] = true
			}
			says := linkedTo(list, at, r)
			if len(says) == 0 {
				says = linkedTo(list, "", r)
			}
			if !slices.ContainsFunc(says, func(g *wire.Folder) bool { return !lets(g) || SetToAsk(list, g, id, m) }) {
				out[way{how: "by its name from " + at, repo: r}] = true
			}
		}
	}
	// A command from elsewhere in a clone goes by the clone and by the folder that it is linked to.
	for i := range list {
		for _, r := range list[i].Repos {
			clone := cloneIn(list[i].Path, r)
			if in := Around(list, clone); direct && commands(in) && lets(&list[i]) {
				out[way{how: "into " + clone}] = true
				if holds(lands, r) {
					out[way{how: "into " + clone, repo: r}] = true
				}
			}
		}
	}
	return out
}

// linkedTo gives the folders that a repository is linked to, with its clones: those around a place, or
// all without one.
func linkedTo(list []wire.Folder, at, repo string) (out []*wire.Folder) {
	for i := range list {
		if f := &list[i]; holds(f.Repos, repo) && (at == "" || Within(f.Path, at)) {
			if out = append(out, f); CloneRules(list, f, repo) != nil {
				out = append(out, CloneRules(list, f, repo))
			}
		}
	}
	return out
}

// Within reports whether nobody goes further than a person saw before.
func (x Again) Within(saw Again) bool {
	in := func(l, of []string) bool {
		return !slices.ContainsFunc(l, func(id string) bool { return !slices.Contains(of, id) })
	}
	for r, ids := range x.Merge {
		if !in(ids, saw.Merge[r]) {
			return false
		}
	}
	return x.Folder == saw.Folder && in(x.Push, saw.Push) && in(x.Auto, slices.Concat(saw.Push, saw.Auto))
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
// of the folder that the session works in lets it go on, but not where pushing itself asks.
func sendsBy(f *wire.Folder, account, to string, asks bool) string {
	if to != wire.No && !asks && GoesOn(f, account) {
		return wire.Yes
	}
	return to
}
