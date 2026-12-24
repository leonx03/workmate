package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// Taking direct work away stops who is at work there, in the middle of a turn,
// and the same session goes on once it is allowed again.
func TestTakingAPlaceAwayStopsATurn(t *testing.T) {
	m := newMemoryTest(t, 64<<30)
	dir := m.cfg.Folders[0].Path
	inner, apart := folder(t, dir, "inner"), folder(t, dir, "apart")
	who := map[string]wire.Rule{"default": {}}
	m.keep(func(c *Config) {
		c.Folders = []wire.Folder{{Path: dir, Sandbox: true, Direct: true, Who: who}, {Path: apart, Sandbox: true, Direct: true, Who: who, Set: map[string][]string{"": {wire.Place, wire.Sandbox, wire.Direct}}}}
	})
	say := func(session, in, text string) {
		m.prepare(t.Context(), wire.Command{Session: session, Folder: in, Account: "default", Place: wire.Direct, Text: text},
			agent.Job{Session: session, Folder: in, Account: m.cfg.Accounts[0]})
	}
	at := map[string]string{"outer": dir, "follows": inner, "own": apart}
	for session, in := range at {
		say(session, in, "think")
	}
	m.until("all are at work", func() bool { return m.opt.Agent.Busy() == 3 && len(m.preparing()) == 0 })
	window := m.Window(Desktop{LoginURL: func() string { return "" }})
	for range 20 { // always in the same order, or the page thinks that something changed
		w := httptest.NewRecorder()
		window.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/app/status", nil))
		var status struct{ Working []string }
		json.Unmarshal(w.Body.Bytes(), &status)
		if !slices.Equal(status.Working, []string{"follows", "outer", "own"}) {
			t.Fatalf("at work: %q", status.Working)
		}
	}

	direct := func(to string) {
		t.Helper()
		if err := m.Change("me", true, false, wire.Change{Folder: dir, What: wire.Direct, To: to}); err != nil {
			t.Fatal(err)
		}
	}
	write := func(session string) string {
		return m.decide(session, agent.Action{What: wire.Write, Paths: []string{filepath.Join(at[session], "x.txt")}})
	}
	direct(wire.No)
	// At once, also before an agent is gone.
	if write("outer") != wire.No || write("follows") != wire.No || write("own") == wire.No {
		t.Error("the rights do not count at once, or for the wrong session")
	}
	m.until("two have stopped", func() bool { return m.has("outer", wire.Stopped) && m.has("follows", wire.Stopped) })
	if m.has("own", wire.Stopped) || !m.opt.Agent.Working("own") {
		t.Error("a folder with rules of its own was stopped too")
	}
	why := func(session string) (last string) {
		for _, ev := range m.events(session) {
			if ev.Kind == wire.Stopped {
				last = ev.Text
			}
		}
		return last
	}
	if !strings.Contains(why("outer"), "can go on once") {
		t.Errorf("it says: %s", why("outer"))
	}
	stops := func() (n int) {
		for _, ev := range m.events("outer") {
			if ev.Kind == wire.Stopped {
				n++
			}
		}
		return n
	}
	say("outer", dir, "hello")
	m.until("a message is refused", func() bool { return stops() == 2 })
	if m.has("outer", wire.Done) {
		t.Error("it went on without the right")
	}

	direct(wire.Yes)
	say("outer", dir, "hello")
	m.until("the same session goes on", func() bool { return m.has("outer", wire.Done) })
}
