package notes

import (
	"os"
	"path/filepath"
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
		"a skill with an effort":        func(n *wire.Note) { n.Effort = "low" },
		"an effort that does not exist": func(n *wire.Note) { n.Kind, n.Models, n.Effort = wire.Subagent, nil, "huge" },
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

func TestSubagents(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	n := wire.Note{Kind: wire.Subagent, Name: "explorer", About: "search files", Text: "Look.", Effort: "low"}
	if err := Save(root, n); err != nil {
		t.Fatal(err)
	}
	// As others write them down.
	os.WriteFile(filepath.Join(dir, "agents", "theirs.md"), []byte("---\r\nname: theirs\r\ndescription: read logs\r\nmodel: inherit\r\neffort: max\r\n---\r\nRead.\r\n"), 0o600)
	list, broken, err := Load(root, "")
	if err != nil || len(broken) > 0 || len(list) != 2 || !Equal(list[0], n) || list[1].Effort != "max" || list[1].Text != "Read." {
		t.Fatalf("%+v %v %v", list, broken, err)
	}
	// A limit or a right that would not count is not left out in silence.
	for _, l := range []string{"tools: Read", "permissionMode: bypassPermissions", "model: haiku", "hooks:"} {
		os.WriteFile(filepath.Join(dir, "agents", "theirs.md"), []byte("---\ndescription: x\n"+l+"\n---\ny"), 0o600)
		if list, broken, _ := Load(root, ""); len(list) != 1 || len(broken) != 1 {
			t.Errorf("%s was accepted: %+v", l, list)
		}
	}
	for kind, may := range map[string]bool{wire.Claude: true, wire.OpenAI: false, wire.Own: false} {
		if May(n, kind, "claude-opus-5-6") != may {
			t.Errorf("%s: not %v", kind, may)
		}
	}
}
