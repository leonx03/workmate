package rights

import (
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// reads tells whether a session that works in one place reads in another one in it without a
// question, by the functions that decide it. The app does this in hides.
func reads(list []wire.Folder, from, path, id, model string, own bool) bool {
	at, f := Around(list, from), Around(list, path)
	if at == nil || f == nil || Reach(at, id, model) == wire.No || Reach(f, id, model) == wire.No {
		return false
	}
	return at.Path == f.Path || Level(f, id, model) == wire.Yes || own && JustAsks(list, f, id, model)
}

// A model whose name nobody knows can be the one that asks first in a folder, so it asks there
// too, and never reads because nobody set anything for it. A known name goes by its own rule.
func TestAModelWithoutANameAsksWhereAnotherOneDoes(t *testing.T) {
	yes, asks, no := wire.Yes, wire.Asks, wire.No
	for _, c := range []struct {
		big, small, account string // what is set in the folder; the account is on ask around it, by the setting
		level, reach        string // of a model without a name
		reads, other        bool   // whether it reads there from around it, and one that has no rule there
	}{
		{"", "", "", asks, asks, true, true},
		{yes, "", "", asks, asks, true, true},
		{asks, "", "", asks, asks, false, true},
		{asks, yes, "", asks, asks, false, true},
		{no, "", "", asks, no, false, true},
		{no, asks, "", asks, no, false, true},
		{asks, "", yes, asks, asks, false, true},
		{asks, "", asks, asks, asks, false, false},
		{asks, "", no, no, no, false, false}, // nobody opens a folder that is closed to the account
	} {
		in := wire.Folder{Path: "/w/in", Sandbox: true, Who: map[string]wire.Rule{}, Models: map[string]map[string]string{"own": {}}}
		for m, l := range map[string]string{"big": c.big, "small": c.small} {
			if l != "" {
				in.Models["own"][m] = l
			}
		}
		list := []wire.Folder{{Path: "/w", Sandbox: true, Who: map[string]wire.Rule{}}, in}
		if c.account != "" {
			set(&list[1], "own", wire.Who, c.account)
			mark(&list[1], "own", wire.Who)
		}
		s := setting(wire.ModeAsk, true)
		list = Fill(list, s)
		f := Find(list, "/w/in")
		if l, r := Level(f, "own", ""), Reach(f, "own", ""); l != c.level || r != c.reach {
			t.Errorf("%+v: %s and %s", c, l, r)
		}
		if got := reads(list, "/w", "/w/in", "own", "", true); got != c.reads {
			t.Errorf("%+v: without a name it reads: %v", c, got)
		}
		if got := reads(list, "/w", "/w/in", "own", "other", true); got != c.other {
			t.Errorf("%+v: another one reads: %v", c, got)
		}
		if got, want := reads(list, "/w", "/w/in", "own", "big", true), c.big == yes || c.big == "" && c.other; got != want {
			t.Errorf("%+v: the one with the rule reads: %v", c, got)
		}
		for m, want := range map[string]bool{"": c.reads, "other": c.other} { // the table of a move goes by the same
			if got := readsIn(list, "/w/in", f, "own", m); got != want {
				t.Errorf("%+v: the table says of %q that it reads: %v", c, m, got)
			}
			if got := !hidesIn(list, "/w", "own", m, true); got != want {
				t.Errorf("%+v: the table says of %q that it is open in a copy: %v", c, m, got)
			}
		}
	}
}

// Taking the own rules of a folder away is more if a session around it reads there from then on,
// for each kind of account, and wherever it came from that it asked.
func TestTakingRulesAwayOpensAFolder(t *testing.T) {
	yes, asks, no := wire.Yes, wire.Asks, wire.No
	known := map[string][]string{"a": {"m"}, "own": {"m"}}
	for name, c := range map[string]struct {
		mode, account  string
		around, inside string // what a person set for the account, if anything
		known          map[string][]string
		more           bool
		says           string
	}{
		"nothing set":                        {wire.ModeAsk, "a", "", "", nil, true, "a reads here"},
		"set around it":                      {wire.ModeAsk, "a", asks, "", nil, true, "a reads here"},
		"set inside":                         {wire.ModeAsk, "a", "", asks, nil, true, "a reads here"},
		"never around it":                    {wire.ModeAsk, "a", no, asks, nil, false, ""},
		"yes inside, also for later ones":    {wire.ModeAsk, "a", "", yes, nil, false, ""},
		"yes inside, for the models of then": {wire.ModeAsk, "a", "", yes, known, true, "a with a model that came later reads here"},
		"agents go on":                       {wire.ModeAuto, "a", "", "", nil, false, ""},
		"agents go on, and set inside":       {wire.ModeAuto, "a", asks, asks, nil, true, "a reads here"},
		"own, nothing set":                   {wire.ModeAsk, "own", "", "", nil, false, ""}, // it reads there already
		"own, set around it":                 {wire.ModeAsk, "own", asks, "", nil, true, "own reads here"},
		"own, set inside":                    {wire.ModeAsk, "own", "", asks, nil, true, "own reads here"},
		"own, never around it":               {wire.ModeAsk, "own", no, asks, nil, false, ""},
		"own, yes for the models of then":    {wire.ModeAsk, "own", "", yes, known, true, "own with a model that came later reads here"},
	} {
		s := setting(c.mode, true)
		s.Accounts = map[string]bool{c.account: c.account == "own"}
		list := []wire.Folder{{Path: "/w", Sandbox: true, Who: map[string]wire.Rule{}}, {Path: "/w/in", Sandbox: true, Who: map[string]wire.Rule{}, Known: c.known}}
		for i, to := range []string{c.around, c.inside} {
			if to != "" {
				set(&list[i], c.account, wire.Who, to)
				mark(&list[i], c.account, wire.Who)
			}
		}
		list = Fill(list, s)
		now, wider, err := Apply(list, wire.Change{Folder: "/w/in", What: wire.Link, To: wire.No})
		if err != nil {
			t.Fatal(err)
		}
		now = Fill(now, s)
		if got := ReadsMore(list, now, s.Accounts); got != c.more || !c.more && wider {
			t.Errorf("%s: somebody reads more: %v, wider %v", name, got, wider)
		}
		want := []string(nil)
		if c.says != "" {
			want = []string{"/w/in: " + c.says + " without a question, from a folder around it"}
		}
		if got := DescribeReads(list, now, s.Accounts, func(id string) string { return id }); !slices.Equal(got, want) {
			t.Errorf("%s: it says %q", name, got)
		}
	}
}

// Whatever the rules are: after a change that goes from another device no session reads
// more in the folders in its own one, wherever it came from that it asks there. And what
// does not change that is not kept back for it.
func TestWhatAnotherDeviceChangesOpensNoFolder(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	paths, models := []string{"/", "/w", "/w/a", "/w/a/b", "/w/a/b/c", "/w/d", "/x"}, []string{"", "m", "later"}
	went, held, needed := 0, 0, 0
	for i := range 1200 {
		s := setting([]string{wire.ModeAuto, wire.ModeAsk, wire.ModeAsk, wire.ModeSandbox}[i%4], true)
		list := made(r, s)
		for j := range list { // some of it is a rule, and the rest follows
			for _, id := range slices.Sorted(maps.Keys(s.Accounts)) { // so that a seed gives the same each time
				if r.IntN(3) == 0 {
					mark(&list[j], id, wire.Who)
				}
			}
		}
		list = Fill(list, s)
		for range 4 { // one after the other
			if len(list) == 0 {
				break
			}
			c := wire.Change{Folder: list[r.IntN(len(list))].Path, Account: seats[r.IntN(len(seats))]}
			switch r.IntN(6) {
			case 0, 1:
				c.What, c.To, c.Account = wire.Link, wire.No, ""
			case 2, 3:
				c.What, c.Model, c.To = wire.Who, "m", []string{"", "", wire.Asks, wire.No}[r.IntN(4)]
			case 4:
				c.What, c.To = wire.Who, []string{wire.Asks, wire.No}[r.IntN(2)]
			case 5:
				c.What, c.To, c.Allow = wire.Always, wire.No, kinds.Auto
			}
			now, wider, err := Apply(list, c)
			if err != nil {
				t.Fatal(err)
			}
			now = Hold(list, Loosen(Fill(now, s), s, c))
			wider, more := wider || Wider(list, now), ReadsMore(list, now, s.Accounts)
			opens := ""
			for _, from := range paths {
				for _, path := range paths {
					for id, own := range s.Accounts {
						for _, m := range models {
							if Within(from, path) && !reads(list, from, path, id, m, own) && reads(now, from, path, id, m, own) {
								opens = id + " " + m + " from " + from + " in " + path
							}
						}
					}
				}
			}
			if opens != "" && !wider && !more {
				t.Fatalf("%d: %+v: %s\n%s\n%s", i, c, opens, shown(list), shown(now))
			}
			if more && !wider {
				if needed++; opens == "" {
					t.Fatalf("%d: %+v is kept back, and nobody reads more:\n%s\n%s", i, c, shown(list), shown(now))
				}
			}
			if wider || more {
				held++
				continue
			}
			went++
			list = now
		}
	}
	if went < 1000 || held < 500 || needed < 20 {
		t.Errorf("it tests too little: %d went, %d were kept back, %d of them only for this", went, held, needed)
	}
	t.Logf("%d went, %d were kept back, %d of them only for this", went, held, needed)
}
