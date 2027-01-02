package server

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// What is on disk only gets fields added. So after an update that failed, an older
// server opens what the newer one wrote. It may drop what it does not know.
func TestOpensWhatANewerVersionWrote(t *testing.T) {
	dir := t.TempDir()
	s, err := New(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := s.store.Create(wire.Session{Title: "Title", Computer: "pc", Folder: "/x"}, "hello", "phone")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.Append(id, wire.Event{Kind: wire.Text, Text: "an answer"}, wire.Event{Kind: wire.Done}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	// Each line of the conversation gets a field that this version does not know.
	path := filepath.Join(dir, "sessions", id+".jsonl")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.ReplaceAll(append([]byte("\n"), b...), []byte("\n{"), []byte("\n"+`{"later":{"x":[1]},`))[1:]
	if n := bytes.Count(b, []byte("later")); n < 3 {
		t.Fatalf("%d lines", n)
	}
	files := map[string][]byte{
		path:                               b,
		filepath.Join(dir, "devices.json"): []byte(`[{"id": "d", "peer": "p", "key": "k", "name": "pc", "computer": true, "later": {"x": 1}}]`),
		filepath.Join(dir, "rooms.json"):   []byte(`{"m": {"limit": 5, "later": 1}}`),
		filepath.Join(dir, "starts.json"):  []byte(`{"/x": {"model": "m", "later": [1]}}`),
		filepath.Join(dir, "stops.json"):   []byte(`{"` + id + `": {"id": "s", "about": 5, "computer": "d", "later": 1}}`),
		filepath.Join(dir, "drives.json"):  []byte(`{"closed": {"d": {"C:": "almost"}}, "told": {"d": {"C:": "almost"}}, "later": {"x": 1}}`),
		filepath.Join(dir, "update.json"):  []byte(`{"id": "u", "computer": "d", "run": "r", "phase": "done", "steps": [], "later": {"x": 1}}`),
	}
	for name, text := range files {
		if err := os.WriteFile(name, text, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if s, err = New(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	evs, err := s.store.Events(id, 0, 0, 100)
	if err != nil || len(evs) < 3 {
		t.Fatalf("%d steps, %v", len(evs), err)
	}
	said := ""
	for _, ev := range evs {
		said += ev.Text + "\n"
	}
	if !bytes.Contains([]byte(said), []byte("hello")) || !bytes.Contains([]byte(said), []byte("an answer")) {
		t.Errorf("it lost what was said: %q", said)
	}
	if _, err := s.store.Append(id, wire.Event{Kind: wire.Text, Text: "more"}); err != nil {
		t.Errorf("the session does not go on: %v", err)
	}
	if d := s.devices.all["d"]; d == nil || d.Key != "k" || s.rooms.all["m"].Limit != 5 || s.starts.all["/x"].Model != "m" || s.updates.get().ID != "u" || s.desks.pressed[id].About != 5 || s.drives.kept.Closed["d"]["C:"] != wire.AlmostFull || s.drives.kept.Told["d"]["C:"] != wire.AlmostFull {
		t.Error("it lost something")
	}
}

// The app is only asked to close when its sessions are at a safe point, and only the
// start of it that the update is about.
func TestAsksTheAppToCloseOnlyWhenReady(t *testing.T) {
	n := newNet(t)
	n.join("pc", "key")
	r, _ := n.connect("pc", "key", wire.Hello{Run: "r1", Pauses: true})
	if err := n.srv.QuitApp(); err != ErrNotReady {
		t.Error(err)
	}
	if err := n.srv.Prepare(""); err != nil {
		t.Fatal(err)
	}
	p := until(t, r, wire.PauseGather)
	if err := n.srv.QuitApp(); err != ErrNotReady {
		t.Error(err)
	}
	x := n.srv.updates.get()
	x.Phase = wire.UpdateReady
	n.sets(x)
	if err := n.srv.QuitApp(); err != nil {
		t.Fatal(err)
	}
	if got := until(t, r, wire.PauseQuit); got.ID != p.ID {
		t.Errorf("another update: %+v", got)
	}
	// Whoever asks can tell two computers apart, also with one name.
	if s := n.srv.UpdateState(false); s.ComputerID == "" || s.ComputerID != x.Computer || len(s.Apps) != 1 || s.Apps[0].ID != x.Computer {
		t.Errorf("%+v", s)
	}
	x.Run = "r0"
	n.sets(x)
	if err := n.srv.QuitApp(); err != ErrNoComputer {
		t.Error(err)
	}
}
