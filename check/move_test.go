//go:build check

package check

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/wire"
)

// The name of a file with a conversation: of Claude Code, and of Codex.
var conversation = regexp.MustCompile(`^(rollout-.*-)?([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})\.jsonl$`)

// TestMove gives a folder another name between two messages, with the real agents and the
// model for tests behind them. A session in the folder itself and one in a copy of a
// repository both go on with the same conversation, and there is one file of each.
func TestMove(t *testing.T) {
	model := fakeModel(t, t.TempDir()) // before the home folder changes, as Go keeps its own things there
	home, err := os.MkdirTemp("", "workmate-check-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // last of all. On Windows something can still hold a file
		for range 20 {
			if os.RemoveAll(home) == nil {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
	})
	if home, err = filepath.EvalSymlinks(home); err != nil {
		t.Fatal(err)
	}
	gpt := openAI(t, model)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	r := &room{t: t, folder: filepath.Join(home, "code", "work")}
	from, to := r.folder, filepath.Join(home, "code", "other work")
	shop := filepath.Join(from, "shop")
	os.MkdirAll(shop, 0o700)
	r.git("init", "-q", "-b", "main", shop)
	if err := os.WriteFile(filepath.Join(shop, "shop.txt"), []byte("open\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.git("-C", shop, "add", "shop.txt")
	r.git("-C", shop, "-c", "user.name=me", "-c", "user.email=me@example.com", "commit", "-q", "-m", "first")

	own := agent.Account{ID: "own", Name: "Home", Kind: wire.Own, Dir: filepath.Join(home, "accounts", "own"), URL: model}
	os.MkdirAll(own.Dir, 0o700)
	r.link(home, []agent.Account{own, gpt}, app.Options{Agent: &agent.Host{}})
	if err := r.core.LinkFolder(from); err != nil {
		t.Fatal(err)
	}
	r.set("", wire.Direct, wire.Yes)

	// files are the conversations of an account, each with how often there is a file of it.
	files := func(dir string) map[string]int {
		out := map[string]int{}
		filepath.WalkDir(dir, func(path string, x os.DirEntry, err error) error {
			if err == nil && !x.IsDir() {
				if m := conversation.FindStringSubmatch(x.Name()); m != nil {
					out[m[2]]++
				}
			}
			return nil
		})
		return out
	}
	type one struct {
		*talk
		what, dir string
		copied    bool
	}
	var all []one
	for _, c := range []struct{ account, model, dir string }{{"own", "own-model", own.Dir}, {"openai", "gpt-6-sol", gpt.Dir}} {
		r.set(c.account, wire.Who, wire.Yes)
		for _, folder := range []string{from, shop} {
			var made struct{ ID string }
			code, why := 0, ""
			r.until("a session", func() bool {
				code, why = r.phone("POST", "/api/sessions", map[string]string{"computer": r.pc, "folder": folder, "account": c.account, "model": c.model, "place": wire.Direct, "text": "the word is quokka"}, &made)
				return code == 200
			})
			s := one{talk: &talk{room: r, id: made.ID}, what: c.account + " in " + filepath.Base(folder), dir: c.dir, copied: folder == shop}
			if said := s.rest(); !strings.Contains(said, "quokka") {
				t.Fatalf("%s: %q %s", s.what, said, why)
			}
			all = append(all, s)
		}
		if was := files(c.dir); len(was) != 2 {
			t.Fatalf("%s has these conversations: %v", c.account, was)
		}
	}
	before := map[string]map[string]int{own.Dir: files(own.Dir), gpt.Dir: files(gpt.Dir)}

	// On Linux Codex keeps an empty .git in the temporary folder while its sandbox runs, and
	// one that was stopped, as in the tests before this one, leaves it there. The app takes it
	// for a repository around the folder. This only removes an empty one.
	os.Remove(filepath.Join(filepath.Dir(home), ".git"))
	body, _ := json.Marshal(map[string]string{"path": from, "name": filepath.Base(to)})
	rec, began := httptest.NewRecorder(), time.Now()
	r.window.ServeHTTP(rec, httptest.NewRequest("POST", "/app/folder/move", bytes.NewReader(body)))
	var moved app.Moved
	if json.Unmarshal(rec.Body.Bytes(), &moved); rec.Code != 200 || !moved.Done || moved.Waits != "" || len(moved.Mends) > 0 {
		t.Fatalf("the move: %d %s", rec.Code, rec.Body)
	}
	t.Logf("the move took %v", time.Since(began).Round(time.Millisecond))
	if _, err := os.Stat(from); !os.IsNotExist(err) {
		t.Fatalf("the old place: %v", err)
	}

	for _, s := range all {
		i := slices.IndexFunc(r.seen().Sessions, func(x wire.Session) bool { return x.ID == s.id })
		if i < 0 {
			t.Fatalf("%s is gone", s.what)
		}
		x := r.seen().Sessions[i]
		want := to
		if s.copied {
			want = filepath.Join(to, "shop")
		}
		if x.Folder != want || (x.Branch != "") != s.copied {
			t.Errorf("%s is in %q, with the branch %q", s.what, x.Folder, x.Branch)
		}
		s.say("where?") // it hears the new place with this message, and only with this one
		if said := s.rest(); strings.Count(said, "gave the folder of this session another name or place") != 1 || !strings.Contains(said, "it is "+want+" now") || !strings.HasSuffix(said, "\n\nwhere?") {
			t.Errorf("%s hears: %q", s.what, said)
		}
		s.say("count: quok ka")
		if said := s.rest(); !strings.Contains(said, "That is there ") || strings.Contains(said, "That is there 0 times") {
			t.Errorf("%s does not go on with what was said: %q", s.what, said)
		}
	}
	if _, err := os.Stat(from); !os.IsNotExist(err) {
		t.Errorf("something is at the old place again: %v", err)
	}
	for dir, was := range before {
		is := files(dir)
		for id, n := range is {
			if was[id] != 1 || n != 1 {
				t.Errorf("the conversation %s has %d files, and %d before", id, n, was[id])
			}
		}
		if len(is) != len(was) {
			t.Errorf("there are other conversations: %v, and before %v", is, was)
		}
	}
}
