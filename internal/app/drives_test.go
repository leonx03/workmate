package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	speak "github.com/leonx03/workmate/internal/keeper/talk"
	laiddown "github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/seal"
	"github.com/leonx03/workmate/internal/server"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// madeUpDrives stand in the place of those of this computer.
type madeUpDrives struct {
	mu    sync.Mutex
	on    map[string]string // the drive of each folder and all in it; the longest counts
	free  map[string]int64  // in GB, of 1000; a drive that is not in it is gone
	wsl   []string
	asked int // how often somebody looked for WSL
	finds int // how often somebody looked for the drive of a folder
}

func madeUpOn(a *App, on map[string]string, free map[string]int64, wsl ...string) *madeUpDrives {
	m := &madeUpDrives{on: on, free: free, wsl: wsl}
	a.drives.of = func(path string) (store.Drive, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.finds++
		name, long := "", -1
		for dir, drive := range m.on {
			if len(dir) > long && within(dir, path) {
				name, long = drive, len(dir)
			}
		}
		if name == "" {
			return store.Drive{}, errors.New("on no drive")
		}
		return store.Drive{Name: name, ID: "id of " + name}, nil
	}
	a.drives.look = func(d store.Drive) (store.Disk, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		free, ok := m.free[d.Name]
		if !ok {
			return store.Disk{}, errors.New("gone")
		}
		return store.Disk{Free: free << 30, Total: 1000 << 30}, nil
	}
	a.drives.wsl = func() []string {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.asked++
		return m.wsl
	}
	return m
}

func (m *madeUpDrives) has(drive string, free int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.free[drive] = free
}

func (m *madeUpDrives) goes(drive string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.free, drive)
}

func driveNames(list []wire.Drive) (out []string) {
	for _, d := range list {
		out = append(out, d.Name)
	}
	return out
}

func whatIsOn(list []wire.Drive, name string) (out []string) {
	for _, d := range list {
		for _, on := range d.On {
			if d.Name == name {
				out = append(out, on.What+on.Folder)
			}
		}
	}
	return out
}

func TestTheDrivesThatWorkmateDependsOn(t *testing.T) {
	a, home := newApp(t)
	t.Setenv("TMPDIR", folder(t, home, "temporary"))
	t.Setenv("TMP", folder(t, home, "temporary"))
	work, deeper, other, apart := folder(t, home, "work"), folder(t, home, "work", "shop"), folder(t, home, "other"), folder(t, home, "work", "mounted")
	wsl := filepath.Join(home, "linux", "ext4.vhdx")
	a.keep(func(c *Config) {
		c.Home = HomeServer
		c.Folders = []wire.Folder{{Path: deeper}, {Path: apart}, {Path: other}, {Path: work}}
	})
	m := madeUpOn(a, map[string]string{home: "C:", work: "D:", other: "D:", apart: "E:", filepath.Dir(wsl): "F:"},
		map[string]int64{"C:": 500, "D:": 29, "E:": 9, "F:": 100}, wsl)

	now := a.lookDrives()
	if got := driveNames(now); !slices.Equal(got, []string{"C:", "D:", "E:", "F:"}) {
		t.Fatalf("the drives are %q", got)
	}
	for drive, want := range map[string][]string{
		"C:": {wire.OnSettings, wire.OnTemp, wire.OnApart},
		"D:": {wire.OnFolder + work, wire.OnFolder + other}, // two folders, and the one in them is not told
		"E:": {wire.OnFolder + apart},                       // it is in a folder on another drive
		"F:": {wire.OnWSL},
	} {
		got := whatIsOn(now, drive)
		if slices.Sort(got); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
			t.Errorf("on %s is %q, want %q", drive, got, want)
		}
	}
	if d := now[1]; d.Free != 29<<30 || d.Total != 1000<<30 || d.Level != wire.GettingFull || now[2].Level != wire.AlmostFull || now[0].Level != "" {
		t.Errorf("%+v", now)
	}
	if got := a.Drives(); len(got) != 4 {
		t.Errorf("who asks hears %+v", got)
	}

	// The list stays, and only the room on them is looked at, until something changes.
	finds := m.finds
	a.lookDrives()
	if m.finds != finds || m.asked != 1 {
		t.Errorf("it looked for the drives again: %d times, and %d for WSL", m.finds-finds, m.asked)
	}
	a.keep(func(c *Config) { c.Folders = []wire.Folder{{Path: other}} })
	if got := whatIsOn(a.lookDrives(), "D:"); !slices.Equal(got, []string{wire.OnFolder + other}) {
		t.Errorf("after a folder went: %q", got)
	}
	finds = m.finds
	a.drives.made = a.drives.made.Add(-drivesAnew)
	if a.lookDrives(); m.finds == finds {
		t.Error("an hour later it did not look for the drives again")
	}
}

func TestADriveThatIsGone(t *testing.T) {
	a, home := newApp(t)
	t.Setenv("TMPDIR", home)
	t.Setenv("TMP", home)
	work, far := folder(t, home, "work"), folder(t, home, "far")
	a.keep(func(c *Config) { c.Folders = []wire.Folder{{Path: work}, {Path: far}} })
	m := madeUpOn(a, map[string]string{home: "C:", work: "D:", far: ""}, map[string]int64{"C:": 500, "D:": 5})
	if got := driveNames(a.lookDrives()); !slices.Equal(got, []string{"C:", "D:"}) {
		t.Errorf("one on the network counts, or one is missing: %q", got)
	}
	m.goes("D:")
	if got := driveNames(a.lookDrives()); !slices.Equal(got, []string{"C:"}) {
		t.Errorf("one that was taken out still counts: %q", got)
	}
	m.has("D:", 5)
	if now := a.lookDrives(); len(now) != 2 || now[1].Level != wire.AlmostFull {
		t.Errorf("it is back: %+v", now)
	}
}

func TestOnlyAnAppWithAServerLooksForWSL(t *testing.T) {
	a, home := newApp(t)
	m := madeUpOn(a, map[string]string{home: "C:", filepath.Join(home, "linux"): "F:"}, map[string]int64{"C:": 500, "F:": 5}, filepath.Join(home, "linux", "ext4.vhdx"))
	for _, where := range []string{HomeHere, HomeAsk} {
		a.keep(func(c *Config) { c.Home = where })
		if got := driveNames(a.lookDrives()); m.asked != 0 || slices.Contains(got, "F:") {
			t.Errorf("%q: it looked %d times, and found %q", where, m.asked, got)
		}
	}
	a.keep(func(c *Config) { c.Home = HomeServer })
	if got := driveNames(a.lookDrives()); m.asked != 1 || !slices.Contains(got, "F:") {
		t.Errorf("with a server it looked %d times, and found %q", m.asked, got)
	}
}

// driveServer is a made-up server that keeps what it hears of the drives.
type driveServer struct {
	hello chan wire.Hello
	posts chan []wire.Drive
}

func tellsDrives(t *testing.T, a *App, status int) *driveServer {
	t.Helper()
	s := &driveServer{make(chan wire.Hello, 10), make(chan []wire.Drive, 10)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/me":
			io.WriteString(w, "{}")
		case "/api/app/link":
			var hello wire.Hello
			json.Unmarshal([]byte(r.URL.Query().Get("hello")), &hello)
			s.hello <- hello
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/api/app/disk":
			b, _ := io.ReadAll(r.Body)
			var list []wire.Drive
			if err := json.Unmarshal(b, &list); err != nil || list == nil {
				t.Errorf("it posts %q", b)
			}
			s.posts <- list
			w.WriteHeader(status)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(srv.CloseClientConnections)
	a.keep(func(c *Config) { c.Server = strings.TrimPrefix(srv.URL, "http://") })
	done := make(chan struct{})
	go func() { a.connect(t.Context(), t.Context()); close(done) }()
	t.Cleanup(func() { <-done })
	return s
}

// drivesApp has settings, work and everything else on one made-up drive.
func drivesApp(t *testing.T, free int64) (*App, *madeUpDrives) {
	t.Helper()
	a, home := newApp(t)
	t.Setenv("TMPDIR", home)
	t.Setenv("TMP", home)
	m := madeUpOn(a, map[string]string{home: "C:"}, map[string]int64{"C:": free})
	a.lookDrives()
	return a, m
}

// settled waits until the app is connected and did what comes right after that.
func settled(t *testing.T, a *App) {
	t.Helper()
	eventually(t, "the server knows the drives", func() bool {
		a.drives.telling.Lock()
		defer a.drives.telling.Unlock()
		return a.LinkState() == Linked && a.drives.told != nil
	})
}

func TestTheServerHearsOfADriveWhenThatIsNews(t *testing.T) {
	a, m := drivesApp(t, 500)
	s := tellsDrives(t, a, http.StatusNoContent)
	if hello := <-s.hello; len(hello.Drives) != 1 || hello.Drives[0].Free != 500<<30 || hello.Drives[0].Name != "C:" {
		t.Fatalf("the hello says %+v", hello.Drives)
	}
	settled(t, a)
	for _, x := range []struct {
		free int64
		news bool
		want string
	}{
		{500, false, ""},
		{40, false, ""}, // much less, but there is room
		{29, true, wire.GettingFull},
		{29, false, ""},
		{28, true, wire.GettingFull},
		{34, true, wire.GettingFull},
		{9, true, wire.AlmostFull},
		{11, true, wire.AlmostFull},
		{12, true, wire.GettingFull},
		{36, true, ""},
		{300, false, ""},
	} {
		m.has("C:", x.free)
		a.tellDrives(t.Context())
		select {
		case got := <-s.posts:
			if !x.news || len(got) != 1 || got[0].Free != x.free<<30 || got[0].Level != x.want {
				t.Errorf("%d GB: it hears %+v", x.free, got)
			}
		default:
			if x.news {
				t.Errorf("%d GB: it hears nothing", x.free)
			}
		}
	}
	m.goes("C:")
	a.tellDrives(t.Context())
	select {
	case got := <-s.posts:
		if len(got) != 0 {
			t.Errorf("without the drive it hears %+v", got)
		}
	default:
		t.Error("it does not hear that the drive is gone")
	}
}

// An older server has no such address. The app stays connected and does not go on asking, and one
// that could not take it for a moment gets it again.
func TestAServerThatDoesNotTakeTheDrives(t *testing.T) {
	for status, again := range map[int]bool{http.StatusNotFound: false, http.StatusMethodNotAllowed: false, http.StatusBadGateway: true} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			a, m := drivesApp(t, 500)
			s := tellsDrives(t, a, status)
			<-s.hello
			settled(t, a)
			m.has("C:", 9)
			a.tellDrives(t.Context())
			a.tellDrives(t.Context())
			want := 1
			if again {
				want = 2
			}
			if n := len(s.posts); n != want || a.LinkState() != Linked {
				t.Errorf("it was told %d times, want %d, and the app is %s", n, want, a.LinkState())
			}
		})
	}
}

// The loop that looks for missing folders looks at the drives too, and right at the start.
func TestTheDrivesAreLookedAtByThemselves(t *testing.T) {
	a, home := newApp(t)
	madeUpOn(a, map[string]string{home: "C:", os.TempDir(): "C:"}, map[string]int64{"C:": 20})
	done := make(chan struct{})
	ctx := t.Context()
	go func() { a.watchMissing(ctx); close(done) }()
	t.Cleanup(func() { <-done })
	eventually(t, "it knows the drives", func() bool { now := a.Drives(); return len(now) == 1 && now[0].Level == wire.GettingFull })
}

// How low a drive was is only in the memory of the app. So that an app starts or links again while
// the drive is as low as before may not open again what a person closed. This is with a real server.
func TestWhatWasClosedStaysSoWhenTheAppComesBack(t *testing.T) {
	n, phone := newNetwork(t)
	t.Setenv("TMPDIR", n.dir)
	t.Setenv("TMP", n.dir)
	dir, free := t.TempDir(), map[string]int64{"C:": 9}
	var m *madeUpDrives
	start := func() (*App, func()) {
		a, err := Open(Options{Dir: dir, Client: &http.Client{Transport: peer{"pc", n.url}}, Agent: &agent.Host{}})
		ok(t, err)
		m = madeUpOn(a, map[string]string{dir: "C:", n.dir: "C:"}, free)
		return a, n.run(a)
	}
	pc := ""
	shown := func() (d wire.ShownDrive) { // as a page has it that opens now
		t.Helper()
		r, _ := http.NewRequestWithContext(t.Context(), "GET", "http://workmate/api/live", nil)
		resp, err := phone.Do(r)
		ok(t, err)
		defer resp.Body.Close()
		lines := bufio.NewReader(resp.Body)
		for {
			line, err := lines.ReadString('\n')
			ok(t, err)
			if text, is := strings.CutPrefix(line, "data: "); is {
				var st wire.State
				ok(t, json.Unmarshal([]byte(text), &st))
				for _, c := range st.Computers {
					if pc = c.ID; len(c.Drives) == 1 {
						d = c.Drives[0]
					}
				}
				return d
			}
		}
	}
	wants := func(when, level string, closed bool) {
		t.Helper()
		eventually(t, when, func() bool { d := shown(); return d.Level == level && d.Closed == closed })
	}

	a, stop := start()
	wants("almost full", wire.AlmostFull, false)
	if code, text := n.do(phone, "POST", "/api/drives/close", map[string]string{"computer": pc, "drive": "C:", "level": wire.AlmostFull}, nil); code != 204 {
		t.Fatal(code, text)
	}
	wants("closed", wire.AlmostFull, true)

	n.open() // another start of the server, so the app links again
	wants("closed after a new link", wire.AlmostFull, true)

	stop()
	a, stop = start()
	wants("closed after a new start of the app", wire.AlmostFull, true)

	stop()
	m.has("C:", 11) // the app that starts does not know that it was almost full
	a, _ = start()
	wants("getting full", wire.GettingFull, false)
	m.has("C:", 9)
	a.tellDrives(t.Context())
	wants("a new dip", wire.AlmostFull, false)
}

// ---- New sessions that another session starts ----

const waitsForDrive = "wait for room on the drive"

// fullTest is an app with real folders and agents on a made-up drive, C:, and one more, D:, that
// has room. Its linked folder has git.
type fullTest struct {
	*memoryTest
	drives *madeUpDrives
}

func newFullTest(t *testing.T, free int64) *fullTest {
	f := &fullTest{memoryTest: newMemoryTest(t, 15<<30)}
	f.drives = madeUpOn(f.App, nil, map[string]int64{"C:": free, "D:": 500})
	f.App.drives.of = func(path string) (store.Drive, error) {
		if path == f.opt.Dir {
			return store.Drive{Name: "D:", ID: "D:"}, nil
		}
		return store.Drive{Name: "C:", ID: "C:"}, nil
	}
	folder := f.cfg.Folders[0].Path
	gitIn(t, folder, "init", "-q", "-b", "main")
	gitIn(t, folder, "commit", "-q", "--allow-empty", "-m", "first")
	f.lookDrives()
	return f
}

func (f *fullTest) room(free int64) {
	f.drives.has("C:", free)
	f.lookDrives()
}

// gets is a message as the server sends it. More can change it.
func (f *fullTest) gets(session, id, text string, more ...func(*wire.Command)) {
	c := wire.Command{Type: wire.User, Session: session, ID: id, Folder: f.cfg.Folders[0].Path, Account: "default", Place: wire.Direct, Text: text}
	for _, x := range more {
		x(&c)
	}
	f.do(f.t.Context(), c)
}

func byAnother(c *wire.Command) { c.Parent = true }

// steps gives how often a session began to wait for this, and how that ended.
func (f *fullTest) steps(session, text string) (began int, ends []string) {
	ids := map[string]bool{}
	for _, ev := range f.events(session) {
		if ev.Kind == wire.Tool && ev.Tool == wire.Self && ev.Text == text {
			began++
			ids[ev.ID] = true
		} else if ev.Kind == wire.Result && ids[ev.ID] {
			ends = append(ends, ev.Text)
		}
	}
	return began, ends
}

func (f *fullTest) waits(session string) {
	f.t.Helper()
	f.until(session+" waits for the drive", func() bool {
		began, ends := f.steps(session, waitsForDrive)
		return began == len(ends)+1
	})
}

func (f *fullTest) turns(session string) (n int) {
	for _, ev := range f.events(session) {
		if ev.Kind == wire.Done {
			n++
		}
	}
	return n
}

// untouched fails if something was made or started for a session.
func (f *fullTest) untouched(session string) {
	f.t.Helper()
	w := f.works.get(session)
	name, branch := ownBranch(session)
	if w.Dir != "" || w.Folder != "" || !notThere(filepath.Join(f.cfg.Folders[0].Path, ".workmate", name)) || gitIn(f.t, f.cfg.Folders[0].Path, "branch", "--list", branch) != "" {
		f.t.Errorf("%s has something already: %+v", session, w)
	}
	if f.opt.Agent.Has(session, "default") {
		f.t.Errorf("%s has an agent", session)
	}
}

func TestANewSessionOfAnotherWaitsForTheDrive(t *testing.T) {
	f := newFullTest(t, 9)
	f.gets("kid00000", "1", "hello", byAnother)
	f.waits("kid00000")
	i := slices.IndexFunc(f.events("kid00000"), func(ev wire.Event) bool { return ev.Text == waitsForDrive })
	if got, want := f.events("kid00000")[i].Detail, "Drive C: is almost full: 9.0 GB is free of 1000.0 GB. A new session that another session started waits for that. The agent starts by itself once there is room. Stop takes the message back."; got != want {
		t.Errorf("it says %q", got)
	}
	f.untouched("kid00000")

	f.gets("person00", "1", "hello") // and so does one from an older server, which does not say who started it
	f.until("the one of a person answers", func() bool { return f.turns("person00") == 1 })
	if began, _ := f.steps("person00", waitsForDrive); began != 0 || f.works.get("person00").Dir == "" {
		t.Errorf("the one of a person waited %d times: %+v", began, f.works.get("person00"))
	}

	f.room(11) // above the limit, and not a sixth above it
	time.Sleep(1500 * time.Millisecond)
	if _, ends := f.steps("kid00000", waitsForDrive); len(ends) != 0 {
		t.Errorf("at 11 GB it ends with %q", ends)
	}
	f.untouched("kid00000")

	f.room(12)
	f.until("it answers by itself", func() bool { return f.turns("kid00000") == 1 })
	if began, ends := f.steps("kid00000", waitsForDrive); began != 1 || !slices.Equal(ends, []string{"There is room now."}) || f.works.get("kid00000").Dir == "" {
		t.Errorf("it waited %d times, ended with %q and has %+v", began, ends, f.works.get("kid00000"))
	}
	f.gets("kid00001", "1", "hello", byAnother) // with room there is nothing to say
	f.until("the next one answers", func() bool { return f.turns("kid00001") == 1 })
	if began, _ := f.steps("kid00001", waitsForDrive); began != 0 {
		t.Error("it waited with room on the drive")
	}
}

// The level of each drive counts, whatever is on it, and only the second one.
func TestWhichDrivesHoldANewSession(t *testing.T) {
	a, _ := newApp(t)
	for _, x := range []struct {
		c, d int64 // in GB; below 0 the drive is gone
		want string
	}{{500, 500, ""}, {20, 20, ""}, {500, 9, "D:"}, {9, 500, "C:"}, {9, 8, "D:"}, {8, 9, "C:"}, {-1, 500, ""}, {-1, 9, "D:"}, {-1, -1, ""}} {
		a.drives.mu.Lock()
		a.drives.now, a.drives.looked = nil, true
		for name, free := range map[string]int64{"C:": x.c, "D:": x.d} {
			if free >= 0 {
				disk := store.Disk{Free: free << 30, Total: 1000 << 30}
				a.drives.now = append(a.drives.now, wire.Drive{Name: name, Free: disk.Free, Total: disk.Total, Level: store.Level(disk, "")})
			}
		}
		a.drives.mu.Unlock()
		why, looked := a.almostFull()
		if !looked || (why == "") != (x.want == "") || !strings.HasPrefix(why, strings.TrimSuffix("Drive "+x.want, "Drive ")) {
			t.Errorf("%d and %d GB: %q", x.c, x.d, why)
		}
	}
}

func TestASessionThatBeganDoesNotWaitForTheDrive(t *testing.T) {
	f := newFullTest(t, 500)
	loose := folder(t, t.TempDir(), "loose") // without git a session has no copy
	loose, err := filepath.EvalSymlinks(loose)
	if err != nil {
		t.Fatal(err)
	}
	f.keep(func(c *Config) {
		c.Folders = append(slices.Clone(c.Folders), wire.Folder{Path: loose, Direct: true, Who: map[string]wire.Rule{"default": {}}})
	})
	inLoose := func(c *wire.Command) { c.Folder = loose }
	f.gets("copy0000", "1", "hello", byAnother)
	f.gets("loose000", "1", "hello", byAnother, inLoose)
	f.until("both answer", func() bool { return f.turns("copy0000") == 1 && f.turns("loose000") == 1 })
	f.works.pending.Wait()
	if f.works.get("copy0000").Dir == "" || f.works.get("loose000").Dir != "" {
		t.Fatal("which one has a copy")
	}
	f.room(9)
	f.gets("copy0000", "2", "hello", byAnother)
	f.gets("loose000", "2", "hello", byAnother, inLoose)
	f.until("both go on", func() bool { return f.turns("copy0000") == 2 && f.turns("loose000") == 2 })
	f.opt.Agent.Stop("copy0000") // and with a new agent
	f.opt.Agent.Stop("loose000")
	f.gets("copy0000", "3", "hello", byAnother)
	f.gets("loose000", "3", "hello", byAnother, inLoose)
	f.until("both go on with a new agent", func() bool { return f.turns("copy0000") == 3 && f.turns("loose000") == 3 })
	// One that this app does not know any more, as after its settings were lost.
	f.gets("talked00", "1", "hello", byAnother, inLoose, func(c *wire.Command) { c.Agent = "talk" })
	f.until("one with a conversation goes on", func() bool { return f.turns("talked00") == 1 })
	for _, s := range []string{"copy0000", "loose000", "talked00"} {
		if began, _ := f.steps(s, waitsForDrive); began != 0 {
			t.Errorf("%s waited", s)
		}
	}
}

func TestStopWhileASessionWaitsForTheDrive(t *testing.T) {
	f := newFullTest(t, 9)
	for s, c := range map[string]wire.Command{
		"stopped0": {Type: "stop"},
		"byname00": {Type: "stop", ID: "s", Only: []string{wire.User + ":1"}},
		"takenb00": {Type: wire.TakeBack, ID: "t", Only: []string{wire.User + ":1"}},
	} {
		f.gets(s, "1", "hello", byAnother)
		f.waits(s)
		c.Session = s
		f.do(t.Context(), c)
		f.until(s+" is taken back", func() bool {
			_, ends := f.steps(s, waitsForDrive)
			return slices.Equal(ends, []string{"Stopped before there was room."}) && len(f.preparing()) == 0
		})
		f.untouched(s)
	}
	f.until("the server hears of a Stop", func() bool { return f.has("stopped0", wire.Done) })
	f.gets("stopped0", "2", "hello", byAnother) // it still has nothing, so it waits again
	f.waits("stopped0")
	f.room(12)
	f.until("the later message goes", func() bool { return f.opt.Agent.Has("stopped0", "default") && len(f.preparing()) == 0 })
	time.Sleep(1200 * time.Millisecond)
	f.untouched("byname00")
	f.untouched("takenb00")
}

func TestDeletingASessionThatWaitsForTheDrive(t *testing.T) {
	f := newFullTest(t, 9)
	f.gets("deleted0", "1", "hello", byAnother)
	f.waits("deleted0")
	f.do(t.Context(), wire.Command{Type: wire.Forget, Session: "deleted0", ID: "deleted0"})
	f.until("the server hears that it is cleaned up", func() bool { return f.has("deleted0", wire.Got) && len(f.preparing()) == 0 })
	f.room(12)
	time.Sleep(1200 * time.Millisecond)
	f.untouched("deleted0")
	f.works.mu.Lock()
	defer f.works.mu.Unlock()
	if _, is := f.works.all["deleted0"]; is || len(f.works.halts) != 0 {
		t.Error("something of it stays")
	}
}

// Who waits for the drive is not in the line for memory, and comes in there once there is room.
func TestTheDriveAndMemoryAtTheSameTime(t *testing.T) {
	f := newFullTest(t, 9)
	f.gets("works000", "1", "think")
	f.until("one works", func() bool { return f.opt.Agent.Busy() == 1 })
	f.free.Store(2 << 30)
	line := func() []string {
		f.memory.mu.Lock()
		defer f.memory.mu.Unlock()
		return slices.Clone(f.memory.line)
	}
	memory := func(s string) bool {
		began, ends := f.steps(s, "wait for free memory")
		return began == 1 && len(ends) == 0
	}
	f.gets("kid00000", "1", "think", byAnother)
	f.waits("kid00000")
	f.gets("person00", "1", "think")
	f.until("the one of a person waits for memory", func() bool { return memory("person00") })
	if got := line(); !slices.Equal(got, []string{"person00"}) {
		t.Errorf("in the line for memory: %q", got)
	}
	f.free.Store(15 << 30)
	f.until("the one of a person works", func() bool { return f.opt.Agent.Busy() == 2 })
	f.free.Store(2 << 30)
	f.room(12)
	f.until("the other one waits for memory now", func() bool { return memory("kid00000") })
	if _, ends := f.steps("kid00000", waitsForDrive); !slices.Equal(ends, []string{"There is room now."}) {
		t.Errorf("the wait for the drive ends with %q", ends)
	}
	f.free.Store(15 << 30)
	f.until("all work", func() bool { return f.opt.Agent.Busy() == 3 })
}

func TestAnUpdateDoesNotWaitForTheDrive(t *testing.T) {
	f := newFullTest(t, 9)
	f.gets("kid00000", "1", "hello", byAnother)
	f.waits("kid00000")
	f.update.close()
	if list := f.waitsFor(); len(list) != 0 {
		t.Errorf("the update waits for %+v", list)
	}
	f.until("its step says so", func() bool {
		_, ends := f.steps("kid00000", waitsForDrive)
		return slices.Equal(ends, []string{"Workmate is being updated. This goes on after that."})
	})
	f.room(12)
	time.Sleep(1200 * time.Millisecond)
	f.untouched("kid00000") // nothing begins during an update
	f.room(9)
	f.update.reopen()
	f.until("it waits again", func() bool { began, _ := f.steps("kid00000", waitsForDrive); return began == 2 })
	f.room(12)
	f.until("it answers", func() bool { return f.turns("kid00000") == 1 })
}

// Right after its start the app does not know yet how full the drives are. Nobody hears of that
// moment.
func TestANewSessionWaitsForTheFirstLook(t *testing.T) {
	f := newFullTest(t, 500)
	f.App.drives.mu.Lock()
	f.App.drives.looked, f.App.drives.now = false, nil
	f.App.drives.mu.Unlock()
	f.gets("person00", "1", "hello")
	f.until("the one of a person answers", func() bool { return f.turns("person00") == 1 })
	f.gets("kid00000", "1", "hello", byAnother)
	time.Sleep(300 * time.Millisecond)
	f.untouched("kid00000")
	f.lookDrives()
	f.until("it answers", func() bool { return f.turns("kid00000") == 1 })
	if began, _ := f.steps("kid00000", waitsForDrive); began != 0 {
		t.Error("it says that it waited")
	}
}

// With a real server: a session that a coordinator starts waits, also after the app started again
// and after an update of both, and then it starts once.
func TestWhatWaitsForTheDriveOutlastsARestart(t *testing.T) {
	src, was := &App{}, opened
	m := madeUpOn(src, nil, map[string]int64{"C:": 500})
	opened = func(a *App) {
		was(a)
		a.drives.of = func(string) (store.Drive, error) { return store.Drive{Name: "C:", ID: "C:"}, nil }
		a.drives.look, a.drives.wsl = src.drives.look, src.drives.wsl
	}
	t.Cleanup(func() { opened = was })
	u := newUpdater(t, quick, server.UpdateTimes{})
	boss := u.supervisor()
	m.has("C:", 9)
	u.app.tellDrives(t.Context())
	if got, ok := u.app.supervise(boss, "start_session", json.RawMessage(`{"title":"The shop","task":"do: run quick kid"}`)); !ok {
		t.Fatal(got)
	}
	i := slices.IndexFunc(u.list(), func(x wire.Session) bool { return x.Parent == boss })
	if i < 0 {
		t.Fatal("no session was started")
	}
	kid := u.list()[i].ID
	waits := func(times int) {
		t.Helper()
		eventually(t, "it waits for the drive", func() bool {
			began, ended := 0, map[string]bool{}
			for _, ev := range u.events(u.phone, kid) {
				if ev.Kind == wire.Tool && ev.Text == waitsForDrive {
					began++
					ended[ev.ID] = false
				} else if _, is := ended[ev.ID]; is && ev.Kind == wire.Result {
					ended[ev.ID] = true
				}
			}
			open := 0
			for _, over := range ended {
				if !over {
					open++
				}
			}
			return began >= times && open >= 1
		})
		if n := u.did("ran", "quick kid"); n != 0 {
			t.Fatalf("it ran %d times while the drive is almost full", n)
		}
	}
	waits(1)
	u.lets("boss")
	u.idle(boss)
	u.stopApp()
	u.boot()
	waits(2)
	u.prepare()
	u.replace()
	waits(3)
	m.has("C:", 12)
	u.app.tellDrives(t.Context())
	u.once("quick kid")
	u.idle(kid)
	u.stopApp()
	u.boot()
	u.idle(kid)
	u.once("quick kid")
}

// The window without a server gets the drives from the app itself. With one it has them from there,
// with what a person closed.
func TestTheWindowHasTheDrivesWithoutAServer(t *testing.T) {
	a, _ := drivesApp(t, 9)
	status := func() (list []wire.Drive, is bool) {
		var x map[string]json.RawMessage
		if code, text := inWindow(a, http.MethodGet, "/app/status", nil, &x); code != http.StatusOK {
			t.Fatal(code, text)
		}
		b, is := x["drives"]
		json.Unmarshal(b, &list)
		return list, is
	}
	if got, _ := status(); len(got) != 1 || got[0].Name != "C:" || got[0].Level != wire.AlmostFull || got[0].Free != 9<<30 {
		t.Errorf("without a server it has %+v", got)
	}
	tellsDrives(t, a, http.StatusNoContent)
	settled(t, a)
	if got, is := status(); is {
		t.Errorf("with a server it has %+v", got)
	}
}

// ---- Who waits for the drive holds up no vault, no key change and no model ----

// A vault opens while a session waits for the drive. If there is room before the vault is free, the
// session waits for that as each other one.
func TestAVaultOpensWhileASessionWaitsForTheDrive(t *testing.T) {
	f := newFullTest(t, 9)
	free := func() {}
	opens, closes := func() error {
		lets, err := f.aside(t.Context())
		if err == nil {
			free = lets
		}
		return err
	}, func() { free() }
	for _, s := range []string{"kid00000", "kid00001"} { // the second one with a real vault, where there are those
		f.room(9)
		f.gets(s, "1", "hello", byAnother)
		f.gets(s, "2", "hello", byAnother) // also behind the first
		f.waits(s)
		if got := f.preparing(); !slices.Equal(got, []string{s}) {
			t.Fatalf("at work are %q", got) // for all else it is
		}
		if err := opens(); err != nil {
			t.Fatalf("%s holds up a vault: %v", s, err)
		}
		f.room(12)
		f.until(s+" has room", func() bool { _, ends := f.steps(s, waitsForDrive); return len(ends) == 1 })
		f.until(s+" waits for the vault", func() bool { began, _ := f.steps(s, gateWaits); return began == 1 })
		f.untouched(s)
		closes()
		f.until(s+" answers both", func() bool { return f.turns(s) == 2 })
		if !seal.Can {
			return
		}
		if s == "kid00000" {
			dir := withVaults(t, f.App)
			wait, added := filepath.Join(dir, "wait"), make(chan string, 1)
			ok(t, os.WriteFile(wait, nil, 0o600))
			opens = func() error {
				go func() { _, text := addVault(f.App, goodToken, vaultWord); added <- text }()
				eventually(t, "the vault is tried", func() bool {
					v := f.Config().Vaults
					return len(added) > 0 || len(v) == 1 && v[0].Note != nil
				})
				if len(added) > 0 {
					return errors.New(<-added)
				}
				return nil
			}
			closes = func() {
				os.Remove(wait)
				if text := <-added; text != "" {
					t.Error(text)
				}
			}
		}
	}
}

// goesDirect is a session that goes from the wait for the drive on to where it starts something
// directly, and stays there until end.
func goesDirect(a *App, session string, end <-chan struct{}) (began *atomic.Bool) {
	began = &atomic.Bool{}
	a.works.inOrder(session, func() {
		ctx := context.Background()
		a.update.enter(ctx, session)
		defer a.update.leave(session)
		if _, err := a.waitForDrive(ctx, wire.Command{Session: session, Parent: true}, agent.Account{}); err != nil {
			return
		}
		if a.passGate(ctx, session, false) == nil {
			began.Store(true)
			<-end
		}
	})
	return began
}

// driveHas sets how full the one drive is, as a look would find it.
func driveHas(a *App, level string) {
	a.drives.mu.Lock()
	defer a.drives.mu.Unlock()
	a.drives.looked, a.drives.now = true, []wire.Drive{{Name: "C:", Level: level}}
}

func TestAKeyChangesWhileASessionWaitsForTheDrive(t *testing.T) {
	times := quickKeys
	times.Near = usualKeyTimes.Near
	k := newKeyTest(t, true, times)
	driveHas(k.a, wire.AlmostFull)
	end := make(chan struct{})
	began := goesDirect(k.a, "kid", end)
	eventually(t, "it waits for the drive", func() bool { return slices.Equal(k.a.preparing(), []string{"kid"}) && len(k.a.onTheWay()) == 0 })
	k.plays(plays{speak.Change: {{aboutAt(1), stepAt(2), asksAt(2, laiddown.WhichKey, speak.WhichKey, oldKey)}}})
	k.asked("the key of the shop")
	k.must(wire.KeyStart, k.starting()) // the yes
	k.until(wire.KeyWaits)
	driveHas(k.a, "")
	eventually(t, "there is room", func() bool { return slices.Equal(k.a.onTheWay(), []string{"kid"}) })
	time.Sleep(300 * time.Millisecond)
	if began.Load() {
		t.Error("it works directly beside the keeper")
	}
	k.counts()
	k.later.Add(int64(times.Near)) // for its question the keeper waited long enough, and goes
	eventually(t, "it begins", began.Load)
	close(end)
	k.a.works.pending.Wait()
}

// holdsAt stops the first one that comes to a place, until goOn. there is whether it came.
func holdsAt(t *testing.T, a *App, place string) (there *atomic.Bool, goOn func()) {
	there, on := &atomic.Bool{}, make(chan struct{})
	var first sync.Once
	a.works.at = func(at string) {
		if at == place {
			first.Do(func() { there.Store(true); <-on })
		}
	}
	goOn = sync.OnceFunc(func() { close(on) })
	t.Cleanup(goOn)
	return there, goOn
}

// A vault opens at the very moment that a session ends its wait: one of the two stands still where
// the order counts, while the other goes as far as it can. Each time the vault opens, and the
// session has to wait for it. For a model that is TestAModelGoesOffWhenTheWaitForTheDriveEnds.
func TestTheEndOfTheWaitForTheDriveHasNoGap(t *testing.T) {
	silent, every := gateSilent, roomEvery
	gateSilent, roomEvery = 0, 10*time.Millisecond
	t.Cleanup(func() { gateSilent, roomEvery = silent, every })
	for _, place := range []string{atLooked, atCounts} {
		t.Run(place, func(t *testing.T) {
			f := newFullTest(t, 9)
			there, goOn := holdsAt(t, f.App, place)
			f.gets("kid00000", "1", "hello", byAnother)
			f.waits("kid00000")
			var free func()
			opens := func() (err error) { free, err = f.aside(t.Context()); return err }
			goesFar := func() {
				eventually(t, "the session is at the gate, or past it", func() bool {
					began, _ := f.steps("kid00000", gateWaits)
					return began == 1 || f.works.get("kid00000").Folder != ""
				})
			}
			var err error
			if place == atLooked {
				opened := make(chan error, 1)
				go func() { opened <- opens() }()
				eventually(t, "the vault looked who is there", there.Load)
				f.room(12)
				goesFar()
				goOn()
				err = <-opened
			} else {
				f.room(12)
				eventually(t, "the session ends its wait", there.Load)
				err = opens()
				goOn()
				goesFar()
			}
			f.untouched("kid00000") // or it works directly beside the vault
			if err != nil {
				t.Fatal(err)
			}
			free()
			f.until("it answers", func() bool { return f.turns("kid00000") == 1 })
		})
	}
}

func (w *works) restingNow() (list []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Collect(maps.Keys(w.rests))
}

// waitsWithModel has a session that waits for the drive, with a model that a private thread started.
// ends is the end of that thread, which stops the server of the model.
func waitsWithModel(t *testing.T, place string) (p *privateTest, there *atomic.Bool, goOn, ends func()) {
	p = readyForPrivate(t)
	there, goOn = holdsAt(t, p.App, place)
	self, err := os.Executable()
	ok(t, err)
	c := exec.Command(self)
	c.Env = append(os.Environ(), "WORKMATE_TEST_SERVER=0")
	alone(c) // as Workmate starts it, or it cannot end it
	ok(t, c.Start())
	go c.Wait()
	t.Cleanup(func() { c.Process.Kill() })
	ok(t, p.runs.keep("o", proc{PID: c.Process.Pid, Born: born(c.Process.Pid)}))
	p.runs.set("o", wire.RunsOn, "")
	thread := p.starts()
	driveHas(p.App, wire.AlmostFull)
	p.do(t.Context(), wire.Command{Type: wire.User, Session: "kid", ID: "1", Folder: p.cfg.Folders[0].Path, Account: "o", Place: wire.Direct, Text: "hello", Parent: true})
	eventually(t, "it waits for the drive", func() bool { return len(p.works.restingNow()) == 1 })
	return p, there, goOn, func() {
		if err := p.DropPrivate(t.Context(), thread.ID); err != nil {
			t.Error(err)
		}
		p.clears("the thread ended")
	}
}

// refusedAsOff wants that the session of waitsWithModel heard that its model is off, and has nothing.
func refusedAsOff(t *testing.T, p *privateTest) {
	t.Helper()
	if p.runs.ours("o") {
		t.Error("the server stays on for a session that waits")
	}
	p.works.pending.Wait()
	heard := p.events("kid")
	if p.opt.Agent.Has("kid", "o") || p.works.get("kid").Folder != "" || !slices.ContainsFunc(heard, func(ev wire.Event) bool { return strings.Contains(ev.Text, "the model is off") }) {
		t.Errorf("it began, or heard something else: %+v", heard)
	}
}

// The server of a model that a private thread started goes off at the end of that thread, also while
// a session waits for the drive. That session then hears what each message to a model that is off does.
func TestAModelGoesOffWhileASessionWaitsForTheDrive(t *testing.T) {
	p, _, _, ends := waitsWithModel(t, "")
	ends()
	driveHas(p.App, "")
	refusedAsOff(t, p)
}

// The same at the very moment that the session ends its wait: who stops the model knows already that
// nobody uses it, and did not stop it yet.
func TestAModelGoesOffWhenTheWaitForTheDriveEnds(t *testing.T) {
	p, there, goOn, ends := waitsWithModel(t, atLooked)
	over := make(chan struct{})
	go func() { defer close(over); ends() }()
	eventually(t, "the end of the thread looked who is there", there.Load)
	driveHas(p.App, "")
	eventually(t, "the session waits for that, or goes on", func() bool {
		return p.works.get("kid").Folder != "" || locksOut("(*App).waitForDrive(")
	})
	goOn()
	<-over
	refusedAsOff(t, p)
}

// locksOut reports whether somebody in this function waits for a lock for reading.
func locksOut(in string) bool {
	b := make([]byte, 4<<20)
	for _, one := range strings.Split(string(b[:runtime.Stack(b, true)]), "\n\n") {
		if _, own, is := strings.Cut(one, "internal/app."); is && strings.Contains(one, "[sync.RWMutex.RLock") && strings.HasPrefix(own, in) {
			return true
		}
	}
	return false
}
