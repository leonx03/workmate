package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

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
	if code != http.StatusConflict || !strings.Contains(why, "list.txt is not on the server any more. Choose Edit") || strings.Contains(why, "photo.png") {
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
	supervisor := p.begin("", wire.Coordinator, "/w", "c")
	for _, do := range []string{"again", "resend", "undone"} {
		if code, _ := p.do("pc", "POST", "/api/app/lead", wire.SupervisorAsk{Session: supervisor, Do: do, To: id}); code == http.StatusNoContent {
			t.Errorf("a tool can do %q", do)
		}
	}
	p.do("pc", "POST", "/api/app/lead", map[string]any{"session": supervisor, "do": "send", "to": id, "text": "", "again": at})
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

// tap is what an app reads from its link.
type tap struct {
	http.ResponseWriter
	mu   sync.Mutex
	text strings.Builder
}

func (w *tap) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.text.Write(b)
}

func (w *tap) Flush() {}

func (w *tap) read() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.text.String()
}

// truly links the app the way it does that itself, with these sessions at work, and gives
// all that the server sends it from then on. Ends breaks that link.
func (p *pier) truly(live ...string) (sent func() []wire.Command, ends func()) {
	p.t.Helper()
	hello := p.l.hello
	hello.Live = live
	if x := p.s.updates.get(); x.active() {
		hello.Run, hello.Paused = x.Run, x.ID
	}
	b, _ := json.Marshal(hello)
	ctx, stop := context.WithCancel(p.t.Context())
	r := httptest.NewRequestWithContext(ctx, "GET", "/api/app/link?hello="+url.QueryEscape(string(b)), nil)
	r.Header.Set("X-Peer", "pc")
	r.Header.Set("X-Workmate", "1")
	r.Header.Set("Authorization", "Bearer key-of-pc")
	w, over := &tap{ResponseWriter: httptest.NewRecorder()}, make(chan struct{})
	before := p.s.linkOf(p.pc)
	go func() { defer close(over); p.s.ServeHTTP(w, r) }()
	ends = func() { stop(); <-over }
	p.t.Cleanup(ends)
	// The link is open once all that the server says by itself is on its way. Before that a mark, or
	// what the test does next, can come first.
	for l := before; l == before || l == nil || !l.open.Load(); l = p.s.linkOf(p.pc) {
		select {
		case <-over:
			p.t.Fatalf("no link: %s", w.read())
		case <-time.After(time.Millisecond):
		}
	}
	marks := 0
	sent = func() (list []wire.Command) {
		p.t.Helper()
		marks++ // all that came before it is there once this is
		mark := "mark-" + strconv.Itoa(marks)
		p.s.linkOf(p.pc).send(wire.Command{Type: mark})
		for end := time.Now().Add(inTime); !strings.Contains(w.read(), mark+`"`); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				p.t.Fatalf("the app hears nothing: %s", w.read())
			}
		}
		for _, l := range strings.Split(w.read(), "\n") {
			var c wire.Command
			if data, is := strings.CutPrefix(l, "data: "); is && json.Unmarshal([]byte(data), &c) == nil && !strings.HasPrefix(c.Type, "mark-") {
				list = append(list, c)
			}
		}
		return list
	}
	return sent, ends
}

// A message that a person stopped while an update held it never goes to the agent, however
// that update ends and whatever the app says of it. It always ends, also with an app that
// answers a stop of what it does not have with only an end.
func TestAStoppedMessageIsNeverSent(t *testing.T) {
	const old, now, silent = "an app from before", "an app of now", "an app that the stop does not reach"
	for _, app := range []string{old, now, silent} {
		for _, way := range []string{"given back", "given back, and linked again", "the server starts again", "the server starts again after the stop"} {
			if app == silent && way == "given back" {
				continue // the end of its link is how a stop gets lost
			}
			t.Run(app+", "+way, func(t *testing.T) {
				p := newTide(t)
				id := p.works("c", false)
				path := "/api/sessions/" + id
				again := strings.HasPrefix(way, "the server")
				if again {
					p.updating(nil) // so it never leaves the server
				}
				p.must("phone", "POST", path+"/messages", map[string]any{"text": "and this"})
				name := wire.User + ":" + p.messages(id)[1].ID
				if !again {
					p.happen(id, wire.Event{Kind: wire.Got, ID: wire.Has + name})
					p.updating(nil)
				}
				p.happen(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
				p.got()
				all, ends := func() []wire.Command { return nil }, func() {}
				links := func() {
					last := all()
					ends()
					sent, over := p.truly()
					all, ends = func() []wire.Command { return append(slices.Clone(last), sent()...) }, over
				}
				starts := func() {
					last := all()
					ends()
					all, ends = func() []wire.Command { return last }, func() {}
					p.restart()
					p.updating(nil)
					links()
				}
				switch way {
				case "given back, and linked again":
					links()
				case "the server starts again":
					starts()
				}
				answered := 0
				for range 3 { // first for the turn that is parked, then for the message, and once more
					p.must("phone", "POST", path+"/stop", nil)
					stops := slices.DeleteFunc(append(all(), drain(p.l)...), func(c wire.Command) bool { return c.Type != "stop" })
					for ; answered < len(stops) && app != silent; answered++ {
						if app == now && slices.Contains(stops[answered].Only, name) {
							p.happen(id, wire.Event{Kind: wire.Got, ID: name})
						}
						p.happen(id, wire.Event{Kind: wire.Done})
					}
				}
				if way == "the server starts again after the stop" {
					starts()
				} else if app == silent {
					links()
				}
				want := []int64{2, 6}    // the turn, and what waited for it
				if way == "given back" { // the first stop was about the turn alone, so that message still went on then
					want = want[1:]
				}
				x, left := p.session(id), []int64{}
				for _, u := range x.Undone {
					if left = append(left, u.Seq); u.Sent != (u.Seq == 2) || u.By != "phone" {
						t.Errorf("%+v", u)
					}
				}
				if busy(x) || !slices.Equal(left, want) {
					t.Errorf("it does not end: %s, and %v can be sent again, not %v", x.State, left, want)
				}
				p.updated()
				p.s.deliverAll(p.pc)
				for _, c := range append(all(), drain(p.l)...) {
					if c.Type == wire.User && c.ID != p.messages(id)[0].ID {
						t.Errorf("it went to the agent: %q", c.Text)
					}
				}
				// The next one goes, and only that one.
				p.must("phone", "POST", path+"/messages", map[string]any{"text": "the next"})
				list := slices.DeleteFunc(append(all(), drain(p.l)...), func(c wire.Command) bool { return c.Type != wire.User })
				if len(list) != 1 || list[0].Text != "the next" {
					t.Errorf("after it went %+v", list)
				}
			})
		}
	}
}

func drain(l *link) (list []wire.Command) {
	for len(l.out) > 0 {
		list = append(list, <-l.out)
	}
	return list
}

// An app that still has a message ends that itself. After a break the server asks for that
// once more, and does not send the message beside it.
func TestAStopThatGotLostIsToldAgain(t *testing.T) {
	p := newTide(t)
	id, evs, err := p.s.store.Create(wire.Session{Title: "T", Computer: p.pc, Place: wire.Direct, Folder: "/w", Account: "c", Model: "m"}, "the work", "phone")
	if err != nil {
		t.Fatal(err)
	}
	p.s.deliver(id, evs[1:])
	name := wire.User + ":" + evs[1].ID
	p.happen(id, wire.Event{Kind: wire.Got, ID: wire.Has + name})
	p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
	sent, _ := p.truly(id)
	list := slices.DeleteFunc(sent(), func(c wire.Command) bool { return c.Type != "stop" && c.Type != wire.User })
	if len(list) != 1 || list[0].Type != "stop" || !slices.Equal(list[0].Only, []string{name}) {
		t.Fatalf("%+v", list)
	}
	if x := p.session(id); !busy(x) {
		t.Errorf("it ended while the app has it: %+v", x)
	}
	p.happen(id, wire.Event{Kind: wire.Got, ID: name}, wire.Event{Kind: wire.Done})
	if x := p.session(id); busy(x) || len(x.Undone) != 1 {
		t.Errorf("%s %+v", x.State, x.Undone)
	}
}

// The end of something before it does not end a message that is on its way to the app.
func TestAnEndLeavesWhatIsOnItsWay(t *testing.T) {
	p := newTide(t)
	id := p.works("c", false)
	p.happen(id, wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Out: 5}}, wire.Event{Kind: wire.Done})
	p.must("phone", "POST", "/api/sessions/"+id+"/messages", map[string]any{"text": "and this"})
	name := wire.User + ":" + p.messages(id)[1].ID
	p.must("phone", "POST", "/api/sessions/"+id+"/stop", nil)
	p.happen(id, wire.Event{Kind: wire.Done}) // about a stop from before that message
	if x := p.session(id); !busy(x) || len(x.Undone) != 0 {
		t.Fatalf("%s %+v", x.State, x.Undone)
	}
	p.happen(id, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Got, ID: wire.Has + name}) // that end came first
	if x := p.session(id); !busy(x) || len(x.Undone) != 0 {
		t.Fatalf("%s %+v", x.State, x.Undone)
	}
	p.happen(id, wire.Event{Kind: wire.Got, ID: name, OK: true}, wire.Event{Kind: wire.Text, Text: "I begin."},
		wire.Event{Kind: wire.Turned, Turn: &wire.Turn{Halted: true}}, wire.Event{Kind: wire.Done})
	if x := p.session(id); busy(x) || len(x.Undone) != 1 || !x.Undone[0].Sent {
		t.Errorf("%s %+v", x.State, x.Undone)
	}
}
