//go:build check

package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// A coordinator of a folder that only holds projects: it has no git itself, and
// its work is in the repositories in it.
func TestSandboxSupervises(t *testing.T) {
	r := newRoom(t)
	shop := r.folder
	r.folder = filepath.Dir(shop)
	if err := r.core.LinkFolder(r.folder); err != nil {
		t.Fatal(err)
	}
	var made struct{ ID string }
	r.until("a coordinator", func() bool {
		code, _ := r.phone("POST", "/api/sessions", map[string]string{"computer": r.pc, "folder": r.folder, "account": "own", "model": "own-model", "role": wire.Coordinator, "place": wire.Sandbox, "text": "hello"}, &made)
		return code == 200
	})
	boss := &talk{room: r, id: made.ID}
	boss.wait(wire.Done)
	if out := boss.result("run: pwd; ls -a"); !strings.HasPrefix(out, "/work/code\n") || strings.Contains(out, "shop") {
		t.Errorf("it sees %s", out)
	}
	out := boss.result(`call: start_session {"folder":"` + shop + `","title":"The shop","task":"run: pwd; cat shop.txt"}`)
	id := strings.TrimSuffix(strings.Fields(strings.TrimPrefix(out, "Started as "))[0], ".")
	thread := &talk{room: r, id: id}
	if ev := thread.wait(wire.Result); !strings.Contains(ev.Text, "/work/shop\nopen") {
		t.Errorf("the thread: %+v, from %s", ev, out)
	}
	if _, err := os.Stat(filepath.Join(r.folder, ".git")); err == nil {
		t.Error("the folder got a repository")
	}
	t.Log("✓ a coordinator in a folder without git starts work in a repository in it")
}
