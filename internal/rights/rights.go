// Package rights holds the rules about who may do what in a linked folder.
package rights

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// Default is what an account may do in a new folder, once it may work there:
// work, and ask before anything leaves it.
var Default = wire.Rule{Write: wire.Yes, Run: wire.Yes, Net: wire.Asks, Push: wire.Asks}

var levels = []string{wire.Yes, wire.Asks, wire.No}

// Least returns the narrower of two levels. What is not a level counts as no.
func Least(a, b string) string {
	i, j := slices.Index(levels, a), slices.Index(levels, b)
	if i < 0 || j < 0 {
		return wire.No
	}
	return levels[max(i, j)]
}

// Find returns a linked folder.
func Find(list []wire.Folder, path string) *wire.Folder {
	if i := slices.IndexFunc(list, func(f wire.Folder) bool { return f.Path == path }); i >= 0 {
		return &list[i]
	}
	return nil
}

// Clone copies a list, so that a change does not show in the old one.
func Clone(list []wire.Folder) []wire.Folder {
	out := make([]wire.Folder, len(list))
	for i, f := range list {
		out[i] = f
		if out[i].Who = maps.Clone(f.Who); out[i].Who == nil {
			out[i].Who = map[string]wire.Rule{}
		}
		out[i].Models, out[i].Known = map[string]map[string]string{}, maps.Clone(f.Known)
		for id, m := range f.Models {
			out[i].Models[id] = maps.Clone(m)
		}
	}
	return out
}

func field(r *wire.Rule, what string) *string {
	return map[string]*string{wire.Write: &r.Write, wire.Run: &r.Run, wire.Net: &r.Net, wire.Push: &r.Push}[what]
}

// Apply returns the list after a change, and whether that gives anyone more
// than before.
func Apply(list []wire.Folder, c wire.Change) (out []wire.Folder, wider bool, err error) {
	out = Clone(list)
	f := Find(out, c.Folder)
	yes := c.To == wire.Yes
	if !yes && c.To != wire.No && (c.To != wire.Asks || c.What != wire.Who && field(&wire.Rule{}, c.What) == nil) && (c.To != "" || c.What != wire.Who || c.Model == "") {
		return nil, false, fmt.Errorf("%q cannot be set to %q", c.What, c.To)
	}
	if c.What == wire.Link {
		switch {
		case c.Folder == "":
			return nil, false, errors.New("which folder?")
		case yes && f == nil:
			return append(out, wire.Folder{Path: c.Folder, Sandbox: true, Who: map[string]wire.Rule{}}), true, nil
		case !yes && f != nil:
			return slices.DeleteFunc(out, func(f wire.Folder) bool { return f.Path == c.Folder }), false, nil
		}
		return out, false, nil
	}
	if f == nil {
		return nil, false, errors.New("this folder is not linked: " + c.Folder)
	}
	switch c.What {
	case wire.Sandbox:
		// Without the sandbox, work that had a wall would lose it.
		wider = !yes && f.Sandbox
		f.Sandbox = yes
	case wire.Direct:
		wider = yes && !f.Direct
		f.Direct = yes
	case wire.VPN:
		wider = !yes && !f.NoVPN
		f.NoVPN = !yes
	case wire.Who:
		old := Clone([]wire.Folder{*f})
		if c.Model != "" {
			if f.Models[c.Account] == nil {
				f.Models[c.Account] = map[string]string{}
			}
			f.Models[c.Account][c.Model] = c.To
			if c.To == "" {
				delete(f.Models[c.Account], c.Model)
			}
			f.Who[c.Account] = Of(f, c.Account)
		} else {
			r, in := f.Who[c.Account]
			if !in {
				r = Default
			}
			if r.Use = c.To; yes {
				r.Use = ""
			}
			f.Who[c.Account] = r
		}
		wider = more(&old[0], f, c.Account)
	default:
		r := Of(f, c.Account)
		level := field(&r, c.What)
		if level == nil {
			return nil, false, fmt.Errorf("unknown right %q", c.What)
		}
		wider = Least(*level, c.To) != c.To
		*level = c.To
		f.Who[c.Account] = r
	}
	if !f.Sandbox && !f.Direct {
		return nil, false, errors.New("a folder needs the sandbox, direct work, or both; unlink it to stop all work there")
	}
	return out, wider, nil
}

// Same reports whether two lists say the same.
func Same(a, b []wire.Folder) bool {
	return slices.EqualFunc(a, b, func(f, g wire.Folder) bool {
		return f.Path == g.Path && f.Sandbox == g.Sandbox && f.Direct == g.Direct && f.NoVPN == g.NoVPN && maps.Equal(f.Who, g.Who) &&
			sameModels(f.Models, g.Models) && maps.EqualFunc(f.Known, g.Known, slices.Equal)
	})
}

// sameModels passes over accounts without a model of their own.
func sameModels(a, b map[string]map[string]string) bool {
	in := func(a, b map[string]map[string]string) bool {
		for id, m := range a {
			if !maps.Equal(m, b[id]) {
				return false
			}
		}
		return true
	}
	return in(a, b) && in(b, a)
}

var names = map[string]string{wire.Write: "change files", wire.Run: "run commands", wire.Net: "use the internet", wire.Push: "push to the repository"}

// Describe tells what differs between two lists, one line for each thing.
// Workmate shows this to a person instead of the words of an agent.
func Describe(old, now []wire.Folder, account func(id string) string) []string {
	out := []string{}
	add := func(f, text string, args ...any) { out = append(out, f+": "+fmt.Sprintf(text, args...)) }
	for _, f := range old {
		if Find(now, f.Path) == nil {
			add(f.Path, "not linked any more")
		}
	}
	for _, f := range now {
		was := Find(old, f.Path)
		if was == nil {
			add(f.Path, "linked")
			was = &wire.Folder{}
		}
		if f.Sandbox != was.Sandbox {
			add(f.Path, "work in the sandbox: %s → %s", yesNo(was.Sandbox), yesNo(f.Sandbox))
		}
		if f.Direct != was.Direct {
			add(f.Path, "work directly on this computer, without a wall: %s → %s", yesNo(was.Direct), yesNo(f.Direct))
		}
		if f.NoVPN != was.NoVPN {
			add(f.Path, "the sandbox goes through the VPN: %s → %s", yesNo(!was.NoVPN), yesNo(!f.NoVPN))
		}
		ids := slices.Collect(maps.Keys(f.Who))
		for id := range was.Who {
			if _, in := f.Who[id]; !in {
				ids = append(ids, id)
			}
		}
		slices.SortFunc(ids, func(a, b string) int { return strings.Compare(account(a), account(b)) })
		for _, id := range ids {
			a, b := Of(was, id), Of(&f, id)
			if x, y := use(a), use(b); x != y {
				add(f.Path, "%s may work here: %s → %s", account(id), x, y)
			}
			models := slices.Collect(maps.Keys(f.Models[id]))
			for m := range was.Models[id] {
				if _, in := f.Models[id][m]; !in {
					models = append(models, m)
				}
			}
			slices.Sort(models)
			for _, m := range models {
				if f.Models[id][m] != was.Models[id][m] {
					add(f.Path, "%s with %s may work here: %s → %s", account(id), m, Level(was, id, m), Level(&f, id, m))
				}
			}
			if later := slices.DeleteFunc(slices.Clone(f.Known[id]), func(m string) bool { return slices.Contains(was.Known[id], m) }); len(later) > 0 && len(was.Known[id]) > 0 {
				add(f.Path, "%s: what counts for the account now counts for %s too", account(id), strings.Join(later, ", "))
			}
			for _, what := range []string{wire.Write, wire.Run, wire.Net, wire.Push} {
				if x, y := *field(&a, what), *field(&b, what); x != y {
					add(f.Path, "%s may %s: %s → %s", account(id), names[what], x, y)
				}
			}
		}
	}
	return out
}

func use(r wire.Rule) string {
	if r.Use == "" {
		return wire.Yes
	}
	return r.Use
}

func yesNo(b bool) string {
	if b {
		return wire.Yes
	}
	return wire.No
}

// Base is the last part of a path of any system. Folders with the same name
// count as the same one on several computers.
func Base(path string) string {
	path = strings.TrimRight(path, `/\`)
	return strings.ToLower(path[strings.LastIndexAny(path, `/\`)+1:])
}
