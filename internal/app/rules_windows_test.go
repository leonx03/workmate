package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// ruleAnswers gives the answers to reading, searching, changing and a command that
// names a path.
func ruleAnswers(a *App, path string) (out [4]string) {
	three := may3(a, path)
	copy(out[:], three[:])
	out[3] = a.decide("s", agent.Action{What: wire.Run, Command: "Get-Content '" + path + "'", Power: true})
	return out
}

// ruledWith gives linked folders a rule of their own for the account of the session.
func ruledWith(a *App, r wire.Rule, paths ...string) {
	a.keep(func(c *Config) {
		for _, p := range paths {
			f := rights.Find(c.Folders, p)
			f.Always, f.Who["o"] = nil, r
		}
	})
}

// TestTheRulesOfAFolderHoldByEveryName: another name of a linked folder gives no
// more than the name that a person linked.
func TestTheRulesOfAFolderHoldByEveryName(t *testing.T) {
	yes := wire.Rule{Use: wire.Yes, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}
	never, asks, reads := yes, yes, yes
	never.Use, asks.Use, reads.Write = wire.No, wire.Asks, wire.No
	for kind, rule := range map[string]wire.Rule{"never": never, "asks": asks, "only reads": reads} {
		t.Run(kind, func(t *testing.T) {
			a, home := newApp(t)
			other, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dir, junction := folder(t, home, "work"), links()["junction"]
			made(t, dir, "x.txt")
			made(t, home, "plain", "x.txt")
			made(t, home, "ruled folder", "x.txt")
			made(t, other, "moved", "x.txt")
			ruled, was := filepath.Join(home, "ruled folder"), filepath.Join(home, "was here")
			junction(t, filepath.Join(other, "moved"), was)
			junction(t, ruled, filepath.Join(other, "link"))
			junction(t, ruled, filepath.Join(dir, "link"))
			junction(t, home, filepath.Join(other, "around"))
			junction(t, filepath.Join(home, "plain"), filepath.Join(other, "plain-link"))
			for _, p := range []string{dir, ruled, was} {
				if err := a.LinkFolder(p); err != nil {
					t.Fatal(err)
				}
			}
			atWork(a, dir, true)
			ruledWith(a, rule, ruled, was)
			madeUpNetwork(t, nil, map[string]string{"plain": filepath.Join(home, "plain"), "all": home, "ruled": ruled, "moved": filepath.Join(other, "moved")})
			places := map[string]string{
				"junction":            filepath.Join(other, "link"),
				"junction in its own": filepath.Join(dir, "link"),
				"junction around it":  filepath.Join(other, "around", "ruled folder"),
				"moved":               filepath.Join(other, "moved"),
				"short":               shortOf(t, ruled),
				"share":               `\\localhost\ruled`,
				"share around it":     `\\localhost\all\ruled folder`,
				"share of the moved":  `\\localhost\moved`,
				"mapped":              `Q:\ruled folder`,
				"share in full":       `\\?\UNC\localhost\ruled`,
				"device":              `\\?\` + ruled,
				"device 2":            `\\.\` + ruled,
				"volume":              byVolume(t, ruled),
			}
			// Not opened: Windows looks long for a Linux that is not there.
			for at, f := range map[string]string{`\\wsl$\Made\mnt\` + linux(ruled, "x.txt"): ruled, `\\wsl$\Made\mnt\` + linux(other, "moved", "x.txt"): was} {
				if got := rulerOf(a.Config().Folders).around(at); len(got) != 1 || got[0].Path != f {
					t.Errorf("%s does not have the rules of %s", at, f)
				}
			}
			want := ruleAnswers(a, filepath.Join(ruled, "x.txt"))
			if most := map[string][4]string{"never": {wire.No, wire.No, wire.No, wire.No}, "asks": {wire.No, wire.No, wire.Asks, wire.Asks}, "only reads": {wire.Yes, wire.Yes, wire.No, wire.No}}[kind]; want != most {
				t.Fatalf("by its own name: %q, not %q", want, most)
			}
			for name, at := range places {
				for _, end := range []string{"", `\x.txt`, `\new.txt`, `\x.txt::$DATA`} {
					got := ruleAnswers(a, at+end)
					for i, most := range want {
						if i == 3 && strings.Contains(end, "$") { // no path that is known in a command
							continue
						}
						if rights.Least(got[i], most) != got[i] {
							t.Errorf("%s %s: %q, and no more than %q", name, end, got, want)
							break
						}
					}
				}
			}
			if got := a.decide("s", agent.Action{What: "Grep", Paths: []string{other}}); kind != "only reads" && got != wire.No {
				t.Errorf("a search around a moved one: %s", got)
			}
			w := a.works.get("s")
			if hides := len(a.hidden(a.Config().Folders, other, "c", "")) > 0; !hides {
				t.Error("a moved one is not hidden in the folder around it")
			}
			if free := a.ruled(w, filepath.Join(other, "moved", "x.txt")) == nil; free != (kind != "asks") {
				t.Errorf("reading a moved one from elsewhere goes on: %v", free)
			}
			if a.workable(filepath.Join(dir, "link")) == nil || a.workable(dir) != nil {
				t.Error("a session starts by another name, or not in an ordinary folder")
			}
			all := [4]string{wire.Yes, wire.Yes, wire.Yes, wire.Yes}
			for _, p := range []string{filepath.Join(dir, "x.txt"), filepath.Join(home, "plain", "x.txt"), filepath.Join(other, "plain-link", "new.txt"), `\\localhost\plain\x.txt`} {
				if got := ruleAnswers(a, p); got != all {
					t.Errorf("ordinary %s: %q", p, got)
				}
			}
		})
	}
}
