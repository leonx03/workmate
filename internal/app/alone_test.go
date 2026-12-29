package app

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
	"tailscale.com/portlist"
)

// All that somebody does with a Workmate that works alone, from the first question on a
// computer that never had it, through its window. A request to a network ends the app at
// once, it listens on no port, and nothing looks for Docker or WSL.
func TestAlone(t *testing.T) {
	u := newAlone(t, true)
	press := func(method, path string, body, out any) {
		t.Helper()
		if code, why := u.do(u.phone, method, path, body, out); code/100 != 2 {
			t.Fatalf("%s %s: %d %s", method, path, code, why)
		}
	}
	quiet := func(when string) {
		t.Helper()
		p := portlist.Poller{IncludeLocalhost: true}
		defer p.Close()
		all, _, err := p.Poll()
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range all {
			if x.Pid == u.pid {
				t.Errorf("%s: it listens on %+v", when, x)
			}
		}
		if _, err := os.Lstat(filepath.Join(u.dir, "app", "network")); err == nil {
			t.Errorf("%s: there is a folder for the network", when)
		}
		if b, err := os.ReadFile(filepath.Join(u.dir, "programs", "calls")); err == nil {
			t.Errorf("%s: it looked for Docker or WSL: %s", when, b)
		}
	}
	if _, err := os.Lstat(filepath.Join(u.dir, "app", "server")); err == nil {
		t.Error("there is a server before somebody chose one")
	}
	quiet("before the choice")
	calls := filepath.Join(u.dir, "programs", "calls") // it would have seen that, and what looks for it uses the same path
	exec.Command(filepath.Join(u.dir, "programs", "docker"), "version").Run()
	if err := os.Remove(calls); err != nil {
		t.Fatalf("a call to Docker is not noted: %v", err)
	}

	press("POST", "/app/home", map[string]string{"home": HomeHere}, nil)
	eventually(t, "the app links with itself", func() bool { return u.run() != "" })
	press("POST", "/app/folder/root", nil, nil)
	var app struct {
		Accounts []wire.Account
		Folders  []wire.Folder
	}
	press("GET", "/app/status", nil, &app)
	if len(app.Accounts) != 1 || len(app.Folders) != 1 {
		t.Fatalf("%+v", app)
	}
	var me struct{ ID string }
	press("GET", "/api/me", nil, &me)
	work := app.Folders[0].Path
	starts := func(role, script string, files ...string) string {
		t.Helper()
		var made struct{ ID string }
		eventually(t, "a session begins", func() bool {
			code, _ := u.do(u.phone, "POST", "/api/sessions", map[string]any{"computer": me.ID, "folder": work, "account": app.Accounts[0].ID, "place": wire.Direct, "role": role, "text": "do: " + script, "files": files}, &made)
			return code == 200
		})
		return made.ID
	}
	// approves gives a yes to all that a session asks, until its turn is over, and tells all
	// that it asked until then. What an updater does on its phone goes to the window here. The
	// window has an answer before the server does, so an answered question can still look open:
	// each gets one answer, and in the end the server has that one.
	answered := map[[2]string]bool{}
	approves := func(id string) (asked []string) {
		t.Helper()
		eventually(t, "the turn ends", func() bool {
			asked = nil
			for _, q := range u.events(u.phone, id) {
				if q.Kind != wire.Ask {
					continue
				}
				asked = append(asked, q.Text)
				if one := [2]string{id, q.ID}; !answered[one] {
					answered[one] = true
					u.replies("phone", id, q.ID, true)
				}
			}
			return u.is(id).State == wire.Idle
		})
		has := map[string]int{}
		eventually(t, "the server has each answer", func() bool {
			evs := u.events(u.phone, id)
			clear(has)
			for _, ev := range evs {
				if ev.Kind == wire.Answer && ev.OK {
					has[ev.ID]++
				}
			}
			return !slices.ContainsFunc(evs, func(ev wire.Event) bool { return ev.Kind == wire.Ask && has[ev.ID] == 0 })
		})
		for q, n := range has {
			if n != 1 {
				t.Errorf("question %s has %d answers", q, n)
			}
		}
		return asked
	}

	one := starts("", "run quick a")
	// First whether this account may work in the folder at all, and then the command.
	if got := approves(one); len(got) != 2 || got[1] != "quick a" {
		t.Errorf("it asked %q", got)
	}
	u.once("quick a")

	press("POST", "/api/notes", wire.NoteChange{Note: wire.Note{Kind: wire.MemoryNote, Name: "a-note", About: "a note", Text: "plum"}}, nil)
	var shared, added wire.File
	at := "&computer=" + me.ID + "&folder=" + strings.ReplaceAll(filepath.ToSlash(work), ":", "%3A")
	const inShared = "a ripe pear" // a short word can stand in an ID by chance; one with spaces cannot
	press("POST", "/api/files?name=prices.txt"+at, inShared, &shared)
	press("POST", "/api/added?name=list.txt", "apple", &added)
	two := starts("", "read", added.ID)
	approves(two)
	if u.did("heard", "list.txt") != 1 {
		t.Errorf("the file with the message: %q", u.lines("heard"))
	}

	boss := starts(wire.Coordinator, "give do: run quick k")
	approves(boss)
	kid := ""
	eventually(t, "the coordinator has a session", func() bool {
		list := u.list()
		i := slices.IndexFunc(list, func(s wire.Session) bool { return s.Parent == boss })
		if i >= 0 {
			kid = list[i].ID
		}
		return i >= 0
	})
	approves(kid)
	u.once("quick k")
	eventually(t, "the coordinator hears of it", func() bool { return u.did("heard", "A session that you gave work has ended its turn") == 1 })
	approves(boss)

	press("GET", "/api/diagnostics", nil, nil)
	press("GET", "/api/sessions/"+one+"/diagnostics", nil, nil)
	quiet("after all of that")

	// It stops and starts again: all is there.
	was := map[string]int{}
	for _, id := range []string{one, two, boss, kid} {
		was[id] = len(u.events(u.phone, id))
	}
	u.stopApp()
	u.starting()
	if home := u.home(); home != HomeHere {
		t.Errorf("after a new start it is %q", home)
	}
	for id, n := range was {
		if got := len(u.events(u.phone, id)); got < n || n == 0 {
			t.Errorf("a session has %d steps, and had %d", got, n)
		}
	}
	var book struct{ Notes []wire.Note }
	if press("GET", "/api/notes", nil, &book); !slices.ContainsFunc(book.Notes, func(n wire.Note) bool { return n.Name == "a-note" && n.Text == "plum" }) {
		t.Errorf("the notes are %+v", book.Notes)
	}
	if _, text := u.do(u.phone, "GET", "/api/files/"+shared.ID, nil, nil); !strings.Contains(text, inShared) {
		t.Errorf("in the shared file is %q", text)
	}
	if _, text := u.do(u.phone, "GET", "/api/sessions/"+two+"/files/"+added.ID, nil, nil); !strings.Contains(text, "apple") {
		t.Errorf("in the file with the message is %q", text)
	}

	press("DELETE", "/api/sessions/"+one, nil, nil)
	press("DELETE", "/api/files/"+shared.ID, nil, nil)
	if code, _ := u.do(u.phone, "GET", "/api/sessions/"+one+"/events", nil, nil); code != http.StatusNotFound {
		t.Errorf("the session that was deleted gives %d", code)
	}
	filepath.WalkDir(filepath.Join(u.dir, "app", "server"), func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		b, _ := os.ReadFile(path) // only that a session was deleted is remembered
		if name := d.Name(); strings.Contains(name, one) && name != one+".gone" || strings.Contains(name, shared.ID) || strings.Contains(string(b), "do: run quick a") || strings.Contains(string(b), inShared) {
			t.Errorf("still on the disk: %s", path)
		}
		return nil
	})
	quiet("in the end")
}
