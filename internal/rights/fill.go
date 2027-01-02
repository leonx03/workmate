package rights

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// One setting says how agents work on a computer. In a folder stands only what a
// person set there, with a mark in wire.Folder.Set. What has no mark follows the
// nearest folder around it that has one, or else the setting, and Fill writes
// that in the list. So who looks up a right has nothing to do with this.

// A Setting is that of one computer.
type Setting struct {
	Mode     string
	Chosen   bool                   // a person confirmed it
	Direct   bool                   // under Ask first also directly on the computer, which only a person turns on where it was not so
	Desk     bool                   // the switch of the desktop, which only a person turns
	Accounts map[string]bool        // all of them, and whether it is an own model
	Wide     func(path string) bool // whether a folder holds a home folder or a whole disk
}

// marks are what can be set for an account. Auto goes by the others, so it is
// the last.
var marks = []string{wire.Who, wire.Write, wire.Run, wire.Net, wire.Push, wire.Desk, wire.Auto}

// follow before a mark says that a person took it away. Fill takes that out.
const follow = "-"

// Marked reports whether a person set something in a folder: for an account, or
// under the empty name for all.
func Marked(f *wire.Folder, account, what string) bool { return slices.Contains(f.Set[account], what) }

// mark sets one, and unmark takes it away.
func mark(f *wire.Folder, account string, what ...string) {
	if f.Set == nil {
		f.Set = map[string][]string{}
	}
	for _, w := range what {
		list := slices.DeleteFunc(slices.Clone(f.Set[account]), func(x string) bool { return x == w || x == follow+w })
		f.Set[account] = append(list, w)
	}
}

func unmark(f *wire.Folder, account string, what ...string) {
	for _, w := range what {
		if Marked(f, account, w) {
			mark(f, account, follow+w)
			f.Set[account] = slices.DeleteFunc(f.Set[account], func(x string) bool { return x == w })
		}
	}
}

// markPlace keeps where sessions work, as it is now.
func markPlace(f *wire.Folder) {
	unplace(f)
	mark(f, "", wire.Place)
	if f.Sandbox {
		mark(f, "", wire.Sandbox)
	}
	if f.Direct {
		mark(f, "", wire.Direct)
	}
}

// unplace lets it follow.
func unplace(f *wire.Folder) {
	if Marked(f, "", wire.Place) {
		unmark(f, "", wire.Place)
		f.Set[""] = slices.DeleteFunc(f.Set[""], func(x string) bool { return x == wire.Sandbox || x == wire.Direct })
	}
}

// source gives the nearest folder around another one in which something is set.
func source(list []wire.Folder, f *wire.Folder, account, what string) *wire.Folder {
	for _, up := range outward(list, f) {
		if Marked(up, account, what) {
			return up
		}
	}
	return nil
}

// RuleOf gives the folder with the rule that counts in a folder for something: that
// one itself, or the nearest one around it in which it is set. Without a rule it is
// nil, and then the setting of the computer counts.
func RuleOf(list []wire.Folder, f *wire.Folder, account, what string) *wire.Folder {
	if Marked(f, account, what) {
		return f
	}
	return source(list, f, account, what)
}

// JustAsks reports whether an account asks before it works in a folder with a model, and
// nobody set that, there or in one around it. What is set there for that model counts. One
// whose name nobody knows can be any of them, so for that one each that has no yes there counts.
func JustAsks(list []wire.Folder, f *wire.Folder, account, model string) bool {
	for m, l := range f.Models[account] {
		if m == model || model == "" && Least(l, wire.Yes) != wire.Yes {
			return false
		}
	}
	return level(f, account, wire.Who) == wire.Asks && !Marked(f, account, wire.Who) && source(list, f, account, wire.Who) == nil
}

// SetToAsk reports whether somebody set that an account asks before it works in a folder with a
// model: for that model, or for the account there or in a folder around it. A model whose name
// nobody knows can be any of them.
func SetToAsk(list []wire.Folder, f *wire.Folder, account, model string) bool {
	if l, ok := f.Models[account][model]; ok && model != "" {
		return Least(l, wire.Yes) == wire.Asks
	}
	for _, l := range f.Models[account] {
		if model == "" && Least(l, wire.Yes) == wire.Asks {
			return true
		}
	}
	return level(f, account, wire.Who) == wire.Asks && RuleOf(list, f, account, wire.Who) != nil
}

// outward gives the linked folders around another one, the nearest first.
func outward(list []wire.Folder, f *wire.Folder) (out []*wire.Folder) {
	for i := range list {
		if g := &list[i]; g.Path != f.Path && Within(g.Path, f.Path) {
			out = append(out, g)
		}
	}
	slices.SortStableFunc(out, func(a, b *wire.Folder) int { return cmp.Compare(len(b.Path), len(a.Path)) })
	return out
}

// inward gives all folders, with each one after those around it.
func inward(list []wire.Folder) (out []*wire.Folder) {
	for i := range list {
		out = append(out, &list[i])
	}
	slices.SortStableFunc(out, func(a, b *wire.Folder) int { return cmp.Compare(len(a.Path), len(b.Path)) })
	return out
}

// level gives what a folder says of an account, and set changes it. Auto is yes
// or no.
func level(f *wire.Folder, account, what string) string {
	r := Of(f, account)
	switch what {
	case wire.Who:
		return use(r)
	case wire.Auto:
		return yesNo(slices.Contains(f.Always[account], kinds.Auto))
	case wire.Desk:
		return cmp.Or(r.Desk, wire.No)
	}
	return *field(&r, what)
}

func set(f *wire.Folder, account, what, to string) {
	switch what {
	case wire.Auto:
		on := slices.Contains(f.Always[account], kinds.Auto)
		if to == wire.Yes && !on {
			f.Always[account] = append(f.Always[account], kinds.Auto)
		} else if to != wire.Yes && on {
			f.Always[account] = slices.DeleteFunc(f.Always[account], func(k string) bool { return k == kinds.Auto })
		}
		return
	case wire.Who:
		r := Of(f, account)
		if r.Use = to; to == wire.Yes {
			r.Use = ""
		}
		f.Who[account] = r
		return
	}
	r := Of(f, account)
	*field(&r, what) = to
	f.Who[account] = tidy(r)
}

// asks reports whether one of the four rights of an account is on ask.
func asks(f *wire.Folder, account string) bool {
	r := Of(f, account)
	return slices.Contains([]string{r.Write, r.Run, r.Net, r.Push}, wire.Asks)
}

// GoesOn reports whether commands of an account go on in a folder without a
// question, also directly on the computer if that is on there.
func GoesOn(f *wire.Folder, account string) bool {
	return slices.Contains(f.Always[account], kinds.Auto) && !asks(f, account)
}

// Free reports whether commands of an account go on in a folder without a question:
// auto mode, and a yes for each right. Directly on the computer that only counts
// where direct work is on.
func Free(f *wire.Folder, account string) bool {
	r := Of(f, account)
	return GoesOn(f, account) && r.Run == wire.Yes && r.Write == wire.Yes
}

// Onward is a folder with the accounts whose commands directly on the computer go
// on there without a question.
type Onward struct {
	Folder   string   `json:"folder"`
	Accounts []string `json:"accounts"`
}

// Goes gives all of those in a list, for a person to see before they choose.
func Goes(list []wire.Folder, accounts []string) []Onward {
	out := []Onward{}
	for i := range list {
		f, x := &list[i], Onward{Folder: list[i].Path}
		for _, id := range accounts {
			if f.Direct && Ever(f, id) && Free(f, id) {
				x.Accounts = append(x.Accounts, id)
			}
		}
		if len(x.Accounts) > 0 {
			out = append(out, x)
		}
	}
	return out
}

// Unopened gives a list without direct work where only a setting that is
// gone gave it: an older app does not keep that one. Nobody gets more by that.
func Unopened(list []wire.Folder) []wire.Folder {
	list = Clone(list)
	for i := range list {
		if f := &list[i]; f.Direct && RuleOf(list, f, "", wire.Place) == nil {
			f.Sandbox, f.Direct = true, false
		}
	}
	return list
}

// says is what the setting gives where nobody set anything. A setting that is
// not known counts as asking first.
func (s Setting) says(f *wire.Folder, what string) string {
	switch {
	case what == wire.Auto:
		return yesNo(s.Mode == wire.ModeAuto)
	case what == wire.Desk: // never without a question; see App.startDesk
		if s.Desk {
			return wire.Asks
		}
		return wire.No
	case s.Mode == wire.ModeAuto || s.Mode == wire.ModeSandbox:
		return wire.Yes
	case what == wire.Write || what == wire.Run:
		if s.Wide == nil || !s.Wide(f.Path) {
			return wire.Yes
		}
	}
	return wire.Asks
}

// follows gives what something without a mark is, and whether that comes from a
// folder around it. The rights of the folder itself have to be right already.
func (s Setting) follows(list []wire.Folder, f *wire.Folder, account, what string) (to string, around bool) {
	to = s.says(f, what)
	if up := source(list, f, account, what); up != nil {
		to, around = level(up, account, what), true
	}
	if what == wire.Auto && to == wire.Yes && asks(f, account) {
		to = wire.No
	}
	return to, around
}

func (s Setting) place(list []wire.Folder, f *wire.Folder) (sandbox, direct, around bool) {
	if up := source(list, f, "", wire.Place); up != nil {
		return Marked(up, "", wire.Sandbox), Marked(up, "", wire.Direct), true
	}
	return true, s.Mode == wire.ModeAuto || s.Mode == wire.ModeAsk && s.Direct, false
}

// Fill gives a list with everything filled in that nobody set. Until a person
// confirmed the setting, what follows nothing but the setting stays as it is:
// an account or folder that is new begins as it always did. The desktop has a
// switch of its own, so that always follows.
func Fill(list []wire.Folder, s Setting) []wire.Folder {
	list = Clone(list)
	settleWho(list)
	ids := slices.Sorted(maps.Keys(s.Accounts))
	for _, f := range inward(list) {
		if Marked(f, "", wire.Place) {
			f.Sandbox, f.Direct = Marked(f, "", wire.Sandbox), Marked(f, "", wire.Direct)
		} else if sandbox, direct, around := s.place(list, f); around || s.Chosen || Marked(f, "", follow+wire.Place) {
			f.Sandbox, f.Direct = sandbox, direct
		}
		if s.Mode == wire.ModeSandbox {
			f.Sandbox, f.Direct = true, false
		}
		for _, id := range ids {
			_, in := f.Who[id]
			if !in && Marked(f, "", wire.Others) { // it came later
				set(f, id, wire.Who, wire.No)
				mark(f, id, wire.Who)
			}
			for _, what := range marks {
				if Marked(f, id, what) {
					continue
				}
				if to, around := s.follows(list, f, id, what); (around || s.Chosen || what == wire.Desk || Marked(f, id, follow+what)) && to != level(f, id, what) || s.Chosen && !in && what == wire.Who {
					set(f, id, what, to)
				}
			}
			if s.Chosen && (s.Mode == wire.ModeAuto || s.Mode == wire.ModeSandbox) {
				delete(f.Known, id) // so a model that comes later is not another one
			}
		}
	}
	for i := range list {
		f := &list[i]
		for id, l := range f.Set {
			if l = slices.DeleteFunc(l, func(x string) bool { return strings.HasPrefix(x, follow) }); len(l) == 0 {
				delete(f.Set, id)
			} else {
				f.Set[id] = l
			}
		}
		if len(f.Set) == 0 {
			f.Set = nil
		}
	}
	return list
}

// Settle chooses the setting for a computer that has none yet, and marks the
// rules that it has. Nobody gets more by that. The setting is that they go on by
// themselves if an account had it all in the work folder, or without one in the
// outermost linked folder.
func Settle(list []wire.Folder, s Setting) (mode string, out []wire.Folder) {
	mode = wire.ModeAsk
	for i := range list {
		f := &list[i]
		if root := slices.ContainsFunc(list, func(f wire.Folder) bool { return f.Root }); root && !f.Root || !root && len(outward(list, f)) > 0 {
			continue
		}
		for id := range s.Accounts {
			if hadAll(f, id) {
				mode = wire.ModeAuto
			}
		}
	}
	s.Mode = mode
	return mode, Keep(list, s)
}

// hadAll reports whether an account had it all in a folder, before there was a
// setting: auto mode, all commands, direct work, and a yes for working there and
// for each right.
func hadAll(f *wire.Folder, account string) bool {
	r := Of(f, account)
	return f.Direct && slices.Contains(f.Always[account], kinds.Any) && slices.Contains(f.Always[account], kinds.Auto) &&
		use(r) == wire.Yes && r.Write == wire.Yes && r.Run == wire.Yes && r.Net == wire.Yes && r.Push == wire.Yes
}

// Keep marks the rules in a list from before there was a setting: each no, and
// all that differs from the folder around it or from the setting.
func Keep(list []wire.Folder, s Setting) []wire.Folder {
	was := list
	list = Clone(list)
	for i := range list {
		f := &list[i]
		f.Set = nil
		for id := range s.Accounts {
			if !slices.Contains(f.Always[id], kinds.Auto) || hadAll(f, id) {
				continue
			}
			// Auto mode answered these, and is now only for who has it all.
			for _, what := range []string{wire.Write, wire.Net, wire.Push} {
				if level(f, id, what) == wire.Asks && !(what != wire.Net && comesFromElsewhere(was, f, id)) && !(what == wire.Push && slices.Contains(f.Always[id], kinds.Any)) {
					set(f, id, what, wire.Yes)
				}
			}
			set(f, id, wire.Auto, wire.No)
		}
	}
	for _, f := range inward(list) {
		if sandbox, direct, _ := s.place(list, f); f.Sandbox != sandbox || f.Direct != direct {
			markPlace(f)
		}
		for id, own := range s.Accounts {
			_, in := f.Who[id]
			for _, what := range marks {
				is := level(f, id, what)
				to, around := s.follows(list, f, id, what)
				asks := !around && s.Mode != wire.ModeAuto && s.Mode != wire.ModeSandbox
				switch {
				case own && in && what == wire.Who && is == wire.Asks: // it reads there if nobody set it
					mark(f, id, what)
				case is == to && (is != wire.No || what == wire.Auto || what == wire.Desk):
				case what == wire.Desk && is == wire.No && !around: // it began like that, so nobody set it
				case asks && !in: // nobody set it, so it goes on as it was, and follows later
				case asks && own && what == wire.Who && began(f, id):
				default:
					set(f, id, what, is)
					mark(f, id, what)
				}
			}
		}
		if closed(list, f, s) {
			reserve(f)
		}
	}
	return list
}

// began reports whether an own model has in a folder what it got there by itself.
func began(f *wire.Folder, account string) bool {
	r := Of(f, account)
	return use(r) == wire.Yes && r.Net == wire.Asks && r.Push == wire.Asks && r.Write == r.Run && r.Write != wire.No
}

// comesFromElsewhere reports whether sessions of an account in another folder
// could change files in this one, or push there. From there that asked, also in
// auto mode.
func comesFromElsewhere(list []wire.Folder, f *wire.Folder, account string) bool {
	return slices.ContainsFunc(list, func(g wire.Folder) bool {
		return g.Path != f.Path && (Of(&g, account).Write == wire.Yes || slices.ContainsFunc(g.Always[account], func(k string) bool { return k == kinds.Auto || k == kinds.Any }))
	})
}

// reserve keeps a folder for who may work there now.
func reserve(f *wire.Folder) {
	mark(f, "", wire.Others)
	for id := range f.Who {
		if level(f, id, wire.Who) == wire.Yes {
			mark(f, id, wire.Who)
		}
	}
}

// closed reports whether a folder was only for some accounts: those have a yes,
// and all others a no. The folder that the setting comes from is not one of
// these, or no account that is new could work anywhere.
func closed(list []wire.Folder, f *wire.Folder, s Setting) bool {
	outer := []*wire.Folder{}
	for i := range list {
		if len(outward(list, &list[i])) == 0 {
			outer = append(outer, &list[i])
		}
	}
	if f.Root || len(outer) == 1 && outer[0].Path == f.Path && !slices.ContainsFunc(list, func(f wire.Folder) bool { return f.Root }) {
		return false
	}
	some, others := false, false
	for id := range s.Accounts {
		switch level(f, id, wire.Who) {
		case wire.Yes:
			some = true
		case wire.No:
			others = true
		default:
			return false
		}
	}
	return some && others
}

// Loosen takes the mark of a yes, or of the most that there is, away again if it says the same as what would
// be there without it. Then it is no rule of the folder.
func Loosen(list []wire.Folder, s Setting, c wire.Change) []wire.Folder {
	what := c.What
	switch {
	case c.To != most(what) || c.Model != "":
		return list
	case what == wire.Always && (c.Allow == kinds.Auto || c.Allow == kinds.Any):
		what = wire.Auto
	case what == wire.Sandbox || what == wire.Direct:
		what = wire.Place
	case !slices.Contains(marks, what):
		return list
	}
	list = Clone(list)
	f := Find(list, c.Folder)
	if f == nil || !Marked(f, c.Account, what) {
		return list
	}
	if what == wire.Place {
		if sandbox, direct, _ := s.place(list, f); f.Sandbox == sandbox && f.Direct == direct {
			unplace(f)
		}
	} else if to, _ := s.follows(list, f, c.Account, what); to == level(f, c.Account, what) {
		unmark(f, c.Account, what)
	}
	return Fill(list, s)
}

// handDown gives the folders in one that goes away what they had from there, so
// that nobody gets more in them.
func handDown(list []wire.Folder, f *wire.Folder) {
	for i := range list {
		g := &list[i]
		if g.Path == f.Path || !Within(f.Path, g.Path) {
			continue
		}
		if !Marked(g, "", wire.Place) && source(list, g, "", wire.Place) == f {
			markPlace(g)
		}
		if Marked(f, "", wire.Others) && outward(list, g)[0] == f {
			mark(g, "", wire.Others)
		}
		for id := range f.Set {
			for _, what := range marks {
				if id != "" && !Marked(g, id, what) && source(list, g, id, what) == f {
					mark(g, id, what)
				}
			}
		}
	}
}

// Wider reports whether somebody gets more in one of the folders than before. A
// folder that is new is compared with the one that counted there.
func Wider(old, now []wire.Folder) bool {
	return slices.ContainsFunc(now, func(f wire.Folder) bool {
		was := Around(old, f.Path)
		return was != nil && !covers(*was, f)
	})
}

// Hold takes care that a change from elsewhere does not let commands go on that
// asked before: a right that goes from ask to no is no question any more.
func Hold(old, now []wire.Folder) []wire.Folder {
	now = Clone(now)
	for i := range now {
		f := &now[i]
		was := Around(old, f.Path)
		if was == nil {
			continue
		}
		for id := range f.Who {
			if GoesOn(f, id) && !GoesOn(was, id) {
				set(f, id, wire.Auto, wire.No)
				mark(f, id, wire.Auto)
			}
		}
	}
	return now
}
