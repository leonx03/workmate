package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/rights"
	"github.com/leonx03/workmate/internal/wire"
)

// besideOthers does moves or back for a test whose parts go at the same time. Those are apps in
// one program, where git lets one folder go at a time, so on a busy computer it is refused before
// anything changed. Then it asks again, as a person would.
func (x *renaming) besideOthers(do func() (int, Moved)) (code int, out Moved) {
	x.t.Helper()
	eventually(x.t, "git is done with the folders of the others", func() bool {
		code, out = do()
		return !slices.ContainsFunc(out.InWay, func(h Hurdle) bool { return strings.Contains(h.Text, "still at work on a copy of a repository") })
	})
	return code, out
}

// A server that lost a move is asked to hold the folder once more. However that is cut off, the folder does
// not stay held, and what a phone took away meanwhile, by the old name, counts.
func TestAForgottenMoveAlwaysEnds(t *testing.T) {
	sideBySide(t)
	for _, back := range []bool{false, true} {
		for _, how := range []string{"the app closes while it waits", "the answer is lost", "it forgets that too", "another hold is in the way", "the computer is removed"} {
			t.Run(strings.ReplaceAll(how, " ", "-")+map[bool]string{true: "-back"}[back], func(t *testing.T) {
				t.Parallel()
				x := newRenaming(t)
				if back {
					if code, out := x.besideOthers(x.moves); code != 200 {
						t.Fatalf("%d %+v", code, out.InWay)
					}
					x.settled()
				}
				x.cuts("there")
				if back {
					x.besideOthers(x.back)
					x.turnsRound()
				} else if code, out := x.besideOthers(x.moves); len(out.InWay) > 0 {
					t.Fatalf("it is refused before it began: %d %+v", code, out.InWay)
				}
				going, is := x.app.moves.get()
				if !is || !going.There {
					t.Fatal("the test proves nothing")
				}
				x.stopApp()
				pc, file := x.state().Computers[0].ID, filepath.Join(x.network.dir, "moves.json")
				// forgets leaves only what is over, and puts something else there.
				forgets := func(more ...map[string]any) {
					b, err := os.ReadFile(file)
					ok(t, err)
					var all []map[string]any
					ok(t, json.Unmarshal(b, &all))
					all = slices.DeleteFunc(all, func(m map[string]any) bool { return m["held"] == true || m["from"] == x.from })
					b, _ = json.Marshal(append(all, more...))
					ok(t, os.WriteFile(file, b, 0o600))
					x.open()
				}
				if how == "another hold is in the way" {
					forgets(map[string]any{"id": "ofbefore", "computer": pc, "from": x.from, "to": x.to, "name": filepath.Base(x.from), "as": filepath.Base(x.to), "at": 1, "held": true, "knows": true})
				} else {
					forgets()
				}

				f := &flaky{}
				var once, taken atomic.Bool
				waits := make(chan func(), 1)
				x.less = true
				nowIs := func() string { now, _ := x.app.moves.get(); return now.ID }
				hook := func(do string, came bool) error {
					if do == wire.MoveHold && !came && !taken.Load() {
						a := x.app
						if how == "the app closes while it waits" {
							a.setup.Lock() // so that it does not get to it yet
						}
						code, _ := x.do(x.phone, "POST", "/api/folders", map[string]string{"computer": pc, "folder": x.from, "account": "c", "what": wire.Net, "to": wire.No}, nil)
						if taken.Store(code == 204); how == "the app closes while it waits" {
							if code == 204 {
								waits <- a.setup.Unlock
							} else { // the connection is not there yet
								a.setup.Unlock()
							}
						}
					}
					if !taken.Load() {
						return errors.New("not yet")
					}
					switch {
					case do == wire.MoveHold && came && (how == "the answer is lost" || how == "the computer is removed") && !once.Swap(true):
						if how == "the computer is removed" {
							ok(t, x.srv.Remove(pc))
						}
						return errors.New("the answer is lost")
					case do == wire.MoveDone && !came && how == "it forgets that too" && nowIs() != going.ID && !once.Swap(true):
						forgets()
						return errors.New("the server went away")
					}
					return nil
				}
				x.before = func(a *App) {
					a.update.times = quick
					x.by(f, func(do string, came bool) error {
						if do == wire.MoveDone && !taken.Load() { // the first one: it hears that the server knows nothing
							return nil
						}
						return hook(do, came)
					})
				}
				x.boot()
				if how == "the app closes while it waits" {
					opens := <-waits
					time.Sleep(100 * time.Millisecond)
					if x.app.moves.heldAt(x.to) == nil {
						t.Error("something can begin there")
					}
					time.AfterFunc(300*time.Millisecond, opens)
					x.stopApp()
					x.boot()
				}
				eventually(t, "it is over", func() bool { x.approveAll(); return taken.Load() && x.app.moves.heldAt(x.to) == nil })
				if r := rights.Find(x.app.Config().Folders, x.to); r == nil || r.Who["c"].Net != wire.No {
					t.Errorf("what was taken away does not count: %+v", r)
				}
				if how == "the answer is lost" || how == "it forgets that too" || how == "the computer is removed" {
					if !once.Load() {
						t.Error("the test proves nothing")
					}
				}
				x.settled()
				if how != "the computer is removed" { // its sessions are of the computer as it was
					x.is(x.to, x.from)
				}
				// The server knows the one that the list here has, so that can be put back.
				if went := x.app.Config().Went; !back {
					list := x.state().Moves
					if len(went) != 1 || len(list) != 1 || list[0].ID != went[0].ID || list[0].Held {
						t.Errorf("here is %+v, and there %+v", went, list)
					}
				} else if list := x.state().Moves; len(list) != 2 || list[1].Back != list[0].ID {
					t.Errorf("the server does not know what was put back: %+v", list)
				}
			})
		}
	}
}
