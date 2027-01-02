package rights

import (
	"slices"
	"testing"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// What pushing and merging do for a session with auto mode in a folder inside the one that the
// repository is linked to, and who is named once that one is linked again.
func TestPushingAsksWhereItIsLinked(t *testing.T) {
	yes, asks, no := wire.Yes, wire.Asks, wire.No
	for _, x := range []struct {
		name        string
		mode        string
		push, write string // what somebody set where it is linked
		wide        bool   // there changing files asks by the setting
		pushes      string // with the tool
		merges      string
		named       string // once it is linked again
	}{
		{"nobody set it", wire.ModeAsk, "", "", false, asks, asks, ""},
		{"nobody set it, and they go on by themselves", wire.ModeAuto, "", "", false, yes, yes, "push"},
		{"nobody set it, only in the sandbox", wire.ModeSandbox, "", "", false, yes, yes, "push"},
		{"yes", wire.ModeAsk, yes, "", false, yes, yes, "push"},
		{"ask", wire.ModeAsk, asks, "", false, asks, asks, ""},
		{"ask, and they go on by themselves", wire.ModeAuto, asks, "", false, asks, asks, ""},
		{"never", wire.ModeAsk, no, "", false, no, no, ""},
		{"yes, and files ask", wire.ModeAsk, yes, asks, false, asks, asks, ""},
		{"yes, and files are never", wire.ModeAsk, yes, no, false, no, no, ""},
		{"a home folder, and nobody set it", wire.ModeAsk, "", "", true, asks, asks, ""},
		{"a home folder with a yes", wire.ModeAsk, yes, "", true, yes, yes, "auto"},
	} {
		s := setting(x.mode, true)
		s.Wide = func(path string) bool { return x.wide && path == "/w" }
		folder := func(path string, repos ...string) wire.Folder {
			f := wire.Folder{Path: path, Sandbox: true, Repos: repos, Who: map[string]wire.Rule{}, Always: map[string][]string{}}
			f.Who["a"] = rule("", yes, yes, yes, yes)
			mark(&f, "a", wire.Who)
			return f
		}
		top, in := folder("/w", "me/one"), folder("/w/in")
		for what, to := range map[string]string{wire.Push: x.push, wire.Write: x.write} {
			if to != "" {
				set(&top, "a", what, to)
				mark(&top, "a", what)
			}
		}
		mark(&in, "a", wire.Write, wire.Run, wire.Net, wire.Push, wire.Auto)
		in.Always["a"] = []string{kinds.Auto}
		list := Fill([]wire.Folder{top, in}, s)
		f := Find(list, "/w/in")
		if !GoesOn(f, "a") {
			t.Fatalf("%s: the test proves nothing without auto mode", x.name)
		}
		to, ask, got := pushes(list, "/w/in", "a", "m", "me/one")
		if level := sendsBy(f, "a", to, ask); !got || level != x.pushes {
			t.Errorf("%s: a push: %s, want %s", x.name, level, x.pushes)
		}
		if level := merges(list, "/w/in", "a", "m", "me/one"); level != x.merges {
			t.Errorf("%s: a merge: %s, want %s", x.name, level, x.merges)
		}
		// The folder itself can go on too, so only the one inside is looked at here.
		named := ""
		for w := range waysOf(list, nil, "/w", []string{"/w/in"}, "a", "m") {
			if w.how == "a copy of me/one from /w/in" {
				if named = "push"; w.auto {
					named = "auto"
				}
			}
		}
		if named != x.named {
			t.Errorf("%s: linked again: %q, want %q", x.name, named, x.named)
		}
		if again := Relinked(shutAt(list, "/w"), list, []string{"a"}); len(again) != 1 || x.named == "auto" && !slices.Equal(again[0].Auto, []string{"a"}) || x.pushes != yes && len(again[0].Auto) > 0 {
			t.Errorf("%s: linked again: %+v", x.name, again)
		}
	}
}
