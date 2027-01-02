package server

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

const (
	drivesFile = "drives.json"
	mostDrives = 64   // of one computer
	mostOn     = 1000 // things on one drive
	longDrive  = 1000 // bytes of a name, and of a folder on it

	ownDriveEach = time.Minute
	ownDriveNews = 1 << 30 // a smaller change of a low drive is no news, as in the app
)

// drives is what a person hid or closed about the drives of each computer, of which of them a notice
// went, and the drive with the data of this server. How full those of a computer are is with its
// link, so that goes when it does.
type drives struct {
	path    string
	writing sync.Mutex // held while the file is written; taken before mu of the server

	// These need mu of the server.
	kept    drivesKept
	unsaved bool         // the file does not have all of kept
	own     []wire.Drive // as the pages know it; nothing if the server is in an app, because that tells it

	level string // of the own one when it was last seen; only for who looks
}

// drivesKept is what stays over a restart.
type drivesKept struct {
	// By computer and name of the drive: the level at which a person closed it. It is forgotten
	// once that computer tells another level, and not because the computer or the drive is away. For
	// the drive of this server the computer is "".
	Closed map[string]map[string]string `json:"closed,omitempty"`

	// The same for the notice that one is almost full, whether anybody gets notices or not. It is
	// forgotten only once there is so much room that the next time is a new one.
	Told map[string]map[string]string `json:"told,omitempty"`
}

func openDrives(path string, linked func(computer string) bool) (k drivesKept, err error) {
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &k)
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	for _, all := range []*map[string]map[string]string{&k.Closed, &k.Told} {
		if *all == nil {
			*all = map[string]map[string]string{}
		}
		for id := range *all {
			if id != "" && !linked(id) {
				delete(*all, id)
			}
		}
	}
	return k, err
}

// saveDrives writes down what changed, also what could not be written before. It takes mu.
func (s *Server) saveDrives() error {
	d := &s.drives
	d.writing.Lock()
	defer d.writing.Unlock()
	s.mu.Lock()
	if !d.unsaved {
		s.mu.Unlock()
		return nil
	}
	b, err := json.Marshal(d.kept)
	d.unsaved = false
	s.mu.Unlock()
	if err == nil {
		err = store.WriteFile(d.path, b)
	}
	if err != nil {
		s.mu.Lock()
		d.unsaved = true
		s.mu.Unlock()
	}
	return err
}

func (s *Server) saveDrivesLater() error {
	err := s.saveDrives()
	if err != nil { // it is tried again with the next news
		log.Printf("storage: %v", err)
	}
	return err
}

// markDrive keeps the level of a drive in a list of drivesKept. Drives that are away make room.
func markDrive(all map[string]map[string]string, computer, drive, level string, now []wire.Drive) {
	of := all[computer]
	if of == nil {
		of = map[string]string{}
		all[computer] = of
	}
	if _, is := of[drive]; !is && len(of) >= mostDrives {
		for name := range of {
			if !slices.ContainsFunc(now, func(x wire.Drive) bool { return x.Name == name }) {
				delete(of, name)
			}
		}
	}
	of[drive] = level
}

// dipsLocked marks each drive that went under the second limit as told, and says whether there is
// one. saw is whether this server itself knew one of them above that limit. It needs mu.
func (d *drives) dipsLocked(computer string, was, now []wire.Drive) (dips, saw bool) {
	for _, x := range now {
		_, told := d.kept.Told[computer][x.Name]
		switch {
		case x.Level == wire.AlmostFull && !told:
			markDrive(d.kept.Told, computer, x.Name, x.Level, now)
			d.unsaved, dips = true, true
			saw = saw || slices.ContainsFunc(was, func(y wire.Drive) bool { return y.Name == x.Name && y.Level != wire.AlmostFull })
		// An app or server that starts has forgotten the level, and calls a drive that is just above
		// the limit only getting full. That is no end of it.
		case told && x.Level != wire.AlmostFull && store.Level(store.Disk{Free: x.Free, Total: x.Total}, wire.AlmostFull) != wire.AlmostFull:
			delete(d.kept.Told[computer], x.Name)
			d.unsaved = true
		}
	}
	if of := d.kept.Told[computer]; of != nil && len(of) == 0 {
		delete(d.kept.Told, computer)
	}
	return dips, saw
}

// tellDips gives the notice of what dipsLocked found, after that was written down. If the disk takes
// nothing, which is just when somebody has to know, it goes only if this server saw the drive get
// there: so a start of the server or an app never gives it again.
func (s *Server) tellDips(dips, saw bool) {
	if err := s.saveDrivesLater(); dips && (err == nil || saw) {
		s.notify(map[notice]bool{noticeDrive: true})
	}
}

// openLocked forgets what was closed at a level that a drive does not have any more. It needs mu.
func (d *drives) openLocked(computer string, now []wire.Drive) {
	shut := d.kept.Closed[computer]
	for _, x := range now {
		if level, is := shut[x.Name]; is && level != x.Level {
			delete(shut, x.Name)
			d.unsaved = true
		}
	}
	if shut != nil && len(shut) == 0 {
		delete(d.kept.Closed, computer)
	}
}

// shownLocked gives drives as the pages get them. It needs mu.
func (d *drives) shownLocked(computer string, now []wire.Drive) []wire.ShownDrive {
	out := make([]wire.ShownDrive, 0, len(now))
	for _, x := range now {
		out = append(out, wire.ShownDrive{Drive: x, Closed: x.Level != "" && d.kept.Closed[computer][x.Name] == x.Level})
	}
	return out
}

// drivesLocked gives what is known of the drives of a computer that is linked now, or with "" of
// that of this server. It needs mu.
func (s *Server) drivesLocked(computer string) (now []wire.Drive, there bool) {
	if computer == "" {
		return s.drives.own, true
	}
	if l := s.computers[computer]; l != nil {
		return l.hello.Drives, true
	}
	return nil, false
}

// hearDrives takes news of the drives of a computer, or with "" of that of this server, and tells
// the pages only that.
func (s *Server) hearDrives(computer string, now []wire.Drive) {
	s.latest.Lock() // no older state may come after it
	s.mu.Lock()
	was, there := s.drivesLocked(computer)
	var dips, saw bool
	if computer == "" {
		s.drives.own = now
	} else if l := s.computers[computer]; l != nil {
		l.hello.Drives = now
	}
	if there {
		s.drives.openLocked(computer, now)
		dips, saw = s.drives.dipsLocked(computer, was, now)
		s.pushDrivesLocked(computer)
	}
	s.mu.Unlock()
	s.latest.Unlock()
	s.tellDips(dips, saw)
}

// pushDrivesLocked needs latest and mu.
func (s *Server) pushDrivesLocked(computer string) {
	if now, there := s.drivesLocked(computer); there {
		s.pushLocked(sse("drives", wire.DriveNews{Computer: computer, Drives: s.drives.shownLocked(computer, now)}))
	}
}

// soundDrives gives what an app tells of its drives without what this server does not know, and
// false if it makes no sense.
func soundDrives(told []wire.Drive) ([]wire.Drive, bool) {
	if len(told) > mostDrives {
		return nil, false
	}
	var out []wire.Drive
	for _, x := range told {
		if x.Name == "" || len(x.Name) > longDrive || x.Free < 0 || x.Total < 0 ||
			!slices.Contains([]string{"", wire.GettingFull, wire.AlmostFull}, x.Level) ||
			slices.ContainsFunc(out, func(y wire.Drive) bool { return y.Name == x.Name }) {
			return nil, false
		}
		on := []wire.OnDrive{}
		for _, y := range x.On {
			known := slices.Contains([]string{wire.OnSettings, wire.OnTemp, wire.OnApart, wire.OnWSL}, y.What) && y.Folder == "" ||
				y.What == wire.OnFolder && y.Folder != "" && len(y.Folder) <= longDrive
			if known && len(on) < mostOn {
				on = append(on, y)
			}
		}
		x.On = on
		out = append(out, x)
	}
	return out, true
}

// disk takes news of the drives of the computer that asks, and of no other one.
func (s *Server) disk(w http.ResponseWriter, r *http.Request, c caller) {
	var told []wire.Drive
	if !read(w, r, 256<<10, &told) {
		return
	}
	now, ok := soundDrives(told)
	if !ok {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	s.hearDrives(c.id, now)
	w.WriteHeader(http.StatusNoContent)
}

// closeDrive keeps for all devices that a person hid or closed what is said of a drive, for as
// long as it has that level.
func (s *Server) closeDrive(w http.ResponseWriter, r *http.Request, c caller) {
	if !c.mayApprove {
		http.Error(w, "only a device that may approve can close this", http.StatusForbidden)
		return
	}
	var q struct{ Computer, Drive, Level string }
	if !read(w, r, 8<<10, &q) {
		return
	}
	if q.Level != wire.GettingFull && q.Level != wire.AlmostFull {
		http.Error(w, "unreadable request", http.StatusBadRequest)
		return
	}
	d := &s.drives
	s.mu.Lock()
	now, there := s.drivesLocked(q.Computer)
	i := slices.IndexFunc(now, func(x wire.Drive) bool { return x.Name == q.Drive })
	if !there || i < 0 || now[i].Level != q.Level { // who closes the one level did not see the other
		s.mu.Unlock()
		if !there {
			off(w)
			return
		}
		http.Error(w, "this is not so any more for this drive", http.StatusConflict)
		return
	}
	if d.kept.Closed[q.Computer][q.Drive] != q.Level {
		markDrive(d.kept.Closed, q.Computer, q.Drive, q.Level, now)
		d.unsaved = true
	}
	s.mu.Unlock()
	if err := s.saveDrives(); err != nil {
		s.mu.Lock()
		if shut := d.kept.Closed[q.Computer]; shut[q.Drive] == q.Level {
			delete(shut, q.Drive)
		}
		s.mu.Unlock()
		fail(w, err)
		return
	}
	s.latest.Lock()
	s.mu.Lock()
	s.pushDrivesLocked(q.Computer)
	s.mu.Unlock()
	s.latest.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// forgetDrives is for a computer that was removed.
func (s *Server) forgetDrives(computer string) {
	s.mu.Lock()
	for _, all := range []map[string]map[string]string{s.drives.kept.Closed, s.drives.kept.Told} {
		if all[computer] != nil {
			delete(all, computer)
			s.drives.unsaved = true
		}
	}
	s.mu.Unlock()
	s.saveDrivesLater()
}

// watchOwnDrive looks at the drive with the data of this server, for one that is not in an app.
func (s *Server) watchOwnDrive() {
	for {
		s.lookOwnDrive()
		if !s.rests(ownDriveEach) {
			return
		}
	}
}

// lookOwnDrive has one caller at a time.
func (s *Server) lookOwnDrive() {
	look := s.opt.DriveOf
	if look == nil {
		look = realDrive
	}
	var now []wire.Drive
	if name, room, err := look(s.opt.Dir); err == nil { // else it is on the network, in memory or away
		s.drives.level = store.Level(room, s.drives.level)
		now = []wire.Drive{{Name: name, Free: room.Free, Total: room.Total, Level: s.drives.level, On: []wire.OnDrive{{What: wire.OnServer}}}}
	}
	s.mu.Lock()
	was := s.drives.own
	s.mu.Unlock()
	if !slices.EqualFunc(was, now, func(a, b wire.Drive) bool {
		return a.Name == b.Name && a.Level == b.Level && (b.Level == "" || max(a.Free-b.Free, b.Free-a.Free) < ownDriveNews)
	}) {
		s.hearDrives("", now)
	}
}

func realDrive(dir string) (string, store.Disk, error) {
	d, err := store.DriveOf(dir)
	if err != nil {
		return "", store.Disk{}, err
	}
	room, err := d.Look()
	return d.Name, room, err
}
