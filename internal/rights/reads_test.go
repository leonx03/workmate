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

// Whatever the rules are: after a change that goes from another device no session reads
// more in the folders in its own one, where a person had set that it asks. And what does
// not change that is not kept back for it.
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
							f := Around(list, path)
							if f == nil || !Within(from, path) || reads(list, from, path, id, m, own) || !reads(now, from, path, id, m, own) {
								continue
							}
							if _, set := f.Models[id][m]; set || level(f, id, wire.Who) == wire.Asks && (own || Marked(f, id, wire.Who)) {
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
