package toolbox

import (
	"errors"
	"slices"
)

// What a person can do on a phone. They can take everything away but the tool itself, and give one thing:
// a tool that is there already, for one session. The server looks at that here, and the app once more in its
// own half, because neither goes by the word of the other.

var (
	ErrWider = errors.New("this gives a tool more, which is only possible in the Workmate window on a computer")
	ErrPhone = errors.New("this tool can only be turned on in the Workmate window of the computer where the session runs")
)

// ByPhone says whether a phone can take a reason away for one session. That the tool is off on a computer, has
// no yes there or is only for the sandbox is none of those: that is for the window there. HereFolder and HereWho
// are only for a phone where the server has that folder or model off too, see Half.PhoneMay.
func (r Reason) ByPhone() bool {
	return slices.Contains([]Reason{NotFolder, NotWho, NotGiven, NotNow, HereFolder, HereWho}, r)
}

func notByPhone(r Reason) bool { return !r.ByPhone() }

// PhoneMay says whether a phone can switch a tool on for a session, as far as the server knows. What a window
// chose for that session is not looked at: a phone gives no more than it could without that.
func (b *Box) PhoneMay(id string, s Session) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tool(id)
	return b.broken == nil && t != nil && s.Knows >= 5 && b.phoneMay(t, s)
}

func (b *Box) phoneMay(t *Tool, s Session) bool { // with b.mu
	return !slices.ContainsFunc(b.why(t, s, nil), notByPhone)
}

// SwitchForPhone turns a tool on for one session, for a person on a phone. Over is as in Switch.
func (b *Box) SwitchForPhone(id string, by By, s Session, over []Reason) error {
	return b.choose(id, by, s, true, over, true)
}

// PhoneMay is that for the half of a computer. It is also no for what waits for a person in the window there:
// a folder, or an account with a model, that the server has on and the yes of this computer does not. What is
// off at the server too can go on for one session. And it is no with no action that the yes here has.
func (h Half) PhoneMay(v View, s Session) bool {
	h = Half{All: h.All, Tools: h.Tools, Made: h.Made, Names: h.Names, Accounts: h.Accounts} // without what was chosen for the session
	place, on := Nearest(s.Folder, v.Folders, v.Not)
	if _, waits := h.made(place, v.ID, v.Since); on && waits {
		return false
	}
	for _, r := range h.Stops(v, s) {
		if !r.ByPhone() || r == HereFolder && on || r == HereWho && Has(v.Who, s.Kind, s.Account, s.Model) {
			return false
		}
	}
	uses, all, _ := h.holds(v.ID, v.At, v.Since, v.Folders, v.Not, s)
	return v.anyOf(uses, all)
}

// Less takes over what a person takes away from a tool, from any device. It looks at each field apart. If one
// of them gives more than there is now, nothing of it counts.
func (b *Box) Less(id string, by By, r Rules) (View, error) {
	if err := r.valid(); err != nil {
		return View{}, err
	}
	return b.changedBy(id, by, r.Seen, func(t *Tool) (string, error) {
		if r.Name != t.Name || !allIn(r.Computers, t.Computers) || !allIn(r.Direct, t.Direct) || !allIn(r.Folders, t.Folders) || !allIn(t.Not, r.Not) {
			return "", ErrWider
		}
		for _, w := range r.Who {
			if slices.ContainsFunc(w.Models, func(m string) bool { return !Has(t.Who, w.Kind, w.Name, m) }) {
				return "", ErrWider
			}
		}
		for sum, c := range r.Actions {
			i := slices.IndexFunc(t.Actions, func(x Rule) bool { return x.Sum == sum })
			if i < 0 {
				return "", ErrOld // it is another list than the person saw
			}
			if now := t.Actions[i]; now.Fresh && c != Off || now.Use.Stricter(c) {
				return "", ErrWider
			}
		}
		what := []string{}
		keeps := func(name string, list *[]string, chosen []string) {
			n := len(*list)
			if *list = slices.DeleteFunc(slices.Clone(*list), func(x string) bool { return !slices.Contains(chosen, x) }); len(*list) < n && !slices.Contains(what, name) {
				what = append(what, name)
			}
		}
		keeps("computers", &t.Computers, r.Computers)
		keeps("directly on a computer", &t.Direct, slices.DeleteFunc(slices.Clone(r.Direct), func(c string) bool { return !slices.Contains(r.Computers, c) }))
		keeps("folders", &t.Folders, r.Folders)
		for _, f := range r.Not {
			if slices.Contains(t.Not, f) {
				continue
			} else if t.Not = append(t.Not, f); !slices.Contains(what, "folders") {
				what = append(what, "folders")
			}
		}
		who, fewer := []Who{}, false
		for _, w := range t.Who {
			n := len(w.Models)
			w.Models = slices.DeleteFunc(slices.Clone(w.Models), func(m string) bool { return !Has(r.Who, w.Kind, w.Name, m) })
			if fewer = fewer || len(w.Models) < n; len(w.Models) > 0 {
				who = append(who, w)
			}
		}
		if t.Who = who; fewer {
			what = append(what, "accounts and models")
		}
		stricter := false
		for i := range t.Actions { // what is new or changed stays so: nobody looked at it
			if c, is := r.Actions[t.Actions[i].Sum]; is && c.Stricter(t.Actions[i].Use) {
				t.Actions[i].Use, stricter = c, true
			}
		}
		if stricter {
			what = append(what, "what it may do")
		}
		return changedWhat(what), nil
	})
}

func allIn(some, all []string) bool {
	return !slices.ContainsFunc(some, func(x string) bool { return !slices.Contains(all, x) })
}
