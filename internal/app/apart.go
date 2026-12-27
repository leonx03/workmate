package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leonx03/workmate/internal/wire"
)

// ---- Sessions without a linked folder ----
//
// Such a session works directly on this computer, in a new folder of its own. A
// person switches that on in the window of this computer, for the accounts they
// choose. There is no other way: it is no wire.Change, so no proposal, phone or
// server can carry it, and an older setup that is put back only takes away.

// apartDir is the folder in the home folder in which each of them gets its own.
const apartDir = "workmate-sessions"

// apartIn is where that is, by its real path, or nothing if there is no home folder.
func apartIn() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if home, err = filepath.EvalSymlinks(home); err != nil || !filepath.IsAbs(home) {
		return ""
	}
	return filepath.Join(home, apartDir)
}

// apart gives the accounts that may work without a linked folder now: those that a
// person chose and that are still here. Where a folder without rules of its own only
// allows the sandbox, that is nobody.
func (c Config) apart() []string {
	out := []string{}
	if known(c.Mode) != wire.ModeAuto && !opens(c.Mode, c.Direct) {
		return out
	}
	for _, x := range c.Accounts {
		if slices.Contains(c.Apart, x.ID) {
			out = append(out, x.ID)
		}
	}
	return out
}

// SetApart chooses the accounts that may work without a linked folder, as a person in
// the window of this computer. Without any it is off, and that always works.
func (a *App) SetApart(accounts []string) error {
	a.setup.Lock()
	defer a.setup.Unlock()
	cfg := a.Config()
	next := setup{cfg.Mode, cfg.Chosen, cfg.Direct, cfg.Far, nil, cfg.Folders}
	if len(accounts) > 0 {
		for _, x := range cfg.Accounts {
			if slices.Contains(accounts, x.ID) {
				next.Apart = append(next.Apart, x.ID)
			}
		}
		cfg.Apart = next.Apart
		if len(next.Apart) > 0 && len(cfg.apart()) == 0 {
			return errors.New("on this computer agents only work in the sandbox, so a session always starts in a folder; that is the first choice in Settings")
		}
	}
	return a.put(cfg.Name, "", next, []string{a.saysApart(a.Config().Apart, next.Apart)})
}

// saysApart tells in the history what changed.
func (a *App) saysApart(was, is []string) string {
	say := func(ids []string) string {
		names := []string{}
		for _, id := range ids {
			names = append(names, a.accountName(id))
		}
		if len(names) == 0 {
			return "off"
		}
		return strings.Join(names, ", ")
	}
	return "sessions without a folder: " + say(was) + " → " + say(is)
}

// both gives what is in two lists.
func both(x, y []string) (out []string) {
	for _, s := range x {
		if slices.Contains(y, s) {
			out = append(out, s)
		}
	}
	return out
}
