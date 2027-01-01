package toolbox

import (
	"errors"
	"maps"
	"os"
	"regexp"
	"slices"
	"testing"
)

var aPhone = By{ID: "phone", Name: "Phone"}

// sameRules is what a page sends for a tool that nobody changes.
func sameRules(v View) Rules {
	r := v.rules()
	r.Seen, r.Knows, r.Name, r.Actions = v.Seq, Version, v.Name, maps.Clone(r.Actions)
	r.Computers, r.Direct, r.Folders, r.Not = slices.Clone(v.Computers), slices.Clone(v.Direct), slices.Clone(v.Folders), slices.Clone(v.Not)
	r.Who = []Who{}
	for _, w := range v.Who {
		r.Who = append(r.Who, Who{w.Kind, w.Name, slices.Clone(w.Models)})
	}
	return r
}

// manyRules is a tool with something in each field.
func manyRules(t *testing.T) (k *kit, v View) {
	t.Helper()
	k = newKit(t)
	v = k.ready("Notes")
	r := sameRules(v)
	r.Computers, r.Direct = []string{"pc", "laptop"}, []string{"pc"}
	r.Folders, r.Not = []string{"shop", "home"}, []string{"shop/bank"}
	r.Who = []Who{{"claude", "Work", []string{"claude-opus", "claude-small"}}, {"claude", "Home", []string{"claude-opus"}}}
	for sum := range r.Actions {
		r.Actions[sum] = Once
	}
	v, err := k.b.Set(v.ID, By{ID: "pc", Name: "pc"}, r)
	if err != nil {
		t.Fatal(err)
	}
	return k, v
}

// Everybody may take away, whatever it is, and nothing else changes with it.
func TestLessTakesAway(t *testing.T) {
	for name, x := range map[string]struct {
		does func(*Rules)
		is   func(View) bool
	}{
		"a computer":         {func(r *Rules) { r.Computers = []string{"laptop"} }, func(v View) bool { return slices.Equal(v.Computers, []string{"laptop"}) && len(v.Direct) == 0 }},
		"all computers":      {func(r *Rules) { r.Computers = nil }, func(v View) bool { return len(v.Computers)+len(v.Direct) == 0 }},
		"directly":           {func(r *Rules) { r.Direct = nil }, func(v View) bool { return len(v.Computers) == 2 && len(v.Direct) == 0 }},
		"a folder":           {func(r *Rules) { r.Folders = []string{"home"} }, func(v View) bool { return slices.Equal(v.Folders, []string{"home"}) }},
		"a folder in one":    {func(r *Rules) { r.Not = append(r.Not, "shop/till") }, func(v View) bool { return slices.Equal(v.Not, []string{"shop/bank", "shop/till"}) }},
		"one that was on":    {func(r *Rules) { r.Folders, r.Not = []string{"shop"}, append(r.Not, "home") }, func(v View) bool { return slices.Equal(v.Folders, []string{"shop"}) && slices.Contains(v.Not, "home") }},
		"an account":         {func(r *Rules) { r.Who = r.Who[:1] }, func(v View) bool { return len(v.Who) == 1 && len(v.Who[0].Models) == 2 }},
		"a model":            {func(r *Rules) { r.Who[0].Models = []string{"claude-small"} }, func(v View) bool { return slices.Equal(v.Who[0].Models, []string{"claude-small"}) && len(v.Who) == 2 }},
		"an action":          {func(r *Rules) { set(r, Off) }, func(v View) bool { return v.Actions[0].Use == Off }},
		"each time, no more": {func(r *Rules) { set(r, Each) }, func(v View) bool { return v.Actions[0].Use == Each }},
		"all at once": {func(r *Rules) {
			r.Computers, r.Direct, r.Folders, r.Who = nil, nil, nil, nil
			set(r, Off)
		}, func(v View) bool { return len(v.Computers)+len(v.Folders)+len(v.Who) == 0 && v.Actions[0].Use == Off }},
	} {
		k, v := manyRules(t)
		r := sameRules(v)
		x.does(&r)
		now, err := k.b.Less(v.ID, aPhone, r)
		if err != nil || !x.is(now) || now.Seq == v.Seq || now.Last[0].Name != "Phone" {
			t.Errorf("%s: %v %+v", name, err, now)
		}
	}
}

func set(r *Rules, c Choice) {
	for sum := range r.Actions {
		r.Actions[sum] = c
	}
}

// A change that is called narrower, and is wider in one of its fields, does nothing at all. Each field is
// tried alone, and beside a change that takes much away.
func TestLessIsNeverMore(t *testing.T) {
	for name, x := range map[string]struct {
		was  func(*Rules)
		does func(*Rules)
	}{
		"a computer":                       {nil, func(r *Rules) { r.Computers = append(r.Computers, "other") }},
		"another computer in its place":    {nil, func(r *Rules) { r.Computers = []string{"pc", "other"} }},
		"directly on a computer":           {nil, func(r *Rules) { r.Direct = []string{"pc", "laptop"} }},
		"directly in place of another one": {nil, func(r *Rules) { r.Direct = []string{"laptop"} }},
		"a folder":                         {nil, func(r *Rules) { r.Folders = append(r.Folders, "work") }},
		"a folder in one that has it":      {nil, func(r *Rules) { r.Folders = append(r.Folders, "home/x") }},
		"the folder around it":             {func(r *Rules) { r.Folders, r.Not = []string{"shop/till"}, nil }, func(r *Rules) { r.Folders = []string{"shop"} }},
		"a folder that was off":            {nil, func(r *Rules) { r.Not = nil }},
		"another folder off in its place":  {nil, func(r *Rules) { r.Not = []string{"home"}; r.Folders = []string{"shop"} }},
		"an account":                       {nil, func(r *Rules) { r.Who = append(r.Who, Who{"claude", "Other", []string{"claude-opus"}}) }},
		"an account of another kind":       {nil, func(r *Rules) { r.Who[0].Kind = "openai" }},
		"a model":                          {nil, func(r *Rules) { r.Who[1].Models = append(r.Who[1].Models, "claude-small") }},
		"an account twice":                 {nil, func(r *Rules) { r.Who = append(r.Who, Who{"claude", "Home", []string{"claude-small"}}) }},
		"an action by itself":              {nil, func(r *Rules) { set(r, Itself) }},
		"an action that was off":           {func(r *Rules) { set(r, Off) }, func(r *Rules) { set(r, Each) }},
		"once in place of each time":       {func(r *Rules) { set(r, Each) }, func(r *Rules) { set(r, Once) }},
		"the name":                         {nil, func(r *Rules) { r.Name = "Bank" }},
	} {
		for _, much := range []bool{false, true} {
			k, v := manyRules(t)
			if x.was != nil {
				r := sameRules(v)
				x.was(&r)
				var err error
				if v, err = k.b.Set(v.ID, By{ID: "pc"}, r); err != nil {
					t.Fatal(name, err)
				}
			}
			r := sameRules(v)
			x.does(&r)
			if much { // with this, most of it does get less
				if name != "directly on a computer" && name != "directly in place of another one" {
					r.Direct = nil
				}
				r.Not = append(r.Not, "shop/much")
			}
			if _, err := k.b.Less(v.ID, aPhone, r); !errors.Is(err, ErrWider) {
				t.Errorf("%s, with much that is narrower %v: %v", name, much, err)
			}
			if now, _ := k.b.View(v.ID); now.Seq != v.Seq || !now.Same(v.rules()) || now.Name != v.Name || now.Actions[0].Use != v.Actions[0].Use {
				t.Errorf("%s: something changed: %+v", name, now)
			}
		}
	}
}

// An action that is new or changed waits for a person in a window, and a phone that takes something away
// does not look at it for them.
func TestLessLeavesWhatIsNew(t *testing.T) {
	k, v := manyRules(t)
	err := k.b.change(v.ID, -1, func(x *Tool) error {
		was := x.Actions[0].Action
		x.Actions[0].Fresh, x.Actions[0].Use, x.Actions[0].Was, x.Looked = true, Off, &was, false
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	v, _ = k.b.View(v.ID)
	r := sameRules(v)
	r.Folders = []string{"home"}
	now, err := k.b.Less(v.ID, aPhone, r)
	if err != nil || !now.Actions[0].Fresh || now.Actions[0].Was == nil || now.Looked {
		t.Errorf("%v %+v", err, now)
	}
	r = sameRules(now)
	r.Actions[now.Actions[0].Sum] = Each
	if _, err := k.b.Less(v.ID, aPhone, r); !errors.Is(err, ErrWider) {
		t.Error("a new action goes on:", err)
	}
}

// Two changes at once: the second saw a tool that is not there any more.
func TestTwoAtOnceTakeAway(t *testing.T) {
	k, v := manyRules(t)
	one, two := sameRules(v), sameRules(v)
	one.Folders, two.Computers = []string{"home"}, []string{"pc"}
	if _, err := k.b.Less(v.ID, aPhone, one); err != nil {
		t.Fatal(err)
	}
	if _, err := k.b.Less(v.ID, aPhone, two); !errors.Is(err, ErrOld) {
		t.Error(err)
	}
	v, _ = k.b.View(v.ID)
	one = sameRules(v)
	one.Actions["unknown"] = Off
	if _, err := k.b.Less(v.ID, aPhone, one); !errors.Is(err, ErrOld) {
		t.Error("an action that is not there:", err)
	}
	if now, _ := k.b.View(v.ID); len(now.Computers) != 2 || !slices.Equal(now.Folders, []string{"home"}) {
		t.Errorf("%+v", now)
	}
}

// What a phone may pass over for one session, each reason apart, at the server.
func TestWhatAPhoneSwitchesOn(t *testing.T) {
	for name, x := range map[string]struct {
		is   func(*Session)
		want []Reason
		ok   bool
	}{
		"another folder":        {func(s *Session) { s.Folder = "bank" }, []Reason{NotFolder}, true},
		"another account":       {func(s *Session) { s.Account = "Other" }, []Reason{NotWho}, true},
		"another model":         {func(s *Session) { s.Model = "claude-other" }, []Reason{NotWho}, true},
		"of another session":    {func(s *Session) { s.Led = true }, []Reason{NotGiven}, true},
		"another computer":      {func(s *Session) { s.Computer = "third" }, []Reason{NotComputer}, false},
		"outside the sandbox":   {func(s *Session) { s.Sandbox = false; s.Computer = "laptop" }, []Reason{NotPlace}, false},
		"two, one is the place": {func(s *Session) { s.Sandbox = false; s.Computer = "laptop"; s.Folder = "bank" }, []Reason{NotFolder, NotPlace}, false},
		"a private one":         {func(s *Session) { s.Private = true }, []Reason{ForPrivate}, false},
		"only these models":     {func(s *Session) { s.Lets = false }, []Reason{NotLet}, false},
		"an app of part 3":      {func(s *Session) { s.Folder = "bank"; s.Knows = 4 }, []Reason{NotFolder}, false},
	} {
		k, v := manyRules(t)
		s := k.session()
		x.is(&s)
		_, why, err := k.b.Why(v.ID, s)
		if err != nil || !slices.Equal(why, x.want) {
			t.Errorf("%s: it is stopped by %v: %v", name, why, err)
		}
		if got := k.b.PhoneMay(v.ID, s); got != x.ok {
			t.Errorf("%s: the page says %v", name, got)
		}
		err = k.b.SwitchForPhone(v.ID, aPhone, s, why)
		if _, left, _ := k.b.Why(v.ID, s); (err == nil) != x.ok || (len(left) == 0) != x.ok {
			t.Errorf("%s: %v, and then %v", name, err, left)
		}
	}
}

// What a window chose for a session is no choice of a phone: once it is off there, a phone does not bring
// back more than it could give itself.
func TestAPhoneBringsBackNoPlace(t *testing.T) {
	k, v := manyRules(t)
	s := k.session()
	s.Computer, s.Sandbox = "laptop", false
	if err := k.b.Switch(v.ID, By{ID: "laptop"}, s, true, []Reason{NotPlace}); err != nil {
		t.Fatal(err)
	}
	if k.b.PhoneMay(v.ID, s) {
		t.Error("it is on by what the window said, and a phone could do so too")
	}
	if err := k.b.Switch(v.ID, aPhone, s, false, nil); err != nil {
		t.Fatal(err)
	}
	_, why, _ := k.b.Why(v.ID, s)
	if err := k.b.SwitchForPhone(v.ID, aPhone, s, append(why, NotPlace)); !errors.Is(err, ErrPhone) {
		t.Error(err)
	}
}

// The half of a computer, for a yes that came from a phone. The computer does not go by what the server
// says of it, so each of these has to hold without that.
func TestAYesOfAPhone(t *testing.T) {
	for name, x := range map[string]struct {
		is   func(h *Half, v *View, s *Session)
		want Choice
	}{
		"another folder":            {func(h *Half, _ *View, s *Session) { s.Folder = "work/bank" }, Once},
		"another account":           {func(h *Half, _ *View, s *Session) { s.Account = "Home" }, Once},
		"it was switched off there": {func(h *Half, v *View, s *Session) { h.Sessions = map[string]map[string]Only{s.ID: {v.ID: {Off: true}}} }, Once},
		"no yes":                    {func(h *Half, _ *View, _ *Session) { h.Tools = nil }, Off},
		"no yes, and off for the session": {func(h *Half, v *View, s *Session) {
			h.Tools = nil
			h.Sessions = map[string]map[string]Only{s.ID: {v.ID: {Off: true}}}
		}, Off},
		"no yes, with the switch":         {func(h *Half, _ *View, _ *Session) { h.Tools, h.All = nil, true }, Once},
		"the switch, outside the sandbox": {func(h *Half, _ *View, s *Session) { h.Tools, h.All, s.Sandbox = nil, true, false }, Off},
		"outside the sandbox":             {func(h *Half, _ *View, s *Session) { s.Sandbox = false }, Off},
		"outside it, and off": {func(h *Half, v *View, s *Session) {
			s.Sandbox = false
			h.Sessions = map[string]map[string]Only{s.ID: {v.ID: {Off: true}}}
		}, Off},
		"directly, where a yes is": {func(h *Half, v *View, s *Session) {
			s.Sandbox, s.Folder = false, "work/bank"
			y := h.Tools[v.ID]
			y.Direct = true
			h.Tools = map[string]Yes{v.ID: y}
		}, Once},
		"another address":                {func(_ *Half, v *View, _ *Session) { v.At = "new" }, Off},
		"another account at the service": {func(_ *Half, v *View, _ *Session) { v.Round, v.Since = 9, 9 }, Off},
		"a name that had the tool": {func(h *Half, v *View, s *Session) {
			h.Made = map[string]map[string]int{"work/shop": {v.ID: -1, ByName: 1}}
		}, Off},
		"in a folder with such a name": {func(h *Half, v *View, s *Session) { h.Made = map[string]map[string]int{"work": {v.ID: -1, ByName: 1}} }, Off},
		"a folder that a phone made": {func(h *Half, v *View, s *Session) {
			h.Made = map[string]map[string]int{"work/shop": {}}
			v.Folders = append(slices.Clone(v.Folders), "work/shop")
		}, Off},
		"an action that is off here": {func(h *Half, v *View, s *Session) {
			s.Folder = "work/bank"
			y := h.Tools[v.ID]
			y.Uses = nil
			h.Tools = map[string]Yes{v.ID: y}
		}, Off},
		"an action that is stricter here": {func(h *Half, v *View, s *Session) {
			s.Folder = "work/bank"
			y := h.Tools[v.ID]
			y.Uses = map[string]Choice{"f": Each}
			h.Tools = map[string]Yes{v.ID: y}
		}, Each},
		"more at the server than the yes": {func(h *Half, v *View, s *Session) { s.Folder = "work/bank"; v.Actions[0].Use = Itself }, Once},
		"a session that is none":          {func(h *Half, _ *View, s *Session) { s.ID = "" }, Off},
	} {
		h, v, _, s := halves()
		s.ID, v.Actions = "s", slices.Clone(v.Actions)
		x.is(&h, &v, &s)
		now := h.Next(Act{Tool: v, Asker: &s, Only: OnHere, Phone: true})
		got := Off
		if y, is := now.Sessions["s"][v.ID]; is && !y.Off {
			got = cmpChoice(y.Uses["f"])
		}
		if got != x.want {
			t.Errorf("%s: %s, not %s", name, got, x.want)
		}
		if may := h.PhoneMay(v, s); may != (x.want != Off) && name != "an action that is off here" && name != "a session that is none" {
			t.Errorf("%s: the card says %v", name, may)
		}
		if !maps.EqualFunc(now.Tools, h.Tools, func(a, b Yes) bool { return a.Direct == b.Direct && slices.Equal(a.Folders, b.Folders) }) {
			t.Errorf("%s: the yes for the tool itself changed", name)
		}
	}
}

func cmpChoice(c Choice) Choice {
	if c == "" {
		return Off
	}
	return c
}

// Every reason of a server and of a computer, and whether a phone takes it away for one session. What is off
// at the server, and is no more than off here, it can. What is on there and not here waits for a person in
// the window, and a phone never gets past that, neither in the line and the card nor with a yes.
func TestEachReasonOnAPhone(t *testing.T) {
	type is = func(h *Half, v *View, s *Session)
	yes := func(h *Half, v *View, change func(*Yes)) {
		y := h.Tools[v.ID]
		change(&y)
		h.Tools = map[string]Yes{v.ID: y}
	}
	both := func(all ...is) is {
		return func(h *Half, v *View, s *Session) {
			for _, f := range all {
				f(h, v, s)
			}
		}
	}
	other := func(_ *Half, _ *View, s *Session) { s.Folder = "home" }
	model := func(_ *Half, _ *View, s *Session) { s.Model = "small" }
	direct := func(_ *Half, _ *View, s *Session) { s.Sandbox = false }
	folderOn := func(_ *Half, v *View, _ *Session) { v.Folders = []string{"work", "home"} }
	modelOn := func(_ *Half, v *View, _ *Session) { v.Who = []Who{{"claude", "Work", []string{"big", "small"}}} }
	shut := func(h *Half, v *View, _ *Session) {
		yes(h, v, func(y *Yes) { y.Not = []string{"work/bank", "work/shop"} })
	}
	off := func(h *Half, v *View, s *Session) {
		h.Sessions = map[string]map[string]Only{s.ID: {v.ID: {Off: true}}}
	}
	seen := map[Reason]bool{}
	for name, x := range map[string]struct {
		is    is
		stops []Reason
		phone bool
	}{
		"the folder is off":                       {other, []Reason{HereFolder}, true},
		"the folder waits":                        {both(other, folderOn), []Reason{HereFolder}, false},
		"a folder in it waits":                    {both(func(_ *Half, _ *View, s *Session) { s.Folder = "home/deep" }, folderOn), []Reason{HereFolder}, false},
		"a folder that is on there and shut here": {shut, []Reason{HereFolder}, false},
		"the model is off":                        {model, []Reason{HereWho}, true},
		"the model waits":                         {both(model, modelOn), []Reason{HereWho}, false},
		"both are off":                            {both(other, model), []Reason{HereFolder, HereWho}, true},
		"the folder is off and the model waits":   {both(other, model, modelOn), []Reason{HereFolder, HereWho}, false},
		"the folder waits and the model is off":   {both(other, model, folderOn), []Reason{HereFolder, HereWho}, false},
		"the folder waits, and it is off for it":  {both(other, folderOn, off), []Reason{NotNow}, false},
		"the model waits, and it is off for it":   {both(model, modelOn, off), []Reason{NotNow}, false},
		"only off for the session":                {off, []Reason{NotNow}, true},
		"no yes":                                  {func(h *Half, _ *View, _ *Session) { h.Tools = nil }, []Reason{HereAll}, false},
		"no yes, in a folder that is off":         {both(other, func(h *Half, _ *View, _ *Session) { h.Tools = nil }), []Reason{HereAll}, false},
		"directly":                                {direct, []Reason{HerePlace}, false},
		"directly, in a folder that is off":       {both(direct, other), []Reason{HereFolder, HerePlace}, false},
		"directly, where the server has it on":    {both(direct, func(_ *Half, v *View, _ *Session) { v.Direct = []string{"pc"} }), []Reason{HerePlace}, false},
		"no action that is on":                    {func(h *Half, v *View, _ *Session) { yes(h, v, func(y *Yes) { y.Uses = nil }) }, []Reason{HereOn}, false},
		"no action, in a folder that is off":      {both(other, func(h *Half, v *View, _ *Session) { yes(h, v, func(y *Yes) { y.Uses = nil }) }), []Reason{HereFolder}, false},
		"a name that had the tool": {func(h *Half, v *View, _ *Session) {
			h.Made = map[string]map[string]int{"work/shop": {v.ID: -1, ByName: 1}}
		}, []Reason{HereName}, false},
		"the switch for all, in a folder that is on": {both(other, folderOn, func(h *Half, _ *View, _ *Session) { h.Tools, h.All = nil, true }), nil, true},
	} {
		h, v, _, s := halves()
		h.Names, v.Actions = append(h.Names, "home"), slices.Clone(v.Actions)
		x.is(&h, &v, &s)
		why := h.Stops(v, s)
		if !slices.Equal(why, x.stops) {
			t.Errorf("%s: it is stopped by %v", name, why)
		}
		for _, r := range why {
			seen[r] = true
		}
		if may := h.PhoneMay(v, s); may != x.phone {
			t.Errorf("%s: the line and the card say %v", name, may)
		}
		now := h.Next(Act{Tool: v, Asker: &s, Only: OnHere, Phone: true}).Sessions[s.ID][v.ID]
		if on := now.Uses["f"].known() && now.Uses["f"] != Off; on != x.phone {
			t.Errorf("%s: a yes of a phone gives %+v", name, now)
		}
	}
	for _, r := range []Reason{HereAll, HereFolder, HereWho, HerePlace, HereOn, HereName, NotNow} {
		if !seen[r] {
			t.Errorf("nothing here is stopped by %q", r)
		}
	}
	// And those of the server, one by one. A new one is not for a phone until somebody chose that here.
	can := []Reason{NotFolder, NotWho, NotGiven, NotNow, HereFolder, HereWho}
	b, err := os.ReadFile("may.go")
	c, err2 := os.ReadFile("switch.go")
	if err != nil || err2 != nil {
		t.Fatal(err, err2)
	}
	all := regexp.MustCompile(`(?m)^\t\w+ +Reason = "([^"]+)"`).FindAllStringSubmatch(string(b)+string(c), -1)
	if len(all) < 21 {
		t.Fatalf("only %d reasons", len(all))
	}
	for _, m := range all {
		if r := Reason(m[1]); r.ByPhone() != slices.Contains(can, r) {
			t.Errorf("%q: a phone takes it away: %v", r, r.ByPhone())
		}
	}
}
