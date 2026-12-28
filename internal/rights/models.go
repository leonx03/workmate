package rights

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// A folder can be kept for some models. That is no right of its own: each account is
// on Never there, no later account may come, and the models that have a setting of
// their own that is not Never are the ones that may. So who looks up a right, also an
// older app, has nothing to do with this.

// Only gives the models that may work in a folder that is kept for some, per account
// and by their full names, and whether it is. The list has to be one of Fill.
func Only(list []wire.Folder, f *wire.Folder) (may map[string][]string, only bool) {
	if len(f.Who) == 0 || RuleOf(list, f, "", wire.Others) == nil {
		return nil, false
	}
	for _, g := range list {
		for id := range g.Who {
			if _, in := f.Who[id]; !in { // nobody set anything about it here, so it asks
				return nil, false
			}
		}
	}
	may = map[string][]string{}
	for id := range f.Who {
		if Level(f, id, "") != wire.No {
			return nil, false
		}
		for _, m := range slices.Sorted(maps.Keys(f.Models[id])) {
			if Level(f, id, m) != wire.No {
				may[id] = append(may[id], m)
			}
		}
	}
	return may, true
}

// Choose gives the changes that keep a folder for some models, per account by their
// full names. In this order no step gives more if those could work there already. With
// less none of them does: one that asks first keeps asking, and one on Never is refused.
func Choose(list []wire.Folder, path string, accounts []string, picks map[string][]string, less bool) ([]wire.Change, error) {
	f, err := chooses(list, path, accounts, picks)
	if err != nil {
		return nil, err
	}
	return choose(f, accounts, picks, less)
}

// ChooseInside gives the changes for the folders in that one with rules of their own.
// They go before those of Choose, or a folder that follows would lose first what it
// keeps. One where the same models could work gets the choice whole. Any other one only
// loses what has no tick.
func ChooseInside(list []wire.Folder, path string, accounts []string, picks map[string][]string, less bool) (out []wire.Change, err error) {
	f, err := chooses(list, path, accounts, picks)
	if err != nil {
		return nil, err
	}
	for _, g := range slices.Backward(inside(list, path)) {
		p, l := picks, less
		if !alike(f, g, accounts) {
			p, l = map[string][]string{}, true
			for id, names := range picks {
				p[id] = slices.DeleteFunc(slices.Clone(names), func(m string) bool { return Level(g, id, m) == wire.No })
			}
		}
		changes, err := choose(g, accounts, p, l)
		if err != nil {
			return nil, err
		}
		out = append(out, changes...)
	}
	return out, nil
}

// chooses looks whether a choice can be made. A model without a name would be its
// whole account.
func chooses(list []wire.Folder, path string, accounts []string, picks map[string][]string) (*wire.Folder, error) {
	n := 0
	for id, names := range picks {
		if !slices.Contains(accounts, id) {
			return nil, errors.New("unknown account")
		}
		if slices.Contains(names, "") {
			return nil, errors.New("which model?")
		}
		n += len(names)
	}
	if n == 0 {
		return nil, errors.New("choose at least one model")
	}
	return linked(list, path)
}

func linked(list []wire.Folder, path string) (*wire.Folder, error) {
	if f := Find(list, path); f != nil {
		return f, nil
	}
	return nil, errors.New("this folder is not linked: " + path)
}

func choose(f *wire.Folder, accounts []string, picks map[string][]string, less bool) ([]wire.Change, error) {
	ticks, never, rest := []wire.Change{}, []wire.Change{}, []wire.Change{}
	who := func(id, model, to string) wire.Change {
		return wire.Change{Folder: f.Path, Account: id, Model: model, What: wire.Who, To: to}
	}
	for _, id := range everyone(accounts, f) {
		for _, m := range slices.Compact(slices.Sorted(slices.Values(picks[id]))) {
			to := wire.Yes
			if less {
				if to = Level(f, id, m); to == wire.No {
					return nil, errors.New(m + " may not work in this folder, and only a person at its computer can change that")
				}
			}
			ticks = append(ticks, who(id, m, to))
		}
		never = append(never, who(id, "", wire.No))
		for _, m := range slices.Sorted(maps.Keys(f.Models[id])) {
			if !slices.Contains(picks[id], m) {
				rest = append(rest, who(id, m, wire.No))
			}
		}
	}
	return append(slices.Concat(ticks, never, rest), wire.Change{Folder: f.Path, What: wire.Others, To: wire.Yes}), nil
}

// Every gives the changes after which the accounts with a tick may work in a folder
// with all their models again. An account where each of those asks first does that too.
// The others stay on Never, and no later one may come.
func Every(list []wire.Folder, path string) (out []wire.Change, err error) {
	f, err := linked(list, path)
	if err != nil {
		return nil, err
	}
	may, only := Only(list, f)
	if !only {
		return nil, errors.New("this folder is not kept for some models")
	}
	if len(may) == 0 {
		return nil, errors.New("no model may work in this folder, so choose which ones")
	}
	for _, id := range slices.Sorted(maps.Keys(may)) {
		to := wire.Asks
		for _, m := range slices.Sorted(maps.Keys(f.Models[id])) {
			if Level(f, id, m) == wire.Yes {
				to = wire.Yes
			}
			out = append(out, wire.Change{Folder: path, Account: id, Model: m, What: wire.Who})
		}
		out = append(out, wire.Change{Folder: path, Account: id, What: wire.Who, To: to})
	}
	return out, nil
}

// EveryInside gives the same for the folders in that one where the same models may
// work. They go after those of Every, so that one that says the same follows again.
func EveryInside(list []wire.Folder, path string) (out []wire.Change, err error) {
	f, err := linked(list, path)
	if err != nil {
		return nil, err
	}
	for _, g := range inside(list, path) {
		if _, only := Only(list, g); !only || !alike(f, g, nil) {
			continue
		}
		changes, err := Every(list, g.Path)
		if err != nil {
			return nil, err
		}
		out = append(out, changes...)
	}
	return out, nil
}

// inside gives the linked folders in another one, each after those around it.
func inside(list []wire.Folder, path string) []*wire.Folder {
	return slices.DeleteFunc(inward(list), func(g *wire.Folder) bool { return g.Path == path || !Within(path, g.Path) })
}

// everyone gives the accounts of a computer, and those that a folder still names.
func everyone(accounts []string, folders ...*wire.Folder) []string {
	ids := slices.Clone(accounts)
	for _, f := range folders {
		ids = slices.AppendSeq(ids, maps.Keys(f.Who))
		ids = slices.AppendSeq(ids, maps.Keys(f.Models))
	}
	slices.Sort(ids)
	return slices.DeleteFunc(slices.Compact(ids), func(id string) bool { return id == "" })
}

// alike reports whether the same models may work in two folders, in the same way.
func alike(f, g *wire.Folder, accounts []string) bool {
	return !slices.ContainsFunc(everyone(accounts, f, g), func(id string) bool { return more(f, g, id) || more(g, f, id) })
}

// saysOnly tells in one line that a folder is kept for some models now, or for others
// than before, or not any more. It names all that may work there then. Empty is that
// nothing of this changed.
func saysOnly(old, now []wire.Folder, was, f *wire.Folder, name func(id string) string) string {
	_, had := Only(old, was)
	_, has := Only(now, f)
	before, may := works(was, name), works(f, name)
	switch {
	case !had && !has || had && has && before == may:
		return ""
	case !has:
		return "not only " + cmp.Or(before, "nobody") + " may work here any more; now: " + may
	}
	text := "no model may work here, and no later one"
	if may != "" {
		text = "only these models may work here, and no later one: " + may
	}
	if had {
		text += "; before: " + cmp.Or(before, "none")
	}
	return text
}

// works names all that may work in a folder: whole accounts, and the models that
// differ from those.
func works(f *wire.Folder, name func(id string) string) string {
	how := func(level string) string {
		return map[string]string{wire.Asks: " (asks first)", wire.No: " (no)"}[level]
	}
	out := []string{}
	ids := everyone(nil, f)
	slices.SortFunc(ids, func(a, b string) int { return cmp.Or(strings.Compare(name(a), name(b)), strings.Compare(a, b)) })
	for _, id := range ids {
		all := Least(use(Of(f, id)), wire.Yes)
		if all != wire.No {
			out = append(out, "every model of "+name(id)+how(all))
		}
		for _, m := range slices.Sorted(maps.Keys(f.Models[id])) {
			if l := Level(f, id, m); l != all {
				out = append(out, name(id)+" with "+m+how(l))
			}
		}
	}
	return strings.Join(out, ", ")
}
