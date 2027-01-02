package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leonx03/workmate/internal/laid"
	"github.com/leonx03/workmate/internal/store"
	"github.com/leonx03/workmate/internal/wire"
)

// askNet has a computer that knows private threads, with a coordinator on a model of a service, a
// phone, a browser on that computer, and another computer.
type askNet struct {
	*net
	pc, other, boss string
	hello           wire.Hello
	line            *bufio.Reader
	cut             func()
	log             *bytes.Buffer
}

var letters = []laid.Question{{Name: "kind", Choices: []string{"invoice", "letter"}}, {Name: "paid", Choices: []string{"yes", "no"}}}

const theTask = "Sort these zebraletters"

func newAskNet(t *testing.T) *askNet {
	t.Helper()
	wire.OpenPrivates(t)
	was := askAgain
	askAgain = 20 * time.Millisecond
	t.Cleanup(func() { askAgain = was })
	n, pc := supervisorNet(t)
	n.srv.opt.Own = "pc"
	n.join("browser", "")
	k := &askNet{net: n, pc: pc, other: n.join("other", "key2"), hello: n.srv.linkOf(pc).hello, log: &bytes.Buffer{}}
	k.hello.Private, k.hello.Orders, k.hello.Closed, k.hello.Takes = true, true, true, true
	k.hello.Accounts[2].Private = []wire.Privately{{Model: "zebramodel"}}
	k.links()
	there := withPrivates
	there.Orders = true
	n.connect("other", "key2", there)
	n.until("the other one is on", func() bool { return n.srv.linkOf(k.other) != nil })
	k.boss = n.begin(pc, "/w", "c", "big", wire.Coordinator)
	log.SetOutput(k.log)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return k
}

func (k *askNet) links() {
	k.t.Helper()
	old := k.srv.linkOf(k.pc)
	k.line, k.cut = k.connect("pc", "key", k.hello)
	k.until("the computer is on again", func() bool { l := k.srv.linkOf(k.pc); return l != nil && l != old })
}

// order waits for the next order to the app.
func (k *askNet) order(do string) wire.PrivateOrder {
	k.t.Helper()
	for {
		if c := command(k.t.(*testing.T), k.line); c.Type == wire.DoPrivate {
			if c.Order.Do != do {
				k.t.Fatalf("the order is %s and not %s", c.Order.Do, do)
			}
			return *c.Order
		}
	}
}

// asks is what the thread that leads asks, and gives the ask as a person sees it.
func (k *askNet) asks() shownAsk {
	k.t.Helper()
	if _, no := k.ask(wire.SupervisorAsk{Session: k.boss, Do: wire.AskPrivate, Text: theTask, Form: letters}); no != "" {
		k.t.Fatal(no)
	}
	list := k.sees("phone").Asks
	if len(list) != 1 {
		k.t.Fatalf("a person sees %d", len(list))
	}
	return list[0]
}

type seen struct {
	Asks    []shownAsk
	Threads []struct {
		ID, Title, Computer, Account, Model string
		Files                               []string
		Ask                                 *store.PrivateAsk
		Steps                               []wire.Event
	}
	Refused []string
	Words   map[string]string
	Ends    []privateEnd
}

func (k *askNet) sees(peer string) (x seen) {
	k.t.Helper()
	code, text := k.text(peer, "GET", "/api/privates", nil)
	if code != 200 || json.Unmarshal([]byte(text), &x) != nil {
		k.t.Fatalf("%s: %d %s", peer, code, text)
	}
	return x
}

func (k *askNet) starts(x shownAsk, files ...string) map[string]any {
	return map[string]any{"do": "start", "once": store.NewID(), "ask": x.ID, "computer": k.pc, "account": "o", "model": "zebramodel", "task": x.Task, "form": x.Form, "files": filesAt(files...), "word": wire.WordPrivate}
}

const aTime = 1<<60 + 1 // a page cannot hold this one as a number

func filesAt(paths ...string) (files []wire.PrivateChosen) {
	for i, path := range paths {
		files = append(files, wire.PrivateChosen{Path: path, Size: int64(i), At: aTime})
	}
	return files
}

// word says this on the phone, or in the window of the computer if it has files: only that can pick one.
func (k *askNet) word(body map[string]any) (code int, text string) {
	k.t.Helper()
	if files := reflect.ValueOf(body["files"]); files.IsValid() && files.Len() > 0 {
		return k.tells("pc", "key", "word", body)
	}
	return k.text("phone", "POST", "/api/privates", body)
}

func (k *askNet) says(body map[string]any, want int) (threads []string) {
	k.t.Helper()
	code, text := k.word(body)
	var x struct{ Threads []string }
	if json.Unmarshal([]byte(text), &x); code != want {
		k.t.Fatalf("%v: %d %s", body["do"], code, text)
	}
	return x.Threads
}

func (k *askNet) is(thread, word, why string) {
	k.t.Helper()
	last := int64(0)
	if word == wire.PrivateRests {
		x, _ := k.reads(thread, "")
		last = x.Last
	}
	if code, text := k.tells("pc", "key", "state", wire.PrivateState{Thread: thread, Word: word, Why: why, Last: last}); code != http.StatusNoContent {
		k.t.Fatalf("%s: %d %s", word, code, text)
	}
}

func (k *askNet) answers(thread, kind, paid string) wire.PrivateAnswered {
	k.t.Helper()
	code, text := k.tells("pc", "key", "answer", wire.PrivateAnswer{Thread: thread, Answers: []laid.Answer{{Question: "kind", Choice: kind}, {Question: "paid", Choice: paid}}})
	var x wire.PrivateAnswered
	if json.Unmarshal([]byte(text), &x); code != 200 {
		k.t.Fatalf("%d %s", code, text)
	}
	return x
}

// hears waits until the thread that asked hears this, as the last thing.
func (k *askNet) hears(want string) {
	k.t.Helper()
	got := ""
	for end := time.Now().Add(inTime); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if got = k.last(k.boss).Text; strings.HasSuffix(got, "The private task that you asked for: "+want) {
			return
		}
	}
	k.t.Fatalf("it hears %q and not %q", got, want)
}

func (k *askNet) heard() (all string) {
	k.t.Helper()
	evs, err := k.srv.store.Events(k.boss, 0, 0, 1000)
	if err != nil {
		k.t.Fatal(err)
	}
	b, _ := json.Marshal(evs)
	return string(b)
}

// From the question of a thread that leads to its answer, with nothing else for that thread, for an
// ordinary page, for another computer or for the log.
func TestAPrivateTaskGivesOnlyItsChoices(t *testing.T) {
	k := newAskNet(t)
	streams, done, ctx, stop := map[string]*strings.Builder{}, make(chan struct{}, 9), t.Context(), func() {}
	ctx, stop = context.WithCancel(ctx)
	for _, peer := range []string{"phone", "browser"} {
		resp, b := k.request(ctx, peer, "", "GET", "/api/live", nil), &strings.Builder{}
		streams[peer] = b
		go func() { io.Copy(b, resp.Body); resp.Body.Close(); done <- struct{}{} }()
	}
	k.until("both look", func() bool { k.srv.mu.Lock(); defer k.srv.mu.Unlock(); return len(k.srv.watchers) == 2 })
	x := k.asks()
	if x.Session != k.boss || x.Computer != k.pc || x.Task != theTask || len(x.Form) != 2 {
		t.Errorf("a person sees %+v", x)
	}
	if text := k.heard(); strings.Contains(text, "did not start") || strings.Contains(text, "at work") {
		t.Error("it hears something before a person said anything")
	}
	ids := k.says(k.starts(x, `C:\zebrafolder\zebraone.txt`, "/zebrafolder/zebratwo.txt", "/zebrafolder/zebrathree.txt", "/zebrafolder/zebrafour.txt"), 200)
	if len(ids) != 4 {
		t.Fatalf("%d threads", len(ids))
	}
	for i, id := range ids {
		o := k.order(wire.PrivateStart)
		if o.Thread != id || o.Account != "o" || o.Model != "zebramodel" || !strings.HasPrefix(o.Text, theTask) || !strings.Contains(o.Text, "invoice | letter | cannot tell") || len(o.Form) != 2 || (i == 0) != strings.HasPrefix(o.File.Path, "C:") || o.File.Size != int64(i) || o.File.At != aTime {
			t.Errorf("order %d is %+v", i, o)
		}
		k.is(id, wire.PrivateBegins, "")
	}
	now := k.sees("phone")
	if len(now.Asks) != 0 || len(now.Threads) != 4 || now.Words[k.pc] != wire.WordPrivate {
		t.Errorf("after the yes there are %+v", now)
	}
	k.is(ids[0], wire.PrivateBegan, "")
	k.hears("at work")

	// Something else than a choice is refused, and only the thread itself hears why.
	if got := k.answers(ids[0], "invoice of zebraname", "yes"); got.OK || !strings.Contains(got.Text, "not one of the choices") || !strings.HasSuffix(got.Text, "left: 2.") {
		t.Errorf("%+v", got)
	}
	if got := k.answers(ids[0], "invoice", laid.CannotTell); !got.OK {
		t.Errorf("%+v", got)
	}
	if got := k.answers(ids[0], "letter", "no"); got.OK || !strings.Contains(got.Text, "already") {
		t.Errorf("a second answer: %+v", got)
	}
	for i := range 3 {
		if got := k.answers(ids[1], "zebraname", "yes"); got.OK || strings.HasSuffix(got.Text, "any more.") != (i == 2) {
			t.Errorf("try %d: %+v", i+1, got)
		}
	}
	if got := k.answers(ids[1], "letter", "no"); got.OK || !strings.Contains(got.Text, "any more") {
		t.Errorf("a fourth try: %+v", got)
	}
	k.is(ids[2], wire.PrivateFailed, "zebrareason")
	if text := k.heard(); strings.Contains(text, "finished") {
		t.Error("it hears of an end while one is at work")
	}
	k.is(ids[3], wire.PrivateBegan, "")
	k.answers(ids[3], "letter", "no")
	k.hears("finished\nfile 1: kind: invoice; paid: cannot tell\nfile 2: finished without an answer\nfile 3: did not start\nfile 4: kind: letter; paid: no")

	k.until("it is forgotten", func() bool { k.srv.asks.mu.Lock(); defer k.srv.asks.mu.Unlock(); return len(k.srv.asks.all) == 0 })
	now = k.sees("phone")
	if len(now.Threads) != 3 || len(now.Ends) != 1 || now.Ends[0].Why != "zebrareason" || now.Ends[0].File != "zebrathree.txt" || now.Ends[0].Part != 3 || now.Ends[0].Session != k.boss {
		t.Errorf("a person sees %+v", now)
	}
	stop()
	<-done
	<-done
	if !strings.Contains(streams["phone"].String(), "event: privates\ndata: 0\n") || strings.Contains(streams["browser"].String(), "event: privates") {
		t.Error("the wrong page hears that there is news")
	}
	_, state := k.text("phone", "GET", "/api/sessions/"+k.boss+"/events", nil)
	_, diagnostics := k.text("phone", "GET", "/api/diagnostics", nil)
	whole, _ := json.Marshal(k.srv.state())
	places := map[string]string{"the thread that asked": k.heard(), "its page": state, "the state of a page": string(whole), "the figures": diagnostics, "the log": k.log.String(), "a phone's stream": streams["phone"].String(), "a browser's stream": streams["browser"].String()}
	for _, name := range []string{privateAsksFile, "devices.json", privateBookFile} {
		b, _ := os.ReadFile(filepath.Join(k.srv.opt.Dir, name))
		places[name] = string(b)
	}
	for where, text := range places {
		for _, secret := range append([]string{"zebraone", "zebratwo", "zebrathree", "zebrafolder", "zebraname", "zebrareason", "zebraletters", "not one of"}, ids...) {
			if strings.Contains(text, secret) {
				if where == privateBookFile && slices.Contains(ids, secret) { // that one is only IDs
					continue
				}
				t.Errorf("%s has %s", where, secret)
			}
		}
	}
}

func TestWhatAPersonCannotStart(t *testing.T) {
	k := newAskNet(t)
	x := k.asks()
	many := []string{}
	for i := range wire.MostPrivateFiles + 1 {
		many = append(many, fmt.Sprintf("/f/%d", i))
	}
	with := func(name string, v any) map[string]any {
		q := k.starts(x)
		if q[name] = v; v == nil {
			delete(q, name)
		}
		return q
	}
	for what, c := range map[string]struct {
		body map[string]any
		want int
	}{
		"21 files":                        {with("files", filesAt(many...)), 409},
		"another task":                    {with("task", theTask+" now"), 409},
		"other questions":                 {with("form", letters[:1]), 409},
		"no questions":                    {with("form", nil), 409},
		"another computer":                {with("computer", k.other), 409},
		"an ask that is not there":        {with("ask", store.NewID()), 409},
		"questions without an ask":        {with("ask", nil), 400},
		"no mark of its own":              {with("once", nil), 400},
		"no task":                         {with("task", " "), 400},
		"an empty file":                   {with("files", filesAt("")), 400},
		"a file without its time":         {with("files", []wire.PrivateChosen{{Path: "/f/1", Size: 1}}), 400},
		"a file as an older page says it": {with("files", []string{"/f/1"}), 400},
		"a model of a service":            {with("account", "c"), 409},
		"a model that nobody said yes to": {with("model", "qwen"), 409},
		"a place for another thing":       {with("share", true), 400},
		"a way to another model":          {map[string]any{"do": "model", "once": "x", "model": "big"}, 400},
	} {
		if code, text := k.word(c.body); code != c.want {
			t.Errorf("%s: %d %s", what, code, text)
		}
	}
	for what, q := range map[string]map[string]any{"for what was asked": with("files", filesAt("/f/1")), "without an ask": {"do": "start", "once": "z", "word": wire.WordPrivate, "computer": k.pc, "account": "o", "model": "zebramodel", "task": "x", "files": filesAt("/f/1")}} {
		if code, text := k.text("phone", "POST", "/api/privates", q); code != 409 || !strings.Contains(text, "only the Workmate window") {
			t.Errorf("a phone names a file, %s: %d %s", what, code, text)
		}
	}
	// Also if the app would say that such a model is on.
	k.hello.Accounts[0].Private = []wire.Privately{{Model: "big"}}
	k.links()
	service := with("account", "c")
	service["model"] = "big"
	k.says(service, 409)
	if now := k.sees("phone"); len(now.Threads) != 0 || len(now.Asks) != 1 {
		t.Fatalf("something started: %+v", now)
	}
	q := k.starts(x, "/f/1")
	ids := k.says(q, 200)
	if again := k.says(q, 200); !slices.Equal(ids, again) || len(k.sees("phone").Threads) != 1 {
		t.Error("what is sent twice starts twice")
	}
	k.says(k.starts(x, "/f/2"), 409) // a second yes for the same task
	if n := len(k.sees("phone").Threads); n != 1 {
		t.Errorf("%d threads", n)
	}
	// The app of an older version knows no orders.
	k.hello.Orders = false
	k.links()
	own := map[string]any{"do": "start", "once": "y", "word": wire.WordPrivate, "computer": k.pc, "account": "o", "model": "zebramodel", "task": "x"}
	k.says(own, 409)
	k.hello.Orders = true
	k.links()
	if ids := k.says(own, 200); len(ids) != 1 {
		t.Errorf("a person starts %d without an ask", len(ids))
	}
}

func TestWhoReadsAPrivateThread(t *testing.T) {
	k := newAskNet(t)
	x := k.asks()
	id := k.says(k.starts(x, "/zebrafolder/zebraone.txt"), 200)[0]
	k.is(id, wire.PrivateBegan, "")
	if code, text := k.tells("pc", "key", "steps", saidThere(id, 1)); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	own := func(text string) bool { return strings.Contains(text, "zebraone") }
	if code, text := k.text("phone", "GET", "/api/privates?thread="+id, nil); code != 200 || !own(text) || !strings.Contains(text, theTask) {
		t.Errorf("a phone: %d %s", code, text)
	}
	stop := map[string]any{"do": "stop", "thread": id}
	for _, c := range []struct{ peer, key string }{{"browser", ""}, {"pc", "key"}, {"other", "key2"}} {
		for _, path := range []string{"/api/privates", "/api/privates?thread=" + id} {
			resp := k.request(t.Context(), c.peer, c.key, "GET", path, nil)
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden || own(string(b)) {
				t.Errorf("%s reads %s: %d %s", c.peer, path, resp.StatusCode, b)
			}
		}
		for _, body := range []map[string]any{stop, k.starts(x), {"do": "delete", "thread": id}, {"do": "refuse", "ask": x.ID}} {
			if code := k.do(c.peer, c.key, "POST", "/api/privates", body); code != http.StatusForbidden {
				t.Errorf("%s says %v: %d", c.peer, body["do"], code)
			}
		}
	}
	// The window of its own computer goes by its app, and that of another one hears nothing of it.
	if code, text := k.tells("pc", "key", "look", privateLooks{}); code != 200 || !own(text) || strings.Contains(text, k.other) {
		t.Errorf("its own window: %d %s", code, text)
	}
	if code, text := k.tells("pc", "key", "look", privateLooks{Thread: id}); code != 200 || !own(text) {
		t.Errorf("its own window, one: %d %s", code, text)
	}
	if code, text := k.tells("other", "key2", "look", privateLooks{}); code != 200 || own(text) || strings.Contains(text, id) || strings.Contains(text, k.pc) {
		t.Errorf("the window of another: %d %s", code, text)
	}
	for _, q := range []privateLooks{{Thread: id}, {Thread: store.NewID()}} {
		if code, text := k.tells("other", "key2", "look", q); code != http.StatusNotFound || text != errNoPrivate.Error() {
			t.Errorf("the window of another, one: %d %s", code, text)
		}
	}
	for _, do := range []string{"stop", "delete", "say"} {
		a, first := k.tells("other", "key2", "word", map[string]any{"do": do, "thread": id, "once": do + "1", "text": "x"})
		b, second := k.tells("other", "key2", "word", map[string]any{"do": do, "thread": store.NewID(), "once": do + "2", "text": "x"})
		if a != http.StatusNotFound || a != b || first != second {
			t.Errorf("%s from another: %d %s, and for one that is not there %d %s", do, a, first, b, second)
		}
	}
	if code, _ := k.tells("other", "key2", "word", k.starts(x)); code != http.StatusConflict {
		t.Errorf("another computer starts one here: %d", code)
	}

	// While a session uses the desktop there, nothing of it is on that screen. A phone goes on.
	k.srv.setDesk(k.pc, "s", wire.Desktop{State: wire.DeskLive})
	for what, body := range map[string]any{"look": privateLooks{Thread: id}, "word": stop} {
		if code, text := k.tells("pc", "key", what, body); code != http.StatusForbidden || own(text) {
			t.Errorf("%s while the desktop is used: %d %s", what, code, text)
		}
	}
	if len(k.sees("phone").Threads) != 1 {
		t.Error("a phone sees nothing then")
	}
}

func TestPrivateOrShielded(t *testing.T) {
	k := newAskNet(t)
	word := func(when, want string) {
		t.Helper()
		k.until(when, func() bool { return k.sees("phone").Words[k.pc] == want })
	}
	word("nothing works directly there", wire.WordPrivate)
	k.hello.Closed = false
	k.links()
	word("direct work went on", wire.WordShielded)
	k.hello.Closed = true
	k.links()
	word("and off", wire.WordPrivate)
	k.srv.opt.Own = ""
	word("the server is somewhere else", wire.WordShielded)
	k.srv.opt.Own = "pc"
	if got := k.sees("phone").Words[k.other]; got != wire.WordShielded {
		t.Errorf("another computer is %s", got)
	}
	k.srv.linkOf(k.pc).close()
	word("its app is off", wire.WordShielded)
}

func TestAPrivateTaskThatDoesNotGoOn(t *testing.T) {
	k := newAskNet(t)
	ask := func(do string) string {
		_, no := k.ask(wire.SupervisorAsk{Session: k.boss, Do: do, Text: theTask, Form: letters})
		return no
	}
	x := k.asks()
	if no := ask(wire.AskPrivate); !strings.Contains(no, "already") {
		t.Errorf("a second one beside it: %s", no)
	}
	k.says(map[string]any{"do": "refuse", "ask": x.ID}, 200)
	k.hears("did not start")
	k.until("it can ask again", func() bool { return ask(wire.AskPrivate) == "" })
	seq := k.last(k.boss).Seq
	ask(wire.StopPrivate)
	k.until("it hears of its own stop", func() bool { return k.last(k.boss).Seq > seq })
	k.hears("did not start")

	// Its own stop once it is at work, and a turn that never gives an answer.
	k.until("it can ask again", func() bool { return ask(wire.AskPrivate) == "" })
	id := k.says(k.starts(k.sees("phone").Asks[0]), 200)[0]
	k.is(id, wire.PrivateBegan, "")
	k.hears("at work")
	ask(wire.StopPrivate)
	k.order(wire.PrivateStart)
	if o := k.order(wire.PrivateStop); o.Thread != id {
		t.Errorf("it stops %+v", o)
	}
	k.hears("finished\nfinished without an answer")
	if len(k.sees("phone").Threads) != 1 {
		t.Error("the thread that asked deleted what a person can read")
	}
	k.until("it can ask again", func() bool { return ask(wire.AskPrivate) == "" })
	id = k.says(k.starts(k.sees("phone").Asks[0]), 200)[0]
	k.order(wire.PrivateStart)
	k.is(id, wire.PrivateBegan, "")
	for i := range 3 {
		steps := wire.PrivateSteps{Thread: id, Steps: []wire.Event{{Kind: wire.Agent, ID: "talk", Src: "r", N: int64(2*i + 1)}, {Kind: wire.Done, Src: "r", N: int64(2*i + 2)}}}
		for range 2 { // what is told twice counts once
			if code, text := k.tells("pc", "key", "steps", steps); code != http.StatusNoContent {
				t.Fatalf("%d %s", code, text)
			}
		}
		if i < 2 {
			if o := k.order(wire.PrivateSay); o.Thread != id || o.Talk != "talk" || !strings.Contains(o.Text, wire.AnswerTool) || len(o.Form) != 2 {
				t.Errorf("it is asked with %+v", o)
			}
		}
	}
	k.hears("finished\nfinished without an answer")

	// One that is put away hears nothing, and nothing of it stays.
	k.until("it can ask again", func() bool { return ask(wire.AskPrivate) == "" })
	k.until("it rests", func() bool { k.finish(k.boss, "x"); return !busy(k.session(k.boss)) })
	if code, text := k.text("phone", "POST", "/api/sessions/"+k.boss+"/archive", map[string]bool{"ok": true}); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, text)
	}
	if len(k.sees("phone").Asks) != 0 {
		t.Error("a person sees what nobody waits for")
	}
	k.srv.privateNews("")
	k.until("it is forgotten", func() bool { k.srv.asks.mu.Lock(); defer k.srv.asks.mu.Unlock(); return len(k.srv.asks.all) == 0 })
}

// An order can get lost with the connection, and the server can stop at any point.
func TestAPrivateTaskAfterALostConnection(t *testing.T) {
	k := newAskNet(t)
	ids := k.says(k.starts(k.asks(), "/f/1", "/f/2"), 200)
	k.links()
	asked := []string{k.order(wire.PrivateLook).Thread, k.order(wire.PrivateLook).Thread}
	slices.Sort(asked)
	if want := slices.Sorted(slices.Values(ids)); !slices.Equal(asked, want) {
		t.Errorf("it asks after %q and not %q", asked, want)
	}
	k.is(ids[0], wire.PrivateFailed, "it is lost")
	k.is(ids[1], wire.PrivateBegan, "")
	k.hears("at work")
	fresh := &privateAsks{path: k.srv.asks.path}
	if err := fresh.ready(); err != nil || len(fresh.all) != 1 || fresh.all[0].Parts != 2 || !slices.Equal(fresh.all[0].Failed, []int{1}) || fresh.all[0].Task != "" || fresh.all[0].Form != nil {
		t.Errorf("a new start reads %+v, %v", fresh.all, err)
	}
	k.is(ids[1], wire.PrivateRests, "") // its turn ended while nobody was there to hear it
	k.order(wire.PrivateSay)
	k.answers(ids[1], "letter", "yes")
	k.hears("finished\nfile 1: did not start\nfile 2: kind: letter; paid: yes")

	// One that began and of which its app knows nothing any more did not fail to start.
	k.until("it can ask again", func() bool { return k.srv.askable(k.boss) })
	id := k.says(k.starts(k.asks()), 200)[0]
	k.is(id, wire.PrivateBegan, "")
	k.hears("at work")
	k.is(id, wire.PrivateFailed, "it is lost")
	k.hears("finished\nfinished without an answer")
	if ends := k.sees("phone").Ends; len(ends) != 2 || ends[1].Why != "it is lost" {
		t.Errorf("a person sees %+v", ends)
	}

	// What a person deleted has no answer for anybody, also if it was given just before.
	k.until("it can ask again", func() bool { return k.srv.askable(k.boss) })
	ids = k.says(k.starts(k.asks(), "/f/1", "/f/2"), 200)
	for _, id := range ids {
		k.is(id, wire.PrivateBegan, "")
	}
	k.answers(ids[0], "invoice", "yes")
	k.says(map[string]any{"do": "delete", "thread": ids[0]}, 200)
	k.answers(ids[1], "letter", "no")
	k.hears("finished\nfile 1: finished without an answer\nfile 2: kind: letter; paid: no")

	k.until("the server wrote that down", func() bool { return k.srv.askable(k.boss) })
	if err := os.WriteFile(k.srv.asks.path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if fresh = (&privateAsks{path: k.srv.asks.path}); fresh.ready() == nil {
		t.Error("a damaged list is taken for an empty one")
	}
}

// A message that got lost with the connection leaves no thread at work for ever. Its app says that it
// rests, and then the person sees that the message did not arrive. If something came in meanwhile, the
// server asks once more.
func TestAMessageThatGotLost(t *testing.T) {
	k := newAskNet(t)
	stopped := func(id string) (n int, busy bool) {
		x, _ := k.reads(id, "")
		for _, s := range x.Steps {
			if s.Kind == wire.Stopped && strings.Contains(s.Text, "send it again") {
				n++
			}
		}
		return n, x.Busy
	}
	rests := func(id string, last int64) {
		if code, text := k.tells("pc", "key", "state", wire.PrivateState{Thread: id, Word: wire.PrivateRests, Last: last}); code != http.StatusNoContent {
			t.Fatalf("%d %s", code, text)
		}
	}
	without := k.begun(wire.Event{Kind: wire.Agent, ID: "talk"}, wire.Event{Kind: wire.Done})
	asked := k.says(k.starts(k.asks()), 200)[0]
	k.is(asked, wire.PrivateBegan, "")
	k.tells("pc", "key", "steps", wire.PrivateSteps{Thread: asked, Steps: []wire.Event{{Src: "s", N: 1, Kind: wire.Agent, ID: "talk"}}})
	answered := k.says(map[string]any{"do": "stop", "thread": asked}, 200)
	if len(answered) != 0 {
		t.Fatal(answered)
	}
	k.tells("pc", "key", "steps", wire.PrivateSteps{Thread: asked, Steps: []wire.Event{{Src: "s", N: 2, Kind: wire.Stopped}}})
	for what, id := range map[string]string{"without an ask": without, "one that owes nothing any more": asked} {
		k.links()
		k.says(map[string]any{"do": "say", "once": store.NewID(), "thread": id, "text": "zebraone"}, 200)
		k.order(wire.PrivateSay) // that never comes to the app
		k.links()
		o := k.order(wire.PrivateLook)
		if x, _ := k.reads(id, ""); o.Thread != id || o.Last != x.Last || !x.Busy {
			t.Fatalf("%s: it asks for %+v", what, o)
		}
		k.says(map[string]any{"do": "say", "once": store.NewID(), "thread": id, "text": "zebratwo"}, 200)
		k.order(wire.PrivateSay)
		rests(id, o.Last)
		if n, busy := stopped(id); n != 0 || !busy {
			t.Errorf("%s: a word of before the second message counts for that", what)
		}
		o = k.order(wire.PrivateLook)
		rests(id, o.Last)
		if n, busy := stopped(id); n != 1 || busy {
			t.Errorf("%s: %d times that it did not arrive, and at work is %v", what, n, busy)
		}
	}
	if _, err := k.srv.NewPrivate(store.PrivateAbout{Computer: k.pc, Account: "o", Model: "zebramodel", Key: "k"}, wire.Event{Kind: wire.User, Text: "x"}); err != nil { // that of a key change goes its own way
		t.Fatal(err)
	}
	k.links()
	k.srv.askAfterPrivates(k.srv.linkOf(k.pc)) // nobody waits for anything
	k.says(map[string]any{"do": "stop", "thread": without}, 200)
	k.order(wire.PrivateStop) // and not first to look

	// One that owes an answer hears of that again, and the person that their message did not arrive.
	k.until("it can ask again", func() bool { return k.srv.askable(k.boss) })
	id := k.says(k.starts(k.asks()), 200)[0]
	k.is(id, wire.PrivateBegan, "")
	k.tells("pc", "key", "steps", wire.PrivateSteps{Thread: id, Steps: []wire.Event{{Src: "s", N: 1, Kind: wire.Agent, ID: "talk"}}})
	k.links()
	k.says(map[string]any{"do": "say", "once": store.NewID(), "thread": id, "text": "zebraone"}, 200)
	k.is(id, wire.PrivateRests, "")
	if n, busy := stopped(id); n != 1 || !busy {
		t.Errorf("one that owes an answer: %d times, and at work is %v", n, busy)
	}
	k.is(id, wire.PrivateRests, "") // that of Workmate got lost: it only asks again
	if n, _ := stopped(id); n != 1 {
		t.Errorf("a message of Workmate is told as one of a person: %d", n)
	}
}

// A person reads the task before the yes, so nothing in it is hidden or stands in another order.
func TestATaskHidesNothing(t *testing.T) {
	k := newAskNet(t)
	ask := func(task string) string {
		_, no := k.ask(wire.SupervisorAsk{Session: k.boss, Do: wire.AskPrivate, Text: task, Form: letters})
		return no
	}
	for _, r := range []rune{0x202e, 0x2066, 0x200b, 0x200d, 0xad, 0xe0041, 0x1b, 0, '\t', '\r', 0x2028, 0xa0, 0x3164, 0xfe0f, 0xe0101} {
		if no := ask("Sort" + string(r) + " these"); !strings.Contains(no, fmt.Sprintf("U+%04X", r)) || !strings.Contains(no, "printed") {
			t.Errorf("U+%04X: %q", r, no)
		}
	}
	if len(k.sees("phone").Asks) != 0 {
		t.Fatal("a person is asked all the same")
	}
	task := "Sorteer één \u201cbrief\u201d:\n- \u4fe1 \U0001f4e8 (\u20ac 5)"
	if no := ask(task); no != "" {
		t.Fatal(no)
	}
	if _, err := k.srv.store.Append(k.boss, wire.Event{Kind: wire.Moved, Folder: "/w", Text: "zebra\u202e\u200btitle"}); err != nil {
		t.Fatal(err)
	}
	if x := k.sees("phone").Asks[0]; x.Task != task || x.Title != "zebratitle" {
		t.Errorf("a person sees %q of %q", x.Task, x.Title)
	}
}

// Only a turn that Workmate asked for and that the model ended is a try. What did not reach the model,
// and what a person asked, are none.
func TestWhatCountsAsATry(t *testing.T) {
	k := newAskNet(t)
	id := k.says(k.starts(k.asks()), 200)[0]
	k.order(wire.PrivateStart)
	k.is(id, wire.PrivateBegan, "")
	n := int64(0)
	turn := func(kind string) {
		t.Helper()
		n += 2
		if code, text := k.tells("pc", "key", "steps", wire.PrivateSteps{Thread: id, Steps: []wire.Event{{Kind: wire.Agent, ID: "talk", Src: "r", N: n - 1}, {Kind: kind, Src: "r", N: n}}}); code != http.StatusNoContent {
			t.Fatalf("%d %s", code, text)
		}
	}
	tries := func(when string, want int) {
		t.Helper()
		if x := k.sees("phone").Threads[0].Ask; x.Tries != want || x.Done {
			t.Fatalf("%s: %d tries, over %v", when, x.Tries, x.Done)
		}
	}
	reminded := func() (n int) {
		_, text := k.text("phone", "GET", "/api/privates?thread="+id, nil)
		return strings.Count(text, "You did not give your answer yet")
	}

	// The first message never got to a model, so it is told as it was.
	k.is(id, wire.PrivateSilent, "zebraupdate")
	if o := k.order(wire.PrivateSay); !strings.HasPrefix(o.Text, theTask) {
		t.Errorf("it goes on with %q", o.Text)
	}
	tries("a task that did not arrive", 0)
	turn(wire.Done)
	tries("the first turn", 1)
	k.order(wire.PrivateSay)
	for range 3 { // an update, or a model that breaks off
		k.is(id, wire.PrivateSilent, "zebraupdate")
		k.order(wire.PrivateSay)
		turn(wire.Stopped)
		k.order(wire.PrivateSay)
	}
	tries("what did not arrive", 1)
	if n := reminded(); n != 1 {
		t.Errorf("one reminder is %d times in the conversation", n)
	}
	for i := range 3 {
		k.says(map[string]any{"do": "say", "once": fmt.Sprint("say", i), "thread": id, "text": "zebraquestion"}, 200)
		if o := k.order(wire.PrivateSay); o.Text != "zebraquestion" {
			t.Errorf("it gets %q", o.Text)
		}
		turn(wire.Done)
		k.order(wire.PrivateSay) // and it is asked for its answer again
	}
	tries("what a person asked", 1)
	turn(wire.Done)
	k.order(wire.PrivateSay)
	tries("a turn that Workmate asked for", 2)
	turn(wire.Done)
	k.hears("finished\nfinished without an answer")

	// One that never gets anywhere ends too.
	was := mostPrivateFails
	mostPrivateFails = 3
	defer func() { mostPrivateFails = was }()
	k.until("it can ask again", func() bool { return k.srv.askable(k.boss) })
	id = k.says(k.starts(k.asks()), 200)[0]
	k.order(wire.PrivateStart)
	k.is(id, wire.PrivateBegan, "")
	for range 3 {
		k.is(id, wire.PrivateSilent, "zebraupdate")
		k.order(wire.PrivateSay)
	}
	k.is(id, wire.PrivateSilent, "zebraupdate")
	k.hears("finished\nfinished without an answer")
}

// Which parts were deleted is written down, so one that cannot be opened only holds up its own ask.
func TestADeletedPartIsNoGuess(t *testing.T) {
	k := newAskNet(t)
	bad, err := k.srv.NewPrivate(store.PrivateAbout{Computer: k.pc, Account: "o", Model: "zebramodel", Ask: &store.PrivateAsk{ID: "another", Part: 1}}, wire.Event{Kind: wire.User, Text: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(k.srv.privates.dir, "threads", bad.ID.String()), []byte("zebra"), 0o600); err != nil {
		t.Fatal(err)
	}
	k.srv.privates.mu.Lock() // as after a new start
	k.srv.privates.st.Close()
	k.srv.privates.st = nil
	k.srv.privates.mu.Unlock()
	ids := k.says(k.starts(k.asks(), "/f/1", "/f/2", "/f/3"), 200)
	k.is(ids[0], wire.PrivateBegan, "")
	k.is(ids[1], wire.PrivateBegan, "")
	if len(k.sees("phone").Refused) != 1 {
		t.Fatal("it can still be opened")
	}
	k.answers(ids[0], "letter", "no")
	k.says(map[string]any{"do": "delete", "thread": ids[1]}, 200)
	k.says(map[string]any{"do": "delete", "thread": ids[2]}, 200) // before it began
	k.hears("finished\nfile 1: kind: letter; paid: no\nfile 2: finished without an answer\nfile 3: did not start")
}

// What goes before it began did not start: by a stop of the thread that asked, and by its computer.
func TestAPartThatNeverBegan(t *testing.T) {
	k := newAskNet(t)
	k.says(k.starts(k.asks(), "/f/1", "/f/2"), 200)
	if _, no := k.ask(wire.SupervisorAsk{Session: k.boss, Do: wire.StopPrivate}); no != "" {
		t.Fatal(no)
	}
	k.hears("did not start")
	k.until("it can ask again", func() bool { return k.srv.askable(k.boss) })
	seq := k.last(k.boss).Seq
	k.says(k.starts(k.asks(), "/f/1"), 200)
	k.hello.Accounts[2].Private = nil // a person switched its model off
	k.links()
	k.until("it hears of it", func() bool { return k.last(k.boss).Seq > seq })
	k.hears("did not start")
}

// That a thread goes and whether it began are one word about it. Who looks in between would tell the
// one that asked that it finished.
func TestAPartGoesInOneWord(t *testing.T) {
	k := newAskNet(t)
	id, _ := store.ReadPrivateID(k.says(k.starts(k.asks(), "/f/1"), 200)[0])
	over := make(chan struct{})
	k.srv.asks.mu.Lock()
	go func() { defer close(over); k.srv.privateAccounts(k.pc, k.hello.Accounts[:1]) }()
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if k.srv.privates.book.Is(id) != "" {
			t.Error("it goes while somebody looks at the asks")
			break
		}
	}
	k.srv.asks.mu.Unlock()
	<-over
	k.hears("did not start")
}

// The same press starts once, also if the server started anew in between.
func TestTheSamePressAfterANewStart(t *testing.T) {
	k := newAskNet(t)
	own := map[string]any{"do": "start", "once": "zebraonce", "word": wire.WordPrivate, "computer": k.pc, "account": "o", "model": "zebramodel", "task": "x", "files": filesAt("/f/1", "/f/2")}
	ids := k.says(own, 200)
	k.srv.asks.mu.Lock()
	k.srv.asks.did = nil
	k.srv.asks.mu.Unlock()
	again := k.says(own, 200)
	slices.Sort(ids)
	slices.Sort(again)
	if n := len(k.sees("phone").Threads); n != 2 || !slices.Equal(ids, again) {
		t.Errorf("there are %d threads", n)
	}
	if _, text := k.text("phone", "GET", "/api/privates", nil); strings.Contains(text, "zebraonce") {
		t.Error("a page gets the mark of another press")
	}
}

// A person says yes to one of the two words, and to no other.
func TestAYesIsForTheWordThatWasShown(t *testing.T) {
	k := newAskNet(t)
	x := k.asks()
	with := func(word any) map[string]any { q := k.starts(x, "/f/1"); q["word"] = word; return q }
	k.says(with(nil), 400)
	k.says(with("public"), 400)
	k.says(with(wire.WordShielded), 409)
	k.hello.Closed = false // direct work went on between the look and the press
	k.links()
	if code, text := k.word(with(wire.WordPrivate)); code != 409 || !strings.Contains(text, wire.WordShielded) {
		t.Errorf("%d %s", code, text)
	}
	if n := len(k.sees("phone").Threads); n != 0 {
		t.Fatalf("%d threads", n)
	}
	k.says(with(wire.WordShielded), 200)
	if o := k.order(wire.PrivateStart); o.Word != wire.WordShielded {
		t.Errorf("the app hears of %q", o.Word)
	}
}

func (s *Server) askable(session string) bool {
	s.asks.mu.Lock()
	defer s.asks.mu.Unlock()
	return !slices.ContainsFunc(s.asks.all, func(x privateAsk) bool { return x.Session == session })
}

// With the door as it is now nobody starts, reads or asks anything, and nothing of it is there.
func TestTheDoorOfPrivateThreadsIsShut(t *testing.T) {
	if wire.PrivateDoor&wire.PrivateReading != 0 {
		t.Skip("it is open for everybody")
	}
	n, pc := supervisorNet(t)
	n.join("browser", "")
	n.join("other", "key2")
	hello := n.srv.linkOf(pc).hello
	hello.Private, hello.Orders, hello.Closed, hello.Takes, hello.Sites = true, true, true, true, true // as an app of which the door is open
	hello.Accounts[2].Private = []wire.Privately{{Model: "zebramodel"}}
	old := n.srv.linkOf(pc)
	n.connect("pc", "key", hello)
	n.until("the computer is on", func() bool { l := n.srv.linkOf(pc); return l != nil && l != old })
	boss := n.begin(pc, "/w", "c", "big", wire.Coordinator)
	start := map[string]any{"do": "start", "once": "x", "computer": pc, "account": "o", "model": "zebramodel", "task": "x"}
	for _, c := range []struct{ who, peer, key, method, path string }{
		{"a phone", "phone", "", "POST", "/api/privates"}, {"a phone reads", "phone", "", "GET", "/api/privates"}, {"a page on that computer", "browser", "", "POST", "/api/privates"},
		{"the app", "pc", "key", "POST", "/api/privates"}, {"its window", "pc", "key", "POST", "/api/app/private/word"}, {"its window looks", "pc", "key", "POST", "/api/app/private/look"},
		{"another computer", "other", "key2", "POST", "/api/privates"}, {"another window", "other", "key2", "POST", "/api/app/private/word"},
		{"a state", "pc", "key", "POST", "/api/app/private/state"}, {"what was taken out", "pc", "key", "POST", "/api/app/private/out"}, {"a site", "pc", "key", "POST", "/api/app/private/site"}, {"an answer", "pc", "key", "POST", "/api/app/private/answer"},
	} {
		if code := n.do(c.peer, c.key, c.method, c.path, start); code != http.StatusForbidden {
			t.Errorf("%s: %d", c.who, code)
		}
	}
	if code, text := n.text("phone", "POST", "/api/notices", map[string]string{"address": "https://fcm.googleapis.com/x", "key": "x", "auth": "x"}); code != http.StatusBadRequest {
		t.Errorf("made-up keys: %d %s", code, text)
	}
	if _, text := n.text("phone", "GET", "/api/notices", nil); strings.Contains(text, "threads") || !strings.Contains(text, `"about":["drives"]`) {
		t.Errorf("notices for these threads: %s", text)
	}
	if _, err := n.srv.NewPrivate(store.PrivateAbout{Computer: pc, Account: "o", Model: "zebramodel"}); !errors.Is(err, errPrivateShut) {
		t.Errorf("the server itself: %v", err)
	}
	for _, c := range [][3]string{{"phone", "", "/api/privates"}, {"pc", "key", "/api/app/private/word"}} {
		if code := n.do(c[0], c[1], "POST", c[2], map[string]any{"do": "take", "thread": store.NewID(), "out": wire.PrivateOut{Do: wire.OutCommits}}); code != http.StatusForbidden {
			t.Errorf("%s takes something out: %d", c[0], code)
		}
		if code := n.do(c[0], c[1], "POST", c[2], map[string]any{"do": "open", "thread": store.NewID(), "site": wire.PrivateSite{Site: "shop.example"}}); code != http.StatusForbidden {
			t.Errorf("%s opens a site: %d", c[0], code)
		}
	}
	_, unknown := n.ask(wire.SupervisorAsk{Session: boss, Do: "a word that nobody knows"})
	for _, do := range []string{wire.AskPrivate, wire.StopPrivate} {
		if _, no := n.ask(wire.SupervisorAsk{Session: boss, Do: do, Text: "x", Form: letters}); no == "" || no != unknown {
			t.Errorf("%s gives %q, and what an older server does not know %q", do, no, unknown)
		}
	}
	for _, name := range []string{privateAsksFile, privateDir} {
		if _, err := os.Stat(filepath.Join(n.srv.opt.Dir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("there is %s: %v", name, err)
		}
	}
	if _, text := n.text("phone", "GET", "/api/me", nil); !strings.Contains(text, `"privates":false`) {
		t.Errorf("it says %s", text)
	}
}
