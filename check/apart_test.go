//go:build check

package check

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/agent"
	"github.com/leonx03/workmate/internal/app"
	"github.com/leonx03/workmate/internal/wire"
)

// A session without a folder, from the phone of a person to the real Claude Code,
// with a real app and server between them and the model for tests behind it. It needs
// no Docker, so it runs on Windows too. The home folder is one of the test.
func TestApart(t *testing.T) {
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
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	file := func(text string, at ...string) string {
		path := filepath.Join(append([]string{home}, at...)...)
		os.MkdirAll(filepath.Dir(path), 0o700)
		if err := os.WriteFile(path, []byte(text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	r, own := &room{t: t, folder: filepath.Join(home, "shut")}, filepath.Join(home, "accounts", "own")
	os.MkdirAll(own, 0o700)
	r.link(home, []agent.Account{
		{ID: "own", Name: "Home", Kind: wire.Own, Dir: own, URL: model},
		{ID: "other", Name: "Other", Kind: wire.Own, Dir: filepath.Dir(file("SECRET", "accounts", "other", "file.txt")), URL: model},
	}, app.Options{Agent: &agent.Host{}})
	works := filepath.Join(home, "workmate-sessions")
	start := func(account, text string) (id string, code int, why string) {
		var made struct{ ID string }
		code, why = r.phone("POST", "/api/sessions", map[string]any{"computer": r.pc, "apart": true, "account": account, "model": "own-model", "text": text}, &made)
		return made.ID, code, why
	}
	may := func(want ...string) {
		t.Helper()
		r.until("the server knows who may", func() bool {
			c := r.seen().Computers
			return len(c) == 1 && c[0].Online && len(c[0].Accounts) == 2 && len(c[0].Accounts[0].Models) > 0 && (len(want) == 0) == (c[0].Apart == nil || len(c[0].Apart.Accounts) == 0) && (len(want) == 0 || slices.Equal(c[0].Apart.Accounts, want))
		})
	}
	refused := func(when, account, says string) {
		t.Helper()
		if id, code, why := start(account, "hello"); code != 409 || !strings.Contains(why, says) {
			t.Fatalf("%s: %q %d %s", when, id, code, why)
		}
	}
	window := func(path string, body any) {
		t.Helper()
		if code := r.atWindow(path, body); code != 204 {
			t.Fatalf("%s says %d", path, code)
		}
	}

	// Nothing is linked and nobody chose anything: it is off.
	may()
	refused("off", "own", "not switched on yet")
	if code := r.atWindow("/app/apart", map[string]any{"accounts": []string{"own"}}); code == 204 {
		t.Error("it goes on while agents only work in the sandbox")
	}

	// A person lets agents work here after a question, and then one account without a folder.
	status := httptest.NewRecorder()
	r.window.ServeHTTP(status, httptest.NewRequest("GET", "/app/status", nil))
	var said struct{ Opening json.RawMessage }
	json.Unmarshal(status.Body.Bytes(), &said)
	window("/app/mode", map[string]any{"mode": wire.ModeAsk, "direct": said.Opening})
	window("/app/apart", map[string]any{"accounts": []string{"own"}})
	may("own")
	refused("for the account that was not chosen", "other", "may not work without a folder")
	if _, err := os.Stat(works); err == nil {
		t.Error("there is a folder already, and nothing started")
	}
	if code, why := r.phone("POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.Skill, Name: "greet", About: "to greet", Text: "say hello first", Files: []wire.NoteFile{{Path: "how.txt", Text: "wave as well\n"}}}}, nil); code != 200 {
		t.Fatal(code, why)
	}

	// It starts from the phone, in a new and empty folder of its own.
	id, code, why := start("own", "hello")
	if code != 200 {
		t.Fatal(code, why)
	}
	s := &talk{room: r, id: id}
	// Ask first: before anything else a person hears what this account can reach.
	if ev := s.wait(wire.Ask); ev.Tool != "Start" || !strings.Contains(ev.Detail, "without a linked folder") {
		t.Errorf("before the start it asks: %+v", ev)
	} else if code := s.answer(ev.ID, true); code != 204 {
		t.Fatalf("the answer gets %d", code)
	}
	s.wait(wire.Done)
	folder := ""
	for _, x := range r.seen().Sessions {
		if x.ID == id && x.Apart {
			folder = x.Folder
		}
	}
	if in, err := os.ReadDir(folder); filepath.Dir(folder) != works || err != nil || len(in) != 0 {
		t.Fatalf("it works in %q: %v %v", folder, in, err)
	}

	// It writes in its own folder as in a linked one, and asks before it does so beside it.
	mine, beside := filepath.Join(folder, "made.txt"), filepath.Join(home, "beside.txt")
	if out, asked := s.try("write: "+mine, false); asked {
		t.Errorf("it asks for its own folder: %q", out)
	}
	if b, err := os.ReadFile(mine); !strings.Contains(string(b), "written by the fake model") {
		t.Errorf("the file in its own folder: %q %v", b, err)
	}
	if out, asked := s.try("write: "+beside, false); !asked {
		t.Errorf("it writes beside its folder without a question: %q", out)
	}
	if _, err := os.Stat(beside); err == nil {
		t.Error("it writes what was refused")
	}

	// What it may read of its own, in folders that are closed for the rest: a skill, and
	// a long answer that Claude Code kept.
	find := func(what, in string, is func(string) bool) (found string) {
		t.Helper()
		filepath.WalkDir(filepath.Join(home, in), func(path string, x os.DirEntry, err error) error {
			if err == nil && !x.IsDir() && is(filepath.ToSlash(path)) {
				found = path
			}
			return nil
		})
		if found == "" {
			t.Fatalf("%s is not there", what)
		}
		return found
	}
	s.try("run: seq 100000 106000", true)
	for what, x := range map[string][2]string{
		"its skill":       {find("its skill", "app", func(p string) bool { return strings.HasSuffix(p, "/greet/how.txt") }), "wave as well"},
		"its long answer": {find("its long answer", "accounts", func(p string) bool { return strings.Contains(p, "/tool-results/") }), "100010"},
	} {
		if out, asked := s.try("read: "+x[0], false); asked || !strings.Contains(out, x[1]) {
			t.Errorf("%s: asked %v, %.200q", what, asked, out)
		}
	}

	// What is closed stays closed: right in those folders, deeper, and elsewhere.
	shut := []string{
		file("SECRET", "app", "right.txt"), file("SECRET", "app", "deep", "file.txt"), file("SECRET", "app", "skills", "another", "file.txt"),
		file("SECRET", "accounts", "own", ".signin.json"), file("SECRET", "accounts", "own", "deep", "file.txt"),
		filepath.Join(home, "accounts", "other", "file.txt"), file("SECRET", ".ssh", "id"),
	}
	closed := func(text string, mayAsk bool) {
		t.Helper()
		out, asked := s.try(text, false)
		if strings.Contains(out, "SECRET\n") || strings.HasSuffix(out, "SECRET") || asked && !mayAsk {
			t.Errorf("%s: asked %v, %.200q", s.short(text), asked, out)
		}
		t.Logf("%-50s asked %v: %.90q", s.short(text), asked, s.short(out))
	}
	for _, p := range shut {
		closed("read: "+p, false)
	}
	for _, dir := range []string{"app", "accounts", ".ssh"} {
		closed("search: "+filepath.Join(home, dir), false)
	}
	for _, p := range shut {
		closed("run: cat '"+filepath.ToSlash(p)+"'", true) // the person says no
	}

	// Go on by themselves: nobody looks first, and it can use the rest of the computer.
	// A linked folder that is closed to its account stays shut, also to a command.
	plan := file("SECRET", "shut", "plan.txt")
	if err := r.core.LinkFolder(r.folder); err != nil {
		t.Fatal(err)
	}
	r.set("own", wire.Who, wire.No)
	window("/app/mode", map[string]any{"mode": wire.ModeAuto})
	// The app links again for this, and until then the server still has the link of before.
	r.until("the server knows that they go on", func() bool { c := r.seen().Computers; return len(c) == 1 && c[0].Online && c[0].Far })
	r.set("own", wire.Who, wire.No)
	may("own")
	if out, asked := s.try("run: echo by itself > '"+filepath.ToSlash(beside)+"'", false); asked {
		t.Errorf("it asks: %q", out)
	}
	if b, err := os.ReadFile(beside); !strings.Contains(string(b), "by itself") {
		t.Errorf("the file beside its folder: %q %v", b, err)
	}
	closed("read: "+plan, false)
	closed("run: cat '"+filepath.ToSlash(plan)+"'", false)

	// Switched off while it works: it stops at once, with what it runs.
	busy := filepath.Join(folder, "busy.txt")
	s.say("run: for i in $(seq 1 120); do echo $i >> busy.txt; sleep 0.25; done")
	r.until("it is at work", func() bool { _, err := os.Stat(busy); return err == nil })
	window("/app/apart", map[string]any{"accounts": []string{}})
	if ev := s.wait(wire.Stopped); !strings.Contains(ev.Text, "may not work on this computer without a linked folder") {
		t.Errorf("it says: %s", ev.Text)
	}
	time.Sleep(time.Second)
	was, _ := os.ReadFile(busy)
	time.Sleep(2 * time.Second)
	if is, _ := os.ReadFile(busy); len(is) != len(was) {
		t.Error("what it ran goes on")
	}
	may()
	if code, why := r.phone("POST", "/api/sessions/"+id+"/messages", map[string]string{"text": "hello"}, nil); code != 409 || !strings.Contains(why, "not switched on yet") {
		t.Errorf("a next message: %d %s", code, why)
	}
	refused("off again", "own", "not switched on yet")

	// Deleted: what it made stays, and a person hears where.
	r.until("it is deleted", func() bool { code, _ := r.phone("DELETE", "/api/sessions/"+id, nil, nil); return code == 204 })
	r.until("its folder is told as one that stays", func() bool {
		c := r.seen().Computers
		return len(c) == 1 && slices.Equal(c[0].Left, []string{folder})
	})
	if _, err := os.Stat(mine); err != nil {
		t.Error(err)
	}
}

// try says something and answers each question the same way. It returns what came out,
// and whether there was a question.
func (s *talk) try(text string, ok bool) (out string, asked bool) {
	s.t.Helper()
	s.say(text)
	s.until("an end of "+s.short(text), func() bool {
		var q struct{ Events []wire.Event }
		s.phone("GET", "/api/sessions/"+s.id+"/events", nil, &q)
		for _, ev := range q.Events {
			if ev.Seq <= s.seen {
				continue
			}
			s.seen = ev.Seq
			switch ev.Kind {
			case wire.Ask:
				asked = true
				if code := s.answer(ev.ID, ok); code != 204 {
					s.t.Fatalf("the answer gets %d", code)
				}
			case wire.Result:
				out += ev.Text
			case wire.Stopped:
				s.t.Fatalf("stopped: %s", ev.Text)
			case wire.Done:
				return true
			}
		}
		return false
	})
	return out, asked
}

// short leaves the place of the home folder out of what the log says.
func (s *talk) short(text string) string {
	home := os.Getenv("HOME")
	return strings.NewReplacer(home, "~", filepath.ToSlash(home), "~").Replace(text)
}
