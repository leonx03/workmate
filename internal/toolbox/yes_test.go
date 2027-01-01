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

// shopWaits is a folder that came to the name work/shop, where the tool a had a choice already.
func shopWaits(h *Half) {
	h.Made = map[string]map[string]int{"work/shop": Named(nil, false, []string{"a"}, nil)}
}

// In a folder that came to a name with a choice for a tool nothing gets that tool, whatever else says yes.
// Another tool and another folder go on.
func TestANameThatHasATool(t *testing.T) {
	just := func(h *Half, s *Session) {
		h.Sessions = map[string]map[string]Only{"s": {"a": {At: "at", Round: 3, For: s.here(), Uses: map[string]Choice{"f": Once}}}}
	}
	for name, x := range map[string]struct {
		f    func(h *Half, o *Offer, s *Session)
		want Choice
	}{
		"in the sandbox":               {func(*Half, *Offer, *Session) {}, Off},
		"directly":                     {func(h *Half, _ *Offer, s *Session) { direct(h); s.Sandbox = false }, Off},
		"in a folder inside it":        {func(_ *Half, _ *Offer, s *Session) { s.Folder = "work/shop/deep" }, Off},
		"the choice is for one inside": {func(_ *Half, o *Offer, s *Session) { o.Folder, s.Folder = []string{"work/shop/deep"}, "work/shop/deep" }, Off},
		"with the switch":              {func(h *Half, _ *Offer, _ *Session) { h.All = true }, Off},
		"with the switch and no yes":   {func(h *Half, _ *Offer, _ *Session) { h.All, h.Tools = true, nil }, Off},
		"a yes for this session":       {func(h *Half, _ *Offer, s *Session) { just(h, s) }, Off},
		"that one, directly":           {func(h *Half, _ *Offer, s *Session) { s.Sandbox = false; just(h, s) }, Off},
		"that one, with the switch":    {func(h *Half, _ *Offer, s *Session) { h.All = true; just(h, s) }, Off},
		"around it":                    {func(_ *Half, _ *Offer, s *Session) { s.Folder = "work" }, Once},
		"beside it":                    {func(_ *Half, _ *Offer, s *Session) { s.Folder = "work/shopping" }, Once},
		"another tool": {func(h *Half, o *Offer, _ *Session) {
			h.Tools["b"], o.Tool = h.Tools["a"], "b"
		}, Once},
	} {
		h, _, o, s := halves()
		shopWaits(&h)
		x.f(&h, &o, &s)
		if got := h.Lets(o, s); got != x.want {
			t.Errorf("%s: %s, not %s", name, got, x.want)
		}
	}
	h, v, o, s := halves()
	shopWaits(&h)
	if got := h.Stops(v, s); !slices.Equal(got, []Reason{HereName}) || got[0].Passable() {
		t.Error("a card says", got)
	}
	if got := h.On(v, "pc"); !reflect.DeepEqual(got, On{Is: IsMore, Named: []string{"work/shop"}}) {
		t.Errorf("%+v", got)
	}
	// What is no press of Use here does not end it.
	on := true
	for name, a := range map[string]Act{
		"a yes for this session":     {Tool: v, Asker: &s, Only: OnHere},
		"a card, for the folder":     {Computer: "pc", Tool: v, Chose: v.rules(), Asker: &s},
		"the page of the tool":       {Computer: "pc", Tool: v, Chose: v.rules()},
		"the same of a new one":      {Computer: "pc", Tool: func() View { v := v; v.Looked = false; return v }(), Chose: v.rules()},
		"the switch":                 {Computer: "pc", Switch: &on, Tools: []View{v}},
		"another tool":               {Computer: "pc", Tool: View{ID: "b", Computers: []string{"pc"}, Looked: true}, UseHere: true, Named: []string{"work/shop"}},
		"Use here that did not say":  {Computer: "pc", Tool: v, UseHere: true},
		"folders that were unlinked": {Stays: true, Names: []string{"work", "work/shop"}, Accounts: h.Accounts},
	} {
		if got := h.Next(a).Lets(o, s); got != Off {
			t.Errorf("after %s: %s", name, got)
		}
	}
	v.Looked = true
	after := h.Next(Act{Computer: "pc", Tool: v, UseHere: true, Named: []string{"work/shop"}})
	if after.Lets(o, s) != Once || !NoneWait(after.Made["work/shop"]) || after.On(v, "pc").Is != IsOn || h.Lets(o, s) != Off {
		t.Errorf("after the press: %+v", after)
	}
	if s.Sandbox = false; after.Lets(o, s) != Off {
		t.Error("the press made it work directly")
	}
	if s.Sandbox, o.Not = true, []string{"work/shop"}; after.Lets(o, s) != Off {
		t.Error("the press turned on what is off there")
	}
}

// A press of Use here says nothing about a yes that one session had, and that was not for this folder.
func TestUseHereAfterAYesForOneSession(t *testing.T) {
	h, v, o, s := halves()
	shopWaits(&h)
	v.Looked, v.Folders, v.Not, o.Folder, o.Not = true, nil, nil, nil, nil
	h.Sessions = map[string]map[string]Only{"s": {"a": {At: "at", Round: 3, For: s.here(), Uses: map[string]Choice{"f": Once}}}}
	if got := h.Next(Act{Computer: "pc", Tool: v, UseHere: true, Named: []string{"work/shop"}}); got.Lets(o, s) != Off {
		t.Errorf("%+v", got)
	}
}

// What waits by its name goes on waiting through a new name, and two folders with one name both wait.
func TestWhatWaitsByItsName(t *testing.T) {
	a := Named(nil, false, []string{"a"}, nil)
	for name, x := range map[string]struct {
		got, want map[string]int
	}{
		"nothing":                 {Named(nil, false, nil, nil), map[string]int{}},
		"one":                     {a, map[string]int{"a": -1, ByName: 1}},
		"one more":                {Named(a, false, []string{"b"}, nil), map[string]int{"a": -1, "b": -1, ByName: 1}},
		"named in the window":     {Named(a, false, nil, nil), a},
		"named on a phone":        {Named(a, true, nil, nil), map[string]int{"a": -1}},
		"then in the window":      {Named(map[string]int{"a": -1, "b": 4}, false, nil, nil), a},
		"put back":                {Named(a, false, nil, []string{"a"}), map[string]int{}},
		"put back to another one": {Named(a, false, []string{"b"}, []string{"a"}), map[string]int{"b": -1, ByName: 1}},
		"the same one there":      {Named(a, false, []string{"a"}, []string{"a"}), a},
		"two with a name":         {Both(a, Named(nil, false, []string{"b"}, nil)), map[string]int{"a": -1, "b": -1, ByName: 1}},
		"one of them of a phone":  {Both(a, map[string]int{}), map[string]int{"a": -1}},
		"that one has a yes":      {Both(map[string]int{"a": 4, "b": 5}, a), map[string]int{"a": -1, "b": 5}},
		"both of a phone":         {Both(map[string]int{"a": 4, "b": 5}, map[string]int{"b": 2}), map[string]int{"b": 2}},
	} {
		if !reflect.DeepEqual(x.got, x.want) {
			t.Errorf("%s: %v, not %v", name, x.got, x.want)
		}
	}
	// An app of before knows only the folders of a phone. It finds no yes for any tool in this one.
	for id, round := range a {
		if id != ByName && round >= 0 {
			t.Errorf("an older app lets %s in", id)
		}
	}
}

// A yes does not follow a folder to a name where the tool waits, and is there again when the name is put back.
func TestAYesAndANameThatHasATool(t *testing.T) {
	h, _, _, s := halves()
	y := h.Tools["a"]
	y.Folders, y.Not = []string{"work", "work/shop"}, []string{"work/shop/till"}
	h.Tools["a"], h.Tools["b"] = y, y
	h.Sessions = map[string]map[string]Only{"s": {"a": {At: "at", Round: 3, For: s.here()}, "b": {At: "at", Round: 3, For: s.here()}}, "off": {"a": {Off: true}}}
	there := Act{From: "work/shop", To: "work/store", Move: 7, Waits: []string{"a"}}
	got := h.Next(there)
	for range 2 {
		if a, b := got.Tools["a"], got.Tools["b"]; !slices.Equal(a.Folders, []string{"work"}) || len(a.Not) != 0 || !slices.Equal(b.Folders, []string{"work", "work/store"}) || !slices.Equal(b.Not, []string{"work/store/till"}) {
			t.Errorf("%+v", got.Tools)
		}
		if _, is := got.Sessions["s"]["a"]; is || got.Sessions["s"]["b"].For.Folder != "work/store" || !got.Sessions["off"]["a"].Off {
			t.Errorf("%+v", got.Sessions)
		}
		got = got.Next(there) // done twice
	}
	back := Act{From: "work/store", To: "work/shop", Move: 8, Back: 7}
	for range 2 {
		if got = got.Next(back); !slices.Equal(got.Tools["a"].Folders, y.Folders) || !slices.Equal(got.Tools["a"].Not, y.Not) || !slices.Equal(got.Tools["b"].Folders, y.Folders) {
			t.Errorf("put back: %+v", got.Tools)
		}
	}
	if phone := h.Next(there).Next(Act{From: "work/store", To: "work/shop", Move: 8, Back: 7, Phone: true}).Tools["a"]; !slices.Equal(phone.Folders, []string{"work"}) || !slices.Equal(phone.Not, y.Not) {
		t.Errorf("put back on a phone: %+v", phone)
	}
	// Anything that a person said in between counts, and not what was before that.
	said := h.Next(there).Next(Act{Stays: true, Names: []string{"work"}})
	if a := said.Next(back).Tools["a"]; slices.Contains(a.Folders, "work/shop") {
		t.Errorf("after the folder was unlinked: %+v", a)
	}
}
