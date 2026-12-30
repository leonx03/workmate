package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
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
func TestASupervisorHearsNothingOfAnUpdate(t *testing.T) {
	n, pc := supervisorNet(t)
	me := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	if _, err := n.ask(wire.SupervisorAsk{Session: me, Do: "start", Text: "do it"}); err != "" {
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
// is not for the supervisor.
func TestWhoIsAskedForASession(t *testing.T) {
	n, pc := supervisorNet(t)
	me := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	starts := func(q wire.SupervisorAsk) string {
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
	work, own := starts(wire.SupervisorAsk{}), starts(wire.SupervisorAsk{Model: "qwen"})
	if !n.session(own).Own {
		t.Fatalf("%+v", n.session(own))
	}
	n.sets(update{ID: "u", Computer: pc, Phase: wire.UpdateGathering})
	who := func(id string) *wire.Command {
		t.Helper()
		code, body := n.asks("/api/app/pause", wire.Paused{ID: "u", Phase: "none", Ask: id})
		var got struct {
			Supervisor *wire.Command `json:"lead"`
		}
		if code != 200 || json.Unmarshal([]byte(body), &got) != nil {
			t.Fatal(code, body)
		}
		return got.Supervisor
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

// holding is a computer with an update that waits for one long step. The app knows that
// update when it links, or the server would let it begin anew, at some moment.
func (n *net) holding(id string, tries int) (pc string, r *bufio.Reader) {
	pc = n.join("pc", "key")
	n.join("phone", "")
	n.sets(update{ID: id, Computer: pc, Run: "r1", Phase: wire.UpdateGathering, Since: time.Now().UnixMilli(), Tries: tries, Looks: true,
		Steps: []wire.Step{{ID: "a", Kind: wire.StepHelper, Text: "tests", Since: 5}}})
	r, _ = n.connect("pc", "key", wire.Hello{Run: "r1", Pauses: true, Paused: id, Folders: []string{"/w"}, Accounts: []wire.Account{{ID: "c", Kind: wire.Claude, SignedIn: true}}})
	return pc, r
}

func (n *net) press(peer, key, path, id, do string) (int, string) {
	n.t.Helper()
	resp := n.request(n.t.Context(), peer, key, "POST", path, map[string]string{"id": id, "do": do, "step": "a"})
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// A computer that runs agents has none of the buttons, whichever way it comes in.
func TestWhoMayPressTheButtonsOfAnUpdate(t *testing.T) {
	n := newNet(t)
	_, r := n.holding("u", mostVain)
	n.join("browser-on-pc", "")
	n.join("other", "key2")
	n.connect("other", "key2", wire.Hello{Addrs: []string{"addr-of-browser-on-pc"}})
	for _, do := range []string{"stop", "wait", "cancel", "close"} {
		for what, x := range map[string][3]string{
			"the computer":              {"pc", "key", "/api/update"},
			"another computer":          {"other", "key2", "/api/update"},
			"a browser beside an agent": {"browser-on-pc", "", "/api/update"},
			"the window of another one": {"other", "key2", "/api/app/update"},
			"a phone as the app":        {"phone", "", "/api/app/update"},
			"a stranger":                {"stranger", "", "/api/update"},
		} {
			if code, _ := n.press(x[0], x[1], x[2], "u", do); code != 403 {
				t.Errorf("%s: %s: %d", what, do, code)
			}
		}
	}
	// To begin one, or not to wait any more, is never for the server: the app does it
	// itself, for who sits there. So nobody gets that here, also not that computer.
	for _, do := range []string{wire.UpdateStart, wire.UpdateNow} {
		for _, id := range []string{"u", ""} {
			for what, x := range map[string][3]string{
				"the computer":              {"pc", "key", "/api/update"},
				"its window":                {"pc", "key", "/api/app/update"},
				"another computer":          {"other", "key2", "/api/update"},
				"a browser beside an agent": {"browser-on-pc", "", "/api/update"},
				"the window of another one": {"other", "key2", "/api/app/update"},
				"a phone":                   {"phone", "", "/api/update"},
				"a stranger":                {"stranger", "", "/api/update"},
			} {
				if code, _ := n.press(x[0], x[1], x[2], id, do); code != 403 {
					t.Errorf("%s: %s %q: %d", what, do, id, code)
				}
			}
		}
	}
	if x := n.srv.updates.get(); !x.active() || x.Quiet != 0 || x.Tries != mostVain || x.Now {
		t.Fatalf("one of them did something: %+v", x)
	}
	// The window of the computer itself may.
	if code, why := n.press("pc", "key", "/api/app/update", "u", "stop"); code != 204 {
		t.Fatal(code, why)
	}
	if p := until(t, r, wire.PauseStop); len(p.Only) != 1 || p.Only[0] != "a" || p.By != "the user" {
		t.Errorf("%+v", p)
	}
}

// Two people can press at once, or for an update that is over. Then the second one
// does nothing and hears that.
func TestTheButtonsOfAnUpdate(t *testing.T) {
	n := newNet(t)
	_, r := n.holding("u", 0)
	press := func(id, do string, want int, says string) {
		t.Helper()
		if code, why := n.press("phone", "", "/api/update", id, do); code != want || !strings.Contains(why, says) {
			t.Errorf("%s: %d %q", do, code, why)
		}
	}
	press("", "cancel", 400, "")
	press("u", "else", 400, "")
	press("u", "wait", 409, "nobody has to choose now")
	press("u", "close", 409, "still goes on")
	press("before", "cancel", 409, "over already")
	press("before", "stop", 409, "does not wait for this")
	press("u", "stop", 204, "")
	press("u", "stop", 409, "being stopped already")
	if err := n.srv.StopStep("a"); err != ErrStopping {
		t.Errorf("the command does it once more: %v", err)
	}
	n.srv.updates.change("u", func(x *update) { x.Tries = mostVain })
	press("u", "wait", 204, "")
	press("u", "wait", 409, "nobody has to choose now")
	if x := n.srv.updates.get(); x.Tries != 0 || x.Quiet < time.Now().Add(29*time.Minute).UnixMilli() {
		t.Errorf("%+v", x)
	}
	press("u", "cancel", 204, "")
	press("u", "cancel", 409, "over already")
	press("u", "stop", 409, "does not wait for this")
	press("u", "wait", 409, "over already")
	if n.srv.CallOff() != ErrNoUpdate {
		t.Error("the command calls it off once more")
	}
	// The app heard each of them once, and in this order.
	for _, want := range []string{wire.PauseStop, wire.PauseGather, wire.PauseLift} {
		if c := command(t, r); c.Pause == nil || c.Pause.Do != want {
			t.Errorf("%+v, not %s", c, want)
		}
	}
	press("u", "close", 204, "")
	press("u", "close", 204, "")
	if n.srv.updateShown() != nil {
		t.Error("it still shows")
	}
	n.sets(update{ID: "next", Phase: wire.UpdateGathering})
	press("u", "cancel", 409, "over already")
	press("u", "close", 409, "over already")
	if x := n.srv.updates.get(); !x.active() || x.Closed {
		t.Errorf("an old page ended another update: %+v", x)
	}
}

// A wish to wait on from a page is the answer to what the script heard. The next
// time a person is asked anew.
func TestWaitingOnFromThePageAnswersTheScriptToo(t *testing.T) {
	n := newNet(t)
	n.holding("u", mostVain)
	if x := n.srv.UpdateState(false); x.Code != UpdateChoose {
		t.Fatalf("%+v", x)
	}
	if code, why := n.press("phone", "", "/api/update", "u", "wait"); code != 204 {
		t.Fatal(code, why)
	}
	n.srv.updates.change("u", func(x *update) { x.Tries, x.Quiet = mostVain, 0 })
	if x := n.srv.UpdateState(true); x.Code != UpdateChoose {
		t.Errorf("the script waits on without a person: %+v", x)
	}
}

// clocked is an update that waits for a person, in a test with a clock of its own. Such
// a clock does not run while something is on a network, so there is none here.
type clocked struct {
	open
	app *link
	is  *shownUpdate // what the page shows
}

func newClocked(t *testing.T) *clocked {
	srv, err := New(Options{Dir: t.TempDir(), HostOK: func(string) bool { return true },
		Identify: func(*http.Request) (wire.Peer, error) { return wire.Peer{ID: "phone", Name: "phone", Addr: "far"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	c := &clocked{open: (&net{t, srv, ""}).open(), app: &link{id: "pc", out: make(chan wire.Command, 64), stop: make(chan struct{})}}
	srv.computers["pc"] = c.app
	c.press("wait") // so that the server knows the phone
	if err := srv.Approve(srv.Devices()[0].ID); err != nil {
		t.Fatal(err)
	}
	c.sets(update{ID: "u", Computer: "pc", Phase: wire.UpdateGathering, Since: time.Now().UnixMilli(), Looks: true,
		Steps: []wire.Step{{ID: "a", Kind: wire.StepHelper, Text: "tests", Since: 5, Person: true}}})
	srv.beside(func() { srv.watchUpdate("u") })
	return c
}

func (c *clocked) press(do string) int {
	r := httptest.NewRequest("POST", "/api/update", strings.NewReader(`{"id":"u","do":"`+do+`","step":"a"}`))
	r.Header.Set("X-Workmate", "1")
	w := httptest.NewRecorder()
	c.srv.ServeHTTP(w, r)
	return w.Code
}

// after lets time go by, and looks whether the page shows this phase then, and whether
// it asks a person.
func (c *clocked) after(d time.Duration, phase string, asks bool) {
	c.t.Helper()
	time.Sleep(d)
	synctest.Wait()
	if list := c.updates(); len(list) > 0 {
		c.is = list[len(list)-1]
	}
	if c.is == nil || c.is.Phase != phase || c.is.Choose != asks {
		c.t.Fatalf("after %s: %+v", d, c.is)
	}
}

// off looks whether the update was called off for this reason, and all goes on.
func (c *clocked) off(why string) {
	c.t.Helper()
	if c.is.Why != why {
		c.t.Errorf("%+v", c.is)
	}
	var last wire.Command
	for len(c.app.out) > 0 {
		last = <-c.app.out
	}
	if last.Pause == nil || last.Pause.Do != wire.PauseLift {
		c.t.Errorf("the app does not let all go on: %+v", last)
	}
	time.Sleep(time.Minute) // nobody watches it any more
}

// Once a person has to choose, the script has ended. Who then waits on from a page is
// asked again, and has the usual time to choose from then on.
func TestWaitingOnWithoutAScript(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newClocked(t)
		c.after(20*time.Minute, wire.UpdateGathering, true)
		for range 3 {
			if code := c.press("wait"); code != 204 {
				t.Fatal(code)
			}
			c.after(time.Second, wire.UpdateGathering, false)
			for range 5 { // once more puts nothing off
				c.after(5*time.Minute, wire.UpdateGathering, false)
				if code := c.press("wait"); code != 409 {
					t.Error(code)
				}
			}
			c.after(4*time.Minute, wire.UpdateGathering, false)
			c.after(time.Minute+10*time.Second, wire.UpdateGathering, true)
			c.after(28*time.Minute, wire.UpdateGathering, true) // and still can choose
		}
		c.after(3*time.Minute, wire.UpdateOff, false)
		c.off("nobody waited for it any more")
	})
}

// Without a wish to wait on, 30 minutes without the script are enough.
func TestAScriptThatIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newClocked(t)
		c.after(10*time.Minute, wire.UpdateGathering, true)
		c.srv.UpdateState(false) // the last time that it asks
		c.after(29*time.Minute, wire.UpdateGathering, true)
		c.after(2*time.Minute, wire.UpdateOff, false)
		c.off("nobody waited for it any more")
	})
}

// A wish to wait on does not make it last longer once all is ready.
func TestReadyAfterWaitingOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newClocked(t)
		c.after(20*time.Minute, wire.UpdateGathering, true)
		if code := c.press("wait"); code != 204 {
			t.Fatal(code)
		}
		c.srv.updates.change("u", func(x *update) { x.Phase, x.Steps = wire.UpdateReady, []wire.Step{} })
		c.after(9*time.Minute, wire.UpdateReady, false)
		c.after(2*time.Minute, wire.UpdateOff, false)
		c.off("nothing was replaced for too long")
	})
}

// updates gives what the page got of an update since the last time.
func (p open) updates() (list []*shownUpdate) {
	p.t.Helper()
	for len(p.w.out) > 0 {
		if data, ok := strings.CutPrefix(strings.TrimSpace(string(<-p.w.out)), "event: update\ndata: "); ok {
			var x *shownUpdate
			if err := json.Unmarshal([]byte(data), &x); err != nil {
				p.t.Fatal(err)
			}
			list = append(list, x)
		}
	}
	return list
}

func TestThePageFollowsAnUpdate(t *testing.T) {
	n := newNet(t)
	pc := n.join("pc", "key")
	n.join("phone", "")
	hello := wire.Hello{Run: "r1", Pauses: true, Folders: []string{"/w"}, Accounts: []wire.Account{{ID: "c", Kind: wire.Claude, SignedIn: true}}}
	r, cut := n.connect("pc", "key", hello)
	goes, stops, asks := n.begin(pc, "/w", "c", "", ""), n.begin(pc, "/w", "c", "", ""), n.begin(pc, "/w", "c", "", "")
	for _, id := range []string{goes, stops, asks} {
		n.happen(id, wire.Event{Kind: wire.Got, OK: true, ID: wire.User + ":" + n.srv.store.Pending(id)[0].ID})
	}
	p := n.open()
	n.srv.Prepare("")
	id := until(t, r, wire.PauseGather).ID
	tell := func(phase string, steps ...wire.Step) {
		t.Helper()
		if code, why := n.asks("/api/app/pause", wire.Paused{ID: id, Run: "r1", Phase: phase, Steps: steps, Looks: true}); code != 200 {
			t.Fatal(code, why)
		}
	}
	last := func() *shownUpdate {
		t.Helper()
		list := p.updates()
		if len(list) == 0 {
			t.Fatal("the page hears nothing")
		}
		return list[len(list)-1]
	}
	if x := last(); x.ID != id || x.Computer != pc || x.Phase != wire.UpdateGathering || len(x.Steps) != 0 {
		t.Errorf("%+v", x)
	}
	seen := n.srv.updates.seen
	step := wire.Step{ID: "a", Session: goes, Kind: wire.StepHelper, Text: "<b>tests</b>", Since: 9, Sign: 10, Asked: goes, Said: wire.LookWorks, Why: "it goes on"}
	early := wire.Step{ID: "b", Session: stops, Kind: wire.StepBackground, Since: 5}
	tidy := wire.Step{ID: "c", Session: stops, Kind: wire.StepTidying, Since: 1}
	tell(wire.UpdateGathering, tidy, step, early)
	if x := last(); len(x.Steps) != 3 || x.Steps[0].ID != "b" || x.Steps[1].ID != "a" || x.Steps[2].Since != 0 || x.Choose || x.Steps[1].Why != "it goes on" || x.Steps[1].Title == "" || x.Steps[1].Text != "<b>tests</b>" {
		t.Errorf("%+v", x)
	}
	step.Sign, tidy.Since = 20, 2
	tell(wire.UpdateGathering, step, tidy, early)
	if list := p.updates(); len(list) != 0 {
		t.Errorf("a sign of life is news: %+v", list[0])
	}
	step.Person = true
	tell(wire.UpdateGathering, early, step)
	if x := last(); !x.Choose || !x.Steps[0].Long || x.Steps[0].ID != "a" || x.Steps[1].Long {
		t.Errorf("%+v", x)
	}
	if n.srv.updates.seen != seen {
		t.Error("an open page counts as a script that waits")
	}
	tell(wire.UpdateHolding)
	if x := last(); x.Phase != wire.UpdateHolding || x.Choose {
		t.Errorf("%+v", x)
	}
	n.happen(goes, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
	n.happen(stops, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate})
	n.happen(asks, wire.Event{Kind: wire.Ask, ID: "q"}, wire.Event{Kind: wire.Stopped, Cut: wire.CutUpdate, Asks: []string{"q"}})
	tell(wire.UpdateParked)
	if x := last(); x.Phase != wire.UpdateReady || len(x.Went) != 0 {
		t.Errorf("%+v", x)
	}
	cut()
	for n.srv.linkOf(pc) != nil {
		time.Sleep(time.Millisecond)
	}
	hello.Run = "r2"
	n.connect("pc", "key", hello)
	n.until("it is done", func() bool { return n.srv.updates.get().Phase == wire.UpdateDone })
	how := func() map[string]string {
		out := map[string]string{}
		for _, x := range n.srv.updateShown().Went {
			out[x.Session] = strings.TrimSpace(x.State + " " + x.Why)
		}
		return out
	}
	if got := how(); got[goes] != "waiting" || got[stops] != "waiting" || got[asks] != "asks" {
		t.Errorf("%v", got)
	}
	n.happen(goes, wire.Event{Kind: wire.Got, OK: true, ID: wire.User + ":" + n.srv.store.Pending(goes)[0].ID})
	n.happen(stops, wire.Event{Kind: wire.Stopped, Text: "the folder is gone"})
	if x := last(); x.Phase != wire.UpdateDone || len(x.Went) != 3 {
		t.Errorf("%+v", x)
	}
	n.happen(goes, wire.Event{Kind: wire.Done})
	if got := how(); got[goes] != "on" || got[stops] != "not the folder is gone" {
		t.Errorf("%v", got)
	}
	if code, why := n.press("phone", "", "/api/update", id, "close"); code != 204 {
		t.Fatal(code, why)
	}
	if x := last(); x != nil {
		t.Errorf("%+v", x)
	}
	// It stays closed for a page that opens later, also after a new start.
	if u, err := openUpdates(filepath.Join(n.srv.opt.Dir, "update.json"), UpdateTimes{}); err != nil || !u.now.Closed {
		t.Errorf("%+v %v", u, err)
	}
}

// The pages say that the old version is there again, and why, until somebody closes it.
func TestThePagesHearThatItWentBack(t *testing.T) {
	n := newNet(t)
	if n.srv.WentBack("nothing goes on") != ErrNoUpdate {
		t.Error("there was no update")
	}
	n.holding("u", 0)
	if err := n.srv.WentBack("it did not start"); err != nil {
		t.Fatal(err)
	}
	n.srv.updates.change("u", func(x *update) { x.Phase, x.Over = wire.UpdateDone, time.Now().UnixMilli() })
	if x := n.srv.updateShown(); x == nil || x.Back != "it did not start" || x.Left != "" {
		t.Errorf("%+v", x)
	}
	if err := n.srv.NotBack("it did not start", "the old app"); err != nil {
		t.Fatal(err)
	}
	if x := n.srv.updateShown(); x == nil || x.Back != "it did not start" || x.Left != "the old app" {
		t.Errorf("%+v", x)
	}
	if err := n.srv.WentBack("it did not start"); err != nil { // the next try did it
		t.Fatal(err)
	}
	if x := n.srv.updateShown(); x == nil || x.Left != "" {
		t.Errorf("%+v", x)
	}
	if code, why := n.press("phone", "", "/api/update", "u", "close"); code != 204 || n.srv.updateShown() != nil {
		t.Errorf("%d %s", code, why)
	}
}

func TestAComputerSaysWhichVersionIsReady(t *testing.T) {
	n := newNet(t)
	n.join("pc", "key")
	n.connect("pc", "key", wire.Hello{Run: "r1", Pauses: true, Offer: &wire.Offer{ID: "o", Version: "1234567", At: 5}})
	if c := n.srv.state().Computers; len(c) != 1 || c[0].Offer == nil || c[0].Offer.ID != "o" {
		t.Errorf("%+v", c)
	}
}

// What a computer says of a version comes from elsewhere, so the server takes no more of
// it than an app sends.
func TestTheServerLimitsWhatIsNew(t *testing.T) {
	long, html := strings.Repeat("é", 5000), "<b>bold</b> [a](https://example.com)"
	for _, c := range []struct {
		what      string
		has, want wire.Offer
	}{
		{"an app from before this", wire.Offer{ID: "o", Version: "1234567", At: 5}, wire.Offer{ID: "o", Version: "1234567", At: 5}},
		{"a release", wire.Offer{ID: "o", Name: "2026.12.28.2", News: []string{html}, More: 4, Docker: true}, wire.Offer{ID: "o", Name: "2026.12.28.2", News: []string{html}, More: 4, Docker: true}},
		{"too much", wire.Offer{ID: long, Version: long, Name: "2026.12.28", News: []string{long, " \n\u202e ", "two\nlines", "3", "4"}, More: 1 << 40},
			wire.Offer{ID: strings.Repeat("é", 63) + "…", Version: strings.Repeat("é", 39) + "…", Name: "2026.12.28", News: []string{strings.Repeat("é", wire.OfferLetters-1) + "…", "two lines", "3"}, More: 9999}},
		{"less than nothing", wire.Offer{ID: "o", Name: "2026.12.28", More: -1}, wire.Offer{ID: "o", Name: "2026.12.28"}},
		{"no name of a release", wire.Offer{ID: "o", Name: "../../../example/other", News: []string{"a"}, More: 1, Docker: true}, wire.Offer{ID: "o", Docker: true}},
	} {
		t.Run(c.what, func(t *testing.T) {
			n := newNet(t)
			n.join("pc", "key")
			n.connect("pc", "key", wire.Hello{Run: "r1", Pauses: true, Offer: &c.has})
			if got := n.srv.state().Computers; len(got) != 1 || got[0].Offer == nil || !reflect.DeepEqual(*got[0].Offer, c.want) {
				t.Errorf("%+v", got[0].Offer)
			}
		})
	}
}
