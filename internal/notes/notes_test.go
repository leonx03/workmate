package notes

import (
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

func TestTidy(t *testing.T) {
	good := wire.Note{Kind: wire.Skill, Folder: `Work\Shop/`, Name: "review", About: " when\nreviewing ", Text: "a\r\nb\n", Models: []string{" Qwen", "", "qwen"}}
	n, err := Tidy(good)
	if err != nil || n.Folder != "work/shop" || n.About != "when reviewing" || n.Text != "a\nb" || !slices.Equal(n.Models, []string{"qwen"}) {
		t.Errorf("%+v %v", n, err)
	}
	for what, f := range map[string]func(*wire.Note){
		"another kind":                  func(n *wire.Note) { n.Kind = "rule" },
		"a name with a slash":           func(n *wire.Note) { n.Name = "../x" },
		"no name":                       func(n *wire.Note) { n.Name = "" },
		"no use":                        func(n *wire.Note) { n.About = "" },
		"no text":                       func(n *wire.Note) { n.Text = " \n" },
		"too long":                      func(n *wire.Note) { n.Text = strings.Repeat("x", maxSkill+1) },
		"instructions with a name":      func(n *wire.Note) { n.Kind = wire.Instructions },
		"a memory for some models only": func(n *wire.Note) { n.Kind = wire.MemoryNote },
		"models that are no words":      func(n *wire.Note) { n.Models = []string{"a b"} },
	} {
		n := good
		f(&n)
		if _, err := Tidy(n); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
}

func TestWhichNotesCount(t *testing.T) {
	list := []wire.Note{
		{Kind: wire.Skill, Name: "x", Folder: "work/shop", Text: "deep"},
		{Kind: wire.Skill, Name: "x", Text: "outer"},
		{Kind: wire.Instructions, Folder: "work/shop", Text: "shop rules"},
		{Kind: wire.Instructions, Text: "house rules"},
		{Kind: wire.MemoryNote, Name: "other", Folder: "work/site", About: "secret", Text: "secret"},
		{Kind: wire.MemoryNote, Name: "almost", Folder: "work/sho", About: "secret", Text: "secret"},
		{Kind: wire.MemoryNote, Name: "deeper", Folder: "work/shop/inner", About: "secret", Text: "secret"},
	}
	got := For(list, "work/shop")
	if p := Prompt(got); len(got) != 3 || strings.Contains(p, "secret") || strings.Index(p, "house rules") > strings.Index(p, "shop rules") {
		t.Errorf("%+v\n%s", got, p)
	}
	if n := Find(got, wire.Note{Kind: wire.Skill, Name: "x", Folder: "work/shop"}); n.Text != "deep" {
		t.Errorf("%+v", n)
	}
	if got := For(list, "work"); len(got) != 2 {
		t.Errorf("around it: %+v", got)
	}
}

func TestSkillsForSomeModels(t *testing.T) {
	for _, c := range []struct {
		models      []string
		kind, model string
		may         bool
	}{
		{nil, wire.OpenAI, "gpt", true},
		{[]string{"qwen"}, wire.Own, "Qwen4-35B.gguf", true},
		{[]string{"qwen"}, wire.Claude, "claude-opus-5-6", false},
		{[]string{"claude"}, wire.Claude, "opus", true},
		{[]string{"claude"}, wire.Own, "claude-like", false},
		{[]string{"chatgpt", "opus"}, wire.Claude, "claude-opus-5-6", true},
		{[]string{"chatgpt", "opus"}, wire.Claude, "", false},
		{[]string{"local"}, wire.OpenAI, "local", false},
	} {
		if May(wire.Note{Kind: wire.Skill, Models: c.models}, c.kind, c.model) != c.may {
			t.Errorf("%+v", c)
		}
	}
}

func TestExpand(t *testing.T) {
	list := []wire.Note{{Kind: wire.Skill, Name: "review", Text: "look twice", Models: []string{"qwen"}}, {Kind: wire.MemoryNote, Name: "old", Text: "x"}}
	if got, err := Expand("/review the last commit", list, wire.Own, "qwen4"); err != nil || !strings.Contains(got, "look twice") || !strings.HasSuffix(got, "the last commit") {
		t.Errorf("%q %v", got, err)
	}
	if _, err := Expand("/review", list, wire.Claude, "opus"); err == nil {
		t.Error("a skill went to a model that it is not for")
	}
	for _, same := range []string{"/old", "/reviews x", "/home/me is full", "see /review", ""} {
		if got, err := Expand(same, list, wire.Own, "qwen4"); got != same || err != nil {
			t.Errorf("%q became %q %v", same, got, err)
		}
	}
}

func TestNewsIsOnlyWhatChanged(t *testing.T) {
	had := "# Rules\n\nbe kind\n\n# Skills\n\n- fix: small work\n- plan: a plan\n\n# Memory\n\n- colour: it is blue, and this line is long enough to show that it does not come along"
	now := strings.Replace(had, "- plan: a plan", "- plan: a better plan\n- pr: a text", 1)
	got := News(had, now)
	if !strings.Contains(got, "\n\n  # Skills\n- - plan: a plan\n+ - plan: a better plan\n+ - pr: a text\n\n---") {
		t.Errorf("%q", got)
	}
	for _, not := range []string{"be kind", "# Memory", "colour", "- fix"} {
		if strings.Contains(got, not) {
			t.Errorf("%q came along: %q", not, got)
		}
	}
	// A line that is only new comes with the one before it, once.
	got = News(had, strings.Replace(had, "- plan: a plan", "- plan: a plan\n  not on Friday\n  not at night", 1))
	if !strings.Contains(got, "\n\n  # Skills\n  - plan: a plan\n+   not on Friday\n+   not at night\n\n---") || !strings.Contains(got, "another model") {
		t.Errorf("%q", got)
	}
	if got := News(had, strings.Replace(had, "# Rules\n", "# Rules\n\nbe quick\n", 1)); !strings.Contains(got, "\n\n  # Rules\n+ be quick\n\n---") {
		t.Errorf("right under a heading: %q", got)
	}
	for what, got := range map[string]string{"unknown": News("", now), "all is new": News("something else", "short")} {
		if !strings.Contains(got, "instead of what you got before") {
			t.Errorf("%s: %q", what, got)
		}
	}
}

func TestDiff(t *testing.T) {
	if got := Diff("a\nb\nc\nd", "a\nx\nc\ny\nd"); got != "  a\n- b\n+ x\n  c\n+ y\n  d" {
		t.Errorf("%q", got)
	}
	if got := Diff("", "a"); got != "+ a" {
		t.Errorf("%q", got)
	}
	// Whatever the texts are, both can be read back in full.
	for _, c := range [][2]string{{"a\na\nb", "a\nb\nb"}, {"x", "y"}, {"a\nb", "b\na"}, {"", ""}, {strings.Repeat("a\n", 2100), strings.Repeat("b\n", 2100)}} {
		var old, now []string
		for _, l := range lines(Diff(c[0], c[1])) {
			if l[0] != '+' {
				old = append(old, l[2:])
			}
			if l[0] != '-' {
				now = append(now, l[2:])
			}
		}
		if strings.Join(old, "\n") != c[0] || strings.Join(now, "\n") != c[1] {
			t.Errorf("%q", c)
		}
	}
}
