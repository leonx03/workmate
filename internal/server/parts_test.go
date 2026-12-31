package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	network "net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// parts is a request of the page about a file in parts.
func (n *net) parts(peer, method, path string, body io.Reader) (int, wire.Part, string) {
	n.t.Helper()
	r, _ := http.NewRequest(method, n.url+"/api/added/parts"+path, body)
	r.Host = "workmate"
	r.Header.Set("X-Peer", peer)
	r.Header.Set("X-Workmate", "1")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		n.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var p wire.Part
	json.Unmarshal(b, &p)
	return resp.StatusCode, p, strings.TrimSpace(string(b))
}

func (n *net) begins(peer, name string, size int64) string {
	n.t.Helper()
	code, p, why := n.parts(peer, "POST", fmt.Sprintf("?name=%s&size=%d", url.QueryEscape(name), size), nil)
	if code != 200 {
		n.t.Fatal(code, why)
	}
	return p.ID
}

func (n *net) adds(peer, id string, at int64, data string) (int, wire.Part, string) {
	n.t.Helper()
	return n.parts(peer, "POST", fmt.Sprintf("/%s?at=%d", id, at), strings.NewReader(data))
}

func TestAFileInParts(t *testing.T) {
	n, pc, hello := withFiles(t)
	hello.AnyFiles = true
	cmds, _ := n.connect("pc", "key", hello)
	id := n.begins("phone", "../a photo.png", int64(len(png)))
	start := func(ids ...string) (int, string) {
		return n.text("phone", "POST", "/api/sessions", map[string]any{"computer": pc, "folder": "/x", "account": "a", "model": "m", "text": "look", "files": ids})
	}
	if code, p, _ := n.adds("phone", id, 0, png[:5]); code != 200 || p.Got != 5 || p.Done {
		t.Fatal(code, p)
	}
	if code, _ := start(id); code != 400 {
		t.Error("half a file goes with a message: ", code)
	}
	for _, at := range []int64{0, 4, 6, -1} {
		if code, _, _ := n.adds("phone", id, at, "x"); code != http.StatusConflict {
			t.Errorf("a part from byte %d: %d", at, code)
		}
	}
	for _, method := range []string{"GET", "POST", "DELETE"} { // that of another device
		if code, _, _ := n.parts("tablet", method, "/"+id+"?at=5", nil); method != "DELETE" && code != 404 {
			t.Errorf("%s by another device: %d", method, code)
		}
	}
	if code, p, _ := n.parts("phone", "GET", "/"+id, nil); code != 200 || p.Got != 5 {
		t.Fatal("how far it is: ", code, p)
	}
	if code, p, _ := n.adds("phone", id, 5, png[5:]); code != 200 || !p.Done {
		t.Fatal(code, p)
	}
	// The answer to the last part can get lost.
	if code, p, _ := n.parts("phone", "GET", "/"+id, nil); code != 200 || !p.Done || p.Got != int64(len(png)) {
		t.Error(code, p)
	}
	if code, why := start(id); code != 200 {
		t.Fatal(code, why)
	}
	c := command(t, cmds)
	if len(c.Files) != 1 || c.Files[0] != (wire.File{ID: id, Name: "a photo.png", Size: int64(len(png)), Type: "image/png"}) {
		t.Fatalf("%+v", c.Files)
	}
	if b, _ := os.ReadFile(filepath.Join(n.srv.added.dir, id)); string(b) != png {
		t.Errorf("%q", b)
	}
	if n.parts("phone", "DELETE", "/"+id, nil); n.stored() != 1 {
		t.Error("a file of a message can be taken away")
	}
	// A message that was taken back can go again with the file that the session has. No other session can use it.
	n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: c.Session, Event: wire.Event{Kind: wire.Got, ID: "user:" + c.ID, Src: "r", N: 1}}, {Session: c.Session, Event: wire.Event{Kind: wire.Done, Src: "r", N: 2}}})
	if code, why := n.text("phone", "POST", "/api/sessions/"+c.Session+"/messages", map[string]any{"text": "again", "files": []string{id}}); code != 204 {
		t.Fatal(code, why)
	}
	if c := command(t, cmds); len(c.Files) != 1 || c.Files[0].ID != id || n.stored() != 1 {
		t.Errorf("%+v", c.Files)
	}
	if code, _ := start(id); code != 400 {
		t.Error("another session takes it: ", code)
	}

	empty := n.begins("phone", "empty", 0)
	if code, p, _ := n.adds("phone", empty, 0, ""); code != 200 || !p.Done {
		t.Error("an empty file: ", code, p)
	}
}

func TestWhoAddsFilesOfAnySize(t *testing.T) {
	n, pc, hello := withFiles(t)
	hello.Addrs = []string{"addr-of-beside"}
	cmds, cut := n.connect("pc", "key", hello)
	n.join("beside", "") // a browser on the computer that runs agents
	if code, _, why := n.parts("beside", "POST", "?name=x&size=1", nil); code != 403 || !strings.Contains(why, "use the Workmate window") {
		t.Error("a browser beside agents: ", code, why)
	}
	n.do("stranger", "", "GET", "/api/me", nil)
	if code, _, _ := n.parts("stranger", "POST", "?name=x&size=1", nil); code != 403 {
		t.Error("a stranger: ", code)
	}
	for _, size := range []string{"", "-1", "x"} {
		if code, _, _ := n.parts("phone", "POST", "?name=x&size="+size, nil); code != 400 {
			t.Errorf("the size %q: %d", size, code)
		}
	}
	// The limits of that browser are as they were, also with a file above them on the server.
	n.srv.added.list = append(n.srv.added.list, wire.File{ID: "huge", Name: "huge", Size: 50 << 30, Session: "s"})
	ids := []string{}
	for range wire.MostAdded + 1 {
		code, f := n.bring("beside", "", "x", strings.NewReader("x"))
		if code != 200 {
			t.Fatal(code)
		}
		ids = append(ids, f.ID)
	}
	send := func(peer string, ids ...string) (int, string) {
		return n.text(peer, "POST", "/api/sessions", map[string]any{"computer": pc, "folder": "/x", "account": "a", "model": "m", "text": "look", "files": ids})
	}
	if code, why := send("beside", ids...); code != 400 || !strings.Contains(why, "at most 10") {
		t.Error("too many of that browser: ", code, why)
	}

	// An app from before this gets no message that it would refuse.
	ids = nil
	for range wire.MostAdded + 1 {
		_, f := n.bring("phone", "", "x", strings.NewReader("x"))
		ids = append(ids, f.ID)
	}
	if code, why := send("phone", ids...); code != 409 || !strings.Contains(why, "too old for files above 10 MB") {
		t.Error("an older app, many files: ", code, why)
	}
	n.srv.added.list[len(n.srv.added.list)-1].Size = wire.MaxAdded + 1
	if code, why := send("phone", ids[len(ids)-1]); code != 409 || !strings.Contains(why, "too old for files above 10 MB") {
		t.Error("an older app, a large file: ", code, why)
	}
	cut()
	hello.AnyFiles = true
	cmds, _ = n.connect("pc", "key", hello)
	if code, why := send("phone", ids...); code != 200 {
		t.Fatal(code, why)
	}
	if c := command(t, cmds); len(c.Files) != wire.MostAdded+1 {
		t.Errorf("%d files", len(c.Files))
	}
}

// A connection that breaks or hangs in the middle of a part costs nothing of what came.
func TestAPartThatBreaksOff(t *testing.T) {
	n, _, _ := withFiles(t)
	id := n.begins("phone", "x", 10)
	conn, err := network.Dial("tcp", strings.TrimPrefix(n.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST /api/added/parts/%s?at=0 HTTP/1.1\r\nHost: workmate\r\nX-Peer: phone\r\nX-Workmate: 1\r\nContent-Length: 10\r\n\r\nabcd", id)
	p, _ := n.srv.added.part(deviceOf(t, n, "phone"), id)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if b, _ := os.ReadFile(filepath.Join(n.srv.added.dir, p.file.ID)); string(b) == "abcd" {
			break
		} else if time.Now().After(end) {
			t.Fatalf("%q came", b)
		}
	}
	// It hangs still, and the page is here again.
	began := time.Now()
	if code, p, _ := n.parts("phone", "GET", "/"+id, nil); code != 200 || p.Got != 4 {
		t.Fatal(code, p)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("it waits %v for a dead connection", took)
	}
	if code, p, _ := n.adds("phone", id, 4, "efghij"); code != 200 || !p.Done {
		t.Fatal(code, p)
	}
	if b, _ := os.ReadFile(filepath.Join(n.srv.added.dir, id)); string(b) != "abcdefghij" {
		t.Errorf("%q", b)
	}
}

func deviceOf(t *testing.T, n *net, name string) string {
	t.Helper()
	for _, d := range n.srv.Devices() {
		if d.Name == name {
			return d.ID
		}
	}
	t.Fatal("no device " + name)
	return ""
}

func TestHalfFilesGo(t *testing.T) {
	n, _, _ := withFiles(t)
	stopped := n.begins("phone", "x", 10)
	n.adds("phone", stopped, 0, "abc")
	if code, _, _ := n.parts("phone", "DELETE", "/"+stopped, nil); code != 204 || n.stored() != 0 {
		t.Error("a person stopped it: ", code, n.stored())
	}
	if code, _, _ := n.adds("phone", stopped, 3, "d"); code != 404 {
		t.Error("it goes on all the same: ", code)
	}
	grew := n.begins("phone", "x", 3)
	if code, _, why := n.adds("phone", grew, 0, "abcd"); code != 400 || !strings.Contains(why, "grew") || n.stored() != 0 {
		t.Error("one that is larger than was said: ", code, why, n.stored())
	}

	// What waits for its message stays as long as the device brings more, and not longer.
	_, first := n.bring("phone", "", "first", strings.NewReader("x"))
	second := n.begins("phone", "second", 10)
	past := func() {
		for i := range n.srv.added.list {
			n.srv.added.list[i].At -= waitTime.Milliseconds() + 1000
		}
		for _, p := range n.srv.added.parts {
			p.file.At -= waitTime.Milliseconds() + 1000
		}
	}
	past()
	n.adds("phone", second, 0, "abc")
	n.srv.added.old()
	if _, ok := n.srv.added.get(first.ID); !ok || n.stored() != 2 {
		t.Errorf("the first file is gone while the second comes in: %d left", n.stored())
	}
	past()
	n.srv.added.old()
	if n.stored() != 0 || len(n.srv.added.parts) != 0 {
		t.Errorf("%d stay", n.stored())
	}

	// Nor does half a file outlive the server.
	n.adds("phone", n.begins("phone", "x", 10), 0, "abc")
	n.srv.Close()
	again, err := New(Options{Dir: filepath.Dir(n.srv.added.dir)})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if n.stored() != 0 {
		t.Errorf("%d stay after a new start", n.stored())
	}
}

func TestAFileThatDoesNotFitOnTheDisk(t *testing.T) {
	n, _, _ := withFiles(t)
	free := int64(3 << 30)
	n.srv.added.disk = func(string) (store.Disk, error) { return store.Disk{Free: free, Total: 100 << 30}, nil }
	code, _, why := n.parts("phone", "POST", "?name=x&size=5000000000", nil)
	if code != http.StatusInsufficientStorage || why != "the disk with the data of Workmate has room for 2.1 GB, and this needs 5.0 GB; make room" || n.stored() != 0 {
		t.Error("before it comes: ", code, why, n.stored())
	}
	// It fills up meanwhile, by something else. What is kept free is for the server itself.
	id := n.begins("phone", "x", 10)
	n.adds("phone", id, 0, "abc")
	free = 1 << 30
	if code, _, why := n.adds("phone", id, 3, "defghij"); code != http.StatusInsufficientStorage || !strings.Contains(why, "is full; make room") || n.stored() != 0 {
		t.Error("while it comes: ", code, why, n.stored())
	}
	w := httptest.NewRecorder()
	n.srv.partFails(w, &os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC})
	if w.Code != http.StatusInsufficientStorage || !strings.Contains(w.Body.String(), "is full; make room") {
		t.Error("the disk itself says so: ", w.Code, w.Body)
	}
}

// pattern is a file of any size that costs no memory. Each byte depends on its place, so what
// is lost, twice or elsewhere shows.
type pattern struct{ at int64 }

func (p *pattern) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = byte((p.at + int64(i)) * 7 >> 3)
	}
	p.at += int64(len(b))
	return len(b), nil
}

// The limit of the server in docs/plan.md is 50 MB with all that it does. This has the one
// that sends in the same program, and both together may take only a small part of that.
func TestALargeFileTakesNoMemory(t *testing.T) {
	n, pc, hello := withFiles(t)
	hello.AnyFiles = true
	cmds, _ := n.connect("pc", "key", hello)
	const size, piece = 300 << 20, 8 << 20
	var most atomic.Uint64
	stop, over := make(chan struct{}), make(chan struct{})
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapInuse
	}
	runtime.GC()
	before := heap()
	go func() {
		defer close(over)
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
				most.Store(max(most.Load(), heap()))
			}
		}
	}()
	id := n.begins("phone", "large.bin", size)
	for at := int64(0); at < size; at += piece {
		if code, p, why := n.parts("phone", "POST", fmt.Sprintf("/%s?at=%d", id, at), io.LimitReader(&pattern{at}, min(piece, size-at))); code != 200 || p.Got != min(at+piece, size) {
			t.Fatal(code, why)
		}
	}
	if code, why := n.text("phone", "POST", "/api/sessions", map[string]any{"computer": pc, "folder": "/x", "account": "a", "model": "m", "files": []string{id}}); code != 200 {
		t.Fatal(code, why)
	}
	resp := n.request(t.Context(), "pc", "key", "GET", "/api/sessions/"+command(t, cmds).Session+"/files/"+id, nil)
	defer resp.Body.Close()
	if resp.ContentLength != size {
		t.Error(resp.ContentLength)
	}
	want, got, buf, at := &pattern{}, make([]byte, 64<<10), make([]byte, 64<<10), int64(0)
	for {
		k, err := io.ReadFull(resp.Body, got)
		want.Read(buf[:k])
		if at += int64(k); !bytes.Equal(got[:k], buf[:k]) {
			t.Fatalf("it is not the same before byte %d", at)
		}
		if err != nil {
			break
		}
	}
	close(stop)
	<-over
	more := int64(most.Load()) - int64(before)
	t.Logf("%d MB went in and out; memory rose by at most %.1f MB", at>>20, float64(more)/(1<<20))
	if at != size || more > 20<<20 {
		t.Errorf("%d bytes came, and it took %d MB", at, more>>20)
	}
}

// Who lost the connection goes on from where it was.
func TestTheRestOfAFile(t *testing.T) {
	n, _, _ := withFiles(t)
	_, x := n.bring("phone", "", "x.txt", strings.NewReader("abcdefghij"))
	if err := n.srv.added.give("s", []wire.File{x}); err != nil {
		t.Fatal(err)
	}
	r, _ := http.NewRequest("GET", n.url+"/api/sessions/s/files/"+x.ID, nil)
	r.Host = "workmate"
	r.Header.Set("X-Peer", "phone")
	r.Header.Set("Range", "bytes=4-")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if b, _ := io.ReadAll(resp.Body); resp.StatusCode != 206 || string(b) != "efghij" || resp.Header.Get("Content-Range") != "bytes 4-9/10" || resp.Header.Get("Content-Security-Policy") != "sandbox" {
		t.Errorf("%d %q %v", resp.StatusCode, b, resp.Header)
	}
}
