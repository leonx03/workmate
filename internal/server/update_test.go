package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/wire"
)

// asks sends something of the app, and gives the code and the text of the answer.
func (n *net) asks(path string, body any) (int, string) {
	n.t.Helper()
	resp := n.request(n.t.Context(), "pc", "key", "POST", path, body)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// until reads commands up to the next one about an update.
func until(t *testing.T, r *bufio.Reader, do string) *wire.Pause {
	t.Helper()
	for {
		if c := command(t, r); c.Type == wire.Pausing && c.Pause != nil && c.Pause.Do == do {
			return c.Pause
		}
	}
}

// sets puts an update in place, as if it got this far. An app that just linked can
// still be looking at it.
func (n *net) sets(x update) {
	n.srv.updates.mu.Lock()
	defer n.srv.updates.mu.Unlock()
	n.srv.updates.now = x
}

func TestWhoCanBeUpdated(t *testing.T) {
	n := newNet(t)
	if err := n.srv.Prepare(""); err != ErrNoComputer {
		t.Error(err)
	}
	n.join("old", "key1")
	n.connect("old", "key1", wire.Hello{Version: "1"})
	if err := n.srv.Prepare(""); err != ErrOldApp {
		t.Error(err)
	}
	n.join("pc", "key")
	r, _ := n.connect("pc", "key", wire.Hello{Run: "r1", Pauses: true})
	if err := n.srv.Prepare(""); err != ErrWhich {
		t.Error(err)
	}
	if err := n.srv.Prepare("nobody"); err != ErrNoComputer {
		t.Error(err)
	}
	if x := n.srv.UpdateState(false); x.Code != UpdateOffNow || len(x.Apps) != 2 {
		t.Errorf("%+v", x)
	}
	if err := n.srv.Prepare("pc"); err != nil {
		t.Fatal(err)
	}
	p := until(t, r, wire.PauseGather)
	if err := n.srv.Prepare("pc"); err != nil || until(t, r, wire.PauseGather).ID != p.ID {
		t.Errorf("a second time is another update: %v", err)
	}
	if err := n.srv.StopStep("x"); err != ErrNoStep {
		t.Error(err)
	}
	// Only the app that it is about has a say in it.
	for _, x := range []wire.Paused{{ID: "other", Run: "r1"}, {ID: p.ID, Run: "r2"}} {
		if code, _ := n.asks("/api/app/pause", x); code != 410 {
			t.Errorf("%+v: %d", x, code)
		}
	}
	if code := n.do("old", "key1", "POST", "/api/app/pause", wire.Paused{ID: p.ID, Run: "r1"}); code != 410 {
		t.Errorf("another computer: %d", code)
	}
}

// While a session is parked, the one that gave it work hears nothing. It hears once
// after the real end.
func TestALeadHearsNothingOfAnUpdate(t *testing.T) {
	n, pc := leadNet(t)
	me := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	if _, err := n.ask(wire.Lead{Session: me, Do: "start", Text: "do it"}); err != "" {
		t.Fatal(err)
	}
	n.finish(me, "I wait")
	work := ""
	for _, x := range n.srv.store.List() {
		if x.Parent == me {
			work = x.ID
		}
	}
	heard := func() (count int) {
		evs, _ := n.srv.store.Events(me, 0, 0, 500)
		for _, ev := range evs {
			if ev.From == work {
				count++
			}
		}
		return count
	}
	n.sets(update{ID: "u", Computer: pc, Phase: wire.UpdateHolding})
	n.happen(work, wire.Event{Kind: wire.Got, OK: true, ID: wire.User + ":" + n.srv.store.Pending(work)[0].ID}, wire.Event{Kind: wire.Text, Text: "half"},
		wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Text: "Workmate is being updated"})
	if !n.session(work).Parked || heard() != 0 {
		t.Fatalf("%+v, heard %d", n.session(work), heard())
	}
	n.srv.finishUpdate("u", wire.UpdateOff, "")
	if n.session(work).Parked || heard() != 0 {
		t.Fatalf("%+v, heard %d", n.session(work), heard())
	}
	n.happen(work, wire.Event{Kind: wire.Got, OK: true, ID: wire.User + ":" + n.srv.store.Pending(work)[0].ID}, wire.Event{Kind: wire.Text, Text: "whole"}, wire.Event{Kind: wire.Done})
	if heard() != 1 || !strings.Contains(n.last(me).Text, "whole") || strings.Contains(n.last(me).Text, "It stopped") {
		t.Errorf("heard %d: %q", heard(), n.last(me).Text)
	}
}

func TestWhatWaitsDuringAnUpdate(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	hello := wire.Hello{Run: "r1", Pauses: true, Far: true, Folders: []string{"/w"}, Accounts: []wire.Account{{ID: "c", Kind: wire.Claude, SignedIn: true}}}
	r, cut := n.connect("pc", "key", hello)
	id := n.begin(pc, "/w", "c", "", "")
	n.happen(id, wire.Event{Kind: wire.Got, OK: true, ID: wire.User + ":" + n.srv.store.Pending(id)[0].ID}, wire.Event{Kind: wire.Ask, ID: "plain"}, wire.Event{Kind: wire.Ask, ID: "within"})
	n.srv.Prepare("")
	p := until(t, r, wire.PauseGather)
	tell := func(phase string, steps ...wire.Step) {
		t.Helper()
		if code, why := n.asks("/api/app/pause", wire.Paused{ID: p.ID, Run: "r1", Phase: phase, Steps: steps}); code != 200 {
			t.Fatal(code, why)
		}
	}
	answer := func(ask string) int {
		return n.do("phone", "", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask, "ok": true})
	}
	tell(wire.UpdateHolding, wire.Step{ID: "within", Session: id, Kind: wire.StepQuestion})
	if code := answer("plain"); code != 409 {
		t.Errorf("a question that comes back: %d", code)
	}
	if code := answer("within"); code != 204 {
		t.Errorf("a question that a step waits for: %d", code)
	}
	if c := command(t, r); c.Type != wire.Answer || c.ID != "within" {
		t.Errorf("%+v", c)
	}
	if code, why := n.asks("/api/app/far", wire.Far{Session: id, To: "pc", Do: wire.FarRun, Command: "x"}); code != 409 || !strings.Contains(why, tryLater) {
		t.Errorf("use_computer: %d %s", code, why)
	}

	// Parked: nobody deletes it, also when its computer is away for a moment.
	n.happen(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
	tell(wire.UpdateParked)
	if x := n.srv.UpdateState(false); x.Code != UpdateReadyNow || x.Phase != wire.UpdateReady {
		t.Errorf("%+v", x)
	}
	if code := n.do("phone", "", "DELETE", "/api/sessions/"+id, nil); code != 409 {
		t.Errorf("deleted: %d", code)
	}
	cut()
	for n.srv.linkOf(pc) != nil {
		time.Sleep(time.Millisecond)
	}
	n.srv.updates.change(p.ID, func(x *update) { x.Phase, x.Since = wire.UpdateHolding, 1 })
	if x := n.srv.UpdateState(false); x.Code != UpdateChoose || x.Linked {
		t.Errorf("a computer that stays away: %+v", x)
	}
	n.srv.updates.change(p.ID, func(x *update) { x.Phase = wire.UpdateReady })
	if code := n.do("phone", "", "DELETE", "/api/sessions/"+id, nil); code != 409 {
		t.Errorf("deleted while its computer is off: %d", code)
	}
	// A person can stop it, and then nothing goes on.
	if code := n.do("phone", "", "POST", "/api/sessions/"+id+"/stop", nil); code != 204 {
		t.Errorf("stopped: %d", code)
	}
	if x := n.session(id); x.Parked || x.State != wire.Idle {
		t.Errorf("%+v", x)
	}
	hello.Run = "r2"
	n.connect("pc", "key", hello)
	// The app counts as linked a moment before its update is done.
	for end := time.Now().Add(20 * time.Second); n.srv.UpdateState(false).Phase == wire.UpdateReady && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	if x := n.srv.UpdateState(false); x.Phase != wire.UpdateDone || len(x.Went) != 0 || len(n.srv.store.Pending(id)) != 0 {
		t.Errorf("%+v", x)
	}
}

// Without the file, or with a broken one, a parked session still goes on.
func TestAnUpdateThatIsForgotten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update.json")
	os.WriteFile(path, []byte("{"), 0o600)
	u, err := openUpdates(path, UpdateTimes{})
	if err != nil || u.get().active() {
		t.Fatal(u, err)
	}
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	hello := wire.Hello{Folders: []string{"/w"}, Accounts: []wire.Account{{ID: "c", Kind: wire.Claude, SignedIn: true}}}
	_, cut := n.connect("pc", "key", hello)
	id := n.begin(pc, "/w", "c", "", "")
	n.sets(update{ID: "u", Computer: pc, Phase: wire.UpdateReady})
	n.happen(id, wire.Event{Kind: wire.Got, OK: true, ID: wire.User + ":" + n.srv.store.Pending(id)[0].ID}, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
	cut()
	if !n.session(id).Parked {
		t.Error("it did not wait for the end of the update")
	}
	n.sets(update{})
	r, _ := n.connect("pc", "key", hello) // an app from before all this
	if c := command(t, r); c.Type != wire.User || !strings.Contains(c.Text, "Workmate was updated") {
		t.Errorf("%+v", c)
	}
}

func TestWhatIsWrittenOfAnUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update.json")
	u, _ := openUpdates(path, UpdateTimes{})
	u.now = update{ID: "a", Phase: wire.UpdateHolding}
	u.change("a", func(x *update) { x.Tries = 2 })
	if _, ok := u.change("b", func(x *update) { x.Tries = 9 }); ok {
		t.Error("another one changes it")
	}
	again, err := openUpdates(path, UpdateTimes{})
	if x := again.get(); err != nil || x.Tries != 2 || !x.holds() {
		t.Errorf("%+v %v", x, err)
	}
	b, err := json.Marshal(again.get())
	if err != nil || errors.Is(err, os.ErrNotExist) || !strings.Contains(string(b), `"steps"`) {
		t.Errorf("%s %v", b, err)
	}
}

// Who leads a session is asked about its long work, unless what that session wrote
// is not for the one that leads.
func TestWhoIsAskedForASession(t *testing.T) {
	n, pc := leadNet(t)
	me := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	starts := func(q wire.Lead) string {
		t.Helper()
		before := map[string]bool{}
		for _, x := range n.srv.store.List() {
			before[x.ID] = true
		}
		q.Session, q.Do, q.Text, q.Title = me, "start", "do it", "The shop"
		got, err := n.ask(q)
		if got.Ask != "" { // that it leaves the outside models
			q.OK = true
			_, err = n.ask(q)
		}
		if err != "" {
			t.Fatal(err)
		}
		for _, x := range n.srv.store.List() {
			if !before[x.ID] {
				return x.ID
			}
		}
		t.Fatal("nothing started")
		return ""
	}
	work, own := starts(wire.Lead{}), starts(wire.Lead{Model: "qwen"})
	if !n.session(own).Own {
		t.Fatalf("%+v", n.session(own))
	}
	n.sets(update{ID: "u", Computer: pc, Phase: wire.UpdateGathering})
	who := func(id string) *wire.Command {
		t.Helper()
		code, body := n.asks("/api/app/pause", wire.Paused{ID: "u", Phase: "none", Ask: id})
		var got struct{ Lead *wire.Command }
		if code != 200 || json.Unmarshal([]byte(body), &got) != nil {
			t.Fatal(code, body)
		}
		return got.Lead
	}
	if c := who(work); c != nil {
		t.Errorf("one without a conversation knows nothing: %+v", c)
	}
	n.happen(me, wire.Event{Kind: wire.Agent, ID: "talk", Account: "c"})
	if c := who(work); c == nil || c.Session != me || c.Agent != "talk" || c.Account != "c" || c.Folder != "/w" || c.Role != wire.Coordinator || c.Text != "The shop" {
		t.Errorf("%+v", c)
	}
	if c := who(own); c != nil {
		t.Errorf("what a private session wrote goes to an outside model: %+v", c)
	}
	for what, id := range map[string]string{"nobody": me, "no session": "x"} {
		if c := who(id); c != nil {
			t.Errorf("%s leads it, but %+v is asked", what, c)
		}
	}
	if x := n.srv.updates.get(); x.Phase != wire.UpdateGathering || x.Steps != nil {
		t.Errorf("a question is taken for how far it is: %+v", x)
	}
	if code, _ := n.asks("/api/app/pause", wire.Paused{ID: "other", Ask: work}); code != 410 {
		t.Errorf("for another update: %d", code)
	}
	n.finish(me, "I wait")
	if c := who(work); c == nil || c.Session != me {
		t.Errorf("one that rests is not asked: %+v", c)
	}
	if code := n.do("phone", "", "POST", "/api/sessions/"+me+"/archive", map[string]bool{"ok": true}); code >= 300 {
		t.Fatal(code)
	}
	if c := who(work); c != nil {
		t.Errorf("one that was put away is asked: %+v", c)
	}
}

// With sessions that look themselves, a person only chooses where none of them knows.
func TestWhenAPersonChooses(t *testing.T) {
	now := time.Now()
	old := now.Add(-time.Hour).UnixMilli()
	times := UpdateTimes{Long: time.Minute}
	x := update{Phase: wire.UpdateGathering, Since: old, Steps: []wire.Step{{ID: "a", Kind: wire.StepHelper, Since: old, Said: wire.LookWorks}, {ID: "b", Kind: wire.StepRuns, Since: old}}}
	if got := x.choose(now, times); len(got) != 1 || !got["a"] {
		t.Errorf("with an app that cannot let them look: %v", got)
	}
	x.Looks = true
	if got := x.choose(now, times); len(got) != 0 {
		t.Errorf("it runs well: %v", got)
	}
	x.Steps[1].Person = true
	if got := x.choose(now, times); len(got) != 1 || !got["b"] {
		t.Errorf("nobody knows: %v", got)
	}
	x.Quiet = now.Add(time.Minute).UnixMilli()
	if got := x.choose(now, times); len(got) != 0 {
		t.Errorf("the person wants to wait on: %v", got)
	}
}

// The same question stays open over an update, and can be answered at each moment.
func TestAParkedQuestionIsAnswered(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	hello := wire.Hello{Run: "r1", Pauses: true, Keeps: true, Folders: []string{"/w"}, Accounts: []wire.Account{{ID: "c", Kind: wire.Claude, SignedIn: true}}}
	r, cut := n.connect("pc", "key", hello)
	id := n.begin(pc, "/w", "c", "", "")
	ask := func(id string, here bool) wire.Event {
		return wire.Event{Kind: wire.Ask, ID: id, Tool: "Bash", Text: "make " + id, Here: here}
	}
	n.happen(id, wire.Event{Kind: wire.Got, OK: true, ID: wire.User + ":" + n.srv.store.Pending(id)[0].ID}, ask("early", false), ask("later", false), ask("rights", true))
	n.srv.Prepare("")
	p := until(t, r, wire.PauseGather)
	tell := func(phase string) {
		t.Helper()
		if code, why := n.asks("/api/app/pause", wire.Paused{ID: p.ID, Run: "r1", Phase: phase}); code != 200 {
			t.Fatal(code, why)
		}
	}
	answer := func(ask string, ok bool) int {
		return n.do("phone", "", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": ask, "ok": ok})
	}
	tell(wire.UpdateHolding)
	if code := answer("early", true); code != 204 {
		t.Fatalf("while it is held: %d", code)
	}
	if c := command(t, r); c.Type != wire.Answer || c.ID != "early" || !c.OK {
		t.Errorf("the app does not hear it at once: %+v", c)
	}
	n.happen(id, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{"early", "later", "rights"}})
	tell(wire.UpdateParked)
	if x := n.session(id); !x.Parked || x.State != wire.Asking {
		t.Fatalf("%+v", x)
	}
	if x := need(n.session(id), 0, hush{}, false, false); x == nil || x.Kind != wire.NeedAsk {
		t.Errorf("nobody hears that it asks: %+v", x)
	}
	cut()
	for n.srv.linkOf(pc) != nil {
		time.Sleep(time.Millisecond)
	}
	if code := answer("rights", true); code != 403 {
		t.Errorf("more rights from a phone: %d", code)
	}
	if code := n.do("pc", "key", "POST", "/api/sessions/"+id+"/answer", map[string]any{"id": "later", "ok": true}); code != 403 {
		t.Errorf("a computer with agents approves: %d", code)
	}
	if code := answer("later", true); code != 204 {
		t.Errorf("while its computer is away: %d", code)
	}
	if code := answer("later", false); code != 409 {
		t.Errorf("answered twice: %d", code)
	}
	hello.Run = "r2"
	r, _ = n.connect("pc", "key", hello)
	for _, want := range []string{"early", "later"} {
		if c := command(t, r); c.Type != wire.Answer || c.ID != want || !c.OK {
			t.Errorf("%+v, want the answer to %s", c, want)
		}
	}
	if x := n.session(id); !x.Parked || x.State != wire.Asking {
		t.Errorf("it goes on with a question open: %+v", x)
	}
	// The last answer, in the window of that computer.
	n.happen(id, wire.Event{Kind: wire.Answer, ID: "rights", OK: true})
	if x := n.session(id); x.Parked || x.State != wire.Running {
		t.Errorf("%+v", x)
	}
	for {
		c := command(t, r)
		if c.Type == wire.Answer { // sent again
			continue
		}
		if c.Type != wire.User || !c.On || !strings.Contains(c.Text, "- Bash: make early\n- Bash: make later\n- Bash: make rights") {
			t.Errorf("%+v", c)
		}
		break
	}
}
