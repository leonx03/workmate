package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// noDriveHere is for a server whose own drive a test is not about. So no test goes by how full the
// computer is that it runs on.
func noDriveHere(string) (string, store.Disk, error) { return "", store.Disk{}, errors.New("no drive") }

// drivesNet has a computer of which each test says how full its made-up drives are.
type drivesNet struct {
	*net
	dir, pc string
	cut     func()
}

func newDrivesNet(t *testing.T) *drivesNet {
	d := &drivesNet{dir: t.TempDir()}
	d.net = newNetIn(t, d.dir)
	d.pc = d.join("pc", "key")
	d.join("phone", "")
	d.join("tablet", "")
	_, d.cut = d.connect("pc", "key", wire.Hello{})
	return d
}

func driveWith(name, level string, free int64) wire.Drive {
	return wire.Drive{Name: name, Free: free << 30, Total: 1000 << 30, Level: level, On: []wire.OnDrive{{What: wire.OnSettings}}}
}

var (
	roomy   = driveWith("C:", "", 500)
	getting = driveWith("C:", wire.GettingFull, 20)
	almost  = driveWith("C:", wire.AlmostFull, 9)
)

func (d *drivesNet) tells(list ...wire.Drive) {
	d.t.Helper()
	if got := d.do("pc", "key", "POST", "/api/app/disk", slices.Concat([]wire.Drive{}, list)); got != 204 {
		d.t.Fatalf("the server does not take %+v: %d", list, got)
	}
}

func (d *drivesNet) closes(peer, key, level string) int {
	d.t.Helper()
	return d.do(peer, key, "POST", "/api/drives/close", map[string]string{"computer": d.pc, "drive": "C:", "level": level})
}

func (d *drivesNet) mustClose(level string) {
	d.t.Helper()
	if got := d.closes("phone", "", level); got != 204 {
		d.t.Fatalf("closing %q: %d", level, got)
	}
}

// drivesAt is what a page gets that opens now, whichever device it is on.
func drivesAt(s *Server, computer string) []wire.ShownDrive {
	st := s.state()
	if computer == "" {
		return st.Drives
	}
	for _, c := range st.Computers {
		if c.ID == computer {
			return c.Drives
		}
	}
	return nil
}

func (d *drivesNet) wants(when, level string, closed bool) {
	d.t.Helper()
	if now := drivesAt(d.srv, d.pc); len(now) != 1 || now[0].Level != level || now[0].Closed != closed {
		d.t.Errorf("%s: %+v, want level %q and closed %v", when, now, level, closed)
	}
}

// restart is a new start of the server, on what the one before it left.
func (d *drivesNet) restart(change func(path string)) {
	d.t.Helper()
	d.srv.Close()
	if change != nil {
		change(filepath.Join(d.dir, drivesFile))
	}
	d.net = newNetIn(d.t, d.dir)
}

func (d *drivesNet) relink(h wire.Hello) {
	d.t.Helper()
	_, d.cut = d.connect("pc", "key", h)
}

// heardBy collects what a page hears after its first state.
func (d *drivesNet) heardBy(peer string) *heard {
	d.t.Helper()
	h := (&moving{net: d.net}).hears(peer, "")
	d.until("the page of "+peer+" is open", func() bool { return strings.Contains(h.all(), "event: update") })
	return h
}

func TestPagesHearOnlyTheNewsOfADrive(t *testing.T) {
	d := newDrivesNet(t)
	h := d.heardBy("tablet")
	before := len(h.all())
	d.tells(getting)
	d.mustClose(wire.GettingFull)
	d.until("the page hears both", func() bool { return strings.Count(h.all()[before:], "event: drives\n") == 2 })
	said := h.all()[before:]
	if strings.Contains(said, "event: state") {
		t.Errorf("it gets all of the state for it: %s", said)
	}
	var news []wire.DriveNews
	for line := range strings.Lines(said) {
		if v, ok := strings.CutPrefix(line, "data: {\"computer\""); ok {
			var x wire.DriveNews
			if err := json.Unmarshal([]byte("{\"computer\""+v), &x); err != nil {
				t.Fatal(err)
			}
			news = append(news, x)
		}
	}
	if len(news) != 2 || news[0].Computer != d.pc || len(news[0].Drives) != 1 || news[0].Drives[0].Free != getting.Free || news[0].Drives[0].Closed || !news[1].Drives[0].Closed {
		t.Errorf("it hears %+v", news)
	}
}

func TestWhatWasClosedIsClosedOnEachDevice(t *testing.T) {
	d := newDrivesNet(t)
	d.tells(almost)
	d.wants("before", wire.AlmostFull, false)
	d.mustClose(wire.AlmostFull)
	d.wants("closed on the phone", wire.AlmostFull, true)
	if h := d.heardBy("tablet"); !strings.Contains(h.all(), `"closed":true`) {
		t.Errorf("a page that opens on another device hears %s", h.all())
	}
	d.mustClose(wire.AlmostFull) // once more changes nothing

	d.restart(nil)
	if now := drivesAt(d.srv, d.pc); len(now) != 0 {
		t.Errorf("a computer that is off has %+v", now)
	}
	d.relink(wire.Hello{Drives: []wire.Drive{almost}})
	d.wants("after a restart of the server", wire.AlmostFull, true)
}

func TestANewDipOpensItAgain(t *testing.T) {
	for _, x := range []struct {
		what         string
		level        string
		between, now wire.Drive
	}{
		{"almost full, then getting full, then almost full", wire.AlmostFull, getting, almost},
		{"almost full, then room, then almost full", wire.AlmostFull, roomy, almost},
		{"getting full, then room, then getting full", wire.GettingFull, roomy, getting},
		{"getting full, then almost full, then getting full", wire.GettingFull, almost, getting},
	} {
		t.Run(x.what, func(t *testing.T) {
			t.Parallel()
			d := newDrivesNet(t)
			d.tells(x.now)
			d.mustClose(x.level)
			less := x.now
			less.Free -= 2 << 30
			d.tells(less)
			d.wants("with less room at the same level", x.level, true)
			d.tells(x.between)
			d.wants("at the next level", x.between.Level, false)
			d.tells(x.now)
			d.wants("the new dip", x.level, false)
			d.restart(nil) // and it is forgotten on disk too
			d.relink(wire.Hello{Drives: []wire.Drive{x.now}})
			d.wants("after a restart", x.level, false)
		})
	}
}

// The level is only in the memory of the app, so one that starts says nothing of its drives at
// first. Only another level forgets what was closed.
func TestAComputerThatComesBackForgetsNothing(t *testing.T) {
	d := newDrivesNet(t)
	d.tells(almost)
	d.mustClose(wire.AlmostFull)
	off := func() {
		d.cut()
		d.until("the computer is off", func() bool { return d.srv.linkOf(d.pc) == nil })
	}

	off()
	if got := d.closes("phone", "", wire.AlmostFull); got != http.StatusConflict {
		t.Errorf("closing for a computer that is off: %d", got)
	}
	d.relink(wire.Hello{}) // a new start of the app, before it looked
	d.tells(almost)
	d.wants("after a restart of the app", wire.AlmostFull, true)

	off()
	d.relink(wire.Hello{Drives: []wire.Drive{almost}}) // only the line was cut
	d.wants("after a new link", wire.AlmostFull, true)

	d.tells() // the drive does not answer for a moment
	d.tells(almost)
	d.wants("after the drive was away", wire.AlmostFull, true)

	off()
	d.relink(wire.Hello{Drives: []wire.Drive{getting}}) // 11 GB after a new start of the app
	d.tells(almost)
	d.wants("a new dip after a restart above the limit", wire.AlmostFull, false)
}

func TestWhoMayCloseADrive(t *testing.T) {
	d := newDrivesNet(t)
	d.join("browser-on-pc", "")
	d.join("other", "other-key")
	d.cut()
	d.relink(wire.Hello{Addrs: []string{"addr-of-browser-on-pc"}, Drives: []wire.Drive{almost}})
	for peer, key := range map[string]string{"browser-on-pc": "", "pc": "key", "other": "other-key", "stranger": ""} {
		if got := d.closes(peer, key, wire.AlmostFull); got != 403 {
			t.Errorf("%s closes it: %d", peer, got)
		}
	}
	d.wants("after who may not", wire.AlmostFull, false)
	for level, want := range map[string]int{wire.GettingFull: 409, "": 400, "x": 400} {
		if got := d.closes("phone", "", level); got != want {
			t.Errorf("closing %q while it is almost full: %d, want %d", level, got, want)
		}
	}
	if got := d.do("phone", "", "POST", "/api/drives/close", map[string]string{"computer": d.pc, "drive": "D:", "level": wire.AlmostFull}); got != 409 {
		t.Errorf("a drive that is not there: %d", got)
	}
	d.mustClose(wire.AlmostFull)
}

func TestAnOlderAppGivesNoDrives(t *testing.T) {
	d := newDrivesNet(t)
	if now := drivesAt(d.srv, d.pc); len(now) != 0 {
		t.Errorf("it has %+v", now)
	}
	if b, _ := json.Marshal(d.srv.state()); strings.Contains(string(b), `"drives"`) {
		t.Errorf("the pages hear of drives: %s", b)
	}
}

func TestAComputerTellsOnlyOfItsOwnDrives(t *testing.T) {
	d := newDrivesNet(t)
	d.tells(almost)
	d.mustClose(wire.AlmostFull)
	other := d.join("other", "other-key")
	d.connect("other", "other-key", wire.Hello{})
	if got := d.do("other", "other-key", "POST", "/api/app/disk?computer="+d.pc, []map[string]any{{"name": "C:", "level": "", "computer": d.pc, "closed": true}}); got != 204 {
		t.Fatal(got)
	}
	d.wants("after the news of another computer", wire.AlmostFull, true)
	if now := drivesAt(d.srv, other); len(now) != 1 || now[0].Level != "" || now[0].Closed {
		t.Errorf("the other one has %+v", now)
	}
	if got := d.do("phone", "", "POST", "/api/app/disk", []wire.Drive{roomy}); got != 403 {
		t.Errorf("a phone tells of drives: %d", got)
	}
}

func TestWhatAnAppTellsOfDrivesIsChecked(t *testing.T) {
	d := newDrivesNet(t)
	d.tells(almost)
	many := make([]wire.Drive, mostDrives+1)
	for i := range many {
		many[i] = driveWith(strings.Repeat("x", i+1), "", 500)
	}
	named := func(name string) wire.Drive { return driveWith(name, "", 500) }
	less := roomy
	less.Free = -1
	for what, list := range map[string][]wire.Drive{
		"too many": many, "no name": {named("")}, "a long name": {named(strings.Repeat("x", longDrive+1))},
		"one name twice": {roomy, almost}, "another level": {driveWith("C:", "x", 1)}, "less than nothing": {less},
	} {
		if got := d.do("pc", "key", "POST", "/api/app/disk", list); got != 400 {
			t.Errorf("%s: %d", what, got)
		}
		d.cut()
		d.until("the computer is off", func() bool { return d.srv.linkOf(d.pc) == nil })
		d.relink(wire.Hello{Drives: list}) // that links, without them
		if now := drivesAt(d.srv, d.pc); len(now) != 0 {
			t.Errorf("%s in a hello: %+v", what, now)
		}
		d.tells(almost)
	}
	d.wants("after all that", wire.AlmostFull, false)
	d.tells(many[:mostDrives]...)

	odd := almost
	odd.On = []wire.OnDrive{{What: wire.OnFolder, Folder: "/x"}, {What: wire.OnFolder}, {What: wire.OnTemp, Folder: "/y"}, {What: wire.OnServer}, {What: "later"}, {What: wire.OnFolder, Folder: strings.Repeat("x", longDrive+1)}, {What: wire.OnWSL}}
	d.tells(odd)
	if on := drivesAt(d.srv, d.pc)[0].On; !slices.Equal(on, []wire.OnDrive{{What: wire.OnFolder, Folder: "/x"}, {What: wire.OnWSL}}) {
		t.Errorf("on it is %+v", on)
	}
	for range mostOn + 10 {
		odd.On = append(odd.On, wire.OnDrive{What: wire.OnFolder, Folder: "/x"})
	}
	d.tells(odd)
	if n := len(drivesAt(d.srv, d.pc)[0].On); n != mostOn {
		t.Errorf("%d things are on it", n)
	}
}

// Without the file nothing was closed. One that is damaged stays as it is, and is not read as
// "nothing was closed": see also TestADamagedFileStaysAsItIs.
func TestDrivesFileMissingOrDamaged(t *testing.T) {
	d := newDrivesNet(t)
	d.tells(almost)
	d.mustClose(wire.AlmostFull)
	d.restart(func(path string) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	})
	d.relink(wire.Hello{Drives: []wire.Drive{almost}})
	d.wants("without the file", wire.AlmostFull, false)
	d.mustClose(wire.AlmostFull)
	d.srv.Close()

	path := filepath.Join(d.dir, drivesFile)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"", "{ no", "[]", `{"closed": 5}`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		var bad *Unreadable
		if s, err := New(Options{Dir: d.dir, DriveOf: noDriveHere}); !errors.As(err, &bad) || bad.Name != drivesFile {
			if s != nil {
				s.Close()
			}
			t.Errorf("%q: %v", text, err)
		}
		if b, _ := os.ReadFile(path); string(b) != text {
			t.Errorf("%q became %q", text, b)
		}
	}
	if err := os.WriteFile(path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	d.net = newNetIn(t, d.dir)
	d.relink(wire.Hello{Drives: []wire.Drive{almost}})
	d.wants("with the file as it was", wire.AlmostFull, true)
}

// A disk that is full is just when this is needed: what could not be written is no longer said to
// be closed, and what could not be forgotten is forgotten on disk with the next news.
func TestDrivesOnADiskThatTakesNothing(t *testing.T) {
	d := newDrivesNet(t)
	d.tells(almost)
	full := func() func() { return store.Refuse(func(string) error { return errors.New("full") }) }
	undo := full()
	defer func() { undo() }()
	if got := d.closes("phone", "", wire.AlmostFull); got < 500 {
		t.Errorf("closing it: %d", got)
	}
	d.wants("not written", wire.AlmostFull, false)
	undo()
	d.mustClose(wire.AlmostFull)
	undo = full()
	d.tells(getting)
	undo()
	d.tells(almost)
	d.restart(nil)
	d.relink(wire.Hello{Drives: []wire.Drive{almost}})
	d.wants("forgotten while the disk was full", wire.AlmostFull, false)
}

func TestARemovedComputerLeavesNothingOfItsDrives(t *testing.T) {
	d := newDrivesNet(t)
	d.tells(almost)
	d.mustClose(wire.AlmostFull)
	if got := d.do("phone", "", "DELETE", "/api/devices/"+d.pc, nil); got != 204 {
		t.Fatal(got)
	}
	if b, err := os.ReadFile(filepath.Join(d.dir, drivesFile)); err != nil || strings.Contains(string(b), d.pc) {
		t.Errorf("%s, %v", b, err)
	}
}

// What was closed of drives that are away makes room for others, and never that of one that is there.
func TestClosedDrivesDoNotPileUp(t *testing.T) {
	d := newDrivesNet(t)
	for i := range 2*mostDrives + 5 {
		name := "C:"
		if i > 0 {
			name = strings.Repeat("x", i)
		}
		d.tells(almost, driveWith("D"+name, wire.AlmostFull, 5))
		for _, drive := range []string{"C:", "D" + name} {
			if got := d.do("phone", "", "POST", "/api/drives/close", map[string]string{"computer": d.pc, "drive": drive, "level": wire.AlmostFull}); got != 204 {
				t.Fatal(got)
			}
		}
		if now := drivesAt(d.srv, d.pc); !now[0].Closed || !now[1].Closed {
			t.Fatalf("%d: %+v", i, now)
		}
	}
	d.srv.mu.Lock()
	defer d.srv.mu.Unlock()
	if n := len(d.srv.drives.kept.Closed[d.pc]); n > mostDrives {
		t.Errorf("it keeps %d", n)
	}
}

func TestTheServerLooksAtItsOwnDrive(t *testing.T) {
	var free, looks atomic.Int64
	free.Store(500)
	dir := t.TempDir()
	opt := Options{Dir: dir, DriveOf: func(at string) (string, store.Disk, error) {
		looks.Add(1)
		if at != dir {
			t.Errorf("it looks at %q", at)
		}
		if free.Load() < 0 {
			return "", store.Disk{}, errors.New("gone")
		}
		return "/data", store.Disk{Free: free.Load() << 30, Total: 1000 << 30}, nil
	}}
	open := func() *Server {
		s, err := New(opt)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		s.Close() // it waits for the look at the start, and from here on only the test looks
		return s
	}
	s := open()
	if looks.Load() != 1 {
		t.Errorf("it looked %d times at the start", looks.Load())
	}
	page := &watcher{out: make(chan []byte, 256), stop: make(chan struct{})}
	s.watchers[page] = true
	for _, x := range []struct {
		free   int64
		news   bool
		level  string
		closed bool // by a person, after the look
	}{
		{500, false, "", false}, {400, false, "", false}, {29, true, wire.GettingFull, false}, {29, false, wire.GettingFull, false}, {28, true, wire.GettingFull, false},
		{9, true, wire.AlmostFull, true}, {8, true, wire.AlmostFull, false}, {11, true, wire.AlmostFull, false}, {12, true, wire.GettingFull, false}, {9, true, wire.AlmostFull, false}, {36, true, "", false},
	} {
		free.Store(x.free)
		s.lookOwnDrive()
		now := drivesAt(s, "")
		if len(now) != 1 || now[0].Name != "/data" || now[0].Level != x.level || !slices.Equal(now[0].On, []wire.OnDrive{{What: wire.OnServer}}) {
			t.Fatalf("%d GB: %+v", x.free, now)
		}
		if (len(page.out) == 1) != x.news {
			t.Errorf("%d GB: the page hears %d things", x.free, len(page.out))
		}
		for len(page.out) > 0 {
			if b := string(<-page.out); !strings.HasPrefix(b, "event: drives\n") || !strings.Contains(b, `"computer":""`) {
				t.Errorf("it hears %s", b)
			}
		}
		if want := x.free == 8 || x.free == 11; now[0].Closed != want {
			t.Errorf("%d GB: closed is %v", x.free, now[0].Closed)
		}
		if x.closed {
			w := httptest.NewRecorder()
			r, _ := http.NewRequest("POST", "/api/drives/close", strings.NewReader(`{"computer": "", "drive": "/data", "level": "almost"}`))
			if s.closeDrive(w, r, caller{mayApprove: true}); w.Code != 204 {
				t.Fatal(w.Code)
			}
			<-page.out
		}
	}
	free.Store(-1)
	s.lookOwnDrive()
	if now := drivesAt(s, ""); len(now) != 0 {
		t.Errorf("a drive that is gone: %+v", now)
	}

	looks.Store(0)
	opt.Own = "here"
	if s = open(); looks.Load() != 0 || len(drivesAt(s, "")) != 0 {
		t.Error("in an app it looks too, and the app does that already")
	}
}

// A new session waits for room on a drive only if another session started it. So that is said
// with each message, and only from what the server keeps itself.
func TestAMessageSaysWhetherAnotherSessionStartedIt(t *testing.T) {
	p := newTide(t)
	boss := p.gives("", wire.Coordinator, "d")
	lead, kid := p.gives(boss, wire.Lead, "d"), p.gives(boss, "", "d")
	for _, id := range []string{boss, lead, kid} {
		p.ends(id)
	}
	p.got()
	hears := func(what string, want bool) {
		t.Helper()
		if list := p.got(); len(list) != 1 || list[0].Parent != want {
			t.Errorf("%s: the app gets %+v", what, list)
		}
	}
	says := func(id string) {
		t.Helper()
		if code, text := p.do("phone", "POST", "/api/sessions/"+id+"/messages", map[string]any{"text": "go on", "parent": "x", "Parent": true}); code != http.StatusNoContent {
			t.Fatal(code, text)
		}
	}
	says(boss)
	hears("one of a person", false)
	says(kid)
	hears("one of another session", true)
	p.s.deliverAgain(kid)
	hears("the same once more", true)
	p.happen(kid, wire.Event{Kind: wire.User, ID: "x", Parent: ""}, wire.Event{Kind: wire.Text, Text: "x", Parent: "task"})
	says(kid)
	hears("after words of its app", true)

	// What a page says of it does not count.
	code, text := p.do("phone", "POST", "/api/sessions", map[string]any{"computer": p.pc, "folder": "/w", "account": "d", "model": "m", "place": wire.Direct, "text": "hello", "parent": boss, "Parent": true})
	if code != http.StatusOK {
		t.Fatal(code, text)
	}
	hears("a new one of a person", false)

	// A lead that a person lets take over keeps its place under the coordinator, and a person waits for it.
	if code, text := p.do("phone", "POST", "/api/sessions/"+lead+"/takeover", wire.TakeOver{ID: store.NewID(), Account: "d", Model: "m"}); code != http.StatusOK {
		t.Fatal(code, text)
	}
	hears("one that a person let take over", false)
}
