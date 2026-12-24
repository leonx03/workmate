package server

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

func TestTheScreenOfASession(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("laptop", "key2")
	n.join("phone", "")
	zero := int64(0)
	cmds, cut := n.connect("pc", "key", withFolder(&zero))
	n.connect("laptop", "key2", withFolder(&zero))
	n.do("stranger", "", "GET", "/api/me", nil)
	id, _, _ := n.srv.store.Create(wire.Session{Title: "t", Computer: pc, Folder: "/home/me/Shop"}, "hi", "me")
	app, web := "/api/app/sessions/"+id, "/api/sessions/"+id
	send := func(peer, key string, picture []byte) int {
		r, _ := http.NewRequest("POST", n.url+app+"/screen", bytes.NewReader(picture))
		r.Host = "workmate"
		r.Header.Set("X-Peer", peer)
		r.Header.Set("X-Workmate", "1")
		r.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	get := func(peer string) (int, string) {
		resp := n.request(t.Context(), peer, "", "GET", web+"/screen", nil)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == 200 && (resp.Header.Get("Content-Type") != "image/jpeg" || resp.Header.Get("Cache-Control") != "no-store") {
			t.Errorf("%v", resp.Header)
		}
		return resp.StatusCode, string(b)
	}
	const secret = "what was on the screen"
	picture := []byte("\xff\xd8\xff" + secret)

	if got := send("pc", "key", picture); got != 409 {
		t.Errorf("a picture without a task: %d", got)
	}
	live := wire.Desktop{State: wire.DeskLive, Program: "Notepad"}
	for _, c := range []struct {
		name, peer, key string
		body            any
		want            int
	}{{"another computer", "laptop", "key2", live, 403}, {"a phone", "phone", "", live, 403}, {"an unknown state", "pc", "key", wire.Desktop{State: "all"}, 400}, {"its own", "pc", "key", live, 200}} {
		if got := n.do(c.peer, c.key, "POST", app+"/desk", c.body); got != c.want {
			t.Errorf("%s tells what happens: %d, want %d", c.name, got, c.want)
		}
	}
	if got := send("laptop", "key2", picture); got != 403 {
		t.Errorf("a picture from another computer: %d", got)
	}
	if got := send("pc", "key", []byte("<html>")); got != 400 {
		t.Errorf("something else than a picture: %d", got)
	}
	if got := send("pc", "key", append(picture, make([]byte, maxScreen)...)); got != 400 {
		t.Errorf("a picture that is too large: %d", got)
	}
	if got, _ := get("phone"); got != 404 {
		t.Errorf("a picture before there is one: %d", got)
	}
	if got := send("pc", "key", picture); got != 200 {
		t.Fatalf("a picture: %d", got)
	}
	if got, body := get("phone"); got != 200 || body != string(picture) {
		t.Errorf("%d %q", got, body)
	}
	if got, _ := get("stranger"); got != 403 {
		t.Errorf("a device that waits: %d", got)
	}
	for _, peer := range []string{"laptop", "pc"} { // whichever way it asks
		if got, body := get(peer); got != 403 || strings.Contains(body, secret) {
			t.Errorf("a computer that runs agents sees the screen: %d", got)
		}
	}
	shot := n.srv.state().Desktops[id].Shot
	send("pc", "key", picture)
	if now := n.srv.state().Desktops[id].Shot; shot == 0 || now <= shot {
		t.Errorf("the number of the picture: %d, then %d", shot, now)
	}

	// Who may do what with it.
	for _, c := range []struct {
		name, peer, key, do string
		want                int
	}{{"go on, on a computer", "laptop", "key2", wire.DeskResume, 403}, {"take over, on a computer", "laptop", "key2", wire.DeskTake, 403}, {"skip, on a computer", "laptop", "key2", wire.DeskSkip, 403},
		{"go on, on a device that waits", "stranger", "", wire.DeskResume, 403}, {"something else", "phone", "", "click", 400},
		{"stop, on a computer", "laptop", "key2", wire.DeskStop, 204}, {"go on, on a phone", "phone", "", wire.DeskResume, 204}} {
		if got := n.do(c.peer, c.key, "POST", web+"/desk", map[string]string{"do": c.do}); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
	news := func() (c wire.Command) { // passes over what comes when a computer connects
		for c = command(t, cmds); c.Type != wire.UseDesk; c = command(t, cmds) {
		}
		return c
	}
	for _, want := range []string{wire.DeskStop, wire.DeskResume} {
		if c := news(); c.Session != id || c.Text != want {
			t.Errorf("%+v, want %s", c, want)
		}
	}

	// A time belongs to a question about the desktop, and to nothing else.
	n.do("pc", "key", "POST", "/api/app/events", []wire.Posted{
		{Session: id, Event: wire.Event{Kind: wire.Ask, ID: "run", Tool: "Bash", Src: "r", N: 1}},
		{Session: id, Event: wire.Event{Kind: wire.Ask, ID: "desk", Tool: wire.DeskTool, Src: "r", N: 2}}})
	for _, c := range []struct {
		id            string
		ok            bool
		minutes, want int
	}{{"run", true, 10, 400}, {"desk", true, 600, 400}, {"desk", false, 10, 400}, {"desk", true, 30, 204}} {
		if got := n.do("phone", "", "POST", web+"/answer", map[string]any{"id": c.id, "ok": c.ok, "minutes": c.minutes}); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}

	// It is gone with the task, and with the computer.
	n.do("pc", "key", "POST", app+"/desk", wire.Desktop{State: wire.DeskEnded})
	if got, _ := get("phone"); got != 404 {
		t.Errorf("a picture after the end: %d", got)
	}
	n.do("pc", "key", "POST", app+"/desk", live)
	if got, _ := get("phone"); got != 404 {
		t.Errorf("the next task begins with the picture of the last one: %d", got)
	}
	send("pc", "key", picture)
	filepath.WalkDir(n.srv.opt.Dir, func(path string, d fs.DirEntry, _ error) error {
		if b, _ := os.ReadFile(path); strings.Contains(string(b), secret) {
			t.Errorf("a picture is in %s", path)
		}
		return nil
	})
	cut()
	for i := 0; len(n.srv.desks.list()) > 0; i++ {
		if i > 100 {
			t.Fatal("the screen of a computer that is off is still there")
		}
		n.do("phone", "", "GET", "/api/me", nil)
	}

	// What comes too late stays out: nobody would take it away again.
	if got := n.do("pc", "key", "POST", app+"/desk", live); got != 409 {
		t.Errorf("a late word of a computer without a connection: %d", got)
	}
	if got := send("pc", "key", picture); got != 409 {
		t.Errorf("a late picture of it: %d", got)
	}
	if got := n.srv.desks.list(); len(got) > 0 {
		t.Errorf("%+v", got)
	}

	// An app that was killed connects again before its old connection is seen to
	// be gone. It knows nothing of what it did.
	n.connect("pc", "key", withFolder(&zero))
	if got := n.do("pc", "key", "POST", app+"/desk", live); got != 200 {
		t.Fatalf("after it is back: %d", got)
	}
	send("pc", "key", picture)
	n.connect("pc", "key", withFolder(&zero))
	if got := n.srv.desks.list(); len(got) > 0 {
		t.Errorf("the screen of before still shows: %+v", got)
	}
}
