package rights

import (
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// A session has yeses of its own beside the rules. A Place is where such a session is: the rules,
// and its folder by them. After a move both can be others, also for one in a folder around it.
type Place struct {
	List []wire.Folder
	Path string
}

// Wakes reports whether a yes that somebody has for one session begins to do something at another
// place: it did nothing, or the same went on there without it. An own model reads more, so who
// asks says whether the account is one.
//
// It goes by able, as the table of a move does, and looks at each model that a folder names. So a
// yes that one of them could not use counts too.
func Wakes(was, now Place, account, kind string, s Setting) bool {
	repos, lands := both(was, now), []string{}
	if repo, ok := strings.CutPrefix(kind, kinds.Land); ok {
		lands = append(lands, repo)
	}
	does := func(x Place, model string) map[string]string {
		f := Around(x.List, x.Path)
		if f == nil || slices.Contains(f.Always[account], kind) || GoesOn(f, account) && kinds.ByAuto(kind) || len(lands) > 0 && Lands(x.List, lands[0]) {
			return nil // without it all is the same
		}
		g := Clone([]wire.Folder{*f})[0]
		g.Always[account] = append(g.Always[account], kind)
		c := able(x.List, x.Path, &g, account, model, s.Accounts[account], s.asks(), repos, lands, nil)
		return c[thing(wire.Change{What: wire.Always, Allow: kind})]
	}
	return slices.ContainsFunc(modelsOf(account, was, now), func(m string) bool {
		a := does(was, m)
		for part, l := range does(now, m) {
			if gains(orNo(a[part]), l) {
				return true
			}
		}
		return false
	})
}

// More reports whether a model of an account can do anything at the second place that it could
// not at the first.
func More(was, now Place, account, model string, s Setting) bool {
	f, g := Around(was.List, was.Path), Around(now.List, now.Path)
	if g == nil {
		return false
	}
	a, repos := can{}, both(was, now)
	if f != nil {
		a = able(was.List, was.Path, f, account, model, s.Accounts[account], s.asks(), repos, nil, nil)
	}
	for what, parts := range able(now.List, now.Path, g, account, model, s.Accounts[account], s.asks(), repos, nil, nil) {
		for part, l := range parts {
			if gains(orNo(a[what][part]), l) {
				return true
			}
		}
	}
	return false
}

func orNo(level string) string {
	if level == "" {
		return wire.No
	}
	return level
}

// both gives the repositories that sessions get at one of the two places.
func both(was, now Place) (out []string) {
	for _, r := range slices.Concat(gives(was.List, was.Path), gives(now.List, now.Path)) {
		if !holds(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// modelsOf gives the models of an account that a folder in either list names, and the others.
func modelsOf(account string, was, now Place) []string {
	d := differ{old: was.List, now: now.List}
	return d.models(account)
}
