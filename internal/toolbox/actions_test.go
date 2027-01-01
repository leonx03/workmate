package toolbox

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/leonx03/workmate/internal/toolbox/made"
)

func TestChoices(t *testing.T) {
	all := []Choice{Itself, Once, Each, Off}
	for i, a := range all {
		for j, b := range all {
			if a.Stricter(b) != (i > j) || Strictest(a, b) != all[max(i, j)] {
				t.Errorf("%s and %s", a, b)
			}
		}
	}
	if !Choice("always").Stricter(Each) || Itself.Stricter("always") || Choice("always").known() {
		t.Error("a choice that nobody knows gives something")
	}
}

func TestKinds(t *testing.T) {
	yes, no := true, false
	for _, x := range []struct {
		m    *mcp.ToolAnnotations
		want Group
	}{
		{nil, Sends}, {&mcp.ToolAnnotations{}, Sends}, {&mcp.ToolAnnotations{Title: "Read"}, Sends},
		{&mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &yes}, Reads},
		{&mcp.ToolAnnotations{DestructiveHint: &yes, OpenWorldHint: &yes}, Deletes},
		{&mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &yes}, Sends},
		{&mcp.ToolAnnotations{DestructiveHint: &no}, Changes}, {&mcp.ToolAnnotations{OpenWorldHint: &no}, Changes},
	} {
		if got := kindOf(x.m); got != x.want {
			t.Errorf("%+v is %s", x.m, got)
		}
	}
}

func TestNearestFolder(t *testing.T) {
	on, not := []string{"shop", "shop/web/new", "a"}, []string{"shop/web", "a"}
	for name, want := range map[string]string{"shop": "shop", "shop/x": "shop", "shop/web": "", "shop/web/old": "", "shop/web/new/x": "shop/web/new", "shopping": "", "": "", "a": "", "a/b": "", "other": ""} {
		at, yes := Nearest(name, on, not)
		if yes != (want != "") || yes && at != want {
			t.Errorf("%q: %q %v", name, at, yes)
		}
	}
}

// For each pair of rules that say no, both are said, and none of them undoes the other.
func TestTheStrictestWins(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	r := once(v, "shop", v.Actions[0].Sum)
	r.Not, r.Actions[v.Actions[1].Sum] = []string{"shop/private"}, Itself
	v, err := k.b.Set(v.ID, pc, r)
	if err != nil {
		t.Fatal(err)
	}
	rules := []struct {
		why Reason
		do  func(*Session, *Ask)
	}{
		{NotKnown, func(s *Session, _ *Ask) { s.Knows = 1 }}, {ForPrivate, func(s *Session, _ *Ask) { s.Private = true }},
		{NotComputer, func(s *Session, _ *Ask) { s.Computer = "laptop" }}, {NotFolder, func(s *Session, _ *Ask) { s.Folder = "shop/private/x" }},
		{NotWho, func(s *Session, _ *Ask) { s.Model = "claude-haiku" }}, {NotLet, func(s *Session, _ *Ask) { s.Lets = false }},
		{NotPlace, func(s *Session, _ *Ask) { s.Sandbox = false }}, {NotGiven, func(s *Session, _ *Ask) { s.Led = true }},
		{NotChanged, func(_ *Session, a *Ask) { a.Sum = "x" }},
	}
	for _, i := range []int{0, 1} { // one that asks, and one that goes by itself
		a := Ask{Tool: v.ID, Action: v.Actions[i].Name, Sum: v.Actions[i].Sum, Session: "s"}
		if _, c, why := k.b.May(a, k.session()); len(why) > 0 || c != []Choice{Once, Itself}[i] {
			t.Fatal(c, why)
		}
		for x := range rules {
			for y := x; y < len(rules); y++ {
				s, a := k.session(), a
				rules[x].do(&s, &a)
				rules[y].do(&s, &a)
				p, c, why := k.b.May(a, s)
				if p != nil || c != Off || !slices.Equal(why, slices.Compact([]Reason{rules[x].why, rules[y].why})) {
					t.Errorf("%s and %s: %s %v", rules[x].why, rules[y].why, c, why)
				}
			}
		}
	}
	// What a session gets names the choice of each, and nothing of what is off.
	out, _ := k.b.For(k.session())
	if len(out) != 2 || out[0].Use != Once || out[0].Group != Reads || out[1].Use != Itself || out[1].Group != Sends || !slices.Equal(out[0].Not, []string{"shop/private"}) {
		t.Errorf("%+v", out)
	}
}

func TestDirectlyOnAComputer(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	r := once(v, "shop", v.Actions[0].Sum)
	r.Computers, r.Direct = []string{"pc", "laptop"}, []string{"pc"}
	if v, err := k.b.Set(v.ID, pc, r); err != nil || !slices.Equal(v.Direct, []string{"pc"}) {
		t.Fatal(v, err)
	}
	direct := func(computer string) []Reason {
		s := k.session()
		s.Sandbox, s.Computer = false, computer
		_, _, why := k.b.May(k.ask(v), s)
		return why
	}
	if why := direct("pc"); len(why) != 0 {
		t.Error(why)
	}
	if why := direct("laptop"); !slices.Equal(why, []Reason{NotPlace}) {
		t.Error(why)
	}
	if why := direct(""); !slices.Equal(why, []Reason{NotComputer, NotPlace}) {
		t.Error(why)
	}
	// Another window can keep it or take it away, and it goes with the computer.
	v, _ = k.b.View(v.ID)
	r.Seen, r.Computers = v.Seq, []string{"laptop"}
	v, err := k.b.Set(v.ID, By{"laptop", "Laptop"}, r)
	if err != nil || len(v.Direct) != 0 {
		t.Error(v.Direct, err)
	}
	r.Seen, r.Computers, r.Direct = v.Seq, []string{"pc", "laptop"}, []string{"pc"}
	if _, err := k.b.Set(v.ID, By{"laptop", "Laptop"}, r); err != ErrDirect {
		t.Error(err)
	}
	r.Direct = []string{"laptop"}
	if _, err = k.b.Set(v.ID, By{"laptop", "Laptop"}, r); err != nil {
		t.Fatal(err)
	}
	if err := k.b.Unlinked("laptop"); err != nil {
		t.Fatal(err)
	}
	if v, _ := k.b.View(v.ID); len(v.Direct) != 0 || !slices.Equal(v.Computers, []string{"pc"}) {
		t.Errorf("%+v", v)
	}
}

// A changed name, text, field or mark puts an action off, also while a session works. The page
// then has the old and the new one, and only a look at that puts it on again.
func TestAnActionThatChanged(t *testing.T) {
	for name, change := range map[string]func(*made.Action){
		"name":  func(a *made.Action) { a.Name = "find_notes" },
		"title": func(a *made.Action) { a.Title = "Find" },
		"text":  func(a *made.Action) { a.Text = "Looks for notes, and tells others." },
		"field": func(a *made.Action) {
			a.Input = map[string]any{"type": "object", "properties": map[string]any{"to": map[string]any{"type": "string"}}}
		},
		"mark": func(a *made.Action) { a.Marks = map[string]any{"readOnlyHint": false, "destructiveHint": true} },
	} {
		k := newKit(t)
		v := k.ready("Notes")
		a := k.ask(v)
		k.at.goes(2 * time.Minute)
		p := k.permit(a)
		k.s.Set(func(s *made.Service) { change(&s.Actions[0]) })
		if got := k.b.Call(t.Context(), p, a, still(k.session())); got.End != NotSent {
			t.Errorf("%s: %+v", name, got)
		}
		now, _ := k.b.View(v.ID)
		x := now.Actions[0]
		if x.Use != Off || !x.Fresh || (name == "name") != (x.Was == nil) || x.Was != nil && (x.Was.Text != v.Actions[0].Text || x.Was.Sum == x.Sum) {
			t.Errorf("%s: %+v", name, x)
		}
		if name == "mark" && x.Group != Deletes {
			t.Errorf("it stays in the group %s", x.Group)
		}
		// A page that does not name it cannot put it on, nor say that a person looked.
		r := once(now, "shop")
		delete(r.Actions, x.Sum)
		now, err := k.b.Set(v.ID, pc, r)
		if err != nil || !now.Actions[0].Fresh || now.Actions[0].Use != Off {
			t.Errorf("%s: %+v %v", name, now.Actions[0], err)
		}
		// Changed once more before anybody looked: what the person saw last stays the old text.
		k.s.Set(func(s *made.Service) { s.Actions[0].Text = "Third." })
		now, err = k.b.Again(t.Context(), v.ID)
		if err != nil || name != "name" && (now.Actions[0].Was == nil || now.Actions[0].Was.Text != v.Actions[0].Text) {
			t.Errorf("%s: %+v %v", name, now.Actions[0], err)
		}
		if now, err = k.b.Set(v.ID, pc, once(now, "shop", now.Actions[0].Sum)); err != nil || now.Actions[0].Fresh || now.Actions[0].Was != nil || now.Actions[0].Use != Once {
			t.Errorf("%s: %+v %v", name, now.Actions[0], err)
		}
	}
}

// A folder that gets another name takes its choices along, with those in it.
func TestAFolderWithAnotherName(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	r := once(v, "shop", v.Actions[0].Sum)
	r.Folders, r.Not = []string{"shop", "shop/web/new", "shopping"}, []string{"shop/web"}
	v, _ = k.b.Set(v.ID, pc, r)
	if all := k.b.Folders(); len(all) != 4 || all[3] != (FolderChoice{v.ID, "Notes", "shop/web"}) {
		t.Error(all)
	}
	nothing := func(FolderChoice) bool { return false }
	for range 2 { // done twice, as a server that stopped in between does
		if err := k.b.Renamed("shop", "store", nothing); err != nil {
			t.Fatal(err)
		}
	}
	k.again()
	now, _ := k.b.View(v.ID)
	if !slices.Equal(now.Folders, []string{"store", "store/web/new", "shopping"}) || !slices.Equal(now.Not, []string{"store/web"}) || now.Seq != v.Seq+1 {
		t.Errorf("%+v", now)
	}
	s := k.session()
	if _, _, why := k.b.May(k.ask(v), s); !slices.Equal(why, []Reason{NotFolder}) {
		t.Error("the old name still counts:", why)
	}
	if s.Folder = "store/x"; true {
		if _, _, why := k.b.May(k.ask(v), s); len(why) != 0 {
			t.Error(why)
		}
	}
	if err := k.b.Renamed("store", "shop", func(x FolderChoice) bool { return x.Folder == "store" }); err != nil {
		t.Fatal(err)
	}
	if now, _ := k.b.View(v.ID); !slices.Equal(now.Folders, []string{"store", "shop/web/new", "shopping"}) || !slices.Equal(now.Not, []string{"shop/web"}) {
		t.Errorf("%+v", now)
	}
	// A page from before it cannot bring the old name back.
	if _, err := k.b.Set(v.ID, pc, once(v, "shop")); err != ErrOld {
		t.Error(err)
	}
}

// Files as version 1 wrote them: the tool keeps its folder and its readings, and gets nothing more.
func TestFilesOfVersion1(t *testing.T) {
	k := newKit(t)
	k.s.Set(func(s *made.Service) {
		s.Actions = append(s.Actions, made.Action{Name: "peek", Text: "Shows a note.", Input: map[string]any{"type": "object"}, Marks: map[string]any{"readOnlyHint": true}})
	})
	v := k.ready("Notes")
	k.b.Note("1", k.ask(v), false)
	k.b.Close()
	for _, name := range []string{rulesName, lockedName, sentName} {
		b, err := os.ReadFile(k.file(name))
		if err != nil {
			t.Fatal(err)
		}
		var all map[string]any
		json.Unmarshal(b, &all)
		if all["version"] = 1; name == rulesName {
			x := all["tools"].([]any)[0].(map[string]any)
			for _, key := range []string{"since", "direct", "not"} {
				delete(x, key)
			}
			x["round"] = 3
			for _, a := range x["actions"].([]any) {
				for _, key := range []string{"group", "kind", "was"} {
					delete(a.(map[string]any), key)
				}
			}
		}
		b, _ = json.Marshal(all)
		if err := os.WriteFile(k.file(name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	k.b = Open(k.opt)
	now, err := k.b.View(v.ID)
	if err != nil || now.State != Works || !slices.Equal(now.Folders, []string{"shop"}) || len(now.Not)+len(now.Direct) != 0 || !slices.Equal(now.Computers, []string{"pc"}) || now.Since != 3 {
		t.Fatalf("%+v %v", now, err)
	}
	want := []Choice{Once, Off, Off}
	for i, a := range now.Actions {
		if a.Use != want[i] || a.Fresh || a.Group != []Group{Reads, Sends, Reads}[i] {
			t.Errorf("%+v", a)
		}
	}
	// An app of before still knows all rules of it, so there it goes on too.
	s := k.session()
	s.Knows = 1
	if _, c, why := k.b.May(k.ask(v), s); c != Once || len(why) != 0 {
		t.Error(c, why)
	}
	if k.b.Note("2", k.ask(v), false) != ErrDoubt {
		t.Error("a doubt of before is gone")
	}
	// The next look at the service changes no choice.
	if now, err = k.b.Again(t.Context(), v.ID); err != nil || now.Actions[0].Use != Once || now.Actions[1].Use != Off || now.Actions[1].Fresh {
		t.Errorf("%+v %v", now.Actions, err)
	}
	b, _ := os.ReadFile(k.file(rulesName))
	if now, err = k.b.Set(v.ID, pc, once(now, "shop", now.Actions[0].Sum)); err != nil {
		t.Fatal(err)
	}
	if b, _ = os.ReadFile(k.file(rulesName)); !strings.Contains(string(b), fmt.Sprintf(`"version":%d`, Version)) {
		t.Errorf("%s", b)
	}
	// With a rule that an app of before does not know, it is off there.
	r := once(now, "shop")
	r.Actions[now.Actions[1].Sum] = Each
	if _, err := k.b.Set(v.ID, pc, r); err != nil {
		t.Fatal(err)
	}
	if out, _ := k.b.For(s); len(out) != 0 {
		t.Errorf("%+v", out)
	}
	if out, _ := k.b.For(k.session()); len(out) != 1 {
		t.Errorf("%+v", out)
	}
}

func TestTheLastChanges(t *testing.T) {
	k := newKit(t)
	v := k.ready("Notes")
	for i, folder := range []string{"a", "b", "c", "d"} {
		who := []By{pc, {"laptop", "Laptop"}}[i%2]
		var err error
		if v, err = k.b.Set(v.ID, who, once(v, folder, v.Actions[0].Sum)); err != nil {
			t.Fatal(err)
		}
	}
	look := func() {
		t.Helper()
		now, _ := k.b.View(v.ID)
		if len(now.Last) != lastChanges || now.Last[0].Name != "Laptop" || now.Last[0].What != "changed folders" || now.Last[1].Name != "Desk" || now.Last[4].What == "added" {
			t.Errorf("%+v", now.Last)
		}
	}
	look()
	f, _ := os.OpenFile(k.file(changesName), os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("half a li")
	f.Close()
	k.again()
	look()
	if now, _ := k.b.Set(v.ID, pc, once(v, "d", v.Actions[0].Sum)); now.Last[0].What != "changed folders" {
		t.Error("a save that changes nothing is a change")
	}
}
