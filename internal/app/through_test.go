package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/wire"
)

// through is what the window hears of the switch.
func throughIn(t *testing.T, a *App) (x *struct {
	Has, On bool
	Problem string
}) {
	t.Helper()
	b, err := json.Marshal(a.throughState())
	if err == nil {
		err = json.Unmarshal(b, &x)
	}
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// A build without the holder works, says that it has none, and cannot be switched on.
func TestAnAppWithoutAHolder(t *testing.T) {
	k := newKeeper(t)
	if code, text := press(k.app, http.MethodPost, "/app/through", map[string]bool{"on": true}); code/100 != 4 || !strings.Contains(text, "has no program that holds agents") {
		t.Errorf("%d %s", code, text)
	}
	if code, _ := press(k.app, http.MethodPost, "/app/through", "x"); code != http.StatusBadRequest {
		t.Errorf("nonsense: %d", code)
	}
	if x := throughIn(t, k.app); (x != nil) != agent.CanHold || x != nil && (x.Has || x.On) {
		t.Errorf("the window shows %+v", x)
	}

	// Also if it was switched on in another build. That one finds it on again later.
	k.stopApp()
	was := opened
	defer func() { opened = was }()
	opened = func(a *App) { a.cfg.Through = true; a.openThrough() }
	k.boot()
	k.begin("answer me")
	eventually(t, "it answers", func() bool { return k.count(wire.Done) == 1 })
	if x := throughIn(t, k.app); x != nil && (x.Has || !x.On || x.Problem != "") {
		t.Errorf("the window shows %+v", x)
	}
	if _, err := os.Stat(filepath.Join(k.dir, "app", holderDir)); err == nil {
		t.Error("there is a folder for the holder")
	}
	if code, text := press(k.app, http.MethodPost, "/app/through", map[string]bool{"on": false}); code != http.StatusNoContent || k.app.Config().Through {
		t.Errorf("it cannot be switched off: %d %s", code, text)
	}
}

// Only a person in the window of this computer switches it, not a phone, the server or a session.
func TestOnlyTheWindowSwitchesTheHolder(t *testing.T) {
	c := newKeeper(t)
	c.begin("answer me")
	c.app.opt.Holder = func() []byte { return []byte("made up") }
	c.app.openThrough()
	off := func(who string) {
		t.Helper()
		if c.app.Config().Through || c.app.through.on.Load() {
			t.Errorf("%s switched it on", who)
		}
	}
	for _, path := range []string{"/app/through", "/api/app/through", "/api/through"} {
		if code, _ := c.do(c.phone, http.MethodPost, path, map[string]bool{"on": true}, nil); code/100 != 4 {
			t.Errorf("a phone at %s: %d", path, code)
		}
	}
	off("a phone")
	for _, here := range []bool{false, true} {
		if err := c.app.Change("someone", here, false, wire.Change{Folder: filepath.Join(c.dir, "work"), Account: "c", What: "through", To: wire.Yes}); err == nil {
			t.Error("it is a right that can be changed")
		}
	}
	off("a change of the setup")
	if text, ok := c.app.propose(c.id, c.app.works.get(c.id), json.RawMessage(`{"reason":"x","changes":[{"what":"through","to":"yes"}]}`)); ok {
		t.Error("a session can propose it: " + text)
	}
	off("a session")
}
