package app

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/leonx03/workmate/internal/kinds"
	"github.com/leonx03/workmate/internal/wire"
)

// inPlace changes the rights in the maps that it gets.
func inPlace(c *Config) {
	for i := range c.Folders {
		f := &c.Folders[i]
		f.Direct = !f.Direct
		f.Who["o"] = wire.Rule{Use: wire.Yes, Write: wire.Yes, Run: wire.Yes, Net: wire.Yes, Push: wire.Yes}
		f.Always["o"] = []string{kinds.Any, kinds.Auto}
	}
}

// TestWhoReadsTheRightsKeepsWhatItRead: the rights that somebody reads do not change
// under them, whoever changes the rights and however.
func TestWhoReadsTheRightsKeepsWhatItRead(t *testing.T) {
	for name, change := range map[string]func(a *App) error{
		"in the maps themselves": func(a *App) error { return a.keep(inPlace) },
		"without a folder":       func(a *App) error { return a.SetApart([]string{"c"}) },
	} {
		t.Run(name, func(t *testing.T) {
			a, home := newApp(t)
			if err := a.LinkFolder(folder(t, home, "work")); err != nil {
				t.Fatal(err)
			}
			// Auto mode is on again, and the next change takes away who switched it off.
			if err := a.keep(func(c *Config) {
				c.Folders[0].Always = map[string][]string{"c": {kinds.Any, kinds.Auto}}
				c.Folders[0].Off = map[string]wire.Off{"c": {By: "phone", At: 1}}
			}); err != nil {
				t.Fatal(err)
			}
			read := a.Config().Folders
			was, _ := json.Marshal(read)
			if err := change(a); err != nil {
				t.Fatal(err)
			}
			if is, _ := json.Marshal(read); string(is) != string(was) {
				t.Errorf("what was read changed:\n%s\n%s", was, is)
			}
			if now, _ := json.Marshal(a.Config().Folders); string(now) == string(was) {
				t.Error("the change did not count")
			}
		})
	}
}

// TestTheFoldersAreToldWhileTheRightsChange: without a copy this can end the program,
// and the race detector sees it.
func TestTheFoldersAreToldWhileTheRightsChange(t *testing.T) {
	a, home := newApp(t)
	if err := a.LinkFolder(folder(t, home, "work")); err != nil {
		t.Fatal(err)
	}
	stop, told := make(chan struct{}), sync.WaitGroup{}
	for range 2 {
		told.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					a.tellFolders(t.Context())
				}
			}
		})
	}
	for i := range 50 {
		if err := a.keep(inPlace); err != nil {
			t.Error(err)
		}
		if err := a.SetApart([][]string{{"c"}, nil}[i%2]); err != nil {
			t.Error(err)
		}
	}
	close(stop)
	told.Wait()
}
