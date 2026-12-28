package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/leonx03/workmate/internal/wire"
)

// stoppedAtOnce is a session of which a person stopped the message before an agent had it.
func (p *pier) stoppedAtOnce(files ...wire.File) (id string, at int64) {
	p.t.Helper()
	id, evs, err := p.s.store.Create(wire.Session{Title: "T", Computer: p.pc, Place: wire.Direct, Folder: "/w", Account: "c", Model: "m"}, "the work", "phone", files...)
	if err != nil {
		p.t.Fatal(err)
	}
	p.s.deliver(id, evs[1:])
	name := wire.User + ":" + evs[1].ID
	p.happen(id, wire.Event{Kind: wire.Got, ID: wire.Has + name})
	p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
	p.happen(id, wire.Event{Kind: wire.Got, ID: name}, wire.Event{Kind: wire.Done})
	for len(p.l.out) > 0 {
		<-p.l.out
	}
	if x := p.session(id); len(x.Undone) != 1 || x.Undone[0].Sent || x.Undone[0].By != "phone" {
		p.t.Fatalf("%+v", x.Undone)
	}
	return id, evs[1].Seq
}

func (p *pier) messages(id string) (list []wire.Event) {
	evs, err := p.s.store.Events(id, 0, 0, 1000)
	if err != nil {
		p.t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Kind == wire.User {
			list = append(list, ev)
		}
	}
	return list
}

// Two devices press at the same moment, and one of them once more because the reply got
// lost. The message goes once, with its own words.
func TestSendAgainGoesOnce(t *testing.T) {
	p := newPier(t)
	id, at := p.stoppedAtOnce()
	path := "/api/sessions/" + id + "/messages"
	codes := make([]int, 6)
	var all sync.WaitGroup
	for i := range codes {
		all.Go(func() {
			codes[i], _ = p.do("phone", "POST", path, map[string]any{"id": strings.Repeat("abcde", 4) + string(rune('a'+i)), "again": at, "text": "other words"})
		})
	}
	all.Wait()
	went := 0
	for _, c := range codes {
		if c == http.StatusNoContent {
			went++
		} else if c != http.StatusConflict {
			t.Errorf("a press gave %d", c)
		}
	}
	list := p.messages(id)
	if went != 1 || len(list) != 2 || list[1].Text != "the work" || list[1].Again != at || list[1].From != "" {
		t.Fatalf("%v: %+v", codes, list)
	}
	if got := len(p.l.out); got != 1 {
		t.Errorf("the computer got %d messages", got)
	}
	if code, why := p.do("phone", "POST", path, map[string]any{"id": list[1].ID, "again": at}); code != http.StatusNoContent {
		t.Errorf("the same press after a lost reply: %d %s", code, why)
	}
	if x := p.session(id); len(x.Undone) != 0 || len(p.messages(id)) != 2 {
		t.Errorf("%+v", x.Undone)
	}
	if code, why := p.do("phone", "POST", path, map[string]any{"again": 1}); code != http.StatusConflict {
		t.Errorf("a step that is no message: %d %s", code, why)
	}
}

// The files come along as they are. If one is gone, it says which, and nothing goes.
func TestSendAgainWithFiles(t *testing.T) {
	p := newPier(t)
	p.l.hello.Files = true
	var files []wire.File
	for _, name := range []string{"photo.png", "list.txt"} {
		x, err := p.s.added.bring("d", "phone", name, strings.NewReader("made up"))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, x)
	}
	id, at := p.stoppedAtOnce(inMessage(files)...)
	if err := p.s.added.give(id, files); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(p.s.added.dir, files[1].ID)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	code, why := p.do("phone", "POST", "/api/sessions/"+id+"/messages", map[string]any{"again": at})
	if code != http.StatusConflict || !strings.Contains(why, "list.txt is not on the server any more, so nothing was sent") || strings.Contains(why, "photo.png") {
		t.Errorf("%d %s", code, why)
	}
	if x := p.session(id); len(p.messages(id)) != 1 || len(x.Undone) != 1 || len(p.l.out) != 0 {
		t.Errorf("something was sent all the same: %+v", x.Undone)
	}
	if err := os.WriteFile(path, []byte("made up"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.must("phone", "POST", "/api/sessions/"+id+"/messages", map[string]any{"again": at})
	if list := p.messages(id); len(list) != 2 || len(list[1].Files) != 2 || list[1].Files[0] != list[0].Files[0] {
		t.Errorf("%+v", list)
	}
	if _, ok := p.s.added.get(files[0].ID); !ok {
		t.Error("the file is gone after that")
	}
}

// A computer that is away takes nothing, and then the message can still be sent later.
func TestSendAgainToAComputerThatIsAway(t *testing.T) {
	p := newPier(t)
	id, at := p.stoppedAtOnce()
	p.off()
	if code, why := p.do("phone", "POST", "/api/sessions/"+id+"/messages", map[string]any{"again": at}); code != http.StatusConflict {
		t.Error(code, why)
	}
	p.again()
	if x := p.session(id); len(x.Undone) != 1 {
		t.Errorf("after a new start: %+v", x.Undone)
	}
	p.must("phone", "POST", "/api/sessions/"+id+"/messages", map[string]any{"again": at})
}

// Only a person sends a message again. The tools of an agent and the steps of an app have
// no way to it, and a device that nobody approved has none either.
func TestNoAgentSendsAgain(t *testing.T) {
	p := newPier(t)
	id, at := p.stoppedAtOnce()
	lead := p.begin("", wire.Coordinator, "/w", "c")
	for _, do := range []string{"again", "resend", "undone"} {
		if code, _ := p.do("pc", "POST", "/api/app/lead", wire.Lead{Session: lead, Do: do, To: id}); code == http.StatusNoContent {
			t.Errorf("a tool can do %q", do)
		}
	}
	p.do("pc", "POST", "/api/app/lead", map[string]any{"session": lead, "do": "send", "to": id, "text": "", "again": at})
	p.happen(id, wire.Event{Kind: wire.User, ID: "x", Text: "the work", Again: at})
	if code, _ := p.do("stranger", "POST", "/api/sessions/"+id+"/messages", map[string]any{"again": at}); code != http.StatusForbidden {
		t.Errorf("a device that waits for a yes: %d", code)
	}
	for _, ev := range p.messages(id) {
		if ev.Again != 0 {
			t.Errorf("%+v", ev)
		}
	}
	if x := p.session(id); len(x.Undone) != 1 {
		t.Errorf("%+v", x.Undone)
	}
}

// While an update holds everything, a message waits at the server. Stopped there, it ends
// at once, and does not go to the agent when the update is over.
func TestAStopWhileAnUpdateBegins(t *testing.T) {
	p := newTide(t)
	id := p.works("c", false)
	p.happen(id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done})
	p.updating(nil)
	p.must("phone", "POST", "/api/sessions/"+id+"/messages", map[string]any{"text": "and this"})
	p.to("while it is held")
	p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
	x := p.session(id)
	if busy(x) || len(x.Undone) != 1 || x.Undone[0].Sent || x.Undone[0].By != "phone" {
		t.Fatalf("%s %+v", x.State, x.Undone)
	}
	for len(p.l.out) > 0 {
		if c := <-p.l.out; c.Type == "stop" {
			t.Errorf("the app was asked to stop %q", c.Only)
		}
	}
	p.updated()
	p.s.deliverAll(p.pc)
	p.to("after the update")
	p.must("phone", "POST", "/api/sessions/"+id+"/messages", map[string]any{"again": x.Undone[0].Seq})
	p.to("sent again", "c")
}
