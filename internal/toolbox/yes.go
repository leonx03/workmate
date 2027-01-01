package toolbox

import (
	"maps"
	"slices"
	"strings"
)

// The rules of a tool are at the server, which cannot tell the window of a computer from a program
// on it. So each computer keeps what a person said yes to in its own window. Both halves have to
// allow an action, and the strictest of the two counts.

// Yes is what a person said yes to on one computer, for one tool, as it stood then.
type Yes struct {
	At      string            `json:"at"`    // a hash of the address
	Round   int               `json:"round"` // of the sign-in then
	Folders []string          `json:"folders"`
	Not     []string          `json:"not,omitempty"`
	Who     []Who             `json:"who"`
	Uses    map[string]Choice `json:"uses,omitempty"`   // by the sum of the action
	Direct  bool              `json:"direct,omitempty"` // also outside the sandbox
	Sums    []string          `json:"sums,omitempty"`   // of version 1: these once per session
}

// Upgraded gives a yes of version 1 the form of now.
func (y Yes) Upgraded() Yes {
	if y.Uses == nil {
		y.Uses = map[string]Choice{}
		for _, sum := range y.Sums {
			y.Uses[sum] = Once
		}
	}
	y.Sums = nil
	return y
}

// Act is one thing by which the yes of a computer changes: what a person did in its window, or a
// folder there that got another name. It is one of four.
type Act struct {
	Computer string // this one

	// A person chose something for a tool. Tool is what they had before them, and Chose what they made
	// of it. With UseHere that is all that stood there, and Chose is left out.
	Tool    View
	Chose   Rules
	UseHere bool

	// The switch for what is added or changed on another computer, with the tools that there are.
	Switch *bool
	Tools  []View

	// A folder got another name or place. Nobody says yes for this computer on a phone.
	From, To string
	Phone    bool

	// Folders were unlinked or an account was removed there. This is what stays.
	Stays    bool
	Names    []string
	Accounts []Who
}

// next is the rule of a yes, for each thing apart that a tool may be allowed: what a person makes
// wider here counts. Of all else the yes is what it was, and never more than what they chose now. So
// what waits goes on waiting, and what they take away is gone, also when somebody gives it back.
func next(yes, seen, chosen Choice) Choice {
	if seen.Stricter(chosen) {
		return chosen
	}
	return Strictest(yes, chosen)
}

func nextOn(yes, seen, chosen bool) bool {
	as := map[bool]Choice{true: Itself, false: Off}
	return next(as[yes], as[seen], as[chosen]) == Itself
}

// Next is what this computer allows after that. All that makes or changes a yes goes through it: see
// TestOnlyNextMakesAYes.
func (h Half) Next(a Act) Half {
	tools, made := map[string]Yes{}, map[string]map[string]int{}
	maps.Copy(tools, h.Tools)
	for name, ids := range h.Made {
		made[name] = map[string]int{}
		maps.Copy(made[name], ids)
	}
	h.Tools, h.Made = tools, made
	switch {
	case a.To != "":
		h.renamed(a.From, a.To, a.Phone)
	case a.Stays:
		h.stays(a.Names, a.Accounts)
	case a.Switch != nil:
		h.All = *a.Switch
		for _, v := range a.Tools {
			if on := h.On(v, a.Computer); h.All && on.Is != IsOff && !on.Direct { // it takes what waits, for the sandbox only
				h.nextMade(v, nil, v.Folders)
			}
		}
	default:
		h.nextTool(a)
	}
	return h
}

func (h Half) nextTool(a Act) {
	v, seen, chosen := a.Tool, a.Tool.rules(), a.Chose
	on := h.On(v, a.Computer)
	direct := slices.Contains(chosen.Direct, a.Computer)
	if a.UseHere {
		chosen, direct = seen, on.Direct // that it works directly is never a part of it
	}
	// Here a person looks at the whole tool, and all that the page shows counts.
	all := a.UseHere || !v.Looked || on.Is == IsOff
	if all {
		seen = Rules{}
	}
	here := slices.Contains(chosen.Computers, a.Computer)
	if !here {
		chosen = Rules{}
	}
	h.nextMade(v, seen.Folders, chosen.Folders)
	y, has := h.Of(v.ID, v.At, v.Since)
	if delete(h.Tools, v.ID); !has {
		y = Yes{}
	}
	if !here || !has && !all && !direct { // without a yes the whole tool waits
		return
	}
	x := Yes{At: v.At, Round: y.Round, Who: []Who{}, Uses: map[string]Choice{}, Direct: direct}
	if all || !has {
		x.Round = v.Round
	}
	x.Folders, x.Not = h.nextFolders(y, seen, chosen)
	for _, w := range chosen.Who {
		w.Models = slices.DeleteFunc(slices.Clone(w.Models), func(m string) bool {
			return !nextOn(Has(y.Who, w.Kind, w.Name, m), Has(seen.Who, w.Kind, w.Name, m), true)
		})
		if len(w.Models) > 0 && h.knows(w) {
			x.Who = append(x.Who, w)
		}
	}
	for _, r := range v.Actions {
		c, shown := chosen.Actions[r.Sum]
		was := seen.Actions[r.Sum]
		if !shown { // then the server leaves it as it was
			c, was = r.Use, r.Use
		}
		if c = next(y.Uses[r.Sum], was, c); c != Off && c.known() {
			x.Uses[r.Sum] = c
		}
	}
	h.Tools[v.ID] = x
}

// nextFolders goes by each folder that has a choice somewhere: between those nothing differs. A name
// that is not on this computer is never in it.
func (h Half) nextFolders(y Yes, seen, chosen Rules) (on, not []string) {
	all := slices.Concat(y.Folders, y.Not, seen.Folders, seen.Not, chosen.Folders, chosen.Not)
	slices.Sort(all) // a folder before what is in it
	on = []string{}
	for _, f := range slices.Compact(all) {
		_, had := Nearest(f, y.Folders, y.Not)
		_, was := Nearest(f, seen.Folders, seen.Not)
		_, is := Nearest(f, chosen.Folders, chosen.Not)
		_, around := Nearest(f, on, not)
		// One that says the same as the folder around it stays if a person chose it: it can get another place.
		if yes := h.has(f) && nextOn(had, was, is); yes && (!around || slices.Contains(chosen.Folders, f)) {
			on = append(on, f)
		} else if !yes && (around || slices.Contains(chosen.Not, f)) {
			not = append(not, f)
		}
	}
	return on, not
}

// nextMade is the same for the folders that got their name on a phone. Each has one yes for all that is
// chosen in it.
func (h Half) nextMade(v View, seen, chosen []string) {
	for name, ids := range h.Made {
		round, yes := ids[v.ID]
		yes = yes && round >= v.Since
		in := slices.DeleteFunc(slices.Clone(chosen), func(f string) bool { return !AnyIn(name, f) })
		if len(in) == 0 || slices.ContainsFunc(in, func(f string) bool { return !nextOn(yes, slices.Contains(seen, f), true) }) {
			delete(ids, v.ID)
		} else if !yes {
			ids[v.ID] = v.Round
		}
	}
}

// stays takes what is not on this computer any more out of each yes. Another folder or account that
// gets the same name later waits for a yes of its own.
func (h Half) stays(names []string, accounts []Who) {
	now := Half{Names: names, Accounts: accounts}
	for id, y := range h.Tools {
		y.Folders = slices.DeleteFunc(slices.Clone(y.Folders), func(f string) bool { return h.has(f) && !now.has(f) })
		y.Who = slices.DeleteFunc(slices.Clone(y.Who), func(w Who) bool { return h.knows(w) && !now.knows(w) })
		h.Tools[id] = y
	}
}

// has reports whether a name is that of a folder here, or of one around it or in it.
func (h Half) has(folder string) bool {
	return slices.ContainsFunc(h.Names, func(n string) bool { return AnyIn(n, folder) || AnyIn(folder, n) })
}

func (h Half) knows(w Who) bool {
	return slices.ContainsFunc(h.Accounts, func(x Who) bool { return x.Kind == w.Kind && x.Name == w.Name })
}

// rules are the choices that a page shows for a tool.
func (v View) rules() Rules {
	r := Rules{Computers: v.Computers, Direct: v.Direct, Folders: v.Folders, Not: v.Not, Who: v.Who, Actions: map[string]Choice{}}
	for _, a := range v.Actions {
		if r.Actions[a.Sum] = a.Use; a.Fresh {
			r.Actions[a.Sum] = Off
		}
	}
	return r
}

// Half is what one computer allows.
type Half struct {
	All   bool           `json:"all,omitempty"` // what is added or changed elsewhere may work in the sandbox too
	Tools map[string]Yes `json:"tools"`         // by the ID of the tool
	// Made are the folders that a person made or renamed on a phone, by name, with the tools for
	// which the window said yes since, and the number of their sign-in then. What is chosen for such a
	// folder itself waits for that.
	Made     map[string]map[string]int `json:"made,omitempty"`
	Names    []string                  `json:"names"`    // of the linked folders
	Accounts []Who                     `json:"accounts"` // without models
}

// Of gives the yes for a tool, if it is for this address and this account at the service.
func (h Half) Of(tool, at string, since int) (y Yes, ok bool) {
	y, ok = h.Tools[tool]
	return y, ok && y.At == at && y.Round >= since
}

// made reports whether the choice at this place waits, because a phone gave the folder its name.
func (h Half) made(at, tool string, since int) (name string, waits bool) {
	for _, name := range slices.Sorted(maps.Keys(h.Made)) {
		if round, yes := h.Made[name][tool]; AnyIn(name, at) && !(yes && round >= since) {
			return name, true
		}
	}
	return "", false
}

// Lets is what this computer allows of an action, for a session in the folder with this name. It
// is never more than the server said.
func (h Half) Lets(o Offer, s Session) Choice {
	at, on := Nearest(s.Folder, o.Folder, o.Not)
	if _, waits := h.made(at, o.Tool, o.Since); !on || waits {
		return Off
	}
	c := Off
	y, has := h.Of(o.Tool, o.At, o.Since)
	if _, in := Nearest(s.Folder, y.Folders, y.Not); has && in && Has(y.Who, s.Kind, s.Account, s.Model) {
		c = y.Uses[o.Action.Sum]
	}
	switch {
	case !s.Sandbox && !(has && y.Direct):
		return Off
	case s.Sandbox && h.All:
		c = o.Use
	}
	if c = Strictest(o.Use, c); !c.known() {
		return Off
	}
	return c
}

// Is says how a tool is on a computer.
type Is string

const (
	IsOff     Is = "off"     // the server has it off there
	IsOn      Is = "on"      // both halves have it on
	IsWaits   Is = "waits"   // nobody said yes there
	IsMore    Is = "more"    // it works there, and what was made wider since waits
	IsUnknown Is = "unknown" // that computer did not say it since the server started
)

// On is that, with what waits.
type On struct {
	Is      Is       `json:"is"`
	Direct  bool     `json:"direct"`            // it works outside the sandbox there too
	Only    bool     `json:"only,omitempty"`    // what waits only waits for that; in the sandbox it works
	Folders []string `json:"folders,omitempty"` // these wait
	Who     []Who    `json:"who,omitempty"`
	Actions []string `json:"actions,omitempty"` // by name
	Made    []string `json:"made,omitempty"`    // folders that a phone made or renamed
}

// On compares the rules of a tool with what a person said yes to on the computer with this ID. What
// names a folder or an account that is not there does not wait.
func (h Half) On(v View, computer string) (on On) {
	if computer == "" || !slices.Contains(v.Computers, computer) {
		return On{Is: IsOff}
	}
	y, has := h.Of(v.ID, v.At, v.Since)
	for _, f := range v.Folders {
		if name, waits := h.made(f, v.ID, v.Since); waits && !slices.Contains(on.Made, name) {
			on.Made = append(on.Made, name)
		}
	}
	if !has {
		if on.Is = IsWaits; h.All {
			if on.Is = IsOn; len(on.Made) > 0 {
				on.Is = IsMore
			}
		}
		return on
	}
	on.Direct = y.Direct && slices.Contains(v.Direct, computer)
	for _, f := range v.Folders {
		if _, yes := Nearest(f, y.Folders, y.Not); !yes && h.has(f) {
			on.Folders = append(on.Folders, f)
		}
	}
	for _, f := range y.Not { // off then, and on now by the folder around it
		if _, yes := Nearest(f, v.Folders, v.Not); yes && h.has(f) && !slices.Contains(on.Folders, f) {
			on.Folders = append(on.Folders, f)
		}
	}
	for _, w := range v.Who {
		more := slices.DeleteFunc(slices.Clone(w.Models), func(m string) bool { return Has(y.Who, w.Kind, w.Name, m) })
		if len(more) > 0 && h.knows(w) {
			on.Who = append(on.Who, Who{w.Kind, w.Name, more})
		}
	}
	for _, r := range v.Actions {
		if c := y.Uses[r.Sum]; r.Use != Off && (c == "" || c.Stricter(r.Use)) {
			on.Actions = append(on.Actions, r.Name)
		}
	}
	wider := len(on.Folders)+len(on.Who)+len(on.Actions) > 0
	if h.All && !on.Direct { // the switch covers all of that
		on.Folders, on.Who, on.Actions, wider = nil, nil, nil, false
	}
	if on.Is = IsOn; wider || len(on.Made) > 0 {
		on.Is, on.Only = IsMore, h.All && len(on.Made) == 0
	}
	return on
}

// renamed gives the yeses another name for a folder and what is in it. From a phone only what was off
// keeps up, and the new name waits.
func (h Half) renamed(from, to string, phone bool) {
	all := func(names []string) (out []string) {
		for _, f := range names {
			if rest, in := inName(from, f); in {
				f = to + rest
			}
			if !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
		return out
	}
	for id, y := range h.Tools {
		if y.Not = all(y.Not); !phone {
			y.Folders = all(y.Folders)
		}
		y.Folders = slices.DeleteFunc(slices.Clone(y.Folders), func(f string) bool { return slices.Contains(y.Not, f) })
		h.Tools[id] = y
	}
}

// AnyIn reports whether any of these names is that of this folder, or of one in it.
func AnyIn(folder string, names ...string) bool {
	return slices.ContainsFunc(names, func(name string) bool { _, in := inName(folder, name); return in })
}

func inName(folder, name string) (rest string, in bool) {
	rest, in = strings.CutPrefix(name, folder)
	return rest, in && folder != "" && (rest == "" || rest[0] == '/')
}
