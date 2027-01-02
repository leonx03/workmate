package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	drivesAnew = time.Hour // after this it is looked up again which drives there are
	driveNews  = 1 << 30   // a smaller change of a low drive is no news
)

// drives are the disks that Workmate depends on here, and how full they are.
type drives struct {
	telling sync.Mutex // held while the app looks and the server hears of it; for all but now
	places  []place
	withWSL bool
	made    time.Time
	all     []drive
	levels  map[string]string // by the ID of a drive
	told    []wire.Drive      // what the server knows

	mu     sync.Mutex
	now    []wire.Drive
	looked bool // or nobody knows yet how full they are

	// For tests; nil is the system.
	of   func(path string) (store.Drive, error)
	look func(store.Drive) (store.Disk, error)
	wsl  func() []string
}

type drive struct {
	store.Drive
	on []wire.OnDrive
}

// place is something that has to be on a drive.
type place struct {
	path string
	on   wire.OnDrive
}

// Drives tells how full the drives are that Workmate depends on here, by name.
func (a *App) Drives() []wire.Drive {
	a.drives.mu.Lock()
	defer a.drives.mu.Unlock()
	return a.drives.now
}

// drivePlaces lists what Workmate needs here. A disk of WSL is not in it: see findDrives.
func (a *App) drivePlaces(cfg Config) []place {
	out := []place{{a.opt.Dir, wire.OnDrive{What: wire.OnSettings}}, {os.TempDir(), wire.OnDrive{What: wire.OnTemp}}}
	if in := apartIn(); in != "" {
		if notThere(in) { // it comes with the first such session
			in = filepath.Dir(in)
		}
		out = append(out, place{in, wire.OnDrive{What: wire.OnApart}})
	}
	folders := []string{}
	for _, f := range a.moves.told(cfg.Folders) {
		folders = append(folders, f.Path)
	}
	slices.SortFunc(folders, func(a, b string) int { // the outer one first
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	for _, path := range folders {
		out = append(out, place{path, wire.OnDrive{What: wire.OnFolder, Folder: path}})
	}
	return out
}

// findDrives finds the drives with those places, each once. What is on the network or can be
// taken out is passed over, and so is what is not there.
func (d *drives) findDrives(places []place, withWSL bool) []drive {
	of, wsl := d.of, d.wsl
	if of == nil {
		of = store.DriveOf
	}
	if wsl == nil {
		wsl = wslDisks
	}
	if withWSL {
		places = slices.Clone(places)
		for _, file := range wsl() {
			places = append(places, place{file, wire.OnDrive{What: wire.OnWSL}})
		}
	}
	var out []drive
	for _, p := range places {
		at, err := of(p.path)
		if err != nil {
			continue
		}
		i := slices.IndexFunc(out, func(x drive) bool { return x.ID == at.ID })
		if i < 0 {
			i, out = len(out), append(out, drive{Drive: at})
		}
		x := &out[i]
		if len(at.Name) < len(x.Name) { // one that is mounted more than once
			x.Drive = at
		}
		if !slices.ContainsFunc(x.on, func(on wire.OnDrive) bool {
			return on.What == p.on.What && (on.Folder == "" || within(on.Folder, p.on.Folder))
		}) {
			x.on = append(x.on, p.on)
		}
	}
	slices.SortFunc(out, func(a, b drive) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// lookDrives looks how full each drive is. One that is gone or does not answer is left out.
func (a *App) lookDrives() []wire.Drive {
	d, cfg := &a.drives, a.Config()
	places := a.drivePlaces(cfg)
	// An app that works alone never looks for WSL.
	withWSL := cfg.Home == HomeServer
	if !slices.Equal(places, d.places) || withWSL != d.withWSL || time.Since(d.made) >= drivesAnew {
		d.places, d.withWSL, d.made, d.all = places, withWSL, time.Now(), d.findDrives(places, withWSL)
	}
	look := d.look
	if look == nil {
		look = store.Drive.Look
	}
	if d.levels == nil {
		d.levels = map[string]string{}
	}
	var now []wire.Drive
	for _, x := range d.all {
		room, err := look(x.Drive)
		if err != nil {
			continue
		}
		d.levels[x.ID] = store.Level(room, d.levels[x.ID])
		now = append(now, wire.Drive{Name: x.Name, Free: room.Free, Total: room.Total, Level: d.levels[x.ID], On: x.on})
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.now, d.looked = now, true
	return now
}

// waitForDrive lets a new session that another session started wait while a drive here is almost
// full: it starts while nobody looks. It comes before the line for memory, so it holds up nobody
// there, and no vault, key change or model of a private thread: see onTheWay. waited reports that
// time went by. It fails if a person or the end of the app stops it, or if its model went off.
func (a *App) waitForDrive(ctx context.Context, c wire.Command, account agent.Account) (waited bool, err error) {
	if !c.Parent || a.hasBegun(c) {
		return false, nil
	}
	look := func() (why string, ok bool) {
		why, looked := a.almostFull()
		return why, looked && why == ""
	}
	if _, ok := look(); !ok {
		waited = true
		a.works.resting(c.Session, true)
		a.update.leave(c.Session)
		err = a.waitUntil(ctx, c.Session, "wait for room on the drive", look)
		a.update.enter(ctx, c.Session)
	}
	// Its model can be off by now, also if only an earlier message of this session waited. With this
	// lock none goes off between that look and the moment that the session counts again.
	a.runs.using.RLock()
	defer a.runs.using.RUnlock()
	a.works.resting(c.Session, false)
	if err == nil {
		err = a.answers(account)
	}
	return waited, err
}

// hasBegun reports whether a session has its copy, or a conversation. One in a folder without git
// never has a copy.
func (a *App) hasBegun(c wire.Command) bool {
	w := a.works.get(c.Session)
	return w.Dir != "" || w.Box != "" || len(w.Copies) > 0 || c.Dir != "" || c.Agent != "" || len(w.Told) > 0
}

// almostFull says which drive is, the one with the least room if there are more, or nothing. Looked
// is whether anybody looked yet since the app began.
func (a *App) almostFull() (why string, looked bool) {
	a.drives.mu.Lock()
	defer a.drives.mu.Unlock()
	var low *wire.Drive
	for i, x := range a.drives.now {
		if x.Level == wire.AlmostFull && (low == nil || x.Free < low.Free) {
			low = &a.drives.now[i]
		}
	}
	if low != nil {
		why = fmt.Sprintf("Drive %s is almost full: %s is free of %s. A new session that another session started waits for that.", low.Name, inGB(uint64(low.Free)), inGB(uint64(low.Total)))
	}
	return why, a.drives.looked
}

// tellDrives looks at the drives, and tells the server if that is news.
func (a *App) tellDrives(ctx context.Context) {
	a.drives.telling.Lock()
	defer a.drives.telling.Unlock()
	a.tellDrivesLocked(ctx)
}

func (a *App) tellDrivesLocked(ctx context.Context) {
	d, now := &a.drives, a.lookDrives()
	if a.LinkState() != Linked || !isNews(d.told, now) {
		return
	}
	b, err := json.Marshal(now)
	if err != nil {
		return
	}
	if now == nil {
		b = []byte("[]")
	}
	err = a.post(ctx, "/api/app/disk", b)
	var no badStatus
	if err == nil || errors.As(err, &no) && (no == http.StatusNotFound || no == http.StatusMethodNotAllowed) { // an older server
		d.told = now
	}
}

// drivesKnown is told what the server heard of the drives when a line began.
func (a *App) drivesKnown(ctx context.Context, on *downlink, said []wire.Drive) {
	a.drives.telling.Lock()
	defer a.drives.telling.Unlock()
	if a.onLine() == on {
		a.drives.told = said
		a.tellDrivesLocked(ctx)
	}
}

// isNews reports whether a level changed, a low drive has clearly more or less room, or there are
// other drives or other things on them.
func isNews(was, now []wire.Drive) bool {
	return !slices.EqualFunc(was, now, func(a, b wire.Drive) bool {
		return a.Name == b.Name && a.Level == b.Level && slices.Equal(a.On, b.On) &&
			(b.Level == "" || max(a.Free-b.Free, b.Free-a.Free) < driveNews)
	})
}
