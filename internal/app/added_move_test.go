package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/git"
	"github.com/leonx03/workmate/internal/wire"
)

// inHalves brings the files of messages, and stops halfway in one as long as gate is there.
type inHalves struct {
	http.RoundTripper
	gate atomic.Pointer[fileGate]
}

type fileGate struct{ half, open chan struct{} }

func (s *inHalves) shut() *fileGate {
	g := &fileGate{half: make(chan struct{}), open: make(chan struct{})}
	s.gate.Store(g)
	return g
}

func (s *inHalves) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := s.RoundTripper.RoundTrip(r)
	if err == nil && r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/sessions/") && strings.Contains(r.URL.Path, "/files/") {
		if g := s.gate.Swap(nil); g != nil {
			first := io.LimitReader(resp.Body, 100_000)
			resp.Body = struct {
				io.Reader
				io.Closer
			}{io.MultiReader(first, closed{g}, resp.Body), resp.Body}
		}
	}
	return resp, err
}

// closed gives nothing, but only once its gate is open.
type closed struct{ *fileGate }

func (w closed) Read([]byte) (int, error) {
	close(w.half)
	<-w.open
	return 0, io.EOF
}

// brings has the phone send a file in two parts. The function sends the second one.
func (x *renaming) brings(name, text string) (id string, rest func()) {
	x.t.Helper()
	send := func(path, body string) (got struct {
		ID   string
		Done bool
	}) {
		x.t.Helper()
		r, err := http.NewRequest("POST", "http://workmate/api/added/parts"+path, strings.NewReader(body))
		ok(x.t, err)
		r.Header.Set("X-Workmate", "1")
		resp, err := x.phone.Do(r)
		ok(x.t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			x.t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
		}
		ok(x.t, json.Unmarshal(b, &got))
		return got
	}
	id = send("?"+url.Values{"name": {name}, "size": {fmt.Sprint(len(text))}}.Encode(), "").ID
	half := len(text) / 2
	send("/"+id+"?at=0", text[:half])
	return id, func() {
		x.t.Helper()
		if !send(fmt.Sprintf("/%s?at=%d", id, half), text[half:]).Done {
			x.t.Errorf("%s is not whole", name)
		}
	}
}

func (x *renaming) sendsWith(text string, files ...string) (int, string) {
	return x.do(x.phone, "POST", "/api/sessions/"+x.id+"/messages", map[string]any{"text": text, "files": files}, nil)
}

// A file that a person added to a message goes along with the folder of its session, by another name
// and to another place. One that is on its way meanwhile comes to where the folder is then, and the agent
// hears of no place that is gone.
func TestAddedFilesGoAlongWithAFolder(t *testing.T) {
	x := newRenaming(t)
	slow, was := &inHalves{RoundTripper: x.app.opt.Client.Transport}, x.before
	x.before = func(a *App) { was(a); a.opt.Client = &http.Client{Transport: slow} }
	x.again()
	texts := map[string]string{} // of each file that has to be there, by its place in the folder
	short, _ := ownBranch(x.id)
	at := func(id, name string) string { return filepath.Join(git.Dir, short+sharedExt, id, name) }
	all := func(when, top, not string) {
		t.Helper()
		for file, text := range texts {
			if b, err := os.ReadFile(filepath.Join(top, file)); err != nil || string(b) != text {
				t.Errorf("%s: %s has %d bytes, not %d: %v", when, file, len(b), len(text), err)
			}
			id := filepath.Base(filepath.Dir(file))
			if r, err := x.phone.Get("http://workmate/api/sessions/" + x.id + "/files/" + id); err != nil {
				t.Error(err)
			} else {
				b, _ := io.ReadAll(r.Body)
				if r.Body.Close(); len(b) != len(text) {
					t.Errorf("%s: a person gets %d of %s: %d bytes", when, r.StatusCode, file, len(b))
				}
			}
		}
		if half, _ := filepath.Glob(filepath.Join(top, git.Dir, short+sharedExt, "*", newFile)); len(half) > 0 {
			t.Errorf("%s: half files are left: %q", when, half)
		}
		if x.is(top, not); t.Failed() {
			t.FailNow()
		}
	}
	arrives := func(say, top, id, name string) {
		t.Helper()
		place := strings.ReplaceAll(filepath.Join(top, at(id, name)), "_", " ")
		eventually(t, "the agent has "+name, func() bool {
			return slices.ContainsFunc(x.heard(), func(s string) bool { return strings.Contains(s, say) && strings.Contains(s, place) })
		})
		eventually(t, "it is done", func() bool { return len(x.app.opt.Agent.Live()) == 0 && len(x.app.preparing()) == 0 })
	}

	// 1. As long as the app fetches one, the folder stays.
	large := strings.Repeat("large ", 200_000)
	first, rest := x.brings("large.txt", large)
	rest()
	g := slow.shut()
	if code, why := x.sendsWith("answer large (ends)", first); code != 204 {
		t.Fatal(code, why)
	}
	<-g.half
	if code, out := x.moves(); code != 409 || !slices.Contains(rows(out.ToMove), "session "+x.id) { // on Windows the half file is open too
		t.Errorf("a file is coming in: %d %q", code, rows(out.ToMove))
	}
	close(g.open)
	arrives("answer large", x.from, first, "large.txt")
	texts[at(first, "large.txt")] = large
	all("after the first", x.from, x.to)
	w := x.app.works.get(x.id)
	by := func(id, name, say string) wire.Command { // straight to the app, as if it was sent just before the hold
		return wire.Command{Type: wire.User, ID: "came-" + name, Session: x.id, Folder: w.Folder, Dir: w.Dir, Branch: w.Branch, Account: "c", Place: wire.Direct, Agent: "talk", Text: say,
			Files: []wire.File{{ID: id, Name: name, Size: int64(len(large))}}}
	}
	if !x.app.opt.Agent.Leave(t.Context(), x.id) { // so only the file is at work there
		t.Fatal("the agent stays")
	}
	g = slow.shut()
	x.app.moves.step = func(step string) error {
		if step == "held" {
			go x.app.do(t.Context(), by(first, "early.txt", "answer early (ends)"))
			<-g.half
		}
		return nil
	}
	if code, out := x.moves(); code != 409 || !slices.Contains(rows(out.ToMove), "session "+x.id) {
		t.Errorf("a file is coming in that the server did not count: %d %q", code, rows(out.ToMove))
	}
	close(g.open)
	arrives("answer early", x.from, first, "early.txt")
	texts[at(first, "early.txt")] = large
	all("after the early one", x.from, x.to)

	// 2. One comes to the server while the folder goes, and the app has a message with another one.
	second, rest := x.brings("second.txt", "the second one")
	x.app.moves.step = func(step string) error {
		if step == "marked" {
			rest()
			if code, why := x.sendsWith("answer second (ends)", second); code != 409 || !strings.Contains(why, "gets another place now") {
				t.Errorf("a message to a folder that goes: %d %s", code, why)
			}
			go x.app.do(t.Context(), by(first, "late.txt", "answer late (ends)"))
			eventually(t, "it is on its way", func() bool { return slices.Contains(x.app.preparing(), x.id) })
			time.Sleep(100 * time.Millisecond)
		}
		return nil
	}
	if code, out := x.moves(); code != 200 || !out.Done {
		t.Fatalf("%d %+v", code, out)
	}
	x.app.moves.step = nil
	arrives("answer late", x.to, first, "late.txt")
	texts[at(first, "late.txt")] = large
	x.settled()
	if code, why := x.sendsWith("answer second (ends)", second); code != 204 { // the page has it still, and does not bring it anew
		t.Fatal(code, why)
	}
	arrives("answer second", x.to, second, "second.txt")
	texts[at(second, "second.txt")] = "the second one"
	all("after it went", x.to, x.from)

	// 3. It is put back, and then it stops halfway more than once.
	if code, out := x.back(); code != 200 || !out.Done {
		t.Fatalf("back: %d %+v", code, out)
	}
	all("after it was put back", x.from, x.to)
	for _, step := range []string{"marked", "renamed", "works", "there"} {
		x.cuts(step)
		if code, _ := x.moves(); code == 200 {
			t.Fatalf("after %q it did not stop", step)
		}
		id, rest := x.brings(step+".txt", "of "+step)
		rest()
		if step == "renamed" { // and its disk is away for a while, so it waits
			x.stopApp()
			ok(t, os.Rename(x.to, x.to+"-away"))
			x.boot()
			eventually(t, "it is connected", func() bool { return x.app.LinkState() == Linked })
			if code, why := x.sendsWith("answer nothing (ends)", id); code != 409 || !strings.Contains(why, "gets another place now") {
				t.Errorf("a message to a folder that waits: %d %s", code, why)
			}
			if there(x.from) || there(x.to) {
				t.Error("something was made where the folder is not")
			}
			ok(t, os.Rename(x.to+"-away", x.to))
			x.settled()
		} else {
			x.again()
		}
		if there(x.to) {
			x.turnsRound()
		}
		all("after it stopped at "+step, x.from, x.to)
		if code, why := x.sendsWith("answer "+step+" (ends)", id); code != 204 {
			t.Fatal(code, why)
		}
		arrives("answer "+step, x.from, id, step+".txt")
		texts[at(id, step+".txt")] = "of " + step
	}
	all("in the end", x.from, x.to)
}
