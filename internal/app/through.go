package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/packed"
	"github.com/leonx03/workmate/internal/store"
)

// Agents that work directly on this computer can start in a program of their own, the
// holder, so that they can go on later while the app is replaced: see "A program that holds
// agents" in the plan. The app carries it, writes it down and looks at it before each start.
// Only a person in the window of this computer switches that on.

const (
	holderDir  = "holder" // in the settings folder
	holderName = "workmate-holder-"
	busyTime   = 3 * time.Second // that a file can be held by a virus scanner, or by a holder that just ends
)

type through struct {
	has bool        // this build carries the holder
	on  atomic.Bool // agents that start now go in there

	turn sync.Mutex // held while a person switches it
	disk sync.Mutex // held while the files change

	mu      sync.Mutex
	problem string // why they start the usual way all the same
}

func (a *App) openThrough() {
	x := &a.through
	x.has = agent.CanHold && a.opt.Holder != nil && len(a.opt.Holder()) > 0
	x.on.Store(a.cfg.Through && x.has)
	h := &a.opt.Agent.Holder
	h.On, h.File, h.Says, h.Gone = x.on.Load, a.holderFile, a.holderSays, a.tidyHolder
}

// throughState is what the window shows, or nothing where agents cannot be held at all.
func (a *App) throughState() any {
	if !agent.CanHold {
		return nil
	}
	x := &a.through
	x.mu.Lock()
	defer x.mu.Unlock()
	return map[string]any{"has": x.has, "on": a.Config().Through, "problem": x.problem}
}

// SetThrough switches it, for agents that start after this.
func (a *App) SetThrough(on bool) error {
	x := &a.through
	x.turn.Lock()
	defer x.turn.Unlock()
	if on && !x.has {
		return errors.New("this build of Workmate has no program that holds agents")
	}
	if err := a.keep(func(c *Config) { c.Through = on }); err != nil {
		return err
	}
	x.on.Store(on)
	a.holderSays("")
	if on {
		a.opt.Agent.TryHolder()
		return nil
	}
	go func() {
		a.opt.Agent.LeaveHolder()
		a.tidyHolder()
	}()
	return nil
}

func (a *App) holderSays(problem string) {
	x := &a.through
	if problem != "" && !x.on.Load() {
		return // of a start from before it was switched off
	}
	x.mu.Lock()
	news := x.problem != problem
	x.problem = problem
	x.mu.Unlock()
	if news && problem != "" {
		a.journal.write("agents start the usual way: " + problem)
	}
}

// holderFile gives the file of the holder, for one start. It is the one that this app
// carries, whole, and nobody can change it until letGo is called. The path is that of the file
// that was looked at.
func (a *App) holderFile() (path string, letGo func(), err error) {
	x := &a.through
	x.disk.Lock()
	defer x.disk.Unlock()
	program, name, err := a.carries()
	if err != nil {
		return "", nil, err
	}
	at := filepath.Join(a.opt.Dir, holderDir, name)
	want := sha256.Sum256(program)
	if path, letGo, err = pinned(at, want); err == nil {
		return path, letGo, nil
	}
	// It is not there, or it is not that. Then it is never started, but replaced.
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		return "", nil, err
	}
	for end := time.Now().Add(busyTime); ; time.Sleep(100 * time.Millisecond) {
		if err = store.WriteFile(at, program); err == nil {
			path, letGo, err = pinned(at, want)
		}
		if err == nil {
			return path, letGo, nil
		}
		if time.Now().After(end) {
			return "", nil, err
		}
	}
}

// carries unpacks the holder of this app. Its name has its hash, so that each version is a
// file of its own, and one that still runs is not in the way.
func (a *App) carries() (program []byte, name string, err error) {
	if program, err = packed.Open(a.opt.Holder()); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(program)
	return program, holderName + hex.EncodeToString(sum[:8]) + ".exe", nil
}

// tidyHolder removes the files of holders that nobody uses: those of other versions, and
// this one too if it is switched off. Windows keeps one that still runs.
func (a *App) tidyHolder() {
	for end := time.Now().Add(busyTime); !a.tidiedHolder() && time.Now().Before(end); {
		time.Sleep(200 * time.Millisecond)
	}
}

func (a *App) tidiedHolder() bool {
	x := &a.through
	x.disk.Lock()
	defer x.disk.Unlock()
	dir := filepath.Join(a.opt.Dir, holderDir)
	list, err := os.ReadDir(dir)
	if err != nil {
		return true // nobody ever switched it on
	}
	keep := ""
	if x.on.Load() {
		if _, keep, err = a.carries(); err != nil {
			return true
		}
	}
	all := true
	for _, f := range list {
		own := strings.HasPrefix(f.Name(), holderName) || strings.HasPrefix(f.Name(), ".new-") // one that was not whole yet
		if own && f.Name() != keep && os.Remove(filepath.Join(dir, f.Name())) != nil {
			all = false
		}
	}
	os.Remove(dir) // only if nothing is in it
	return all
}
