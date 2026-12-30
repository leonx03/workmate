package rights

import (
	"maps"
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// While a folder is on its way to another place nobody knows where it is. If it has no rules of its own and
// keeps what counts, those of the folder around the old place still count for it, and a person can change
// something in the folder itself too. Then it gets rules of its own at the old place, and those are what
// goes along, or what stays.

// Own gives a folder that has no rules of its own the ones that count there. Nobody gets more or less by
// that, also not where the setting gives more in this folder than in the one around it. Only the copies of
// repositories from around it go by who has the rules, as in each folder with rules of its own; see Lets.
func Own(list []wire.Folder, path string, s Setting) []wire.Folder {
	if Find(list, path) != nil {
		return list
	}
	return ownRules(Clone(list), path, s, false)
}

// Kept gives a folder rules of its own that say all that counts there now, for it and for each one in it.
func Kept(list []wire.Folder, path string, s Setting) []wire.Folder {
	list = Clone(Own(list, path, s))
	hold(list, path, s)
	return list
}

// Lose takes from a folder what another one lost between two moments, for each account and model, and
// reports whether that was anything. What that one got does not count. With own it is a rule of the folder
// itself from then on, that follows nothing.
func Lose(f, was, now *wire.Folder, own bool) (lost bool) {
	ids := map[string]bool{}
	for _, x := range []*wire.Folder{was, now} {
		for _, keys := range [][]string{slices.Collect(maps.Keys(x.Who)), slices.Collect(maps.Keys(x.Models)), slices.Collect(maps.Keys(x.Always)), slices.Collect(maps.Keys(x.Known))} {
			for _, id := range keys {
				ids[id] = true
			}
		}
	}
	delete(ids, "") // what counts for a project is not about a folder
	for id := range ids {
		for _, what := range marks {
			to := level(now, id, what)
			if !gains(to, level(was, id, what)) {
				continue
			}
			if set(f, id, what, Least(to, level(f, id, what))); own {
				mark(f, id, what)
			}
			lost = true
		}
		for _, k := range was.Always[id] {
			if !slices.Contains(now.Always[id], k) {
				f.Always[id], lost = slices.DeleteFunc(f.Always[id], func(x string) bool { return x == k }), true
			}
		}
		for _, m := range modelsIn(id, was, now, f) {
			to := Level(now, id, m)
			if !gains(to, Level(was, id, m)) || !gains(to, Level(f, id, m)) {
				continue
			}
			if _, in := f.Who[id]; !in { // without a rule for the account none for a model counts
				f.Who[id] = tidy(Of(f, id))
			}
			if lost = true; m != "" && m != later {
				if f.Models[id] == nil {
					f.Models[id] = map[string]string{}
				}
				f.Models[id][m] = to
			} else if known := now.Known[id]; len(known) > 0 { // one that comes later asks from then on
				if f.Known == nil {
					f.Known = map[string][]string{}
				}
				if had := f.Known[id]; len(had) > 0 {
					known = slices.DeleteFunc(slices.Clone(had), func(m string) bool { return !slices.Contains(known, m) })
				}
				if f.Known[id] = slices.Clone(known); len(known) == 0 { // an empty one would be all of them
					set(f, id, wire.Who, Least(to, level(f, id, wire.Who)))
				}
			}
		}
	}
	if x := was.NoVPN && !now.NoVPN; x {
		f.NoVPN, lost = false, true
	}
	if direct, sandbox := was.Direct && !now.Direct, !was.Sandbox && now.Sandbox; direct || sandbox {
		f.Direct, f.Sandbox, lost = f.Direct && !direct, true, true
		if own || Marked(f, "", wire.Place) {
			markPlace(f)
		}
	}
	if Marked(now, "", wire.Others) && !Marked(was, "", wire.Others) && own {
		mark(f, "", wire.Others)
		lost = true
	}
	if now.Local && !was.Local || Held(now) && !Held(was) && !Held(f) {
		lost = true
		if !f.Local {
			f.Local, f.LocalAround = true, !own && f.OnlyFor == "" // see shutIn
		}
	}
	return lost
}
