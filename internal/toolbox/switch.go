package toolbox

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"
)

// A person can switch a tool on or off for one session, on top of its rules. That is for the session as it
// was then: with another account, model, place or computer it waits for a person again.

// Whom is a session as such a choice goes by it.
type Whom struct {
	Kind     string `json:"kind"`
	Account  string `json:"account"`
	Model    string `json:"model"`
	Computer string `json:"computer,omitempty"`
	Folder   string `json:"folder"`
	Sandbox  bool   `json:"sandbox,omitempty"`
}

func (s Session) whom() Whom {
	return Whom{s.Kind, s.Account, s.Model, s.Computer, s.Folder, s.Sandbox}
}

// Switch is the choice for one tool in one session.
type Switch struct {
	Off   bool     `json:"off,omitempty"`
	Over  []Reason `json:"over,omitempty"` // of what stops it by its rules, this does not count there
	Round int      `json:"round,omitempty"`
	For   Whom     `json:"for,omitzero"`
}

// Here are the reasons of a computer itself: what a person did not say yes to in its window.
const (
	HereAll    Reason = "here"         // for this tool nothing yet
	HereFolder Reason = "here-folder"  // not for this folder
	HereWho    Reason = "here-who"     // not for this account and model
	HerePlace  Reason = "here-place"   // not outside the sandbox
	HereOn     Reason = "here-actions" // for none of the actions that are on
	HereName   Reason = "here-name"    // the folder got a name for which the tool was set already, and only Use here ends that
)

// Passable says whether a person can take a reason away for one session, with a card. All else they do on
// the page of the tool, or for the folder.
func (r Reason) Passable() bool {
	return slices.Contains([]Reason{NotComputer, NotFolder, NotWho, NotPlace, NotGiven, NotNow, HereAll, HereFolder, HereWho, HerePlace}, r)
}

var ErrOther = errors.New("something changed since this was shown. Look at it again")

func (x *Switch) passes(t *Tool, s Session, r Reason) bool {
	return x != nil && !x.Off && s.Knows >= 3 && x.Round == t.Round && x.For == s.whom() && slices.Contains(x.Over, r)
}

// lacks says whether the rules of a tool leave out the computer, folder, account or place of a session.
func (t *Tool) lacks(r Reason, w Whom) bool {
	switch r {
	case NotComputer:
		return w.Computer == "" || !slices.Contains(t.Computers, w.Computer)
	case NotFolder:
		_, in := Nearest(w.Folder, t.Folders, t.Not)
		return !in
	case NotWho:
		return !Has(t.Who, w.Kind, w.Account, w.Model)
	case NotPlace:
		return !w.Sandbox && (w.Computer == "" || !slices.Contains(t.Direct, w.Computer))
	}
	return false
}

// switches gives the choices for sessions after a change of each. What is not changed stays the same one,
// and nil ends it.
func (b *Box) switches(each func(session, tool string, x *Switch) *Switch) (out map[string]map[string]*Switch, other bool) { // with b.mu
	out = map[string]map[string]*Switch{}
	for id, list := range b.rules.Sessions {
		for tool, x := range list {
			y := each(id, tool, x)
			if other = other || y != x; y == nil {
				continue
			}
			if out[id] == nil {
				out[id] = map[string]*Switch{}
			}
			out[id][tool] = y
		}
	}
	return out, other
}

// follows is what is left of a choice for a session when the rules of its tool change. What the rules
// allowed it and a person takes away there is not given by this any more.
func (x *Switch) follows(was, now *Tool) *Switch {
	if now == nil {
		return nil
	}
	if was == nil || was == now || x.Off {
		return x
	}
	y := *x
	y.Over = slices.DeleteFunc(slices.Clone(x.Over), func(r Reason) bool { return now.lacks(r, x.For) && !was.lacks(r, x.For) })
	if len(y.Over) == len(x.Over) {
		return x
	} else if len(y.Over) == 0 {
		return nil
	}
	return &y
}

// why is all that stops a tool for a session, and with nothing of that the session has an action of it.
func (b *Box) why(t *Tool, s Session, x *Switch) []Reason { // with b.mu
	why := b.stops(t, s, x)
	if d := b.desks[t.ID]; b.broken != nil || d == nil || d.over {
		return []Reason{NotThere}
	}
	on := func(g ...Group) bool {
		return slices.ContainsFunc(t.Actions, func(r Rule) bool {
			return !r.Fresh && r.Use != Off && r.Use.known() && (len(g) == 0 || slices.Contains(g, r.Group))
		})
	}
	if !on() {
		if slices.ContainsFunc(t.Actions, func(r Rule) bool { return r.Fresh && r.Was != nil }) {
			return append(why, NotChanged)
		}
		return append(why, NotOn)
	}
	if most, _ := b.given(t, s, x); most == reading && !on(Reads) { // of what is on it was given nothing
		return append(why, NotGiven)
	}
	return why
}

// Why gives a tool with that.
func (b *Box) Why(id string, s Session) (View, []Reason, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tool(id)
	if b.broken != nil || t == nil {
		return View{}, nil, cmp.Or(b.broken, ErrNoTool)
	}
	return b.view(t), b.why(t, s, b.rules.Sessions[s.ID][id]), nil
}

// Just says what a person chose for a tool in a session itself: that it is off there, or that it is on
// there although its rules say something else.
func (b *Box) Just(id string, s Session) (on, off bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t, x := b.tool(id), b.rules.Sessions[s.ID][id]
	if t == nil || x == nil {
		return false, false
	}
	return slices.ContainsFunc(x.Over, func(r Reason) bool { return x.passes(t, s, r) }), x.Off
}

// Switch turns a tool off for one session, or on. Over is what the person saw that stops it there: if
// something else does by now, nothing changes.
func (b *Box) Switch(id string, by By, s Session, on bool, over []Reason) error {
	return b.choose(id, by, s, on, over, false)
}

func (b *Box) choose(id string, by By, s Session, on bool, over []Reason, phone bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tool(id)
	if b.broken != nil || t == nil {
		return cmp.Or(b.broken, ErrNoTool)
	}
	was := b.rules.Sessions[s.ID][id]
	next, what := &Switch{Off: true}, "switched it off in one session"
	if on {
		if s.Knows < 3 || phone && s.Knows < 5 {
			return ErrOldApp
		}
		if phone && !b.phoneMay(t, s) {
			return ErrPhone
		}
		next, what = &Switch{Round: t.Round, For: s.whom()}, "switched it on, only for one session"
		if was != nil && was.Off && !slices.Contains(over, NotNow) {
			return ErrOther
		}
		for _, r := range b.why(t, s, nil) {
			if !r.Passable() || !slices.Contains(over, r) && !was.passes(t, s, r) {
				return ErrOther
			}
			next.Over = append(next.Over, r)
		}
	}
	if s.ID == "" || was != nil && was.Off == next.Off && was.Round == next.Round && was.For == next.For && slices.Equal(was.Over, next.Over) {
		return nil
	}
	all, _ := b.switches(func(_, _ string, x *Switch) *Switch { return x })
	if all[s.ID] == nil {
		all[s.ID] = map[string]*Switch{}
	}
	if all[s.ID][id] = next; !next.Off && len(next.Over) == 0 {
		delete(all[s.ID], id)
	}
	if err := b.keepAll(b.rules.Tools, all); err != nil {
		return err
	}
	b.tell(by, t, what)
	return nil
}

// OffToo turns off in the next session what a person turned off in the one before it, here or only on its
// computer. What they turned on there does not go along.
func (b *Box) OffToo(before, next string, half Half) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.broken != nil { // what is off there is not known, and can count again later
		return b.broken
	}
	off := map[string]*Switch{}
	for _, t := range b.rules.Tools {
		if x := b.rules.Sessions[before][t.ID]; x != nil && x.Off || half.Sessions[before][t.ID].Off {
			off[t.ID] = &Switch{Off: true}
		}
	}
	if len(off) == 0 {
		return nil
	}
	all, _ := b.switches(func(_, _ string, x *Switch) *Switch { return x })
	all[next] = off
	return b.keepAll(b.rules.Tools, all)
}

// Forget drops what was chosen for a session that is gone.
func (b *Box) Forget(session string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.broken != nil || b.rules.Sessions[session] == nil {
		return nil
	}
	all, _ := b.switches(func(id, _ string, x *Switch) *Switch {
		if id == session {
			return nil
		}
		return x
	})
	return b.keepAll(b.rules.Tools, all)
}

// Computers are all that a rule or a choice for a session names.
func (b *Box) Computers() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	all := map[string]bool{}
	for _, t := range b.rules.Tools {
		for _, c := range slices.Concat(t.Computers, t.Direct) {
			all[c] = true
		}
	}
	for _, list := range b.rules.Sessions {
		for _, x := range list {
			if !x.Off {
				all[x.For.Computer] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(all))
}

// ---- A card ----

// Found is what the server says of a service that a session misses.
type Found struct {
	Tool  *View    `json:"tool,omitempty"`
	Known string   `json:"known,omitempty"` // a service of Known that it is
	Stops []Reason `json:"stops,omitempty"` // of the server
	Named string   `json:"named,omitempty"` // whether a person wrote that name there: yes, no, or nothing if that cannot be told
	Led   bool     `json:"led,omitempty"`   // the work of this turn came from another session
	Phone bool     `json:"phone,omitempty"` // a phone can turn it on there, as far as the server knows
}

// Sum is of anything that was shown to a person, so that a yes is for exactly that.
func Sum(v any) string { return sumOf(written(v)) }

// Together gives the reasons of both halves. Of one thing that both stop only that of the server is there.
func Together(server, here []Reason) []Reason {
	out := slices.Clone(server)
	for _, r := range here {
		same := map[Reason]Reason{HereFolder: NotFolder, HereWho: NotWho, HerePlace: NotPlace, HereAll: NotComputer}[r]
		if !slices.Contains(out, r) && !slices.Contains(out, same) {
			out = append(out, r)
		}
	}
	return out
}

// Wider gives the rules of a tool without what stops this session there, for what a person chooses for its
// folder. Ok is that they can do so at all. What they do not choose for more sessions stays out of it: that
// it was off in this one, and that a person did not give it the tool.
func (v View) Wider(s Session, why []Reason) (r Rules, ok bool) {
	r = v.rules()
	r.Seen, r.Knows, r.Name, r.Actions = v.Seq, Version, v.Name, map[string]Choice{}
	add := func(list []string, x string) []string {
		if slices.Contains(list, x) {
			return list
		}
		return append(slices.Clone(list), x)
	}
	for _, x := range why {
		switch x {
		case NotComputer:
			r.Computers = add(r.Computers, s.Computer)
		case NotFolder, HereFolder:
			r.Folders = add(r.Folders, s.Folder)
			r.Not = slices.DeleteFunc(slices.Clone(r.Not), func(f string) bool { return f == s.Folder })
		case NotWho:
			r.Who = slices.Clone(r.Who)
			if i := slices.IndexFunc(r.Who, func(w Who) bool { return w.Kind == s.Kind && w.Name == s.Account }); i >= 0 {
				r.Who[i].Models = add(r.Who[i].Models, s.Model)
			} else {
				r.Who = append(r.Who, Who{s.Kind, s.Account, []string{s.Model}})
			}
		case NotPlace:
			r.Direct = add(r.Direct, s.Computer)
		default:
			if !x.Passable() {
				return r, false
			}
		}
	}
	return r, s.Computer != "" && s.Folder != "" && strings.TrimSpace(s.Model) != ""
}

// Same says whether the rules are those of this tool already.
func (v View) Same(r Rules) bool {
	return slices.Equal(v.Computers, r.Computers) && slices.Equal(v.Direct, r.Direct) && slices.Equal(v.Folders, r.Folders) && slices.Equal(v.Not, r.Not) &&
		slices.EqualFunc(v.Who, r.Who, func(a, b Who) bool { return a.Kind == b.Kind && a.Name == b.Name && slices.Equal(a.Models, b.Models) })
}

// With is the tool as it is with other rules, but for its actions.
func (v View) With(r Rules) View {
	v.Computers, v.Direct, v.Folders, v.Not, v.Who = r.Computers, r.Direct, r.Folders, r.Not, r.Who
	return v
}
