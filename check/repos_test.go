//go:build check

package check

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/github"
	"github.com/leonx03/workmate/internal/wire"
)

// A folder without git, with two repositories linked to it: a session gets a
// copy of both, the clones stay as they are, and it pushes the one it changed.
func TestRepos(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	r := &room{t: t, folder: filepath.Join(home, "all")}
	os.MkdirAll(r.folder, 0o700)
	os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[user]\n\tname = me\n\temail = me@example.com\n"), 0o600)
	first, web := filepath.Join(home, "first"), filepath.Join(home, "github.com", "me")
	r.git("init", "-q", "-b", "main", first)
	os.WriteFile(filepath.Join(first, "shop.txt"), []byte("open\n"), 0o600)
	r.git("-C", first, "add", ".")
	r.git("-C", first, "commit", "-q", "-m", "first")
	for _, n := range []string{"shop", "my.site"} {
		bare := filepath.Join(web, n+".git")
		r.git("init", "-q", "--bare", "-b", "main", bare)
		r.git("-C", first, "push", "-q", bare, "main")
	}
	r.model = fakeModel(t, r.folder)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { io.WriteString(w, `{"data":{}}`) }))
	defer api.Close()
	hub := &github.Client{URL: api.URL, Web: "file://" + filepath.Dir(web), Token: func(context.Context) (string, error) { return "made-up", nil }}
	r.link(home, []agent.Account{ownModels(t, r.model)}, app.Options{Agent: &agent.Host{}, GitHub: hub})
	if err := r.core.LinkFolder(r.folder); err != nil {
		t.Fatal(err)
	}
	r.set("", wire.Direct, wire.Yes)
	for _, n := range []string{"me/shop", "me/my.site"} {
		if err := r.core.Change("check", true, true, wire.Change{Folder: r.folder, What: wire.Repo, Repo: n, To: wire.Yes}); err != nil {
			t.Fatal(err)
		}
	}
	r.set("own", wire.Push, wire.Yes)
	if err := r.core.SetMode(wire.Auto); err != nil {
		t.Fatal(err)
	}

	s := r.begin("own", "own-model", "hello")
	s.wait(wire.Done)
	branch := "workmate/" + s.id[:8]
	if out := s.result("run: ls; cat */shop.txt; git -C shop branch --show-current"); !strings.HasPrefix(strings.TrimSpace(out), "my.site\nshop\nopen\nopen\n"+branch) {
		t.Errorf("%s", out)
	}
	s.result("run: cd my.site && echo new > new.txt && git add . && git commit -q -m new && echo ok")
	site := filepath.Join(r.folder, "my.site")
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
	t.Log("✓ a session has two repositories, and pushes the one it changed")
}
