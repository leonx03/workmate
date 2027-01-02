package app

import (
	"path/filepath"
	"testing"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// TestEachWayToGitHubGoesByTheSameRules asks about the push tool, commands and the gate of the
// sandbox, for a session in a folder whose repository is linked to the one around it.
func TestEachWayToGitHubGoesByTheSameRules(t *testing.T) {
	const at = "abcdefghij"
	a, home := newApp(t)
	withGitHub(t, a, home, "me/shop", "me/site")
	outer, inner, far := folder(t, home, "all"), folder(t, home, "all", "client"), folder(t, home, "far")
	for _, dir := range []string{outer, inner, far} {
		a.LinkFolder(dir)
	}
	rule := func(dir, account, what, to string) wire.Change {
		return wire.Change{Folder: dir, Account: account, What: what, To: to}
	}
	let(t, a, link(outer, "me/shop", wire.Yes), link(outer, "me/site", wire.Yes))
	for _, dir := range []string{outer, far} {
		let(t, a, rule(dir, "", wire.Direct, wire.Yes), rule(dir, "o", wire.Who, wire.Yes))
	}
	a.getRepos(t.Context())
	clone := filepath.Join(outer, "shop")
	a.LinkFolder(clone) // it follows the folder around it until a rule says otherwise
	a.works.change(at, func(w *work) { w.Folder, w.Account, w.Place = inner, "o", wire.Direct })
	top, err := a.place(t.Context(), wire.Command{Session: at, Folder: inner, Account: "o", Place: wire.Direct})
	if err != nil {
		t.Fatal(err)
	}
	a.works.change("far", func(w *work) { w.Folder, w.Account, w.Place = far, "o", wire.Direct })
	a.works.change("own", func(w *work) { w.Folder, w.Account, w.Place = clone, "o", wire.Direct })
	copy := filepath.ToSlash(filepath.Join(top, "shop"))

	for _, x := range []struct {
		name, mode string
		rules      []wire.Change
		want       string
		own        bool // it is about the folder of the session, so about both repositories
	}{
		{"nobody set anything", wire.ModeAuto, nil, wire.Yes, false},
		{"ask first, and nobody set it", wire.ModeAsk, nil, wire.Asks, true},
		{"ask first, and the linked folder has a yes", wire.ModeAsk, []wire.Change{rule(outer, "o", wire.Push, wire.Yes)}, wire.Yes, false},
		{"ask first, and the linked folder asks", wire.ModeAsk, []wire.Change{rule(outer, "o", wire.Push, wire.Asks)}, wire.Asks, true},
		{"ask first, and the linked folder is on never", wire.ModeAsk, []wire.Change{rule(outer, "o", wire.Push, wire.No)}, wire.No, true},
		{"ask first, nobody set it where it is linked, and the clone has a yes of its own", wire.ModeAsk, onward(clone), wire.Asks, true},
		{"linked folder asks", wire.ModeAuto, []wire.Change{rule(outer, "o", wire.Push, wire.Asks)}, wire.Asks, true},
		{"linked folder asks for changing files", wire.ModeAuto, []wire.Change{rule(outer, "o", wire.Write, wire.Asks)}, wire.Asks, true},
		{"linked folder is on never", wire.ModeAuto, []wire.Change{rule(outer, "o", wire.Push, wire.No)}, wire.No, true},
		{"another account asks there", wire.ModeAuto, []wire.Change{rule(outer, "c", wire.Push, wire.Asks)}, wire.Yes, false},
		{"clone asks", wire.ModeAuto, []wire.Change{rule(clone, "o", wire.Push, wire.Asks)}, wire.Asks, false},
		{"clone is on never", wire.ModeAuto, []wire.Change{rule(clone, "o", wire.Push, wire.No)}, wire.No, false},
		{"linked folder is on never, and the clone has a yes of its own", wire.ModeAuto, append([]wire.Change{rule(outer, "o", wire.Push, wire.No)}, onward(clone)...), wire.No, true},
		{"linked folder asks, and the clone has a yes of its own", wire.ModeAuto, append([]wire.Change{rule(outer, "o", wire.Push, wire.Asks)}, onward(clone)...), wire.Asks, true},
		{"own folder is on never", wire.ModeAuto, []wire.Change{rule(inner, "o", wire.Push, wire.No)}, wire.No, true},
	} {
		// Each begins without what the one before it set.
		a.mu.Lock()
		for i := range a.cfg.Folders {
			a.cfg.Folders[i].Set = nil
		}
		a.mu.Unlock()
		mode(t, a, x.mode)
		for _, dir := range []string{outer, inner, clone, far} { // what the choice says already is no rule
			let(t, a, rule(dir, "", wire.Direct, wire.Yes), rule(dir, "o", wire.Who, wire.Yes))
		}
		var inside, rest []wire.Change
		for _, c := range x.rules {
			if c.Folder == outer {
				let(t, a, c)
			} else if c.Folder == inner {
				inside = append(inside, c)
			} else {
				rest = append(rest, c)
			}
		}
		let(t, a, onward(inner)...)
		let(t, a, onward(far)...)
		let(t, a, append(rest, inside...)...)
		w := a.works.get(at)
		if !a.auto(w) || !a.free(w) {
			t.Fatalf("%s: commands do not go on, so this tests nothing", x.name)
		}
		i := 0
		for w.Copies[i].Repo != "me/shop" {
			i++
		}
		level := a.mayPushCopy(w, w.Copies[i])
		tool := level
		if level != wire.No {
			if tool = wire.Yes; a.pushAsks(w, clone, level) {
				tool = wire.Asks
			}
		}
		if tool != x.want {
			t.Errorf("%s: the tool: %s, want %s", x.name, tool, x.want)
		}
		for _, c := range []string{"git -C shop push origin x", "cd shop && git push origin x", "cd shop && gh issue create -t x -b y", "cd shop && gh pr edit 3 --add-label x",
			"gh pr create -R me/shop --fill", "gh api repos/me/shop/issues -f title=x", "cd shop && gh api -X PATCH repos/{owner}/{repo}/issues/3 -f state=closed"} {
			if got := runIn(a, at, c); got != x.want {
				t.Errorf("%s: %s: %s, want %s", x.name, c, got, x.want)
			}
		}
		for _, c := range []string{"cd shop && gh issue list", "gh pr view 3 -R me/shop", "cd shop && gh run watch 3", "gh api repos/me/shop/issues", "cd shop && git fetch origin", "cd shop && git pull", "cd shop && git commit -m x"} {
			if got := runIn(a, at, c); got != wire.Yes {
				t.Errorf("%s: %s: %s", x.name, c, got)
			}
		}
		other := wire.Yes
		if x.own {
			other = x.want
		}
		for _, c := range []string{"git -C site push origin x", "gh issue create -R me/site -t x -b y"} {
			if got := runIn(a, at, c); got != other {
				t.Errorf("%s: %s: %s, want %s", x.name, c, got, other)
			}
		}
		// The gate of the sandbox, for a kind that auto mode covers, and one that was approved.
		box := w
		box.Place = wire.Sandbox
		goes := func() bool {
			return a.goesAtGitHub(box, clone, func() string { return a.mayPushCopy(box, box.Copies[i]) }, false, false, []string{kinds.Issues + "me/shop"})
		}
		if level != wire.No {
			if got := goes(); got != (x.want == wire.Yes) {
				t.Errorf("%s: an issue from the sandbox goes on: %v", x.name, got)
			}
			if box.Allow = []string{"o " + kinds.Issues + "me/shop"}; !goes() {
				t.Errorf("%s: a yes for issues does not count", x.name)
			}
		}
		// A session elsewhere that goes into that copy, where its rules say so.
		if inside == nil && level != wire.Yes {
			if got := runIn(a, "far", "git -C "+copy+" push origin x"); got != x.want {
				t.Errorf("%s: from another folder: %s, want %s", x.name, got, x.want)
			}
			for _, session := range []string{at, "far"} { // the clone itself
				if x.want == wire.Yes {
					break // there a folder that asks for commands does so by itself
				}
				for _, c := range []string{"git -C " + filepath.ToSlash(clone) + " push origin x", "cd " + filepath.ToSlash(clone) + " && gh issue create -t x -b y", "cd " + copy + " && gh issue create -t x -b y"} {
					if got := runIn(a, session, c); got != x.want {
						t.Errorf("%s: %s: %s: %s, want %s", x.name, session, c, got, x.want)
					}
				}
			}
		}
		// A session in the clone goes by that folder alone, with the tool and with a command.
		own := a.works.get("own")
		level = a.mayPush(own)
		if len(x.rules) > 1 && (!a.free(own) || level != wire.Yes || a.pushAsks(own, clone, level)) {
			t.Errorf("%s: the tool in the clone: %s", x.name, level)
		}
		if a.free(own) {
			for _, c := range []string{"git push origin x", "gh issue create -t x -b y", "gh pr create --fill"} {
				if got := runIn(a, "own", c); got != level {
					t.Errorf("%s: in the clone: %s: %s, and the tool %s", x.name, c, got, level)
				}
			}
		}
		why := a.neverFar(w, "another", "gh issue create -t x -b y")
		if (why == whyHubNo) != (inside != nil) || a.neverFar(w, "another", "gh issue list") != "" {
			t.Errorf("%s: on another computer: %q", x.name, why)
		}
	}
}
