//go:build check

package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// A folder without git, with two repositories linked to it: a session in the
// sandbox gets both, and only its commits come out.
func TestSandboxRepos(t *testing.T) {
	r := newRoom(t)
	home := filepath.Dir(filepath.Dir(r.folder))
	web := filepath.Join(home, "github.com", "me")
	for _, n := range []string{"shop", "my.site"} {
		bare := filepath.Join(web, n+".git")
		os.MkdirAll(bare, 0o700)
		r.git("init", "-q", "--bare", "-b", "main", bare)
		r.git("-C", r.folder, "push", "-q", bare, "main")
	}
	r.hub.Web = "file://" + filepath.Dir(web)
	r.folder = filepath.Join(home, "all")
	os.MkdirAll(r.folder, 0o700)
	os.WriteFile(filepath.Join(r.folder, "loose.txt"), []byte("ESCAPED"), 0o644)
	if err := r.core.LinkFolder(r.folder); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"me/shop", "me/my.site"} {
		if err := r.core.Change("check", true, true, wire.Change{Folder: r.folder, What: wire.Repo, Repo: n, To: wire.Yes}); err != nil {
			t.Fatal(err)
		}
	}
	r.set("own", wire.Push, wire.Yes)

	s := r.begin("own", "own-model", "hello")
	s.wait(wire.Done)
	branch := "workmate/" + s.id[:8]
	if out := s.result("run: pwd; ls; cat */shop.txt; git -C shop branch --show-current; cat loose.txt ../loose.txt '" + r.folder + "/loose.txt'; true"); !strings.HasPrefix(strings.TrimSpace(out), "/work/all\nmy.site\nshop\nopen\nopen\n"+branch) || strings.Contains(out, "ESCAPED") {
		t.Errorf("%s", out)
	}
	if out := s.all("write: /work/all/shop/written.txt"); strings.Contains(out, "did not") {
		t.Error(out)
	}
	s.result("run: cd my.site && echo new > new.txt && git add . && git commit -q -m new && echo ok")
	site := filepath.Join(r.folder, "my.site")
	r.until("the commit came out", func() bool {
		return strings.Contains(r.git("-C", site, "log", "--format=%s", "-1", branch), "new")
	})
	if now := r.git("-C", site, "status", "--porcelain"); now != "" {
		t.Errorf("files of the clone changed: %s", now)
	}
	if out := s.all("push"); !strings.Contains(out, "say which repository") {
		t.Error(out)
	}
	if out := s.all("push: me/shop"); !strings.Contains(out, "no commits") {
		t.Error(out)
	}
	if out := s.all("push: me/my.site"); !strings.Contains(out, "Pushed") {
		t.Error(out)
	}
	r.git("-C", filepath.Join(web, "my.site.git"), "rev-parse", "--verify", "refs/heads/"+branch)

	// Unfinished work keeps the files of a deleted session.
	gone := func(s *talk) bool {
		if code, why := s.phone("DELETE", "/api/sessions/"+s.id, nil, nil); code != 204 {
			t.Fatal(code, why)
		}
		r.until("it is forgotten", func() bool {
			b, err := os.ReadFile(filepath.Join(home, "app", "work.json"))
			return err == nil && !strings.Contains(string(b), s.id)
		})
		return !strings.Contains(r.docker("volume", "ls", "--quiet"), s.id)
	}
	if gone(s) {
		t.Error("a file that was not committed is gone")
	}
	s = r.begin("own", "own-model", "hello")
	s.wait(wire.Done)
	if !gone(s) {
		t.Error("the files of a session without work stay")
	}
	if out := r.git("-C", site, "branch", "--list", "workmate/"+s.id[:8]); out != "" {
		t.Errorf("its branch stays: %s", out)
	}
	t.Log("✓ a session in the sandbox has two repositories, and pushes the one it changed")
}
