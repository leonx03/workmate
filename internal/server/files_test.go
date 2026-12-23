package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/files"
	"github.com/leonx03/workmate/internal/wire"
)

const png = "\x89PNG\r\n\x1a\nrest"

// bring sends a file as the page does.
func (n *net) bring(peer, key, name string, data io.Reader) (int, wire.File) {
	n.t.Helper()
	r, _ := http.NewRequest("POST", n.url+"/api/files?name="+url.QueryEscape(name), data)
	r.Host = "workmate"
	r.Header.Set("X-Peer", peer)
	r.Header.Set("X-Workmate", "1")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		n.t.Fatal(err)
	}
	defer resp.Body.Close()
	var f wire.File
	json.NewDecoder(resp.Body).Decode(&f)
	return resp.StatusCode, f
}

func (n *net) text(peer, method, path string, body any) (int, string) {
	resp := n.request(n.t.Context(), peer, "", method, path, body)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// stored counts the files on disk.
func (n *net) stored(under string) (count int) {
	filepath.WalkDir(filepath.Join(n.srv.shelf.dir, under), func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			count++
		}
		return nil
	})
	return count
}

func withFiles(t *testing.T) (n *net, pc string, hello wire.Hello) {
	n = newNet(t)
	pc = n.join("pc", "key")
	n.join("phone", "")
	n.join("tablet", "")
	return n, pc, wire.Hello{Files: true, Folders: []string{"/x"}, Accounts: []wire.Account{{ID: "a", Models: []wire.Model{{ID: "m", Name: "M"}, {ID: "blind", Name: "Blind", Images: wire.No}}}}}
}

func TestFilesWithAMessage(t *testing.T) {
	n, pc, hello := withFiles(t)
	cmds, _ := n.connect("pc", "key", hello)
	_, one := n.bring("phone", "", "../../a photo.png", strings.NewReader(png))
	_, two := n.bring("phone", "", "page.html", strings.NewReader("<script>alert(1)</script>"))
	if one.Name != "a photo.png" || one.Type != "image/png" || one.Size != int64(len(png)) || two.Type != "" {
		t.Fatalf("%+v %+v", one, two)
	}
	start := map[string]any{"computer": pc, "folder": "/x", "account": "a", "model": "m", "text": " ", "files": []string{one.ID, two.ID}}
	if code, why := n.text("phone", "POST", "/api/sessions", start); code != 200 {
		t.Fatal(code, why)
	}
	c := command(t, cmds)
	if len(c.Files) != 2 || c.Files[0] != one || c.Files[1] != two {
		t.Fatalf("%+v", c.Files)
	}
	s, _ := n.srv.store.Session(c.Session)
	if s.Title != "a photo.png, page.html" {
		t.Errorf("%q", s.Title)
	}
	evs, _ := n.srv.store.Events(c.Session, 0, 0, 10)
	if got := evs[1]; len(got.Files) != 2 || got.Files[0] != one {
		t.Errorf("the conversation does not show them: %+v", got)
	}
	if h := n.srv.store.History(c.Session, 100); !strings.Contains(h, "a photo.png") {
		t.Errorf("another model does not hear of them: %q", h)
	}

	// Both the app and another device can fetch them, and nothing runs as a page.
	for _, who := range [][2]string{{"pc", "key"}, {"tablet", ""}} {
		for f, want := range map[wire.File][2]string{one: {"image/png", png}, two: {"application/octet-stream", "<script>alert(1)</script>"}} {
			resp := n.request(t.Context(), who[0], who[1], "GET", "/api/sessions/"+c.Session+"/files/"+f.ID, nil)
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			h := resp.Header
			if resp.StatusCode != 200 || string(b) != want[1] || h.Get("Content-Type") != want[0] || !strings.HasPrefix(h.Get("Content-Disposition"), "attachment") ||
				h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") || h.Get("Cross-Origin-Resource-Policy") != "same-origin" || h.Get("Cache-Control") != "no-store" {
				t.Errorf("%s gets %s: %d %q %v", who[0], f.Name, resp.StatusCode, b, h)
			}
		}
	}

	// They go with the session.
	n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: c.Session, Event: wire.Event{Kind: wire.Got, ID: "user:" + c.ID, Src: "r", N: 1}}, {Session: c.Session, Event: wire.Event{Kind: wire.Done, Src: "r", N: 2}}})
	if n.stored("") != 2 {
		t.Error(n.stored(""))
	}
	if got := n.do("phone", "", "DELETE", "/api/sessions/"+c.Session, nil); got != 204 {
		t.Fatal(got)
	}
	if got := n.do("phone", "", "GET", "/api/sessions/"+c.Session+"/files/"+one.ID, nil); got != 404 || n.stored("") != 0 {
		t.Errorf("a deleted session keeps its files: %d, %d", got, n.stored(""))
	}
}

func TestFilesThatAreRefused(t *testing.T) {
	n, pc, hello := withFiles(t)
	cmds, cut := n.connect("pc", "key", hello)
	send := func(peer, model string, ids ...string) (int, string) {
		return n.text(peer, "POST", "/api/sessions", map[string]any{"computer": pc, "folder": "/x", "account": "a", "model": model, "text": "look", "files": ids})
	}

	// The size, also of a sender that does not say it.
	if code, _ := n.bring("phone", "", "big", io.MultiReader(io.LimitReader(zeros{}, files.MaxSize+1))); code != http.StatusRequestEntityTooLarge {
		t.Error("too large: ", code)
	}
	if n.stored("") != 0 {
		t.Error("what was refused stays on disk")
	}
	if code, f := n.bring("phone", "", "most", bytes.NewReader(make([]byte, files.MaxSize))); code != 200 || f.Size != files.MaxSize {
		t.Error("the largest that may: ", code)
	}

	// Devices that are not linked, and other websites.
	n.do("stranger", "", "GET", "/api/me", nil)
	if code, _ := n.bring("stranger", "", "x", strings.NewReader("x")); code != 403 {
		t.Error("a stranger adds a file: ", code)
	}
	r, _ := http.NewRequest("POST", n.url+"/api/files", strings.NewReader("x"))
	r.Host = "workmate"
	r.Header.Set("X-Peer", "phone")
	if resp, _ := http.DefaultClient.Do(r); resp.StatusCode != 403 {
		t.Error("another website adds a file: ", resp.StatusCode)
	}

	_, image := n.bring("phone", "", "i.png", strings.NewReader(png))
	_, text := n.bring("phone", "", "t.txt", strings.NewReader("text"))
	if code, _ := send("tablet", "m", text.ID); code != 400 {
		t.Error("the file of another device: ", code)
	}
	for _, id := range []string{"", "..", "../sessions", "new", strings.Repeat("a", 26)} {
		if code, _ := send("phone", "m", id); code != 400 {
			t.Errorf("a made-up file %q: %d", id, code)
		}
	}
	if code, _ := send("phone", "m", text.ID, text.ID); code != 400 {
		t.Error("one file twice: ", code)
	}
	if code, _ := send("phone", "m", make([]string, files.MaxCount+1)...); code != 400 {
		t.Error("too many: ", code)
	}
	if code, why := send("phone", "blind", image.ID); code != 400 || !strings.Contains(why, "Blind cannot see images") {
		t.Error("an image for a model that cannot see: ", code, why)
	}
	if code, why := send("phone", "blind", text.ID); code != 200 {
		t.Error("a text for that model: ", code, why)
	}
	c := command(t, cmds)
	if code, _ := send("phone", "m", text.ID); code != 400 {
		t.Error("a file that was sent already: ", code)
	}

	// A file belongs to one session, and nothing else can be fetched that way.
	send("phone", "m", image.ID)
	other := command(t, cmds)
	base := "/api/sessions/" + c.Session + "/files/"
	for _, p := range []string{base + image.ID, base + "..%2f" + other.Session + "%2f" + image.ID, base + "..%2f..%2fdevices.json", base + "..%5c..%5cdevices.json", base + "%2e%2e", "/api/sessions/new/files/" + image.ID, "/api/sessions/..%2fsessions/files/x"} {
		if code, b := n.text("phone", "GET", p, nil); code != 404 {
			t.Errorf("%s: %d %q", p, code, b)
		}
	}
	if got := n.do("stranger", "", "GET", base+text.ID, nil); got != 403 {
		t.Error("a stranger fetches a file: ", got)
	}

	// An older app would leave them out without a word.
	cut()
	hello.Files = false
	n.connect("pc", "key", hello)
	_, last := n.bring("phone", "", "t.txt", strings.NewReader("text"))
	if code, why := send("phone", "m", last.ID); code != 409 || !strings.Contains(why, "too old") {
		t.Error("an app that does not know files: ", code, why)
	}
	if code, why := send("phone", "m"); code != 200 {
		t.Error("and without files: ", code, why)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestFilesWithoutAMessageGo(t *testing.T) {
	n, _, _ := withFiles(t)
	_, first := n.bring("phone", "", "x", strings.NewReader("x"))
	for range maxUploads {
		n.bring("phone", "", "x", strings.NewReader("x"))
	}
	if _, ok := n.srv.shelf.waiting[first.ID]; ok || n.stored(newFiles) != maxUploads {
		t.Errorf("one device fills the disk: %d", n.stored(newFiles))
	}
	for id, x := range n.srv.shelf.waiting {
		x.at = x.at.Add(-waitTime - time.Second)
		n.srv.shelf.waiting[id] = x
	}
	n.bring("tablet", "", "x", strings.NewReader("x"))
	if got := n.stored(newFiles); got != 1 {
		t.Errorf("%d still wait", got)
	}
	// After a restart only the files of sessions are left.
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t"}, "hi", "me")
	for _, s := range []string{id, strings.Repeat("z", 26)} {
		os.MkdirAll(filepath.Join(n.srv.shelf.dir, s, "f"), 0o700)
		os.WriteFile(filepath.Join(n.srv.shelf.dir, s, "f", "x"), nil, 0o600)
	}
	if _, err := New(Options{Dir: filepath.Dir(n.srv.shelf.dir)}); err != nil {
		t.Fatal(err)
	}
	if n.stored("") != 1 || n.stored(id) != 1 {
		t.Errorf("%d left, of which %d of the session", n.stored(""), n.stored(id))
	}
}
