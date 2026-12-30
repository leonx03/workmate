package rights

import (
	"maps"
	"slices"

	"github.com/leonx03/workmate/internal/wire"
)

// ReadsMore reports whether a session reads without a question in a folder inside its own one
// where a person had set that it asks: for one model, or for the account. For an own model it
// also counts if that was set around the folder. Wider is about the levels, and this is about
// reading: see JustAsks. The accounts are those of a Setting, with whether each is an own model.
func ReadsMore(old, now []wire.Folder, accounts map[string]bool) bool {
	return len(readsNow(old, now, accounts)) > 0
}

// later stands for a model that does not exist yet.
const later = "a model that does not exist yet"

// newRead is what ReadsMore looks for, for one account and model.
type newRead struct{ folder, account, model string }

func readsNow(old, now []wire.Folder, accounts map[string]bool) (out []newRead) {
	for i := range old {
		was := &old[i]
		f := Find(now, was.Path)
		up := f
		if f == nil {
			if up = Around(now, was.Path); up == nil {
				continue // no session works there
			}
		}
		for _, id := range slices.Sorted(maps.Keys(accounts)) {
			own, asks := accounts[id], level(was, id, wire.Who) == wire.Asks
			for _, m := range slices.Compact(slices.Sorted(slices.Values(modelsIn(id, was, up)))) {
				_, set := was.Models[id][m]
				if asks { // a yes is no rule that asks, also where a later model does
					set = set || Marked(was, id, wire.Who) || own && !JustAsks(old, was, id, m)
				}
				if Level(was, id, m) != wire.Asks || !set {
					continue
				}
				works := func(g *wire.Folder) bool { return Reach(g, id, m) != wire.No }
				if f == nil && works(up) || f != nil && own && JustAsks(now, f, id, m) && slices.ContainsFunc(outward(now, f), works) {
					out = append(out, newRead{was.Path, id, m})
				}
			}
		}
	}
	return out
}

// DescribeReads tells of ReadsMore what Describe cannot: that goes by the levels, and does
// not know which accounts are own models. One line is for a whole account, if a model that
// comes later is in it too.
func DescribeReads(old, now []wire.Folder, accounts map[string]bool, name func(id string) string) (out []string) {
	list := readsNow(old, now, accounts)
	for _, x := range list {
		who := name(x.account)
		if all := slices.Contains(list, newRead{x.folder, x.account, later}); all && x.model != later {
			continue
		} else if x.model == "" {
			who += " with a model that is not known"
		} else if !all {
			who += " with " + x.model
		}
		out = append(out, x.folder+": "+who+" reads here without a question, from a folder around it")
	}
	return out
}

// modelsIn gives the models that folders name for an account, with one of which nobody
// knows the name and one that comes later.
func modelsIn(account string, folders ...*wire.Folder) []string {
	names := []string{"", later}
	for _, f := range folders {
		names = append(names, f.Known[account]...)
		names = slices.AppendSeq(names, maps.Keys(f.Models[account]))
	}
	return names
}
