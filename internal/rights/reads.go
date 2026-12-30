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
	return slices.ContainsFunc(old, func(was wire.Folder) bool {
		f := Find(now, was.Path)
		up := f
		if f == nil {
			if up = Around(now, was.Path); up == nil {
				return false // no session works there
			}
		}
		for id, own := range accounts {
			for _, m := range modelsIn(id, &was, up) {
				_, set := was.Models[id][m]
				if level(&was, id, wire.Who) == wire.Asks { // a yes is no rule that asks, also where a later model does
					set = set || Marked(&was, id, wire.Who) || own && !JustAsks(old, &was, id, m)
				}
				if Level(&was, id, m) != wire.Asks || !set {
					continue
				}
				works := func(g *wire.Folder) bool { return Reach(g, id, m) != wire.No }
				if f == nil && works(up) || f != nil && own && JustAsks(now, f, id, m) && slices.ContainsFunc(outward(now, f), works) {
					return true
				}
			}
		}
		return false
	})
}

// modelsIn gives the models that folders name for an account, with one of which nobody
// knows the name and one that comes later.
func modelsIn(account string, folders ...*wire.Folder) []string {
	names := []string{"", "a model that does not exist yet"}
	for _, f := range folders {
		names = append(names, f.Known[account]...)
		names = slices.AppendSeq(names, maps.Keys(f.Models[account]))
	}
	return names
}
