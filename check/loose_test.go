//go:build check

package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// A folder without git: a session in the sandbox gets a copy of the files, and
// they only change in the folder after a yes.
func TestSandboxLoose(t *testing.T) {
	r := newRoom(t)
	home := filepath.Dir(filepath.Dir(r.folder))
	r.folder = filepath.Join(home, "papers")
	at := func(p string) string { return filepath.Join(r.folder, filepath.FromSlash(p)) }
	read := func(p string) string { b, _ := os.ReadFile(at(p)); return string(b) }
	for p, text := range map[string]string{"plan.txt": "one\r\n", "sub/old.txt": "old", "client/secret.txt": "ESCAPED", ".env": "ESCAPED", ".gitignore": ".env\n", "repo/x.txt": "ESCAPED"} {
		os.MkdirAll(filepath.Dir(at(p)), 0o700)
		os.WriteFile(at(p), []byte(text), 0o644)
	}
	r.git("init", "-q", at("repo"))
	os.Symlink(filepath.Join(home, "code"), at("link"))
	for _, d := range []string{r.folder, at("client")} {
		if err := r.core.LinkFolder(d); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.core.Change("check", true, true, wire.Change{Folder: at("client"), Account: "own", What: wire.Who, To: wire.No}); err != nil {
		t.Fatal(err)
	}
	s := r.begin("own", "own-model", "hello")
	s.wait(wire.Done)
	if out := s.result("run: pwd; find . -name .git -prune -o -type f -print | sort; cat client/* .env repo/* link/* '" + r.folder + "/plan.txt'; true"); !strings.HasPrefix(out, "/work/papers\n./.gitignore\n./plan.txt\n./sub/old.txt\n") || strings.Contains(out, "ESCAPED") {
		t.Errorf("%s", out)
	}
	put := func(ok bool) string {
		t.Helper()
		s.say(`call: put_back {"reason":"It is done."}`)
		ask := s.wait(wire.Ask)
		if !strings.Contains(ask.Detail, "plan.txt (changed)") || !strings.Contains(ask.Detail, "+two") || !strings.Contains(ask.Detail, "It is done.") {
			t.Errorf("%+v", ask)
		}
		if read("plan.txt") != "one\r\n" && read("plan.txt") != "mine\n" {
			t.Error("the folder changed before the answer")
		}
		s.answer(ask.ID, ok)
		out := s.wait(wire.Result).Text
		s.wait(wire.Done)
		return out
	}
	s.result("run: printf 'one\\r\\ntwo\\r\\n' > plan.txt; rm sub/old.txt; mkdir new; echo x > new/tool; chmod +x new/tool")
	if out := put(false); !strings.Contains(out, "did not allow") || read("plan.txt") != "one\r\n" || read("sub/old.txt") != "old" {
		t.Errorf("after a no: %s", out)
	}
	// The user changed the same file.
	os.WriteFile(at("plan.txt"), []byte("mine\n"), 0o644)
	if out := s.result("call: put_back {}"); !strings.Contains(out, "changed in the folder of the user too") || read("plan.txt") != "mine\n" {
		t.Errorf("over the work of the user: %s", out)
	}
	if out := s.result("run: cat /work/.folder/plan.txt && printf 'mine\\ntwo\\n' > plan.txt"); !strings.Contains(out, "mine") {
		t.Errorf("the agent does not get it: %s", out)
	}
	if out := put(true); !strings.Contains(out, "3 files changed") {
		t.Error(out)
	}
	if _, err := os.Stat(at("sub")); read("plan.txt") != "mine\ntwo\n" || read("new/tool") != "x\n" || err == nil {
		t.Errorf("the folder has %q %q %v", read("plan.txt"), read("new/tool"), err)
	}
	if st, err := os.Stat(at("new/tool")); err != nil || st.Mode()&0o100 == 0 {
		t.Errorf("%v %v", st, err)
	}
	if out := s.result("call: put_back {}"); !strings.Contains(out, "Nothing changed") {
		t.Error(out)
	}
	// Not out of the folder, not where the model may not be, and nothing that starts by itself.
	for _, do := range []string{"ln -s /etc bad", "mkdir -p client && echo x > client/secret.txt", "mkdir -p link && echo x > link/x", "echo x > 'a:b'", "mkdir -p repo && echo x > repo/x.txt", "git init -q inner && git -C inner -c user.name=x -c user.email=x@example.com commit -q --allow-empty -m x", "mkdir -p .workmate && echo x > .workmate/x"} {
		s.result("run: " + do + "; echo done")
		if out := s.result("call: put_back {}"); !strings.Contains(out, "Nothing was put back") {
			t.Errorf("%s: %s", do, out)
		}
		s.result("run: rm -rf bad client link 'a:b' repo inner .workmate; echo done")
	}
	if _, err := os.Stat(filepath.Join(home, "code", "x")); err == nil || read("client/secret.txt") != "ESCAPED" || read("repo/x.txt") != "ESCAPED" {
		t.Error("ESCAPED")
	}
	if _, err := os.Stat(at(".git")); err == nil {
		t.Error("the folder got a repository")
	}
	// What is not in the folder yet keeps the files of a deleted session.
	gone := func() bool {
		if code, why := s.phone("DELETE", "/api/sessions/"+s.id, nil, nil); code != 204 {
			t.Fatal(code, why)
		}
		r.until("it is forgotten", func() bool {
			b, err := os.ReadFile(filepath.Join(home, "app", "work.json"))
			return err == nil && !strings.Contains(string(b), s.id)
		})
		return !strings.Contains(r.docker("volume", "ls", "--quiet"), s.id)
	}
	s.result("run: echo later > later.txt")
	if gone() {
		t.Error("work that is not in the folder is gone")
	}
	s = r.begin("own", "own-model", "hello")
	s.wait(wire.Done)
	if !gone() {
		t.Error("the files of a session without work stay")
	}
	if _, err := os.Stat(filepath.Join(home, "app", "loose", s.id)); err == nil {
		t.Error("the copy beside the folder stays")
	}
	t.Log("✓ a folder without git: its files go in, and come back after a yes")
}
