package toolbox

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// along is a session under another one, that was given tools.
func (k *kit) along(id string, giver Session, tools ...wire.ToolAlong) Session {
	s := k.session()
	s.ID, s.Led, s.Along, s.Giver = id, true, tools, &giver
	return s
}

// boss is a session of a person with the same rules.
func (k *kit) boss(id string) Session {
	s := k.session()
	s.ID = id
	return s
}

// all lets a tool do everything in the folder shop.
func (k *kit) all(v View) View {
	k.Helper()
	sums := []string{}
	for _, a := range v.Actions {
		sums = append(sums, a.Sum)
	}
	v, err := k.b.Set(v.ID, pc, once(v, "shop", sums...))
	if err != nil {
		k.Fatal(err)
	}
	return v
}

// gets are the kinds of actions that a session has of a tool, as its list says it, and the check has to say
// the same of each.
func (k *kit) gets(v View, s Session) (out []Group) {
	k.Helper()
	offers, _ := k.b.For(s)
	for _, x := range v.Actions {
		i := slices.IndexFunc(offers, func(o Offer) bool { return o.Tool == v.ID && o.Action.Name == x.Name })
		p, _, why := k.b.May(Ask{Tool: v.ID, Action: x.Name, Sum: x.Sum, Session: s.ID, Round: v.Round, Input: []byte(`{}`)}, s)
		if (i >= 0) != (p != nil) {
			k.Errorf("%s of %s: in the list: %v, and the check says %v", x.Name, s.ID, i >= 0, why)
		}
		if p == nil {
			continue
		}
		if !slices.Equal(p.By(), offers[i].By) {
			k.Errorf("%v and %v", p.By(), offers[i].By)
		}
		if !slices.Contains(out, x.Kind) {
			out = append(out, x.Kind)
		}
	}
	slices.Sort(out)
	return out
}

func (k *kit) has(what string, v View, s Session, want much) {
	k.Helper()
	got := k.gets(v, s)
	is := whole
	if len(got) == 0 {
		is = nothing
	} else if len(got) == 1 && got[0] == Reads {
		is = reading
	}
	if is != want {
		k.Errorf("%s: it has %v, and not %d", what, got, want)
	}
}

// What a session has of a tool is never more than what the one that gave it has now.
func TestGivenAlong(t *testing.T) {
	k := newKit(t)
	v := k.all(k.ready("Notes"))
	all, reads := wire.ToolAlong{Tool: v.ID}, wire.ToolAlong{Tool: v.ID, Reads: true}
	boss := k.boss("boss")
	k.has("who gives", v, boss, whole)
	k.has("given", v, k.along("s", boss, all), whole)
	k.has("only reading", v, k.along("s", boss, reads), reading)
	k.has("nothing", v, k.along("s", boss), nothing)
	k.has("another tool", v, k.along("s", boss, wire.ToolAlong{Tool: "other"}), nothing)
	for what, change := range map[string]func(*Session){
		"no giver any more":          func(s *Session) { s.Giver = nil },
		"the giver is elsewhere":     func(s *Session) { s.Giver.Folder = "other" },
		"the giver has no folder":    func(s *Session) { s.Giver.Folder = "" },
		"another model of the giver": func(s *Session) { s.Giver.Model = "claude-haiku" },
		"another account of it":      func(s *Session) { s.Giver.Account = "Home" },
		"another computer of it":     func(s *Session) { s.Giver.Computer = "laptop" },
		"the giver works directly":   func(s *Session) { s.Giver.Sandbox = false },
		"a private giver":            func(s *Session) { s.Giver.Private = true },
		"the giver may not work":     func(s *Session) { s.Giver.Lets = false },
		"its own folder":             func(s *Session) { s.Folder = "other" },
		"its own model":              func(s *Session) { s.Model = "claude-haiku" },
		"its own account":            func(s *Session) { s.Account = "Home" },
		"its own computer":           func(s *Session) { s.Computer = "laptop" },
		"directly":                   func(s *Session) { s.Sandbox = false },
		"private":                    func(s *Session) { s.Private = true },
		"the folder does not let it": func(s *Session) { s.Lets = false },
		"an app of before this":      func(s *Session) { s.Knows = FromGiving - 1 },
		"the giver was given none":   func(s *Session) { s.Giver.Led = true },
	} {
		g := boss
		s := k.along("s", g, all)
		change(&s)
		k.has(what, v, s, nothing)
	}
	// A rule that changes counts for both, and at once.
	if _, err := k.b.Set(v.ID, pc, once(v, "shop", v.Actions[0].Sum)); err != nil {
		t.Fatal(err)
	}
	k.has("only what reads is on", v, k.along("s", boss, all), reading)
}

// Nobody further down has more than the one above, whatever stands with it.
func TestGivenAlongInAChain(t *testing.T) {
	k := newKit(t)
	v := k.all(k.ready("Notes"))
	all, reads := wire.ToolAlong{Tool: v.ID}, wire.ToolAlong{Tool: v.ID, Reads: true}
	chain := func(top Session, gave ...wire.ToolAlong) Session {
		for i, a := range gave {
			top = k.along(fmt.Sprint("s", i), top, a)
		}
		return top
	}
	boss := k.boss("boss")
	s := chain(boss, all, all, all)
	k.has("three", v, s, whole)
	if p, _, _ := k.b.May(Ask{Tool: v.ID, Action: v.Actions[0].Name, Sum: v.Actions[0].Sum, Session: s.ID, Round: v.Round}, s); p == nil || !slices.Equal(p.By(), []string{"boss", "s0", "s1"}) {
		t.Errorf("%+v", p)
	}
	k.has("only reading at the first", v, chain(boss, reads, all, all), reading)
	k.has("only reading in the middle", v, chain(boss, all, reads, all), reading)
	k.has("nothing in the middle", v, chain(boss, all, wire.ToolAlong{}, all), nothing)
	for _, id := range []string{"boss", "s0", "s1", "s2"} {
		if err := k.b.Switch(v.ID, pc, Session{ID: id}, false, nil); err != nil {
			t.Fatal(err)
		}
		k.has(id+" lost it", v, s, nothing)
		if err := k.b.Forget(id); err != nil {
			t.Fatal(err)
		}
		k.has(id+" has it again", v, s, whole)
	}
}

// What a person turned on for only this session does not go along, and does not wait for who gave it.
func TestOnlyThisSessionDoesNotGoAlong(t *testing.T) {
	k := newKit(t)
	v := k.all(k.ready("Notes"))
	a := wire.ToolAlong{Tool: v.ID}
	boss := k.boss("boss")
	boss.Folder = "other"
	if err := k.b.Switch(v.ID, pc, boss, true, []Reason{NotFolder}); err != nil {
		t.Fatal(err)
	}
	k.has("the giver, by Only this session", v, boss, whole)
	if out, left := k.b.Gives(boss, []wire.ToolGive{{Name: "Notes", Tool: v.ID}}); len(out) != 0 || !slices.Equal(left, []string{"Notes"}) {
		t.Error(out, left)
	}
	s := k.along("s", boss, a) // as if it had gone along all the same
	k.has("under it", v, s, nothing)
	turned := k.session()
	turned.From = []*Session{&boss}
	k.has("a turn that it began", v, turned, nothing)
	// The same choice for the one below counts there, and nowhere else.
	if err := k.b.Switch(v.ID, pc, s, true, []Reason{NotGiven}); err != nil {
		t.Fatal(err)
	}
	k.has("turned on below", v, s, whole)
	if p, _, _ := k.b.May(k.ask(v), s); p == nil || len(p.By()) != 0 {
		t.Errorf("it waits for others: %+v", p)
	}
	k.has("below that", v, k.along("deeper", s, a), nothing)
	k.has("beside it", v, k.along("beside", boss, a), nothing)
}

// A turn that others began, or wrote in, has at most what each of them has.
func TestATurnOfAnotherSession(t *testing.T) {
	k := newKit(t)
	v := k.all(k.ready("Notes"))
	a, b := k.boss("a"), k.boss("b")
	only := k.along("only", a, wire.ToolAlong{Tool: v.ID, Reads: true})
	none := k.along("none", a)
	for what, x := range map[string]struct {
		from []*Session
		want much
	}{
		"one that has it":     {[]*Session{&a}, whole},
		"two that have it":    {[]*Session{&a, &b}, whole},
		"one with reading":    {[]*Session{&only}, reading},
		"that and another":    {[]*Session{&a, &only, &b}, reading},
		"one with none":       {[]*Session{&none}, nothing},
		"one of two has none": {[]*Session{&a, &none}, nothing},
		"nobody knows":        {[]*Session{nil}, nothing},
		"one is not known":    {[]*Session{&a, nil}, nothing},
	} {
		s := k.session()
		s.From = x.from
		k.has(what, v, s, x.want)
		led := k.along("s", b, wire.ToolAlong{Tool: v.ID, Reads: true})
		led.From = x.from
		k.has(what+", under a lead", v, led, min(x.want, reading))
		if s.Knows = FromGiving - 1; true {
			k.has(what+", in an older app", v, s, nothing)
		}
	}
}

// The answer to who gives along does not tell whether a tool is there.
func TestGives(t *testing.T) {
	k := newKit(t)
	v, writes := k.all(k.ready("Notes")), k.ready("Writes")
	writes, _ = k.b.Set(writes.ID, pc, once(writes, "shop", writes.Actions[1].Sum))
	off := k.ready("Off")
	off, _ = k.b.Set(off.ID, pc, once(off, "other", off.Actions[0].Sum))
	boss := k.boss("boss")
	ask := func(s Session, want ...wire.ToolGive) string {
		out, left := k.b.Gives(s, want)
		names := map[string]string{v.ID: "Notes", writes.ID: "Writes"}
		said := []string{}
		for _, a := range out {
			said = append(said, fmt.Sprint(names[a.Tool], a.Reads))
		}
		return strings.Join(said, " ") + "|" + strings.Join(left, " ")
	}
	give := func(name, id string, reads bool) wire.ToolGive {
		return wire.ToolGive{Name: name, Tool: id, Reads: reads}
	}
	only := k.along("only", boss, wire.ToolAlong{Tool: v.ID, Reads: true}, wire.ToolAlong{Tool: writes.ID, Reads: true})
	turned := k.boss("turned")
	turned.From = []*Session{&only}
	for what, x := range map[string][2]string{
		"all of it":                     {ask(boss, give("Notes", v.ID, false)), "Notesfalse|"},
		"only reading":                  {ask(boss, give("Notes", v.ID, true)), "Notestrue|"},
		"twice, the least counts":       {ask(boss, give("Notes", v.ID, false), give("notes", v.ID, true)), "Notestrue|"},
		"who has only reading":          {ask(only, give("Notes", v.ID, false)), "Notestrue|"},
		"who has nothing of what is on": {ask(only, give("Writes", writes.ID, false)), "|Writes"},
		"in a turn of that one":         {ask(turned, give("Notes", v.ID, false)), "Notestrue|"},
		"off, and not there":            {ask(boss, give("Off", off.ID, false), give("Gone", "", false), give("Other", "1234", false)), "|Off Gone Other"},
	} {
		if x[0] != x[1] {
			t.Errorf("%s: %q, and not %q", what, x[0], x[1])
		}
	}
	if err := k.b.Switch(v.ID, pc, boss, false, nil); err != nil {
		t.Fatal(err)
	}
	if got := ask(boss, give("Notes", v.ID, false)); got != "|Notes" {
		t.Error("off in this session:", got)
	}
}

// Who gave it loses it between the check and the sending, or it is another one by then.
func TestTheGiverChangesMeanwhile(t *testing.T) {
	k := newKit(t)
	v := k.all(k.ready("Notes"))
	a := wire.ToolAlong{Tool: v.ID}
	for what, change := range map[string]func(s *Session){
		"nothing":         nil,
		"off at who gave": func(*Session) { k.b.Switch(v.ID, pc, Session{ID: "boss"}, false, nil) },
		"it is gone":      func(s *Session) { s.Giver = nil },
		"another model":   func(s *Session) { s.Giver.Model = "claude-haiku" },
		"another lead":    func(s *Session) { g := k.boss("next"); s.Giver = &g },
		"another wrote":   func(s *Session) { g := k.boss("other"); s.From = []*Session{&g} },
	} {
		s := k.along("s", k.boss("boss"), a)
		p, _, why := k.b.May(k.ask(v), s)
		if p == nil {
			t.Fatal(what, why)
		}
		was := len(k.s.Calls())
		got := k.b.Call(t.Context(), p, k.ask(v), func() (Session, bool) {
			if change != nil {
				change(&s)
			}
			return s, true
		})
		if sent := len(k.s.Calls()) > was; sent != (change == nil) || sent != got.OK {
			t.Errorf("%s: %+v", what, got)
		}
		k.b.Forget("boss")
	}
}

// The half of a computer is asked for who gave it along too, and what that one has for only itself is no yes.
func TestTheHalfOfWhoGives(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	boss := k.boss("boss")
	offers, _ := k.b.For(k.along("s", boss, wire.ToolAlong{Tool: v.ID}))
	if len(offers) != 1 || !slices.Equal(offers[0].By, []string{"boss"}) {
		t.Fatalf("%+v", offers)
	}
	o := offers[0]
	h := Half{Names: []string{"shop", "other"}, Accounts: []Who{{Kind: "claude", Name: "Work"}}}
	h = h.Next(Act{Computer: "pc", Tool: v, UseHere: true})
	if h.LetsGive(o, boss) != Once {
		t.Error("with the yes of this computer")
	}
	if (Half{}).LetsGive(o, boss) != Off {
		t.Error("without one")
	}
	elsewhere := boss
	elsewhere.Folder = "other"
	h.Sessions = map[string]map[string]Only{"boss": {v.ID: {Off: true}}}
	if h.LetsGive(o, boss) != Off {
		t.Error("off in its own session")
	}
	if h.LetsGive(o, elsewhere) != Off {
		t.Error("another folder")
	}
}
