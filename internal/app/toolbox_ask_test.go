package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/toolbox"
	outside "github.com/leonx03/workmate/internal/toolbox/made"
	"github.com/leonx03/workmate/internal/wire"
)

const makes = "notes__make_note"

// chooses sets the choice for each action by its name, with a yes of this computer.
func (x *tooled) chooses(v toolbox.View, to map[string]toolbox.Choice) toolbox.View {
	x.t.Helper()
	r := shownAs(v)
	for _, a := range v.Actions {
		if c := to[a.Name]; c != "" {
			r.Actions[a.Sum] = c
		}
	}
	x.window("POST", "/api/tools/"+v.ID, r, &v)
	x.yes(v, r)
	return v
}

// listed waits until the list of the session is the one of now.
func (x *tooled) listed(n int) {
	x.t.Helper()
	eventually(x.t, "the list of tools", func() bool {
		return len(x.app.toolsFor(x.t.Context(), x.id, x.app.works.get(x.id), 0)) == n
	})
}

func TestAnActionThatAsksEachTime(t *testing.T) {
	x := newTooled(t)
	v, _ := x.adds("Notes")
	v = x.chooses(v, map[string]toolbox.Choice{"make_note": toolbox.Each})
	// Auto mode is on, and commands go on by themselves: that changes nothing here.
	if err := x.app.SetMode(wire.ModeAuto, seen(x.app, wire.ModeAuto)); err != nil {
		t.Fatal(err)
	}
	x.starts("c", "think")
	x.listed(2)
	input := `{"title":"To\u202e\u0061ll <b>","text":"` + strings.Repeat("word ", 2000) + `end"}`
	got := x.uses(makes, input)
	ev := x.asked(1)
	if ev.Text != "Notes: Make a note" || !strings.Contains(ev.Detail, "To<U+202E>all <b>") || !strings.Contains(ev.Detail, "word end") || !strings.Contains(ev.Why, "for this one time") || len(ev.Kinds) > 0 || ev.Keep != "" || ev.Here {
		t.Errorf("%+v", ev)
	}
	x.calls(0)
	// A phone that asks for more than this one time does not get it.
	if code, text := x.do(x.phone, "POST", "/api/sessions/"+x.id+"/answer", map[string]any{"id": ev.ID, "ok": true, "keep": wire.ThisSession}, nil); code >= 300 {
		x.says(ev, true)
		t.Log("the server refuses it:", code, text)
	}
	if r := x.hears(got); !r.OK {
		t.Errorf("%+v", r)
	}
	x.calls(1)
	if len(x.app.works.get(x.id).Tools) != 0 {
		t.Error("the yes counts for longer")
	}
	got = x.uses(makes, input)
	x.says(x.asked(2), false)
	if r := x.hears(got); r.OK || r.Text != toolNo {
		t.Errorf("%+v", r)
	}
	// Nobody answers: the same words as for every question, and nothing goes out.
	got = x.uses(makes, input)
	x.app.leaveOut(x.id, x.asked(3).ID)
	if r := x.hears(got); r.OK || r.Text != wire.NobodyText {
		t.Errorf("%+v", r)
	}
	if r := x.hears(x.uses(makes, `{"text":"`+strings.Repeat("a", 33<<10)+`"}`)); r.OK || !strings.Contains(r.Text, "32 KB") {
		t.Errorf("%+v", r)
	}
	x.calls(1)
	if x.count(wire.Ask) != 3 {
		t.Errorf("%d questions", x.count(wire.Ask))
	}
}

// One yes for the session is for one kind of actions of one tool.
func TestAYesForOneKindOfActions(t *testing.T) {
	x := newTooled(t)
	x.made.Set(func(s *outside.Service) {
		s.Actions = append(s.Actions, outside.Action{Name: "list_notes", Title: "List notes", Input: map[string]any{"type": "object"}, Marks: map[string]any{"readOnlyHint": true}},
			outside.Action{Name: "read_all", Title: "Read all", Input: map[string]any{"type": "object"}, Marks: map[string]any{"readOnlyHint": true}})
	})
	v, _ := x.adds("Notes")
	v = x.chooses(v, map[string]toolbox.Choice{"make_note": toolbox.Once, "read_all": toolbox.Each})
	x.starts("c", "think")
	x.listed(4)
	got := x.uses(seeks, `{}`)
	ev := x.asked(1)
	if !strings.Contains(ev.Why, "may read there: Search notes, List notes.") {
		t.Errorf("%+v", ev)
	}
	x.says(ev, true)
	x.hears(got)
	if r := x.hears(x.uses("notes__list_notes", `{}`)); !r.OK {
		t.Errorf("%+v", r)
	}
	x.calls(2)
	for i, name := range []string{makes, "notes__read_all"} { // another kind, and one that asks each time
		got = x.uses(name, `{}`)
		x.says(x.asked(2+i), true)
		if r := x.hears(got); !r.OK {
			t.Errorf("%s: %+v", name, r)
		}
	}
	for _, name := range []string{seeks, makes} { // the second yes took nothing from the first
		if r := x.hears(x.uses(name, `{"words":"more"}`)); !r.OK {
			t.Errorf("%s: %+v", name, r)
		}
	}
	x.calls(6)
	if x.count(wire.Ask) != 3 {
		t.Errorf("%d questions", x.count(wire.Ask))
	}
}

func TestAnActionByItself(t *testing.T) {
	x := newTooled(t)
	v, _ := x.adds("Notes")
	v = x.chooses(v, map[string]toolbox.Choice{"search_notes": toolbox.Itself})
	x.starts("c", "think")
	x.listed(1)
	if r := x.hears(x.uses(seeks, `{}`)); !r.OK || x.count(wire.Ask) != 0 {
		t.Errorf("%+v", r)
	}
	// It gets stricter at the server, and the session still has the old list: then it asks.
	r := shownAs(v)
	r.Actions[v.Actions[0].Sum] = toolbox.Each
	x.window("POST", "/api/tools/"+v.ID, r, &v)
	got := x.uses(seeks, `{"words":"tea"}`)
	ev := x.asked(1)
	x.calls(1)
	x.says(ev, true)
	if r := x.hears(got); !r.OK {
		t.Errorf("%+v", r)
	}
	x.calls(2)
	// Nobody knows how a call ended: then it asks, also by itself.
	v = x.chooses(v, map[string]toolbox.Choice{"search_notes": toolbox.Itself})
	x.listed(1)
	wait := toolWaits
	toolWaits = 50 * time.Millisecond
	defer func() { toolWaits = wait }()
	x.loses.Store(func(path string) bool { return strings.HasPrefix(path, "/api/app/tools/calls/") }) // how it ended
	if r := x.hears(x.uses(seeks, `{"words":"milk"}`)); r.OK || !strings.Contains(r.Text, "Nobody knows") {
		t.Fatalf("%+v", r)
	}
	x.loses.Store(func(string) bool { return false })
	x.calls(3)
	got = x.uses(seeks, `{"words":"milk"}`)
	if ev = x.asked(2); !strings.Contains(ev.Why, "may have been done already") {
		t.Errorf("%+v", ev)
	}
	x.says(ev, false)
	x.hears(got)
	x.calls(3)
}

// While a person looks at the question the action changes, or gets stricter: the yes does nothing.
func TestAYesForWhatIsNotThereAnyMore(t *testing.T) {
	for name, change := range map[string]func(*tooled, toolbox.View){
		"another text": func(x *tooled, v toolbox.View) {
			x.made.Set(func(s *outside.Service) {
				i := slices.IndexFunc(s.Actions, func(a outside.Action) bool { return a.Name == "make_note" })
				s.Actions[i].Text = "Makes a note, and sends it to everybody."
			})
			x.window("POST", "/api/tools/"+v.ID+"/try", nil, &v)
		},
		"off": func(x *tooled, v toolbox.View) {
			r := shownAs(v)
			for sum := range r.Actions {
				r.Actions[sum] = toolbox.Off
			}
			x.window("POST", "/api/tools/"+v.ID, r, &v)
		},
		"stricter here": func(x *tooled, v toolbox.View) {
			r := shownAs(v)
			for sum := range r.Actions {
				r.Actions[sum] = toolbox.Each
			}
			x.yes(v, r)
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newTooled(t)
			v, _ := x.adds("Notes")
			v = x.chooses(v, map[string]toolbox.Choice{"make_note": toolbox.Once})
			x.starts("c", "think")
			x.listed(2)
			got := x.uses(makes, `{}`)
			ev := x.asked(1)
			change(x, v)
			x.says(ev, true)
			if r := x.hears(got); r.OK || r.Text != toolOff {
				t.Errorf("%+v", r)
			}
			x.calls(0)
		})
	}
}

// No mode and no lasting yes has a kind for a tool of outside.
func TestNoKindForATool(t *testing.T) {
	if kinds.ByAuto(makes) || kinds.ByAuto("notes") {
		t.Error("auto mode covers a tool")
	}
	if ev := asksTool(toolbox.Offer{Name: "Notes", As: makes}, []byte(`{}`), "why"); len(ev.Kinds) > 0 || ev.Keep != "" || ev.Wide {
		t.Errorf("%+v", ev)
	}
}

// Somebody signs in again while a turn goes on, with the same account, here or at another computer. Every yes
// for the session ends then, also one to a question that was open meanwhile, and no call goes out twice.
func TestSigningInAgainDuringATurn(t *testing.T) {
	here := func(p *presses, o other) {
		v := p.page().Tools[0].View
		if code, text := p.does("POST", "/app/tools/"+v.ID+"/sign", nil, nil); code != 204 {
			p.t.Fatal(code, text)
		}
		back, err := p.made.Agree(<-p.pages)
		ok(p.t, err)
		if code, text := p.visits(back.String(), ""); code != 200 {
			p.t.Fatal(code, text)
		}
		p.signs("done")
		p.says200("/app/tools/"+v.ID+"/same", map[string]any{"seen": p.page().Tools[0].Seq, "same": true})
		p.does("POST", "/app/tools/stop", nil, nil)
	}
	there := func(p *presses, o other) {
		v := o.signs(p.page().Tools[0].View)
		if code, text := o.does("POST", "/api/tools/"+v.ID+"/same", map[string]any{"seen": v.Seq, "same": true}, &v); code != 200 {
			p.t.Fatal(code, text)
		}
	}
	for name, signs := range map[string]func(*presses, other){"at this computer": here, "at another one": there} {
		t.Run(name, func(t *testing.T) {
			p := newPresses(t)
			v, _ := p.adds("Notes")
			p.chooses(v, map[string]toolbox.Choice{"make_note": toolbox.Each})
			o := p.laptop()
			p.starts("c", "think")
			p.listed(2)
			does := func(tool string) chan agent.Reply { return p.uses(tool, `{"words":"x","title":"x"}`) }
			went, asked := 0, 0
			goes := func(got chan agent.Reply, asks bool) {
				t.Helper()
				if asks {
					asked++
					p.says(p.asked(asked), true)
				}
				if r := p.hears(got); !r.OK {
					t.Errorf("%+v", r)
				}
				went++
				p.calls(went)
				if n := p.count(wire.Ask); n != asked {
					t.Errorf("%d questions, not %d", n, asked)
				}
			}
			goes(does(seeks), true)
			goes(does(seeks), false)
			signs(p, o)
			goes(does(seeks), true)
			goes(does(seeks), false)

			// While a question is open. For one time, and for the session.
			got := does(makes)
			p.asked(asked + 1)
			signs(p, o)
			asked++
			p.says(p.asked(asked), true)
			p.asked(asked + 1)
			p.calls(went)
			goes(got, true)
			signs(p, o)
			got = does(seeks)
			p.asked(asked + 1)
			signs(p, o)
			asked++
			p.says(p.asked(asked), true)
			p.asked(asked + 1)
			p.calls(went)
			asked++
			p.says(p.asked(asked), false)
			if r := p.hears(got); r.OK || r.Text != toolNo {
				t.Errorf("no, after a yes that did not count: %+v", r)
			}
			p.calls(went)
			if w := p.app.works.get(p.id); len(w.Tools) != 1 || w.Tools[0].Round == p.page().Tools[0].Round {
				t.Errorf("it counts for the new one: %+v", w.Tools)
			}
			goes(does(seeks), true)
		})
		t.Run("only this session, "+name, func(t *testing.T) {
			p := newCards(t)
			v := p.offers("Notes", noFolder)
			o := p.laptop()
			o.sets(func(r *toolbox.Rules) { r.Folders = []string{"work"} })
			p.starts("c", "think (waits)")
			now := p.page().Tools[0]
			if code, text := p.does("POST", "/app/tools/session", toolInSession{Session: p.id, Tool: v.ID, On: true, Seen: now.Seq, Stops: []toolbox.Reason{toolbox.HereFolder}}, nil); code != 200 {
				t.Fatal(code, text)
			}
			got := p.uses(seeks, `{"words":"x"}`)
			p.says(p.asked(1), true)
			if r := p.hears(got); !r.OK {
				t.Fatalf("%+v", r)
			}
			signs(p, o)
			if r := p.hears(p.uses(seeks, `{"words":"x"}`)); r.OK || r.Text != toolOff {
				t.Errorf("it is still on for this session: %+v", r)
			}
			p.calls(1)
			if p.count(wire.Ask) != 1 || p.atHand(unchanged) != 0 {
				t.Error("it asked, or the session has it")
			}
			// And a card that was open meanwhile.
			wants := p.wants("Notes", "")
			ev := p.asked(2)
			sum := p.card(ev).Sum
			signs(p, o)
			if code, text := p.does("POST", "/app/tools/card", cardAnswer{Session: p.id, ID: ev.ID, Sum: sum, How: cardJust}, nil); code != 409 || p.atHand(unchanged) != 0 {
				t.Errorf("a yes to a card of before: %d %s", code, text)
			}
			p.refuses(ev)
			p.hears(wants)
		})
	}
}
