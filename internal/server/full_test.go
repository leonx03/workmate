package server

import (
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// badDisks are the ways in which a disk does not take something, and what a person hears.
var badDisks = []struct {
	err  error
	code int
	says []string
}{
	{syscall.EROFS, wire.StatusReadOnly, []string{"can only be read now", "whether the drive of its computer is full", "restart its system"}},
	{syscall.ENOSPC, http.StatusInsufficientStorage, []string{"is full; make room"}},
	{syscall.EIO, wire.StatusDiskFails, []string{"gives errors", "whether the drive of its computer is full", "restart its system"}},
}

func notSaid(text string, words []string) bool {
	for _, x := range words {
		if !strings.Contains(text, x) {
			return true
		}
	}
	return false
}

// The app can say what is wrong with the disk, and does not only see a number.
func TestABadDiskIsSaid(t *testing.T) {
	for _, x := range badDisks {
		for what, err := range map[string]error{
			"of a file":  &os.PathError{Op: "write", Path: "x", Err: x.err},
			"of a name":  &os.LinkError{Op: "rename", Old: "x", New: "y", Err: x.err},
			"with more":  errors.Join(errStorage, x.err),
			"by nothing": x.err, // as of a private thread
		} {
			for way, answer := range map[string]func(http.ResponseWriter, error){
				"fail": fail, "a file in parts": (&Server{}).partFails, "a private thread": refusePrivate, "a tool": toolFail, "a device": noDevice,
			} {
				w := httptest.NewRecorder()
				if answer(w, err); w.Code != x.code || notSaid(w.Body.String(), x.says) {
					t.Errorf("%v %s, %s: %d %s", x.err, what, way, w.Code, w.Body)
				}
			}
			if got := whyNot(err); notSaid(got, x.says) {
				t.Errorf("%v %s: a session does not start, because %s", x.err, what, got)
			}
		}
	}
	w := httptest.NewRecorder()
	if fail(w, errStorage); w.Code != 500 || ofDiskWords(w.Body.String()) {
		t.Errorf("something else: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	// It was full first, and making room does not help any more.
	if fail(w, errors.Join(syscall.ENOSPC, syscall.EROFS)); w.Code != wire.StatusReadOnly {
		t.Errorf("full and only to be read: %d %s", w.Code, w.Body)
	}
}

func ofDiskWords(text string) bool { return strings.Contains(text, "disk") }

// noLog is a log on that same disk.
type noLog struct{}

func (noLog) Write([]byte) (int, error) { return 0, syscall.EROFS }

// Each thing that the server keeps is written in one of these ways. Nothing can be written, the
// log included, and still the answer says why.
func TestEachWayThatWritesSaysWhatIsWrongWithTheDisk(t *testing.T) {
	zero := int64(0)
	for _, x := range badDisks {
		t.Run(x.err.Error(), func(t *testing.T) {
			p := newPushNet(t)
			n := p.net
			pc := ""
			for _, d := range n.srv.Devices() {
				if d.Name == "pc" {
					pc = d.ID
				}
			}
			n.join("old", "")
			gone := n.srv.Devices()
			n.do("new", "", "GET", "/api/me", nil)
			hello := withFolder(&zero)
			hello.Files, hello.Rights[0].Models = true, nil
			hello.Drives = []wire.Drive{{Name: "C:", Level: wire.AlmostFull}}
			n.connect("pc", "key", hello)
			id := n.begin(pc, "/home/me/Shop", "a", "small", "")
			part := n.begins("phone", "x", 10)
			device := func(name string) string {
				for _, d := range append(n.srv.Devices(), gone...) {
					if d.Name == name {
						return d.ID
					}
				}
				t.Fatal("no device ", name)
				return ""
			}
			place := "?name=x.txt&computer=" + pc + "&folder=/home/me/Shop"
			start := map[string]string{"computer": pc, "folder": "/home/me/Shop", "account": "a", "model": "small", "place": wire.Sandbox, "text": "go"}
			ways := []struct {
				what, peer, key, method, path string
				body                          any
			}{
				{"the app links with another folder", "pc", "key", "GET", "/api/app/link?hello=%7B%22Folders%22%3A%5B%22/other%22%5D%7D", nil},
				{"a step of an agent", "pc", "key", "POST", "/api/app/events", []wire.Posted{{Session: id, Event: wire.Event{Kind: wire.Text, Text: "x", Src: "r", N: 1}}}},
				{"a narrowing by an app", "pc", "key", "POST", "/api/app/cuts", []wire.Cut{{Folder: "shop", Kind: wire.Claude, Account: "Claude", What: wire.Push, To: wire.No}}},
				{"a new session", "phone", "", "POST", "/api/sessions", start},
				{"a message", "phone", "", "POST", "/api/sessions/" + id + "/messages", map[string]string{"text": "more"}},
				{"a narrowing", "phone", "", "POST", "/api/folders", map[string]string{"computer": pc, "folder": "/home/me/Shop", "account": "a", "what": wire.Net, "to": wire.No}},
				{"a note", "phone", "", "POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.Instructions, Text: "be kind"}}},
				{"a start", "phone", "", "POST", "/api/starts", map[string]any{"folder": "shop", "start": wire.Start{Place: wire.Sandbox}}},
				{"the size of a model", "phone", "", "POST", "/api/rooms", map[string]any{"kind": wire.Claude, "model": "small", "limit": 1000}},
				{"what is said of a drive", "phone", "", "POST", "/api/drives/close", map[string]string{"computer": pc, "drive": "C:", "level": wire.AlmostFull}},
				{"a shared file", "phone", "", "POST", "/api/files" + place, "text"},
				{"a file with a message", "phone", "", "POST", "/api/added?name=x.txt", "text"},
				{"the begin of a large file", "phone", "", "POST", "/api/added/parts?name=x&size=10", nil},
				{"a piece of a large file", "phone", "", "POST", "/api/added/parts/" + part + "?at=0", "abc"},
				{"a new device", "phone", "", "POST", "/api/devices/" + device("new") + "/approve", nil},
				{"a device that goes", "phone", "", "DELETE", "/api/devices/" + device("old"), nil},
				{"notices", "phone", "", "POST", "/api/notices", newBrowser("another").asks()},
				{"no notices", "phone", "", "DELETE", "/api/notices", nil},
				{"other folders", "pc", "key", "POST", "/api/app/folders", []wire.Folder{{Path: "/another"}}}, // last: it counts at once, and only the list on disk stays as it was
			}
			undo := store.Refuse(func(string) error { return x.err })
			defer undo()
			log.SetOutput(noLog{})
			defer log.SetOutput(os.Stderr)
			for _, y := range ways {
				resp := n.request(t.Context(), y.peer, y.key, y.method, y.path, y.body)
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode != x.code || notSaid(string(b), x.says) {
					t.Errorf("%s: %d %s", y.what, resp.StatusCode, b)
				}
			}
			// The disk takes things again, and so does the server.
			undo()
			if got := n.do("phone", "", "POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.Instructions, Text: "be kind"}}); got != 200 {
				t.Errorf("a note after that: %d", got)
			}
		})
	}
}

func TestAPrivateThreadSaysWhatIsWrongWithTheDisk(t *testing.T) {
	for _, x := range badDisks {
		t.Run(x.err.Error(), func(t *testing.T) {
			n, _, id, _ := privateNet(t)
			undo := store.Refuse(func(string) error { return x.err })
			defer undo()
			if code, text := n.tells("pc", "key", "steps", saidThere(id.String(), 1)); code != x.code || notSaid(text, x.says) {
				t.Errorf("%d %s", code, text)
			}
			undo()
			if code, text := n.tells("pc", "key", "steps", saidThere(id.String(), 1)); code != http.StatusNoContent || len(n.privateSteps(id)) != 1 {
				t.Errorf("after that: %d %s", code, text)
			}
		})
	}
}
