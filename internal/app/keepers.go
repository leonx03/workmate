package app

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
)

// keepers has the keepers that were started and may still run. One can go on after an app that
// is gone: while it has the only copy of a new key it does not end by itself. So they stand in
// a file of their own, and not with a vault, that a person can remove and add again. As long
// as one runs no other is started, for whatever vault or key.
type keepers struct {
	mu   sync.Mutex
	path string
	all  []keeperRun
}

type keeperRun struct {
	ID     string `json:"id"`
	Proc   proc   `json:"proc"`
	Vault  string `json:"vault"`            // its name
	Change string `json:"change,omitempty"` // the key change that it is for; without one it only tries the vault
	At     int64  `json:"at"`               // Unix milliseconds
}

const keepersFile = "keepers.json"

// keeperLoses is what a person hears before they end a keeper.
const (
	keeperLoses = "This program may have the only copy of a new key. If you end it, that key is lost for good. Workmate then revokes it at the service as soon as it can, and the old key still works."
	trialLoses  = "This program only tries the vault, so no key is lost. A made-up value can stay in the vault until you try it again."
)

func (r keeperRun) loses() string {
	if r.Change == "" {
		return trialLoses
	}
	return keeperLoses
}

func (k *keepers) open(path string) {
	k.path = path
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &k.all)
	}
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

// running gives those that are there now, and forgets the others.
func (k *keepers) running() []keeperRun {
	k.mu.Lock()
	defer k.mu.Unlock()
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
