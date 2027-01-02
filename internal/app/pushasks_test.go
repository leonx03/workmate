package app

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// TestPushingFromAFolderInside uses the push tool in a folder whose repository is linked to the one
// around it. The right has to be there in both. Nobody is there to answer, so what asks is refused.
func TestPushingFromAFolderInside(t *testing.T) {
	const (
		goes, asks, never = "Pushed ", "did not approve", wire.NotAllowed
		at                = "abcdefghij"
	)
	a, home := newApp(t)
	web := withGitHub(t, a, home, "me/shop")
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	around := func(account, what, to string) wire.Change {
		return wire.Change{Folder: outer, Account: account, What: what, To: to}
	}
	let(t, a, link(outer, "me/shop", wire.Yes), around("", wire.Direct, wire.Yes), around("o", wire.Who, wire.Yes))
	a.getRepos(t.Context())
	a.works.change(at, func(w *work) { w.Folder, w.Account, w.Place = inner, "o", wire.Direct })
	top, err := a.place(t.Context(), wire.Command{Session: at, Folder: inner, Account: "o", Place: wire.Direct})
	if err != nil {
		t.Fatal(err)
	}
	shop, bare := filepath.Join(top, "shop"), filepath.Join(web, "me", "shop.git")
	in, _ := json.Marshal(map[string]string{"repo": "me/shop"})
	for _, x := range []struct {
		name   string
		mode   string
		around []wire.Change // on top of yes for all
		inside []wire.Change // on top of auto mode and yes for all
		want   string
		open   bool // nobody set there how it pushes
	}{
		{"yes in both", wire.ModeAuto, nil, nil, goes, false},
		{"around it pushing asks", wire.ModeAuto, []wire.Change{around("o", wire.Push, wire.Asks)}, nil, asks, false},
		{"around it changing files asks", wire.ModeAuto, []wire.Change{around("o", wire.Write, wire.Asks)}, nil, asks, false},
		{"around it the internet asks", wire.ModeAuto, []wire.Change{around("o", wire.Net, wire.Asks)}, nil, goes, false},
		{"around it pushing asks another account", wire.ModeAuto, []wire.Change{around("c", wire.Push, wire.Asks)}, nil, goes, false},
		{"around it pushing is on never", wire.ModeAuto, []wire.Change{around("o", wire.Push, wire.No)}, nil, never, false},
		{"inside pushing asks", wire.ModeAuto, nil, []wire.Change{{Folder: inner, Account: "o", What: wire.Push, To: wire.Asks}}, asks, false},
		{"ask first, yes in both", wire.ModeAsk, nil, nil, goes, false},
		{"ask first, and around it pushing asks", wire.ModeAsk, []wire.Change{around("o", wire.Push, wire.Asks)}, nil, asks, false},
		{"ask first, and around it nobody set how it pushes", wire.ModeAsk, nil, nil, asks, true},
	} {
		mode(t, a, x.mode)
		for _, what := range []string{wire.Who, wire.Write, wire.Run, wire.Net, wire.Push} {
			let(t, a, around("o", what, wire.Yes))
		}
		let(t, a, around("c", wire.Push, wire.Yes))
		let(t, a, x.around...)
		if x.open {
			a.keep(func(c *Config) {
				c.Folders = rights.Clone(c.Folders)
				f := rights.Find(c.Folders, outer)
				f.Set["o"] = slices.DeleteFunc(f.Set["o"], func(what string) bool { return what == wire.Push })
			})
			mode(t, a, x.mode) // it follows that again
		}
		let(t, a, onward(inner)...) // after it, or a yes that says the same is no rule
		if !a.auto(a.works.get(at)) {
			t.Fatalf("%s: the test proves nothing without auto mode", x.name)
		}
		let(t, a, x.inside...)
		gitIn(t, shop, "commit", "-q", "--allow-empty", "-m", x.name)
		text, ok := a.push(at, a.works.get(at), in)
		if ok != (x.want == goes) || !strings.Contains(text, x.want) {
			t.Errorf("%s: %v, %s", x.name, ok, text)
		}
		there := strings.Contains(gitIn(t, bare, "log", "--all", "--format=%s"), x.name)
		if there != (x.want == goes) {
			t.Errorf("%s: it is at GitHub: %v", x.name, there)
		}
		w := a.works.get(at) // the sandbox goes by the same
		w.Place = wire.Sandbox
		if level := a.mayPushCopy(w, w.Copies[0]); (level == wire.Asks && a.pushAsks(w, w.Copies[0].Clone, level)) != (x.want == asks) {
			t.Errorf("%s: in the sandbox it is %s", x.name, level)
		}
		if got := runIn(a, at, "git -C "+filepath.ToSlash(filepath.Join(outer, "shop"))+" push origin x"); x.want == asks && got != wire.Asks || x.want == never && got != wire.No {
			t.Errorf("%s: a command in the clone: %s", x.name, got)
		}
	}
}
