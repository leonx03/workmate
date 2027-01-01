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

	// Left is what this said of folders before they got a name that waits, by the move. Who puts such a name
	// back gets it again. After any other word of a person about the tool it is gone.
	Left map[int64]Left `json:"left,omitempty"`
}

// Left are names of folders, as they were.
type Left struct {
	Folders []string `json:"folders,omitempty"`
	Not     []string `json:"not,omitempty"`
	Over    bool     `json:"over,omitempty"` // that name is back
}

// Only is what a person chose on one computer for a tool in one session: that it is off there, or a yes
// with the actions as they stood then.
type Only struct {
	Off   bool              `json:"off,omitempty"`
	At    string            `json:"at,omitempty"`
	Round int               `json:"round,omitempty"`
	For   Whom              `json:"for,omitzero"`
	Uses  map[string]Choice `json:"uses,omitempty"`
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
// folder there that got another name. It is one of these.
type Act struct {
	Computer string // this one

	// A person chose something for a tool. Tool is what they had before them, and Chose what they made
	// of it. With UseHere that is all that stood there, and Chose is left out.
	Tool    View
	Chose   Rules
	UseHere bool
	Named   []string // with UseHere: the folders of which it stood there that the tool waits in them because of their name

	// The switch for what is added or changed on another computer, with the tools that there are.
	Switch *bool
	Tools  []View

	// A folder got another name or place. Nobody says yes for this computer on a phone.
	From, To   string
	Phone      bool
	Move, Back int64    // which one it is, and which one it puts back
	Waits      []string // the tools that had a choice under that name already, by ID

	// Folders were unlinked or an account was removed there. This is what stays.
	Stays    bool
	Names    []string
	Accounts []Who

	// A person answered a card of a session, or used the line with tools above it. Tool is what they had
	// before them, and Only what they chose for just that session. Without that they chose its folder or
	// this computer, and Chose is that: what stopped the session counts then, also if the server had it on.
	// With Phone they did so on a phone, and then it is no more than PhoneMay says.
	Asker *Session
	Only  string

	Gone string // a session that was deleted
}

// What a person chooses for one session.
const (
	OnHere  = "on"
	OffHere = "off"
)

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
	only := map[string]map[string]Only{}
	for id, list := range h.Sessions {
		only[id] = maps.Clone(list)
	}
	h.Tools, h.Made, h.Sessions = tools, made, only
	switch {
	case a.Gone != "":
		delete(h.Sessions, a.Gone)
	case a.Only != "":
		h.nextOnly(a)
	case a.To != "":
		h.renamed(a)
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
		h.narrows(a)
		h.again(a)
		h.nextTool(a)
	}
	return h
}

// nextOnly is a yes for one session: all of the tool that this computer allows already, and without a yes
// for it all of it. The card names those actions.
func (h Half) nextOnly(a Act) {
	v, s := a.Tool, *a.Asker
	x := Only{Off: true}
	if a.Only == OnHere {
		if _, waits := h.named(s.Folder, v.ID); waits || a.Phone && !h.PhoneMay(v, s) { // only Use here ends that
			return
		}
		x = Only{At: v.At, Round: v.Round, For: s.here(), Uses: map[string]Choice{}}
		y, has := h.Of(v.ID, v.At, v.Since)
		for sum, c := range v.rules().Actions {
			if has && !(h.All && s.Sandbox) {
				c = Strictest(c, y.Uses[sum])
			}
			if c != Off && c.known() {
				x.Uses[sum] = c
			}
		}
	}
	if s.ID == "" || v.ID == "" {
		return
	}
	if h.Sessions[s.ID] == nil {
		h.Sessions[s.ID] = map[string]Only{}
	}
	h.Sessions[s.ID][v.ID] = x
}

// narrows takes out of each yes for a session what a person takes away from the tool here.
func (h Half) narrows(a Act) {
	if a.UseHere {
		return
	}
	was, now := a.Tool.rules(), a.Chose
	lacks := func(r Rules, w Whom) []bool {
		t := Tool{Computers: r.Computers, Direct: r.Direct, Folders: r.Folders, Not: r.Not, Who: r.Who}
		w.Computer = a.Computer
		return []bool{t.lacks(NotComputer, w), t.lacks(NotFolder, w), t.lacks(NotWho, w), t.lacks(NotPlace, w)}
	}
	for id, list := range h.Sessions {
		x, is := list[a.Tool.ID]
		if !is || x.Off {
			continue
		}
		before := lacks(was, x.For)
		for i, no := range lacks(now, x.For) {
			is = is && (!no || before[i])
		}
		if !is {
			delete(h.Sessions[id], a.Tool.ID)
			continue
		}
		x.Uses = maps.Clone(x.Uses)
		for sum, c := range x.Uses {
			if to, shown := now.Actions[sum]; shown {
				x.Uses[sum] = Strictest(c, to)
			}
		}
		h.Sessions[id][a.Tool.ID] = x
	}
}

// here is a session as this computer goes by it.
func (s Session) here() Whom {
	w := s.whom()
	w.Computer = ""
	return w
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
	named := Session{}
	if a.Asker != nil { // a card names what stops its session, and without a yes for the tool the whole of it
		named = *a.Asker
		_, has := h.Of(v.ID, v.At, v.Since)
		all = all || !has && !(h.All && named.Sandbox)
		direct = on.Direct || direct && !named.Sandbox
		chosen.Actions = seen.Actions
	}
	if all {
		seen = Rules{}
	}
	here := slices.Contains(chosen.Computers, a.Computer)
	if !here {
		chosen = Rules{}
	}
	if a.UseHere {
		h.nextNamed(v, a.Named)
	}
	h.nextMade(v, slices.DeleteFunc(slices.Clone(seen.Folders), func(f string) bool { return f == named.Folder }), chosen.Folders)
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
	x.Folders, x.Not = h.nextFolders(y, seen, chosen, named.Folder)
	for _, w := range chosen.Who {
		w.Models = slices.DeleteFunc(slices.Clone(w.Models), func(m string) bool {
			return !nextOn(Has(y.Who, w.Kind, w.Name, m), Has(seen.Who, w.Kind, w.Name, m) && (w.Kind != named.Kind || w.Name != named.Account || m != named.Model), true)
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

// again ends what a person chose for one session, because its folder or this computer has it now.
func (h Half) again(a Act) {
	if a.Asker != nil {
		delete(h.Sessions[a.Asker.ID], a.Tool.ID)
	}
}

// nextFolders goes by each folder that has a choice somewhere: between those nothing differs. A name
// that is not on this computer is never in it. What a card named counts as a choice of now.
func (h Half) nextFolders(y Yes, seen, chosen Rules, named string) (on, not []string) {
	all := slices.Concat(y.Folders, y.Not, seen.Folders, seen.Not, chosen.Folders, chosen.Not)
	slices.Sort(all) // a folder before what is in it
	on = []string{}
	for _, f := range slices.Compact(all) {
		_, had := Nearest(f, y.Folders, y.Not)
		_, was := Nearest(f, seen.Folders, seen.Not)
		was = was && f != named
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
		if _, named := ids[ByName]; named || yes && round < 0 {
			continue
		}
		yes = yes && round >= v.Since
		in := slices.DeleteFunc(slices.Clone(chosen), func(f string) bool { return !AnyIn(name, f) })
		if len(in) == 0 || slices.ContainsFunc(in, func(f string) bool { return !nextOn(yes, slices.Contains(seen, f), true) }) {
			delete(ids, v.ID)
		} else if !yes {
			ids[v.ID] = v.Round
		}
	}
}

// ByName stands among the tools of a folder in Made if no phone gave it its name. Then only those wait in it
// that are named there with a number below 0, because that name had a choice for them already. An app of
// before that finds no yes in it, so there every tool waits.
const ByName = "*"

// Named gives what a folder has in Made once its name has a choice for these tools already, and is what
// waited in it by its name before that, without those that end. Phone is that a phone gave the name. With
// nothing in it nothing waits.
func Named(was map[string]int, phone bool, waits, ends []string) map[string]int {
	out := map[string]int{}
	for id, round := range was {
		if round < 0 && !slices.Contains(ends, id) {
			out[id] = round
		}
	}
	for _, id := range waits {
		out[id] = -1
	}
	if !phone && len(out) > 0 {
		out[ByName] = 1
	}
	return out
}

// NoneWait reports whether what a folder has in Made says nothing any more.
func NoneWait(ids map[string]int) bool {
	_, named := ids[ByName]
	return named && len(ids) == 1
}

// Both is for two folders with one name: what waits in one of them, waits.
func Both(a, b map[string]int) map[string]int {
	out := map[string]int{}
	_, one := a[ByName]
	_, two := b[ByName]
	for _, x := range []struct {
		ids, other map[string]int
		named      bool
	}{{a, b, two}, {b, a, one}} {
		for id, round := range x.ids {
			if its, is := x.other[id]; is {
				out[id] = min(round, its)
			} else if round < 0 || x.named {
				out[id] = round
			}
		}
	}
	if delete(out, ByName); one && two {
		out[ByName] = 1
	}
	return out
}

// named gives the folder with a name that had a choice for a tool before it came there, if that waits for
// Use here. All in that folder waits, whatever says yes.
func (h Half) named(folder, tool string) (name string, waits bool) {
	for _, name := range slices.Sorted(maps.Keys(h.Made)) {
		if h.Made[name][tool] < 0 && AnyIn(name, folder) {
			return name, true
		}
	}
	return "", false
}

// nextNamed is Use here for the folders of this computer whose name had a choice for the tool, as far as the
// person saw them.
func (h Half) nextNamed(v View, saw []string) {
	for name, ids := range h.Made {
		if ids[v.ID] >= 0 || !h.has(name) || !slices.Contains(saw, name) {
			continue
		}
		delete(ids, v.ID)
		for id, list := range h.Sessions { // a yes of before, for one session
			if x, is := list[v.ID]; is && !x.Off && AnyIn(name, x.For.Folder) {
				delete(h.Sessions[id], v.ID)
			}
		}
	}
}

// stays takes what is not on this computer any more out of each yes. Another folder or account that
// gets the same name later waits for a yes of its own.
func (h Half) stays(names []string, accounts []Who) {
	now := Half{Names: names, Accounts: accounts}
	fewer := slices.ContainsFunc(h.Names, func(n string) bool { return !slices.Contains(names, n) })
	for id, y := range h.Tools {
		if fewer {
			y.Left = nil
		}
		y.Folders = slices.DeleteFunc(slices.Clone(y.Folders), func(f string) bool { return h.has(f) && !now.has(f) })
		y.Who = slices.DeleteFunc(slices.Clone(y.Who), func(w Who) bool { return h.knows(w) && !now.knows(w) })
		h.Tools[id] = y
	}
	for id, list := range h.Sessions {
		maps.DeleteFunc(list, func(_ string, x Only) bool {
			w := Who{Kind: x.For.Kind, Name: x.For.Account}
			return !x.Off && (h.has(x.For.Folder) && !now.has(x.For.Folder) || h.knows(w) && !now.knows(w))
		})
		h.Sessions[id] = list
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
	// folder itself waits for that. Also folders with a name that had a choice for a tool: see ByName.
	Made     map[string]map[string]int `json:"made,omitempty"`
	Names    []string                  `json:"names"`    // of the linked folders
	Accounts []Who                     `json:"accounts"` // without models

	Sessions map[string]map[string]Only `json:"sessions,omitempty"` // by session and tool
}

// Of gives the yes for a tool, if it is for this address and this account at the service.
func (h Half) Of(tool, at string, since int) (y Yes, ok bool) {
	y, ok = h.Tools[tool]
	return y, ok && y.At == at && y.Round >= since
}

// made reports whether the choice at this place waits, because a phone gave the folder its name.
func (h Half) made(at, tool string, since int) (name string, waits bool) {
	for _, name := range slices.Sorted(maps.Keys(h.Made)) {
		if _, named := h.Made[name][ByName]; named {
			continue
		}
		if round, yes := h.Made[name][tool]; AnyIn(name, at) && !(yes && round >= since) {
			return name, true
		}
	}
	return "", false
}

// holds gives what this computer has against a tool for a session, and the choices that count if there is
// nothing. All is that each choice of the server does.
func (h Half) holds(tool, at string, since int, folders, not []string, s Session) (uses map[string]Choice, all bool, why []Reason) {
	place, on := Nearest(s.Folder, folders, not)
	_, waits := h.made(place, tool, since)
	if waits = on && waits; waits {
		why = append(why, HereFolder)
	}
	if s.Sandbox && h.All {
		return nil, true, why
	}
	y, has := h.Of(tool, at, since)
	if !has {
		return nil, false, append(why, HereAll)
	}
	if _, in := Nearest(s.Folder, y.Folders, y.Not); !in && !waits {
		why = append(why, HereFolder)
	}
	if !Has(y.Who, s.Kind, s.Account, s.Model) {
		why = append(why, HereWho)
	}
	if !s.Sandbox && !y.Direct {
		why = append(why, HerePlace)
	}
	return y.Uses, false, why
}

// Lets is what this computer allows of an action, for a session in the folder with this name. It
// is never more than the server said.
func (h Half) Lets(o Offer, s Session) Choice {
	c := Off
	just := h.Sessions[s.ID][o.Tool]
	if _, waits := h.named(s.Folder, o.Tool); waits || just.Off {
		return Off
	}
	uses, all, why := h.holds(o.Tool, o.At, o.Since, o.Folder, o.Not, s)
	if _, on := Nearest(s.Folder, o.Folder, o.Not); on && len(why) == 0 {
		if c = uses[o.Action.Sum]; all {
			c = o.Use
		}
	}
	if x := just.Uses[o.Action.Sum]; just.At == o.At && just.Round == o.Round && just.For == s.here() && x.known() && c.Stricter(x) {
		c = x
	}
	if c = Strictest(o.Use, c); !c.known() {
		return Off
	}
	return c
}

// Stops is why this computer lets a session use nothing of a tool, for a card: with nothing in it, it does,
// as far as the server does.
func (h Half) Stops(v View, s Session) []Reason {
	just, no := h.Sessions[s.ID][v.ID], []Reason{}
	if just.Off {
		no = append(no, NotNow)
	}
	if _, waits := h.named(s.Folder, v.ID); waits {
		no = append(no, HereName)
	}
	if len(no) > 0 {
		return no
	}
	if just.At == v.At && just.Round == v.Round && just.For == s.here() && v.anyOf(just.Uses, false) {
		return nil
	}
	uses, all, why := h.holds(v.ID, v.At, v.Since, v.Folders, v.Not, s)
	if len(why) == 0 && !v.anyOf(uses, all) {
		return []Reason{HereOn}
	}
	return why
}

// anyOf reports whether an action is left with these choices of a computer.
func (v View) anyOf(uses map[string]Choice, all bool) bool {
	return slices.ContainsFunc(v.Actions, func(a Rule) bool {
		return !a.Fresh && a.Use != Off && a.Use.known() && (all || uses[a.Sum] != Off && uses[a.Sum].known())
	})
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
	Named   []string `json:"named,omitempty"`   // folders that got a name for which the tool was set already; all in them waits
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
	for _, name := range slices.Sorted(maps.Keys(h.Made)) {
		if h.Made[name][v.ID] < 0 && h.has(name) {
			on.Named = append(on.Named, name)
		}
	}
	if !has {
		if on.Is = IsWaits; h.All {
			if on.Is = IsOn; len(on.Made)+len(on.Named) > 0 {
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
	on.Folders = slices.DeleteFunc(on.Folders, func(f string) bool { return slices.ContainsFunc(on.Named, func(n string) bool { return AnyIn(n, f) }) })
	wider := len(on.Folders)+len(on.Who)+len(on.Actions) > 0
	if h.All && !on.Direct { // the switch covers all of that
		on.Folders, on.Who, on.Actions, wider = nil, nil, nil, false
	}
	if on.Is = IsOn; wider || len(on.Made)+len(on.Named) > 0 {
		on.Is, on.Only = IsMore, h.All && len(on.Made)+len(on.Named) == 0
	}
	return on
}

// renamed gives the yeses another name for a folder and what is in it. From a phone only what was off
// keeps up, and the new name waits. What was said of a tool that waits by that name does not go along: it is
// kept apart, for who puts the name back.
func (h Half) renamed(a Act) {
	from, to, phone := a.From, a.To, a.Phone
	here := func(name string) bool { _, in := inName(from, name); return in }
	keep := func(y *Yes, move int64, x Left) {
		if y.Left == nil {
			y.Left = map[int64]Left{}
		}
		y.Left[move] = x
	}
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
	for id, list := range h.Sessions {
		for tool, x := range list {
			if rest, in := inName(from, x.For.Folder); in && !x.Off && slices.Contains(a.Waits, tool) {
				delete(list, tool)
			} else if in {
				x.For.Folder = to + rest
				list[tool] = x
			}
		}
		h.Sessions[id] = list
	}
	for id, y := range h.Tools {
		y.Left = maps.Clone(y.Left)
		if slices.Contains(a.Waits, id) {
			if _, is := y.Left[a.Move]; !is {
				keep(&y, a.Move, Left{Folders: only(y.Folders, here), Not: only(y.Not, here)})
			}
			y.Folders, y.Not = slices.DeleteFunc(slices.Clone(y.Folders), here), slices.DeleteFunc(slices.Clone(y.Not), here)
			h.Tools[id] = y
			continue
		}
		x, is := y.Left[a.Back]
		if _, waits := h.named(from, id); a.Back != 0 && (is || waits) {
			if phone {
				x.Folders = nil
			}
			if !x.Over { // what it says of the name that goes, was never about this folder
				y.Folders, y.Not = slices.Concat(y.Folders, x.Folders), slices.Concat(y.Not, x.Not)
			}
			keep(&y, a.Back, Left{Over: true})
			h.Tools[id] = y
			continue
		}
		if y.Not = all(y.Not); !phone {
			y.Folders = all(y.Folders)
		}
		y.Folders = slices.DeleteFunc(slices.Clone(y.Folders), func(f string) bool { return slices.Contains(y.Not, f) })
		h.Tools[id] = y
	}
}

func only(names []string, is func(string) bool) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return !is(n) })
}

// AnyIn reports whether any of these names is that of this folder, or of one in it.
func AnyIn(folder string, names ...string) bool {
	return slices.ContainsFunc(names, func(name string) bool { _, in := inName(folder, name); return in })
}

func inName(folder, name string) (rest string, in bool) {
	rest, in = strings.CutPrefix(name, folder)
	return rest, in && folder != "" && (rest == "" || rest[0] == '/')
}
