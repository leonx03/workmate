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

// YesTo is a yes to what a person chose for a tool.
func YesTo(v View, r Rules, direct bool) Yes {
	uses := maps.Clone(r.Actions)
	maps.DeleteFunc(uses, func(_ string, c Choice) bool { return c == Off || !c.known() })
	if uses == nil {
		uses = map[string]Choice{}
	}
	return Yes{At: v.At, Round: v.Round, Folders: list(r.Folders), Not: list(r.Not), Who: list(r.Who), Uses: uses, Direct: direct}
}

// Changed is that yes after a person here changed something of a tool that v shows. Only what is in
// that change comes with it: what somebody else made wider since the yes does not. A choice of folders
// is one choice, because each of them says what the others mean.
func (y Yes) Changed(v View, r Rules, direct bool) Yes {
	x := YesTo(v, r, direct && y.Direct)
	x.Round = y.Round
	if slices.Equal(list(r.Folders), list(v.Folders)) && slices.Equal(list(r.Not), list(v.Not)) {
		x.Folders, x.Not = y.Folders, y.Not
	}
	who := []Who{}
	for _, w := range x.Who {
		w.Models = slices.DeleteFunc(slices.Clone(w.Models), func(m string) bool { return Has(v.Who, w.Kind, w.Name, m) && !Has(y.Who, w.Kind, w.Name, m) })
		if len(w.Models) > 0 {
			who = append(who, w)
		}
	}
	x.Who = who
	for _, a := range v.Actions {
		if c, on := x.Uses[a.Sum]; on && c == a.Use {
			if delete(x.Uses, a.Sum); y.Uses[a.Sum] != "" {
				x.Uses[a.Sum] = y.Uses[a.Sum]
			}
		}
	}
	return x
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
	here := func(f string) bool {
		return slices.ContainsFunc(h.Names, func(n string) bool {
			_, in := inName(f, n)
			_, around := inName(n, f)
			return in || around
		})
	}
	for _, f := range v.Folders {
		if _, yes := Nearest(f, y.Folders, y.Not); !yes && here(f) {
			on.Folders = append(on.Folders, f)
		}
	}
	for _, f := range y.Not { // off then, and on now by the folder around it
		if _, yes := Nearest(f, v.Folders, v.Not); yes && here(f) && !slices.Contains(on.Folders, f) {
			on.Folders = append(on.Folders, f)
		}
	}
	for _, w := range v.Who {
		more := slices.DeleteFunc(slices.Clone(w.Models), func(m string) bool { return Has(y.Who, w.Kind, w.Name, m) })
		if len(more) > 0 && slices.ContainsFunc(h.Accounts, func(x Who) bool { return x.Kind == w.Kind && x.Name == w.Name }) {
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

// Renamed gives the yeses another name for a folder and what is in it. On a phone nobody says yes
// for this computer: then only what was off keeps up, and the new name waits.
func (h Half) Renamed(from, to string, phone bool) (tools map[string]Yes, changed bool) {
	tools = map[string]Yes{}
	for id, y := range h.Tools {
		all := func(names []string, keep bool) (out []string) {
			for _, f := range names {
				g := f
				if rest, in := inName(from, f); in && !keep {
					g, changed = to+rest, true
				}
				if !slices.Contains(out, g) {
					out = append(out, g)
				}
			}
			return out
		}
		y.Folders, y.Not = all(y.Folders, phone), all(y.Not, false)
		y.Folders = slices.DeleteFunc(y.Folders, func(f string) bool { return slices.Contains(y.Not, f) })
		tools[id] = y
	}
	return tools, changed
}

// AnyIn reports whether any of these names is that of this folder, or of one in it.
func AnyIn(folder string, names ...string) bool {
	return slices.ContainsFunc(names, func(name string) bool { _, in := inName(folder, name); return in })
}

func inName(folder, name string) (rest string, in bool) {
	rest, in = strings.CutPrefix(name, folder)
	return rest, in && folder != "" && (rest == "" || rest[0] == '/')
}
