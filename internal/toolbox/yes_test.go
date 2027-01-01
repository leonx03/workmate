package toolbox

import (
	"reflect"
	"slices"
	"testing"
)

// halves is a tool that one computer said yes to, as the server offers it to a session there.
func halves() (h Half, v View, o Offer, s Session) {
	who := []Who{{"claude", "Work", []string{"big"}}}
	v = View{ID: "a", At: "at", Round: 3, Since: 2, Computers: []string{"pc", "laptop"}, Folders: []string{"work"}, Not: []string{"work/bank"}, Who: who,
		Actions: []Rule{{Action: Action{Name: "find", Sum: "f"}, Group: Reads, Use: Once}, {Action: Action{Name: "add", Sum: "x"}, Group: Changes, Use: Each}, {Action: Action{Name: "drop", Sum: "d"}, Use: Off}}}
	y := Yes{At: "at", Round: 3, Folders: v.Folders, Not: v.Not, Who: who, Uses: map[string]Choice{"f": Once, "x": Each}}
	h = Half{Tools: map[string]Yes{"a": y}, Names: []string{"work", "work/shop", "work/bank"}, Accounts: []Who{{Kind: "claude", Name: "Work"}}}
	return h, v, offerOf(v, 0), Session{ID: "s", Folder: "work/shop", Kind: "claude", Account: "Work", Model: "big", Sandbox: true}
}

func offerOf(v View, i int) Offer {
	return Offer{Tool: v.ID, At: v.At, Round: v.Round, Since: v.Since, Folder: v.Folders, Not: v.Not, Group: v.Actions[i].Group, Use: v.Actions[i].Use, Action: v.Actions[i].Action}
}

// Whatever the server says, a computer allows only what its own window said yes to.
func TestWhatAComputerLets(t *testing.T) {
	for name, x := range map[string]struct {
		f    func(h *Half, o *Offer, s *Session)
		want Choice
	}{
		"as it was":                           {func(*Half, *Offer, *Session) {}, Once},
		"no yes":                              {func(h *Half, _ *Offer, _ *Session) { h.Tools = nil }, Off},
		"the yes is for another tool":         {func(_ *Half, o *Offer, _ *Session) { o.Tool = "b" }, Off},
		"another address":                     {func(_ *Half, o *Offer, _ *Session) { o.At = "elsewhere" }, Off},
		"signed in again, the same":           {func(_ *Half, o *Offer, _ *Session) { o.Round = 9 }, Once},
		"another account at the service":      {func(_ *Half, o *Offer, _ *Session) { o.Round, o.Since = 9, 9 }, Off},
		"a folder that was added":             {func(_ *Half, o *Offer, s *Session) { o.Folder, s.Folder = []string{"work", "home"}, "home" }, Off},
		"a folder that was off":               {func(_ *Half, o *Offer, s *Session) { o.Not, s.Folder = nil, "work/bank/x" }, Off},
		"off at the server":                   {func(_ *Half, o *Offer, _ *Session) { o.Not = []string{"work/shop"} }, Off},
		"another account":                     {func(_ *Half, _ *Offer, s *Session) { s.Account = "Other" }, Off},
		"another model":                       {func(_ *Half, _ *Offer, s *Session) { s.Model = "small" }, Off},
		"by itself since":                     {func(_ *Half, o *Offer, _ *Session) { o.Use = Itself }, Once},
		"stricter since":                      {func(_ *Half, o *Offer, _ *Session) { o.Use = Each }, Each},
		"off since":                           {func(_ *Half, o *Offer, _ *Session) { o.Use = Off }, Off},
		"another action":                      {func(_ *Half, o *Offer, _ *Session) { o.Action.Sum = "new" }, Off},
		"a choice nobody knows":               {func(_ *Half, o *Offer, _ *Session) { o.Use = "sometimes" }, Off},
		"directly on it":                      {func(_ *Half, _ *Offer, s *Session) { s.Sandbox = false }, Off},
		"with the switch":                     {func(h *Half, o *Offer, _ *Session) { h.All, h.Tools, o.Use = true, nil, Itself }, Itself},
		"with the switch, directly":           {func(h *Half, _ *Offer, s *Session) { h.All, h.Tools, s.Sandbox = true, nil, false }, Off},
		"with the switch and a yes, directly": {func(h *Half, _ *Offer, s *Session) { h.All, s.Sandbox = true, false }, Off},
		"directly after a yes for that":       {func(h *Half, _ *Offer, s *Session) { direct(h); s.Sandbox = false }, Once},
		"directly, and wider since": {func(h *Half, o *Offer, s *Session) {
			direct(h)
			h.All, o.Folder, s.Folder, s.Sandbox = true, []string{"work", "home"}, "home", false
		}, Off},
		"a folder that a phone made": {func(h *Half, o *Offer, _ *Session) {
			h.Made, o.Folder = map[string]map[string]int{"work/shop": {}}, []string{"work/shop"}
		}, Off},
		"one in it, with the switch": {func(h *Half, o *Offer, s *Session) {
			h.All, h.Made, o.Folder, s.Folder = true, map[string]map[string]int{"work/shop": {}}, []string{"work/shop/x"}, "work/shop/x"
		}, Off},
		"a folder of a phone in one with it": {func(h *Half, _ *Offer, _ *Session) { h.Made = map[string]map[string]int{"work/shop": {}} }, Once},
		"a folder of a phone, after a yes": {func(h *Half, o *Offer, _ *Session) {
			h.Made, o.Folder = map[string]map[string]int{"work/shop": {"a": 7}}, []string{"work/shop"}
		}, Once},
		"a folder of a phone, after a yes for another account": {func(h *Half, o *Offer, _ *Session) {
			h.All, h.Made, o.Folder, o.Round, o.Since = true, map[string]map[string]int{"work/shop": {"a": 1}}, []string{"work/shop"}, 9, 9
		}, Off},
		"another tool in that folder": {func(h *Half, o *Offer, _ *Session) {
			h.Made, o.Folder = map[string]map[string]int{"work/shop": {"b": 1}}, []string{"work/shop"}
		}, Off},
	} {
		h, _, o, s := halves()
		x.f(&h, &o, &s)
		if got := h.Lets(o, s); got != x.want {
			t.Errorf("%s: %s, not %s", name, got, x.want)
		}
	}
}

func direct(h *Half) {
	y := h.Tools["a"]
	y.Direct = true
	h.Tools = map[string]Yes{"a": y}
}

// What a page says of a computer.
func TestWhatWaitsOnAComputer(t *testing.T) {
	small := []Who{{"claude", "Work", []string{"big", "small"}}, {"claude", "Of the laptop", []string{"big"}}}
	for name, x := range map[string]struct {
		f    func(h *Half, v *View)
		want On
	}{
		"on":                            {func(*Half, *View) {}, On{Is: IsOn}},
		"off":                           {func(_ *Half, v *View) { v.Computers = []string{"laptop"} }, On{Is: IsOff}},
		"nobody said yes":               {func(h *Half, _ *View) { h.Tools = nil }, On{Is: IsWaits}},
		"another account":               {func(_ *Half, v *View) { v.Since = 4 }, On{Is: IsWaits}},
		"the switch":                    {func(h *Half, _ *View) { h.All, h.Tools = true, nil }, On{Is: IsOn}},
		"a folder":                      {func(_ *Half, v *View) { v.Folders = append(v.Folders, "work/bank/x") }, On{Is: IsMore, Folders: []string{"work/bank/x"}}},
		"a folder that is not here":     {func(_ *Half, v *View) { v.Folders = append(v.Folders, "home") }, On{Is: IsOn}},
		"no longer off":                 {func(_ *Half, v *View) { v.Not = nil }, On{Is: IsMore, Folders: []string{"work/bank"}}},
		"a model":                       {func(_ *Half, v *View) { v.Who = small }, On{Is: IsMore, Who: []Who{{"claude", "Work", []string{"small"}}}}},
		"by itself":                     {func(_ *Half, v *View) { v.Actions[0].Use = Itself }, On{Is: IsMore, Actions: []string{"find"}}},
		"stricter":                      {func(_ *Half, v *View) { v.Actions[0].Use = Each }, On{Is: IsOn}},
		"an action":                     {func(_ *Half, v *View) { v.Actions[2].Use = Each }, On{Is: IsMore, Actions: []string{"drop"}}},
		"wider, with the switch":        {func(h *Half, v *View) { h.All, v.Who = true, small }, On{Is: IsOn}},
		"direct":                        {func(h *Half, v *View) { direct(h); v.Direct = []string{"pc"} }, On{Is: IsOn, Direct: true}},
		"direct at the server":          {func(_ *Half, v *View) { v.Direct = []string{"pc"} }, On{Is: IsOn}},
		"direct, wider with the switch": {func(h *Half, v *View) { direct(h); h.All, v.Direct, v.Not = true, []string{"pc"}, nil }, On{Is: IsMore, Direct: true, Only: true, Folders: []string{"work/bank"}}},
		"a folder of a phone": {func(h *Half, v *View) {
			h.All, h.Made, v.Folders = true, map[string]map[string]int{"work/shop": {}}, []string{"work", "work/shop"}
		}, On{Is: IsMore, Made: []string{"work/shop"}}},
	} {
		h, v, _, _ := halves()
		x.f(&h, &v)
		if got := h.On(v, "pc"); !reflect.DeepEqual(got, x.want) {
			t.Errorf("%s: %+v, not %+v", name, got, x.want)
		}
	}
}

func TestAYesOfVersion1(t *testing.T) {
	h, _, o, s := halves()
	h.Tools["a"] = Yes{At: "at", Round: 2, Folders: []string{"work"}, Who: h.Tools["a"].Who, Sums: []string{"f"}}.Upgraded()
	o.Not = nil
	if got := h.Lets(o, s); got != Once {
		t.Error(got)
	}
	if o.Use = Itself; h.Lets(o, s) != Once {
		t.Error("it got wider")
	}
	if s.Sandbox = false; h.Lets(o, s) != Off {
		t.Error("it works directly")
	}
}

func TestAYesForAFolderWithAnotherName(t *testing.T) {
	h, _, _, _ := halves()
	y := h.Tools["a"]
	y.Folders, y.Not = []string{"work", "work/shop"}, []string{"work/shop/till"}
	h.Tools["a"] = y
	for phone, want := range map[bool][]string{false: {"work", "work/store"}, true: {"work", "work/shop"}} {
		got := h.Next(Act{From: "work/shop", To: "work/store", Phone: phone}).Tools["a"]
		if !slices.Equal(got.Folders, want) || !slices.Equal(got.Not, []string{"work/store/till"}) {
			t.Errorf("phone %v: %+v", phone, got)
		}
	}
	if got := h.Next(Act{From: "work/sho", To: "x"}); !reflect.DeepEqual(got.Tools, h.Tools) {
		t.Error("another folder got the name")
	}
}
