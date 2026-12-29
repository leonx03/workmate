package app

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
)

// keepers has the keepers that were started and may still run. One can go on after an app that
// is gone: while it has the only copy of a new key it does not end by itself. So they stand in
// a file of their own, and not with a vault, that a person can remove and add again. As long
// as one runs no other is started, for whatever vault or key.
//
// If that file is there and cannot be read, the programs that run now say it: each that was
// started from the folder of the keeper counts as one that may have the only copy.
type keepers struct {
	mu     sync.Mutex
	path   string
	all    []keeperRun
	unread bool                   // nobody knows yet what runs, so nothing begins
	look   func() ([]proc, error) // the keepers that run now, whoever started them
}

type keeperRun struct {
	ID     string `json:"id"`
	Proc   proc   `json:"proc"`
	Vault  string `json:"vault"`            // its name
	Change string `json:"change,omitempty"` // the key change that it is for; without one it only tries the vault
	Hand   bool   `json:"hand,omitempty"`   // a person made the new key, so Workmate cannot revoke it
	At     int64  `json:"at"`               // Unix milliseconds
}

const (
	keepersFile = "keepers.json"
	someChange  = "?" // as a Change: nobody knows which, because the file could not be read
)

// keeperLoses is what a person hears before they end a keeper. How the old key is, nobody saw
// then: these only say what Workmate does with it.
const (
	keeperLoses = "This program may have the only copy of a new key. If you end it, that key is lost for good. Workmate then revokes it at the service as soon as it can, and does nothing with the old key."
	someLoses   = "Workmate could not read what this program is for. It may have the only copy of a new key. If you end it, that key is lost for good, and it can stay at the service. Workmate does nothing with the old key."
	rolledLoses = "The service gave the old key another value instead of making a second key, and this program may have the only copy of it. If you end it, that value is lost for good. The value from before may not work any more, so what uses the old key can stop working."
	readyLoses  = "The new key is in the vault, and it stays there, so no key is lost if you end this program. If it was revoking the old key, that can have happened already."
	trialLoses  = "This program only tries the vault, so no key is lost. A made-up value can stay in the vault until you try it again."
)

func (r keeperRun) loses() string {
	switch {
	case r.Change == "":
		return trialLoses
	case r.Change == someChange:
		return someLoses
	case r.Hand:
		return handLoses
	}
	return keeperLoses
}

// isFor says whether it may be the keeper of this key change.
func (r keeperRun) isFor(change string) bool { return r.Change == change || r.Change == someChange }

func (k *keepers) open(path string, look func() ([]proc, error)) {
	k.path, k.look = path, look
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil || json.Unmarshal(b, &k.all) != nil {
		k.all, k.unread = nil, true
	}
}

// findLocked looks for the keepers that the file could not name.
func (k *keepers) findLocked() {
	there, err := k.look()
	if err != nil {
		return // the next look tries it again
	}
	k.unread = false
	for _, p := range there {
		k.all = append(k.all, keeperRun{ID: store.NewID(), Proc: p, Change: someChange, At: time.Now().UnixMilli()})
	}
	k.saveLocked(k.all) // if not, the next start looks again
}

func (k *keepers) saveLocked(all []keeperRun) error {
	b, err := json.Marshal(all)
	if err == nil {
		err = store.WriteFile(k.path, b)
	}
	if err == nil {
		k.all = all
	}
	return err
}

// add writes down one that was just started. It gets no task before that.
func (k *keepers) add(r keeperRun) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.saveLocked(append(slices.Clone(k.all), r))
}

// running gives those that are there now, and forgets the others. As long as nobody can say
// which those are, it gives one that is not known and cannot be ended.
func (k *keepers) running() []keeperRun {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.unread {
		if k.findLocked(); k.unread {
			return []keeperRun{{ID: someChange, Change: someChange}}
		}
	}
	still := slices.DeleteFunc(slices.Clone(k.all), func(r keeperRun) bool { return !r.Proc.alive() })
	if len(still) < len(k.all) {
		k.saveLocked(still) // else the next look does it
	}
	return still
}

var (
	errKeeperRuns = errors.New("the program that uses the vault is still busy with the last time; wait until it is done")
	errKeeperHas  = errors.New("the program that changes a key is still busy, and may have the only copy of a new key; wait until it is done, or end it at that key change")
	errKeeperGone = errors.New("this program is not there any more")
	errKeeperEnds = errors.New("this program did not end; try it again")
)

// free says why no keeper may be started now.
func (k *keepers) free() error {
	for _, r := range k.running() {
		if r.Change != "" {
			return errKeeperHas
		}
		return errKeeperRuns
	}
	return nil
}

// EndKeeper ends one after the yes of a person, who saw what is lost with it. It goes by its
// number and by the time at which it began, so it is never another program.
func (a *App) EndKeeper(id string) error {
	all := a.vaults.keepers.running()
	i := slices.IndexFunc(all, func(r keeperRun) bool { return r.ID == id })
	if i < 0 {
		return errKeeperGone
	}
	if all[i].ID == someChange {
		return errKeeperEnds
	}
	all[i].Proc.end()
	for late := time.Now().Add(5 * time.Second); all[i].Proc.alive(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(late) {
			return errKeeperEnds
		}
	}
	a.vaults.keepers.running()
	a.journal.write("a person ended the program that uses the vault")
	return nil
}

// keepersThere gives the keepers that run on this computer now, by the folder of their program.
func (a *App) keepersThere() ([]proc, error) {
	return programsIn(filepath.Join(a.opt.Dir, keeperDir))
}
