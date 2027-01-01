package app

import (
	"context"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/desk"
	"github.com/leonx03/workmate/internal/wire"
)

// TestNothingHappensAfterAStop: from a Stop on a task counts no more, and its driver closes only
// a moment later. In that moment the model gets no picture, no new one is taken after a step, and
// no program comes to the front over the person who stopped it.
func TestNothingHappensAfterAStop(t *testing.T) {
	eachYes(t, true, func(t *testing.T, begins func(t *testing.T) *going) {
		for _, at := range []string{desk.Key, "picture"} {
			t.Run("during a "+at, func(t *testing.T) {
				g := begins(t)
				g.set(func() {
					g.at = func(do string) {
						if do == at && g.app.desks.detach(g.task, stoppedBy) { // the driver is still there
							g.set(func() { g.front = mailOpen })
						}
					}
				})
				r := g.hears(g.act(aKey))
				if r.OK || len(r.Image) != 0 || !strings.Contains(r.Text, stoppedBy) {
					t.Errorf("the model hears %+v", r)
				}
				g.set(func() {
					if g.front.ID != mailOpen.ID {
						t.Errorf("%s came to the front", g.front.Program.Name)
					}
					if want := map[string]int{desk.Key: 0, "picture": 1}[at]; g.shots != want {
						t.Errorf("%d pictures, want %d", g.shots, want)
					}
				})
				g.app.finishTask(g.task, wire.DeskEnded, "")
			})
		}
		t.Run("while it looks closer", func(t *testing.T) {
			g := begins(t)
			g.task.mu.Lock()
			g.task.driver = looksCloser{g.task.driver, func() { g.app.desks.detach(g.task, stoppedBy) }}
			g.task.mu.Unlock()
			out := make(chan agent.Reply, 1)
			go func() { out <- g.app.closer(g.task, 1, 1) }()
			if r := g.hears(out); r.OK || len(r.Image) != 0 || !strings.Contains(r.Text, stoppedBy) {
				t.Errorf("the model hears %+v", r)
			}
			g.app.finishTask(g.task, wire.DeskEnded, "")
		})
	})
}

// looksCloser is a driver during whose look at a part something happens.
type looksCloser struct {
	DeskDriver
	during func()
}

func (d looksCloser) Closer(context.Context, int, int) (desk.Picture, error) {
	d.during()
	return desk.Picture{JPEG: []byte("closer"), Width: 10, Height: 10, Bounds: desk.Rect{Width: 10, Height: 10}}, nil
}
