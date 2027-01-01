package toolbox

import (
	"bufio"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// What becomes of a yes, for what a second computer cannot show: see TestWhatAYesCovers in internal/app
// for the rest.
func TestTheYesOfAComputer(t *testing.T) {
	on, off := true, false
	chooses := func(f func(*Rules)) func(h Half, v View) Half {
		return func(h Half, v View) Half {
			r := v.rules()
			r.Actions = maps.Clone(r.Actions)
			f(&r)
			return h.Next(Act{Computer: "pc", Tool: v, Chose: r})
		}
	}
	nothing := chooses(func(*Rules) {})
	here := func(h Half, v View) Half { return h.Next(Act{Computer: "pc", Tool: v, UseHere: true}) }
	all := func(h Half, v View) Half { return h.Next(Act{Computer: "pc", Switch: &on, Tools: []View{v}}) }
	phone := func(h *Half, v *View) {
		h.Made, v.Folders = map[string]map[string]int{"work/shop": {}}, append(v.Folders, "work/shop")
	}
	said := func(h *Half, v *View) { phone(h, v); h.Made["work/shop"]["a"] = 2 }
	for name, x := range map[string]struct {
		is   func(h *Half, v *View) // what there was
		does func(h Half, v View) Half
		then func(h *Half, v *View) // somebody else, after it
		want Choice                 // for what reads, in work/shop
	}{
		"another address":                           {func(_ *Half, v *View) { v.At = "new" }, nothing, nil, Off},
		"another address, with the switch":          {func(h *Half, v *View) { h.All, v.At = true, "new" }, nothing, nil, Once},
		"another address, after Use here":           {func(_ *Half, v *View) { v.At = "new" }, here, nil, Once},
		"another address after a yes":               {nil, here, func(_ *Half, v *View) { v.At = "new" }, Off},
		"another account, a change":                 {func(_ *Half, v *View) { v.Round, v.Since = 4, 4 }, nothing, nil, Off},
		"another account, looked at anew":           {func(_ *Half, v *View) { v.Round, v.Since, v.Looked = 4, 4, false }, nothing, nil, Once},
		"another account, after a yes":              {nil, here, func(_ *Half, v *View) { v.Round, v.Since = 4, 4 }, Off},
		"the same account":                          {nil, nothing, func(_ *Half, v *View) { v.Round = 4 }, Once},
		"not here":                                  {nil, chooses(func(r *Rules) { r.Computers = []string{"laptop"} }), nil, Off},
		"not here, and given back elsewhere":        {nil, chooses(func(r *Rules) { r.Computers = []string{"laptop"} }), func(*Half, *View) {}, Off},
		"without a yes one change is none":          {func(h *Half, _ *View) { h.Tools = nil }, chooses(func(r *Rules) { r.Actions["f"] = Itself }), nil, Off},
		"an account that is not here":               {func(h *Half, _ *View) { h.Accounts = nil }, here, nil, Off},
		"a folder that is not here":                 {func(h *Half, _ *View) { h.Names = nil }, here, nil, Off},
		"an action that the page did not show":      {func(h *Half, v *View) { v.Actions[0].Use = Itself }, chooses(func(r *Rules) { delete(r.Actions, "f") }), nil, Once},
		"one it did not show, with a yes from then": {func(h *Half, v *View) { v.Looked, v.At = false, "new" }, chooses(func(r *Rules) { delete(r.Actions, "f") }), nil, Off},
		"stricter elsewhere, a change, and looser":  {func(_ *Half, v *View) { v.Actions[0].Use = Each }, nothing, func(_ *Half, v *View) { v.Actions[0].Use = Once }, Each},
		"a new action":                              {func(h *Half, v *View) { v.Actions[0].Fresh = true }, here, func(_ *Half, v *View) { v.Actions[0].Fresh = false }, Off},

		"a folder of a phone, a change":                 {phone, nothing, nil, Off},
		"a folder of a phone, chosen here":              {func(h *Half, _ *View) { h.Made = map[string]map[string]int{"work/shop": {}} }, chooses(func(r *Rules) { r.Folders = append(slices.Clone(r.Folders), "work/shop") }), nil, Once},
		"a folder of a phone, Use here":                 {phone, here, nil, Once},
		"a folder of a phone, the switch":               {phone, all, nil, Once},
		"a folder of a phone, the switch, not on here":  {func(h *Half, v *View) { phone(h, v); v.Computers = nil }, all, nil, Off},
		"a folder of a phone, the switch off":           {phone, func(h Half, v View) Half { return h.Next(Act{Computer: "pc", Switch: &off, Tools: []View{v}}) }, nil, Off},
		"a folder of a phone, after a yes":              {said, nothing, nil, Once},
		"a folder of a phone, taken away and back":      {said, chooses(func(r *Rules) { r.Folders = []string{"work"} }), func(*Half, *View) {}, Off},
		"a folder of a phone, and back with the switch": {func(h *Half, v *View) { said(h, v); h.All = true }, chooses(func(r *Rules) { r.Folders = []string{"work"} }), func(*Half, *View) {}, Off},

		"an account that goes, and another one comes": {nil, func(h Half, v View) Half { return h.Next(Act{Stays: true, Names: h.Names}) }, func(*Half, *View) {}, Off},
		"a folder that goes, and another one comes":   {nil, func(h Half, v View) Half { return h.Next(Act{Stays: true, Accounts: h.Accounts}) }, func(*Half, *View) {}, Off},
		"another folder that goes": {nil, func(h Half, v View) Half {
			return h.Next(Act{Stays: true, Names: []string{"work", "work/shop"}, Accounts: h.Accounts})
		}, nil, Once},
		"a name that is on its way here": {func(h *Half, _ *View) { h.Names = []string{"home"} }, func(h Half, v View) Half { return h.Next(Act{Stays: true, Accounts: h.Accounts}) }, nil, Once},

		"another name here":    {nil, func(h Half, v View) Half { return h.Next(Act{From: "work/shop", To: "work/store"}) }, nil, Once},
		"a name that is off":   {nil, func(h Half, v View) Half { return h.Next(Act{From: "work/bank", To: "work/shop"}) }, nil, Off},
		"a name from a phone":  {nil, func(h Half, v View) Half { return h.Next(Act{From: "work", To: "home", Phone: true}) }, func(_ *Half, v *View) { v.Folders = []string{"work"} }, Once},
		"another name and off": {nil, func(h Half, v View) Half { return h.Next(Act{From: "work", To: "home"}) }, nil, Off},
	} {
		h, v, _, s := halves()
		v.Looked = true
		if x.is != nil {
			x.is(&h, &v)
		}
		was := v
		v.Actions = slices.Clone(v.Actions)
		h = x.does(h, v)
		if was.Actions = slices.Clone(v.Actions); x.then != nil {
			x.then(&h, &was)
		}
		o := offerOf(was, 0)
		if x.then == nil && !slices.Contains(was.Computers, "pc") {
			o.Use = Off
		}
		if got := h.Lets(o, s); got != x.want {
			t.Errorf("%s: %s, not %s: %+v", name, got, x.want, h)
		}
	}
}

// A change leaves the yes of before alone, because somebody else can be reading it.
func TestNextChangesNothingOfBefore(t *testing.T) {
	h, v, o, s := halves()
	h.Made = map[string]map[string]int{"work/shop": {"a": 3}}
	h.Next(Act{Computer: "pc", Tool: v, Chose: Rules{}})
	h.Next(Act{From: "work", To: "home"})
	if h.Lets(o, s) != Once || h.Made["work/shop"]["a"] != 3 {
		t.Errorf("%+v", h)
	}
}

// Work directly here is for what has a yes, and the rest waits for that alone.
func TestDirectIsNoYesToTheRest(t *testing.T) {
	h, v, o, s := halves()
	v.Looked, h.All = true, true
	for _, yes := range []bool{true, false} {
		if !yes {
			h.Tools = nil
		}
		r := v.rules()
		r.Direct = []string{"pc"}
		x := h.Next(Act{Computer: "pc", Tool: v, Chose: r})
		w := v
		w.Direct = r.Direct
		on := x.On(w, "pc")
		if s.Sandbox = false; (x.Lets(o, s) == Once) != yes || !on.Direct || (on.Is == IsOn) != yes || on.Only == yes {
			t.Errorf("with a yes %v: %s, %+v", yes, x.Lets(o, s), on)
		}
		if x = x.Next(Act{Computer: "pc", Tool: w, UseHere: true}); x.Lets(o, s) != Once {
			t.Errorf("after Use here: %+v", x)
		}
	}
}

// Nothing but Next makes or changes a yes, and one function of the app writes what it says. Another
// place that does would not go by its rule.
func TestOnlyNextMakesAYes(t *testing.T) {
	writes := regexp.MustCompile(`(^|[^\]\w.])(toolbox\.)?(Yes|Only)\{|\.Tools\[[^\]]*\] = |\.Made\[[^\]]*\] = |h\.Tools, h\.Made, |\bh\.Sessions = |\.Sessions\[[^\]]*\](\[[^\]]*\])? = |\bids\[[^\]]*\] = |esHere\.change\(|\bh\.change\(|\by\.(Uses|Not|Who|Direct|Folders|Round)(\[[^\]]*\])?(, [a-z.A-Z]+)? = |\bf\.Tools = |ByPhone = |\bdelete\(ids, |\bc\.waitsIn\(`)
	name := regexp.MustCompile(`^func (\([^)]*\) )?(\w+)`)
	found := map[string]bool{}
	for _, dir := range []string{"../toolbox", "../app"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(path, "_test.go") || !strings.HasSuffix(path, ".go") {
				return err
			}
			b, err := os.ReadFile(path)
			if text := string(b); err != nil || !strings.Contains(text, "Yes{") && !strings.Contains(text, "Only{") && !strings.Contains(text, "yesHere") && !strings.Contains(text, "ByPhone") {
				return err
			}
			in, lines := "", bufio.NewScanner(strings.NewReader(string(b)))
			for lines.Scan() {
				if m := name.FindStringSubmatch(lines.Text()); m != nil {
					in = m[2]
				}
				if line, _, _ := strings.Cut(lines.Text(), "//"); writes.MatchString(line) {
					found[filepath.Base(path)+" "+in] = true
				}
			}
			return lines.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	got := slices.Sorted(maps.Keys(found))
	want := []string{
		"yes.go Next", "yes.go nextTool", "yes.go nextMade", "yes.go renamed", "yes.go stays", "yes.go nextOnly", "yes.go narrows", "yes.go nextNamed", // the rule
		"yes.go Upgraded", "toolbox_here.go read", // what a file says
		"toolbox_here.go saysYesIn", "toolbox_here.go only", // the one that writes, and what forgets a tool that is gone
		"toolbox_here.go toolHalfOf", "toolbox_here.go waitsIn", "toolbox_here.go madeByPhone", "toolbox_here.go toolsWait", "rebase.go rebaseConfig", // which folders are of a phone, and what waits by its name
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("a yes is written in\n%s\nand not only in\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
