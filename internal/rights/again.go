package rights

import (
	"maps"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// An Again is a folder that is linked to GitHub again, with who goes there from then on without
// a question. That is also a session in another folder, if it gets a copy of what is in this one,
// or merges there with a command.
type Again struct {
	Folder string
	Push   []string            // accounts that push
	Auto   []string            // accounts that only push so by auto mode, where a rule asks that nobody set
	Merge  map[string][]string // accounts that merge, for each repository where that was approved for good
	Unsure bool                // git did not say in time what is a repository, and fewer may go there than stand here
}

// A going is what one account does.
type going struct {
	push, auto bool
	merge      map[string]bool
}

func (g *going) add(x going) {
	g.push, g.auto = g.push || x.push, g.auto || x.auto
	for r := range x.merge {
		if g.merge == nil {
			g.merge = map[string]bool{}
		}
		g.merge[r] = true
	}
}

// Relinked gives the folders that are linked again between two lists, each of Fill. Inside says
// of a folder whether it is a repository or in one, and whether that is known: a session there gets
// no copies. It is asked only where that makes a difference.
func Relinked(old, now []wire.Folder, accounts []string, inside func(path string) (is, known bool)) (out []Again) {
	paths := []string{}
	for _, f := range slices.Concat(old, now) {
		if Local(old, f.Path) && Around(now, f.Path) != nil && !Local(now, f.Path) {
			paths = append(paths, f.Path)
		}
	}
	slices.Sort(paths)
	for _, path := range slices.Compact(paths) {
		x := Again{Folder: path, Merge: map[string][]string{}}
		places := workedIn(now, path)
		shut := shutAt(now, path)
		for _, id := range accounts {
			x.look(now, shut, places, id, inside)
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

// look adds what an account does, with any of its models.
func (x *Again) look(list, shut []wire.Folder, places []string, id string, inside func(path string) (is, known bool)) {
	all := []*wire.Folder{}
	for i := range list {
		all = append(all, &list[i])
	}
	sure, most := going{}, going{}
	for _, m := range slices.Compact(slices.Sorted(slices.Values(modelsIn(id, all...)))) {
		direct := slices.ContainsFunc(all, func(f *wire.Folder) bool { // a session there can merge what is elsewhere
			return f.Direct && !f.Local && Free(f, id) && Of(f, id).Push == wire.Yes && Reach(f, id, m) != wire.No
		})
		for _, at := range places {
			f := Around(list, at)
			if f == nil || !f.Sandbox && !f.Direct || Reach(f, id, m) == wire.No {
				continue
			}
			does := func(itself bool) going {
				g := byTools(list, x.Folder, at, id, m, direct, itself)
				g.add(byCommands(list, shut, at, id, m, itself))
				return g
			}
			no, yes := does(false), does(true)
			if no.push == yes.push && no.auto == yes.auto && maps.Equal(no.merge, yes.merge) {
				sure.add(no)
				most.add(no)
				continue
			}
			switch is, known := inside(at); {
			case !known:
				most.add(no)
				most.add(yes)
			case is:
				sure.add(yes)
				most.add(yes)
			default:
				sure.add(no)
				most.add(no)
			}
		}
	}
	x.Unsure = x.Unsure || sure.push != most.push || !most.push && sure.auto != most.auto || !maps.Equal(sure.merge, most.merge)
	if most.push {
		x.Push = append(x.Push, id)
	} else if most.auto {
		x.Auto = append(x.Auto, id)
	}
	for r := range most.merge {
		x.Merge[r] = append(x.Merge[r], id)
	}
}

// byTools is what a session at a place does with a folder by the tools for pushing and merging.
// Itself says that it works in a repository, so it gets no copies.
func byTools(list []wire.Folder, folder, at, id, m string, direct, itself bool) (g going) {
	f, here := Around(list, at), at == folder
	from := ReposFor(list, at, id, m)
	if here && (from == nil || itself) {
		from = nil
		g.push = !f.Local && Least(Of(f, id).Push, Least(Of(f, id).Write, wire.Yes)) == wire.Yes
	}
	about := []string{} // the repositories of a session there that this folder has a say in
	if from != nil {
		for _, r := range from.Repos {
			if !here && from.Path != folder && !Within(folder, cloneIn(from.Path, r)) {
				continue
			}
			about = append(about, r)
			to, set, _ := pushes(list, at, id, m, r)
			g.push, g.auto = g.push || to == wire.Yes, g.auto || to != wire.Yes && sendsBy(f, id, to, set) == wire.Yes
		}
	}
	for _, r := range landed(list) {
		if (here || holds(about, r)) && direct && Free(f, id) && merges(list, at, id, m, r) == wire.Yes {
			g.add(going{merge: map[string]bool{r: true}})
		}
	}
	return g
}

// byCommands is what it merges with a command, and could not while the folder was unlinked.
func byCommands(list, shut []wire.Folder, at, id, m string, itself bool) (g going) {
	if f := Around(list, at); !f.Direct || !Free(f, id) {
		return g
	}
	for _, r := range landed(list) {
		if lands(list, at, id, m, r, itself) && !lands(shut, at, id, m, r, itself) {
			g.add(going{merge: map[string]bool{r: true}})
		}
	}
	return g
}

// lands reports whether a command of a session at a place reaches the main branch of a repository
// without a question, where that was approved for good: as decide has it in the app, for a merge that
// names the repository and for a push from the place itself.
func lands(list []wire.Folder, at, id, m, repo string, itself bool) bool {
	f := Around(list, at)
	if f == nil || f.Local || !f.Direct || !Free(f, id) || Of(f, id).Push != wire.Yes || Reach(f, id, m) == wire.No || !Reaches(list, repo, at) {
		return false
	}
	other := false // it is the clone of another repository
	for _, up := range list {
		for _, r := range up.Repos {
			if Within(cloneIn(up.Path, r), at) {
				if strings.EqualFold(r, repo) {
					return true // there its own folder has the say alone
				}
				other, itself = true, true
			}
		}
	}
	if !itself {
		if keepsAway(list, at, id, m) {
			return false
		} else if to, set, got := pushes(list, at, id, m, repo); got {
			return sendsBy(f, id, to, set) == wire.Yes
		}
	} else if !other {
		return true // it can be a clone of that repository
	}
	says := linkedTo(list, at, repo)
	if len(says) == 0 {
		says = linkedTo(list, "", repo)
	}
	return !slices.ContainsFunc(says, func(g *wire.Folder) bool {
		r := Of(g, id)
		to := Least(r.Push, Least(r.Write, wire.Yes))
		return g.Local || to == wire.No || to == wire.Asks && PushSetToAsk(list, g, id) || Reach(g, id, m) == wire.No || SetToAsk(list, g, id, m)
	})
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
	if x.Unsure && len(out) > 0 {
		out = append(out, "Git did not answer in time. So these are all who may go there, and it can be fewer")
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
