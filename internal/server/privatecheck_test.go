package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/sift"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// These have the form of a value, and are put together here so that no text in this file has it.
var (
	aToken = "ghp_" + strings.Repeat("aB3dE6gH9", 4)
	aCard  = "4111 1111 " + "1111 1111"
	aPDF   = "%PDF-" + "1.7 zebrapage"
)

type checked struct {
	Goes  int64
	Busy  bool
	Keep  bool
	Steps []store.PrivateStep
}

func (k *askNet) reads(id, more string) (x checked, text string) {
	k.t.Helper()
	code, text := k.text("phone", "GET", "/api/privates?thread="+id+more, nil)
	if code != 200 || json.Unmarshal([]byte(text), &x) != nil {
		k.t.Fatalf("%d %s", code, text)
	}
	return x, text
}

// begun has a thread at work without an ask, with these steps.
func (k *askNet) begun(steps ...wire.Event) (id string) {
	k.t.Helper()
	id = k.says(map[string]any{"do": "start", "once": store.NewID(), "word": wire.WordPrivate, "computer": k.pc, "account": "o", "model": "zebramodel", "task": theTask}, 200)[0]
	k.is(id, wire.PrivateBegan, "")
	for i := range steps {
		steps[i].Src, steps[i].N = "s", int64(i+1)
	}
	if code, text := k.tells("pc", "key", "steps", wire.PrivateSteps{Thread: id, Steps: steps}); code != http.StatusNoContent {
		k.t.Fatalf("%d %s", code, text)
	}
	return id
}

// What the thread said goes through the check before a page gets it: in each field that can hold a
// value, also when it cannot look. A person can ask for one step all the same, and gets only that one.
func TestTheCheckBeforeAPersonReads(t *testing.T) {
	k := newAskNet(t)
	id := k.begun(
		wire.Event{Kind: wire.Text, Text: "zebrafree"},
		wire.Event{Kind: wire.Text, Text: "zebratoken\nis " + aToken},
		wire.Event{Kind: wire.Tool, ID: "zebraid", Tool: "Read", Text: "zebracall", Detail: "zebracard " + aCard},
		wire.Event{Kind: wire.Tool, ID: "x", Tool: "zebratool " + aToken, Text: "x"},
		wire.Event{Kind: wire.Tool, ID: aToken, Tool: "zebranumber", Text: "x"},
		wire.Event{Kind: wire.Text, Text: aPDF},
	)
	look := func(who, text string) {
		t.Helper()
		var x checked
		if err := json.Unmarshal([]byte(text), &x); err != nil || len(x.Steps) != 7 {
			t.Fatalf("%s: %v: %s", who, err, text)
		}
		for _, secret := range []string{aToken, aCard, "zebratoken", "zebraid", "zebracall", "zebracard", "zebratool", "zebranumber", "zebrapage"} {
			if strings.Contains(text, secret) {
				t.Errorf("%s gets %s", who, secret)
			}
		}
		want := []*store.PrivateStop{nil, nil, {Found: []sift.Found{{Kind: sift.Token, Number: 1, Line: 2}}}, {Found: []sift.Found{{Kind: sift.Card, Number: 1, Line: 1}}}, {Found: []sift.Found{{Kind: sift.Token, Number: 1, Line: 1}}}, {Found: []sift.Found{{Kind: sift.Token, Number: 1, Line: 2}}}, {Blind: true}}
		for i, step := range x.Steps {
			if !reflect.DeepEqual(step.Stop, want[i]) {
				t.Errorf("%s: step %d: %+v", who, i, step.Stop)
			}
		}
		if x.Steps[0].Text != theTask || x.Steps[1].Text != "zebrafree" || x.Steps[3].Kind != wire.Tool {
			t.Errorf("%s: what is free is not there: %s", who, text)
		}
	}
	x, text := k.reads(id, "")
	look("a phone", text)
	_, text = k.tells("pc", "key", "look", privateLooks{Thread: id})
	look("the window of its computer", text)
	one, text := k.reads(id, fmt.Sprintf("&show=%d", x.Steps[3].Seq))
	if len(one.Steps) != 1 || one.Steps[0].Detail != "zebracard "+aCard || one.Steps[0].Stop != nil || strings.Contains(text, aToken) {
		t.Errorf("the one that a person asks for: %s", text)
	}
	_, text = k.reads(id, "")
	look("a phone after that", text)

	// The reason of an end can hold the words of a program.
	k.is(id, wire.PrivateEnded, "zebrareason "+aToken)
	if ends := k.sees("phone").Ends; len(ends) != 1 || strings.Contains(fmt.Sprint(ends), "zebrareason") || !strings.Contains(ends[0].Why, "holds back") {
		t.Errorf("the end is %+v", ends)
	}
	if text := k.log.String(); strings.Contains(text, aToken) || strings.Contains(text, "zebra") {
		t.Errorf("the log has %s", text)
	}
}

// Who asked wrote the choices, so a value in one of them would bring it back. That is refused, and who
// asked hears only that there is no answer.
func TestAValueInALaidDownAnswer(t *testing.T) {
	k := newAskNet(t)
	form := []laid.Question{{Name: "kind", Choices: []string{"letter", "card " + aCard}}}
	if _, no := k.ask(wire.SupervisorAsk{Session: k.boss, Do: wire.AskPrivate, Text: theTask, Form: form}); no != "" {
		t.Fatal(no)
	}
	id := k.says(k.starts(k.sees("phone").Asks[0]), 200)[0]
	k.is(id, wire.PrivateBegan, "")
	k.hears("at work")
	for i := range mostPrivateTries {
		code, text := k.tells("pc", "key", "answer", wire.PrivateAnswer{Thread: id, Answers: []laid.Answer{{Question: "kind", Choice: "card " + aCard}}})
		if code != 200 || strings.Contains(text, `"ok":true`) || strings.Contains(text, aCard) || !strings.Contains(text, "looks like a key") {
			t.Errorf("try %d: %d %s", i+1, code, text)
		}
	}
	k.hears("finished\nfinished without an answer")
}

// The day begins with the last step or word, and what still has to begin or has to stay has none.
func TestWhenADayIsOver(t *testing.T) {
	x := store.PrivateThread{Updated: 5}
	day := (24 * time.Hour).Milliseconds()
	for want, change := range map[int64]func(*store.PrivateThread){
		5 + day: func(*store.PrivateThread) {}, 9 + day: func(x *store.PrivateThread) { x.Updated = 9 },
	} {
		y := x
		if change(&y); goesAt(y) != want {
			t.Errorf("%d and not %d", goesAt(y), want)
		}
	}
	for what, change := range map[string]func(*store.PrivateThread){
		"waits": func(x *store.PrivateThread) { x.Waits = true }, "stays": func(x *store.PrivateThread) { x.Keep = true }, "is of a key change": func(x *store.PrivateThread) { x.Key = "k" },
	} {
		y := x
		if change(&y); goesAt(y) != 0 {
			t.Errorf("one that %s goes", what)
		}
	}
}

// A day after its end a thread is gone, also without an answer and after a new start of the server.
// One that a person keeps stays, until they do not keep it any more.
func TestAThreadClearsItselfUp(t *testing.T) {
	k := newAskNet(t)
	kept, plain := k.begun(), k.begun()
	asked := k.says(k.starts(k.asks()), 200)[0]
	k.is(asked, wire.PrivateBegan, "")
	k.hears("at work")
	waits := k.says(map[string]any{"do": "start", "once": "w", "word": wire.WordPrivate, "computer": k.pc, "account": "o", "model": "zebramodel", "task": "x"}, 200)[0]
	k.says(map[string]any{"do": "keep", "thread": kept, "keep": true}, 200)
	if x, _ := k.reads(kept, ""); !x.Keep || x.Goes != 0 {
		t.Errorf("one that stays: %+v", x)
	}
	if x, _ := k.reads(plain, ""); x.Keep || time.Until(time.UnixMilli(x.Goes)).Round(time.Hour) != 24*time.Hour {
		t.Errorf("another one goes at %d", x.Goes)
	}
	if n := len(k.sees("phone").Threads); n != 4 {
		t.Fatalf("%d threads", n)
	}

	opt := k.srv.opt
	k.srv.Close()
	was := privateStays
	privateStays = 300 * time.Millisecond // a very short day, which can be over before the new start
	s, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close(); privateStays = was }()
	left := func() (ids []string) {
		st, err := s.privates.open(false)
		if err != nil || st == nil {
			t.Fatal(err)
		}
		list, _ := st.List()
		for _, x := range list {
			ids = append(ids, x.ID.String())
		}
		slices.Sort(ids)
		return ids
	}
	eventually := func(what string, want ...string) {
		t.Helper()
		slices.Sort(want)
		for end := time.Now().Add(5 * time.Second); !slices.Equal(left(), want); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: %q is left and not %q", what, left(), want)
			}
		}
	}
	eventually("after the new start", kept, waits)
	if err := s.onPrivate(privateSays{Do: "keep", Thread: kept}, "", ""); err != nil {
		t.Fatal(err)
	}
	s.privateNews("")
	eventually("not kept any more", waits)
	s.asks.mu.Lock()
	defer s.asks.mu.Unlock()
	if len(s.asks.all) != 1 {
		t.Fatalf("%d asks", len(s.asks.all))
	}
	if text, over, _ := s.askNews(s.asks.all[0]); !over || text != "finished\nfinished without an answer" { // told once its computer is on
		t.Errorf("who asked hears %q", text)
	}
}

// A phone hears of a private thread with one of three texts, of which none says that it is private,
// and each word of a person makes room for the next.
func TestTheNoticesOfPrivateThreads(t *testing.T) {
	k := newAskNet(t)
	p := &pushNet{keyNet: &keyNet{net: k.net}, push: newPushService(t), phone: newBrowser("the-phone")}
	p.push.leadTo(k.srv)
	if code, _ := k.text("browser", "POST", "/api/notices", newBrowser("a-browser").asks()); code != http.StatusForbidden {
		t.Errorf("a page on a computer with agents: %d", code)
	}
	p.switchOn("phone", p.phone)
	n := 0
	next := func(when, want string) {
		t.Helper()
		n++
		all := p.came(n)
		if got := p.reads(all[n-1]); got != want {
			t.Errorf("%s: %q, and not %q", when, got, want)
		}
		if open := fmt.Sprint(all[n-1].header, all[n-1].path); strings.Contains(open, "zebra") || strings.Contains(open, "private") || len(all[n-1].body) != len(all[0].body) {
			t.Errorf("%s: it can be told from another: %s", when, open)
		}
	}
	const works, fails, needs = "A thread worked.", "A thread did not work.", "A thread needs you."
	x := k.asks()
	next("an ask", needs)
	ids := k.says(k.starts(x, "/f/1", "/f/2"), 200)
	k.is(ids[0], wire.PrivateBegan, "")
	k.is(ids[1], wire.PrivateBegan, "")
	k.answers(ids[0], "letter", "no")
	p.no(n)
	k.answers(ids[1], "letter", "no")
	next("the answer of the last one", works)
	k.says(map[string]any{"do": "delete", "thread": ids[0]}, 200)
	k.is(ids[1], wire.PrivateEnded, "zebrareason")
	next("one that ended", fails)
	id := k.begun(wire.Event{Kind: wire.Agent, ID: "talk"}, wire.Event{Kind: wire.Done}, wire.Event{Kind: wire.Measured}) // as the app sends it after the end
	next("one without an ask", works)
	if x, _ := k.reads(id, ""); x.Busy {
		t.Error("a turn that ended goes on")
	}
	k.says(map[string]any{"do": "say", "once": "s", "thread": id, "text": "x"}, 200)
	if x, _ := k.reads(id, ""); !x.Busy {
		t.Error("nobody sees that it is at work")
	}
	k.says(map[string]any{"do": "stop", "thread": id}, 200)
	k.until("it can ask again", func() bool { return k.srv.askable(k.boss) })
	id = k.says(k.starts(k.asks()), 200)[0]
	next("another ask", needs)
	k.is(id, wire.PrivateFailed, "zebrareason")
	next("one that did not start", fails)
	if b, _ := os.ReadFile(filepath.Join(k.srv.opt.Dir, noticesFile)); strings.Contains(string(b), "zebra") || strings.Contains(string(b), id) {
		t.Errorf("the file of the notices has it: %s", b)
	}
}

// A page hears where one can start, and with which word, only of what it may see.
func TestWhereAPrivateThreadCanStart(t *testing.T) {
	k := newAskNet(t)
	var x struct{ On, Closed []string }
	_, text := k.text("phone", "GET", "/api/privates", nil)
	if json.Unmarshal([]byte(text), &x); !slices.Contains(x.On, k.pc) || !slices.Contains(x.On, k.other) || !slices.Equal(x.Closed, []string{k.pc}) {
		t.Errorf("a phone: %s", text)
	}
	resp := k.request(t.Context(), "other", "key2", "POST", "/api/app/private/look", privateLooks{})
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if x.On, x.Closed = nil, nil; json.Unmarshal(b, &x) != nil || !slices.Equal(x.On, []string{k.other}) || len(x.Closed) != 0 || strings.Contains(string(b), k.pc) {
		t.Errorf("the window of another computer: %s", b)
	}
}
