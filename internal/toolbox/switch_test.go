package toolbox

import (
	"errors"
	"slices"
	"testing"
)

// A yes for one session takes away what the person saw, for that session as it was then.
func TestOnlyThisSession(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	s := k.session()
	s.Folder, s.Sandbox, s.Model, s.Led, s.Computer = "bank", false, "claude-haiku", true, "laptop"
	laptop := By{"laptop", "laptop"}
	all := []Reason{NotComputer, NotFolder, NotWho, NotPlace, NotGiven}
	if _, why, err := k.b.Why(v.ID, s); err != nil || !slices.Equal(why, all) {
		t.Fatal(why, err)
	}
	may := func(s Session) bool {
		a := k.ask(v)
		a.Session = s.ID
		p, _, _ := k.b.May(a, s)
		out, _ := k.b.For(s)
		if (p != nil) != (len(out) > 0) {
			t.Error("the list and the check differ")
		}
		return p != nil
	}
	for i := range all { // one that the card did not name
		if err := k.b.Switch(v.ID, laptop, s, true, slices.Delete(slices.Clone(all), i, i+1)); !errors.Is(err, ErrOther) || may(s) {
			t.Error(all[i], err)
		}
	}
	if err := k.b.Switch(v.ID, laptop, s, true, all); err != nil || !may(s) {
		t.Fatal(err)
	}
	if on, off := k.b.Just(v.ID, s); !on || off {
		t.Error("it does not say that it is only for this session")
	}
	k.again()
	if !may(s) {
		t.Error("gone after a start")
	}
	for name, f := range map[string]func(*Session){
		"another session":                func(s *Session) { s.ID = "t" },
		"another account":                func(s *Session) { s.Account = "Home" },
		"another kind":                   func(s *Session) { s.Kind = "openai" },
		"another model":                  func(s *Session) { s.Model = "claude-sonnet" },
		"another computer":               func(s *Session) { s.Computer = "phone" },
		"another folder":                 func(s *Session) { s.Folder = "bank/x" },
		"another place":                  func(s *Session) { s.Sandbox = true },
		"an older app":                   func(s *Session) { s.Knows = 2 },
		"private":                        func(s *Session) { s.Private = true },
		"a folder that lets nobody work": func(s *Session) { s.Lets = false },
	} {
		if x := s; true {
			if f(&x); may(x) {
				t.Error(name, "has it too")
			}
		}
	}
	a := k.ask(v)
	a.Session = "t"
	if p, _, why := k.b.May(a, s); p != nil || !slices.Contains(why, NotGiven) {
		t.Error("an action of another session", why)
	}
	a = k.ask(v)
	a.Action, a.Sum = v.Actions[1].Name, v.Actions[1].Sum
	if p, _, why := k.b.May(a, s); p != nil || !slices.Equal(why, []Reason{NotOn}) {
		t.Error("an action that is off", why)
	}

	if err := k.b.Switch(v.ID, laptop, s, false, nil); err != nil || may(s) {
		t.Error("off does not count", err)
	}
	if _, why, _ := k.b.Why(v.ID, s); !slices.Equal(why, append(slices.Clone(all), NotNow)) {
		t.Error(why)
	}
	if err := k.b.Switch(v.ID, laptop, s, true, all); !errors.Is(err, ErrOther) {
		t.Error("a card from before it went off:", err)
	}
	if err := k.b.Switch(v.ID, laptop, s, true, append(slices.Clone(all), NotNow)); err != nil || !may(s) {
		t.Error(err)
	}
	if err := k.b.Forget("t"); err != nil || !may(s) {
		t.Error("another session went")
	}
	if err := k.b.Forget(s.ID); err != nil || may(s) {
		t.Error("its session is gone", err)
	}
}

// Off for one session counts whatever its rules say, and whatever its account or sign-in becomes.
func TestOffInThisSession(t *testing.T) {
	k := newKit(t)
	v, s := k.ready("Notes"), k.session()
	if err := k.b.Switch(v.ID, pc, s, false, nil); err != nil {
		t.Fatal(err)
	}
	for _, knows := range []int{1, 2, 3} {
		x := s
		x.Knows = knows
		if p, _, why := k.b.May(k.ask(v), x); p != nil || !slices.Equal(why, []Reason{NotNow}) {
			t.Error(knows, why)
		}
	}
	x := s
	x.ID = "t"
	a := k.ask(v)
	a.Session = "t"
	if p, _, why := k.b.May(a, x); p == nil {
		t.Error("another session lost it too", why)
	}
	if err := k.b.Switch(v.ID, pc, s, true, []Reason{NotNow}); err != nil {
		t.Fatal(err)
	}
	if p, _, why := k.b.May(k.ask(v), s); p == nil || len(k.b.rules.Sessions) != 0 {
		t.Error(why, k.b.rules.Sessions)
	}
}

// What a person takes away later is not given by a yes for a session from before.
func TestOnlyThisSessionEnds(t *testing.T) {
	for name, x := range map[string]struct {
		s    func(*Session)
		over Reason
		adds func(*Rules) // it is on for all first
		ends func(k *kit, v View) error
		want bool
	}{
		"the folder went on and off": {func(s *Session) { s.Folder = "bank" }, NotFolder, func(r *Rules) { r.Folders = append(r.Folders, "bank") }, nil, false},
		"another folder did":         {func(s *Session) { s.Folder = "bank" }, NotFolder, func(r *Rules) { r.Folders = append(r.Folders, "home") }, nil, true},
		"the model went on and off":  {func(s *Session) { s.Model = "claude-haiku" }, NotWho, func(r *Rules) { r.Who = []Who{{"claude", "Work", []string{"claude-opus", "claude-haiku"}}} }, nil, false},
		"the place went on and off":  {func(s *Session) { s.Sandbox = false }, NotPlace, func(r *Rules) { r.Direct = []string{"pc"} }, nil, false},
		"the folder got another name": {func(s *Session) { s.Folder = "bank" }, NotFolder, nil, func(k *kit, _ View) error {
			return k.b.Renamed(Renaming{From: "bank", To: "bench", Stays: func(FolderChoice) bool { return false }})
		}, true},
		"the computer was unlinked": {func(s *Session) { s.Computer = "laptop" }, NotComputer, nil, func(k *kit, _ View) error { return k.b.Unlinked("laptop") }, false},
		"another one was":           {func(s *Session) { s.Computer = "laptop" }, NotComputer, nil, func(k *kit, _ View) error { return k.b.Unlinked("phone") }, true},
		"signed in again": {func(s *Session) { s.Folder = "bank" }, NotFolder, nil, func(k *kit, v View) error {
			v = k.signIn(v.ID)
			_, err := k.b.SameAccount(v.ID, pc, v.Seq, true)
			return err
		}, false},
		"the tool was taken away": {func(s *Session) { s.Folder = "bank" }, NotFolder, nil, func(k *kit, v View) error { _, err := k.b.Remove(t.Context(), v.ID, pc); return err }, false},
	} {
		t.Run(name, func(t *testing.T) {
			k := newKit(t)
			v, s := k.ready("Notes"), k.session()
			x.s(&s)
			if err := k.b.Switch(v.ID, pc, s, true, []Reason{x.over}); err != nil {
				t.Fatal(err)
			}
			if x.adds != nil {
				was := once(v, "shop", v.Actions[0].Sum)
				now := was
				x.adds(&now)
				v, err := k.b.Set(v.ID, pc, now)
				if err == nil {
					was.Seen = v.Seq
					_, err = k.b.Set(v.ID, pc, was)
				}
				if err != nil {
					t.Fatal(err)
				}
			} else if err := x.ends(k, v); err != nil {
				t.Fatal(err)
			}
			if s.Folder == "bank" && name == "the folder got another name" {
				s.Folder = "bench"
			}
			p, _, why := k.b.May(k.ask(v), s)
			if (p != nil) != x.want || x.want && len(k.b.rules.Sessions) != 1 {
				t.Errorf("%v %v %v", p != nil, why, k.b.rules.Sessions)
			}
		})
	}
}

// What nobody can pass with a card stays closed, also together with what they can.
func TestWhatACardCannotPass(t *testing.T) {
	k := newKit(t)
	v, s := k.ready("Notes"), k.session()
	s.Folder = "bank"
	for _, f := range []func(*Session){func(s *Session) { s.Private = true }, func(s *Session) { s.Lets = false }} {
		x := s
		f(&x)
		if err := k.b.Switch(v.ID, pc, x, true, []Reason{NotFolder, ForPrivate, NotLet}); !errors.Is(err, ErrOther) {
			t.Error(err)
		}
	}
	x := s
	x.Knows = 2
	if err := k.b.Switch(v.ID, pc, x, true, []Reason{NotFolder}); !errors.Is(err, ErrOldApp) {
		t.Error(err)
	}
	r := once(v, "shop")
	r.Actions = map[string]Choice{v.Actions[0].Sum: Off}
	if _, err := k.b.Set(v.ID, pc, r); err != nil {
		t.Fatal(err)
	}
	if err := k.b.Switch(v.ID, pc, s, true, []Reason{NotFolder, NotOn}); !errors.Is(err, ErrOther) {
		t.Error("nothing of it is on, and still", err)
	}
	if err := k.b.Switch("nothing", pc, s, true, nil); !errors.Is(err, ErrNoTool) {
		t.Error(err)
	}
}

// A card on the computer itself: what its half allows after each answer, and for whom.
func TestTheYesOfACard(t *testing.T) {
	type state struct {
		h Half
		v View
		s Session
	}
	for name, x := range map[string]struct {
		is          func(x *state)
		why         []Reason // of both halves; the server by hand
		just, wider Choice   // for what reads, in that session
		next        Choice   // in another session of that folder, after the wider one
		rest        Choice   // in work/shop in the sandbox with the first model, after the wider one
	}{
		"no yes here":          {func(x *state) { x.h.Tools = nil }, nil, Once, Once, Once, Once},
		"another folder":       {func(x *state) { x.s.Folder = "home"; x.h.Names = append(x.h.Names, "home") }, []Reason{NotFolder}, Once, Once, Once, Once},
		"a folder that is off": {func(x *state) { x.s.Folder = "work/bank" }, []Reason{NotFolder}, Once, Once, Once, Once},
		"a folder that waits":  {func(x *state) { x.s.Folder, x.v.Not = "work/bank", nil }, nil, Once, Once, Once, Once},
		"another model":        {func(x *state) { x.s.Model = "small" }, []Reason{NotWho}, Once, Once, Once, Once},
		"directly on it":       {func(x *state) { x.s.Sandbox = false }, []Reason{NotPlace}, Once, Once, Once, Once},
		"with the switch": {func(x *state) {
			x.h.All, x.h.Tools, x.s.Folder, x.h.Names = true, nil, "home", []string{"work", "home"}
		}, []Reason{NotFolder}, Once, Once, Once, Once},
		"a folder of a phone": {func(x *state) {
			x.s.Folder = "home"
			x.h.Names = append(x.h.Names, "home")
			x.h.Made = map[string]map[string]int{"home": {}}
		}, []Reason{NotFolder}, Once, Once, Once, Once},
		"this computer is off": {func(x *state) { x.h.Tools, x.v.Computers = nil, []string{"laptop"} }, []Reason{NotComputer}, Once, Once, Once, Once},
	} {
		t.Run(name, func(t *testing.T) {
			var at state
			at.h, at.v, _, at.s = halves()
			at.v.Looked, at.s.Computer = true, "pc"
			x.is(&at)
			// What changed elsewhere and nobody named goes on waiting.
			at.v.Actions = append(slices.Clone(at.v.Actions), Rule{Action: Action{Name: "send", Sum: "s"}, Group: Sends, Use: Itself})
			at.v.Folders = append(slices.Clone(at.v.Folders), "other")
			at.h.Names = append(slices.Clone(at.h.Names), "other")
			lets := func(h Half, v View, s Session, i int) Choice { s.Computer = ""; return h.Lets(offerOf(v, i), s) }
			if c := lets(at.h, at.v, at.s, 0); c != Off {
				t.Fatal("it is on already", c)
			}
			why := append(slices.Clone(x.why), at.h.Stops(at.v, at.s)...)
			just := at.h.Next(Act{Computer: "pc", Tool: at.v, Asker: &at.s, Only: OnHere})
			if c := lets(just, at.v, at.s, 0); c != x.just || len(just.Stops(at.v, at.s)) != 0 {
				t.Error("just here:", c, just.Stops(at.v, at.s))
			}
			whole := len(at.h.Tools) == 0
			if c := lets(just, at.v, at.s, 3); (c != Off) != whole {
				t.Error("an action that waits:", c)
			}
			for what, f := range map[string]func(*Session){"another": func(s *Session) { s.ID = "t" }, "another account of": func(s *Session) { s.Account = "Home" }, "another place of": func(s *Session) { s.Sandbox = !s.Sandbox }, "another folder of": func(s *Session) { s.Folder = "other" }} {
				s := at.s
				if f(&s); lets(just, at.v, s, 0) != Off && lets(at.h, at.v, s, 0) == Off {
					t.Error(what, "session has it too")
				}
			}
			v2 := at.v
			v2.Round = 9
			if c := lets(just, v2, at.s, 0); c != Off {
				t.Error("after another sign-in:", c)
			}
			if off := just.Next(Act{Tool: at.v, Asker: &at.s, Only: OffHere}); lets(off, at.v, at.s, 0) != Off || !slices.Equal(off.Stops(at.v, at.s), []Reason{NotNow}) {
				t.Error("off does not count")
			}
			if gone := just.Next(Act{Gone: at.s.ID}); lets(gone, at.v, at.s, 0) != Off {
				t.Error("it outlives its session")
			}

			r, can := at.v.Wider(at.s, why)
			if !can {
				t.Fatal("no choice for the folder", why)
			}
			now := at.v.With(r)
			wide := at.h.Next(Act{Computer: "pc", Tool: at.v, Chose: r, Asker: &at.s})
			if c := lets(wide, now, at.s, 0); c != x.wider || len(wide.Stops(now, at.s)) != 0 {
				t.Errorf("for the folder: %s, %v, %+v", c, wide.Stops(now, at.s), wide.Tools)
			}
			s := at.s
			if s.ID = "t"; lets(wide, now, s, 0) != x.next {
				t.Error("another session in that folder")
			}
			_, _, _, s = halves()
			if c := lets(wide, now, s, 0); c != x.rest {
				t.Error("elsewhere:", c)
			}
			if !whole {
				if s.Folder = "other"; lets(wide, now, s, 0) != Off {
					t.Error("a folder that waits went on with it")
				}
				if c := lets(wide, now, at.s, 3); c != Off {
					t.Error("an action that waits went on with it:", c)
				}
			}
			// What a person takes away later is gone for that session too.
			less := shownNow(at.v)
			less.Computers = nil
			if c := lets(just.Next(Act{Computer: "pc", Tool: at.v, Chose: less}), at.v, at.s, 0); slices.Contains(at.v.Computers, "pc") && c != Off {
				t.Error("this computer was taken away, and the session keeps it")
			}
			less = shownNow(at.v)
			less.Actions["f"] = Off
			if c := lets(just.Next(Act{Computer: "pc", Tool: at.v, Chose: less}), at.v, at.s, 0); slices.Contains(at.v.Computers, "pc") && c != Off {
				t.Error("an action was taken away, and the session keeps it")
			}
		})
	}
}

func shownNow(v View) Rules {
	r := v.rules()
	m := map[string]Choice{}
	for k, c := range r.Actions {
		m[k] = c
	}
	r.Actions = m
	return r
}

func TestWiderThanACardCan(t *testing.T) {
	_, v, _, s := halves()
	s.Computer = "pc"
	for _, r := range []Reason{NotThere, NotSignedIn, NotSame, NotLooked, NotKnown, ForPrivate, NotLet, NotChanged, NotOn, HereOn, "new"} {
		if _, can := v.Wider(s, []Reason{NotFolder, r}); can || r.Passable() {
			t.Error(r, "can be passed")
		}
	}
	s.Folder = ""
	if _, can := v.Wider(s, []Reason{NotFolder}); can {
		t.Error("without a folder")
	}
}
