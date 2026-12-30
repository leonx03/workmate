package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// linkTo connects an app with one linked folder to a made-up server.
func linkTo(t *testing.T, a *App, dir string, folders http.HandlerFunc, missing chan []string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("{}")) })
	mux.HandleFunc("GET /api/app/link", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("POST /api/app/folders", folders)
	mux.HandleFunc("POST /api/app/missing", func(w http.ResponseWriter, r *http.Request) {
		var list []string
		json.NewDecoder(r.Body).Decode(&list)
		if missing != nil {
			missing <- list
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Cleanup(srv.CloseClientConnections)
	a.keep(func(c *Config) {
		c.Server, c.Folders = strings.TrimPrefix(srv.URL, "http://"), []wire.Folder{{Path: dir, Sandbox: true}}
	})
	done := make(chan struct{})
	go func() { a.connect(t.Context(), t.Context()); close(done) }()
	t.Cleanup(func() { <-done })
}

func TestNewsAboutFoldersThatDoesNotArrive(t *testing.T) {
	a, home := newApp(t)
	dir, again := folder(t, home, "work"), make(chan bool, 10)
	a.relink = func() { again <- true }
	linkTo(t, a, dir, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusBadGateway)
	}, nil)
	for a.LinkState() != Linked && t.Context().Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if err := a.Change("me", true, false, wire.Change{Folder: dir, What: wire.Link, To: wire.No}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-again:
	case <-time.After(5 * time.Second):
		t.Error("the app leaves the server with the old folders")
	}
}

// A folder that is not on the disk is told and never unlinked, and told again
// when it is back.
func TestAFolderThatIsNotOnTheDisk(t *testing.T) {
	a, home := newApp(t)
	dir, missing := folder(t, home, "work"), make(chan []string, 10)
	linkTo(t, a, dir, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }, missing)
	a.works.change("s1", func(w *work) { w.Folder = folder(t, dir, "shop") })
	hears := func(what string, want ...string) {
		t.Helper()
		select {
		case got := <-missing:
			if !slices.Equal(got, want) {
				t.Errorf("%s: %q", what, got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("nothing told: " + what)
		}
	}
	hears("at first")
	away := filepath.Join(home, "away")
	if err := os.Rename(dir, away); err != nil {
		t.Fatal(err)
	}
	a.tellMissing(t.Context(), false)
	hears("the disk is away", dir)
	if err := a.workable(dir); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Error(err)
	}
	if rights.Find(a.Config().Folders, dir) == nil {
		t.Error("unlinked by itself")
	}
	if err := os.Rename(away, dir); err != nil {
		t.Fatal(err)
	}
	a.tellMissing(t.Context(), false)
	hears("it is back")
	if err := os.Remove(filepath.Join(dir, "shop")); err != nil {
		t.Fatal(err)
	}
	a.tellMissing(t.Context(), false)
	hears("the folder of a session", filepath.Join(dir, "shop"))
	a.tellMissing(t.Context(), false)
	if len(missing) != 0 {
		t.Error("the same is told again")
	}
}

func TestAFolderWithASessionAtWorkStaysLinked(t *testing.T) {
	m := newMemoryTest(t, 16<<30)
	dir := m.Config().Folders[0].Path
	m.say(t.Context(), "session1", "think")
	m.until("it is at work", func() bool { return len(m.opt.Agent.Live()) == 1 && len(m.preparing()) == 0 })
	unlink := wire.Change{Folder: dir, What: wire.Link, To: wire.No}
	if err := m.ChangeHere(unlink); err == nil || rights.Find(m.Config().Folders, dir) == nil {
		t.Errorf("unlinked under a session at work: %v", err)
	}
	m.opt.Agent.Stop("session1")
	m.until("it stopped", func() bool { return len(m.opt.Agent.Live()) == 0 })
	if err := m.ChangeHere(unlink); err != nil || rights.Find(m.Config().Folders, dir) != nil {
		t.Errorf("at rest: %v", err)
	}
}

// A message that did not reach its agent yet is work too: it can wait for a
// person, or for the message before it.
func TestAMessageOnItsWayKeepsTheFolderLinked(t *testing.T) {
	for what, begin := range map[string]func(*memoryTest) (end func()){
		"it waits for a yes": func(m *memoryTest) func() {
			m.cfg.Folders[0].Who["default"] = wire.Rule{Use: wire.Asks}
			m.say(t.Context(), "session1", "think")
			m.until("the question", func() bool { return m.has("session1", wire.Ask) })
			return func() { m.halt("session1") }
		},
		"it waits for its turn": func(m *memoryTest) func() {
			before := make(chan struct{})
			m.works.inOrder("session1", func() { <-before })
			m.say(t.Context(), "session1", "think")
			return func() { m.halt("session1"); close(before) }
		},
	} {
		t.Run(what, func(t *testing.T) {
			m := newMemoryTest(t, 16<<30)
			end := begin(m)
			dir := m.Config().Folders[0].Path
			unlink := wire.Change{Folder: dir, What: wire.Link, To: wire.No}
			if err := m.ChangeHere(unlink); err == nil || rights.Find(m.Config().Folders, dir) == nil {
				t.Errorf("unlinked: %v", err)
			}
			if x := m.Contents(t.Context(), dir); !slices.Equal(x.Busy, []string{"session1"}) {
				t.Errorf("the window shows as busy: %q", x.Busy)
			}
			end()
			m.until("it ended", func() bool { return len(m.preparing())+len(m.opt.Agent.Live()) == 0 })
			if err := m.ChangeHere(unlink); err != nil {
				t.Errorf("at rest: %v", err)
			}
		})
	}
}

// Putting the setup back and choosing another work folder can take a folder
// away too.
func TestNoOtherWayTakesAFolderFromASessionAtWork(t *testing.T) {
	m := newMemoryTest(t, 16<<30)
	dir := m.Config().Folders[0].Path
	link := m.Config().Folders
	m.keep(func(c *Config) { c.Folders = nil })
	if err := m.replace("me", "", link, nil); err != nil {
		t.Fatal(err)
	}
	m.say(t.Context(), "session1", "think")
	m.until("it is at work", func() bool { return len(m.opt.Agent.Live()) == 1 })
	if err := m.Restore(m.History(1)[0].At); err == nil || rights.Find(m.Config().Folders, dir) == nil {
		t.Fatalf("put back: %v", err)
	}
	m.keep(func(c *Config) { c.Folders = rights.Clone(c.Folders); c.Folders[0].Root = true })
	if err := m.SetRoot(t.TempDir()); err == nil || rights.Find(m.Config().Folders, dir) == nil {
		t.Errorf("another work folder: %v", err)
	}
}

func TestAProposalToUnlinkWaitsForWork(t *testing.T) {
	m := newMemoryTest(t, 16<<30)
	dir, other := m.Config().Folders[0].Path, t.TempDir()
	m.cfg.Folders = append(m.cfg.Folders, wire.Folder{Path: other, Direct: true, Who: map[string]wire.Rule{"default": {}}})
	m.prepare(t.Context(), wire.Command{Session: "asker", Folder: other, Account: "default", Place: wire.Direct, Text: "think"}, agent.Job{Session: "asker", Folder: other, Account: m.cfg.Accounts[0]})
	m.until("the asker is at work", func() bool { return slices.Contains(m.opt.Agent.Live(), "asker") })
	input, _ := json.Marshal(map[string]any{"changes": []wire.Change{{Folder: dir, What: wire.Link, To: wire.No}}})
	propose := func() chan string {
		out := make(chan string, 1)
		go func() { text, _ := m.propose("asker", m.works.get("asker"), input); out <- text }()
		return out
	}
	refused := func(what string, out chan string) {
		t.Helper()
		select {
		case text := <-out:
			if !strings.Contains(text, "still at work") || rights.Find(m.Config().Folders, dir) == nil {
				t.Errorf("%s: %s", what, text)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s: a person is asked for what cannot be done", what)
		}
	}
	out := propose()
	m.until("the question", func() bool { return m.has("asker", wire.Ask) })
	m.say(t.Context(), "session1", "think")
	m.until("work began meanwhile", func() bool { return slices.Contains(m.opt.Agent.Live(), "session1") })
	for _, ev := range m.events("asker") {
		if ev.Kind == wire.Ask {
			m.opt.Agent.Answer("asker", ev.ID, true, true)
		}
	}
	refused("approved while a session works", out)
	if !t.Failed() {
		refused("proposed while a session works", propose())
	}
}

// A yes is for what the question showed, and for whether that gave more. If it does by then,
// the setup changed.
func TestAProposalThatGivesMoreByThen(t *testing.T) {
	for _, more := range []bool{false, true} {
		m := newMemoryTest(t, 16<<30)
		id, other := m.cfg.Accounts[0].ID, t.TempDir()
		outer := folder(t, t.TempDir(), "all")
		inner := folder(t, outer, "client")
		never := map[string]wire.Rule{id: {Use: wire.No, Write: wire.Yes, Run: wire.Yes, Net: wire.Asks, Push: wire.Asks}}
		m.cfg.Folders = append(m.cfg.Folders, wire.Folder{Path: other, Direct: true, Who: map[string]wire.Rule{id: {}}},
			wire.Folder{Path: outer, Direct: true, Who: never, Set: map[string][]string{id: {wire.Who}}}, wire.Folder{Path: inner, Direct: true, Who: never, Set: map[string][]string{id: {wire.Who}}})
		m.prepare(t.Context(), wire.Command{Session: "asker", Folder: other, Account: id, Place: wire.Direct, Text: "think"}, agent.Job{Session: "asker", Folder: other, Account: m.cfg.Accounts[0]})
		m.until("the asker is at work", func() bool { return slices.Contains(m.opt.Agent.Live(), "asker") })
		input, _ := json.Marshal(map[string]any{"changes": []wire.Change{{Folder: inner, What: wire.Link, To: wire.No}}})
		out := make(chan string, 1)
		go func() { text, _ := m.propose("asker", m.works.get("asker"), input); out <- text }()
		m.until("the question", func() bool { return m.has("asker", wire.Ask) })
		if more {
			let(t, m.App, wire.Change{Folder: outer, Account: id, What: wire.Who, To: wire.Yes})
		}
		for _, ev := range m.events("asker") {
			if ev.Kind == wire.Ask {
				if ev.Here {
					t.Error("at first it gives nobody more")
				}
				m.opt.Agent.Answer("asker", ev.ID, true, false)
			}
		}
		select {
		case text := <-out:
			if stays := rights.Find(m.Config().Folders, inner) != nil; stays != more || strings.Contains(text, "in the meantime") != more {
				t.Errorf("more %v: %s", more, text)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no answer")
		}
	}
}

func TestPuttingBackTheSetupKeepsAFolderWhoseDiskIsAway(t *testing.T) {
	a, home := newApp(t)
	disk, work := folder(t, home, "disk"), folder(t, home, "work")
	a.LinkFolder(disk)
	a.LinkFolder(work)
	if err := a.Change("me", true, false, wire.Change{Folder: work, Account: "c", What: wire.Net, To: wire.No}); err != nil {
		a.Change("me", true, false, wire.Change{Folder: work, What: wire.Direct, To: wire.Yes})
	}
	if err := os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	if err := a.Restore(a.History(1)[0].At); err != nil {
		t.Fatal(err)
	}
	if rights.Find(a.Config().Folders, disk) == nil || rights.Find(a.Config().Folders, work) == nil {
		t.Errorf("%+v", a.Config().Folders)
	}
	// One that was unlinked before its disk went does not come back unseen.
	a.Change("me", true, false, wire.Change{Folder: disk, What: wire.Link, To: wire.No})
	a.Restore(a.History(1)[0].At)
	if rights.Find(a.Config().Folders, disk) != nil {
		t.Error("a folder that nobody can look at was linked")
	}
}

// A session can be deleted on a phone while its computer is off. What it waited
// for then has no one to answer it, and may not hold the folder.
func TestADeletedSessionDoesNotHoldItsFolder(t *testing.T) {
	m := newMemoryTest(t, 16<<30)
	m.cfg.Folders[0].Who["default"] = wire.Rule{Use: wire.Asks}
	dir := m.Config().Folders[0].Path
	defer m.halt("session1") // so that a failure ends too
	m.say(t.Context(), "session1", "think")
	m.say(t.Context(), "session1", "think again")
	m.until("the question", func() bool { return m.has("session1", wire.Ask) })
	m.do(t.Context(), wire.Command{Type: wire.Forget, Session: "session1", ID: "session1"})
	for end := time.Now().Add(5 * time.Second); len(m.preparing()) > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("cleaning up waits for an answer that cannot come")
		}
	}
	if m.works.get("session1").Folder != "" || len(m.opt.Agent.Live()) != 0 {
		t.Error("the deleted session is still there")
	}
	if err := m.ChangeHere(wire.Change{Folder: dir, What: wire.Link, To: wire.No}); err != nil {
		t.Error(err)
	}
}
