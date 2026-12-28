package rights

import (
	"maps"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// Level says whether an account may work in a folder with a model: yes, only
// after a person said so in that session, or no. The model goes by its full
// name; empty is a model that is not known. What nobody has set, and a model
// that came later, gets no more than a question.
func Level(f *wire.Folder, account, model string) string {
	r, in := f.Who[account]
	if !in {
		return wire.Asks
	}
	own, known := f.Models[account], f.Known[account]
	if l, ok := own[model]; ok && model != "" {
		return Least(l, wire.Yes)
	}
	use := r.Use
	if use == "" {
		use = wire.Yes
	}
	if model == "" && len(own) > 0 || len(known) > 0 && !slices.Contains(known, model) {
		return Least(use, wire.Asks)
	}
	return Least(use, wire.Yes)
}

// PerModel reports whether a folder has a setting for single models of an account.
func PerModel(f *wire.Folder, account string) bool { return len(f.Models[account]) > 0 }

// Unsure reports whether a model is not known, and can be one that never may work in
// a folder.
func Unsure(f *wire.Folder, account, model string) bool {
	return model == "" && slices.Contains(slices.Collect(maps.Values(f.Models[account])), wire.No)
}

// Reach is Level for what an agent at work reaches. A model that is not known gets
// nothing in a folder where one never may: a yes would let that one in too.
func Reach(f *wire.Folder, account, model string) string {
	if Unsure(f, account, model) {
		return wire.No
	}
	return Level(f, account, model)
}

// Strict reports whether a model that nobody knows gets No in a folder, as in one that
// is kept for some models: there only the ones with a yes of their own may work.
func Strict(f *wire.Folder, account string) bool { return Level(f, account, "") == wire.No }

// Full reports whether a name says which model it is. Claude Code also has short names,
// such as "opus", which mean another version after a release. Those have no number. An
// own model, and one of another provider, has no other name.
func Full(kind, model string) bool {
	name, _, _ := strings.Cut(model, "[")
	return model != "" && (kind != wire.Claude || strings.ContainsAny(name, "0123456789"))
}

// Untick gives the folders as they count for an account of which nobody can say which
// model works: in a strict one no yes for a single model counts. All others stay the same.
func Untick(list []wire.Folder, account string) []wire.Folder {
	out := slices.Clone(list)
	for i := range out {
		if f := &out[i]; Strict(f, account) {
			f.Models = maps.Clone(f.Models)
			delete(f.Models, account)
		}
	}
	return out
}

// Ever reports whether an account can work in a folder with any model.
func Ever(f *wire.Folder, account string) bool {
	if Level(f, account, "") != wire.No {
		return true
	}
	for _, l := range f.Models[account] {
		if l != wire.No {
			return true
		}
	}
	return false
}

// Of returns what an account may do in a folder. If nobody set that, a person
// decides about everything, except the desktop: that stays closed.
func Of(f *wire.Folder, account string) wire.Rule {
	r, in := f.Who[account]
	if !in {
		r = wire.Rule{Use: wire.Asks, Write: wire.Asks, Run: wire.Asks, Net: wire.Asks, Push: wire.Asks}
	}
	r.Desk = Least(r.Desk, wire.Asks) // Fill gives it with the switch on, and never without a question
	return r
}

// Real returns the full name of a model of an account. A short name, such as
// that of a family, can mean another model tomorrow. Empty means unknown.
func Real(a *wire.Account, model string) string {
	for _, m := range a.Models {
		if m.ID == model {
			if m.Real != "" {
				return m.Real
			}
			return m.ID
		}
	}
	return ""
}

// more reports whether an account gets more in one version of a folder than
// in another, with any model.
func more(old, now *wire.Folder, account string) bool {
	names := []string{"", "a model that does not exist yet"}
	for _, f := range []*wire.Folder{old, now} {
		names = append(names, f.Known[account]...)
		for m := range f.Models[account] {
			names = append(names, m)
		}
	}
	return slices.ContainsFunc(names, func(m string) bool {
		a, b := Level(old, account, m), Level(now, account, m)
		return Least(a, b) != b
	})
}
