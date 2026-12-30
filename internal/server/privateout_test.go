package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/sift"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// rests gives a private thread that did its work.
func (k *askNet) rests() string {
	k.t.Helper()
	id := k.says(map[string]any{"do": "start", "once": store.NewID(), "computer": k.pc, "account": "o", "model": "zebramodel", "task": "x", "word": wire.WordPrivate}, 200)[0]
	k.order(wire.PrivateStart)
	k.is(id, wire.PrivateBegan, "")
	if code, text := k.tells("pc", "key", "steps", wire.PrivateSteps{Thread: id, Steps: []wire.Event{{Kind: wire.Text, Text: "made", Src: "s", N: 1}, {Kind: wire.Done, Src: "s", N: 2}}}); code != http.StatusNoContent {
		k.t.Fatalf("%d %s", code, text)
	}
	return id
}

type saidOut struct {
	code int
	text string
}

// takes asks for something out of a thread, on the phone or in the window of its computer.
func (k *askNet) takes(where, id string, o wire.PrivateOut) chan saidOut {
	said, body := make(chan saidOut, 1), map[string]any{"do": "take", "thread": id, "out": o}
	go func() {
		var x saidOut
		if where == "phone" {
			x.code, x.text = k.text("phone", "POST", "/api/privates", body)
		} else {
			x.code, x.text = k.tells(where, map[string]string{"pc": "key", "other": "key2"}[where], "word", body)
		}
		said <- x
	}()
	return said
}

func (k *askNet) took(peer, key string, q wire.PrivateOutcome) {
	k.t.Helper()
	if code, text := k.tells(peer, key, "out", q); code != http.StatusNoContent {
		k.t.Fatalf("%d %s", code, text)
	}
}

var (
	outList    = wire.PrivateOut{Do: wire.OutFiles}
	outOne     = wire.PrivateOut{Do: wire.OutFile, File: "x"}
	outCommits = wire.PrivateOut{Do: wire.OutCommits}
	outTake    = wire.PrivateOut{Do: wire.OutTake, Look: "x"}
	outBranch  = wire.PrivateOut{Do: wire.OutTake, Look: "x", Folder: "/zebraproject", Anyway: true}
)

func TestWhoTakesSomethingOut(t *testing.T) {
	k := newAskNet(t)
	id := k.rests()
	refused := func(what, where, thread string, o wire.PrivateOut, code int, why string) {
		t.Helper()
		select {
		case x := <-k.takes(where, thread, o):
			if x.code != code || !strings.Contains(x.text, why) {
				t.Errorf("%s: %d %s", what, x.code, x.text)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: it goes to the app", what)
		}
	}
	for _, o := range []wire.PrivateOut{outList, outOne, outCommits, outTake, outBranch} {
		for _, c := range []struct{ peer, key string }{{"browser", ""}, {"pc", "key"}, {"other", "key2"}} {
			if code := k.do(c.peer, c.key, "POST", "/api/privates", map[string]any{"do": "take", "thread": id, "out": o}); code != http.StatusForbidden {
				t.Errorf("%s with %s: %d", c.peer, o.Do, code)
			}
		}
		refused("the window of another computer, "+o.Do, "other", id, o, http.StatusNotFound, errNoPrivate.Error())
		refused("one that is not there, "+o.Do, "pc", store.NewID(), o, http.StatusNotFound, errNoPrivate.Error())
	}
	for _, o := range []wire.PrivateOut{outList, outOne, outTake} {
		refused("a phone with a file, "+o.Do, "phone", id, o, http.StatusForbidden, errOutHere.Error())
	}
	for _, o := range []wire.PrivateOut{{}, {Do: "x"}, {ID: "x", Do: wire.OutFiles}, {Do: wire.OutFiles, File: "x"}, {Do: wire.OutFile}, {Do: wire.OutTake}, {Do: wire.OutTake, Folder: "x"}, {Do: wire.OutCommits, Folder: "x"}, {Do: wire.OutCommits, Anyway: true}, {Do: wire.OutTake, Look: strings.Repeat("x", 300)}, {Do: wire.OutTake, Look: "x", Folder: strings.Repeat("x", 5000)}} {
		refused("an odd word", "pc", id, o, http.StatusBadRequest, "")
	}
	if code, _ := k.tells("pc", "key", "word", map[string]any{"do": "take", "thread": id}); code != http.StatusBadRequest {
		t.Errorf("without what it wants: %d", code)
	}
	// Nobody with a tool can: a thread that leads has only the word to ask for a private one.
	for _, do := range []string{"take", "out", wire.OutFiles, wire.OutCommits, wire.PrivateTake} {
		if _, no := k.ask(wire.SupervisorAsk{Session: k.boss, Do: do, Text: id}); no == "" {
			t.Errorf("a thread that leads can %s", do)
		}
	}

	// At work, not begun, over, and with an app that does not know it.
	if st, _ := k.srv.privates.open(false); st != nil {
		x, _ := store.ReadPrivateID(id)
		if _, err := st.Append(x, wire.Event{Kind: wire.Text, At: 1, Text: "more"}); err != nil {
			t.Fatal(err)
		}
		refused("at work", "phone", id, outCommits, http.StatusConflict, errOutWork.Error())
		refused("at work, in the window", "pc", id, outList, http.StatusConflict, errOutWork.Error())
		if _, err := st.Append(x, wire.Event{Kind: wire.Done, At: 1}); err != nil {
			t.Fatal(err)
		}
	}
	early := k.says(map[string]any{"do": "start", "once": store.NewID(), "computer": k.pc, "account": "o", "model": "zebramodel", "task": "x", "word": wire.WordPrivate}, 200)[0]
	refused("not begun", "phone", early, outCommits, http.StatusConflict, errPrivateSoon.Error())
	k.says(map[string]any{"do": "delete", "thread": early}, 200)
	refused("over", "phone", early, outCommits, http.StatusGone, errPrivateGone.Error())
	if list := k.outs(); !slices.Equal(list, []string{k.pc}) {
		t.Errorf("the page hears that it can on %q", list)
	}
	k.hello.Takes = false
	k.links()
	refused("an older app", "phone", id, outCommits, http.StatusConflict, errPrivateApp.Error())
	if list := k.outs(); len(list) != 0 {
		t.Errorf("with an older app the page hears that it can on %q", list)
	}
	k.srv.desks.mu.Lock()
	k.srv.desks.all["s"] = &desktop{Desktop: wire.Desktop{State: wire.DeskLive}, by: k.srv.linkOf(k.pc)}
	k.srv.desks.mu.Unlock()
	refused("while a session has the desktop", "pc", id, outList, http.StatusForbidden, errPrivateSeen.Error())
}

func (k *askNet) outs() []string {
	k.t.Helper()
	var x struct{ Out []string }
	_, text := k.text("phone", "GET", "/api/privates", nil)
	if json.Unmarshal([]byte(text), &x) != nil {
		k.t.Fatal(text)
	}
	return x.Out
}

// The answer goes to the page that asked, and to nothing else.
func TestAnAnswerAboutTakingOutIsKeptNowhere(t *testing.T) {
	k := newAskNet(t)
	id := k.rests()
	for _, where := range []string{"pc", "phone"} {
		o := map[string]wire.PrivateOut{"pc": outOne, "phone": outBranch}[where]
		said := k.takes(where, id, o)
		q := k.order(wire.PrivateTake)
		if q.Thread != id || q.Out == nil || q.Out.ID == "" || q.Out.Do != o.Do || q.Out.Folder != o.Folder || q.Out.Anyway != o.Anyway {
			t.Fatalf("the app hears %+v %+v", q, q.Out)
		}
		k.took("other", "key2", wire.PrivateOutcome{ID: q.Out.ID, Name: "from another computer"})
		k.took("pc", "key", wire.PrivateOutcome{ID: "x", Name: "for nobody"})
		answer := wire.PrivateOutcome{ID: q.Out.ID, Name: "zebraname", Problem: "zebraproblem", Folders: []string{"zebrafolder"},
			All: []sift.Found{{Kind: sift.Token, Number: 7}}, Blind: 8, Apart: 9, Held: []wire.PrivateHeld{{In: wire.HeldFile, More: 6}}}
		k.took("pc", "key", answer)
		if x := <-said; x.code != 200 || !strings.Contains(x.text, "zebraname") || strings.Contains(x.text, q.Out.ID) {
			t.Errorf("%s: %d %s", where, x.code, x.text)
		} else if got := (wire.PrivateOutcome{ID: q.Out.ID}); json.Unmarshal([]byte(x.text), &got) != nil || !reflect.DeepEqual(got, answer) {
			t.Errorf("%s: %+v became %+v", where, answer, got)
		}
		k.took("pc", "key", answer) // once more
	}
	if code, _ := k.tells("pc", "key", "out", map[string]any{"id": "x", "value": "x"}); code != http.StatusBadRequest {
		t.Errorf("more than an answer has: %d", code)
	}
	k.srv.outs.Range(func(any, any) bool { t.Error("something of it is kept"); return false })
	filepath.WalkDir(k.srv.opt.Dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "zebraname") || strings.Contains(string(b), "zebraproject") {
				t.Errorf("it is in %s", path)
			}
		}
		return nil
	})
	if strings.Contains(k.log.String(), "zebra") {
		t.Error("it is in the log")
	}
	if _, text := k.text("phone", "GET", "/api/privates?thread="+id, nil); strings.Contains(text, "zebraname") {
		t.Error("it is in the thread")
	}
}

// Who may not see it any more once the answer is there does not get it.
func TestARightThatGoesWhileAnAppLooks(t *testing.T) {
	was := outWaits
	outWaits = 2 * time.Second
	t.Cleanup(func() { outWaits = was })
	k := newAskNet(t)
	id := k.rests()
	during := func(what, where string, o wire.PrivateOut, answers bool, does func(), code int, why string) {
		t.Helper()
		said := k.takes(where, id, o)
		q := k.order(wire.PrivateTake)
		if does(); answers {
			k.took("pc", "key", wire.PrivateOutcome{ID: q.Out.ID, Name: "zebraname"})
		}
		if x := <-said; x.code != code || !strings.Contains(x.text, why) || strings.Contains(x.text, "zebra") {
			t.Errorf("%s: %d %s", what, x.code, x.text)
		}
	}
	during("the app does not answer", "phone", outCommits, false, func() {}, http.StatusGatewayTimeout, errOutLost.Error())
	during("the line is gone", "phone", outCommits, false, func() { k.links() }, http.StatusGatewayTimeout, errOutLost.Error())
	desk := func(on bool) {
		k.srv.desks.mu.Lock()
		defer k.srv.desks.mu.Unlock()
		delete(k.srv.desks.all, "s")
		if on {
			k.srv.desks.all["s"] = &desktop{Desktop: wire.Desktop{State: wire.DeskLive}, by: k.srv.linkOf(k.pc)}
		}
	}
	during("a session takes the desktop", "pc", outList, true, func() { desk(true) }, http.StatusForbidden, errPrivateSeen.Error())
	desk(false)
	during("the phone goes", "phone", outCommits, true, func() {
		for _, d := range k.srv.Devices() {
			if d.Name == "phone" {
				if err := k.srv.Remove(d.ID); err != nil {
					t.Fatal(err)
				}
			}
		}
	}, http.StatusForbidden, errOutWho.Error())
	during("it is cleared up", "pc", outList, true, func() {
		x, _ := store.ReadPrivateID(id)
		if err := k.srv.EndPrivate(x); err != nil {
			t.Fatal(err)
		}
	}, http.StatusGone, errPrivateGone.Error())

	k = newAskNet(t)
	id = k.rests()
	during("the computer of the window goes", "pc", outList, false, func() {
		for _, d := range k.srv.Devices() {
			if d.ID == k.pc {
				if err := k.srv.Remove(d.ID); err != nil {
					t.Fatal(err)
				}
			}
		}
	}, http.StatusForbidden, errOutWho.Error())
}
