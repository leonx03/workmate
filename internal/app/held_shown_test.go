package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/wire"
)

// shownMove is what the page hears of a folder that is on its way.
func shownMove(t *testing.T, a *App) *Underway {
	t.Helper()
	var st struct{ Moving *Underway }
	if code, text := inWindow(a, "GET", "/app/status", nil, &st); code != 200 || !strings.Contains(text, `"moving":`) {
		t.Fatal(code, text)
	}
	return st.Moving
}

// The page hears of a folder that has its new name while the server does not know it, of one that nobody
// can find, and of one that stays while the app does not know what was taken away.
func TestThePageHearsOfAMove(t *testing.T) {
	x := newRenaming(t)
	if m := shownMove(t, x.app); m != nil {
		t.Errorf("without one it is %+v", m)
	}
	f, wait := &flaky{}, shiftWait
	t.Cleanup(func() { shiftWait = wait })
	lost := func(word string) {
		x.by(f, func(do string, came bool) error {
			if do == word {
				return errors.New("the server is away")
			}
			return nil
		})
	}
	lost(wire.MoveDone)
	x.moves()
	if m := shownMove(t, x.app); m == nil || m.From != x.from || m.To != x.to || !m.There || m.Stays || !strings.Contains(m.Why, "It waits for the server") {
		t.Errorf("at its new place it is %+v", m)
	}
	x.by(f, nil)
	x.settled()
	if m := shownMove(t, x.app); m != nil {
		t.Errorf("after it it is %+v", m)
	}

	// It stays, and the server does not hear that.
	x.turnsRound()
	lost(wire.MoveLetGo)
	shiftWait = 500 * time.Millisecond // it tries that for so long
	x.app.moves.step = func(at string) error {
		if at == "rules" {
			folder(t, x.to)
		}
		return nil
	}
	if code, out := x.moves(); code != 409 || out.Done {
		t.Fatalf("%d %+v", code, out)
	}
	if m := shownMove(t, x.app); m == nil || m.From != x.from || m.To != x.to || m.There || !m.Stays || !strings.Contains(m.Why, "It waits for the server") {
		t.Errorf("at its old place it is %+v", m)
	}
	x.app.moves.step = nil
	x.by(f, nil)
	eventually(t, "nothing waits any more", func() bool { return shownMove(t, x.app) == nil })
	ok(t, os.Remove(x.to))

	// The app stopped halfway, and somebody took the mark out.
	x.cuts("renamed")
	x.moves()
	x.stopApp()
	mark := filepath.Join(x.to, git.Dir, moveMark)
	b, err := os.ReadFile(mark)
	ok(t, err)
	ok(t, os.Remove(mark))
	x.boot()
	if m := shownMove(t, x.app); m == nil || m.From != x.from || m.To != x.to || m.There || m.Stays || !strings.Contains(m.Why, "not at its old place") {
		t.Errorf("at neither it is %+v", m)
	}
	ok(t, os.WriteFile(mark, b, 0o600))
	x.is(x.to, x.from)
}
