package server

import (
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// An older app lets work begin in a folder that it holds before it knows what was taken away there. So
// while one does, nobody takes anything away there: not by the folder with the same name on another
// computer, and not with the folder around it. What does not reach that folder goes on.
func TestNothingIsTakenAwayWhereAnOlderAppHolds(t *testing.T) {
	for _, knows := range []bool{false, true} {
		m := newMoving(t)
		zero := int64(0)
		m.hello.Cut = &zero
		m.link()
		theirs := m.hello
		theirs.Folders = []string{"/w", shop}
		theirs.Rights = m.hello.Rights[:2]
		m.connect("old", "ko", theirs)
		m.must(wire.MoveAsk{Do: wire.MoveHold, ID: id1, From: shop, To: shopNow, Knows: knows})
		picks := map[string][]string{"c": {"big"}}
		for _, c := range []struct {
			name, path string
			body       map[string]any
			shut       bool // for an older app
		}{
			{"the folder itself", "/api/folders", map[string]any{"computer": m.pc, "folder": shop, "account": "c", "what": wire.Push, "to": wire.No}, true},
			{"by its new name", "/api/folders", map[string]any{"computer": m.pc, "folder": shopNow, "account": "c", "what": wire.Run, "to": wire.No}, true},
			{"in it", "/api/folders", map[string]any{"computer": m.pc, "folder": shop + "/deep", "account": "c", "what": wire.Run, "to": wire.No}, true},
			{"the same name on another computer", "/api/folders", map[string]any{"computer": m.old, "folder": shop, "account": "c", "what": wire.Net, "to": wire.No}, true},
			{"only on another computer", "/api/folders", map[string]any{"computer": m.old, "folder": shop, "what": wire.Link, "to": wire.No}, false},
			{"models with what is in it", "/api/folders/models", map[string]any{"computer": m.pc, "folder": "/w", "picks": picks, "inside": true}, true},
			{"the folder around it", "/api/folders", map[string]any{"computer": m.pc, "folder": "/w", "account": "c", "what": wire.Net, "to": wire.No}, false},
			{"models of the folder around it", "/api/folders/models", map[string]any{"computer": m.pc, "folder": "/w", "picks": picks}, false},
		} {
			was := m.srv.cuts.lastLocked()
			code, text := m.text("phone", "POST", c.path, c.body)
			if m.srv.picked = nil; knows || !c.shut { // else the next choice waits for this one
				if code != 204 || m.srv.cuts.lastLocked() == was {
					t.Errorf("knows %v, %s: %d %s", knows, c.name, code, text)
				}
				continue
			}
			if code != 409 || m.srv.cuts.lastLocked() != was {
				t.Errorf("%s: %d %s, and it was sent: %v", c.name, code, text, m.srv.cuts.lastLocked() != was)
				continue
			}
			for _, says := range []string{"Nothing was changed", "Try it again in a moment", "update Workmate on pc"} {
				if !strings.Contains(text, says) {
					t.Errorf("%s: a person reads %q", c.name, text)
				}
			}
		}
	}
}
