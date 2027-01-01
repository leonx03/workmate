package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

const png = "\x89PNG\r\n\x1a\nrest"

// bring sends a file as the page does.
func (n *net) bring(peer, key, name string, data io.Reader) (int, wire.File) {
	n.t.Helper()
	r, _ := http.NewRequest("POST", n.url+"/api/added?name="+url.QueryEscape(name), data)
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
func (n *net) stored() (count int) {
	list, _ := os.ReadDir(n.srv.added.dir)
	for _, x := range list {
		if x.Name() != "list.json" {
			count++
		}
	}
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
	if h := n.srv.store.History(c.Session, 100, 10000); !strings.Contains(h, "a photo.png") {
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
	if n.stored() != 2 {
		t.Error(n.stored())
	}
	if got := n.do("phone", "", "DELETE", "/api/sessions/"+c.Session, nil); got != 204 {
		t.Fatal(got)
	}
	if got := n.do("phone", "", "GET", "/api/sessions/"+c.Session+"/files/"+one.ID, nil); got != 404 || n.stored() != 0 {
		t.Errorf("a deleted session keeps its files: %d, %d", got, n.stored())
	}
}

func TestFilesThatAreRefused(t *testing.T) {
	n, pc, hello := withFiles(t)
	cmds, cut := n.connect("pc", "key", hello)
	send := func(peer, model string, ids ...string) (int, string) {
		return n.text(peer, "POST", "/api/sessions", map[string]any{"computer": pc, "folder": "/x", "account": "a", "model": model, "text": "look", "files": ids})
	}

	// The size, also of a sender that does not say it.
	if code, _ := n.bring("phone", "", "big", io.MultiReader(io.LimitReader(zeros{}, wire.MaxAdded+1))); code != http.StatusRequestEntityTooLarge {
		t.Error("too large: ", code)
	}
	if n.stored() != 0 {
		t.Error("what was refused stays on disk")
	}
	if code, f := n.bring("phone", "", "most", bytes.NewReader(make([]byte, wire.MaxAdded))); code != 200 || f.Size != wire.MaxAdded {
		t.Error("the largest that may: ", code)
	}

	// Devices that are not linked, and other websites.
	n.do("stranger", "", "GET", "/api/me", nil)
	if code, _ := n.bring("stranger", "", "x", strings.NewReader("x")); code != 403 {
		t.Error("a stranger adds a file: ", code)
	}
	r, _ := http.NewRequest("POST", n.url+"/api/added", strings.NewReader("x"))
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
	for _, id := range []string{"", "..", "../sessions", "list.json", strings.Repeat("a", 26)} {
		if code, _ := send("phone", "m", id); code != 400 {
			t.Errorf("a made-up file %q: %d", id, code)
		}
	}
	if code, _ := send("phone", "m", text.ID, text.ID); code != 400 {
		t.Error("one file twice: ", code)
	}
	if code, _ := send("phone", "m", make([]string, wire.MostAdded+1)...); code != 400 {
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
	for range mostWaiting {
		n.bring("phone", "", "x", strings.NewReader("x"))
	}
	if _, ok := n.srv.added.get(first.ID); ok || n.stored() != mostWaiting {
		t.Errorf("one device fills the disk: %d", n.stored())
	}
	for i := range n.srv.added.list {
		n.srv.added.list[i].At -= waitTime.Milliseconds() + 1000
	}
	n.bring("tablet", "", "x", strings.NewReader("x"))
	if got := n.stored(); got != 1 {
		t.Errorf("%d still wait", got)
	}
	// Also if nobody adds another one. What a session has stays.
	_, sent := n.bring("tablet", "", "x", strings.NewReader("x"))
	if err := n.srv.added.give("s", []wire.File{sent}); err != nil {
		t.Fatal(err)
	}
	for i := range n.srv.added.list {
		n.srv.added.list[i].At -= waitTime.Milliseconds() + 1000
	}
	n.srv.added.old()
	if _, ok := n.srv.added.get(sent.ID); !ok || n.stored() != 1 {
		t.Errorf("%d left after the wait, that of the session: %v", n.stored(), ok)
	}
	// After a restart only the files of sessions are left, and those stay.
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t"}, "hi", "me")
	var ids []string
	for _, s := range []string{id, strings.Repeat("z", 26)} {
		_, x := n.bring("phone", "", "x", strings.NewReader("x"))
		if err := n.srv.added.give(s, []wire.File{x}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, x.ID)
	}
	n.srv.Close()
	again, err := New(Options{Dir: filepath.Dir(n.srv.added.dir)})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if _, ok := again.added.get(ids[0]); !ok || n.stored() != 1 {
		t.Errorf("%d left, that of the session: %v", n.stored(), ok)
	}
}

// Files of a message are nowhere among the shared files.
func TestAddedFilesAreNotShared(t *testing.T) {
	n, pc, hello := withFiles(t)
	cmds, _ := n.connect("pc", "key", hello)
	_, x := n.bring("phone", "", "page.html", strings.NewReader("<h1>hi</h1>"))
	n.text("phone", "POST", "/api/sessions", map[string]any{"computer": pc, "folder": "/x", "account": "a", "model": "m", "files": []string{x.ID}})
	c := command(t, cmds)
	for _, p := range []string{"/api/files/" + x.ID, "/api/files/" + x.ID + "/page"} {
		if code, _ := n.text("phone", "GET", p, nil); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
	if code := n.do("pc", "key", "GET", "/api/app/files/"+x.ID+"?session="+c.Session, nil); code == 200 {
		t.Error("a session takes it as a shared file")
	}
	if len(n.srv.files.all()) != 0 {
		t.Error("it is in the list of shared files")
	}
}

// A message with files that the computer did not get yet survives a restart.
func TestAddedFilesSurviveARestart(t *testing.T) {
	n, pc, hello := withFiles(t)
	_, cut := n.connect("pc", "key", hello)
	_, x := n.bring("phone", "", "i.png", strings.NewReader(png))
	if code, why := n.text("phone", "POST", "/api/sessions", map[string]any{"computer": pc, "folder": "/x", "account": "a", "model": "m", "files": []string{x.ID}}); code != 200 {
		t.Fatal(code, why)
	}
	cut()
	n.srv.Close()
	again, err := New(Options{Dir: filepath.Dir(n.srv.added.dir)})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	id := again.store.List()[0].ID
	left := again.store.Pending(id)
	if len(left) != 1 || len(left[0].Files) != 1 || left[0].Files[0] != x {
		t.Fatalf("%+v", left)
	}
	if kept, ok := again.added.get(x.ID); !ok || kept.Session != id {
		t.Errorf("%+v", kept)
	} else if b, _ := os.ReadFile(filepath.Join(again.added.dir, x.ID)); string(b) != png {
		t.Errorf("%q", b)
	}
}

func TestTidyName(t *testing.T) {
	for in, want := range map[string]string{
		"photo.png": "photo.png", "My notes (2).txt": "My notes (2).txt", "café.pdf": "café.pdf", ".env": "_.env",
		"../../etc/passwd": "passwd", `..\..\Startup\run.bat`: "run.bat", "/abs/x": "x", `C:\x\y.txt`: "y.txt", "C:evil": "C_evil",
		"": "file", ".": "file", "..": "file", "/": "file", "...": "file", "a/..": "file", " . ": "file",
		"CON": "_CON", "nul.txt": "_nul.txt", "COM¹": "_COM¹", "lpt³.txt": "_lpt³.txt", "conin$": "_conin$", "CONOUT$.log": "_CONOUT$.log", "con .txt": "_con .txt", "comma.txt": "comma.txt", "x.txt:stream": "x.txt_stream", "x.txt. .": "x.txt",
		"a\x00b\nc.txt": "abc.txt", "gpj\u202e.exe": "gpj.exe", "bad\xff.txt": "bad.txt",
	} {
		if got := tidyName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	for _, long := range []string{strings.Repeat("é", 300) + ".jpeg", strings.Repeat("a", 300), "x." + strings.Repeat("b", 300), strings.Repeat(" .", 99) + "z", ".com1." + strings.Repeat("c", 300)} {
		if got := tidyName(long); goodName(got) != nil || !filepath.IsLocal(got) {
			t.Errorf("%q", got)
		}
	}
	if got := tidyName(strings.Repeat("a", 300) + ".jpeg"); !strings.HasSuffix(got, "a.jpeg") {
		t.Errorf("without its ending: %q", got)
	}
}

// The same message can come twice at once. The first gives the file to the session, and the other
// one is stored with it. What the first then does with its file must not take it from that message.
func TestTheSameMessageTwiceKeepsItsFile(t *testing.T) {
	n, pc, hello := withFiles(t)
	cmds, _ := n.connect("pc", "key", hello)
	if code, why := n.text("phone", "POST", "/api/sessions", map[string]any{"computer": pc, "folder": "/x", "account": "a", "model": "m", "text": "go"}); code != 200 {
		t.Fatal(code, why)
	}
	id := command(t, cmds).Session
	phone := caller{}
	brings := func() wire.File {
		t.Helper()
		_, sent := n.bring("phone", "", "a.txt", strings.NewReader("hello"))
		x, ok := n.srv.added.get(sent.ID)
		if !ok {
			t.Fatal("it did not come")
		}
		phone.id = x.Device
		if err := n.srv.added.give(id, []wire.File{x}); err != nil { // as the first request does
			t.Fatal(err)
		}
		return x
	}
	says := func(name string, x wire.File) (int, string) {
		return n.text("phone", "POST", "/api/sessions/"+id+"/messages", map[string]any{"id": name, "text": "look", "files": []string{x.ID}})
	}
	for name, ends := range map[string]func([]wire.File){
		"twiceone": func(list []wire.File) { n.srv.dropFiles(id, list) },
		"twicetwo": func(list []wire.File) { n.srv.backFiles(phone, id, list) },
	} {
		x := brings()
		if code, why := says(name, x); code != 204 {
			t.Fatal(code, why)
		}
		ends([]wire.File{x})
		if now, ok := n.srv.added.get(x.ID); !ok || now.Session != id {
			t.Errorf("%s: a stored message lost its file: %+v", name, now)
		}
	}

	// One that no message names goes, or waits again.
	x := brings()
	n.srv.dropFiles(id, []wire.File{x})
	if _, ok := n.srv.added.get(x.ID); ok {
		t.Error("nobody needs it, and it stays")
	}

	// The first is refused and takes its file back while the other one is about to be stored.
	x = brings()
	n.srv.choosing.Lock()
	type answer struct {
		code int
		why  string
	}
	over := make(chan answer, 1)
	go func() { code, why := says("twicethree", x); over <- answer{code, why} }()
	// It took the file by then: it stands at choosing itself, and not somewhere before that.
	all, atLock := make([]byte, 4<<20), regexp.MustCompile(`sync\.\(\*Mutex\)\.Lock\(.*\n.*\n.*\(\*Server\)\.message\.func`)
	waits := func() bool { return atLock.Match(all[:runtime.Stack(all, true)]) }
	for end := time.Now().Add(inTime); !waits(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			n.srv.choosing.Unlock()
			t.Fatal("the other one does not come")
		}
	}
	err := n.srv.added.back(phone.id, []wire.File{x})
	n.srv.choosing.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := <-over; got.code != 400 || !strings.Contains(got.why, "is not on the server any more") {
		t.Errorf("a message is stored without its file: %+v", got)
	}
	if now, ok := n.srv.added.get(x.ID); !ok || now.Session != "" {
		t.Errorf("it cannot be sent again: %+v", now)
	}
}
