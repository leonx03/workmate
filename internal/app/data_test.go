package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// What is on disk only gets fields added. So after an update that failed, an older
// app opens what the newer one wrote. It may drop what it does not know.
func TestOpensWhatANewerVersionWrote(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"config.json": `{"server": "workmate", "name": "pc", "key": "k", "asking": true, "mode": "auto", "later": {"x": [1]},
			"accounts": [{"id": "c", "name": "Seat", "kind": "claude", "later": 1}],
			"folders": [{"path": "/x", "sandbox": true, "direct": true, "later": [], "who": {"c": {"write": "yes", "run": "ask", "net": "no", "push": "no", "later": "yes"}}}]}`,
		"work.json":    `{"s": {"folder": "/x", "later": {"x": 1}, "kept": [{"id": "q", "hash": "h", "later": true}]}}`,
		"outbox.jsonl": `{"session": "s", "later": 1, "event": {"kind": "text", "text": "hello", "later": {"x": 1}}}` + "\n",
		"servers.json": `{"o": {"pid": 0, "born": 0, "later": "x"}}`,
		"setup.jsonl":  `{"text": ["a change"], "before": [], "asking": true, "later": {"x": 1}}` + "\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a, err := Open(Options{Dir: dir, Agent: &agent.Host{}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	c := a.Config()
	if c.Name != "pc" || c.Key != "k" || c.Mode != wire.ModeAuto || len(c.Accounts) != 1 || len(c.Folders) != 1 {
		t.Fatalf("%+v", c)
	}
	if r := c.Folders[0].Who["c"]; r.Write != wire.Yes || r.Run != wire.Asks || r.Net != wire.No || r.Push != wire.No {
		t.Errorf("other rights: %+v", r)
	}
	if w := a.works.all["s"]; w == nil || w.Folder != "/x" || len(w.Kept) != 1 || w.Kept[0].Hash != "h" {
		t.Errorf("%+v", w)
	}
	if q := a.outbox.queue; len(q) != 1 || q[0].Event.Text != "hello" {
		t.Errorf("%+v", q)
	}
	if _, ok := a.runs.all["o"]; !ok {
		t.Error("it lost a server")
	}
	if h := a.History(5); len(h) != 1 || len(h[0].Text) != 1 {
		t.Errorf("%+v", h)
	}
}

// Only the update that parked all sessions may close the app.
func TestClosesOnlyForItsOwnUpdate(t *testing.T) {
	closed := make(chan bool, 4)
	a, err := Open(Options{Dir: t.TempDir(), Agent: &agent.Host{}, Close: func() { closed <- true }})
	if err != nil {
		t.Fatal(err)
	}
	defer a.outbox.file.Close()
	quit := wire.Pause{ID: "u", Do: wire.PauseQuit}
	a.pausing(t.Context(), quit) // no update
	for _, now := range []wire.Paused{{ID: "u", Phase: wire.UpdateHolding}, {ID: "other", Phase: wire.UpdateParked}} {
		a.update.now = &now
		a.pausing(t.Context(), quit)
	}
	select {
	case <-closed:
		t.Fatal("it closed while sessions can be at work")
	default:
	}
	a.update.now = &wire.Paused{ID: "u", Phase: wire.UpdateParked}
	a.pausing(t.Context(), quit)
	<-closed
}
