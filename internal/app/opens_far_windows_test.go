package app

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// TestAWebAddressIsNotOpened: a command that names one, where commands go on and a
// folder has a rule of its own.
func TestAWebAddressIsNotOpened(t *testing.T) {
	a, home := newApp(t)
	dir, ruled := folder(t, home, "work"), folder(t, home, "ruled")
	for _, d := range []string{dir, ruled} {
		if err := a.LinkFolder(d); err != nil {
			t.Fatal(err)
		}
	}
	atWork(a, dir, true)
	ruledWith(a, wire.Rule{Use: wire.Asks, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}, ruled)
	opened := opensNothing(t)
	for command, opens := range map[string]bool{"curl -o x https://files/team/x.txt": false, "git clone ssh://git@files/team/x.git": false, "git clone https://files/team/x.git y": false, "type //files/team/x.txt": true} {
		act := agent.Action{What: wire.Run, Command: command, Power: true}
		if got := a.decide("s", act); got != wire.Yes {
			t.Errorf("%s: %s", command, got)
		}
		a.kindsOf("s", act)
		if list := opened(); len(list) > 0 != opens {
			t.Errorf("%s: opened %q", command, list)
		}
	}
}

// TestAStepFromElsewhereCountsByTheRealPlace: also after a yes, for what is on the
// network and only then opened.
func TestAStepFromElsewhereCountsByTheRealPlace(t *testing.T) {
	s, home := visited(t)
	made(t, home, ".aws", "id")
	yes := wire.Rule{Use: wire.Yes, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}
	never := yes
	never.Use = wire.No
	s.a.keep(func(c *Config) {
		c.Folders = append(c.Folders, wire.Folder{Path: `P:\shop\secret folder`, Direct: true, Who: map[string]wire.Rule{"c": never, "o": never}})
	})
	opened := opensNothing(t)
	follow := follows
	follows = func(path string) (string, error) {
		real, err := follow(path)
		real = strings.Replace(real, "SECRET~1", "secret folder", 1)
		if rest, ok := strings.CutPrefix(real, `P:\shop\keys`); ok {
			real = filepath.Join(home, ".aws") + rest
		}
		return strings.Replace(real, `P:\shop\link`, `P:\other`, 1), err
	}
	step := func(do, path string) error {
		_, err := s.step(t, wire.Far{Do: do, Path: path, Command: "echo hi", Kind: wire.Claude, Account: "Claude"})
		return err
	}
	// The place itself, that a person lets it read.
	s.meanwhile = func() {
		if list := opened(); len(list) > 0 {
			t.Errorf("before the answer: opened %q", list)
		}
	}
	step(wire.FarLook, `P:\shop`)
	if got := s.a.works.get("s").Places; !slices.Equal(got, []string{`P:\shop`}) || len(s.reasons()) != 1 {
		t.Fatalf("it may read %q", got)
	}
	for path, want := range map[string]error{`P:\shop\SECRET~1\x.txt`: errFarNever, `P:\shop\keys\id`: errClosed} {
		if err := step(wire.FarLook, path); err != want {
			t.Errorf("reading %s: %v", path, err)
		}
	}
	if got := s.reasons(); len(got) > 0 {
		t.Errorf("asked: %q", got)
	}
	// Without a place the folder of a command is only opened after the yes.
	s.a.works.change("s", func(w *work) { w.Places = nil })
	opened()
	for path, want := range map[string]string{`P:\shop\SECRET~1`: errFarNever.Error(), `P:\shop\keys`: errClosed.Error(), `P:\shop\link`: `this folder is really P:\other`, `P:\shop`: "there is no folder"} {
		if err := step(wire.FarRun, path); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("a command in %s: %v", path, err)
		}
		opened()
	}
}

// TestARepositoryOnTheNetworkIsNotOpened before a person said yes to linking it.
func TestARepositoryOnTheNetworkIsNotOpened(t *testing.T) {
	a, home := newApp(t)
	dir := folder(t, home, "work")
	if err := a.LinkFolder(dir); err != nil {
		t.Fatal(err)
	}
	atWork(a, dir, false)
	opened := opensNothing(t)
	propose := func(repo string) string {
		in, _ := json.Marshal(map[string]any{"reason": "x", "changes": []any{map[string]string{"what": wire.Link, "to": wire.Yes, "folder": `P:\shop`}, map[string]string{"what": wire.Repo, "to": wire.Yes, "folder": `P:\shop`, "repo": repo}}})
		return a.call("s", "", "propose_setup", in).Text
	}
	if got := propose("me/shop"); !strings.HasPrefix(got, "The user did not approve") {
		t.Error(got)
	}
	if got := propose("no name"); !strings.HasPrefix(got, "give a repository") {
		t.Error(got)
	}
	if list := opened(); len(list) > 0 {
		t.Errorf("opened %q", list)
	}
}

// TestWhatWindowsDoesNotKnowIsElsewhere, but a disk of this computer is not.
func TestWhatWindowsDoesNotKnowIsElsewhere(t *testing.T) {
	madeUpNetwork(t, nil, nil)
	device := deviceOf
	deviceOf = func(name string) string {
		if to, ok := map[string]string{"HarddiskVolume9": `\Device\HarddiskVolume9`, "Volume{9}": `\Device\HarddiskVolume9`, "MadeUp": `\Device\MadeUp`, "HarddiskVolume8": `\??\MadeUp`}[name]; ok {
			return to
		}
		return device(name)
	}
	for path, want := range map[string]bool{
		`\\?\HarddiskVolume9\x.txt`: false, `\\?\Volume{9}\x.txt`: false, `\\.\Global\HarddiskVolume9\x.txt`: false,
		`\\?\MadeUp\x.txt`: true, `\\.\Global\MadeUp\x.txt`: true, `\\.\HarddiskVolume8\x.txt`: true, `\\?\NotThere\x.txt`: true, `\\?\Volume{8}\x.txt`: true,
		`\\.\C:\..\MadeUp\x.txt`: true, `\\?\HarddiskVolume9\..\MadeUp\x.txt`: true, `\\.\UNC\localhost\..\files\team\x.txt`: true, `\\.\C:\a\..\x.txt`: false,
		`\\?\GLOBALROOT\Device\MadeUp\x.txt`: true, `\\.\Global\GLOBALROOT\Device\MadeUp\x.txt`: true, `\\.\globalroot\Device\HarddiskVolume3\..\MadeUp\x.txt`: true, `\\files`: true,
		`\\?\GLOBALROOT\Device\HarddiskVolume3\x.txt`: false, `\\?\GLOBALROOT\GLOBAL??\C:\x.txt`: false, `C:\x.txt`: false,
	} {
		if _, got := elsewhere(path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}
