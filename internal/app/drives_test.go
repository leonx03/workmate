package app

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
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
