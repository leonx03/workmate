package app

import (
	"path/filepath"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestEachWayToPushAsksUntilAYes goes over the ways to push and to merge, for a session with auto mode
// in a folder inside the one that the repository is linked to, and looks at the words of the question.
func TestEachWayToPushAsksUntilAYes(t *testing.T) {
	const at = "abcdefghij"
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop")
	outer, inner := folder(t, home, "all"), folder(t, home, "all", "client")
	a.LinkFolder(outer)
	a.LinkFolder(inner)
	mode(t, a, wire.ModeAsk)
	rule := func(what, to string) wire.Change {
		return wire.Change{Folder: outer, Account: "o", What: what, To: to}
	}
	let(t, a, link(outer, "me/shop", wire.Yes), wire.Change{Folder: outer, What: wire.Direct, To: wire.Yes}, rule(wire.Who, wire.Yes), landsBy(outer, wire.Yes))
	a.getRepos(t.Context())
	let(t, a, onward(inner)...)
	a.works.change(at, func(w *work) { w.Folder, w.Account, w.Place = inner, "o", wire.Direct })
	if _, err := a.place(t.Context(), wire.Command{Session: at, Folder: inner, Account: "o", Place: wire.Direct}); err != nil {
		t.Fatal(err)
	}
	// What a person approved for the session is about a kind of command, and not about a push.
	a.works.change(at, func(w *work) { w.Allow = []string{"o run git push", "o run gh pr merge"} })
	ways := []struct{ command, why string }{
		{"git -C shop push origin x", whyPush},
		{"cd shop && git push", whyPush},
		{"git -C shop push https://github.com/me/shop.git HEAD:x", whyPush},
		{"git -C shop push git@github.com:me/shop.git HEAD:x", whyPush},
		{"cd shop && git send-pack origin x", whyPush},
		{"sh -c 'git -C shop push origin x'", whyPush},
		{"sh <<'E'\ncd shop\ngit push origin x\nE", whyPush},
		{"echo 'cd shop && git push origin x' | sh", whyPush},
		{"powershell -Command \"cd shop; git push origin x\"", whyPush},
		{"cd shop && gh pr merge 3", whyMerge},
		{"gh pr merge 3 -R me/shop", whyMerge},
		{"gh pr merge https://github.com/me/shop/pull/3", whyMerge},
		{"gh api -X PUT repos/me/shop/pulls/3/merge", whyMerge},
		{"cd shop && gh pr create --fill", whyHub},
		{"gh issue create -R me/shop -t x -b y", whyHub},
	}
	for _, x := range []struct {
		name string
		rule []wire.Change
		want string
		tool string // why the push tool asks
	}{
		{"nobody set it", nil, wire.Asks, whyFirst},
		{"yes", []wire.Change{rule(wire.Push, wire.Yes)}, wire.Yes, ""},
		{"ask", []wire.Change{rule(wire.Push, wire.Asks)}, wire.Asks, whyRule(outer)},
		{"never", []wire.Change{rule(wire.Push, wire.No)}, wire.No, ""},
	} {
		let(t, a, x.rule...)
		w := a.works.get(at)
		if !a.auto(w) || !a.free(w) {
			t.Fatalf("%s: commands do not go on, so this tests nothing", x.name)
		}
		for _, c := range ways {
			act := agent.Action{What: wire.Run, Command: c.command, Now: begins(a, at)}
			for range 2 { // each time
				if got := a.decide(at, act); got != x.want {
					t.Errorf("%s: %s: %s, want %s (%s)", x.name, c.command, got, x.want, a.why(at, act))
				}
			}
			if why := a.why(at, act); x.rule == nil && why != c.why {
				t.Errorf("%s: %s: it says %q, want %q", x.name, c.command, why, c.why)
			}
			if why, later := a.holds(at, w, act); x.want == wire.Asks && (why == "" || len(later) > 0) {
				t.Errorf("%s: %s: it can be approved for longer: %q", x.name, c.command, later)
			}
		}
		clone := filepath.Join(outer, "shop")
		level := a.mayPushCopy(w, w.Copies[0])
		if level != x.want || a.pushAsks(w, clone, level) != (x.want == wire.Asks) {
			t.Errorf("%s: the push tool: %s, want %s", x.name, level, x.want)
		}
		if x.tool != "" && a.whyPushes(w, clone) != x.tool {
			t.Errorf("%s: the push tool says %q, want %q", x.name, a.whyPushes(w, clone), x.tool)
		}
		free, _, why, err := a.mergesIn(at, inner, "", "me/shop")
		if free != (x.want == wire.Yes) || (err != nil) != (x.want == wire.No) || x.rule == nil && why != whyMerge {
			t.Errorf("%s: the merge tool: %v, %q, %v", x.name, free, why, err)
		}
		if got := runIn(a, at, "cd shop && git fetch && git status && gh pr view 3"); got != wire.Yes {
			t.Errorf("%s: reading: %s", x.name, got)
		}
	}
}
